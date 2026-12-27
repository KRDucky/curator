package guide

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/google/uuid"
)

type formatRename struct {
	app      customformat.App
	from, to string
}

// validateRenameScoreTransitions protects the identity of scores as well as
// custom format UUIDs. Score-set data is separately reviewable: we do not
// silently rewrite its accepted JSON, or guess which historical name a
// score belongs to after an upstream name is reused. Review the related
// score-set changes and a rename together instead.
//
// This deliberately does not block accepting a dense score set just because
// some *new* formats are skipped. It only guards an existing scored identity
// being renamed, including an unreadable rename with proven lineage.
func validateRenameScoreTransitions(before, after map[itemKey]Item, changes []Change, undo bool, source *Snapshot) error {
	var selected []formatRename
	for _, c := range changes {
		// Losing aliases are explicit retirements, but must not silently
		// drop accepted scores either. The occupied target name (if any)
		// stays a valid score key for the chosen continuing UUID.
		if !undo && choiceID(c) != uuid.Nil && c.Kind == ItemFormat && len(c.After) == 0 {
			old, e := itemFrom(ItemFormat, c.Before)
			if e != nil {
				return e
			}
			for _, parent := range changes {
				if parent.ID == choiceID(c) && parent.ItemID != old.ID {
					selected = append(selected, formatRename{app: c.App, from: old.ID, to: parent.ItemID})
				}
			}
		}
		if c.Kind != ItemFormat || len(prior(c, undo)) == 0 || len(target(c, undo)) == 0 {
			continue
		}
		old, e := itemFrom(ItemFormat, prior(c, undo))
		if e != nil {
			return e
		}
		next, e := itemFrom(ItemFormat, target(c, undo))
		if e != nil {
			return e
		}
		if old.ID != next.ID {
			selected = append(selected, formatRename{app: c.App, from: old.ID, to: next.ID})
		}
	}
	// A score-set-only review must not move a scored ID to the new name
	// while the old format is still the accepted identity.
	var pending []formatRename
	unreadable := map[formatRename]string{}
	addPending := func(app customformat.App, id string, old []string) {
		for _, former := range old {
			k := itemKey{app, ItemFormat, former}
			if _, ok := before[k]; !ok {
				continue
			}
			if _, ok := after[k]; ok {
				pending = append(pending, formatRename{app: app, from: former, to: id})
			}
		}
	}
	if !undo && source != nil {
		for _, f := range source.Formats {
			addPending(f.App, f.GuideID, f.RenamedFrom)
		}
		for _, p := range source.Problems {
			if p.Kind == ItemFormat && !p.NotApplicable {
				addPending(p.App, p.ItemID, p.RenamedFrom)
				for _, old := range p.RenamedFrom {
					unreadable[formatRename{app: p.App, from: old, to: p.ItemID}] = p.Reason
				}
			}
		}
	}
	// An isolated score-set undo can move a score back to a former name.
	// Only guard an actual alias transfer: undoing an explicit score addition
	// that has no earlier key is still allowed.
	if undo {
		for k, i := range before {
			if k.kind != ItemFormat {
				continue
			}
			if _, ok := after[k]; !ok {
				continue
			}
			var f Format
			if e := json.Unmarshal(i.Content, &f); e != nil {
				return e
			}
			for _, old := range f.RenamedFrom {
				if _, ok := after[itemKey{k.app, ItemFormat, old}]; !ok {
					pending = append(pending, formatRename{app: k.app, from: k.id, to: old})
				}
			}
		}
	}
	sortRenames := func(a, b formatRename) int {
		if n := strings.Compare(string(a.app), string(b.app)); n != 0 {
			return n
		}
		if n := strings.Compare(a.from, b.from); n != 0 {
			return n
		}
		return strings.Compare(a.to, b.to)
	}
	slices.SortFunc(selected, sortRenames)
	slices.SortFunc(pending, sortRenames)
	var keys []itemKey
	for k := range before {
		if k.kind == ItemScoreSet {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b itemKey) int {
		if n := strings.Compare(string(a.app), string(b.app)); n != 0 {
			return n
		}
		return strings.Compare(a.id, b.id)
	})
	for _, k := range keys {
		var old, next ScoreSet
		if e := json.Unmarshal(before[k].Content, &old); e != nil {
			return e
		}
		if i, ok := after[k]; ok {
			if e := json.Unmarshal(i.Content, &next); e != nil {
				return e
			}
		} else {
			// Removing the entire score set is itself an explicit review.
			continue
		}
		for _, r := range selected {
			if r.app != k.app {
				continue
			}
			if _, had := old.Scores[r.from]; !had {
				continue
			}
			if _, still := next.Scores[r.from]; still {
				return fmt.Errorf("%s format rename %q → %q needs its %q score-set change in the same review", r.app, r.from, r.to, k.id)
			}
		}
		for _, r := range pending {
			if r.app != k.app {
				continue
			}
			if _, had := old.Scores[r.from]; !had {
				continue
			}
			if _, still := next.Scores[r.from]; still {
				continue
			}
			if undo {
				if _, transfers := next.Scores[r.to]; !transfers {
					continue
				}
			}
			if reason := unreadable[r]; reason != "" {
				return fmt.Errorf("%s score set %q cannot change the score for %q: renamed format %q is unreadable: %s", r.app, k.id, r.from, r.to, reason)
			}
			return fmt.Errorf("%s score set %q needs the format rename %q → %q in the same review", r.app, k.id, r.from, r.to)
		}
	}
	return nil
}
