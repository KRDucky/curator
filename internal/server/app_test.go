package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestSessionBoundary(t *testing.T) {
	d := dbtest.Migrated(t)
	h := Handler(Deps{App: NewApplication(d, nil, nil), Log: slog.New(slog.DiscardHandler)})
	request := func(method, path, origin string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://example.test/api/v1/"+path, strings.NewReader(`{"username":"alice","password":"a long passphrase"}`))
		r.RemoteAddr = "10.0.0.5:4567"
		r.Header.Set("Origin", origin)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w
	}
	request("GET", "titles", "", nil, 401)
	request("GET", "indexers", "", nil, 401)
	request("POST", "setup", "http://other.test", nil, 403)
	const origin = "http://example.test"
	w := request("POST", "setup", origin, nil, 200)
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("unsafe session cookie")
	}
	request("GET", "titles", "", cookie, 200)
	request("POST", "logout", "", cookie, 403)
	request("POST", "logout", origin, cookie, 200)
	request("GET", "titles", "", cookie, 401)
	request("POST", "login", origin, nil, 200)
}
