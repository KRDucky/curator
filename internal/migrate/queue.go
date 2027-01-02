package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/secrets"
)

const ImportJob = "library.import"

var ErrBusy = errors.New("an import is already running")

type Queue struct {
	DB      *db.DB
	Keys    *secrets.Store
	Library *library.Service
	Meta    library.Metadata
}

// Start saves the source separately from the encrypted key. The only job
// parameter is its own ID, so inspection of the queue never reveals a key.
func (q Queue) Start(ctx context.Context, b Batch, key string) (uuid.UUID, error) {
	rev, shown, err := b.revision()
	if err != nil {
		return uuid.Nil, err
	}
	raw, err := json.Marshal(b.Source)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = q.DB.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var e error
		id, e = jobs.Enqueue(ctx, tx, ImportJob, nil)
		if e != nil {
			return e
		}
		res, e := tx.ExecContext(ctx, `INSERT INTO library_imports(id,source,revision,total) VALUES (?,?::jsonb,?,?) ON CONFLICT DO NOTHING`, id, string(raw), rev, len(b.Entries))
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil {
			return e
		} else if n == 0 {
			return ErrBusy
		}
		if e := savePreview(ctx, tx, rev, shown); e != nil {
			return e
		}
		return q.Keys.With(tx).Set(ctx, secrets.MigrationKey(id), key)
	})
	return id, err
}

type Progress struct {
	ID      uuid.UUID
	App     string
	Total   int
	Done    bool
	Problem string
	Summary *Summary
	Rows    []json.RawMessage
	// StagedRoots are the root folders with titles of this import that the
	// user hasn't applied yet.
	StagedRoots []uuid.UUID `json:"stagedRoots"`
}

// Progress returns at most one page. A nil ID selects the newest report.
func (q Queue) Progress(ctx context.Context, id uuid.UUID, offset int) (Progress, error) {
	var p Progress
	err := q.DB.Bun.NewRaw(`SELECT id,source->>'App' AS app,total,finished_at IS NOT NULL AS done,problem,summary FROM library_imports WHERE (?::uuid IS NULL OR id=?) ORDER BY id DESC LIMIT 1`, uuid.NullUUID{UUID: id, Valid: id != uuid.Nil}, id).Scan(ctx, &p)
	if errors.Is(err, sql.ErrNoRows) {
		return Progress{}, nil
	}
	if err != nil {
		return p, err
	}
	p.StagedRoots = []uuid.UUID{}
	if err := q.DB.Bun.NewRaw(`SELECT DISTINCT t.root_folder_id FROM library_import_rows r JOIN titles t ON t.id::text = r.outcome->>'TitleID' WHERE r.run_id = ? AND t.staged ORDER BY 1`, p.ID).Scan(ctx, &p.StagedRoots); err != nil {
		return p, err
	}
	var rows []struct{ Outcome json.RawMessage }
	err = q.DB.Bun.NewRaw(`SELECT outcome FROM library_import_rows WHERE run_id=? AND position>=? ORDER BY position LIMIT 250`, p.ID, offset).Scan(ctx, &rows)
	for _, r := range rows {
		p.Rows = append(p.Rows, r.Outcome)
	}
	return p, err
}

func (q Queue) Handle(ctx context.Context, j *jobs.Job) error {
	var run struct {
		Source   Source
		Revision string
	}
	err := q.DB.Bun.NewRaw("SELECT source, revision FROM library_imports WHERE id=? AND finished_at IS NULL", j.ID).Scan(ctx, &run)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	key, _, err := q.Keys.Get(ctx, secrets.MigrationKey(j.ID))
	if err != nil {
		return errors.New("cannot load import credentials")
	}
	b, err := Prepare(ctx, run.Source, key)
	if err != nil {
		if j.Attempt < j.MaxAttempts {
			return errors.New("cannot read source inventory")
		}
		return q.finish(ctx, j.ID, Summary{}, "Cannot read the source. Check the connection and key.")
	}
	changed, err := q.Changed(ctx, run.Revision, b)
	if err != nil {
		return err
	}
	if changed != "" {
		return q.finish(ctx, j.ID, Summary{}, changed)
	}
	var previous []struct{ Outcome Outcome }
	if err := q.DB.Bun.NewRaw("SELECT outcome FROM library_import_rows WHERE run_id=? ORDER BY position", j.ID).Scan(ctx, &previous); err != nil {
		return err
	}
	var saved []Outcome
	for _, p := range previous {
		saved = append(saved, p.Outcome)
	}
	pos := len(saved)
	summary, err := b.resume(ctx, key, q.DB, q.Library, q.Meta, saved, func(out Outcome) error {
		raw, e := json.Marshal(out)
		if e != nil {
			return e
		}
		_, e = q.DB.Bun.ExecContext(ctx, "INSERT INTO library_import_rows(run_id,position,outcome) VALUES (?,?,?::jsonb)", j.ID, pos, string(raw))
		if e == nil {
			pos++
		}
		return e
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		var conflict *Conflict
		if errors.As(err, &conflict) {
			return q.finish(ctx, j.ID, summary, conflict.Reason)
		}
		if j.Attempt < j.MaxAttempts {
			return errors.New("import interrupted, retrying from saved progress")
		}
		reason := "Import interrupted. Check your profiles and preview again."
		if pos == len(b.Entries) && run.Source.ImportHistory {
			reason = "History import interrupted. Retry during a quiet period."
		}
		return q.finish(ctx, j.ID, summary, reason)
	}
	return q.finish(ctx, j.ID, summary, "")
}

func (q Queue) finish(ctx context.Context, id uuid.UUID, s Summary, problem string) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return q.DB.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE library_imports SET summary=?::jsonb,problem=?,finished_at=now() WHERE id=? AND finished_at IS NULL", string(raw), problem, id); err != nil {
			return err
		}
		return q.Keys.With(tx).Delete(ctx, secrets.MigrationKey(id))
	})
}

// RunInfo holds the non-secret inputs to a previous import. Source API
// credentials are never part of Source and must be supplied again.
type RunInfo struct {
	ID        uuid.UUID
	Source    Source
	CreatedAt time.Time
	Total     int
	Done      bool
}

func (q Queue) Runs(ctx context.Context, offset int) ([]RunInfo, error) {
	var rows []RunInfo
	err := q.DB.Bun.NewRaw("SELECT id,source,created_at,total,finished_at IS NOT NULL AS done FROM library_imports ORDER BY created_at DESC,id DESC LIMIT 25 OFFSET ?", offset).Scan(ctx, &rows)
	return rows, err
}
