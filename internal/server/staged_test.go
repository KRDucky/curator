package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/rename"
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

func TestStagingOverHTTP(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	provider := fakeProvider{items: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	decisions, err := decision.NewService(decision.ServiceConfig{DB: d, Metadata: fakeStored{}})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApplication(d, lib, decisions)
	app.Renames = rename.NewService(rename.Config{DB: d, Decisions: decisions, Titles: freeTitles{lib.Store()}})
	runner := jobs.NewRunner(d, slog.New(slog.DiscardHandler), jobs.Config{})
	app.Renames.RegisterJobs(runner)
	call := func(method, target, body string, want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := app.staging(rec, httptest.NewRequest(method, "/api/v1/staging"+target, strings.NewReader(body))); err != nil || rec.Code != want {
			t.Fatalf("%s %s: %v %d %s", target, body, err, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	dir := t.TempDir()
	root, err := lib.Store().AddStagedRootFolder(ctx, metadata.LibraryMovies, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "Film"), 0o755); err != nil {
		t.Fatal(err)
	}
	add, err := lib.Add(ctx, library.AddRequest{Library: metadata.LibraryMovies, ID: metadata.ID{Provider: metadata.TMDB, Value: "5"}, Folder: filepath.Join(dir, "Film")})
	if err != nil {
		t.Fatal(err)
	}
	at := "?root=" + root.ID.String()
	post := func(rest string, want int) string {
		t.Helper()
		return call("POST", "", fmt.Sprintf(`{"root":%q,%s}`, root.ID, rest), want)
	}
	call("GET", "", "", 400)
	call("GET", "?root="+uuid.NewString(), "", 404)
	call("GET", at+"&show=some", "", 400)
	call("GET", at+"&offset=-1", "", 400)
	call("GET", at+"&title=x", "", 400)
	call("GET", at+"&title="+uuid.NewString(), "", 404)
	if got := call("GET", at, "", 200); !strings.Contains(got, `"state":"staged"`) || !strings.Contains(got, `"writable":{"ok":true,"problem":""}`) || !strings.Contains(got, `"rows":[]`) {
		t.Error(got)
	}
	post(`"action":"dance"`, 400)
	post(`"action":"apply","revision":"x","titles":"all"`, 400)
	post(`"action":"apply","revision":"x","names":"keep"`, 400)
	post(`"action":"apply","revision":"x","names":"keep","titles":"some"`, 400)
	post(`"action":"apply","revision":"x","names":"keep","titles":[]`, 400)
	post(`"action":"apply","revision":"x","names":"keep","titles":"all"`, 409)
	post(`"action":"stop"`, 400)
	post(`"action":"undo"`, 400)
	nobody := fmt.Sprintf(`,"id":%q`, uuid.New())
	post(`"action":"stop"`+nobody, 404)
	post(`"action":"undo"`+nobody, 404)
	if got := post(`"action":"preview"`, 202); !strings.Contains(got, `"id":"`) {
		t.Error(got)
	}
	post(`"action":"preview"`, 409)
	var seen struct {
		State, Revision string
		Undo            struct{ ID uuid.UUID }
		Rows            []struct {
			Title uuid.UUID
			ID    struct{ Provider, Value string }
		}
	}
	// Curator's own runner does the job.
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = runner.Run(runCtx) }()
	defer func() { stop(); <-done }()
	wait := func(state string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			raw := call("GET", at, "", 200)
			if err := json.Unmarshal([]byte(raw), &seen); err != nil {
				t.Fatal(err)
			}
			if seen.State == state && (state != "staged" || seen.Revision != "") {
				return
			}
			if time.Now().After(end) {
				t.Fatal(state, "isn't reached: ", raw)
			}
		}
	}
	wait("staged")
	if len(seen.Rows) != 1 || seen.Rows[0].Title != add.Title.ID || seen.Rows[0].ID.Provider != "tmdb" || seen.Rows[0].ID.Value != "5" {
		t.Errorf("%+v", seen)
	}
	if got := call("GET", at+"&title="+add.Title.ID.String()+"&fileOffset=0", "", 200); got != `{"files":[],"more":false}`+"\n" {
		t.Errorf("%q", got)
	}
	if os.Getuid() != 0 {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		if got := post(fmt.Sprintf(`"action":"apply","revision":%q,"names":"rename","titles":[%q]`, seen.Revision, add.Title.ID), 422); !strings.Contains(got, dir) {
			t.Error(got)
		}
		if got := call("GET", at, "", 200); !strings.Contains(got, `"ok":false`) {
			t.Error(got)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	post(fmt.Sprintf(`"action":"apply","revision":%q,"names":"rename","titles":[%q]`, seen.Revision, add.Title.ID), 202)
	wait("live")
	if _, err := os.Stat(filepath.Join(dir, "Film")); !os.IsNotExist(err) {
		t.Error("not renamed", err)
	}
	post(`"action":"preview"`, 409)
	post(`"action":"undo"`+nobody, 409)
	post(fmt.Sprintf(`"action":"undo","id":%q`, seen.Undo.ID), 202)
	wait("staged")
	if _, err := os.Stat(filepath.Join(dir, "Film")); err != nil {
		t.Error(err)
	}
}

// freeTitles holds a title that nothing else uses.
type freeTitles struct{ *library.Store }

func (f freeTitles) HoldTitle(ctx context.Context, id uuid.UUID, do func(context.Context, library.Title) error) error {
	t, err := f.Title(ctx, id)
	if err != nil {
		return err
	}
	return do(ctx, t)
}

type fakeStored struct{}

func (fakeStored) Stored(context.Context, metadata.Kind, metadata.ID) (metadata.Title, bool, error) {
	return metadata.Title{}, false, nil
}
