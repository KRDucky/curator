package library

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// A staged title is in the database, but Curator may not change its files yet
// (DESIGN.md "Staging"). Everything that would has to ask first. Confiner
// doesn't do it, since what only reads needs that too.

// Staged says that something has to wait until the user has applied the
// staged library.
type Staged struct {
	What string // the title or root folder
}

func (e *Staged) Error() string {
	return e.What + " is still staged; look through the staged library and apply it first"
}

// Unwrap makes it a refusal like any other.
func (e *Staged) Unwrap() error { return &Refused{Reason: e.Error()} }

// IsStaged reports whether err is for something being staged.
func IsStaged(err error) bool {
	var s *Staged
	return errors.As(err, &s)
}

// Live returns a *Staged if Curator may not change the title's files yet.
func Live(ctx context.Context, d bun.IDB, title uuid.UUID) error {
	var t Title
	err := d.NewSelect().Model(&t).Column("name", "staged").Where("id = ?", title).Scan(ctx)
	if db.IsNoRows(err) {
		return ErrNoTitle
	}
	if err != nil {
		return fmt.Errorf("look whether a title is staged: %w", err)
	}
	return t.Live()
}

// Live returns a *Staged if Curator may not change t's files yet.
func (t Title) Live() error {
	if t.Staged {
		return &Staged{What: t.Name}
	}
	return nil
}

// SettleRoot makes a root folder live once none of its titles is staged.
func SettleRoot(ctx context.Context, tx bun.Tx, root uuid.UUID) error {
	_, err := tx.ExecContext(ctx, `UPDATE root_folders SET staged = false WHERE id = ?0 AND staged
		AND NOT EXISTS (SELECT 1 FROM titles WHERE root_folder_id = ?0 AND staged)`, root)
	return err
}

// RootSummary is a root folder with how many of its titles are staged.
type RootSummary struct {
	RootFolder
	StagedTitles int
}

// RootSummaries lists the root folders like RootFolders.
func (s *Store) RootSummaries(ctx context.Context) ([]RootSummary, error) {
	roots, err := s.RootFolders(ctx)
	if err != nil {
		return nil, err
	}
	var counts []struct {
		RootFolderID uuid.UUID
		N            int
	}
	if err := s.db.NewRaw("SELECT root_folder_id, count(*) AS n FROM titles WHERE staged GROUP BY 1").Scan(ctx, &counts); err != nil {
		return nil, fmt.Errorf("count staged titles: %w", err)
	}
	out := make([]RootSummary, len(roots))
	for i, r := range roots {
		out[i].RootFolder = r
		for _, c := range counts {
			if c.RootFolderID == r.ID {
				out[i].StagedTitles = c.N
			}
		}
	}
	return out, nil
}

// AddStagedRootFolder is AddRootFolder for a library that is imported: what is
// in it stays as it is until the user applies it.
func (s *Store) AddStagedRootFolder(ctx context.Context, lib metadata.Library, path string) (RootFolder, error) {
	return s.addRootFolder(ctx, lib, path, false, true)
}
