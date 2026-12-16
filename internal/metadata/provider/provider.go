// Package provider is the HTTP layer shared by the metadata provider clients
// (TMDB, TVDB, AniList, the anime ID lists).
//
// Each provider gets one Client: a rate limiter, a request timeout, a cap on
// response size, retries with backoff for 429 and 5xx answers (Retry-After is
// obeyed), and errors that say which provider failed and what to do. Provider
// responses are untrusted input (DESIGN.md "Security baseline"). Keys often
// travel in query strings or headers, so errors and logs show only the method
// and path, never the query or headers.
//
// Limiter state lives in memory. It isn't important state: after a restart
// the limiter starts full and the provider's own 429s slow it down.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Defaults for Config fields left zero.
const (
	DefaultTimeout     = 30 * time.Second
	DefaultMaxBody     = 16 << 20 // 16 MiB; a big TVDB extended record is well under
	DefaultMaxAttempts = 4
	// MaxRetryWait is the longest Retry-After or backoff a call waits out
	// itself. Longer waits return ErrRateLimited with RetryAfter set, so a
	// job can reschedule instead of holding a worker.
	MaxRetryWait = 60 * time.Second
	// MaxPause caps how long one answer (a 429's Retry-After, or Inspect)
	// can hold back every call. A provider asking for a year must not
	// block Curator until a restart.
	MaxPause = time.Hour
)

// Config describes one provider.
type Config struct {
	Name    string // shown in errors and logs: "TMDB", "TVDB", "AniList"
	BaseURL string // e.g. https://api.themoviedb.org/3
	// Rate and Burst set the steady request rate and how many may go at
	// once. Rate zero means no limit (tests).
	Rate  rate.Limit
	Burst int
	// Timeout covers one attempt, including reading the body.
	Timeout time.Duration
	// MaxBody caps a response body in bytes.
	MaxBody int64
	// MaxAttempts counts the first try. 1 disables retries.
	MaxAttempts int
	// KeyHint is added to authentication errors: where the user fixes the
	// key, e.g. "check CURATOR_TMDB_API_KEY or Settings → Metadata providers".
	KeyHint string
	// UserAgent identifies Curator, e.g. "Curator/0.1.0".
	UserAgent string
	// HTTP is the transport; nil uses a client with Timeout.
	HTTP *http.Client
	// Log receives retry and backoff notes; nil discards them.
	Log *slog.Logger
	// Sleep waits for d or until ctx ends; tests replace it. Nil uses a timer.
	Sleep func(ctx context.Context, d time.Duration) error
	// Inspect, if set, sees every answer's status and headers and returns
	// how long to hold back further calls (0 for none). Providers that
	// report their remaining budget (AniList's X-RateLimit-Remaining) use it
	// to slow down before they're refused.
	Inspect func(status int, h http.Header) time.Duration
	// ErrorDetail, if set, reads a non-2xx answer's body and returns a
	// short description to add to Error.Detail (GraphQL APIs put the
	// reason there). It sees only the status and body, never the request,
	// so it can't leak a key from the query or headers. Its result is
	// sanitised and cut to 200 characters.
	ErrorDetail func(status int, body []byte) string
}

// Client calls one provider.
type Client struct {
	cfg  Config
	base *url.URL
	http *http.Client
	lim  *rate.Limiter
	log  *slog.Logger

	mu          sync.Mutex
	pausedUntil time.Time // set by a 429 with Retry-After: every call waits
}

// New checks cfg and returns a client.
func New(cfg Config) (*Client, error) {
	if cfg.Name == "" {
		return nil, errors.New("provider: Name is required")
	}
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return nil, fmt.Errorf("%s: base URL %q must be an http(s) URL", cfg.Name, cfg.BaseURL)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = DefaultMaxBody
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = DefaultMaxAttempts
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleep
	}
	c := &Client{cfg: cfg, base: base, http: cfg.HTTP, log: cfg.Log}
	if c.http == nil {
		c.http = &http.Client{Timeout: cfg.Timeout}
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	lim, burst := cfg.Rate, cfg.Burst
	if lim == 0 {
		lim = rate.Inf
	}
	if burst <= 0 {
		burst = 1
	}
	c.lim = rate.NewLimiter(lim, burst)
	return c, nil
}

// Name is the provider's display name.
func (c *Client) Name() string { return c.cfg.Name }

// Kind classifies a failure so callers can decide what to do.
type Kind int

const (
	Failed      Kind = iota // anything else: network error, unexpected status
	Auth                    // 401/403: the key is missing, wrong or not allowed
	NotFound                // 404: the provider has no such item
	RateLimited             // 429 that outlasted MaxRetryWait or MaxAttempts
	Unavailable             // 5xx or network failure after every retry
	BadResponse             // the body was too big or not what we expected
)

// Error is a failed provider call. Its text names the provider, the method
// and path (never the query string) and, for key problems, where to fix it.
type Error struct {
	Provider   string
	Kind       Kind
	Method     string
	Path       string
	Status     int           // HTTP status, 0 if none arrived
	RetryAfter time.Duration // for RateLimited: how long the provider asked us to wait
	Detail     string        // short, sanitised description
	Err        error         // underlying error, if any
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s %s %s", e.Provider, e.Method, e.Path)
	if e.Status != 0 {
		s += fmt.Sprintf(": HTTP %d", e.Status)
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// Sentinels for errors.Is.
var (
	ErrAuth        = errors.New("provider rejected the key")
	ErrNotFound    = errors.New("provider has no such item")
	ErrRateLimited = errors.New("provider rate limit")
	ErrUnavailable = errors.New("provider unavailable")
	ErrBadResponse = errors.New("unexpected provider response")
)

// Is matches the sentinel for e.Kind.
func (e *Error) Is(target error) bool {
	switch e.Kind {
	case Auth:
		return target == ErrAuth
	case NotFound:
		return target == ErrNotFound
	case RateLimited:
		return target == ErrRateLimited
	case Unavailable:
		return target == ErrUnavailable
	case BadResponse:
		return target == ErrBadResponse
	}
	return false
}

// Request is one call. Path is relative to the base URL.
type Request struct {
	Method string // GET if empty
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte // sent as-is; set Content-Type in Header
	// NoRetry stops retries for calls that aren't safe to repeat.
	NoRetry bool
	// AllowNotModified makes a 304 answer (to a conditional request) a
	// Response with Status 304 and no error, instead of a failure.
	AllowNotModified bool
}

// Response is a successful (2xx) answer with its body read, or a 304 when
// the request set AllowNotModified.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do sends the request, waiting for the rate limiter and retrying 429, 5xx
// and network failures with backoff. Non-2xx answers become *Error.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	if r.Method == "" {
		r.Method = http.MethodGet
	}
	u := c.base.JoinPath(r.Path)
	path := u.Path
	if len(r.Query) > 0 {
		u.RawQuery = r.Query.Encode()
	}
	attempts := c.cfg.MaxAttempts
	if r.NoRetry {
		attempts = 1
	}
	fail := func(kind Kind, status int, detail string, err error) *Error {
		return &Error{Provider: c.cfg.Name, Kind: kind, Method: r.Method, Path: path, Status: status, Detail: detail, Err: err}
	}

	var last *Error
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := c.wait(ctx, r.Method, path); err != nil {
			return nil, err
		}
		resp, lastErr, retryIn := c.once(ctx, r, u, fail)
		if lastErr == nil {
			return resp, nil
		}
		last = lastErr
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if retryIn < 0 || attempt == attempts {
			break
		}
		if retryIn > MaxRetryWait {
			break
		}
		c.log.Debug("provider call failed; retrying", "provider", c.cfg.Name, "path", path, "status", last.Status, "attempt", attempt, "wait", retryIn)
		if err := c.cfg.Sleep(ctx, retryIn); err != nil {
			return nil, err
		}
	}
	return nil, last
}

// once makes one attempt. retryIn < 0 means don't retry.
func (c *Client) once(ctx context.Context, r Request, u *url.URL, fail func(Kind, int, string, error) *Error) (*Response, *Error, time.Duration) {
	actx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(actx, r.Method, u.String(), body)
	if err != nil {
		return nil, fail(Failed, 0, "bad request", nil), -1
	}
	for k, vs := range r.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if c.cfg.UserAgent != "" {
		req.Header.Set("User-Agent", c.cfg.UserAgent)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// The url.Error text carries the full URL, query included: keep
		// only the cause.
		var ue *url.Error
		cause := err
		if errors.As(err, &ue) {
			cause = ue.Err
		}
		return nil, fail(Unavailable, 0, "no answer: "+sanitise(cause.Error()), nil), c.backoff(1)
	}
	defer resp.Body.Close()

	if c.cfg.Inspect != nil {
		if d := c.cfg.Inspect(resp.StatusCode, resp.Header); d > 0 {
			c.pause(d)
		}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, c.cfg.MaxBody+1))
	if err != nil {
		return nil, fail(Unavailable, resp.StatusCode, "answer cut off", nil), c.backoff(1)
	}
	if int64(len(data)) > c.cfg.MaxBody {
		return nil, fail(BadResponse, resp.StatusCode, fmt.Sprintf("answer is larger than %d bytes", c.cfg.MaxBody), nil), -1
	}

	if s := resp.StatusCode; s >= 200 && s < 300 || (s == http.StatusNotModified && r.AllowNotModified) {
		return &Response{Status: s, Header: resp.Header, Body: data}, nil, 0
	}
	e, retryIn := c.failure(resp, fail)
	if c.cfg.ErrorDetail != nil {
		if d := sanitise(strings.TrimSpace(c.cfg.ErrorDetail(resp.StatusCode, data))); d != "" {
			if e.Detail != "" {
				e.Detail += ": "
			}
			e.Detail += d
		}
	}
	return nil, e, retryIn
}

// failure turns a non-2xx answer into an error and says when to retry
// (below zero: don't).
func (c *Client) failure(resp *http.Response, fail func(Kind, int, string, error) *Error) (*Error, time.Duration) {
	switch s := resp.StatusCode; {
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		detail := "the provider rejected the key"
		if c.cfg.KeyHint != "" {
			detail += "; " + c.cfg.KeyHint
		}
		return fail(Auth, s, detail, nil), -1
	case s == http.StatusNotFound:
		return fail(NotFound, s, "not found", nil), -1
	case s == http.StatusTooManyRequests:
		wait := min(retryAfter(resp.Header, time.Now()), MaxPause)
		if wait <= 0 {
			wait = c.backoff(2)
		}
		c.pause(wait)
		e := fail(RateLimited, s, "rate limited; Curator waits and tries again", nil)
		e.RetryAfter = wait
		return e, wait
	case s >= 500:
		return fail(Unavailable, s, "the provider had an error", nil), c.backoff(1)
	default:
		return fail(Failed, s, "unexpected answer", nil), -1
	}
}

// GetJSON GETs path with query and decodes a JSON body into out.
func (c *Client) GetJSON(ctx context.Context, path string, query url.Values, header http.Header, out any) error {
	resp, err := c.Do(ctx, Request{Path: path, Query: query, Header: header})
	if err != nil {
		return err
	}
	return c.Decode(resp, http.MethodGet, path, out)
}

// PostJSON POSTs in as JSON and decodes the answer into out. AniList's
// GraphQL queries are POSTs but safe to repeat, so retries stay on.
func (c *Client) PostJSON(ctx context.Context, path string, header http.Header, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("%s: encode request: %w", c.cfg.Name, err)
	}
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set("Content-Type", "application/json")
	resp, err := c.Do(ctx, Request{Method: http.MethodPost, Path: path, Header: h, Body: body})
	if err != nil {
		return err
	}
	return c.Decode(resp, http.MethodPost, path, out)
}

// Decode unmarshals a response body, turning a malformed body into a
// BadResponse error.
func (c *Client) Decode(resp *Response, method, path string, out any) error {
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return &Error{Provider: c.cfg.Name, Kind: BadResponse, Method: method, Path: c.base.JoinPath(path).Path, Status: resp.Status, Detail: "answer isn't the expected JSON", Err: err}
	}
	return nil
}

// wait blocks until a 429 pause has passed and the limiter allows a call.
// method and path name the call in the error when the pause is too long to
// wait out.
func (c *Client) wait(ctx context.Context, method, path string) error {
	c.mu.Lock()
	until := c.pausedUntil
	c.mu.Unlock()
	if d := time.Until(until); d > 0 {
		if d > MaxRetryWait {
			return &Error{Provider: c.cfg.Name, Kind: RateLimited, Method: method, Path: path, Detail: "rate limited; try again later", RetryAfter: d}
		}
		if err := c.cfg.Sleep(ctx, d); err != nil {
			return err
		}
	}
	return c.lim.Wait(ctx)
}

// pause holds back every call for d, at most MaxPause.
func (c *Client) pause(d time.Duration) {
	d = min(d, MaxPause)
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := time.Now().Add(d); t.After(c.pausedUntil) {
		c.pausedUntil = t
	}
}

// backoff is the wait before retry n: 1 s, 2 s, 4 s… with ±20% jitter.
func (c *Client) backoff(n int) time.Duration {
	d := time.Second << (n - 1)
	jitter := time.Duration(rand.Int64N(int64(d)/5*2+1)) - d/5
	return d + jitter
}

// retryAfter reads Retry-After as seconds or an HTTP date. Zero if absent
// or unreadable.
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := h.Get("Retry-After")
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// sanitise keeps error text short (200 characters) and single-line.
func sanitise(s string) string {
	const max = 200
	b := []rune(s)
	if len(b) > max {
		b = append(b[:max], '…')
	}
	for i, r := range b {
		if r < 0x20 || r == 0x7f {
			b[i] = ' '
		}
	}
	return string(b)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
