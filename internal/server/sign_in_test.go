package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

type visitor struct{ peer, host, forwarded string }

func TestSignInForLocalAddresses(t *testing.T) {
	app := NewApplication(dbtest.Migrated(t), nil, nil)
	mux := http.NewServeMux()
	app.routes(mux, slog.New(slog.DiscardHandler))
	var cookie *http.Cookie
	call := func(v visitor, method, path, body string, signedIn bool) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, "http://x/api/v1/"+path, strings.NewReader(body))
		r.RemoteAddr, r.Host = netip.AddrPortFrom(netip.MustParseAddr(v.peer), 8000).String(), v.host
		origin := "http://" + v.host
		if v.forwarded != "" {
			r.Header.Set("X-Forwarded-For", v.forwarded)
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-Host", v.host)
			origin = "https://" + v.host
		}
		r.Header.Set("Origin", origin)
		if signedIn {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if c := w.Result().Cookies(); len(c) == 1 && c[0].Value != "" {
			cookie = c[0]
		}
		return w.Code, w.Body.String()
	}
	lan := visitor{peer: "192.168.1.20", host: "nas:5500"}
	proxied := visitor{peer: "172.18.0.5", host: "curator.example.com", forwarded: "192.168.1.20"}
	wan := visitor{peer: "172.18.0.5", host: "curator.example.com", forwarded: "203.0.113.9"}
	who := func(v visitor) (out struct {
		Username string
		Setup    bool
		Local    bool
	}) {
		t.Helper()
		code, body := call(v, "GET", "session", "", false)
		if code != 200 || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatal(code, body)
		}
		return out
	}
	const pw = `"password":"a long test password"`
	if code, body := call(lan, "POST", "setup", `{"username":"manager",`+pw+`}`, false); code != 200 {
		t.Fatal(code, body)
	}
	if got := who(lan); got.Username != "" || got.Local {
		t.Fatal("signed in without the setting", got)
	}
	if code, _ := call(lan, "GET", "sign-in", "", false); code != 401 {
		t.Fatal("settings without a session", code)
	}
	save := func(v visitor, rest string, signedIn bool) int {
		t.Helper()
		code, _ := call(v, "POST", "sign-in", "{"+rest+"}", signedIn)
		return code
	}
	const all = `"noPassword":true,"proxies":["172.18.0.5"],"hosts":["curator.example.com"]`
	if code := save(lan, all, true); code != 401 {
		t.Error("changed without the password", code)
	}
	if code := save(lan, all+`,"password":"the wrong password"`, true); code != 401 {
		t.Error("changed with a wrong password", code)
	}
	// These would lock the user out at once.
	if code := save(lan, `"noPassword":true,"proxies":["192.168.1.0/24"],"hosts":[],`+pw, true); code != 422 {
		t.Error("trusted the user's own address as a proxy", code)
	}
	if code := save(lan, `"noPassword":true,"proxies":["nginx"],"hosts":[],`+pw, true); code != 422 {
		t.Error("bad proxy", code)
	}
	// An unlisted proxy can make the internet look local, so the user lists it
	// or says that there is none.
	const noList = `"noPassword":true,"proxies":[],"hosts":[],`
	if code, body := call(lan, "POST", "sign-in", "{"+noList+pw+"}", true); code != 422 || !strings.Contains(body, "reverse proxy") {
		t.Error("switched on without a word about proxies", code, body)
	}
	if got := who(lan); got.Local {
		t.Error("in after a refused change")
	}
	if code, body := call(lan, "GET", "sign-in", "", true); code != 200 || !strings.Contains(body, `"noProxy":false`) || !strings.Contains(body, `"local":true`) {
		t.Error("what the setting would do for this visitor", code, body)
	}
	if code, body := call(lan, "POST", "sign-in", "{"+noList+`"noProxy":true,`+pw+"}", true); code != 200 || !strings.Contains(body, `"noProxy":true`) {
		t.Error("the user said there is no proxy", code, body)
	}
	if got := who(lan); !got.Local {
		t.Error("the password is still needed", got)
	}
	if got := who(proxied); got.Local {
		t.Error("an unlisted proxy got in", got)
	}
	if code := save(lan, `"noPassword":false,"proxies":[],"hosts":[],`+pw, true); code != 200 {
		t.Error("switching it off needs no word about proxies", code)
	}
	// A listed proxy takes the word back.
	if code, body := call(lan, "POST", "sign-in", "{"+all+`,"noProxy":true,`+pw+"}", true); code != 200 || !strings.Contains(body, `"noProxy":false`) {
		t.Fatal("save", code, body)
	}
	for _, v := range []visitor{lan, proxied} {
		if got := who(v); got.Username != "manager" || !got.Local {
			t.Errorf("%+v: %+v", v, got)
		}
		if code, body := call(v, "GET", "sign-in", "", false); code != 200 || !strings.Contains(body, `"proxiesFrom":"settings"`) || !strings.Contains(body, `"address":"192.168.1.20"`) {
			t.Errorf("%+v: %d %s", v, code, body)
		}
	}
	// From the internet, and wherever that can't be ruled out.
	for _, v := range []visitor{wan,
		{peer: "203.0.113.9", host: "nas:5500"},
		{peer: "192.168.1.77", host: "nas:5500", forwarded: "192.168.1.20"},
		{peer: "172.18.0.5", host: "curator.example.com", forwarded: "192.168.1.20, 203.0.113.9"},
		{peer: "192.168.1.20", host: "evil.example.net"},
		{peer: "172.18.0.1", host: "nas:5500"}} {
		if got := who(v); got.Username != "" || got.Local || got.Setup {
			t.Errorf("%+v got in: %+v", v, got)
		}
		if code, _ := call(v, "GET", "sign-in", "", false); code != 401 {
			t.Errorf("%+v: %d", v, code)
		}
	}
	// A password works from anywhere, and is needed to change this.
	if code, body := call(wan, "POST", "login", `{"username":"manager",`+pw+`}`, false); code != 200 {
		t.Fatal(code, body)
	}
	if code, body := call(wan, "GET", "sign-in", "", true); code != 200 || !strings.Contains(body, "internet") {
		t.Error(code, body)
	}
	if code := save(proxied, all, false); code != 401 {
		t.Error("changed without the password", code)
	}
	if code := save(proxied, `"noPassword":true,"proxies":[],"hosts":[],`+pw, false); code != 422 {
		t.Error("dropped the proxy in use", code)
	}
	// Trusting the address behind the proxy would refuse every later request.
	for _, list := range []string{`"172.18.0.5","192.168.1.0/24"`, `"172.18.0.5","192.168.1.20"`} {
		if code := save(proxied, `"noPassword":true,"hosts":["curator.example.com"],"proxies":[`+list+`],`+pw, false); code != 422 {
			t.Error("trusted the proxied user's own address as a proxy", list, code)
		}
		if code, body := call(proxied, "GET", "session", "", false); code != 200 || !strings.Contains(body, "manager") {
			t.Fatal("the next request after a refused change", code, body)
		}
		if code, body := call(proxied, "GET", "sign-in", "", false); code != 200 || !strings.Contains(body, `"proxies":["172.18.0.5/32"]`) {
			t.Error("a refused change was saved", code, body)
		}
	}
	if code := save(proxied, `"noPassword":false,"proxies":["172.18.0.5"],"hosts":[],`+pw, false); code != 200 {
		t.Error("off", code)
	}
	if got := who(lan); got.Username != "" {
		t.Error("still open", got)
	}

	// The environment's list replaces the saved one.
	app.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.9.0.2/32")}
	if code, body := call(lan, "GET", "sign-in", "", true); code != 200 || !strings.Contains(body, `"proxiesFrom":"environment"`) || !strings.Contains(body, "10.9.0.2/32") {
		t.Error(code, body)
	}
	if code := save(lan, all+","+pw, true); code != 422 {
		t.Error("saved proxies that have no effect", code)
	}
	if code := save(lan, `"noPassword":true,"proxies":["10.9.0.2/32"],"hosts":[],`+pw, true); code != 200 {
		t.Error("the rest can still be saved", code)
	}
	// Without that list, nothing says any more that no proxy is missing.
	if _, err := app.db.Bun.ExecContext(t.Context(), `UPDATE settings SET value = value || '{"proxies":[]}' WHERE key = 'access'`); err != nil {
		t.Fatal(err)
	}
	if got := who(lan); !got.Local {
		t.Error("the environment's list counts as one", got)
	}
	// Word given beside the environment's list isn't kept for later.
	if code := save(lan, `"noPassword":true,"proxies":["10.9.0.2/32"],"hosts":[],"noProxy":true,`+pw, true); code != 200 {
		t.Error("save beside the environment's list", code)
	}
	app.TrustedProxies = nil
	if got := who(lan); got.Local {
		t.Error("open without a list", got)
	}
	if code, body := call(lan, "GET", "sign-in", "", true); code != 200 || !strings.Contains(body, `"local":false`) || !strings.Contains(body, "reverse proxy") {
		t.Error("the reason isn't shown", code, body)
	}
}

func TestNoPasswordBeforeSetup(t *testing.T) {
	d := dbtest.Migrated(t)
	app := NewApplication(d, nil, nil)
	if _, err := d.Bun.ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES ('access', '{"noPassword":true}')`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	app.routes(mux, slog.New(slog.DiscardHandler))
	r := httptest.NewRequest("GET", "http://nas/api/v1/session", nil)
	r.RemoteAddr = "192.168.1.20:80"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"setup":true`) || !strings.Contains(w.Body.String(), `"username":""`) {
		t.Error(w.Body)
	}
	r = httptest.NewRequest("GET", "http://nas/api/v1/sign-in", nil)
	r.RemoteAddr = "192.168.1.20:80"
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Error("in without an account", w.Code)
	}
}
