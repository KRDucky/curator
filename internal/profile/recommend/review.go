package recommend

import (
	"fmt"
	"slices"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/parser/quality"
)

func hardGuidePenalty(g customformat.Origin, value int) bool {
	if g == customformat.Dictionarry {
		return value <= -999999
	}
	return value <= -10000
}

// roleMatch is identity based, including verified rename lineage. It is used
// only to identify scores already present, not to create missing definitions.
func (b *builder) roleMatch(f customformat.Format, role string) bool {
	if f.Origin != b.r.Guide || f.App != b.r.Profile.App {
		return false
	}
	ids := roles[role]
	id := ids.sonarr
	if f.App == customformat.Radarr {
		id = ids.radarr
	}
	if f.Origin == customformat.Dictionarry {
		id = ids.dictionarry
	}
	return b.hasIdentity(f, id)
}

func (b *builder) hasIdentity(f customformat.Format, id string) bool {
	if id == "" {
		return false
	}
	s, ok := snapshot(b.accepted, f.Origin)
	return ok && slices.ContainsFunc(s.Formats, func(x guide.Format) bool {
		return x.App == f.App && x.GuideID == f.GuideID &&
			(x.GuideID == id || slices.Contains(x.RenamedFrom, id))
	})
}

func (b *builder) priorDualOrDub() bool {
	for _, score := range b.r.Profile.Scores {
		if score.WizardQuestion != "anime-audio" || score.Value() <= 0 {
			continue
		}
		f := b.formats[score.FormatID]
		if b.roleMatch(f, "dual") || b.roleMatch(f, "dub") {
			return true
		}
	}
	return false
}

var questionRoles = map[string][]string{
	"hdr":          {"sdr", "sdr-nonweb", "hdr", "hdr10plus", "dv", "dv-only"},
	"codec":        {"av1", "hevc", "h264"},
	"audio":        {"atmos", "atmos-dd", "dtsx", "truehd", "dtshd", "flac"},
	"anime-audio":  {"dual", "dub", "raw"},
	"anime-source": {"fansub"},
}

// A prior manually entered score for a different choice could defeat the
// newly requested answer. Do not infer that it is wizard-owned.
func (b *builder) checkManualRoleScores() {
	for _, q := range Questions() {
		if b.prefs.answer(q.ID) == "" {
			continue
		}
		for _, score := range b.r.Profile.Scores {
			if score.User == nil || score.WizardQuestion != "" ||
				(score.Guide != nil && *score.User == *score.Guide) || b.changed[score.FormatID] == q.ID {
				continue
			}
			f := b.formats[score.FormatID]
			if slices.ContainsFunc(questionRoles[q.ID], func(role string) bool { return b.roleMatch(f, role) }) {
				b.problem([]string{q.ID}, fmt.Sprintf("Your manual score of %d for %s may affect this answer. Review it manually; it has been preserved.", score.Value(), f.Effective().Name))
			}
		}
	}
}

// Keep prior wizard hard blocks safe even when a later answer adds positive
// bonuses but does not re-answer the original blocking question.
func (b *builder) recheckOwnedBlocks() {
	for _, score := range b.r.Profile.Scores {
		q := score.WizardQuestion
		if q == "" || b.prefs.answer(q) != "" || score.Value() >= 0 {
			continue
		}
		f := b.formats[score.FormatID]
		if q == "codec" && b.roleMatch(f, "av1") || q == "hdr" && b.roleMatch(f, "dv-only") {
			b.blocks = append(b.blocks, block{score.FormatID, q})
		}
	}
}

// The pinned guides have deliberately disallowed HD HEVC formats in some
// templates. A separate positive general codec/HDR score cannot make these
// a valid recommendation. Don't change that penalty; show the conflict.
// Use stable guide identities, not a fuzzy format name.
func (b *builder) checkTemplateConstraints() {
	var questions []string
	if b.prefs.answer("codec") == "hevc" {
		questions = append(questions, "codec")
	}
	if a := b.prefs.answer("hdr"); a == "hdr10" || a == "dv-fallback" {
		questions = append(questions, "hdr")
	}
	if len(questions) == 0 {
		return
	}
	ceiling := 0
	for _, item := range b.r.Profile.Effective().Qualities {
		if item.Allowed {
			for _, k := range item.Qualities {
				q, _ := quality.ByKey(k)
				ceiling = max(ceiling, q.Resolution)
			}
		}
	}
	if ceiling == 0 || ceiling > 1080 {
		return
	}
	for _, sc := range b.r.Profile.Scores {
		f := b.formats[sc.FormatID]
		if f.Origin != b.r.Guide || !hardGuidePenalty(b.r.Guide, sc.Value()) {
			continue
		}
		id := "47435ece6b99a0b477caf360e79ba0bb" // TRaSH x265 (HD), Sonarr
		if f.App == customformat.Radarr {
			id = "dc98083864ea246d05a42df0d05f81cc"
		}
		help := "Choose 2160p or explicitly review the template's restriction."
		if f.Origin == customformat.Dictionarry {
			id = "x265" // Dictionarry's HD-only x265 format
			help = "Choose 2160p, or a compatible Blu-ray HDR template, or explicitly review the restriction."
		}
		if b.hasIdentity(f, id) {
			b.problem(questions, fmt.Sprintf("%s (%d) blocks the HD HEVC releases this answer asks for. %s", f.Effective().Name, sc.Value(), help))
		}
	}
}
