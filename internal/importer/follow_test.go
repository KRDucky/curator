package importer

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
)

// client stands in for the download clients.
type client struct {
	list    []downloadclient.Listed
	items   map[string]downloadclient.Item
	err     map[uuid.UUID]error
	asked   int
	removed []string // "id" or "id with files"
}

func (c *client) List(context.Context) ([]downloadclient.Listed, error) { return c.list, nil }

func (c *client) Items(_ context.Context, id uuid.UUID, ids []string) (map[string]downloadclient.Item, error) {
	c.asked++
	if err := c.err[id]; err != nil {
		return nil, err
	}
	out := maps.Clone(c.items)
	maps.DeleteFunc(out, func(k string, _ downloadclient.Item) bool { return !slices.Contains(ids, k) })
	return out, nil
}

func (c *client) Remove(_ context.Context, _ uuid.UUID, id string, files bool) error {
	if files {
		id += " with files"
	}
	c.removed = append(c.removed, id)
	return nil
}

type world struct {
	*testing.T
	*Service
	ctx    context.Context
	db     *db.DB
	client *client
	usenet uuid.UUID
	torr   uuid.UUID
	now    time.Time
}

func (w *world) must(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

func (w *world) exec(q string, args ...any) {
	w.Helper()
	_, err := w.db.Bun.ExecContext(w.ctx, q, args...)
	w.must(err)
}

func newWorld(t *testing.T) *world {
	d := dbtest.Migrated(t)
	w := &world{T: t, ctx: t.Context(), db: d, now: time.Now().UTC().Truncate(time.Second),
		client: &client{items: map[string]downloadclient.Item{}, err: map[uuid.UUID]error{}}}
	keys, err := secrets.New(d.Bun, bytes.Repeat([]byte{7}, 32), nil)
	w.must(err)
	st := downloadclient.NewStore(d, keys)
	for _, k := range []downloadclient.Kind{downloadclient.SABnzbd, downloadclient.QBittorrent} {
		c, err := st.Create(w.ctx, downloadclient.New{Kind: k, Name: string(k), URL: "http://" + string(k) + ".test", Username: "u", Password: "p", Settings: downloadclient.DefaultSettings(k)})
		w.must(err)
		if k == downloadclient.SABnzbd {
			w.usenet = c.ID
		} else {
			w.torr = c.ID
		}
	}
	w.client.list, err = st.List(w.ctx)
	w.must(err)
	w.Service = NewService(Config{DB: d, Downloads: search.NewStore(d, keys), Clients: w.client, Now: func() time.Time { return w.now }})
	return w
}

// add stores a download that its client has as item.
func (w *world) add(item string, p profile.Protocol) uuid.UUID {
	w.Helper()
	id, client := db.NewID(), w.usenet
	if p == profile.Torrent {
		client = w.torr
	}
	w.exec(`INSERT INTO downloads (id, title_name, library, release_name, protocol, indexer, client_id, client, item_id, state)
		VALUES (?, 'Show', 'tv', ?, ?, 'Site', ?, 'Client', ?, 'downloading')`, id, "Release."+item, p, client, item)
	return id
}

func (w *world) get(id uuid.UUID) search.Download {
	w.Helper()
	var d search.Download
	w.must(w.db.Bun.NewSelect().Model(&d).Where("id = ?", id).Scan(w.ctx))
	return d
}

func (w *world) is(id uuid.UUID, state search.DownloadState, reason string) {
	w.Helper()
	if d := w.get(id); d.State != state || !strings.Contains(d.Reason, reason) || reason == "" && d.Reason != "" {
		w.Errorf("%s %q, want %s %q", d.State, d.Reason, state, reason)
	}
}

func TestFollowProgress(t *testing.T) {
	w := newWorld(t)
	id := w.add("a", profile.Usenet)
	w.client.items["a"] = downloadclient.Item{ID: "a", State: downloadclient.Paused, Reason: "all of SABnzbd is paused", Size: 100, Left: 40}
	w.must(w.follow(w.ctx))
	w.is(id, search.Downloading, "")
	if d := w.get(id); d.Size != 100 || d.Left != 40 || d.ClientState != downloadclient.Paused || d.Note != "all of SABnzbd is paused" {
		t.Errorf("%+v", d)
	}
}

// The release is at fault, so it isn't taken again and its episodes are free.
func TestFollowFailed(t *testing.T) {
	w := newWorld(t)
	id := w.add("a", profile.Usenet)
	w.client.items["a"] = downloadclient.Item{ID: "a", State: downloadclient.Failed, Reason: "Aborted, cannot be completed"}
	w.must(w.follow(w.ctx))
	w.is(id, search.DownloadFailed, "cannot be completed")
	if !w.get(id).NeverAgain {
		t.Error("it may be taken again")
	}
}

// A problem in the client is the user's to solve and says nothing about the
// release; once it's solved, the download goes on.
func TestFollowBlockedInClient(t *testing.T) {
	w := newWorld(t)
	id := w.add("a", profile.Torrent)
	w.client.items["a"] = downloadclient.Item{ID: "a", State: downloadclient.Blocked, Reason: "often a full disk"}
	w.must(w.follow(w.ctx))
	w.is(id, search.Blocked, "often a full disk")
	w.client.items["a"] = downloadclient.Item{ID: "a", State: downloadclient.Downloading}
	w.must(w.follow(w.ctx))
	w.is(id, search.Downloading, "")
}

// A client that restarts may list nothing for a moment.
func TestFollowGone(t *testing.T) {
	w := newWorld(t)
	id, back := w.add("a", profile.Usenet), w.add("b", profile.Usenet)
	w.must(w.follow(w.ctx))
	w.is(id, search.Downloading, "")
	w.client.items["b"] = downloadclient.Item{ID: "b", State: downloadclient.Downloading}
	w.now = w.now.Add(goneAfter - time.Second)
	w.must(w.follow(w.ctx))
	w.is(id, search.Downloading, "")
	delete(w.client.items, "b")
	w.now = w.now.Add(time.Second)
	w.must(w.follow(w.ctx))
	w.is(id, search.Removed, "isn't in Client any more")
	w.is(back, search.Downloading, "")
	if w.get(id).NeverAgain {
		t.Error("removing it isn't the release's fault")
	}
}

// One client that is down keeps nothing from the other, nor counts as gone.
func TestFollowClientDown(t *testing.T) {
	w := newWorld(t)
	down, up := w.add("a", profile.Usenet), w.add("b", profile.Torrent)
	w.client.err[w.usenet] = &downloadclient.Error{Client: "Sab", Kind: downloadclient.Unavailable, Reason: "no answer"}
	w.client.items["b"] = downloadclient.Item{ID: "b", State: downloadclient.Downloading, Left: 5}
	for range 2 {
		w.must(w.follow(w.ctx))
		w.now = w.now.Add(2 * goneAfter)
	}
	w.is(down, search.Downloading, "")
	if d := w.get(down); d.GoneSince != nil || !strings.Contains(d.Note, "no answer") {
		t.Errorf("%+v", d)
	}
	if w.get(up).Left != 5 {
		t.Error("the other client wasn't followed")
	}
	broken := errors.New("broken")
	w.client.err[w.usenet] = broken
	if err := w.follow(w.ctx); !errors.Is(err, broken) {
		t.Errorf("%v is lost", err)
	}
}

func TestFollowSeeding(t *testing.T) {
	w := newWorld(t)
	id := w.add("a", profile.Torrent)
	it := downloadclient.Item{ID: "a", State: downloadclient.Seeding, Size: 9, Ratio: 0.5, Seeded: time.Hour, Path: "/downloads/a"}
	w.client.items["a"] = it
	w.must(w.follow(w.ctx))
	w.is(id, search.Seeding, "")
	if d := w.get(id); d.Path != "/downloads/a" || !strings.Contains(d.Note, "ratio 0.50 of 1") {
		t.Errorf("%q %q", d.Path, d.Note)
	}
	it.Ratio = 1
	w.client.items["a"] = it
	w.must(w.follow(w.ctx))
	w.is(id, search.Importing, "")
}

// The indexer's goal comes before the client's: private trackers have rules.
func TestFollowIndexerGoal(t *testing.T) {
	w := newWorld(t)
	id, ix := w.add("a", profile.Torrent), db.NewID()
	w.exec(`INSERT INTO indexers (id, name, protocol, url, settings) VALUES (?, 'Private', 'torrent', 'http://x.test', '{"seed_minutes": 300}')`, ix)
	w.exec("UPDATE downloads SET indexer_id = ?", ix)
	it := downloadclient.Item{ID: "a", State: downloadclient.Seeding, Ratio: 5, Seeded: 299 * time.Minute, Path: "/downloads/a"}
	w.client.items["a"] = it
	w.must(w.follow(w.ctx))
	w.is(id, search.Seeding, "")
	it.Seeded = 300 * time.Minute
	w.client.items["a"] = it
	w.must(w.follow(w.ctx))
	w.is(id, search.Importing, "")
}

// Where Curator can't tell the files, it says what to change.
func TestFollowPath(t *testing.T) {
	w := newWorld(t)
	win, none := w.add("a", profile.Usenet), w.add("b", profile.Usenet)
	w.client.items["a"] = downloadclient.Item{ID: "a", State: downloadclient.Completed, Path: `D:\done\a`}
	w.client.items["b"] = downloadclient.Item{ID: "b", State: downloadclient.Completed}
	w.must(w.follow(w.ctx))
	w.is(win, search.Blocked, "path mapping")
	w.is(none, search.Blocked, "doesn't say where")
}

// Forgotten while its client was asked: the user's word stands.
func TestFollowForgotten(t *testing.T) {
	w := newWorld(t)
	id := w.add("a", profile.Usenet)
	d := w.get(id)
	w.must(w.downloads.Forget(w.ctx, id))
	d.State, d.Reason = search.Importing, ""
	ok, err := w.downloads.Advance(w.ctx, d, search.Downloading)
	if ok || err != nil {
		t.Error(ok, err)
	}
	w.is(id, search.Removed, "You stopped following it")
}
