package rename

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

// A staged root folder (DESIGN.md "Staging") goes live by a rename of its
// titles. The preview is a rename without names. What the user picks from it
// becomes a rename of its own, so that it can be undone on its own, and the
// rest stays in the preview.

const (
	giveNames = "rename"
	keepNames = "keep"
)

// NotWritable says which folder Curator can't write to, and what to change.
type NotWritable struct{ Problem string }

func (e *NotWritable) Error() string { return e.Problem }

// Writable says why Curator can't write to a folder, or "".
func Writable(dir string) string {
	err := syscall.Access(dir, 0x2|0x1) // W_OK, X_OK
	switch {
	case err == nil:
		return ""
	case errors.Is(err, syscall.EROFS):
		return readOnly(dir)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf("Curator may not write to %s. It runs as user %d and group %d (PUID and PGID); give them write access", dir, os.Getuid(), os.Getgid())
	case errors.Is(err, fs.ErrNotExist):
		return dir + " isn't there; check that its disk is mounted"
	}
	return fmt.Sprintf("Curator can't write to %s: %v", dir, err)
}

func readOnly(dir string) string {
	return dir + " is read-only in the container. In the compose file, remove :ro from its line under volumes, or read_only: true from its mount, and recreate the container. The staged library stays as it is"
}

// Choice is what the user wants to make live.
type Choice struct {
	Root     uuid.UUID
	Revision string
	Names    string // "rename" or "keep"
	All      bool   // every title that is ready
	Titles   []uuid.UUID
}

func (s *Service) stagedRoot(ctx context.Context, d bun.IDB, id uuid.UUID, lock bool) (library.RootFolder, error) {
	var rf library.RootFolder
	q := d.NewSelect().Model(&rf).Where("id = ?", id)
	if lock {
		q = q.For("UPDATE")
	}
	err := q.Scan(ctx)
	if db.IsNoRows(err) {
		return rf, ErrNotFound
	}
	return rf, err
}

// PreviewStaged starts to look at what applying a staged root folder does. A
// *decision.Refused says why it can't.
func (s *Service) PreviewStaged(ctx context.Context, root uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		rf, err := s.stagedRoot(ctx, tx, root, true)
		if err != nil {
			return err
		}
		if !rf.Staged {
			return &decision.Refused{Reason: rf.Path + " is live; there is nothing left to apply"}
		}
		id, err = s.lookAt(ctx, tx, rf, nil)
		return err
	})
	return id, err
}

// lookAt queues a new preview in place of the last.
func (s *Service) lookAt(ctx context.Context, tx bun.Tx, rf library.RootFolder, follows *uuid.UUID) (uuid.UUID, error) {
	formats, err := readSettings(ctx, tx, rf.Library)
	if err != nil {
		return uuid.Nil, err
	}
	if err := dropPreview(ctx, tx, rf.ID); err != nil {
		return uuid.Nil, err
	}
	r := renameRow{ID: db.NewID(), Library: rf.Library, State: queued, Message: "Waiting to start", Formats: formats, RootFolderID: &rf.ID, Follows: follows}
	if _, err := tx.NewInsert().Model(&r).Exec(ctx); err != nil {
		return uuid.Nil, busy(err)
	}
	_, err = jobs.Enqueue(ctx, tx, Job, payload{r.ID})
	return r.ID, err
}

func dropPreview(ctx context.Context, tx bun.Tx, root uuid.UUID) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM renames WHERE root_folder_id = ? AND names = '' AND state IN ('ready', 'failed')", root)
	return err
}

// look plans a title for a rename. A staged one has a row even if its names
// are right, since it has to go live.
func (s *Service) look(ctx context.Context, t library.Title, r renameRow) (*titleRow, error) {
	if r.RootFolderID == nil {
		return s.planTitle(ctx, t, r.Formats)
	}
	// Read first, so that a change meanwhile isn't missed.
	seen, err := s.library.TitleState(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	row, err := s.planTitle(ctx, t, r.Formats)
	if err != nil {
		return nil, err
	}
	if row == nil {
		root, err := s.root(ctx, t)
		if err != nil {
			return nil, err
		}
		row = &titleRow{ID: db.NewID(), TitleID: t.ID, Root: root, Folder: t.Path, NewFolder: t.Path, State: planned}
	}
	row.Seen = seen
	return row, nil
}

// needs marks the titles of a preview that the user should look at.
func needs(ctx context.Context, tx bun.Tx, preview uuid.UUID) error {
	_, err := tx.ExecContext(ctx, `UPDATE rename_titles AS t SET needs = CASE
			WHEN t.problem <> '' THEN t.problem
			WHEN x.files > 0 THEN x.files || CASE WHEN x.files = 1 THEN ' file is' ELSE ' files are' END || ' not matched yet'
			WHEN x.unread > 0 AND x.unread = x.names THEN 'Curator is still reading ' || x.unread || CASE WHEN x.unread = 1 THEN ' file' ELSE ' files' END || '; preview again when that''s done'
			WHEN x.names > 0 THEN x.names || CASE WHEN x.names = 1 THEN ' file' ELSE ' files' END || ' can''t get the new name'
			ELSE '' END
		FROM (SELECT r.id, (SELECT count(*) FROM unmatched u WHERE u.kind = 'file' AND (u.title_id = r.title_id OR starts_with(u.path, r.folder || '/'))) AS files,
				(SELECT count(*) FROM rename_moves m WHERE m.rename_title_id = r.id AND m.problem <> '') AS names,
				(SELECT count(*) FROM rename_moves m JOIN media_files f ON f.path = r.folder || '/' || m.was WHERE m.rename_title_id = r.id AND m.problem = ?1 AND f.probe_needed) AS unread
			FROM rename_titles r WHERE r.rename_id = ?0) x
		WHERE x.id = t.id`, preview, unread)
	return err
}

// ApplyStaged makes titles of a preview live. A *decision.Refused or a
// *NotWritable says why it can't; nothing has begun then.
func (s *Service) ApplyStaged(ctx context.Context, c Choice) (uuid.UUID, error) {
	if c.Names != giveNames && c.Names != keepNames || c.All == (len(c.Titles) > 0) {
		return uuid.Nil, errors.New("apply staged: say which titles, and whether they keep their names")
	}
	id := db.NewID()
	err := s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		stale := &decision.Refused{Reason: "That preview is no longer up to date; look at the staged library again"}
		rf, err := s.stagedRoot(ctx, tx, c.Root, true)
		if err != nil {
			return err
		}
		var p renameRow
		err = tx.NewSelect().Model(&p).Where("root_folder_id = ? AND names = '' AND state = 'ready' AND revision = ?", c.Root, c.Revision).For("UPDATE").Scan(ctx)
		if db.IsNoRows(err) {
			return stale
		}
		if err != nil {
			return err
		}
		now, err := readSettings(ctx, tx, rf.Library)
		if err != nil {
			return err
		}
		if c.Names == giveNames && now != p.Formats {
			return stale
		}
		importing, err := tx.NewSelect().Table("library_imports").Where("finished_at IS NULL").Exists(ctx)
		if err != nil {
			return err
		}
		if importing {
			return &decision.Refused{Reason: "The import is still running; apply the library when it's done"}
		}
		var rows []titleRow
		q := tx.NewSelect().Model(&rows).Where("rename_id = ?", p.ID).Order("id")
		if c.All {
			q = q.Where("needs = '' AND title_id NOT IN (SELECT title_id FROM rename_titles WHERE rename_id = ? AND state IN ('skipped', 'stopped', 'undone') AND problem <> '')", p.Follows)
			if p.Follows == nil {
				q = tx.NewSelect().Model(&rows).Where("rename_id = ? AND needs = ''", p.ID).Order("id")
			}
		} else {
			q = q.Where("title_id IN (?)", bun.List(c.Titles))
		}
		if err := q.Scan(ctx); err != nil {
			return err
		}
		if !c.All && len(rows) != len(slices.Compact(slices.SortedFunc(slices.Values(c.Titles), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }))) {
			return stale
		}
		if len(rows) == 0 {
			left, err := tx.NewSelect().Table("titles").Where("root_folder_id = ? AND staged", c.Root).Exists(ctx)
			if err != nil {
				return err
			}
			if left {
				return &decision.Refused{Reason: "Every title that is left needs you first"}
			}
		}
		if why := Writable(rf.Path); why != "" {
			return &NotWritable{why}
		}
		var ids []uuid.UUID
		for _, r := range rows {
			if ids = append(ids, r.ID); r.Folder == rf.Path {
				continue
			}
			if _, err := os.Lstat(r.Folder); errors.Is(err, fs.ErrNotExist) {
				continue // nothing is there yet, or its row says so
			}
			if why := Writable(r.Folder); why != "" {
				return &NotWritable{why}
			}
		}
		if c.Names != keepNames {
			if why, err := movesWritable(ctx, tx, ids); err != nil {
				return err
			} else if why != "" {
				return &NotWritable{why}
			}
		}
		run := renameRow{ID: id, Library: rf.Library, State: renaming, Message: "Waiting to start", Formats: p.Formats, RootFolderID: &rf.ID, Names: c.Names}
		if _, err := tx.NewInsert().Model(&run).Exec(ctx); err != nil {
			return busy(err)
		}
		if len(ids) > 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE rename_titles SET rename_id = ? WHERE id IN (?)", id, bun.List(ids)); err != nil {
				return err
			}
		}
		if c.Names == keepNames {
			if _, err := tx.ExecContext(ctx, "DELETE FROM rename_moves WHERE rename_title_id IN (SELECT id FROM rename_titles WHERE rename_id = ?)", id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE rename_titles SET new_folder = folder, problem = '' WHERE rename_id = ?", id); err != nil {
				return err
			}
		}
		revision, _, err := revise(ctx, tx, p)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE renames SET revision = ? WHERE id = ?", revision, p.ID); err != nil {
			return err
		}
		if err := library.SettleRoot(ctx, tx, c.Root); err != nil { // an import that brought nothing
			return err
		}
		_, err = jobs.Enqueue(ctx, tx, Job, payload{id})
		return err
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// movesWritable says why Curator can't write to a folder that files are going
// to leave or go into, or "". Folders that aren't there yet are made in others.
func movesWritable(ctx context.Context, tx bun.Tx, rows []uuid.UUID) (string, error) {
	if len(rows) == 0 {
		return "", nil
	}
	var moves []struct{ Folder, Was, Path string }
	err := tx.NewRaw(`SELECT t.folder, m.was, m.path FROM rename_moves m JOIN rename_titles t ON t.id = m.rename_title_id
		WHERE t.id IN (?) AND m.problem = '' ORDER BY m.id`, bun.List(rows)).Scan(ctx, &moves)
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	for _, m := range moves {
		for _, file := range []string{m.Was, m.Path} {
			dir := filepath.Dir(filepath.Join(m.Folder, file))
			if seen[dir] {
				continue
			}
			seen[dir] = true
			if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if why := Writable(dir); why != "" {
				return why, nil
			}
		}
	}
	return "", nil
}

// StopStaged ends an apply before its next title. A *decision.Refused says that
// another one runs by now.
func (s *Service) StopStaged(ctx context.Context, root, run uuid.UUID) error {
	var running uuid.UUID
	err := s.db.Bun.NewRaw("UPDATE renames SET stop = stop OR id = ?0 WHERE root_folder_id = ?1 AND state = 'renaming' RETURNING id", run, root).Scan(ctx, &running)
	switch {
	case db.IsNoRows(err):
		return ErrNotFound
	case err != nil:
		return err
	case running != run:
		return &decision.Refused{Reason: "What you wanted to stop is no longer running, and something else is; look at the staged library again"}
	}
	return nil
}

// UndoStaged stages the titles again that were applied last, under their old
// names. run is the group that the user was shown. A *decision.Refused says why
// it can't.
func (s *Service) UndoStaged(ctx context.Context, root, run uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := s.stagedRoot(ctx, tx, root, true); err != nil {
			return err
		}
		u, err := undoable(ctx, tx, root)
		if err != nil {
			return err
		}
		if u == nil {
			return ErrNotFound
		}
		if u.ID != run {
			return &decision.Refused{Reason: "That is no longer the last group that was applied; look at the staged library again"}
		}
		if u.Problem != "" {
			return &decision.Refused{Reason: u.Problem}
		}
		id = u.ID
		return s.start(ctx, tx, id, undoing)
	})
	return id, err
}

// StagingUndo is the group of titles that can be staged again.
type StagingUndo struct {
	ID      uuid.UUID `json:"id"`
	Titles  int       `json:"titles"`
	Problem string    `json:"problem,omitempty"` // why it can't be undone
}

// undoable finds the last group that is live, and whether anything has
// happened to its titles since.
func undoable(ctx context.Context, d bun.IDB, root uuid.UUID) (*StagingUndo, error) {
	var u StagingUndo
	err := d.NewRaw(`SELECT r.id, count(*) AS titles FROM renames r JOIN rename_titles t ON t.rename_id = r.id
		WHERE r.root_folder_id = ? AND r.names <> '' AND r.state = 'done' AND t.state IN ('done', 'stopped') AND t.live_at IS NOT NULL
		GROUP BY r.id ORDER BY r.id DESC LIMIT 1`, root).Scan(ctx, &u)
	if db.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var changed []string
	err = d.NewRaw(`SELECT l.name FROM rename_titles t JOIN titles l ON l.id = t.title_id WHERE t.rename_id = ? AND t.live_at IS NOT NULL AND (
			EXISTS (SELECT 1 FROM media_files f WHERE f.title_id = t.title_id AND f.added_at > t.live_at)
			OR EXISTS (SELECT 1 FROM recycled_files c WHERE c.title_id = t.title_id AND c.created_at > t.live_at)
			OR EXISTS (SELECT 1 FROM season_merges m WHERE m.title_id = t.title_id AND m.created_at > t.live_at)
			OR EXISTS (SELECT 1 FROM downloads w WHERE w.title_id = t.title_id AND w.state IN ('sending', 'downloading', 'unclear', 'seeding', 'importing', 'blocked'))
			OR EXISTS (SELECT 1 FROM rename_titles o JOIN renames r ON r.id = o.rename_id WHERE o.title_id = t.title_id AND r.id > t.rename_id AND (r.root_folder_id IS NULL OR r.names <> '') AND o.state IN ('done', 'moving', 'undoing', 'stopped')))
		ORDER BY l.sort_name, l.id`, u.ID).Scan(ctx, &changed)
	if err != nil {
		return nil, err
	}
	switch n := len(changed); {
	case n == 1:
		u.Problem = changed[0] + " has got other files or names since it went live, so this can't be undone"
	case n > 1:
		u.Problem = fmt.Sprintf("%s and %d more titles have got other files or names since they went live, so this can't be undone", changed[0], n-1)
	}
	return &u, nil
}

// goLive makes a title of a staged root folder live, or stages it again.
func goLive(ctx context.Context, tx bun.Tx, row *titleRow, staged bool) error {
	var root uuid.UUID
	err := tx.NewRaw("UPDATE titles SET staged = ? WHERE id = ? RETURNING root_folder_id", staged, row.TitleID).Scan(ctx, &root)
	if db.IsNoRows(err) {
		return library.ErrNoTitle
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE rename_titles SET live_at = CASE WHEN ? THEN NULL ELSE clock_timestamp() END WHERE id = ?", staged, row.ID); err != nil {
		return err
	}
	if !staged {
		return library.SettleRoot(ctx, tx, root)
	}
	_, err = tx.ExecContext(ctx, "UPDATE root_folders SET staged = true WHERE id = ?", root)
	return err
}

// lookAgain previews a root folder anew if an apply, or undoing one, left
// titles staged that the last preview doesn't have.
func (s *Service) lookAgain(ctx context.Context, tx bun.Tx, r renameRow) error {
	rf, err := s.stagedRoot(ctx, tx, *r.RootFolderID, true)
	if err != nil {
		return err
	}
	if !rf.Staged {
		return dropPreview(ctx, tx, rf.ID)
	}
	left, err := tx.NewSelect().Table("titles").Where(`root_folder_id = ?0 AND staged AND NOT EXISTS (SELECT 1 FROM rename_titles t JOIN renames p ON p.id = t.rename_id
		WHERE t.title_id = titles.id AND p.root_folder_id = ?0 AND p.names = '' AND p.state = 'ready')`, rf.ID).Exists(ctx)
	if err != nil || !left {
		return err
	}
	_, err = s.lookAt(ctx, tx, rf, &r.ID)
	return err
}

// Staging is a page of a staged library, as it will be.
type Staging struct {
	Root     uuid.UUID        `json:"root"`
	Library  metadata.Library `json:"library"`
	Path     string           `json:"path"`
	State    string           `json:"state"`    // scanning, staged, applying, undoing, stopped, failed or live
	Message  string           `json:"message"`  // of the last step
	Revision string           `json:"revision"` // empty: there's no preview yet
	Counts   StagingCounts    `json:"counts"`
	Job      *StagingJob      `json:"job"`
	Undo     *StagingUndo     `json:"undo"`
	Rows     []StagedRow      `json:"rows"`
	More     bool             `json:"more"`
}

// StagingCounts count titles, except Renames (names that change) and Unread
// (files whose media details aren't known yet).
type StagingCounts struct {
	Titles  int `json:"titles"`
	Live    int `json:"live"`
	Ready   int `json:"ready"`   // "all" applies them
	Needs   int `json:"needs"`   // only if they are picked
	Skipped int `json:"skipped"` // the last apply left them; only if they are picked
	Renames int `json:"renames"`
	Unread  int `json:"unread"`
}

// StagingJob is what is going on.
type StagingJob struct {
	ID        uuid.UUID `json:"id"`
	Completed int       `json:"completed"`
	Total     int       `json:"total"`
	Title     string    `json:"title"` // the one in hand
	Message   string    `json:"message"`
}

// StagedRow is a title. Its folders are below the root folder.
type StagedRow struct {
	Title uuid.UUID `json:"title"`
	Name  string    `json:"name"`
	Year  int       `json:"year"`
	ID    struct {
		Provider metadata.Provider `json:"provider"`
		Value    string            `json:"value"`
	} `json:"id"`
	State     string       `json:"state"` // needs, skipped, applying, ready or live
	Problem   string       `json:"problem,omitempty"`
	Folder    string       `json:"folder"`
	NewFolder string       `json:"newFolder"`
	Files     []StagedFile `json:"files"`
	FilesMore bool         `json:"filesMore"`
}

// StagedFile is a file whose name changes, or can't. Its paths are below the
// title's folder.
type StagedFile struct {
	Path    string `json:"path"`
	NewPath string `json:"newPath"`
	Problem string `json:"problem,omitempty"`
}

const (
	stagedPage = 50
	filesShown = 20
	filesPage  = 200
)

// Staging shows a root folder from the title at offset on: "needs" those that
// need the user, "changes" those that get new names, or "all".
func (s *Service) Staging(ctx context.Context, root uuid.UUID, show string, offset int) (Staging, error) {
	var out Staging
	// All of it from one moment.
	err := s.db.Bun.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error {
		rf, err := s.stagedRoot(ctx, tx, root, false)
		if err != nil {
			return err
		}
		out = Staging{Root: rf.ID, Library: rf.Library, Path: rf.Path, State: "live", Rows: []StagedRow{}}
		var preview, last renameRow
		err = tx.NewSelect().Model(&preview).Where("root_folder_id = ? AND names = ''", root).Order("id DESC").Limit(1).Scan(ctx)
		if err != nil && !db.IsNoRows(err) {
			return err
		}
		err = tx.NewSelect().Model(&last).Where("root_folder_id = ? AND names <> ''", root).Order("updated_at DESC", "id DESC").Limit(1).Scan(ctx)
		if err != nil && !db.IsNoRows(err) {
			return err
		}
		out.Message = last.Message
		if rf.Staged {
			out.State = "staged"
			if last.Stop && last.State == Done {
				out.State = "stopped"
			}
			if preview.ID != uuid.Nil && preview.Follows == nil {
				out.State, out.Message = "staged", preview.Message
			}
		}
		busy := uuid.Nil
		switch {
		case last.State == renaming:
			out.State, out.Message, busy = "applying", last.Message, last.ID
		case last.State == undoing:
			out.State, out.Message, busy = "undoing", last.Message, last.ID
		case preview.State == queued, preview.State == scanning:
			out.State, out.Message, busy = "scanning", preview.Message, preview.ID
		case preview.State == Failed:
			out.State, out.Message = "failed", preview.Message
		case preview.State == Ready:
			out.Revision = preview.Revision
		}
		if busy != uuid.Nil {
			out.Job = &StagingJob{ID: busy, Message: out.Message}
			if out.State == "scanning" {
				err = tx.NewRaw(`SELECT (SELECT count(*) FROM rename_titles WHERE rename_id = ?0) AS completed,
					(SELECT count(*) FROM titles WHERE root_folder_id = ?1 AND staged) AS total`, busy, root).Scan(ctx, out.Job)
			} else {
				open := []titleState{planned, moving, takingBack}
				if out.State == "undoing" {
					open = []titleState{titleDone, takingBack}
				}
				err = tx.NewRaw(`SELECT count(*) FILTER (WHERE t.state NOT IN (?1)) AS completed, count(*) AS total,
						coalesce(min(l.name) FILTER (WHERE t.state IN ('moving', 'undoing')), '') AS title
					FROM rename_titles t JOIN titles l ON l.id = t.title_id WHERE t.rename_id = ?0`, busy, bun.List(open)).Scan(ctx, out.Job)
			}
			if err != nil {
				return err
			}
		}
		if out.Job == nil {
			if out.Undo, err = undoable(ctx, tx, root); err != nil {
				return err
			}
		}

		// A title is in the preview, or in the group it was applied with.
		shown := preview.ID
		if preview.State != Ready {
			shown = uuid.Nil
		}
		const all = `(SELECT DISTINCT ON (l.id) t.id, l.id AS title, l.name, coalesce(l.year, 0) AS year, l.sort_name, l.source_provider, l.source_id, t.folder, t.new_folder,
				CASE WHEN NOT l.staged THEN 'live' WHEN r.id = ?1 AND r.state = 'renaming' THEN 'applying'
					WHEN k.id IS NOT NULL OR r.id <> ?0 THEN 'skipped' WHEN t.needs <> '' THEN 'needs' ELSE 'ready' END AS state,
				CASE WHEN NOT l.staged THEN t.problem WHEN k.id IS NOT NULL THEN k.problem WHEN r.id <> ?0 THEN t.problem ELSE t.needs END AS problem
			FROM titles l JOIN rename_titles t ON t.title_id = l.id JOIN renames r ON r.id = t.rename_id
			LEFT JOIN rename_titles k ON r.id = ?0 AND k.rename_id = r.follows AND k.title_id = l.id AND k.problem <> '' AND k.state IN ('skipped', 'stopped', 'undone')
			WHERE l.root_folder_id = ?2 AND r.root_folder_id = ?2 AND (r.id = ?0 OR r.names <> '')
			ORDER BY l.id, (r.id = ?0) DESC, r.id DESC) x`
		err = tx.NewRaw(`SELECT (SELECT count(*) FROM titles WHERE root_folder_id = ?2) AS titles,
				(SELECT count(*) FROM titles WHERE root_folder_id = ?2 AND NOT staged) AS live,
				count(*) FILTER (WHERE state = 'ready') AS ready, count(*) FILTER (WHERE state = 'needs') AS needs, count(*) FILTER (WHERE state = 'skipped') AS skipped,
				coalesce(sum((SELECT count(*) FROM rename_moves m WHERE m.rename_title_id = x.id AND m.problem = '')) FILTER (WHERE state <> 'live'), 0) AS renames,
				(SELECT count(*) FROM media_files f JOIN titles l ON l.id = f.title_id WHERE l.root_folder_id = ?2 AND l.staged AND f.probe_needed AND f.missing_since IS NULL) AS unread
			FROM `+all, shown, last.ID, root).Scan(ctx, &out.Counts)
		if err != nil {
			return err
		}
		where := "true"
		switch show {
		case "needs":
			where = "state IN ('needs', 'skipped')"
		case "changes":
			where = "folder <> new_folder OR EXISTS (SELECT 1 FROM rename_moves m WHERE m.rename_title_id = x.id AND m.problem = '')"
		}
		var rows []struct {
			ID, Title                         uuid.UUID
			Name, SortName, SourceID          string
			SourceProvider                    metadata.Provider
			Year                              int
			Folder, NewFolder, State, Problem string
		}
		if err := tx.NewRaw("SELECT * FROM "+all+" WHERE "+where+` ORDER BY array_position(ARRAY['skipped', 'needs', 'applying', 'ready', 'live'], state), sort_name, title OFFSET ?3 LIMIT ?4`,
			shown, last.ID, root, offset, stagedPage+1).Scan(ctx, &rows); err != nil {
			return err
		}
		for i, x := range rows {
			if i == stagedPage {
				out.More = true
				break
			}
			row := StagedRow{Title: x.Title, Name: x.Name, Year: x.Year, State: x.State, Problem: x.Problem, Folder: below(rf.Path, x.Folder), NewFolder: below(rf.Path, x.NewFolder)}
			row.ID.Provider, row.ID.Value = x.SourceProvider, x.SourceID
			if row.Files, row.FilesMore, err = stagedFiles(ctx, tx, x.ID, 0, filesShown); err != nil {
				return err
			}
			out.Rows = append(out.Rows, row)
		}
		return nil
	})
	return out, err
}

func below(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}

func stagedFiles(ctx context.Context, d bun.IDB, row uuid.UUID, offset, limit int) ([]StagedFile, bool, error) {
	out := []StagedFile{}
	err := d.NewRaw("SELECT was AS path, CASE WHEN problem = '' THEN path ELSE was END AS new_path, problem FROM rename_moves WHERE rename_title_id = ? ORDER BY id OFFSET ? LIMIT ?",
		row, offset, limit+1).Scan(ctx, &out)
	if err != nil || len(out) <= limit {
		return out, false, err
	}
	return out[:limit], true, nil
}

// StagedFiles are a title's files in the preview from offset on, for a row
// that has more of them than it shows.
func (s *Service) StagedFiles(ctx context.Context, root, title uuid.UUID, offset int) ([]StagedFile, bool, error) {
	var row uuid.UUID
	err := s.db.Bun.NewRaw(`SELECT t.id FROM rename_titles t JOIN renames r ON r.id = t.rename_id WHERE r.root_folder_id = ? AND t.title_id = ?
		AND (r.names <> '' OR r.state = 'ready') ORDER BY r.names = '' DESC, r.id DESC LIMIT 1`, root, title).Scan(ctx, &row)
	if db.IsNoRows(err) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, err
	}
	return stagedFiles(ctx, s.db.Bun, row, offset, filesPage)
}
