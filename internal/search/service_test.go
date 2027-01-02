package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

const (
	siteKey = "s1tekey0123456789"
	sabKey  = "s4bkey0123456789"
)

// site is a Newznab indexer.
type site struct {
	*httptest.Server
	mu      sync.Mutex
	names   []string          // its releases, newest first
	attrs   map[string]string // more XML for a release
	only    func(q url.Values, name string) bool
	asked   []url.Values // searches
	fetched []string
	status  int    // of a search; 0 is fine
	failAt  string // the offset that fails
	cannot  func(q url.Values) bool
	gone    map[string]int
}

func (s *site) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	if r.URL.Path == "/get" {
		s.fetched = append(s.fetched, q.Get("id"))
		if c := s.gone[q.Get("id")]; c != 0 {
			w.WriteHeader(c)
			return
		}
		fmt.Fprint(w, `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file><segments><segment bytes="1" number="1">a@b</segment></segments></file></nzb>`)
		return
	}
	if q.Get("t") == "caps" {
		fmt.Fprint(w, `<caps><searching><search available="yes" supportedParams="q"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/><movie-search available="yes" supportedParams="q,imdbid"/></searching></caps>`)
		return
	}
	s.asked = append(s.asked, q)
	if s.cannot != nil && s.cannot(q) {
		fmt.Fprint(w, `<error code="201" description="Incorrect parameter"/>`)
		return
	}
	if s.failAt != "" && q.Get("offset") == s.failAt {
		w.WriteHeader(502)
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	var names []string
	for _, n := range s.names {
		if s.only == nil || s.only(q, n) {
			names = append(names, n)
		}
	}
	off, _ := strconv.Atoi(q.Get("offset"))
	names = names[min(off, len(names)):]
	names = names[:min(len(names), 100)]
	fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>`)
	for _, n := range names {
		fmt.Fprintf(w, `<item><title>%s</title><guid>%s</guid><link>%s/get?id=%s&amp;apikey=%s</link><pubDate>Mon, 28 Dec 2026 10:00:00 +0000</pubDate><newznab:attr name="size" value="1500000000"/>%s</item>`,
			html.EscapeString(n), html.EscapeString(n), s.URL, url.QueryEscape(n), siteKey, s.attrs[n])
	}
	fmt.Fprint(w, `</channel></rss>`)
}

// sab is a SABnzbd.
type sab struct {
	*httptest.Server
	mu           sync.Mutex
	got          []string
	refuse       map[string]bool // "": everything
	onAdd        func()
	hang         bool
	noCategories bool
}

func (s *sab) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.FormValue("mode") {
	case "version":
		fmt.Fprint(w, `{"version":"5.2.0"}`)
	case "get_cats":
		if s.noCategories {
			fmt.Fprint(w, `{"categories":["*"]}`)
			return
		}
		fmt.Fprint(w, `{"categories":["*","curator-tv","curator-anime","curator-movies","curator-animemovies"]}`)
	case "fullstatus":
		fmt.Fprint(w, `{"status":{"completedir":"/downloads"}}`)
	case "addfile":
		name := strings.TrimSuffix(r.MultipartForm.File["name"][0].Filename, ".nzb")
		s.got = append(s.got, name)
		if s.hang {
			panic(http.ErrAbortHandler)
		}
		if s.onAdd != nil {
			s.onAdd()
		}
		if s.refuse[name] || s.refuse[""] {
			fmt.Fprint(w, `{"status":false,"nzo_ids":[]}`)
			return
		}
		fmt.Fprintf(w, `{"status":true,"nzo_ids":["nzo-%d"]}`, len(s.got))
	default:
		fmt.Fprint(w, `{"queue":{"slots":[]},"history":{"slots":[]}}`)
	}
}

type world struct {
	*testing.T
	*Service
	ctx   context.Context
	db    *db.DB
	lib   *library.Store
	meta  *metadata.Store
	site  *site
	sab   *sab
	ix    indexer.Indexer
	sabID uuid.UUID
	show  library.Title
	eps   []library.Episode // S01E01 to E03 aired, E04 is to come
	now   time.Time
}

func (w *world) Stored(context.Context, metadata.Kind, metadata.ID) (metadata.Title, bool, error) {
	return metadata.Title{}, false, nil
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
	w := &world{T: t, ctx: t.Context(), db: d, lib: library.NewStore(d), meta: metadata.NewStore(d), now: time.Now().UTC().Truncate(time.Second),
		site: &site{attrs: map[string]string{}, gone: map[string]int{}}, sab: &sab{refuse: map[string]bool{}}}
	w.site.Server = httptest.NewServer(http.HandlerFunc(w.site.serve))
	w.sab.Server = httptest.NewServer(http.HandlerFunc(w.sab.serve))
	t.Cleanup(w.site.Close)
	t.Cleanup(w.sab.Close)
	keys, err := secrets.New(d.Bun, bytes.Repeat([]byte{7}, 32), nil)
	w.must(err)

	ixs := indexer.NewStore(d, keys)
	w.ix, err = ixs.Create(w.ctx, indexer.New{Name: "Site", Protocol: profile.Usenet, URL: w.site.URL + "/api", Key: siteKey, Settings: indexer.DefaultSettings()})
	w.must(err)
	clients := downloadclient.NewStore(d, keys)
	mapped := downloadclient.DefaultSettings(downloadclient.SABnzbd)
	mapped.Mappings = []downloadclient.Mapping{{Remote: "/downloads", Local: "/downloads"}}
	c, err := clients.Create(w.ctx, downloadclient.New{Kind: downloadclient.SABnzbd, Name: "Sab", URL: w.sab.URL, Password: sabKey, Settings: mapped})
	w.must(err)
	w.sabID = c.ID

	st := NewStore(d, keys)
	st.now = func() time.Time { return w.now }
	ds, err := decision.NewService(decision.ServiceConfig{DB: d, Metadata: w, Blocked: st.Blocked, Now: st.now})
	w.must(err)
	w.Service = NewService(st, ds, indexer.NewService(ixs, indexer.NewClient("Curator/test"), nil), downloadclient.NewService(clients, "Curator/test", nil), nil)

	ps := profile.NewStore(d, func(context.Context) (customformat.Origin, string, error) { return customformat.TRaSH, "", nil })
	for _, app := range []customformat.App{customformat.Sonarr, customformat.Radarr} {
		p, err := ps.Create(w.ctx, profile.Profile{App: app, Origin: customformat.User, Prefer: customformat.User, Name: "Test", Settings: profile.Settings{
			Qualities: []profile.QualityItem{{Name: "bluray-1080p", Qualities: []string{"bluray-1080p"}, Allowed: true}, {Name: "WEB", Qualities: []string{"webdl-1080p", "webrip-1080p"}, Allowed: true},
				{Name: "hdtv-720p", Qualities: []string{"hdtv-720p"}}},
			UpgradesAllowed: true, UpgradeUntil: "bluray-1080p", UpgradeUntilScore: 10000, MinUpgradeScore: 1, Language: "any"}})
		w.must(err)
		for _, l := range metadata.Libraries {
			if customformat.AppFor(l) == app {
				w.must(ps.SetLibraryDefault(w.ctx, l, &p.ID))
			}
		}
	}
	w.exec("INSERT INTO root_folders (id, library, path) VALUES (?, 'tv', '/data/tv'), (?, 'movies', '/data/movies')", db.NewID(), db.NewID())
	w.show = w.title(metadata.LibraryTV, "Dark Matter", metadata.ID{Provider: metadata.TVDB, Value: "292174"})
	s := metadata.Season{Number: 1}
	for i := range 4 {
		aired := w.now.AddDate(0, 0, 7*(i-3)+1)
		s.Episodes = append(s.Episodes, metadata.Episode{SourceID: strconv.Itoa(i + 1), Season: 1, Number: i + 1, Name: "Part", Aired: aired, Runtime: 45})
	}
	_, err = w.lib.SyncEpisodes(w.ctx, w.show, []metadata.Season{s}, library.TrackAll, w.now)
	w.must(err)
	w.eps, err = w.lib.Episodes(w.ctx, w.show.ID)
	w.must(err)
	return w
}

func (w *world) title(lib metadata.Library, name string, id metadata.ID) library.Title {
	w.Helper()
	item, err := w.meta.Resolve(w.ctx, lib.Kind(), []metadata.ID{id}, string(id.Provider))
	w.must(err)
	t, err := w.lib.AddTitle(w.ctx, library.NewTitle{Library: lib, Item: item, Source: id, Name: name, Year: 2015, Path: "/data/" + string(lib) + "/" + name})
	w.must(err)
	return t
}

func (w *world) file(t library.Title, release string, eps ...uuid.UUID) {
	w.Helper()
	_, err := w.lib.AddFile(w.ctx, library.NewFile{TitleID: t.ID, Path: t.Path + "/" + release + ".mkv", Size: 1 << 30, ModifiedAt: w.now, ReleaseName: release, Method: library.ImportAdopted, Episodes: eps})
	w.must(err)
}

// ask starts a search, runs it and returns it.
func (w *world) ask(a Ask) Search {
	w.Helper()
	id, err := w.Start(w.ctx, a)
	w.must(err)
	w.must(w.run(w.ctx, id))
	q, err := w.store.Get(w.ctx, id)
	w.must(err)
	return q
}

// sent lists what the client was given, and starts over.
func (w *world) sent() []string {
	w.sab.mu.Lock()
	defer w.sab.mu.Unlock()
	out := w.sab.got
	w.sab.got = nil
	return out
}

func (w *world) downloads() (out []string) {
	w.Helper()
	ds, err := w.store.Downloads(w.ctx, uuid.Nil, 50)
	w.must(err)
	for _, d := range ds {
		out = append(out, d.ReleaseName+" "+string(d.State))
	}
	slices.Sort(out)
	return out
}

// verdicts are the stored decisions, "release verdict: reason".
func (w *world) verdicts() (out []string) {
	w.Helper()
	w.must(w.db.Bun.NewRaw("SELECT release_name || ' ' || verdict || ': ' || reason FROM decisions ORDER BY 1").Scan(w.ctx, &out))
	return out
}

func (w *world) waits() (n int) {
	w.Helper()
	w.must(w.db.Bun.NewRaw("SELECT count(*) FROM offers WHERE search_id IS NULL").Scan(w.ctx, &n))
	return n
}

func (w *world) same(what string, got []string, want ...string) {
	w.Helper()
	if !slices.Equal(got, want) {
		w.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func (w *world) has(what string, got []string, want string) {
	w.Helper()
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, want) }) {
		w.Errorf("%s: %q, want one with %q", what, got, want)
	}
}

func rel(ep, src string) string { return "Dark.Matter." + ep + ".1080p." + src + "-GRP" }

func TestSearchTakesTheBest(t *testing.T) {
	w := newWorld(t)
	w.file(w.show, rel("S01E01", "WEB-DL.x264"), w.eps[0].ID)
	w.site.names = []string{rel("S01E02", "WEB-DL.x264"), rel("S01E02", "BluRay.x264"), rel("S01E03", "WEB-DL.x264"), "Dark.Matter.S01E03.720p.HDTV.x264-GRP", "Another.Show.S01E02.1080p.WEB-DL-GRP"}
	q := w.ask(Ask{Title: w.show.ID})
	if q.State != Done || !strings.HasPrefix(q.Summary, "Took ") || q.FinishedAt == nil {
		t.Errorf("%s %q", q.State, q.Summary)
	}
	w.same("downloads", w.downloads(), rel("S01E02", "BluRay.x264")+" downloading", rel("S01E03", "WEB-DL.x264")+" downloading")
	w.same("sent", w.sent(), rel("S01E02", "BluRay.x264"), rel("S01E03", "WEB-DL.x264"))
	v := w.verdicts()
	if len(v) != 4 {
		t.Errorf("%d decisions: %q", len(v), v)
	}
	w.has("passed over", v, "S01E02.1080p.WEB-DL.x264-GRP not_needed: Dark.Matter.S01E02.1080p.BluRay.x264-GRP was picked instead: Bluray-1080p comes before WEBDL-1080p")
	w.has("quality", v, "720p.HDTV.x264-GRP rejected")
	if r := q.Report; r.Found != 5 || r.Others != 1 || len(r.Samples) != 1 || len(r.Taken) != 2 || len(r.Indexers) != 1 || r.Indexers[0].Found != 5 {
		t.Errorf("%+v", r)
	}
	// By ID for the season, and no more once everything was found.
	if len(w.site.asked) != 1 || w.site.asked[0].Get("tvdbid") != "292174" || w.site.asked[0].Get("season") != "1" || w.site.asked[0].Get("ep") != "" {
		t.Errorf("asked %v", w.site.asked)
	}
	// What is on its way isn't looked for again.
	if q = w.ask(Ask{Title: w.show.ID}); !strings.Contains(q.Summary, "on its way") || len(w.site.asked) != 1 {
		t.Errorf("%q, asked %d times", q.Summary, len(w.site.asked))
	}
	// Nor stored twice, once it is.
	ds, err := w.store.Downloads(w.ctx, w.show.ID, 5)
	w.must(err)
	for _, d := range ds {
		w.must(w.store.Forget(w.ctx, d.ID))
	}
	if err := w.store.Forget(w.ctx, ds[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	w.ask(Ask{Title: w.show.ID})
	if v = w.verdicts(); len(v) != 6 { // the two taken again
		t.Errorf("%d decisions: %q", len(v), v)
	}
}

// Rounds go on only for what is still missing.
func TestSearchGoesOnForTheRest(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E01", "WEB-DL"), rel("S01E02", "WEB-DL"), rel("S01E03", "WEB-DL")}
	w.site.only = func(q url.Values, n string) bool {
		switch {
		case q.Get("tvdbid") != "" && q.Get("ep") == "": // the season has one
			return strings.Contains(n, "E01")
		case q.Get("ep") != "":
			return strings.Contains(n, "E0"+q.Get("ep"))
		}
		return false
	}
	w.ask(Ask{Title: w.show.ID})
	if n := len(w.downloads()); n != 3 {
		t.Errorf("%q", w.downloads())
	}
	var eps []string
	for _, q := range w.site.asked {
		eps = append(eps, q.Get("tvdbid")+"/"+q.Get("q")+"/"+q.Get("ep"))
	}
	w.same("asked", eps, "292174//", "/Dark Matter/", "292174//2", "292174//3")
}

func TestSearchScope(t *testing.T) {
	w := newWorld(t)
	w.file(w.show, rel("S01E01", "WEB-DL.x264"), w.eps[0].ID)
	w.must(w.lib.SetEpisodesTracked(w.ctx, w.show.ID, []uuid.UUID{w.eps[1].ID}, false))
	rules, err := w.decisions.Open(w.ctx, w.show.ID)
	w.must(err)
	one, two := 1, 2
	film := rules.Title()
	film.Films = []library.LinkedFilm{{EpisodeID: w.eps[2].ID, Linked: true}}
	for name, x := range map[string]struct {
		q    Search
		t    decision.Title
		on   []Download
		want string
		why  string
	}{
		"missing":          {Search{}, rules.Title(), nil, "S01E03", ""},
		"season":           {Search{Season: &one}, rules.Title(), nil, "S01E01 S01E03", ""},
		"other season":     {Search{Season: &two}, rules.Title(), nil, "", "monitored and aired"},
		"asked for":        {Search{Want: []uuid.UUID{w.eps[1].ID, w.eps[3].ID}}, rules.Title(), nil, "S01E02 S01E04", ""},
		"gone":             {Search{Want: []uuid.UUID{uuid.New()}}, rules.Title(), nil, "", "aren't there"},
		"film":             {Search{Want: []uuid.UUID{w.eps[2].ID}}, film, nil, "", "linked film"},
		"film, unasked":    {Search{}, film, nil, "", "Nothing is missing"},
		"already on a way": {Search{}, rules.Title(), []Download{{ReleaseName: "R", State: Unclear, Reason: "lost", Episodes: []uuid.UUID{w.eps[2].ID}}}, "", "R may be on its way already: lost"},
	} {
		eps, why := wanted(x.t, rules.Files(), x.on, x.q, w.now)
		var got []string
		for _, e := range eps {
			got = append(got, e.Code())
		}
		if strings.Join(got, " ") != x.want || !strings.Contains(why, x.why) || (why == "") != (len(eps) > 0) {
			t.Errorf("%s: %v %q", name, got, why)
		}
	}
}

func TestSearchMovie(t *testing.T) {
	w := newWorld(t)
	m := w.title(metadata.LibraryMovies, "Heat", metadata.ID{Provider: metadata.IMDb, Value: "tt0113277"})
	w.site.names = []string{"Heat.2015.1080p.WEB-DL.x264-GRP", "Heat.1995.1080p.BluRay.x264-GRP"}
	w.ask(Ask{Title: m.ID})
	w.same("downloads", w.downloads(), "Heat.2015.1080p.WEB-DL.x264-GRP downloading")
	if len(w.site.asked) != 1 {
		t.Errorf("found by ID, yet asked %v", w.site.asked)
	}
	if q := w.ask(Ask{Title: m.ID}); !strings.Contains(q.Summary, "on its way") {
		t.Errorf("%q", q.Summary)
	}
}

func TestFailuresFallBack(t *testing.T) {
	w := newWorld(t)
	best, second, third := rel("S01E03", "BluRay.x264"), rel("S01E03", "BluRay.x265"), rel("S01E03", "WEB-DL.x264")
	w.site.names = []string{best, second, third}
	w.site.gone[best], w.sab.refuse[second] = 404, true
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.same("downloads", w.downloads(), second+" failed", third+" downloading")
	w.has("decisions", w.verdicts(), best+" not_needed: It couldn't be fetched from the indexer")
	if len(q.Report.Problems) != 2 {
		t.Errorf("%+v", q.Report)
	}
	// The one the client refused isn't tried again.
	d, err := w.store.Downloads(w.ctx, w.show.ID, 1)
	w.must(err)
	w.must(w.store.Forget(w.ctx, d[0].ID))
	w.sent()
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.same("sent", w.sent(), third)
	w.has("decisions", w.verdicts(), second+" rejected: On the Blocklist: an earlier download of this release failed")
}

// When the client's answer is lost nothing else is sent for the episode.
func TestLostAnswer(t *testing.T) {
	w := newWorld(t)
	w.sab.hang = true
	w.site.names = []string{rel("S01E03", "BluRay"), rel("S01E03", "WEB-DL")}
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.same("downloads", w.downloads(), rel("S01E03", "BluRay")+" unclear")
	if n := len(w.sent()); n != 1 {
		t.Errorf("sent %d times", n)
	}
}

func TestNoClient(t *testing.T) {
	t.Run("backing off", func(t *testing.T) {
		w := newWorld(t)
		w.site.names = []string{rel("S01E03", "WEB-DL"), rel("S01E03", "BluRay")}
		w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = ?", w.now.Add(5*time.Minute))
		q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
		if !strings.Contains(q.Summary, "no answer") || len(w.downloads()) != 0 || w.waits() != 1 || len(w.site.fetched) != 0 {
			t.Fatalf("%q %q, %d wait, fetched %q", q.Summary, w.downloads(), w.waits(), w.site.fetched)
		}
		w.has("decisions", w.verdicts(), "BluRay-GRP waiting: It can't be downloaded: no Usenet client can take it now: Sab: no answer")
		w.must(w.waiting(w.ctx)) // too early
		if len(w.downloads()) != 0 {
			t.Fatal(w.downloads())
		}
		w.now = w.now.Add(6 * time.Minute)
		w.exec("UPDATE download_clients SET retry_at = now() - interval '1 minute'")
		w.must(w.waiting(w.ctx))
		w.same("downloads", w.downloads(), rel("S01E03", "BluRay")+" downloading")
		if w.waits() != 0 {
			t.Error("the offer stayed")
		}
	})
	t.Run("paused", func(t *testing.T) {
		w := newWorld(t)
		w.site.names = []string{rel("S01E03", "WEB-DL")}
		w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = now() - interval '1 minute'")
		w.must(w.clients.Store().SetPaused(w.ctx, w.sabID, true))
		q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
		if !strings.Contains(q.Summary, "you paused it") || w.waits() != 0 || len(w.site.fetched) != 0 {
			t.Errorf("%q, %d wait", q.Summary, w.waits())
		}
	})
}

func TestNoIndexer(t *testing.T) {
	w := newWorld(t)
	w.must(w.indexers.Store().SetPaused(w.ctx, w.ix.ID, true))
	q := w.ask(Ask{Title: w.show.ID})
	if q.State != Failed || !strings.Contains(q.Summary, "Site: ") {
		t.Errorf("%s %q", q.State, q.Summary)
	}
	w.must(w.indexers.Store().Delete(w.ctx, w.ix.ID))
	if q = w.ask(Ask{Title: w.show.ID, Choose: true}); q.State != Failed || !strings.Contains(q.Summary, "interactive") {
		t.Errorf("%s %q", q.State, q.Summary)
	}
}

func TestIndexerDown(t *testing.T) {
	w := newWorld(t)
	w.site.status = 502
	q := w.ask(Ask{Title: w.show.ID})
	if q.State != Done || !strings.Contains(q.Summary, "not fully searched: Site (") || len(w.site.asked) != 1 || q.Report.Indexers[0].Requests != 2 {
		t.Errorf("%s %q, asked %d times", q.State, q.Summary, len(w.site.asked))
	}
}

func TestChooseAndTake(t *testing.T) {
	w := newWorld(t)
	web, tv, other := rel("S01E03", "WEB-DL"), "Dark.Matter.S01E03.720p.HDTV.x264-GRP", "Dark.Matter.S01E02.1080p.WEB-DL-GRP"
	w.site.names = []string{tv, web, other, "Unrelated.S01E03.1080p.WEB-DL-GRP"}
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}, Choose: true})
	offers, err := w.store.Offers(w.ctx, q.ID)
	w.must(err)
	var names []string
	for _, o := range offers {
		names = append(names, o.Decision.Release.Name)
	}
	w.same("offers", names, web, tv)
	if len(w.downloads()) != 0 || q.Summary != "Found 2 releases" {
		t.Errorf("%q %q", q.Summary, w.downloads())
	}
	// Nothing the UI gets holds the key, and in the database it's sealed.
	var dump string
	w.must(w.db.Bun.NewRaw("SELECT (SELECT string_agg(o::text || encode(link, 'escape'), '') FROM offers o) || (SELECT string_agg(d::text, '') FROM decisions d) || (SELECT string_agg(s::text, '') FROM searches s)").Scan(w.ctx, &dump))
	if strings.Contains(fmt.Sprintf("%+v", offers)+dump, siteKey) {
		t.Error("the key can be read")
	}
	// One the rules reject needs a reason.
	var no *decision.Refused
	if _, err := w.Take(w.ctx, offers[1].ID, " "); !errors.As(err, &no) {
		t.Errorf("no reason given: %v", err)
	}
	d, err := w.Take(w.ctx, offers[1].ID, "It's rare")
	if err != nil || d.State != Downloading {
		t.Fatal(d, err)
	}
	w.has("decisions", w.verdicts(), tv+" override: You chose to grab it anyway: It's rare")
	// The episode is taken now, and no grab is spent to find out.
	fetched := len(w.site.fetched)
	defer func() {
		if len(w.site.fetched) != fetched {
			t.Error("fetched for nothing")
		}
	}()
	if _, err := w.Take(w.ctx, offers[0].ID, ""); !errors.As(err, &no) || !strings.Contains(no.Reason, "on its way") {
		t.Errorf("%v", err)
	}
	if _, err := w.Take(w.ctx, uuid.New(), ""); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

// Whoever claims an episode first has it.
func TestClaimIsExclusive(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL"), rel("S01E03", "BluRay")}
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}, Choose: true})
	offers, err := w.store.Offers(w.ctx, q.ID)
	w.must(err)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, errs[i] = w.Take(w.ctx, offers[i%2].ID, "") })
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		var no *decision.Refused
		if err == nil {
			won++
		} else if !errors.As(err, &no) {
			t.Error(err)
		}
	}
	if got := w.sent(); won != 1 || len(got) != 1 {
		t.Errorf("%d won, sent %q", won, got)
	}
}

func TestPasswordAndSeeders(t *testing.T) {
	w := newWorld(t)
	name := rel("S01E03", "WEB-DL")
	w.site.names, w.site.attrs[name] = []string{name}, `<newznab:attr name="password" value="1"/>`
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	if len(w.downloads()) != 0 || !strings.Contains(q.Summary, "password") {
		t.Errorf("%q", q.Summary)
	}
}

// A profile with a delay keeps the release until it's over.
func TestDelay(t *testing.T) {
	w := newWorld(t)
	w.exec("UPDATE quality_profiles SET delay_usenet = 600")
	posted, err := time.Parse(time.RFC1123Z, "Mon, 28 Dec 2026 10:00:00 +0000")
	w.must(err)
	w.now = posted.Add(time.Hour)
	w.exec("UPDATE episodes SET aired = ?", posted.Add(-time.Hour))
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.has("decisions", w.verdicts(), "waiting: Waits 600 minutes")
	if w.waits() != 1 || len(w.downloads()) != 0 {
		t.Fatal(w.waits(), w.downloads())
	}
	w.must(w.waiting(w.ctx))
	// Picked by hand it doesn't wait, and needs no reason.
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}, Choose: true})
	offers, err := w.store.Offers(w.ctx, q.ID)
	w.must(err)
	d, err := w.Take(w.ctx, offers[0].ID, "")
	w.must(err)
	w.has("decisions", w.verdicts(), "Picked by hand, without the wait")
	w.exec("DELETE FROM downloads WHERE id = ?", d.ID)
	w.now = posted.Add(11 * time.Hour)
	w.must(w.waiting(w.ctx))
	w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
}

func TestRSS(t *testing.T) {
	w := newWorld(t)
	name := rel("S01E03", "WEB-DL")
	w.site.names = []string{name, "Something.Else.S01E01.1080p.WEB-DL-GRP"}
	w.must(w.rss(w.ctx))
	if len(w.site.asked) != 0 {
		t.Fatal("asked although it's off")
	}
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.must(w.rss(w.ctx))
	w.same("downloads", w.downloads(), name+" downloading")
	if n := len(w.site.asked); n != 1 || w.site.asked[0].Get("q") != "" {
		t.Errorf("asked %v", w.site.asked)
	}
	// Known ones aren't judged again, and a gap is caught up on.
	n := len(w.verdicts())
	fresh := []string{rel("S01E02", "WEB-DL")}
	for i := range 150 {
		fresh = append(fresh, fmt.Sprintf("Filler.%d.S01E01.1080p.WEB-DL-GRP", i))
	}
	fresh = append(fresh, rel("S01E01", "WEB-DL"))
	w.site.names, w.site.asked = append(fresh, w.site.names...), nil
	w.must(w.rss(w.ctx))
	if len(w.site.asked) != 2 || len(w.verdicts()) != n+2 || len(w.downloads()) != 3 {
		t.Errorf("asked %d times, %q, %q", len(w.site.asked), w.verdicts(), w.downloads())
	}
}

// What isn't tracked is left alone.
func TestRSSOnlyTracked(t *testing.T) {
	w := newWorld(t)
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.must(w.lib.SetEpisodesTracked(w.ctx, w.show.ID, []uuid.UUID{w.eps[2].ID}, false))
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.must(w.rss(w.ctx))
	if len(w.downloads()) != 0 {
		t.Error(w.downloads())
	}
	w.has("decisions", w.verdicts(), "None of its episodes are monitored")
}

func TestMissing(t *testing.T) {
	w := newWorld(t)
	queued := func() (n int) {
		w.must(w.db.Bun.NewRaw("SELECT count(*) FROM searches").Scan(w.ctx, &n))
		return n
	}
	w.must(w.missing(w.ctx))
	if queued() != 0 {
		t.Fatal("queued although it's off")
	}
	w.must(w.store.SetAutomatic(w.ctx, true))
	full := w.title(metadata.LibraryMovies, "Full", metadata.ID{Provider: metadata.IMDb, Value: "tt1"})
	w.file(full, "Full.2015.1080p.WEB-DL-GRP")
	w.title(metadata.LibraryMovies, "Lacking", metadata.ID{Provider: metadata.IMDb, Value: "tt2"})
	w.must(w.indexers.Store().SetPaused(w.ctx, w.ix.ID, true))
	w.must(w.missing(w.ctx))
	if queued() != 0 {
		t.Error("queued without an indexer to ask")
	}
	w.must(w.indexers.Store().SetPaused(w.ctx, w.ix.ID, false))
	w.must(w.missing(w.ctx))
	if n := queued(); n != 2 {
		t.Errorf("%d queued, want the show and one movie", n)
	}
	w.must(w.missing(w.ctx))
	if n := queued(); n != 2 {
		t.Errorf("%d queued an hour later", n)
	}
	w.now = w.now.Add(25 * time.Hour)
	w.exec("UPDATE searches SET state = 'done', summary = 'x', finished_at = now()")
	w.exec("UPDATE titles SET added_at = ? WHERE name = 'Lacking'", w.now.AddDate(0, -1, 0))
	w.must(w.missing(w.ctx))
	if n := queued(); n != 3 {
		t.Errorf("%d queued a day later, want one more for the new episodes", n)
	}
}

func TestStartAndSweep(t *testing.T) {
	w := newWorld(t)
	a, err := w.Start(w.ctx, Ask{Title: w.show.ID})
	w.must(err)
	b, err := w.Start(w.ctx, Ask{Title: w.show.ID})
	w.must(err)
	one := 1
	c, err := w.Start(w.ctx, Ask{Title: w.show.ID, Season: &one})
	w.must(err)
	if a != b || a == c {
		t.Error("the same search twice, or two as one", a, b, c)
	}
	if _, err := w.Start(w.ctx, Ask{Title: uuid.New()}); !errors.Is(err, library.ErrNoTitle) {
		t.Error(err)
	}
	w.now = w.now.Add(25 * time.Hour)
	w.must(w.store.sweep(w.ctx))
	if q, err := w.store.Get(w.ctx, a); err != nil || q.State != Failed || q.Summary == "" {
		t.Errorf("%+v %v", q, err)
	}
	w.now = w.now.Add(30 * 24 * time.Hour)
	w.must(w.store.sweep(w.ctx))
	if _, err := w.store.Get(w.ctx, a); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if on, err := w.store.Automatic(w.ctx); on || err != nil {
		t.Error(on, err)
	}
}

func TestCutOff(t *testing.T) {
	w := newWorld(t)
	w.exec("INSERT INTO downloads (id, title_id, title_name, library, release_name, protocol, indexer, state, created_at) VALUES (?, ?, 'x', 'tv', 'R', 'usenet', 'Site', 'sending', ?)",
		db.NewID(), w.show.ID, w.now.Add(-11*time.Minute))
	w.must(w.waiting(w.ctx))
	w.same("downloads", w.downloads(), "R unclear")
}

// The client stays down: one decision says so, however often it's tried.
func TestWaitingIsSaidOnce(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	down := func() {
		w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = ?", w.now.Add(5*time.Minute))
	}
	down()
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	for range 3 {
		w.now = w.now.Add(9 * 24 * time.Hour)
		down()
		w.must(w.waiting(w.ctx))
	}
	if v := w.verdicts(); len(v) != 1 || w.waits() != 1 {
		t.Errorf("%d wait, %q", w.waits(), v)
	}
	w.now = w.now.Add(time.Hour)
	w.exec("UPDATE download_clients SET retry_at = now() - interval '1 minute'")
	w.must(w.waiting(w.ctx))
	w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
}

// What Curator queued by itself is dropped when the user no longer wants it,
// and what the user asked for isn't.
func TestWaitingAndTheUsersWishes(t *testing.T) {
	for name, x := range map[string]struct {
		asked  bool
		change func(w *world)
		reason string // "": it's taken
	}{
		"nothing changed":      {false, func(*world) {}, ""},
		"automatic off":        {false, func(w *world) { w.must(w.store.SetAutomatic(w.ctx, false)) }, "Automatic searching was turned off"},
		"title untracked":      {false, func(w *world) { w.exec("UPDATE titles SET tracked = false") }, "Dark Matter isn't monitored any more"},
		"episode untracked":    {false, func(w *world) { w.exec("UPDATE episodes SET tracked = false") }, "Nothing it has is needed"},
		"asked, automatic off": {true, func(w *world) { w.must(w.store.SetAutomatic(w.ctx, false)) }, ""},
		"asked, title untracked": {true, func(w *world) {
			w.exec("UPDATE titles SET tracked = false")
			w.exec("UPDATE episodes SET tracked = false")
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.site.names = []string{rel("S01E03", "WEB-DL")}
			w.must(w.store.SetAutomatic(w.ctx, true))
			w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = ?", w.now.Add(5*time.Minute))
			if x.asked {
				w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
			} else {
				w.must(w.rss(w.ctx))
			}
			if w.waits() != 1 {
				t.Fatal(w.waits(), w.verdicts())
			}
			x.change(w)
			w.now = w.now.Add(time.Hour)
			w.exec("UPDATE download_clients SET retry_at = now() - interval '1 minute'")
			w.must(w.waiting(w.ctx))
			if x.reason == "" {
				w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
				return
			}
			if len(w.downloads()) != 0 || w.waits() != 0 {
				t.Errorf("%q, %d wait", w.downloads(), w.waits())
			}
			w.has("decisions", w.verdicts(), x.reason)
		})
	}
}

// An RSS check that breaks off reads the same stretch again.
func TestRSSBrokenOff(t *testing.T) {
	w := newWorld(t)
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.site.names = []string{"Old.S01E01.1080p.WEB-DL-GRP"}
	w.must(w.rss(w.ctx))
	fresh := []string{rel("S01E02", "WEB-DL")}
	for i := range 120 {
		fresh = append(fresh, fmt.Sprintf("Filler.%d.S01E01.1080p.WEB-DL-GRP", i))
	}
	w.site.names = append(append(fresh, rel("S01E03", "WEB-DL")), w.site.names...)
	w.site.mu.Lock()
	w.site.failAt = "100"
	w.site.mu.Unlock()
	w.must(w.rss(w.ctx))
	w.same("downloads", w.downloads(), rel("S01E02", "WEB-DL")+" downloading")
	w.site.mu.Lock()
	w.site.failAt = ""
	w.site.mu.Unlock()
	w.exec("UPDATE indexers SET failures = 0, fail_kind = '', fail_reason = '', retry_at = NULL")
	w.must(w.rss(w.ctx))
	w.same("downloads", w.downloads(), rel("S01E02", "WEB-DL")+" downloading", rel("S01E03", "WEB-DL")+" downloading")
}

// A search an indexer can't do leaves the others it can.
func TestIndexerCannot(t *testing.T) {
	w := newWorld(t)
	w.site.cannot = func(q url.Values) bool { return q.Get("tvdbid") != "" }
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
	if q.Report.Indexers[0].Problem == "" {
		t.Error("the report doesn't say what didn't work")
	}
}

func TestSearchReadsOn(t *testing.T) {
	w := newWorld(t)
	for i := range 130 {
		w.site.names = append(w.site.names, fmt.Sprintf("Filler.%d.S01E01.1080p.WEB-DL-GRP", i))
	}
	w.site.names = append(w.site.names, rel("S01E03", "WEB-DL"))
	one := 1
	q := w.ask(Ask{Title: w.show.ID, Season: &one, Choose: true})
	offers, err := w.store.Offers(w.ctx, q.ID)
	w.must(err)
	if len(offers) != 1 || q.Report.Found != 131 || q.Report.Others != 130 {
		t.Errorf("%d offers, %+v", len(offers), q.Report)
	}
	// By ID and by name, two pages each, and not episode by episode.
	if len(w.site.asked) != 4 {
		t.Errorf("asked %v", w.site.asked)
	}
}

func TestManyFailures(t *testing.T) {
	w := newWorld(t)
	w.sab.refuse[""] = true
	for i := range 14 {
		w.site.names = append(w.site.names, fmt.Sprintf("Dark.Matter.S01E03.1080p.WEB-DL-G%02d", i))
	}
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	if n := len(w.sent()); n != maxFailures {
		t.Errorf("sent %d", n)
	}
	w.has("decisions", w.verdicts(), "10 others failed before it")
}

// Once a release is being sent, stopping Curator doesn't lose the answer.
func TestStoppedWhileSending(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	id, err := w.Start(w.ctx, Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.must(err)
	ctx, stop := context.WithCancel(w.ctx)
	w.sab.onAdd = stop
	_ = w.run(ctx, id)
	w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
}

// At an indexer's limit a release waits rather than being given up.
func TestIndexerLimits(t *testing.T) {
	t.Run("the user's", func(t *testing.T) {
		w := newWorld(t)
		s := w.ix.Settings
		s.GrabLimit = 1
		w.must(w.indexers.Store().Update(w.ctx, w.ix.ID, indexer.Change{Settings: s}))
		w.site.names = []string{rel("S01E02", "WEB-DL"), rel("S01E03", "WEB-DL")}
		q := w.ask(Ask{Title: w.show.ID})
		if len(w.downloads()) != 1 || w.waits() != 1 || len(q.Report.Problems) != 1 {
			t.Errorf("%q, %d wait, %+v", w.downloads(), w.waits(), q.Report)
		}
	})
	t.Run("the indexer's", func(t *testing.T) {
		w := newWorld(t)
		w.site.names = []string{rel("S01E03", "WEB-DL")}
		w.site.gone[rel("S01E03", "WEB-DL")] = 429
		w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
		if len(w.downloads()) != 0 || w.waits() != 1 {
			t.Errorf("%q, %d wait, %q", w.downloads(), w.waits(), w.verdicts())
		}
	})
}

func TestMinSeeders(t *testing.T) {
	w := newWorld(t)
	rules, err := w.decisions.Open(w.ctx, w.show.ID)
	w.must(err)
	w.ix.Settings.MinSeeders = 3
	for seeders, want := range map[int]decision.Verdict{2: decision.NotNeeded, 3: decision.Grabbed} {
		h := hit{indexer.Result{Name: rel("S01E03", "WEB-DL"), Seeders: &seeders}, indexer.Listed{Indexer: w.ix}}
		c, ours, err := h.candidate(w.ctx, rules, nil)
		if err != nil || !ours || c.Verdict != want {
			t.Errorf("%d seeders: %s %q %v", seeders, c.Verdict, c.Reason, err)
		}
	}
}

// Only the libraries an indexer is for, and only this title's own releases.
func TestRSSLeavesOut(t *testing.T) {
	w := newWorld(t)
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.site.names = []string{"Dark.Matter.1999.S01E03.1080p.WEB-DL-GRP"}
	w.must(w.rss(w.ctx))
	s := w.ix.Settings
	s.Libraries = []metadata.Library{metadata.LibraryAnime}
	w.must(w.indexers.Store().Update(w.ctx, w.ix.ID, indexer.Change{Settings: s}))
	w.site.names = append([]string{rel("S01E03", "WEB-DL")}, w.site.names...)
	w.must(w.rss(w.ctx))
	if v := w.verdicts(); len(v) != 0 || len(w.site.asked) != 2 {
		t.Errorf("%q, asked %d times", v, len(w.site.asked))
	}
}

func TestLastAttempt(t *testing.T) {
	w := newWorld(t)
	id, err := w.Start(w.ctx, Ask{Title: w.show.ID})
	w.must(err)
	w.exec("ALTER TABLE quality_profiles RENAME TO broken")
	payload, err := json.Marshal(runPayload{id})
	w.must(err)
	for _, x := range []struct {
		attempt int
		want    State
	}{{1, Running}, {3, Failed}} {
		if err := w.runJob(w.ctx, &jobs.Job{Payload: payload, Attempt: x.attempt, MaxAttempts: 3}); err == nil {
			t.Error("no error")
		}
		if q, err := w.store.Get(w.ctx, id); err != nil || q.State != x.want {
			t.Errorf("attempt %d: %s %q %v", x.attempt, q.State, q.Summary, err)
		}
	}
}

// Without a profile nothing can be judged, so nothing waits either.
func TestWaitingWithoutProfile(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = ?", w.now.Add(5*time.Minute))
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	w.exec("DELETE FROM library_profiles")
	w.now = w.now.Add(time.Hour)
	w.must(w.waiting(w.ctx))
	if w.waits() != 0 || len(w.downloads()) != 0 {
		t.Error(w.waits(), w.downloads())
	}
}

// Two indexers may have a release of one name that isn't the same: each offer
// keeps its own decision.
func TestWaitingKeepsItsOwnDecision(t *testing.T) {
	w := newWorld(t)
	rules, err := w.decisions.Open(w.ctx, w.show.ID)
	w.must(err)
	var cs []candidate
	for _, size := range []int64{1 << 30, 3 << 30} {
		d, err := rules.Judge(w.ctx, decision.Release{Name: rel("S01E03", "WEB-DL"), Size: size, Protocol: profile.Usenet, Indexer: "Site"}, nil)
		w.must(err)
		cs = append(cs, candidate{Decision: d.Postpone("later", w.now), indexer: w.ix.ID, key: releaseKey(fmt.Sprint(size)), link: w.site.URL})
	}
	w.must(w.store.keep(w.ctx, nil, w.show.ID, cs[:1]))
	w.must(w.store.keep(w.ctx, nil, w.show.ID, cs[1:]))
	offers, err := w.store.waitingOffers(w.ctx, w.show.ID)
	w.must(err)
	var sizes []int64
	for _, o := range offers {
		c, err := w.store.candidate(w.ctx, o)
		w.must(err)
		sizes = append(sizes, c.Release.Size)
	}
	if !slices.Equal(sizes, []int64{1 << 30, 3 << 30}) {
		t.Errorf("sizes %v", sizes)
	}
}

// The user may change their mind while a search is queued or running.
func TestAutomaticIsCheckedAgain(t *testing.T) {
	off := func(w *world) { w.must(w.store.SetAutomatic(w.ctx, false)) }
	untrack := func(w *world) { w.exec("UPDATE titles SET tracked = false") }
	for name, x := range map[string]struct {
		change func(*world)
		reason string
	}{"off": {off, "Automatic searching was turned off"}, "untracked": {untrack, "Dark Matter isn't monitored any more"}} {
		t.Run(name+", queued", func(t *testing.T) {
			w := newWorld(t)
			w.must(w.store.SetAutomatic(w.ctx, true))
			w.site.names = []string{rel("S01E03", "WEB-DL")}
			id, err := w.store.start(w.ctx, Search{TitleID: w.show.ID, Trigger: Missing})
			w.must(err)
			x.change(w)
			w.must(w.run(w.ctx, id))
			q, err := w.store.Get(w.ctx, id)
			w.must(err)
			if len(w.site.asked) != 0 || q.State != Done || q.Summary != x.reason {
				t.Errorf("asked %v, %s %q", w.site.asked, q.State, q.Summary)
			}
		})
		t.Run(name+", RSS running", func(t *testing.T) {
			w := newWorld(t)
			w.must(w.store.SetAutomatic(w.ctx, true))
			w.site.names = []string{rel("S01E02", "WEB-DL"), rel("S01E03", "WEB-DL")}
			w.sab.onAdd = func() { x.change(w) } // after the first one
			w.must(w.rss(w.ctx))
			w.same("downloads", w.downloads(), rel("S01E02", "WEB-DL")+" downloading")
			w.has("decisions", w.verdicts(), "S01E03.1080p.WEB-DL-GRP not_needed: "+x.reason)
		})
	}
	t.Run("asked for", func(t *testing.T) {
		w := newWorld(t)
		untrack(w)
		w.site.names = []string{rel("S01E03", "WEB-DL")}
		w.ask(Ask{Title: w.show.ID})
		w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
	})
}

// A release the user asked for stays so when a regular search meets it too.
func TestAskedStaysAsked(t *testing.T) {
	w := newWorld(t)
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.exec("UPDATE download_clients SET failures = 1, fail_kind = 'unavailable', fail_reason = 'no answer', retry_at = ?", w.now.Add(5*time.Minute))
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	id, err := w.store.start(w.ctx, Search{TitleID: w.show.ID, Trigger: Missing})
	w.must(err)
	w.must(w.run(w.ctx, id))
	w.must(w.store.SetAutomatic(w.ctx, false))
	w.now = w.now.Add(time.Hour)
	w.exec("UPDATE download_clients SET retry_at = now() - interval '1 minute'")
	w.must(w.waiting(w.ctx))
	w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" downloading")
}

func TestStoreGuards(t *testing.T) {
	w := newWorld(t)
	rules, err := w.decisions.Open(w.ctx, w.show.ID)
	w.must(err)
	d, err := rules.Judge(w.ctx, decision.Release{Name: rel("S01E03", "WEB-DL"), Protocol: profile.Usenet, Indexer: "Site"}, nil)
	w.must(err)
	c := candidate{Decision: d, indexer: w.ix.ID}
	first, err := w.store.claim(w.ctx, c)
	w.must(err)
	var by *Taken
	if _, err := w.store.claim(w.ctx, c); !errors.As(err, &by) {
		t.Errorf("claimed twice: %v", err)
	}
	// What ended while it was being sent stays so.
	w.exec("UPDATE downloads SET state = 'removed', reason = 'x' WHERE id = ?", first.ID)
	first.State, first.ItemID = Downloading, "x"
	w.must(w.store.settle(w.ctx, first))
	w.same("downloads", w.downloads(), rel("S01E03", "WEB-DL")+" removed")
	// The first result of a search stands.
	id, err := w.Start(w.ctx, Ask{Title: w.show.ID})
	w.must(err)
	w.must(w.store.finish(w.ctx, id, Done, "one", Report{}))
	w.must(w.store.finish(w.ctx, id, Failed, "two", Report{}))
	if q, err := w.store.Get(w.ctx, id); err != nil || q.Summary != "one" {
		t.Error(q, err)
	}
}

func TestOverdueOnlyWanted(t *testing.T) {
	for name, change := range map[string]string{
		"title":   "UPDATE titles SET tracked = false",
		"episode": "UPDATE episodes SET tracked = false",
		"aired":   "UPDATE episodes SET aired = aired + interval '1 year'",
	} {
		w := newWorld(t)
		if got, err := w.store.overdue(w.ctx, 5); err != nil || len(got) != 1 {
			t.Fatal(got, err)
		}
		w.exec(change)
		if got, err := w.store.overdue(w.ctx, 5); err != nil || len(got) != 0 {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

// A client that can't take it costs no download at the indexer.
func TestClientNotReady(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.sab.mu.Lock()
	w.sab.noCategories = true
	w.sab.mu.Unlock()
	q := w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	if len(w.site.fetched) != 0 || len(w.downloads()) != 0 || w.waits() != 1 || !strings.Contains(q.Summary, `no category "curator-tv"`) {
		t.Errorf("fetched %q, %q, %d wait, %q", w.site.fetched, w.downloads(), w.waits(), q.Summary)
	}
}

// Until its files are in the library, a download has its episodes.
func TestHoldsUntilImported(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	ask := Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}}
	w.ask(ask)
	w.sent()
	for _, s := range []DownloadState{Seeding, Importing, Blocked} {
		w.exec("UPDATE downloads SET state = ?, reason = 'why'", s)
		want := "on its way"
		if s == Blocked {
			want = "needs you: why"
		}
		if q := w.ask(ask); !strings.Contains(q.Summary, want) || len(w.sent()) != 0 {
			t.Errorf("%s: %q", s, q.Summary)
		}
	}
}

// Curator itself is at work while it sends or imports, and must finish.
func TestForgetOnlyWaiting(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	ds, err := w.store.Downloads(w.ctx, w.show.ID, 5)
	w.must(err)
	for state, ok := range map[DownloadState]bool{Downloading: true, Unclear: true, Seeding: true, Blocked: true,
		Sending: false, Importing: false, Imported: false, DownloadFailed: false} {
		w.exec("UPDATE downloads SET state = ?, reason = 'why'", state)
		if err := w.store.Forget(w.ctx, ds[0].ID); ok && err != nil || !ok && !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", state, err)
		}
	}
}

// A hardlinked download that still seeds is in the library already: it keeps
// nothing from being upgraded, and stopping to follow it doesn't undo that.
func TestInLibraryHoldsNothing(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	ask := Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}}
	w.ask(ask)
	w.exec("UPDATE downloads SET state = 'seeding', in_library = true")
	if q := w.ask(ask); strings.Contains(q.Summary, "on its way") {
		t.Errorf("%q", q.Summary)
	}
	ds, err := w.store.Downloads(w.ctx, w.show.ID, 5)
	w.must(err)
	first := ds[len(ds)-1]
	w.must(w.store.Forget(w.ctx, first.ID))
	if d, err := w.store.Download(w.ctx, first.ID); err != nil || d.State != Imported || d.Reason != "" {
		t.Errorf("%s %q %v", d.State, d.Reason, err)
	}
}

// After a failed download the next best release is looked for, if the user
// wants Curator to search by itself.
func TestAfterFailure(t *testing.T) {
	w := newWorld(t)
	w.site.names = []string{rel("S01E03", "WEB-DL")}
	w.ask(Ask{Title: w.show.ID, Episodes: []uuid.UUID{w.eps[2].ID}})
	ds, err := w.store.Downloads(w.ctx, w.show.ID, 5)
	w.must(err)
	queued := func(want int) {
		t.Helper()
		var n int
		w.must(w.db.Bun.NewRaw("SELECT count(*) FROM searches WHERE state = 'queued' AND trigger = 'missing' AND want = ?::jsonb", `["`+w.eps[2].ID.String()+`"]`).Scan(w.ctx, &n))
		if n != want {
			t.Errorf("%d searches, want %d", n, want)
		}
	}
	w.must(w.AfterFailure(w.ctx, ds[0]))
	queued(0)
	w.must(w.store.SetAutomatic(w.ctx, true))
	w.must(w.AfterFailure(w.ctx, ds[0]))
	queued(1)
	ds[0].TitleID = nil
	w.must(w.AfterFailure(w.ctx, ds[0]))
	queued(1)
}
