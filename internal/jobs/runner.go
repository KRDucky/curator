package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// Config tunes a Runner. Zero values take the defaults.
type Config struct {
	Workers int // jobs run at once; default 4
	// Lease is how long a claim lasts without a heartbeat; default 1 minute.
	// A crashed worker's job is picked up again after about this long.
	Lease time.Duration
	// Heartbeat is how often a running job's lease is renewed; default Lease/3.
	Heartbeat time.Duration
	// Poll is how long an idle worker waits before looking again; default 1s.
	Poll time.Duration
	// DrainTimeout is how long shutdown lets running jobs finish before
	// cancelling them and handing them back; default 30s.
	DrainTimeout time.Duration
	// WorkerID names this process in locked_by; default host-pid-random.
	WorkerID string
	// Backoff is the delay before retry number attempt (1 after the first
	// failure); default 30s doubling per attempt, capped at 1h, ±20% jitter.
	Backoff func(attempt int) time.Duration
}

func (c *Config) setDefaults() {
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.Lease <= 0 {
		c.Lease = time.Minute
	}
	if c.Heartbeat <= 0 || c.Heartbeat >= c.Lease {
		c.Heartbeat = c.Lease / 3
	}
	if c.Poll <= 0 {
		c.Poll = time.Second
	}
	if c.DrainTimeout <= 0 {
		c.DrainTimeout = 30 * time.Second
	}
	if c.WorkerID == "" {
		host, _ := os.Hostname()
		c.WorkerID = fmt.Sprintf("%s-%d-%04x", host, os.Getpid(), rand.IntN(1<<16))
	}
	if c.Backoff == nil {
		c.Backoff = DefaultBackoff
	}
}

// DefaultBackoff waits 30s, 1m, 2m, 4m … up to 1h, with ±20% jitter so jobs
// that failed together don't all retry in the same second.
func DefaultBackoff(attempt int) time.Duration {
	d := 30 * time.Second << min(max(attempt-1, 0), 7)
	d = min(d, time.Hour)
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// Interrupted releases work left behind when the last attempt panics or
// loses its worker. It runs in the transaction marking the job failed.
type Interrupted func(context.Context, bun.Tx, *Job) error

func (cleanup Interrupted) call(ctx context.Context, tx bun.Tx, job *Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("cleanup for %s panicked: %v", job.Kind, p)
		}
	}()
	return cleanup(ctx, tx, job)
}

type registration struct {
	run         Handler
	interrupted Interrupted
}

// Runner claims and runs jobs for the kinds registered with it.
type Runner struct {
	db  *db.DB
	log *slog.Logger
	cfg Config

	mu       sync.Mutex // guards handlers and started
	handlers map[string]registration
	started  bool
}

// NewRunner returns a Runner; register handlers before calling Run.
func NewRunner(d *db.DB, log *slog.Logger, cfg Config) *Runner {
	cfg.setDefaults()
	return &Runner{db: d, log: log.With("component", "jobs"), cfg: cfg, handlers: map[string]registration{}}
}

// Register sets the handler for kind. It panics on a duplicate kind or after
// Run has started: both are programming errors found at startup.
func (r *Runner) Register(kind string, h Handler) {
	r.RegisterWithCleanup(kind, h, nil)
}

// RegisterWithCleanup is Register with cleanup for an interrupted last attempt.
// Ordinary errors, retries and shutdown still follow the handler's usual path.
func (r *Runner) RegisterWithCleanup(kind string, h Handler, interrupted Interrupted) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		panic("jobs: Register(" + kind + ") after Run")
	}
	if _, dup := r.handlers[kind]; dup {
		panic("jobs: duplicate handler for " + kind)
	}
	r.handlers[kind] = registration{h, interrupted}
}

// Run works the queue until ctx is cancelled, then drains: it stops claiming,
// lets running jobs finish for up to DrainTimeout, cancels the rest and hands
// them back as pending. It returns once every worker has stopped.
//
// Only registered kinds are claimed; jobs of other kinds stay pending, so a
// job a newer Curator enqueued is never failed by an older one.
func (r *Runner) Run(ctx context.Context) error {
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return errors.New("jobs: Run called twice")
	}
	r.started = true
	kinds := make([]string, 0, len(r.handlers))
	for k := range r.handlers {
		kinds = append(kinds, k)
	}
	r.mu.Unlock()
	slices.Sort(kinds)

	if len(kinds) == 0 {
		r.log.Info("no job kinds registered; queue idle")
		<-ctx.Done()
		return nil
	}
	r.log.Info("job runner started", "worker", r.cfg.WorkerID, "workers", r.cfg.Workers, "kinds", kinds)

	// Handlers run under hctx, not ctx: shutdown first stops claiming, and
	// only cancels running handlers once the drain timeout has passed.
	hctx, hcancel := context.WithCancel(context.WithoutCancel(ctx))
	defer hcancel()
	drainDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			t := time.NewTimer(r.cfg.DrainTimeout)
			defer t.Stop()
			select {
			case <-t.C:
				r.log.Warn("drain timeout reached; cancelling running jobs", "timeout", r.cfg.DrainTimeout)
				hcancel()
			case <-drainDone:
			}
		case <-drainDone:
		}
	}()

	var wg sync.WaitGroup
	for i := range r.cfg.Workers {
		workerID := fmt.Sprintf("%s/%d", r.cfg.WorkerID, i)
		wg.Go(func() { r.work(ctx, hctx, workerID, kinds) })
	}
	wg.Go(func() { r.reapLoop(ctx, kinds) })
	wg.Wait()
	close(drainDone)
	r.log.Info("job runner stopped")
	return nil
}

func (r *Runner) handler(kind string) registration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.handlers[kind]
}

// work is one worker: claim, run, record, repeat, until ctx ends.
func (r *Runner) work(ctx, hctx context.Context, workerID string, kinds []string) {
	idle := time.NewTimer(0)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-idle.C:
		}
		job, err := claimNext(ctx, r.db.Bun, kinds, workerID, r.cfg.Lease)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				r.log.Error("claim failed", "worker", workerID, "error", err)
			}
			idle.Reset(r.cfg.Poll)
		case job == nil:
			idle.Reset(r.cfg.Poll)
		default:
			r.execute(hctx, workerID, job)
			idle.Reset(0) // there may be more; look again straight away
		}
	}
}

// execute runs one claimed job with a heartbeat and records the outcome.
func (r *Runner) execute(hctx context.Context, workerID string, job *Job) {
	c := claim{id: job.ID, workerID: workerID, attempt: job.Attempt}
	log := r.log.With("job", job.ID, "kind", job.Kind, "attempt", job.Attempt, "worker", workerID)
	if job.LastError != "" && job.Attempt > 1 {
		log = log.With("previous_error", job.LastError)
	}
	log.Debug("job started")

	jctx, jcancel := context.WithCancelCause(hctx)
	defer jcancel(nil)

	// Heartbeat: renew the lease until the handler returns. If the row is no
	// longer ours, cancel the handler; its result would be thrown away.
	stopBeat := make(chan struct{})
	var beat sync.WaitGroup
	beat.Go(func() {
		t := time.NewTicker(r.cfg.Heartbeat)
		defer t.Stop()
		for {
			select {
			case <-stopBeat:
				return
			case <-t.C:
				err := renewLease(jctx, r.db.Bun, c, r.cfg.Lease)
				if errors.Is(err, errLeaseLost) {
					log.Warn("lease lost while running; cancelling the job here")
					jcancel(errLeaseLost)
					return
				}
				if err != nil && jctx.Err() == nil {
					log.Warn("lease renewal failed; will retry", "error", err)
				}
			}
		}
	})

	start := time.Now()
	cleanup, runErr := r.call(jctx, job)
	close(stopBeat)
	beat.Wait()

	// Record the outcome with a fresh context: shutdown may have cancelled
	// hctx, but the result still has to be written.
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(hctx), 10*time.Second)
	defer wcancel()
	elapsed := time.Since(start).Round(time.Millisecond)

	var err error
	switch {
	case errors.Is(context.Cause(jctx), errLeaseLost):
		return // another worker owns the job now
	case runErr == nil:
		err = markDone(wctx, r.db.Bun, c)
		if err == nil {
			log.Info("job done", "took", elapsed)
		}
	case hctx.Err() != nil && !IsPermanent(runErr):
		// Shutdown cancelled the job; it didn't fail, so hand it back. A
		// Permanent error is the handler's own verdict and is kept below:
		// running it again would only fail the same way.
		err = release(wctx, r.db.Bun, c)
		if err == nil {
			log.Info("job interrupted by shutdown; returned to the queue", "took", elapsed)
		}
	case IsPermanent(runErr) || job.Attempt >= job.MaxAttempts:
		reason := runErr.Error()
		if !IsPermanent(runErr) && job.MaxAttempts > 1 {
			reason = fmt.Sprintf("failed after %d attempts; last error: %s", job.Attempt, reason)
		}
		if cleanup != nil {
			err = r.db.Bun.RunInTx(wctx, nil, func(ctx context.Context, tx bun.Tx) error {
				if err := markFailed(ctx, tx, c, reason); err != nil {
					return err // a stale worker must not release another worker's work
				}
				return cleanup.call(ctx, tx, job)
			})
		} else {
			err = markFailed(wctx, r.db.Bun, c, reason)
		}
		if err == nil {
			log.Error("job failed", "reason", reason, "took", elapsed)
		}
	default:
		delay := r.cfg.Backoff(job.Attempt)
		err = markRetry(wctx, r.db.Bun, c, runErr.Error(), delay)
		if err == nil {
			log.Warn("job will retry", "error", runErr, "in", delay.Round(time.Second), "took", elapsed)
		}
	}
	if errors.Is(err, errLeaseLost) {
		log.Warn("lease lost before the result was saved; another worker will run it again")
	} else if err != nil {
		log.Error("could not record the job result; it will be retried when its lease runs out", "error", err)
	}
}

// call turns a panic into a retryable failure. Only a panic bypasses the
// handler's own cleanup, and execute decides whether any retries remain.
func (r *Runner) call(ctx context.Context, job *Job) (cleanup Interrupted, err error) {
	h := r.handler(job.Kind)
	if h.run == nil { // claimNext only returns registered kinds
		return nil, Permanent(fmt.Errorf("no handler is registered for job kind %q", job.Kind))
	}
	defer func() {
		if p := recover(); p != nil {
			r.log.Error("job handler panicked", "job", job.ID, "kind", job.Kind, "panic", p, "stack", string(debug.Stack()))
			err = fmt.Errorf("the %s handler crashed: %v", job.Kind, p)
			cleanup = h.interrupted
		}
	}()
	return nil, h.run(ctx, job)
}

// Fail each job and release its work together. A cleanup error leaves that
// lease visible for the next pass without holding up unrelated jobs.
func (r *Runner) reap(ctx context.Context, kinds []string) (int, error) {
	ids, err := abandoned(ctx, r.db.Bun, kinds)
	if err != nil {
		return 0, err
	}
	var n int
	var failures []error
	for _, id := range ids {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		var job *Job
		err := r.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			var err error
			job, err = failAbandoned(ctx, tx, id)
			if err != nil || job == nil {
				return err
			}
			if cleanup := r.handler(job.Kind).interrupted; cleanup != nil {
				return cleanup.call(ctx, tx, job)
			}
			return nil
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("fail abandoned job %s: %w", id, err))
		} else if job != nil {
			n++
		}
	}
	return n, errors.Join(failures...)
}

// reapLoop fails jobs whose worker died during their last allowed attempt.
func (r *Runner) reapLoop(ctx context.Context, kinds []string) {
	t := time.NewTicker(max(r.cfg.Lease/2, r.cfg.Poll))
	defer t.Stop()
	for {
		n, err := r.reap(ctx, kinds)
		if err != nil && ctx.Err() == nil {
			r.log.Error("checking for abandoned jobs failed", "error", err)
		} else if n > 0 {
			r.log.Warn("marked abandoned jobs failed", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
