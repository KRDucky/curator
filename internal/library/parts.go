package library

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// AniDB, AniList, MyAnimeList and Kitsu have an ID for each season or cour of
// a series. Such an ID says which part of the series a file or release is, so
// it has to agree with the episodes its name gives. The anime lists know which
// episodes a part has; where they don't, nothing is held against it.

// PartConflict is an anime ID that contradicts the episodes it's stated with.
type PartConflict struct {
	ID metadata.ID
	// Lacks are the positions, in the slots given, of the episodes that aren't
	// the ID's. Whole means it has none of them.
	Lacks []int
	Whole bool
}

// OtherPart compares episodes with the parts of a series that anime IDs are
// for. Every ID has to have some of the episodes, and between them they need
// all. series is the title's ID at the provider that numbers its episodes, in
// that provider's own order. It returns nil when they agree.
func OtherPart(anime *animelists.Index, series metadata.ID, ids []metadata.ID, slots []animelists.Slot) *PartConflict {
	if anime == nil || len(slots) == 0 {
		return nil
	}
	covered := make([]bool, len(slots))
	var first *metadata.ID
	for _, id := range ids {
		if id.Provider.OnePerTitle(metadata.Series) {
			continue
		}
		some, sure := false, false
		for i, s := range slots {
			has, known := anime.Holds(id, series, s)
			some, sure = some || has || !known, sure || known
			covered[i] = covered[i] || has || !known
		}
		if !some {
			return &PartConflict{ID: id, Lacks: all(len(slots)), Whole: true}
		}
		if sure && first == nil {
			first = &id
		}
	}
	if first == nil {
		return nil
	}
	var lacks []int
	for i, ok := range covered {
		if !ok {
			lacks = append(lacks, i)
		}
	}
	if len(lacks) == 0 {
		return nil
	}
	return &PartConflict{ID: *first, Lacks: lacks}
}

func all(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func (e Episode) slot() animelists.Slot {
	return animelists.Slot{Season: e.Season, Number: e.Number, Absolute: e.Absolute}
}

// wrongPart says how a file's anime IDs contradict the episodes it's placed
// on, or "". An ID on the file itself has to fit exactly. A folder's ID says
// what the folder holds, and people tag a whole season or series with the ID
// of its first part, so that one stands for all of it. The title folder's IDs
// count only when nothing nearer the file has one.
func (s *Service) wrongPart(t Title, eps []Episode, ev []Evidence, on []uuid.UUID, pending [][2]int, absolute map[[2]int]int) string {
	if s.anime == nil || t.Kind != metadata.Series || t.Ordering != "" { // the lists follow the provider's own order
		return ""
	}
	ix, _ := s.anime.Index()
	return wrongPart(ix, t, eps, ev, on, pending, absolute)
}

func wrongPart(ix *animelists.Index, t Title, eps []Episode, ev []Evidence, on []uuid.UUID, pending [][2]int, absolute map[[2]int]int) string {
	var slots []animelists.Slot
	for _, e := range eps {
		if slices.Contains(on, e.ID) {
			slots = append(slots, e.slot())
		}
	}
	for _, p := range pending {
		slots = append(slots, animelists.Slot{Season: p[0], Number: p[1], Absolute: absolute[p]})
	}
	if ix == nil || len(slots) == 0 {
		return ""
	}
	groups := map[Scope][]Evidence{}
	for _, e := range distinct(ev) {
		if !e.ID.Provider.OnePerTitle(metadata.Series) {
			scope := e.Scope
			if scope == ScopeFolder {
				scope = ScopeSeason
			}
			groups[scope] = append(groups[scope], e)
		}
	}
	explain := func(e Evidence, lacks []int, whole bool) string {
		var codes []string
		for _, i := range lacks {
			codes = append(codes, slotCode(slots[i]))
		}
		what := joinCodes(codes)
		if whole {
			return fmt.Sprintf("%s is another part of %s, which doesn't have %s; pick the episode", e.text(), t.Name, what)
		}
		return fmt.Sprintf("%s is only part of that: it doesn't have %s; pick the episodes", e.text(), what)
	}
	if file := groups[ScopeFile]; len(file) > 0 {
		var ids []metadata.ID
		for _, e := range file {
			ids = append(ids, e.ID)
		}
		if c := OtherPart(ix, t.EpisodeSource(), ids, slots); c != nil {
			i := slices.IndexFunc(file, func(e Evidence) bool { return e.ID == c.ID })
			return explain(file[i], c.Lacks, c.Whole)
		}
	}
	folder, whole := groups[ScopeSeason], false
	if len(folder) == 0 && len(groups[ScopeFile]) == 0 {
		folder, whole = groups[ScopeTitle], true
	}
	var lacks []int
	var by Evidence
	for i, slot := range slots {
		if slot.Season == 0 && whole {
			continue // a series' specials sit under any of its IDs
		}
		start, listed := firstOf(eps, slot.Season, whole)
		fits, sure := len(folder) == 0, Evidence{}
		for _, e := range folder {
			has, known := ix.Holds(e.ID, t.EpisodeSource(), slot)
			if !has && known && listed {
				has, _ = ix.Holds(e.ID, t.EpisodeSource(), start)
			}
			if has || !known {
				fits = true
			} else if sure.ID.Value == "" {
				sure = e
			}
		}
		if !fits {
			lacks, by = append(lacks, i), sure
		}
	}
	if len(lacks) > 0 {
		return explain(by, lacks, len(lacks) == len(slots))
	}
	return ""
}

// firstOf is the first episode listed for a season, or for the whole series
// apart from its specials.
func firstOf(eps []Episode, season int, series bool) (animelists.Slot, bool) {
	var in []Episode
	for _, e := range eps {
		if series && e.Season > 0 || !series && e.Season == season {
			in = append(in, e)
		}
	}
	if len(in) == 0 {
		return animelists.Slot{}, false
	}
	return slices.MinFunc(in, func(a, b Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
	}).slot(), true
}

func slotCode(s animelists.Slot) string { return fmt.Sprintf("S%02dE%02d", s.Season, s.Number) }

// joinCodes writes a list of episodes, a long one by its ends.
func joinCodes(codes []string) string {
	switch n := len(codes); {
	case n > 4:
		return fmt.Sprintf("%s to %s (%d episodes)", codes[0], codes[n-1], n)
	case n == 0:
		return "nothing"
	}
	out := codes[0]
	for _, c := range codes[1:] {
		out += ", " + c
	}
	return out
}
