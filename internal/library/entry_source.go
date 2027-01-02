package library

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
	al "github.com/KRDucky/curator/internal/metadata/anilist"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// An anime entry at AniList or AniDB as the source of a series. It's one
// season, so files of the title's other seasons keep the number they have,
// like files no list has an episode for.

// details is what a provider says of a title. AniDB is never asked here: its
// answer may take days, so without one the reason says what happens next.
func (s *Service) details(ctx context.Context, t Title, id metadata.ID) (metadata.Item, metadata.Title, error) {
	if id.Provider != metadata.AniDB {
		return s.meta.Get(ctx, t.Kind, id)
	}
	if t.Kind != metadata.Series {
		return metadata.Item{}, metadata.Title{}, refuse("AniDB can only be the source of a series")
	}
	if s.items == nil {
		return metadata.Item{}, metadata.Title{}, refuse("AniDB isn't used here")
	}
	item, err := s.items.Get(ctx, t.ItemID)
	if err != nil {
		return item, metadata.Title{}, err
	}
	if !item.Has(id) {
		return item, metadata.Title{}, refuse(fmt.Sprintf("%s isn't one of this title's IDs", tagText(id)))
	}
	a, why, err := s.aniDBDetails(ctx, id, anidbapi.Opened)
	if err == nil && why != "" {
		err = refuse(why)
	}
	return item, a, err
}

// aniDBDetails is what's stored of an AniDB entry. Without it, why says so,
// and it's queued if it can be.
func (s *Service) aniDBDetails(ctx context.Context, id metadata.ID, p anidbapi.Priority) (a metadata.Title, why string, err error) {
	if s.anidb == nil {
		return a, "AniDB isn't used here.", nil
	}
	a, err = s.anidb.Anime(ctx, id)
	if !errors.Is(err, metadata.ErrNotCached) {
		return a, "", err
	}
	if why, err = s.anidb.Unavailable(ctx); err != nil || why != "" {
		return a, "AniDB can't be asked: " + why + ".", err
	}
	return a, "AniDB's details of it aren't here yet. They're in its queue, which is slow, so it can take a day or more; Settings shows it.",
		s.anidb.Want(ctx, []metadata.ID{id}, p, false)
}

func hasRegular(in []metadata.Season) bool {
	return slices.ContainsFunc(flatten(in), func(e metadata.Episode) bool { return e.Season == 1 })
}

// listed is the one entry the anime lists have for an ID, or an empty one.
func (s *Service) listed(kind metadata.Kind, id metadata.ID) animelists.Match {
	if s.anime != nil {
		if ix, _ := s.anime.Index(); ix != nil {
			if found := ix.Lookup(kind, id); len(found) == 1 {
				return found[0]
			}
		}
	}
	return animelists.Match{}
}

// planEntry lists the episodes of the anime entry p.To, on the season it is
// here. b is what the provider says of it.
func (s *Service) planEntry(ctx context.Context, p *SourcePlan, t Title, b metadata.Title) error {
	in, count := b.Seasons, false
	if p.To.Provider == metadata.AniList {
		in, count = nil, true
		m, noLink, err := s.entryOf(ctx, t, p.To)
		if err != nil {
			return err
		}
		if noLink == "" {
			id := metadata.ID{Provider: metadata.AniDB, Value: fmt.Sprint(m.AniDBID)}
			if in, _, err = s.aniDBSeasons(ctx, id, b); err != nil {
				return err
			}
			count = in == nil
		}
		if count {
			if in = b.Seasons; !hasRegular(in) {
				in = al.Episodes(p.To.Value, b.EpisodeCount, b.Runtime)
			}
		}
	}
	if !hasRegular(in) {
		if p.To.Provider == metadata.AniList {
			return refuse("AniList doesn't say how many episodes it has, so it can't number them yet")
		}
		return refuse("AniDB lists no episodes for it yet")
	}
	if count {
		p.Notes = append(p.Notes, "AniList numbers the episodes but doesn't always have their names and air dates.")
	}
	m := s.listed(t.Kind, p.To)
	if p.numbered.Provider.OnePerTitle(t.Kind) {
		p.season = seasonFor(m, nil, nil) // the files have the other provider's numbers
	} else {
		p.season = seasonFor(m, p.have, filed(p.files))
	}
	p.seasons = inSeason(in, p.season)
	p.incoming = flatten(p.seasons)
	return nil
}

func filed(files []MediaFile) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, f := range files {
		for _, id := range f.EpisodeIDs {
			out[id] = true
		}
	}
	return out
}

// keepOthers lets the files of episodes that aren't the entry's keep them.
func (p *SourcePlan) keepOthers(t Title) error {
	withFile, landed, first, tracked := filed(p.files), 0, false, 0
	for _, e := range p.have {
		m := p.moves[e.ID]
		switch {
		case !withFile[e.ID]:
			if len(m.to) == 0 && e.Tracked && !e.Pending {
				tracked++
			}
		case len(m.to) > 0 && p.incoming[m.to[0]].Season == p.season:
			landed++
		case m.absent:
			m.stays = true
			p.moves[e.ID] = m
			first = first || e.Season == 1
		}
	}
	// Without a file of its own season, the entry would be taken for season 1
	// later (seasonFor).
	if len(withFile) > 0 && landed == 0 && (!p.Episodes || first && p.season != 1) {
		return refuse(fmt.Sprintf("%s has none of this title's files; it's another season or part of it", tagText(p.To)))
	}
	if tracked > 0 {
		noun := "episodes"
		if tracked == 1 {
			noun = "episode"
		}
		p.Notes = append(p.Notes, fmt.Sprintf("%d monitored %s without a file aren't part of %s, so Curator stops looking for them.", tracked, noun, tagText(p.To)))
	}
	return nil
}

// inEntry asks the anime lists which episodes of an entry, on season here, one
// of from's is.
func inEntry(ix *animelists.Index, from, to metadata.ID, in []metadata.Episode, season int) func(Episode) []int {
	if !from.Provider.OnePerTitle(metadata.Series) {
		a, b := ix.Lookup(metadata.Series, from), ix.Lookup(metadata.Series, to)
		same := len(a) == 1 && len(b) == 1 && a[0].AniDBID != 0 && a[0].AniDBID == b[0].AniDBID
		return func(e Episode) []int {
			i := slices.IndexFunc(in, func(x metadata.Episode) bool { return x.Season == e.Season && x.Number == e.Number })
			if !same || i < 0 || e.Season != season {
				return nil
			}
			return []int{i}
		}
	}
	type place struct{ season, number int }
	at := map[place][]int{}
	for i, x := range in {
		s := animelists.Slot{Number: x.Number}
		if x.Season == season {
			s.Season = 1
		}
		if there, ok := ix.Translate(to, from, s); ok {
			for _, n := range append([]int{there.Number}, there.Also...) {
				at[place{there.Season, n}] = append(at[place{there.Season, n}], i)
			}
		}
	}
	return func(e Episode) []int {
		if out := at[place{e.Season, e.Number}]; out != nil {
			return out
		}
		if e.Season > 0 && e.Absolute > 0 {
			return at[place{animelists.AbsoluteSeason, e.Absolute}]
		}
		return nil
	}
}
