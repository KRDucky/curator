package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// recordSleeps replaces real waits so tests run instantly and can check them.
type recordSleeps struct {
	mu sync.Mutex
	d  []time.Duration
}

func (r *recordSleeps) sleep(ctx context.Context, d time.Duration) error {
	r.mu.Lock()
	r.d = append(r.d, d)
	r.mu.Unlock()
	return ctx.Err()
}

func newClient(t *testing.T, h http.HandlerFunc, mod func(*Config)) (*Client, *recordSleeps) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rs := &recordSleeps{}
	cfg := Config{Name: "TestProv", BaseURL: srv.URL + "/3", KeyHint: "check CURATOR_TEST_KEY", UserAgent: "Curator/test", Sleep: rs.sleep}
	if mod != nil {
		mod(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c, rs
}

func TestGetJSONSendsPathQueryAndHeaders(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/tv/1399" || r.URL.Query().Get("language") != "en-US" {
			t.Errorf("got %s", r.URL)
		}
		if r.Header.Get("User-Agent") != "Curator/test" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("headers %v", r.Header)
		}
		_, _ = w.Write([]byte(`{"id":1399,"name":"Show"}`))
	}, nil)
	var out struct {
		ID   int
		Name string
	}
	err := c.GetJSON(context.Background(), "tv/1399", url.Values{"language": {"en-US"}}, http.Header{"Authorization": {"Bearer k"}}, &out)
	if err != nil || out.ID != 1399 || out.Name != "Show" {
		t.Fatalf("GetJSON = %+v, %v", out, err)
	}
}

func TestStatusKindsAndNoQueryInErrors(t *testing.T) {
	const key = "supersecretkey123"
	for _, tt := range []struct {
		status int
		kind   Kind
		is     error
		want   string
	}{
		{401, Auth, ErrAuth, "check CURATOR_TEST_KEY"},
		{403, Auth, ErrAuth, "rejected the key"},
		{404, NotFound, ErrNotFound, "not found"},
		{418, Failed, nil, "unexpected answer"},
	} {
		var calls atomic.Int32
		c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(tt.status)
			_, _ = w.Write([]byte(`{"status_message":"` + key + `"}`))
		}, nil)
		err := c.GetJSON(context.Background(), "movie/1", url.Values{"api_key": {key}}, nil, &struct{}{})
		var pe *Error
		if !errors.As(err, &pe) || pe.Kind != tt.kind || pe.Status != tt.status {
			t.Fatalf("%d: err = %v", tt.status, err)
		}
		if tt.is != nil && !errors.Is(err, tt.is) {
			t.Errorf("%d: errors.Is(%v) false", tt.status, tt.is)
		}
		msg := err.Error()
		if !strings.Contains(msg, "TestProv GET /3/movie/1") || !strings.Contains(msg, tt.want) {
			t.Errorf("%d: message %q", tt.status, msg)
		}
		if strings.Contains(msg, key) || strings.Contains(msg, "api_key") {
			t.Errorf("%d: message leaks the key: %q", tt.status, msg)
		}
		if calls.Load() != 1 {
			t.Errorf("%d: %d calls, want 1 (no retry)", tt.status, calls.Load())
		}
	}
}

func TestRetriesServerErrorsThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	c, rs := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}, nil)
	if err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 || len(rs.d) != 2 {
		t.Fatalf("calls %d, sleeps %v", calls.Load(), rs.d)
	}
	for _, d := range rs.d {
		if d < 800*time.Millisecond || d > 1200*time.Millisecond {
			t.Errorf("backoff %v outside 1 s ± 20%%", d)
		}
	}
}

func TestGivesUpAfterMaxAttempts(t *testing.T) {
	var calls atomic.Int32
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}, func(c *Config) { c.MaxAttempts = 3 })
	err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
	if !errors.Is(err, ErrUnavailable) || calls.Load() != 3 {
		t.Fatalf("err %v after %d calls", err, calls.Load())
	}
}

func TestRetryAfterIsObeyedAndPausesOtherCalls(t *testing.T) {
	var calls atomic.Int32
	c, rs := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}, nil)
	if err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	// The retry waits Retry-After (7 s), then the shared pause makes the next
	// attempt wait out whatever is left of it.
	if len(rs.d) == 0 || rs.d[0] != 7*time.Second {
		t.Fatalf("sleeps %v, want 7s first", rs.d)
	}
	c.mu.Lock()
	paused := time.Until(c.pausedUntil)
	c.mu.Unlock()
	if paused < 6*time.Second {
		t.Errorf("client not paused after 429: %v left", paused)
	}
}

func TestLongRetryAfterReturnsRateLimited(t *testing.T) {
	var calls atomic.Int32
	c, rs := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}, nil)
	err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
	var pe *Error
	if !errors.As(err, &pe) || pe.Kind != RateLimited || pe.RetryAfter != time.Hour {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 || len(rs.d) != 0 {
		t.Fatalf("waited it out: %d calls, sleeps %v", calls.Load(), rs.d)
	}
	// While paused, the next call is refused straight away.
	err = c.GetJSON(context.Background(), "y", nil, nil, &struct{}{})
	if !errors.Is(err, ErrRateLimited) || calls.Load() != 1 {
		t.Fatalf("second call: %v, %d calls", err, calls.Load())
	}
}

func TestRetryAfterParsing(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"":                              0,
		"5":                             5 * time.Second,
		"-3":                            0,
		"soon":                          0,
		"Wed, 16 Dec 2026 12:00:30 GMT": 30 * time.Second,
		"Wed, 16 Dec 2026 11:00:00 GMT": 0,
	} {
		if got := retryAfter(http.Header{"Retry-After": {v}}, now); got != want {
			t.Errorf("Retry-After %q = %v, want %v", v, got, want)
		}
	}
}

func TestBodyCap(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
	}, func(c *Config) { c.MaxBody = 1024 })
	err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
	if !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "larger than 1024 bytes") {
		t.Fatalf("err = %v", err)
	}
}

func TestMalformedJSONIsBadResponse(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>maintenance</html>`))
	}, nil)
	err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
	if !errors.Is(err, ErrBadResponse) {
		t.Fatalf("err = %v", err)
	}
}

func TestNetworkErrorHidesURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close() // nothing listens now
	c, err := New(Config{Name: "P", BaseURL: base, MaxAttempts: 2, Sleep: (&recordSleeps{}).sleep})
	if err != nil {
		t.Fatal(err)
	}
	err = c.GetJSON(context.Background(), "x", url.Values{"api_key": {"leaky"}}, nil, &struct{}{})
	if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "leaky") || strings.Contains(err.Error(), "api_key") {
		t.Fatalf("err = %v", err)
	}
}

func TestRateLimiterSpacesCalls(t *testing.T) {
	var calls atomic.Int32
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}, func(c *Config) { c.Rate = rate.Every(20 * time.Millisecond); c.Burst = 1 })
	start := time.Now()
	for range 6 {
		if err := c.GetJSON(context.Background(), "x", nil, nil, &struct{}{}); err != nil {
			t.Fatal(err)
		}
	}
	// Six calls at one per 20 ms take at least 100 ms.
	if el := time.Since(start); el < 90*time.Millisecond {
		t.Fatalf("6 calls took %v; the limiter isn't spacing them", el)
	}
}

func TestContextCancelStopsWaiting(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}, func(c *Config) { c.Rate = rate.Every(time.Hour); c.Burst = 1; c.Sleep = nil })
	_ = c.GetJSON(context.Background(), "x", nil, nil, &struct{}{}) // uses the burst
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.GetJSON(ctx, "x", nil, nil, &struct{}{}); err == nil {
		t.Fatal("call went through despite the limiter")
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancelled call kept waiting")
	}
}

func TestPostJSON(t *testing.T) {
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %v", r.Method, r.Header)
		}
		_, _ = w.Write([]byte(`{"data":{"ok":true}}`))
	}, nil)
	var out struct{ Data struct{ OK bool } }
	if err := c.PostJSON(context.Background(), "", nil, map[string]string{"query": "{x}"}, &out); err != nil || !out.Data.OK {
		t.Fatalf("PostJSON = %+v, %v", out, err)
	}
}

func TestNewValidates(t *testing.T) {
	for _, cfg := range []Config{{BaseURL: "https://x"}, {Name: "P", BaseURL: "ftp://x"}, {Name: "P", BaseURL: "not a url"}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%+v) accepted it", cfg)
		}
	}
}

func TestInspectPausesClient(t *testing.T) {
	var calls atomic.Int32
	c, rs := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "0")
		_, _ = w.Write([]byte(`{}`))
	}, func(c *Config) {
		c.Inspect = func(status int, h http.Header) time.Duration {
			if h.Get("X-RateLimit-Remaining") == "0" {
				return 5 * time.Second
			}
			return 0
		}
	})
	_ = c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
	_ = c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
	if calls.Load() != 2 || len(rs.d) != 1 || rs.d[0] < 4*time.Second || rs.d[0] > 5*time.Second {
		t.Fatalf("calls %d, sleeps %v: second call should wait out the pause", calls.Load(), rs.d)
	}
}

func TestAllowNotModified(t *testing.T) {
	var calls atomic.Int32
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(http.StatusNotModified)
	}, nil)
	resp, err := c.Do(context.Background(), Request{Path: "list", Header: http.Header{"If-None-Match": {`"v1"`}}, AllowNotModified: true})
	if err != nil || resp.Status != http.StatusNotModified || len(resp.Body) != 0 || resp.Header.Get("ETag") != `"v1"` {
		t.Fatalf("Do = %+v, %v", resp, err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("a 304 was retried: %d calls", n)
	}
	// Without the flag a 304 is still a failure, also without retries.
	_, err = c.Do(context.Background(), Request{Path: "list"})
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != http.StatusNotModified || pe.Kind != Failed {
		t.Errorf("304 without AllowNotModified = %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("calls = %d, want 2", n)
	}
}

func TestErrorDetail(t *testing.T) {
	const key = "supersecretkey123"
	var gotStatus int
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errors":[{"message":"Variable \"$id\" got invalid value\n` + strings.Repeat("x", 300) + `"}]}`))
	}, func(cfg *Config) {
		cfg.ErrorDetail = func(status int, body []byte) string {
			gotStatus = status
			s := string(body)
			_, after, _ := strings.Cut(s, `"message":"`)
			return after
		}
	})
	_, err := c.Do(context.Background(), Request{Path: "q", Query: url.Values{"api_key": {key}}, Header: http.Header{"Authorization": {"Bearer " + key}}})
	var pe *Error
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v", err)
	}
	if gotStatus != http.StatusBadRequest {
		t.Errorf("ErrorDetail saw status %d", gotStatus)
	}
	if !strings.HasPrefix(pe.Detail, `unexpected answer: Variable \"$id\" got invalid value`) {
		t.Errorf("detail = %q", pe.Detail)
	}
	if strings.ContainsAny(pe.Detail, "\n\r") || strings.Contains(err.Error(), key) {
		t.Errorf("detail not sanitised or leaks the key: %q", err)
	}
	// "unexpected answer: " plus at most 200 runes and the ellipsis.
	if n := len([]rune(pe.Detail)); n > len("unexpected answer: ")+201 {
		t.Errorf("detail is %d runes", n)
	}

	// An empty result leaves the detail alone; 2xx answers never call it.
	c2, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3/ok" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusTeapot)
	}, func(cfg *Config) {
		cfg.ErrorDetail = func(status int, body []byte) string {
			if status < 300 {
				t.Errorf("ErrorDetail called for %d", status)
			}
			return "  "
		}
	})
	_, err = c2.Do(context.Background(), Request{Path: "teapot"})
	if !errors.As(err, &pe) || pe.Detail != "unexpected answer" {
		t.Errorf("err = %v", err)
	}
	if _, err := c2.Do(context.Background(), Request{Path: "ok"}); err != nil {
		t.Error(err)
	}
}

// A provider asking for a year's pause (Retry-After or Inspect) holds calls
// back for at most MaxPause, and the refusal names the call it refused.
func TestPauseCappedAndRefusalNamesCall(t *testing.T) {
	for name, mod := range map[string]func(w http.ResponseWriter){
		"retry-after": func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "31536000")
			w.WriteHeader(http.StatusTooManyRequests)
		},
		"inspect": func(w http.ResponseWriter) {
			w.Header().Set("X-Pause", "1")
			_, _ = w.Write([]byte(`{}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) { mod(w) }, func(c *Config) {
				c.Inspect = func(status int, h http.Header) time.Duration {
					if h.Get("X-Pause") != "" {
						return 365 * 24 * time.Hour
					}
					return 0
				}
			})
			_ = c.GetJSON(context.Background(), "x", nil, nil, &struct{}{})
			c.mu.Lock()
			paused := time.Until(c.pausedUntil)
			c.mu.Unlock()
			if paused > MaxPause || paused < MaxPause-time.Minute {
				t.Fatalf("paused for %v, want about %v", paused, MaxPause)
			}
			err := c.GetJSON(context.Background(), "tv/1", nil, nil, &struct{}{})
			var pe *Error
			if !errors.As(err, &pe) || pe.Kind != RateLimited || pe.Method != http.MethodGet || pe.Path != "/3/tv/1" || pe.RetryAfter > MaxPause {
				t.Fatalf("err = %#v", err)
			}
		})
	}
}
