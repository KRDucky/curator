package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// Service runs searches and takes releases.
type Service struct {
	store     *Store
	decisions *decision.Service
	indexers  *indexer.Service
	clients   *downloadclient.Service
	log       *slog.Logger
}

// NewService returns a service. The decision service should be given
// Store.Blocked, so that a release that failed isn't taken again.
func NewService(store *Store, decisions *decision.Service, indexers *indexer.Service, clients *downloadclient.Service, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{store: store, decisions: decisions, indexers: indexers, clients: clients, log: log}
}

// Store is where the searches and downloads are kept.
func (s *Service) Store() *Store { return s.store }

// Ask is what to search for. Without a season or episodes it's what is missing.
type Ask struct {
	Title    uuid.UUID
	Season   *int
	Episodes []uuid.UUID
	Choose   bool // offer what is found instead of taking the best
}

// Start queues a search and returns its ID.
func (s *Service) Start(ctx context.Context, a Ask) (uuid.UUID, error) {
	q := Search{TitleID: a.Title, Trigger: ByUser, Season: a.Season, Want: a.Episodes}
	if a.Choose {
		q.Trigger = Choose
	} else if err := library.Live(ctx, s.store.db, a.Title); err != nil {
		return uuid.Nil, err
	}
	return s.store.start(ctx, q)
}

// AfterFailure looks for another release once a download has failed, unless
// the user wants to search by hand. A failed release isn't taken again.
func (s *Service) AfterFailure(ctx context.Context, d Download) error {
	if d.TitleID == nil {
		return nil
	}
	if on, err := s.store.Automatic(ctx); err != nil || !on {
		return err
	}
	_, err := s.store.start(ctx, Search{TitleID: *d.TitleID, Trigger: Missing, Want: d.Episodes})
	if errors.Is(err, library.ErrNoTitle) {
		return nil
	}
	return err
}

// refuse says why a search or a choice can't go ahead.
func refuse(format string, args ...any) error {
	return &decision.Refused{Reason: fmt.Sprintf(format, args...)}
}

// run does a queued search.
func (s *Service) run(ctx context.Context, id uuid.UUID) error {
	q, err := s.store.Get(ctx, id)
	if errors.Is(err, ErrNotFound) || err == nil && q.FinishedAt != nil {
		return nil // its title was deleted, or it's done
	}
	if err != nil {
		return err
	}
	if err := s.store.running(ctx, id); err != nil {
		return err
	}
	summary, report, err := s.search(ctx, q)
	var no *decision.Refused
	switch {
	case errors.Is(err, library.ErrNoTitle):
		return nil
	case errors.As(err, &no):
		return s.store.finish(ctx, id, Failed, no.Reason, report)
	case err != nil:
		return err
	}
	return s.store.finish(ctx, id, Done, summary, report)
}

func (s *Service) search(ctx context.Context, q Search) (string, Report, error) {
	var rep Report
	if q.Trigger == Missing {
		if why, err := s.store.unwanted(ctx, q.TitleID); err != nil || why != "" {
			return why, rep, err
		}
	}
	c, err := s.decisions.Open(ctx, q.TitleID)
	if err != nil {
		return "", rep, err
	}
	on, err := s.store.active(ctx, s.store.db, q.TitleID)
	if err != nil {
		return "", rep, err
	}
	t := c.Title()
	eps, why := wanted(t, c.Files(), on, q, s.store.now())
	n := need{movie: t.Kind == metadata.Movie && why == "", eps: ids(eps)}
	if n.empty() {
		return why, rep, nil
	}
	ixs, err := s.ready(ctx, t.Library, q.Trigger)
	if err != nil {
		return "", rep, err
	}
	look := target{lib: t.Library, names: c.Names(), ids: t.IDs, year: t.Year, eps: eps, daily: daily(t, eps)}
	cs, rep, err := s.look(ctx, c, look, n, ixs, q.Trigger == Choose)
	if err != nil {
		return "", rep, err
	}
	if q.Trigger == Choose {
		sortOffers(cs)
		cs = cs[:min(len(cs), maxOffers)]
		if err := s.store.keep(ctx, &q.ID, q.TitleID, cs); err != nil {
			return "", rep, err
		}
		return found(rep, len(cs)), rep, nil
	}
	for i := range cs {
		cs[i].asked = q.Trigger == ByUser
	}
	if err := s.fill(ctx, q.TitleID, cs, n, &rep); err != nil {
		return "", rep, err
	}
	switch {
	case len(rep.Taken) > 0:
		return "Took " + strings.Join(rep.Taken, ", "), rep, nil
	case len(rep.Problems) > 0:
		return "Nothing was taken. " + rep.Problems[0], rep, nil
	case len(cs) > 0:
		slices.SortStableFunc(cs, before)
		return fmt.Sprintf("%s. Nothing was taken; of %s: %s", found(rep, len(cs)), cs[0].Release.Name, cs[0].Reason), rep, nil
	}
	return found(rep, 0), rep, nil
}

const maxOffers = 200

func found(r Report, n int) string {
	s := "Found no release"
	switch {
	case n == 1:
		s = "Found 1 release"
	case n > 1:
		s = fmt.Sprintf("Found %d releases", n)
	}
	var down []string
	for _, a := range r.Indexers {
		if a.Problem != "" {
			down = append(down, a.Name+" ("+a.Problem+")")
		}
	}
	if len(down) > 0 {
		s += "; not fully searched: " + strings.Join(down, ", ")
	}
	return s
}

// sortOffers puts what the user would most likely pick in front.
func sortOffers(cs []candidate) {
	order := []decision.Verdict{decision.Grabbed, decision.Waiting, decision.NotNeeded, decision.Rejected}
	slices.SortStableFunc(cs, func(a, b candidate) int {
		if d := slices.Index(order, a.Verdict) - slices.Index(order, b.Verdict); d != 0 {
			return d
		}
		return before(a, b)
	})
}

func ids(eps []library.Episode) []uuid.UUID {
	var out []uuid.UUID
	for _, e := range eps {
		out = append(out, e.ID)
	}
	return out
}

// daily guesses whether a show's releases go by date: no provider says so,
// but only daily shows have this many episodes in a season.
func daily(t decision.Title, eps []library.Episode) bool {
	n := 0
	for _, e := range t.Episodes {
		if len(eps) > 0 && e.Season == eps[0].Season {
			n++
		}
	}
	return t.Library == metadata.LibraryTV && n > 60
}

// wanted lists the episodes to search for. For a movie, or without any, why
// says what speaks against searching; "" for nothing.
func wanted(t decision.Title, files []decision.File, on []Download, q Search, now time.Time) (eps []library.Episode, why string) {
	have := map[uuid.UUID]bool{}
	there := false
	for _, f := range files {
		if f.Gone == "" {
			there = true
			for _, e := range f.Episodes {
				have[e] = true
			}
		}
	}
	if t.Kind == metadata.Movie {
		by := holds(on, nil)
		switch {
		case by != nil:
			return nil, (&Taken{*by}).Error()
		case q.Trigger == Missing && there:
			return nil, "There is a file already"
		case q.Trigger == Missing && t.Info.FirstAired.After(now):
			return nil, "It isn't out yet"
		}
		return nil, ""
	}
	film := map[uuid.UUID]bool{}
	for _, f := range t.Films {
		film[f.EpisodeID] = f.Linked
	}
	var notes []string
	for _, e := range t.Episodes {
		asked := slices.Contains(q.Want, e.ID)
		aired := !e.Aired.IsZero() && !e.Aired.After(now)
		if !asked && (len(q.Want) > 0 || q.Season != nil && e.Season != *q.Season || !e.Tracked || e.Pending || !aired || q.Season == nil && have[e.ID]) {
			continue
		}
		if film[e.ID] {
			if asked || q.Season != nil {
				notes = append(notes, e.Code()+" is a linked film; search for it in its own library")
			}
			continue
		}
		if by := holds(on, []uuid.UUID{e.ID}); by != nil {
			notes = append(notes, e.Code()+": "+(&Taken{*by}).Error())
			continue
		}
		eps = append(eps, e)
	}
	switch {
	case len(eps) > 0:
		return eps, ""
	case len(notes) > 3:
		return nil, strings.Join(notes[:3], "; ") + fmt.Sprintf("; and %d more like that", len(notes)-3)
	case len(notes) > 0:
		return nil, strings.Join(notes, "; ")
	case len(q.Want) > 0:
		return nil, "Those episodes aren't there any more"
	case q.Season != nil:
		return nil, "None of the season's episodes are both monitored and aired"
	}
	return nil, "Nothing is missing: every monitored episode that has aired is there"
}

// ready lists the indexers to ask, or refuses and says what is wrong.
func (s *Service) ready(ctx context.Context, lib metadata.Library, tr Trigger) ([]indexer.Listed, error) {
	use, what := indexer.ForAutomatic, "automatic"
	if tr == Choose {
		use, what = indexer.ForInteractive, "interactive"
	}
	ixs, err := s.indexers.Store().For(ctx, lib, use)
	if err != nil || len(ixs) > 0 {
		return ixs, err
	}
	all, err := s.indexers.Store().List(ctx)
	if err != nil {
		return nil, err
	}
	var why []string
	for _, l := range all {
		if l.Status != indexer.Healthy && slices.Contains(l.Settings.Libraries, lib) {
			why = append(why, l.Name+": "+l.Reason)
		}
	}
	if len(why) == 0 {
		return nil, refuse("No indexer is set up for %s searches in this library; see Settings › Indexers", what)
	}
	return nil, refuse("No indexer can be asked now. %s", strings.Join(why, "; "))
}

// hit is a search result with its indexer.
type hit struct {
	indexer.Result
	ix indexer.Listed
}

// candidate judges a result. ours is false for another title's release.
func (h hit) candidate(ctx context.Context, c *decision.Case, want []uuid.UUID) (out candidate, ours bool, err error) {
	d, err := c.Judge(ctx, h.release(), want)
	if err != nil {
		return candidate{}, false, err
	}
	switch min := h.ix.Settings.MinSeeders; {
	case h.Password:
		d = d.PassOver("Its archive needs a password")
	case min > 0 && h.Seeders != nil && *h.Seeders < min:
		d = d.PassOver(fmt.Sprintf("It has %d seeders, and %s is set to at least %d", *h.Seeders, h.ix.Name, min))
	}
	return candidate{Decision: d, indexer: h.ix.ID, priority: h.ix.Settings.Priority, key: releaseKey(h.GUID), link: h.DownloadURL, seeders: h.Seeders},
		d.Outcome(decision.CheckTitle) == decision.Passed && d.Outcome(decision.CheckEpisodes) != decision.Failed, nil
}

func (h hit) release() decision.Release {
	return decision.Release{Name: h.Name, Size: h.Size, Protocol: h.ix.Protocol, Published: h.Published, Indexer: h.ix.Name, Hash: h.Hash,
		Flags: h.Flags, Languages: h.Languages, IDs: h.IDs}
}

// asker asks one indexer during one search.
type asker struct {
	Asked
	ix      indexer.Listed
	asked   map[string]bool // queries
	guids   map[string]bool
	stopped bool
	err     error // of Curator, not the indexer
}

// problem notes what an indexer's error means for the search.
func (a *asker) problem(err error) {
	var not *indexer.NotNow
	var e *indexer.Error
	switch {
	case errors.As(err, &e):
		a.Problem = e.Reason
		a.stopped = e.Kind != indexer.Refused // it can't do this one
	case errors.As(err, &not):
		a.Problem, a.stopped = not.Reason, true
	case errors.Is(err, indexer.ErrNotFound):
		a.Problem, a.stopped = "it was removed", true
	default:
		a.err, a.stopped = err, true
	}
}

const maxPages = 3

// ask makes the queries and returns what is new.
func (a *asker) ask(ctx context.Context, s *Service, t target, round int) []hit {
	if a.ix.Caps == nil && !a.stopped {
		a.Requests++
		caps, err := s.indexers.ReadCaps(ctx, a.ix.ID)
		if err != nil {
			a.problem(err)
		} else {
			a.ix.Caps = &caps
		}
	}
	var out []hit
	for _, q := range t.queries(round, a.ix) {
		if k := fmt.Sprintf("%+v", q); a.asked[k] {
			continue
		} else {
			a.asked[k] = true
		}
		for range maxPages {
			if a.stopped || a.Requests >= budget {
				return out
			}
			a.Requests++
			p, err := s.indexers.Search(ctx, a.ix.ID, q)
			if err != nil {
				a.problem(err)
				break
			}
			for _, r := range p.Results {
				if !a.guids[r.GUID] {
					a.guids[r.GUID] = true
					a.Found++
					out = append(out, hit{r, a.ix})
				}
			}
			got := len(p.Results) + len(p.Skipped)
			q.Offset += got
			if got == 0 || p.Total > 0 && q.Offset >= p.Total || p.Total == 0 && got < pageSize {
				break
			}
		}
	}
	return out
}

// look asks the indexers round by round until everything needed was found,
// and judges what they have. It returns the title's own releases.
func (s *Service) look(ctx context.Context, c *decision.Case, t target, n need, ixs []indexer.Listed, choosing bool) ([]candidate, Report, error) {
	var rep Report
	as := make([]*asker, len(ixs))
	for i, ix := range ixs {
		as[i] = &asker{Asked: Asked{Name: ix.Name}, ix: ix, asked: map[string]bool{}, guids: map[string]bool{}}
	}
	want, left := n.eps, n
	var out []candidate
	for round := range numRounds {
		if len(out) > 0 && (round == byDate || choosing && round > byName) {
			break
		}
		hits := make([][]hit, len(as))
		var wg sync.WaitGroup
		for i, a := range as {
			wg.Go(func() { hits[i] = a.ask(ctx, s, t, round) })
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, rep, err
		}
		for i, a := range as {
			if a.err != nil {
				return nil, rep, a.err
			}
			for _, h := range hits[i] {
				rep.Found++
				cand, ours, err := h.candidate(ctx, c, want)
				if err != nil {
					return nil, rep, err
				}
				if !ours {
					rep.Others++
					if len(rep.Samples) < 5 {
						rep.Samples = append(rep.Samples, cand.Release.Name+": "+cand.Reason)
					}
					continue
				}
				out = append(out, cand)
				if cand.Verdict == decision.Grabbed || cand.Verdict == decision.Waiting {
					left = left.without(cand)
				}
			}
		}
		if choosing || round == byID && t.lib == metadata.LibraryAnime {
			continue // fansubs aren't found by ID
		}
		if left.empty() {
			break
		}
		t.eps = slices.DeleteFunc(slices.Clone(t.eps), func(e library.Episode) bool { return !slices.Contains(left.eps, e.ID) })
	}
	for _, a := range as {
		rep.Indexers = append(rep.Indexers, a.Asked)
	}
	return out, rep, nil
}

// later means a release can't be taken now, but may be then.
type later struct {
	reason string
	until  time.Time
}

func (e *later) Error() string { return e.reason }

// unfetched means the indexer didn't give the release's file.
type unfetched struct{ reason string }

func (e *unfetched) Error() string { return "It couldn't be fetched from the indexer: " + e.reason }

// clientsDown says why no client can take a protocol's downloads. until is
// zero if the user has to act first.
func (s *Service) clientsDown(ctx context.Context) (map[profile.Protocol]*later, error) {
	all, err := s.clients.Store().List(ctx)
	if err != nil {
		return nil, err
	}
	out := map[profile.Protocol]*later{}
	for _, p := range []profile.Protocol{profile.Usenet, profile.Torrent} {
		no := &downloadclient.NoClient{Protocol: p}
		var until time.Time
		up := false
		for _, l := range all {
			if l.Kind.Protocol() != p {
				continue
			}
			if len(l.Settings.Mappings) == 0 {
				no.Reasons = append(no.Reasons, l.Name+": add a download folder mapping")
				continue
			}
			// One that failed is tried again once its wait is over.
			if l.Status == downloadclient.Healthy || l.RetryAt != nil && !l.Paused && !l.RetryAt.After(s.store.now()) {
				up = true
			}
			if l.Status == downloadclient.BackingOff && l.RetryAt != nil && (until.IsZero() || l.RetryAt.Before(until)) {
				until = *l.RetryAt
			}
			no.Reasons = append(no.Reasons, l.Name+": "+l.Reason)
		}
		if !up {
			out[p] = &later{"It can't be downloaded: " + no.Error(), until}
		}
	}
	return out, nil
}

// maxFailures is how many releases may fail before a search gives up.
const maxFailures = 10

// fill takes the releases that meet the need, and stores why it didn't take
// the others.
func (s *Service) fill(ctx context.Context, title uuid.UUID, cs []candidate, n need, rep *Report) error {
	down, err := s.clientsDown(ctx)
	if err != nil {
		return err
	}
	on, err := s.store.active(ctx, s.store.db, title)
	if err != nil {
		return err
	}
	var pool, rest, taken []candidate
	for _, c := range cs {
		d := down[c.Release.Protocol]
		switch by := holds(on, c.episodes()); {
		case by != nil:
			c.Decision = c.PassOver((&Taken{*by}).Error())
		case d != nil && d.until.IsZero():
			c.Decision = c.PassOver(d.reason)
		}
		if c.Verdict == decision.Grabbed {
			pool = append(pool, c)
		} else {
			rest = append(rest, c)
		}
	}
	problem := func(c candidate, why string) { rep.Problems = append(rep.Problems, c.Release.Name+": "+why) }
	for _, c := range rest {
		if d := down[c.Release.Protocol]; d != nil && c.Reason == d.reason && len(rep.Problems) == 0 {
			problem(c, d.reason)
		}
	}
	fails := 0
	var broken error
	for fails < maxFailures && broken == nil {
		picks := choose(pool, n)
		if len(picks) == 0 {
			break
		}
		c := picks[0]
		pool = slices.DeleteFunc(pool, func(o candidate) bool { return o.indexer == c.indexer && o.key == c.key && o.offer == c.offer })
		if !c.asked {
			why, err := s.store.unwanted(ctx, title)
			if err != nil {
				return err
			}
			if why != "" {
				c.Decision = c.PassOver(why)
				rest = append(rest, c)
				problem(c, why)
				continue
			}
		}
		var d Download
		if wait := down[c.Release.Protocol]; wait != nil {
			err = wait
		} else {
			d, err = s.grab(ctx, c)
		}
		var wait *later
		var by *Taken
		var gone *unfetched
		switch {
		case errors.As(err, &wait):
			// Nothing worse is taken meanwhile.
			c.Decision = c.Postpone(wait.reason, wait.until)
			rest, taken, n = append(rest, c), append(taken, c), n.without(c)
			problem(c, wait.reason)
		case errors.As(err, &by), errors.As(err, &gone), library.IsStaged(err):
			if gone != nil {
				fails++
			}
			c.Decision = c.PassOver(err.Error())
			rest = append(rest, c)
			problem(c, err.Error())
		case err != nil:
			broken = err
			rest = append(rest, c) // see below
		case d.State == DownloadFailed:
			fails++
			problem(c, d.Reason)
		default:
			taken, n = append(taken, c), n.without(c)
			rep.Taken = append(rep.Taken, c.Release.Name)
			if d.State == Unclear {
				problem(c, d.Reason)
			}
		}
		if len(taken) > 0 {
			pool = slices.DeleteFunc(pool, func(o candidate) bool {
				if why := passedOver(o, taken); why != "" {
					o.Decision = o.PassOver(why)
					rest = append(rest, o)
					return true
				}
				return false
			})
		}
	}
	if broken != nil {
		return broken // the job runs again, and judges them again
	}
	for _, c := range pool {
		why := "Nothing it has is needed"
		if fails >= maxFailures {
			why = fmt.Sprintf("%d others failed before it, so this search stopped", fails)
		}
		c.Decision = c.PassOver(why)
		rest = append(rest, c)
	}
	// What still waits stays, also for an episode that was just taken: it may
	// be an upgrade by then.
	return s.store.keep(ctx, nil, title, rest)
}

// sendTime bounds handing a release to a client; the calls have their own
// shorter limits.
const sendTime = 3 * time.Minute

// clientRetry is how soon a release is tried again that no client could take.
const clientRetry = 10 * time.Minute

// grab takes one release: it fetches the file, claims the episodes, and sends
// it. A download that failed comes back without an error, with its reason.
func (s *Service) grab(ctx context.Context, c candidate) (Download, error) {
	if err := library.Live(ctx, s.store.db, c.TitleID); err != nil {
		return Download{}, err
	}
	on, err := s.store.active(ctx, s.store.db, c.TitleID)
	if err != nil {
		return Download{}, err
	}
	if by := holds(on, c.episodes()); by != nil {
		return Download{}, &Taken{*by} // before a grab is spent on it
	}
	var none *downloadclient.NoClient
	if err := s.clients.Ready(ctx, c.Library, c.Release.Protocol); errors.As(err, &none) {
		return Download{}, &later{"It can't be downloaded: " + none.Error(), s.store.now().Add(clientRetry)}
	} else if err != nil {
		return Download{}, err
	}
	f, err := s.indexers.Download(ctx, c.indexer, c.link)
	if err != nil {
		var not *indexer.NotNow
		var e *indexer.Error
		switch {
		case errors.As(err, &not) && not.Until != nil:
			return Download{}, &later{not.Error(), *not.Until}
		case errors.As(err, &not) && not.Status == indexer.LimitHit: // counted over any 24 hours
			return Download{}, &later{not.Error(), s.store.now().Add(time.Hour)}
		case errors.As(err, &not):
			return Download{}, &unfetched{not.Error()}
		case errors.As(err, &e) && e.Kind == indexer.LimitReached:
			return Download{}, &later{e.Error(), s.store.now().Add(max(e.RetryAfter, time.Hour))}
		case errors.As(err, &e):
			return Download{}, &unfetched{e.Error()}
		case errors.Is(err, indexer.ErrNotFound):
			return Download{}, &unfetched{"the indexer was removed"}
		}
		return Download{}, err
	}
	d, err := s.store.claim(ctx, c)
	if err != nil {
		return Download{}, err
	}
	// From here on it has to be seen through, also when Curator is stopping.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTime)
	defer cancel()
	sent, err := s.clients.Add(ctx, c.Library, c.Release.Protocol, downloadclient.Release{Name: c.Release.Name, Data: f.Data, Magnet: f.Magnet})
	var e *downloadclient.Error
	var wait error
	switch {
	case err == nil:
		d.State, d.ClientID, d.Client, d.ItemID = Downloading, &sent.Client, sent.Name, sent.ID
		if sent.Existed {
			d.Reason = "The client had it already"
		}
	case errors.As(err, &none):
		d.State, d.Reason = DownloadFailed, none.Error()
		wait = &later{none.Error(), s.store.now().Add(clientRetry)}
	case errors.As(err, &e) && e.Kind == downloadclient.Rejected:
		d.State, d.Reason, d.NeverAgain, d.Client = DownloadFailed, e.Error(), true, e.Client
	case errors.As(err, &e):
		d.State, d.Reason, d.Client = Unclear, e.Error(), e.Client
	default:
		d.State, d.Reason = Unclear, "Curator failed while sending it; look in the download client"
		s.log.Error("could not send a release", "release", c.Release.Name, "error", err)
	}
	s.log.Info("release taken", "title", c.Title, "release", c.Release.Name, "indexer", c.Release.Indexer, "client", d.Client, "state", string(d.State), "reason", d.Reason)
	if err := s.store.settle(ctx, d); err != nil {
		return d, err
	}
	return d, wait
}

// Take downloads a release the user picked from a search. One that a check
// speaks against needs a reason; one that is another title's is refused.
func (s *Service) Take(ctx context.Context, id uuid.UUID, reason string) (Download, error) {
	var o offer
	if err := s.store.db.NewSelect().Model(&o).Where("id = ?", id).Limit(1).Scan(ctx); err != nil {
		if noRows(err) {
			err = ErrNotFound
		}
		return Download{}, err
	}
	c, err := s.store.candidate(ctx, o)
	if err != nil {
		return Download{}, err
	}
	rules, err := s.decisions.Open(ctx, o.TitleID)
	if err != nil {
		return Download{}, err
	}
	// Things may have changed since the search.
	if c.Decision, err = rules.Again(ctx, c.Decision); err != nil {
		return Download{}, err
	}
	if c.Verdict == decision.Waiting && strings.TrimSpace(reason) == "" {
		reason = "Picked by hand, without the wait"
	}
	if c.Verdict != decision.Grabbed {
		if c.Decision, err = decision.Overrule(c.Decision, reason, s.store.now()); err != nil {
			return Download{}, err
		}
	}
	d, err := s.grab(ctx, c)
	var wait *later
	var by *Taken
	var gone *unfetched
	if errors.As(err, &wait) || errors.As(err, &by) || errors.As(err, &gone) {
		return d, refuse("%s", err)
	}
	return d, err
}
