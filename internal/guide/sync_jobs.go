package guide

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/jobs"
)

// FetchFunc is shared by the TRaSH and Dictionarry readers. They may use the
// last good copy's revision for conditional downloads, but may not mutate it.
type FetchFunc func(context.Context, Source) (Snapshot, error)

// Downloads owns recurring guide fetch jobs, not approval or application.
// M5.4 registers Dictionarry through the same boundary once its reader exists.
type Downloads struct {
	sync     *Sync
	fetchers map[customformat.Origin]FetchFunc
}

func NewDownloads(s *Sync, fetchers map[customformat.Origin]FetchFunc) (*Downloads, error) {
	d := &Downloads{sync: s, fetchers: map[customformat.Origin]FetchFunc{}}
	if s == nil {
		return nil, fmt.Errorf("missing guide sync service")
	}
	for origin, f := range fetchers {
		if !origin.IsGuide() || f == nil {
			return nil, fmt.Errorf("invalid guide fetcher %q", origin)
		}
		d.fetchers[origin] = f
	}
	return d, nil
}
func downloadKind(origin customformat.Origin) string { return "guide.sync." + string(origin) }
func (d *Downloads) RegisterJobs(r *jobs.Runner) {
	for origin := range d.fetchers {
		r.Register(downloadKind(origin), func(ctx context.Context, j *jobs.Job) error {
			if err := jobs.ScheduleNext(ctx, d.sync.store.db, j, time.Now().Add(23*time.Hour+time.Duration(rand.IntN(120))*time.Minute)); err != nil {
				return err
			}
			return d.Check(ctx, origin)
		})
	}
}
func (d *Downloads) ScheduleJobs(ctx context.Context) error {
	for origin := range d.fetchers {
		if err := jobs.EnsureScheduled(ctx, d.sync.store.db, downloadKind(origin), time.Now().Add(time.Minute)); err != nil {
			return err
		}
	}
	return nil
}

// Check performs one on-demand or scheduled download. It leaves the existing
// source and queue intact on download failures and reports the failure.
func (d *Downloads) Check(ctx context.Context, origin customformat.Origin) error {
	fetch, ok := d.fetchers[origin]
	if !ok {
		return fmt.Errorf("no fetcher for %q", origin)
	}
	previous, err := d.sync.store.Source(ctx, origin)
	if err != nil {
		return err
	}
	snapshot, err := fetch(ctx, previous)
	if err == nil && snapshot.Guide != origin {
		err = fmt.Errorf("fetcher returned %q instead of %q", snapshot.Guide, origin)
	}
	if err != nil {
		return errors.Join(err, d.sync.recordFailure(ctx, origin, err, &previous.Revision))
	}
	err = d.sync.refresh(ctx, snapshot, &previous.Revision, "")
	var shrink *ShrinkError
	if errors.As(err, &shrink) {
		return jobs.Permanent(err)
	}
	return err
}

// ConfirmShrink re-downloads the precise candidate the user reviewed; a
// moving upstream branch cannot accidentally authorize another revision.
func (d *Downloads) ConfirmShrink(ctx context.Context, origin customformat.Origin, previousRevision, candidateRevision, reason string) error {
	fetch, ok := d.fetchers[origin]
	if !ok {
		return fmt.Errorf("no fetcher for %q", origin)
	}
	previous, e := d.sync.store.Source(ctx, origin)
	if e != nil {
		return e
	}
	if previous.Revision != previousRevision || candidateRevision == "" {
		return fmt.Errorf("guide changed; refresh confirmation")
	}
	snapshot, e := fetch(ctx, previous)
	if e != nil {
		return errors.Join(e, d.sync.recordFailure(ctx, origin, e, &previous.Revision))
	}
	if snapshot.Guide != origin || snapshot.Revision != candidateRevision {
		return fmt.Errorf("candidate revision changed; refresh confirmation")
	}
	return d.sync.ConfirmShrink(ctx, snapshot, previousRevision, reason)
}
