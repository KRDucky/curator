package library

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// A title is identified by every provider ID that leads to it, and gets its
// details and episode numbers from one of them, its source. The source is the
// first provider in the library's order that can do the job. For a series that
// means listing its episodes, without holes. AniList and the other anime sites
// say which anime it is but don't list episodes, so those come from the TVDB
// or TMDB series the ID leads to. Without one, see syncAniList.

const (
	// endLag is how much later another provider's last episode has to be before
	// this one's list counts as cut short, and settled how long ago it aired.
	endLag  = 7 * 24 * time.Hour
	settled = 14 * 24 * time.Hour
	// yearSeason: seasons numbered by year needn't follow each other.
	yearSeason = 1000
)

// listsEpisodes reports whether Curator can get a series' episodes from p.
func listsEpisodes(p metadata.Provider) bool { return p == metadata.TVDB || p == metadata.TMDB }

// entrySource reports whether p can number a series whose ID there is an
// anime entry: one season, counted from 1.
func entrySource(p metadata.Provider) bool { return p == metadata.AniList || p == metadata.AniDB }

// listing is what one provider has on a title.
type listing struct {
	id      metadata.ID
	title   metadata.Title
	regular int // episodes that aren't specials
	missing int // holes between the listed ones
	last    metadata.Episode
	listed  bool // seasons has what the provider answered, which may be nothing
	seasons []metadata.Season
	bad     string // why it can't be used, or not well
	usable  bool   // it could still be the source if nothing better turns up
}

// chooseSource picks the ID a title gets its metadata from. id is the one it
// was identified by. same are IDs at other providers whose name and year fit
// just as well, for titles found by name. first, if set, is tried before the
// library's order. The notes say why another provider than the first was
// taken. The error is only for a cancelled context or the database.
func (s *Service) chooseSource(ctx context.Context, lib metadata.Library, id metadata.ID, same []metadata.ID, first metadata.ID) (metadata.ID, []string, error) {
	l, err := s.newLookup(ctx, lib)
	if err != nil {
		return id, nil, err
	}
	item, base, err := s.meta.Get(ctx, lib.Kind(), id)
	if err != nil {
		return id, nil, ctx.Err() // adding it reports the error
	}
	var cands []metadata.ID
	for _, x := range item.IDs {
		if l.rank(x.Provider) >= 0 && x.Provider != metadata.IMDb && (x == id || x.Provider.OnePerTitle(lib.Kind())) {
			cands = append(cands, x)
		}
	}
	if !slices.Contains(cands, id) {
		cands = append(cands, id)
	}
	for _, x := range same {
		// Not one the user said is something else.
		if _, gone, err := l.removed(ctx, item, x); err != nil {
			return id, nil, err
		} else if gone {
			continue
		}
		if !slices.ContainsFunc(cands, func(c metadata.ID) bool { return c.Provider == x.Provider }) {
			cands = append(cands, x)
		}
	}
	slices.SortStableFunc(cands, func(a, b metadata.ID) int {
		if (a == first) != (b == first) {
			if a == first {
				return -1
			}
			return 1
		}
		return l.rank(a.Provider) - l.rank(b.Provider)
	})
	p := picker{s: s, kind: lib.Kind(), id: id, item: item, base: base, linked: func(x metadata.ID) bool { return x == id || item.Has(x) }}
	if lib.Kind() == metadata.Movie {
		return p.movie(ctx, cands)
	}
	return p.series(ctx, cands)
}

type picker struct {
	s      *Service
	kind   metadata.Kind
	id     metadata.ID
	item   metadata.Item
	base   metadata.Title
	linked func(metadata.ID) bool
}

// get fetches a candidate, and checks that it can be the same title.
func (p *picker) get(ctx context.Context, id metadata.ID) (listing, error) {
	out := listing{id: id}
	if id == p.id {
		out.title, out.usable = p.base, true
		return out, nil
	}
	name := id.Provider.Name()
	item, t, err := p.s.meta.Get(ctx, p.kind, id)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.bad = fmt.Sprintf("%s couldn't be used: %v", name, err)
		return out, nil
	}
	out.title = t
	if !p.linked(id) {
		// Only the name and year say they're one title, so no ID may differ.
		for _, a := range p.item.IDs {
			for _, b := range item.IDs {
				if a.Provider == b.Provider && a != b && a.Provider.OnePerTitle(p.kind) {
					out.bad = fmt.Sprintf("%s has %s under another %s ID", name, nameYear(t), a.Provider.Name())
					return out, nil
				}
			}
		}
	} else if p.id.Provider.OnePerTitle(p.kind) && !corroborated(p.kind, p.id, p.base, id, t) {
		out.bad = fmt.Sprintf("the linked %s is %s at %s, which doesn't look like %s", tagText(id), nameYear(t), name, nameYear(p.base))
		return out, nil
	}
	out.usable = true
	return out, nil
}

// corroborated reports whether two linked records are one title. One link can
// be a mistake, so something else has to agree: a shared name and no year that
// differs, or both records' own IDs, unless name and year both say otherwise.
func corroborated(kind metadata.Kind, aID metadata.ID, a metadata.Title, bID metadata.ID, b metadata.Title) bool {
	if alike(a, b) {
		return true
	}
	return linkedBothWays(kind, aID, a, bID, b) && (sharesName(a, b) || yearsFit(a, b) && a.Year != 0 && b.Year != 0)
}

// linkedBothWays reports whether each record names the other's ID, or both
// name the same one at a third provider.
func linkedBothWays(kind metadata.Kind, aID metadata.ID, a metadata.Title, bID metadata.ID, b metadata.Title) bool {
	if slices.Contains(a.IDs, bID) && slices.Contains(b.IDs, aID) {
		return true
	}
	return slices.ContainsFunc(a.IDs, func(x metadata.ID) bool {
		return x.Provider != aID.Provider && x.Provider != bID.Provider && x.Provider.OnePerTitle(kind) && slices.Contains(b.IDs, x)
	})
}

// alike reports whether two records share a name, and no year speaks against
// it. The year alone says nothing: hundreds of titles share it.
func alike(a, b metadata.Title) bool { return yearsFit(a, b) && sharesName(a, b) }

// yearsFit allows for providers that are a year apart, or don't give one.
func yearsFit(a, b metadata.Title) bool {
	return a.Year == 0 || b.Year == 0 || max(a.Year, b.Year)-min(a.Year, b.Year) <= 1
}

func sharesName(a, b metadata.Title) bool {
	return slices.ContainsFunc(titleNames(a), func(n string) bool {
		r := b.Result()
		r.Aliases = b.Aliases
		return n != "" && nameMatches(n, r)
	})
}

func titleNames(t metadata.Title) []string {
	out := []string{MatchKey(t.Name), MatchKey(t.OriginalName)}
	for _, a := range t.Aliases {
		out = append(out, MatchKey(a.Name))
	}
	return out
}

func (p *picker) movie(ctx context.Context, cands []metadata.ID) (metadata.ID, []string, error) {
	var notes []string
	for _, id := range cands {
		l, err := p.get(ctx, id)
		if err != nil {
			return p.id, nil, err
		}
		if l.usable {
			return id, notes, nil
		}
		notes = append(notes, l.bad)
	}
	return p.id, notes, nil
}

// list adds a candidate's episodes, and what's wrong with them.
func (p *picker) list(ctx context.Context, l *listing) error {
	if !l.usable || l.listed {
		return nil
	}
	name := l.id.Provider.Name()
	seasons, _, err := p.s.meta.Episodes(ctx, l.id, "")
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.bad = fmt.Sprintf("%s's episodes couldn't be fetched: %v", name, err)
		return nil
	}
	l.seasons, l.listed = seasons, true
	numbers := map[int][]int{}
	for _, e := range flatten(seasons) {
		if e.Season == 0 {
			continue
		}
		l.regular++
		numbers[e.Season] = append(numbers[e.Season], e.Number)
		if e.Aired.After(l.last.Aired) || l.regular == 1 {
			l.last = e
		}
	}
	var in []int
	for n, eps := range numbers {
		l.missing += holes(eps)
		if n < yearSeason {
			in = append(in, n)
		}
	}
	l.missing += holes(in)
	switch {
	case l.regular == 0:
		l.bad = fmt.Sprintf("%s lists no episodes", name)
	case l.missing > 0:
		l.bad = fmt.Sprintf("%s's episode list has gaps", name)
	}
	return nil
}

// holes counts the numbers missing between the lowest and the highest.
func holes(n []int) int {
	if len(n) == 0 {
		return 0
	}
	slices.Sort(n)
	n = slices.Compact(n)
	return n[len(n)-1] - n[0] + 1 - len(n)
}

func (p *picker) released(t metadata.Title) bool {
	now := p.s.now()
	return t.Status != metadata.StatusUpcoming && !t.FirstAired.After(now) && t.Year <= now.Year()
}

func (p *picker) series(ctx context.Context, cands []metadata.ID) (metadata.ID, []string, error) {
	var ls []*listing
	for _, id := range cands {
		if listsEpisodes(id.Provider) {
			ls = append(ls, &listing{id: id})
		}
	}
	if len(ls) == 0 {
		return p.id, []string{fmt.Sprintf("%s has no full episode lists, and nothing links %s to a provider of this library that has",
			p.id.Provider.Name(), nameYear(p.base))}, nil
	}
	var notes []string
	var best *listing
	better := func(l *listing) bool {
		switch {
		case !l.usable:
			return false
		case best == nil:
			return true
		case best.regular == 0 || l.regular == 0:
			return l.regular > best.regular
		}
		return l.missing < best.missing && l.regular >= best.regular
	}
	for i, l := range ls {
		got, err := p.get(ctx, l.id)
		if err != nil {
			return p.id, nil, err
		}
		*l = got
		if err := p.list(ctx, l); err != nil {
			return p.id, nil, err
		}
		if l.usable && l.listed && l.regular == 0 && !p.released(l.title) {
			best = l // nothing to list yet
			break
		}
		if l.bad != "" {
			notes = append(notes, l.bad)
		}
		if better(l) {
			best = l
		}
		if l.bad != "" || best != l {
			continue
		}
		// It's whole as far as it goes. Does another go further?
		for _, o := range ls[i+1:] {
			if *o, err = p.get(ctx, o.id); err != nil {
				return p.id, nil, err
			}
			if !o.usable || o.title.EpisodeCount <= l.regular {
				continue
			}
			if err := p.list(ctx, o); err != nil {
				return p.id, nil, err
			}
			end, season := p.further(l, o)
			switch {
			case o.bad != "":
			case end:
				notes = append(notes, fmt.Sprintf("%s's list stops at S%02dE%02d", l.id.Provider.Name(), l.last.Season, l.last.Number))
				best = o
			case season > 0:
				notes = append(notes, fmt.Sprintf("%s also lists season %d, which %s doesn't; change the metadata source if you want it",
					o.id.Provider.Name(), season, l.id.Provider.Name()))
			}
			if best != l {
				break
			}
		}
		break
	}
	if best == nil {
		return p.id, notes, nil
	}
	if len(notes) > 0 && best.id != ls[0].id {
		notes = append(notes, fmt.Sprintf("episodes come from %s", best.id.Provider.Name()))
	}
	if !p.linked(best.id) {
		notes = append(notes, fmt.Sprintf("%s at %s has the same name and year as %s, but no ID links them",
			tagText(best.id), best.id.Provider.Name(), tagText(p.id)))
	}
	return best.id, notes, nil
}

// further compares two lists by air date, since providers may count or split
// episodes differently. end: o goes on with the season l stops in. season: the
// first later season only o has; that may also be a series of its own at l's
// provider, so it decides nothing.
func (p *picker) further(l, o *listing) (end bool, season int) {
	if l.last.Aired.IsZero() {
		return false, 0
	}
	for _, e := range flatten(o.seasons) {
		if e.Season == 0 || !e.Aired.After(l.last.Aired.Add(endLag)) || e.Aired.After(p.s.now().Add(-settled)) {
			continue
		}
		if e.Season == l.last.Season {
			end = true
		} else if e.Season > l.last.Season && (season == 0 || e.Season < season) {
			season = e.Season
		}
	}
	return end, season
}

// laterPart reports whether an anime entry found by name is a later part of
// the series, so that numbers in its folder count from somewhere else.
func (s *Service) laterPart(entry, series metadata.ID) bool {
	if s.anime == nil || entry.Provider.OnePerTitle(metadata.Series) || !listsEpisodes(series.Provider) {
		return false
	}
	ix, _ := s.anime.Index()
	if ix == nil {
		return false
	}
	has, known := ix.Holds(entry, series, animelists.Slot{Season: 1, Number: 1, Absolute: 1})
	return known && !has
}

// SuggestSource says which provider would serve a series better than the one
// it has, and why. It changes nothing: see PreviewSource. ok is false when the
// present one is fine.
func (s *Service) SuggestSource(ctx context.Context, title uuid.UUID) (id metadata.ID, why []string, ok bool, err error) {
	t, err := s.store.Title(ctx, title)
	if err != nil {
		return id, nil, false, err
	}
	return s.suggestSource(ctx, t)
}

func (s *Service) suggestSource(ctx context.Context, t Title) (metadata.ID, []string, bool, error) {
	if t.Kind != metadata.Series || t.Ordering != "" {
		return metadata.ID{}, nil, false, nil
	}
	id, why, err := s.chooseSource(ctx, t.Library, t.EpisodeSource(), nil, t.EpisodeSource())
	if err != nil || id == t.EpisodeSource() {
		return metadata.ID{}, nil, false, err
	}
	return id, why, true, nil
}

// noteBetterSource tells the user about a better source. Changing it may
// renumber episodes, so that's for them to decide.
func (s *Service) noteBetterSource(ctx context.Context, t Title, notes []string) []string {
	id, why, ok, err := s.suggestSource(ctx, t)
	if err != nil {
		s.log.Warn("couldn't compare metadata sources", "title", t.Name, "error", err)
		return notes
	}
	if !ok {
		return notes
	}
	return append(notes, betterSourceText(t, id, why))
}

func betterSourceText(t Title, id metadata.ID, why []string) string {
	text := fmt.Sprintf("%s could serve %s better", id.Provider.Name(), t.Name)
	if len(why) > 0 {
		text += " (" + strings.Join(why, "; ") + ")"
	}
	what := "metadata source"
	if t.EpisodeProvider != "" {
		what = "its episode source"
	}
	return text + ". Nothing was changed: preview the change of " + what + " first"
}
