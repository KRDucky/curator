package recommend

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

func (b *builder) edit() *profile.Edits {
	p := &b.r.Profile
	if !p.Origin.IsGuide() {
		return nil
	}
	if p.Edits == nil {
		p.Edits = &profile.Edits{}
	}
	return p.Edits
}

func (b *builder) editLanguage(v string) {
	if e := b.edit(); e != nil {
		e.Language = &v
	} else {
		b.r.Profile.Settings.Language = v
	}
}
func (b *builder) editQualities(v []profile.QualityItem) {
	if e := b.edit(); e != nil {
		e.Qualities = v
	} else {
		b.r.Profile.Settings.Qualities = v
	}
}
func (b *builder) editCutoff(v string, q string) {
	if e := b.edit(); e != nil {
		e.UpgradeUntil = &v
	} else {
		b.r.Profile.Settings.UpgradeUntil = v
	}
	b.setting("upgrade_until", q, "Stop quality upgrades at "+v+".")
}
func (b *builder) editUpgrades(v bool) {
	if e := b.edit(); e != nil {
		e.UpgradesAllowed = &v
	} else {
		b.r.Profile.Settings.UpgradesAllowed = v
	}
}

func sourceRank(q quality.Quality) int {
	switch {
	case q.Source == quality.SourceWeb || q.Source == quality.SourceWebRip:
		return 1
	case q.Source == quality.SourceBluray && q.Modifier == quality.ModifierNone:
		return 2
	case q.Source == quality.SourceBluray && q.Modifier == quality.ModifierRemux:
		return 3
	default:
		return 0
	}
}

func bestQualityRank(items []profile.QualityItem) int {
	best := 0
	for _, item := range items {
		if item.Allowed {
			for _, key := range item.Qualities {
				q, _ := quality.ByKey(key)
				best = max(best, q.Resolution*10+sourceRank(q))
			}
		}
	}
	return best
}

func (b *builder) qualities() {
	res, src := b.prefs.answer("resolution"), b.prefs.answer("source")
	if res == "" && src == "" {
		return
	}
	s := b.r.Profile.Effective()
	ceiling := 0
	allowedRanks := map[int]bool{}
	for _, item := range s.Qualities {
		if !item.Allowed {
			continue
		}
		for _, key := range item.Qualities {
			q, _ := quality.ByKey(key)
			ceiling = max(ceiling, q.Resolution)
			allowedRanks[sourceRank(q)] = true
		}
	}
	if res != "" {
		ceiling, _ = strconv.Atoi(strings.TrimSuffix(res, "p"))
	}
	maxRank := map[string]int{"web": 1, "bluray": 2, "remux": 3}[src]
	var items []profile.QualityItem
	hasTarget, hasSource := false, false
	for _, item := range s.Qualities {
		var yes, no []string
		for _, key := range item.Qualities {
			q, ok := quality.ByKey(key)
			rank := sourceRank(q)
			allowed := ok && q.Resolution > 0 && q.Resolution <= ceiling && item.Allowed
			if maxRank > 0 {
				allowed = ok && q.Resolution > 0 && q.Resolution <= ceiling && rank > 0 && rank <= maxRank &&
					(item.Allowed || q.Resolution == ceiling)
			} else if res != "" && ok && q.Resolution == ceiling && rank > 0 && allowedRanks[rank] {
				// An explicit change to the resolution can enable an equivalent
				// source at the new ceiling, not a new source class.
				allowed = true
			}
			if allowed {
				yes = append(yes, key)
				hasTarget = hasTarget || q.Resolution == ceiling
				hasSource = hasSource || (rank == maxRank && q.Resolution == ceiling)
			} else {
				no = append(no, key)
			}
		}
		// Split disabled members, and name the surviving group for what it
		// actually contains.
		if len(yes) == 0 {
			item.Allowed = false
			items = append(items, item)
		} else {
			name := item.Name
			if len(no) > 0 {
				name = strings.Join(yes, " + ")
			}
			items = append(items, profile.QualityItem{Name: name, Allowed: true, Qualities: yes})
			for _, key := range no {
				items = append(items, profile.QualityItem{Name: key, Qualities: []string{key}})
			}
		}
	}
	if !hasTarget || (maxRank != 0 && !hasSource) {
		b.problem([]string{"resolution", "source"}, "The template does not contain the requested resolution/source combination. Choose different answers or a separate template.")
		return
	}
	// Explicit source preferences rank an enabled remux/encode over WEB at
	// the same resolution. Keep guide ordering within each equal preference.
	if maxRank > 0 || res != "" {
		rank := func(i profile.QualityItem) int {
			if !i.Allowed {
				return -1
			}
			n := 0
			for _, k := range i.Qualities {
				q, _ := quality.ByKey(k)
				r := q.Resolution * 10
				if maxRank > 0 {
					r += sourceRank(q)
				}
				n = max(n, r)
			}
			return n
		}
		slices.SortStableFunc(items, func(a, b profile.QualityItem) int { return rank(b) - rank(a) })
	}
	b.editQualities(items)
	question := "resolution"
	if src != "" {
		question = "source"
	}
	b.setting("qualities", question, fmt.Sprintf("Resolution ceiling %dp; source answer %q. Preserve the guide's group ordering within equal preferences.", ceiling, src))
	if s.UpgradesAllowed && (b.r.Profile.Revision == 0 || bestQualityRank(items) > bestQualityRank(s.Qualities) || !slices.ContainsFunc(items, func(i profile.QualityItem) bool { return i.Allowed && i.Name == s.UpgradeUntil })) {
		for _, item := range items {
			if item.Allowed {
				b.editCutoff(item.Name, question)
				break
			}
		}
	}
}

func (b *builder) finishSettings() {
	switch b.prefs.answer("upgrades") {
	case "off":
		b.editUpgrades(false)
		b.setting("upgrades_allowed", "upgrades", "Keep the first acceptable file.")
	case "best":
		b.editUpgrades(true)
		b.setting("upgrades_allowed", "upgrades", "Allow quality and score upgrades.")
		p := &b.r.Profile
		for _, item := range p.Effective().Qualities {
			if item.Allowed {
				b.editCutoff(item.Name, "upgrades")
				break
			}
		}
		s := p.Effective()
		positive := int64(0)
		for _, score := range p.Scores {
			positive += int64(max(0, score.Value()))
		}
		if positive > math.MaxInt32 {
			b.problem([]string{"upgrades"}, "The sum of positive scores exceeds the supported score cutoff. Review the score limits.")
			return
		}
		cutoff := max(s.UpgradeUntilScore, s.MinScore, int(positive))
		increment := max(s.MinUpgradeScore, 1)
		if e := b.edit(); e != nil {
			e.UpgradeUntilScore, e.MinUpgradeScore = &cutoff, &increment
		} else {
			p.Settings.UpgradeUntilScore, p.Settings.MinUpgradeScore = cutoff, increment
		}
		b.setting("upgrade_until_score", "upgrades", fmt.Sprintf("Keep upgrading toward score %d; stop when quality and score cutoffs are met.", cutoff))
		b.setting("min_upgrade_score", "upgrades", fmt.Sprintf("Require at least %d points of improvement.", increment))
	}
}

func (b *builder) baselineReasons() {
	p := b.r.Profile
	for _, setting := range settingValues(p) {
		if slices.ContainsFunc(b.r.Reasons, func(r Reason) bool { return r.Setting == setting.name }) {
			continue
		}
		origin := p.Origin
		if setting.edited {
			origin = customformat.User
		}
		b.reason(Subject{Setting: setting.name}, origin, "", "Keep the current value: "+setting.value)
	}
}
