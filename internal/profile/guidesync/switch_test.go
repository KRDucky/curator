package guidesync

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

const noSwitch = "can't be switched to Dictionarry"

// bothGuides accepts one template, format and group from each guide.
func bothGuides(f *fixture) {
	for _, g := range customformat.Guides {
		f.accept(withGroup(g, "1", 10))
	}
}

func withGroup(g customformat.Origin, rev string, score int) guide.Snapshot {
	s := snapshot(g, rev, map[string]int{"a": score}, format("a", "a"+string(g)))
	s.Groups = []guide.Group{{App: customformat.Radarr, GuideID: "g", Name: "G", Profiles: []string{"p"}, Formats: []guide.GroupFormat{{GuideID: "a", Default: true}}}}
	return s
}

func TestSetGroupsRejectsUnreviewedGuideSwitch(t *testing.T) {
	f := newFixture(t)
	bothGuides(f)
	use := func(g customformat.Origin) []profile.GroupUse { return []profile.GroupUse{{Guide: g, GroupID: "g"}} }
	p, err := f.svc.SetGroups(f.ctx, f.manual(nil).ID, use(trash))
	f.must(err)
	before := f.dump()
	_, err = f.svc.SetGroups(f.ctx, p.ID, use(dict))
	f.refused(err, noSwitch)
	if f.dump() != before {
		t.Error("a refused switch changed something")
	}
	_, err = f.svc.SetGroups(f.ctx, p.ID, nil)
	f.must(err)
	_, err = f.svc.SetGroups(f.ctx, p.ID, use(dict))
	f.refused(err, noSwitch)
}

func TestReplaceRejectsUnreviewedGuideSwitch(t *testing.T) {
	f := newFixture(t)
	bothGuides(f)
	old := f.linked(trash)
	before := f.dump()
	for _, mix := range []bool{false, true} {
		next, err := f.svc.Draft(f.ctx, dict, customformat.Radarr, "p")
		f.must(err)
		next.ID, next.Revision, next.MixGuides = old.ID, old.Revision, mix
		if mix { // keep something of the first guide
			next.SetScore(f.format(trash, "a").ID, ptr(1))
		}
		_, err = f.svc.Replace(f.ctx, next)
		f.refused(err, noSwitch)
	}
	if f.dump() != before {
		t.Error("a refused switch changed something")
	}
}

func TestDefaultGuideChangePreservesExistingProfiles(t *testing.T) {
	f := newFixture(t)
	bothGuides(f)
	f.linked(trash)
	f.manual(map[uuid.UUID]int{f.format(trash, "a").ID: 5})
	before := f.dump()
	f.must(f.guides.SetDefault(f.ctx, dict))
	if f.dump() != before {
		t.Error("changing the default guide changed a profile")
	}
	// The next update doesn't bring the new default in either.
	f.accept(withGroup(trash, "2", 11))
	ps, err := f.store.List(f.ctx, customformat.Radarr)
	f.must(err)
	for _, p := range ps {
		if p.Prefer != trash || p.ScoreOf(f.format(dict, "a").ID) != nil {
			t.Errorf("%+v", p)
		}
	}
}

// staleOverlap drafts a mixed profile, and then accepts an update that makes
// two of its formats overlap without changing a score. ID and Revision are
// those of a saved profile made the same way.
func staleOverlap(f *fixture) (d profile.Profile) {
	f.Helper()
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "vp9")))
	f.accept(snapshot(dict, "1", nil, format("d", "av1")))
	add := func(p *profile.Profile) { p.MixGuides = true; p.SetScore(f.format(dict, "d").ID, ptr(4)) }
	saved := f.update(f.linked(trash).ID, add)
	d, err := f.svc.Draft(f.ctx, trash, customformat.Radarr, "p")
	f.must(err)
	add(&d)
	d, err = f.svc.Refresh(f.ctx, d)
	f.must(err)
	if len(d.Overlaps) != 0 {
		f.Fatalf("%+v", d.Overlaps)
	}
	effects := f.accept(snapshot(trash, "2", map[string]int{"a": 10}, format("a", "av1")))
	if e := effect(effects, EffectOverlap, `["dictionarry/radarr/d","trash/radarr/a"]`); !strings.Contains(e, `"scoring":["trash/radarr/a"]`) || len(effects) != 1 {
		f.Errorf("the update's preview must show the overlap and nothing else: %s", encode(effects))
	}
	d.ID, d.Revision = saved.ID, f.get(saved.ID).Revision
	return d
}

func stale(f *fixture, save func() error) {
	f.Helper()
	before := f.dump()
	if err := save(); !errors.Is(err, profile.ErrStale) {
		f.Errorf("saved with overlaps the user hasn't seen: %v", err)
	}
	if f.dump() != before {
		f.Error("a stale draft changed something")
	}
}

func TestDraftCreateRejectsChangedOverlapWithUnchangedScores(t *testing.T) {
	f := newFixture(t)
	d := staleOverlap(f)
	d.ID, d.Revision = uuid.Nil, 0
	stale(f, func() error { _, err := f.svc.Create(f.ctx, d); return err })
}

func TestDraftReplaceRejectsChangedOverlapWithUnchangedScores(t *testing.T) {
	f := newFixture(t)
	d := staleOverlap(f)
	stale(f, func() error { _, err := f.svc.Replace(f.ctx, d); return err })
}

func TestRefreshedDraftRequiresNewConfirmation(t *testing.T) {
	f := newFixture(t)
	old := staleOverlap(f)
	fresh, err := f.svc.Refresh(f.ctx, old)
	f.must(err)
	if len(fresh.Overlaps) != 1 || fresh.Overlaps[0].Reason == "" {
		t.Fatalf("Refresh must show what changed: %+v", fresh.Overlaps)
	}
	// Refreshing confirms nothing: only the version that shows it can be saved.
	stale(f, func() error { _, err := f.svc.Replace(f.ctx, old); return err })
	got, err := f.svc.Replace(f.ctx, fresh)
	f.must(err)
	if string(encode(got.Overlaps)) != string(encode(fresh.Overlaps)) {
		t.Errorf("saved %+v, shown %+v", got.Overlaps, fresh.Overlaps)
	}
	// Another change after that needs another look.
	fresh.Revision = got.Revision
	f.accept(snapshot(trash, "3", map[string]int{"a": 10}, format("a", "hevc")))
	fresh.Revision = f.get(got.ID).Revision
	stale(f, func() error { _, err := f.svc.Replace(f.ctx, fresh); return err })
}
