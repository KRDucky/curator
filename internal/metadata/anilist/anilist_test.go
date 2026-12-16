package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// fake is an AniList stand-in. route picks the answer for each request.
type fake struct {
	t     *testing.T
	mu    sync.Mutex
	reqs  []gqlRequest
	route func(r gqlRequest) (status int, fixture string, body string)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/" {
		f.t.Errorf("got %s %s, want POST /", r.Method, r.URL.Path)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		f.t.Errorf("Content-Type = %q", ct)
	}
	if ua := r.Header.Get("User-Agent"); ua != "Curator-test" {
		f.t.Errorf("User-Agent = %q", ua)
	}
	data, _ := io.ReadAll(r.Body)
	var req gqlRequest
	if err := json.Unmarshal(data, &req); err != nil {
		f.t.Errorf("request body isn't JSON: %v", err)
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	status, fixture, body := f.route(req)
	if fixture != "" {
		b, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			f.t.Fatal(err)
		}
		body = string(b)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-RateLimit-Remaining", "25")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (f *fake) last() gqlRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

// byVariables serves the recorded fixture for the request's variables.
func byVariables(r gqlRequest) (int, string, string) {
	if s, ok := r.Variables["search"].(string); ok {
		switch s {
		case "Frieren":
			return 200, "search_frieren.json", ""
		case "Spy x Family":
			return 200, "search_spyxfamily.json", ""
		}
		return 200, "", `{"data":{"Page":{"media":[]}}}`
	}
	if _, ok := r.Variables["ids"]; ok {
		return 200, "batch.json", ""
	}
	switch fmt.Sprint(r.Variables["id"]) {
	case "154587":
		return 200, "media_frieren.json", ""
	case "21519":
		return 200, "media_kiminonawa.json", ""
	case "150672":
		return 200, "media_oshinoko.json", ""
	}
	return 404, "media_notfound.json", ""
}

func newTest(t *testing.T, route func(gqlRequest) (int, string, string)) (*Client, *fake) {
	t.Helper()
	f := &fake{t: t, route: route}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, UserAgent: "Curator-test", HTTP: srv.Client(), Rate: rate.Inf})
	if err != nil {
		t.Fatal(err)
	}
	return c, f
}

func TestSearch(t *testing.T) {
	c, f := newTest(t, byVariables)
	ctx := context.Background()

	got, err := c.Search(ctx, "Frieren", SearchOptions{PerPage: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d results, want 5", len(got))
	}
	first := got[0]
	want := metadata.SearchResult{
		Kind:             metadata.Series,
		ID:               metadata.ID{Provider: metadata.AniList, Value: "154587"},
		Name:             "Frieren: Beyond Journey’s End",
		OriginalName:     "葬送のフリーレン",
		OriginalLanguage: "ja",
		Year:             2023,
		Poster:           "https://s4.anilist.co/file/anilistcdn/media/anime/cover/medium/bx154587-qQTzQnEJJ3oB.jpg",
		Format:           metadata.FormatTV,
		Rank:             0,
	}
	if !strings.HasPrefix(first.Overview, "The adventure is over") || strings.Contains(first.Overview, "<br>") {
		t.Errorf("Overview = %q", first.Overview)
	}
	first.Overview = ""
	wantAliases := []metadata.AltTitle{{Name: "Sousou no Frieren", Type: metadata.AltRomaji}, {Name: "葬送のフリーレン", Type: metadata.AltNative}}
	if !slices.Equal(first.Aliases, wantAliases) {
		t.Errorf("Aliases = %+v", first.Aliases)
	}
	first.Aliases = nil
	if fmt.Sprintf("%+v", first) != fmt.Sprintf("%+v", want) {
		t.Errorf("first result\n got %+v\nwant %+v", first, want)
	}
	// An entry without an English title falls back to romaji, and ranks
	// follow AniList's order.
	if got[2].Name != "Sousou no Frieren: ●● no Mahou" || got[2].Format != metadata.FormatONA || got[2].Rank != 2 {
		t.Errorf("third result = %+v", got[2])
	}
	// A date with no day still gives the year.
	if got[1].Year != 2027 {
		t.Errorf("second result year = %d", got[1].Year)
	}

	req := f.last()
	if req.Variables["isAdult"] != false {
		t.Errorf("isAdult = %v, want false by default", req.Variables["isAdult"])
	}
	if req.Variables["perPage"] != float64(5) {
		t.Errorf("perPage = %v", req.Variables["perPage"])
	}
	if _, ok := req.Variables["formats"]; ok {
		t.Error("formats sent without being asked for")
	}
	if !strings.Contains(req.Query, "type: ANIME") || !strings.Contains(req.Query, "format_in: $formats") {
		t.Errorf("query = %s", req.Query)
	}

	spy, err := c.Search(ctx, "Spy x Family", SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(spy) != 5 || spy[0].ID.Value != "140960" || spy[0].Name != "SPY x FAMILY" || spy[0].OriginalName != "SPY×FAMILY" {
		t.Errorf("Spy x Family results = %+v", spy)
	}
	if f.last().Variables["perPage"] != float64(10) {
		t.Errorf("default perPage = %v", f.last().Variables["perPage"])
	}
}

func TestSearchOptions(t *testing.T) {
	c, f := newTest(t, byVariables)
	ctx := context.Background()

	if _, err := c.Search(ctx, "Kimi no Na wa", SearchOptions{Formats: []metadata.Format{metadata.FormatMovie, metadata.FormatTVShort}, Adult: true, PerPage: 500}); err != nil {
		t.Fatal(err)
	}
	req := f.last()
	if _, ok := req.Variables["isAdult"]; ok {
		t.Error("isAdult sent when adult titles are allowed")
	}
	if req.Variables["perPage"] != float64(MaxPerPage) {
		t.Errorf("perPage = %v, want %d", req.Variables["perPage"], MaxPerPage)
	}
	if fmt.Sprint(req.Variables["formats"]) != "[MOVIE TV_SHORT]" {
		t.Errorf("formats = %v", req.Variables["formats"])
	}

	if _, err := c.Search(ctx, "x", SearchOptions{Formats: []metadata.Format{"manga"}}); err == nil {
		t.Error("unknown format accepted")
	}
	if _, err := c.Search(ctx, "", SearchOptions{}); err == nil {
		t.Error("empty search accepted")
	}
}

func TestTitleSeries(t *testing.T) {
	c, f := newTest(t, byVariables)
	got, err := c.Title(context.Background(), "154587")
	if err != nil {
		t.Fatal(err)
	}
	if req := f.last(); req.Variables["id"] != float64(154587) || !strings.Contains(req.Query, "fragment media on Media") {
		t.Errorf("request = %+v", req)
	}

	check := func(name string, got, want any) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("Kind", got.Kind, metadata.Series)
	check("Source", got.Source, metadata.AniList)
	check("SourceID", got.SourceID, "154587")
	check("IDs", got.IDs, []metadata.ID{{Provider: metadata.AniList, Value: "154587"}, {Provider: metadata.MAL, Value: "52991"}})
	check("Name", got.Name, "Frieren: Beyond Journey’s End")
	check("OriginalName", got.OriginalName, "葬送のフリーレン")
	check("OriginalLanguage", got.OriginalLanguage, "ja")
	check("Year", got.Year, 2023)
	check("FirstAired", got.FirstAired, time.Date(2023, 9, 29, 0, 0, 0, 0, time.UTC))
	check("Status", got.Status, metadata.StatusEnded)
	check("Format", got.Format, metadata.FormatTV)
	check("EpisodeCount", got.EpisodeCount, 28)
	check("Runtime", got.Runtime, 24)
	check("Genres", got.Genres, []string{"Adventure", "Drama", "Fantasy"})
	check("Countries", got.Countries, []string{"JP"})
	check("Studios", got.Studios, []string{"MADHOUSE"})
	check("Adult", got.Adult, false)
	check("UpdatedAt", got.UpdatedAt, time.Unix(1797415222, 0).UTC())
	check("Artwork", got.Artwork, []metadata.Artwork{
		{Type: metadata.ArtPoster, URL: "https://s4.anilist.co/file/anilistcdn/media/anime/cover/large/bx154587-qQTzQnEJJ3oB.jpg"},
		{Type: metadata.ArtBanner, URL: "https://s4.anilist.co/file/anilistcdn/media/anime/banner/154587-ivXNJ23SM1xB.jpg"},
	})

	wantOverview := "The adventure is over but life goes on"
	if !strings.HasPrefix(got.Overview, wantOverview) || !strings.HasSuffix(got.Overview, "beginning a new adventure…\n\n(Source: Crunchyroll)") {
		t.Errorf("Overview = %q", got.Overview)
	}

	// Aliases: romaji, native, then synonyms.
	if len(got.Aliases) != 17 {
		t.Errorf("got %d aliases, want 17: %+v", len(got.Aliases), got.Aliases)
	}
	check("Aliases[0]", got.Aliases[0], metadata.AltTitle{Name: "Sousou no Frieren", Type: metadata.AltRomaji})
	check("Aliases[1]", got.Aliases[1], metadata.AltTitle{Name: "葬送のフリーレン", Type: metadata.AltNative})
	check("Aliases[2]", got.Aliases[2], metadata.AltTitle{Name: "Frieren at the Funeral", Type: metadata.AltSynonym})

	// The manga source is left out; anime relations keep their type.
	wantRel := []metadata.Relation{
		{Type: metadata.RelOther, Kind: metadata.Series, Format: metadata.FormatMusic, ID: metadata.ID{Provider: metadata.AniList, Value: "169811"}, Name: "The Brave"},
		{Type: metadata.RelSideStory, Kind: metadata.Series, Format: metadata.FormatONA, ID: metadata.ID{Provider: metadata.AniList, Value: "170068"}, Name: "Sousou no Frieren: ●● no Mahou"},
		{Type: metadata.RelOther, Kind: metadata.Series, Format: metadata.FormatMusic, ID: metadata.ID{Provider: metadata.AniList, Value: "175691"}, Name: "Sunny"},
		{Type: metadata.RelSequel, Kind: metadata.Series, Format: metadata.FormatTV, ID: metadata.ID{Provider: metadata.AniList, Value: "182255"}, Name: "Frieren: Beyond Journey’s End Season 2"},
		{Type: metadata.RelSideStory, Kind: metadata.Series, Format: metadata.FormatONA, ID: metadata.ID{Provider: metadata.AniList, Value: "189513"}, Name: "Sousou no Frieren: ●● no Mahou Part 2"},
	}
	check("Relations", got.Relations, wantRel)

	if len(got.Links) != 5 || got.Links[0] != (metadata.Link{Site: "Official Site", URL: "https://frieren-anime.jp/"}) || got.Links[2].Site != "Crunchyroll" {
		t.Errorf("Links = %+v", got.Links)
	}
}

func TestTitleMovie(t *testing.T) {
	c, _ := newTest(t, byVariables)
	got, err := c.Title(context.Background(), "21519")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != metadata.Movie || got.Format != metadata.FormatMovie || got.Name != "Your Name." || got.OriginalName != "君の名は。" {
		t.Errorf("movie = %+v", got)
	}
	if got.Runtime != 107 || got.EpisodeCount != 1 || got.Year != 2016 || got.Studios[0] != "CoMix Wave" {
		t.Errorf("runtime %d, episodes %d, year %d, studios %v", got.Runtime, got.EpisodeCount, got.Year, got.Studios)
	}
	// <i>…</i> and <br> are gone, paragraphs kept.
	if strings.ContainsAny(got.Overview, "<>") || !strings.Contains(got.Overview, "architecture.\n\nOne day") || !strings.Contains(got.Overview, "\n\nKimi no Na wa. revolves") {
		t.Errorf("Overview = %q", got.Overview)
	}
	// The official site is plain http, so it's dropped.
	for _, l := range got.Links {
		if !strings.HasPrefix(l.URL, "https://") {
			t.Errorf("non-https link kept: %+v", l)
		}
	}
	if len(got.Links) != 4 {
		t.Errorf("Links = %+v", got.Links)
	}
	// Two manga relations are left out; the movies keep Kind Movie.
	if len(got.Relations) != 3 {
		t.Fatalf("Relations = %+v", got.Relations)
	}
	if r := got.Relations[1]; r.Kind != metadata.Movie || r.Format != metadata.FormatMovie || r.Name != "Weathering With You" || r.Type != metadata.RelOther {
		t.Errorf("relation = %+v", r)
	}
}

func TestTitleManySynonyms(t *testing.T) {
	c, _ := newTest(t, byVariables)
	got, err := c.Title(context.Background(), "150672")
	if err != nil {
		t.Fatal(err)
	}
	var syn []string
	for _, a := range got.Aliases {
		if a.Type == metadata.AltSynonym {
			syn = append(syn, a.Name)
		}
	}
	if len(syn) != 13 || !slices.Contains(syn, "我推的孩子") || !slices.Contains(syn, "【OSHI NO KO】") {
		t.Errorf("synonyms = %q", syn)
	}
	// Doga Kobo is listed twice; the publishers aren't animation studios.
	if !slices.Equal(got.Studios, []string{"Doga Kobo"}) {
		t.Errorf("Studios = %q", got.Studios)
	}
	if got.Name != "OSHI NO KO" || got.Aliases[0] != (metadata.AltTitle{Name: "[Oshi no Ko]", Type: metadata.AltRomaji}) {
		t.Errorf("Name %q, Aliases[0] %+v", got.Name, got.Aliases[0])
	}
}

func TestTitles(t *testing.T) {
	c, f := newTest(t, byVariables)
	got, err := c.Titles(context.Background(), []string{"154587", "21519", "150672", "999999999"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, ti := range got {
		ids = append(ids, ti.SourceID)
	}
	if !slices.Equal(ids, []string{"21519", "150672", "154587"}) {
		t.Errorf("ids = %v", ids)
	}
	if got[0].Kind != metadata.Movie || got[2].Relations[3].Type != metadata.RelSequel {
		t.Errorf("batch titles not fully converted: %+v", got[0])
	}
	req := f.last()
	if ids, _ := json.Marshal(req.Variables["ids"]); string(ids) != "[154587,21519,150672,999999999]" || req.Variables["perPage"] != float64(MaxBatch) {
		t.Errorf("variables = %v", req.Variables)
	}
	if !strings.Contains(req.Query, "id_in: $ids") {
		t.Errorf("query = %s", req.Query)
	}

	n := len(f.reqs)
	if got, err := c.Titles(context.Background(), nil); err != nil || got != nil {
		t.Errorf("empty batch = %v, %v", got, err)
	}
	many := make([]string, MaxBatch+1)
	for i := range many {
		many[i] = fmt.Sprint(i + 1)
	}
	if _, err := c.Titles(context.Background(), many); err == nil {
		t.Error("batch over the cap accepted")
	}
	if _, err := c.Titles(context.Background(), []string{"1", "abc"}); err == nil {
		t.Error("bad ID accepted")
	}
	if len(f.reqs) != n {
		t.Error("invalid batches still called AniList")
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		fixture string
		body    string
		is      error
		text    string
	}{
		{name: "not found (404)", status: 404, fixture: "media_notfound.json", is: provider.ErrNotFound},
		{name: "not found in a 200", status: 200, body: `{"errors":[{"message":"Not Found.","status":404}],"data":{"Media":null}}`, is: provider.ErrNotFound},
		{name: "null media", status: 200, body: `{"data":{"Media":null}}`, is: provider.ErrNotFound},
		{name: "bad query (400)", status: 400, fixture: "bad_query.json", text: `AniList refused the query: Cannot query field "nosuchfield" on type "Media".`},
		{name: "bad query without a message (400)", status: 400, body: `{"errors":[]}`, text: "AniList refused the query (a Curator bug"},
		{name: "bad query, not JSON (400)", status: 400, body: `<html>Bad Request</html>`, text: "AniList refused the query (a Curator bug"},
		{name: "other GraphQL error", status: 200, body: `{"errors":[{"message":"Internal\nproblem","status":500}],"data":null}`, text: "AniList error: Internal problem"},
		{name: "malformed JSON", status: 200, body: `{"data":{"Media":`, is: provider.ErrBadResponse},
		{name: "wrong shape", status: 200, body: `{"data":{"Media":{"id":"x"}}}`, is: provider.ErrBadResponse},
		{name: "no data", status: 200, body: `{"data":null}`, is: provider.ErrBadResponse},
		{name: "media without ID", status: 200, body: `{"data":{"Media":{"title":{"romaji":"x"}}}}`, is: provider.ErrBadResponse},
		{name: "media without a name", status: 200, body: `{"data":{"Media":{"id":5}}}`, is: provider.ErrBadResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newTest(t, func(gqlRequest) (int, string, string) { return tc.status, tc.fixture, tc.body })
			_, err := c.Title(context.Background(), "5")
			if err == nil {
				t.Fatal("no error")
			}
			var pe *provider.Error
			if !errors.As(err, &pe) {
				t.Errorf("error %v isn't a *provider.Error", err)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("error %v isn't %v", err, tc.is)
			}
			if tc.is != provider.ErrNotFound && errors.Is(err, provider.ErrNotFound) {
				t.Errorf("error %v is wrongly not-found", err)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("error %q doesn't say %q", err, tc.text)
			}
		})
	}

	c, _ := newTest(t, byVariables)
	for _, id := range []string{"", "0", "-3", "12a", "１２"} {
		if _, err := c.Title(context.Background(), id); err == nil {
			t.Errorf("ID %q accepted", id)
		}
	}
}

func TestOddValues(t *testing.T) {
	body := `{"data":{"Media":{"id":7,"type":"ANIME","format":"WEIRD","status":"SOMETHING","title":{"romaji":" Name ","native":"Name"},
	"synonyms":["", "Name", "  ", "Other"],"startDate":{"year":2020,"month":2,"day":31},"episodes":-4,"duration":999999,"countryOfOrigin":"jp",
	"genres":["A","A",""],"coverImage":{"extraLarge":"","large":"http://x/y.jpg"},"bannerImage":"javascript:alert(1)",
	"studios":{"edges":[{"isMain":true,"node":null}]},
	"relations":{"edges":[{"relationType":"SEQUEL","node":null},{"relationType":"NEW","node":{"id":9,"type":"ANIME","format":"OVA","title":{}}}]},
	"externalLinks":[{"site":"","url":"https://a.example/"},{"site":"S","url":"https://user:pw@b.example/"},{"site":"T","url":"https://c.example/x"}]}}}`
	c, _ := newTest(t, func(gqlRequest) (int, string, string) { return 200, "", body })
	got, err := c.Title(context.Background(), "7")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Name" || got.Format != "" || got.Status != metadata.StatusUnknown || got.Kind != metadata.Series {
		t.Errorf("basics = %+v", got)
	}
	if got.Year != 2020 || !got.FirstAired.IsZero() || got.EpisodeCount != 0 || got.Runtime != 0 || got.Countries != nil {
		t.Errorf("year %d, aired %v, episodes %d, runtime %d, countries %v", got.Year, got.FirstAired, got.EpisodeCount, got.Runtime, got.Countries)
	}
	if len(got.Aliases) != 2 || got.Aliases[1].Name != "Other" {
		t.Errorf("Aliases = %+v", got.Aliases)
	}
	if !slices.Equal(got.Genres, []string{"A"}) || got.Artwork != nil || got.Studios != nil {
		t.Errorf("genres %v, artwork %v, studios %v", got.Genres, got.Artwork, got.Studios)
	}
	if len(got.Relations) != 1 || got.Relations[0].Type != metadata.RelOther || got.Relations[0].Name != "" {
		t.Errorf("Relations = %+v", got.Relations)
	}
	if len(got.Links) != 1 || got.Links[0].Site != "T" {
		t.Errorf("Links = %+v", got.Links)
	}
}

func TestHoldBack(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	cases := []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{"plenty left", h("X-RateLimit-Remaining", "25"), 0},
		{"no header", h(), 0},
		{"one left, reset given", h("X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "1800000020"), 20 * time.Second},
		{"none left, no reset", h("X-RateLimit-Remaining", "0"), time.Minute},
		{"reset far away is capped", h("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1800009999"), time.Minute},
		{"reset passed", h("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1799999990"), 0},
		{"unreadable reset", h("X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "soon"), time.Minute},
	}
	for _, tc := range cases {
		if got := holdBack(tc.h, now); got != tc.want {
			t.Errorf("%s: holdBack = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStripHTML(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain", "plain"},
		{"a<br>b", "a\nb"},
		{"a\n<br><br>\nb", "a\n\nb"},
		{"a<br />\n<br />\n<br>\n<br>b", "a\n\nb"},
		{"<i>Kimi no Na wa.</i> is <b>good</b> &amp; &quot;fun&quot; &#39;x&#39;", `Kimi no Na wa. is good & "fun" 'x'`},
		{"<p>one</p><p>two</p>", "one\ntwo"},
		{"  spaced  \n  lines ", "spaced\nlines"},
		{"ctrl\x00char", "ctrl char"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := stripHTML(tc.in); got != tc.want {
			t.Errorf("stripHTML(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	long := strings.Repeat("x", 3*maxOverview)
	if got := []rune(stripHTML(long)); len(got) != maxOverview+1 {
		t.Errorf("long overview kept %d runes", len(got))
	}
}

func TestHTTPSURL(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://s4.anilist.co/a.jpg": true,
		"http://s4.anilist.co/a.jpg":  false,
		"//s4.anilist.co/a.jpg":       false,
		"/a.jpg":                      false,
		"javascript:alert(1)":         false,
		"https://u:p@host/":           false,
		"":                            false,
	} {
		if _, got := httpsURL(in); got != ok {
			t.Errorf("httpsURL(%q) ok = %v, want %v", in, got, ok)
		}
	}
}

func TestNewDefaults(t *testing.T) {
	c, err := New(Config{})
	if err != nil || c.p.Name() != "AniList" {
		t.Fatalf("New = %v, %v", c, err)
	}
	if _, err := New(Config{BaseURL: "ftp://x"}); err == nil {
		t.Error("bad base URL accepted")
	}
}

func TestTagsConverted(t *testing.T) {
	var m media
	raw := `{"id":1,"type":"ANIME","format":"TV","title":{"romaji":"X"},"tags":[
		{"name":"Isekai","rank":91,"isGeneralSpoiler":false,"isMediaSpoiler":false},
		{"name":"Tragedy","rank":40,"isGeneralSpoiler":false,"isMediaSpoiler":true},
		{"name":"Isekai","rank":10},{"name":"  ","rank":50},{"name":"Odd","rank":250}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	ti, ok := m.title()
	if !ok {
		t.Fatal("title() refused it")
	}
	want := []metadata.Tag{{Name: "Isekai", Rank: 91}, {Name: "Tragedy", Rank: 40, Spoiler: true}, {Name: "Odd", Rank: 100}}
	if !reflect.DeepEqual(ti.Tags, want) {
		t.Fatalf("Tags = %+v", ti.Tags)
	}
}
