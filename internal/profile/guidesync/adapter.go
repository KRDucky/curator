// Package guidesync connects quality profiles to the guides: it keeps the
// guide's side of each profile up to date when the user accepts a guide's
// changes (Adapter), and builds profiles from accepted templates (Service).
//
// It exists because guide imports profile, so profile can't know guide.
// Everything a guide writes comes from its accepted content, never from the
// download: a change the user skipped has no way in.
package guidesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// retiring starts the temporary guide ID of a format that gives up its name
// to another during a merge (guide.stageChoiceRetirements). What follows is
// the ID of the change that removes it.
const retiring = "rename-retirement:"

// Adapter writes accepted guide changes to the profiles. It has no state and
// uses only the transaction it is given.
type Adapter struct{}

var _ guide.ProfileSync = Adapter{}

// ApplyGuideProfile updates the name and settings of the profiles that follow
// a template. Their scores follow in ReconcileGuide, when every format of the
// batch is in place. A new template makes no profile, so one the user deleted
// stays deleted; a template that is still followed can't go.
func (Adapter) ApplyGuideProfile(ctx context.Context, tx bun.IDB, origin customformat.Origin, before, after *guide.Profile, ids map[string]uuid.UUID) ([]guide.ProfileEffect, error) {
	if before == nil && after == nil {
		return nil, errors.New("a profile change has neither an old nor a new template")
	}
	if after != nil {
		for id := range after.Scores {
			if _, ok := ids[id]; !ok || strings.HasPrefix(id, retiring) {
				return nil, fmt.Errorf("the template %q scores the format %q, which isn't accepted; accept that format too", after.Name, id)
			}
		}
	}
	if before == nil {
		return nil, nil
	}
	t, err := profile.Lock(ctx, tx)
	if err != nil {
		return nil, err
	}
	ps, err := t.Following(ctx, origin, before.App, before.GuideID)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	if after == nil {
		names := make([]string, len(ps))
		for i, p := range ps {
			names[i] = fmt.Sprintf("%q", p.EffectiveName())
		}
		return nil, &profile.Refused{Reason: fmt.Sprintf("the template %q can't be removed while quality profiles follow it: %s. Detach or delete them first", before.Name, strings.Join(names, ", "))}
	}
	if after.App != before.App {
		return nil, fmt.Errorf("the template %q can't move to another app", before.Name)
	}
	var out []guide.ProfileEffect
	for _, old := range ps {
		p := old.Clone()
		p.GuideID, p.Name, p.Settings = after.GuideID, after.Name, after.Settings
		if p.GuideID == old.GuideID && p.Name == old.Name && string(encode(p.Settings)) == string(encode(old.Settings)) {
			continue
		}
		if p, err = t.SaveGuideLayer(ctx, p); err != nil {
			return nil, err
		}
		effects, err := settingEffects(origin, old, p)
		if err != nil {
			return nil, err
		}
		out = append(out, effects...)
	}
	return out, nil
}

// GuardFormatRemoval refuses to remove a format any profile refers to.
func (Adapter) GuardFormatRemoval(ctx context.Context, tx bun.IDB, format uuid.UUID) error {
	t, err := profile.Lock(ctx, tx)
	if err != nil {
		return err
	}
	return t.GuardFormat(ctx, format)
}

// ReconcileGuide works out the guide's scores in every profile again from the
// accepted content, finds each format by its present ID, and settles the
// overlaps. The user's scores stay on the formats they were given to.
func (Adapter) ReconcileGuide(ctx context.Context, tx bun.IDB, before, after guide.Snapshot) ([]guide.ProfileEffect, error) {
	t, err := profile.Lock(ctx, tx)
	if err != nil {
		return nil, err
	}
	ps, err := t.All(ctx)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	stored, err := guideFormats(ctx, tx, after.Guide)
	if err != nil {
		return nil, err
	}
	was, err := formerLabels(ctx, tx, stored, before, after)
	if err != nil {
		return nil, err
	}
	var out []guide.ProfileEffect
	for _, old := range ps {
		p, err := follow(old, after, stored)
		if err != nil {
			return nil, err
		}
		if p, err = t.Save(ctx, p); err != nil {
			return nil, err
		}
		if p.Revision == old.Revision {
			continue
		}
		effects, err := scoreEffects(ctx, t, old, p, was)
		if err != nil {
			return nil, err
		}
		out = append(out, effects...)
	}
	return out, nil
}

// guideFormats returns a guide's stored formats, those giving up their name
// included.
func guideFormats(ctx context.Context, tx bun.IDB, origin customformat.Origin) ([]customformat.Format, error) {
	var fs []customformat.Format
	if err := tx.NewSelect().Model(&fs).Where("origin = ?", origin).Order("id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("read custom formats: %w", err)
	}
	return fs, nil
}

// follow returns p with this guide's scores as the accepted content has them.
// Other sources' scores and everything of the user's are left as they are.
func follow(p profile.Profile, accepted guide.Snapshot, stored []customformat.Format) (profile.Profile, error) {
	p = p.Clone()
	ids := map[string]uuid.UUID{}
	own := map[uuid.UUID]bool{}
	for _, f := range stored {
		own[f.ID] = true
		if f.App == p.App && !strings.HasPrefix(f.GuideID, retiring) {
			ids[f.GuideID] = f.ID
		}
	}
	scores := map[uuid.UUID]int{}
	templateSet := ""
	if p.Origin == accepted.Guide {
		i := slices.IndexFunc(accepted.Profiles, func(x guide.Profile) bool { return x.App == p.App && x.GuideID == p.GuideID })
		if i < 0 {
			return p, fmt.Errorf("quality profile %q follows the template %q, which isn't accepted", p.EffectiveName(), p.GuideID)
		}
		templateSet = accepted.Profiles[i].ScoreSet
		for id, v := range accepted.Profiles[i].Scores {
			format, ok := ids[id]
			if !ok {
				return p, fmt.Errorf("the template %q scores the format %q, which isn't accepted", accepted.Profiles[i].Name, id)
			}
			scores[format] = v
		}
	}
	for _, use := range p.Groups {
		if use.Guide != accepted.Guide {
			continue
		}
		i := slices.IndexFunc(accepted.Groups, func(g guide.Group) bool { return g.App == p.App && g.GuideID == use.GroupID })
		if i < 0 {
			continue // The guide dropped it. The user's choice waits in case it returns.
		}
		set := use.ScoreSet
		if set == "" {
			set = templateSet
		}
		for _, f := range accepted.Groups[i].Formats {
			format, ok := ids[f.GuideID]
			if !ok {
				return p, fmt.Errorf("the group %q has the format %q, which isn't accepted", accepted.Groups[i].Name, f.GuideID)
			}
			if _, scored := scores[format]; !scored && uses(use, f, format) {
				scores[format] = setScore(accepted, p.App, set, f.GuideID)
			}
		}
	}
	kept := p.Scores[:0]
	for _, s := range p.Scores {
		if own[s.FormatID] {
			s.Guide = nil
			if v, ok := scores[s.FormatID]; ok {
				s.Guide = &v
				delete(scores, s.FormatID)
			}
		}
		if s.Guide != nil || s.User != nil {
			kept = append(kept, s)
		}
	}
	for id, v := range scores {
		kept = append(kept, profile.Score{FormatID: id, Guide: &v})
	}
	p.Scores = kept
	return p, nil
}

func uses(use profile.GroupUse, f guide.GroupFormat, format uuid.UUID) bool {
	return f.Required || slices.Contains(use.On, format) || (f.Default && !slices.Contains(use.Off, format))
}

// setScore is a format's score in a set, else in the guide's default set,
// else 0, as TRaSH defines it.
func setScore(s guide.Snapshot, app customformat.App, set, format string) int {
	for _, name := range []string{set, defaultSet} {
		for _, x := range s.ScoreSets {
			if x.App == app && x.Name == name {
				if v, ok := x.Scores[format]; ok {
					return v
				}
			}
		}
	}
	return 0
}

const defaultSet = "default"

func encode(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("guidesync: " + err.Error()) // plain data always encodes
	}
	return b
}
