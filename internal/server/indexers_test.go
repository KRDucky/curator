package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestFeedControls(t *testing.T) {
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, nil, nil)
	a.Indexers = indexer.NewService(indexer.NewStore(d, keys), indexer.NewClient("test"), nil)
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "feed-secret" {
			t.Error("missing credentials")
		}
		if r.URL.Query().Get("t") == "caps" {
			fmt.Fprint(w, `<caps><searching><search available="yes" supportedParams="q"/></searching></caps>`)
			return
		}
		fmt.Fprint(w, `<rss><channel></channel></rss>`)
	}))
	defer feed.Close()
	call := func(body string) string {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/api/v1/indexers", strings.NewReader(body))
		w := httptest.NewRecorder()
		if err := a.indexers(w, r); err != nil || w.Code != 200 || strings.Contains(w.Body.String(), "feed-secret") || strings.Contains(w.Body.String(), feed.URL) {
			t.Fatalf("%v %d %s", err, w.Code, w.Body)
		}
		return w.Body.String()
	}
	call(fmt.Sprintf(`{"action":"create","name":"Example","protocol":"usenet","url":"%s","key":"feed-secret","settings":{"priority":5,"libraries":["tv"]}}`, feed.URL))
	bad := httptest.NewRequest("POST", "/api/v1/indexers", strings.NewReader(`{"action":"manager","manager":"jackett","url":"http://example.test?x=1"}`))
	rejection := httptest.NewRecorder()
	if err := a.indexers(rejection, bad); err != nil || rejection.Code != 422 || !strings.Contains(rejection.Body.String(), "without a ?") {
		t.Fatal(rejection.Body, err)
	}
	rows, err := a.Indexers.Store().List(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	for _, op := range []string{"pause", "resume", "delete"} {
		call(fmt.Sprintf(`{"action":"%s","id":"%s"}`, op, rows[0].ID))
		body := call("")
		if (op == "pause") != strings.Contains(body, "paused") || (op == "delete") == strings.Contains(body, "Example") {
			t.Fatal(body)
		}
	}
}
