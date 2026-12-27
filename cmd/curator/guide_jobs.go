package main

import (
	"context"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/customformat/dictionarry"
	"github.com/KRDucky/curator/internal/customformat/trash"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/profile/guidesync"
)

// Starting the downloads never applies guide content: they only offer changes
// for review. An accepted change reaches the profiles through the adapter, in
// the same transaction.
func setupGuideJobs(ctx context.Context, d *db.DB, runner *jobs.Runner) error {
	sync := guide.NewSync(guide.NewStore(d), guidesync.Adapter{})
	fetch := trash.NewFetcher("Curator/"+Version(), nil)
	dictionary := dictionarry.NewFetcher("Curator/"+Version(), nil)
	downloads, err := guide.NewDownloads(sync, map[customformat.Origin]guide.FetchFunc{customformat.TRaSH: fetch.Fetch, customformat.Dictionarry: dictionary.Fetch})
	if err != nil {
		return err
	}
	downloads.RegisterJobs(runner)
	return downloads.ScheduleJobs(ctx)
}
