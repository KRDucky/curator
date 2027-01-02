package jobs

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestEnsureScheduledNoDuplicatesUnderConcurrency(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	at := time.Now().Add(time.Hour).Truncate(time.Second)

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Go(func() { errs <- EnsureScheduled(ctx, d.Bun, "test.recurring", at) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var runAt time.Time
	if err := d.Bun.NewRaw("SELECT count(*), max(run_at) FROM jobs WHERE kind = 'test.recurring' AND state = 'pending'").Scan(ctx, &n, &runAt); err != nil {
		t.Fatal(err)
	}
	if n != 1 || !runAt.Equal(at) {
		t.Fatalf("pending jobs = %d at %v, want 1 at %v", n, runAt, at)
	}

	// Another kind is independent.
	if err := EnsureScheduled(ctx, d.Bun, "test.other", at); err != nil {
		t.Fatal(err)
	}
	if err := d.Bun.NewRaw("SELECT count(*) FROM jobs").Scan(ctx, &n); err != nil || n != 2 {
		t.Fatalf("jobs = %d, %v", n, err)
	}

	if err := EnsureScheduled(ctx, d.Bun, " ", at); err == nil {
		t.Error("empty kind accepted")
	}
	if err := EnsureScheduled(ctx, d.Bun, "test.x", time.Time{}); err == nil {
		t.Error("zero time accepted")
	}
}

func TestEnsureScheduledSeesRunningAndFinishedJobs(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	count := func() int {
		var n int
		if err := d.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = 'test.daily' AND state IN ('pending', 'running')").Scan(ctx, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A running job counts: it schedules its own successor.
	r := NewRunner(d, quiet, fast(Config{Workers: 1}))
	started, release := make(chan *Job, 1), make(chan struct{})
	r.Register("test.daily", func(ctx context.Context, job *Job) error {
		started <- job
		<-release
		return ScheduleNext(ctx, d.Bun, job, time.Now().Add(24*time.Hour))
	})
	if err := EnsureScheduled(ctx, d.Bun, "test.daily", time.Now()); err != nil {
		t.Fatal(err)
	}
	stop := start(t, r)
	defer stop()
	var job *Job
	select {
	case job = <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("job never started")
	}
	if err := EnsureScheduled(ctx, d.Bun, "test.daily", time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("with the job running, EnsureScheduled added one: %d", n)
	}

	// ScheduleNext ignores the running job itself, and only adds once.
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var state string
		if err := d.Bun.NewRaw("SELECT state FROM jobs WHERE id = ?", job.ID).Scan(ctx, &state); err != nil {
			t.Fatal(err)
		}
		if state == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job state %s", state)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := ScheduleNext(ctx, d.Bun, job, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("pending after the run = %d, want 1", n)
	}
}

func TestEnqueueOnce(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	type load struct{ A, B int }
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := EnqueueOnce(ctx, d.Bun, "test.once", load{i % 2, 1}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	count := func(want int) {
		t.Helper()
		var n int
		if err := d.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = 'test.once'").Scan(ctx, &n); err != nil || n != want {
			t.Fatalf("%d jobs, want %d (%v)", n, want, err)
		}
	}
	count(2) // one for each payload
	// One that is running still counts, and a finished one doesn't.
	j, err := claimNext(ctx, d.Bun, []string{"test.once"}, "w", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	again := func() {
		t.Helper()
		if err := EnqueueOnce(ctx, d.Bun, "test.once", j.Payload); err != nil {
			t.Fatal(err)
		}
	}
	again()
	count(2)
	if err := markDone(ctx, d.Bun, claim{id: j.ID, workerID: "w", attempt: j.Attempt}); err != nil {
		t.Fatal(err)
	}
	again()
	count(3)
}

// A run can still be going when the next one starts. If that one counted the
// first as its successor, the job would never run again.
func TestScheduleNextWhileAnEarlierRunIsStillGoing(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	claim := func() *Job {
		t.Helper()
		j, err := claimNext(ctx, d.Bun, []string{"test.slow"}, "w", time.Minute)
		if err != nil || j == nil {
			t.Fatal(j, err)
		}
		return j
	}
	if err := EnsureScheduled(ctx, d.Bun, "test.slow", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	first := claim()
	if err := ScheduleNext(ctx, d.Bun, first, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	second := claim()                         // first is still running
	for _, j := range []*Job{second, first} { // a retry of the first adds none
		if err := ScheduleNext(ctx, d.Bun, j, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := d.Bun.NewRaw("SELECT count(*) FROM jobs WHERE kind = 'test.slow' AND state = 'pending'").Scan(ctx, &n); err != nil || n != 1 {
		t.Errorf("%d runs to come, want 1 (%v)", n, err)
	}
}
