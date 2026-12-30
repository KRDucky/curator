package migrate

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/secrets"
)

// sourceApp answers like a Sonarr, Radarr or Scryer whose replies a test can
// change between a preview and the import.
type sourceApp struct {
	*httptest.Server
	titles, formats, profiles string
}

func newSourceApp(t *testing.T, titles string) *sourceApp {
	t.Helper()
	a := &sourceApp{titles: titles, formats: "[]", profiles: "[]"}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/series", "/api/v3/movie", "/graphql":
			fmt.Fprint(w, a.titles)
		case "/api/v3/customformat":
			fmt.Fprint(w, a.formats)
		case "/api/v3/qualityprofile":
			fmt.Fprint(w, a.profiles)
		default:
			t.Errorf("unexpected request for %s", r.URL.Path)
		}
	}))
	t.Cleanup(a.Close)
	return a
}

func mediaRoot(t *testing.T, folders ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range folders {
		must(t, os.MkdirAll(filepath.Join(root, f), 0o755))
	}
	return root
}

func (a *sourceApp) source(app, root string) Source {
	lib := metadata.LibraryTV
	if app == "radarr" {
		lib = metadata.LibraryMovies
	}
	return Source{App: app, URL: a.URL, Roots: map[string]string{"/src": root}, RootLibraries: map[string]metadata.Library{"/src": lib}}
}

func prepared(t *testing.T, s Source) Batch {
	t.Helper()
	b, err := Prepare(t.Context(), s, "key")
	must(t, err)
	return b
}

func revisionOf(t *testing.T, s Source) string {
	t.Helper()
	rev, err := prepared(t, s).Revision()
	must(t, err)
	return rev
}

const (
	seriesA = `{"id":1,"title":"A","path":"/src/A","tvdbId":11,"tmdbId":111,"imdbId":"tt11","monitored":true,"monitorNewItems":"all","qualityProfileId":1,"statistics":{"episodeFileCount":3}}`
	seriesB = `{"id":2,"title":"B","path":"/src/B","tvdbId":12,"monitored":true,"qualityProfileId":1,"statistics":{"episodeFileCount":5}}`
	seriesC = `{"id":10,"title":"C","path":"/src/C","tvdbId":13,"monitored":false,"qualityProfileId":1,"statistics":{"episodeFileCount":0}}`
)

func list(items ...string) string { return "[" + strings.Join(items, ",") + "]" }

func TestIdenticalInventoryDifferentOrder(t *testing.T) {
	root := mediaRoot(t, "A", "B", "C")
	app := newSourceApp(t, list(seriesA, seriesB, seriesC))
	s := app.source("sonarr", root)
	first := revisionOf(t, s)
	app.titles = list(seriesC, seriesB, seriesA)
	if revisionOf(t, s) != first {
		t.Error("the same titles in another order changed the revision")
	}
}

func TestIdenticalScryerInventoryDifferentOrder(t *testing.T) {
	root := mediaRoot(t, "A", "B")
	title := func(id, name, ids, files string) string {
		return fmt.Sprintf(`{"id":%q,"name":%q,"facet":"tv","monitored":true,"rootFolderPath":"/src","externalIds":[%s],"mediaFiles":[%s]}`, id, name, ids, files)
	}
	page := func(items ...string) string {
		return `{"data":{"titles":{"hasMore":false,"items":` + list(items...) + `}}}`
	}
	const tvdb, tmdb, imdb = `{"source":"tvdb","value":"11"}`, `{"source":"tmdb","value":"22"}`, `{"source":"imdb","value":"tt33"}`
	const one, two, elsewhere = `{"filePath":"/src/A/1.mkv"}`, `{"filePath":"/src/A/2.mkv"}`, `{"filePath":"/src/Other/2.mkv"}`
	other := title("b", "B", `{"source":"tvdb","value":"12"}`, `{"filePath":"/src/B/1.mkv"}`)

	app := newSourceApp(t, page(title("a", "A", tvdb+","+tmdb+","+imdb, one+","+two), other))
	s := app.source("scryer", root)
	first := revisionOf(t, s)
	app.titles = page(other, title("a", "A", imdb+","+tmdb+","+tvdb, two+","+one))
	if revisionOf(t, s) != first {
		t.Error("the same titles, IDs and files in another order changed the revision")
	}

	app.titles = page(title("a", "A", tvdb, one+","+elsewhere), other)
	first = revisionOf(t, s)
	app.titles = page(title("a", "A", tvdb, elsewhere+","+one), other)
	if revisionOf(t, s) != first {
		t.Error("a title in two folders got another revision when its files were listed in another order")
	}
}

func TestIdenticalInventoryDifferentMapOrder(t *testing.T) {
	root, second := mediaRoot(t, "A"), mediaRoot(t, "B")
	app := newSourceApp(t, list(seriesA))
	app.formats = `[{"id":2,"name":"Two","trash":{"a":1,"b":2},"specifications":[{"name":"x","implementation":"ReleaseGroupSpecification","negate":false,"required":true,"fields":[{"name":"value","value":"^X$"}]},{"name":"y","implementation":"ReleaseGroupSpecification","negate":false,"required":true,"fields":[{"name":"value","value":"^Y$"}]}]},{"id":3,"name":"Three","specifications":[{"name":"z","implementation":"ReleaseGroupSpecification","fields":[{"name":"value","value":"^Z$"}]}]}]`
	profile := `[{"id":1,"name":"HD","upgradeAllowed":true,"minUpgradeFormatScore":1,"cutoff":3,"items":[{"quality":{"id":3},"allowed":true}],"formatItems":[%s]}]`
	app.profiles = fmt.Sprintf(profile, `{"format":2,"score":5},{"format":3,"score":7}`)
	s := app.source("sonarr", root)
	s.ImportProfiles = true
	s.Roots["/more"], s.RootLibraries["/more"] = second, metadata.LibraryAnime
	first := revisionOf(t, s)

	app.titles = `[{"statistics":{"episodeFileCount":3},"qualityProfileId":1,"monitorNewItems":"all","monitored":true,"imdbId":"tt11","tmdbId":111,"tvdbId":11,"path":"/src/A","title":"A","id":1}]`
	app.formats = `[{"specifications":[{"fields":[{"value":"^Z$","name":"value"}],"implementation":"ReleaseGroupSpecification","name":"z"}],"name":"Three","id":3},{"specifications":[{"fields":[{"value":"^Y$","name":"value"}],"required":true,"negate":false,"implementation":"ReleaseGroupSpecification","name":"y"},{"fields":[{"value":"^X$","name":"value"}],"required":true,"negate":false,"implementation":"ReleaseGroupSpecification","name":"x"}],"trash":{"b":2,"a":1},"name":"Two","id":2}]`
	app.profiles = fmt.Sprintf(profile, `{"score":7,"format":3},{"score":5,"format":2}`)
	reversed := map[string]string{"/more": second}
	maps.Copy(reversed, s.Roots)
	s.Roots = reversed
	if revisionOf(t, s) != first {
		t.Error("the same objects with their keys in another order changed the revision")
	}
}

// Sonarr counts another file each time it imports an episode. The import
// reads the count again, so the preview still holds.
func TestAnotherFileKeepsPreview(t *testing.T) {
	root := mediaRoot(t, "A", "B")
	app := newSourceApp(t, list(seriesA, seriesB))
	s := app.source("sonarr", root)
	first := revisionOf(t, s)
	app.titles = list(strings.Replace(seriesA, `"episodeFileCount":3`, `"episodeFileCount":4`, 1), seriesB)
	b := prepared(t, s)
	if b.Entries[0].ExpectedFiles != 4 {
		t.Error("the import must check against the current count, got", b.Entries[0].ExpectedFiles)
	}
	rev, err := b.Revision()
	must(t, err)
	if rev != first {
		t.Error("one more episode file changed the revision")
	}
}

func TestDuplicateIDsStayInReviewInAnyOrder(t *testing.T) {
	root := mediaRoot(t, "A", "B", "Copy")
	duplicate := `{"id":7,"title":"Copy","path":"/src/Copy","tvdbId":11,"monitored":true,"qualityProfileId":1}`
	app := newSourceApp(t, list(seriesA, seriesB, duplicate))
	s := app.source("sonarr", root)
	b := prepared(t, s)
	first, err := b.Revision()
	must(t, err)
	check := func(b Batch) {
		t.Helper()
		for _, e := range b.Entries {
			if (e.Problem != "") != (e.Name != "B") {
				t.Errorf("%s: %q", e.Name, e.Problem)
			}
		}
	}
	check(b)
	app.titles = list(duplicate, seriesB, seriesA)
	b = prepared(t, s)
	check(b)
	if rev, _ := b.Revision(); rev != first {
		t.Error("a duplicate ID in another order changed the revision")
	}
}

// The other claimant can't be imported, but it still makes the ID ambiguous.
func TestDuplicateIDOutsideMappedRootsNeedsReview(t *testing.T) {
	root := mediaRoot(t, "A")
	app := newSourceApp(t, list(seriesA, `{"id":7,"title":"Copy","path":"/unmapped/Copy","tvdbId":11}`))
	b := prepared(t, app.source("sonarr", root))
	if b.Entries[0].Name != "A" || b.Entries[0].Problem == "" {
		t.Errorf("a title whose ID another source title claims is ready: %+v", b.Entries[0])
	}
}

func testQueue(t *testing.T) Queue {
	t.Helper()
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	must(t, err)
	return Queue{DB: d, Keys: keys}
}

func TestUnchangedInventoryAllowsImport(t *testing.T) {
	q := testQueue(t)
	app := newSourceApp(t, list(seriesA, seriesB))
	s := app.source("sonarr", mediaRoot(t, "A", "B"))
	rev, err := q.SavePreview(t.Context(), prepared(t, s))
	must(t, err)
	app.titles = list(seriesB, seriesA)
	s.URL += "/"
	s.Roots = map[string]string{"/src/": s.Roots["/src"] + "/"}
	changed, err := q.Changed(t.Context(), rev, prepared(t, s))
	must(t, err)
	if changed != "" {
		t.Error(changed)
	}
}

func TestGenuineChangesInvalidatePreview(t *testing.T) {
	q := testQueue(t)
	root, other := mediaRoot(t, "A", "B", "C", "A2"), mediaRoot(t, "A", "B", "C")
	edit := func(old, new string) func(*sourceApp, *Source) {
		return func(a *sourceApp, _ *Source) {
			if !strings.Contains(a.titles, old) {
				t.Fatal("nothing to edit:", old)
			}
			a.titles = strings.Replace(a.titles, old, new, 1)
		}
	}
	for _, c := range []struct {
		name   string
		change func(*sourceApp, *Source)
		want   string
	}{
		{"GenuineTitleAdditionInvalidatesPreview", func(a *sourceApp, _ *Source) { a.titles = list(seriesC, seriesA, seriesB) }, "added: C."},
		{"GenuineTitleRemovalInvalidatesPreview", func(a *sourceApp, _ *Source) { a.titles = list(seriesA) }, "removed: B."},
		{"ChangedProviderIdentityInvalidatesPreview", edit(`"tvdbId":12`, `"tvdbId":99`), "provider IDs changed: B (tvdb:12 → tvdb:99)."},
		{"NewDuplicateIDInvalidatesPreview", edit(`"tvdbId":12`, `"tvdbId":11`), "the source also gives tvdb:11 to"},
		{"ChangedFolderMappingInvalidatesPreview", func(_ *sourceApp, s *Source) { s.Roots = map[string]string{"/src": other} }, "folder mapping changed."},
		{"ChangedDestinationLibraryInvalidatesPreview", func(_ *sourceApp, s *Source) {
			s.RootLibraries = map[string]metadata.Library{"/src": metadata.LibraryAnime}
		}, "destination library changed."},
		{"ChangedSourceFolderInvalidatesPreview", edit(`"/src/A"`, `"/src/A2"`), "source folder changed: A."},
		{"ChangedMonitoringInvalidatesPreview", edit(`"monitored":true`, `"monitored":false`), "monitoring changed: A."},
		{"ChangedNewEpisodeMonitoringInvalidatesPreview", edit(`"monitorNewItems":"all"`, `"monitorNewItems":"none"`), "monitoring changed: A."},
		{"AllFilesGoneInvalidatesPreview", edit(`"episodeFileCount":3`, `"episodeFileCount":0`), "files appeared or disappeared: A."},
		{"RenamedTitleInvalidatesPreview", edit(`"title":"A"`, `"title":"Another"`), "name or year changed: Another."},
		{"ChangedImportOptionsInvalidatePreview", func(_ *sourceApp, s *Source) { s.ImportHistory = true }, "the option to copy history changed."},
		{"MissingFolderInvalidatesPreview", func(_ *sourceApp, _ *Source) {
			must(t, os.Rename(filepath.Join(root, "B"), filepath.Join(root, "gone")))
			t.Cleanup(func() { must(t, os.Rename(filepath.Join(root, "gone"), filepath.Join(root, "B"))) })
		}, "review status changed: B (title folder is missing or not mounted)."},
	} {
		t.Run(c.name, func(t *testing.T) {
			app := newSourceApp(t, list(seriesA, seriesB))
			s := app.source("sonarr", root)
			rev, err := q.SavePreview(t.Context(), prepared(t, s))
			must(t, err)
			c.change(app, &s)
			got, err := q.Changed(t.Context(), rev, prepared(t, s))
			must(t, err)
			if !strings.Contains(got, c.want) || !strings.HasSuffix(got, "Preview again before importing.") {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestChangedProfilesAreNamed(t *testing.T) {
	q := testQueue(t)
	app := newSourceApp(t, list(seriesA))
	app.formats = `[{"id":2,"name":"Group","specifications":[{"name":"x","implementation":"ReleaseGroupSpecification","fields":[{"name":"value","value":"^X$"}]}]}]`
	app.profiles = `[{"id":1,"name":"HD","minUpgradeFormatScore":1,"cutoff":3,"items":[{"quality":{"id":3},"allowed":true}],"formatItems":[{"format":2,"score":5}]}]`
	s := app.source("sonarr", mediaRoot(t, "A"))
	s.ImportProfiles = true
	rev, err := q.SavePreview(t.Context(), prepared(t, s))
	must(t, err)
	app.formats = strings.Replace(app.formats, "^X$", "^Y$", 1)
	app.profiles = strings.Replace(app.profiles, `"score":5`, `"score":6`, 1)
	got, err := q.Changed(t.Context(), rev, prepared(t, s))
	must(t, err)
	if !strings.Contains(got, "custom formats changed: Group; quality profiles changed: HD.") {
		t.Error(got)
	}
}

// Every field that makes the revision must also be explained, or a refusal
// would have nothing to say.
func TestEveryRevisionFieldIsExplained(t *testing.T) {
	alter := func(t *testing.T, v reflect.Value) {
		t.Helper()
		switch p := v.Addr().Interface().(type) {
		case *string:
			*p += "x"
		case *metadata.Library:
			*p += "x"
		case *int:
			*p++
		case *bool:
			*p = !*p
		case **bool:
			*p = new(true)
		case *[]string:
			*p = append(*p, "x")
		case *map[string]string:
			*p = map[string]string{"x": "x"}
		case *map[string]metadata.Library:
			*p = map[string]metadata.Library{"x": "x"}
		default:
			t.Fatalf("no way to change a %s", v.Type())
		}
	}
	for i := range reflect.TypeFor[snapshotTitle]().NumField() {
		old, now := snapshotTitle{Key: "1"}, snapshotTitle{Key: "1"}
		alter(t, reflect.ValueOf(&now).Elem().Field(i))
		if len(changes(snapshot{Titles: []snapshotTitle{old}}, snapshot{Titles: []snapshotTitle{now}})) == 0 {
			t.Errorf("a changed title %s isn't explained", reflect.TypeFor[snapshotTitle]().Field(i).Name)
		}
	}
	for i := range reflect.TypeFor[Source]().NumField() {
		var now Source
		alter(t, reflect.ValueOf(&now).Elem().Field(i))
		if len(changes(snapshot{}, snapshot{Source: now})) == 0 {
			t.Errorf("a changed source %s isn't explained", reflect.TypeFor[Source]().Field(i).Name)
		}
	}
}

func TestLongListOfChangesIsCut(t *testing.T) {
	var now snapshot
	for i := range 500 {
		now.Titles = append(now.Titles, snapshotTitle{Key: fmt.Sprint(i), Name: strings.Repeat("n", 1000)})
	}
	if got := strings.Join(changes(snapshot{}, now), "; "); len(got) > 400 || !strings.HasSuffix(got, "and 497 more") {
		t.Error(len(got), got)
	}
}

func (q Queue) report(t *testing.T, id uuid.UUID) (p Progress, names []string) {
	t.Helper()
	p, err := q.Progress(t.Context(), id, 0)
	must(t, err)
	for _, raw := range p.Rows {
		var out struct{ Name string }
		must(t, json.Unmarshal(raw, &out))
		names = append(names, out.Name)
	}
	return p, names
}

// interrupted starts an import whose first title is recorded, as if Curator
// was restarted right after it.
func interrupted(t *testing.T, q Queue, b Batch) uuid.UUID {
	t.Helper()
	id, err := q.Start(t.Context(), b, "key")
	must(t, err)
	raw, err := json.Marshal(Outcome{Entry: b.Entries[0], Status: "review"})
	must(t, err)
	_, err = q.DB.Bun.ExecContext(t.Context(), "INSERT INTO library_import_rows VALUES (?,0,?::jsonb)", id, string(raw))
	must(t, err)
	return id
}

func TestResumedImportPreservesStableTitleOrder(t *testing.T) {
	q := testQueue(t)
	// Without their folders all titles need review, so nothing is looked up.
	app := newSourceApp(t, list(seriesC, seriesA, seriesB))
	s := app.source("sonarr", mediaRoot(t))
	id := interrupted(t, q, prepared(t, s))
	app.titles = list(seriesB, seriesC, seriesA)
	must(t, q.Handle(t.Context(), &jobs.Job{ID: id, Attempt: 2, MaxAttempts: 5}))
	p, names := q.report(t, id)
	if !p.Done || p.Problem != "" || strings.Join(names, " ") != "A B C" {
		t.Errorf("done %v, problem %q, titles %v", p.Done, p.Problem, names)
	}
}

func TestResumedImportRefusesChangedInventory(t *testing.T) {
	q := testQueue(t)
	app := newSourceApp(t, list(seriesA, seriesB))
	s := app.source("sonarr", mediaRoot(t))
	id := interrupted(t, q, prepared(t, s))
	app.titles = list(seriesA, seriesB, seriesC)
	must(t, q.Handle(t.Context(), &jobs.Job{ID: id, Attempt: 2, MaxAttempts: 5}))
	p, names := q.report(t, id)
	if !p.Done || !strings.Contains(p.Problem, "added: C.") || len(names) != 1 {
		t.Errorf("done %v, problem %q, titles %v", p.Done, p.Problem, names)
	}
}

// An import that an earlier Curator queued has its titles in another order.
func TestImportFromEarlierVersionIsRefused(t *testing.T) {
	q := testQueue(t)
	app := newSourceApp(t, list(seriesA))
	id, err := q.Start(t.Context(), prepared(t, app.source("sonarr", mediaRoot(t))), "key")
	must(t, err)
	_, err = q.DB.Bun.ExecContext(t.Context(), "UPDATE library_imports SET revision='abc' WHERE id=?", id)
	must(t, err)
	must(t, q.Handle(t.Context(), &jobs.Job{ID: id, Attempt: 2, MaxAttempts: 5}))
	if p, _ := q.report(t, id); !p.Done || !strings.Contains(p.Problem, "earlier version") {
		t.Error(p.Done, p.Problem)
	}
}

func TestOldPreviewsArePruned(t *testing.T) {
	q := testQueue(t)
	app := newSourceApp(t, list(seriesA))
	s := app.source("sonarr", mediaRoot(t, "A"))
	running := prepared(t, s)
	_, err := q.Start(t.Context(), running, "key")
	must(t, err)
	var first string
	for i := range keptPreviews + 2 {
		app.titles = list(strings.Replace(seriesA, `"title":"A"`, fmt.Sprintf(`"title":"A%d"`, i), 1))
		rev, err := q.SavePreview(t.Context(), prepared(t, s))
		must(t, err)
		if i == 0 {
			first = rev
		}
	}
	n, err := q.DB.Bun.NewSelect().TableExpr("library_previews").Count(t.Context())
	must(t, err)
	if n != keptPreviews+1 {
		t.Errorf("%d previews kept", n)
	}
	got, err := q.Changed(t.Context(), first, running)
	must(t, err)
	if !strings.Contains(got, "no longer has the earlier preview") {
		t.Error(got)
	}
	app.titles = list(strings.Replace(seriesA, `"monitored":true`, `"monitored":false`, 1))
	rev, err := running.Revision()
	must(t, err)
	if got, err = q.Changed(t.Context(), rev, prepared(t, s)); err != nil || !strings.Contains(got, "monitoring changed: A.") {
		t.Error("the preview of the running import is gone:", got, err)
	}
}

func TestRootWithoutLibraryChoiceNeedsReview(t *testing.T) {
	app := newSourceApp(t, list(strings.Replace(seriesA, `"title"`, `"seriesType":"anime","title"`, 1)))
	s := app.source("sonarr", mediaRoot(t, "A"))
	for lib, want := range map[metadata.Library]metadata.Library{"": "", SourceLibrary: metadata.LibraryAnime, metadata.LibraryTV: metadata.LibraryTV} {
		s.RootLibraries = map[string]metadata.Library{"/src": lib}
		if lib == "" {
			s.RootLibraries = nil
		}
		e := prepared(t, s).Entries[0]
		if want == "" {
			if !strings.Contains(e.Problem, "choose a destination library") {
				t.Errorf("no choice: %q", e.Problem)
			}
		} else if e.Problem != "" || e.Library != want {
			t.Errorf("%s: %s %q", lib, e.Library, e.Problem)
		}
	}
}

// A broken source can give thousands of titles the same ID. Naming a few of
// them must not cost work for every pair.
func TestManySharedIDsStayCheap(t *testing.T) {
	const n = 2000
	rows := make([]Entry, n)
	allocs := testing.AllocsPerRun(1, func() {
		for i := range rows {
			rows[i] = Entry{SourceID: i + 1, Name: fmt.Sprint("T", i+1), Library: metadata.LibraryTV, IDs: []metadata.ID{{Provider: metadata.TVDB, Value: "11"}}}
		}
		refuseSharedIDs(rows)
	})
	if allocs > 50*n {
		t.Errorf("%.0f allocations for %d titles", allocs, n)
	}
	for i, others := range map[int]string{0: `"T2", "T3", "T4"`, 2: `"T1", "T2", "T4"`, n - 1: `"T1", "T2", "T3"`} {
		if want := "the source also gives tvdb:11 to " + others + " and 1996 more,"; !strings.HasPrefix(rows[i].Problem, want) {
			t.Errorf("title %d: %q, want %q", i+1, rows[i].Problem, want)
		}
	}
}
