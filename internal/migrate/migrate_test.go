package migrate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/google/uuid"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestInventories(t *testing.T) {
	root := t.TempDir()
	must(t, os.Mkdir(filepath.Join(root, "Show"), 0755))
	for _, app := range []string{"sonarr", "radarr", "scryer"} {
		t.Run(app, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if app == "scryer" {
					if r.Method != "POST" || r.URL.Path != "/base/graphql" || r.Header.Get("Authorization") != "Bearer test" {
						t.Error("unexpected GraphQL request")
					}
					b, _ := io.ReadAll(r.Body)
					if strings.Contains(string(b), `"offset":1`) {
						fmt.Fprint(w, `{"data":{"titles":{"hasMore":false,"items":[]}}}`)
						return
					}
					fmt.Fprint(w, `{"data":{"titles":{"hasMore":true,"items":[{"id":"s","name":"Show","facet":"ANIME","monitored":true,"externalIds":[{"source":"tvdb","value":"11","kind":"series"}],"rootFolderPath":"/old","mediaFiles":[{"filePath":"/old/Show/Season 1/file.mkv"}]}]}}}`)
					return
				}
				endpoint := "series"
				if app == "radarr" {
					endpoint = "movie"
				}
				if r.Method != "GET" || r.URL.Path != "/base/api/v3/"+endpoint || r.Header.Get("X-Api-Key") != "test" {
					t.Error("unexpected API request")
				}
				fmt.Fprint(w, `[{"id":1,"title":"Show","path":"/old/Show","tvdbId":11,"tmdbId":44,"seriesType":"anime","monitorNewItems":"none","monitored":true,"qualityProfileId":4}]`)
			}))
			defer server.Close()
			s := Source{App: app, URL: server.URL + "/base/", Library: SourceLibrary, Roots: map[string]string{"/old": root}}
			rows, err := Inventory(t.Context(), s, "test")
			must(t, err)
			must(t, Plan(s, rows))
			if (rows[0].TrackNew != nil) != (app == "sonarr") || rows[0].TrackNew != nil && *rows[0].TrackNew {
				t.Fatal("unexpected future monitoring")
			}
			if len(rows) != 1 || rows[0].Problem != "" || !rows[0].Monitored || rows[0].Folder != filepath.Join(root, "Show") {
				t.Fatalf("%+v", rows)
			}
			if app == "radarr" {
				if rows[0].primary().Value != "44" || rows[0].Library != metadata.LibraryMovies {
					t.Fatal(rows)
				}
			} else if rows[0].primary().Value != "11" || rows[0].Library != metadata.LibraryAnime {
				t.Fatal(rows)
			}
		})
	}
}

func TestRefuseSourceErrors(t *testing.T) {
	for _, status := range []int{200, 301, 401} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"errors":[{"message":"secret"}]}`)
		}))
		_, err := Inventory(t.Context(), Source{App: "scryer", URL: server.URL}, "secret")
		server.Close()
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
}

func TestPlanRefusesUnsafeAndAmbiguousPaths(t *testing.T) {
	root := t.TempDir()
	must(t, os.Symlink(t.TempDir(), filepath.Join(root, "out")))
	for _, n := range []string{"A", "B", "Bad {tmdb-2}"} {
		must(t, os.Mkdir(filepath.Join(root, n), 0755))
	}
	var rows []Entry
	for _, p := range []string{"/root/A", "/root/B", "/root2/A", "/root/../A", "/root/out", "/root/Bad {tmdb-2}", "/root/."} {
		rows = append(rows, Entry{Name: "A", Library: metadata.LibraryMovies, SourcePath: p, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "1"}}})
	}
	must(t, Plan(Source{Library: metadata.LibraryMovies, Roots: map[string]string{"/root": root}}, rows))
	for _, e := range rows {
		if e.Problem == "" {
			t.Errorf("accepted %+v", e)
		}
	}
}

type movieCatalog struct {
	library.Metadata
	store *metadata.Store
}

func (m movieCatalog) Get(ctx context.Context, kind metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error) {
	item, err := m.store.Resolve(ctx, kind, []metadata.ID{id}, "test")
	return item, metadata.Title{Name: "Example", Year: 2022}, err
}

func TestApplyInPlace(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	catalog := movieCatalog{store: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: catalog, Items: catalog.store})
	must(t, err)
	root := t.TempDir()
	_, err = lib.Store().AddRootFolder(ctx, metadata.LibraryMovies, root, false)
	must(t, err)
	root = filepath.Join(root, "nested")
	must(t, os.Mkdir(root, 0755))
	folder := filepath.Join(root, "Example (2022)")
	must(t, os.Mkdir(folder, 0755))
	path := filepath.Join(folder, "Example.2022.1080p.WEB-DL.mkv")
	must(t, os.WriteFile(path, []byte("unchanged"), 0644))
	rows := []Entry{{Name: "Example", SourcePath: "/movies/Example (2022)", Library: metadata.LibraryMovies, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "42"}}}}
	must(t, Plan(Source{Library: metadata.LibraryMovies, Roots: map[string]string{"/movies": root}}, rows))
	rows[0].ExpectedFiles = 1
	for _, want := range []string{"added", "existing"} {
		out := Apply(ctx, lib, catalog, rows[0])
		if out.Status != want || out.Problem != "" || out.PresentFiles == nil || *out.PresentFiles != 1 {
			t.Fatalf("%+v", out)
		}
	}
	title, err := lib.Store().TitleByPath(ctx, folder)
	must(t, err)
	retry := rows[0]
	retry.ExpectedFiles = 2
	if short := Apply(ctx, lib, catalog, retry); !strings.Contains(short.Problem, "found 1 of at least 2") {
		t.Fatal(short)
	}
	retry.ExpectedFiles = 1
	retry.episodeError = "source unavailable"
	result := Apply(ctx, lib, catalog, retry)
	if result.Status != "existing" || !strings.Contains(result.Problem, "source unavailable") {
		t.Fatal(result)
	}
	files, err := lib.Store().Files(ctx, title.ID)
	must(t, err)
	if title.Tracked || len(files) != 1 || files[0].Path != path {
		t.Fatalf("title %+v files %+v", title, files)
	}
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != "unchanged" {
		t.Fatal("media changed")
	}
}

func TestEpisodeFlagsAndHistory(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	store := library.NewStore(d)
	root := t.TempDir()
	_, err := store.AddRootFolder(ctx, metadata.LibraryTV, root, false)
	must(t, err)
	id := metadata.ID{Provider: metadata.TVDB, Value: "123"}
	item, err := metadata.NewStore(d).Resolve(ctx, metadata.Series, []metadata.ID{id}, "test")
	must(t, err)
	title, err := store.AddTitle(ctx, library.NewTitle{Item: item, Source: id, Name: "Series", Library: metadata.LibraryTV, Path: filepath.Join(root, "Series"), Track: library.TrackAll})
	must(t, err)
	ep := library.Episode{ID: db.NewID(), TitleID: title.ID, Season: 1, Number: 2, SourceID: "33", Tracked: true}
	_, err = d.Bun.NewInsert().Model(&ep).Exec(ctx)
	must(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/episode" {
			if r.URL.Query().Get("seriesId") != "22" {
				t.Error("missing series filter")
			}
			fmt.Fprint(w, `[{"seriesId":22,"tvdbId":33,"seasonNumber":1,"episodeNumber":1,"monitored":false}]`)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			fmt.Fprint(w, `{"page":1,"totalRecords":2,"records":[{"id":7,"seriesId":22,"episodeId":55,"date":"2024-02-15T12:00:00Z","eventType":"grabbed","sourceTitle":"Example","data":{"secret":"omit"}}]}`)
		} else {
			fmt.Fprint(w, `{"page":2,"totalRecords":2,"records":[{"id":8,"seriesId":99}]}`)
		}
	}))
	defer server.Close()
	s := Source{URL: server.URL, App: "sonarr"}
	flags, err := s.Episodes(ctx, "key", 22)
	must(t, err)
	if monitoring(ctx, store, title, flags, false) == nil {
		t.Fatal("missed existing monitoring conflict")
	}
	collision := append(flags, Episode{SeriesID: 22, SeasonNumber: 1, EpisodeNumber: 2, Monitored: new(true)})
	if monitoring(ctx, store, title, collision, true) == nil {
		t.Fatal("accepted colliding TVDB and episode number matches")
	}
	unchanged, err := store.Episodes(ctx, title.ID)
	must(t, err)
	if !unchanged[0].Tracked {
		t.Fatal("partially applied ambiguous monitoring")
	}
	must(t, monitoring(ctx, store, title, flags, true))
	must(t, monitoring(ctx, store, title, flags, false))
	eps, err := store.Episodes(ctx, title.ID)
	must(t, err)
	if len(eps) != 1 || eps[0].Tracked {
		t.Fatal(eps)
	}
	for _, want := range []int{1, 0} {
		stats, err := s.History(ctx, d, "key", map[int]uuid.UUID{22: title.ID})
		must(t, err)
		if stats.Read != 2 || stats.Added != want || stats.Skipped != 1 {
			t.Fatal(stats)
		}
	}
}

func TestTaggedSource(t *testing.T) {
	d := dbtest.Migrated(t)
	catalog := movieCatalog{store: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: catalog, Items: catalog.store})
	must(t, err)
	for _, c := range []struct {
		lib          metadata.Library
		folder, want string
	}{
		{metadata.LibraryTV, "/tv/A {tmdb-11}", "tmdb:11"},
		{metadata.LibraryAnimeMovies, "/films/B [anilistid-33]", "anilist:33"},
		{metadata.LibraryTV, "/tv/C {tmdb-11} {tvdb-1}", "tvdb:1"},
		{metadata.LibraryTV, "/tv/D", ":"},
	} {
		id, tagged, err := lib.TaggedSource(t.Context(), c.lib, c.folder)
		must(t, err)
		if id.String() != c.want || tagged != (c.want != ":") {
			t.Errorf("%s: %v %v", c.folder, id, tagged)
		}
	}
}

func TestMixedRoot(t *testing.T) {
	root := t.TempDir()
	var rows []Entry
	for i, lib := range []metadata.Library{metadata.LibraryAnime, metadata.LibraryTV, metadata.LibraryTV} {
		name := fmt.Sprint(i + 1)
		must(t, os.Mkdir(filepath.Join(root, name), 0755))
		rows = append(rows, Entry{Name: name, SourcePath: "/shows/" + name, Library: lib, IDs: []metadata.ID{{Provider: metadata.TVDB, Value: name}}})
	}
	must(t, Plan(Source{Library: SourceLibrary, Roots: map[string]string{"/shows": root}}, rows))
	for _, e := range rows {
		if e.RootLibrary != metadata.LibraryTV || !e.MixedRoot {
			t.Fatal(rows)
		}
	}
}

func TestWantedTitleWithoutFolder(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	catalog := movieCatalog{store: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: catalog, Items: catalog.store})
	must(t, err)
	root := t.TempDir()
	source := Source{App: "radarr", Library: metadata.LibraryMovies, Roots: map[string]string{"/movies": root}}
	entry := Entry{Name: "Example", Monitored: true, NoFiles: true, SourcePath: "/movies/Example", Library: metadata.LibraryMovies, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "42"}}}
	plan := func(e Entry, want bool) Entry {
		t.Helper()
		rows := []Entry{e}
		must(t, Plan(source, rows))
		if rows[0].Wanted != want || (rows[0].Problem == "") != want {
			t.Fatalf("%+v", rows[0])
		}
		return rows[0]
	}
	plan(entry, false)
	source.IncludeWanted = true
	unknown := entry
	unknown.NoFiles = false
	plan(unknown, false)
	missingParent := entry
	missingParent.SourcePath = "/movies/missing/Example"
	plan(missingParent, false)
	planned := plan(entry, true)
	out := Apply(ctx, lib, catalog, planned)
	if !out.Added || out.Problem != "" {
		t.Fatal(out)
	}
	if again := Apply(ctx, lib, catalog, planned); again.Added || again.Problem != "" || again.Status != "existing" {
		t.Fatal(again)
	}
	title, err := lib.Store().TitleByPath(ctx, planned.Folder)
	must(t, err)
	if !title.Tracked {
		t.Fatal("wanted title should be tracked")
	}
	roots, err := lib.Store().RootFolders(ctx)
	must(t, err)
	if len(roots) != 1 || !roots[0].Staged || !title.Staged {
		t.Fatal("the import didn't stage what it brought", roots, title)
	}
	if _, err = os.Stat(planned.Folder); !os.IsNotExist(err) {
		t.Fatal("folder created", err)
	}
	must(t, os.Symlink(filepath.Join(root, "missing"), planned.Folder))
	plan(entry, false)
}

// A root folder that was there before stays as it is, and so do its titles.
func TestImportIntoLiveRoot(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	catalog := movieCatalog{store: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: catalog, Items: catalog.store})
	must(t, err)
	root := t.TempDir()
	_, err = lib.Store().AddRootFolder(ctx, metadata.LibraryMovies, root, false)
	must(t, err)
	rows := []Entry{{Name: "Example", Monitored: true, NoFiles: true, SourcePath: "/movies/Example", Library: metadata.LibraryMovies, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "42"}}}}
	must(t, Plan(Source{App: "radarr", Library: metadata.LibraryMovies, IncludeWanted: true, Roots: map[string]string{"/movies": root}}, rows))
	if out := Apply(ctx, lib, catalog, rows[0]); !out.Added || out.Problem != "" {
		t.Fatal(out)
	}
	title, err := lib.Store().TitleByPath(ctx, rows[0].Folder)
	must(t, err)
	if title.Staged {
		t.Fatal("staged in a live root folder")
	}
}

func TestDiscoverRoots(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/base/api/v3/rootfolder" || r.Header.Get("X-Api-Key") != "token" {
			t.Error("unexpected source request")
		}
		fmt.Fprint(w, `[{"path":"/tv/"},{"path":"Z:\\Anime\\"},{"path":"/tv"},{"path":"/"},{"path":"z:/ANIME"},{"path":"D:/"}]`)
	}))
	defer srv.Close()
	for _, app := range []string{"sonarr", "radarr"} {
		roots, err := (Source{App: app, URL: srv.URL + "/base"}).DiscoverRoots(t.Context(), "token")
		must(t, err)
		if strings.Join(roots, ",") != "/tv,D:/,Z:/Anime" {
			t.Fatal(roots)
		}
	}
}

func TestRootLibraries(t *testing.T) {
	root := t.TempDir()
	must(t, os.Mkdir(filepath.Join(root, "First"), 0755))
	must(t, os.Mkdir(filepath.Join(root, "Second"), 0755))
	source := Source{Roots: map[string]string{"/films": root, "/films/animation": root}, RootLibraries: map[string]metadata.Library{"/films": SourceLibrary, "/films/animation/": metadata.LibraryAnimeMovies}}
	entries := []Entry{
		{Name: "First", SourcePath: "/films/First", Library: metadata.LibraryMovies, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "1"}}},
		{Name: "Second", SourcePath: "/films/animation/Second", Library: metadata.LibraryMovies, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "2"}}},
	}
	must(t, Plan(source, entries))
	if entries[0].Library != metadata.LibraryMovies || entries[1].Library != metadata.LibraryAnimeMovies || entries[0].Problem != "" || entries[1].Problem != "" {
		t.Fatalf("%+v", entries)
	}
	source.RootLibraries["/films"] = metadata.LibraryTV
	must(t, Plan(source, entries))
	if entries[0].Problem != "library kind does not match" {
		t.Fatal(entries[0])
	}
}

func TestCatalogueIntegrity(t *testing.T) {
	for _, data := range []string{"null", "{}", "[null]", "[{\"id\":1}", "[{\"id\":1}]{}", "[{\"id\":1},{\"id\":1}]", "[{\"id\":1},]"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, data) }))
		rows, err := Inventory(t.Context(), Source{App: "radarr", URL: srv.URL}, "secret")
		srv.Close()
		if err == nil || rows != nil {
			t.Fatalf("accepted %s: %v", data, rows)
		}
	}
}

func TestLargeCatalogue(t *testing.T) {
	if testing.Short() {
		t.Skip("streams over 128 MiB")
	}
	padding := strings.Repeat("a", 128<<10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "[")
		for i := 1; i <= 1025; i++ {
			if i > 1 {
				io.WriteString(w, ",")
			}
			fmt.Fprintf(w, `{"id":%d,"overview":"%s","title":"Film %d","hasFile":true}`, i, padding, i)
		}
		io.WriteString(w, "]")
	}))
	defer srv.Close()
	rows, err := Inventory(t.Context(), Source{App: "radarr", URL: srv.URL}, "secret")
	must(t, err)
	if len(rows) != 1025 || rows[1024].Name != "Film 1025" || rows[0].ExpectedFiles != 1 {
		t.Fatal("lost catalogue data")
	}
}

func TestSingleTitlePreview(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"One", "Two"} {
		must(t, os.Mkdir(filepath.Join(root, name), 0755))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"id":1,"title":"One","tmdbId":10,"path":"/old/One"},{"id":2,"title":"Two","tmdbId":20,"path":"/old/Two"}]`)
	}))
	defer srv.Close()
	s := Source{App: "radarr", URL: srv.URL, Library: SourceLibrary, Roots: map[string]string{"/old": root}}
	all, err := Prepare(t.Context(), s, "key")
	must(t, err)
	s.OnlyPath = "/old/Two"
	one, err := Prepare(t.Context(), s, "key")
	must(t, err)
	if len(all.Entries) != 2 || len(one.Entries) != 1 || one.Entries[0].SourceID != 2 || one.Entries[0].Problem != "" {
		t.Fatal(one.Entries)
	}
	a, err := all.Revision()
	must(t, err)
	b, err := one.Revision()
	must(t, err)
	if a == b {
		t.Fatal("selection must require a new preview")
	}
	s.OnlyPath = "/old/Missing"
	if _, err = Prepare(t.Context(), s, "key"); err == nil {
		t.Fatal("lost selection expanded to full library")
	}
}

func TestSourceEpisodeIdentities(t *testing.T) {
	for _, body := range []string{"null", "[]", `[{"seriesId":1,"episodeNumber":1,"tvdbId":4,"monitored":true},{"seriesId":1,"episodeNumber":2,"tvdbId":4,"monitored":false}]`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		_, err := (Source{URL: server.URL, App: "sonarr"}).Episodes(t.Context(), "key", 1)
		server.Close()
		if (err == nil) != (body == "[]") {
			t.Errorf("body %s, error %v", body, err)
		}
	}
}

// The report names the root folders that wait to be applied.
func TestReportNamesStagedRoots(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	catalog := movieCatalog{store: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: catalog, Items: catalog.store})
	must(t, err)
	rows := []Entry{{Name: "Example", Monitored: true, NoFiles: true, SourcePath: "/movies/Example", Library: metadata.LibraryMovies, IDs: []metadata.ID{{Provider: metadata.TMDB, Value: "42"}}}}
	must(t, Plan(Source{App: "radarr", Library: metadata.LibraryMovies, IncludeWanted: true, Roots: map[string]string{"/movies": t.TempDir()}}, rows))
	out := Apply(ctx, lib, catalog, rows[0])
	if !out.Added {
		t.Fatal(out)
	}
	raw, err := json.Marshal(out)
	must(t, err)
	run := uuid.New()
	_, err = d.Bun.ExecContext(ctx, "INSERT INTO library_imports (id, source, revision, total) VALUES (?, '{}', 'r', 1)", run)
	must(t, err)
	_, err = d.Bun.ExecContext(ctx, "INSERT INTO library_import_rows (run_id, position, outcome) VALUES (?, 0, ?::jsonb)", run, string(raw))
	must(t, err)
	roots, err := lib.Store().RootFolders(ctx)
	must(t, err)
	q := Queue{DB: d}
	p, err := q.Progress(ctx, run, 0)
	if err != nil || len(p.StagedRoots) != 1 || p.StagedRoots[0] != roots[0].ID {
		t.Fatal(p.StagedRoots, err)
	}
	_, err = d.Bun.ExecContext(ctx, "UPDATE titles SET staged = false")
	must(t, err)
	if p, err = q.Progress(ctx, run, 0); err != nil || p.StagedRoots == nil || len(p.StagedRoots) != 0 {
		t.Fatal(p.StagedRoots, err)
	}
}
