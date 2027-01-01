package library

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/parser"
)

// ReleasePlace is which of a series' episodes a release holds, going by its
// name.
type ReleasePlace struct {
	Episodes []uuid.UUID // in the series' order
	// Unlisted are numbers in the name that the provider doesn't list
	// ("S01E65").
	Unlisted []string
	// Unaired are listed episodes of a season pack's seasons that it can't
	// hold yet.
	Unaired []uuid.UUID
	Pack    bool // it names whole seasons rather than episodes
	// How says how the numbers were read, or Problem why they lead to no
	// episode. Exactly one is set.
	How     string
	Problem string
}

// PlaceRelease finds the episodes of t that a release holds, by the rules
// files are adopted with: season and episode, absolute number or air date,
// and numbers counted from the anime entry the name is tagged with. ix may be
// nil. eps are the title's episodes. It reads nothing but its arguments.
func PlaceRelease(t Title, eps []Episode, r parser.Release, ix *animelists.Index, now time.Time) ReleasePlace {
	e := r.Episode
	if e == nil {
		return ReleasePlace{Problem: "the name has no episode numbers"}
	}
	// The extension stops the last part of a dotted name being taken for one.
	p := readNumbers(e, r.Name+".mkv", t.Library.Anime())
	provider := t.EpisodeSource().Provider.Name()
	switch {
	case e.IsSeasonExtra:
		return ReleasePlace{Problem: "it holds a season's extras, not its episodes"}
	case e.IsPartialSeason:
		return ReleasePlace{Problem: fmt.Sprintf("it holds part %d of a season, and the name doesn't say which episodes those are", e.SeasonPart)}
	case e.FullSeason && !e.IsSeasonTitle:
		return placePack(eps, e.SeasonNumbers, provider, now)
	case e.FullSeason:
		var seasons []int
		for _, ep := range eps {
			if ep.Season > 0 && !slices.Contains(seasons, ep.Season) {
				seasons = append(seasons, ep.Season)
			}
		}
		if len(seasons) != 1 {
			return ReleasePlace{Problem: "it holds a whole season, and the name doesn't say which"}
		}
		return placePack(eps, seasons, provider, now)
	case len(e.SeasonNumbers) > 1:
		return ReleasePlace{Problem: "the name has episodes from several seasons"}
	case len(p.Episodes) == 0 && len(p.Absolute) == 0 && len(p.Specials) > 0:
		return ReleasePlace{Problem: fmt.Sprintf("episode %v is a recap or special between episodes, which %s doesn't number", p.Specials, provider)}
	}

	ids, pending, problem := placeEpisodes(eps, p, t.EpisodeSource().Provider)
	out := ReleasePlace{}
	switch {
	case p.Season != nil && len(p.Episodes) > 0:
		out.How = "by season and episode"
	case len(p.Absolute) > 0:
		ids, problem = settleCour(courReadings(ix, t, eps, releaseEvidence(r.Name), p.Absolute), eps, ids, problem)
		out.How = "by absolute number " + joinInts(p.Absolute)
	case p.AirDate != "":
		out.How = "by air date " + p.AirDate
	default:
		problem = "the name has no episode numbers Curator can read"
	}
	for _, slot := range pending {
		out.Unlisted = append(out.Unlisted, Episode{Season: slot[0], Number: slot[1]}.Code())
	}
	if problem == "" && len(ids) == 0 {
		problem = fmt.Sprintf("%s isn't listed at %s", strings.Join(out.Unlisted, ", "), provider)
	}
	if problem != "" {
		// The rest of these reasons is about a file waiting to be placed.
		for _, end := range []string{"; it's placed once it is", "; pick one"} {
			problem = strings.TrimSuffix(problem, end)
		}
		out.How, out.Problem = "", problem
		return out
	}
	out.Episodes = inOrder(eps, ids)
	return out
}

// placePack finds the episodes of whole seasons. A pack can't hold what hasn't
// aired. An episode without a date counts as not aired, unless its season has
// no dates at all.
func placePack(eps []Episode, seasons []int, provider string, now time.Time) ReleasePlace {
	out := ReleasePlace{Pack: true}
	var ids []uuid.UUID
	for _, s := range seasons {
		var in []Episode
		dated := false
		for _, e := range eps {
			if e.Season == s {
				in = append(in, e)
				dated = dated || !e.Aired.IsZero()
			}
		}
		if len(in) == 0 {
			out.Problem = fmt.Sprintf("season %d isn't listed at %s", s, provider)
			return out
		}
		for _, e := range in {
			if dated && (e.Aired.IsZero() || e.Aired.After(now)) {
				out.Unaired = append(out.Unaired, e.ID)
			} else {
				ids = append(ids, e.ID)
			}
		}
	}
	if len(ids) == 0 {
		out.Problem = fmt.Sprintf("no episode of season %s has aired yet", joinInts(seasons))
		return out
	}
	out.Episodes, out.Unaired = inOrder(eps, ids), inOrder(eps, out.Unaired)
	out.How = "all of season " + joinInts(seasons)
	if len(out.Unaired) > 0 {
		out.How += " that has aired"
	}
	return out
}

// releaseEvidence reads the ID tags of a release name.
func releaseEvidence(name string) []Evidence {
	cands, _ := parser.ExtractIDs(name) // a name that can't be read has none
	var out []Evidence
	for _, c := range cands {
		out = append(out, Evidence{ID: metaID(c.ProviderID), Scope: ScopeFile, Origin: OriginPath, Component: name, Tag: c.Sources[0].Tag})
	}
	return out
}

// ReleaseIDs are the provider IDs tagged in a release name, in its order.
func ReleaseIDs(name string) []metadata.ID {
	var out []metadata.ID
	for _, e := range releaseEvidence(name) {
		out = append(out, e.ID)
	}
	return out
}

// inOrder sorts ids by season and number, each once.
func inOrder(eps []Episode, ids []uuid.UUID) []uuid.UUID {
	eps = slices.Clone(eps)
	slices.SortFunc(eps, func(a, b Episode) int {
		if a.Season != b.Season {
			return a.Season - b.Season
		}
		return a.Number - b.Number
	})
	var out []uuid.UUID
	for _, e := range eps {
		if slices.Contains(ids, e.ID) {
			out = append(out, e.ID)
		}
	}
	return out
}

// joinInts writes a run of numbers as "1-28" and any others as "1, 3".
func joinInts(ns []int) string {
	if n := len(ns); n > 2 && ns[n-1]-ns[0] == n-1 && slices.IsSorted(ns) {
		return fmt.Sprintf("%d-%d", ns[0], ns[n-1])
	}
	var out []string
	for _, n := range ns {
		out = append(out, fmt.Sprint(n))
	}
	return strings.Join(out, ", ")
}
