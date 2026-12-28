package main

import (
	"context"
	"log/slog"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/secrets"
)

// Jackett and NZBHydra2 are checked for changes on a schedule. Nothing is
// searched yet: that comes with the download clients.
func setupIndexerJobs(ctx context.Context, d *db.DB, keys *secrets.Store, runner *jobs.Runner, log *slog.Logger) error {
	svc := indexer.NewService(indexer.NewStore(d, keys), indexer.NewClient("Curator/"+Version()), log)
	svc.RegisterJobs(runner)
	return svc.ScheduleJobs(ctx)
}
