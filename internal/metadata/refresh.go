package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

// Refresh jobs keep cached answers current and within the providers' terms
// (TMDB: refreshed or dropped within 6 months). Both run daily and
// schedule their own next run.
const (
	// JobRefreshChanges reads TMDB's change feeds and TVDB's /updates
	// since the last run and marks the matching cached titles for refresh.
	JobRefreshChanges = "metadata.refresh.changes"
	// JobRefreshSweep deletes expired answers and re-fetches cached titles
	// that are stale or near expiry and still used by an item.
	JobRefreshSweep = "metadata.refresh.sweep"

	// SettingLastChanges and SettingLastSweep hold what the last runs did,
	// with reasons for anything skipped or failed (for the System screen).
	SettingLastChanges = "metadata.refresh.last_changes"
	SettingLastSweep   = "metadata.refresh.last_sweep"

	// DefaultSweepBudget caps the titles one sweep re-fetches.
	DefaultSweepBudget = 500

	// tmdbFeedWindow and tvdbFeedWindow are how far back the feeds reach
	// (TMDB 14 days; TVDB keeps 90, Curator asks for at most 89).
	tmdbFeedWindow = 14 * day
	tvdbFeedWindow = 89 * day
	// nearExpiry: the sweep re-fetches titles this close to expiring.
	nearExpiry = 14 * day
)

// RegisterJobs registers the refresh handlers with r.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(JobRefreshChanges, s.RefreshChanges)
	r.Register(JobRefreshSweep, s.Sweep)
}

// ScheduleJobs queues the first run of each refresh job unless one is
// already queued or running; main calls it at startup.
func (s *Service) ScheduleJobs(ctx context.Context) error {
	now := s.now()
	if err := jobs.EnsureScheduled(ctx, s.store.db, JobRefreshChanges, now.Add(5*time.Minute)); err != nil {
		return err
	}
	return jobs.EnsureScheduled(ctx, s.store.db, JobRefreshSweep, now.Add(15*time.Minute))
}

// nextDaily is about a day after now, at a random minute, so installs
// don't all call the providers at the same moment.
func nextDaily(now time.Time) time.Time {
	return now.Add(23 * time.Hour).Add(time.Duration(rand.IntN(120)) * time.Minute)
}

// FeedState is what one provider's change feed did on the last run.
type FeedState struct {
	// Since is where the next run reads the feed from; zero before the
	// first run.
	Since time.Time `json:"since"`
	RanAt time.Time `json:"ran_at"`
	// Changed is how many IDs the feed listed; Expired how many cached
	// answers that marked for refresh.
	Changed int `json:"changed"`
	Expired int `json:"expired"`
	// Note says why the feed was skipped or failed; empty when it was read.
	Note string `json:"note,omitempty"`
}

// ChangesState is the SettingLastChanges value.
type ChangesState struct {
	TMDB FeedState `json:"tmdb"`
	TVDB FeedState `json:"tvdb"`
}

// LastChanges returns what the last change-feed run did.
func (s *Service) LastChanges(ctx context.Context) (ChangesState, error) {
	var st ChangesState
	_, err := getSetting(ctx, s.store.db, SettingLastChanges, &st)
	return st, err
}

// RefreshChanges is the JobRefreshChanges handler.
func (s *Service) RefreshChanges(ctx context.Context, job *jobs.Job) error {
	now := s.now()
	if err := jobs.ScheduleNext(ctx, s.store.db, job, nextDaily(now)); err != nil {
		return err
	}
	st, err := s.LastChanges(ctx)
	if err != nil {
		return err
	}
	var failed []string
	feeds := []struct {
		p      Provider
		window time.Duration
		st     *FeedState
		read   func(ctx context.Context, kind Kind, since time.Time) ([]string, error)
		res    map[Kind][]string
	}{
		{TMDB, tmdbFeedWindow, &st.TMDB, func(ctx context.Context, kind Kind, since time.Time) ([]string, error) {
			return s.tmdb.Changes(ctx, kind, since, now)
		}, map[Kind][]string{Series: {resTMDBSeries, resTMDBEpisodes}, Movie: {resTMDBMovie}}},
		{TVDB, tvdbFeedWindow, &st.TVDB, func(ctx context.Context, kind Kind, since time.Time) ([]string, error) {
			return s.tvdb.Updated(ctx, kind, since)
		}, map[Kind][]string{Series: {resTVDBSeries, resTVDBEpisodes}, Movie: {resTVDBMovie}}},
	}
	for _, f := range feeds {
		fs := f.st
		fs.RanAt, fs.Changed, fs.Expired, fs.Note = now, 0, 0, ""
		reason, err := s.unusable(ctx, f.p)
		if err != nil {
			return err
		}
		switch {
		case reason != "":
			// Since stays: once a key is set, the feed resumes from there
			// (or the sweep takes over if that's too long ago).
			fs.Note = "skipped: " + reason
			continue
		case fs.Since.IsZero():
			fs.Since = now
			fs.Note = "first run: the feed is read from now on; titles cached before now are kept current by the sweep"
			continue
		case now.Sub(fs.Since) > f.window:
			fs.Note = fmt.Sprintf("skipped: the last read was %s ago, further back than the %d days %s keeps; the sweep refreshes cached titles instead",
				now.Sub(fs.Since).Round(time.Hour), int(f.window/day), f.p.Name())
			fs.Since = now
			continue
		}
		var errs []error
		for _, kind := range []Kind{Series, Movie} {
			ids, err := f.read(ctx, kind, fs.Since)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s %s changes: %w", f.p.Name(), kind, err))
				continue
			}
			fs.Changed += len(ids)
			n, err := s.store.cacheExpireIDs(ctx, string(f.p), f.res[kind], ids, now)
			if err != nil {
				return err
			}
			fs.Expired += n
		}
		if len(errs) > 0 {
			// Since stays, so the next run reads these changes again.
			fs.Note = "failed: " + errors.Join(errs...).Error()
			failed = append(failed, fs.Note)
			continue
		}
		fs.Since = now
	}
	if err := putSetting(ctx, s.store.db, SettingLastChanges, st); err != nil {
		return err
	}
	for _, f := range feeds {
		s.log.Info("change feed", "provider", f.p, "changed", f.st.Changed, "expired", f.st.Expired, "note", f.st.Note)
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// cacheExpireIDs marks cached answers about ids for refresh: titles keyed
// by the ID and episode lists keyed "ID/ordering", in the given resources.
func (s *Store) cacheExpireIDs(ctx context.Context, provider string, resources, ids []string, now time.Time) (int, error) {
	total := 0
	for len(ids) > 0 {
		chunk := ids[:min(len(ids), 1000)]
		ids = ids[len(chunk):]
		res, err := s.db.NewUpdate().Table("metadata_cache").
			Set("refresh_after = ?", now).
			Where("provider = ? AND resource IN (?) AND split_part(key, '/', 1) IN (?) AND refresh_after > ?",
				provider, bun.List(resources), bun.List(chunk), now).
			Exec(ctx)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += int(n)
	}
	return total, nil
}

// SweepState is the SettingLastSweep value.
type SweepState struct {
	RanAt     time.Time `json:"ran_at"`
	Deleted   int       `json:"deleted"`   // expired answers removed
	Refreshed int       `json:"refreshed"` // titles and episode lists fetched again
	Failed    int       `json:"failed"`
	Skipped   int       `json:"skipped"`
	// Left is how many due answers didn't fit in this run's budget.
	Left int `json:"left"`
	// Notes give the reasons for failures and skips (the first few).
	Notes []string `json:"notes,omitempty"`
}

// LastSweep returns what the last sweep did.
func (s *Service) LastSweep(ctx context.Context) (SweepState, error) {
	var st SweepState
	_, err := getSetting(ctx, s.store.db, SettingLastSweep, &st)
	return st, err
}

// sweepRow is a cached answer due for a re-fetch.
type sweepRow struct {
	Provider string `bun:"provider"`
	Resource string `bun:"resource"`
	Key      string `bun:"key"`
	Language string `bun:"language"`
	Failures int    `bun:"failures"`
}

// Sweep is the JobRefreshSweep handler: it deletes answers past their
// expiry, then re-fetches, up to the budget, cached titles and episode
// lists that are stale or expire within 14 days and that an item still
// holds the ID of. Answers no item uses are left to expire and be deleted.
//
// Rows Curator can't refresh now (the provider has no key, or the copy is
// in a language Curator no longer asks for) are counted as skipped and
// never take the budget. A failed re-fetch pushes the row back (1, 2, 4…
// days, never past its expiry; see cacheFailed), so a title that keeps
// failing doesn't take the budget every day. A title the provider no
// longer has (404) is also flagged (Store.Dropped).
func (s *Service) Sweep(ctx context.Context, job *jobs.Job) error {
	now := s.now()
	if err := jobs.ScheduleNext(ctx, s.store.db, job, nextDaily(now)); err != nil {
		return err
	}
	st := SweepState{RanAt: now}
	var err error
	if st.Deleted, err = s.store.CacheSweep(ctx, now); err != nil {
		return err
	}
	note := func(format string, args ...any) {
		if len(st.Notes) < 10 {
			st.Notes = append(st.Notes, fmt.Sprintf(format, args...))
		}
	}

	// The (provider, language) pairs this Curator can refresh now.
	var usable []any
	for _, p := range []Provider{TMDB, TVDB, AniList} {
		reason, err := s.unusable(ctx, p)
		if err != nil {
			return err
		}
		if reason != "" {
			n, err := s.dueQuery(now).Where("c.provider = ?", string(p)).Count(ctx)
			if err != nil {
				return err
			}
			if n > 0 {
				st.Skipped += int(n)
				note("skipped %d %s titles: %s", n, p.Name(), reason)
			}
			continue
		}
		lang := ""
		switch p {
		case TMDB:
			lang = s.tmLang
		case TVDB:
			lang = s.lang
		}
		usable = append(usable, string(p), lang)
	}
	if len(usable) > 0 {
		pairs := strings.TrimSuffix(strings.Repeat("(?, ?), ", len(usable)/2), ", ")
		// Due rows in another language: Curator no longer asks for that
		// language, so they're left to expire.
		usableProviders := make([]string, 0, len(usable)/2)
		for i := 0; i < len(usable); i += 2 {
			usableProviders = append(usableProviders, usable[i].(string))
		}
		n, err := s.dueQuery(now).Where("c.provider IN (?)", bun.List(usableProviders)).
			Where("(c.provider, c.language) NOT IN ("+pairs+")", usable...).Count(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			st.Skipped += int(n)
			note("skipped %d titles cached in a language Curator no longer uses; they expire on their own", n)
		}

		var due []sweepRow
		q := s.dueQuery(now).Where("(c.provider, c.language) IN ("+pairs+")", usable...).
			OrderExpr("c.expires_at, c.provider, c.key")
		total, err := q.Count(ctx)
		if err != nil {
			return err
		}
		if err := q.Limit(int64(s.budget)).Scan(ctx, &due); err != nil {
			return err
		}
		st.Left = max(int(total)-len(due), 0)

		for _, r := range due {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p := Provider(r.Provider)
			err := s.refetch(ctx, r)
			if err == nil {
				st.Refreshed++
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errSkipRow) {
				st.Skipped++
			} else {
				st.Failed++
				note("%s %s %s: %v", p.Name(), r.Resource, r.Key, err)
			}
			if err := s.sweepFailed(ctx, r, err); err != nil {
				return err
			}
		}
	}
	if err := putSetting(ctx, s.store.db, SettingLastSweep, st); err != nil {
		return err
	}
	s.log.Info("cache sweep", "deleted", st.Deleted, "refreshed", st.Refreshed, "failed", st.Failed, "skipped", st.Skipped, "left", st.Left, "notes", st.Notes)
	return nil
}

// dueQuery selects cached titles and episode lists due for a re-fetch that
// an item still holds the ID of. A row pushed back after a failure is due
// only once its refresh_after passes, even near its expiry.
func (s *Service) dueQuery(now time.Time) *bun.SelectQuery {
	return s.store.db.NewSelect().TableExpr("metadata_cache AS c").
		Column("c.provider", "c.resource", "c.key", "c.language", "c.failures").
		Where(`(c.provider, c.resource) IN ((?, ?), (?, ?), (?, ?), (?, ?), (?, ?), (?, ?), (?, ?))`,
			string(TMDB), resTMDBSeries, string(TMDB), resTMDBMovie, string(TMDB), resTMDBEpisodes,
			string(TVDB), resTVDBSeries, string(TVDB), resTVDBMovie, string(TVDB), resTVDBEpisodes, string(AniList), resAniList).
		Where("(c.refresh_after <= ? OR (c.failures = 0 AND c.expires_at <= ?))", now, now.Add(nearExpiry)).
		Where(`EXISTS (SELECT 1 FROM metadata_ids AS i WHERE i.provider = c.provider
			AND i.provider_id = split_part(c.key, '/', 1)
			AND (c.resource = ? OR i.kind = CASE WHEN c.resource = 'movie' THEN 'movie' ELSE 'series' END))`, resAniList)
}

// sweepFailed pushes a row that couldn't be refreshed back, and flags a
// title the provider says it no longer has.
func (s *Service) sweepFailed(ctx context.Context, r sweepRow, cause error) error {
	now := s.now()
	reason := cause.Error()
	if errors.Is(cause, provider.ErrNotFound) {
		p := Provider(r.Provider)
		switch r.Resource {
		case resTMDBEpisodes, resTVDBEpisodes:
			// An episode list can 404 because an episode group or
			// season type went; the title's own row flags the title.
			reason = fmt.Sprintf("%s no longer has this episode list: %v", p.Name(), cause)
		default:
			kind := Series
			if r.Resource == resTMDBMovie || r.Resource == resTVDBMovie {
				kind = Movie
			} else if p == AniList {
				kind = s.cachedKind(ctx, CacheKey{Provider: r.Provider, Resource: r.Resource, Key: r.Key, Language: r.Language})
			}
			var err error
			if reason, err = s.store.markDropped(ctx, kind, ID{Provider: p, Value: r.Key}, now); err != nil {
				return err
			}
			s.log.Warn("a provider dropped a title", "provider", p, "id", r.Key, "kind", kind, "reason", reason)
		}
	}
	return s.store.cacheFailed(ctx, sweepKey(r), reason, r.Failures+1, now)
}

func sweepKey(r sweepRow) CacheKey {
	return CacheKey{Provider: r.Provider, Resource: r.Resource, Key: r.Key, Language: r.Language}
}

// cachedKind is the kind of the title cached under k (AniList's key has no
// kind); Series if it can't be read.
func (s *Service) cachedKind(ctx context.Context, k CacheKey) Kind {
	c, err := s.store.CacheGet(ctx, k, s.now())
	var t Title
	if err != nil || json.Unmarshal(c.Payload, &t) != nil || !t.Kind.valid() {
		return Series
	}
	return t.Kind
}

// errSkipRow means a cached answer isn't one this Curator can refresh; it's
// pushed back like a failure and left to expire.
var errSkipRow = errors.New("not refreshable here")

// refetch fetches one cached answer again and stores it.
func (s *Service) refetch(ctx context.Context, r sweepRow) error {
	p := Provider(r.Provider)
	k := sweepKey(r)
	var v any
	var err error
	switch r.Resource {
	case resTMDBEpisodes, resTVDBEpisodes:
		id, ordering, ok := strings.Cut(r.Key, "/")
		if !ok {
			return errSkipRow
		}
		v, err = s.fetchEpisodes(ctx, ID{Provider: p, Value: id}, ordering, r.Language)
	default:
		kind := Series
		if r.Resource == resTMDBMovie {
			kind = Movie
		}
		if p == AniList {
			// The kind isn't in the key; the stored copy has it.
			c, cerr := s.store.CacheGet(ctx, k, s.now())
			var t Title
			if cerr != nil || json.Unmarshal(c.Payload, &t) != nil {
				return errSkipRow
			}
			kind = t.Kind
		}
		v, err = s.fetchTitle(ctx, kind, ID{Provider: p, Value: r.Key}, r.Language)
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	pol := titlePolicy[p]
	return s.store.CachePut(ctx, k, payload, "", s.now(), pol.refresh, pol.expire)
}

// maxRefreshBackoff caps how far one failure pushes a row back.
const maxRefreshBackoff = 32 * day

// refreshBackoff is how long the sweep waits after the nth failure in a
// row: 1, 2, 4… days, at most maxRefreshBackoff.
func refreshBackoff(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	if n > 6 {
		return maxRefreshBackoff
	}
	return min(day<<(n-1), maxRefreshBackoff)
}

// cacheFailed records the nth failure in a row to refresh k and pushes its
// refresh_after back by refreshBackoff(n), never past expires_at (which it
// leaves alone: provider terms).
func (s *Store) cacheFailed(ctx context.Context, k CacheKey, reason string, n int, now time.Time) error {
	_, err := s.db.NewUpdate().Table("metadata_cache").
		Set("failures = ?", n).
		Set("last_error = ?", reason).
		Set("refresh_after = LEAST(?, expires_at)", now.Add(refreshBackoff(n))).
		Where("provider = ? AND resource = ? AND key = ? AND language = ?", k.Provider, k.Resource, k.Key, k.Language).
		Exec(ctx)
	return err
}

// Dropped is a title an item holds the ID of that its provider no longer
// has.
type Dropped struct {
	Kind      Kind
	ID        ID
	Reason    string // what happened, and which providers still have it
	NoticedAt time.Time
}

type droppedRow struct {
	bun.BaseModel `bun:"table:metadata_dropped"`
	Provider      string    `bun:"provider,pk"`
	Kind          string    `bun:"kind,pk"`
	ProviderID    string    `bun:"provider_id,pk"`
	Reason        string    `bun:"reason"`
	NoticedAt     time.Time `bun:"noticed_at"`
}

// markDropped flags id as dropped by its provider, suggesting the
// providers the item still has IDs from, and returns the reason.
func (s *Store) markDropped(ctx context.Context, kind Kind, id ID, now time.Time) (string, error) {
	reason := fmt.Sprintf("%s no longer has %s %s (not found when refreshing)", id.Provider.Name(), kind, id.Value)
	if item, err := s.Find(ctx, kind, id); err == nil {
		var others []string
		for _, o := range item.IDs {
			if o.Provider != id.Provider && slices.Contains(SearchProviders, o.Provider) {
				others = append(others, o.String())
			}
		}
		if len(others) > 0 {
			reason += "; still listed at " + strings.Join(others, ", ")
		} else {
			reason += "; no other provider Curator fetches from has an ID for it yet"
		}
	} else if !errors.Is(err, ErrUnknownItem) {
		return "", err
	}
	r := droppedRow{Provider: string(id.Provider), Kind: string(kind), ProviderID: id.Value, Reason: reason, NoticedAt: now}
	_, err := s.db.NewInsert().Model(&r).On("CONFLICT (provider, kind, provider_id) DO UPDATE").Set("reason = EXCLUDED.reason").Exec(ctx)
	return reason, err
}

// clearDropped removes the flag when the provider has the title again.
func (s *Store) clearDropped(ctx context.Context, kind Kind, id ID) error {
	_, err := s.db.NewDelete().Model((*droppedRow)(nil)).
		Where("provider = ? AND kind = ? AND provider_id = ?", string(id.Provider), string(kind), id.Value).Exec(ctx)
	return err
}

// DroppedReason says why id is flagged as dropped by its provider, or "".
func (s *Store) DroppedReason(ctx context.Context, kind Kind, id ID) (string, error) {
	var out []string
	err := s.db.NewSelect().Model((*droppedRow)(nil)).Column("reason").
		Where("provider = ? AND kind = ? AND provider_id = ?", string(id.Provider), string(kind), id.Value).Scan(ctx, &out)
	if err != nil || len(out) == 0 {
		return "", err
	}
	return out[0], nil
}

// Dropped lists titles their provider no longer has, oldest first.
func (s *Store) Dropped(ctx context.Context) ([]Dropped, error) {
	var rows []droppedRow
	if err := s.db.NewSelect().Model(&rows).Order("noticed_at", "provider", "provider_id").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]Dropped, len(rows))
	for i, r := range rows {
		out[i] = Dropped{Kind: Kind(r.Kind), ID: ID{Provider: Provider(r.Provider), Value: r.ProviderID}, Reason: r.Reason, NoticedAt: r.NoticedAt}
	}
	return out, nil
}
