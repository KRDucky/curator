package indexer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

type fixture struct {
	*Service
	db  *db.DB
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, bytes.Repeat([]byte{7}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, now: time.Date(2026, 12, 28, 12, 30, 0, 0, time.UTC)}
	f.Service = NewService(NewStore(d, keys), NewClient("Curator/test"), nil)
	f.store.now = func() time.Time { return f.now }
	return f
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func (f *fixture) add(t *testing.T, name, url string, change func(*New)) Indexer {
	t.Helper()
	n := New{Name: name, Protocol: profile.Usenet, URL: url, Key: testKey, Settings: DefaultSettings()}
	if change != nil {
		change(&n)
	}
	return must[Indexer](t)(f.store.Create(t.Context(), n))
}

func (f *fixture) listed(t *testing.T, id uuid.UUID) Listed {
	t.Helper()
	for _, l := range must[[]Listed](t)(f.store.List(t.Context())) {
		if l.ID == id {
			return l
		}
	}
	t.Fatalf("no indexer %s", id)
	return Listed{}
}

func TestCreateKeepsTheKeyOutOfTheRow(t *testing.T) {
	f := newFixture(t)
	ix := f.add(t, "NZB", "https://nzb.example/api", nil)
	var row string
	if err := f.db.SQL.QueryRow("SELECT row_to_json(i)::text FROM indexers i").Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, "s3cret") {
		t.Errorf("the key is in %s", row)
	}
	feed := must[Feed](t)(f.store.Feed(t.Context(), ix.ID))
	if feed.Key != testKey || feed.URL != ix.URL {
		t.Errorf("feed %+v", feed)
	}
	if err := f.store.Delete(t.Context(), ix.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.SQL.QueryRow("SELECT count(*) FROM secrets").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d secrets left, %v", n, err)
	}
}

func TestCreateRefusesBadInput(t *testing.T) {
	f := newFixture(t)
	for name, change := range map[string]func(*New){
		"no name":       func(n *New) { n.Name = " " },
		"protocol":      func(n *New) { n.Protocol = "xdcc" },
		"file URL":      func(n *New) { n.URL = "file:///etc/passwd" },
		"password URL":  func(n *New) { n.URL = "https://me:secret@nzb.example/api" },
		"key in URL":    func(n *New) { n.URL = "https://nzb.example/api?apikey=secret" },
		"priority 0":    func(n *New) { n.Settings.Priority = 0 },
		"priority 51":   func(n *New) { n.Settings.Priority = 51 },
		"library":       func(n *New) { n.Settings.Libraries = []metadata.Library{"music"} },
		"no library":    func(n *New) { n.Settings.Libraries = nil },
		"category":      func(n *New) { n.Settings.Categories = []int{-1} },
		"limit":         func(n *New) { n.Settings.RequestLimit = -1 },
		"seeders usent": func(n *New) { n.Settings.MinSeeders = 5 },
	} {
		n := New{Name: "X", Protocol: profile.Usenet, URL: "https://nzb.example/api", Settings: DefaultSettings()}
		change(&n)
		if _, err := f.store.Create(t.Context(), n); err == nil {
			t.Errorf("%s accepted", name)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: secret in %v", name, err)
		}
	}
}

// Whoever may edit an indexer must not learn its key by sending it elsewhere.
func TestKeyIsNotSentToANewServer(t *testing.T) {
	f := newFixture(t)
	ix := f.add(t, "NZB", "https://nzb.example/api", nil)
	c := Change{Name: "NZB", URL: "https://other.example/api", Settings: ix.Settings}
	if err := f.store.Update(t.Context(), ix.ID, c); err == nil || !strings.Contains(err.Error(), "key") {
		t.Errorf("error %v", err)
	}
	c.URL = "https://nzb.example/api/v2"
	if err := f.store.Update(t.Context(), ix.ID, c); err != nil {
		t.Errorf("same server: %v", err)
	}
	k := "new"
	c.URL, c.Key = "https://other.example/api", &k
	if err := f.store.Update(t.Context(), ix.ID, c); err != nil {
		t.Fatal(err)
	}
	if feed := must[Feed](t)(f.store.Feed(t.Context(), ix.ID)); feed.Key != "new" {
		t.Errorf("key %q", feed.Key)
	}
}

func TestBackOffGrowsAndClears(t *testing.T) {
	f := newFixture(t)
	fail := true
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(502)
			return
		}
		answer(strings.ReplaceAll(usenetXML, `grabCurrent="3"`, `grabCurrent="5"`))(w, r)
	}))
	defer s.Close()
	ix := f.add(t, "NZB", s.URL, nil)
	for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute} {
		if _, err := f.Search(t.Context(), ix.ID, Query{Mode: ModeSearch}); err == nil {
			t.Fatal("no error")
		}
		l := f.listed(t, ix.ID)
		if l.Status != BackingOff || l.RetryAt == nil || !l.RetryAt.Equal(f.now.Add(want)) || l.Failures != i+1 {
			t.Fatalf("failure %d: %s, retry %v", i+1, l.Status, l.RetryAt)
		}
		var not *NotNow
		if _, err := f.Search(t.Context(), ix.ID, Query{Mode: ModeSearch}); !errors.As(err, &not) || not.Status != BackingOff {
			t.Fatalf("asked again too early: %v", err)
		}
		if after := f.listed(t, ix.ID); after.Failures != i+1 || after.Requests != i+1 {
			t.Fatalf("a call that wasn't made counted: %+v", after)
		}
		f.now = f.now.Add(want)
	}
	fail = false
	must[Page](t)(f.Search(t.Context(), ix.ID, Query{Mode: ModeSearch}))
	l := f.listed(t, ix.ID)
	if l.Status != Healthy || l.Failures != 0 || l.RetryAt != nil {
		t.Errorf("after an answer: %+v", l)
	}
	if l.GrabsAt == nil {
		t.Error("the indexer said no downloads are left, and that isn't kept")
	}
	if err := f.store.TakeGrab(t.Context(), ix.ID); err == nil {
		t.Error("a download past the indexer's limit")
	}
}

func TestIndexerLimitIsRespectedExactly(t *testing.T) {
	f := newFixture(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "100000")
		w.WriteHeader(429)
	}))
	defer s.Close()
	ix := f.add(t, "NZB", s.URL, nil)
	_, _ = f.Search(t.Context(), ix.ID, Query{Mode: ModeSearch})
	if l := f.listed(t, ix.ID); l.Status != LimitHit || !l.RetryAt.Equal(f.now.Add(100000*time.Second)) {
		t.Errorf("%s until %v", l.Status, l.RetryAt)
	}
}

func TestRefusedSearchIsNotAFault(t *testing.T) {
	f := newFixture(t)
	s := httptest.NewServer(answer(`<error code="203" description="Function not available"/>`))
	defer s.Close()
	ix := f.add(t, "NZB", s.URL, nil)
	if _, err := f.Search(t.Context(), ix.ID, Query{Mode: ModeMovie}); err == nil {
		t.Fatal("no error")
	}
	if l := f.listed(t, ix.ID); l.Status != Healthy {
		t.Errorf("status %s: it answered, it only can't do this", l.Status)
	}
}

func TestKeyRefusedUntilFixed(t *testing.T) {
	f := newFixture(t)
	s := httptest.NewServer(answer(`<error code="100" description="Incorrect user credentials"/>`))
	defer s.Close()
	ix := f.add(t, "NZB", s.URL, nil)
	_, _ = f.Search(t.Context(), ix.ID, Query{Mode: ModeSearch})
	if l := f.listed(t, ix.ID); l.Status != BadKey || !strings.Contains(l.Reason, "Incorrect user credentials") {
		t.Fatalf("%s: %s", l.Status, l.Reason)
	}
	k := "fixed"
	if err := f.store.Update(t.Context(), ix.ID, Change{Name: ix.Name, URL: ix.URL, Settings: ix.Settings, Key: &k}); err != nil {
		t.Fatal(err)
	}
	if l := f.listed(t, ix.ID); l.Status != Healthy {
		t.Errorf("a new key is tried at once, not %s", l.Status)
	}
}

func TestDailyLimitHoldsUnderConcurrency(t *testing.T) {
	f := newFixture(t)
	ix := f.add(t, "NZB", "https://nzb.example/api", func(n *New) { n.Settings.RequestLimit = 10; n.Settings.GrabLimit = 2 })
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for range 40 {
		wg.Go(func() {
			if f.store.takeRequest(context.Background(), ix.ID) == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if ok != 10 {
		t.Errorf("%d requests, want 10", ok)
	}
	if l := f.listed(t, ix.ID); l.Status != LimitHit || l.Requests != 10 {
		t.Errorf("%s with %d", l.Status, l.Requests)
	}
	f.now = f.now.Add(23 * time.Hour)
	if f.store.takeRequest(t.Context(), ix.ID) == nil {
		t.Error("room again before a day has passed")
	}
	f.now = f.now.Add(2 * time.Hour)
	if err := f.store.takeRequest(t.Context(), ix.ID); err != nil {
		t.Errorf("a day later: %v", err)
	}
}

func TestPauseAndLibraries(t *testing.T) {
	f := newFixture(t)
	a := f.add(t, "A", "https://a.example/api", func(n *New) { n.Settings.Priority = 30 })
	b := f.add(t, "B", "https://b.example/api", func(n *New) { n.Settings.Libraries = []metadata.Library{metadata.LibraryAnime} })
	c := f.add(t, "C", "https://c.example/api", func(n *New) { n.Settings.RSS = false })
	names := func(lib metadata.Library, u Use) string {
		var out []string
		for _, l := range must[[]Listed](t)(f.store.For(t.Context(), lib, u)) {
			out = append(out, l.Name)
		}
		return strings.Join(out, "")
	}
	if got := names(metadata.LibraryAnime, ForAutomatic); got != "BCA" {
		t.Errorf("anime %s", got)
	}
	if got := names(metadata.LibraryTV, ForAutomatic); got != "CA" {
		t.Errorf("tv %s", got)
	}
	if got := names(metadata.LibraryAnime, ForRSS); got != "BA" {
		t.Errorf("rss %s", got)
	}
	if err := f.store.SetPaused(t.Context(), a.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := names(metadata.LibraryTV, ForAutomatic); got != "C" {
		t.Errorf("paused one used: %s", got)
	}
	_, _ = b, c
}

func jackett(t *testing.T, list *string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/jackett/api/v2.0/indexers/all/results/torznab/api" || q.Get("t") != "indexers" || q.Get("configured") != "true" || q.Get("apikey") != testKey {
			t.Errorf("asked %s", r.URL.Path)
		}
		answer(*list)(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func jackettList(ids ...string) string {
	var b strings.Builder
	b.WriteString("<indexers>")
	for _, id := range ids {
		fmt.Fprintf(&b, `<indexer id="%s" configured="true"><title>%s</title><link>https://www.%s.si/</link><type>public</type>
<caps><searching><search available="yes" supportedParams="q"/></searching><categories><category id="5000" name="TV"><subcat id="5070" name="Anime"/></category></categories></caps></indexer>`, id, strings.ToUpper(id), id)
	}
	return b.String() + "</indexers>"
}

func TestJackettSyncKeepsLocalChanges(t *testing.T) {
	f := newFixture(t)
	list := jackettList("nyaa", "tokyo")
	s := jackett(t, &list)
	src := must[Source](t)(f.store.CreateSource(t.Context(), NewSource{Kind: Jackett, URL: s.URL + "/jackett/", Key: testKey}))
	if r := must[SyncResult](t)(f.Sync(t.Context(), src.ID)); r.Added != 2 {
		t.Fatalf("%+v", r)
	}
	all := must[[]Listed](t)(f.store.List(t.Context()))
	if len(all) != 2 || all[0].Name != "NYAA" || all[0].URL != s.URL+"/jackett/api/v2.0/indexers/nyaa/results/torznab/api" || all[0].Protocol != profile.Torrent || all[0].Caps == nil {
		t.Fatalf("%+v", all)
	}
	nyaa := all[0]
	if feed := must[Feed](t)(f.store.Feed(t.Context(), nyaa.ID)); feed.Key != testKey {
		t.Error("an indexer from Jackett doesn't use Jackett's key")
	}
	set := nyaa.Settings
	set.Priority, set.Libraries, set.MinSeeders = 5, []metadata.Library{metadata.LibraryAnime}, 3
	if err := f.store.Update(t.Context(), nyaa.ID, Change{Settings: set}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Update(t.Context(), nyaa.ID, Change{Name: "Mine", URL: "https://evil.example", Settings: set}); err == nil {
		t.Error("the name and URL are Jackett's to change")
	}

	list = jackettList("nyaa", "new")
	if r := must[SyncResult](t)(f.Sync(t.Context(), src.ID)); r.Added != 1 || r.Gone != 1 {
		t.Fatalf("%+v", r)
	}
	if l := f.listed(t, nyaa.ID); l.Settings.Priority != 5 || l.Settings.MinSeeders != 3 || len(l.Settings.Libraries) != 1 {
		t.Errorf("local changes lost: %+v", l.Settings)
	}
	tokyo := f.listed(t, all[1].ID)
	if tokyo.Status != Gone {
		t.Errorf("tokyo is %s", tokyo.Status)
	}
	list = jackettList("nyaa", "new", "tokyo")
	if r := must[SyncResult](t)(f.Sync(t.Context(), src.ID)); r.Back != 1 {
		t.Errorf("%+v", r)
	}
	if l := f.listed(t, tokyo.ID); l.Status != Healthy {
		t.Errorf("tokyo came back as %s", l.Status)
	}
}

func TestFailedSyncChangesNothing(t *testing.T) {
	f := newFixture(t)
	list := jackettList("nyaa")
	s := jackett(t, &list)
	src := must[Source](t)(f.store.CreateSource(t.Context(), NewSource{Kind: Jackett, URL: s.URL + "/jackett", Key: testKey}))
	must[SyncResult](t)(f.Sync(t.Context(), src.ID))
	for _, bad := range []string{`<error code="100" description="Invalid API Key"/>`, `<html>login</html>`, `<indexers><indexer id="ny`, `<indexers><indexer id="../../x"><title>X</title></indexer></indexers>`} {
		list = bad
		if _, err := f.Sync(t.Context(), src.ID); err == nil {
			t.Errorf("%.30s accepted", bad)
		}
		all := must[[]Listed](t)(f.store.List(t.Context()))
		if len(all) != 1 || all[0].Status != Healthy {
			t.Errorf("after %.30s: %+v", bad, all)
		}
		if got := must[[]Source](t)(f.store.Sources(t.Context())); got[0].CheckError == "" {
			t.Errorf("%.30s isn't shown", bad)
		}
	}
}

// What a manager sends back may hold the key it was asked with.
func TestSyncErrorKeepsTheKeyOut(t *testing.T) {
	f := newFixture(t)
	list := jackettList("x " + testKey)
	s := jackett(t, &list)
	src := must[Source](t)(f.store.CreateSource(t.Context(), NewSource{Kind: Jackett, URL: s.URL + "/jackett", Key: testKey}))
	if _, err := f.Sync(t.Context(), src.ID); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error %v", err)
	}
	if got := must[[]Source](t)(f.store.Sources(t.Context())); got[0].CheckError == "" || strings.Contains(got[0].CheckError, "s3cret") {
		t.Errorf("stored %q", got[0].CheckError)
	}
}

func TestManagerURLHasNoQuery(t *testing.T) {
	f := newFixture(t)
	for _, u := range []string{"http://jackett:9117/?x=1", "http://jackett:9117/UI/Dashboard?", "http://jackett:9117?apikey=secret"} {
		if _, err := f.store.CreateSource(t.Context(), NewSource{Kind: Jackett, URL: u}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestHydraIsTwoFeeds(t *testing.T) {
	f := newFixture(t)
	s := httptest.NewServer(answer(capsXML))
	defer s.Close()
	src := must[Source](t)(f.store.CreateSource(t.Context(), NewSource{Kind: NZBHydra2, URL: s.URL, Key: testKey}))
	must[SyncResult](t)(f.Sync(t.Context(), src.ID))
	all := must[[]Listed](t)(f.store.List(t.Context()))
	if len(all) != 2 || all[0].URL != s.URL+"/torznab/api" || all[0].Protocol != profile.Torrent || all[1].URL != s.URL+"/api" || all[1].Protocol != profile.Usenet {
		t.Fatalf("%+v", all)
	}
	if err := f.store.DeleteSource(t.Context(), src.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.SQL.QueryRow("SELECT (SELECT count(*) FROM indexers) + (SELECT count(*) FROM secrets)").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d rows left, %v", n, err)
	}
}

func TestSameTrackerTwiceUsesOne(t *testing.T) {
	f := newFixture(t)
	list := jackettList("nyaa")
	s := jackett(t, &list)
	src := must[Source](t)(f.store.CreateSource(t.Context(), NewSource{Kind: Jackett, URL: s.URL + "/jackett", Key: testKey}))
	must[SyncResult](t)(f.Sync(t.Context(), src.ID))
	theirs := must[[]Listed](t)(f.store.List(t.Context()))[0]
	torrent := func(p int) func(*New) {
		return func(n *New) { n.Protocol, n.Settings.Priority = profile.Torrent, p }
	}
	mine := f.add(t, "Nyaa (Prowlarr)", "https://prowlarr.example/1/api", torrent(10))
	usenet := f.add(t, "NYAA", "https://nzb.example/api", nil)
	if l := f.listed(t, theirs.ID); l.Status != Duplicate || l.DuplicateOf != mine.ID || !strings.Contains(l.Reason, "Nyaa (Prowlarr)") {
		t.Fatalf("%s: %s", l.Status, l.Reason)
	}
	if l := f.listed(t, usenet.ID); l.Status != Healthy {
		t.Error("a usenet indexer is no copy of a tracker")
	}
	if err := f.store.UseThisCopy(t.Context(), theirs.ID); err != nil {
		t.Fatal(err)
	}
	// Each library has the chosen one, or the other where the chosen one isn't for it.
	for _, lib := range metadata.Libraries {
		want := mine.ID
		if slices.Contains(theirs.Settings.Libraries, lib) {
			want = theirs.ID
		}
		var got []uuid.UUID
		for _, l := range must[[]Listed](t)(f.store.For(t.Context(), lib, ForRSS)) {
			if l.Protocol == profile.Torrent {
				got = append(got, l.ID)
			}
		}
		if !slices.Equal(got, []uuid.UUID{want}) {
			t.Errorf("%s: %v, want %v", lib, got, want)
		}
	}
	// A paused copy isn't in the way of the other.
	if err := f.store.SetPaused(t.Context(), theirs.ID, true); err != nil {
		t.Fatal(err)
	}
	if l := f.listed(t, mine.ID); l.Status != Healthy {
		t.Errorf("the other copy is %s", l.Status)
	}
}

func TestTwoByHandOnOneServerAreNotCopies(t *testing.T) {
	f := newFixture(t)
	a := f.add(t, "One", "https://prowlarr.example/1/api", nil)
	b := f.add(t, "Two", "https://prowlarr.example/2/api", nil)
	if f.listed(t, a.ID).Status != Healthy || f.listed(t, b.ID).Status != Healthy {
		t.Error("two feeds of one manager taken for one tracker")
	}
}

func TestSyncJobRunsWhatIsDue(t *testing.T) {
	f := newFixture(t)
	list := jackettList("nyaa")
	s := jackett(t, &list)
	src := must[Source](t)(f.store.CreateSource(t.Context(), NewSource{Kind: Jackett, URL: s.URL + "/jackett", Key: testKey}))
	due := func() int { return len(must[[]uuid.UUID](t)(f.store.dueSources(t.Context()))) }
	if due() != 1 {
		t.Fatal("a new source isn't due")
	}
	if err := f.syncDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if due() != 0 {
		t.Error("just checked and due again")
	}
	f.now = f.now.Add(6 * time.Hour)
	if due() != 1 {
		t.Error("not due after six hours")
	}
	_ = src
}

// A copy is only switched off where the other one stands in for it: a manager
// that has the tracker for TV alone doesn't stop films being searched.
func TestCopyForOtherLibrariesStaysOn(t *testing.T) {
	src := func(b byte) *uuid.UUID { id := uuid.UUID{b}; return &id }
	ix := func(id byte, source *uuid.UUID, priority int, libs ...metadata.Library) Listed {
		return Listed{Status: Healthy, libraries: libs, Indexer: Indexer{ID: uuid.UUID{id}, SourceID: source, Name: "Nyaa", Protocol: profile.Torrent,
			Settings: Settings{Priority: priority, Libraries: libs}}}
	}
	tv, movies, anime := metadata.LibraryTV, metadata.LibraryMovies, metadata.LibraryAnime
	for name, x := range map[string]struct {
		all  []Listed
		want string
	}{
		"one has more":             {[]Listed{ix(1, src(1), 1, tv), ix(2, src(2), 2, tv, movies)}, "both"},
		"one has less":             {[]Listed{ix(1, src(1), 1, tv, movies), ix(2, src(2), 2, tv)}, "first"},
		"two together have it":     {[]Listed{ix(1, nil, 1, tv, anime), ix(2, nil, 1, movies), ix(3, src(3), 2, tv, movies)}, "first,second"},
		"nothing at all in common": {[]Listed{ix(1, src(1), 1, tv), ix(2, src(2), 2, movies)}, "both"},
	} {
		markCopies(x.all)
		var on []string
		for i, l := range x.all {
			if l.Status == Healthy {
				on = append(on, []string{"first", "second", "third"}[i])
			}
		}
		if got := strings.Join(on, ","); got != strings.Replace(x.want, "both", "first,second", 1) {
			t.Errorf("%s: %s are used, want %s", name, got, x.want)
		}
	}
}
