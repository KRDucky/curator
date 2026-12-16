// Package tvdb is Curator's client for TheTVDB API v4
// (https://thetvdb.github.io/v4-api/). It covers search, external-ID
// lookup, series and movie details with artwork, aliases and translations,
// episode lists in every TVDB season type (aired, DVD, absolute…), and the
// /updates change feed. Answers come back as Curator's metadata types.
//
// Auth: POST /login with the user's project key (plus a subscriber PIN for
// user-supported keys) gives a bearer token valid for a month. The client
// keeps it in memory, reuses it for up to 25 days, and logs in again once
// when a call gets a 401. The key, PIN and token are never logged or put in
// errors. Keys are read on every call, so a key changed in Settings takes
// effect at once.
//
// Terms that matter (https://thetvdb.com/api-information): metadata shown to
// users needs attribution with a direct link to TheTVDB.com. TVDB encourages
// caching and sets no retention limit. /updates reaches back 90 days at most;
// a copy older than that must refresh its titles one by one. TVDB publishes
// no rate limit, so the client keeps to about 5 requests a second.
//
// The client is pure: HTTP in, Curator types out. Caching and refresh
// scheduling live elsewhere.
package tvdb

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata/provider"
	"github.com/KRDucky/curator/internal/secrets"
)

// DefaultBaseURL is TheTVDB API v4.
const DefaultBaseURL = "https://api4.thetvdb.com/v4"

// KeyHint tells the user where to fix a missing or rejected key.
const KeyHint = "check CURATOR_TVDB_API_KEY (and CURATOR_TVDB_PIN for a subscriber key) or Settings → Metadata providers; TVDB v4 needs your own key: https://thetvdb.com/api-information"

// tokenTTL is how long a token is reused. TVDB tokens last a month; renew
// well before that.
const tokenTTL = 25 * 24 * time.Hour

// Limits on what one call fetches.
const (
	DefaultMaxEpisodePages = 100 // TVDB pages hold 500 episodes
	DefaultMaxUpdatePages  = 500
	// MaxUpdatesAge is the oldest `since` Curator sends to /updates. TVDB
	// refuses 90 days or more by its own clock; a day's margin covers skew.
	MaxUpdatesAge = 89 * 24 * time.Hour
)

// Keys reads secrets; *secrets.Store satisfies it.
type Keys interface {
	Get(ctx context.Context, n secrets.Name) (string, secrets.Source, error)
}

// Config sets up a Client.
type Config struct {
	BaseURL   string // DefaultBaseURL if empty; tests point it at httptest
	Keys      Keys   // required
	UserAgent string
	HTTP      *http.Client
	Log       *slog.Logger
	// Rate and Burst default to 5 a second, burst 5. Tests pass rate.Inf.
	Rate  rate.Limit
	Burst int
	// MaxEpisodePages and MaxUpdatePages cap paging; zero uses the defaults.
	MaxEpisodePages int
	MaxUpdatePages  int
	// Now is the clock for token age and the /updates window; nil uses time.Now.
	Now func() time.Time
}

// Client calls TheTVDB. It is safe for concurrent use.
type Client struct {
	p               *provider.Client
	keys            Keys
	log             *slog.Logger
	now             func() time.Time
	maxEpisodePages int
	maxUpdatePages  int

	login chan struct{} // one login at a time; a select keeps it cancellable

	mu      sync.Mutex
	token   string
	tokenAt time.Time
	tokenOf [32]byte // fingerprint of the key and PIN the token was made with
}

// New checks cfg and returns a client.
func New(cfg Config) (*Client, error) {
	if cfg.Keys == nil {
		return nil, errors.New("tvdb: Keys is required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.Rate == 0 {
		cfg.Rate = 5
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 5
	}
	if cfg.MaxEpisodePages <= 0 {
		cfg.MaxEpisodePages = DefaultMaxEpisodePages
	}
	if cfg.MaxUpdatePages <= 0 {
		cfg.MaxUpdatePages = DefaultMaxUpdatePages
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	p, err := provider.New(provider.Config{
		Name:      "TVDB",
		BaseURL:   cfg.BaseURL,
		Rate:      cfg.Rate,
		Burst:     cfg.Burst,
		KeyHint:   KeyHint,
		UserAgent: cfg.UserAgent,
		HTTP:      cfg.HTTP,
		Log:       cfg.Log,
	})
	if err != nil {
		return nil, err
	}
	return &Client{
		p:               p,
		keys:            cfg.Keys,
		log:             cfg.Log,
		now:             cfg.Now,
		maxEpisodePages: cfg.MaxEpisodePages,
		maxUpdatePages:  cfg.MaxUpdatePages,
		login:           make(chan struct{}, 1),
	}, nil
}

// credentials reads the key and the optional PIN.
func (c *Client) credentials(ctx context.Context) (key, pin string, err error) {
	key, _, err = c.keys.Get(ctx, secrets.TVDBAPIKey)
	if errors.Is(err, secrets.ErrNotSet) || (err == nil && key == "") {
		return "", "", fmt.Errorf("TVDB API key is %w; %s", secrets.ErrNotSet, KeyHint)
	}
	if err != nil {
		return "", "", fmt.Errorf("TVDB: read API key: %w", err)
	}
	pin, _, err = c.keys.Get(ctx, secrets.TVDBPIN)
	if errors.Is(err, secrets.ErrNotSet) {
		pin, err = "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("TVDB: read PIN: %w", err)
	}
	return key, pin, nil
}

func fingerprint(key, pin string) [32]byte {
	return sha256.Sum256([]byte("tvdb\x00" + key + "\x00" + pin))
}

// bearer returns a token for the current key, logging in if there is none,
// it is too old, or the key or PIN changed. stale is a token a call was just
// refused with; it is never handed out again.
func (c *Client) bearer(ctx context.Context, stale string) (string, error) {
	key, pin, err := c.credentials(ctx)
	if err != nil {
		return "", err
	}
	fp := fingerprint(key, pin)
	if tok := c.cached(fp, stale); tok != "" {
		return tok, nil
	}

	select {
	case c.login <- struct{}{}:
		defer func() { <-c.login }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	// Another call may have logged in while this one waited.
	if tok := c.cached(fp, stale); tok != "" {
		return tok, nil
	}

	body := struct {
		APIKey string `json:"apikey"`
		PIN    string `json:"pin,omitempty"`
	}{key, pin}
	var out struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := c.p.PostJSON(ctx, "/login", nil, body, &out); err != nil {
		return "", fmt.Errorf("TVDB login: %w", err)
	}
	if out.Data.Token == "" {
		return "", &provider.Error{Provider: "TVDB", Kind: provider.BadResponse, Method: http.MethodPost, Path: "/login", Detail: "login answer has no token"}
	}
	c.mu.Lock()
	c.token, c.tokenAt, c.tokenOf = out.Data.Token, c.now(), fp
	c.mu.Unlock()
	c.log.Debug("TVDB login succeeded")
	return out.Data.Token, nil
}

func (c *Client) cached(fp [32]byte, stale string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" || c.token == stale || c.tokenOf != fp || c.now().Sub(c.tokenAt) >= tokenTTL {
		return ""
	}
	return c.token
}

// get makes an authenticated GET and decodes the JSON answer into out. A
// 401 means the token expired or was revoked: log in again once and retry.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	tok, err := c.bearer(ctx, "")
	if err != nil {
		return err
	}
	err = c.p.GetJSON(ctx, path, query, authHeader(tok), out)
	if !unauthorised(err) {
		return err
	}
	c.log.Debug("TVDB token refused; logging in again", "path", path)
	tok, err = c.bearer(ctx, tok)
	if err != nil {
		return err
	}
	return c.p.GetJSON(ctx, path, query, authHeader(tok), out)
}

func authHeader(tok string) http.Header {
	return http.Header{"Authorization": {"Bearer " + tok}}
}

func unauthorised(err error) bool {
	var pe *provider.Error
	return errors.As(err, &pe) && pe.Status == http.StatusUnauthorized
}
