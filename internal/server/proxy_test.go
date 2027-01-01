package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestProxySetup(t *testing.T) {
	app := NewApplication(dbtest.Migrated(t), nil, nil)
	app.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.1.0.0/24")}
	mux := http.NewServeMux()
	app.routes(mux, slog.Default())
	setup := func(peer, chain, origin string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "http://backend/api/v1/setup", strings.NewReader(`{"username":"manager","password":"a long test password"}`))
		r.RemoteAddr = peer + ":8000"
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Forwarded-Host", "media.example:8443")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", chain)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w
	}
	const origin = "https://media.example:8443"
	setup("192.168.1.1", "192.168.1.4", origin, 403)
	setup("10.1.0.2", "", origin, 400)
	setup("10.1.0.2", "10.1.0.3", origin, 400)
	setup("10.1.0.2", "192.168.1.5, 203.0.113.2, 10.1.0.3", origin, 403)
	setup("10.1.0.2", "192.168.1.5", "http://backend", 403)
	w := setup("10.1.0.2", "192.168.1.5,10.1.0.3", origin, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("expected secure session")
	}
}

// nginx adds no header by default and asks for the address it was given.
// Before 1.29.7 the old HTTP version still tells it from a browser.
func TestHTTP10IsAProxy(t *testing.T) {
	r := httptest.NewRequest("GET", "http://nas:5500/", nil)
	if proxyHeaders(r) {
		t.Error("HTTP/1.1 taken for a proxy")
	}
	r.Proto, r.ProtoMajor, r.ProtoMinor = "HTTP/1.0", 1, 0
	if !proxyHeaders(r) {
		t.Error("HTTP/1.0 taken for a browser")
	}
}
