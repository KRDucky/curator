// Package indexer searches Newznab and Torznab feeds: ones the user adds by
// hand, and those Jackett and NZBHydra2 list (DESIGN.md "Indexers").
//
// Client speaks the protocol and keeps nothing. Store keeps the indexers, what
// they were asked today and how they failed. Service puts the two together.
//
// What an indexer answers is untrusted, and so are the links in it. A link
// often holds the user's key or passkey: Result.DownloadURL is never logged.
package indexer

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/encoding/htmlindex"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/profile"
)

const (
	callTimeout  = 60 * time.Second // an indexer manager may ask a slow site first
	maxAnswer    = 16 << 20
	maxRedirects = 5
)

// Feed is where and how to ask one indexer.
type Feed struct {
	Name     string // for messages
	Protocol profile.Protocol
	URL      string // the API endpoint; a query in it is kept
	Key      string // "" for none
}

// Mode is the kind of search, Newznab's t parameter.
type Mode string

const (
	ModeSearch Mode = "search"
	ModeTV     Mode = "tvsearch"
	ModeMovie  Mode = "movie"
)

// Query is one search. Without Text and IDs it lists the newest releases.
type Query struct {
	Mode   Mode
	Text   string
	Season string // text: "2026" with Episode "12/28" asks for a daily show
	// Episode is the episode in Season.
	Episode    string
	Year       int
	IDs        []metadata.ID // others than Newznab has a parameter for are left out
	Categories []int
	Limit      int
	Offset     int
}

// idParams are Newznab's names for provider IDs. The first is the one asked
// with; results come with any of them.
var idParams = []struct {
	provider metadata.Provider
	names    []string
}{
	{metadata.TVDB, []string{"tvdbid"}},
	{metadata.IMDb, []string{"imdbid", "imdb"}},
	{metadata.TMDB, []string{"tmdbid"}},
	{metadata.TVMaze, []string{"tvmazeid"}},
}

// IDParam is Newznab's parameter for the provider's IDs, or "".
func IDParam(p metadata.Provider) string {
	for _, x := range idParams {
		if x.provider == p {
			return x.names[0]
		}
	}
	return ""
}

func (q Query) values() url.Values {
	v := url.Values{"t": {string(q.Mode)}, "extended": {"1"}}
	set := func(name, value string) {
		if value != "" {
			v.Set(name, value)
		}
	}
	number := func(name string, n int) {
		if n > 0 {
			v.Set(name, strconv.Itoa(n))
		}
	}
	set("q", strings.TrimSpace(q.Text))
	set("season", q.Season)
	set("ep", q.Episode)
	number("year", q.Year)
	number("limit", q.Limit)
	number("offset", q.Offset)
	for _, id := range q.IDs {
		if p := IDParam(id.Provider); p != "" {
			v.Set(p, strings.TrimPrefix(id.Value, "tt"))
		}
	}
	var cats []string
	for _, c := range q.Categories {
		cats = append(cats, strconv.Itoa(c))
	}
	set("cat", strings.Join(cats, ","))
	return v
}

// Capability is whether a kind of search works, and its parameters.
type Capability struct {
	Available bool     `json:"available,omitempty"`
	Params    []string `json:"params,omitempty"`
}

// Has reports whether the search takes the parameter.
func (c Capability) Has(param string) bool { return c.Available && slices.Contains(c.Params, param) }

// Category is one the indexer sorts releases into.
type Category struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Caps is what an indexer can do.
type Caps struct {
	Search     Capability `json:"search"`
	TV         Capability `json:"tv"`
	Movie      Capability `json:"movie"`
	RawSearch  bool       `json:"raw_search,omitempty"` // it matches text as given, punctuation too
	PageSize   int        `json:"page_size,omitempty"`  // 0 is unknown
	Categories []Category `json:"categories,omitempty"`
}

// Limits is what the indexer says of the user's allowance. Zero is unknown.
type Limits struct {
	APIUsed, APIMax, GrabsUsed, GrabsMax int
	// Oldest are when the oldest request counted was made: a day later there
	// is room again.
	OldestAPI, OldestGrab time.Time
}

// Result is one release an indexer offers.
type Result struct {
	GUID string
	Name string
	// DownloadURL is http(s), or magnet for a torrent. It may hold a key.
	DownloadURL string
	InfoURL     string // the release's page; "" for none
	Size        int64  // 0 is unknown
	Published   time.Time
	Categories  []int
	Grabs       int
	Password    bool // the archive needs one
	Flags       []customformat.Flag
	Languages   []language.Language
	IDs         []metadata.ID

	// For torrents. Seeders and Peers are nil when the indexer doesn't say.
	Seeders, Peers *int
	Hash           string // lower-case info hash; "" is unknown
	MinRatio       float64
	MinSeedTime    time.Duration
}

// Page is an answer to a search.
type Page struct {
	Results []Result
	Total   int      // in all pages; 0 is unknown
	Skipped []string // entries Curator couldn't use, and why
	Limits  Limits
}

// Kind says what went wrong with a call.
type Kind string

const (
	Unavailable  Kind = "unavailable"   // no answer, or a server error
	KeyRefused   Kind = "key_refused"   // the user has to act
	LimitReached Kind = "limit_reached" // it told Curator to wait
	BadAnswer    Kind = "bad_answer"    // not a feed, as when the URL is wrong
	Refused      Kind = "refused"       // it can't do what was asked
)

// Error is a failed call, for the user to read. It never holds the key.
type Error struct {
	Indexer    string
	Kind       Kind
	Reason     string
	RetryAfter time.Duration // how long the indexer asked for; 0 if it didn't
}

func (e *Error) Error() string { return e.Indexer + ": " + e.Reason }

// Client asks indexers. It is safe for concurrent use.
type Client struct {
	http      *http.Client
	userAgent string
	maxBody   int64
	maxFile   int64
}

// NewClient returns a Client that names itself userAgent.
func NewClient(userAgent string) *Client {
	return &Client{userAgent: userAgent, maxBody: maxAnswer, maxFile: maxFile, http: &http.Client{
		Timeout: callTimeout,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			// Go fills in the previous URL, and with it the key.
			r.Header.Del("Referer")
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			return nil
		},
	}}
}

// Caps asks what the indexer can do.
func (c *Client) Caps(ctx context.Context, f Feed) (Caps, error) {
	b, err := c.get(ctx, f, url.Values{"t": {"caps"}})
	if err != nil {
		return Caps{}, err
	}
	caps, err := parseCaps(f, b)
	return caps, f.hide(err)
}

// Search asks for one page of releases.
func (c *Client) Search(ctx context.Context, f Feed, q Query) (Page, error) {
	b, err := c.get(ctx, f, q.values())
	if err != nil {
		return Page{}, err
	}
	p, err := parsePage(f, b)
	return p, f.hide(err)
}

func (f Feed) fail(k Kind, format string, a ...any) *Error {
	return &Error{Indexer: f.Name, Kind: k, Reason: fmt.Sprintf(format, a...)}
}

// hide takes the key out of an error: an indexer may repeat what it was sent.
func (f Feed) hide(err error) error {
	var e *Error
	if !errors.As(err, &e) || f.Key == "" {
		return err
	}
	for _, k := range []string{f.Key, url.QueryEscape(f.Key), url.PathEscape(f.Key)} {
		e.Reason = strings.ReplaceAll(e.Reason, k, "•••")
	}
	return e
}

func (c *Client) get(ctx context.Context, f Feed, v url.Values) ([]byte, error) {
	b, err := c.fetch(ctx, f, v)
	return b, f.hide(err)
}

func (c *Client) fetch(ctx context.Context, f Feed, v url.Values) ([]byte, error) {
	u, err := parseURL(f.URL)
	if err != nil {
		return nil, f.fail(BadAnswer, "%v", err)
	}
	q := u.Query()
	for k, x := range v {
		q[k] = x
	}
	if f.Key != "" {
		q.Set("apikey", f.Key)
	}
	u.RawQuery = q.Encode()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, f.fail(BadAnswer, "the URL can't be used")
	}
	r.Header.Set("Accept", "application/rss+xml, application/xml, text/xml, */*;q=0.1")
	if c.userAgent != "" {
		r.Header.Set("User-Agent", c.userAgent)
	}
	resp, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, f.fail(Unavailable, "%s", networkReason(u.Host, err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, f.fail(Unavailable, "the answer was cut off")
	case int64(len(b)) > c.maxBody:
		return nil, f.fail(BadAnswer, "the answer is larger than %d MiB", c.maxBody>>20)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return b, nil
	}
	// Many send Newznab's own error with an HTTP one, and it says more.
	e := f.statusError(resp.StatusCode)
	var own *Error
	if errors.As(f.feedError(b), &own) {
		if own.Kind != Refused || e.Kind == BadAnswer {
			e.Kind = own.Kind
		}
		e.Reason = own.Reason
	}
	e.RetryAfter = retryAfter(resp.Header.Get("Retry-After"), time.Now())
	return nil, e
}

func (f Feed) statusError(status int) *Error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return f.fail(KeyRefused, "the API key was refused (HTTP %d); copy it again from the indexer", status)
	case status == http.StatusTooManyRequests:
		return f.fail(LimitReached, "too many requests (HTTP 429)")
	case status == http.StatusNotFound:
		return f.fail(BadAnswer, "nothing is at this address (HTTP 404); check the URL and API path")
	case status >= 500:
		return f.fail(Unavailable, "the indexer had an error (HTTP %d)", status)
	}
	return f.fail(BadAnswer, "unexpected answer (HTTP %d); check the URL and API path", status)
}

// networkReason leaves out the URL, which has the key, and says what to do.
func networkReason(host string, err error) string {
	var dns *net.DNSError
	var op *net.OpError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return "can't find " + host + "; check the name, and that Curator's container is on the same Docker network"
	case errors.As(err, &ne) && ne.Timeout():
		return host + " didn't answer in time"
	case errors.As(err, &op) && op.Op == "dial":
		return "can't connect to " + host + "; check the address and port, and that Curator's container can reach it"
	case strings.Contains(err.Error(), "x509") || strings.Contains(err.Error(), "tls:"):
		return "the secure connection to " + host + " failed; check its certificate, or whether the URL should be http"
	case strings.Contains(err.Error(), "too many redirects"):
		return host + " keeps redirecting; check the URL"
	}
	return "no usable answer from " + host
}

func parseURL(s string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, refuse("the URL must start with http:// or https:// and name a server")
	}
	if u.User != nil {
		return nil, refuse("the URL can't hold a user name or password")
	}
	return u, nil
}

func retryAfter(s string, now time.Time) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return time.Duration(min(max(n, 0), 366*24*3600)) * time.Second
	}
	if t, err := http.ParseTime(s); err == nil {
		return max(t.Sub(now), 0)
	}
	return 0
}

type xmlError struct {
	XMLName     xml.Name
	Code        string `xml:"code,attr"`
	Description string `xml:"description,attr"`
}

func decode(b []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		e, err := htmlindex.Get(label)
		if err != nil {
			return nil, err
		}
		return e.NewDecoder().Reader(in), nil
	}
	return d.Decode(v)
}

// feedError is the error the answer holds instead of a feed, or nil.
func (f Feed) feedError(b []byte) error {
	var x xmlError
	if decode(b, &x) != nil || !strings.EqualFold(x.XMLName.Local, "error") {
		return nil
	}
	code, _ := strconv.Atoi(x.Code)
	what := clean(x.Description)
	if what == "" {
		what = "error " + clean(x.Code)
	}
	low := strings.ToLower(what)
	switch {
	case code >= 100 && code < 200, f.Key == "" && (low == "missing parameter" || strings.Contains(low, "apikey")):
		return f.fail(KeyRefused, "the indexer refused the API key: %s", what)
	case code == 500 || code == 501, strings.Contains(low, "limit reached"):
		return f.fail(LimitReached, "the indexer says: %s", what)
	}
	return f.fail(Refused, "the indexer says: %s", what)
}

// clean makes an indexer's text fit to show: one short line.
func clean(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

type xmlCaps struct {
	XMLName xml.Name `xml:"caps"`
	Limits  struct {
		Default string `xml:"default,attr"`
		Max     string `xml:"max,attr"`
	} `xml:"limits"`
	Searching struct {
		Search xmlMode `xml:"search"`
		TV     xmlMode `xml:"tv-search"`
		Movie  xmlMode `xml:"movie-search"`
	} `xml:"searching"`
	Categories []struct {
		ID   string `xml:"id,attr"`
		Name string `xml:"name,attr"`
		Subs []struct {
			ID   string `xml:"id,attr"`
			Name string `xml:"name,attr"`
		} `xml:"subcat"`
	} `xml:"categories>category"`
}

type xmlMode struct {
	Available string `xml:"available,attr"`
	Params    string `xml:"supportedParams,attr"`
	Engine    string `xml:"searchEngine,attr"`
}

func (m xmlMode) capability() Capability {
	c := Capability{Available: strings.EqualFold(m.Available, "yes")}
	for p := range strings.SplitSeq(m.Params, ",") {
		if p = strings.ToLower(clean(p)); p != "" && c.Available {
			c.Params = append(c.Params, p)
		}
	}
	if c.Available && len(c.Params) == 0 {
		c.Params = []string{"q"}
	}
	return c
}

func parseCaps(f Feed, b []byte) (Caps, error) {
	if err := f.feedError(b); err != nil {
		return Caps{}, err
	}
	var x xmlCaps
	if err := decode(b, &x); err != nil {
		return Caps{}, f.notAFeed(b)
	}
	return x.caps(), nil
}

func (x xmlCaps) caps() Caps {
	c := Caps{Search: x.Searching.Search.capability(), TV: x.Searching.TV.capability(), Movie: x.Searching.Movie.capability(),
		RawSearch: strings.EqualFold(x.Searching.Search.Engine, "raw"), PageSize: max(number(x.Limits.Max), number(x.Limits.Default))}
	for _, cat := range x.Categories {
		if id := number(cat.ID); id > 0 {
			c.Categories = append(c.Categories, Category{ID: id, Name: clean(cat.Name)})
		}
		for _, sub := range cat.Subs {
			if id := number(sub.ID); id > 0 {
				c.Categories = append(c.Categories, Category{ID: id, Name: clean(cat.Name + "/" + sub.Name)})
			}
		}
	}
	return c
}

func (f Feed) notAFeed(b []byte) *Error {
	if len(bytes.TrimSpace(b)) == 0 {
		return f.fail(BadAnswer, "the answer was empty; check the URL and API path")
	}
	if head := bytes.ToLower(b[:min(len(b), 1024)]); bytes.Contains(head, []byte("<html")) || bytes.Contains(head, []byte("<!doctype html")) {
		return f.fail(BadAnswer, "a web page came back instead of a feed; check the URL and API path")
	}
	return f.fail(BadAnswer, "the answer isn't a feed Curator can read, or it was cut off")
}

type xmlFeed struct {
	XMLName xml.Name `xml:"rss"`
	Channel *struct {
		Response struct {
			Total string `xml:"total,attr"`
		} `xml:"response"`
		Limits struct {
			Attrs []xml.Attr `xml:",any,attr"`
		} `xml:"apilimits"`
		Items []xmlItem `xml:"item"`
	} `xml:"channel"`
}

type xmlItem struct {
	Title      string   `xml:"title"`
	GUID       string   `xml:"guid"`
	Links      []string `xml:"link"`
	Comments   string   `xml:"comments"`
	Date       string   `xml:"pubDate"`
	Size       string   `xml:"size"`
	Languages  []string `xml:"language"`
	Enclosures []struct {
		URL    string `xml:"url,attr"`
		Length string `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	Attrs []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"`
}

func (it xmlItem) all(name string) []string {
	var out []string
	for _, a := range it.Attrs {
		if v := strings.TrimSpace(a.Value); v != "" && strings.EqualFold(a.Name, name) {
			out = append(out, v)
		}
	}
	return out
}

func (it xmlItem) attr(names ...string) string {
	for _, n := range names {
		if v := it.all(n); len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

const (
	torrentType = "application/x-bittorrent"
	nzbType     = "application/x-nzb"
)

func parsePage(f Feed, b []byte) (Page, error) {
	if err := f.feedError(b); err != nil {
		return Page{}, err
	}
	var x xmlFeed
	if err := decode(b, &x); err != nil || x.Channel == nil {
		return Page{}, f.notAFeed(b)
	}
	p := Page{Total: number(x.Channel.Response.Total)}
	for _, a := range x.Channel.Limits.Attrs {
		switch strings.ToLower(a.Name.Local) {
		case "apicurrent":
			p.Limits.APIUsed = number(a.Value)
		case "apimax":
			p.Limits.APIMax = number(a.Value)
		case "grabcurrent":
			p.Limits.GrabsUsed = number(a.Value)
		case "grabmax":
			p.Limits.GrabsMax = number(a.Value)
		case "apioldesttime":
			p.Limits.OldestAPI = parseDate(a.Value)
		case "graboldesttime":
			p.Limits.OldestGrab = parseDate(a.Value)
		}
	}
	want, wrong, add := nzbType, torrentType, "Torznab"
	if f.Protocol == profile.Torrent {
		want, wrong, add = torrentType, nzbType, "Newznab"
	}
	var right, other int
	for _, it := range x.Channel.Items {
		for _, e := range it.Enclosures {
			switch {
			case strings.EqualFold(e.Type, want):
				right++
			case strings.EqualFold(e.Type, wrong):
				other++
			}
		}
	}
	if right == 0 && other > 0 {
		return Page{}, f.fail(BadAnswer, "this is a %s feed; add it as %s instead", add, add)
	}
	for i, it := range x.Channel.Items {
		r, err := it.result(f.Protocol)
		if err != nil {
			name := clean(it.Title)
			if name == "" {
				name = fmt.Sprintf("entry %d", i+1)
			}
			p.Skipped = append(p.Skipped, name+": "+err.Error())
			continue
		}
		p.Results = append(p.Results, r)
	}
	return p, nil
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (it xmlItem) result(proto profile.Protocol) (Result, error) {
	r := Result{GUID: strings.TrimSpace(it.GUID), Name: strings.TrimSpace(it.Title), Grabs: number(it.attr("grabs"))}
	if r.Name == "" {
		return r, errors.New("it has no name")
	}
	if len(r.Name) > 2000 || strings.ContainsFunc(r.Name, unicode.IsControl) {
		return r, errors.New("its name isn't a release name")
	}
	torrent := proto == profile.Torrent
	var links []string
	for _, e := range it.Enclosures {
		links = append(links, e.URL)
	}
	links = append(links, it.Links...)
	if torrent {
		links = append(links, it.attr("magneturl"))
	}
	for _, l := range links {
		if l = strings.TrimSpace(l); usableLink(l, torrent) {
			r.DownloadURL = l
			break
		}
	}
	if r.DownloadURL == "" {
		return r, errors.New("it has no link Curator can download")
	}
	if r.GUID == "" {
		r.GUID = r.DownloadURL
	}
	if page := strings.TrimSuffix(strings.TrimSpace(it.Comments), "#comments"); usableLink(page, false) {
		r.InfoURL = page
	}

	r.Size = size(it.attr("size"))
	if r.Size == 0 {
		r.Size = size(it.Size)
	}
	for _, e := range it.Enclosures {
		if r.Size == 0 {
			r.Size = size(e.Length)
		}
	}
	r.Published = parseDate(it.Date)
	if !torrent {
		if d := parseDate(it.attr("usenetdate")); !d.IsZero() {
			r.Published = d
		}
	}
	for _, c := range it.all("category") {
		if n := number(c); n > 0 && !slices.Contains(r.Categories, n) {
			r.Categories = append(r.Categories, n)
		}
	}
	for _, x := range idParams {
		if n := number(strings.TrimPrefix(it.attr(x.names...), "tt")); n > 0 {
			v := strconv.Itoa(n)
			if x.provider == metadata.IMDb {
				v = fmt.Sprintf("tt%07d", n)
			}
			r.IDs = append(r.IDs, metadata.ID{Provider: x.provider, Value: v})
		}
	}
	langs := it.all("language")
	if len(langs) == 0 {
		langs = it.Languages
	}
	for _, s := range langs {
		for name := range strings.SplitSeq(s, ",") {
			if l, ok := language.FindISOByNameSeries(strings.TrimSpace(name)); ok && !slices.Contains(r.Languages, l) {
				r.Languages = append(r.Languages, l)
			}
		}
	}
	// 1 is a password, 2 an archive in the archive, which hides one.
	r.Password = number(it.attr("password")) > 0

	if torrent {
		it.torrent(&r)
	} else {
		r.Flags = it.usenetFlags()
	}
	return r, nil
}

func usableLink(s string, magnet bool) bool {
	if magnet && strings.HasPrefix(strings.ToLower(s), "magnet:?") {
		return magnetHash(s) != ""
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// magnetHash is the v1 info hash in a magnet link, as hex, or "". Some give it
// in base32.
func magnetHash(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		if h, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:"); ok {
			return infoHash(h)
		}
	}
	return ""
}

// infoHash is a v1 info hash as lower-case hex, or "" if s isn't one.
func infoHash(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) == 32 {
		if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(s)); err == nil {
			return hex.EncodeToString(b)
		}
	}
	if !hashPattern.MatchString(s) {
		return ""
	}
	return s
}

// The flags are read as Sonarr's Newznab and Torznab parsers read them.
func (it xmlItem) usenetFlags() []customformat.Flag {
	var out []customformat.Flag
	if it.attr("prematch") == "1" || it.attr("haspretime") == "1" {
		out = append(out, customformat.FlagScene)
	}
	if it.attr("nuked") == "1" {
		out = append(out, customformat.FlagNuked)
	}
	if it.attr("subs") != "" {
		out = append(out, customformat.FlagSubtitles)
	}
	return out
}

func (it xmlItem) torrent(r *Result) {
	count := func(name string) *int {
		n, err := strconv.Atoi(it.attr(name))
		if err != nil || n < 0 {
			return nil
		}
		return &n
	}
	r.Seeders, r.Peers = count("seeders"), count("peers")
	if l := count("leechers"); r.Peers == nil && r.Seeders != nil && l != nil {
		n := *r.Seeders + *l
		r.Peers = &n
	}
	r.Hash = infoHash(it.attr("infohash"))
	if r.Hash == "" {
		r.Hash = magnetHash(r.DownloadURL)
	}
	if v, err := strconv.ParseFloat(it.attr("minimumratio"), 64); err == nil && v > 0 && v < 1000 {
		r.MinRatio = v
	}
	r.MinSeedTime = time.Duration(min(number(it.attr("minimumseedtime")), 366*24*3600)) * time.Second

	factor := func(name string) float64 {
		if v, err := strconv.ParseFloat(it.attr(name), 64); err == nil {
			return v
		}
		return 1
	}
	switch factor("downloadvolumefactor") {
	case 0:
		r.Flags = append(r.Flags, customformat.FlagFreeleech)
	case 0.25:
		r.Flags = append(r.Flags, customformat.FlagFreeleech75)
	case 0.5:
		r.Flags = append(r.Flags, customformat.FlagHalfleech)
	case 0.75:
		r.Flags = append(r.Flags, customformat.FlagFreeleech25)
	}
	if factor("uploadvolumefactor") == 2 {
		r.Flags = append(r.Flags, customformat.FlagDoubleUpload)
	}
	tags := it.all("tag")
	tagged := func(name string) bool {
		return slices.ContainsFunc(tags, func(s string) bool { return strings.EqualFold(s, name) })
	}
	if tagged("internal") {
		r.Flags = append(r.Flags, customformat.FlagInternal)
	}
	if tagged("scene") {
		r.Flags = append(r.Flags, customformat.FlagScene)
	}
}

// number is a count or numeric ID; anything else is 0.
func number(s string) int {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	if err != nil || n < 0 {
		return 0
	}
	return int(n)
}

func size(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// parseDate reads the dates feeds have. Rate limits come with two-digit years.
func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
		"Mon, 2 Jan 06 15:04:05 -0700", "2 Jan 2006 15:04:05 -0700", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
