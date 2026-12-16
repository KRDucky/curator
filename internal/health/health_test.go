package health

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
)

func checker(t *testing.T, d *db.DB) (*Checker, *db.Migrator) {
	t.Helper()
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	return NewChecker(d, m, "v-test"), m
}

func TestHealthy(t *testing.T) {
	d := dbtest.Migrated(t)
	c, m := checker(t, d)
	ctx := context.Background()

	// A due job and a scheduled one: only the due one counts as due.
	if _, err := jobs.Enqueue(ctx, d.Bun, "test.due", nil, jobs.RunAt(time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Enqueue(ctx, d.Bun, "test.later", nil, jobs.RunAt(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}

	r := c.Check(ctx)
	if r.Status != OK || len(r.Failing) != 0 {
		t.Fatalf("status %s, failing %v, report %+v", r.Status, r.Failing, r)
	}
	if r.Version != "v-test" || r.Checks.Database.Postgres == "" {
		t.Errorf("report %+v", r)
	}
	if s := r.Checks.Schema; s.Version != m.Latest() || s.Latest != m.Latest() {
		t.Errorf("schema %+v, latest %d", s, m.Latest())
	}
	j := r.Checks.Jobs
	if j.Pending != 2 || j.Due != 1 || j.OldestDue == nil {
		t.Errorf("jobs %+v", j)
	} else if age := time.Since(*j.OldestDue); age < 50*time.Second || age > 5*time.Minute {
		t.Errorf("oldest due %v ago, want about a minute", age)
	}
}

func TestSchemaBehindFails(t *testing.T) {
	d := dbtest.Migrated(t)
	c, m := checker(t, d)
	if err := m.DownTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	r := c.Check(context.Background())
	if r.Status != Failing || !slices.Equal(r.Failing, []string{"schema", "jobs"}) {
		t.Fatalf("status %s, failing %v", r.Status, r.Failing)
	}
	if r.Checks.Schema.Version != 0 || r.Checks.Schema.Error == "" {
		t.Errorf("schema %+v", r.Checks.Schema)
	}
}

func TestDatabaseDownFailsAndSkipsTheRest(t *testing.T) {
	d := dbtest.Migrated(t)
	c, _ := checker(t, d)
	_ = d.Close()
	r := c.Check(context.Background())
	if r.Status != Failing || !slices.Equal(r.Failing, []string{"database"}) {
		t.Fatalf("status %s, failing %v", r.Status, r.Failing)
	}
	if r.Checks.Database.Error == "" || r.Checks.Schema.Status != Skipped || r.Checks.Jobs.Status != Skipped {
		t.Errorf("checks %+v", r.Checks)
	}
}
