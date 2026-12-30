package library

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

func (f *fixture) stage(t *testing.T, on bool) {
	t.Helper()
	for _, q := range []string{"UPDATE root_folders SET staged = ?", "UPDATE titles SET staged = ?"} {
		if _, err := f.db.Bun.ExecContext(f.ctx, q, on); err != nil {
			t.Fatal(err)
		}
	}
}

func wantStaged(t *testing.T, what string, err error) {
	t.Helper()
	if !IsStaged(err) {
		t.Errorf("%s: %v; want it refused as staged", what, err)
	}
	if _, ok := IsRefused(err); !ok {
		t.Errorf("%s: %v isn't a refusal", what, err)
	}
}

// A folder that is there joins a staged root folder and is staged itself. A
// title that would get a new folder has to wait.
func TestAddToStagedRoot(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	f.stage(t, true)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil || len(roots) != 1 || !roots[0].Staged {
		t.Fatal(roots, err)
	}
	_, err = svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("73244"), RootFolder: roots[0].ID})
	wantStaged(t, "add", err)
	_, err = svc.AddRequested(f.ctx, roots[0], tvdb("73244"), true, nil, nil)
	wantStaged(t, "request", err)
	if n, err := f.db.Bun.NewSelect().Table("titles").Count(f.ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}

	dir := filepath.Join(f.tv, "The Office (US) (2005) {tvdb-73244}")
	touch(t, dir, "Season 01/The Office (US) - S01E01.mkv")
	r, err := svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil || !r.Title.Staged {
		t.Fatalf("%+v %v", r, err)
	}
	wantStaged(t, "Live", Live(f.ctx, f.db.Bun, r.Title.ID))
	f.stage(t, false)
	if err := Live(f.ctx, f.db.Bun, r.Title.ID); err != nil {
		t.Error(err)
	}
	if err := Live(f.ctx, f.db.Bun, uuid.New()); err != ErrNoTitle {
		t.Error(err)
	}
}

// Without its last staged title, there is nothing left to apply.
func TestDeletingTheLastStagedTitle(t *testing.T) {
	f := newFixture(t)
	a, b := f.series(t, "One", tvdb("1"), TrackAll), f.series(t, "Two", tvdb("2"), TrackAll)
	f.stage(t, true)
	staged := func() bool {
		roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
		if err != nil {
			t.Fatal(err)
		}
		return roots[0].Staged
	}
	if err := f.lib.DeleteTitle(f.ctx, a.ID); err != nil || !staged() {
		t.Fatal(err, "live too early")
	}
	if err := f.lib.DeleteTitle(f.ctx, b.ID); err != nil || staged() {
		t.Fatal(err, "still staged")
	}
}

func TestStagedWritesNoNFO(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	dir := filepath.Join(f.tv, "The Office (US) (2005) {tvdb-73244}")
	touch(t, dir, "Season 01/The Office (US) - S01E01.mkv")
	r, err := svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil {
		t.Fatal(r, err)
	}
	f.stage(t, true)
	cfg, err := f.lib.NFOSettings(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AutoWrite = true
	if err := f.lib.SetNFOSettings(f.ctx, metadata.LibraryTV, cfg); err != nil {
		t.Fatal(err)
	}
	_, err = svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID, Regenerate: true})
	wantStaged(t, "export", err)
	_, err = svc.QueueNFOExport(f.ctx, NFOExportRequest{Title: r.Title.ID})
	wantStaged(t, "queue", err)
	svc.FilesImported(f.ctx, r.Title.ID)
	// That isn't worth a note either.
	var notes []string
	title := *r.Title
	title.Staged = true
	if svc.queueAutomaticNFO(f.ctx, title, &notes); len(notes) != 0 {
		t.Error(notes)
	}
	if ids, err := svc.QueueNFOExportLibrary(f.ctx, metadata.LibraryTV, true); err != nil || len(ids) != 0 {
		t.Errorf("the library's export queued %v, %v", ids, err)
	}
	if n, err := f.db.Bun.NewSelect().Table("jobs").Where("kind = ?", JobNFOExport).Count(f.ctx); err != nil || n != 0 {
		t.Errorf("%d queued, %v", n, err)
	}
	if got, _ := filepath.Glob(filepath.Join(dir, "*.nfo")); len(got) != 0 {
		t.Errorf("wrote %v", got)
	}
}

// The source can be corrected as long as the folder keeps its name.
func TestStagedSourceChange(t *testing.T) {
	f := newEvidenceFixture(t)
	dir := filepath.Join(f.anime, "Split Show [tvdbid-6000]")
	ti := f.mustAdopt(t, f.anime, "Split Show [tvdbid-6000]", tvdb("6000"), "Split Show - S01E01.mkv").Title
	p := f.plan(t, *ti, tmdb("6600"))
	if p.NewFolder == p.Folder {
		t.Fatal("the folder keeps its name")
	}
	f.stage(t, true)
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tmdb("6600"), "")
	wantStaged(t, "preview", err)
	wantStaged(t, "change", f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}))
	if _, err := os.Stat(dir); err != nil {
		t.Error(err)
	}
	plain := f.mustAdopt(t, f.anime, "Lost Anime", tvdb("7900"), "Lost Anime - S01E01.mkv").Title
	if !plain.Staged {
		t.Fatal("not staged")
	}
	if _, err := f.svc.PreviewSource(f.ctx, plain.ID, anilist("1900"), ""); IsStaged(err) {
		t.Error("nothing would be renamed, but:", err)
	}
}
