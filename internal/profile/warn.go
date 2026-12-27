package profile

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/parser"
)

// WarningKind is what a warning is about.
type WarningKind string

const (
	// WarnSimilar: two formats from different sources nearly always match
	// the same releases, or are made for the same purpose, so a release may
	// be counted twice.
	WarnSimilar WarningKind = "similar_formats"
	// WarnScale: a format brought in from another guide scores on that
	// guide's scale, which may dwarf this profile's own limits.
	WarnScale WarningKind = "other_scale"
	// WarnConflict: a guide says not to use these formats together.
	WarnConflict WarningKind = "guide_conflict"
)

// Warning is something to show before a profile is saved. It changes nothing.
type Warning struct {
	Kind    WarningKind `json:"kind"`
	Formats []uuid.UUID `json:"formats"`
	Reason  string      `json:"reason"`
}

// corpusNames are the release names of testdata/parser that state a quality
// or codec, for finding similar formats: "tv", "anime" or "movies", a tab and
// the name. A test keeps the copy up to date.
//
//go:embed corpus.tsv
var corpusNames string

var corpus = sync.OnceValue(func() map[customformat.App][]customformat.Release {
	out := map[customformat.App][]customformat.Release{}
	for line := range strings.Lines(corpusNames) {
		lib, name, _ := strings.Cut(strings.TrimRight(line, "\n"), "\t")
		kind := map[string]parser.Kind{"tv": parser.TV, "anime": parser.Anime, "movies": parser.Movies}[lib]
		if p, err := parser.Parse(name, kind); err == nil {
			r := customformat.NewRelease(p)
			out[r.App()] = append(out[r.App()], r)
		}
	}
	return out
})

const (
	similarShare = 0.9 // of the releases either format matched
	similarFew   = 5   // fewer matches in common prove nothing
)

// Warnings returns what the user should know about a profile, saved or not.
// It tries formats on Curator's own release names, and on any more given.
func (s *Store) Warnings(ctx context.Context, p Profile, more []customformat.Release) ([]Warning, error) {
	t := &Tx{db: s.db}
	formats, err := t.FormatsByID(ctx, p.formatIDs())
	if err != nil {
		return nil, err
	}
	return append(scaleWarnings(p, formats), similarFormats(p, formats, more)...), nil
}

func scaleWarnings(p Profile, formats map[uuid.UUID]customformat.Format) []Warning {
	var out []Warning
	if len(p.GuidesUsed(formats)) < 2 {
		return nil
	}
	limits := p.Effective()
	scale := p.Origin // the guide the limits were made for
	if !scale.IsGuide() {
		scale = p.Prefer
	}
	if !scale.IsGuide() {
		return nil
	}
	for _, s := range p.Scores {
		f := formats[s.FormatID]
		if !f.Origin.IsGuide() || f.Origin == scale || s.Value() == 0 {
			continue
		}
		out = append(out, Warning{Kind: WarnScale, Formats: []uuid.UUID{f.ID}, Reason: fmt.Sprintf(
			"%s comes from %s, whose scores follow another scale than %s's. It scores %d here, where the minimum is %d and upgrades stop at %d",
			f.Effective().Name, f.Origin.Name(), scale.Name(), s.Value(), limits.MinScore, limits.UpgradeUntilScore)})
	}
	return out
}

// similarFormats finds pairs from different sources that both score, and
// nearly always match the same names or are on the reviewed list, and aren't
// in one overlap already.
func similarFormats(p Profile, formats map[uuid.UUID]customformat.Format, more []customformat.Release) []Warning {
	var fs []customformat.Format
	origins := map[customformat.Origin]bool{}
	for _, s := range p.Scores {
		if f, ok := formats[s.FormatID]; ok && s.Value() != 0 {
			fs = append(fs, f)
			origins[f.Origin] = true
		}
	}
	if len(origins) < 2 {
		return nil
	}
	releases := slices.Concat(corpus()[p.App], more)
	slices.SortFunc(fs, func(a, b customformat.Format) int {
		return cmp.Or(strings.Compare(a.Effective().Name, b.Effective().Name), compareIDs(a.ID, b.ID))
	})
	met := make([][]bool, len(fs))
	count := make([]int, len(fs))
	for i, f := range fs {
		m := customformat.NewMatcher(f, nil)
		met[i] = make([]bool, len(releases))
		for n, r := range releases {
			if m.Evaluate(r).Outcome == customformat.Met {
				met[i][n] = true
				count[i]++
			}
		}
	}
	var out []Warning
	for i, a := range fs {
		for j := i + 1; j < len(fs); j++ {
			b := fs[j]
			if a.Origin == b.Origin || slices.ContainsFunc(p.Overlaps, func(o Overlap) bool {
				return slices.Contains(o.Formats, a.ID) && slices.Contains(o.Formats, b.ID)
			}) {
				continue
			}
			names := fmt.Sprintf("%s (%s) and %s (%s)", a.Effective().Name, sourceName(a.Origin), b.Effective().Name, sourceName(b.Origin))
			if reviewed(a, b) {
				out = append(out, Warning{Kind: WarnSimilar, Formats: []uuid.UUID{a.ID, b.ID}, Reason: names +
					" were made for the same purpose but match differently, so a release that matches both counts twice. Give one of them 0 to count only the other"})
				continue
			}
			both := 0
			for n := range releases {
				if met[i][n] && met[j][n] {
					both++
				}
			}
			either := count[i] + count[j] - both
			if both < similarFew || float64(both) < similarShare*float64(either) {
				continue
			}
			out = append(out, Warning{Kind: WarnSimilar, Formats: []uuid.UUID{a.ID, b.ID}, Reason: fmt.Sprintf(
				"%s matched the same %d of %d release names, so both may count for the same thing", names, both, either)})
		}
	}
	return out
}
