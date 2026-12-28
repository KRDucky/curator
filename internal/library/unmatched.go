package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// UnmatchedKind says whether an unmatched entry is a folder or a file.
type UnmatchedKind string

const (
	UnmatchedFolder UnmatchedKind = "folder"
	UnmatchedFile   UnmatchedKind = "file"
)

// Candidate is a title an unmatched folder might be.
type Candidate struct {
	ID   metadata.ID `json:"id"`
	Name string      `json:"name"`
	Year int         `json:"year,omitempty"`
}

// Unmatched is a folder or file Curator couldn't place without the user.
type Unmatched struct {
	bun.BaseModel `bun:"table:unmatched"`

	ID           uuid.UUID        `bun:"id,pk,type:uuid"`
	Path         string           `bun:"path"`
	Kind         UnmatchedKind    `bun:"kind"`
	Library      metadata.Library `bun:"library"`
	RootFolderID uuid.UUID        `bun:"root_folder_id,type:uuid"`
	TitleID      uuid.UUID        `bun:"title_id,type:uuid,nullzero"`
	Reason       string           `bun:"reason"`
	Candidates   []Candidate      `bun:"candidates,type:jsonb"`
	Parsed       json.RawMessage  `bun:"parsed,type:jsonb"`
	Size         *int64           `bun:"size"`
	FoundAt      time.Time        `bun:"found_at,nullzero,default:current_timestamp"`
	UpdatedAt    time.Time        `bun:"updated_at,nullzero,default:current_timestamp"`
}

// putUnmatched records u, or updates the entry for its path with the new
// reason. FoundAt keeps the first time it was found.
func putUnmatched(ctx context.Context, idb bun.IDB, u *Unmatched) error {
	if u.ID == uuid.Nil {
		u.ID = db.NewID()
	}
	if u.Candidates == nil {
		u.Candidates = []Candidate{}
	}
	if len(u.Parsed) == 0 {
		u.Parsed = json.RawMessage("{}")
	}
	_, err := idb.NewInsert().Model(u).
		On("CONFLICT (path) DO UPDATE").
		Set("kind = EXCLUDED.kind, library = EXCLUDED.library, root_folder_id = EXCLUDED.root_folder_id").
		Set("title_id = EXCLUDED.title_id, reason = EXCLUDED.reason, candidates = EXCLUDED.candidates").
		Set("parsed = EXCLUDED.parsed, size = EXCLUDED.size, updated_at = now()").
		Returning("id, found_at").Exec(ctx)
	if err != nil {
		return fmt.Errorf("record unmatched %s: %w", u.Path, err)
	}
	return nil
}

// clearUnmatched removes the entries for p and everything under it.
func clearUnmatched(ctx context.Context, idb bun.IDB, p string) error {
	_, err := idb.NewDelete().Model((*Unmatched)(nil)).
		Where("path = ? OR starts_with(path, ? || '/')", p, p).Exec(ctx)
	return err
}

// UnmatchedIn lists a library's unmatched folders and files by path.
func (s *Store) UnmatchedIn(ctx context.Context, lib metadata.Library) ([]Unmatched, error) {
	var out []Unmatched
	if err := s.db.NewSelect().Model(&out).Where("library = ?", lib).Order("path").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list unmatched: %w", err)
	}
	return out, nil
}

// UnmatchedCount is the Needs you count for unmatched folders and files.
func (s *Store) UnmatchedCount(ctx context.Context) (int, error) {
	n, err := s.db.NewSelect().Model((*Unmatched)(nil)).Count(ctx)
	return int(n), err
}

// DismissUnmatched forgets an entry; the next scan finds it again if
// nothing changed.
func (s *Store) DismissUnmatched(ctx context.Context, id uuid.UUID) error {
	res, err := s.db.NewDelete().Model((*Unmatched)(nil)).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return refuse("that entry is already gone")
	}
	return nil
}

// ReviewPage limits the amount of file data sent to a browser. The raw
// parser evidence can be large and isn't needed for the list.
func (s *Store) ReviewPage(ctx context.Context, lib metadata.Library, search string, offset int) ([]Unmatched, int, error) {
	var rows []Unmatched
	q := s.db.NewSelect().Model(&rows).ExcludeColumn("parsed").Order("path").Limit(50).Offset(int64(offset))
	if lib != "" {
		q = q.Where("library = ?", lib)
	}
	if search != "" {
		q = q.Where("strpos(lower(path),lower(?))>0", search)
	}
	count, err := q.ScanAndCount(ctx)
	return rows, int(count), err
}

// ReviewUnmatched takes a row ID and the version the owner actually saw.
// A retry uses the recorded path and scope, never a browser-supplied path.
func (s *Service) ReviewUnmatched(ctx context.Context, id uuid.UUID, updated time.Time, dismiss bool) error {
	changed := refuse("this entry changed or was resolved; refresh the list")
	if dismiss {
		res, err := s.store.db.NewDelete().Model((*Unmatched)(nil)).Where("id=? AND updated_at=?", id, updated).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return changed
		}
		return nil
	}
	var entry Unmatched
	err := s.store.db.NewSelect().Model(&entry).Where("id=? AND updated_at=?", id, updated).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return changed
	}
	if err != nil {
		return err
	}
	switch {
	case entry.Kind == UnmatchedFolder:
		_, err = s.QueueAdopt(ctx, entry.Path, entry.Library)
	case entry.TitleID != uuid.Nil:
		_, err = s.QueueRescanTitle(ctx, entry.TitleID)
	default:
		_, err = s.QueueScan(ctx, entry.RootFolderID)
	}
	return err
}
