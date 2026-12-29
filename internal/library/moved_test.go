package library

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// A scan, an NFO export and a change of source wait for whoever moves the title's files.
func TestScansWaitForMoves(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	dir := filepath.Join(f.tv, "The Office (US) (2005) {tvdb-73244}")
	touch(t, dir, "Season 01/The Office (US) - S01E01.mkv", "Season 01/The Office (US) - S01E02.mkv", "unknown.mkv")
	r, err := svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Files != 2 || r.Unmatched != 1 {
		t.Fatalf("adopt = %+v, %v", r, err)
	}
	id := r.Title.ID
	for name, do := range map[string]func(context.Context) error{
		"scan":   func(ctx context.Context) error { _, err := svc.RescanTitle(ctx, id); return err },
		"export": func(ctx context.Context) error { _, err := svc.ExportNFO(ctx, NFOExportRequest{Title: id}); return err },
		"change of source": func(ctx context.Context) error {
			// Refused, since there was no preview, but only after waiting.
			if err := svc.ChangeSource(ctx, SourceChange{Title: id, To: r.Title.Source()}); err == nil {
				return errors.New("changed without a preview")
			}
			return nil
		},
	} {
		done := make(chan error, 1)
		err := svc.store.HoldFiles(f.ctx, id, func(context.Context) error {
			go func() { done <- do(f.ctx) }() // somebody else: not with the holder's context
			select {
			case err := <-done:
				t.Errorf("the %s didn't wait: %v", name, err)
				done <- err
			case <-time.After(300 * time.Millisecond):
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Error(name, err)
		}
	}
}
