package animelists

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/KRDucky/curator/internal/metadata/provider"
)

// Where the lists live. Both are raw files in public GitHub repositories.
const (
	DefaultBaseURL = "https://raw.githubusercontent.com"
	AnimeListsPath = "Anime-Lists/anime-lists/master/anime-list-master.xml"
	FribbPath      = "Fribb/anime-lists/master/anime-list-full.json"
)

// Config sets up a Client. Zero fields take defaults.
type Config struct {
	BaseURL   string       // DefaultBaseURL; tests point it at httptest
	UserAgent string       // e.g. "Curator/0.1.0"
	HTTP      *http.Client // nil uses a client with a 2-minute timeout
	Log       *slog.Logger

	sleep   func(ctx context.Context, d time.Duration) error // tests
	maxBody int64                                            // tests; MaxInput otherwise
	rate    rate.Limit                                       // tests; one per 2 s otherwise
}

// Client downloads the lists.
type Client struct {
	p *provider.Client
}

// New returns a Client. Downloads are rare (daily) and big, so the rate is
// low and the timeout and size cap are generous.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.rate == 0 {
		cfg.rate = rate.Every(2 * time.Second)
	}
	if cfg.maxBody <= 0 {
		cfg.maxBody = MaxInput
	}
	p, err := provider.New(provider.Config{
		Name:      "Anime lists",
		BaseURL:   cfg.BaseURL,
		Rate:      cfg.rate,
		Burst:     2,
		Timeout:   2 * time.Minute,
		MaxBody:   cfg.maxBody,
		UserAgent: cfg.UserAgent,
		HTTP:      cfg.HTTP,
		Log:       cfg.Log,
		Sleep:     cfg.sleep,
	})
	if err != nil {
		return nil, err
	}
	return &Client{p: p}, nil
}

// Download is one fetched list.
type Download struct {
	Body []byte
	// ETag to send next time; empty when the server gave none.
	ETag string
	// NotModified means the server answered 304 to the ETag sent: Body is
	// empty and the copy already stored is current.
	NotModified bool
	// SHA256 is the hex checksum of Body, for the download log.
	SHA256 string
}

// Fetch downloads the list at path (AnimeListsPath or FribbPath), sending
// etag as If-None-Match when it isn't empty. Bodies over MaxInput are
// refused. Failures are *provider.Error values (wrapped).
//
// provider.Client counts only 2xx answers as success, so a 304 arrives as
// a *provider.Error with Status 304; Fetch turns that into NotModified.
func (c *Client) Fetch(ctx context.Context, path, etag string) (Download, error) {
	h := http.Header{"Accept": {"*/*"}}
	if etag = cleanETag(etag); etag != "" {
		h.Set("If-None-Match", etag)
	}
	resp, err := c.p.Do(ctx, provider.Request{Path: path, Header: h})
	if err != nil {
		var pe *provider.Error
		if etag != "" && errors.As(err, &pe) && pe.Status == http.StatusNotModified {
			return Download{ETag: etag, NotModified: true}, nil
		}
		return Download{}, fmt.Errorf("download %s: %w", path, err)
	}
	if len(resp.Body) == 0 {
		return Download{}, fmt.Errorf("download %s: the answer was empty", path)
	}
	sum := sha256.Sum256(resp.Body)
	return Download{Body: resp.Body, ETag: cleanETag(resp.Header.Get("ETag")), SHA256: hex.EncodeToString(sum[:])}, nil
}

// cleanETag keeps an ETag only if it's short printable ASCII, so a hostile
// server can't make Curator store or send junk.
func cleanETag(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 256 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		return ""
	}
	return s
}
