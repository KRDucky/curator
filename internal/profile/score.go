package profile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
)

// FormatScore is one format's part in a release's score.
type FormatScore struct {
	customformat.MatchResult
	// Score is what the profile gives the format, whether or not it counted.
	Score   int  `json:"score"`
	Counted bool `json:"counted"`
	// NotCountedReason is set when the format matched and wasn't counted.
	NotCountedReason string `json:"not_counted_reason,omitempty"`
	// SuppressedBy are the formats that score instead, for an overlap.
	SuppressedBy []uuid.UUID `json:"suppressed_by,omitempty"`
}

// ScoreResult is a release's format score in a profile, and how it came about.
type ScoreResult struct {
	Total int `json:"total"` // of the counted formats
	// Formats has every format given, by name.
	Formats []FormatScore `json:"formats"`
	// Undecided are formats that would change Total if they matched, but
	// Curator can't tell whether they do. With any, Total isn't final: a
	// format that blocks releases may be among them.
	Undecided []uuid.UUID `json:"undecided,omitempty"`
}

// Score adds up what the profile's formats are worth for one release. It
// needs a match result for every format in the profile, and refuses to guess
// without. The same input always gives the same result.
//
// In an overlap only the formats in Overlap.Scoring count, also when they
// didn't match and another one did: the total is then what the chosen
// origin alone would give.
func (p Profile) Score(results []customformat.MatchResult) (ScoreResult, error) {
	names := map[uuid.UUID]string{}
	met := map[uuid.UUID]bool{}
	for _, r := range results {
		if _, dup := names[r.FormatID]; dup {
			return ScoreResult{}, fmt.Errorf("format %q has two match results", r.Name)
		}
		if err := r.Validate(); err != nil {
			return ScoreResult{}, fmt.Errorf("format %q: %w", r.Name, err)
		}
		names[r.FormatID], met[r.FormatID] = r.Name, r.Outcome == customformat.Met
	}
	for _, s := range p.Scores {
		if _, ok := names[s.FormatID]; !ok {
			return ScoreResult{}, fmt.Errorf("format %s is in the profile but wasn't matched against the release", s.FormatID)
		}
	}
	overlaps := map[uuid.UUID]Overlap{}
	for _, o := range p.Overlaps {
		for _, id := range o.Formats {
			overlaps[id] = o
		}
	}
	var out ScoreResult
	for _, r := range results {
		f := FormatScore{MatchResult: r}
		s := p.ScoreOf(r.FormatID)
		if s != nil {
			f.Score = s.Value()
		}
		o, overlapping := overlaps[r.FormatID]
		suppressed := overlapping && !slices.Contains(o.Scoring, r.FormatID)
		if suppressed {
			f.SuppressedBy = slices.Clone(o.Scoring)
		}
		switch {
		case r.Outcome == customformat.Undecided && s != nil && !suppressed && f.Score != 0:
			out.Undecided = append(out.Undecided, r.FormatID)
		case r.Outcome != customformat.Met:
		case s == nil:
			f.NotCountedReason = "this profile gives it no score"
		case suppressed:
			f.NotCountedReason = o.Reason
			if !slices.ContainsFunc(o.Scoring, func(id uuid.UUID) bool { return met[id] }) {
				var missed []string
				for _, id := range o.Scoring {
					missed = append(missed, fmt.Sprintf("%q", names[id]))
				}
				slices.Sort(missed)
				f.NotCountedReason += "; " + strings.Join(missed, " and ") + " didn't match this release"
			}
		default:
			f.Counted = true
			out.Total += f.Score
		}
		out.Formats = append(out.Formats, f)
	}
	slices.SortFunc(out.Formats, func(a, b FormatScore) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), compareIDs(a.FormatID, b.FormatID))
	})
	slices.SortFunc(out.Undecided, compareIDs)
	return out, nil
}
