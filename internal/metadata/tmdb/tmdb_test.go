package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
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
	testKey   = "0123456789abcdef0123456789abcdef"
	testToken = "eyJhbGciOiJIUzI1NiJ9.eyJhdWQiOiJ0ZXN0IiwibmJmIjoxNzAwMDAwMDAwfQ.c2lnbmF0dXJlLW5vdC1yZWFs"
)

type fakeKeys struct {
	v   string
	err error
}

func (k fakeKeys) Get(context.Context, secrets.Name) (string, secrets.Source, error) {
	if k.err != nil {
		return "", secrets.NotSet, k.err
	}
	return k.v, secrets.Stored, nil
}

// server serves testdata files by request path and records the requests.
type server struct {
	t      *testing.T
	routes map[string]route
	mu     sync.Mutex
	reqs   []*http.Request
}

type route struct {
	status int
	file   string
	body   string                // used when file is empty
	edit   func(s string) string // changes the file before serving
}

func newServer(t *testing.T, routes map[string]route) (*server, *Client) {
	t.Helper()
	s := &server{t: t, routes: routes}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	c := newClient(t, ts.URL+"/3", fakeKeys{v: testKey}, "")
	return s, c
}

func newClient(t *testing.T, base string, keys Keys, language string) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: base, Keys: keys, Language: language, Rate: rate.Inf, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.reqs = append(s.reqs, r.Clone(context.Background()))
	s.mu.Unlock()
	rt, ok := s.routes[strings.TrimPrefix(r.URL.Path, "/3/")]
	if !ok {
		rt = route{status: http.StatusNotFound, file: "error_404.json"}
	}
	body := rt.body
	if rt.file != "" {
		b, err := os.ReadFile(filepath.Join("testdata", rt.file))
		if err != nil {
			s.t.Error(err)
		}
		body = string(b)
	}
	if rt.edit != nil {
		body = rt.edit(body)
	}
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	if rt.status != 0 {
		w.WriteHeader(rt.status)
	}
	_, _ = w.Write([]byte(body))
}

func (s *server) requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Request(nil), s.reqs...)
}

func (s *server) last() *http.Request {
	r := s.requests()
	if len(r) == 0 {
		s.t.Fatal("no request made")
	}
	return r[len(r)-1]
}

func wantQuery(t *testing.T, r *http.Request, want map[string]string) {
	t.Helper()
	q := r.URL.Query()
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("%s: query %s = %q, want %q", r.URL.Path, k, got, v)
		}
	}
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestNewChecksConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no keys":        {},
		"bad language":   {Keys: fakeKeys{}, Language: "english"},
		"http images":    {Keys: fakeKeys{}, ImageBaseURL: "http://image.tmdb.org/t/p/"},
		"bad image size": {Keys: fakeKeys{}, ImageSize: "../x"},
		"bad base":       {Keys: fakeKeys{}, BaseURL: "ftp://x"},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New accepted %+v", name, cfg)
		}
	}
	c, err := New(Config{Keys: fakeKeys{}, ImageSize: "w500"})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ImageURL("/abc.jpg"); got != "https://image.tmdb.org/t/p/w500/abc.jpg" {
		t.Errorf("ImageURL = %q", got)
	}
	if c.Language() != "en-US" {
		t.Errorf("default language %q", c.Language())
	}
}

func TestAppendLimit(t *testing.T) {
	if len(seriesAppend) > maxAppend || len(movieAppend) > maxAppend {
		t.Fatal("append_to_response lists exceed TMDB's 20-item limit")
	}
}

func TestImageURL(t *testing.T) {
	c := newClient(t, DefaultBaseURL, fakeKeys{}, "")
	for path, want := range map[string]string{
		"/abc.jpg":       "https://image.tmdb.org/t/p/original/abc.jpg",
		"/logo_1-x.svg":  "https://image.tmdb.org/t/p/original/logo_1-x.svg",
		"":               "",
		"abc.jpg":        "",
		"/../secret":     "",
		"/a..jpg":        "",
		"/a/b.jpg":       "",
		"/a.jpg?x=1":     "",
		"//evil.com/a":   "",
		"/a b.jpg":       "",
		"/a.jpg#frag":    "",
		"/a\\b.jpg":      "",
		"https://x/a.jp": "",
	} {
		if got := c.ImageURL(path); got != want {
			t.Errorf("ImageURL(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestIsBearerToken(t *testing.T) {
	for key, want := range map[string]bool{
		testToken:    true,
		testKey:      false,
		"eyJ":        false,
		"eyJabc.def": false,
		"":           false,
		"eyJ" + testKey + "." + testKey + "." + testKey: true,
	} {
		if got := IsBearerToken(key); got != want {
			t.Errorf("IsBearerToken(%q) = %v", key, got)
		}
	}
}

func TestAuth(t *testing.T) {
	routes := map[string]route{"search/tv": {file: "search_tv.json"}}
	for _, tc := range []struct {
		name, key string
		bearer    bool
	}{
		{"v3 key", testKey, false},
		{"v4 token", testToken, true},
		{"v3 key with spaces around", " " + testKey + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{t: t, routes: routes}
			ts := httptest.NewServer(s)
			defer ts.Close()
			c := newClient(t, ts.URL+"/3", fakeKeys{v: tc.key}, "")
			if _, err := c.SearchTV(ctx(t), "Breaking Bad", SearchOptions{}); err != nil {
				t.Fatal(err)
			}
			r := s.last()
			auth, q := r.Header.Get("Authorization"), r.URL.Query().Get("api_key")
			if tc.bearer {
				if auth != "Bearer "+testToken || q != "" {
					t.Errorf("token sent as header %q, api_key %q", auth, q)
				}
			} else if auth != "" || q != testKey {
				t.Errorf("key sent as header %q, api_key %q", auth, q)
			}
		})
	}
}

func TestMissingKey(t *testing.T) {
	for name, keys := range map[string]fakeKeys{
		"not set": {err: secrets.ErrNotSet},
		"empty":   {v: "  "},
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{t: t, routes: map[string]route{}}
			ts := httptest.NewServer(s)
			defer ts.Close()
			c := newClient(t, ts.URL+"/3", keys, "")
			_, err := c.Series(ctx(t), "1399")
			if !errors.Is(err, secrets.ErrNotSet) {
				t.Fatalf("err = %v, want ErrNotSet", err)
			}
			for _, want := range []string{"CURATOR_TMDB_API_KEY", "Settings → Metadata providers", "themoviedb.org/settings/api"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q doesn't mention %q", err, want)
				}
			}
			if len(s.requests()) != 0 {
				t.Error("a request was made without a key")
			}
		})
	}
	other := errors.New("database down")
	c := newClient(t, DefaultBaseURL, fakeKeys{err: other}, "")
	if _, err := c.Series(ctx(t), "1399"); !errors.Is(err, other) {
		t.Errorf("err = %v, want the store's error", err)
	}
}

func TestErrors(t *testing.T) {
	_, c := newServer(t, map[string]route{
		"tv/401":    {status: http.StatusUnauthorized, file: "error_401.json"},
		"tv/500":    {body: `{"id": 500, "name": `},
		"tv/501":    {file: "tv_1399.json"}, // answer for another ID
		"movie/401": {status: http.StatusUnauthorized, file: "error_401.json"},
	})
	_, err := c.Series(ctx(t), "401")
	if !errors.Is(err, provider.ErrAuth) {
		t.Fatalf("401: err = %v", err)
	}
	if !strings.Contains(err.Error(), KeyHint) {
		t.Errorf("401 error %q lacks the key hint", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Error("401 error shows the key")
	}
	if _, err := c.Movie(ctx(t), "404"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("404: err = %v", err)
	}
	if _, err := c.Series(ctx(t), "500"); !errors.Is(err, provider.ErrBadResponse) {
		t.Errorf("malformed JSON: err = %v", err)
	}
	if _, err := c.Series(ctx(t), "501"); !errors.Is(err, provider.ErrBadResponse) {
		t.Errorf("wrong ID: err = %v", err)
	}
	for _, bad := range []string{"", "abc", "1/../2", "-1", "12345678901"} {
		if _, err := c.Series(ctx(t), bad); err == nil {
			t.Errorf("Series(%q) accepted", bad)
		}
	}
}

func TestSearchTV(t *testing.T) {
	s, c := newServer(t, map[string]route{"search/tv": {file: "search_tv.json"}})
	p, err := c.SearchTV(ctx(t), " Breaking Bad ", SearchOptions{Year: 2008})
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, s.last(), map[string]string{"query": "Breaking Bad", "first_air_date_year": "2008", "include_adult": "false", "language": "en-US", "page": "1"})
	if p.TotalResults != 1 || p.TotalPages != 1 || len(p.Results) != 1 {
		t.Fatalf("page = %+v", p)
	}
	r := p.Results[0]
	want := metadata.SearchResult{
		Kind: metadata.Series, ID: metadata.ID{Provider: metadata.TMDB, Value: "1396"},
		Name: "Breaking Bad", OriginalName: "Breaking Bad", OriginalLanguage: "en", Year: 2008,
		Poster: "https://image.tmdb.org/t/p/original/ggFHVNu6YYI5L9pCfOacjizRGt.jpg",
	}
	r.Overview = ""
	if !equal(r, want) {
		t.Errorf("result = %+v\nwant %+v", r, want)
	}
	if _, err := c.SearchTV(ctx(t), "  ", SearchOptions{}); err == nil {
		t.Error("empty search accepted")
	}
}

func TestSearchMovie(t *testing.T) {
	s, c := newServer(t, map[string]route{"search/movie": {file: "search_movie.json"}})
	p, err := c.SearchMovie(ctx(t), "Fight Club", SearchOptions{Year: 1999, Page: 2, IncludeAdult: true})
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, s.last(), map[string]string{"primary_release_year": "1999", "include_adult": "true", "page": "2"})
	if len(p.Results) != 3 {
		t.Fatalf("%d results", len(p.Results))
	}
	r := p.Results[0]
	if r.Kind != metadata.Movie || r.ID.Value != "550" || r.Name != "Fight Club" || r.Year != 1999 || r.Rank != 20 {
		t.Errorf("first result = %+v", r)
	}
	if p.Results[1].OriginalLanguage != "zh" || p.Results[1].OriginalName != "屍城" || p.Results[2].Rank != 22 {
		t.Errorf("results = %+v", p.Results[1:])
	}
}

func TestSearchSkipsAdult(t *testing.T) {
	_, c := newServer(t, map[string]route{"search/tv": {file: "search_tv.json", edit: func(s string) string {
		return strings.Replace(s, `"adult": false`, `"adult": true`, 1)
	}}})
	p, err := c.SearchTV(ctx(t), "x", SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Results) != 0 {
		t.Errorf("adult result kept: %+v", p.Results)
	}
}

func TestSeries(t *testing.T) {
	s, c := newServer(t, map[string]route{"tv/1399": {file: "tv_1399.json"}})
	d, err := c.Series(ctx(t), "1399")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(s.requests()); n != 1 {
		t.Errorf("%d requests, want 1 (original language is covered)", n)
	}
	wantQuery(t, s.last(), map[string]string{
		"append_to_response":     "external_ids,alternative_titles,translations,content_ratings,keywords,images,episode_groups,credits",
		"include_image_language": "en,null",
		"language":               "en-US",
	})
	ti := *d
	if ti.Kind != metadata.Series || ti.Source != metadata.TMDB || ti.SourceID != "1399" || ti.Name != "Game of Thrones" {
		t.Errorf("title = %+v", ti)
	}
	wantIDs := []metadata.ID{{Provider: metadata.TMDB, Value: "1399"}, {Provider: metadata.IMDb, Value: "tt0944947"}, {Provider: metadata.TVDB, Value: "121361"}}
	if !equal(ti.IDs, wantIDs) {
		t.Errorf("IDs = %v", ti.IDs)
	}
	if ti.Year != 2011 || !ti.FirstAired.Equal(time.Date(2011, 4, 17, 0, 0, 0, 0, time.UTC)) || ti.Status != metadata.StatusEnded || ti.Runtime != 60 || ti.EpisodeCount != 73 {
		t.Errorf("year %d aired %v status %q runtime %d episodes %d", ti.Year, ti.FirstAired, ti.Status, ti.Runtime, ti.EpisodeCount)
	}
	if !equal(ti.Networks, []string{"HBO"}) || !equal(ti.Countries, []string{"US"}) || !equal(ti.Genres, []string{"Sci-Fi & Fantasy", "Drama", "Action & Adventure"}) || len(ti.Studios) != 4 {
		t.Errorf("networks %v countries %v genres %v studios %v", ti.Networks, ti.Countries, ti.Genres, ti.Studios)
	}
	if !hasAlias(ti.Aliases, metadata.AltTitle{Name: "Froni i shpatave", Country: "AL", Type: metadata.AltRegional}) {
		t.Errorf("aliases = %+v", ti.Aliases)
	}
	if !hasAlias(ti.Aliases, metadata.AltTitle{Name: "ゲーム・オブ・スローンズ", Language: "ja", Country: "JP", Type: metadata.AltTranslation}) {
		t.Errorf("translation alias missing: %+v", ti.Aliases)
	}
	for _, a := range ti.Aliases {
		if a.Name == "" || a.Name == ti.Name {
			t.Errorf("alias %+v kept", a)
		}
	}
	if len(ti.Seasons) != 3 || ti.Seasons[0].Number != 0 || ti.Seasons[1].Name != "Season 1" || len(ti.Seasons[1].Artwork) != 1 || ti.Seasons[1].Artwork[0].Type != metadata.ArtSeason {
		t.Errorf("seasons = %+v", ti.Seasons)
	}
	if !equal(ti.Orderings, []metadata.Ordering{{ID: "5e9077d2e640d600151f32bd", Type: metadata.OrderAired, Name: "Aired Order"}}) {
		t.Errorf("orderings = %+v", ti.Orderings)
	}
	counts := map[metadata.ArtType]int{}
	for _, a := range ti.Artwork {
		counts[a.Type]++
		if !strings.HasPrefix(a.URL, "https://image.tmdb.org/t/p/original/") || a.Width == 0 {
			t.Errorf("artwork %+v", a)
		}
	}
	if counts[metadata.ArtPoster] != 2 || counts[metadata.ArtBackground] != 2 || counts[metadata.ArtLogo] != 2 {
		t.Errorf("artwork counts %v", counts)
	}
	if len(ti.Links) != 0 {
		t.Errorf("http homepage kept: %v", ti.Links)
	}
	if len(ti.Tags) != 6 || ti.Tags[0] != (metadata.Tag{Name: "based on novel or book"}) {
		t.Errorf("tags = %v", ti.Tags)
	}
	if len(ti.Certifications) != 4 || ti.Certifications[0] != (metadata.Certification{Country: "DE", Rating: "16"}) {
		t.Errorf("certifications = %v", ti.Certifications)
	}
}

func TestSeriesOriginalLanguageImages(t *testing.T) {
	s := &server{t: t, routes: map[string]route{
		"tv/1399": {file: "tv_1399.json", edit: func(s string) string {
			return strings.Replace(s, `"original_language": "en"`, `"original_language": "ja"`, 1)
		}},
		"tv/1399/images": {file: "tv_1399_images.json"},
	}}
	ts := httptest.NewServer(s)
	defer ts.Close()
	c := newClient(t, ts.URL+"/3", fakeKeys{v: testKey}, "de-DE")
	d, err := c.Series(ctx(t), "1399")
	if err != nil {
		t.Fatal(err)
	}
	reqs := s.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2", len(reqs))
	}
	wantQuery(t, reqs[0], map[string]string{"include_image_language": "de,en,null", "language": "de-DE"})
	wantQuery(t, reqs[1], map[string]string{"include_image_language": "ja", "api_key": testKey})
	posters := 0
	for _, a := range d.Artwork {
		if a.Type == metadata.ArtPoster {
			posters++
		}
	}
	if posters != 3 {
		t.Errorf("%d posters, want 3 after merging", posters)
	}
}

func TestSeason(t *testing.T) {
	s, c := newServer(t, map[string]route{"tv/1399/season/1": {file: "tv_1399_season_1.json"}})
	se, err := c.Season(ctx(t), "1399", 1)
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, s.last(), map[string]string{"language": "en-US"})
	if se.Number != 1 || se.Name != "Season 1" || len(se.Episodes) != 3 {
		t.Fatalf("season = %+v", se)
	}
	e := se.Episodes[0]
	want := metadata.Episode{
		SourceID: "63056", Season: 1, Number: 1, Name: "Winter Is Coming", Overview: e.Overview,
		Aired: time.Date(2011, 4, 17, 0, 0, 0, 0, time.UTC), Runtime: 62,
		Still: "https://image.tmdb.org/t/p/original/9hGF3WUkBf7cSjMg0cdMDHJkByd.jpg",
	}
	if !equal(e, want) || e.Overview == "" {
		t.Errorf("episode = %+v", e)
	}
	if last := se.Episodes[2]; last.Number != 10 || last.Finale != "season" {
		t.Errorf("finale = %+v", last)
	}
	if _, err := c.Season(ctx(t), "1399", 2); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing season: err = %v", err)
	}
}

func TestEpisodeGroups(t *testing.T) {
	_, c := newServer(t, map[string]route{"tv/1399/episode_groups": {file: "tv_1399_episode_groups.json"}})
	o, err := c.EpisodeGroups(ctx(t), "1399")
	if err != nil {
		t.Fatal(err)
	}
	if !equal(o, []metadata.Ordering{{ID: "5e9077d2e640d600151f32bd", Type: metadata.OrderAired, Name: "Aired Order"}}) {
		t.Errorf("orderings = %+v", o)
	}
}

func TestOrderingTypes(t *testing.T) {
	want := []metadata.OrderingType{metadata.OrderOther, metadata.OrderAired, metadata.OrderAbsolute, metadata.OrderDVD, metadata.OrderDigital, metadata.OrderStoryArc, metadata.OrderProduction, metadata.OrderAlternate, metadata.OrderOther}
	for n, w := range want {
		if got := orderingType(n); got != w {
			t.Errorf("type %d = %q, want %q", n, got, w)
		}
	}
}

func TestEpisodeGroup(t *testing.T) {
	const id = "5acf93e60e0a26346d0000ce"
	s, c := newServer(t, map[string]route{"tv/episode_group/" + id: {file: "episode_group.json"}})
	o, seasons, err := c.EpisodeGroup(ctx(t), id)
	if err != nil {
		t.Fatal(err)
	}
	if s.last().URL.Query().Has("language") {
		t.Error("language sent to an endpoint that doesn't take it")
	}
	if o != (metadata.Ordering{ID: id, Type: metadata.OrderDigital, Name: "Netflix Collections"}) {
		t.Errorf("ordering = %+v", o)
	}
	if len(seasons) != 2 || seasons[0].Number != 1 || seasons[0].Name != "First Cup" || seasons[1].Number != 2 {
		t.Fatalf("seasons = %+v", seasons)
	}
	got := []string{}
	for _, se := range seasons {
		for _, e := range se.Episodes {
			got = append(got, e.SourceID)
			if e.Absolute != 0 {
				t.Errorf("absolute set in a digital ordering: %+v", e)
			}
		}
	}
	if len(got) != 4 {
		t.Errorf("episodes = %v", got)
	}
	if e := seasons[0].Episodes[1]; e.Season != 1 || e.Number != 2 || e.SourceID != "1033379" {
		t.Errorf("second episode = %+v", e)
	}
}

func TestAbsoluteEpisodeGroup(t *testing.T) {
	const id = "5acf93e60e0a26346d0000ce"
	_, c := newServer(t, map[string]route{"tv/episode_group/" + id: {file: "episode_group.json", edit: func(s string) string {
		return strings.Replace(s, `"type": 4`, `"type": 2`, 1)
	}}})
	o, seasons, err := c.EpisodeGroup(ctx(t), id)
	if err != nil {
		t.Fatal(err)
	}
	if o.Type != metadata.OrderAbsolute {
		t.Fatalf("type = %q", o.Type)
	}
	n := 0
	for _, se := range seasons {
		for _, e := range se.Episodes {
			n++
			if e.Absolute != n {
				t.Errorf("episode %s absolute %d, want %d", e.SourceID, e.Absolute, n)
			}
		}
	}
}

func TestMovie(t *testing.T) {
	s, c := newServer(t, map[string]route{"movie/11": {file: "movie_11.json"}})
	d, err := c.Movie(ctx(t), "11")
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, s.last(), map[string]string{
		"append_to_response":     "external_ids,alternative_titles,translations,release_dates,keywords,images,credits",
		"include_image_language": "en,null",
		"language":               "en-US",
	})
	ti := *d
	if ti.Kind != metadata.Movie || ti.Name != "Star Wars" || ti.Year != 1977 || ti.Runtime != 121 || ti.Status != metadata.StatusEnded {
		t.Errorf("title = %+v", ti)
	}
	if !equal(ti.IDs, []metadata.ID{{Provider: metadata.TMDB, Value: "11"}, {Provider: metadata.IMDb, Value: "tt0076759"}}) {
		t.Errorf("IDs = %v", ti.IDs)
	}
	if ti.Collection == nil || *ti.Collection != (metadata.Collection{ID: "10", Name: "Star Wars Collection"}) {
		t.Errorf("collection = %+v", ti.Collection)
	}
	if !equal(ti.Studios, []string{"Lucasfilm Ltd.", "20th Century Fox"}) || !equal(ti.Countries, []string{"US"}) {
		t.Errorf("studios %v countries %v", ti.Studios, ti.Countries)
	}
	if !hasAlias(ti.Aliases, metadata.AltTitle{Name: "Mo'adon Krav", Country: "IL", Type: metadata.AltRegional}) {
		t.Errorf("aliases = %+v", ti.Aliases)
	}
	want := []metadata.Certification{{Country: "CH", Rating: "18"}, {Country: "NL", Rating: "16"}, {Country: "US", Rating: "R"}}
	if !equal(ti.Certifications, want) {
		t.Errorf("certifications = %v, want %v", ti.Certifications, want)
	}
	if len(ti.Tags) != 3 || ti.Tags[0].Name == "" {
		t.Errorf("tags = %v", ti.Tags)
	}
	if len(ti.Artwork) != 3 {
		t.Errorf("artwork = %+v", ti.Artwork)
	}
}

func TestCollection(t *testing.T) {
	_, c := newServer(t, map[string]route{"collection/10": {file: "collection_10.json"}})
	col, err := c.Collection(ctx(t), "10")
	if err != nil {
		t.Fatal(err)
	}
	if col.ID != "10" || col.Name != "Star Wars Collection" || len(col.Parts) != 2 || len(col.Artwork) != 2 {
		t.Fatalf("collection = %+v", col)
	}
	if p := col.Parts[1]; p.Kind != metadata.Movie || p.ID.Value != "1891" || p.Name != "The Empire Strikes Back" || p.Year != 1980 {
		t.Errorf("part = %+v", p)
	}
}

func TestFind(t *testing.T) {
	s, c := newServer(t, map[string]route{
		"find/tt17663992": {file: "find_imdb.json"},
		"find/81189":      {file: "find_tvdb.json"},
	})
	got, err := c.Find(ctx(t), FromIMDb, "tt17663992")
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, s.last(), map[string]string{"external_source": "imdb_id", "language": "en-US"})
	if len(got) != 1 || got[0].Kind != metadata.Movie || got[0].ID.Value != "934433" || got[0].Name != "Scream VI" {
		t.Errorf("imdb find = %+v", got)
	}
	got, err = c.Find(ctx(t), FromTVDB, "81189")
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, s.last(), map[string]string{"external_source": "tvdb_id"})
	if len(got) != 1 || got[0].Kind != metadata.Series || got[0].ID.Value != "1396" {
		t.Errorf("tvdb find = %+v", got)
	}
	for _, bad := range []struct {
		src ExternalSource
		id  string
	}{{FromIMDb, "0944947"}, {FromIMDb, "tt1/../2"}, {FromTVDB, "tt1"}, {"wikidata_id", "Q1"}} {
		if _, err := c.Find(ctx(t), bad.src, bad.id); err == nil {
			t.Errorf("Find(%s, %q) accepted", bad.src, bad.id)
		}
	}
}

func TestChanges(t *testing.T) {
	s := &server{t: t, routes: map[string]route{
		"tv/changes":    {file: "tv_changes_1.json"},
		"movie/changes": {file: "movie_changes_1.json"},
	}}
	// Page 2 of the TV feed comes from its own file.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3/tv/changes" && r.URL.Query().Get("page") == "2" {
			s.routes = map[string]route{"tv/changes": {file: "tv_changes_2.json"}, "movie/changes": {file: "movie_changes_1.json"}}
			defer func() {
				s.routes = map[string]route{"tv/changes": {file: "tv_changes_1.json"}, "movie/changes": {file: "movie_changes_1.json"}}
			}()
		}
		s.ServeHTTP(w, r)
	}))
	defer ts.Close()
	c := newClient(t, ts.URL+"/3", fakeKeys{v: testKey}, "")

	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	ids, err := c.Changes(ctx(t), metadata.Series, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if !equal(ids, []string{"225591", "220819", "203857", "1063", "225601"}) {
		t.Errorf("ids = %v", ids)
	}
	reqs := s.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2", len(reqs))
	}
	wantQuery(t, reqs[0], map[string]string{"start_date": "2026-12-01", "end_date": "2026-12-15", "page": "1"})
	wantQuery(t, reqs[1], map[string]string{"page": "2"})
	if reqs[0].URL.Query().Has("language") {
		t.Error("language sent to the change feed")
	}

	ids, err = c.Changes(ctx(t), metadata.Movie, start, end)
	if err != nil || len(ids) != 3 {
		t.Errorf("movie changes = %v, %v", ids, err)
	}
	if _, err := c.Changes(ctx(t), metadata.Series, start, start.AddDate(0, 0, 15)); err == nil {
		t.Error("15-day window accepted")
	}
	if _, err := c.Changes(ctx(t), metadata.Series, end, start); err == nil {
		t.Error("end before start accepted")
	}
}

func TestKeyNeverInErrors(t *testing.T) {
	// A network failure's url.Error carries the full URL; the provider
	// layer must strip it.
	c := newClient(t, "http://127.0.0.1:1/3", fakeKeys{v: testKey}, "")
	_, err := c.SearchTV(ctx(t), "x", SearchOptions{})
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), "api_key") {
		t.Errorf("error shows the key: %v", err)
	}
	var u *url.Error
	if errors.As(err, &u) {
		t.Errorf("error wraps a url.Error with the full URL: %v", u)
	}
}

func hasAlias(list []metadata.AltTitle, a metadata.AltTitle) bool {
	for _, x := range list {
		if x == a {
			return true
		}
	}
	return false
}

func equal(a, b any) bool { return reflect.DeepEqual(a, b) }

func TestDisplayCreditsAndRating(t *testing.T) {
	var reply movieAnswer
	if err := json.Unmarshal([]byte(`{"vote_average":8.2,"credits":{"cast":[{"name":"Actor","character":"Lead"}],"crew":[{"name":"Writer","job":"Screenplay"}]}}`), &reply); err != nil {
		t.Fatal(err)
	}
	var title metadata.Title
	reply.Credits.apply(&title, reply.Rating)
	if title.Rating != 8.2 || len(title.Cast) != 1 || title.Cast[0].Role != "Lead" || len(title.Crew) != 1 || title.Crew[0].Role != "Screenplay" {
		t.Fatal(title)
	}
}
