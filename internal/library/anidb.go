package library

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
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
	if t.SourceProvider == metadata.AniList {
		m, why, err := s.entryOf(ctx, t)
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
// each AniList series.
func (s *Service) AniDBLinks(ctx context.Context) ([]anidbapi.Link, error) {
	if s.anime == nil {
		return nil, nil
	}
	ix, _ := s.anime.Index()
	if ix == nil {
		return nil, nil
	}
	var rows []struct {
		SourceID   string
		ProviderID string
		Airing     bool
	}
	err := s.store.db.NewRaw(`SELECT t.source_id, m.provider_id, EXISTS (
			SELECT 1 FROM metadata_ids o JOIN metadata_cache c ON c.provider = o.provider AND c.key = o.provider_id
			WHERE o.item_id = t.item_id AND c.resource IN ('tv', 'series', 'media')
			AND c.payload ->> 'Status' IN ('airing', 'upcoming')) AS airing
		FROM titles t JOIN metadata_ids m ON m.item_id = t.item_id
		WHERE t.library = 'anime' AND t.source_provider = 'anilist' AND m.provider = 'anidb'
		ORDER BY t.added_at, t.id, m.provider_id`).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list AniDB links: %w", err)
	}
	var out []anidbapi.Link
	for _, r := range rows {
		found := ix.Lookup(metadata.Series, metadata.ID{Provider: metadata.AniList, Value: r.SourceID})
		if len(found) == 1 && strconv.Itoa(found[0].AniDBID) == r.ProviderID {
			out = append(out, anidbapi.Link{ID: metadata.ID{Provider: metadata.AniDB, Value: r.ProviderID}, Airing: r.Airing})
		}
	}
	return out, nil
}

// AniDBAnswered queues the titles that take their episodes from an anime.
func (s *Service) AniDBAnswered(ctx context.Context, id metadata.ID) error {
	var titles []uuid.UUID
	err := s.store.db.NewRaw(`SELECT t.id FROM titles t JOIN metadata_ids m ON m.item_id = t.item_id
		WHERE t.kind = 'series' AND t.source_provider = 'anilist' AND m.provider = 'anidb' AND m.provider_id = ?`, id.Value).Scan(ctx, &titles)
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

// trackLate remembers how to track a title's episodes once they're known.
func (s *Store) trackLate(ctx context.Context, title uuid.UUID, mode TrackMode) error {
	_, err := s.db.NewRaw("INSERT INTO late_episodes (title_id, track) VALUES (?, ?) ON CONFLICT (title_id) DO NOTHING", title, string(mode)).Exec(ctx)
	return err
}

// entryOf is the anime entry the mapping lists have for an AniList title, if
// its item still holds the link. why says why there's none.
func (s *Service) entryOf(ctx context.Context, t Title) (m animelists.Match, why string, err error) {
	if s.anime == nil || s.items == nil {
		return m, "the anime lists aren't used here", nil
	}
	ix, reason := s.anime.Index()
	if ix == nil {
		return m, reason, nil
	}
	found := ix.Lookup(t.Kind, t.Source())
	if len(found) != 1 || found[0].AniDBID == 0 {
		return m, fmt.Sprintf("the anime lists don't link %s to AniDB", tagText(t.Source())), nil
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

// syncAniDB gives an AniList title the episodes of the AniDB entry its ID is
// linked to, from the stored answer. Without one it asks for it and says so.
// n is how many episodes AniDB lists; note is always set.
func (s *Service) syncAniDB(ctx context.Context, t Title) (n int, note string, err error) {
	if t.Kind != metadata.Series || t.SourceProvider != metadata.AniList {
		return 0, "Its episodes don't come from AniDB.", nil
	}
	m, why, err := s.entryOf(ctx, t)
	if err != nil {
		return 0, "", err
	}
	if why != "" {
		return 0, "AniDB has no episodes for it: " + why + ".", nil
	}
	id := metadata.ID{Provider: metadata.AniDB, Value: strconv.Itoa(m.AniDBID)}
	a, err := s.anidb.Anime(ctx, id)
	if errors.Is(err, metadata.ErrNotCached) {
		why, err := s.anidb.Unavailable(ctx)
		if err != nil {
			return 0, "", err
		}
		if why != "" {
			return 0, "AniList does not provide an episode list, and AniDB can't be asked: " + why + ". Open Episodes to check linked TVDB or TMDB listings.", nil
		}
		if err := s.anidb.Want(ctx, []metadata.ID{id}, anidbapi.Rest, false); err != nil {
			return 0, "", err
		}
		return 0, "Its episodes come from AniDB, which Curator asks slowly, so it can take a day or more. They appear by themselves; Settings shows the queue.", nil
	}
	if err != nil {
		return 0, "", err
	}
	// The link is one list's word, so the two records have to fit.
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
	regular := 0
	for _, e := range flatten(a.Seasons) {
		if e.Season == 1 {
			regular++
		}
	}
	switch {
	case !yearsFit(a, b):
		return 0, fmt.Sprintf("The linked %s is %s, which doesn't look like %s. Its episodes weren't used.", tagText(id), nameYear(a), nameYear(b)), nil
	case b.EpisodeCount > 0 && regular > b.EpisodeCount:
		return 0, fmt.Sprintf("%s lists %d episodes and AniList %d, so they count differently. AniDB's episodes weren't used.", tagText(id), regular, b.EpisodeCount), nil
	case regular == 0:
		return 0, "AniDB lists no episodes for it yet.", nil
	}
	var res SyncResult
	err = s.store.HoldFiles(ctx, t.ID, func(ctx context.Context) error {
		return s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			// The link is held until the episodes are in, so it can't be removed
			// in between. It comes before the title, as in a merge of two items.
			var linked uuid.UUID
			err := tx.NewRaw("SELECT item_id FROM metadata_ids WHERE item_id = ? AND kind = ? AND provider = ? AND provider_id = ? FOR SHARE",
				t.ItemID, string(metadata.Series), string(id.Provider), id.Value).Scan(ctx, &linked)
			if db.IsNoRows(err) {
				return refuse("its link to AniDB was removed meanwhile")
			}
			if err != nil {
				return err
			}
			var now Title
			if err := tx.NewSelect().Model(&now).Where("id = ?", t.ID).For("UPDATE").Scan(ctx); err != nil {
				return err
			}
			if now.Source() != t.Source() || now.ItemID != t.ItemID {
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
			var mode TrackMode
			if err := tx.NewRaw("DELETE FROM late_episodes WHERE title_id = ? RETURNING track", t.ID).Scan(ctx, &mode); err != nil && !db.IsNoRows(err) {
				return err
			}
			if mode == TrackFirstSeason {
				mode = TrackAll // an entry is one season
			}
			res, err = syncEpisodes(ctx, tx, now, inSeason(a.Seasons, seasonFor(m, have, withFile)), mode, s.now())
			return err
		})
	})
	if err != nil {
		return 0, "", err
	}
	if res.Added+res.Filled > 0 {
		// Files that only had an absolute number can be placed now.
		if err := jobs.EnqueueOnce(ctx, s.store.db, JobRescanTitle, rescanTitlePayload{Title: t.ID}); err != nil {
			return 0, "", err
		}
	}
	if res.Added+res.Updated+res.Filled+res.Removed > 0 {
		var notes []string // logged there
		s.queueAutomaticNFO(ctx, t, &notes)
	}
	return len(flatten(a.Seasons)), fmt.Sprintf("Its episodes come from %s at AniDB.", tagText(id)), nil
}

// uncheckedError: AniDB's episodes are there, but AniList couldn't be read to
// check that they're this title's.
type uncheckedError struct{ err error }

func (e uncheckedError) Error() string {
	return "AniDB's episodes couldn't be checked against AniList: " + e.err.Error()
}
func (e uncheckedError) Unwrap() error { return e.err }

// syncAniDBOrLater is syncAniDB for work that shouldn't fail because AniList
// can't be read right now: a job tries again.
func (s *Service) syncAniDBOrLater(ctx context.Context, t Title) (int, string, error) {
	n, note, err := s.syncAniDB(ctx, t)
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
