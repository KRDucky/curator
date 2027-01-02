package library

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
)

// Run the registered handlers and the lease reaper, then stop both before
// examining the scan or the fake file checker.
func runUntilFolderJobsFail(t *testing.T, f *identifyFixture, want int) {
	t.Helper()
	r := jobs.NewRunner(f.db, slog.New(slog.DiscardHandler), jobs.Config{
		Workers: 1, Poll: 10 * time.Millisecond, Backoff: func(int) time.Duration { return 0 },
	})
	f.svc.RegisterJobs(r)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for {
		var failed int
		if err := f.db.Bun.NewRaw("SELECT count(*) FROM jobs WHERE state = 'failed'").Scan(ctx, &failed); err != nil {
			t.Fatalf("waiting for %d failed jobs: %v", want, err)
		}
		if failed >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAbandonedFolderLook(t *testing.T) {
	f := newIdentifyFixture(t)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.LookInFolder(f.ctx, roots[0].ID); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE jobs SET state = 'running', attempts = max_attempts, locked_by = 'lost',
		lease_until = now() - interval '1 minute' WHERE kind = ?`, JobLookFolder)
	runUntilFolderJobsFail(t, f, 1)
	if page, _ := f.scanned(t, roots[0].ID); page.Scan.State != ScanFailed {
		t.Fatalf("abandoned look: %+v", page.Scan)
	}
	if _, err := f.svc.LookInFolder(f.ctx, roots[0].ID); err != nil {
		t.Fatalf("look again: %v", err)
	}
}

func TestAbandonedFolderImport(t *testing.T) {
	f := newIdentifyFixture(t)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	touch(t, f.tv, "The Office {tvdb-73244}/01.mkv")
	page, rows := f.looked(t, f.svc, roots[0].ID)
	row := rows["The Office {tvdb-73244}"]
	choices := []FolderChoice{{ID: row.ID, Track: TrackAll}}
	if err := f.svc.ImportFolders(f.ctx, page.Scan.ID, choices); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE folder_scan_rows SET state = 'importing' WHERE id = ?", row.ID)
	f.exec(t, `UPDATE jobs SET state = 'running', attempts = max_attempts, locked_by = 'lost',
		lease_until = now() - interval '1 minute' WHERE kind = ?`, JobImportFolder)

	// A different scan with a healthy worker on its last attempt stays busy.
	other, err := f.lib.RootFolders(f.ctx, metadata.LibraryMovies)
	if err != nil {
		t.Fatal(err)
	}
	healthy, err := f.svc.LookInFolder(f.ctx, other[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE jobs SET state = 'running', attempts = max_attempts, locked_by = 'healthy',
		lease_until = now() + interval '1 hour' WHERE kind = ? AND payload->>'scan' = ?`, JobLookFolder, healthy.ID.String())
	runUntilFolderJobsFail(t, f, 1)

	page, rows = f.scanned(t, roots[0].ID)
	if r := rows["The Office {tvdb-73244}"]; page.Scan.State != ScanFailed || page.Scan.Message == "" || r.State != FolderFailed || r.Message == "" {
		t.Fatalf("abandoned scan %+v, folder %+v", page.Scan, r)
	}
	if page, _ := f.scanned(t, other[0].ID); page.Scan.State != ScanLooking {
		t.Errorf("released the healthy scan: %+v", page.Scan)
	}
	if err := f.svc.ImportFolders(f.ctx, page.Scan.ID, choices); err != nil {
		t.Fatalf("retry import: %v", err)
	}
}

func TestAbandonedFolderJobKeepsSuccessor(t *testing.T) {
	f := newIdentifyFixture(t)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := f.svc.LookInFolder(f.ctx, roots[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	// The old look and import both stopped after finishing their work.
	// A second import now owns the same scan.
	f.exec(t, "UPDATE folder_scans SET state = 'importing' WHERE id = ?", scan.ID)
	if _, err := jobs.Enqueue(f.ctx, f.db.Bun, JobImportFolder, folderScanPayload{scan.ID}); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE jobs SET state = 'running', attempts = max_attempts, locked_by = 'lost',
		lease_until = now() - interval '1 minute' WHERE kind IN (?, ?)`, JobLookFolder, JobImportFolder)
	if _, err := jobs.Enqueue(f.ctx, f.db.Bun, JobImportFolder, folderScanPayload{scan.ID}, jobs.RunAt(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	runUntilFolderJobsFail(t, f, 2)
	if page, _ := f.scanned(t, roots[0].ID); page.Scan.State != ScanImporting {
		t.Fatalf("released a newer import: %+v", page.Scan)
	}
}

func TestFileCheckPanicOnLastAttempt(t *testing.T) {
	f := newIdentifyFixture(t)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
	if err != nil {
		t.Fatal(err)
	}
	ff := &fakeFiles{mode: anidbapi.FilesUnsure, onLookup: func() { panic("lookup crashed") }}
	f.svc.files = ff
	touch(t, f.anime, "Nobody Knows/01.mkv")
	page, _ := f.looked(t, f.svc, roots[0].ID)
	if page.Checking != 1 {
		t.Fatalf("waiting before the check: %d", page.Checking)
	}
	f.exec(t, "UPDATE jobs SET max_attempts = 2 WHERE kind = ?", JobCheckFiles)
	runUntilFolderJobsFail(t, f, 1)
	page, rows := f.scanned(t, roots[0].ID)
	if r := rows["Nobody Knows"]; len(ff.asked) != 2 || page.Scan.State != ScanReady || page.Checking != 0 ||
		r.FileCheck != CheckDone || !strings.Contains(r.CheckNote, "failed") {
		t.Fatalf("asked %v, scan %+v, folder %+v", ff.asked, page.Scan, r)
	}
}
