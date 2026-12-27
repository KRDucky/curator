package profile

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
)

// reviewedPair is a TRaSH format and the Dictionarry format that means the
// same thing with different conditions.
type reviewedPair struct {
	app                customformat.App
	trash, dictionarry string // guide IDs
}

// reviewedPairs were compared on about 4,000 episode and 2,700 movie release
// names (TRaSH-Guides b839273, Dictionarry 7f8638a). Each pair has one
// purpose and agreed on at least 95% of the names either matched.
//
// Formats made to block releases (BR-DISK and Full Disc, Extras, Upscaled)
// are left out on purpose. Counting two blocks does no harm, but leaving one
// out would let through what only that one catches.
var reviewedPairs = []reviewedPair{
	{customformat.Sonarr, "7c3a61a9c6cb04f52f1544be6d44a026", "Dolby Vision"}, // DV Boost
	{customformat.Sonarr, "0c4b99df9206d2cfac3c05ab897dd62a", "HDR10+"},       // HDR10+ Boost
	{customformat.Sonarr, "a50b8a0c62274a7c38b09a9619ba9d86", "AAC"},
	{customformat.Sonarr, "dbe00161b08a25ac6154c55f95e6318d", "Dolby Digital"}, // DD
	{customformat.Sonarr, "5964f2a8b3be407d083498e4459d05d0", "DTS"},
	{customformat.Sonarr, "c1a25cd67b5d2e08287c957b1eb903ec", "DTS-ES"},
	{customformat.Sonarr, "cfa5fbd8f02a86fc55d8d223d06a5e1f", "DTS-HD HRA"},
	{customformat.Sonarr, "c429417a57ea8c41d57e6990a8b0033f", "DTS-HD MA"},
	{customformat.Sonarr, "851bd64e04c9374c51102be3dd9ae4cc", "FLAC"},
	{customformat.Sonarr, "ed51973a811f51985f14e2f6f290e47a", "German DL"},
	{customformat.Sonarr, "d660701077794679fd59e8bdf4ce3a29", "AMZN"},
	{customformat.Sonarr, "f67c9ca88f463a48346062e8ad07713f", "ATVP"},
	{customformat.Sonarr, "89358767a60cc28783cdc3d0be9388a4", "DSNP"},
	{customformat.Sonarr, "a880d6abc21e7c16884f3ae393f84179", "HMAX"},
	{customformat.Sonarr, "f6cce30f1733d5c8194222a7507909bb", "HULU"},
	{customformat.Sonarr, "0ac24a2a68a9700bcb7eeca8e5cd644c", "iT"},
	{customformat.Sonarr, "81d1fbf600e2540cee87f3a23f9d3c1c", "MAX"},
	{customformat.Sonarr, "1656adc6d7bb2c8cca6acfb6592db421", "PCOK"},
	{customformat.Sonarr, "c67a75ae4a1715f2bb4d492755ba4195", "PMTP"},

	{customformat.Radarr, "b337d6812e06c200ec9a2d3cfa9d20a7", "Dolby Vision"}, // DV Boost
	{customformat.Radarr, "caa37d0df9c348912df1fb1d88f9273a", "HDR10+"},       // HDR10+ Boost
	{customformat.Radarr, "240770601cc226190c367ef59aba7463", "AAC"},
	{customformat.Radarr, "c2998bd0d90ed5621d8df281e839436e", "Dolby Digital"}, // DD
	{customformat.Radarr, "1c1a4c5e823891c75bc50380a6866f73", "DTS"},
	{customformat.Radarr, "f9f847ac70a0af62ea4a08280b859636", "DTS-ES"},
	{customformat.Radarr, "8e109e50e0a0b83a5098b056e13bf6db", "DTS-HD HRA"},
	{customformat.Radarr, "dcf3ec6938fa32445f590a4da84256cd", "DTS-HD MA"},
	{customformat.Radarr, "a570d4a0e56a2874b64e5bfa55202a1b", "FLAC"},
	{customformat.Radarr, "f845be10da4f442654c13e1f2c3d6cd5", "German DL"},
	{customformat.Radarr, "84272245b2988854bfb76a16e60baea5", "DSNP"},
	{customformat.Radarr, "6a061313d22e51e0f25b7cd4dc065233", "MAX"},
	{customformat.Radarr, "c9fd353f8f5f1baf56dc601c4cb29920", "PCOK"},
	{customformat.Radarr, "e36a0ba1bc902b26ee40818a1d59b8bd", "PMTP"},
	{customformat.Radarr, "eecf3a857724171f968a66cb5719e152", "IMAX"},
	{customformat.Radarr, "e9001909a4c88013a359d0b9920d7bea", "Theatrical"}, // Theatrical Cut
	{customformat.Radarr, "e7718d7a3ce595f289bfee26adc178f5", "Repack1"},    // Repack/Proper
}

// reviewed reports whether the list pairs a and b. A format whose conditions
// the user replaced isn't the one that was reviewed.
func reviewed(a, b customformat.Format) bool {
	if a.Origin == customformat.Dictionarry {
		a, b = b, a
	}
	if a.Origin != customformat.TRaSH || b.Origin != customformat.Dictionarry || a.App != b.App ||
		(a.Edits != nil && len(a.Edits.Conditions) > 0) || (b.Edits != nil && len(b.Edits.Conditions) > 0) {
		return false
	}
	return slices.ContainsFunc(reviewedPairs, func(p reviewedPair) bool {
		return p.app == a.App && p.trash == a.GuideID &&
			(p.dictionarry == b.GuideID || slices.Contains(b.Definition.FormerIDs, p.dictionarry))
	})
}

// DetectOverlaps groups the profile's formats that would count the same
// thing twice, and says which of each group score. formats must hold every
// format the profile scores.
//
// Only formats from different sources are paired. A guide that has two alike
// means both to count, and its totals must stay as it intends.
//
// Formats stay apart by origin and the user decides which to use: Choices for
// one overlap come first, then the origin in Prefer. If that has no format in
// the overlap, a guide's scores, else the user's own.
func DetectOverlaps(p Profile, formats map[uuid.UUID]customformat.Format) []Overlap {
	ids := make([]uuid.UUID, 0, len(p.Scores))
	keys := map[uuid.UUID]string{}
	for _, s := range p.Scores {
		f, ok := formats[s.FormatID]
		if !ok {
			continue
		}
		ids = append(ids, s.FormatID)
		if k, ok := customformat.ConditionKey(f.Effective().Conditions); ok {
			keys[f.ID] = k
		}
	}
	slices.SortFunc(ids, compareIDs)
	group := map[uuid.UUID]int{} // each format's group, by its first member's index
	for i, id := range ids {
		group[id] = i
	}
	basis := map[uuid.UUID]Basis{}
	for i, x := range ids {
		for _, y := range ids[i+1:] {
			a, b := formats[x], formats[y]
			if a.Origin == b.Origin {
				continue
			}
			how := BasisSameConditions
			if keys[x] == "" || keys[x] != keys[y] {
				if how = BasisReviewed; !reviewed(a, b) {
					continue
				}
			}
			for _, id := range []uuid.UUID{x, y} {
				if basis[id] != BasisReviewed {
					basis[id] = how
				}
			}
			from, to := max(group[x], group[y]), min(group[x], group[y])
			for id, g := range group {
				if g == from {
					group[id] = to
				}
			}
		}
	}
	var out []Overlap
	for i := range ids {
		var members []uuid.UUID
		for _, id := range ids {
			if group[id] == i {
				members = append(members, id)
			}
		}
		if len(members) < 2 {
			continue
		}
		o := Overlap{Formats: members, Basis: BasisSameConditions}
		for _, id := range members {
			if basis[id] == BasisReviewed {
				o.Basis = BasisReviewed
			}
		}
		for _, c := range p.Choices {
			if n := intersect(c.Formats, members); len(n) >= 2 {
				o.Scoring = append(o.Scoring, intersect(c.Scoring, members)...)
			}
		}
		o.ByUser = len(o.Scoring) > 0
		if !o.ByUser {
			o.Scoring = []uuid.UUID{p.defaultScorer(members, formats)}
		}
		slices.SortFunc(o.Scoring, compareIDs)
		o.Reason = overlapReason(o, formats)
		out = append(out, o)
	}
	return out
}

func (p Profile) defaultScorer(members []uuid.UUID, formats map[uuid.UUID]customformat.Format) uuid.UUID {
	rank := func(o customformat.Origin) int {
		switch {
		case o == p.Prefer:
			return 0
		case o.IsGuide():
			return 1
		}
		return 2
	}
	worth := func(id uuid.UUID) int {
		if s := p.ScoreOf(id); s != nil {
			return max(s.Value(), -s.Value())
		}
		return 0
	}
	return slices.MinFunc(members, func(a, b uuid.UUID) int {
		x, y := formats[a], formats[b]
		return cmp.Or(rank(x.Origin)-rank(y.Origin), cmp.Compare(worth(b), worth(a)), strings.Compare(x.GuideID, y.GuideID), compareIDs(a, b))
	})
}

func overlapReason(o Overlap, formats map[uuid.UUID]customformat.Format) string {
	names := func(ids []uuid.UUID) string {
		s := make([]string, len(ids))
		for i, id := range ids {
			f := formats[id]
			s[i] = fmt.Sprintf("%s (%s)", f.Effective().Name, sourceName(f.Origin))
		}
		slices.Sort(s)
		return strings.Join(s, " and ")
	}
	why := " have the same conditions"
	if o.Basis == BasisReviewed {
		why = " look for the same thing"
	}
	switch {
	case !o.ByUser:
		return names(o.Formats) + why + ", so only " + names(o.Scoring) + " scores"
	case len(o.Scoring) == len(o.Formats):
		return names(o.Formats) + why + "; you chose to count them all"
	}
	return names(o.Formats) + why + "; you chose " + names(o.Scoring)
}

func sourceName(o customformat.Origin) string {
	if o == customformat.User {
		return "your own"
	}
	return o.Name()
}

func intersect(a, b []uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range a {
		if slices.Contains(b, id) {
			out = append(out, id)
		}
	}
	return out
}

func compareIDs(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) }

// checkNewChoices refuses a choice that isn't about an overlap the profile
// has. Choices it had before may be waiting for their formats to overlap
// again.
func checkNewChoices(old, p Profile) error {
	for _, c := range p.Choices {
		if slices.ContainsFunc(old.Choices, func(o Choice) bool { return slices.Equal(o.Formats, c.Formats) }) {
			continue
		}
		if !slices.ContainsFunc(p.Overlaps, func(o Overlap) bool { return len(intersect(c.Formats, o.Formats)) == len(c.Formats) }) {
			return refuse("the formats you chose between don't overlap in this profile, so each already scores on its own")
		}
	}
	return nil
}
