package search

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/parser/quality"
)

// candidate is a release that may be downloaded, with its decision.
type candidate struct {
	decision.Decision
	indexer  uuid.UUID
	priority int    // of the indexer; lower comes first
	key      string // releaseKey of the GUID
	link     string // may hold a key
	seeders  *int
	asked    bool      // the user searched for it
	offer    uuid.UUID // the stored offer it's from, if any
	page     string    // about the release, at the indexer
}

// before orders candidates, the one to take first in front. Between equals
// the indexer's priority decides, then seeders, then the newer one.
func before(a, b candidate) int {
	seeds := func(c candidate) int {
		if c.seeders == nil {
			return 0
		}
		return *c.seeders
	}
	posted := func(c candidate) int64 {
		if c.Release.Published == nil {
			return 0
		}
		return c.Release.Published.Unix()
	}
	return cmp.Or(decision.Compare(a.Decision, b.Decision), cmp.Compare(a.priority, b.priority), cmp.Compare(seeds(b), seeds(a)),
		cmp.Compare(posted(b), posted(a)), strings.Compare(a.Release.Name, b.Release.Name), strings.Compare(a.key, b.key))
}

// episodes are those the release would bring.
func (c candidate) episodes() []uuid.UUID {
	var out []uuid.UUID
	if c.Coverage != nil {
		for _, e := range c.Coverage.Episodes {
			out = append(out, e.ID)
		}
	}
	return out
}

// need is what is still to be found: a movie, or episodes.
type need struct {
	movie bool
	eps   []uuid.UUID
}

func (n need) empty() bool { return !n.movie && len(n.eps) == 0 }

// from is how much of the need a release meets.
func (n need) from(c candidate) int {
	if n.movie {
		return 1
	}
	k := 0
	for _, e := range c.episodes() {
		if slices.Contains(n.eps, e) {
			k++
		}
	}
	return k
}

// without is the need once a release is on its way.
func (n need) without(c candidate) need {
	if n.movie {
		return need{}
	}
	had := c.episodes()
	return need{eps: slices.DeleteFunc(slices.Clone(n.eps), func(e uuid.UUID) bool { return slices.Contains(had, e) })}
}

// choose picks the releases to download from those that pass, best first. No
// episode comes twice. The best release for each episode wins, unless taking
// the ones with the most episodes finds more of them: a pack can have what no
// single release has.
func choose(cs []candidate, n need) []candidate {
	cs = slices.DeleteFunc(slices.Clone(cs), func(c candidate) bool { return c.Verdict != decision.Grabbed })
	slices.SortStableFunc(cs, before)
	best, left := take(cs, n)
	slices.SortStableFunc(cs, func(a, b candidate) int { return cmp.Compare(n.from(b), n.from(a)) })
	if most, fewer := take(cs, n); len(fewer.eps) < len(left.eps) {
		return most
	}
	return best
}

func take(cs []candidate, n need) (out []candidate, left need) {
	for _, c := range cs {
		if n.from(c) == 0 || slices.ContainsFunc(out, func(t candidate) bool { return overlap(t.episodes(), c.episodes()) }) {
			continue
		}
		out = append(out, c)
		n = n.without(c)
	}
	return out, n
}

func overlap(a, b []uuid.UUID) bool {
	return slices.ContainsFunc(a, func(e uuid.UUID) bool { return slices.Contains(b, e) })
}

// passedOver says why c wasn't taken although it passes every check, given
// those that were. "" if none of them is the reason.
func passedOver(c candidate, taken []candidate) string {
	for _, t := range taken {
		if c.Coverage != nil && !overlap(t.episodes(), c.episodes()) {
			continue
		}
		why := "it comes first"
		switch {
		case len(t.episodes()) > len(c.episodes()) && before(c, t) < 0:
			why = "it has more of the episodes"
		case t.Release.Quality != c.Release.Quality:
			why = fmt.Sprintf("%s comes before %s in the profile", qualityName(t.Release.Quality), qualityName(c.Release.Quality))
		case t.Score != c.Score:
			why = fmt.Sprintf("it scores %d, this one %d", t.Score, c.Score)
		case t.priority != c.priority:
			why = "it's as good, and " + t.Release.Indexer + " has priority over " + c.Release.Indexer
		case t.seeders != nil && c.seeders != nil && *t.seeders != *c.seeders:
			why = fmt.Sprintf("it's as good, and has %d seeders, this one %d", *t.seeders, *c.seeders)
		}
		return fmt.Sprintf("%s was picked instead: %s", t.Release.Name, why)
	}
	return ""
}

func qualityName(key string) string {
	if q, ok := quality.ByKey(key); ok {
		return q.Name()
	}
	return key
}
