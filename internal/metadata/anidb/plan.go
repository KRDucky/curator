package anidb

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
)

// JobQueue sends what's waiting, one request at a time. It's the only thing
// that contacts AniDB.
const JobQueue = "metadata.anidb.queue"

const (
	runEvery  = 30 * time.Second
	runFor    = 20 * time.Second // leaves a job worker free in between
	planEvery = 10 * time.Minute
	keepLog   = 60 * day
)

// Link is an anime whose details the library uses.
type Link struct {
	ID     metadata.ID
	Airing bool // as far as other providers say
}

// RegisterJobs registers the queue's job.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	var planned time.Time // only saves work: planning twice is harmless
	r.Register(JobQueue, func(ctx context.Context, job *jobs.Job) error {
		// The next run comes first, so that a failing one doesn't end them.
		if err := jobs.ScheduleNext(ctx, s.db, job, time.Now().Add(runEvery)); err != nil {
			return err
		}
		if time.Since(planned) >= planEvery {
			if err := s.Plan(ctx); err != nil {
				return err
			}
			planned = time.Now()
		}
		for end := time.Now().Add(runFor); ; {
			wait, err := s.Step(ctx)
			if err != nil {
				return err
			}
			if time.Now().Add(wait).After(end) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	})
}

// ScheduleJobs queues the recurring job, unless it is already.
func (s *Service) ScheduleJobs(ctx context.Context) error {
	return jobs.EnsureScheduled(ctx, s.db, JobQueue, time.Now())
}

// Unavailable says why AniDB can't be asked at all; "" when it can. A pause
// isn't a reason: what's wanted waits for its end.
func (s *Service) Unavailable(ctx context.Context) (string, error) {
	var st state
	if err := s.db.NewRaw("SELECT "+stateColumns+" FROM anidb_state").Scan(ctx, &st); err != nil {
		return "", fmt.Errorf("AniDB settings: %w", err)
	}
	if why := s.notReady(st); why != "" {
		return why, nil
	}
	if !st.Enabled {
		return "it's switched off in Settings", nil
	}
	return "", nil
}

// Plan queues the title list once a day and the library's anime whose details
// are missing or due, and drops what the library no longer has.
func (s *Service) Plan(ctx context.Context) error {
	why, err := s.Unavailable(ctx)
	if err != nil || why != "" {
		return err
	}
	now := s.now()
	if _, err := s.db.NewRaw("DELETE FROM anidb_requests WHERE sent_at < ?", now.Add(-keepLog)).Exec(ctx); err != nil {
		return fmt.Errorf("AniDB plan: %w", err)
	}
	var at time.Time
	err = s.db.NewRaw("SELECT fetched_at FROM anidb_titles").Scan(ctx, &at)
	if err != nil && !db.IsNoRows(err) {
		return fmt.Errorf("AniDB plan: %w", err)
	}
	if !at.After(now.Add(-day)) {
		if err := s.enqueue(ctx, titleListID, Airing); err != nil {
			return err
		}
	}
	if s.links == nil {
		return nil
	}
	links, err := s.links(ctx)
	if err != nil {
		return err
	}
	// What needs no request: details that are fresh, and anime AniDB said it
	// doesn't have.
	var known []struct {
		Key          string
		RefreshAfter time.Time
		Status       string
	}
	if err := s.db.NewRaw(`SELECT key, refresh_after, payload ->> 'Status' AS status FROM metadata_cache
		WHERE provider = 'anidb' AND resource = 'anime' AND expires_at > ?`, now).Scan(ctx, &known); err != nil {
		return fmt.Errorf("AniDB plan: %w", err)
	}
	fresh, status := map[string]bool{}, map[string]metadata.Status{}
	for _, k := range known {
		fresh[k.Key], status[k.Key] = now.Before(k.RefreshAfter), metadata.Status(k.Status)
	}
	var missing []int
	if err := s.db.NewRaw("SELECT DISTINCT aid FROM anidb_requests WHERE outcome = 'missing' AND sent_at > ?", now.Add(-endedFor)).Scan(ctx, &missing); err != nil {
		return fmt.Errorf("AniDB plan: %w", err)
	}
	for _, aid := range missing {
		fresh[anidbID(aid).Value] = true
	}
	wanted := []int{titleListID}
	for _, l := range links {
		aid, err := parseID(l.ID)
		if err != nil || fresh[l.ID.Value] {
			continue
		}
		p := Rest
		if st, ok := status[l.ID.Value]; ok && st != metadata.StatusEnded || !ok && l.Airing {
			p = Airing
		}
		wanted = append(wanted, aid)
		if _, err := s.db.NewRaw(`INSERT INTO anidb_queue AS q (aid, priority, queued_at) VALUES (?, ?, ?)
			ON CONFLICT (aid) DO UPDATE SET priority = EXCLUDED.priority WHERE q.priority <> ?`, aid, int(p), now, int(Opened)).Exec(ctx); err != nil {
			return fmt.Errorf("AniDB plan: %w", err)
		}
	}
	if _, err := s.db.NewRaw("DELETE FROM anidb_queue WHERE priority <> ? AND aid NOT IN (?)", int(Opened), bun.List(wanted)).Exec(ctx); err != nil {
		return fmt.Errorf("AniDB plan: %w", err)
	}
	return nil
}
