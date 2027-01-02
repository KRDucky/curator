package metadata

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata/provider"
	"github.com/KRDucky/curator/internal/secrets"
)

// --- fakes ---

var errDown = errors.New("HTTP 503: the provider had an error")

type fakeKeys struct {
	mu  sync.Mutex
	set map[secrets.Name]bool
}

func (k *fakeKeys) Status(_ context.Context, n secrets.Name) (secrets.Source, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.set[n] {
		return secrets.Stored, nil
	}
	return secrets.NotSet, nil
}

func (k *fakeKeys) toggle(n secrets.Name, on bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.set[n] = on
}

// calls counts calls per method and makes a provider fail on demand.
type calls struct {
	mu   sync.Mutex
	n    map[string]int
	args map[string][]string
	down bool
}

func (c *calls) hit(name string, args ...any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n, c.args = map[string]int{}, map[string][]string{}
	}
	c.n[name]++
	c.args[name] = append(c.args[name], fmt.Sprint(args...))
	if c.down {
		return errDown
	}
	return nil
}

func (c *calls) count(name string) int { c.mu.Lock(); defer c.mu.Unlock(); return c.n[name] }
func (c *calls) setDown(d bool)        { c.mu.Lock(); defer c.mu.Unlock(); c.down = d }

type fakeTMDB struct {
	calls
	titles  map[string]Title // "series:1399", "movie:11"
	search  []SearchResult
	find    []SearchResult
	seasons map[int]Season
	groups  map[string][]Season
	changed map[Kind][]string
}

func (f *fakeTMDB) Language() string { return "en-US" }
func (f *fakeTMDB) SearchKind(_ context.Context, kind Kind, q string, year int) ([]SearchResult, error) {
	if err := f.hit("search", kind, q, year); err != nil {
		return nil, fmt.Errorf("TMDB GET /search: %w", err)
	}
	return f.search, nil
}
func (f *fakeTMDB) FindIMDb(_ context.Context, id string) ([]SearchResult, error) {
	if err := f.hit("find", id); err != nil {
		return nil, err
	}
	return f.find, nil
}
func (f *fakeTMDB) get(kind Kind, id string) (*Title, error) {
	if err := f.hit(string(kind), id); err != nil {
		return nil, err
	}
	t, ok := f.titles[string(kind)+":"+id]
	if !ok {
		return nil, &provider.Error{Provider: "TMDB", Kind: provider.NotFound, Method: "GET", Path: "/3/" + string(kind) + "/" + id, Status: 404, Detail: "not found"}
	}
	return &t, nil
}
func (f *fakeTMDB) Series(_ context.Context, id string) (*Title, error) { return f.get(Series, id) }
func (f *fakeTMDB) Movie(_ context.Context, id string) (*Title, error)  { return f.get(Movie, id) }
func (f *fakeTMDB) Season(_ context.Context, id string, n int) (*Season, error) {
	if err := f.hit("season", id, n); err != nil {
		return nil, err
	}
	s := f.seasons[n]
	return &s, nil
}
func (f *fakeTMDB) EpisodeGroup(_ context.Context, g string) (Ordering, []Season, error) {
	if err := f.hit("group", g); err != nil {
		return Ordering{}, nil, err
	}
	return Ordering{ID: g}, f.groups[g], nil
}
func (f *fakeTMDB) Changes(_ context.Context, kind Kind, start, end time.Time) ([]string, error) {
	if err := f.hit("changes", kind, start.Unix(), end.Unix()); err != nil {
		return nil, err
	}
	return f.changed[kind], nil
}

type fakeTVDB struct {
	calls
	titles  map[string]Title
	search  []SearchResult
	find    []SearchResult
	seasons map[string][]Season // by season type
	updated map[Kind][]string
}

func (f *fakeTVDB) SearchKind(_ context.Context, kind Kind, q string, year int, lang string) ([]SearchResult, error) {
	if err := f.hit("search", kind, q, year, lang); err != nil {
		return nil, fmt.Errorf("TVDB search: %w", err)
	}
	return f.search, nil
}
func (f *fakeTVDB) FindByRemoteID(_ context.Context, id string) ([]SearchResult, error) {
	if err := f.hit("find", id); err != nil {
		return nil, err
	}
	return f.find, nil
}
func (f *fakeTVDB) get(kind Kind, id string) (*Title, error) {
	if err := f.hit(string(kind), id); err != nil {
		return nil, err
	}
	t, ok := f.titles[string(kind)+":"+id]
	if !ok {
		return nil, &provider.Error{Provider: "TVDB", Kind: provider.NotFound, Method: "GET", Path: "/v4/" + string(kind) + "/" + id, Status: 404, Detail: "not found"}
	}
	return &t, nil
}
func (f *fakeTVDB) Series(_ context.Context, id, _ string) (*Title, error) { return f.get(Series, id) }
func (f *fakeTVDB) Movie(_ context.Context, id, _ string) (*Title, error)  { return f.get(Movie, id) }
func (f *fakeTVDB) Episodes(_ context.Context, id, st, lang string) ([]Season, error) {
	if err := f.hit("episodes", id, st, lang); err != nil {
		return nil, err
	}
	return f.seasons[st], nil
}
func (f *fakeTVDB) Updated(_ context.Context, kind Kind, since time.Time) ([]string, error) {
	if err := f.hit("updated", kind, since.Unix()); err != nil {
		return nil, err
	}
	return f.updated[kind], nil
}

type fakeAniList struct {
	calls
	titles map[string]Title
	search []SearchResult
}

func (f *fakeAniList) SearchKind(_ context.Context, kind Kind, q string) ([]SearchResult, error) {
	if err := f.hit("search", kind, q); err != nil {
		return nil, err
	}
	return f.search, nil
}
func (f *fakeAniList) Title(_ context.Context, id string) (Title, error) {
	if err := f.hit("title", id); err != nil {
		return Title{}, err
	}
	t, ok := f.titles[id]
	if !ok {
		return Title{}, errors.New("AniList: not found")
	}
	return t, nil
}

type fakeAnime struct {
	ids  map[ID][]ID
	none string
}

func (f *fakeAnime) OtherIDs(_ Kind, id ID) ([]ID, string) {
	if f.none != "" {
		return nil, f.none
	}
	return f.ids[id], ""
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	svc   *Service
	store *Store
	db    *db.DB
	keys  *fakeKeys
	tm    *fakeTMDB
	tv    *fakeTVDB
	al    *fakeAniList
	anime *fakeAnime
	clock *testClock
}

func got(p Provider, v string) ID { return ID{Provider: p, Value: v} }

func newEnv(t *testing.T) *env {
	t.Helper()
	d := dbtest.Migrated(t)
	e := &env{
		db:    d,
		store: NewStore(d),
		keys:  &fakeKeys{set: map[secrets.Name]bool{secrets.TMDBAPIKey: true, secrets.TVDBAPIKey: true}},
		clock: &testClock{t: time.Now().UTC().Truncate(time.Second)},
		anime: &fakeAnime{ids: map[ID][]ID{}},
		tm: &fakeTMDB{
			titles: map[string]Title{
				"series:1399": {Kind: Series, Source: TMDB, SourceID: "1399", Name: "Game of Thrones", Year: 2011,
					IDs:       []ID{got(TMDB, "1399"), got(TVDB, "121361"), got(IMDb, "tt0944947")},
					Seasons:   []Season{{Number: 0}, {Number: 1}},
					Orderings: []Ordering{{ID: "5eb0", Type: OrderDVD}},
					Artwork:   []Artwork{{Type: ArtBackground, URL: "https://b"}, {Type: ArtPoster, URL: "https://p"}}},
				"movie:11": {Kind: Movie, Source: TMDB, SourceID: "11", Name: "Star Wars", IDs: []ID{got(TMDB, "11"), got(IMDb, "tt0076759")}},
			},
			search:  []SearchResult{{Kind: Series, ID: got(TMDB, "1399"), Name: "Game of Thrones"}, {Kind: Movie, ID: got(TMDB, "11"), Name: "wrong kind"}},
			find:    []SearchResult{{Kind: Series, ID: got(TMDB, "1399"), Name: "Game of Thrones"}, {Kind: Movie, ID: got(TMDB, "99"), Name: "a film"}},
			seasons: map[int]Season{0: {Number: 0, Episodes: []Episode{{Season: 0, Number: 1}}}, 1: {Number: 1, Episodes: []Episode{{Season: 1, Number: 1}, {Season: 1, Number: 2}}}},
			groups:  map[string][]Season{"5eb0": {{Number: 1, Name: "DVD 1"}}},
			changed: map[Kind][]string{},
		},
		tv: &fakeTVDB{
			titles: map[string]Title{
				"series:121361": {Kind: Series, Source: TVDB, SourceID: "121361", Name: "Game of Thrones", IDs: []ID{got(TVDB, "121361"), got(IMDb, "tt0944947")}},
				"series:72025":  {Kind: Series, Source: TVDB, SourceID: "72025", Name: "Crest of the Stars", IDs: []ID{got(TVDB, "72025")}},
			},
			search:  []SearchResult{{Kind: Series, ID: got(TVDB, "121361"), Name: "Game of Thrones"}},
			find:    []SearchResult{{Kind: Series, ID: got(TVDB, "121361"), Name: "Game of Thrones"}},
			seasons: map[string][]Season{"default": {{Number: 1}}, "absolute": {{Number: 1, Name: "abs"}}},
			updated: map[Kind][]string{},
		},
		al: &fakeAniList{
			titles: map[string]Title{
				"290": {Kind: Series, Source: AniList, SourceID: "290", Name: "Crest of the Stars", IDs: []ID{got(AniList, "290"), got(MAL, "290")}},
				"199": {Kind: Movie, Source: AniList, SourceID: "199", Name: "Spirited Away", IDs: []ID{got(AniList, "199")}},
			},
			search: []SearchResult{
				{Kind: Series, ID: got(AniList, "290"), Name: "Crest of the Stars", Year: 1999},
				{Kind: Series, ID: got(AniList, "291"), Name: "Crest of the Stars special", Year: 2000},
				{Kind: Series, ID: got(AniList, "292"), Name: "no year"},
			},
		},
	}
	svc, err := NewService(ServiceConfig{Store: e.store, Keys: e.keys, TMDB: e.tm, TVDB: e.tv, AniList: e.al, Anime: e.anime, Now: e.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	return e
}

func skipped(sk []Skip) []Provider {
	var out []Provider
	for _, s := range sk {
		out = append(out, s.Provider)
	}
	return out
}

func resultIDs(rs []SearchResult) []ID {
	var out []ID
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

// --- priority ---

func TestPriority(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	pr, notes, err := s.Priority(ctx)
	if err != nil || len(notes) != 0 || !slices.Equal(pr[LibraryAnime], []Provider{AniList, TVDB, TMDB}) ||
		!slices.Equal(pr[LibraryTV], []Provider{TVDB, TMDB}) || !slices.Equal(pr[LibraryMovies], []Provider{TMDB}) ||
		!slices.Equal(pr[LibraryAnimeMovies], []Provider{AniList, TMDB}) {
		t.Fatalf("defaults = %v %v %v", pr, notes, err)
	}

	for _, tc := range []struct {
		pr   Priority
		want string
	}{
		{Priority{LibraryTV: {TMDB, "trakt"}}, `"trakt" isn't a provider`},
		{Priority{LibraryTV: {TMDB, TMDB}}, "TMDB is listed twice"},
		{Priority{LibraryTV: {AniList}}, "AniList has anime only"},
		{Priority{LibraryMovies: {AniList, TMDB}}, "AniList has anime only"},
		{Priority{"music": {TMDB}}, `"music" isn't a library`},
		{Priority{LibraryAnime: {}}, "at least one provider"},
	} {
		if err := s.SetPriority(ctx, tc.pr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("SetPriority(%v) = %v, want %q", tc.pr, err, tc.want)
		}
	}

	if err := s.SetPriority(ctx, Priority{LibraryTV: {TMDB, TVDB}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPriority(ctx, Priority{LibraryAnime: {TMDB, AniList}}); err != nil {
		t.Fatal(err)
	}
	pr, _, _ = s.Priority(ctx)
	if !slices.Equal(pr[LibraryTV], []Provider{TMDB, TVDB}) || !slices.Equal(pr[LibraryAnime], []Provider{TMDB, AniList}) ||
		!slices.Equal(pr[LibraryMovies], []Provider{TMDB}) {
		t.Errorf("stored = %v", pr)
	}

	// A stored order that no longer checks out is ignored with a note.
	if err := putSetting(ctx, s.db, SettingPriority, map[string][]string{"tv": {"tvmaze"}, "movies": {"tvdb", "tmdb"}}); err != nil {
		t.Fatal(err)
	}
	pr, notes, err = s.Priority(ctx)
	if err != nil || !slices.Equal(pr[LibraryTV], []Provider{TVDB, TMDB}) || !slices.Equal(pr[LibraryMovies], []Provider{TVDB, TMDB}) ||
		len(notes) != 1 || !strings.Contains(notes[0], "tvmaze") {
		t.Errorf("with a bad stored value: %v %q %v", pr, notes, err)
	}
}

// --- search ---

func TestSearchOrderAndSkipReasons(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.keys.toggle(secrets.TMDBAPIKey, false)
	e.tv.setDown(true)

	out, err := e.svc.Search(ctx, LibraryAnime, "Crest of the Stars", 1999)
	if err != nil {
		t.Fatal(err)
	}
	// AniList answered (the 2000 hit filtered out by year, the yearless one kept).
	if !slices.Equal(resultIDs(out.Results), []ID{got(AniList, "290"), got(AniList, "292")}) {
		t.Errorf("results = %v", resultIDs(out.Results))
	}
	if !slices.Equal(skipped(out.Skipped), []Provider{TVDB, TMDB}) {
		t.Fatalf("skipped = %+v", out.Skipped)
	}
	if r := out.Skipped[0].Reason; !strings.HasPrefix(r, "TVDB search") || !strings.Contains(r, "503") {
		t.Errorf("TVDB reason = %q", r)
	}
	if r := out.Skipped[1].Reason; !strings.HasPrefix(r, "TMDB: needs a key — Settings → Provider keys") || !strings.Contains(r, "CURATOR_TMDB_API_KEY") {
		t.Errorf("TMDB reason = %q", r)
	}
	if e.tm.count("search") != 0 {
		t.Error("TMDB was asked without a key")
	}

	// With every provider up, results follow the priority order and each
	// provider's hits of the wrong kind are dropped.
	e.keys.toggle(secrets.TMDBAPIKey, true)
	e.tv.setDown(false)
	out, err = e.svc.Search(ctx, LibraryTV, "game of thrones", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resultIDs(out.Results), []ID{got(TVDB, "121361"), got(TMDB, "1399")}) || len(out.Skipped) != 0 {
		t.Errorf("tv search = %v, skipped %v", resultIDs(out.Results), out.Skipped)
	}
	if args := e.tv.args["search"]; args[len(args)-1] != "seriesgame of thrones0en" {
		t.Errorf("TVDB asked with %q", args)
	}

	// Bad input.
	for _, q := range []string{"", "   ", strings.Repeat("x", 201)} {
		if _, err := e.svc.Search(ctx, LibraryTV, q, 0); err == nil {
			t.Errorf("query %q accepted", q)
		}
	}
	if _, err := e.svc.Search(ctx, "music", "x", 0); err == nil {
		t.Error("unknown library accepted")
	}
}

func TestSearchCache(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if err := e.store.SetPriority(ctx, Priority{LibraryTV: {TMDB}}); err != nil {
		t.Fatal(err)
	}
	search := func() SearchOutcome {
		t.Helper()
		out, err := e.svc.Search(ctx, LibraryTV, "Game  of Thrones", 2011)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	search()
	// Same normalised query: served from the cache.
	if out, err := e.svc.Search(ctx, LibraryTV, "game of thrones", 2011); err != nil || len(out.Results) != 1 || e.tm.count("search") != 1 {
		t.Fatalf("cached search: %+v %v, %d calls", out, err, e.tm.count("search"))
	}
	// Another year is another search.
	if _, err := e.svc.Search(ctx, LibraryTV, "game of thrones", 2012); err != nil || e.tm.count("search") != 2 {
		t.Fatalf("year not in the key: %d calls", e.tm.count("search"))
	}

	// Stale (after 6 h) and the provider is down: the old copy, with why.
	e.clock.add(7 * time.Hour)
	e.tm.setDown(true)
	out := search()
	if len(out.Results) != 1 || len(out.Stale) != 1 || out.Stale[0].Provider != TMDB || !strings.Contains(out.Stale[0].Reason, "asking again failed") {
		t.Errorf("stale search = %+v", out)
	}
	// Stale and up: fetched again.
	e.tm.setDown(false)
	search()
	if n := e.tm.count("search"); n != 4 {
		t.Errorf("calls = %d, want 4", n)
	}
	// Expired (after 24 h) and down: nothing to serve.
	e.clock.add(25 * time.Hour)
	e.tm.setDown(true)
	out = search()
	if len(out.Results) != 0 || len(out.Skipped) != 1 || !strings.Contains(out.Skipped[0].Reason, "503") {
		t.Errorf("expired search = %+v", out)
	}
}

func TestSearchByID(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	out, err := e.svc.Search(ctx, LibraryTV, "tmdb:1399", 0)
	if err != nil || len(out.Results) != 1 || out.Results[0].ID != got(TMDB, "1399") || out.Results[0].Poster != "https://p" {
		t.Fatalf("tmdb:1399 = %+v, %v", out, err)
	}
	if item, err := e.store.Find(ctx, Series, got(IMDb, "tt0944947")); err != nil || !item.Has(got(TVDB, "121361")) {
		t.Errorf("ID query didn't store the title: %+v %v", item, err)
	}

	// IMDb ID already known: fetched through the library's first provider
	// the item has (TV: TVDB).
	out, err = e.svc.Search(ctx, LibraryTV, "tt0944947", 0)
	if err != nil || len(out.Results) != 1 || out.Results[0].ID != got(TVDB, "121361") || e.tm.count("find") != 0 {
		t.Fatalf("known IMDb = %+v, %v", out, err)
	}

	// Unknown IMDb ID: asked at each provider that can find IMDb IDs, in
	// priority order, keeping the library's kind.
	out, err = e.svc.Search(ctx, LibraryMovies, "IMDB:tt0000099", 0)
	if err != nil || !slices.Equal(resultIDs(out.Results), []ID{got(TMDB, "99")}) || e.tm.args["find"][0] != "tt0000099" {
		t.Fatalf("find = %+v, %v", out, err)
	}
	out, err = e.svc.Search(ctx, LibraryAnime, "tt0000098", 0)
	if err != nil || !slices.Equal(skipped(out.Skipped), []Provider{AniList}) || len(out.Results) != 2 {
		t.Errorf("anime find = %+v, %v", out, err)
	}

	// AniList IDs only in anime libraries; a film isn't a series.
	out, _ = e.svc.Search(ctx, LibraryTV, "anilist:290", 0)
	if len(out.Results) != 0 || len(out.Skipped) != 1 || !strings.Contains(out.Skipped[0].Reason, "anime only") {
		t.Errorf("anilist in tv = %+v", out)
	}
	out, _ = e.svc.Search(ctx, LibraryAnime, "anilist:199", 0)
	if len(out.Results) != 0 || len(out.Skipped) != 1 || !strings.Contains(out.Skipped[0].Reason, "is a movie, not a series") {
		t.Errorf("anilist film in anime = %+v", out)
	}
	out, _ = e.svc.Search(ctx, LibraryAnimeMovies, "anilist:199", 0)
	if len(out.Results) != 1 {
		t.Errorf("anilist film = %+v", out)
	}

	// A missing key is a skip with the reason.
	e.keys.toggle(secrets.TVDBAPIKey, false)
	out, _ = e.svc.Search(ctx, LibraryTV, "tvdb:72025", 0)
	if len(out.Skipped) != 1 || !strings.HasPrefix(out.Skipped[0].Reason, "TVDB: needs a key") {
		t.Errorf("tvdb without key = %+v", out)
	}

	for _, q := range []string{"tmdb:abc", "imdb:123", "tvdb:"} {
		if _, err := e.svc.Search(ctx, LibraryTV, q, 0); err == nil && q != "tvdb:" {
			t.Errorf("%q accepted", q)
		}
	}
}

// --- get ---

func TestGetCache(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := got(TMDB, "1399")

	item, title, err := e.svc.Get(ctx, Series, id)
	if err != nil || title.Name != "Game of Thrones" || !item.Has(got(TVDB, "121361")) || !item.Has(got(IMDb, "tt0944947")) {
		t.Fatalf("Get = %+v %+v %v", item, title, err)
	}
	// The cache holds Curator's Title, not the provider's JSON.
	c, err := e.store.CacheGet(ctx, CacheKey{Provider: "tmdb", Resource: "tv", Key: "1399", Language: "en-US"}, e.clock.now())
	if err != nil || !strings.Contains(string(c.Payload), `"Name": "Game of Thrones"`) && !strings.Contains(string(c.Payload), `"Name":"Game of Thrones"`) {
		t.Fatalf("cached = %s, %v", c.Payload, err)
	}
	if c.RefreshAfter.Sub(c.FetchedAt) != 7*day || c.ExpiresAt.Sub(c.FetchedAt) != 180*day {
		t.Errorf("TMDB lifetimes = %v / %v", c.RefreshAfter.Sub(c.FetchedAt), c.ExpiresAt.Sub(c.FetchedAt))
	}

	// Fresh: no call.
	if _, _, err := e.svc.Get(ctx, Series, id); err != nil || e.tm.count("series") != 1 {
		t.Fatalf("fresh Get called TMDB: %d, %v", e.tm.count("series"), err)
	}
	// Stale and up: fetched again.
	e.clock.add(8 * day)
	if _, _, err := e.svc.Get(ctx, Series, id); err != nil || e.tm.count("series") != 2 {
		t.Fatalf("stale Get: %d, %v", e.tm.count("series"), err)
	}
	// Stale and down: the stale copy.
	e.clock.add(8 * day)
	e.tm.setDown(true)
	if _, title, err := e.svc.Get(ctx, Series, id); err != nil || title.Name != "Game of Thrones" {
		t.Fatalf("served-stale Get = %+v, %v", title, err)
	}
	// Expired and down: an error, never the expired copy.
	e.clock.add(181 * day)
	if _, _, err := e.svc.Get(ctx, Series, id); !errors.Is(err, errDown) {
		t.Fatalf("expired Get = %v", err)
	}

	// Per-provider lifetimes.
	e.tm.setDown(false)
	if _, _, err := e.svc.Get(ctx, Series, got(TVDB, "121361")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Get(ctx, Series, got(AniList, "290")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		k       CacheKey
		refresh time.Duration
		expire  time.Duration
	}{
		{CacheKey{Provider: "tvdb", Resource: "series", Key: "121361", Language: "en"}, 7 * day, 365 * day},
		{CacheKey{Provider: "anilist", Resource: "media", Key: "290"}, 3 * day, 90 * day},
	} {
		c, err := e.store.CacheGet(ctx, tc.k, e.clock.now())
		if err != nil || c.RefreshAfter.Sub(c.FetchedAt) != tc.refresh || c.ExpiresAt.Sub(c.FetchedAt) != tc.expire {
			t.Errorf("%v: %+v %v", tc.k, c, err)
		}
	}

	// Providers Curator can't fetch from, and bad IDs.
	if _, _, err := e.svc.Get(ctx, Series, got(AniDB, "1")); err == nil || !strings.Contains(err.Error(), "can't be fetched from AniDB") {
		t.Errorf("AniDB Get = %v", err)
	}
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "")); err == nil {
		t.Error("empty ID accepted")
	}
}

func TestGetResolvesAnimeMappings(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.anime.ids[got(AniList, "290")] = []ID{got(AniDB, "1"), got(AniList, "290"), got(MAL, "290"), got(TVDB, "72025"), got(TMDB, "26209")}

	item, _, err := e.svc.Get(ctx, Series, got(AniList, "290"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []ID{got(AniList, "290"), got(MAL, "290"), got(AniDB, "1"), got(TVDB, "72025"), got(TMDB, "26209")} {
		if !item.Has(id) {
			t.Errorf("item lacks %s: %v", id, item.IDs)
		}
	}
	// The provider's own IDs carry its name as source; the rest the lists'.
	src := map[string]string{}
	rows, err := e.db.Bun.QueryContext(ctx, "SELECT provider, source FROM metadata_ids WHERE item_id = ?", item.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p, s string
		if err := rows.Scan(&p, &s); err != nil {
			t.Fatal(err)
		}
		src[p] = s
	}
	_ = rows.Close()
	if src["anilist"] != "anilist" || src["mal"] != "anilist" || src["anidb"] != AnimeListsSource || src["tvdb"] != AnimeListsSource {
		t.Errorf("sources = %v", src)
	}

	// The TVDB series then resolves to the same item.
	other, _, err := e.svc.Get(ctx, Series, got(TVDB, "72025"))
	if err != nil || other.ID != item.ID {
		t.Errorf("TVDB Get = %+v, %v (want item %s)", other, err, item.ID)
	}

	// With no lists stored, lookups still work, without mapped IDs.
	e.anime.none = "the anime ID lists haven't been downloaded yet"
	movie, _, err := e.svc.Get(ctx, Movie, got(AniList, "199"))
	if err != nil || len(movie.IDs) != 1 {
		t.Errorf("Get without lists = %+v, %v", movie, err)
	}
}

// A mapping list disagreeing with the provider's own IDs: the provider's
// IDs are stored, the list's conflicting ones left out with a note.
func TestGetListConflictKeepsProviderIDs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	// The lists put TMDB 1399 under a different TVDB series than TMDB says.
	e.anime.ids[got(TMDB, "1399")] = []ID{got(AniDB, "5"), got(TVDB, "999")}

	item, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399"))
	if err != nil || !item.Has(got(TVDB, "121361")) || !item.Has(got(AniDB, "5")) || item.Has(got(TVDB, "999")) {
		t.Fatalf("Get = %+v, %v", item, err)
	}
	if len(item.Notes) != 1 || !strings.Contains(item.Notes[0], "left out tvdb:999 from anime-lists") || !strings.Contains(item.Notes[0], "two tvdb IDs") {
		t.Errorf("notes = %q", item.Notes)
	}
	// A search by ID shows the note.
	out, err := e.svc.Search(ctx, LibraryTV, "tmdb:1399", 0)
	if err != nil || len(out.Results) != 1 || len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "tvdb:999") {
		t.Errorf("search = %+v, %v", out, err)
	}
}

// Real lists map some IDs to two TMDB series (tvdb:254899 → 67249 and
// 205493): neither is stored, the rest is, with a note.
func TestGetListGivesTwoIDs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.anime.ids[got(TVDB, "72025")] = []ID{got(AniDB, "1"), got(AniDB, "2"), got(TMDB, "67249"), got(TMDB, "205493")}
	item, _, err := e.svc.Get(ctx, Series, got(TVDB, "72025"))
	if err != nil {
		t.Fatal(err)
	}
	if !item.Has(got(TVDB, "72025")) || !item.Has(got(AniDB, "1")) || !item.Has(got(AniDB, "2")) || slices.ContainsFunc(item.IDs, func(id ID) bool { return id.Provider == TMDB }) {
		t.Errorf("item = %v", item.IDs)
	}
	if len(item.Notes) != 2 || !strings.Contains(item.Notes[0], "2 tmdb IDs (67249, 205493)") {
		t.Errorf("notes = %q", item.Notes)
	}
}

// A conflict among the provider's own IDs is still an error, and nothing
// is stored.
func TestGetOwnConflictWritesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.store.Resolve(ctx, Series, []ID{got(TMDB, "1399"), got(TVDB, "5")}, "manual"); err != nil {
		t.Fatal(err)
	}
	_, title, err := e.svc.Get(ctx, Series, got(TMDB, "1399"))
	var ce *ConflictError
	if !errors.As(err, &ce) || !strings.Contains(ce.Reason, "two tvdb IDs") || title.Name != "Game of Thrones" {
		t.Fatalf("Get = %+v, %v", title, err)
	}
	var n int
	if err := e.db.Bun.NewRaw("SELECT count(*) FROM metadata_ids").Scan(ctx, &n); err != nil || n != 2 {
		t.Errorf("IDs stored after a conflict: %d %v", n, err)
	}
	out, err := e.svc.Search(ctx, LibraryTV, "tmdb:1399", 0)
	if err != nil || len(out.Results) != 1 || len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "IDs disagree") {
		t.Errorf("search = %+v, %v", out, err)
	}
}

// AniList's cache key has no kind: a movie cached under anilist:199 must
// not come back as a series.
func TestGetCacheHitChecksKind(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, _, err := e.svc.Get(ctx, Movie, got(AniList, "199")); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.svc.Get(ctx, Series, got(AniList, "199"))
	if err == nil || !strings.Contains(err.Error(), "AniList 199 is a movie, not a series") {
		t.Fatalf("Get(Series) of a cached movie = %v", err)
	}
	if e.al.count("title") != 1 {
		t.Errorf("AniList calls = %d", e.al.count("title"))
	}
}

// Unlink sticks: the next Get doesn't put the ID back, says why, and
// removing the rejection lets it back.
func TestUnlinkSticks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	item, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399"))
	if err != nil || !item.Has(got(TVDB, "121361")) {
		t.Fatalf("Get = %+v, %v", item, err)
	}
	if err := e.store.Unlink(ctx, Series, got(TVDB, "121361"), ""); err != nil {
		t.Fatal(err)
	}
	e.clock.add(8 * day) // stale: fetched again
	again, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399"))
	if err != nil || again.ID != item.ID || again.Has(got(TVDB, "121361")) {
		t.Fatalf("Get after Unlink = %+v, %v", again, err)
	}
	if len(again.Notes) != 1 || !strings.Contains(again.Notes[0], "tvdb:121361 was removed from this title (removed by user)") {
		t.Errorf("notes = %q", again.Notes)
	}
	rj, err := e.store.Rejections(ctx, item.ID)
	if err != nil || len(rj) != 1 || rj[0].ID != got(TVDB, "121361") || rj[0].Reason != DefaultUnlinkReason {
		t.Errorf("rejections = %+v, %v", rj, err)
	}

	// The TVDB series becomes its own title; the IMDb ID that would pull
	// it back into the first is left out.
	tv, _, err := e.svc.Get(ctx, Series, got(TVDB, "121361"))
	if err != nil || tv.ID == item.ID || tv.Has(got(IMDb, "tt0944947")) {
		t.Fatalf("TVDB Get = %+v, %v", tv, err)
	}
	if len(tv.Notes) != 1 || !strings.Contains(tv.Notes[0], "left out imdb:tt0944947") {
		t.Errorf("TVDB notes = %q", tv.Notes)
	}

	// Removing the rejection: the next lookup links them again (merging).
	if err := e.store.RemoveRejection(ctx, Series, got(TVDB, "121361"), item.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RemoveRejection(ctx, Series, got(TVDB, "121361"), item.ID); !errors.Is(err, ErrUnknownItem) {
		t.Errorf("second RemoveRejection = %v", err)
	}
	back, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399"))
	if err != nil || back.ID != item.ID || !back.Has(got(TVDB, "121361")) || len(back.Notes) != 0 {
		t.Errorf("Get after RemoveRejection = %+v, %v", back, err)
	}
}

// --- episodes ---

func TestEpisodes(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)

	seasons, _, err := e.svc.Episodes(ctx, got(TMDB, "1399"), "")
	if err != nil || len(seasons) != 2 || len(seasons[1].Episodes) != 2 || e.tm.count("season") != 2 {
		t.Fatalf("TMDB default = %+v, %v", seasons, err)
	}
	if _, _, err := e.svc.Episodes(ctx, got(TMDB, "1399"), "default"); err != nil || e.tm.count("season") != 2 {
		t.Fatalf("not cached: %v", err)
	}
	seasons, _, err = e.svc.Episodes(ctx, got(TMDB, "1399"), "5eb0")
	if err != nil || len(seasons) != 1 || seasons[0].Name != "DVD 1" {
		t.Fatalf("TMDB group = %+v, %v", seasons, err)
	}
	if _, _, err := e.svc.Episodes(ctx, got(TMDB, "1399"), "nosuchgroup"); err == nil || !strings.Contains(err.Error(), "no episode group") {
		t.Errorf("unknown group = %v", err)
	}
	seasons, _, err = e.svc.Episodes(ctx, got(TVDB, "121361"), "absolute")
	if err != nil || len(seasons) != 1 || seasons[0].Name != "abs" || e.tv.args["episodes"][0] != "121361absoluteen" {
		t.Fatalf("TVDB = %+v, %v %v", seasons, err, e.tv.args["episodes"])
	}
	if _, _, err := e.svc.Episodes(ctx, got(TVDB, "121361"), "absolute"); err != nil || e.tv.count("episodes") != 1 {
		t.Errorf("TVDB not cached")
	}
	for _, k := range []CacheKey{
		{Provider: "tmdb", Resource: "tv_episodes", Key: "1399/default", Language: "en-US"},
		{Provider: "tmdb", Resource: "tv_episodes", Key: "1399/5eb0", Language: "en-US"},
		{Provider: "tvdb", Resource: "series_episodes", Key: "121361/absolute", Language: "en"},
	} {
		if _, err := e.store.CacheGet(ctx, k, e.clock.now()); err != nil {
			t.Errorf("%v: %v", k, err)
		}
	}
	if _, _, err := e.svc.Episodes(ctx, got(AniList, "290"), ""); err == nil {
		t.Error("AniList episodes accepted")
	}
	if _, _, err := e.svc.Episodes(ctx, got(TVDB, "1"), "a/b"); err == nil {
		t.Error("ordering with a slash accepted")
	}

	// A stale copy served because TVDB is down says so.
	e.clock.add(8 * day)
	e.tv.setDown(true)
	seasons, stale, err := e.svc.Episodes(ctx, got(TVDB, "121361"), "absolute")
	if err != nil || len(seasons) != 1 || !strings.HasPrefix(stale, "TVDB: served the copy fetched") || !strings.Contains(stale, "503") {
		t.Errorf("stale episodes = %+v, %q, %v", seasons, stale, err)
	}
}

// --- refresh jobs ---

func newJob(kind string) *jobs.Job {
	return &jobs.Job{ID: db.NewID(), Kind: kind, Attempt: 1, MaxAttempts: 5}
}

func refreshAfter(t *testing.T, e *env, k CacheKey) time.Time {
	t.Helper()
	var at time.Time
	err := e.db.Bun.NewRaw("SELECT refresh_after FROM metadata_cache WHERE provider = ? AND resource = ? AND key = ? AND language = ?",
		k.Provider, k.Resource, k.Key, k.Language).Scan(context.Background(), &at)
	if err != nil {
		t.Fatalf("%v: %v", k, err)
	}
	return at
}

func TestRefreshChanges(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	// Cache a few titles and episode lists.
	for _, g := range []struct {
		kind Kind
		id   ID
	}{{Series, got(TMDB, "1399")}, {Movie, got(TMDB, "11")}, {Series, got(TVDB, "121361")}, {Series, got(TVDB, "72025")}} {
		if _, _, err := e.svc.Get(ctx, g.kind, g.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.Episodes(ctx, got(TMDB, "1399"), "5eb0"); err != nil {
		t.Fatal(err)
	}
	tvKey := CacheKey{Provider: "tmdb", Resource: "tv", Key: "1399", Language: "en-US"}
	movieKey := CacheKey{Provider: "tmdb", Resource: "movie", Key: "11", Language: "en-US"}
	epKey := CacheKey{Provider: "tmdb", Resource: "tv_episodes", Key: "1399/5eb0", Language: "en-US"}
	tvdbKey := CacheKey{Provider: "tvdb", Resource: "series", Key: "121361", Language: "en"}
	otherKey := CacheKey{Provider: "tvdb", Resource: "series", Key: "72025", Language: "en"}

	// First run: nothing read; the feeds start now.
	if err := e.svc.RefreshChanges(ctx, newJob(JobRefreshChanges)); err != nil {
		t.Fatal(err)
	}
	st, _ := e.svc.LastChanges(ctx)
	if !st.TMDB.Since.Equal(e.clock.now()) || !strings.Contains(st.TMDB.Note, "first run") || e.tm.count("changes") != 0 || e.tv.count("updated") != 0 {
		t.Fatalf("first run: %+v", st)
	}

	// A day later: the feeds list changed IDs; matching cached answers
	// (series, its episode lists, movies) are due now, others aren't.
	start := e.clock.now()
	e.clock.add(day)
	now := e.clock.now()
	e.tm.changed[Series] = []string{"1399", "5"}
	e.tm.changed[Movie] = []string{"11"}
	e.tv.updated[Series] = []string{"121361"}
	if err := e.svc.RefreshChanges(ctx, newJob(JobRefreshChanges)); err != nil {
		t.Fatal(err)
	}
	for _, k := range []CacheKey{tvKey, movieKey, epKey, tvdbKey} {
		if at := refreshAfter(t, e, k); !at.Equal(now) {
			t.Errorf("%v refresh_after %v, want %v", k, at, now)
		}
	}
	if at := refreshAfter(t, e, otherKey); !at.After(now) {
		t.Errorf("unchanged title marked: %v", at)
	}
	if args := e.tm.args["changes"]; len(args) != 2 || args[0] != fmt.Sprint(Series, start.Unix(), now.Unix()) {
		t.Errorf("TMDB asked %q", args)
	}
	st, _ = e.svc.LastChanges(ctx)
	if !st.TMDB.Since.Equal(now) || st.TMDB.Changed != 3 || st.TMDB.Expired != 3 || st.TVDB.Expired != 1 || st.TMDB.Note != "" {
		t.Errorf("state = %+v", st)
	}

	// The next run is queued once.
	var n int
	if err := e.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = ? AND state = 'pending'", JobRefreshChanges).Scan(ctx, &n); err != nil || n != 1 {
		t.Errorf("pending runs = %d %v", n, err)
	}

	// 15 days later: past TMDB's 14-day window (skipped, with why), within
	// TVDB's 89.
	e.clock.add(15 * day)
	if err := e.svc.RefreshChanges(ctx, newJob(JobRefreshChanges)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastChanges(ctx)
	if e.tm.count("changes") != 2 || !strings.Contains(st.TMDB.Note, "further back than the 14 days TMDB keeps") || !st.TMDB.Since.Equal(e.clock.now()) {
		t.Errorf("TMDB past window: %+v, %d calls", st.TMDB, e.tm.count("changes"))
	}
	if e.tv.count("updated") != 4 || st.TVDB.Note != "" {
		t.Errorf("TVDB within window: %+v, %d calls", st.TVDB, e.tv.count("updated"))
	}

	// 90 days later: past TVDB's too.
	e.clock.add(90 * day)
	if err := e.svc.RefreshChanges(ctx, newJob(JobRefreshChanges)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastChanges(ctx)
	if e.tv.count("updated") != 4 || !strings.Contains(st.TVDB.Note, "89 days TVDB keeps") {
		t.Errorf("TVDB past window: %+v", st.TVDB)
	}

	// A failing feed keeps its start, says why and fails the job; a
	// provider without a key is skipped, not failed.
	e.clock.add(day)
	e.tv.setDown(true)
	e.keys.toggle(secrets.TMDBAPIKey, false)
	before := st.TVDB.Since
	err := e.svc.RefreshChanges(ctx, newJob(JobRefreshChanges))
	st, _ = e.svc.LastChanges(ctx)
	if err == nil || !strings.Contains(err.Error(), "TVDB series changes") || !st.TVDB.Since.Equal(before) || !strings.HasPrefix(st.TVDB.Note, "failed:") {
		t.Errorf("failing feed: %v, %+v", err, st.TVDB)
	}
	if !strings.Contains(st.TMDB.Note, "skipped: TMDB: needs a key") {
		t.Errorf("TMDB without key: %+v", st.TMDB)
	}
}

func TestSweep(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	// Referenced: titles fetched through Get have items.
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Episodes(ctx, got(TMDB, "1399"), "5eb0"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Get(ctx, Series, got(AniList, "290")); err != nil {
		t.Fatal(err)
	}
	// Not referenced: cached without an item (a search hit never added).
	t0 := e.clock.now()
	if err := e.store.CachePut(ctx, CacheKey{Provider: "tmdb", Resource: "movie", Key: "11", Language: "en-US"}, []byte(`{}`), "", t0, 7*day, 180*day); err != nil {
		t.Fatal(err)
	}
	// An expired search answer.
	if err := e.store.CachePut(ctx, CacheKey{Provider: "tmdb", Resource: "search_series", Key: "x|0", Language: "en-US"}, []byte(`[]`), "", t0, time.Hour, day); err != nil {
		t.Fatal(err)
	}

	// Referenced (TMDB 1399's item holds TVDB 121361), not stale, but
	// within 14 days of expiring.
	if err := e.store.CachePut(ctx, CacheKey{Provider: "tvdb", Resource: "series", Key: "121361", Language: "en"}, []byte(`{}`), "", t0, 10*day, 10*day); err != nil {
		t.Fatal(err)
	}

	// Only the one near expiry is due.
	e.clock.add(time.Hour)
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ := e.svc.LastSweep(ctx)
	if st.Refreshed != 1 || st.Deleted != 0 || st.Left != 0 || e.tv.count("series") != 1 {
		t.Errorf("near expiry: %+v, %d TVDB calls", st, e.tv.count("series"))
	}

	// Eight days on: everything is stale; the search answer has expired.
	e.clock.add(8 * day)
	series, eps := e.tm.count("series"), e.tm.count("group")
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastSweep(ctx)
	if st.Deleted != 1 || st.Refreshed != 4 || st.Failed != 0 || st.Left != 0 {
		t.Errorf("sweep = %+v", st)
	}
	if e.tm.count("series") != series+1 || e.tm.count("group") != eps+1 || e.tm.count("movie") != 0 || e.al.count("title") != 2 {
		t.Errorf("calls: series %d group %d movie %d anilist %d", e.tm.count("series"), e.tm.count("group"), e.tm.count("movie"), e.al.count("title"))
	}
	if at := refreshAfter(t, e, CacheKey{Provider: "tmdb", Resource: "tv", Key: "1399", Language: "en-US"}); !at.Equal(e.clock.now().Add(7 * day)) {
		t.Errorf("refreshed title due %v", at)
	}

	// 172 days on the refreshed copies are stale again and the unused
	// movie has expired. With a budget of 1 the rest wait; failures are
	// counted with their reasons.
	e.svc.budget = 1
	e.clock.add(172 * day)
	e.al.setDown(true)
	e.tm.setDown(true)
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastSweep(ctx)
	if st.Refreshed+st.Failed != 1 || st.Failed != 1 || st.Left == 0 || len(st.Notes) != 1 || !strings.Contains(st.Notes[0], "503") {
		t.Errorf("budget sweep = %+v", st)
	}
	// The unreferenced movie expired and was deleted, never re-fetched.
	if _, err := e.store.CacheGet(ctx, CacheKey{Provider: "tmdb", Resource: "movie", Key: "11", Language: "en-US"}, e.clock.now()); !errors.Is(err, ErrNotCached) {
		t.Errorf("unreferenced movie: %v", err)
	}

	// Without a key the provider's titles are skipped with the reason.
	e.svc.budget = 10
	e.tm.setDown(false)
	e.keys.toggle(secrets.TMDBAPIKey, false)
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastSweep(ctx)
	if st.Skipped == 0 || !slices.ContainsFunc(st.Notes, func(n string) bool { return strings.Contains(n, "TMDB: needs a key") }) {
		t.Errorf("no-key sweep = %+v", st)
	}
}

func cacheState(t *testing.T, e *env, k CacheKey) (refresh, expires time.Time, failures int) {
	t.Helper()
	err := e.db.Bun.NewRaw("SELECT refresh_after, expires_at, failures FROM metadata_cache WHERE provider = ? AND resource = ? AND key = ? AND language = ?",
		k.Provider, k.Resource, k.Key, k.Language).Scan(context.Background(), &refresh, &expires, &failures)
	if err != nil {
		t.Fatalf("%v: %v", k, err)
	}
	return refresh, expires, failures
}

// Rows Curator can't refresh (provider without a key, another language)
// never take the sweep's budget.
func TestSweepSkipsUnusableRows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Get(ctx, Series, got(AniList, "290")); err != nil {
		t.Fatal(err)
	}
	t0 := e.clock.now()
	// The AniList copy expires last; a Japanese TMDB copy (from when
	// Curator used ja-JP) first.
	alKey := CacheKey{Provider: "anilist", Resource: "media", Key: "290"}
	c, err := e.store.CacheGet(ctx, alKey, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.CachePut(ctx, alKey, c.Payload, "", t0, 3*day, 365*day); err != nil {
		t.Fatal(err)
	}
	jaKey := CacheKey{Provider: "tmdb", Resource: "tv", Key: "1399", Language: "ja-JP"}
	if err := e.store.CachePut(ctx, jaKey, []byte(`{}`), "", t0, day, 100*day); err != nil {
		t.Fatal(err)
	}

	e.svc.budget = 1
	e.clock.add(8 * day)
	e.keys.toggle(secrets.TMDBAPIKey, false)
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ := e.svc.LastSweep(ctx)
	if st.Refreshed != 1 || st.Skipped != 2 || st.Left != 0 || e.al.count("title") != 2 ||
		!slices.ContainsFunc(st.Notes, func(n string) bool { return strings.Contains(n, "skipped 2 TMDB titles: TMDB: needs a key") }) {
		t.Errorf("no-key sweep = %+v, %d AniList calls", st, e.al.count("title"))
	}

	e.keys.toggle(secrets.TMDBAPIKey, true)
	series := e.tm.count("series")
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastSweep(ctx)
	if st.Refreshed != 1 || st.Skipped != 1 || st.Left != 0 || e.tm.count("series") != series+1 ||
		!slices.ContainsFunc(st.Notes, func(n string) bool { return strings.Contains(n, "language Curator no longer uses") }) {
		t.Errorf("language sweep = %+v", st)
	}
}

// A failed refresh pushes the row back (1, 2… days, expiry untouched); a
// 404 flags the title as dropped, naming who still has it, until a later
// fetch finds it again.
func TestSweepBacksOffFailures(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Get(ctx, Series, got(TVDB, "121361")); err != nil {
		t.Fatal(err)
	}
	tvKey := CacheKey{Provider: "tmdb", Resource: "tv", Key: "1399", Language: "en-US"}
	tvdbKey := CacheKey{Provider: "tvdb", Resource: "series", Key: "121361", Language: "en"}
	_, tvdbExpires, _ := cacheState(t, e, tvdbKey)

	gotTitle := e.tm.titles["series:1399"]
	delete(e.tm.titles, "series:1399") // TMDB dropped it
	e.tv.setDown(true)
	e.clock.add(8 * day)
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ := e.svc.LastSweep(ctx)
	if st.Failed != 2 || st.Refreshed != 0 {
		t.Fatalf("sweep = %+v", st)
	}
	now := e.clock.now()
	if r, x, n := cacheState(t, e, tvdbKey); !r.Equal(now.Add(day)) || !x.Equal(tvdbExpires) || n != 1 {
		t.Errorf("TVDB row: refresh %v expires %v failures %d", r, x, n)
	}
	dropped, err := e.store.Dropped(ctx)
	if err != nil || len(dropped) != 1 || dropped[0].ID != got(TMDB, "1399") || dropped[0].Kind != Series ||
		!strings.Contains(dropped[0].Reason, "TMDB no longer has series 1399") || !strings.Contains(dropped[0].Reason, "still listed at tvdb:121361") {
		t.Errorf("dropped = %+v, %v", dropped, err)
	}

	// Run again at once: nothing is due, so nothing fails again.
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	if st, _ = e.svc.LastSweep(ctx); st.Failed != 0 || st.Refreshed != 0 {
		t.Errorf("immediate re-sweep = %+v", st)
	}

	// A day on: tried again; a second failure waits two days. TMDB has the
	// title again, so the flag goes.
	e.tm.titles["series:1399"] = gotTitle
	e.clock.add(day + time.Second)
	if err := e.svc.Sweep(ctx, newJob(JobRefreshSweep)); err != nil {
		t.Fatal(err)
	}
	st, _ = e.svc.LastSweep(ctx)
	if st.Failed != 1 || st.Refreshed != 1 {
		t.Errorf("second sweep = %+v", st)
	}
	if r, _, n := cacheState(t, e, tvdbKey); !r.Equal(e.clock.now().Add(2*day)) || n != 2 {
		t.Errorf("TVDB row after 2 failures: refresh %v failures %d", r, n)
	}
	if _, _, n := cacheState(t, e, tvKey); n != 0 {
		t.Errorf("TMDB row failures %d after a good fetch", n)
	}
	if dropped, _ := e.store.Dropped(ctx); len(dropped) != 0 {
		t.Errorf("still flagged: %+v", dropped)
	}
}

// A title the provider drops is flagged when it's asked, not only by the
// sweep. An ID nobody holds is only a wrong one.
func TestGetFlagsADroppedTitle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399")); err != nil {
		t.Fatal(err)
	}
	gotTitle := e.tm.titles["series:1399"]
	delete(e.tm.titles, "series:1399")
	e.clock.add(8 * day)
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399")); err != nil {
		t.Error("the stored copy still serves", err)
	}
	if why, err := e.store.DroppedReason(ctx, Series, got(TMDB, "1399")); err != nil || !strings.Contains(why, "TMDB no longer has series 1399") {
		t.Errorf("%q, %v", why, err)
	}
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "77")); err == nil {
		t.Error("an unknown ID was found")
	}
	if d, err := e.store.Dropped(ctx); err != nil || len(d) != 1 {
		t.Errorf("dropped = %+v, %v", d, err)
	}
	e.tm.titles["series:1399"] = gotTitle
	if _, _, err := e.svc.Get(ctx, Series, got(TMDB, "1399")); err != nil {
		t.Fatal(err)
	}
	if why, err := e.store.DroppedReason(ctx, Series, got(TMDB, "1399")); err != nil || why != "" {
		t.Errorf("still flagged: %q, %v", why, err)
	}
}

// Stored only reads: no provider is asked, and nothing is written.
func TestStoredAsksNoProvider(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := got(TMDB, "1399")
	rows := func() (n int) {
		t.Helper()
		if err := e.db.SQL.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM metadata_items) + (SELECT count(*) FROM metadata_cache)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, found, err := e.svc.Stored(ctx, Series, id); found || err != nil || e.tm.count("series") != 0 || rows() != 0 {
		t.Fatalf("without a copy: found %v, %v, %d calls, %d rows", found, err, e.tm.count("series"), rows())
	}
	if _, _, err := e.svc.Get(ctx, Series, id); err != nil {
		t.Fatal(err)
	}
	calls, before := e.tm.count("series"), rows()
	e.clock.add(8 * day) // due for a refresh, still usable
	title, found, err := e.svc.Stored(ctx, Series, id)
	if err != nil || !found || title.Name != "Game of Thrones" {
		t.Fatalf("stored copy = %+v, %v, %v", title, found, err)
	}
	if e.tm.count("series") != calls || rows() != before {
		t.Errorf("Stored called the provider or wrote: %d calls (was %d), %d rows (was %d)", e.tm.count("series"), calls, rows(), before)
	}
	if _, found, err := e.svc.Stored(ctx, Series, got(IMDb, "tt0944947")); found || err != nil {
		t.Errorf("a provider titles can't be fetched from: %v, %v", found, err)
	}
}

// A provider that was turned off leaves its copies usable, and isn't asked.
func TestStoredServesCopiesOfAProviderNoLongerSetUp(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	ids := map[ID]string{got(TMDB, "1399"): "Game of Thrones", got(TVDB, "121361"): "Game of Thrones", got(AniList, "290"): "Crest of the Stars"}
	for id := range ids {
		if _, _, err := e.svc.Get(ctx, Series, id); err != nil {
			t.Fatal(err)
		}
	}
	cached := func() (s string) {
		t.Helper()
		if err := e.db.SQL.QueryRowContext(ctx, `SELECT string_agg(c::text, E'\n' ORDER BY c::text) FROM metadata_cache c`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := cached()
	stored := func(cfg ServiceConfig, kind Kind, id ID) (Title, bool) {
		t.Helper()
		cfg.Store, cfg.Keys, cfg.Now = e.store, &fakeKeys{}, e.clock.now
		s, err := NewService(cfg) // no clients at all
		if err != nil {
			t.Fatal(err)
		}
		title, found, err := s.Stored(ctx, kind, id)
		if err != nil {
			t.Fatal(err)
		}
		return title, found
	}
	lang := ServiceConfig{TMDBLanguage: e.tm.Language()}
	e.clock.add(8 * day) // due for a refresh, still usable
	for id, name := range ids {
		if title, found := stored(lang, Series, id); !found || title.Name != name {
			t.Errorf("%s: %q, %v", id, title.Name, found)
		}
		if _, found := stored(lang, Movie, id); found {
			t.Errorf("%s: a series was given as a movie", id)
		}
	}
	// A copy in another language isn't the one asked for.
	if _, found := stored(ServiceConfig{TMDBLanguage: "de-DE"}, Series, got(TMDB, "1399")); found {
		t.Error("TMDB: a copy in another language was given")
	}
	if _, found := stored(ServiceConfig{Language: "de"}, Series, got(TVDB, "121361")); found {
		t.Error("TVDB: a copy in another language was given")
	}
	if after := cached(); after != before {
		t.Errorf("reading changed the cache:\n%s\nwas\n%s", after, before)
	}
	// Expiry isn't put off: the providers' terms don't allow it.
	e.clock.add(400 * day)
	for id := range ids {
		if _, found := stored(lang, Series, id); found {
			t.Errorf("%s: served past its expiry", id)
		}
	}
}
