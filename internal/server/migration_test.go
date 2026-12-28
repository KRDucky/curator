package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/migrate"
	"github.com/KRDucky/curator/internal/secrets"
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

func TestProviderSaveIsAtomic(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a.Keys = keys
	payload, _ := json.Marshal(map[secrets.Name]string{secrets.TMDBAPIKey: "first", secrets.TVDBAPIKey: "bad\nkey"})
	r := httptest.NewRequest("POST", "/api/v1/providers", strings.NewReader(string(payload)))
	w := httptest.NewRecorder()
	if err := a.providers(w, r); err != nil || w.Code != 422 {
		t.Fatal(w.Code, err)
	}
	if _, _, err := keys.Get(t.Context(), secrets.TMDBAPIKey); !errors.Is(err, secrets.ErrNotSet) {
		t.Fatal("first key was not rolled back", err)
	}
}
