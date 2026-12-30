package rename

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/transfer"
)

// blocked says why a title's names have to stay as they are.
type blocked string

func (b blocked) Error() string { return string(b) }

func block(format string, args ...any) error { return blocked(fmt.Sprintf(format, args...)) }

// why tells a reason that the user can do something about from a failure.
func why(err error) (string, bool) {
	var b blocked
	var d *decision.Refused
	if errors.As(err, &b) {
		return string(b), true
	}
	if errors.As(err, &d) {
		return d.Reason, true
	}
	if r, ok := library.IsRefused(err); ok {
		return r.Reason, true
	}
	return "", false
}

// move works off a rename's titles, one after the other. A title that can't
// have its names keeps the old ones, and the others go on.
func (s *Service) move(ctx context.Context, r renameRow) error {
	open := []titleState{planned, moving, takingBack}
	if r.State == undoing {
		open = []titleState{titleDone, stopped, takingBack}
	}
	var rows []titleRow
	if err := s.db.Bun.NewSelect().Model(&rows).Where("rename_id = ?", r.ID).Order("id").Scan(ctx); err != nil {
		return err
	}
	if r.State == undoing {
		slices.Reverse(rows)
	}
	told := time.Time{}
	var failed error // the first
	more := 0
	for i := range rows {
		if !slices.Contains(open, rows[i].State) {
			continue
		}
		if rows[i].State == planned && r.RootFolderID != nil {
			stop, err := s.db.Bun.NewSelect().Table("renames").Where("id = ? AND stop", r.ID).Exists(ctx)
			if err != nil {
				return err
			}
			if stop {
				if err := s.setTitle(ctx, &rows[i], skipped, "You stopped before it was this title's turn"); err != nil && !errors.Is(err, library.ErrNoTitle) {
					return err
				}
				continue
			}
		}
		if time.Since(told) > time.Second {
			told = time.Now()
			if err := s.say(ctx, r.ID, fmt.Sprintf("%d of %d titles", i, len(rows))); err != nil {
				return err
			}
		}
		if err := s.moveTitle(ctx, r, &rows[i]); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Warn("a title's names couldn't be changed yet", "folder", rows[i].Folder, "error", err)
			if failed == nil {
				failed = fmt.Errorf("%s: %w", filepath.Base(rows[i].Folder), err)
			} else {
				more++
			}
		}
	}
	if failed != nil {
		message := "Curator tries again in a minute. " + failed.Error()
		if more > 0 {
			message += fmt.Sprintf(", and %d more titles", more)
		}
		if err := s.say(ctx, r.ID, message); err != nil {
			return err
		}
		return s.again(ctx, r.ID)
	}
	return s.finish(ctx, r)
}

func (s *Service) finish(ctx context.Context, r renameRow) error {
	var n struct{ Changed, Left, Stopped int }
	err := s.db.Bun.NewRaw(`SELECT count(*) FILTER (WHERE state = 'done') AS changed, count(*) FILTER (WHERE state IN ('skipped', 'stopped') OR state = 'undone' AND problem <> '') AS left,
			count(*) FILTER (WHERE state = 'stopped') AS stopped
		FROM rename_titles WHERE rename_id = ?`, r.ID).Scan(ctx, &n)
	if err != nil {
		return err
	}
	state, message := Done, fmt.Sprintf("%d titles have their new names", n.Changed)
	if r.RootFolderID != nil {
		message = fmt.Sprintf("%d titles are live", n.Changed)
	}
	if r.State == undoing {
		state, message = Undone, "The old names are back"
		if n.Stopped > 0 { // so that it can be tried again
			state, message = Done, "Not all old names are back"
		}
	}
	if n.Left > 0 {
		message += fmt.Sprintf(", %d couldn't be changed", n.Left)
	}
	return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE renames SET state = ?, message = ?, updated_at = now() WHERE id = ?", state, message, r.ID); err != nil || r.RootFolderID == nil {
			return err
		}
		return s.lookAgain(ctx, tx, r)
	})
}

func (s *Service) setTitle(ctx context.Context, r *titleRow, state titleState, problem string) error {
	return setTitle(ctx, s.db.Bun, r, state, problem)
}

// tell ends a title's rename, or the undoing of it, and says so in the same
// transaction: a crash neither loses that nor has it said twice. The folders
// come from the record, since the title may have had its last one before a
// crash.
func (s *Service) tell(ctx context.Context, r renameRow, t library.Title, row *titleRow, state titleState) error {
	return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		before, after := t, t
		before.Path, after.Path = row.Folder, row.Folder
		before.Staged, after.Staged = r.RootFolderID != nil, false
		if row.Identity != "" { // else the folder kept its name
			after.Path = row.NewFolder
		}
		if state == takenBack {
			before, after = after, before
		}
		if before.Path != after.Path || slices.ContainsFunc(row.Moves, func(m moveRow) bool { return m.Problem == "" }) {
			if err := s.renamed(ctx, tx, before, after); err != nil {
				return fmt.Errorf("tell of the new names: %w", err)
			}
		}
		if r.RootFolderID != nil {
			if err := goLive(ctx, tx, row, after.Staged); err != nil {
				return err
			}
		}
		return setTitle(ctx, tx, row, state, row.Problem)
	})
}

func setTitle(ctx context.Context, d bun.IDB, r *titleRow, state titleState, problem string) error {
	r.State, r.Problem = state, problem
	res, err := d.NewUpdate().Model(r).Column("state", "problem").WherePK().Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return library.ErrNoTitle // it was deleted, and its record with it
	}
	return nil
}

func (s *Service) moveTitle(ctx context.Context, r renameRow, row *titleRow) error {
	touched := row.State != planned
	err := s.titles.HoldTitle(ctx, row.TitleID, func(ctx context.Context, t library.Title) error {
		if err := s.db.Bun.NewSelect().Model(&row.Moves).Where("rename_title_id = ?", row.ID).Order("id").Scan(ctx); err != nil {
			return err
		}
		if row.State == planned && r.RootFolderID != nil {
			if !t.Staged {
				return s.setTitle(ctx, row, skipped, "It's live already")
			}
		} else if row.State == planned || row.State == titleDone {
			if err := t.Live(); err != nil {
				return err
			}
		}
		if row.State == planned {
			same, err := s.asPlanned(ctx, t, r, row)
			if err != nil {
				return err
			}
			if !same {
				return s.setTitle(ctx, row, skipped, "It has changed since the preview, so nothing was renamed; make a new preview")
			}
			touched = true
			// A folder that keeps its name keeps the reason too.
			if err := s.setTitle(ctx, row, moving, row.Problem); err != nil {
				return err
			}
		}
		if r.State == undoing && row.State != takingBack {
			if err := s.setTitle(ctx, row, takingBack, ""); err != nil {
				return err
			}
		}
		if row.State == moving {
			err := s.forward(ctx, t, row)
			if err == nil {
				if err := s.tell(ctx, r, t, row, titleDone); err != nil {
					return err
				}
				s.log.Info("renamed", "title", t.Name, "files", len(row.Moves), "folder", row.NewFolder)
				return nil
			}
			reason, ok := why(err)
			if !ok {
				return err
			}
			s.log.Warn("a title can't be renamed; it gets its old names back", "title", t.Name, "reason", reason)
			if err := s.setTitle(ctx, row, takingBack, reason); err != nil {
				return err
			}
			if t, err = s.library.Title(ctx, t.ID); err != nil {
				return err
			}
		}
		err := s.back(ctx, t, row, r.State != undoing)
		if reason, ok := why(err); ok {
			if row.Problem != "" && row.Problem != reason {
				reason = row.Problem + ". It can't get its old names back either: " + reason
			}
			return s.setTitle(ctx, row, stopped, reason)
		}
		if err != nil {
			return err
		}
		if r.State == undoing {
			return s.tell(ctx, r, t, row, takenBack)
		}
		// Nobody was told of the new names, so nobody has to know that they
		// are gone.
		return s.setTitle(ctx, row, takenBack, row.Problem)
	})
	// Somebody else is at it. What was begun has to be finished later.
	if reason, ok := why(err); ok {
		switch {
		case !touched:
			return s.setTitle(ctx, row, skipped, reason)
		case r.State == undoing && (row.State == titleDone || row.State == stopped):
			return s.setTitle(ctx, row, stopped, reason)
		}
	}
	if errors.Is(err, library.ErrNoTitle) {
		return nil
	}
	return err
}

// asPlanned reports whether a title would still get the names that the user
// has seen.
func (s *Service) asPlanned(ctx context.Context, t library.Title, r renameRow, row *titleRow) (bool, error) {
	if r.RootFolderID != nil {
		seen, err := s.library.TitleState(ctx, t.ID)
		if err != nil || seen != row.Seen {
			return false, err
		}
		if r.Names == keepNames {
			return true, nil
		}
	}
	now, err := s.look(ctx, t, r)
	if err != nil || now == nil {
		return false, err
	}
	// Another title may want the same folder, which only the preview knows.
	if now.Folder != row.Folder || now.NewFolder != row.NewFolder || now.Problem != "" && row.Problem == "" {
		return false, nil
	}
	return slices.EqualFunc(now.Moves, row.Moves, func(a, b moveRow) bool {
		return a.Was == b.Was && a.Path == b.Path && a.Problem == b.Problem && a.Size == b.Size && sameTime(a.ModifiedAt, b.ModifiedAt)
	}), nil
}

// sameTime compares as finely as the database keeps times.
func sameTime(a, b time.Time) bool {
	return a.Truncate(time.Microsecond).Equal(b.Truncate(time.Microsecond)) || a.Round(time.Microsecond).Equal(b.Round(time.Microsecond))
}

// forward gives a title's files their new names, and then the folder.
func (s *Service) forward(ctx context.Context, t library.Title, row *titleRow) error {
	if t.Path == row.NewFolder && t.Path != row.Folder {
		return nil // the folder goes last
	}
	if t.Path != row.Folder {
		return block("The folder of %s has changed since", t.Name)
	}
	for i := range row.Moves {
		if m := &row.Moves[i]; m.Problem == "" && !m.Moved {
			if err := s.moveOne(ctx, t, m, false); err != nil {
				return err
			}
		}
	}
	if row.NewFolder == row.Folder || row.Problem != "" {
		return nil
	}
	return s.moveFolder(ctx, t, row, row.NewFolder)
}

// back gives a title its old names again, in reverse. After a rollback, the
// record doesn't say any more that the folder ever had another name.
func (s *Service) back(ctx context.Context, t library.Title, row *titleRow, rollback bool) error {
	if t.Path != row.Folder {
		if t.Path != row.NewFolder {
			return block("The folder of %s has changed since", t.Name)
		}
		if err := s.moveFolder(ctx, t, row, row.Folder); err != nil {
			return err
		}
		t.Path = row.Folder
	}
	if rollback && row.Identity != "" {
		row.Identity = ""
		if _, err := s.db.Bun.NewUpdate().Model(row).Column("identity").WherePK().Exec(ctx); err != nil {
			return err
		}
	}
	slices.SortFunc(row.Moves, func(a, b moveRow) int { return bytes.Compare(b.ID[:], a.ID[:]) })
	for i := range row.Moves {
		if m := &row.Moves[i]; m.Problem == "" {
			if err := s.moveOne(ctx, t, m, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) moveFolder(ctx context.Context, t library.Title, row *titleRow, to string) error {
	// Which folder it is has to be known after a crash too, when one of the
	// two names is there and it isn't certain whose.
	if _, err := os.Lstat(t.Path); err == nil && !half(t.Path, to) {
		if row.Identity, err = s.library.FolderIdentity(ctx, t); err != nil {
			return err
		}
		if _, err := s.db.Bun.NewUpdate().Model(row).Column("identity").WherePK().Exec(ctx); err != nil {
			return err
		}
	}
	return s.library.MoveFolder(ctx, t, to, row.Identity)
}

// half reports that a folder has its new name already where case is ignored,
// and so still seems to have the old one.
func half(from, to string) bool {
	return transfer.OnlyCase(filepath.Dir(from), filepath.Base(to), filepath.Base(from))
}

// moveOne gives a file its new name, or its old one back, unless it has it
// already, and then its records.
func (s *Service) moveOne(ctx context.Context, t library.Title, m *moveRow, back bool) error {
	from, to := m.Was, m.Path
	if back {
		from, to = to, from
	}
	// Without the title's folder, no file in it was deleted.
	if _, err := os.ReadDir(t.Path); err != nil {
		return err
	}
	if err := transfer.Settle(t.Path, from); err != nil {
		return err
	}
	old, err := at(t.Path, from, to)
	if err != nil {
		return err
	}
	now, err := at(t.Path, to, from)
	if err != nil {
		return err
	}
	if back && !m.Moved && now != nil && old == nil {
		return nil // it was never moved
	}
	switch {
	case old == nil && now == nil: // the user deleted it
		m.Moved = false
		if !back {
			m.Problem = "It isn't there any more"
		}
		_, err := s.db.Bun.NewUpdate().Model(m).Column("moved", "problem").WherePK().Exec(ctx)
		return err
	case old != nil && now != nil:
		if back && !m.Moved {
			return nil
		}
		return block("There is a file named %s now", to)
	case old != nil && !m.is(old), now != nil && !m.is(now):
		return block("%s has changed since Curator looked at it", from)
	}
	if old != nil {
		switch err := transfer.Rename(ctx, t.Path, from, to); {
		case err == nil:
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, transfer.ErrExists), errors.Is(err, transfer.ErrNotRegular), errors.Is(err, transfer.ErrCrossDevice),
			errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ENAMETOOLONG),
			// This filesystem can't rename without the risk of replacing a file.
			errors.Is(err, errors.ErrUnsupported), errors.Is(err, syscall.EINVAL), errors.Is(err, fs.ErrInvalid):
			dropEmpty(t.Path, filepath.Dir(to)) // it may have made them
			return block("%s can't be renamed to %s: %s", from, to, plain(err))
		default:
			return fmt.Errorf("rename %s: %w", from, err)
		}
	}
	err = s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := library.FileMoved(ctx, tx, filepath.Join(t.Path, from), filepath.Join(t.Path, to)); err != nil {
			return err
		}
		// A torrent that still seeds is looked for at its import's target.
		if _, err := tx.ExecContext(ctx, "UPDATE import_files SET target = substr(?1, length(root) + 2) WHERE root || '/' || target = ?0",
			filepath.Join(t.Path, from), filepath.Join(t.Path, to)); err != nil {
			return err
		}
		m.Moved = !back
		_, err := tx.NewUpdate().Model(m).Column("moved").WherePK().Exec(ctx)
		return err
	})
	if err != nil {
		return err
	}
	dropEmpty(t.Path, filepath.Dir(from))
	return nil
}

func (m moveRow) is(st fs.FileInfo) bool {
	return st.Mode().IsRegular() && st.Size() == m.Size && sameTime(st.ModTime(), m.ModifiedAt)
}

// at looks at a file, or returns nil if there's none. Where case is ignored,
// a file whose other name only has other capitals is there by one of them.
func at(dir, name, other string) (fs.FileInfo, error) {
	p := filepath.Join(dir, name)
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err == nil && filepath.Dir(name) == filepath.Dir(other) && transfer.OnlyCase(filepath.Dir(p), filepath.Base(other), filepath.Base(name)) {
		return nil, nil
	}
	return st, err
}

// dropEmpty removes a folder inside a title's and those around it, as long as
// they are empty.
func dropEmpty(title, dir string) {
	r, err := os.OpenRoot(title)
	if err != nil {
		return
	}
	defer r.Close()
	for ; dir != "."; dir = filepath.Dir(dir) {
		if st, err := r.Lstat(dir); err != nil || !st.IsDir() || r.Remove(dir) != nil {
			return
		}
	}
}
