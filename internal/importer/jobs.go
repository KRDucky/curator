package importer

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/search"
)

const (
	JobFollow = "download.follow" // asks the clients, every half minute
	JobImport = "download.import" // one download
	// JobSeasons makes duplicate season folders of a title one, and undoes it.
	JobSeasons = "title.seasons"
)

type importPayload struct {
	Download uuid.UUID `json:"download"`
}

// RegisterJobs registers the jobs with r.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(JobFollow, func(ctx context.Context, job *jobs.Job) error {
		// The next run comes first, so that a failing one doesn't end them.
		if err := jobs.ScheduleNext(ctx, s.db.Bun, job, time.Now().Add(25*time.Second+rand.N(10*time.Second))); err != nil {
			return err
		}
		return errors.Join(s.follow(ctx), s.queueReady(ctx), s.queueMerges(ctx))
	})
	r.Register(JobImport, func(ctx context.Context, job *jobs.Job) error {
		var p importPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		err := s.bring(ctx, p.Download)
		if err == nil || ctx.Err() != nil || job.Attempt < job.MaxAttempts {
			return err
		}
		return errors.Join(err, s.giveUp(ctx, p.Download, err))
	})
	r.Register(JobSeasons, func(ctx context.Context, job *jobs.Job) error {
		var p seasonsPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		return s.mergeSeasons(ctx, p.Title, p.Seasons)
	})
}

// ScheduleJobs queues the recurring job, unless it is already.
func (s *Service) ScheduleJobs(ctx context.Context) error {
	return jobs.EnsureScheduled(ctx, s.db.Bun, JobFollow, time.Now())
}

func (s *Service) queue(ctx context.Context, download uuid.UUID) error {
	return jobs.EnqueueOnce(ctx, s.db.Bun, JobImport, importPayload{download})
}

// queueReady queues the downloads that are ready, and those whose import was
// lost.
func (s *Service) queueReady(ctx context.Context) error {
	all, err := s.downloads.Following(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range all {
		if d.State == search.Importing {
			errs = append(errs, s.queue(ctx, d.ID))
		}
	}
	return errors.Join(errs...)
}

// giveUp leaves an import that keeps failing to the user. One that is in the
// library is done, even if its client never answers.
func (s *Service) giveUp(ctx context.Context, id uuid.UUID, why error) error {
	d, err := s.downloads.Download(ctx, id)
	if err != nil || d.State != search.Importing {
		return err
	}
	if d.InLibrary {
		d.State = search.Imported
	} else {
		d.State, d.Reason, d.Note = search.Blocked, "The import failed: "+why.Error(), ""
	}
	_, err = s.downloads.Advance(ctx, d, search.Importing)
	return err
}
