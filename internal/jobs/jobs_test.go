package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
)

// quiet discards runner logs; set JOBS_TEST_LOG=1 to see them while debugging.
var quiet = func() *slog.Logger {
	if os.Getenv("JOBS_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.DiscardHandler)
}()

// fast settings keep the tests quick; backoff 0 retries at once.
func fast(c Config) Config {
	if c.Poll == 0 {
		c.Poll = 20 * time.Millisecond
	}
	if c.Lease == 0 {
		c.Lease = 2 * time.Second
	}
	if c.Backoff == nil {
		c.Backoff = func(int) time.Duration { return 0 }
	}
	return c
}

// start runs r in the background and returns a stop function that cancels
// it and waits (bounded) for Run to return.
func start(t *testing.T, r *Runner) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run: %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("Run did not return after cancel")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

type row struct {
	State     string  `bun:"state"`
	Attempts  int     `bun:"attempts"`
	LastError *string `bun:"last_error"`
	LockedBy  *string `bun:"locked_by"`
}

func (r row) reason() string {
	if r.LastError == nil {
		return ""
	}
	return *r.LastError
}

func get(t *testing.T, d *db.DB, id uuid.UUID) row {
	t.Helper()
	var r row
	if err := d.Bun.NewRaw(`SELECT state, attempts, last_error, locked_by FROM jobs WHERE id = ?`, id).Scan(context.Background(), &r); err != nil {
		t.Fatalf("read job %s: %v", id, err)
	}
	return r
}

func waitState(t *testing.T, d *db.DB, id uuid.UUID, state string) row {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		r := get(t, d, id)
		if r.State == state {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s: state %q (attempts %d, reason %q), waited for %q", id, r.State, r.Attempts, r.reason(), state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func enqueue(t *testing.T, d *db.DB, kind string, payload any, opts ...Option) uuid.UUID {
	t.Helper()
	id, err := Enqueue(context.Background(), d.Bun, kind, payload, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRunsJobWithPayload(t *testing.T) {
	d := dbtest.Migrated(t)
	type search struct {
		SeriesID int    `json:"series_id"`
		Reason   string `json:"reason"`
	}
	got := make(chan search, 1)
	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("search.series", func(ctx context.Context, j *Job) error {
		var p search
		if err := j.Decode(&p); err != nil {
			return Permanent(err)
		}
		got <- p
		return nil
	})
	id := enqueue(t, d, "search.series", search{SeriesID: 81189, Reason: "added"})
	start(t, r)
	select {
	case p := <-got:
		if p.SeriesID != 81189 || p.Reason != "added" {
			t.Errorf("payload = %+v", p)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("handler never ran; job row: %+v", get(t, d, id))
	}
	if row := waitState(t, d, id, "done"); row.Attempts != 1 || row.LastError != nil {
		t.Errorf("done row = %+v", row)
	}
}

func TestEnqueueValidation(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	if _, err := Enqueue(ctx, d.Bun, " ", nil); err == nil {
		t.Error("empty kind accepted")
	}
	if _, err := Enqueue(ctx, d.Bun, "x", nil, MaxAttempts(0)); err == nil {
		t.Error("max attempts 0 accepted")
	}
	if _, err := Enqueue(ctx, d.Bun, "x", func() {}); err == nil {
		t.Error("unencodable payload accepted")
	}
}

func TestEnqueueFollowsTheCallersTransaction(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	tx, err := d.Bun.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := Enqueue(ctx, tx, "import.file", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.Bun.NewRaw(`SELECT count(*) FROM jobs WHERE id = ?`, id).Scan(ctx, &n); err != nil || n != 0 {
		t.Errorf("rolled-back job still there (n=%d, err=%v)", n, err)
	}
}

func TestScheduledJobWaitsUntilDue(t *testing.T) {
	d := dbtest.Migrated(t)
	var ran atomic.Int32
	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("later", func(ctx context.Context, j *Job) error { ran.Add(1); return nil })
	id := enqueue(t, d, "later", nil, RunAt(time.Now().Add(1200*time.Millisecond)))
	start(t, r)
	time.Sleep(500 * time.Millisecond)
	if ran.Load() != 0 || get(t, d, id).State != "pending" {
		t.Fatal("job ran before it was due")
	}
	waitState(t, d, id, "done")
}

func TestRetryKeepsTheReasonThenSucceeds(t *testing.T) {
	d := dbtest.Migrated(t)
	var calls atomic.Int32
	prev := make(chan string, 1)
	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("grab", func(ctx context.Context, j *Job) error {
		if calls.Add(1) == 1 {
			return errors.New("SABnzbd did not answer within 30s")
		}
		prev <- j.LastError
		return nil
	})
	id := enqueue(t, d, "grab", nil)
	start(t, r)
	row := waitState(t, d, id, "done")
	if row.Attempts != 2 {
		t.Errorf("attempts = %d, want 2", row.Attempts)
	}
	if got := <-prev; got != "SABnzbd did not answer within 30s" {
		t.Errorf("second attempt saw previous error %q", got)
	}
}

func TestRetryIsDelayedByBackoff(t *testing.T) {
	d := dbtest.Migrated(t)
	r := NewRunner(d, quiet, fast(Config{Backoff: func(int) time.Duration { return time.Hour }}))
	r.Register("slow", func(ctx context.Context, j *Job) error { return errors.New("try later") })
	id := enqueue(t, d, "slow", nil)
	start(t, r)
	deadline := time.Now().Add(10 * time.Second)
	for get(t, d, id).Attempts == 0 || get(t, d, id).State != "pending" {
		if time.Now().After(deadline) {
			t.Fatalf("job never went back to pending: %+v", get(t, d, id))
		}
		time.Sleep(20 * time.Millisecond)
	}
	var due bool
	if err := d.Bun.NewRaw(`SELECT run_at > now() + interval '50 minutes' FROM jobs WHERE id = ?`, id).Scan(context.Background(), &due); err != nil || !due {
		t.Errorf("retry not pushed back by the backoff (err=%v)", err)
	}
	if row := get(t, d, id); row.reason() != "try later" || row.Attempts != 1 {
		t.Errorf("row = %+v", row)
	}
}

func TestFailures(t *testing.T) {
	tests := []struct {
		name         string
		max          int
		handler      Handler
		wantAttempts int
		wantReason   []string
	}{
		{"runs out of attempts", 3, func(context.Context, *Job) error { return errors.New("indexer returned 503") },
			3, []string{"failed after 3 attempts", "indexer returned 503"}},
		{"permanent error fails at once", 5, func(context.Context, *Job) error { return Permanent(errors.New("payload has no series id")) },
			1, []string{"payload has no series id"}},
		{"panic becomes a failure", 1, func(context.Context, *Job) error { panic("nil map") },
			1, []string{"handler crashed", "nil map"}},
		{"empty message still has a reason", 1, func(context.Context, *Job) error { return errors.New("") },
			1, []string{"without giving a reason"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := dbtest.Migrated(t)
			r := NewRunner(d, quiet, fast(Config{}))
			r.Register("k", tt.handler)
			id := enqueue(t, d, "k", nil, MaxAttempts(tt.max))
			start(t, r)
			row := waitState(t, d, id, "failed")
			if row.Attempts != tt.wantAttempts {
				t.Errorf("attempts = %d, want %d", row.Attempts, tt.wantAttempts)
			}
			for _, s := range tt.wantReason {
				if !strings.Contains(row.reason(), s) {
					t.Errorf("reason %q does not contain %q", row.reason(), s)
				}
			}
		})
	}
}

func TestUnregisteredKindsAreLeftAlone(t *testing.T) {
	d := dbtest.Migrated(t)
	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("known", func(context.Context, *Job) error { return nil })
	unknown := enqueue(t, d, "from.a.newer.curator", nil)
	known := enqueue(t, d, "known", nil)
	start(t, r)
	waitState(t, d, known, "done")
	time.Sleep(100 * time.Millisecond)
	if row := get(t, d, unknown); row.State != "pending" || row.Attempts != 0 {
		t.Errorf("unknown kind was touched: %+v", row)
	}
}

func TestRegisterMisuse(t *testing.T) {
	d := dbtest.Migrated(t)
	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("a", func(context.Context, *Job) error { return nil })
	mustPanic(t, "duplicate", func() { r.Register("a", func(context.Context, *Job) error { return nil }) })
	start(t, r)
	time.Sleep(50 * time.Millisecond)
	mustPanic(t, "after Run", func() { r.Register("b", func(context.Context, *Job) error { return nil }) })
}

func mustPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: expected a panic", name)
		}
	}()
	f()
}

// Two processes' worth of workers on separate pools must never run a job twice.
func TestConcurrentWorkersRunEachJobOnce(t *testing.T) {
	cfg := dbtest.Config(t)
	ctx := context.Background()
	open := func() *db.DB {
		d, err := db.Open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Close() })
		return d
	}
	d1, d2 := open(), open()
	m, err := db.NewMigrator(d1)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Up(ctx, quiet); err != nil {
		t.Fatal(err)
	}

	const n = 300
	var mu sync.Mutex
	runs := map[uuid.UUID]int{}
	var total atomic.Int32
	h := func(ctx context.Context, j *Job) error {
		mu.Lock()
		runs[j.ID]++
		mu.Unlock()
		total.Add(1)
		return nil
	}
	ids := make([]uuid.UUID, n)
	for i := range n {
		ids[i] = enqueue(t, d1, "probe", map[string]int{"i": i})
	}
	for _, d := range []*db.DB{d1, d2} {
		r := NewRunner(d, quiet, fast(Config{Workers: 8, Poll: 5 * time.Millisecond}))
		r.Register("probe", h)
		start(t, r)
	}
	deadline := time.Now().Add(30 * time.Second)
	for total.Load() < n && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // let any duplicate show up
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != n || int(total.Load()) != n {
		t.Fatalf("%d distinct jobs ran %d times, want %d once each", len(runs), total.Load(), n)
	}
	for _, id := range ids {
		if runs[id] != 1 {
			t.Errorf("job %s ran %d times", id, runs[id])
		}
	}
	var done int
	if err := d1.Bun.NewRaw(`SELECT count(*) FROM jobs WHERE state = 'done'`).Scan(ctx, &done); err != nil || done != n {
		t.Errorf("%d jobs done (err %v), want %d", done, err, n)
	}
}

// A job whose worker vanished is reclaimed after its lease, with the reason recorded.
func TestExpiredLeaseIsReclaimed(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	id := enqueue(t, d, "import", nil)
	j, err := claimNext(ctx, d.Bun, []string{"import"}, "dead-worker/0", 300*time.Millisecond)
	if err != nil || j == nil || j.ID != id {
		t.Fatalf("claim: %v %v", j, err)
	}
	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("import", func(context.Context, *Job) error { return nil })
	start(t, r)
	row := waitState(t, d, id, "done")
	if row.Attempts != 2 || !strings.Contains(row.reason(), "dead-worker/0 stopped renewing its lease") {
		t.Errorf("row = %+v reason %q", row, row.reason())
	}
}

func TestExpiredLeaseOnLastAttemptFails(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	id := enqueue(t, d, "import", nil, MaxAttempts(1))
	if _, err := claimNext(ctx, d.Bun, []string{"import"}, "dead-worker/0", 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	var ran atomic.Int32
	r := NewRunner(d, quiet, fast(Config{Lease: 400 * time.Millisecond}))
	r.Register("import", func(context.Context, *Job) error { ran.Add(1); return nil })
	start(t, r)
	row := waitState(t, d, id, "failed")
	if ran.Load() != 0 || !strings.Contains(row.reason(), "no attempts left") {
		t.Errorf("ran=%d row=%+v reason %q", ran.Load(), row, row.reason())
	}
}

func TestInterruptedCleanupIsFenced(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	r := NewRunner(d, quiet, fast(Config{}))
	var cleanups int
	r.RegisterWithCleanup("import", func(context.Context, *Job) error { panic("stale worker") },
		func(context.Context, bun.Tx, *Job) error { cleanups++; return nil })
	id := enqueue(t, d, "import", nil, MaxAttempts(1))
	job, err := claimNext(ctx, d.Bun, []string{"import"}, "old", -time.Minute)
	if err != nil || job == nil {
		t.Fatalf("claim: %v %v", job, err)
	}
	// A new lease after the reaper read its candidates protects both the
	// job and its work, even if the old handler then panics.
	if _, err := d.Bun.ExecContext(ctx, "UPDATE jobs SET locked_by = 'new', lease_until = now() + interval '1 hour' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if err := d.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if lost, err := failAbandoned(ctx, tx, id); err != nil || lost != nil {
			return fmt.Errorf("renewed job reaped: %v %v", lost, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.execute(ctx, "old", job)
	if row := get(t, d, id); row.State != "running" || cleanups != 0 {
		t.Errorf("healthy job %+v, cleanup calls %d", row, cleanups)
	}
}

func TestAbandonedCleanupRetriesIndependently(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	r := NewRunner(d, quiet, fast(Config{}))
	kinds := []string{"import"}
	first := enqueue(t, d, "import", nil, MaxAttempts(1))
	second := enqueue(t, d, "import", nil, MaxAttempts(1))
	for range 2 {
		if j, err := claimNext(ctx, d.Bun, kinds, "gone", -time.Minute); err != nil || j == nil {
			t.Fatalf("claim: %v %v", j, err)
		}
	}
	broken := errors.New("cleanup unavailable")
	r.RegisterWithCleanup("import", func(context.Context, *Job) error { return nil },
		func(ctx context.Context, tx bun.Tx, j *Job) error {
			if j.ID == first {
				return broken
			}
			return nil
		})
	if n, err := r.reap(ctx, kinds); n != 1 || !errors.Is(err, broken) {
		t.Fatalf("first pass: %d %v", n, err)
	}
	if get(t, d, first).State != "running" || get(t, d, second).State != "failed" {
		t.Fatal("a failed cleanup must roll back only its own job")
	}
	broken = nil
	if n, err := r.reap(ctx, kinds); n != 1 || err != nil || get(t, d, first).State != "failed" {
		t.Fatalf("second pass: %d %v", n, err)
	}
}

func TestHeartbeatKeepsALongJob(t *testing.T) {
	d := dbtest.Migrated(t)
	var calls atomic.Int32
	h := func(ctx context.Context, j *Job) error {
		calls.Add(1)
		select {
		case <-time.After(2 * time.Second):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	cfg := fast(Config{Lease: 600 * time.Millisecond, Heartbeat: 150 * time.Millisecond})
	for range 2 {
		r := NewRunner(d, quiet, cfg)
		r.Register("long", h)
		start(t, r)
	}
	id := enqueue(t, d, "long", nil)
	row := waitState(t, d, id, "done")
	if calls.Load() != 1 || row.Attempts != 1 {
		t.Errorf("ran %d times, attempts %d; the heartbeat should have kept the lease", calls.Load(), row.Attempts)
	}
}

func TestLostLeaseCancelsTheHandlerAndKeepsTheNewOwner(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	started := make(chan struct{})
	cancelled := make(chan error, 1)
	r := NewRunner(d, quiet, fast(Config{Lease: time.Second, Heartbeat: 100 * time.Millisecond}))
	r.Register("long", func(ctx context.Context, j *Job) error {
		close(started)
		<-ctx.Done()
		cancelled <- context.Cause(ctx)
		return ctx.Err()
	})
	id := enqueue(t, d, "long", nil)
	start(t, r)
	<-started
	// Another worker takes the row over, as after a lease expiry.
	if _, err := d.Bun.ExecContext(ctx, `UPDATE jobs SET locked_by = 'other/0', attempts = attempts + 1 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	select {
	case cause := <-cancelled:
		if !errors.Is(cause, errLeaseLost) {
			t.Errorf("handler cancelled with %v, want errLeaseLost", cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler was not cancelled after losing its lease")
	}
	time.Sleep(100 * time.Millisecond)
	if row := get(t, d, id); row.State != "running" || row.LockedBy == nil || *row.LockedBy != "other/0" {
		t.Errorf("the new owner's row was changed: %+v", row)
	}
}

func TestShutdownDrainsThenHandsBack(t *testing.T) {
	d := dbtest.Migrated(t)
	bothStarted := make(chan struct{}, 2)
	r := NewRunner(d, quiet, fast(Config{Workers: 2, DrainTimeout: 400 * time.Millisecond}))
	r.Register("quick", func(ctx context.Context, j *Job) error {
		bothStarted <- struct{}{}
		time.Sleep(150 * time.Millisecond) // finishes inside the drain window
		return nil
	})
	r.Register("stuck", func(ctx context.Context, j *Job) error {
		bothStarted <- struct{}{}
		<-ctx.Done() // only returns when the drain timeout cancels it
		return ctx.Err()
	})
	quick := enqueue(t, d, "quick", nil)
	stuck := enqueue(t, d, "stuck", nil)
	stop := start(t, r)
	<-bothStarted
	<-bothStarted
	began := time.Now()
	stop()
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("shutdown took %s", took)
	}
	if row := get(t, d, quick); row.State != "done" {
		t.Errorf("quick job was not allowed to finish: %+v", row)
	}
	if row := get(t, d, stuck); row.State != "pending" || row.Attempts != 0 || row.LastError != nil {
		t.Errorf("interrupted job should be pending with the attempt not counted: %+v", row)
	}
}

// A handler that gives a Permanent verdict during shutdown is failed with its
// reason, not handed back to fail the same way again.
func TestPermanentErrorDuringShutdownIsKept(t *testing.T) {
	d := dbtest.Migrated(t)
	started := make(chan struct{})
	r := NewRunner(d, quiet, fast(Config{DrainTimeout: 100 * time.Millisecond}))
	r.Register("bad", func(ctx context.Context, j *Job) error {
		close(started)
		<-ctx.Done()
		return Permanent(errors.New("payload names a library that does not exist"))
	})
	id := enqueue(t, d, "bad", nil)
	stop := start(t, r)
	<-started
	stop()
	if row := get(t, d, id); row.State != "failed" || !strings.Contains(row.reason(), "does not exist") {
		t.Errorf("want failed with the handler's reason, got %+v (%q)", row, row.reason())
	}
}

func TestStats(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	enqueue(t, d, "a", nil)
	enqueue(t, d, "a", nil, RunAt(time.Now().Add(time.Hour)))
	if _, err := claimNext(ctx, d.Bun, []string{"a"}, "w", time.Minute); err != nil {
		t.Fatal(err)
	}
	enqueue(t, d, "b", nil)
	s, err := ReadStats(ctx, d.Bun)
	if err != nil {
		t.Fatal(err)
	}
	if s.Pending != 2 || s.Due != 1 || s.Running != 1 || s.Failed != 0 || s.OldestDue.IsZero() {
		t.Errorf("stats = %+v", s)
	}
}

func TestBackoff(t *testing.T) {
	for attempt, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 4: 4 * time.Minute, 20: time.Hour} {
		got := DefaultBackoff(attempt)
		if got < want*8/10 || got > want*12/10 {
			t.Errorf("attempt %d: %s, want %s ±20%%", attempt, got, want)
		}
	}
}

// --- kill -9 and restart, with a real second process ---

const helperEnv = "CURATOR_JOBS_CRASH_HELPER"

// TestCrashHelper is not a test: TestKilledWorkerJobRunsAfterRestart re-runs
// the test binary with helperEnv set to make this a worker process to kill.
func TestCrashHelper(t *testing.T) {
	url := os.Getenv(helperEnv)
	if url == "" {
		t.Skip("helper process only")
	}
	d, err := db.Open(context.Background(), config.Database{URL: url})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	r := NewRunner(d, quiet, fast(Config{Lease: time.Second, WorkerID: "doomed"}))
	r.Register("import", func(ctx context.Context, j *Job) error {
		select {} // hold the job until the parent kills this process
	})
	_ = r.Run(context.Background())
}

func TestKilledWorkerJobRunsAfterRestart(t *testing.T) {
	cfg := dbtest.Config(t)
	d, err := db.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	m, _ := db.NewMigrator(d)
	if err := m.Up(context.Background(), quiet); err != nil {
		t.Fatal(err)
	}
	id := enqueue(t, d, "import", map[string]string{"path": "/downloads/x.mkv"})

	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), helperEnv+"="+cfg.URL)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if row := waitState(t, d, id, "running"); row.LockedBy == nil || !strings.HasPrefix(*row.LockedBy, "doomed/") {
		t.Fatalf("helper did not claim the job: %+v", row)
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	r := NewRunner(d, quiet, fast(Config{}))
	r.Register("import", func(ctx context.Context, j *Job) error {
		var p struct{ Path string }
		if err := j.Decode(&p); err != nil || p.Path != "/downloads/x.mkv" {
			return Permanent(fmt.Errorf("payload lost: %+v %v", p, err))
		}
		return nil
	})
	start(t, r)
	row := waitState(t, d, id, "done")
	if row.Attempts != 2 || !strings.Contains(row.reason(), "doomed/") || !strings.Contains(row.reason(), "stopped renewing its lease") {
		t.Errorf("row = %+v reason %q", row, row.reason())
	}
}
