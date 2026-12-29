package search

import (
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

const (
	JobRun     = "search.run"     // one search
	JobRSS     = "search.rss"     // new releases at the indexers, every 15 minutes
	JobMissing = "search.missing" // queues searches for what is missing, hourly
	JobWaiting = "search.waiting" // takes releases whose wait is over, every 5 minutes
	JobSweep   = "search.sweep"   // daily cleanup
)

type runPayload struct {
	Search uuid.UUID `json:"search"`
}

func noRows(err error) bool { return db.IsNoRows(err) }

// RegisterJobs registers the searches with r.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(JobRun, func(ctx context.Context, job *jobs.Job) error {
		var p runPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		err := s.run(ctx, p.Search)
		if err != nil && ctx.Err() == nil && job.Attempt >= job.MaxAttempts {
			return errors.Join(err, s.store.finish(ctx, p.Search, Failed, "Something went wrong in Curator; the log has the details", Report{}))
		}
		return err
	})
	every := func(kind string, wait, spread time.Duration, do func(context.Context) error) {
		r.Register(kind, func(ctx context.Context, job *jobs.Job) error {
			// The next run comes first, so that a failing one doesn't end them.
			if err := jobs.ScheduleNext(ctx, s.store.db, job, time.Now().Add(wait+rand.N(spread))); err != nil {
				return err
			}
			return do(ctx)
		})
	}
	every(JobRSS, 14*time.Minute, 2*time.Minute, s.rss)
	every(JobMissing, 55*time.Minute, 10*time.Minute, s.missing)
	every(JobWaiting, 5*time.Minute, 30*time.Second, s.waiting)
	every(JobSweep, 23*time.Hour, 2*time.Hour, s.store.sweep)
}

// ScheduleJobs queues the recurring jobs, unless they are already.
func (s *Service) ScheduleJobs(ctx context.Context) error {
	for _, kind := range []string{JobRSS, JobMissing, JobWaiting, JobSweep} {
		if err := jobs.EnsureScheduled(ctx, s.store.db, kind, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// perHour is how many titles the regular search takes on at a time, so that
// a large library doesn't use up the indexers' limits.
const perHour = 10

func (s *Service) missing(ctx context.Context) error {
	if on, err := s.store.Automatic(ctx); err != nil || !on {
		return err
	}
	ready := false
	for _, lib := range metadata.Libraries {
		ixs, err := s.indexers.Store().For(ctx, lib, indexer.ForAutomatic)
		if err != nil {
			return err
		}
		ready = ready || len(ixs) > 0
	}
	if !ready {
		return nil // rather than failing for every title
	}
	titles, err := s.store.overdue(ctx, perHour)
	if err != nil {
		return err
	}
	for _, t := range titles {
		if _, err := s.store.start(ctx, Search{TitleID: t, Trigger: Missing}); err != nil && !errors.Is(err, library.ErrNoTitle) {
			return err
		}
	}
	return nil
}

func (s *Service) waiting(ctx context.Context) error {
	if err := s.store.cutOff(ctx); err != nil {
		return err
	}
	titles, err := s.store.waiting(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range titles {
		if err := s.again(ctx, t); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// again judges a title's waiting releases once more and takes what may be.
func (s *Service) again(ctx context.Context, title uuid.UUID) error {
	offers, err := s.store.waitingOffers(ctx, title)
	if err != nil {
		return err
	}
	var all []uuid.UUID
	for _, o := range offers {
		all = append(all, o.ID)
	}
	rules, err := s.decisions.Open(ctx, title)
	var no *decision.Refused
	if errors.As(err, &no) || errors.Is(err, library.ErrNoTitle) {
		s.log.Info("waiting releases dropped", "title", title, "reason", err.Error())
		return s.store.dropOffers(ctx, all...)
	}
	if err != nil {
		return err
	}
	on, err := s.store.Automatic(ctx)
	if err != nil {
		return err
	}
	unwanted := "" // why what the user didn't ask for is dropped
	switch t := rules.Title(); {
	case !on:
		unwanted = "Automatic searching was turned off"
	case !t.Tracked:
		unwanted = t.Name + " isn't tracked any more"
	}
	var cs []candidate
	var over []uuid.UUID
	for _, o := range offers {
		c, err := s.store.candidate(ctx, o)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Info("waiting release dropped", "offer", o.ID, "reason", err.Error())
			over = append(over, o.ID)
			continue
		}
		if c.Decision, err = rules.Again(ctx, c.Decision); err != nil {
			return err
		}
		if !c.asked && unwanted != "" && (c.Verdict == decision.Waiting || c.Verdict == decision.Grabbed) {
			c.Verdict, c.Reason = decision.NotNeeded, unwanted
		}
		if c.Verdict == decision.Waiting {
			continue
		}
		cs, over = append(cs, c), append(over, o.ID)
	}
	if err := s.fill(ctx, title, cs, open(rules.Title(), cs), &Report{}); err != nil {
		return err
	}
	return s.store.dropOffers(ctx, over...)
}

// open is what the releases that pass would bring and is wanted: tracked
// episodes, or those the user searched for.
func open(t decision.Title, cs []candidate) need {
	if t.Kind == metadata.Movie {
		return need{movie: true}
	}
	film := map[uuid.UUID]bool{}
	for _, f := range t.Films {
		film[f.EpisodeID] = f.Linked
	}
	may := map[uuid.UUID]bool{}
	for _, e := range t.Episodes {
		may[e.ID] = e.Tracked && !e.Pending && !film[e.ID]
	}
	var n need
	for _, c := range cs {
		for _, e := range c.episodes() {
			if (may[e] || c.asked && slices.Contains(c.Want, e)) && !slices.Contains(n.eps, e) {
				n.eps = append(n.eps, e)
			}
		}
	}
	return n
}

// feedPages is how far back the RSS check goes when it missed some.
const feedPages = 5

// rss looks through what is new at the indexers for tracked titles.
func (s *Service) rss(ctx context.Context) error {
	if on, err := s.store.Automatic(ctx); err != nil || !on {
		return err
	}
	libs := map[uuid.UUID][]metadata.Library{}
	feeds := map[uuid.UUID]indexer.Listed{}
	for _, lib := range metadata.Libraries {
		ixs, err := s.indexers.Store().For(ctx, lib, indexer.ForRSS)
		if err != nil {
			return err
		}
		for _, ix := range ixs {
			feeds[ix.ID], libs[ix.ID] = ix, append(libs[ix.ID], lib)
		}
	}
	type read struct {
		new   []hit
		guids []string
		err   error
	}
	order := slices.SortedFunc(maps.Keys(feeds), func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	got := make([]read, len(order))
	var wg sync.WaitGroup
	for i, id := range order {
		wg.Go(func() { got[i].new, got[i].guids, got[i].err = s.news(ctx, feeds[id], libs[id]) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	var finder *decision.Finder
	byTitle := map[uuid.UUID][]hit{}
	var titles []uuid.UUID
	for _, g := range got {
		if g.err != nil {
			return g.err
		}
		for _, h := range g.new {
			if finder == nil {
				var err error
				if finder, err = s.decisions.Finder(ctx); err != nil {
					return err
				}
			}
			ts, err := finder.Titles(ctx, h.release())
			if err != nil {
				return err
			}
			for _, t := range ts {
				if byTitle[t] == nil {
					titles = append(titles, t)
				}
				byTitle[t] = append(byTitle[t], h)
			}
		}
	}
	for _, t := range titles {
		if err := s.consider(ctx, t, byTitle[t], libs); err != nil {
			return err
		}
	}
	for i, id := range order {
		if err := s.store.see(ctx, id, got[i].guids); err != nil {
			return err
		}
	}
	return nil
}

// news reads an indexer's newest releases until it meets known ones. The
// first time that's a single page.
func (s *Service) news(ctx context.Context, ix indexer.Listed, libs []metadata.Library) (out []hit, guids []string, err error) {
	var known bool
	if err := s.store.db.NewRaw("SELECT EXISTS (SELECT 1 FROM feed_seen WHERE indexer_id = ?)", ix.ID).Scan(ctx, &known); err != nil {
		return nil, nil, err
	}
	var gap bool
	q := indexer.Query{Mode: indexer.ModeSearch, Categories: categories(ix.Settings, libs...), Limit: pageSize}
	a := asker{Asked: Asked{Name: ix.Name}}
	for range feedPages {
		p, err := s.indexers.Search(ctx, ix.ID, q)
		if err != nil {
			a.problem(err)
			if a.err != nil {
				return nil, nil, a.err
			}
			s.log.Info("RSS check incomplete", "indexer", ix.Name, "reason", a.Problem)
			gap = known
			break
		}
		var page []string
		for _, r := range p.Results {
			page = append(page, r.GUID)
		}
		fresh, err := s.store.unseen(ctx, ix.ID, page)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range p.Results {
			if fresh[r.GUID] && !slices.Contains(guids, r.GUID) {
				out = append(out, hit{r, ix})
			}
		}
		guids = append(guids, page...)
		if !known || len(page) == 0 || len(fresh) < len(page) {
			break
		}
		q.Offset += len(p.Results) + len(p.Skipped)
	}
	if gap {
		guids = nil // the next check has to get past these again
	}
	return out, guids, nil
}

// consider judges new releases for a title and takes what is wanted.
func (s *Service) consider(ctx context.Context, title uuid.UUID, hits []hit, libs map[uuid.UUID][]metadata.Library) error {
	rules, err := s.decisions.Open(ctx, title)
	var no *decision.Refused
	if errors.As(err, &no) || errors.Is(err, library.ErrNoTitle) {
		s.log.Info("new releases passed over", "title", title, "reason", err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	t := rules.Title()
	var cs []candidate
	for _, h := range hits {
		if !slices.Contains(libs[h.ix.ID], t.Library) {
			continue
		}
		c, ours, err := h.candidate(ctx, rules, nil)
		if err != nil {
			return err
		}
		if ours {
			cs = append(cs, c)
		}
	}
	for i, c := range cs {
		if t.Kind == metadata.Series && open(t, []candidate{c}).empty() {
			cs[i].Decision = c.PassOver("None of its episodes are tracked here")
			cs[i].link = "" // nor worth waiting for
		}
	}
	return s.fill(ctx, title, cs, open(t, cs), &Report{})
}
