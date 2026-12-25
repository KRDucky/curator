package tvdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
	"github.com/KRDucky/curator/internal/secrets"
)

const (
	testKey = "fixture-key-abc123"
	testPIN = "fixture-pin-9876"
)

// keys is a fake secret store.
type keys struct {
	mu  sync.Mutex
	key string
	pin string
	err error
}

func (k *keys) Get(_ context.Context, n secrets.Name) (string, secrets.Source, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return "", secrets.NotSet, k.err
	}
	v := map[secrets.Name]string{secrets.TVDBAPIKey: k.key, secrets.TVDBPIN: k.pin}[n]
	if v == "" {
		return "", secrets.NotSet, fmt.Errorf("%s: %w", n, secrets.ErrNotSet)
	}
	return v, secrets.Stored, nil
}

func (k *keys) set(key, pin string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.key, k.pin = key, pin
}

// fake is a TVDB API serving testdata files.
type fake struct {
	t      *testing.T
	routes map[string]string // path (+ "?page=N" for paged routes) → fixture

	mu         sync.Mutex
	logins     int
	loginBody  []map[string]string
	valid      map[string]bool // tokens the API accepts
	rejectAll  bool            // every token is refused (key revoked)
	rejectKey  bool            // /login answers 401
	calls      []string
	lastQuery  url.Values
	lastHeader http.Header
}

func newFake(t *testing.T, routes map[string]string) (*fake, *httptest.Server) {
	f := &fake{t: t, routes: routes, valid: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v4")
	f.calls = append(f.calls, path)
	if path == "/login" {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		f.loginBody = append(f.loginBody, body)
		f.logins++
		if f.rejectKey || body["apikey"] != testKey {
			f.serve(w, http.StatusUnauthorized, "error_401.json")
			return
		}
		tok := fmt.Sprintf("tok-%d", f.logins)
		f.valid[tok] = true
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"success","data":{"token":%q}}`, tok)
		return
	}
	f.lastQuery, f.lastHeader = r.URL.Query(), r.Header.Clone()
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if f.rejectAll || !f.valid[tok] {
		f.serve(w, http.StatusUnauthorized, "error_401.json")
		return
	}
	key := path
	if p := r.URL.Query().Get("page"); p != "" {
		if _, ok := f.routes[path+"?page="+p]; ok {
			key = path + "?page=" + p
		}
	}
	file, ok := f.routes[key]
	if !ok {
		f.serve(w, http.StatusNotFound, "error_404.json")
		return
	}
	f.serve(w, http.StatusOK, file)
}

func (f *fake) serve(w http.ResponseWriter, status int, file string) {
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		f.t.Errorf("fixture %s: %v", file, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(b)
}

func (f *fake) expire(tok string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.valid, tok)
}

func (f *fake) count() (logins, calls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logins, len(f.calls)
}

func newClient(t *testing.T, srv *httptest.Server, k Keys, now func() time.Time) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: srv.URL + "/v4", Keys: k, Rate: rate.Inf, UserAgent: "Curator/test", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var seriesRoutes = map[string]string{
	"/series/121361/extended":                    "series_extended.json",
	"/series/121361/episodes/default/eng?page=0": "series_episodes_p0.json",
	"/series/121361/episodes/default/eng?page=1": "series_episodes_p1.json",
	"/series/121361/episodes/dvd/eng":            "series_episodes_dvd.json",
	"/series/121361/translations/deu":            "series_translation_deu.json",
	"/movies/190/extended":                       "movie_extended.json",
	"/movies/191/extended":                       "malformed.json",
	"/search":                                    "search_series.json",
	"/search/remoteid/tt0944947":                 "remoteid_tt0944947.json",
	"/updates?page=0":                            "updates_p0.json",
	"/updates?page=1":                            "updates_p1.json",
}

func TestSearch(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)

	tests := []struct {
		name     string
		lang     string
		wantName string
	}{
		{"english", "", "Game of Thrones"},
		{"german", "de", "Game of Thrones – Das Lied von Eis und Feuer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Search(context.Background(), "game of thrones", SearchOptions{Kind: metadata.Series, Year: 2011, Language: tt.lang})
			if err != nil {
				t.Fatal(err)
			}
			q := f.lastQuery
			if q.Get("query") != "game of thrones" || q.Get("type") != "series" || q.Get("year") != "2011" {
				t.Errorf("query = %v", q)
			}
			if f.lastHeader.Get("User-Agent") != "Curator/test" {
				t.Errorf("User-Agent = %q", f.lastHeader.Get("User-Agent"))
			}
			// The bad ID and the movie are dropped.
			if len(got) != 2 {
				t.Fatalf("got %d results: %+v", len(got), got)
			}
			r := got[0]
			if r.ID != (metadata.ID{Provider: metadata.TVDB, Value: "121361"}) || r.Kind != metadata.Series || r.Rank != 0 {
				t.Errorf("first = %+v", r)
			}
			if r.Name != tt.wantName || r.OriginalName != "Game of Thrones" || r.OriginalLanguage != "en" || r.Year != 2011 {
				t.Errorf("names = %q / %q / %q / %d", r.Name, r.OriginalName, r.OriginalLanguage, r.Year)
			}
			if r.Poster != "https://artworks.thetvdb.com/banners/posters/121361-1.jpg" {
				t.Errorf("poster = %q", r.Poster)
			}
			if !slices.Contains(r.Aliases, metadata.AltTitle{Name: "GoT", Type: metadata.AltSynonym}) ||
				!slices.Contains(r.Aliases, metadata.AltTitle{Name: "Le Trône de fer", Language: "fr", Type: metadata.AltTranslation}) {
				t.Errorf("aliases = %+v", r.Aliases)
			}
			// javascript: image refused, relative thumbnail made absolute; year from first air time.
			if got[1].Poster != "https://artworks.thetvdb.com/banners/posters/999001-1_t.jpg" || got[1].Year != 2017 || got[1].Rank != 1 {
				t.Errorf("second = %+v", got[1])
			}
		})
	}
	if logins, _ := f.count(); logins != 1 {
		t.Errorf("logins = %d, want 1 (token reused)", logins)
	}
}

func TestSearchRejectsBadInput(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	for _, tc := range []struct {
		q   string
		opt SearchOptions
	}{
		{"", SearchOptions{Kind: metadata.Series}},
		{"x", SearchOptions{}},
		{"x", SearchOptions{Kind: metadata.Series, Language: "klingon"}},
	} {
		if _, err := c.Search(context.Background(), tc.q, tc.opt); err == nil {
			t.Errorf("Search(%q, %+v) succeeded", tc.q, tc.opt)
		}
	}
	if _, calls := f.count(); calls != 0 {
		t.Errorf("bad input made %d calls", calls)
	}
}

func TestSeries(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	got, err := c.Series(context.Background(), "121361", "en")
	if err != nil {
		t.Fatal(err)
	}
	if q := f.lastQuery; q.Get("page") != "1" {
		t.Errorf("last episodes query = %v", q)
	}

	if got.Kind != metadata.Series || got.Source != metadata.TVDB || got.SourceID != "121361" {
		t.Errorf("identity = %v %v %v", got.Kind, got.Source, got.SourceID)
	}
	wantIDs := []metadata.ID{
		{Provider: metadata.TVDB, Value: "121361"},
		{Provider: metadata.IMDb, Value: "tt0944947"},
		{Provider: metadata.TMDB, Value: "1399"},
		{Provider: metadata.TVMaze, Value: "82"},
	}
	if !slices.Equal(got.IDs, wantIDs) {
		t.Errorf("IDs = %v", got.IDs)
	}
	if got.Name != "Game of Thrones" || got.OriginalName != "Game of Thrones" || got.OriginalLanguage != "en" {
		t.Errorf("names = %q %q %q", got.Name, got.OriginalName, got.OriginalLanguage)
	}
	if got.Year != 2011 || got.FirstAired != time.Date(2011, 4, 17, 0, 0, 0, 0, time.UTC) || got.Status != metadata.StatusEnded || got.Runtime != 58 {
		t.Errorf("dates/status = %d %v %q %d", got.Year, got.FirstAired, got.Status, got.Runtime)
	}
	if got.UpdatedAt != time.Date(2024, 5, 1, 12, 34, 56, 0, time.UTC) {
		t.Errorf("UpdatedAt = %v", got.UpdatedAt)
	}
	if !slices.Equal(got.Genres, []string{"Fantasy", "Drama", "Adventure"}) || !slices.Equal(got.Countries, []string{"US"}) ||
		!slices.Equal(got.Networks, []string{"HBO"}) || !slices.Equal(got.Studios, []string{"Television 360"}) {
		t.Errorf("genres %v countries %v networks %v studios %v", got.Genres, got.Countries, got.Networks, got.Studios)
	}
	if want := []metadata.Certification{{Country: "US", Rating: "TV-MA"}, {Country: "DE", Rating: "16", Note: "FSK 16"}}; !slices.Equal(got.Certifications, want) {
		t.Errorf("certifications %v, want %v", got.Certifications, want)
	}
	if !slices.Equal(got.Tags, []metadata.Tag{{Name: "Medieval"}, {Name: "Novel"}}) {
		t.Errorf("tags = %+v", got.Tags)
	}
	if !slices.Equal(got.Links, []metadata.Link{{Site: "Official Site", URL: "https://www.hbo.com/game-of-thrones"}}) {
		t.Errorf("links = %+v", got.Links)
	}
	for _, want := range []metadata.AltTitle{
		{Name: "GoT", Language: "en", Type: metadata.AltSynonym},
		{Name: "Juego de tronos", Language: "es", Type: metadata.AltSynonym},
		{Name: "Game of Thrones – Das Lied von Eis und Feuer", Language: "de", Type: metadata.AltTranslation},
		{Name: "GOT", Language: "fr", Type: metadata.AltSynonym},
		{Name: "A Song of Ice and Fire", Type: metadata.AltSynonym},
	} {
		if !slices.Contains(got.Aliases, want) {
			t.Errorf("aliases lack %+v: %+v", want, got.Aliases)
		}
	}

	wantArt := []metadata.Artwork{
		{Type: metadata.ArtPoster, URL: "https://artworks.thetvdb.com/banners/posters/121361-1.jpg", Language: "en", Width: 680, Height: 1000, Score: 100054},
		{Type: metadata.ArtBackground, URL: "https://artworks.thetvdb.com/banners/fanart/original/121361-3.jpg", Width: 1920, Height: 1080, Score: 100020},
		{Type: metadata.ArtBanner, URL: "https://artworks.thetvdb.com/banners/graphical/121361-g.jpg", Language: "en", Width: 758, Height: 140, Score: 10},
		{Type: metadata.ArtLogo, URL: "https://artworks.thetvdb.com/banners/v4/series/121361/clearlogo/611be9ff3f9b2.png", Language: "en", Width: 800, Height: 310, Score: 50},
	}
	if !slices.Equal(got.Artwork, wantArt) {
		t.Errorf("artwork =\n%+v\nwant\n%+v", got.Artwork, wantArt)
	}

	wantOrd := []metadata.Ordering{
		{ID: "dvd", Type: metadata.OrderDVD, Name: "DVD Order"},
		{ID: "absolute", Type: metadata.OrderAbsolute, Name: "Absolute Order"},
		{ID: "alternate", Type: metadata.OrderAlternate, Name: "HBO Max"},
	}
	if !slices.Equal(got.Orderings, wantOrd) {
		t.Errorf("orderings = %+v", got.Orderings)
	}

	if len(got.Seasons) != 3 {
		t.Fatalf("seasons = %+v", got.Seasons)
	}
	sp, s1, s2 := got.Seasons[0], got.Seasons[1], got.Seasons[2]
	if sp.Number != 0 || sp.Name != "Specials" || len(sp.Episodes) != 1 || !sp.Episodes[0].Aired.IsZero() {
		t.Errorf("specials = %+v", sp)
	}
	if s1.Number != 1 || s1.Name != "Season 1" || len(s1.Episodes) != 2 || s1.Aired != time.Date(2011, 4, 17, 0, 0, 0, 0, time.UTC) {
		t.Errorf("season 1 = %+v", s1)
	}
	if len(s1.Artwork) != 1 || s1.Artwork[0].Type != metadata.ArtSeason || s1.Artwork[0].URL != "https://artworks.thetvdb.com/banners/seasons/121361-1.jpg" {
		t.Errorf("season 1 artwork = %+v", s1.Artwork)
	}
	// Season 2 has no listed poster; its record image is used.
	if len(s2.Artwork) != 1 || s2.Artwork[0].URL != "https://artworks.thetvdb.com/banners/seasons/121361-2.jpg" {
		t.Errorf("season 2 artwork = %+v", s2.Artwork)
	}
	e := s1.Episodes[0]
	wantEp := metadata.Episode{SourceID: "3254641", Season: 1, Number: 1, Absolute: 1, Name: "Winter Is Coming",
		Overview: "Lord Eddard Stark is asked to be the King's Hand.", Aired: time.Date(2011, 4, 17, 0, 0, 0, 0, time.UTC),
		Runtime: 62, Still: "https://artworks.thetvdb.com/banners/episodes/121361/3254641.jpg"}
	if e != wantEp {
		t.Errorf("episode = %+v", e)
	}
	if s1.Episodes[1].Still != "https://artworks.thetvdb.com/banners/episodes/121361/3436411.jpg" {
		t.Errorf("relative still = %q", s1.Episodes[1].Still)
	}
	if s2.Episodes[0].Finale != "mid-season" || s2.Episodes[1].Finale != "season" || s2.Episodes[1].Absolute != 20 {
		t.Errorf("season 2 episodes = %+v", s2.Episodes)
	}
	if got.EpisodeCount != 4 {
		t.Errorf("EpisodeCount = %d", got.EpisodeCount)
	}
}

func TestEpisodesOrdering(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	seasons, err := c.Episodes(context.Background(), "121361", "dvd", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(seasons) != 1 || len(seasons[0].Episodes) != 2 {
		t.Fatalf("seasons = %+v", seasons)
	}
	// Sorted by number in this order: Winter Is Coming is DVD episode 2.
	if e := seasons[0].Episodes[0]; e.SourceID != "3436411" || e.Number != 1 {
		t.Errorf("first = %+v", e)
	}
	if e := seasons[0].Episodes[1]; e.SourceID != "3254641" || e.Number != 2 || e.Finale != "series" {
		t.Errorf("second = %+v", e)
	}

	_, before := f.count()
	for _, st := range []string{"", "aired", "../extended", "DVD"} {
		if _, err := c.Episodes(context.Background(), "121361", st, ""); err == nil {
			t.Errorf("season type %q accepted", st)
		}
	}
	if _, after := f.count(); after != before {
		t.Errorf("bad season types made calls")
	}
}

func TestEpisodesPageCap(t *testing.T) {
	routes := map[string]string{"/series/121361/episodes/default/eng": "series_episodes_p0.json"}
	_, srv := newFake(t, routes)
	c, err := New(Config{BaseURL: srv.URL + "/v4", Keys: &keys{key: testKey}, Rate: rate.Inf, MaxEpisodePages: 3})
	if err != nil {
		t.Fatal(err)
	}
	// Every page says there is a next page.
	if _, err := c.Episodes(context.Background(), "121361", "default", ""); err == nil || !strings.Contains(err.Error(), "more than 3 pages") {
		t.Errorf("err = %v", err)
	}
}

func TestMovie(t *testing.T) {
	_, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	got, err := c.Movie(context.Background(), "190", "en")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != metadata.Movie || got.SourceID != "190" || got.Name != "Spirited Away" || got.OriginalName != "千と千尋の神隠し" || got.OriginalLanguage != "ja" {
		t.Errorf("movie = %+v", got)
	}
	if got.Overview != "A girl wanders into a world ruled by gods and spirits." || got.Year != 2001 || got.Runtime != 125 || got.Status != metadata.StatusEnded {
		t.Errorf("details = %q %d %d %q", got.Overview, got.Year, got.Runtime, got.Status)
	}
	if got.FirstAired != time.Date(2001, 7, 20, 0, 0, 0, 0, time.UTC) {
		t.Errorf("FirstAired = %v", got.FirstAired)
	}
	if !slices.Equal(got.IDs, []metadata.ID{{Provider: metadata.TVDB, Value: "190"}, {Provider: metadata.IMDb, Value: "tt0245429"}, {Provider: metadata.TMDB, Value: "129"}}) {
		t.Errorf("IDs = %v", got.IDs)
	}
	if !slices.Equal(got.Studios, []string{"Studio Ghibli", "Tokuma Shoten"}) || !slices.Equal(got.Countries, []string{"JP"}) || len(got.Networks) != 0 {
		t.Errorf("studios %v countries %v networks %v", got.Studios, got.Countries, got.Networks)
	}
	if want := []metadata.Certification{{Country: "US", Rating: "PG"}}; !slices.Equal(got.Certifications, want) {
		t.Errorf("certifications %v, want %v", got.Certifications, want)
	}
	if !slices.Equal(got.Tags, []metadata.Tag{{Name: "Coming of Age"}}) {
		t.Errorf("tags = %+v", got.Tags)
	}
	var types []metadata.ArtType
	for _, a := range got.Artwork {
		types = append(types, a.Type)
	}
	if !slices.Equal(types, []metadata.ArtType{metadata.ArtPoster, metadata.ArtBackground, metadata.ArtLogo}) || got.Artwork[2].Language != "ja" {
		t.Errorf("artwork = %+v", got.Artwork)
	}
	if !slices.Contains(got.Aliases, metadata.AltTitle{Name: "Chihiros Reise ins Zauberland", Language: "de", Type: metadata.AltTranslation}) {
		t.Errorf("aliases = %+v", got.Aliases)
	}
}

func TestTranslation(t *testing.T) {
	_, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	for _, lang := range []string{"de", "deu"} {
		got, err := c.SeriesTranslation(context.Background(), "121361", lang)
		if err != nil {
			t.Fatal(err)
		}
		if got.Language != "de" || got.Name != "Game of Thrones – Das Lied von Eis und Feuer" || got.IsPrimary || !slices.Equal(got.Aliases, []string{"GoT", "Das Lied von Eis und Feuer"}) {
			t.Errorf("translation = %+v", got)
		}
	}
	if _, err := c.SeriesTranslation(context.Background(), "121361", ""); err == nil {
		t.Error("empty language accepted")
	}
}

func TestFindByRemoteID(t *testing.T) {
	_, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	got, err := c.FindByRemoteID(context.Background(), "tt0944947")
	if err != nil {
		t.Fatal(err)
	}
	want := []metadata.SearchResult{{
		Kind: metadata.Series, ID: metadata.ID{Provider: metadata.TVDB, Value: "121361"}, Name: "Game of Thrones", OriginalName: "Game of Thrones",
		OriginalLanguage: "en", Year: 2011, Overview: "Seven noble families fight for control of the mythical land of Westeros.",
		Poster: "https://artworks.thetvdb.com/banners/posters/121361-1.jpg",
	}}
	if len(got) != 1 || got[0].ID != want[0].ID || got[0].Name != want[0].Name || got[0].Year != 2011 || got[0].Poster != want[0].Poster || got[0].OriginalLanguage != "en" {
		t.Errorf("got %+v", got)
	}
	for _, bad := range []string{"", "../login", "tt1/../../x", "10.5240/ABCD"} {
		if _, err := c.FindByRemoteID(context.Background(), bad); err == nil {
			t.Errorf("remote ID %q accepted", bad)
		}
	}
}

func TestUpdated(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, func() time.Time { return now })

	since := now.Add(-24 * time.Hour)
	got, err := c.Updated(context.Background(), metadata.Series, since)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"121361", "81189", "305288"}) {
		t.Errorf("IDs = %v", got)
	}
	q := f.lastQuery
	if q.Get("since") != fmt.Sprint(since.Unix()) || q.Get("type") != "series" || q.Get("action") != "update" || q.Get("page") != "1" {
		t.Errorf("query = %v", q)
	}

	_, before := f.count()
	_, err = c.Updated(context.Background(), metadata.Series, now.Add(-90*24*time.Hour))
	if !errors.Is(err, ErrUpdatesTooOld) || !strings.Contains(err.Error(), "one by one") {
		t.Errorf("old since: %v", err)
	}
	if _, err := c.Updated(context.Background(), metadata.Series, now.Add(time.Hour)); err == nil {
		t.Error("future since accepted")
	}
	if _, err := c.Updated(context.Background(), "episode", since); err == nil {
		t.Error("bad kind accepted")
	}
	if _, after := f.count(); after != before {
		t.Error("refused windows made calls")
	}
}

func TestNotFound(t *testing.T) {
	_, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	_, err := c.Series(context.Background(), "999999", "")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("err = %v, want not found", err)
	}
	_, err = c.Movie(context.Background(), "999999", "")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("movie err = %v, want not found", err)
	}
}

func TestMalformed(t *testing.T) {
	_, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	_, err := c.Movie(context.Background(), "191", "")
	if !errors.Is(err, provider.ErrBadResponse) {
		t.Errorf("err = %v, want bad response", err)
	}
}

func TestInvalidIDsMakeNoCalls(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	ctx := context.Background()
	for _, id := range []string{"", "0", "12a", "../login", "1/2", "-5", "1234567890123"} {
		if _, err := c.Series(ctx, id, ""); err == nil {
			t.Errorf("Series(%q) succeeded", id)
		}
		if _, err := c.Movie(ctx, id, ""); err == nil {
			t.Errorf("Movie(%q) succeeded", id)
		}
		if _, err := c.MovieTranslation(ctx, id, "en"); err == nil {
			t.Errorf("MovieTranslation(%q) succeeded", id)
		}
	}
	if _, calls := f.count(); calls != 0 {
		t.Errorf("made %d calls", calls)
	}
}

func TestMissingKey(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{}, nil)
	_, err := c.Search(context.Background(), "x", SearchOptions{Kind: metadata.Series})
	if !errors.Is(err, secrets.ErrNotSet) {
		t.Fatalf("err = %v, want ErrNotSet", err)
	}
	for _, want := range []string{"CURATOR_TVDB_API_KEY", "Settings → Metadata providers", "https://thetvdb.com/api-information"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if _, calls := f.count(); calls != 0 {
		t.Errorf("made %d calls", calls)
	}

	// A store failure is not "not set".
	c = newClient(t, srv, &keys{err: errors.New("database down")}, nil)
	if _, err := c.Series(context.Background(), "121361", ""); err == nil || errors.Is(err, secrets.ErrNotSet) {
		t.Errorf("store failure: %v", err)
	}
}

func TestLoginPIN(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	k := &keys{key: testKey}
	c := newClient(t, srv, k, nil)
	ctx := context.Background()
	if _, err := c.SeriesTranslation(ctx, "121361", "de"); err != nil {
		t.Fatal(err)
	}
	// The PIN changes: the token is no longer reused.
	k.set(testKey, testPIN)
	if _, err := c.SeriesTranslation(ctx, "121361", "de"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.loginBody) != 2 {
		t.Fatalf("logins = %d", len(f.loginBody))
	}
	if _, ok := f.loginBody[0]["pin"]; ok || f.loginBody[0]["apikey"] != testKey {
		t.Errorf("first login = %v (no pin field expected)", f.loginBody[0])
	}
	if f.loginBody[1]["pin"] != testPIN {
		t.Errorf("second login = %v", f.loginBody[1])
	}
}

func TestTokenLifetime(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, clock)
	ctx := context.Background()
	call := func() {
		t.Helper()
		if _, err := c.SeriesTranslation(ctx, "121361", "de"); err != nil {
			t.Fatal(err)
		}
	}
	call()
	mu.Lock()
	now = now.Add(24*24*time.Hour + 23*time.Hour)
	mu.Unlock()
	call()
	if l, _ := f.count(); l != 1 {
		t.Errorf("logins before 25 days = %d", l)
	}
	mu.Lock()
	now = now.Add(time.Hour)
	mu.Unlock()
	call()
	if l, _ := f.count(); l != 2 {
		t.Errorf("logins after 25 days = %d", l)
	}
}

func TestExpiredTokenRetriedOnce(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	ctx := context.Background()
	if _, err := c.SeriesTranslation(ctx, "121361", "de"); err != nil {
		t.Fatal(err)
	}
	f.expire("tok-1")
	if _, err := c.SeriesTranslation(ctx, "121361", "de"); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if l, calls := f.count(); l != 2 || calls != 5 {
		t.Errorf("logins %d calls %d, want 2 and 5 (login, get, 401, login, get)", l, calls)
	}
}

func TestUnauthorised(t *testing.T) {
	ctx := context.Background()
	t.Run("key rejected at login", func(t *testing.T) {
		f, srv := newFake(t, seriesRoutes)
		f.rejectKey = true
		c := newClient(t, srv, &keys{key: testKey, pin: testPIN}, nil)
		_, err := c.Series(ctx, "121361", "")
		checkAuthErr(t, err)
		if l, _ := f.count(); l != 1 {
			t.Errorf("logins = %d", l)
		}
	})
	t.Run("token refused twice", func(t *testing.T) {
		f, srv := newFake(t, seriesRoutes)
		f.rejectAll = true
		c := newClient(t, srv, &keys{key: testKey, pin: testPIN}, nil)
		_, err := c.Search(ctx, "x", SearchOptions{Kind: metadata.Series})
		checkAuthErr(t, err)
		if l, calls := f.count(); l != 2 || calls != 4 {
			t.Errorf("logins %d calls %d, want one retry", l, calls)
		}
	})
}

func checkAuthErr(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, provider.ErrAuth) {
		t.Fatalf("err = %v, want auth error", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "CURATOR_TVDB_API_KEY") || !strings.Contains(msg, "CURATOR_TVDB_PIN") {
		t.Errorf("error lacks key hint: %q", msg)
	}
	for _, secret := range []string{testKey, testPIN, "tok-"} {
		if strings.Contains(msg, secret) {
			t.Errorf("error leaks %q: %q", secret, msg)
		}
	}
}

func TestConcurrentCallsShareOneLogin(t *testing.T) {
	f, srv := newFake(t, seriesRoutes)
	c := newClient(t, srv, &keys{key: testKey}, nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := c.SeriesTranslation(context.Background(), "121361", "de"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if l, _ := f.count(); l != 1 {
		t.Errorf("logins = %d, want 1", l)
	}
}

func TestLanguages(t *testing.T) {
	for _, tc := range []struct{ tvdb, iso string }{
		{"eng", "en"}, {"deu", "de"}, {"jpn", "ja"}, {"heb", "he"}, {"yid", "yi"}, {"pt", "pt"}, {"por", "pt"}, {"zhtw", "zh"}, {"zho", "zh"}, {"yue", ""}, {"xxx", ""},
	} {
		if got := isoLanguage(tc.tvdb); got != tc.iso {
			t.Errorf("isoLanguage(%q) = %q, want %q", tc.tvdb, got, tc.iso)
		}
	}
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"en", "eng", true}, {"EN", "eng", true}, {"pt", "pt", true}, {"zh", "zho", true}, {"deu", "deu", true}, {"xx", "", false},
	} {
		got, ok := LanguageCode(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("LanguageCode(%q) = %q %v", tc.in, got, ok)
		}
	}
	// "pt" is a TVDB code itself (Brazilian Portuguese); ISO "pt" asks for it.
	for code, cc := range map[string]string{"usa": "US", "gbr": "GB", "jpn": "JP", "kor": "KR", "XXX": ""} {
		if got := isoCountry(code); got != cc {
			t.Errorf("isoCountry(%q) = %q", code, got)
		}
	}
}

func TestImageURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://artworks.thetvdb.com/banners/a.jpg": "https://artworks.thetvdb.com/banners/a.jpg",
		"/banners/a.jpg":                    "https://artworks.thetvdb.com/banners/a.jpg",
		"http://artworks.thetvdb.com/a.jpg": "",
		"//evil.example/a.jpg":              "",
		"javascript:alert(1)":               "",
		"https://user:pw@example.com/a.jpg": "",
		"":                                  "",
		"banners/a.jpg":                     "",
	} {
		if got := imageURL(in); got != want {
			t.Errorf("imageURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLinkedMovie(t *testing.T) {
	var eps []episode
	body := `[
		{"id": 10, "seasonNumber": 0, "number": 1, "name": "The Movie", "linkedMovie": 4242},
		{"id": 11, "seasonNumber": 0, "number": 2, "name": "OVA", "linkedMovie": null},
		{"id": 12, "seasonNumber": 0, "number": 3, "name": "Bad", "linkedMovie": 0}
	]`
	if err := json.Unmarshal([]byte(body), &eps); err != nil {
		t.Fatal(err)
	}
	sp := group(eps)[0].Episodes
	want := []metadata.ID{{Provider: metadata.TVDB, Value: "4242"}, {}, {}}
	for i, e := range sp {
		if e.Film != want[i] {
			t.Errorf("%s: Film = %+v; want %+v", e.Name, e.Film, want[i])
		}
	}
}
