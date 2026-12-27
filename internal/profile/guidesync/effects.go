package guidesync

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// The kinds of guide.ProfileEffect. Item is the setting's JSON name; the
// format's label; or for an overlap its formats' labels.
const (
	EffectSetting = "setting"
	EffectScore   = "score"
	EffectOverlap = "overlap"
)

var none = json.RawMessage("null")

// label names a format the same way in a preview and in the review after it.
// A new format gets another UUID each time, so a guide's goes by its guide ID.
func label(f customformat.Format) string {
	id := f.GuideID
	if !f.Origin.IsGuide() {
		id = f.ID.String()
	}
	return labelOf(f.Origin, f.App, id)
}

func labelOf(origin customformat.Origin, app customformat.App, id string) string {
	return fmt.Sprintf("%s/%s/%s", origin, app, id)
}

// formerLabels finds what this guide's stored formats were called before the
// batch, for those that go by another name now.
func formerLabels(ctx context.Context, tx bun.IDB, stored []customformat.Format, before, after guide.Snapshot) (map[uuid.UUID]string, error) {
	type key struct {
		app customformat.App
		id  string
	}
	byKey := func(s guide.Snapshot) map[key]guide.Format {
		m := map[key]guide.Format{}
		for _, f := range s.Formats {
			m[key{f.App, f.GuideID}] = f
		}
		return m
	}
	had, has := byKey(before), byKey(after)
	// A format that undoing a merge restored has its old name back, but the
	// one that went by that name until now is another.
	var made []uuid.UUID
	if err := tx.NewRaw("SELECT id FROM custom_formats WHERE origin = ? AND created_at = now()", after.Guide).Scan(ctx, &made); err != nil {
		return nil, fmt.Errorf("find the formats this batch adds: %w", err)
	}
	out := map[uuid.UUID]string{}
	held := map[key]bool{} // names whose format from before is known
	for _, f := range stored {
		change, ok := strings.CutPrefix(f.GuideID, retiring)
		if !ok {
			continue
		}
		var original string
		if err := tx.NewRaw("SELECT before->>'guide_id' FROM guide_changes WHERE id = ?::uuid", change).Scan(ctx, &original); err != nil {
			return nil, fmt.Errorf("find the name of a format that is being merged: %w", err)
		}
		out[f.ID] = labelOf(f.Origin, f.App, original)
		held[key{f.App, original}] = true
	}
	var renamed []customformat.Format
	for _, f := range stored {
		if strings.HasPrefix(f.GuideID, retiring) || slices.Contains(made, f.ID) {
			continue
		}
		k := key{f.App, f.GuideID}
		if _, ok := had[k]; ok && !held[k] {
			held[k] = true
		} else {
			renamed = append(renamed, f)
		}
	}
	for _, f := range renamed {
		var from []string
		for k, old := range had {
			// The second is an undo: the name from before is the newer one.
			if k.app == f.App && !held[k] && (slices.Contains(has[key{f.App, f.GuideID}].RenamedFrom, k.id) || slices.Contains(old.RenamedFrom, f.GuideID)) {
				from = append(from, k.id)
			}
		}
		if len(from) > 0 {
			out[f.ID] = labelOf(f.Origin, f.App, slices.Min(from))
		}
	}
	return out, nil
}

// view is a profile's formats by label.
type view struct {
	label  map[uuid.UUID]string
	scores map[string]int
}

// scoreEffects lists what changes in the scores in use and in the overlaps.
// was has the former labels of renamed formats.
func scoreEffects(ctx context.Context, t *profile.Tx, old, p profile.Profile, was map[uuid.UUID]string) ([]guide.ProfileEffect, error) {
	var ids []uuid.UUID
	for _, s := range slices.Concat(old.Scores, p.Scores) {
		ids = append(ids, s.FormatID)
	}
	formats, err := t.FormatsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	a, b := view{map[uuid.UUID]string{}, map[string]int{}}, view{map[uuid.UUID]string{}, map[string]int{}}
	beforeNames, afterNames := map[string]bool{}, map[string]bool{}
	for _, s := range old.Scores {
		l := label(formats[s.FormatID])
		if former, ok := was[s.FormatID]; ok {
			l = former
		}
		a.label[s.FormatID], beforeNames[l] = l, true
	}
	names := map[string]string{}
	for _, s := range p.Scores {
		f := formats[s.FormatID]
		l := label(f)
		if strings.HasPrefix(f.GuideID, retiring) { // a user's score holds it; the guard refuses next
			l = was[f.ID]
		}
		b.label[s.FormatID], afterNames[l] = l, true
		names[l] = f.Effective().Name
	}
	for id, l := range a.label {
		if names[l] == "" {
			names[l] = formats[id].Effective().Name
		}
		// A plain rename is no change to the profile, so both sides use the
		// new name. In a merge the names mean different formats.
		if now, ok := b.label[id]; ok && now != l && !beforeNames[now] && !afterNames[l] {
			a.label[id] = now
		}
	}
	for _, s := range old.Scores {
		a.scores[a.label[s.FormatID]] = s.Value()
	}
	for _, s := range p.Scores {
		b.scores[b.label[s.FormatID]] = s.Value()
	}
	var out []guide.ProfileEffect
	add := func(kind, item, reason string, before, after json.RawMessage) {
		out = append(out, guide.ProfileEffect{ProfileID: p.ID, Kind: kind, Item: item, Before: before, After: after, Reason: fmt.Sprintf("%q: %s", p.EffectiveName(), reason)})
	}
	for _, l := range union(a.scores, b.scores) {
		x, had := a.scores[l]
		y, has := b.scores[l]
		switch {
		case !had:
			add(EffectScore, l, fmt.Sprintf("%s is added with %d", names[l], y), none, encode(y))
		case !has:
			add(EffectScore, l, fmt.Sprintf("%s, worth %d, leaves the profile", names[l], x), encode(x), none)
		case x != y:
			add(EffectScore, l, fmt.Sprintf("%s goes from %d to %d", names[l], x, y), encode(x), encode(y))
		}
	}
	before, after := a.overlaps(old), b.overlaps(p)
	for _, item := range union(before, after) {
		x, had := before[item]
		y, has := after[item]
		switch {
		case !had:
			add(EffectOverlap, item, y.reason, none, y.content)
		case !has:
			add(EffectOverlap, item, "no longer the same overlap, was: "+x.reason, x.content, none)
		case string(x.content) != string(y.content):
			add(EffectOverlap, item, y.reason, x.content, y.content)
		}
	}
	return out, nil
}

type overlapView struct {
	content json.RawMessage
	reason  string
}

func (v view) overlaps(p profile.Profile) map[string]overlapView {
	names := func(ids []uuid.UUID) []string {
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = v.label[id]
		}
		slices.Sort(out)
		return out
	}
	m := map[string]overlapView{}
	for _, o := range p.Overlaps {
		content := map[string]any{"scoring": names(o.Scoring), "by_user": o.ByUser}
		if o.LeavesOut != 0 {
			content["leaves_out"] = o.LeavesOut
		}
		m[string(encode(names(o.Formats)))] = overlapView{encode(content), o.Reason}
	}
	return m
}

// settingEffects lists the settings in use that change. One the user has
// replaced doesn't.
func settingEffects(origin customformat.Origin, old, p profile.Profile) ([]guide.ProfileEffect, error) {
	fields := func(p profile.Profile) (map[string]json.RawMessage, error) {
		m := map[string]json.RawMessage{}
		err := json.Unmarshal(encode(p.Effective()), &m)
		m["name"] = encode(p.EffectiveName())
		return m, err
	}
	a, err := fields(old)
	if err != nil {
		return nil, err
	}
	b, err := fields(p)
	if err != nil {
		return nil, err
	}
	var out []guide.ProfileEffect
	for _, k := range union(a, b) {
		for _, m := range []map[string]json.RawMessage{a, b} {
			if m[k] == nil {
				m[k] = none
			}
		}
		if string(a[k]) != string(b[k]) {
			out = append(out, guide.ProfileEffect{ProfileID: p.ID, Kind: EffectSetting, Item: k, Before: a[k], After: b[k],
				Reason: fmt.Sprintf("%q: %s changed %s", p.EffectiveName(), origin.Name(), strings.ReplaceAll(k, "_", " "))})
		}
	}
	return out, nil
}

func union[V any](a, b map[string]V) []string {
	return slices.Compact(slices.Sorted(func(yield func(string) bool) {
		for _, m := range []map[string]V{a, b} {
			for k := range maps.Keys(m) {
				if !yield(k) {
					return
				}
			}
		}
	}))
}
