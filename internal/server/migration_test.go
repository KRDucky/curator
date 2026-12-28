package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/migrate"
)

func TestChangedInventoryNeedsPreview(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "Example"), 0755); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":1,"title":"Example","tmdbId":11,"path":"/movies/Example"}]`)
	}))
	defer server.Close()
	a := new(Application)
	source := migrate.Source{App: "radarr", URL: server.URL, Roots: map[string]string{"/movies": root}}
	send := func(revision string) *httptest.ResponseRecorder {
		b, err := json.Marshal(map[string]any{"source": source, "key": "sensitive-token", "revision": revision})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/api/v1/migration", strings.NewReader(string(b)))
		rec := httptest.NewRecorder()
		if err := a.migration(rec, req); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.Body.String(), "sensitive-token") {
			t.Fatal("source key disclosed")
		}
		return rec
	}
	response := send("")
	if response.Code != 200 {
		t.Fatal(response.Body)
	}
	decoder := json.NewDecoder(response.Body)
	var revision string
	for {
		var part struct{ Revision string }
		if err := decoder.Decode(&part); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		revision = part.Revision
	}
	if revision == "" {
		t.Fatal("missing inventory revision")
	}
	source.ImportHistory = true
	if w := send(revision); w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
}
