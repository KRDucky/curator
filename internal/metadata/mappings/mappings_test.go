package mappings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

func id(p metadata.Provider, v string) metadata.ID { return metadata.ID{Provider: p, Value: v} }

// fakeFetch serves list bodies by path, answering 304 to a matching ETag.
type fakeFetch struct {
	mu    sync.Mutex
	body  map[string][]byte
	etag  map[string]string
	err   map[string]error
	calls map[string][]string // ETags sent, per path
}

func newFetch(t *testing.T) *fakeFetch {
	f := &fakeFetch{body: map[string][]byte{}, etag: map[string]string{}, err: map[string]error{}, calls: map[string][]string{}}
	for path, file := range map[string]string{
		animelists.AnimeListsPath: "../animelists/testdata/anime-list-master.xml",
		animelists.FribbPath:      "../animelists/testdata/anime-list-full.json",
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		f.set(path, b, `"`+path[:5]+`-1"`)
	}
	return f
}

func (f *fakeFetch) set(path string, body []byte, etag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.body[path], f.etag[path] = body, etag
}

func (f *fakeFetch) Fetch(_ context.Context, path, etag string) (animelists.Download, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[path] = append(f.calls[path], etag)
	if err := f.err[path]; err != nil {
		return animelists.Download{}, err
	}
	if etag != "" && etag == f.etag[path] {
		return animelists.Download{ETag: etag, NotModified: true}, nil
	}
	b := f.body[path]
	sum := sha256.Sum256(b)
	return animelists.Download{Body: b, ETag: f.etag[path], SHA256: hex.EncodeToString(sum[:])}, nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func setup(t *testing.T) (*Mappings, *fakeFetch, *clock, *db.DB) {
	t.Helper()
	d := dbtest.Migrated(t)
	f := newFetch(t)
	c := &clock{t: time.Now().UTC().Truncate(time.Second)}
	return New(Config{DB: d, Fetch: f, Now: c.now}), f, c, d
}

func job() *jobs.Job { return &jobs.Job{ID: db.NewID(), Kind: JobDownload, Attempt: 1, MaxAttempts: 5} }

func TestNoListsSaysWhy(t *testing.T) {
	m, _, _, _ := setup(t)
	if err := m.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	ids, note := m.OtherIDs(metadata.Series, id(metadata.AniList, "21"))
	if ids != nil || !strings.Contains(note, "haven't been downloaded yet") {
		t.Errorf("OtherIDs = %v, %q", ids, note)
	}
	if ms, reason := m.Lookup(metadata.Series, id(metadata.AniDB, "1")); ms != nil || reason == "" {
		t.Errorf("Lookup = %v, %q", ms, reason)
	}
}

func TestDownloadStoresLoadsAndUsesETags(t *testing.T) {
	ctx := context.Background()
	m, f, c, d := setup(t)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	st, err := m.Lists(ctx)
	if err != nil || len(st) != 2 || st[0].Name != AnimeLists || st[0].Entries != 31 || st[1].Name != Fribb || st[1].Entries == 0 {
		t.Fatalf("lists = %+v, %v", st, err)
	}
	if ix, _ := m.Index(); ix == nil || ix.Len() != 40 {
		t.Fatalf("index not built")
	}

	// The next run is queued once, a day on.
	var n int
	var at time.Time
	if err := d.Bun.NewRaw("SELECT count(*), max(run_at) FROM jobs WHERE kind = ? AND state = 'pending'", JobDownload).Scan(ctx, &n, &at); err != nil {
		t.Fatal(err)
	}
	if n != 1 || at.Sub(c.now()) < 23*time.Hour || at.Sub(c.now()) > 25*time.Hour {
		t.Errorf("next run: %d at %v (now %v)", n, at, c.now())
	}

	// Series: every entry's anime IDs plus the TVDB and TMDB series; no IMDb.
	ids, note := m.OtherIDs(metadata.Series, id(metadata.AniList, "290"))
	want := []metadata.ID{id(metadata.AniDB, "1"), id(metadata.AniList, "290"), id(metadata.MAL, "290"), id(metadata.Kitsu, "265"),
		id(metadata.TVDB, "72025"), id(metadata.TMDB, "26209")}
	if !slices.Equal(ids, want) || note != "" {
		t.Errorf("series OtherIDs:\n got %v %q\nwant %v", ids, note, want)
	}
	ids, _ = m.OtherIDs(metadata.Series, id(metadata.TVDB, "72025"))
	for _, a := range []string{"1", "4", "5"} {
		if !slices.Contains(ids, id(metadata.AniDB, a)) {
			t.Errorf("TVDB series lookup lacks AniDB %s: %v", a, ids)
		}
	}
	// Movie: the film and its IMDb ID, never a TVDB/TMDB series ID.
	ids, _ = m.OtherIDs(metadata.Movie, id(metadata.TMDB, "128"))
	if !slices.Contains(ids, id(metadata.AniDB, "7")) || !slices.Contains(ids, id(metadata.TMDB, "128")) ||
		slices.ContainsFunc(ids, func(x metadata.ID) bool { return x.Provider == metadata.TVDB }) {
		t.Errorf("movie OtherIDs = %v", ids)
	}

	// A new Mappings (a restart) loads the same from the database.
	m2 := New(Config{DB: d, Fetch: f})
	if err := m2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if ix, _ := m2.Index(); ix == nil || ix.Len() != 40 {
		t.Fatal("restart didn't load the stored lists")
	}

	// Second run: both answer 304; only checked_at moves.
	c.add(24 * time.Hour)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	if got := f.calls[animelists.AnimeListsPath]; len(got) != 2 || got[0] != "" || got[1] != `"Anime-1"` {
		t.Errorf("ETags sent: %q", got)
	}
	st2, _ := m.Lists(ctx)
	if !st2[0].CheckedAt.Equal(c.now()) || !st2[0].FetchedAt.Equal(st[0].FetchedAt) {
		t.Errorf("after 304: %+v (was %+v)", st2[0], st[0])
	}
}

func TestDownloadKeepsPreviousListWhenBroken(t *testing.T) {
	ctx := context.Background()
	m, f, c, _ := setup(t)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	before, _ := m.Lists(ctx)

	for _, tc := range []struct {
		name, body, want string
	}{
		{"truncated", `<anime-list><anime anidbid="1" tvdbid="72025"><name>x</name></anime><anime anidbid="2" tvdbid="1"><name>y</name></anime></anime-list>`, "under half of the 31 stored"},
		{"cut off", `<anime-list><anime anidbid="1" tvdbid="72025"><name>x</na`, "doesn't parse"},
		{"error page", `<html><body>rate limited</body></html>`, "doesn't parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.add(time.Hour)
			f.set(animelists.AnimeListsPath, []byte(tc.body), `"`+tc.name+`"`)
			err := m.Download(ctx, job())
			if err == nil || !jobs.IsPermanent(err) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "kept the copy") {
				t.Fatalf("Download = %v", err)
			}
			after, _ := m.Lists(ctx)
			if after[0] != before[0] {
				t.Errorf("stored list changed: %+v -> %+v", before[0], after[0])
			}
			if ix, _ := m.Index(); ix == nil || ix.Len() != 40 {
				t.Errorf("index changed")
			}
		})
	}

	// A network failure is retryable and also keeps the copy.
	f.err[animelists.AnimeListsPath] = &provider.Error{Provider: "Anime lists", Kind: provider.Unavailable, Detail: "down"}
	err := m.Download(ctx, job())
	if err == nil || jobs.IsPermanent(err) || !strings.Contains(err.Error(), "stays in use") {
		t.Errorf("Download = %v", err)
	}

	// A good, slightly smaller list is accepted.
	delete(f.err, animelists.AnimeListsPath)
	orig, _ := os.ReadFile("../animelists/testdata/anime-list-master.xml")
	i := strings.LastIndex(string(orig), "<anime ")
	smaller := string(orig[:i]) + "</anime-list>\n"
	f.set(animelists.AnimeListsPath, []byte(smaller), `"smaller"`)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	after, _ := m.Lists(ctx)
	if after[0].Entries != 30 {
		t.Errorf("entries = %d, want 30", after[0].Entries)
	}
}

func TestFirstDownloadBrokenStoresNothing(t *testing.T) {
	ctx := context.Background()
	m, f, _, _ := setup(t)
	f.set(animelists.FribbPath, []byte(`[]`), "")
	err := m.Download(ctx, job())
	if err == nil || !strings.Contains(err.Error(), "no copy is stored yet") {
		t.Fatalf("Download = %v", err)
	}
	st, _ := m.Lists(ctx)
	if len(st) != 1 || st[0].Name != AnimeLists {
		t.Errorf("lists = %+v", st)
	}
	if ix, _ := m.Index(); ix == nil || ix.Len() != 31 {
		t.Error("the good list wasn't loaded")
	}
}

func TestOverrides(t *testing.T) {
	ctx := context.Background()
	m, _, _, d := setup(t)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	o := animelists.Override{
		Key:        id(metadata.AniDB, "1"),
		Set:        []metadata.ID{id(metadata.TVDB, "99999")},
		Unlink:     []metadata.Provider{metadata.TMDB},
		TVDB:       &animelists.Placement{Season: animelists.Season{Number: animelists.AbsoluteSeason, Absolute: true, Set: true}, Offset: 12},
		TMDBMovies: []metadata.ID{},
		Mappings: []animelists.Mapping{{AniDBSeason: 0, TVDBSeason: animelists.Season{Number: 0, Set: true},
			Episodes: []animelists.EpisodeMap{{AniDB: 1, Targets: []int{3, 4}}}}},
		Reason: "TVDB merged the seasons",
	}
	oid, err := m.AddOverride(ctx, o, "upstream issue #1")
	if err != nil {
		t.Fatal(err)
	}
	ids, note := m.OtherIDs(metadata.Series, id(metadata.AniList, "290"))
	if !slices.Contains(ids, id(metadata.TVDB, "99999")) || slices.ContainsFunc(ids, func(x metadata.ID) bool { return x.Provider == metadata.TMDB }) ||
		!strings.Contains(note, "TVDB merged the seasons") {
		t.Errorf("after override: %v %q", ids, note)
	}
	ix, _ := m.Index()
	if e, ok := ix.MapEpisode(metadata.TVDB, 1, 0, 1); !ok || e.Season != 0 || e.Number != 3 || !slices.Equal(e.Also, []int{4}) {
		t.Errorf("override mapping: %+v %v", e, ok)
	}
	if e, ok := ix.MapEpisode(metadata.TVDB, 1, 1, 2); !ok || e.Season != animelists.AbsoluteSeason || e.Number != 14 {
		t.Errorf("override placement: %+v %v", e, ok)
	}

	// Round trip through the database.
	got, err := m.Overrides(ctx)
	if err != nil || len(got) != 1 || got[0].ID != oid || got[0].Note != "upstream issue #1" {
		t.Fatalf("overrides = %+v, %v", got, err)
	}
	g := got[0].Override
	if g.Key != o.Key || !slices.Equal(g.Set, o.Set) || !slices.Equal(g.Unlink, o.Unlink) || *g.TVDB != *o.TVDB || g.TMDB != nil ||
		g.TMDBMovies == nil || len(g.TMDBMovies) != 0 || len(g.Mappings) != 1 || !slices.Equal(g.Mappings[0].Episodes[0].Targets, []int{3, 4}) ||
		g.Mappings[0].TVDBSeason != o.Mappings[0].TVDBSeason || g.Mappings[0].TMDBSeason.Set {
		t.Errorf("round trip:\n got %+v\nwant %+v", g, o)
	}

	// A refused override stores nothing and changes nothing.
	bad := animelists.Override{Key: id(metadata.AniDB, "4"), Set: []metadata.ID{id(metadata.TVMaze, "290")}, Reason: "not a list provider"}
	if _, err := m.AddOverride(ctx, bad, ""); err == nil || !strings.Contains(err.Error(), "don't hold") {
		t.Errorf("AddOverride(bad) = %v", err)
	}
	if _, err := m.AddOverride(ctx, animelists.Override{Key: id(metadata.AniDB, "4")}, ""); err == nil {
		t.Error("override without a reason accepted")
	}
	var n int
	if err := d.Bun.NewRaw("SELECT count(*) FROM anime_mapping_overrides").Scan(ctx, &n); err != nil || n != 1 {
		t.Errorf("rows = %d, %v", n, err)
	}

	if err := m.DeleteOverride(ctx, oid); err != nil {
		t.Fatal(err)
	}
	ids, _ = m.OtherIDs(metadata.Series, id(metadata.AniList, "290"))
	if !slices.Contains(ids, id(metadata.TVDB, "72025")) {
		t.Errorf("after delete: %v", ids)
	}
	if err := m.DeleteOverride(ctx, oid); err == nil {
		t.Error("second delete succeeded")
	}
}

// Overrides win: one setting an ID another entry holds takes it, even
// when added concurrently with another claiming the same ID.
func TestOverridesTakeIDsConcurrently(t *testing.T) {
	ctx := context.Background()
	m, _, _, _ := setup(t)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, key := range []string{"4", "5"} {
		wg.Go(func() {
			_, errs[i] = m.AddOverride(ctx, animelists.Override{Key: id(metadata.AniDB, key), Set: []metadata.ID{id(metadata.AniList, "290")}, Reason: "claim " + key}, "")
		})
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("AddOverride = %v", errs)
	}
	if notes := m.Notes(); len(notes) != 0 {
		t.Errorf("notes = %q", notes)
	}
	stored, _ := m.Overrides(ctx)
	if len(stored) != 2 {
		t.Fatalf("stored %d", len(stored))
	}
	// The one stored last holds AniList 290; the lists' holder lost it.
	last := stored[1].Override.Key
	ms, _ := m.Lookup(metadata.Series, id(metadata.AniList, "290"))
	if len(ms) != 1 || fmt.Sprint(ms[0].AniDBID) != last.Value {
		t.Errorf("AniList 290 finds %+v, want %s", ms, last)
	}
	if ix, _ := m.Index(); ix != nil {
		if e, _ := ix.AniDB(1); slices.Contains(e.IDs, id(metadata.AniList, "290")) {
			t.Errorf("AniDB 1 kept AniList 290: %+v", e)
		}
	}
}

// A stored override row that can't be read, or that's invalid, is left
// out alone with a reason; the others still apply and startup goes on.
func TestBadOverrideRowsSkipped(t *testing.T) {
	ctx := context.Background()
	m, _, _, d := setup(t)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddOverride(ctx, animelists.Override{Key: id(metadata.AniDB, "1"), Set: []metadata.ID{id(metadata.TVDB, "99999")}, Reason: "good one"}, ""); err != nil {
		t.Fatal(err)
	}
	for _, set := range []string{`[{"provider": 1}]`, `[{"provider": "tvmaze", "id": "5"}]`} {
		if _, err := d.Bun.ExecContext(ctx, "INSERT INTO anime_mapping_overrides (id, key_provider, key_id, set_ids, reason) VALUES (?, 'anidb', '4', ?, 'r')", db.NewID(), set); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Load(ctx); err != nil {
		t.Fatalf("Load = %v", err)
	}
	notes := m.Notes()
	if len(notes) != 2 || !strings.Contains(notes[0], "can't be read") || !strings.Contains(notes[1], "not applied") || !strings.Contains(notes[1], "don't hold") {
		t.Errorf("notes = %q", notes)
	}
	ids, note := m.OtherIDs(metadata.Series, id(metadata.AniList, "290"))
	if !slices.Contains(ids, id(metadata.TVDB, "99999")) || !strings.Contains(note, "good one") {
		t.Errorf("good override not applied: %v %q", ids, note)
	}
}

// A stored list that no longer parses doesn't send its ETag, so the
// server sends the list again instead of 304.
func TestUnparsableStoredListRefetched(t *testing.T) {
	ctx := context.Background()
	m, f, c, d := setup(t)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Bun.ExecContext(ctx, "UPDATE mapping_lists SET body = 'not xml', entries = 100000 WHERE name = ?", AnimeLists); err != nil {
		t.Fatal(err)
	}
	if err := m.Load(ctx); err != nil {
		t.Fatal(err)
	}
	c.add(25 * time.Hour)
	if err := m.Download(ctx, job()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	sent := slices.Clone(f.calls[animelists.AnimeListsPath])
	f.mu.Unlock()
	if len(sent) != 2 || sent[1] != "" {
		t.Errorf("ETags sent = %q, want none the second time", sent)
	}
	if notes := m.Notes(); len(notes) != 0 {
		t.Errorf("notes after re-download = %q", notes)
	}
	if st, _ := m.Lists(ctx); st[0].Entries != 31 {
		t.Errorf("lists = %+v", st)
	}
}

var _ metadata.AnimeIDs = (*Mappings)(nil)
