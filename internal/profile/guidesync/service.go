package guidesync

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// Service makes and changes the profiles that use guide content.
type Service struct {
	db    *bun.DB
	store *profile.Store
	sync  *guide.Sync
}

// NewService returns a service. sync should be made with Adapter.
func NewService(d *db.DB, store *profile.Store, sync *guide.Sync) *Service {
	return &Service{db: d.Bun, store: store, sync: sync}
}

// content is what both guides have accepted, held still for a transaction.
type content struct {
	snapshots map[customformat.Origin]guide.Snapshot
	formats   map[customformat.Origin][]customformat.Format
}

// run locks the guides in their fixed order and then the profiles (see
// profile.Tx), so that nothing accepted meanwhile slips between.
func (s *Service) run(ctx context.Context, fn func(context.Context, *profile.Tx, content) error) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		c := content{map[customformat.Origin]guide.Snapshot{}, map[customformat.Origin][]customformat.Format{}}
		for _, g := range customformat.Guides {
			var err error
			if c.snapshots[g], err = s.sync.AcceptedSnapshotTx(ctx, tx, g); err != nil {
				return fmt.Errorf("read the accepted %s content: %w", g.Name(), err)
			}
		}
		t, err := profile.Lock(ctx, tx)
		if err != nil {
			return err
		}
		for _, g := range customformat.Guides {
			if c.formats[g], err = guideFormats(ctx, tx, g); err != nil {
				return err
			}
		}
		return fn(ctx, t, c)
	})
}

// follow brings every guide's side of p up to date.
func (c content) follow(p profile.Profile) (profile.Profile, error) {
	var err error
	for _, g := range customformat.Guides {
		if p, err = follow(p, c.snapshots[g], c.formats[g]); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (c content) template(p profile.Profile) (guide.Profile, error) {
	i := slices.IndexFunc(c.snapshots[p.Origin].Profiles, func(x guide.Profile) bool { return x.App == p.App && x.GuideID == p.GuideID })
	if i < 0 {
		return guide.Profile{}, fmt.Errorf("%w: %s has no accepted %s template %q", profile.ErrNotFound, p.Origin.Name(), p.App.Name(), p.GuideID)
	}
	return c.snapshots[p.Origin].Profiles[i], nil
}

// Draft builds a profile from an accepted template, with the groups the guide
// turns on by default. Nothing is saved: change what is the user's (Edits,
// Delay, User scores, Choices, Groups) and pass it to Create.
func (s *Service) Draft(ctx context.Context, origin customformat.Origin, app customformat.App, templateID string) (p profile.Profile, err error) {
	if !origin.IsGuide() {
		return p, fmt.Errorf("%q isn't a guide", origin)
	}
	err = s.run(ctx, func(ctx context.Context, t *profile.Tx, c content) error {
		p = profile.Profile{App: app, Origin: origin, GuideID: templateID, Prefer: origin}
		tpl, err := c.template(p)
		if err != nil {
			return err
		}
		p.Name, p.Settings = tpl.Name, tpl.Settings
		for _, g := range c.snapshots[origin].Groups {
			if g.App == app && g.Default && slices.Contains(g.Profiles, templateID) {
				p.Groups = append(p.Groups, profile.GroupUse{Guide: origin, GroupID: g.GuideID})
			}
		}
		if p, err = c.follow(p); err != nil {
			return err
		}
		p, err = t.Resolve(ctx, p)
		return err
	})
	if err != nil {
		return profile.Profile{}, err
	}
	return p, nil
}

// Refresh works out the guide's side of an unsaved profile again, with the
// overlaps: after changing its Groups, or after Create found it out of date.
func (s *Service) Refresh(ctx context.Context, p profile.Profile) (profile.Profile, error) {
	p, err := s.store.WithPrefer(ctx, p)
	if err != nil {
		return profile.Profile{}, err
	}
	err = s.run(ctx, func(ctx context.Context, t *profile.Tx, c content) error {
		if p, err = c.current(p); err != nil {
			return err
		}
		p, err = t.Resolve(ctx, p)
		return err
	})
	if err != nil {
		return profile.Profile{}, err
	}
	return p, nil
}

// current is p with the template and scores as they are accepted now.
func (c content) current(p profile.Profile) (profile.Profile, error) {
	p = p.Clone()
	if p.Origin.IsGuide() {
		tpl, err := c.template(p)
		if err != nil {
			return p, err
		}
		p.Name, p.Settings = tpl.Name, tpl.Settings
	}
	if err := c.checkGroups(p); err != nil {
		return p, err
	}
	return c.follow(p)
}

// Create saves a new profile, built by Draft or by hand. If the guide's side
// isn't what is accepted now, as after an approval in the meantime, it
// returns profile.ErrStale: the user should see the difference (Refresh)
// before saving.
func (s *Service) Create(ctx context.Context, p profile.Profile) (profile.Profile, error) {
	return s.save(ctx, p, (*profile.Tx).Create)
}

// Replace saves p over the profile with its ID, which keeps its library and
// title assignments. It may follow another template of the same guide or
// none, but not move to the other app. p.Revision must be that of the profile
// it replaces.
//
// It refuses to switch a profile to the other guide. That needs a preview of
// everything that changes, which doesn't exist yet. Adding the other guide's
// formats beside the present one's is possible with MixGuides.
func (s *Service) Replace(ctx context.Context, p profile.Profile) (profile.Profile, error) {
	return s.save(ctx, p, func(t *profile.Tx, ctx context.Context, p profile.Profile) (profile.Profile, error) {
		old, err := t.Get(ctx, p.ID)
		if err != nil {
			return p, err
		}
		var ids []uuid.UUID
		for _, x := range slices.Concat(old.Scores, p.Scores) {
			ids = append(ids, x.FormatID)
		}
		formats, err := t.FormatsByID(ctx, ids)
		if err != nil {
			return p, err
		}
		was, now := old.GuidesUsed(formats), p.GuidesUsed(formats)
		for _, g := range now {
			dropped := slices.ContainsFunc(was, func(o customformat.Origin) bool { return !slices.Contains(now, o) })
			relinked := p.Origin == g && old.Origin.IsGuide() && old.Origin != g
			if relinked || (dropped && !slices.Contains(was, g)) {
				return p, &profile.Refused{Reason: fmt.Sprintf("quality profile %q can't be switched to %s yet: that needs a preview of what changes. Make a new profile from %[2]s instead", old.EffectiveName(), g.Name())}
			}
		}
		return t.Save(ctx, p)
	})
}

func (s *Service) save(ctx context.Context, p profile.Profile, write func(*profile.Tx, context.Context, profile.Profile) (profile.Profile, error)) (profile.Profile, error) {
	p, err := s.store.WithPrefer(ctx, p)
	if err != nil {
		return profile.Profile{}, err
	}
	err = s.run(ctx, func(ctx context.Context, t *profile.Tx, c content) error {
		now, err := c.current(p)
		if err != nil {
			return err
		}
		if !profile.SameGuideLayer(p, now) {
			return profile.ErrStale
		}
		p, err = write(t, ctx, now)
		return err
	})
	if err != nil {
		return profile.Profile{}, err
	}
	return p, nil
}

// SetGroups changes which of the guides' format groups a stored profile uses.
func (s *Service) SetGroups(ctx context.Context, id uuid.UUID, groups []profile.GroupUse) (p profile.Profile, err error) {
	err = s.run(ctx, func(ctx context.Context, t *profile.Tx, c content) error {
		old, err := t.Get(ctx, id)
		if err != nil {
			return err
		}
		next := old.Clone()
		next.Groups = groups
		next = next.Clone()
		// One the guide has dropped may stay as it was.
		check := next.Clone()
		check.Groups = slices.DeleteFunc(check.Groups, func(g profile.GroupUse) bool {
			return slices.ContainsFunc(old.Groups, func(o profile.GroupUse) bool { return string(encode(o)) == string(encode(g)) })
		})
		if err := c.checkGroups(check); err != nil {
			return err
		}
		if next, err = c.follow(next); err != nil {
			return err
		}
		p, err = t.Save(ctx, next)
		return err
	})
	if err != nil {
		return profile.Profile{}, err
	}
	return p, nil
}

func (c content) checkGroups(p profile.Profile) error {
	for _, use := range p.Groups {
		s := c.snapshots[use.Guide]
		i := slices.IndexFunc(s.Groups, func(g guide.Group) bool { return g.App == p.App && g.GuideID == use.GroupID })
		if i < 0 {
			return &profile.Refused{Reason: fmt.Sprintf("there is no accepted %s format group %q for %s", use.Guide.Name(), use.GroupID, p.App.Name())}
		}
		g := s.Groups[i]
		if p.Origin == use.Guide && !slices.Contains(g.Profiles, p.GuideID) {
			return &profile.Refused{Reason: fmt.Sprintf("%s doesn't offer the format group %q for this profile", use.Guide.Name(), g.Name)}
		}
		if use.ScoreSet != "" && !slices.ContainsFunc(s.ScoreSets, func(x guide.ScoreSet) bool { return x.App == p.App && x.Name == use.ScoreSet }) {
			return &profile.Refused{Reason: fmt.Sprintf("%s has no score set %q", use.Guide.Name(), use.ScoreSet)}
		}
		members := map[uuid.UUID]guide.GroupFormat{}
		for _, f := range c.formats[use.Guide] {
			j := slices.IndexFunc(g.Formats, func(x guide.GroupFormat) bool { return f.App == p.App && x.GuideID == f.GuideID })
			if j >= 0 {
				members[f.ID] = g.Formats[j]
			}
		}
		for _, id := range slices.Concat(use.On, use.Off) {
			if _, ok := members[id]; !ok {
				return &profile.Refused{Reason: fmt.Sprintf("the format group %q has no format %s", g.Name, id)}
			}
		}
		for _, id := range use.Off {
			if members[id].Required {
				return &profile.Refused{Reason: fmt.Sprintf("the format group %q can't be used without its required formats; turn off the group instead", g.Name)}
			}
			if slices.Contains(use.On, id) {
				return &profile.Refused{Reason: fmt.Sprintf("a format of the group %q is both on and off", g.Name)}
			}
		}
	}
	return nil
}

// Warnings are Store.Warnings, and the formats the profile scores although a
// guide says not to use them together.
func (s *Service) Warnings(ctx context.Context, p profile.Profile, more []customformat.Release) ([]profile.Warning, error) {
	out, err := s.store.Warnings(ctx, p, more)
	if err != nil {
		return nil, err
	}
	for _, g := range customformat.Guides {
		accepted, err := s.sync.AcceptedSnapshot(ctx, g)
		if err != nil {
			return nil, err
		}
		stored, err := guideFormats(ctx, s.db, g)
		if err != nil {
			return nil, err
		}
		for _, c := range accepted.Conflicts {
			var ids []uuid.UUID
			var names []string
			for _, f := range stored {
				if sc := p.ScoreOf(f.ID); f.App == c.App && slices.Contains(c.Formats, f.GuideID) && sc != nil && sc.Value() != 0 {
					ids, names = append(ids, f.ID), append(names, f.Effective().Name)
				}
			}
			if len(ids) < 2 {
				continue
			}
			slices.Sort(names)
			reason := fmt.Sprintf("%s says not to use these together: %q", g.Name(), names)
			if c.Reason != "" {
				reason += ". " + c.Reason
			}
			out = append(out, profile.Warning{Kind: profile.WarnConflict, Formats: ids, Reason: reason})
		}
	}
	return out, nil
}
