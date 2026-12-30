// Package tmdb is Curator's client for The Movie Database (TMDB) API v3.
//
// It covers search (TV and movies), series details with seasons, episodes
// and episode groups (alternative orderings), movie details with their
// collection, collection details, lookups by IMDb or TVDB ID through /find,
// and the TV and movie change feeds. Answers are converted into Curator's own
// types (package metadata); TMDB's JSON never leaves this package.
//
// The client is pure: HTTP in, Curator types out. It keeps no cache and no
// state beyond the shared rate limiter. The key is read from Keys on every
// call, so a key changed in Settings takes effect at once. A v3 API key goes
// in the api_key query parameter, a v4 read access token in an
// Authorization: Bearer header; which one is used is decided by its shape.
// Neither ever appears in errors or logs.
//
// TMDB's API terms that matter to Curator
// (https://www.themoviedb.org/api-terms-of-use):
//   - Attribution: the UI must show an approved TMDB logo, less prominent
//     than Curator's own, and the notice "This application uses TMDB and the
//     TMDB APIs but is not endorsed, certified, or otherwise approved by
//     TMDB."
//   - Caching: data from TMDB must not be kept longer than 6 months; the
//     cache refresh job (milestone 3, task 8) refreshes or drops it in time.
//   - Non-commercial use only; commercial use needs an agreement with TMDB.
package tmdb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
	"github.com/KRDucky/curator/internal/secrets"
)

// Defaults for Config fields left empty.
const (
	DefaultBaseURL      = "https://api.themoviedb.org/3"
	DefaultImageBaseURL = "https://image.tmdb.org/t/p/"
	DefaultImageSize    = "original"
	DefaultLanguage     = metadata.DefaultTMDBLanguage
	// DefaultRate and DefaultBurst stay well under TMDB's limit of about 40
	// requests a second.
	DefaultRate  = rate.Limit(20)
	DefaultBurst = 10
)

// KeyHint tells the user where to fix a missing or rejected key.
const KeyHint = "check CURATOR_TMDB_API_KEY or Settings → Metadata providers (get a free key at https://www.themoviedb.org/settings/api)"

// maxAppend is TMDB's limit on append_to_response items; a test checks
// the lists below stay within it.
const maxAppend = 20

// What series and movie detail calls append, in one request each.
var (
	seriesAppend = []string{"external_ids", "alternative_titles", "translations", "content_ratings", "keywords", "images", "episode_groups", "credits"}
	movieAppend  = []string{"external_ids", "alternative_titles", "translations", "release_dates", "keywords", "images", "credits"}
)

// Keys reads secrets; *secrets.Store satisfies it.
type Keys interface {
	Get(ctx context.Context, n secrets.Name) (string, secrets.Source, error)
}

// Config configures a Client.
type Config struct {
	BaseURL   string // default DefaultBaseURL; tests point it at httptest
	Keys      Keys   // required
	UserAgent string
	HTTP      *http.Client
	Log       *slog.Logger
	// Language is sent on every call that takes one, e.g. "en-US".
	Language string
	// ImageBaseURL and ImageSize build image URLs: base + size + file path.
	// ImageSize is "original" or a TMDB size such as "w500" or "h632".
	ImageBaseURL string
	ImageSize    string
	// Rate and Burst override the request rate (tests use rate.Inf).
	Rate  rate.Limit
	Burst int
	// MaxAttempts overrides provider retries; 0 keeps the provider default.
	MaxAttempts int
}

// Client calls TMDB.
type Client struct {
	http      *provider.Client
	keys      Keys
	lang      string
	imageBase string
	imageSize string
}

var (
	langRe = regexp.MustCompile(`^[a-z]{2}(-[A-Z]{2})?$`)
	sizeRe = regexp.MustCompile(`^(original|[wh][0-9]{2,4})$`)
)

// New checks cfg and returns a client.
func New(cfg Config) (*Client, error) {
	if cfg.Keys == nil {
		return nil, errors.New("tmdb: Keys is required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.Language == "" {
		cfg.Language = DefaultLanguage
	}
	if !langRe.MatchString(cfg.Language) {
		return nil, fmt.Errorf("tmdb: language %q must look like \"en\" or \"en-US\"", cfg.Language)
	}
	if cfg.ImageBaseURL == "" {
		cfg.ImageBaseURL = DefaultImageBaseURL
	}
	if u, err := url.Parse(cfg.ImageBaseURL); err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("tmdb: image base URL %q must be an https URL", cfg.ImageBaseURL)
	}
	if !strings.HasSuffix(cfg.ImageBaseURL, "/") {
		cfg.ImageBaseURL += "/"
	}
	if cfg.ImageSize == "" {
		cfg.ImageSize = DefaultImageSize
	}
	if !sizeRe.MatchString(cfg.ImageSize) {
		return nil, fmt.Errorf("tmdb: image size %q must be \"original\" or like \"w500\"", cfg.ImageSize)
	}
	if cfg.Rate == 0 {
		cfg.Rate = DefaultRate
	}
	if cfg.Burst == 0 {
		cfg.Burst = DefaultBurst
	}
	pc, err := provider.New(provider.Config{
		Name:        "TMDB",
		BaseURL:     cfg.BaseURL,
		Rate:        cfg.Rate,
		Burst:       cfg.Burst,
		MaxAttempts: cfg.MaxAttempts,
		KeyHint:     KeyHint,
		UserAgent:   cfg.UserAgent,
		HTTP:        cfg.HTTP,
		Log:         cfg.Log,
	})
	if err != nil {
		return nil, err
	}
	return &Client{http: pc, keys: cfg.Keys, lang: cfg.Language, imageBase: cfg.ImageBaseURL, imageSize: cfg.ImageSize}, nil
}

// Language is the language sent with calls.
func (c *Client) Language() string { return c.lang }

// IsBearerToken reports whether key looks like a v4 read access token (a
// JWT, starting "eyJ" with three dot-separated parts) rather than a v3 API
// key (32 hex characters).
func IsBearerToken(key string) bool {
	return len(key) > 40 && strings.HasPrefix(key, "eyJ") && strings.Count(key, ".") == 2
}

// auth reads the key and adds it to the query or headers.
func (c *Client) auth(ctx context.Context, q url.Values) (http.Header, error) {
	key, _, err := c.keys.Get(ctx, secrets.TMDBAPIKey)
	if errors.Is(err, secrets.ErrNotSet) || (err == nil && strings.TrimSpace(key) == "") {
		return nil, fmt.Errorf("TMDB has no API key (%w); %s", secrets.ErrNotSet, KeyHint)
	}
	if err != nil {
		return nil, fmt.Errorf("TMDB key: %w", err)
	}
	key = strings.TrimSpace(key)
	if strings.ContainsFunc(key, func(r rune) bool { return r < 0x21 || r == 0x7f }) {
		return nil, fmt.Errorf("TMDB key contains spaces or control characters; %s", KeyHint)
	}
	if IsBearerToken(key) {
		return http.Header{"Authorization": {"Bearer " + key}}, nil
	}
	q.Set("api_key", key)
	return nil, nil
}

// get calls path with q (plus the key) and decodes the answer into out.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	if q == nil {
		q = url.Values{}
	}
	h, err := c.auth(ctx, q)
	if err != nil {
		return err
	}
	return c.http.GetJSON(ctx, path, q, h, out)
}

// langQuery returns a query holding the client's language.
func (c *Client) langQuery() url.Values { return url.Values{"language": {c.lang}} }

// imageLanguages is the include_image_language value: the client's
// language, English and textless images, plus extra (the original
// language), without repeats.
func (c *Client) imageLanguages(extra ...string) string {
	langs := []string{strings.SplitN(c.lang, "-", 2)[0], "en"}
	for _, l := range extra {
		if l != "" {
			langs = append(langs, l)
		}
	}
	var out []string
	for _, l := range langs {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return strings.Join(append(out, "null"), ",")
}

// badResponse reports an answer that decoded but makes no sense.
func badResponse(method, path, detail string) error {
	return &provider.Error{Provider: "TMDB", Kind: provider.BadResponse, Method: method, Path: path, Status: http.StatusOK, Detail: detail}
}
