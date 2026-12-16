// Package health checks whether Curator can do its work and reports it for
// GET /api/v1/health, the container HEALTHCHECK and the System screen.
//
// A check fails only when Curator cannot work: the database doesn't answer,
// or its schema doesn't match this binary. A long queue is reported but is not
// a failure, so Docker doesn't restart a container that is merely busy.
package health

import (
	"context"
	"fmt"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
)

// Status values for a check and for the whole report.
const (
	OK      = "ok"
	Failing = "failing"
	Skipped = "skipped" // not run because a check it depends on failed
)

// DefaultTimeout bounds one whole health check.
const DefaultTimeout = 5 * time.Second

// Report is the JSON body of GET /api/v1/health.
type Report struct {
	Status  string   `json:"status"`
	Version string   `json:"version"`
	Failing []string `json:"failing,omitempty"` // names of failing checks
	Checks  Checks   `json:"checks"`
}

// Checks holds one entry per check, in a fixed order.
type Checks struct {
	Database DatabaseCheck `json:"database"`
	Schema   SchemaCheck   `json:"schema"`
	Jobs     JobsCheck     `json:"jobs"`
}

// DatabaseCheck says whether PostgreSQL answers.
type DatabaseCheck struct {
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
	Postgres string `json:"postgres,omitempty"` // e.g. "18.1"
}

// SchemaCheck compares the database's migration version with this binary's.
type SchemaCheck struct {
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
	Version int64  `json:"version"`
	Latest  int64  `json:"latest"`
}

// JobsCheck summarises the job queue.
type JobsCheck struct {
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
	Pending int    `json:"pending"`
	Due     int    `json:"due"`
	Running int    `json:"running"`
	Failed  int    `json:"failed"`
	// OldestDue is when the longest-waiting runnable job became due.
	OldestDue *time.Time `json:"oldest_due,omitempty"`
}

// Checker runs the health checks against one database.
type Checker struct {
	db       *db.DB
	migrator *db.Migrator
	version  string
	timeout  time.Duration
}

// NewChecker returns a Checker. version is reported as is.
func NewChecker(d *db.DB, m *db.Migrator, version string) *Checker {
	return &Checker{db: d, migrator: m, version: version, timeout: DefaultTimeout}
}

// Check runs every check and never returns an error: failures are in the report.
func (c *Checker) Check(ctx context.Context) Report {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	r := Report{Version: c.version}
	ch := &r.Checks
	ch.Database = c.database(ctx)
	if ch.Database.Status == OK {
		ch.Schema = c.schema(ctx)
		ch.Jobs = c.jobs(ctx)
	} else {
		why := "skipped because the database is not answering"
		ch.Schema = SchemaCheck{Status: Skipped, Error: why, Latest: c.migrator.Latest()}
		ch.Jobs = JobsCheck{Status: Skipped, Error: why}
	}

	for _, c := range []struct{ name, status string }{
		{"database", ch.Database.Status}, {"schema", ch.Schema.Status}, {"jobs", ch.Jobs.Status},
	} {
		if c.status == Failing {
			r.Failing = append(r.Failing, c.name)
		}
	}
	r.Status = OK
	if len(r.Failing) > 0 {
		r.Status = Failing
	}
	return r
}

func (c *Checker) database(ctx context.Context) DatabaseCheck {
	if err := c.db.Ping(ctx); err != nil {
		return DatabaseCheck{Status: Failing, Error: "PostgreSQL is not answering: " + err.Error() + "; check that the database container is running and DATABASE_URL points at it"}
	}
	n := c.db.ServerVersion
	return DatabaseCheck{Status: OK, Postgres: fmt.Sprintf("%d.%d", n/10000, n%10000)}
}

func (c *Checker) schema(ctx context.Context) SchemaCheck {
	s := SchemaCheck{Latest: c.migrator.Latest()}
	v, err := c.migrator.Current(ctx)
	if err != nil {
		s.Status, s.Error = Failing, err.Error()
		return s
	}
	s.Version = v
	switch {
	case v < s.Latest:
		s.Status = Failing
		s.Error = fmt.Sprintf("the database is at schema version %d but this Curator needs %d; restart Curator to apply the migrations", v, s.Latest)
	case v > s.Latest:
		s.Status = Failing
		s.Error = fmt.Sprintf("the database is at schema version %d, newer than this Curator knows (%d); run the newer image again", v, s.Latest)
	default:
		s.Status = OK
	}
	return s
}

func (c *Checker) jobs(ctx context.Context) JobsCheck {
	st, err := jobs.ReadStats(ctx, c.db.Bun)
	if err != nil {
		return JobsCheck{Status: Failing, Error: err.Error()}
	}
	j := JobsCheck{Status: OK, Pending: st.Pending, Due: st.Due, Running: st.Running, Failed: st.Failed}
	if !st.OldestDue.IsZero() {
		t := st.OldestDue.UTC()
		j.OldestDue = &t
	}
	return j
}
