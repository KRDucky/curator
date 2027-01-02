package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/rename"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
)

type nothingStored struct{}

func (nothingStored) Stored(context.Context, metadata.Kind, metadata.ID) (metadata.Title, bool, error) {
	return metadata.Title{}, false, nil
}

type namingReply struct {
	Errors   any
	Preview  []string
	ID       string
	Error    string
	State    string
	Message  string
	Revision string
	Rows     []rename.Row
	More     bool
	Fields   []struct{ ID, Label, Value string }
	Presets  []struct {
		Name    string
		Formats map[string]string
	}
	Tokens []struct{ Token, Description string }
}

// The whole way that the page goes, with the job runner at work.
func TestNamingPage(t *testing.T) {
	d, ctx := dbtest.Migrated(t), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.DiscardHandler)
	keys, err := secrets.New(d.Bun, bytes.Repeat([]byte{7}, 32), nil)
	must(err)
	ds, err := decision.NewService(decision.ServiceConfig{DB: d, Metadata: nothingStored{}})
	must(err)
	lib := library.NewStore(d)
	app := NewApplication(d, nil, ds)
	app.Importer = importer.NewService(importer.Config{DB: d, Downloads: search.NewStore(d, keys), Decisions: ds, Library: lib, Log: log,
		Clients: importer.ClientsOf(downloadclient.NewService(downloadclient.NewStore(d, keys), "test", log))})
	app.Renames = rename.NewService(rename.Config{DB: d, Decisions: ds, Titles: app.Importer, Log: log})
	runner := jobs.NewRunner(d, log, jobs.Config{Poll: 20 * time.Millisecond})
	app.Renames.RegisterJobs(runner)
	run, stop := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() { ended <- runner.Run(run) }()
	defer func() { stop(); <-ended }()

	call := func(method, query string, body any, want int) (out namingReply) {
		t.Helper()
		raw, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		must(app.naming(rec, httptest.NewRequest(method, "/api/v1/naming?"+query, bytes.NewReader(raw))))
		if rec.Code != want {
			t.Fatalf("%s %v: %d %s", method, body, rec.Code, rec.Body)
		}
		must(json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	post := func(want int, body map[string]any) namingReply {
		t.Helper()
		return call("POST", "library=movies", body, want)
	}
	wait := func(id string) namingReply {
		t.Helper()
		for range 500 {
			r := call("GET", "library=movies&id="+url.QueryEscape(id)+"&offset=0", nil, 200)
			if r.State != "queued" && r.State != "scanning" && r.State != "renaming" {
				return r
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("it never ends")
		return namingReply{}
	}

	call("GET", "library=music", nil, 400)
	page := call("GET", "library=movies", nil, 200)
	if len(page.Fields) != 2 || page.Fields[0].ID != "folder" || page.Fields[1].ID != "file" || len(page.Tokens) < 20 || page.Presets[0].Formats["file"] != page.Fields[1].Value || len(page.Presets[0].Formats) != 2 {
		t.Fatalf("%+v", page)
	}
	if tv := call("GET", "library=tv", nil, 200); len(tv.Fields) != 4 || tv.Presets[0].Formats["specials"] == "" {
		t.Fatalf("%+v", tv)
	}
	bad := post(200, map[string]any{"action": "save", "formats": map[string]string{"folder": "{Movie Title}", "file": "{Movie Titel}"}})
	if e, ok := bad.Errors.(map[string]any); !ok || len(e) != 1 || !strings.Contains(e["file"].(string), "{Movie Titel}") {
		t.Fatalf("%+v", bad)
	}
	post(400, map[string]any{"action": "save", "formats": map[string]string{"folder": "{Movie Title}", "file": "{Movie Title}", "other": "x"}})
	post(400, map[string]any{"action": "burn", "formats": page.Presets[0].Formats})

	dir := filepath.Join(t.TempDir(), "movies")
	must(os.MkdirAll(filepath.Join(dir, "film"), 0o755))
	_, err = lib.AddRootFolder(ctx, metadata.LibraryMovies, dir, false)
	must(err)
	source := metadata.ID{Provider: metadata.TMDB, Value: "77"}
	item, err := metadata.NewStore(d).Resolve(ctx, metadata.Movie, []metadata.ID{source}, "tmdb")
	must(err)
	film, err := lib.AddTitle(ctx, library.NewTitle{Library: metadata.LibraryMovies, Item: item, Source: source, Name: "Some Movie", Year: 2015, Path: filepath.Join(dir, "film")})
	must(err)
	was := filepath.Join(dir, "film", "a.mkv")
	must(os.WriteFile(was, []byte("a"), 0o644))
	st, err := os.Stat(was)
	must(err)
	_, err = lib.AddFile(ctx, library.NewFile{TitleID: film.ID, Path: was, Size: 1, ModifiedAt: st.ModTime(), Method: library.ImportAdopted})
	must(err)

	mine := map[string]string{"folder": "{Movie Title} ({Release Year}) {[Source Id]}", "file": "{Movie Title} ({Release Year})"}
	if r := post(200, map[string]any{"action": "preview", "formats": mine}); len(r.Preview) != 1 || !strings.HasPrefix(r.Preview[0], "Sample Title (2024) [tmdbid-") {
		t.Fatalf("%+v", r)
	}
	if r := post(409, map[string]any{"action": "impact", "formats": mine}); !strings.Contains(r.Error, "Save the formats first") {
		t.Fatalf("%+v", r)
	}
	post(200, map[string]any{"action": "save", "formats": mine})
	if now := call("GET", "library=movies", nil, 200); now.Fields[1].Value != mine["file"] {
		t.Fatalf("it wasn't saved: %+v", now.Fields)
	}
	if _, err := os.Stat(was); err != nil {
		t.Fatal("saving renamed a file", err)
	}
	seen := wait(post(202, map[string]any{"action": "impact", "formats": mine}).ID)
	if seen.State != "ready" || len(seen.Rows) != 2 || seen.Rows[0].To != "Some Movie (2015) [tmdbid-77]/Some Movie (2015).mkv" {
		t.Fatalf("%+v", seen)
	}
	post(400, map[string]any{"action": "rename", "formats": mine, "revision": seen.Revision})
	post(409, map[string]any{"action": "rename", "formats": mine, "revision": "x", "titles": "all"})
	id := post(202, map[string]any{"action": "rename", "formats": mine, "revision": seen.Revision, "titles": "all"}).ID
	if r := wait(id); r.State != "done" {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, seen.Rows[0].To)); err != nil {
		t.Fatal(err)
	}
	if id2 := post(202, map[string]any{"action": "undo", "id": id}).ID; id2 != id {
		t.Fatal(id2)
	}
	wait(id)
	if _, err := os.Stat(was); err != nil {
		t.Fatal("not undone", err)
	}
	post(404, map[string]any{"action": "undo", "id": id})
	call("GET", "library=tv&id="+id, nil, 404)
	call("GET", "library=movies&id=x", nil, 400)
	call("GET", "library=movies&offset=-1&id="+id, nil, 400)

	mux := http.NewServeMux()
	app.routes(mux, log)
	for _, m := range []string{"GET", "POST"} { // so that the page is shown
		if _, p := mux.Handler(httptest.NewRequest(m, "/api/v1/naming", nil)); p != m+" /api/v1/naming" {
			t.Error(m, p)
		}
	}
}
