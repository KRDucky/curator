package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
)

func (f *fixture) looked(t *testing.T, svc *Service, root uuid.UUID) (FolderPage, map[string]FolderRow) {
	t.Helper()
	scan, err := svc.LookInFolder(f.ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.lookFolder(f.ctx, scan.ID); err != nil {
		t.Fatal(err)
	}
	return f.scanned(t, root)
}

func (f *fixture) scanned(t *testing.T, root uuid.UUID) (FolderPage, map[string]FolderRow) {
	t.Helper()
	page, err := f.lib.FolderScan(f.ctx, root, 0)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]FolderRow{}
	for _, r := range page.Rows {
		rows[filepath.Base(r.Path)] = r
	}
	return page, rows
}

func TestFolderImport(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	assigned := map[uuid.UUID]uuid.UUID{}
	svc.assign = func(_ context.Context, title, profile uuid.UUID) error {
		assigned[title] = profile
		return nil
	}
	office := "The Office (US) (2005) {tvdb-73244}"
	touch(t, f.tv,
		office+"/Season 01/The Office (US) - S01E01.mkv",
		office+"/Season 01/The Office (US) - S01E02.mkv",
		office+"/random video.mkv",
		"Breaking Bad (2008)/Season 1/Breaking.Bad.S01E01.mkv",
		"Doctor Who/Season 1/Doctor Who - S01E01.mkv",
		"Mystery Show/Mystery Show - S01E01.mkv",
		".hidden/x.mkv",
		"loose S01E01.mkv",
	)
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	root := rfs[0].ID
	if page, _ := f.scanned(t, root); page.Scan != nil {
		t.Fatalf("scan before the first look: %+v", page.Scan)
	}

	page, rows := f.looked(t, svc, root)
	if page.Scan.State != ScanReady || page.Scan.Total != 4 || page.Scan.Loose != 1 || page.Scan.Existing != 0 ||
		page.Counts[FolderFound] != 2 || page.Counts[FolderUnsure] != 2 || len(page.Rows) != 4 || page.More {
		t.Fatalf("look = %+v %+v", page.Scan, page.Counts)
	}
	if o := rows[office]; o.match() != tvdb("73244") || o.Name != "The Office (US)" || o.Year != 2005 || o.Files != 3 || o.MatchedBy != "tvdb-73244 tag" {
		t.Errorf("The Office = %+v", o)
	}
	if d := rows["Doctor Who"]; d.State != FolderUnsure || d.Provider != "" || len(d.Candidates) != 2 || !strings.Contains(d.Reason, "2 titles are named") {
		t.Errorf("Doctor Who = %+v", d)
	}
	// Looking adds nothing.
	if ts, _ := f.lib.Titles(f.ctx, metadata.LibraryTV); len(ts) != 0 {
		t.Fatalf("looking added %d titles", len(ts))
	}
	if n, _ := f.lib.UnmatchedCount(f.ctx); n != 0 {
		t.Fatalf("looking left %d unmatched entries", n)
	}

	profile := db.NewID()
	if _, err := f.db.Bun.ExecContext(f.ctx, `INSERT INTO quality_profiles (id, app, origin, name, settings, prefer) VALUES (?, 'sonarr', 'user', 'HD', '{}', 'trash')`, profile); err != nil {
		t.Fatal(err)
	}
	movies := db.NewID()
	if _, err := f.db.Bun.ExecContext(f.ctx, `INSERT INTO quality_profiles (id, app, origin, name, settings, prefer) VALUES (?, 'radarr', 'user', 'Films', '{}', 'trash')`, movies); err != nil {
		t.Fatal(err)
	}
	all := func(name string) FolderChoice { return FolderChoice{ID: rows[name].ID, Track: TrackAll} }
	for want, c := range map[string][]FolderChoice{
		"choose the folders":             nil,
		"isn't in this list":             {{ID: db.NewID(), Track: TrackAll}},
		"pick a title for Doctor Who":    {all("Doctor Who")},
		"choose what to track":           {{ID: rows[office].ID}},
		"choose a quality profile":       {{ID: rows[office].ID, Track: TrackAll, Profile: movies}},
		"pick a title from the search":   {{ID: rows[office].ID, Track: TrackAll, Match: metadata.ID{Provider: "nope", Value: "1"}}},
		"isn't in this list; refresh it": {all(office), all(office)},
	} {
		wantRefused(t, svc.ImportFolders(f.ctx, page.Scan.ID, c), want)
	}

	err := svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{
		{ID: rows[office].ID, Track: TrackFirstSeason, Profile: profile},
		{ID: rows["Breaking Bad (2008)"].ID, Track: TrackNone},
		{ID: rows["Mystery Show"].ID, Track: TrackAll, Match: tvdb("424536")},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantRefused(t, svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{all("Breaking Bad (2008)")}), "still busy")
	_, err = svc.LookInFolder(f.ctx, root)
	wantRefused(t, err, "still busy")
	if err := svc.importFolders(f.ctx, page.Scan.ID); err != nil {
		t.Fatal(err)
	}
	page, rows = f.scanned(t, root)
	if page.Scan.State != ScanReady || page.Counts[FolderImported] != 3 || page.Counts[FolderUnsure] != 1 {
		t.Fatalf("after import: %+v %+v %+v", page.Scan, page.Counts, page.Rows)
	}
	o := rows[office]
	if o.TitleID == uuid.Nil || !strings.Contains(o.Message, "1 file needs you") || assigned[o.TitleID] != profile || len(assigned) != 1 {
		t.Errorf("The Office after import = %+v, profiles %v", o, assigned)
	}
	if files, _ := f.lib.Files(f.ctx, o.TitleID); len(files) != 2 {
		t.Errorf("The Office has %d files; want 2", len(files))
	}
	if b, err := f.lib.Title(f.ctx, rows["Breaking Bad (2008)"].TitleID); err != nil || b.Tracked {
		t.Errorf("Breaking Bad = %+v %v; want it untracked", b, err)
	}
	if m := rows["Mystery Show"]; !m.Picked || m.Name != "Frieren: Beyond Journey's End" {
		t.Errorf("Mystery Show = %+v", m)
	}
	wantRefused(t, svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: o.ID, Track: TrackAll}}), "imported already")

	// Another look leaves out what is in the library, and ends the old list.
	old := page.Scan.ID
	page, rows = f.looked(t, svc, root)
	if page.Scan.Existing != 3 || page.Scan.Total != 1 || len(rows) != 1 {
		t.Errorf("second look = %+v", page.Scan)
	}
	wantRefused(t, svc.ImportFolders(f.ctx, old, []FolderChoice{{ID: o.ID, Track: TrackAll}}), "scanned again")
	if err := svc.lookFolder(f.ctx, old); err != nil {
		t.Errorf("job of a replaced scan: %v", err)
	}
}

// What the user saw is what's imported: a folder that matches another title
// by then, or can't be read, is refused with the reason, and the rest goes on.
func TestFolderImportChangedMeanwhile(t *testing.T) {
	f, svc, meta := adoptFixture(t)
	touch(t, f.tv, "Breaking Bad (2008)/Breaking Bad - S01E01.mkv", "Gone {tvdb-73244}/Gone - S01E01.mkv", "The Office (US) {tvdb-73244}/The Office (US) - S01E01.mkv")
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	page, _ := f.looked(t, svc, rfs[0].ID)
	var all []FolderChoice
	for _, r := range page.Rows {
		all = append(all, FolderChoice{ID: r.ID, Track: TrackAll})
	}
	if err := svc.ImportFolders(f.ctx, page.Scan.ID, all); err != nil {
		t.Fatal(err)
	}
	meta.search["Breaking Bad"] = []metadata.SearchResult{result(metadata.TVDB, "424536", "Breaking Bad", 2008, metadata.Series)}
	if err := os.RemoveAll(filepath.Join(f.tv, "Gone {tvdb-73244}")); err != nil {
		t.Fatal(err)
	}
	if err := svc.importFolders(f.ctx, page.Scan.ID); err != nil {
		t.Fatal(err)
	}
	_, rows := f.scanned(t, rfs[0].ID)
	if r := rows["Breaking Bad (2008)"]; r.State != FolderFailed || !strings.Contains(r.Message, "scan the folder again") {
		t.Errorf("changed match = %+v", r)
	}
	if r := rows["Gone {tvdb-73244}"]; r.State != FolderFailed || r.Message == "" {
		t.Errorf("removed folder = %+v", r)
	}
	if r := rows["The Office (US) {tvdb-73244}"]; r.State != FolderImported {
		t.Errorf("The Office = %+v", r)
	}
	if n, _ := f.lib.UnmatchedCount(f.ctx); n != 0 {
		t.Errorf("a failed import left %d unmatched entries", n)
	}
}

// stopBeforeFiles makes an import stop between adding a title and reading its
// files, until the returned func is called.
func (f *fixture) stopBeforeFiles(t *testing.T) func() {
	t.Helper()
	f.exec(t, "CREATE FUNCTION stop_files() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'stopped here'; END $$")
	f.exec(t, "CREATE TRIGGER stop_files BEFORE INSERT ON media_files FOR EACH ROW EXECUTE FUNCTION stop_files()")
	return func() { f.exec(t, "DROP TRIGGER stop_files ON media_files") }
}

func (f *fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.Bun.ExecContext(f.ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

// cutOff is a folder import with a quality profile that stopped after adding
// the title and before reading its files.
type cutOff struct {
	*fixture
	svc      *Service
	dir      string
	root     uuid.UUID
	scan     uuid.UUID
	profile  uuid.UUID
	choice   FolderChoice
	resume   func() // lets the next try read the files
	assigned map[uuid.UUID]uuid.UUID
}

func cutOffImport(t *testing.T) *cutOff {
	t.Helper()
	f, svc, _ := adoptFixture(t)
	c := &cutOff{fixture: f, svc: svc, dir: "The Office (US) {tvdb-73244}", profile: db.NewID(), assigned: map[uuid.UUID]uuid.UUID{}}
	svc.assign = func(_ context.Context, title, profile uuid.UUID) error {
		c.assigned[title] = profile
		return nil
	}
	touch(t, f.tv, c.dir+"/The Office (US) - S01E01.mkv")
	f.exec(t, "INSERT INTO quality_profiles (id, app, origin, name, settings, prefer) VALUES (?, 'sonarr', 'user', 'HD', '{}', 'trash')", c.profile)
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	c.root = rfs[0].ID
	page, rows := f.looked(t, svc, c.root)
	c.scan = page.Scan.ID
	c.choice = FolderChoice{ID: rows[c.dir].ID, Track: TrackNone, Profile: c.profile}
	if err := svc.ImportFolders(f.ctx, c.scan, []FolderChoice{c.choice}); err != nil {
		t.Fatal(err)
	}
	c.resume = f.stopBeforeFiles(t)
	if err := svc.importFolders(f.ctx, c.scan); err == nil {
		t.Fatal("the import didn't stop")
	}
	if ts, _ := f.lib.Titles(f.ctx, metadata.LibraryTV); len(ts) != 1 || len(c.assigned) != 0 {
		t.Fatalf("stopped with %d titles and profiles %v", len(ts), c.assigned)
	}
	return c
}

func (c *cutOff) giveUp(t *testing.T) {
	t.Helper()
	if err := c.svc.giveUpScan(c.ctx, c.scan, errors.New("database is gone")); err != nil {
		t.Fatal(err)
	}
}

func (c *cutOff) row(t *testing.T) FolderRow {
	t.Helper()
	_, rows := c.scanned(t, c.root)
	return rows[c.dir]
}

// finished imports the scan's chosen folder and wants its files read and its
// profile set.
func (c *cutOff) finished(t *testing.T) {
	t.Helper()
	if err := c.svc.importFolders(c.ctx, c.scan); err != nil {
		t.Fatal(err)
	}
	r := c.row(t)
	if files, _ := c.lib.Files(c.ctx, r.TitleID); r.State != FolderImported || r.Message != "" || len(files) != 1 {
		t.Errorf("finished = %+v with %d files", r, len(files))
	}
	if c.assigned[r.TitleID] != c.profile || len(c.assigned) != 1 {
		t.Errorf("profiles %v; want %s for %s", c.assigned, c.profile, r.TitleID)
	}
}

// A job that was stopped goes on where it was, also in the middle of a folder.
func TestFolderImportResumes(t *testing.T) {
	c := cutOffImport(t)
	c.resume()
	c.finished(t)

	f, svc := c.fixture, c.svc
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	page, _ := f.looked(t, svc, rfs[0].ID)
	// A job that fails for good says so, and doesn't leave the folder busy.
	if _, err := f.db.Bun.ExecContext(f.ctx, "UPDATE folder_scans SET state = 'importing'"); err != nil {
		t.Fatal(err)
	}
	if err := svc.giveUpScan(f.ctx, page.Scan.ID, errors.New("database is gone")); err != nil {
		t.Fatal(err)
	}
	if page, _ = f.scanned(t, rfs[0].ID); page.Scan.State != ScanFailed || !strings.Contains(page.Scan.Message, "several times") {
		t.Errorf("gave up = %+v", page.Scan)
	}
	if _, err := svc.LookInFolder(f.ctx, rfs[0].ID); err != nil {
		t.Errorf("look after a failure: %v", err)
	}
}

// A scan that waited for an import to be queued doesn't take its list away.
func TestLookWaitsForAQueuedImport(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	dir := "The Office (US) {tvdb-73244}"
	touch(t, f.tv, dir+"/The Office (US) - S01E01.mkv")
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	page, _ := f.looked(t, svc, rfs[0].ID)
	tx, err := f.db.Bun.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	// As ImportFolders does, held open until the new scan waits for it.
	if _, err := tx.ExecContext(f.ctx, "UPDATE folder_scans SET state = 'importing' WHERE id = ?", page.Scan.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.LookInFolder(f.ctx, rfs[0].ID)
		done <- err
	}()
	for waiting, tries := false, 0; !waiting; tries++ {
		if err := f.db.Bun.NewRaw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(f.ctx, &waiting); err != nil || tries > 500 {
			t.Fatalf("the scan never waited: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "still busy") {
		t.Errorf("look = %v; want a refusal", err)
	}
	if now, _ := f.scanned(t, rfs[0].ID); now.Scan == nil || now.Scan.ID != page.Scan.ID || len(now.Rows) != 1 {
		t.Errorf("the queued import's list is gone: %+v", now)
	}
}

// A quality profile deleted before the import runs isn't swapped for the
// default without a word.
func TestFolderImportProfileDeleted(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	svc.assign = func(_ context.Context, _, _ uuid.UUID) error { return errors.New("that profile no longer exists") }
	dir := "The Office (US) {tvdb-73244}"
	touch(t, f.tv, dir+"/The Office (US) - S01E01.mkv")
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	page, rows := f.looked(t, svc, rfs[0].ID)
	profile := db.NewID()
	if _, err := f.db.Bun.ExecContext(f.ctx, "INSERT INTO quality_profiles (id, app, origin, name, settings, prefer) VALUES (?, 'sonarr', 'user', 'Short-lived', '{}', 'trash')", profile); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: rows[dir].ID, Track: TrackAll, Profile: profile}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Bun.ExecContext(f.ctx, "DELETE FROM quality_profiles WHERE id = ?", profile); err != nil {
		t.Fatal(err)
	}
	if err := svc.importFolders(f.ctx, page.Scan.ID); err != nil {
		t.Fatal(err)
	}
	_, rows = f.scanned(t, rfs[0].ID)
	if r := rows[dir]; r.State != FolderImported || !strings.Contains(r.Message, "no longer exists") {
		t.Errorf("row = %+v", r)
	}
}

// A folder that became a title meanwhile stays as it is, and says whose it is.
func TestFolderImportAlreadyATitle(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	dir := "The Office (US) {tvdb-73244}"
	touch(t, f.tv, dir+"/The Office (US) - S01E01.mkv")
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	page, rows := f.looked(t, svc, rfs[0].ID)
	if _, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("81189"), Folder: rows[dir].Path}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: rows[dir].ID, Track: TrackAll}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.importFolders(f.ctx, page.Scan.ID); err != nil {
		t.Fatal(err)
	}
	_, rows = f.scanned(t, rfs[0].ID)
	if r := rows[dir]; !strings.Contains(r.Message, "Breaking Bad (2008)") || !strings.Contains(r.Message, "nothing was changed") {
		t.Errorf("message = %q", r.Message)
	}
}

// Importing a folder again after its import was given up on halfway reads the
// files that were left. It is the title that was added: another one is refused.
func TestFolderImportAgainAfterGivingUp(t *testing.T) {
	c := cutOffImport(t)
	c.giveUp(t)
	c.resume()
	before := c.row(t)
	other := c.choice
	other.Match, other.Profile = tvdb("81189"), uuid.Nil
	wantRefused(t, c.svc.ImportFolders(c.ctx, c.scan, []FolderChoice{other}), "added as The Office (US) (2005)")
	if r := c.row(t); r.State != FolderFailed || r.match() != before.match() || r.ProfileID != c.profile || len(c.assigned) != 0 {
		t.Errorf("after the refusal = %+v, profiles %v", r, c.assigned)
	}
	if err := c.svc.ImportFolders(c.ctx, c.scan, []FolderChoice{c.choice}); err != nil {
		t.Fatal(err)
	}
	c.finished(t)
}

// A new scan keeps a folder whose import stopped halfway, with what the user
// chose for it, though it is a title's folder by now.
func TestFolderImportScanAgainAfterGivingUp(t *testing.T) {
	c := cutOffImport(t)
	c.giveUp(t)
	c.resume()
	var row FolderRow
	for range 2 {
		page, rows := c.looked(t, c.svc, c.root)
		row = rows[c.dir]
		if page.Scan.Total != 1 || page.Scan.Existing != 0 || row.State != FolderFailed || row.match() != tvdb("73244") ||
			row.Track != TrackNone || row.ProfileID != c.profile || row.Message == "" {
			t.Fatalf("scanned again = %+v %+v", page.Scan, row)
		}
		c.scan = page.Scan.ID
	}
	if err := c.svc.ImportFolders(c.ctx, c.scan, []FolderChoice{{ID: row.ID, Track: row.Track, Profile: row.ProfileID}}); err != nil {
		t.Fatal(err)
	}
	c.finished(t)

	page, rows := c.looked(t, c.svc, c.root)
	if page.Scan.Existing != 1 || len(rows) != 0 {
		t.Errorf("scanned after finishing = %+v %+v", page.Scan, rows)
	}
}

// A title that the stopped import didn't add is left alone, also where that
// import had added one that has been removed since.
func TestFolderImportStoppedThenAnotherTitle(t *testing.T) {
	c := cutOffImport(t)
	c.giveUp(t)
	c.resume()
	added, err := c.lib.TitleByPath(c.ctx, c.row(t).Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.lib.DeleteTitle(c.ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.Add(c.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("81189"), Folder: c.row(t).Path}); err != nil {
		t.Fatal(err)
	}
	if err := c.svc.ImportFolders(c.ctx, c.scan, []FolderChoice{c.choice}); err != nil {
		t.Fatal(err)
	}
	if err := c.svc.importFolders(c.ctx, c.scan); err != nil {
		t.Fatal(err)
	}
	if r := c.row(t); !strings.Contains(r.Message, "Breaking Bad (2008)") || !strings.Contains(r.Message, "nothing was changed") || len(c.assigned) != 0 {
		t.Errorf("row = %+v, profiles %v", r, c.assigned)
	}
	page, rows := c.looked(t, c.svc, c.root)
	if page.Scan.Existing != 1 || len(rows) != 0 {
		t.Errorf("scanned again = %+v %+v", page.Scan, rows)
	}
}

// An import that stopped before it added the title added nothing, so a title
// that turns up there is somebody else's.
func TestFolderImportStoppedBeforeAdding(t *testing.T) {
	for name, gaveUp := range map[string]bool{"job tried again": false, "job given up": true} {
		t.Run(name, func(t *testing.T) {
			f, svc, _ := adoptFixture(t)
			assigned := 0
			svc.assign = func(context.Context, uuid.UUID, uuid.UUID) error {
				assigned++
				return nil
			}
			dir := "The Office (US) {tvdb-73244}"
			touch(t, f.tv, dir+"/The Office (US) - S01E01.mkv")
			profile := db.NewID()
			f.exec(t, "INSERT INTO quality_profiles (id, app, origin, name, settings, prefer) VALUES (?, 'sonarr', 'user', 'HD', '{}', 'trash')", profile)
			rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
			page, rows := f.looked(t, svc, rfs[0].ID)
			choice := []FolderChoice{{ID: rows[dir].ID, Track: TrackAll, Profile: profile}}
			if err := svc.ImportFolders(f.ctx, page.Scan.ID, choice); err != nil {
				t.Fatal(err)
			}
			f.exec(t, "UPDATE folder_scan_rows SET state = 'importing'")
			if gaveUp {
				if err := svc.giveUpScan(f.ctx, page.Scan.ID, errors.New("database is gone")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("73244"), Folder: rows[dir].Path}); err != nil {
				t.Fatal(err)
			}
			if gaveUp {
				if err := svc.ImportFolders(f.ctx, page.Scan.ID, choice); err != nil {
					t.Fatal(err)
				}
			}
			if err := svc.importFolders(f.ctx, page.Scan.ID); err != nil {
				t.Fatal(err)
			}
			_, rows = f.scanned(t, rfs[0].ID)
			if r := rows[dir]; !strings.Contains(r.Message, "nothing was changed") || assigned != 0 {
				t.Errorf("row = %+v, %d profiles set", r, assigned)
			}
		})
	}
}

// A match from the file check isn't the user's choice: one that the folder
// contradicts by now isn't added.
func TestFolderImportFileMatchChanged(t *testing.T) {
	const dir = "Nobody Knows"
	matched := func(t *testing.T) (*identifyFixture, RootFolder, FolderRow) {
		t.Helper()
		f := newIdentifyFixture(t)
		f.svc.files = &fakeFiles{mode: anidbapi.FilesUnsure, knows: map[string]int{"01.mkv": 100}}
		touch(t, f.anime, dir+"/01.mkv")
		rfs, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := f.looked(t, f.svc, rfs[0].ID)
		if err := f.svc.checkFiles(f.ctx, page.Scan.ID); err != nil {
			t.Fatal(err)
		}
		_, rows := f.scanned(t, rfs[0].ID)
		r := rows[dir]
		if r.FileCheck != CheckMatched || r.Picked || r.match() != tvdb("5000") {
			t.Fatalf("checked = %+v", r)
		}
		return f, rfs[0], r
	}
	nfo := func(t *testing.T, f *identifyFixture, ids ...metadata.ID) {
		t.Helper()
		body := "<tvshow>"
		for _, id := range ids {
			body += `<uniqueid type="` + string(id.Provider) + `">` + id.Value + "</uniqueid>"
		}
		putTestNFO(t, filepath.Join(f.anime, dir), "tvshow.nfo", body+"</tvshow>")
	}
	choose := func(t *testing.T, f *identifyFixture, rf RootFolder, r FolderRow, match metadata.ID) uuid.UUID {
		t.Helper()
		page, _ := f.scanned(t, rf.ID)
		if err := f.svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: r.ID, Match: match, Track: TrackAll}}); err != nil {
			t.Fatal(err)
		}
		return page.Scan.ID
	}
	imported := func(t *testing.T, f *identifyFixture, rf RootFolder, scan uuid.UUID) (FolderRow, []Title) {
		t.Helper()
		if err := f.svc.importFolders(f.ctx, scan); err != nil {
			t.Fatal(err)
		}
		_, rows := f.scanned(t, rf.ID)
		ts, err := f.lib.Titles(f.ctx, metadata.LibraryAnime)
		if err != nil {
			t.Fatal(err)
		}
		return rows[dir], ts
	}

	for _, c := range []struct {
		name   string
		change func(*testing.T, *identifyFixture)
		now    string
	}{
		{"an NFO with another ID", func(t *testing.T, f *identifyFixture) { nfo(t, f, tvdb("81189")) }, "tvdb-81189"},
		{"a name that fits another title", func(_ *testing.T, f *identifyFixture) {
			f.meta.names[dir] = []metadata.SearchResult{result(metadata.TVDB, "81189", dir, 2008, metadata.Series)}
		}, "tvdb-81189"},
		{"an NFO with a second title's ID", func(t *testing.T, f *identifyFixture) { nfo(t, f, tvdb("5000"), tmdb("2316")) }, "tmdb-2316"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, rf, r := matched(t)
			scan := choose(t, f, rf, r, r.match())
			c.change(t, f)
			r, ts := imported(t, f, rf, scan)
			want := "it matches " + c.now + " now, not tvdb-5000 as you saw; scan the folder again"
			if r.State != FolderFailed || r.Message != want || len(ts) != 0 {
				t.Errorf("row = %+v with %d titles; want %q and none", r, len(ts), want)
			}
		})
	}
	t.Run("an NFO with the same title", func(t *testing.T) {
		f, rf, r := matched(t)
		scan := choose(t, f, rf, r, r.match())
		nfo(t, f, tvdb("5000"))
		r, ts := imported(t, f, rf, scan)
		if r.State != FolderImported || r.Name != "Show Two" || len(ts) != 1 {
			t.Errorf("row = %+v with %d titles", r, len(ts))
		}
	})
	t.Run("the user's pick", func(t *testing.T) {
		f, rf, r := matched(t)
		scan := choose(t, f, rf, r, tvdb("73244"))
		nfo(t, f, tvdb("81189"))
		r, ts := imported(t, f, rf, scan)
		if r.State != FolderImported || r.Name != "The Office (US)" || len(ts) != 1 {
			t.Errorf("row = %+v with %d titles", r, len(ts))
		}
	})
	// The title is there already: the import finishes it.
	t.Run("added before the change", func(t *testing.T) {
		f, rf, r := matched(t)
		scan := choose(t, f, rf, r, r.match())
		resume := f.stopBeforeFiles(t)
		if err := f.svc.importFolders(f.ctx, scan); err == nil {
			t.Fatal("the import didn't stop")
		}
		resume()
		nfo(t, f, tvdb("81189"))
		r, ts := imported(t, f, rf, scan)
		if r.State != FolderImported || len(ts) != 1 || r.TitleID != ts[0].ID || r.Interrupted || strings.Contains(r.Message, "nothing was changed") {
			t.Errorf("row = %+v with %d titles", r, len(ts))
		}
	})
}

// stopInEpisodes stops the job while a new title's episodes are fetched.
type stopInEpisodes struct {
	*fakeMeta
	stop context.CancelFunc
}

func (m stopInEpisodes) Episodes(ctx context.Context, _ metadata.ID, _ string) ([]metadata.Season, string, error) {
	m.stop()
	return nil, "", ctx.Err()
}

// A job that stopped after adding a title and before listing its episodes
// lists them when it goes on, tracked as the import chose.
func TestFolderImportResumesEpisodes(t *testing.T) {
	const dir = "The Office (US) {tvdb-73244}"
	for _, c := range []struct {
		name      string
		track     TrackMode
		meanwhile func(t *testing.T, f *fixture, svc *Service)
		want      string
		message   string
	}{
		{name: "all", track: TrackAll, want: "S01E01 o1 tracked\nS02E01 o2 tracked"},
		{name: "first season", track: TrackFirstSeason, want: "S01E01 o1 tracked\nS02E01 o2"},
		{name: "nothing", track: TrackNone, want: "S01E01 o1\nS02E01 o2"},
		{name: "files rescanned meanwhile", track: TrackFirstSeason, want: "S01E01 o1 tracked\nS02E01 o2",
			meanwhile: func(t *testing.T, f *fixture, svc *Service) {
				var id uuid.UUID
				if err := f.db.Bun.NewRaw("SELECT id FROM titles").Scan(f.ctx, &id); err != nil {
					t.Fatal(err)
				}
				if _, err := svc.RescanTitle(f.ctx, id); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "untracked meanwhile", track: TrackAll, want: "S01E01 o1\nS02E01 o2",
			meanwhile: func(t *testing.T, f *fixture, _ *Service) { f.exec(t, "UPDATE titles SET tracked = false") }},
		{name: "provider down", track: TrackAll, message: "episodes couldn't be fetched yet: offline",
			meanwhile: func(_ *testing.T, _ *fixture, svc *Service) { svc.meta.(*fakeMeta).epErr = errors.New("offline") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, svc, meta := adoptFixture(t)
			meta.episodes[tvdb("73244")] = seasons(ep(1, 1, "o1", now), ep(2, 1, "o2", now))
			touch(t, f.tv, dir+"/The Office (US) - S01E01.mkv")
			rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
			page, rows := f.looked(t, svc, rfs[0].ID)
			if err := svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: rows[dir].ID, Track: c.track}}); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(f.ctx)
			defer stop()
			svc.meta = stopInEpisodes{meta, stop}
			if err := svc.importFolders(ctx, page.Scan.ID); err == nil {
				t.Fatal("the import didn't stop")
			}
			added, err := f.lib.TitleByPath(f.ctx, rows[dir].Path)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.state(t, added.ID); got != "" {
				t.Fatalf("stopped with episodes:\n%s", got)
			}
			svc.meta = meta
			if c.meanwhile != nil {
				c.meanwhile(t, f, svc)
			}
			if err := svc.importFolders(f.ctx, page.Scan.ID); err != nil {
				t.Fatal(err)
			}
			_, rows = f.scanned(t, rfs[0].ID)
			r := rows[dir]
			if r.State != FolderImported || c.message != "" && r.Message != c.message {
				t.Errorf("row = %+v", r)
			}
			if c.message != "" {
				return
			}
			if got := f.state(t, added.ID); got != c.want {
				t.Errorf("episodes:\n%s\nwant:\n%s", got, c.want)
			}
			if files, _ := f.lib.Files(f.ctx, added.ID); len(files) != 1 || len(files[0].EpisodeIDs) != 1 || r.Message != "" {
				t.Errorf("files = %+v, message %q", files, r.Message)
			}
		})
	}
}

// An AniList series gets its episodes by having its files read, so going on
// with its import doesn't list them a second time.
func TestFolderImportResumesAniList(t *testing.T) {
	const dir = "Solo [anilist-1600]"
	f, a := newAniDBFixture(t)
	a.anime["600"] = entry(3)
	touch(t, f.anime, dir+"/Solo - S01E01.mkv")
	rfs, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
	if err != nil {
		t.Fatal(err)
	}
	page, rows := f.looked(t, f.svc, rfs[0].ID)
	if err := f.svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: rows[dir].ID, Track: TrackNone}}); err != nil {
		t.Fatal(err)
	}
	resume := f.stopBeforeFiles(t)
	if err := f.svc.importFolders(f.ctx, page.Scan.ID); err == nil {
		t.Fatal("the import didn't stop")
	}
	added, err := f.lib.TitleByPath(f.ctx, rows[dir].Path)
	if err != nil {
		t.Fatal(err)
	}
	// Only what its file made, and nothing from a list yet.
	if got := f.codes(t, added); got != "S01E01?" {
		t.Fatalf("stopped with episodes %q", got)
	}
	resume()
	if err := f.svc.importFolders(f.ctx, page.Scan.ID); err != nil {
		t.Fatal(err)
	}
	_, rows = f.scanned(t, rfs[0].ID)
	if r := rows[dir]; r.State != FolderImported {
		t.Errorf("row = %+v", r)
	}
	if got, want := f.codes(t, added), "S00E01 S01E01 S01E02 S01E03"; got != want {
		t.Errorf("episodes %q, want %q", got, want)
	}
}
