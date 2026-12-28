package recommend

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/profile"
)

type settingValue struct {
	name, value string
	edited      bool
}

func jsonText(v any) string {
	raw, _ := json.Marshal(v) // profile values are plain JSON data
	return string(raw)
}

func settingValues(p profile.Profile) []settingValue {
	s, e := p.Effective(), p.Edits
	if e == nil {
		e = &profile.Edits{}
	}
	v := func(name string, value any, edited bool) settingValue {
		return settingValue{name, jsonText(value), edited}
	}
	return []settingValue{
		v("name", p.EffectiveName(), e.Name != nil),
		v("qualities", s.Qualities, len(e.Qualities) != 0),
		v("upgrades_allowed", s.UpgradesAllowed, e.UpgradesAllowed != nil),
		v("upgrade_until", s.UpgradeUntil, e.UpgradeUntil != nil),
		v("min_score", s.MinScore, e.MinScore != nil),
		v("upgrade_until_score", s.UpgradeUntilScore, e.UpgradeUntilScore != nil),
		v("min_upgrade_score", s.MinUpgradeScore, e.MinUpgradeScore != nil),
		v("language", s.Language, e.Language != nil),
		v("delay", p.Delay, true),
		v("guide", p.Guide, false),
		v("guide_id", p.GuideID, false),
		v("prefer", p.Prefer, true),
		v("mix_guides", p.MixGuides, true),
		v("groups", p.Groups, true),
		v("choices", p.Choices, true),
		v("overlaps", p.Overlaps, false),
	}
}

func (v settingValue) display() string {
	if v.edited {
		return v.value + " (user override)"
	}
	return v.value
}

// Diff compares effective settings, explicit overrides (even equal-valued
// ones), scores and overlap choices. It excludes timestamps and revision.
func Diff(from, to profile.Profile) []Change {
	var out []Change
	f, t := settingValues(from), settingValues(to)
	for i := range f {
		if f[i] != t[i] {
			out = append(out, Change{Subject: Subject{Setting: f[i].name}, From: f[i].display(), To: t[i].display()})
		}
	}
	ids := map[uuid.UUID]bool{}
	for _, p := range []profile.Profile{from, to} {
		for _, s := range p.Scores {
			ids[s.FormatID] = true
		}
	}
	var sorted []uuid.UUID
	for id := range ids {
		sorted = append(sorted, id)
	}
	slices.SortFunc(sorted, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	scoreText := func(s *profile.Score) string {
		if s == nil {
			return ""
		}
		if s.User != nil {
			if s.WizardQuestion != "" {
				if s.Guide != nil {
					return fmt.Sprintf("%d (wizard %s override; guide %d)", *s.User, s.WizardQuestion, *s.Guide)
				}
				return fmt.Sprintf("%d (wizard %s score)", *s.User, s.WizardQuestion)
			}
			if s.Guide != nil {
				return fmt.Sprintf("%d (user override; guide %d)", *s.User, *s.Guide)
			}
			return fmt.Sprintf("%d (user score)", *s.User)
		}
		return fmt.Sprintf("%d (guide score)", s.Value())
	}
	for _, id := range sorted {
		before, after := scoreText(from.ScoreOf(id)), scoreText(to.ScoreOf(id))
		if before != after {
			out = append(out, Change{Subject: Subject{FormatID: &id}, From: before, To: after})
		}
	}
	return out
}
