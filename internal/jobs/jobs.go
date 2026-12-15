// Package jobs is Curator's only way to do background work: a job queue kept
// in the database, so searches and imports survive a restart.
//
// Domain packages enqueue jobs (inside their own transaction when the job
// belongs with a write) and register a Handler per kind with a Runner.
//
// Lifecycle of a row: pending → running (claimed with a lease) → done, or back
// to pending with a backoff and a reason, or failed with a reason once the
// attempts run out. A worker that dies stops renewing its lease; another
// worker reclaims the job when the lease runs out and records why.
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

	"github.com/KRDucky/curator/internal/db"
)

// DefaultMaxAttempts is how many times a job runs before it is marked failed.
const DefaultMaxAttempts = 5

// Job is one claimed job, as a handler sees it.
type Job struct {
	ID          uuid.UUID
	Kind        string
	Payload     json.RawMessage
	Attempt     int // 1 on the first run
	MaxAttempts int
	RunAt       time.Time
	CreatedAt   time.Time
	// LastError is the reason the previous attempt failed, if any.
	LastError string
}

// Decode unmarshals the payload into v.
func (j *Job) Decode(v any) error {
	if err := json.Unmarshal(j.Payload, v); err != nil {
		return fmt.Errorf("job %s (%s): decode payload: %w", j.ID, j.Kind, err)
	}
	return nil
}

// Handler runs one job. Returning nil marks it done. Returning an error
// records err.Error() as the reason and retries with backoff, unless the
// error is Permanent. ctx is cancelled if the lease is lost or shutdown runs
// past its drain timeout; handlers must return promptly when it is.
type Handler func(ctx context.Context, job *Job) error

// Option changes how a job is enqueued.
type Option func(*enqueueOpts)

type enqueueOpts struct {
	runAt       time.Time
	maxAttempts int
}

// RunAt delays a job until t.
func RunAt(t time.Time) Option { return func(o *enqueueOpts) { o.runAt = t } }

// MaxAttempts overrides how many times the job may run (at least 1).
func MaxAttempts(n int) Option { return func(o *enqueueOpts) { o.maxAttempts = n } }

// Enqueue adds a job. Pass a bun.Tx as idb to enqueue atomically with the
// caller's own writes; the job is only visible once that transaction commits.
// payload is marshalled to JSON; nil means {}.
func Enqueue(ctx context.Context, idb bun.IDB, kind string, payload any, opts ...Option) (uuid.UUID, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return uuid.Nil, errors.New("enqueue: job kind is empty")
	}
	o := enqueueOpts{maxAttempts: DefaultMaxAttempts}
	for _, opt := range opts {
		opt(&o)
	}
	if o.maxAttempts < 1 {
		return uuid.Nil, fmt.Errorf("enqueue %s: max attempts must be at least 1, got %d", kind, o.maxAttempts)
	}

	var raw []byte
	switch p := payload.(type) {
	case nil:
		raw = []byte("{}")
	case json.RawMessage:
		raw = p
	default:
		var err error
		if raw, err = json.Marshal(payload); err != nil {
			return uuid.Nil, fmt.Errorf("enqueue %s: encode payload: %w", kind, err)
		}
	}

	id := db.NewID()
	var runAt any = bun.Safe("now()")
	if !o.runAt.IsZero() {
		runAt = o.runAt
	}
	if _, err := idb.NewRaw(`INSERT INTO jobs (id, kind, payload, max_attempts, run_at) VALUES (?, ?, ?::jsonb, ?, ?)`,
		id, kind, string(raw), o.maxAttempts, runAt).Exec(ctx); err != nil {
		return uuid.Nil, fmt.Errorf("enqueue %s: %w", kind, err)
	}
	return id, nil
}

// permanentError marks a failure that retrying can't fix.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps err so the job is marked failed at once, without retries.
// Use it for problems retrying can't fix, such as a payload that doesn't decode.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err was wrapped with Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// Stats summarises the queue for health checks and the System screen.
type Stats struct {
	Pending int // due or scheduled, not yet running
	Due     int // pending and runnable now
	Running int
	Failed  int
	// OldestDue is when the longest-waiting runnable job became due; zero if none.
	OldestDue time.Time
}

// ReadStats counts jobs by state.
func ReadStats(ctx context.Context, idb bun.IDB) (Stats, error) {
	var s struct {
		Pending   int        `bun:"pending"`
		Due       int        `bun:"due"`
		Running   int        `bun:"running"`
		Failed    int        `bun:"failed"`
		OldestDue *time.Time `bun:"oldest_due"`
	}
	err := idb.NewRaw(`SELECT
			count(*) FILTER (WHERE state = 'pending')                     AS pending,
			count(*) FILTER (WHERE state = 'pending' AND run_at <= now()) AS due,
			count(*) FILTER (WHERE state = 'running')                     AS running,
			count(*) FILTER (WHERE state = 'failed')                      AS failed,
			min(run_at) FILTER (WHERE state = 'pending' AND run_at <= now()) AS oldest_due
		FROM jobs`).Scan(ctx, &s)
	if err != nil {
		return Stats{}, fmt.Errorf("read job stats: %w", err)
	}
	out := Stats{Pending: s.Pending, Due: s.Due, Running: s.Running, Failed: s.Failed}
	if s.OldestDue != nil {
		out.OldestDue = *s.OldestDue
	}
	return out, nil
}
