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
	titles := `[{"id":1,"title":"Example","tmdbId":11,"path":"/movies/Example"}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, titles)
	}))
	defer server.Close()
	a := NewApplication(dbtest.Migrated(t), nil, nil)
	source := migrate.Source{App: "radarr", Library: migrate.SourceLibrary, URL: server.URL, Roots: map[string]string{"/movies": root}}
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
	titles = strings.Replace(titles, `"tmdbId":11`, `"tmdbId":12`, 1)
	if w := send(revision); w.Code != 409 || !strings.Contains(w.Body.String(), "provider IDs changed: Example (tmdb:11 → tmdb:12)") {
		t.Fatal(w.Code, w.Body)
	}
	source.ImportHistory = true
	if w := send(revision); w.Code != 409 || !strings.Contains(w.Body.String(), "the option to copy history changed") {
		t.Fatal(w.Code, w.Body)
	}
	if w := send("0123abcd"); w.Code != 409 || !strings.Contains(w.Body.String(), "earlier version of Curator") {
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

func TestActiveImport(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	check := func(app string, completed int) {
		t.Helper()
		w := httptest.NewRecorder()
		if err := a.importProgress(w, httptest.NewRequest("GET", "/api/v1/migration?active=true", nil)); err != nil {
			t.Fatal(err)
		}
		var data struct {
			App              string
			Total, Completed int
		}
		if json.Unmarshal(w.Body.Bytes(), &data) != nil || data.App != app || data.Completed != completed || app != "" && data.Total != 12 || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Body)
		}
	}
	check("", 0)
	for i, stmt := range []string{
		`INSERT INTO library_imports(id,source,revision,total) VALUES(gen_random_uuid(),'{"App":"sonarr","URL":"private"}','version',12)`,
		`INSERT INTO library_import_rows(run_id,position,outcome) SELECT id,0,'{"Name":"private"}' FROM library_imports`,
		`UPDATE library_imports SET finished_at=now()`,
	} {
		if _, err := d.Bun.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			check("sonarr", i)
		} else {
			check("", 0)
		}
	}
}
