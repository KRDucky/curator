package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestProwlarrSync(t *testing.T) {
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	store := indexer.NewStore(d, keys)
	a := NewApplication(d, nil, nil)
	a.Indexers = indexer.NewService(store, indexer.NewClient("test"), nil)
	ctx := t.Context()
	handler := Handler(Deps{App: a, Log: slog.Default()})
	key := ""
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Api-Key", key)
		handler.ServeHTTP(w, req)
		out := w.Body.String()
		if strings.Contains(out, "remote-secret") {
			t.Fatal("leaked key")
		}
		if w.Code != status {
			t.Fatalf("%s %s got %d: %s", method, path, w.Code, out)
		}
		return out
	}
	const route = "/sonarr/api/v3/indexer"
	const base = "http://feeds:9696/prowlarr"
	call("GET", route, "", 401)
	key, err = store.PairProwlarr(ctx, base+"/")
	if err != nil {
		t.Fatal(err)
	}
	call("GET", route+"/schema", "", 200)
	const feed = `{"name":"Sample","implementation":"Torznab","priority":25,"enableRss":true,"fields":[{"name":"baseUrl","value":"http://feeds:9696/prowlarr/7/"},{"name":"apiPath","value":"/api"},{"name":"apiKey","value":"remote-secret"},{"name":"categories","value":[5000]},{"name":"minimumSeeders","value":2}]}`
	call("POST", route+"/test", strings.Replace(feed, "/7/", "/0/", 1), 200)
	call("POST", route, strings.Replace(feed, "feeds", "elsewhere", 1), 400)
	if strings.TrimSpace(call("GET", route, "", 200)) != "[]" {
		t.Fatal("test created a feed")
	}
	var item indexer.PushResource
	for range 2 {
		if err := json.Unmarshal([]byte(call("POST", route, feed, 201)), &item); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("feeds %d: %v", len(list), err)
	}
	suffix := fmt.Sprintf("/%d", item.ID)
	call("DELETE", "/radarr/api/v3/indexer"+suffix, "", 404)
	call("PUT", route+suffix, strings.Replace(feed, "remote-secret", "********", 1), 200)
	call("GET", route+suffix, "", 200)
	actual, err := store.Feed(ctx, list[0].ID)
	if err != nil || actual.Key != "remote-secret" || actual.URL != base+"/7/api" {
		t.Fatal("feed changed during masked update")
	}
	if _, err := store.PairProwlarr(ctx, "https://different.example"); err == nil {
		t.Fatal("paired another server over existing feeds")
	}
	next, err := store.PairProwlarr(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	call("DELETE", route+suffix, "", 401)
	key = next
	call("DELETE", route+suffix, "", 200)
	call("GET", route+suffix, "", 404)
	if _, err := store.PairProwlarr(ctx, ""); err != nil {
		t.Fatal(err)
	}
	call("GET", route, "", 401)
}
