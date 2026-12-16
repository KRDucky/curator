package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/health"
)

var quiet = slog.New(slog.DiscardHandler)

type fakeChecker struct{ rep health.Report }

func (f fakeChecker) Check(context.Context) health.Report { return f.rep }

func healthy() health.Report {
	return health.Report{Status: health.OK, Version: "test", Checks: health.Checks{
		Database: health.DatabaseCheck{Status: health.OK, Postgres: "18.1"},
		Schema:   health.SchemaCheck{Status: health.OK, Version: 1, Latest: 1},
		Jobs:     health.JobsCheck{Status: health.OK},
	}}
}

func get(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHealthOK(t *testing.T) {
	h := Handler(Deps{Log: quiet, Health: fakeChecker{healthy()}})
	rec := get(t, h, "GET", "/api/v1/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	var got health.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "ok" || got.Version != "test" || got.Checks.Database.Postgres != "18.1" {
		t.Errorf("report %+v", got)
	}
}

func TestHealthFailingIs503AndNamesTheCheck(t *testing.T) {
	rep := healthy()
	rep.Status, rep.Failing = health.Failing, []string{"database"}
	rep.Checks.Database = health.DatabaseCheck{Status: health.Failing, Error: "PostgreSQL is not answering"}
	h := Handler(Deps{Log: quiet, Health: fakeChecker{rep}})
	rec := get(t, h, "GET", "/api/v1/health")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if f, _ := body["failing"].([]any); len(f) != 1 || f[0] != "database" {
		t.Errorf("failing = %v", body["failing"])
	}
}

func TestHealthRouting(t *testing.T) {
	h := Handler(Deps{Log: quiet, Health: fakeChecker{healthy()}})
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"HEAD", "/api/v1/health", http.StatusOK},
		{"POST", "/api/v1/health", http.StatusMethodNotAllowed},
		{"GET", "/api/v1/nope", http.StatusNotFound},
		{"GET", "/", http.StatusNotFound}, // no UI configured
	} {
		if rec := get(t, h, c.method, c.path); rec.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}

func TestRecovererTurnsPanicInto500(t *testing.T) {
	h := recoverer(quiet, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := get(t, h, "GET", "/")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "internal error") {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
}

// TestRunDrainsInFlightRequests starts a real server, begins a slow request,
// cancels Run's context mid-request and checks the request still completes
// and Run returns nil.
func TestRunDrainsInFlightRequests(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "finished")
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, ln, h, quiet) }()

	type result struct {
		body string
		err  error
	}
	resc := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			resc <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		resc <- result{string(b), err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request never reached the handler")
	}
	cancel()

	select {
	case res := <-resc:
		if res.err != nil || res.body != "finished" {
			t.Errorf("in-flight request: body %q, err %v", res.body, res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request did not finish")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run: %v", err)
		}
	case <-time.After(ShutdownTimeout + 2*time.Second):
		t.Fatal("Run did not return after shutdown")
	}
	if _, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second); err == nil {
		t.Error("listener still accepts connections after Run returned")
	}
}

func TestUIAndAPIFallback(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ui") })
	h := Handler(Deps{Log: quiet, Health: fakeChecker{healthy()}, UI: ui})
	if rec := get(t, h, "GET", "/"); rec.Code != http.StatusOK || rec.Body.String() != "ui" {
		t.Errorf("GET / = %d %q", rec.Code, rec.Body)
	}
	for _, p := range []string{"/api", "/api/", "/api/v1/nope"} {
		rec := get(t, h, "GET", p)
		if rec.Code != http.StatusNotFound || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Errorf("GET %s = %d %s, want JSON 404", p, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := get(t, h, "GET", "/api/v1/health"); rec.Code != http.StatusOK {
		t.Errorf("health shadowed by UI: %d", rec.Code)
	}
}

func TestEveryResponseHasSecurityHeaders(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
	})
	h := Handler(Deps{Log: quiet, Health: fakeChecker{healthy()}, UI: ui})
	for _, p := range []string{"/api/v1/health", "/api/nope", "/"} {
		rec := get(t, h, "GET", p)
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Referrer-Policy") != "same-origin" {
			t.Errorf("%s: headers %v", p, rec.Header())
		}
	}
	if csp := get(t, h, "GET", "/api/v1/health").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("API CSP %q", csp)
	}
	if csp := get(t, h, "GET", "/").Header().Get("Content-Security-Policy"); csp != "default-src 'self'" {
		t.Errorf("UI CSP not kept: %q", csp)
	}
}
