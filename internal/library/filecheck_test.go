package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
	"github.com/KRDucky/curator/internal/secrets"
)

type fakeFiles struct {
	mode   anidbapi.FileMode
	why    string
	knows  map[string]int // by file name
	paused *anidbapi.Paused
	broken error // what FileMode fails with
	asked  []string
	paths  []string
	ended  int

	onLookup func()
}

func (f *fakeFiles) FileMode(context.Context) (anidbapi.FileMode, string, error) {
	return f.mode, f.why, f.broken
}
func (f *fakeFiles) EndFiles(context.Context) { f.ended++ }
func (f *fakeFiles) AnimeOfFile(_ context.Context, path string) (int, error) {
	if f.paused != nil {
		return 0, f.paused
	}
	f.asked = append(f.asked, filepath.Base(path))
	f.paths = append(f.paths, path)
	if f.onLookup != nil {
		f.onLookup()
	}
	return f.knows[filepath.Base(path)], nil
}

func TestFileCheck(t *testing.T) {
	start := func(t *testing.T, mode anidbapi.FileMode) (*identifyFixture, *fakeFiles, RootFolder) {
		f := newIdentifyFixture(t)
		ff := &fakeFiles{mode: mode, knows: map[string]int{"[Grp] xyz - 01.mkv": 100, "01.mkv": 100, "office.mkv": 100, "odd.mkv": 99999}}
		f.svc.files = ff
		f.meta.names["Breaking Bad"] = []metadata.SearchResult{result(metadata.TVDB, "81189", "Breaking Bad", 2008, metadata.Series)}
		touch(t, f.anime,
			"Nobody Knows/[Grp] xyz - 01.mkv", "Nobody Knows/[Grp] xyz - longer name - 02.mkv", // no such name; the file tells
			"Strange/strange.mkv", // not at AniDB
			"Unlisted/odd.mkv",    // an anime the lists don't have
			"Breaking Bad (2008)/office.mkv",
			"Show Two [anidb-200]/01.mkv", // another season of the same series
			"Empty/readme.txt",
		)
		rfs, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
		if err != nil {
			t.Fatal(err)
		}
		return f, ff, rfs[0]
	}
	check := func(t *testing.T, f *identifyFixture, rf RootFolder) (FolderPage, map[string]FolderRow) {
		t.Helper()
		page, _ := f.looked(t, f.svc, rf.ID)
		if err := f.svc.checkFiles(f.ctx, page.Scan.ID); err != nil {
			t.Fatal(err)
		}
		return f.scanned(t, rf.ID)
	}
	t.Run("unsure", func(t *testing.T) {
		f, ff, rf := start(t, anidbapi.FilesUnsure)
		before, _ := f.looked(t, f.svc, rf.ID)
		if before.Scan.State != ScanReady || before.Checking != 3 || len(ff.asked) != 0 {
			t.Fatalf("before the check: %+v, asked %v", before, ff.asked)
		}
		page, rows := check(t, f, rf)
		if page.Checking != 0 || len(ff.asked) != 3 || ff.ended != 1 {
			t.Errorf("checking %d, asked %v, ended %d", page.Checking, ff.asked, ff.ended)
		}
		n := rows["Nobody Knows"]
		if n.State != FolderFound || n.match() != tvdb("5000") || n.FileCheck != CheckMatched || n.MatchedBy != "file known to AniDB as anidb-100" {
			t.Errorf("Nobody Knows = %+v", n)
		}
		if r := rows["Strange"]; r.State != FolderUnsure || !strings.Contains(r.CheckNote, "doesn't know") {
			t.Errorf("Strange = %+v", r)
		}
		if r := rows["Unlisted"]; r.State != FolderUnsure || !strings.Contains(r.CheckNote, "anidb-99999") {
			t.Errorf("Unlisted = %+v", r)
		}
		// The match stands when it's imported, though the name says nothing.
		if err := f.svc.ImportFolders(f.ctx, page.Scan.ID, []FolderChoice{{ID: n.ID, Track: TrackAll}}); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.importFolders(f.ctx, page.Scan.ID); err != nil {
			t.Fatal(err)
		}
		_, rows = f.scanned(t, rf.ID)
		if n := rows["Nobody Knows"]; n.State != FolderImported || n.Name != "Show Two" {
			t.Errorf("imported = %+v", n)
		}
	})
	t.Run("every folder", func(t *testing.T) {
		f, ff, rf := start(t, anidbapi.FilesAll)
		_, rows := check(t, f, rf)
		if len(ff.asked) != 5 {
			t.Errorf("asked %v", ff.asked)
		}
		// Name and file contradict each other: the user decides.
		b := rows["Breaking Bad (2008)"]
		if b.State != FolderUnsure || b.Provider != "" || len(b.Candidates) != 2 || !strings.Contains(b.Reason, "its name says Breaking Bad (2008)") {
			t.Errorf("Breaking Bad = %+v", b)
		}
		if s := rows["Show Two [anidb-200]"]; s.State != FolderFound || s.match() != tvdb("5000") {
			t.Errorf("Show Two = %+v", s)
		}
	})
	t.Run("an ID that says otherwise", func(t *testing.T) {
		f, _, rf := start(t, anidbapi.FilesAll)
		touch(t, f.anime, "Tagged {tvdb-81189}/office.mkv")
		_, rows := check(t, f, rf)
		if r := rows["Tagged {tvdb-81189}"]; r.State != FolderUnsure || r.Provider != "" || !strings.Contains(r.Reason, "anidb-100") || !strings.Contains(r.Reason, "81189") {
			t.Errorf("Tagged = %+v", r)
		}
	})
	t.Run("folder changes during lookup", func(t *testing.T) {
		f := newIdentifyFixture(t)
		touch(t, f.anime, "Nobody Knows/01.mkv")
		ff := &fakeFiles{mode: anidbapi.FilesUnsure, knows: map[string]int{"01.mkv": 100}}
		f.svc.files = ff
		roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
		if err != nil {
			t.Fatal(err)
		}
		page, rows := f.looked(t, f.svc, roots[0].ID)
		row := rows["Nobody Knows"]
		if row.State != FolderUnsure || row.FileCheck != CheckWaiting {
			t.Fatalf("before lookup: %+v", row)
		}
		ff.onLookup = func() {
			ff.onLookup = nil
			// Choose a different title while AniDB is answering.
			f.exec(t, `UPDATE folder_scan_rows SET state = 'found', provider = ?, provider_id = '81189',
				name = 'Breaking Bad', year = 2008, reason = '' WHERE id = ?`, metadata.TVDB, row.ID)
		}
		if err := f.svc.checkFiles(f.ctx, page.Scan.ID); err != nil {
			t.Fatal(err)
		}
		page, rows = f.scanned(t, roots[0].ID)
		if !slices.Equal(ff.asked, []string{"01.mkv"}) || page.Checking != 0 {
			t.Errorf("asked %v, still waiting %d", ff.asked, page.Checking)
		}
		if r := rows["Nobody Knows"]; r.State != FolderFound || r.match() != tvdb("81189") || r.FileCheck != CheckDone {
			t.Errorf("after lookup: %+v", r)
		}
	})
	t.Run("pause", func(t *testing.T) {
		f, ff, rf := start(t, anidbapi.FilesUnsure)
		until := time.Now().Add(5 * time.Hour).Truncate(time.Second)
		ff.paused = &anidbapi.Paused{Reason: "AniDB answered Banned", Until: until}
		if _, err := f.db.Bun.ExecContext(f.ctx, "DELETE FROM jobs"); err != nil {
			t.Fatal(err)
		}
		page, _ := check(t, f, rf)
		var at time.Time
		if err := f.db.Bun.NewRaw("SELECT max(run_at) FROM jobs WHERE kind = ?", JobCheckFiles).Scan(f.ctx, &at); err != nil || !at.Equal(until) || page.Checking != 3 {
			t.Errorf("comes back at %s %v with %d waiting; want %s", at, err, page.Checking, until)
		}
		// Switched off meanwhile, nothing waits for it any more.
		ff.mode = anidbapi.FilesOff
		if err := f.svc.checkFiles(f.ctx, page.Scan.ID); err != nil {
			t.Fatal(err)
		}
		if page, _ = f.scanned(t, rf.ID); page.Checking != 0 {
			t.Errorf("%d still waiting", page.Checking)
		}
	})
	t.Run("recording the next pause fails", func(t *testing.T) {
		f, _, rf := start(t, anidbapi.FilesUnsure)
		page, _ := f.looked(t, f.svc, rf.ID)
		keys, err := secrets.New(f.db.Bun, make([]byte, 32), nil)
		if err != nil {
			t.Fatal(err)
		}
		// A missing port makes the next UDP dial fail without sending a packet.
		s := anidbapi.New(anidbapi.Config{DB: f.db, Secrets: keys, UDPAddr: "127.0.0.1"})
		f.svc.files = s
		if _, err := f.db.Bun.ExecContext(f.ctx, `UPDATE anidb_udp SET mode = 'unsure', username = 'someone',
			client = 'myudp', client_version = 1, failures = 1, pause_kind = 'login',
			pause_reason = 'refused login', paused_until = now() + interval '1 day'`); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFileSettings(f.ctx, anidbapi.FileSettings{Password: new("corrected")}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Bun.ExecContext(f.ctx, "ALTER TABLE anidb_udp ADD CONSTRAINT reject_pause CHECK (paused_until IS NULL)"); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.checkFiles(f.ctx, page.Scan.ID); !errors.Is(err, anidbapi.ErrFileCheckState) {
			t.Fatalf("saving the next pause: %v", err)
		}
		waiting := func() {
			t.Helper()
			after, rows := f.scanned(t, rf.ID)
			if r := rows["Nobody Knows"]; after.Checking != 3 || r.FileCheck != CheckWaiting || r.CheckNote != "" {
				t.Fatalf("%d waiting, first row %+v", after.Checking, r)
			}
		}
		waiting()
		if _, err := f.db.Bun.ExecContext(f.ctx, "ALTER TABLE anidb_udp DROP CONSTRAINT reject_pause"); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.checkFiles(f.ctx, page.Scan.ID); err != nil {
			t.Fatal(err)
		}
		waiting()
		var scheduled bool
		if err := f.db.Bun.NewRaw(`SELECT EXISTS (SELECT 1 FROM jobs, anidb_udp
			WHERE kind = ? AND run_at = paused_until AND pause_kind = 'failure' AND failures = 2)`, JobCheckFiles).Scan(f.ctx, &scheduled); err != nil || !scheduled {
			t.Errorf("scheduled at the new pause: %v %v", scheduled, err)
		}
	})
	t.Run("only when asked for, and only anime", func(t *testing.T) {
		f, ff, rf := start(t, anidbapi.FilesOff)
		if page, _ := f.looked(t, f.svc, rf.ID); page.Checking != 0 {
			t.Errorf("checks though it's off: %d", page.Checking)
		}
		ff.mode = anidbapi.FilesAll
		touch(t, f.tv, "Some Show/a.mkv")
		rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
		if page, _ := f.looked(t, f.svc, rfs[0].ID); page.Checking != 0 {
			t.Errorf("checks a TV library: %d", page.Checking)
		}
	})
	t.Run("an unsure name that says otherwise", func(t *testing.T) {
		f, _, rf := start(t, anidbapi.FilesUnsure)
		// The name fits, but not the year; AniDB says it's another title.
		touch(t, f.anime, "Breaking Bad (2011)/office.mkv")
		f.meta.names["Show Two"] = []metadata.SearchResult{result(metadata.TVDB, "5000", "Show Two", 2015, metadata.Series)}
		touch(t, f.anime, "Show Two (2011)/01.mkv")
		_, rows := check(t, f, rf)
		if r := rows["Breaking Bad (2011)"]; r.State != FolderUnsure || r.Provider != "" || len(r.Candidates) != 2 ||
			!strings.Contains(r.Reason, "Breaking Bad (2008)") || !strings.Contains(r.Reason, "Show Two (2015)") {
			t.Errorf("Breaking Bad = %+v", r)
		}
		// Where AniDB says what the name might be, that settles it.
		if r := rows["Show Two (2011)"]; r.State != FolderFound || r.match() != tvdb("5000") {
			t.Errorf("Show Two = %+v", r)
		}
	})
	t.Run("a scan that stopped before queueing it", func(t *testing.T) {
		f, ff, rf := start(t, anidbapi.FilesUnsure)
		scan, err := f.svc.LookInFolder(f.ctx, rf.ID)
		if err != nil {
			t.Fatal(err)
		}
		ff.broken = errors.New("database is gone")
		if err := f.svc.lookFolder(f.ctx, scan.ID); err == nil {
			t.Fatal("no error")
		}
		ff.broken = nil
		if err := f.svc.lookFolder(f.ctx, scan.ID); err != nil {
			t.Fatal(err)
		}
		page, _ := f.scanned(t, rf.ID)
		var n int
		if err := f.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = ?", JobCheckFiles).Scan(f.ctx, &n); err != nil || n != 1 || page.Checking != 3 || page.Scan.State != ScanReady {
			t.Errorf("%d jobs %v, %d waiting, %s", n, err, page.Checking, page.Scan.State)
		}
	})
	t.Run("reads the resolved path", func(t *testing.T) {
		f, ff, rf := start(t, anidbapi.FilesUnsure)
		link := filepath.Join(f.anime, "Linked Name", "linked.mkv")
		touch(t, f.anime, "Linked Name/readme.txt")
		real := filepath.Join(f.anime, "Nobody Knows", "[Grp] xyz - 01.mkv")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		check(t, f, rf)
		want, err := filepath.EvalSymlinks(real)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(ff.paths, link) || !slices.Contains(ff.paths, want) {
			t.Errorf("read %v; want %s, not the link", ff.paths, want)
		}
	})
}
