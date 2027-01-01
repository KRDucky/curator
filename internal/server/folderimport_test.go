package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func TestFolderImportOverHTTP(t *testing.T) {
	d := dbtest.Migrated(t)
	provider := fakeProvider{items: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApplication(d, lib, nil)
	call := func(method, target, body string, want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := app.folderImport(rec, httptest.NewRequest(method, target, strings.NewReader(body))); err != nil || rec.Code != want {
			t.Fatalf("%s %s: %v %d %s", method, body, err, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	dir := t.TempDir()
	for _, name := range []string{"Undated Film", "Another"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, name+".mkv"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := lib.Store().AddRootFolder(t.Context(), metadata.LibraryMovies, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	at := "/api/v1/folder-import?root=" + root.ID.String()
	call("GET", "/api/v1/folder-import?root=x", "", 400)
	call("GET", at+"&offset=-1", "", 400)
	call("POST", at, `{"action":"nope"}`, 400)
	call("POST", at, `{"action":"look","root":"00000000-0000-0000-0000-000000000000"}`, 409)
	if got := call("GET", at, "", 200); !strings.Contains(got, `"scan":null`) || !strings.Contains(got, `"rows":[]`) {
		t.Fatal(got)
	}
	runner := jobs.NewRunner(d, slog.New(slog.DiscardHandler), jobs.Config{})
	lib.RegisterJobs(runner)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	defer func() { cancel(); <-done }()

	until := func(state string) library.FolderPage {
		t.Helper()
		var page library.FolderPage
		for range 1000 {
			page = library.FolderPage{}
			if err := json.Unmarshal([]byte(call("GET", at, "", 200)), &page); err != nil {
				t.Fatal(err)
			}
			if string(page.Scan.State) == state {
				return page
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("still %+v", page.Scan)
		return page
	}
	call("POST", at, fmt.Sprintf(`{"action":"look","root":%q}`, root.ID), 202)
	page := until("ready")
	if len(page.Rows) != 2 || page.Rows[1].Name != "Undated Film" || page.Rows[1].Files != 1 {
		t.Fatalf("%+v", page.Rows)
	}
	call("POST", at, fmt.Sprintf(`{"action":"import","scan":%q,"rows":[]}`, page.Scan.ID), 409)
	call("POST", at, fmt.Sprintf(`{"action":"import","scan":%q,"rows":[{"id":%q,"track":"future"}]}`, page.Scan.ID, page.Rows[1].ID), 409)
	call("POST", at, fmt.Sprintf(`{"action":"import","scan":%q,"rows":[{"id":%q,"track":"none"}]}`, page.Scan.ID, page.Rows[1].ID), 202)
	page = until("ready")
	if page.Rows[1].State != library.FolderImported || page.Rows[0].State == library.FolderImported {
		t.Fatalf("%+v", page.Rows)
	}
}
