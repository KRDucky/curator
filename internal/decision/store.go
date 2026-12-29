package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
)

// Retention is how long an ordinary decision is kept. Grabs and overrides are
// kept for good.
const Retention = 90 * 24 * time.Hour

// JobSweep is the daily cleanup of old decisions.
const JobSweep = "decision.sweep"

// sweepBatch is how many decisions the cleanup deletes at a time, so that it
// never holds many rows for long.
const sweepBatch = 500

// ErrNotFound means there is no such decision, or not any more.
var ErrNotFound = errors.New("no such decision")

// Record is a stored decision.
type Record struct {
	ID uuid.UUID
	// OverrideOf is the decision an Override overrules; zero once that one
	// has been cleaned up.
	OverrideOf uuid.UUID
	Decision
}

type row struct {
	bun.BaseModel `bun:"table:decisions"`

	ID             uuid.UUID       `bun:"id,pk,type:uuid"`
	TitleID        *uuid.UUID      `bun:"title_id,type:uuid"`
	TitleName      string          `bun:"title_name"`
	ReleaseName    string          `bun:"release_name"`
	Verdict        Verdict         `bun:"verdict"`
	Reason         string          `bun:"reason"`
	Score          int             `bun:"score"`
	OverrideReason string          `bun:"override_reason"`
	OverrideOf     *uuid.UUID      `bun:"override_of,type:uuid"`
	DecidedAt      time.Time       `bun:"decided_at"`
	Trace          json.RawMessage `bun:"trace,type:jsonb"`
}

func (r row) record() (Record, error) {
	out := Record{ID: r.ID}
	if r.OverrideOf != nil {
		out.OverrideOf = *r.OverrideOf
	}
	if err := json.Unmarshal(r.Trace, &out.Decision); err != nil {
		return Record{}, fmt.Errorf("decision %s: unreadable trace: %w", r.ID, err)
	}
	return out, nil
}

// Store keeps decisions (table decisions).
type Store struct{ db bun.IDB }

// NewStore returns a store on d.
func NewStore(d *db.DB) *Store { return &Store{db: d.Bun} }

// With returns the store working in idb, for a decision that is stored
// together with what comes of it.
func (s *Store) With(idb bun.IDB) *Store { return &Store{db: idb} }

// Save stores decisions, all or none. One made without a title isn't a
// decision about anything in the library, and is refused.
func (s *Store) Save(ctx context.Context, ds ...Decision) ([]Record, error) {
	return s.save(ctx, uuid.Nil, ds...)
}

func (s *Store) save(ctx context.Context, overrideOf uuid.UUID, ds ...Decision) ([]Record, error) {
	if len(ds) == 0 {
		return nil, nil
	}
	rows, out := make([]row, len(ds)), make([]Record, len(ds))
	for i, d := range ds {
		if err := d.Validate(); err != nil {
			return nil, fmt.Errorf("save decision: %w", err)
		}
		if d.Against != AgainstTitle || d.TitleID == uuid.Nil {
			return nil, errors.New("save decision: only a library was tested, not a title")
		}
		trace, err := json.Marshal(d)
		if err != nil {
			return nil, fmt.Errorf("save decision: %w", err)
		}
		r := row{ID: db.NewID(), TitleID: &d.TitleID, TitleName: d.Title, ReleaseName: d.Release.Name, Verdict: d.Verdict,
			Reason: d.Reason, Score: d.Score, DecidedAt: d.At, Trace: trace}
		if d.Overridden != nil {
			r.OverrideReason = d.Overridden.Reason
		}
		if overrideOf != uuid.Nil {
			r.OverrideOf = &overrideOf
		}
		rows[i], out[i] = r, Record{ID: r.ID, OverrideOf: overrideOf, Decision: d}
	}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for i := 0; i < len(rows); i += sweepBatch {
			part := rows[i:min(i+sweepBatch, len(rows))]
			if _, err := tx.NewInsert().Model(&part).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save decision: %w", err)
	}
	return out, nil
}

// Get returns one decision, or ErrNotFound.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (Record, error) {
	var r row
	if err := s.db.NewSelect().Model(&r).Where("id = ?", id).Scan(ctx); err != nil {
		if db.IsNoRows(err) {
			return Record{}, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return Record{}, fmt.Errorf("read decision: %w", err)
	}
	return r.record()
}

// List returns a title's decisions, newest first, at most limit of them.
// before is the last ID of the previous page; zero starts at the newest.
func (s *Store) List(ctx context.Context, title, before uuid.UUID, limit int) ([]Record, error) {
	var rows []row
	q := s.db.NewSelect().Model(&rows).Where("title_id = ?", title).Order("id DESC").Limit(int64(min(max(limit, 1), 200)))
	if before != uuid.Nil {
		q = q.Where("id < ?", before)
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list decisions: %w", err)
	}
	out := make([]Record, len(rows))
	for i, r := range rows {
		var err error
		if out[i], err = r.record(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Sweep deletes ordinary decisions older than Retention and says how many. It
// may run at any time, again, and several at once: each skips the rows another
// is deleting.
func (s *Store) Sweep(ctx context.Context, now time.Time) (int, error) {
	total := 0
	for {
		res, err := s.db.ExecContext(ctx, `DELETE FROM decisions WHERE id IN (
			SELECT id FROM decisions WHERE verdict NOT IN ('grabbed', 'override') AND decided_at < ?
			ORDER BY decided_at LIMIT ? FOR UPDATE SKIP LOCKED)`, now.Add(-Retention), sweepBatch)
		if err != nil {
			return total, fmt.Errorf("clean up decisions: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("clean up decisions: %w", err)
		}
		if n == 0 {
			return total, nil
		}
		total += int(n)
	}
}

// RegisterJobs registers the cleanup with r.
func (s *Store) RegisterJobs(r *jobs.Runner) {
	r.Register(JobSweep, func(ctx context.Context, job *jobs.Job) error {
		// The next run comes first, so that a failing one doesn't end them.
		now := time.Now()
		if err := jobs.ScheduleNext(ctx, s.db, job, now.Add(23*time.Hour+time.Duration(rand.IntN(120))*time.Minute)); err != nil {
			return err
		}
		_, err := s.Sweep(ctx, now)
		return err
	})
}

// ScheduleJobs queues the cleanup, unless it is already.
func (s *Store) ScheduleJobs(ctx context.Context) error {
	return jobs.EnsureScheduled(ctx, s.db, JobSweep, time.Now())
}
