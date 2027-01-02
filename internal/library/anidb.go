package library

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
	al "github.com/KRDucky/curator/internal/metadata/anilist"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

// AniDB is what Curator has stored of AniDB, and its queue; *anidbapi.Service
// satisfies it. Nothing here makes a request: AniDB allows few, so an answer
// may come days after it was wanted.
type AniDB interface {
	// Unavailable says why AniDB can't be asked at all; "" when it can.
	Unavailable(ctx context.Context) (string, error)
	// Anime returns the stored details, or metadata.ErrNotCached.
	Anime(ctx context.Context, id metadata.ID) (metadata.Title, error)
	// Want queues details that are missing or due; with refresh, fresh ones too.
	Want(ctx context.Context, ids []metadata.ID, p anidbapi.Priority, refresh bool) error
	// Named finds anime by any of their names; ok is false without a title list.
	Named(ctx context.Context, name string) (found []anidbapi.Named, ok bool, err error)
}

// Opened moves a title the user opened to the front of AniDB's queue. Only
// one entry is asked for: the one its episodes come from, or the only one it's
// linked to. A series from elsewhere with an entry for every season gets none.
func (s *Service) Opened(ctx context.Context, t Title, refresh bool) error {
	if s.anidb == nil || s.items == nil || !t.Library.Anime() {
		return nil
	}
	var id metadata.ID
	if src := t.EpisodeSource(); src.Provider == metadata.AniDB {
		id = src
	} else if src.Provider == metadata.AniList {
		m, why, err := s.entryOf(ctx, t, src)
		if err != nil || why != "" {
			return err
		}
		id = metadata.ID{Provider: metadata.AniDB, Value: strconv.Itoa(m.AniDBID)}
	} else {
		item, err := s.items.Get(ctx, t.ItemID)
		if err != nil {
			return err
		}
		for _, i := range item.IDs {
			if i.Provider != metadata.AniDB {
				continue
			}
			if id.Value != "" {
				return nil
			}
			id = i
		}
		if id.Value == "" {
			return nil
		}
	}
	return s.anidb.Want(ctx, []metadata.ID{id}, anidbapi.Opened, refresh)
}

// AniDBLinks lists the AniDB entries the library's episodes come from: one for
// each series from AniList or AniDB itself.
func (s *Service) AniDBLinks(ctx context.Context) ([]anidbapi.Link, error) {
	// Only titles from AniList need the lists.
	var ix *animelists.Index
	if s.anime != nil {
		ix, _ = s.anime.Index()
	}
	var rows []struct {
		SourceProvider metadata.Provider
		SourceID       string
		ProviderID     string
		Airing         bool
	}
	err := s.store.db.NewRaw(`SELECT t.source_provider, t.source_id, m.provider_id, EXISTS (
			SELECT 1 FROM metadata_ids o JOIN metadata_cache c ON c.provider = o.provider AND c.key = o.provider_id
			WHERE o.item_id = t.item_id AND c.resource IN ('tv', 'series', 'media', 'anime')
			AND c.payload ->> 'Status' IN ('airing', 'upcoming')) AS airing
		FROM titles t JOIN metadata_ids m ON m.item_id = t.item_id
		WHERE t.library = 'anime' AND t.episode_provider = '' AND m.provider = 'anidb'
		AND (t.source_provider = 'anilist' OR t.source_provider = 'anidb' AND t.source_id = m.provider_id)
		-- An ended one whose episodes all have a name and a date needs nothing more.
		AND (COALESCE((SELECT c.payload ->> 'Status' FROM metadata_cache c WHERE c.provider = t.source_provider AND c.resource IN ('media', 'anime') AND c.key = t.source_id LIMIT 1), '') <> 'ended'
			OR NOT EXISTS (SELECT 1 FROM episodes e WHERE e.title_id = t.id AND NOT e.pending)
			OR EXISTS (SELECT 1 FROM episodes e WHERE e.title_id = t.id AND NOT e.pending AND (e.name = '' OR e.aired IS NULL)))
		ORDER BY t.added_at, t.id, m.provider_id`).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list AniDB links: %w", err)
	}
	var out []anidbapi.Link
	for _, r := range rows {
		id := metadata.ID{Provider: metadata.AniDB, Value: r.ProviderID}
		if r.SourceProvider == metadata.AniDB {
			out = append(out, anidbapi.Link{ID: id, Airing: r.Airing})
			continue
		}
		if ix == nil {
			continue
		}
		found := ix.Lookup(metadata.Series, metadata.ID{Provider: metadata.AniList, Value: r.SourceID})
		if len(found) == 1 && strconv.Itoa(found[0].AniDBID) == r.ProviderID {
			out = append(out, anidbapi.Link{ID: id, Airing: r.Airing})
		}
	}
	return out, nil
}

// AniDBAnswered queues the titles that take their episodes from an anime.
func (s *Service) AniDBAnswered(ctx context.Context, id metadata.ID) error {
	var titles []uuid.UUID
	err := s.store.db.NewRaw(`SELECT t.id FROM titles t JOIN metadata_ids m ON m.item_id = t.item_id
		WHERE t.kind = 'series' AND t.episode_provider = '' AND m.provider = 'anidb' AND m.provider_id = ?
			AND (t.source_provider = 'anilist' OR t.source_provider = 'anidb' AND t.source_id = m.provider_id)`, id.Value).Scan(ctx, &titles)
	if err != nil {
		return fmt.Errorf("find titles of %s: %w", id, err)
	}
	for _, t := range titles {
		if err := jobs.EnqueueOnce(ctx, s.store.db, JobAniDBEpisodes, rescanTitlePayload{Title: t}); err != nil {
			return err
		}
	}
	return nil
}

// Prefix the requested tracking mode until the first successful folder read.
const waitingForFiles = "await-files:"

// waitingOnFolder says whether the title's folder is still to be read for the
// first time.
func (s *Store) waitingOnFolder(ctx context.Context, id uuid.UUID) (bool, error) {
	var waiting bool
	if err := s.db.NewRaw("SELECT EXISTS (SELECT FROM late_episodes WHERE title_id = ? AND track LIKE ?)", id, waitingForFiles+"%").Scan(ctx, &waiting); err != nil {
		return false, err
	}
	return waiting, nil
}

func (s *Store) filesRead(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.NewRaw("UPDATE late_episodes SET track = substr(track, ?) WHERE title_id = ? AND track LIKE ?", len(waitingForFiles)+1, id, waitingForFiles+"%").Exec(ctx)
	return err
}

// trackLate remembers how to track a title's episodes once they're known.
func (s *Store) trackLate(ctx context.Context, title uuid.UUID, mode TrackMode) error {
	_, err := s.db.NewRaw("INSERT INTO late_episodes (title_id, track) VALUES (?, ?) ON CONFLICT (title_id) DO NOTHING", title, string(mode)).Exec(ctx)
	return err
}

// entryOf is the anime entry the mapping lists have for a title's AniList ID, if
// its item still holds the link. why says why there's none.
func (s *Service) entryOf(ctx context.Context, t Title, id metadata.ID) (m animelists.Match, why string, err error) {
	if s.anime == nil || s.items == nil {
		return m, "the anime lists aren't used here", nil
	}
	ix, reason := s.anime.Index()
	if ix == nil {
		return m, reason, nil
	}
	found := ix.Lookup(t.Kind, id)
	if len(found) != 1 || found[0].AniDBID == 0 {
		return m, fmt.Sprintf("the anime lists don't link %s to AniDB", tagText(id)), nil
	}
	m = found[0]
	item, err := s.items.Get(ctx, t.ItemID)
	if err != nil {
		return m, "", err
	}
	if id := (metadata.ID{Provider: metadata.AniDB, Value: strconv.Itoa(m.AniDBID)}); !item.Has(id) {
		return m, fmt.Sprintf("%s isn't one of this title's IDs", tagText(id)), nil
	}
	return m, "", nil
}

// syncAniList gives an AniList title its episodes. AniDB's list is the better
// one and is used once it's there; until then AniList's own count numbers them.
// n is how many episodes the title has from it; note is always set.
func (s *Service) syncAniList(ctx context.Context, t Title) (n int, note string, err error) {
	return s.syncAniListFrom(ctx, t, true)
}

// syncAniListFrom only uses AniList's count if count is set.
func (s *Service) syncAniListFrom(ctx context.Context, t Title, count bool) (n int, note string, err error) {
	if t.Kind != metadata.Series || !entrySource(t.EpisodeSource().Provider) {
		return 0, "Its episodes don't come from AniList or AniDB.", nil
	}
	if waiting, err := s.store.waitingOnFolder(ctx, t.ID); err != nil {
		return 0, "", err
	} else if waiting {
		return 0, "Rescan the title folder before numbering its episodes.", nil
	}
	if id := t.EpisodeSource(); id.Provider == metadata.AniDB {
		b, why, err := s.aniDBDetails(ctx, id, anidbapi.Rest)
		if err != nil || why != "" {
			return 0, why, err
		}
		if !hasRegular(b.Seasons) {
			return 0, "AniDB lists no episodes for it yet.", nil
		}
		n, _, err := s.saveAniList(ctx, t, s.listed(t.Kind, id), b.Seasons, &id, b)
		return n, fmt.Sprintf("Its episodes come from %s.", tagText(id)), err
	}
	m, noLink, err := s.entryOf(ctx, t, t.Source())
	if err != nil {
		return 0, "", err
	}
	_, b, err := s.meta.Get(ctx, t.Kind, t.Source())
	if errors.Is(err, provider.ErrNotFound) {
		return 0, "AniList no longer has this title, so AniDB's episodes can't be checked against it. They weren't used.", nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", uncheckedError{err}
	}
	id := metadata.ID{Provider: metadata.AniDB, Value: strconv.Itoa(m.AniDBID)}
	var seasons []metadata.Season
	why := "AniDB has no episodes for it: " + noLink + "."
	if noLink == "" {
		if seasons, why, err = s.aniDBSeasons(ctx, id, b); err != nil {
			return 0, "", err
		}
	}
	if seasons != nil {
		n, _, err := s.saveAniList(ctx, t, m, seasons, &id, b)
		return n, fmt.Sprintf("Its episodes come from %s at AniDB.", tagText(id)), err
	}
	if !count {
		return 0, why, nil
	}
	if seasons = b.Seasons; len(flatten(seasons)) == 0 { // stored before Curator read them
		seasons = al.Episodes(t.SourceID, b.EpisodeCount, b.Runtime)
	}
	if len(seasons) == 0 {
		return 0, "AniList doesn't say how many episodes it has. " + why, nil
	}
	n, kept, err := s.saveAniList(ctx, t, m, seasons, nil, b)
	if err != nil {
		return 0, "", err
	}
	if kept != "" {
		return n, kept + " " + why, nil
	}
	return n, "Its episodes are numbered by AniList, which doesn't always have names and air dates. " + why, nil
}

// aniDBSeasons is the stored list of an AniDB entry, if it fits what AniList
// says; b is that. Without one it asks for it. why says why there's none.
func (s *Service) aniDBSeasons(ctx context.Context, id metadata.ID, b metadata.Title) (seasons []metadata.Season, why string, err error) {
	if s.anidb == nil {
		return nil, "AniDB isn't used here.", nil
	}
	a, err := s.anidb.Anime(ctx, id)
	if errors.Is(err, metadata.ErrNotCached) {
		why, err := s.anidb.Unavailable(ctx)
		if err != nil {
			return nil, "", err
		}
		if why != "" {
			return nil, "AniDB can't be asked for more: " + why + ".", nil
		}
		if err := s.anidb.Want(ctx, []metadata.ID{id}, anidbapi.Rest, false); err != nil {
			return nil, "", err
		}
		return nil, "More may come from AniDB, which Curator asks slowly, so it can take a day or more; Settings shows the queue.", nil
	}
	if err != nil {
		return nil, "", err
	}
	// The link is one list's word, so the two records have to fit.
	regular := 0
	for _, e := range flatten(a.Seasons) {
		if e.Season == 1 {
			regular++
		}
	}
	switch {
	case !yearsFit(a, b):
		return nil, fmt.Sprintf("The linked %s is %s, which doesn't look like %s. Its episodes weren't used.", tagText(id), nameYear(a), nameYear(b)), nil
	case b.EpisodeCount > 0 && regular > b.EpisodeCount:
		return nil, fmt.Sprintf("%s lists %d episodes and AniList %d, so they count differently. AniDB's episodes weren't used.", tagText(id), regular, b.EpisodeCount), nil
	case regular == 0:
		return nil, "AniDB lists no episodes for it yet.", nil
	}
	return a.Seasons, "", nil
}

// saveAniList stores an AniList title's episodes. from is the AniDB entry they
// come from; nil means AniList's own count, which is only used if the title
// has no better list and the files don't number it otherwise. kept says so.
func (s *Service) saveAniList(ctx context.Context, t Title, m animelists.Match, seasons []metadata.Season, from *metadata.ID, b metadata.Title) (n int, kept string, err error) {
	var res SyncResult
	err = s.store.HoldFiles(ctx, t.ID, func(ctx context.Context) error {
		return s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if from != nil {
				// The link is held until the episodes are in, so it can't be removed
				// in between. It comes before the title, as in a merge of two items.
				var linked uuid.UUID
				err := tx.NewRaw("SELECT item_id FROM metadata_ids WHERE item_id = ? AND kind = ? AND provider = ? AND provider_id = ? FOR SHARE",
					t.ItemID, string(metadata.Series), string(from.Provider), from.Value).Scan(ctx, &linked)
				if db.IsNoRows(err) {
					return refuse("its link to AniDB was removed meanwhile")
				}
				if err != nil {
					return err
				}
			}
			var now Title
			if err := tx.NewSelect().Model(&now).Where("id = ?", t.ID).For("UPDATE").Scan(ctx); err != nil {
				return err
			}
			if now.EpisodeSource() != t.EpisodeSource() || now.ItemID != t.ItemID {
				return refuse("the title's metadata source changed meanwhile")
			}
			var have []Episode
			if err := tx.NewSelect().Model(&have).Where("title_id = ?", t.ID).Scan(ctx); err != nil {
				return err
			}
			withFile, err := episodesWithFiles(ctx, tx, t.ID)
			if err != nil {
				return err
			}
			season := seasonFor(m, have, withFile)
			if from == nil {
				if n, kept = keepsList(have, withFile, season, len(seasons[0].Episodes)); kept != "" {
					return nil
				}
				if b.Status == metadata.StatusAiring && !slices.ContainsFunc(seasons[0].Episodes, func(e metadata.Episode) bool { return !e.Aired.IsZero() }) {
					var future bool
					if err := tx.NewRaw("SELECT EXISTS (SELECT 1 FROM late_episodes WHERE title_id = ? AND track = ?)", t.ID, string(TrackFuture)).Scan(ctx, &future); err != nil {
						return err
					}
					if future {
						kept = "You chose future episodes only, and AniList has no air dates yet, so its episodes wait for them."
						return nil
					}
				}
			}
			var mode TrackMode
			if err := tx.NewRaw("DELETE FROM late_episodes WHERE title_id = ? RETURNING track", t.ID).Scan(ctx, &mode); err != nil && !db.IsNoRows(err) {
				return err
			}
			if mode == TrackFirstSeason {
				mode = TrackAll // an entry is one season
			}
			placed := inSeason(seasons, season)
			if res, err = syncEpisodes(ctx, tx, now, placed, mode, s.now()); err != nil {
				return err
			}
			if err := trackFirstList(ctx, tx, now, have, placed, mode, s.now()); err != nil {
				return err
			}
			n = len(flatten(seasons))
			if from == nil && mode == TrackFuture {
				// An episode without a date isn't a future one if later ones aired.
				_, err = tx.NewRaw("UPDATE episodes SET tracked = false WHERE title_id = ? AND season = ? AND aired IS NULL AND NOT pending AND number <= ?",
					t.ID, season, airedUpTo(seasons[0].Episodes, b.Status, s.now())).Exec(ctx)
			}
			return err
		})
	})
	if err != nil || kept != "" {
		return n, kept, err
	}
	if res.Added+res.Filled > 0 {
		// Files that only had an absolute number can be placed now.
		if err := jobs.EnqueueOnce(ctx, s.store.db, JobRescanTitle, rescanTitlePayload{Title: t.ID}); err != nil {
			return 0, "", err
		}
	}
	if res.Added+res.Updated+res.Filled+res.Removed > 0 {
		var notes []string
		s.queueAutomaticNFO(ctx, t, &notes)
	}
	return n, "", nil
}

// trackFirstList tracks the episodes made for files before there was a list, as
// if they had come with it. Until then they're untracked.
func trackFirstList(ctx context.Context, tx bun.IDB, t Title, had []Episode, seasons []metadata.Season, mode TrackMode, now time.Time) error {
	made := map[[2]int]uuid.UUID{}
	for _, e := range had {
		if !e.Pending {
			return nil // not the first list
		}
		made[[2]int{e.Season, e.Number}] = e.ID
	}
	var ids []uuid.UUID
	for _, e := range flatten(seasons) {
		if id, ok := made[[2]int{e.Season, e.Number}]; ok && trackNew(t, mode, e, now) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.NewUpdate().Model((*Episode)(nil)).Set("tracked = true").Where("id IN (?)", bun.List(ids)).Exec(ctx)
	return err
}

// counted reports whether an episode comes from AniList's count, and not from a
// list of episodes.
func (e Episode) counted() bool { return !e.Pending && strings.HasPrefix(e.SourceID, "anilist-") }

// keepsList says why AniList's count of episodes isn't used for a title, and
// how many listed episodes it has already.
func keepsList(have []Episode, withFile map[uuid.UUID]bool, season, count int) (n int, why string) {
	filed, fits := false, false
	for _, e := range have {
		if !e.Pending && e.Note == "" && e.SourceID != "" && !e.counted() {
			n++
		}
		if e.Season > 0 && (e.Pending || withFile[e.ID]) {
			filed = true
			fits = fits || e.Season == season && e.Number <= count
		}
	}
	if n > 0 {
		return n, "Its episodes stay as they are, from the list it got before."
	}
	if filed && !fits {
		return 0, fmt.Sprintf("AniList counts episodes 1 to %d, but the files are numbered otherwise, so its episodes weren't used.", count)
	}
	return 0, ""
}

// airedUpTo is the number of the last episode known to have aired.
func airedUpTo(eps []metadata.Episode, st metadata.Status, now time.Time) int {
	if st == metadata.StatusEnded {
		return len(eps)
	}
	last := 0
	for _, e := range eps {
		switch {
		case e.Aired.IsZero():
		case e.Aired.After(now):
			return max(last, e.Number-1)
		default:
			last = e.Number
		}
	}
	return last
}

// queueAniList queues the AniList series whose episodes may have something
// new: those without any, those still airing, and those whose details were
// stored before Curator read AniList's dates and names.
func (s *Service) queueAniList(ctx context.Context) error {
	var titles []uuid.UUID
	err := s.store.db.NewRaw(`SELECT t.id FROM titles t
		LEFT JOIN metadata_cache c ON c.provider = 'anilist' AND c.resource = 'media' AND c.key = t.source_id AND c.language = ''
		WHERE t.kind = 'series' AND t.source_provider = 'anilist' AND t.episode_provider = '' AND (
			NOT EXISTS (SELECT 1 FROM episodes e WHERE e.title_id = t.id AND NOT e.pending)
			OR c.payload ->> 'Status' IN ('airing', 'upcoming')
			OR jsonb_typeof(c.payload -> 'Seasons') IS DISTINCT FROM 'array' AND (c.payload ->> 'EpisodeCount')::int > 0)
		ORDER BY t.added_at, t.id`).Scan(ctx, &titles)
	if err != nil {
		return fmt.Errorf("find AniList series: %w", err)
	}
	for _, t := range titles {
		if err := jobs.EnqueueOnce(ctx, s.store.db, JobAniDBEpisodes, rescanTitlePayload{Title: t}); err != nil {
			return err
		}
	}
	return nil
}

// uncheckedError: AniDB's episodes are there, but AniList couldn't be read to
// check that they're this title's.
type uncheckedError struct{ err error }

func (e uncheckedError) Error() string {
	return "AniDB's episodes couldn't be checked against AniList: " + e.err.Error()
}
func (e uncheckedError) Unwrap() error { return e.err }

// syncAniListOrLater is syncAniListFrom for work that shouldn't fail because AniList
// can't be read right now: a job tries again.
func (s *Service) syncAniListOrLater(ctx context.Context, t Title, count bool) (int, string, error) {
	n, note, err := s.syncAniListFrom(ctx, t, count)
	if later := (uncheckedError{}); errors.As(err, &later) {
		s.log.Warn("episodes from AniDB not checked yet", "title", t.Name, "error", err)
		return 0, "AniList can't be read right now, so AniDB's episodes couldn't be checked. Curator tries again.",
			jobs.EnqueueOnce(ctx, s.store.db, JobAniDBEpisodes, rescanTitlePayload{Title: t.ID})
	}
	return n, note, err
}

// seasonFor is the number an entry's regular episodes get. AniDB has none:
// each season is an anime of its own. The lists say which season it is at
// TVDB, which is also what releases use. That only counts if the entry starts
// that season, or its episode numbers would be others. Files numbered as
// season 1 outweigh it, and otherwise episodes keep the season they have.
func seasonFor(m animelists.Match, have []Episode, withFile map[uuid.UUID]bool) int {
	season := 1
	if p := m.TVDB; p != nil && p.Season.Set && !p.Season.Absolute && p.Season.Number > 0 && p.Offset == 0 {
		season = p.Season.Number
	}
	if season == 1 {
		return 1
	}
	in := func(n int, ok func(Episode) bool) bool {
		return slices.ContainsFunc(have, func(e Episode) bool { return e.Season == n && ok(e) })
	}
	filed := func(e Episode) bool { return e.Pending || withFile[e.ID] }
	first, later := in(1, filed), in(season, filed)
	if first == later { // the files don't say
		listed := func(e Episode) bool { return !e.Pending }
		first, later = in(1, listed), in(season, listed)
	}
	if first && !later {
		return 1
	}
	return season
}

// inSeason moves the regular episodes into a season.
func inSeason(in []metadata.Season, season int) []metadata.Season {
	out := slices.Clone(in)
	for i := range out {
		if out[i].Number != 1 {
			continue
		}
		out[i].Number, out[i].Episodes = season, slices.Clone(out[i].Episodes)
		for j := range out[i].Episodes {
			out[i].Episodes[j].Season = season
		}
	}
	return out
}

// matchAniDB looks a folder's name up in AniDB's title list, which has every
// anime in all languages and with synonyms. was is what the search came to.
// The name is evidence, not proof: one anime has to have it, the lists have to
// lead it to one title, and neither the year nor the files may disagree.
func (s *Service) matchAniDB(ctx context.Context, lib metadata.Library, name FolderName, folder string, files []foundFile, was Identity) (Identity, error) {
	if s.anidb == nil {
		return was, nil
	}
	found, ok, err := s.anidb.Named(ctx, name.Title)
	if err != nil {
		if ctx.Err() != nil {
			return was, err
		}
		s.log.Warn("AniDB title list not used", "error", err)
		return was, nil
	}
	if !ok || len(found) == 0 {
		return was, nil
	}
	l, err := s.newLookup(ctx, lib)
	if err != nil {
		return was, err
	}
	review := func(cands []Candidate, format string, args ...any) (Identity, error) {
		return Identity{Candidates: cands, Notes: was.Notes, Reason: fmt.Sprintf(format, args...)}, nil
	}
	if len(found) > 1 {
		var names []string
		var cands []Candidate
		for _, f := range found[:min(len(found), 5)] {
			names = append(names, fmt.Sprintf("%s (%s)", f.Name, tagText(f.ID)))
			r, err := l.find(ctx, f.ID)
			if err != nil {
				return was, err
			}
			if r.found {
				cands = r.candidates(cands)
			}
		}
		return review(cands, "%d anime at AniDB are named %q: %s; pick one, or add an ID tag to the folder name", len(found), name.Title, strings.Join(names, ", "))
	}
	a := found[0]
	r, err := l.find(ctx, a.ID)
	if err != nil {
		return was, err
	}
	if !r.found {
		return review(was.Candidates, "%q is %s at AniDB (%s), but that doesn't lead to a %s Curator can look up: %s", name.Title, a.Name, tagText(a.ID), kindSingular(lib.Kind()), r.why)
	}
	cands := r.candidates(nil)
	if len(r.also) > 0 {
		return review(cands, "%q is %s at AniDB (%s), which could be %s; pick one", name.Title, a.Name, tagText(a.ID), r.name())
	}
	if name.Year != 0 && r.title.Year != 0 && name.Year != r.title.Year {
		return review(cands, "%q is %s at AniDB (%s), but that is from %d and the folder says %d; pick the title", name.Title, a.Name, tagText(a.ID), r.title.Year, name.Year)
	}
	if lib.Kind() == metadata.Series {
		if s.laterPart(a.ID, r.src) {
			return review(cands, "%q is %s at AniDB (%s), a later part of %s, so its episode numbers may count from there; pick the title", name.Title, a.Name, tagText(a.ID), r.name())
		}
		if n := regularEpisodes(folder, files); r.title.EpisodeCount > 0 && n > r.title.EpisodeCount {
			return review(cands, "%q is %s at AniDB (%s), which has %d episodes, but the folder has %d; pick the title", name.Title, a.Name, tagText(a.ID), r.title.EpisodeCount, n)
		}
	}
	return Identity{Found: true, ByName: true, ID: r.src, Item: r.item, Candidates: cands, Notes: was.Notes, By: "AniDB's title list (" + tagText(a.ID) + ")"}, nil
}

// regularEpisodes counts the different episodes in a folder, without specials
// and files whose number isn't clear.
func regularEpisodes(folder string, files []foundFile) int {
	seen := map[[2]int]bool{}
	for _, f := range files {
		p := ReadSeriesFile(folder, f.rel, true)
		if p.Skip != "" {
			continue
		}
		if p.Parsed.Season != nil && *p.Parsed.Season > 0 {
			for _, n := range p.Parsed.Episodes {
				seen[[2]int{*p.Parsed.Season, n}] = true
			}
		} else if p.Parsed.Season == nil {
			for _, n := range p.Parsed.Absolute {
				seen[[2]int{0, n}] = true
			}
		}
	}
	return len(seen)
}
