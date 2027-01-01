package rename

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

// staged is a house whose TV library was just imported: the show needs new
// names, "Plain" has the right ones.
func stagedHouse(t *testing.T) (*house, library.Title) {
	h := newHouse(t)
	h.have(h.show, "a.mkv", "webdl-1080p", "S01E01")
	plain := h.title(metadata.LibraryTV, "Plain", "5", "Plain (2015) [tvdbid-5]")
	h.exec("UPDATE titles SET staged = true WHERE library = 'tv'")
	h.exec("UPDATE root_folders SET staged = true WHERE library = 'tv'")
	return h, plain
}

func (h *house) work(id uuid.UUID, err error) uuid.UUID {
	h.Helper()
	h.must(err)
	h.must(h.run(h.ctx, id))
	return id
}

func (h *house) staging(show string) Staging {
	h.Helper()
	s, err := h.Staging(h.ctx, h.show.RootFolderID, show, 0)
	h.must(err)
	return s
}

// open looks at the staged library anew.
func (h *house) open() Staging {
	h.Helper()
	h.work(h.PreviewStaged(h.ctx, h.show.RootFolderID))
	return h.staging("all")
}

// next runs whatever Curator queued by itself.
func (h *house) next() {
	h.Helper()
	var ids []uuid.UUID
	h.must(h.db.Bun.NewRaw("SELECT id FROM renames WHERE state = 'queued'").Scan(h.ctx, &ids))
	for _, id := range ids {
		h.must(h.run(h.ctx, id))
	}
}

// undoLast undoes the group that the page offers.
func (h *house) undoLast() (uuid.UUID, error) {
	h.Helper()
	id := uuid.New()
	if u := h.staging("all").Undo; u != nil {
		id = u.ID
	}
	return h.UndoStaged(h.ctx, h.show.RootFolderID, id)
}

func (h *house) live(want ...string) {
	h.Helper()
	var got []string
	h.must(h.db.Bun.NewRaw("SELECT name FROM titles WHERE library = 'tv' AND NOT staged ORDER BY name").Scan(h.ctx, &got))
	if strings.Join(got, ",") != strings.Join(want, ",") {
		h.Errorf("live %q, want %q", got, want)
	}
}

func (h *house) refused(err error, says string) {
	h.Helper()
	var r *decision.Refused
	if !errors.As(err, &r) || !strings.Contains(r.Reason, says) {
		h.Errorf("%v; want it refused with %q", err, says)
	}
}

func rowOf(t *testing.T, s Staging, name string) StagedRow {
	t.Helper()
	for _, r := range s.Rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no row for %s in %+v", name, s.Rows)
	return StagedRow{}
}

func TestStagingRenames(t *testing.T) {
	h, _ := stagedHouse(t)
	was := tree(t, h.tv)
	if s := h.staging("all"); s.State != "staged" || s.Revision != "" || s.Counts.Titles != 2 {
		t.Errorf("before a preview %+v", s)
	}
	s := h.open()
	if s.State != "staged" || s.Revision == "" || s.Counts != (StagingCounts{Titles: 2, Ready: 2, Renames: 1, Unread: 1}) || s.Library != metadata.LibraryTV || s.Path != h.tv {
		t.Fatalf("%+v", s)
	}
	r := rowOf(t, s, "Dark Matter")
	if r.State != "ready" || r.ID.Value != "292174" || r.Folder != "Dark Matter" || r.NewFolder != "Dark Matter (2015) [tvdbid-292174]" ||
		len(r.Files) != 1 || r.Files[0].Path != "a.mkv" || r.Files[0].NewPath != "Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p].mkv" {
		t.Errorf("%+v", r)
	}
	if got := h.staging("changes"); len(got.Rows) != 1 || got.Rows[0].Name != "Dark Matter" {
		t.Errorf("changes %+v", got.Rows)
	}
	if got := h.staging("needs"); len(got.Rows) != 0 {
		t.Errorf("needs %+v", got.Rows)
	}
	if tree(t, h.tv) != was || h.told() != "" {
		t.Error("the preview changed something")
	}
	id := h.work(h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "rename", All: true}))
	h.live("Dark Matter", "Plain")
	if got := tree(t, h.tv); !strings.HasPrefix(got, "Dark Matter (2015) [tvdbid-292174]/Season 01/Dark Matter - S01E01") {
		t.Errorf("files:\n%s", got)
	}
	if got := h.told(); got != "Dark Matter > Dark Matter (2015) [tvdbid-292174]" {
		t.Errorf("told %q", got)
	}
	s = h.staging("all")
	if s.State != "live" || s.Counts.Live != 2 || s.Counts.Ready != 0 || rowOf(t, s, "Dark Matter").State != "live" || s.Undo == nil || s.Undo.ID != id || s.Undo.Titles != 2 || s.Undo.Problem != "" {
		t.Errorf("%+v %+v", s, s.Undo)
	}

	// The ordinary renames don't know of it.
	if _, err := h.Report(h.ctx, metadata.LibraryTV, id, 0); !errors.Is(err, ErrNotFound) {
		t.Error("report", err)
	}
	if err := h.Undo(h.ctx, metadata.LibraryTV, id); !errors.Is(err, ErrNotFound) {
		t.Error("undo", err)
	}

	h.work(h.undoLast())
	h.live()
	if got := tree(t, h.tv); got != was {
		t.Errorf("undone:\n%s", got)
	}
	if got := h.told(); got != "Dark Matter (2015) [tvdbid-292174] > Dark Matter" {
		t.Errorf("told %q", got)
	}
	h.next()
	if s = h.staging("all"); s.State != "staged" || s.Counts.Ready != 2 || s.Undo != nil {
		t.Errorf("%+v", s)
	}
}

func TestStagingKeepsNames(t *testing.T) {
	h, _ := stagedHouse(t)
	was := tree(t, h.tv)
	s := h.open()
	// The formats don't matter for that.
	set := plainNames
	set.Folder = "{Series Title}"
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, set))
	_, err := h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "rename", All: true})
	h.refused(err, "no longer up to date")
	h.work(h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "keep", All: true}))
	h.live("Dark Matter", "Plain")
	if tree(t, h.tv) != was || h.told() != "" {
		t.Error("something was renamed, or told")
	}
}

// Titles that need the user stay behind, unless they are chosen by name. What
// is left can still be applied without a new preview.
func TestStagingInParts(t *testing.T) {
	h, plain := stagedHouse(t)
	h.put(h.show, "what.mkv")
	h.exec("INSERT INTO unmatched (id, path, kind, library, root_folder_id, title_id, reason) VALUES (gen_random_uuid(), ?, 'file', 'tv', ?, ?, 'No episode')",
		filepath.Join(h.show.Path, "what.mkv"), h.show.RootFolderID, h.show.ID)
	s := h.open()
	if s.Counts.Needs != 1 || s.Counts.Ready != 1 || s.Rows[0].Name != "Dark Matter" || s.Rows[0].State != "needs" || !strings.Contains(s.Rows[0].Problem, "1 file") {
		t.Fatalf("%+v", s)
	}
	root := h.show.RootFolderID
	h.work(h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "rename", All: true}))
	h.live("Plain")
	left := h.staging("all")
	if left.State != "staged" || left.Revision == "" || left.Revision == s.Revision || left.Counts.Needs != 1 || left.Counts.Live != 1 || len(left.Rows) != 2 {
		t.Fatalf("%+v", left)
	}
	if _, err := h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "rename", Titles: []uuid.UUID{h.show.ID}}); err == nil {
		t.Error("the old revision was accepted")
	}
	_, err := h.ApplyStaged(h.ctx, Choice{Root: root, Revision: left.Revision, Names: "rename", Titles: []uuid.UUID{plain.ID}})
	h.refused(err, "no longer up to date")
	_, err = h.ApplyStaged(h.ctx, Choice{Root: root, Revision: left.Revision, Names: "rename", All: true})
	h.refused(err, "needs you")
	h.work(h.ApplyStaged(h.ctx, Choice{Root: root, Revision: left.Revision, Names: "rename", Titles: []uuid.UUID{h.show.ID}}))
	h.live("Dark Matter", "Plain")
	// Undoing goes one group at a time, the last one first.
	h.work(h.undoLast())
	h.live("Plain")
	h.next()
	h.work(h.undoLast())
	h.live()
}

func TestStagingChangedSince(t *testing.T) {
	h, _ := stagedHouse(t)
	s := h.open()
	h.exec("UPDATE episodes SET name = 'Corrected' WHERE title_id = ?", h.show.ID)
	was := tree(t, h.tv)
	h.work(h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "keep", All: true}))
	h.live("Plain")
	if tree(t, h.tv) != was {
		t.Error("renamed")
	}
	h.next()
	s = h.staging("all")
	r := rowOf(t, s, "Dark Matter")
	if s.Counts.Skipped != 1 || s.Counts.Ready != 0 || r.State != "skipped" || !strings.Contains(r.Problem, "changed since the preview") {
		t.Fatalf("%+v", s)
	}
	// Looking again settles it.
	if s = h.open(); rowOf(t, s, "Dark Matter").State != "ready" {
		t.Fatalf("%+v", s)
	}
}

func TestStagingNotWritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	h, _ := stagedHouse(t)
	s := h.open()
	for _, dir := range []string{h.tv, h.show.Path} {
		h.must(os.Chmod(dir, 0o555))
		if dir == h.tv && Writable(dir) == "" {
			t.Error("the root folder seems writable")
		}
		_, err := h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "rename", All: true})
		var no *NotWritable
		if !errors.As(err, &no) || !strings.Contains(no.Problem, dir) {
			t.Errorf("%s: %v", dir, err)
		}
		h.must(os.Chmod(dir, 0o755))
	}
	h.live()
	if now := h.staging("all"); now.Revision != s.Revision || now.State != "staged" {
		t.Errorf("something began: %+v", now)
	}
	if !strings.Contains(readOnly("/tv"), ":ro") || !strings.Contains(readOnly("/tv"), "read_only: true") {
		t.Error(readOnly("/tv"))
	}
}

// A season folder that can't be written to is found before anything begins,
// whether files leave it or go into it. Keeping the names needs no writing there.
func TestStagingSeasonNotWritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	for _, c := range []struct{ name, file, dir string }{
		{"files leave it", "Staffel 1/a.mkv", "Staffel 1"},
		{"files go into it", "b.mkv", "Season 01"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _ := stagedHouse(t)
			h.have(h.show, c.file, "webdl-1080p", "S01E02")
			dir := filepath.Join(h.show.Path, c.dir)
			h.must(os.MkdirAll(dir, 0o755))
			s := h.open()
			was := tree(t, h.tv)
			h.must(os.Chmod(dir, 0o555))
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
			_, err := h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "rename", All: true})
			var no *NotWritable
			if !errors.As(err, &no) || !strings.Contains(no.Problem, dir) {
				t.Errorf("%v", err)
			}
			h.live()
			if now := h.staging("all"); now.Revision != s.Revision || now.State != "staged" || tree(t, h.tv) != was {
				t.Errorf("something began: %+v", now)
			}
			h.work(h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "keep", All: true}))
			h.live("Dark Matter", "Plain")
		})
	}
}

func TestStagingStop(t *testing.T) {
	h, _ := stagedHouse(t)
	s := h.open()
	root := h.show.RootFolderID
	if err := h.StopStaged(h.ctx, root, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	id, err := h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "rename", All: true})
	h.must(err)
	if now := h.staging("all"); now.State != "applying" || now.Job == nil || now.Job.ID != id || now.Job.Total != 2 || rowOf(t, now, "Plain").State != "applying" {
		t.Errorf("%+v", now)
	}
	h.refused(func() error { _, err := h.PreviewStaged(h.ctx, root); return err }(), "still busy")
	h.refused(h.StopStaged(h.ctx, root, uuid.New()), "no longer")
	h.must(h.StopStaged(h.ctx, root, id))
	h.must(h.run(h.ctx, id))
	h.live()
	h.next()
	if s = h.staging("all"); s.State != "stopped" || s.Counts.Skipped != 2 || !strings.Contains(s.Rows[0].Problem, "You stopped") {
		t.Errorf("%+v", s)
	}
}

// Without the notice, the title isn't live; the next try finishes it.
func TestStagingInterrupted(t *testing.T) {
	h, _ := stagedHouse(t)
	s := h.open()
	id, err := h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "rename", All: true})
	h.must(err)
	h.deaf = errors.New("broken off")
	h.must(h.run(h.ctx, id))
	h.live("Plain")
	h.deaf = nil
	h.must(h.run(h.ctx, id))
	h.live("Dark Matter", "Plain")
}

func TestUndoStagedAfterChanges(t *testing.T) {
	h, _ := stagedHouse(t)
	root := h.show.RootFolderID
	if _, err := h.undoLast(); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	s := h.open()
	h.work(h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "keep", All: true}))
	h.have(h.show, "b.mkv", "webdl-1080p", "S01E02")
	if s = h.staging("all"); s.Undo == nil || !strings.Contains(s.Undo.Problem, "Dark Matter") {
		t.Errorf("%+v", s.Undo)
	}
	_, err := h.undoLast()
	h.refused(err, "Dark Matter")
	h.live("Dark Matter", "Plain")
}

func TestStagingWaitsForTheImport(t *testing.T) {
	h, _ := stagedHouse(t)
	s := h.open()
	h.exec("INSERT INTO library_imports (id, source, revision, total) VALUES (gen_random_uuid(), '{}', 'r', 1)")
	_, err := h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "keep", All: true})
	h.refused(err, "import")
}

// An import that brought nothing doesn't leave the folder staged for ever.
func TestStagingNothing(t *testing.T) {
	h, _ := stagedHouse(t)
	h.exec("DELETE FROM media_files")
	h.exec("DELETE FROM titles WHERE library = 'tv'")
	s := h.open()
	h.work(h.ApplyStaged(h.ctx, Choice{Root: h.show.RootFolderID, Revision: s.Revision, Names: "keep", All: true}))
	if s = h.staging("all"); s.State != "live" {
		t.Errorf("%+v", s)
	}
	if _, err := h.PreviewStaged(h.ctx, h.show.RootFolderID); err == nil {
		t.Error("a live library was previewed")
	}
	if _, err := h.PreviewStaged(h.ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestStagingPages(t *testing.T) {
	h, _ := stagedHouse(t)
	for i := range 25 {
		h.put(h.show, "extra "+string(rune('a'+i))+".txt")
	}
	for i := range 3 {
		h.have(h.show, "x"+string(rune('0'+i))+".mkv", "webdl-1080p", "S01E01")
	}
	s := h.open()
	r := rowOf(t, s, "Dark Matter")
	all, more, err := h.StagedFiles(h.ctx, h.show.RootFolderID, h.show.ID, 0)
	h.must(err)
	if more || len(all) < len(r.Files) || len(all) == 0 {
		t.Fatalf("%d of %d, %v", len(r.Files), len(all), more)
	}
	rest, _, err := h.StagedFiles(h.ctx, h.show.RootFolderID, h.show.ID, 1)
	h.must(err)
	if len(rest) != len(all)-1 || rest[0] != all[1] {
		t.Errorf("%v\n%v", all, rest)
	}
	if got, err := h.Staging(h.ctx, h.show.RootFolderID, "all", 1); err != nil || len(got.Rows) != 1 || got.Rows[0].Title != s.Rows[1].Title {
		t.Errorf("%+v %v", got, err)
	}
	if _, _, err := h.StagedFiles(h.ctx, uuid.New(), h.show.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

// "All" never takes what the last apply had to leave, nor names that can't be
// given; the user can still pick those.
func TestStagingAllLeavesSkipped(t *testing.T) {
	h, plain := stagedHouse(t)
	root := h.show.RootFolderID
	s := h.open()
	h.exec("UPDATE episodes SET name = 'Corrected' WHERE title_id = ?", h.show.ID)
	h.work(h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "keep", Titles: []uuid.UUID{h.show.ID}}))
	h.next()
	s = h.staging("all")
	if s.Counts.Skipped != 1 || s.Counts.Ready != 1 {
		t.Fatalf("%+v", s)
	}
	h.work(h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "keep", All: true}))
	h.live("Plain")
	h.next()
	s = h.staging("all")
	h.work(h.ApplyStaged(h.ctx, Choice{Root: root, Revision: s.Revision, Names: "keep", Titles: []uuid.UUID{h.show.ID}}))
	h.live("Dark Matter", plain.Name)
}

func TestStagingNamesThatCantBe(t *testing.T) {
	h, _ := stagedHouse(t)
	h.put(h.show, "Season 01/Dark Matter - S01E01 - Part A [WEBDL-1080p].mkv")
	s := h.open()
	r := rowOf(t, s, "Dark Matter")
	if r.State != "needs" || !strings.Contains(r.Problem, "1 file can't get the new name") || len(r.Files) != 1 || r.Files[0].Problem == "" || r.Files[0].NewPath != "a.mkv" {
		t.Fatalf("%+v", r)
	}
}

// Each root folder is applied on its own, and ordinary renames of the library
// neither see nor disturb a staged one.
func TestStagingApartFromTheRest(t *testing.T) {
	h, _ := stagedHouse(t)
	other, err := h.lib.AddStagedRootFolder(h.ctx, metadata.LibraryTV, t.TempDir())
	h.must(err)
	h.exec("UPDATE titles SET root_folder_id = ?, path = ? WHERE name = 'Plain'", other.ID, filepath.Join(other.Path, "Plain (2015) [tvdbid-5]"))
	s := h.open()
	if s.Counts.Titles != 1 || len(s.Rows) != 1 || s.Rows[0].Name != "Dark Matter" {
		t.Fatalf("%+v", s)
	}
	set, err := ReadSettings(h.ctx, h.db, metadata.LibraryTV)
	h.must(err)
	_, err = h.Apply(h.ctx, metadata.LibraryTV, set, s.Revision)
	h.refused(err, "")
	h.live()
	h.work(h.Preview(h.ctx, metadata.LibraryTV, set))
	if now := h.staging("all"); now.Revision != s.Revision {
		t.Errorf("an ordinary preview dropped it: %+v", now)
	}
	id := h.work(h.ApplyStaged(h.ctx, Choice{Root: s.Root, Revision: s.Revision, Names: "keep", All: true}))
	h.live("Dark Matter")

	// An ordinary rename since then has to be undone first.
	ordinary := h.work(h.Preview(h.ctx, metadata.LibraryTV, set))
	rep, err := h.Report(h.ctx, metadata.LibraryTV, ordinary, 0)
	h.must(err)
	h.work(h.Apply(h.ctx, metadata.LibraryTV, set, rep.Revision))
	_, err = h.undoLast()
	h.refused(err, "Dark Matter")
	h.must(h.Undo(h.ctx, metadata.LibraryTV, ordinary))
	h.must(h.run(h.ctx, ordinary))
	h.work(h.undoLast())
	h.live()
	if id == ordinary {
		t.Error("one rename for both")
	}
}

// Once a title of an ordinary rename was staged and applied again, that rename
// can't be undone beneath it.
func TestUndoBeneathStaging(t *testing.T) {
	h := newHouse(t)
	h.have(h.show, "a.mkv", "webdl-1080p", "S01E01")
	set, err := ReadSettings(h.ctx, h.db, metadata.LibraryTV)
	h.must(err)
	ordinary := h.work(h.Preview(h.ctx, metadata.LibraryTV, set))
	rep, err := h.Report(h.ctx, metadata.LibraryTV, ordinary, 0)
	h.must(err)
	h.work(h.Apply(h.ctx, metadata.LibraryTV, set, rep.Revision))
	h.exec("UPDATE titles SET staged = true WHERE id = ?", h.show.ID)
	h.exec("UPDATE root_folders SET staged = true WHERE id = ?", h.show.RootFolderID)
	s := h.open()
	h.work(h.ApplyStaged(h.ctx, Choice{Root: s.Root, Revision: s.Revision, Names: "keep", All: true}))
	h.refused(h.Undo(h.ctx, metadata.LibraryTV, ordinary), "later")
}

func TestStagingLiveAlready(t *testing.T) {
	h, _ := stagedHouse(t)
	s := h.open()
	id, err := h.ApplyStaged(h.ctx, Choice{Root: s.Root, Revision: s.Revision, Names: "rename", All: true})
	h.must(err)
	was := tree(t, h.tv)
	h.exec("UPDATE titles SET staged = false WHERE id = ?", h.show.ID)
	h.must(h.run(h.ctx, id))
	if tree(t, h.tv) != was || h.told() != "" {
		t.Error("a live title was renamed as a staged one")
	}
}

// Right after an import most files haven't been read. That takes Curator time,
// not the user, and the reason says so.
func TestStagingWhileFilesAreRead(t *testing.T) {
	h, _ := stagedHouse(t)
	set := plainNames
	set.File += " {MediaInfo VideoCodec}"
	h.must(SaveSettings(h.ctx, h.db, metadata.LibraryTV, set))
	r := rowOf(t, h.open(), "Dark Matter")
	if r.State != "needs" || r.Problem != "Curator is still reading 1 file; preview again when that's done" {
		t.Errorf("%+v", r)
	}
	h.exec("UPDATE media_files SET probe_needed = false")
	if r = rowOf(t, h.open(), "Dark Matter"); r.State != "needs" || !strings.Contains(r.Problem, "can't get the new name") {
		t.Errorf("a file that can't be read: %+v", r)
	}
}

// Another window may have applied a second group since. Undoing the first from
// here must touch neither.
func TestUndoStagedStale(t *testing.T) {
	h, plain := stagedHouse(t)
	s := h.open()
	apply := func(title uuid.UUID) uuid.UUID {
		t.Helper()
		s = h.staging("all")
		return h.work(h.ApplyStaged(h.ctx, Choice{Root: s.Root, Revision: s.Revision, Names: "rename", Titles: []uuid.UUID{title}}))
	}
	first := apply(plain.ID)
	if got := h.staging("all").Undo; got == nil || got.ID != first {
		t.Fatalf("offered %+v", got)
	}
	second := apply(h.show.ID)
	was := tree(t, h.tv)
	_, err := h.UndoStaged(h.ctx, s.Root, first)
	h.refused(err, "no longer the last")
	h.live("Dark Matter", "Plain")
	if tree(t, h.tv) != was {
		t.Error("files were moved")
	}
	h.work(h.UndoStaged(h.ctx, s.Root, second))
	h.live("Plain")
}
