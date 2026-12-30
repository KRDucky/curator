package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
	"github.com/KRDucky/curator/internal/serviceapi"
)

func TestStagedOverHTTP(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	provider := fakeProvider{items: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApplication(d, lib, nil)
	app.Meta = provider
	app.Searches = search.NewService(search.NewStore(d, keys), nil, nil, nil, nil)
	call := func(h func(http.ResponseWriter, *http.Request) error, method, target, body string, want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := h(rec, httptest.NewRequest(method, target, strings.NewReader(body))); err != nil || rec.Code != want {
			t.Fatalf("%s: %v %d %s", target, err, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	has := func(got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("no %s in %s", w, got)
			}
		}
	}
	dir := t.TempDir()
	root, err := lib.Store().AddStagedRootFolder(ctx, metadata.LibraryMovies, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Store().AddRootFolder(ctx, metadata.LibraryMovies, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	add, err := lib.Add(ctx, library.AddRequest{Library: metadata.LibraryMovies, ID: metadata.ID{Provider: metadata.TMDB, Value: "5"}, Folder: filepath.Join(dir, "Film")})
	if err != nil || !add.Title.Staged {
		t.Fatal(add, err)
	}
	has(call(app.manage, "GET", "/api/v1/manage", "", 200), `"Staged":true,`, `"StagedTitles":1`, `"Staged":false,`, `"StagedTitles":0`)
	has(call(app.list, "GET", "/api/v1/titles", "", 200), `"Staged":true`, fmt.Sprintf(`"Root":%q`, root.ID))
	has(call(app.manage, "POST", "/api/v1/manage", fmt.Sprintf(`{"action":"add","library":"movies","root":%q,"id":{"provider":"tmdb","value":"123"}}`, root.ID), 409), `"staged":true`, "is still staged")
	has(call(app.searches, "POST", "/api/v1/searches", fmt.Sprintf(`{"action":"download","title":%q}`, add.Title.ID), 409), `"staged":true`, "Undated Film is still staged")
	call(app.searches, "POST", "/api/v1/searches", fmt.Sprintf(`{"action":"choose","title":%q}`, add.Title.ID), 202)

	// Other programs aren't offered the folder, but they see the title.
	out, err := (serviceapi.Store{DB: d}).Read(ctx, "radarr", "rootfolder", 0, false)
	if err != nil || strings.Contains(fmt.Sprintf("%s", out), dir) || !strings.Contains(fmt.Sprintf("%s", out), "path") {
		t.Errorf("%s %v", out, err)
	}
	out, err = (serviceapi.Store{DB: d}).Read(ctx, "radarr", "movie", 0, false)
	if err != nil || !strings.Contains(fmt.Sprintf("%s", out), "Undated Film") {
		t.Errorf("%s %v", out, err)
	}
}
