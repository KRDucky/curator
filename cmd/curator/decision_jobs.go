package main

import (
	"context"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/jobs"
)

// Old decisions are cleaned up daily; grabs and overrides are kept. Nothing
// makes decisions yet: that comes with the indexers (milestone 6).
func setupDecisionJobs(ctx context.Context, d *db.DB, runner *jobs.Runner) error {
	store := decision.NewStore(d)
	store.RegisterJobs(runner)
	return store.ScheduleJobs(ctx)
}
