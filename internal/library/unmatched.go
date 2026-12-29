package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/KRDucky/curator/internal/jobs"
	"os"
	"path/filepath"
	"slices"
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
	return s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var entry Unmatched
		err := tx.NewSelect().Model(&entry).Column("id").Where("id=? AND updated_at=?", id, updated).For("UPDATE").Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return changed
		}
		if err != nil {
			return err
		}
		_, err = jobs.Enqueue(ctx, tx, JobRetryUnmatched, retryPayload{ID: id, Updated: updated})
		return err
	})
}

type retryPayload struct {
	ID      uuid.UUID
	Updated time.Time
}

// A scan or dismissal while waiting in the queue supersedes the retry.
func (s *Service) retryUnmatched(ctx context.Context, p retryPayload) error {
	var entry Unmatched
	err := s.store.db.NewSelect().Model(&entry).Where("id=? AND updated_at=?", p.ID, p.Updated).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if entry.Kind == UnmatchedFile {
		if entry.TitleID != uuid.Nil {
			_, err = s.RescanTitle(ctx, entry.TitleID)
		} else {
			_, err = s.ScanRootFolder(ctx, entry.RootFolderID)
		}
		return err
	}
	forget := func() error {
		_, e := s.store.db.NewDelete().Model((*Unmatched)(nil)).Where("id=? AND updated_at=?", p.ID, p.Updated).Exec(ctx)
		return e
	}
	if _, err := os.Lstat(entry.Path); os.IsNotExist(err) {
		if parent, e := os.Stat(filepath.Dir(entry.Path)); e == nil && parent.IsDir() {
			return forget()
		}
		return refuse("the parent folder is unavailable; check the mount before retrying")
	}
	result, err := s.AdoptFolder(ctx, entry.Path, entry.Library)
	if err != nil {
		return err
	}
	if result.Existing && result.Title != nil {
		if _, err := s.RescanTitle(ctx, result.Title.ID); err != nil {
			return err
		}
		return forget()
	}
	return nil
}

// MatchReviewedFolder uses the path and library from the review row only.
// AddTitle consumes the same version atomically with storing the title.
func (s *Service) MatchReviewedFolder(ctx context.Context, id uuid.UUID, updated time.Time, match metadata.ID, tracked bool) (Added, error) {
	if match.Check() != nil || !slices.Contains(metadata.SearchProviders, match.Provider) {
		return Added{}, refuse("select a metadata provider result")
	}
	var u Unmatched
	err := s.store.db.NewSelect().Model(&u).Where("id=? AND updated_at=? AND kind=?", id, updated, UnmatchedFolder).Scan(ctx)
	if db.IsNoRows(err) {
		return Added{}, refuse("folder changed or already matched. Refresh the list")
	}
	if err != nil {
		return Added{}, err
	}
	rf, err := rootFolderFor(ctx, s.store.db, u.Path)
	if err != nil {
		return Added{}, err
	}
	resolved, err := NewConfiner(rf.Path).Check(u.Path)
	if err != nil {
		return Added{}, err
	}
	if st, err := os.Stat(resolved); err != nil || !st.IsDir() || rf.ID != u.RootFolderID {
		return Added{}, refuse("check the original root folder and mount")
	}
	track := TrackNone
	if tracked {
		track = TrackAll
	}
	added, err := s.Add(ctx, AddRequest{Library: u.Library, Folder: u.Path, ID: match, Track: track, review: &u})
	if err != nil {
		return Added{}, err
	}
	if _, err := s.QueueRescanTitle(ctx, added.Title.ID); err != nil {
		added.Notes = append(added.Notes, "Could not queue a scan. Open the title and choose Rescan files.")
	} else {
		added.Notes = append(added.Notes, "File scan queued.")
	}
	return added, nil
}
