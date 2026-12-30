package migrate

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientDrafts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/base/api/v3/downloadclient" || r.Header.Get("X-Api-Key") != "source-secret" {
			t.Error("unexpected manager request")
		}
		io.WriteString(w, `[
 {"implementation":"QBittorrent","enable":true,"name":"Seed","fields":[{"name":"host","value":"::1"},{"name":"port","value":8080},{"name":"useSsl","value":true},{"name":"urlBase","value":"/q/"},{"name":"username","value":"user"},{"name":"password","value":"private-secret"},{"name":"tvCategory","value":"shows"}]},
 {"implementation":"Sabnzbd","fields":[{"name":"host","value":"sab"},{"name":"port","value":"8081"},{"name":"apiKey","value":"api-secret"},{"name":"movieCategory","value":"films"}]},
 {"implementation":"Sabnzbd","fields":[{"name":"host","value":"unsafe@elsewhere"},{"name":"port","value":80}]},
 {"implementation":"Nzbget","name":"Nzb","fields":[{"name":"host","value":"nzbget"},{"name":"port","value":6789},{"name":"username","value":"nz"},{"name":"password","value":"private-secret"},{"name":"tvCategory","value":"nz-shows"},{"name":"movieCategory","value":"nz-films"}]},
 {"implementation":"Other"}]`)
	}))
	defer srv.Close()
	for _, app := range []string{"sonarr", "radarr"} {
		drafts, err := (Source{App: app, URL: srv.URL + "/base"}).ClientDrafts(t.Context(), "source-secret")
		must(t, err)
		b, err := json.Marshal(drafts)
		must(t, err)
		if len(drafts) != 3 || strings.Contains(string(b), "secret") || drafts[0].URL != "https://[::1]:8080/q" || drafts[0].Username != "user" || !drafts[0].Enabled || drafts[1].URL != "http://sab:8081" ||
			drafts[2].Kind != "nzbget" || drafts[2].URL != "http://nzbget:6789" || drafts[2].Username != "nz" || drafts[2].Category != map[string]string{"sonarr": "nz-shows", "radarr": "nz-films"}[app] {
			t.Fatal("unexpected client projection")
		}
		if app == "sonarr" && drafts[0].Category != "shows" || app == "radarr" && drafts[1].Category != "films" {
			t.Fatal("missing category")
		}
	}
}
