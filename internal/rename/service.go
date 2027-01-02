package rename

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

// Job is the kind of the job that looks at files, renames them or takes that
// back, as its rename's state says.
const Job = "library.rename"

// ErrNotFound: there's no such rename.
var ErrNotFound = errors.New("no such rename")

// State is where a rename is.
type State string

const (
	queued   State = "queued"
	scanning State = "scanning"
	Ready    State = "ready" // the user can look at it
	renaming State = "renaming"
	Done     State = "done"
	undoing  State = "undoing"
	Undone   State = "undone"
	Failed   State = "failed" // it couldn't look at the files
)

// titleState is where one title of a rename is.
type titleState string

const (
	planned    titleState = "planned"
	moving     titleState = "moving"
	titleDone  titleState = "done"
	takingBack titleState = "undoing"
	takenBack  titleState = "undone"
	skipped    titleState = "skipped" // nothing was touched
	stopped    titleState = "stopped" // it has some new names, and some old
)

type renameRow struct {
	bun.BaseModel `bun:"table:renames"`

	ID       uuid.UUID        `bun:"id,pk,type:uuid"`
	Library  metadata.Library `bun:"library"`
	State    State            `bun:"state"`
	Message  string           `bun:"message"`
	Revision string           `bun:"revision"`
	Formats  Settings         `bun:"formats,type:jsonb"`

	// Only for a staged root folder (staging.go).
	RootFolderID *uuid.UUID `bun:"root_folder_id,type:uuid"`
	Names        string     `bun:"names"`
	Stop         bool       `bun:"stop"`
	Follows      *uuid.UUID `bun:"follows,type:uuid"`
}

type titleRow struct {
	bun.BaseModel `bun:"table:rename_titles"`

	ID        uuid.UUID  `bun:"id,pk,type:uuid"`
	RenameID  uuid.UUID  `bun:"rename_id,type:uuid"`
	TitleID   uuid.UUID  `bun:"title_id,type:uuid"`
	Root      string     `bun:"root"`
	Folder    string     `bun:"folder"`
	NewFolder string     `bun:"new_folder"`
	Identity  string     `bun:"identity"`
	State     titleState `bun:"state"`
	Problem   string     `bun:"problem"` // before anything is done, only the folder's
	Seen      string     `bun:"seen"`    // staged titles only, like Needs
	Needs     string     `bun:"needs"`

	Moves []moveRow `bun:"-"`
}

type moveRow struct {
	bun.BaseModel `bun:"table:rename_moves"`

	ID         uuid.UUID `bun:"id,pk,type:uuid"`
	TitleRow   uuid.UUID `bun:"rename_title_id,type:uuid"`
	Was        string    `bun:"was"`  // inside the title's folder
	Path       string    `bun:"path"` // inside the title's folder
	Size       int64     `bun:"size"`
	ModifiedAt time.Time `bun:"modified_at"`
	Problem    string    `bun:"problem"`
	Moved      bool      `bun:"moved"`
}

// Holder keeps imports away from a title's folder; *importer.Service has it.
type Holder interface {
	HoldTitle(ctx context.Context, title uuid.UUID, do func(context.Context, library.Title) error) error
}

// Config is what a Service needs. Renamed may be nil.
type Config struct {
	DB        *db.DB
	Decisions *decision.Service
	Titles    Holder
	// Renamed is told once of each title that got its new names, or its old
	// ones back because the user wanted that, with its folder before and after,
	// which can be the same. What it writes in tx is kept only if the title is
	// done. If it fails, Curator tries again in a minute.
	Renamed func(ctx context.Context, tx bun.Tx, before, after library.Title) error
	Log     *slog.Logger
}

// Service renames.
type Service struct {
	db        *db.DB
	library   *library.Store
	decisions *decision.Service
	titles    Holder
	renamed   func(ctx context.Context, tx bun.Tx, before, after library.Title) error
	log       *slog.Logger
}

// NewService returns a service on cfg.
func NewService(cfg Config) *Service {
	s := &Service{db: cfg.DB, library: library.NewStore(cfg.DB), decisions: cfg.Decisions, titles: cfg.Titles, renamed: cfg.Renamed, log: cfg.Log}
	if s.renamed == nil {
		s.renamed = func(context.Context, bun.Tx, library.Title, library.Title) error { return nil }
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s
}

type payload struct {
	Rename uuid.UUID `json:"rename"`
}

// RegisterJobs adds the job to a runner.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(Job, func(ctx context.Context, job *jobs.Job) error {
		var p payload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		err := s.run(ctx, p.Rename)
		if err == nil || ctx.Err() != nil || job.Attempt < job.MaxAttempts {
			return err
		}
		return errors.Join(err, s.giveUp(ctx, p.Rename, err))
	})
}

// Resume queues what was going on when Curator last stopped, in case its job
// was lost.
func (s *Service) Resume(ctx context.Context) error {
	var open []uuid.UUID
	if err := s.db.Bun.NewRaw("SELECT id FROM renames WHERE state IN ('queued', 'scanning', 'renaming', 'undoing')").Scan(ctx, &open); err != nil {
		return err
	}
	for _, id := range open {
		if err := jobs.EnqueueOnce(ctx, s.db.Bun, Job, payload{id}); err != nil {
			return err
		}
	}
	return nil
}

// giveUp ends a look at the files that keeps failing. What changes names goes
// on until it's done: half of it may be.
func (s *Service) giveUp(ctx context.Context, id uuid.UUID, why error) error {
	res, err := s.db.Bun.ExecContext(ctx, "UPDATE renames SET state = 'failed', message = ?, updated_at = now() WHERE id = ? AND state IN ('queued', 'scanning')",
		"Curator couldn't look at the files: "+why.Error(), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return s.again(ctx, id)
}

// again has another go at a rename in a while.
func (s *Service) again(ctx context.Context, id uuid.UUID) error {
	_, err := jobs.Enqueue(ctx, s.db.Bun, Job, payload{id}, jobs.RunAt(time.Now().Add(time.Minute)))
	return err
}

func busy(err error) error {
	if db.IsUniqueViolation(err) {
		return &decision.Refused{Reason: "Curator is still busy with the names of this library; wait until it's done"}
	}
	return err
}

// Preview starts to look at what the saved formats change in a library. A
// *decision.Refused says why it can't. Nothing on disk is changed.
func (s *Service) Preview(ctx context.Context, lib metadata.Library, formats Settings) (uuid.UUID, error) {
	now, err := ReadSettings(ctx, s.db, lib)
	if err != nil {
		return uuid.Nil, err
	}
	if now != formats {
		return uuid.Nil, &decision.Refused{Reason: "Save the formats first; existing files get names by the saved ones"}
	}
	r := renameRow{ID: db.NewID(), Library: lib, State: queued, Message: "Waiting to start", Formats: formats}
	err = s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Older ones that never changed a name are of no more use.
		if _, err := tx.ExecContext(ctx, "DELETE FROM renames WHERE library = ? AND root_folder_id IS NULL AND state IN ('ready', 'failed')", lib); err != nil {
			return err
		}
		if _, err := tx.NewInsert().Model(&r).Exec(ctx); err != nil {
			return busy(err)
		}
		return jobs.EnqueueOnce(ctx, tx, Job, payload{r.ID})
	})
	if err != nil {
		return uuid.Nil, err
	}
	return r.ID, nil
}

// Apply gives the files the names of a preview that the user looked at, known
// by its revision. A *decision.Refused says why it can't.
func (s *Service) Apply(ctx context.Context, lib metadata.Library, formats Settings, revision string) (uuid.UUID, error) {
	now, err := ReadSettings(ctx, s.db, lib)
	if err != nil {
		return uuid.Nil, err
	}
	stale := &decision.Refused{Reason: "That preview is no longer up to date; preview the existing files again"}
	if now != formats {
		return uuid.Nil, stale
	}
	var id uuid.UUID
	err = s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var r renameRow
		err := tx.NewSelect().Model(&r).Where("library = ? AND root_folder_id IS NULL AND revision = ? AND state = 'ready'", lib, revision).For("UPDATE").Scan(ctx)
		if db.IsNoRows(err) || err == nil && r.Formats != now {
			return stale
		}
		if err != nil {
			return err
		}
		id = r.ID
		return s.start(ctx, tx, r.ID, renaming)
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// Undo gives the files their old names back. A *decision.Refused says why it
// can't.
func (s *Service) Undo(ctx context.Context, lib metadata.Library, id uuid.UUID) error {
	return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		err := tx.NewSelect().Model(&renameRow{}).Where("id = ? AND library = ? AND root_folder_id IS NULL AND state = 'done'", id, lib).For("UPDATE").Scan(ctx)
		if db.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		later, err := tx.NewSelect().Table("renames").Where(`library = ?0 AND id > ?1 AND state = 'done' AND (root_folder_id IS NULL OR EXISTS (
			SELECT 1 FROM rename_titles a JOIN rename_titles b ON b.title_id = a.title_id WHERE a.rename_id = renames.id AND b.rename_id = ?1 AND a.state = 'done'))`, lib, id).Exists(ctx)
		if err != nil {
			return err
		}
		if later {
			return &decision.Refused{Reason: "Undo the later rename of this library first"}
		}
		return s.start(ctx, tx, id, undoing)
	})
}

func (s *Service) start(ctx context.Context, tx bun.Tx, id uuid.UUID, state State) error {
	if _, err := tx.ExecContext(ctx, "UPDATE renames SET state = ?, message = 'Waiting to start', updated_at = now() WHERE id = ?", state, id); err != nil {
		return busy(err)
	}
	// The job that did the last step may not have ended yet, so it doesn't count.
	_, err := jobs.Enqueue(ctx, tx, Job, payload{id})
	return err
}

// Row is a file or folder of a report, below its root folder. Without a
// Problem its name changes.
type Row struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Problem string `json:"problem,omitempty"`
}

// Report is a page of what a rename does.
type Report struct {
	State    State  `json:"state"`
	Message  string `json:"message"`
	Revision string `json:"revision"`
	// Changes and Problems count the rows of all pages, without and with a
	// problem, so that nobody has to load them all to know.
	Changes  int   `json:"changes"`
	Problems int   `json:"problems"`
	Rows     []Row `json:"rows"`
	More     bool  `json:"more"`
}

const pageSize = 100

// Report is what a rename does, from the row at offset on.
func (s *Service) Report(ctx context.Context, lib metadata.Library, id uuid.UUID, offset int) (Report, error) {
	var r renameRow
	err := s.db.Bun.NewSelect().Model(&r).Where("id = ? AND library = ? AND root_folder_id IS NULL", id, lib).Scan(ctx)
	if db.IsNoRows(err) {
		return Report{}, ErrNotFound
	}
	if err != nil {
		return Report{}, err
	}
	out := Report{State: r.State, Message: r.Message, Revision: r.Revision, Rows: []Row{}}
	switch r.State { // for the page, both are what they look like
	case undoing:
		out.State = renaming
	case Undone:
		out.State = Done
	}
	if r.State == queued || r.State == scanning || r.State == renaming || r.State == undoing {
		return out, nil
	}
	var rows []struct {
		Root, Folder, NewFolder, Was, Path, Problem string
	}
	// Files come first and then their folder, which is the order it's done in.
	const all = `(SELECT t.root, t.folder, CASE WHEN t.problem = '' THEN t.new_folder ELSE t.folder END AS new_folder, m.was, m.path,
			CASE WHEN m.problem = '' AND NOT m.moved AND t.state IN ('skipped', 'undone', 'stopped') THEN t.problem ELSE m.problem END AS problem, t.id AS a, m.id AS b
		FROM rename_titles t JOIN rename_moves m ON m.rename_title_id = t.id WHERE t.rename_id = ?0
		UNION ALL SELECT t.root, t.folder, t.new_folder, '', '', t.problem, t.id, NULL
		FROM rename_titles t WHERE t.rename_id = ?0 AND (t.new_folder <> t.folder OR t.problem <> '')) x`
	err = s.db.Bun.NewRaw("SELECT count(*) FILTER (WHERE problem = ''), count(*) FILTER (WHERE problem <> '') FROM "+all, id).Scan(ctx, &out.Changes, &out.Problems)
	if err != nil {
		return Report{}, err
	}
	err = s.db.Bun.NewRaw("SELECT root, folder, new_folder, was, path, problem FROM "+all+" ORDER BY a, b NULLS LAST OFFSET ?1 LIMIT ?2", id, offset, pageSize+1).Scan(ctx, &rows)
	if err != nil {
		return Report{}, err
	}
	for i, x := range rows {
		if i == pageSize {
			out.More = true
			break
		}
		below := func(folder, name string) string {
			rel, err := filepath.Rel(x.Root, filepath.Join(folder, name))
			if err != nil {
				return folder
			}
			return rel
		}
		row := Row{From: below(x.Folder, x.Was), To: below(x.NewFolder, x.Path), Problem: x.Problem}
		if x.Was != "" && x.Path == "" || x.Was == "" && x.Folder == x.NewFolder {
			row.To = row.From
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func (s *Service) say(ctx context.Context, id uuid.UUID, message string) error {
	_, err := s.db.Bun.ExecContext(ctx, "UPDATE renames SET message = ?, updated_at = now() WHERE id = ?", message, id)
	return err
}

func (s *Service) run(ctx context.Context, id uuid.UUID) error {
	// The job of the last step, or one that seemed lost, may still be at it.
	return s.db.Hold(ctx, "curator rename "+id.String(), true, func(ctx context.Context) error {
		var r renameRow
		err := s.db.Bun.NewSelect().Model(&r).Where("id = ?", id).Scan(ctx)
		if db.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		switch r.State {
		case queued, scanning:
			return s.scan(ctx, r)
		case renaming, undoing:
			return s.move(ctx, r)
		}
		return nil
	})
}

// scan writes down what the formats change, for the user to look at.
func (s *Service) scan(ctx context.Context, r renameRow) error {
	if _, err := s.db.Bun.ExecContext(ctx, "UPDATE renames SET state = 'scanning', message = 'Looking at the files', updated_at = now() WHERE id = ?", r.ID); err != nil {
		return err
	}
	if _, err := s.db.Bun.ExecContext(ctx, "DELETE FROM rename_titles WHERE rename_id = ?", r.ID); err != nil {
		return err
	}
	titles, err := s.library.Titles(ctx, r.Library)
	if err != nil {
		return err
	}
	told := time.Now()
	titles = slices.DeleteFunc(titles, func(t library.Title) bool {
		return t.Staged != (r.RootFolderID != nil) || t.Staged && t.RootFolderID != *r.RootFolderID
	})
	for i, t := range titles {
		// A release group that another app took out of the names goes back in.
		// Only the preview looks for it, so that what is applied is as shown.
		notes, err := s.library.RecoverReleaseGroups(ctx, t)
		if err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		for _, n := range notes {
			s.log.Info("a release group wasn't recovered", "title", t.Name, "reason", n)
		}
		row, err := s.look(ctx, t, r)
		if err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
		if row != nil {
			row.RenameID = r.ID
			if err := s.keep(ctx, row); err != nil {
				return err
			}
		}
		if time.Since(told) > time.Second {
			told = time.Now()
			if err := s.say(ctx, r.ID, fmt.Sprintf("Looked at %d of %d titles", i+1, len(titles))); err != nil {
				return err
			}
		}
	}
	return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Two titles can't share a folder. Neither gets it, so that the order
		// doesn't matter.
		if _, err := tx.ExecContext(ctx, `UPDATE rename_titles AS t SET problem = 'Another title would get the folder ' || regexp_replace(new_folder, '^.*/', '') || ' too'
			WHERE rename_id = ?0 AND problem = '' AND new_folder <> folder AND EXISTS (SELECT 1 FROM rename_titles o
				WHERE o.rename_id = ?0 AND o.id <> t.id AND lower(o.new_folder) = lower(t.new_folder))`, r.ID); err != nil {
			return err
		}
		if r.RootFolderID != nil {
			if err := needs(ctx, tx, r.ID); err != nil {
				return err
			}
		}
		revision, rows, err := revise(ctx, tx, r)
		if err != nil {
			return err
		}
		message := "All files and folders have the right names"
		if rows > 0 {
			message = fmt.Sprintf("Looked at %d titles", len(titles))
		}
		_, err = tx.ExecContext(ctx, "UPDATE renames SET state = 'ready', message = ?, revision = ?, updated_at = now() WHERE id = ?", message, revision, r.ID)
		return err
	})
}

// revise sums up everything a preview shows, and counts it.
func revise(ctx context.Context, tx bun.Tx, r renameRow) (string, int, error) {
	var rows []struct {
		Folder, NewFolder, Was, Path, Problem, Own, Seen string
		Size                                             int64
		ModifiedAt                                       time.Time
	}
	if err := tx.NewRaw(`SELECT t.folder, t.new_folder, t.problem AS own, t.seen, coalesce(m.was, '') AS was, coalesce(m.path, '') AS path, coalesce(m.problem, '') AS problem,
			coalesce(m.size, 0) AS size, coalesce(m.modified_at, 'epoch') AS modified_at
		FROM rename_titles t LEFT JOIN rename_moves m ON m.rename_title_id = t.id WHERE t.rename_id = ? ORDER BY t.id, m.id`, r.ID).Scan(ctx, &rows); err != nil {
		return "", 0, err
	}
	sum := sha256.New()
	enc := json.NewEncoder(sum)
	if err := enc.Encode([]any{r.ID, r.Formats}); err != nil {
		return "", 0, err
	}
	for _, x := range rows {
		if err := enc.Encode(x); err != nil {
			return "", 0, err
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), len(rows), nil
}

// keep writes down what is to be done with a title.
func (s *Service) keep(ctx context.Context, row *titleRow) error {
	return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
			return err
		}
		for at := 0; at < len(row.Moves); at += 1000 {
			part := row.Moves[at:min(at+1000, len(row.Moves))]
			if _, err := tx.NewInsert().Model(&part).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}
