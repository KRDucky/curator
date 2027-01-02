package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// errLeaseLost means the job no longer belongs to this worker: its lease ran
// out and another worker reclaimed it. Whatever this worker found is dropped.
var errLeaseLost = errors.New("lease lost: another worker has reclaimed this job")

// maxReasonLen keeps one runaway error message from bloating the row.
const maxReasonLen = 4000

// claim is the fencing token for every write after a claim: a worker may only
// change the row while it still holds the lease it took, for this attempt.
type claim struct {
	id       uuid.UUID
	workerID string
	attempt  int
}

type jobRow struct {
	ID          uuid.UUID       `bun:"id"`
	Kind        string          `bun:"kind"`
	Payload     json.RawMessage `bun:"payload"`
	Attempts    int             `bun:"attempts"`
	MaxAttempts int             `bun:"max_attempts"`
	RunAt       time.Time       `bun:"run_at"`
	CreatedAt   time.Time       `bun:"created_at"`
	LastError   *string         `bun:"last_error"`
}

// claimNext takes the next runnable job of one of kinds, or returns nil.
// Runnable means pending and due, or running with an expired lease and
// attempts left (its worker died). SKIP LOCKED lets workers claim in parallel
// without waiting on each other or taking the same row.
func claimNext(ctx context.Context, idb bun.IDB, kinds []string, workerID string, lease time.Duration) (*Job, error) {
	var rows []jobRow
	err := idb.NewRaw(`
		WITH next AS (
			SELECT id FROM jobs
			WHERE kind = ANY(?)
			  AND ((state = 'pending' AND run_at <= now())
			    OR (state = 'running' AND lease_until < now() AND attempts < max_attempts))
			ORDER BY run_at, id
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE jobs j SET
			last_error  = CASE WHEN j.state = 'running'
			                   THEN 'attempt ' || j.attempts || ' was interrupted: worker ' || coalesce(j.locked_by, 'unknown')
			                        || ' stopped renewing its lease (Curator stopped or crashed)'
			                   ELSE j.last_error END,
			state       = 'running',
			attempts    = j.attempts + 1,
			locked_by   = ?,
			lease_until = now() + make_interval(secs => ?),
			updated_at  = now()
		FROM next WHERE j.id = next.id
		RETURNING j.id, j.kind, j.payload, j.attempts, j.max_attempts, j.run_at, j.created_at, j.last_error`,
		pgdialect.Array(kinds), workerID, lease.Seconds()).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("claim job: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0].job(), nil
}

func (r jobRow) job() *Job {
	j := &Job{ID: r.ID, Kind: r.Kind, Payload: r.Payload, Attempt: r.Attempts, MaxAttempts: r.MaxAttempts, RunAt: r.RunAt, CreatedAt: r.CreatedAt}
	if r.LastError != nil {
		j.LastError = *r.LastError
	}
	return j
}

// abandoned lists candidates only. Another worker may renew its lease
// between this read and the guarded update in failAbandoned.
func abandoned(ctx context.Context, idb bun.IDB, kinds []string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := idb.NewRaw(`SELECT id FROM jobs WHERE kind = ANY(?) AND state = 'running'
		AND lease_until < now() AND attempts >= max_attempts`, pgdialect.Array(kinds)).Scan(ctx, &ids)
	return ids, err
}

// failAbandoned returns only the job this transaction actually failed.
func failAbandoned(ctx context.Context, tx bun.Tx, id uuid.UUID) (*Job, error) {
	var rows []jobRow
	err := tx.NewRaw(`
		UPDATE jobs SET
			state       = 'failed',
			last_error  = 'attempt ' || attempts || ' of ' || max_attempts || ' was interrupted: worker '
			              || coalesce(locked_by, 'unknown') || ' stopped renewing its lease (Curator stopped or crashed); no attempts left',
			lease_until = NULL,
			finished_at = now(),
			updated_at  = now()
		WHERE id = ? AND state = 'running' AND lease_until < now() AND attempts >= max_attempts
		RETURNING id, kind, payload, attempts, max_attempts, run_at, created_at, last_error`, id).Scan(ctx, &rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0].job(), nil
}

// fenced runs an UPDATE … WHERE <fence> and turns "no row matched" into errLeaseLost.
func fenced(ctx context.Context, idb bun.IDB, c claim, set string, args ...any) error {
	args = append(args, c.id, c.workerID, c.attempt)
	res, err := idb.NewRaw(`UPDATE jobs SET `+set+`, updated_at = now()
		WHERE id = ? AND locked_by = ? AND attempts = ? AND state = 'running'`, args...).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errLeaseLost
	}
	return nil
}

func renewLease(ctx context.Context, idb bun.IDB, c claim, lease time.Duration) error {
	return fenced(ctx, idb, c, `lease_until = now() + make_interval(secs => ?)`, lease.Seconds())
}

func markDone(ctx context.Context, idb bun.IDB, c claim) error {
	return fenced(ctx, idb, c, `state = 'done', lease_until = NULL, finished_at = now()`)
}

func markRetry(ctx context.Context, idb bun.IDB, c claim, reason string, delay time.Duration) error {
	return fenced(ctx, idb, c, `state = 'pending', lease_until = NULL, last_error = ?,
		run_at = now() + make_interval(secs => ?)`, clip(reason), delay.Seconds())
}

func markFailed(ctx context.Context, idb bun.IDB, c claim, reason string) error {
	return fenced(ctx, idb, c, `state = 'failed', lease_until = NULL, last_error = ?, finished_at = now()`, clip(reason))
}

// release hands a job back untouched when shutdown interrupts it: the
// attempt doesn't count, and the job is due again at once.
func release(ctx context.Context, idb bun.IDB, c claim) error {
	return fenced(ctx, idb, c, `state = 'pending', lease_until = NULL, attempts = attempts - 1, run_at = now()`)
}

func clip(s string) string {
	if s == "" {
		return "the job failed without giving a reason"
	}
	if len(s) > maxReasonLen {
		// Cutting mid-rune would leave invalid UTF-8, which PostgreSQL rejects.
		return strings.ToValidUTF8(s[:maxReasonLen], "") + "…"
	}
	return s
}
