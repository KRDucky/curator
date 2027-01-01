package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// Recurring work (daily downloads, refreshes) is a job that schedules its
// own next run. EnsureScheduled is the startup half: it adds the first run
// unless one is already queued or running. ScheduleNext is the handler
// half: called at the start of a run, it queues the next one, so a run that
// fails or crashes still leaves its successor in the queue.

// EnsureScheduled enqueues a job of kind to run at runAt (payload {}),
// unless a pending or running job of that kind already exists. Calls for
// one kind are serialised with a transaction-scoped advisory lock, so
// several Curator processes starting at once add one job between them.
func EnsureScheduled(ctx context.Context, idb bun.IDB, kind string, runAt time.Time) error {
	_, err := ensure(ctx, idb, kind, runAt, uuid.Nil)
	return err
}

// ScheduleNext is EnsureScheduled for a running recurring job: it queues
// the next run of job's kind at runAt, unless one is waiting already, such as
// after a retry of the same run. Another run that is still going doesn't
// count: it queued its next one when it started, and that is this one.
func ScheduleNext(ctx context.Context, idb bun.IDB, job *Job, runAt time.Time) error {
	_, err := ensure(ctx, idb, job.Kind, runAt, job.ID)
	return err
}

// scheduleLockBase keeps these advisory lock keys apart from other users'.
const scheduleLockBase = "curator jobs.schedule "

func scheduleLock(kind string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(scheduleLockBase + kind))
	return int64(h.Sum64())
}

func ensure(ctx context.Context, idb bun.IDB, kind string, runAt time.Time, self uuid.UUID) (bool, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return false, errors.New("schedule: job kind is empty")
	}
	if runAt.IsZero() {
		return false, fmt.Errorf("schedule %s: no run time", kind)
	}
	added := false
	err := idb.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", scheduleLock(kind)); err != nil {
			return err
		}
		q := tx.NewSelect().Table("jobs").Where("kind = ? AND id <> ?", kind, self)
		if self == uuid.Nil {
			q = q.Where("state IN ('pending', 'running')")
		} else {
			q = q.Where("state = 'pending'")
		}
		exists, err := q.Exists(ctx)
		if err != nil || exists {
			return err
		}
		if _, err := Enqueue(ctx, tx, kind, nil, RunAt(runAt)); err != nil {
			return err
		}
		added = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("schedule %s: %w", kind, err)
	}
	return added, nil
}

// EnqueueOnce enqueues a job unless a pending or running one of its kind has
// the same payload.
func EnqueueOnce(ctx context.Context, idb bun.IDB, kind string, payload any, opts ...Option) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("enqueue %s: encode payload: %w", kind, err)
	}
	return idb.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", scheduleLock(kind)); err != nil {
			return fmt.Errorf("enqueue %s: %w", kind, err)
		}
		exists, err := tx.NewSelect().Table("jobs").
			Where("kind = ? AND state IN ('pending', 'running') AND payload = ?::jsonb", kind, string(raw)).Exists(ctx)
		if err != nil {
			return fmt.Errorf("enqueue %s: %w", kind, err)
		}
		if exists {
			return nil
		}
		_, err = Enqueue(ctx, tx, kind, json.RawMessage(raw), opts...)
		return err
	})
}
