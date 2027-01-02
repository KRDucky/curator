package indexer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

const testKey = "s3cret+key/=="

const capsXML = `<?xml version="1.0" encoding="UTF-8"?>
<caps><server title="Example"/><limits default="50" max="100"/>
<searching>
 <search available="yes" supportedParams="q" searchEngine="raw"/>
 <tv-search available="yes" supportedParams="q,season,ep,tvdbid"/>
 <movie-search available="no" supportedParams="q,imdbid"/>
</searching>
<categories><category id="5000" name="TV"><subcat id="5040" name="HD"/><subcat id="5070" name="Anime"/></category>
<category id="2000" name="Movies"/><category id="oops" name="Broken"/></categories></caps>`

const usenetXML = `<?xml version="1.0"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<newznab:response offset="0" total="2417"/>
<newznab:apilimits apiCurrent="12" apiMax="100" grabCurrent="3" grabMax="5"/>
<item><title> Show.S01E02.1080p.WEB-DL.H264-GRP </title><guid isPermaLink="true">https://nzb.example/details/abc</guid>
 <link>https://nzb.example/getnzb/abc.nzb&amp;i=1&amp;r=KEY</link><comments>https://nzb.example/details/abc#comments</comments>
 <pubDate>Mon, 21 Dec 2026 10:00:00 +0000</pubDate>
 <enclosure url="https://nzb.example/getnzb/abc.nzb&amp;i=1&amp;r=KEY" length="1000" type="application/x-nzb"/>
 <newznab:attr name="category" value="5000"/><newznab:attr name="category" value="5040"/>
 <newznab:attr name="size" value="2147483648"/><newznab:attr name="usenetdate" value="Sun, 20 Dec 2026 09:00:00 +0000"/>
 <newznab:attr name="tvdbid" value="12345"/><newznab:attr name="imdb" value="0098765"/><newznab:attr name="tmdbid" value="0"/>
 <newznab:attr name="language" value="English, German"/><newznab:attr name="prematch" value="1"/><newznab:attr name="nuked" value="1"/>
 <newznab:attr name="subs" value="English"/><newznab:attr name="password" value="1"/><newznab:attr name="grabs" value="7"/></item>
<item><title></title><link>https://nzb.example/x</link></item>
<item><title>No.Link</title></item>
<item><title>Bad.Link</title><link>file:///etc/passwd</link></item>
</channel></rss>`

const torrentXML = `<?xml version="1.0"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>
<item><title>[Grp] Anime - 01 (1080p)</title><guid>https://t.example/1</guid><size>734003200</size>
 <pubDate>Mon, 21 Dec 2026 10:00:00 +0000</pubDate><link>https://jackett.example/dl/x?jackett_apikey=KEY</link>
 <enclosure url="https://jackett.example/dl/x?jackett_apikey=KEY" length="0" type="application/x-bittorrent"/>
 <torznab:attr name="seeders" value="10"/><torznab:attr name="leechers" value="4"/><torznab:attr name="infohash" value="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"/>
 <torznab:attr name="downloadvolumefactor" value="0"/><torznab:attr name="uploadvolumefactor" value="2"/>
 <torznab:attr name="minimumratio" value="1.5"/><torznab:attr name="minimumseedtime" value="172800"/><torznab:attr name="tag" value="Internal"/></item>
<item><title>Magnet.Only</title><guid>2</guid><link>magnet:?xt=urn:btih:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB&amp;dn=x</link>
 <torznab:attr name="seeders" value="junk"/><torznab:attr name="infohash" value="not a hash"/></item>
</channel></rss>`

func serveFeed(t *testing.T, h http.HandlerFunc) Feed {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return Feed{Name: "Example", Protocol: profile.Usenet, URL: s.URL + "/api", Key: testKey}
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(body))
	}
}

func TestCaps(t *testing.T) {
	var got url.Values
	f := serveFeed(t, func(w http.ResponseWriter, r *http.Request) { got = r.URL.Query(); answer(capsXML)(w, r) })
	c, err := NewClient("Curator/test").Caps(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("t") != "caps" || got.Get("apikey") != testKey {
		t.Errorf("asked with %v", got)
	}
	if !c.Search.Available || !c.TV.Available || c.Movie.Available || !slices.Equal(c.TV.Params, []string{"q", "season", "ep", "tvdbid"}) {
		t.Errorf("modes %+v", c)
	}
	if !c.RawSearch || c.PageSize != 100 {
		t.Errorf("raw %v, page %d", c.RawSearch, c.PageSize)
	}
	want := []Category{{5000, "TV"}, {5040, "TV/HD"}, {5070, "TV/Anime"}, {2000, "Movies"}}
	if !slices.Equal(c.Categories, want) {
		t.Errorf("categories %v", c.Categories)
	}
}

func TestSearchSendsOnlyWhatIsAsked(t *testing.T) {
	var got url.Values
	f := serveFeed(t, func(w http.ResponseWriter, r *http.Request) { got = r.URL.Query(); answer(usenetXML)(w, r) })
	f.URL += "?indexers=one"
	_, err := NewClient("").Search(context.Background(), f, Query{Mode: ModeTV, Text: "Show & Tell", Season: "1", Episode: "2",
		IDs: []metadata.ID{{Provider: metadata.TVDB, Value: "12345"}, {Provider: metadata.IMDb, Value: "tt0098765"}}, Categories: []int{5040, 5070}, Limit: 50, Offset: 100})
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{"t": {"tvsearch"}, "q": {"Show & Tell"}, "season": {"1"}, "ep": {"2"}, "tvdbid": {"12345"}, "imdbid": {"0098765"},
		"cat": {"5040,5070"}, "limit": {"50"}, "offset": {"100"}, "extended": {"1"}, "apikey": {testKey}, "indexers": {"one"}}
	if got.Encode() != want.Encode() {
		t.Errorf("asked %s\nwant  %s", got.Encode(), want.Encode())
	}
}

func TestUsenetResults(t *testing.T) {
	p, err := NewClient("").Search(context.Background(), serveFeed(t, answer(usenetXML)), Query{Mode: ModeSearch})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Results) != 1 || len(p.Skipped) != 3 || p.Total != 2417 {
		t.Fatalf("%d results, skipped %v, total %d", len(p.Results), p.Skipped, p.Total)
	}
	r := p.Results[0]
	if r.Name != "Show.S01E02.1080p.WEB-DL.H264-GRP" || r.Size != 2147483648 || !r.Password || r.Grabs != 7 || r.InfoURL != "https://nzb.example/details/abc" {
		t.Errorf("result %+v", r)
	}
	if r.DownloadURL != "https://nzb.example/getnzb/abc.nzb&i=1&r=KEY" {
		t.Errorf("download %q", r.DownloadURL)
	}
	if !r.Published.Equal(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("published %v: the usenet date counts, not the listing's", r.Published)
	}
	if want := []metadata.ID{{Provider: metadata.TVDB, Value: "12345"}, {Provider: metadata.IMDb, Value: "tt0098765"}}; !slices.Equal(r.IDs, want) {
		t.Errorf("IDs %v", r.IDs)
	}
	if want := []customformat.Flag{customformat.FlagScene, customformat.FlagNuked, customformat.FlagSubtitles}; !slices.Equal(r.Flags, want) {
		t.Errorf("flags %v", r.Flags)
	}
	if len(r.Languages) != 2 || r.Languages[0].String() != "English" || r.Languages[1].String() != "German" {
		t.Errorf("languages %v", r.Languages)
	}
	if !slices.Equal(r.Categories, []int{5000, 5040}) {
		t.Errorf("categories %v", r.Categories)
	}
	if l := p.Limits; l.APIUsed != 12 || l.APIMax != 100 || l.GrabsUsed != 3 || l.GrabsMax != 5 {
		t.Errorf("limits %+v", l)
	}
}

func TestTorrentResults(t *testing.T) {
	f := serveFeed(t, answer(torrentXML))
	f.Protocol = profile.Torrent
	p, err := NewClient("").Search(context.Background(), f, Query{Mode: ModeSearch})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Results) != 2 {
		t.Fatalf("results %+v, skipped %v", p.Results, p.Skipped)
	}
	r := p.Results[0]
	if r.Seeders == nil || *r.Seeders != 10 || r.Peers == nil || *r.Peers != 14 || r.Hash != strings.Repeat("a", 40) || r.Size != 734003200 {
		t.Errorf("torrent %+v", r)
	}
	if r.MinRatio != 1.5 || r.MinSeedTime != 48*time.Hour {
		t.Errorf("seeding %v %v", r.MinRatio, r.MinSeedTime)
	}
	if want := []customformat.Flag{customformat.FlagFreeleech, customformat.FlagDoubleUpload, customformat.FlagInternal}; !slices.Equal(r.Flags, want) {
		t.Errorf("flags %v", r.Flags)
	}
	m := p.Results[1]
	if m.Seeders != nil || m.Hash != strings.Repeat("b", 40) || !strings.HasPrefix(m.DownloadURL, "magnet:") {
		t.Errorf("magnet %+v: an unknown seeder count isn't zero, and the hash is in the link", m)
	}
}

func TestWrongProtocolSaysSo(t *testing.T) {
	f := serveFeed(t, answer(torrentXML)) // a torrent feed added as Newznab
	_, err := NewClient("").Search(context.Background(), f, Query{Mode: ModeSearch})
	if err == nil || !strings.Contains(err.Error(), "Torznab") {
		t.Errorf("error %v", err)
	}
}

func TestFailures(t *testing.T) {
	status := func(code int, header, value, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			if header != "" {
				w.Header().Set(header, value)
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	for name, c := range map[string]struct {
		h     http.HandlerFunc
		kind  Kind
		retry time.Duration
	}{
		"key refused":         {answer(`<error code="100" description="Incorrect user credentials"/>`), KeyRefused, 0},
		"key refused by HTTP": {status(401, "", "", "no"), KeyRefused, 0},
		"error with status":   {status(403, "", "", `<error code="101" description="Account suspended"/>`), KeyRefused, 0},
		"request limit":       {answer(`<error code="500" description="Request limit reached"/>`), LimitReached, 0},
		"download limit":      {answer(`<error code="501" description="Download limit reached"/>`), LimitReached, 0},
		"429 with time":       {status(429, "Retry-After", "7200", ""), LimitReached, 2 * time.Hour},
		"503 with time":       {status(503, "Retry-After", "90", ""), Unavailable, 90 * time.Second},
		"server error":        {status(502, "", "", ""), Unavailable, 0},
		"no such function":    {answer(`<error code="203" description="Function not available"/>`), Refused, 0},
		"a web page":          {answer(`<!DOCTYPE html><html><body>Sign in</body></html>`), BadAnswer, 0},
		"cut off":             {answer(usenetXML[:900]), BadAnswer, 0},
		"empty":               {answer(""), BadAnswer, 0},
		"not found":           {status(404, "", "", ""), BadAnswer, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewClient("").Search(context.Background(), serveFeed(t, c.h), Query{Mode: ModeSearch})
			var e *Error
			if !errors.As(err, &e) || e.Kind != c.kind || e.RetryAfter != c.retry {
				t.Fatalf("got %#v (%v), want %s after %v", e, err, c.kind, c.retry)
			}
		})
	}
}

// An indexer can put the key it was sent in what it answers.
func TestErrorsNeverShowTheKey(t *testing.T) {
	enc := url.QueryEscape(testKey)
	for name, h := range map[string]http.HandlerFunc{
		"echoed": answer(`<error code="100" description="bad key ` + testKey + ` or ` + enc + `"/>`),
		"location": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://[bad/?k="+enc)
			w.WriteHeader(302)
		},
		"loop": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.String(), http.StatusFound) },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewClient("").Search(context.Background(), serveFeed(t, h), Query{Mode: ModeSearch})
			if err == nil {
				t.Fatal("no error")
			}
			for _, k := range []string{testKey, enc, url.PathEscape(testKey)} {
				if strings.Contains(err.Error(), k) {
					t.Errorf("the key is in %q", err)
				}
			}
		})
	}
	f := Feed{Name: "Gone", Protocol: profile.Usenet, URL: "http://127.0.0.1:1/api", Key: testKey}
	if _, err := NewClient("").Caps(context.Background(), f); err == nil || strings.Contains(err.Error(), "apikey") {
		t.Errorf("error %v", err)
	}
}

func TestRedirectDoesNotPassTheKeyOn(t *testing.T) {
	var referer, query string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		referer, query = r.Referer(), r.URL.RawQuery
		answer(usenetXML)(w, r)
	}))
	defer other.Close()
	f := serveFeed(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/moved", http.StatusFound)
	})
	if _, err := NewClient("").Search(context.Background(), f, Query{Mode: ModeSearch}); err != nil {
		t.Fatal(err)
	}
	if referer != "" || query != "" {
		t.Errorf("the other server saw referer %q, query %q", referer, query)
	}
}

func TestAnswerSizeIsCapped(t *testing.T) {
	c := NewClient("")
	c.maxBody = 500
	_, err := c.Search(context.Background(), serveFeed(t, answer(usenetXML)), Query{Mode: ModeSearch})
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("error %v", err)
	}
}

func TestOldCharset(t *testing.T) {
	body := "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><rss><channel><item><title>Am\xe9lie.2001</title><link>https://x.example/1</link></item></channel></rss>"
	p, err := NewClient("").Search(context.Background(), serveFeed(t, answer(body)), Query{Mode: ModeSearch})
	if err != nil || len(p.Results) != 1 || p.Results[0].Name != "Amélie.2001" {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestLimitDates(t *testing.T) {
	for in, want := range map[string]time.Time{
		"Mon, 20 Apr 26 03:20:41 +0200":   time.Date(2026, 4, 20, 1, 20, 41, 0, time.UTC),
		"Mon, 20 Apr 2026 03:20:41 +0200": time.Date(2026, 4, 20, 1, 20, 41, 0, time.UTC),
		"Mon, 20 Apr 2026 03:20:41 GMT":   time.Date(2026, 4, 20, 3, 20, 41, 0, time.UTC),
		"2026-04-20T03:20:41Z":            time.Date(2026, 4, 20, 3, 20, 41, 0, time.UTC),
		"yesterday":                       {},
	} {
		if got := parseDate(in); !got.Equal(want) {
			t.Errorf("%q is %v, want %v", in, got, want)
		}
	}
}

func FuzzParseFeed(f *testing.F) {
	for _, s := range []string{usenetXML, torrentXML, capsXML, `<error code="100"/>`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, p := range []profile.Protocol{profile.Usenet, profile.Torrent} {
			page, err := parsePage(Feed{Name: "x", Protocol: p}, b)
			if err != nil {
				continue
			}
			for _, r := range page.Results {
				if r.Name == "" || r.DownloadURL == "" || r.Size < 0 || (r.Hash != "" && !hashPattern.MatchString(r.Hash)) {
					t.Fatalf("result %+v", r)
				}
			}
		}
		_, _ = parseCaps(Feed{Name: "x"}, b)
	})
}
