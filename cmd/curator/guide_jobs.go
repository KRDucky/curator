package main

import (
	"context"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/customformat/dictionarry"
	"github.com/KRDucky/curator/internal/customformat/trash"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/jobs"
)

// Starting the downloads never applies guide content. M5.5 supplies the
// transactional profile writer at the review/API boundary; M5.4 adds the
// Dictionarry fetcher to the same recurring job service.
func setupGuideJobs(ctx context.Context, d *db.DB, runner *jobs.Runner) error {
	sync := guide.NewSync(guide.NewStore(d), nil)
	fetch := trash.NewFetcher("Curator/"+Version(), nil)
	dictionary := dictionarry.NewFetcher("Curator/"+Version(), nil)
	downloads, err := guide.NewDownloads(sync, map[customformat.Origin]guide.FetchFunc{customformat.TRaSH: fetch.Fetch, customformat.Dictionarry: dictionary.Fetch})
	if err != nil {
		return err
	}
	downloads.RegisterJobs(runner)
	return downloads.ScheduleJobs(ctx)
}
