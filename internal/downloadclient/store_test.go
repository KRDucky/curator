package downloadclient

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

type fixture struct {
	*Service
	db   *db.DB
	keys *secrets.Store
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, bytes.Repeat([]byte{7}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, keys: keys, now: time.Date(2026, 12, 28, 12, 30, 0, 0, time.UTC)}
	f.Service = NewService(NewStore(d, keys), "Curator/test", nil)
	f.store.now = func() time.Time { return f.now }
	return f
}

func TestUnmappedClientNotReady(t *testing.T) {
	f := newFixture(t)
	_, err := f.store.Create(t.Context(), New{Kind: SABnzbd, Name: "Unmapped", URL: "http://unused.invalid", Password: testPassword, Settings: DefaultSettings(SABnzbd)})
	if err != nil {
		t.Fatal(err)
	}
	err = f.Ready(t.Context(), metadata.LibraryMovies, profile.Usenet)
	if err == nil || !strings.Contains(err.Error(), "mapping") {
		t.Fatal(err)
	}
}

func (f *fixture) add(t *testing.T, k Kind, name, url string, priority int) Client {
	t.Helper()
	s := DefaultSettings(k)
	s.Mappings = []Mapping{{Remote: "/downloads", Local: "/downloads"}}
	s.Priority = priority
	c, err := f.store.Create(t.Context(), New{Kind: k, Name: name, URL: url, Username: "admin", Password: testPassword, Settings: s})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *fixture) listed(t *testing.T, name string) Listed {
	t.Helper()
	all, err := f.store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		if c.Name == name {
			return c
		}
	}
	t.Fatal("no client", name)
	return Listed{}
}

func nzb(name string) Release { return Release{Name: name, Data: []byte(testNZB)} }

func TestGrabGoesToTheFirstClientThatIsUp(t *testing.T) {
	f := newFixture(t)
	down, second, third := newSab(t), newSab(t), newSab(t)
	down.Close()
	f.add(t, SABnzbd, "Third", third.URL, 3)
	want := f.add(t, SABnzbd, "Second", second.URL, 2)
	f.add(t, SABnzbd, "Down", down.URL, 1)
	f.add(t, QBittorrent, "Torrents", newQbit(t).URL, 1)

	sent, err := f.Add(t.Context(), metadata.LibraryAnime, profile.Usenet, nzb("Show"))
	if err != nil || sent.Client != want.ID || sent.ID != "nzo-1" || second.fields["cat"] != "curator-anime" || len(third.fields) != 0 {
		t.Fatal(sent, err, second.fields, third.fields)
	}
	if len(sent.Skipped) != 1 || !strings.Contains(sent.Skipped[0], "Down") || !strings.Contains(sent.Skipped[0], "can't connect") {
		t.Errorf("skipped %v", sent.Skipped)
	}
	if c := f.listed(t, "Down"); c.Status != BackingOff || c.RetryAt == nil || !strings.Contains(c.Reason, "can't connect") {
		t.Errorf("%+v", c)
	}
}

func TestNoClientSaysWhy(t *testing.T) {
	f := newFixture(t)
	_, err := f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
	var none *NoClient
	if !errors.As(err, &none) || !strings.Contains(err.Error(), "no Usenet client") {
		t.Fatal(err)
	}
	sab := newSab(t)
	c := f.add(t, SABnzbd, "Mine", sab.URL, 1)
	if err := f.store.SetPaused(t.Context(), c.ID, true); err != nil {
		t.Fatal(err)
	}
	_, err = f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
	if !errors.As(err, &none) || !strings.Contains(err.Error(), "Mine") || !strings.Contains(err.Error(), "paused") || len(sab.urls) != 0 {
		t.Fatal(err, sab.urls)
	}
}

// The user may edit the next client while Curator waits for the one before.
func TestGrabUsesTheSettingsOfTheMoment(t *testing.T) {
	for name, pause := range map[string]bool{"paused": true, "other category": false} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			first, second := newSab(t), newSab(t)
			first.categories = []string{"*"}
			f.add(t, SABnzbd, "First", first.URL, 1)
			c := f.add(t, SABnzbd, "Second", second.URL, 2)
			first.asked = func() {
				s := c.Settings
				s.Categories[metadata.LibraryTV] = "movies"
				err := f.store.Update(t.Context(), c.ID, Change{Name: c.Name, URL: c.URL, Settings: s})
				if pause {
					err = f.store.SetPaused(t.Context(), c.ID, true)
				}
				if err != nil {
					t.Error(err)
				}
			}
			_, err := f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
			var none *NoClient
			if pause && (!errors.As(err, &none) || len(second.urls) != 0) {
				t.Error("a paused client was asked", err)
			}
			if !pause && (err != nil || second.fields["cat"] != "movies") {
				t.Error(err, second.fields)
			}
		})
	}
}

func TestUnknownLibraryIsNoFailureOfTheClient(t *testing.T) {
	f := newFixture(t)
	sab := newSab(t)
	f.add(t, SABnzbd, "S", sab.URL, 1)
	_, err := f.Add(t.Context(), "books", profile.Usenet, nzb("Show"))
	var refused *InputError
	if !errors.As(err, &refused) || len(sab.urls) != 0 || f.listed(t, "S").Status != Healthy {
		t.Error(err, sab.urls)
	}
}

// A download that may have arrived must not be sent to another client too.
func TestUnclearOrRejectedGrabIsNotSentElsewhere(t *testing.T) {
	f := newFixture(t)
	first, second := newSab(t), newSab(t)
	f.add(t, SABnzbd, "First", first.URL, 1)
	f.add(t, SABnzbd, "Second", second.URL, 2)
	first.set(true, false)
	_, err := f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
	wantError(t, err, Unclear, "may have")
	first.set(false, true)
	_, err = f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("Show"))
	wantError(t, err, Rejected, "refused")
	if len(second.urls) != 0 {
		t.Error("the second client was asked", second.urls)
	}
	if c := f.listed(t, "First"); c.Status != Healthy {
		t.Errorf("a refused release is no failure of the client: %+v", c)
	}
}

func TestReleaseIsCheckedBeforeSending(t *testing.T) {
	f := newFixture(t)
	sab, q := newSab(t), newQbit(t)
	f.add(t, SABnzbd, "S", sab.URL, 1)
	f.add(t, QBittorrent, "Q", q.URL, 1)
	for name, c := range map[string]struct {
		p profile.Protocol
		r Release
	}{
		"page as NZB":     {profile.Usenet, Release{Name: "x", Data: []byte("<html>sign in</html>")}},
		"magnet as NZB":   {profile.Usenet, Release{Name: "x", Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40)}},
		"page as torrent": {profile.Torrent, Release{Name: "x", Data: []byte("<html>sign in</html>")}},
		"nothing":         {profile.Torrent, Release{Name: "x"}},
	} {
		_, err := f.Add(t.Context(), metadata.LibraryTV, c.p, c.r)
		var e *Error
		if !errors.As(err, &e) || e.Kind != Rejected || e.Reason == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(sab.urls) != 0 || q.logins != 0 {
		t.Error("a client was asked")
	}
}

func TestFailuresBackOffAndClear(t *testing.T) {
	f := newFixture(t)
	q := newQbit(t)
	c := f.add(t, QBittorrent, "Q", q.URL, 1)
	q.banned = true
	for i, wait := range []time.Duration{time.Hour, time.Hour} {
		if _, err := f.Items(t.Context(), c.ID, []string{"h"}); err == nil {
			t.Fatal("no error")
		}
		l := f.listed(t, "Q")
		if l.Status != BadLogin || l.Failures != i+1 || l.RetryAt.Sub(f.now) != wait {
			t.Fatalf("%d: %+v", i, l)
		}
		logins := q.logins
		var e *Error
		if _, err := f.Items(t.Context(), c.ID, []string{"h"}); !errors.As(err, &e) || q.logins != logins {
			t.Fatal("asked before its time", err)
		}
		f.now = f.now.Add(wait)
	}
	q.banned = false
	if _, err := f.Items(t.Context(), c.ID, []string{"h"}); err != nil {
		t.Fatal(err)
	}
	if l := f.listed(t, "Q"); l.Status != Healthy || l.Reason != "" || l.RetryAt != nil {
		t.Errorf("%+v", l)
	}
}

func TestPausedClientIsStillFollowed(t *testing.T) {
	f := newFixture(t)
	q := newQbit(t)
	q.torrents["h"] = map[string]any{"hash": "h", "state": "uploading"}
	c := f.add(t, QBittorrent, "Q", q.URL, 1)
	if err := f.store.SetPaused(t.Context(), c.ID, true); err != nil {
		t.Fatal(err)
	}
	if items, err := f.Items(t.Context(), c.ID, []string{"h"}); err != nil || items["h"].State != Seeding {
		t.Error(items, err)
	}
}

func TestEditing(t *testing.T) {
	f := newFixture(t)
	c := f.add(t, QBittorrent, "Q", "http://q:8080", 1)
	name := secrets.DownloadClientKey(c.ID)
	if got, _, err := f.keys.Get(t.Context(), name); err != nil || got != testPassword {
		t.Fatal(got, err)
	}
	change := Change{Name: "Q", URL: "http://elsewhere:8080", Username: "admin", Settings: DefaultSettings(QBittorrent)}
	var refused *InputError
	if err := f.store.Update(t.Context(), c.ID, change); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "password again") {
		t.Fatal(err)
	}
	pw := "another"
	change.Password = &pw
	if err := f.store.Update(t.Context(), c.ID, change); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := f.keys.Get(t.Context(), name); got != pw || f.listed(t, "Q").URL != change.URL {
		t.Error("not saved")
	}
	if err := f.store.Delete(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.keys.Get(t.Context(), name); !errors.Is(err, secrets.ErrNotSet) {
		t.Error("the password was kept", err)
	}
	if err := f.store.Delete(t.Context(), c.ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestInputIsChecked(t *testing.T) {
	f := newFixture(t)
	for name, edit := range map[string]func(*New){
		"kind":              func(n *New) { n.Kind = "deluge" },
		"name":              func(n *New) { n.Name = " " },
		"url":               func(n *New) { n.URL = "ftp://x" },
		"login in url":      func(n *New) { n.URL = "http://a:b@x" },
		"query in url":      func(n *New) { n.URL = "http://x/?apikey=1" },
		"priority":          func(n *New) { n.Settings.Priority = 0 },
		"missing category":  func(n *New) { delete(n.Settings.Categories, metadata.LibraryTV) },
		"category path":     func(n *New) { n.Settings.Categories[metadata.LibraryTV] = "a/b" },
		"import method":     func(n *New) { n.Settings.Import = "teleport" },
		"no ratio":          func(n *New) { n.Settings.Ratio = 0 },
		"relative mapping":  func(n *New) { n.Settings.Mappings = []Mapping{{"/a", "b"}} },
		"mapping to root":   func(n *New) { n.Settings.Mappings = []Mapping{{"/a", "/"}} },
		"mapping with dots": func(n *New) { n.Settings.Mappings = []Mapping{{"/a/../b", "/b"}} },
		"mapping twice":     func(n *New) { n.Settings.Mappings = []Mapping{{"/a", "/b"}, {"/a/", "/c"}} },
	} {
		n := New{Kind: QBittorrent, Name: "Q", URL: "http://q", Settings: DefaultSettings(QBittorrent)}
		edit(&n)
		_, err := f.store.Create(t.Context(), n)
		var refused *InputError
		if !errors.As(err, &refused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := DefaultSettings(SABnzbd)
	s.Import = MoveAfterSeeding
	var refused *InputError
	if _, err := f.store.Create(t.Context(), New{Kind: SABnzbd, Name: "S", URL: "http://s", Settings: s}); !errors.As(err, &refused) {
		t.Error("Usenet can't seed:", err)
	}
}

func TestReport(t *testing.T) {
	f := newFixture(t)
	q := newQbit(t)
	q.categories["x"] = true
	r, err := f.Test(t.Context(), Connection{Kind: QBittorrent, Name: "Q", URL: q.URL, Username: "admin", Password: testPassword}, DefaultSettings(QBittorrent))
	if err != nil || r.Version != "5.3.2" || r.Categories != 1 || r.Folder != "/downloads" || len(r.Missing) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	s := newSab(t)
	s.categories = []string{"*", "curator-tv"}
	r, err = f.Test(t.Context(), Connection{Kind: SABnzbd, Name: "S", URL: s.URL, Password: testPassword}, DefaultSettings(SABnzbd))
	if err != nil || r.Version != "5.2.0" || r.Categories != 1 || len(r.Missing) != 3 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestLocalPath(t *testing.T) {
	s := Settings{Mappings: []Mapping{{"/downloads", "/data/torrents"}, {"/downloads/complete", "/data/done"}, {`C:\Down`, "/data/win"}, {`\\nas\share`, "/data/nas"}}}
	for remote, want := range map[string]string{
		"/downloads":               "/data/torrents",
		"/downloads/Show/e.mkv":    "/data/torrents/Show/e.mkv",
		"/downloads/complete/Show": "/data/done/Show",
		"/downloads-old/Show":      "/downloads-old/Show",
		`c:\down\Show\e.mkv`:       "/data/win/Show/e.mkv",
		`\\NAS\share\Show`:         "/data/nas/Show",
		"//nas/Share/Show/e.mkv":   "/data/nas/Show/e.mkv",
		"//other/share/Show":       "",
		"/downloads/a\\b":          "/data/torrents/a\\b",
		"/elsewhere/Show":          "/elsewhere/Show",
		"/downloads/../etc/passwd": "",
		`C:\Down\..\Windows`:       "",
		`D:\Other`:                 "",
		"relative":                 "",
		"":                         "",
		"/downloads/a\x00b":        "",
	} {
		got, err := s.Local(remote)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q = %q, %v; want %q", remote, got, err, want)
		}
	}
}

func TestSeedingGoal(t *testing.T) {
	low, high := Item{Ratio: 0.5, Seeded: time.Hour}, Item{Ratio: 1, Seeded: 72 * time.Hour}
	ratio, hours := Item{Ratio: 1, Seeded: time.Hour}, Item{Ratio: 0.5, Seeded: 72 * time.Hour}
	for when, want := range map[StopWhen][4]bool{
		Either:    {false, true, true, true},
		Both:      {false, true, false, false},
		RatioOnly: {false, true, true, false},
		TimeOnly:  {false, true, false, true},
	} {
		s := Settings{StopWhen: when, Ratio: 1, SeedMinutes: 72 * 60}
		for i, it := range []Item{low, high, ratio, hours} {
			if got := s.SeededEnough(it); got != want[i] {
				t.Errorf("%s, item %d: %v", when, i, got)
			}
		}
	}
}

// A client that fails before it was sent anything doesn't end the grab.
func TestGrabGoesOnWhenNothingWasSent(t *testing.T) {
	f := newFixture(t)
	first, second := newQbit(t), newQbit(t)
	second.hash = strings.Repeat("ab", 20)
	first.breakFind = true
	f.add(t, QBittorrent, "First", first.URL, 1)
	want := f.add(t, QBittorrent, "Second", second.URL, 2)
	sent, err := f.Add(t.Context(), metadata.LibraryTV, profile.Torrent, Release{Name: "X", Magnet: "magnet:?xt=urn:btih:" + second.hash})
	if err != nil || sent.Client != want.ID || first.posts != 0 || len(sent.Skipped) != 1 {
		t.Fatal(sent, err, first.posts)
	}
}

// When a client's failure can't be recorded the database is the problem. A
// release that was sent stays sent, and none goes on to the next client.
func TestGrabWhenTheDatabaseFails(t *testing.T) {
	for name, first := range map[string]struct {
		refuse, sent bool
	}{"client down": {refuse: true}, "client back up": {sent: true}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			a, b := newSab(t), newSab(t)
			c := f.add(t, SABnzbd, "First", a.URL, 1)
			f.add(t, SABnzbd, "Second", b.URL, 2)
			if first.refuse {
				a.Close()
			}
			if first.sent { // an earlier failure is cleared before sending and once more after
				if err := f.store.record(t.Context(), c, &Error{Client: "First", Kind: Unavailable, Reason: "was down"}); err != nil {
					t.Fatal(err)
				}
				f.now = f.now.Add(time.Hour)
			}
			if _, err := f.db.Bun.ExecContext(t.Context(), `CREATE FUNCTION broken() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF OLD.failures = 0 THEN RAISE EXCEPTION 'disk full'; END IF; RETURN NEW; END $$;
				CREATE TRIGGER broken BEFORE UPDATE ON download_clients FOR EACH ROW EXECUTE FUNCTION broken()`); err != nil {
				t.Fatal(err)
			}
			sent, err := f.Add(t.Context(), metadata.LibraryTV, profile.Usenet, nzb("A.Show.S01E01"))
			var e *Error
			if errors.As(err, &e) || (err == nil) != first.sent || err != nil && !strings.Contains(err.Error(), "disk full") {
				t.Errorf("sent %+v, error %v", sent, err)
			}
			if first.sent && sent.Name != "First" {
				t.Errorf("sent to %q", sent.Name)
			}
			if n := len(b.urls); n != 0 {
				t.Errorf("the second client was asked %d times", n)
			}
		})
	}
}
