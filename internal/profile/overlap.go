package profile

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
)

// reviewedPair is a TRaSH format and the Dictionarry format with the same
// purpose but different conditions.
type reviewedPair struct {
	app                customformat.App
	trash, dictionarry string // guide IDs
}

// reviewedPairs each have one purpose (TRaSH-Guides b839273, Dictionarry
// 7f8638a). docs/M5-5-HANDOFF.md has how they compare on release names.
//
// They are related, not equal: no pair has the same conditions. So they are
// only warned about (similarFormats), and both keep scoring. Should a guide
// give both the same conditions, DetectOverlaps finds that by itself.
//
// Formats made to block releases (BR-DISK and Full Disc, Extras, Upscaled)
// are left out: counting two blocks does no harm.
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

// matchKey identifies what f matches, or is "" if that isn't certain. A
// Curator fix makes a format match otherwise than its conditions say, and
// whether it is on is a setting of its own, so such a format equals no other.
func matchKey(f customformat.Format) string {
	if _, fixed := f.Fix(nil); fixed {
		return ""
	}
	key, _ := customformat.ConditionKey(f.Effective().Conditions)
	return key
}

// DetectOverlaps groups the profile's formats that match exactly the same
// releases and come from different origins, and says which of each group
// score. formats must hold every format the profile scores.
//
// Formats stay apart by origin, and one origin scores, with all its formats
// in the overlap: a guide that has two alike means both to count, and its
// totals must stay as it intends. Which origin that is, the user decides:
//
//   - Choices for the overlap come first.
//   - Otherwise a penalty is never left out for a milder score: if any format
//     in the overlap has a negative score, the origin with the lowest total
//     scores.
//   - Otherwise the origin in Prefer, the profile's own guide, a guide, the
//     user's own.
func DetectOverlaps(p Profile, formats map[uuid.UUID]customformat.Format) []Overlap {
	groups := map[string][]uuid.UUID{}
	for _, s := range p.Scores {
		if f, ok := formats[s.FormatID]; ok {
			if k := matchKey(f); k != "" {
				groups[k] = append(groups[k], f.ID)
			}
		}
	}
	var out []Overlap
	for _, members := range groups {
		if !slices.ContainsFunc(members, func(id uuid.UUID) bool { return formats[id].Origin != formats[members[0]].Origin }) {
			continue
		}
		slices.SortFunc(members, compareIDs)
		o := Overlap{Formats: members, Basis: BasisSameConditions}
		var note string
		if o.Scoring, note = p.chosen(members, formats); note == "" && len(o.Scoring) > 0 {
			o.ByUser = true
			for _, id := range members {
				if v := p.worth([]uuid.UUID{id}); !slices.Contains(o.Scoring, id) && v < min(0, p.worth(o.Scoring)) {
					o.LeavesOut = min(o.LeavesOut, v)
				}
			}
			if o.LeavesOut < 0 {
				note = fmt.Sprintf(". That leaves out a penalty of %d", o.LeavesOut)
			}
		} else {
			var why string
			o.Scoring, why = p.defaultScoring(members, formats)
			note = why + note
		}
		slices.SortFunc(o.Scoring, compareIDs)
		o.Reason = overlapReason(o, formats) + note
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Overlap) int { return compareIDs(a.Formats[0], b.Formats[0]) })
	return out
}

func (p Profile) worth(ids []uuid.UUID) int {
	n := 0
	for _, id := range ids {
		if s := p.ScoreOf(id); s != nil {
			n += s.Value()
		}
	}
	return n
}

func ofOrigin(ids []uuid.UUID, o customformat.Origin, formats map[uuid.UUID]customformat.Format) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range ids {
		if formats[id].Origin == o {
			out = append(out, id)
		}
	}
	return out
}

// chosen applies the user's Choices to an overlap; nil if there are none for
// it. Formats a choice doesn't name score with a chosen one of their origin.
// If a penalty would be left out that the choice doesn't name, because it
// joined later, the choice isn't about this overlap and note says so.
func (p Profile) chosen(members []uuid.UUID, formats map[uuid.UUID]customformat.Format) (scoring []uuid.UUID, note string) {
	var named []uuid.UUID
	for _, c := range p.Choices {
		if n := intersect(c.Formats, members); len(n) >= 2 {
			named = append(named, n...)
			scoring = append(scoring, intersect(c.Scoring, members)...)
		}
	}
	if len(scoring) == 0 {
		return nil, ""
	}
	picked := slices.Clone(scoring)
	var lost []uuid.UUID
	for _, id := range members {
		switch {
		case slices.Contains(named, id):
		case len(ofOrigin(picked, formats[id].Origin, formats)) > 0:
			scoring = append(scoring, id)
		case p.worth([]uuid.UUID{id}) < 0:
			lost = append(lost, id)
		}
	}
	if len(lost) > 0 && p.worth(lost) < p.worth(scoring) {
		return nil, ". Your earlier choice doesn't cover " + formatNames(lost, formats) + "; choose again to change this"
	}
	return scoring, ""
}

// defaultScoring picks the origin that scores without a choice. why is set
// if it isn't the one the user prefers.
func (p Profile) defaultScoring(members []uuid.UUID, formats map[uuid.UUID]customformat.Format) (scoring []uuid.UUID, why string) {
	var first, lowest []uuid.UUID
	order := []customformat.Origin{p.Prefer}
	if p.Origin.IsGuide() {
		order = append(order, p.Origin)
	}
	for _, o := range slices.Concat(order, customformat.Guides, []customformat.Origin{customformat.User}) {
		ids := ofOrigin(members, o, formats)
		if len(ids) == 0 {
			continue
		}
		if first == nil {
			first, lowest = ids, ids
		}
		if p.worth(ids) < p.worth(lowest) {
			lowest = ids
		}
	}
	penalty := slices.ContainsFunc(members, func(id uuid.UUID) bool { return p.worth([]uuid.UUID{id}) < 0 })
	if penalty && p.worth(lowest) < p.worth(first) {
		return lowest, ": one of these formats lowers the score, so the lowest total counts unless you choose otherwise"
	}
	return first, ""
}

func formatNames(ids []uuid.UUID, formats map[uuid.UUID]customformat.Format) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		f := formats[id]
		s[i] = fmt.Sprintf("%s (%s)", f.Effective().Name, sourceName(f.Origin))
	}
	slices.Sort(s)
	return strings.Join(s, " and ")
}

func overlapReason(o Overlap, formats map[uuid.UUID]customformat.Format) string {
	all := formatNames(o.Formats, formats) + " have the same conditions"
	switch {
	case !o.ByUser && len(o.Scoring) == 1:
		return all + ", so only " + formatNames(o.Scoring, formats) + " scores"
	case !o.ByUser:
		return all + ", so only " + formatNames(o.Scoring, formats) + " score"
	case len(o.Scoring) == len(o.Formats):
		return all + "; you chose to count them all"
	}
	return all + "; you chose " + formatNames(o.Scoring, formats)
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
