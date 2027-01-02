package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	dc "github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestClientControls(t *testing.T) {
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, nil, nil)
	a.Clients = dc.NewService(dc.NewStore(d, keys), "test", nil)
	sab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.PostFormValue("apikey") != "sample-secret" {
			t.Error("missing test credential")
		}
		switch r.PostFormValue("mode") {
		case "get_cats":
			fmt.Fprint(w, `{"categories":["curator-tv"]}`)
		case "version":
			fmt.Fprint(w, `{"version":"test"}`)
		case "fullstatus":
			fmt.Fprint(w, `{"status":{"completedir":"/downloads"}}`)
		default:
			t.Error("unexpected command")
		}
	}))
	defer sab.Close()
	call := func(req any) string {
		t.Helper()
		method := "POST"
		if req == nil {
			method = "GET"
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/api/v1/clients", strings.NewReader(string(raw)))
		if err := a.clients(w, r); err != nil || w.Code != 200 || strings.Contains(w.Body.String(), "sample-secret") {
			t.Fatal(err, w.Code, w.Body)
		}
		return w.Body.String()
	}
	create := map[string]any{"action": "create", "kind": "sabnzbd", "name": "local", "url": sab.URL, "password": "sample-secret", "settings": dc.DefaultSettings(dc.SABnzbd)}
	if result := call(create); !strings.Contains(result, "curator-movies") || !strings.Contains(result, "mapping") {
		t.Fatal(result)
	}
	if !strings.Contains(call(nil), "local") {
		t.Fatal("missing client")
	}
	clients, err := a.Clients.Store().List(t.Context())
	if err != nil || len(clients) != 1 {
		t.Fatal(err)
	}
	id := clients[0].ID
	delete(create, "password")
	create["action"] = "update"
	create["id"] = id
	call(create)
	for _, op := range []string{"check", "pause", "resume", "delete"} {
		call(map[string]any{"action": op, "id": id})
	}
	if strings.Contains(call(nil), "local") {
		t.Fatal("client remains")
	}
}
