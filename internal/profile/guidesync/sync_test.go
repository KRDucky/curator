package guidesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

func TestAcceptingATemplateMakesNoProfile(t *testing.T) {
	f := newFixture(t)
	if e := f.accept(snapshot(trash, "1", map[string]int{"a": 1}, format("a", "a"))); len(e) != 0 || f.dump() != "null" {
		t.Errorf("effects %v, profiles %s", e, f.dump())
	}
	// Nor does one come back after the user deleted it.
	p := f.linked(trash)
	f.must(f.store.Delete(f.ctx, p.ID))
	f.accept(snapshot(trash, "2", map[string]int{"a": 2}, format("a", "a")))
	if f.dump() != "null" {
		t.Errorf("a deleted profile is back: %s", f.dump())
	}
}

func TestUpdateKeepsWhatIsYours(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10, "b": 20, "z": 5}, format("a", "a"), format("b", "b"), format("z", "z")))
	f.accept(snapshot(dict, "1", nil, format("d", "d")))
	a, z, d := f.format(trash, "a").ID, f.format(trash, "z").ID, f.format(dict, "d").ID
	p := f.linked(trash)
	mine := f.manual(map[uuid.UUID]int{a: 3})
	p = f.update(p.ID, func(p *profile.Profile) {
		p.Edits = &profile.Edits{Name: ptr("Mine"), MinScore: ptr(5)}
		p.Delay = profile.Delay{Prefer: profile.Torrent, UsenetMinutes: 30}
		p.SetScore(a, ptr(11))
		p.SetScore(z, ptr(0))
		p.SetScore(d, ptr(9))
		p.MixGuides = true
	})
	next := snapshot(trash, "2", map[string]int{"a": 11, "b": 21, "z": 6}, format("a", "a"), format("b", "b"), format("z", "z"))
	next.Profiles[0].Name, next.Profiles[0].Settings.MinScore, next.Profiles[0].Settings.MinUpgradeScore = "HD 2", 5, 10
	effects := f.accept(next)
	got := f.get(p.ID)
	if got.EffectiveName() != "Mine" || got.Name != "HD 2" || got.Delay != p.Delay || *got.Edits.MinScore != 5 {
		t.Errorf("%+v", got)
	}
	if !maps.Equal(f.scores(p.ID), map[string]int{"a": 11, "b": 21, "z": 0, "d": 9}) {
		t.Errorf("scores %v", f.scores(p.ID))
	}
	if s := got.ScoreOf(a); s.User == nil || *s.Guide != 11 {
		t.Errorf("a score of yours equal to the guide's is still yours: %+v", s)
	}
	if e := effect(effects, EffectSetting, "min_upgrade_score"); e != "1 -> 10" {
		t.Errorf("min_upgrade_score: %s", e)
	}
	if e := effect(effects, EffectScore, "trash/radarr/b"); e != "20 -> 21" {
		t.Errorf("b: %s", e)
	}
	if len(effects) != 2 {
		t.Errorf("what you replaced isn't an effect: %s", encode(effects))
	}
	if !maps.Equal(f.scores(mine.ID), map[string]int{"a": 3}) {
		t.Error("a profile of your own changed")
	}
	// Later the guide moves on; the score stays.
	next = snapshot(trash, "3", map[string]int{"a": 50, "b": 21, "z": 6}, format("a", "a"), format("b", "b"), format("z", "z"))
	next.Profiles[0].Settings = got.Settings
	f.accept(next)
	if f.scores(p.ID)["a"] != 11 {
		t.Error("your score was lost once the guide had the same")
	}
}

// Two profiles from one template go their own ways.
func TestTwoProfilesFromOneTemplate(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a")))
	x, y := f.linked(trash), f.linked(trash)
	f.update(x.ID, func(p *profile.Profile) { p.SetScore(f.format(trash, "a").ID, ptr(1)) })
	if x.ID == y.ID || f.scores(x.ID)["a"] != 1 || f.scores(y.ID)["a"] != 10 {
		t.Error("they share edits")
	}
	f.must(f.guides.SetDefault(f.ctx, dict))
	if got := f.get(y.ID); got.Prefer != trash || got.Revision != y.Revision {
		t.Error("changing the default guide changed a profile")
	}
	if _, err := f.store.Update(f.ctx, y.ID, func(p *profile.Profile) error { *p.Scores[0].Guide = 4; return nil }); err == nil {
		t.Error("the guide's score was edited")
	}
	own, err := f.store.Detach(f.ctx, y.ID)
	f.must(err)
	f.accept(snapshot(trash, "2", map[string]int{"a": 99}, format("a", "a")))
	if own.Origin != customformat.User || f.scores(y.ID)["a"] != 10 || f.scores(x.ID)["a"] != 1 {
		t.Errorf("detached: %+v", f.get(y.ID))
	}
}

func TestInvalidUpdateIsRefusedWhole(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a")))
	p := f.linked(trash)
	f.update(p.ID, func(p *profile.Profile) { p.Edits = &profile.Edits{MinScore: ptr(900)} })
	next := snapshot(trash, "2", map[string]int{"a": 11}, format("a", "aa"))
	next.Profiles[0].Settings.UpgradeUntilScore = 500
	f.refresh(next)
	before := f.dump()
	all := ids(f.pending(trash))
	_, err := f.decide(trash, all, guide.ChangeApplied)
	f.refused(err, "with your changes: the minimum format score (900) is above the upgrade-until score (500)")
	if f.dump() != before || f.format(trash, "a").Definition.Conditions[0].Pattern != "a" || len(f.pending(trash)) != len(all) {
		t.Error("part of it was applied")
	}
	// Removing the cutoff quality breaks an edit in the same way.
	f.update(p.ID, func(p *profile.Profile) { p.Edits = &profile.Edits{UpgradeUntil: ptr("webdl-1080p")} })
	next.Revision = "3"
	next.Profiles[0].Settings = template(nil).Settings
	next.Profiles[0].Settings.Qualities = next.Profiles[0].Settings.Qualities[:1]
	f.refresh(next)
	_, err = f.decide(trash, ids(f.pending(trash)), guide.ChangeApplied)
	f.refused(err, "with your changes")
}

func TestRemovingAFollowedTemplate(t *testing.T) {
	f := newFixture(t)
	first := snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a"))
	stays := template(nil)
	stays.GuideID = "stays"
	first.Profiles = append(first.Profiles, stays)
	f.accept(first)
	p := f.linked(trash)
	next := first
	next.Revision, next.Profiles = "2", first.Profiles[1:]
	f.refresh(next)
	all := ids(f.pending(trash))
	_, err := f.decide(trash, all, guide.ChangeApplied)
	f.refused(err, `follow it: "HD"`)
	_, err = f.store.Detach(f.ctx, p.ID)
	f.must(err)
	_, err = f.decide(trash, all, guide.ChangeApplied)
	f.must(err)
	if f.scores(p.ID)["a"] != 10 {
		t.Error("the detached profile lost its scores")
	}
}

func pick(cs []guide.Change, kind guide.ItemKind) (yes, rest []uuid.UUID) {
	for _, c := range cs {
		if c.Kind == kind {
			yes = append(yes, c.ID)
		} else {
			rest = append(rest, c.ID)
		}
	}
	return yes, rest
}

func TestDeclinedChangesStayOut(t *testing.T) {
	f := newFixture(t)
	first := snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a"), format("b", "b"))
	first.ScoreSets = []guide.ScoreSet{{App: customformat.Radarr, Name: "default", Scores: map[string]int{"a": 10, "b": 1}}}
	first.Profiles[0].ScoreSet = "default"
	first.Groups = []guide.Group{{App: customformat.Radarr, GuideID: "g", Name: "G", Default: true, Profiles: []string{"p"},
		Formats: []guide.GroupFormat{{GuideID: "a", Default: true}, {GuideID: "b", Default: true}}}}
	f.accept(first)
	p := f.linked(trash)
	if !maps.Equal(f.scores(p.ID), map[string]int{"a": 10, "b": 1}) || len(p.Groups) != 1 {
		t.Fatalf("the default group is missing: %+v", p)
	}
	next := snapshot(trash, "2", map[string]int{"a": 99}, format("a", "a"), format("b", "bb"))
	next.ScoreSets = []guide.ScoreSet{{App: customformat.Radarr, Name: "default", Scores: map[string]int{"a": 99, "b": 2}}}
	next.Groups, next.Profiles[0].ScoreSet = first.Groups, "default"
	f.refresh(next)
	templates, rest := pick(f.pending(trash), guide.ItemProfile)
	_, err := f.decide(trash, templates, guide.ChangeSkipped)
	f.must(err)
	_, err = f.decide(trash, rest, guide.ChangeApplied)
	f.must(err)
	if got := f.scores(p.ID); !maps.Equal(got, map[string]int{"a": 10, "b": 2}) {
		t.Errorf("%v: the score set is for group formats, the skipped template must not get in through it", got)
	}
	// Still out after another update; in once offered again.
	third := next
	third.Revision, third.Formats = "3", slices.Clone(next.Formats)
	third.Formats[1] = format("b", "bbb")
	f.accept(third)
	if f.scores(p.ID)["a"] != 10 {
		t.Error("a later update brought a skipped score in")
	}
	f.must(f.sync.OfferAgain(f.ctx, trash, templates, "after all"))
	again := ids(f.pending(trash))
	effects, err := f.decide(trash, again, guide.ChangeApplied)
	f.must(err)
	if f.scores(p.ID)["a"] != 99 || effect(effects, EffectScore, "trash/radarr/a") != "10 -> 99" {
		t.Errorf("offered again: %v %s", f.scores(p.ID), encode(effects))
	}
	_, err = f.decide(trash, again, guide.ChangeUndone)
	f.must(err)
	if f.scores(p.ID)["a"] != 10 {
		t.Error("undo didn't bring the old score back")
	}
}

func TestGroups(t *testing.T) {
	f := newFixture(t)
	s := snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a"), format("b", "b"), format("c", "c"), format("d", "d"))
	s.ScoreSets = []guide.ScoreSet{
		{App: customformat.Radarr, Name: "default", Scores: map[string]int{"a": 1, "b": 2, "c": 3}},
		{App: customformat.Radarr, Name: "german", Scores: map[string]int{"b": 200}},
	}
	s.Groups = []guide.Group{
		{App: customformat.Radarr, GuideID: "g", Name: "G", Profiles: []string{"p"}, Formats: []guide.GroupFormat{{GuideID: "a", Required: true}, {GuideID: "b", Required: true}, {GuideID: "c"}, {GuideID: "d", Default: true}}},
		{App: customformat.Radarr, GuideID: "h", Name: "H", Formats: []guide.GroupFormat{{GuideID: "c", Default: true}}},
	}
	f.accept(s)
	p := f.linked(trash)
	b, c, d := f.format(trash, "b").ID, f.format(trash, "c").ID, f.format(trash, "d").ID
	set := func(g ...profile.GroupUse) error {
		_, err := f.svc.SetGroups(f.ctx, p.ID, g)
		return err
	}
	f.must(set(profile.GroupUse{Guide: trash, GroupID: "g"}))
	if got := f.scores(p.ID); !maps.Equal(got, map[string]int{"a": 10, "b": 2, "d": 0}) {
		t.Errorf("%v: a keeps the template's score, d has none so 0", got)
	}
	f.must(set(profile.GroupUse{Guide: trash, GroupID: "g", ScoreSet: "german", On: []uuid.UUID{c}, Off: []uuid.UUID{d}}))
	if got := f.scores(p.ID); !maps.Equal(got, map[string]int{"a": 10, "b": 200, "c": 3}) {
		t.Errorf("%v", got)
	}
	f.refused(set(profile.GroupUse{Guide: trash, GroupID: "g", Off: []uuid.UUID{b}}), "required")
	f.refused(set(profile.GroupUse{Guide: trash, GroupID: "h"}), "doesn't offer")
	f.refused(set(profile.GroupUse{Guide: trash, GroupID: "x"}), "no accepted")
	f.refused(set(profile.GroupUse{Guide: trash, GroupID: "g", ScoreSet: "x"}), "no score set")
	f.refused(set(profile.GroupUse{Guide: trash, GroupID: "h", On: []uuid.UUID{b}}), "")
	// The guide drops the group: its scores go, your choice waits.
	next := s
	next.Revision, next.Groups = "2", s.Groups[1:]
	f.accept(next)
	if got := f.get(p.ID); len(got.Groups) != 1 || !maps.Equal(f.scores(p.ID), map[string]int{"a": 10}) {
		t.Errorf("%+v", got)
	}
	f.update(p.ID, func(p *profile.Profile) { p.Delay.UsenetMinutes = 1 }) // still editable
	back := s
	back.Revision = "3"
	f.accept(back)
	if f.scores(p.ID)["b"] != 200 {
		t.Error("the group is back, your choice isn't")
	}
	f.must(set())
	if len(f.scores(p.ID)) != 1 {
		t.Error("turning a group off left its scores")
	}
}

func TestCreateRefusesAStaleDraft(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a")))
	d, err := f.svc.Draft(f.ctx, trash, customformat.Radarr, "p")
	f.must(err)
	d.SetScore(f.format(trash, "a").ID, ptr(3))
	f.accept(snapshot(trash, "2", map[string]int{"a": 20}, format("a", "a")))
	if _, err := f.svc.Create(f.ctx, d); !errors.Is(err, profile.ErrStale) {
		t.Fatalf("an old draft was saved: %v", err)
	}
	d, err = f.svc.Refresh(f.ctx, d)
	f.must(err)
	p, err := f.svc.Create(f.ctx, d)
	f.must(err)
	if s := p.Scores[0]; *s.Guide != 20 || *s.User != 3 {
		t.Errorf("%+v", s)
	}
	d.Scores[0].Guide = ptr(1)
	if _, err := f.svc.Create(f.ctx, d); !errors.Is(err, profile.ErrStale) {
		t.Errorf("an invented guide score was saved: %v", err)
	}
	if _, err := f.svc.Draft(f.ctx, trash, customformat.Radarr, "x"); !errors.Is(err, profile.ErrNotFound) {
		t.Error(err)
	}

	// Replacing keeps the ID, and so the assignments.
	n := f.manual(nil)
	n.SetScore(f.format(trash, "a").ID, ptr(8))
	n.ID, n.Revision = p.ID, p.Revision
	got, err := f.svc.Replace(f.ctx, n)
	f.must(err)
	if got.Origin != customformat.User || f.scores(p.ID)["a"] != 8 {
		t.Errorf("%+v", got)
	}
	if _, err := f.svc.Replace(f.ctx, n); !errors.Is(err, profile.ErrStale) {
		t.Errorf("replaced an older revision: %v", err)
	}
}

func TestMixedGuides(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"av1": 100}, format("av1", "av1")))
	f.accept(snapshot(dict, "1", map[string]int{"AV1": 9}, format("AV1", "av1"), format("x", "x")))
	tr, di := f.format(trash, "av1").ID, f.format(dict, "AV1").ID
	total := func(p profile.Profile) int {
		var rs []customformat.MatchResult
		for _, s := range p.Scores {
			rs = append(rs, customformat.MatchResult{FormatID: s.FormatID, Name: s.FormatID.String(), Outcome: customformat.Met, Reason: "test"})
		}
		r, err := p.Score(rs)
		f.must(err)
		return r.Total
	}
	p := f.update(f.linked(trash).ID, func(p *profile.Profile) { p.MixGuides = true; p.SetScore(di, ptr(9)) })
	if total(p) != 100 {
		t.Errorf("counted twice: %d", total(p))
	}
	if q := f.update(f.linked(dict).ID, func(p *profile.Profile) { p.MixGuides = true; p.SetScore(tr, ptr(100)) }); total(q) != 9 {
		t.Errorf("a Dictionarry profile should use its own: %d", total(q))
	}
	// The user may use the other origin's formats, and an update keeps that.
	other := f.update(p.ID, func(p *profile.Profile) { p.Prefer = dict })
	if total(other) != 9 {
		t.Errorf("you chose Dictionarry's: %d", total(other))
	}
	f.accept(snapshot(trash, "1b", map[string]int{"av1": 101}, format("av1", "av1")))
	if got := f.get(p.ID); got.Prefer != dict || total(got) != 9 || got.Origin != trash {
		t.Errorf("an update changed your choice of origin: %+v", got)
	}
	if one := f.update(p.ID, func(p *profile.Profile) { p.Choose([]uuid.UUID{tr, di}, []uuid.UUID{tr}) }); total(one) != 101 {
		t.Errorf("a choice about one overlap comes first: %d", total(one))
	}
	f.update(p.ID, func(p *profile.Profile) { p.Choose([]uuid.UUID{tr, di}, nil); p.Prefer = trash })
	f.accept(snapshot(trash, "1c", map[string]int{"av1": 100}, format("av1", "av1")))
	both := f.update(p.ID, func(p *profile.Profile) { p.Choose([]uuid.UUID{tr, di}, []uuid.UUID{tr, di}) })
	if total(both) != 109 {
		t.Errorf("count both: %d", total(both))
	}
	// An update makes two formats overlap that didn't.
	late := f.mixed(map[uuid.UUID]int{tr: 1, f.format(dict, "x").ID: 2})
	if total(late) != 3 {
		t.Fatal(total(late))
	}
	effects := f.accept(snapshot(dict, "2", map[string]int{"AV1": 9}, format("AV1", "av1"), format("x", "av1")))
	if got := f.get(late.ID); total(got) != 1 || len(got.Overlaps) != 1 {
		t.Errorf("the new overlap counts twice: %+v", got)
	}
	if e := effect(effects, EffectOverlap, `["dictionarry/radarr/x","trash/radarr/av1"]`); !strings.Contains(e, `"scoring":["trash/radarr/av1"]`) {
		t.Errorf("the preview doesn't show it: %s", encode(effects))
	}
	if got := f.get(p.ID); total(got) != 109 || len(got.Choices) != 1 {
		t.Error("your choice to count both was lost")
	}
}

func TestStalePreviewIsRejected(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a")))
	p := f.linked(trash)
	f.refresh(snapshot(trash, "2", map[string]int{"a": 20, "n": 5}, format("a", "a"), format("n", "n")))
	all := ids(f.pending(trash))
	first, err := f.sync.PreviewReview(f.ctx, trash, all, guide.ChangeApplied)
	f.must(err)
	second, err := f.sync.PreviewReview(f.ctx, trash, all, guide.ChangeApplied)
	if f.must(err); first.Token != second.Token {
		t.Errorf("previews differ:\n%s\n%s", encode(first), encode(second))
	}
	if err := f.sync.Review(f.ctx, trash, all, guide.ChangeApplied, "no preview"); err == nil {
		t.Error("profile effects were applied without a preview")
	}
	f.update(p.ID, func(p *profile.Profile) { p.SetScore(f.format(trash, "a").ID, ptr(1)) })
	before := f.dump()
	if err := f.sync.ReviewWithPreview(f.ctx, trash, all, guide.ChangeApplied, "old", first.Token); err == nil || f.dump() != before {
		t.Errorf("an outdated preview was accepted: %v", err)
	}
	// A change that doesn't show, like a delay, doesn't invalidate one.
	now, err := f.sync.PreviewReview(f.ctx, trash, all, guide.ChangeApplied)
	f.must(err)
	f.update(p.ID, func(p *profile.Profile) { p.Delay.UsenetMinutes = 3 })
	f.must(f.sync.ReviewWithPreview(f.ctx, trash, all, guide.ChangeApplied, "ok", now.Token))
	if got := f.scores(p.ID); !maps.Equal(got, map[string]int{"a": 1, "n": 5}) {
		t.Error(got)
	}
}

// Everything at once, many times: no deadlock, no lost update, and in the end
// each linked profile is what the accepted templates say.
func TestConcurrentEverything(t *testing.T) {
	f := newFixture(t)
	origins := []customformat.Origin{trash, dict}
	snap := func(g customformat.Origin, rev int) guide.Snapshot {
		s := snapshot(g, fmt.Sprint(rev), map[string]int{"a": rev, "b": -rev}, format("a", "same"), format("b", string(g)+fmt.Sprint(rev)))
		if rev%2 == 0 { // comes and goes
			s.Formats = append(s.Formats, format("n", "n"))
			s.Profiles[0].Scores["n"] = rev
		}
		return s
	}
	for _, g := range origins {
		f.accept(snap(g, 1))
	}
	mixed := f.linked(trash)
	f.update(mixed.ID, func(p *profile.Profile) { p.MixGuides = true; p.SetScore(f.format(dict, "a").ID, ptr(7)) })
	const rounds = 12
	var wg sync.WaitGroup
	fail := func(what string, err error) {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, g := range origins {
		wg.Go(func() {
			for rev := 2; rev <= rounds; rev++ {
				if err := f.sync.Refresh(f.ctx, snap(g, rev)); err != nil {
					fail("refresh", err)
					return
				}
				cs, err := f.guides.Pending(f.ctx, g)
				fail("pending", err)
				for try := 0; ; try++ { // the others change what the preview shows
					pv, err := f.sync.PreviewReview(f.ctx, g, ids(cs), guide.ChangeApplied)
					if err == nil {
						err = f.sync.ReviewWithPreview(f.ctx, g, ids(cs), guide.ChangeApplied, "ok", pv.Token)
					}
					if err == nil {
						break
					}
					if !strings.Contains(err.Error(), "current review preview") || try > 50 {
						fail("review", err)
						return
					}
				}
			}
		})
		wg.Go(func() {
			for range rounds {
				d, err := f.svc.Draft(f.ctx, g, customformat.Radarr, "p")
				if err == nil {
					d, err = f.svc.Create(f.ctx, d)
				}
				if errors.Is(err, profile.ErrStale) {
					continue
				}
				fail("create", err)
				if err == nil && d.ID[15]%2 == 0 {
					fail("delete", f.store.Delete(f.ctx, d.ID))
				}
			}
		})
	}
	for range 2 {
		wg.Go(func() {
			for i := range rounds {
				_, err := f.store.Update(f.ctx, mixed.ID, func(p *profile.Profile) error { p.Delay.UsenetMinutes++; return nil })
				fail("update", err)
				var id *uuid.UUID
				if i%2 == 0 {
					id = &mixed.ID
				}
				fail("assign", f.store.SetLibraryDefault(f.ctx, "movies", id))
			}
		})
	}
	wg.Wait()
	want := map[string]int{"a": rounds, "b": -rounds, "n": rounds}
	ps, err := f.store.List(f.ctx, customformat.Radarr)
	f.must(err)
	for _, p := range ps {
		if p.ID != mixed.ID && !maps.Equal(f.scores(p.ID), want) {
			t.Errorf("%s profile %v, want %v", p.Origin, f.scores(p.ID), want)
		}
	}
	got := f.get(mixed.ID)
	if got.Delay.UsenetMinutes != 2*rounds || len(got.Overlaps) != 1 || got.ScoreOf(f.format(dict, "a").ID).Value() != 7 {
		t.Errorf("%+v", got)
	}
}

func TestServiceWarnings(t *testing.T) {
	f := newFixture(t)
	s := snapshot(trash, "1", map[string]int{"a": 10, "b": 5}, format("a", "a"), format("b", "b"))
	s.Conflicts = []guide.Conflict{{App: customformat.Radarr, Formats: []string{"a", "b"}, Reason: "Pick one."}}
	f.accept(s)
	p := f.linked(trash)
	w, err := f.svc.Warnings(f.ctx, p, nil)
	f.must(err)
	if len(w) != 1 || w[0].Kind != profile.WarnConflict || !strings.Contains(w[0].Reason, "Pick one.") {
		t.Errorf("%+v", w)
	}
	p.SetScore(f.format(trash, "b").ID, ptr(0))
	if w, err = f.svc.Warnings(f.ctx, p, nil); err != nil || len(w) != 0 {
		t.Errorf("a format worth nothing can't conflict: %+v %v", w, err)
	}
}

// Every template of the real guides, if CURATOR_TRASH_SNAPSHOT and
// CURATOR_DICTIONARRY_SNAPSHOT name them, and optionally a later TRaSH one in
// CURATOR_TRASH_SNAPSHOT_NEXT. The files hold guide.Snapshot as JSON.
func TestRealGuides(t *testing.T) {
	read := func(env string) *guide.Snapshot {
		path := os.Getenv(env)
		if path == "" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var s guide.Snapshot
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return &s
	}
	tr, di, next := read("CURATOR_TRASH_SNAPSHOT"), read("CURATOR_DICTIONARRY_SNAPSHOT"), read("CURATOR_TRASH_SNAPSHOT_NEXT")
	if tr == nil || di == nil {
		t.Skip("set CURATOR_TRASH_SNAPSHOT and CURATOR_DICTIONARRY_SNAPSHOT to try the real guides")
	}
	f := newFixture(t)
	f.accept(*tr)
	f.accept(*di)
	made := map[uuid.UUID]guide.Profile{}
	for _, s := range []*guide.Snapshot{tr, di} {
		for _, x := range s.Profiles {
			d, err := f.svc.Draft(f.ctx, s.Guide, x.App, x.GuideID)
			f.must(err)
			p, err := f.svc.Create(f.ctx, d)
			if err != nil {
				t.Errorf("%s %s: %v", s.Guide, x.Name, err)
				continue
			}
			if len(p.Overlaps) != 0 {
				t.Errorf("%s %s: one guide overlaps itself", s.Guide, x.Name)
			}
			made[p.ID] = x
		}
	}
	check := func(s *guide.Snapshot) {
		t.Helper()
		for id, x := range made {
			p := f.get(id)
			if p.Origin != s.Guide {
				continue
			}
			i := slices.IndexFunc(s.Profiles, func(y guide.Profile) bool { return y.App == x.App && y.GuideID == p.GuideID })
			var fs []customformat.Format
			f.must(f.db.Bun.NewSelect().Model(&fs).Where("origin = ? AND app = ?", s.Guide, x.App).Scan(f.ctx))
			n := 0
			for _, y := range fs {
				if v, ok := s.Profiles[i].Scores[y.GuideID]; ok {
					if sc := p.ScoreOf(y.ID); sc == nil || sc.Value() != v {
						t.Errorf("%s: %s should score %d", x.Name, y.Definition.Name, v)
					}
					n++
				}
			}
			if n != len(s.Profiles[i].Scores) {
				t.Errorf("%s: %d of %d scores", x.Name, n, len(s.Profiles[i].Scores))
			}
		}
	}
	check(tr)
	check(di)
	t.Logf("%d profiles", len(made))
	for _, s := range []*guide.Snapshot{tr, di} {
		for _, x := range s.Profiles {
			ok := false
			for id, y := range made {
				ok = ok || (y.App == x.App && y.GuideID == x.GuideID && f.get(id).Origin == s.Guide)
			}
			t.Logf("template | %s | %s | %s | %d scores | saved: %t", s.Guide.Name(), x.App.Name(), x.Name, len(x.Scores), ok)
		}
	}
	if next != nil {
		f.refresh(*next)
		cs := ids(f.pending(trash))
		if len(cs) > 0 {
			_, err := f.decide(trash, cs, guide.ChangeApplied)
			f.must(err)
		}
		t.Logf("the later TRaSH has %d changes", len(cs))
		check(next)
		tr = next
	}
	// An update of everything: each score one higher.
	scores := 0
	up := *tr
	up.Revision, up.Profiles = "up", slices.Clone(tr.Profiles)
	for i := range up.Profiles {
		up.Profiles[i].Scores = maps.Clone(up.Profiles[i].Scores)
		for id := range up.Profiles[i].Scores {
			up.Profiles[i].Scores[id]++
			scores++
		}
	}
	start := time.Now()
	effects := f.accept(up)
	t.Logf("%d effects in %v", len(effects), time.Since(start).Round(time.Millisecond))
	if len(effects) != scores {
		t.Errorf("%d effects for %d changed scores", len(effects), scores)
	}
	check(&up)
	check(di)
}

func TestAdapterErrors(t *testing.T) {
	f := newFixture(t)
	tx, err := f.db.Bun.BeginTx(f.ctx, nil)
	f.must(err)
	defer func() { _ = tx.Rollback() }()
	after := template(map[string]int{retiring + "x": 1})
	if _, err := (Adapter{}).ApplyGuideProfile(context.Background(), tx, trash, nil, &after, map[string]uuid.UUID{retiring + "x": uuid.New()}); err == nil {
		t.Error("a temporary ID was taken for a format")
	}
	if _, err := (Adapter{}).ApplyGuideProfile(context.Background(), tx, trash, nil, nil, nil); err == nil {
		t.Error("no template at all")
	}
}

// The global guide is where new profiles start. It mixes nothing in and
// changes no profile, and a profile isn't moved to the other guide in passing.
func TestOneGuidePerProfile(t *testing.T) {
	f := newFixture(t)
	for _, g := range customformat.Guides {
		s := snapshot(g, "1", map[string]int{"a": 10}, format("a", "same"), format("b", "b"))
		s.Groups = []guide.Group{{App: customformat.Radarr, GuideID: "g", Name: "G", Default: true, Profiles: []string{"p"}, Formats: []guide.GroupFormat{{GuideID: "b", Default: true}}}}
		f.accept(s)
	}
	onlyFrom := func(p profile.Profile, g customformat.Origin) {
		t.Helper()
		if p.Origin != g || p.Prefer != g || p.MixGuides || len(p.Overlaps) != 0 || len(p.Scores) != 2 {
			t.Errorf("%+v", p)
		}
		for _, s := range p.Scores {
			if s.FormatID != f.format(g, "a").ID && s.FormatID != f.format(g, "b").ID {
				t.Errorf("a %s profile has another origin's format", g)
			}
		}
	}
	old := f.linked(trash)
	onlyFrom(old, trash)
	f.must(f.guides.SetDefault(f.ctx, dict))
	def, _, err := f.guides.Default(f.ctx)
	f.must(err)
	onlyFrom(f.linked(def), dict)
	if got := f.get(old.ID); string(encode(got)) != string(encode(old)) {
		t.Errorf("changing the global guide changed a profile: %+v", got)
	}
	f.linked(trash) // one profile may still use the other

	_, err = f.svc.SetGroups(f.ctx, old.ID, append(old.Groups, profile.GroupUse{Guide: dict, GroupID: "g"}))
	f.refused(err, "turn on mixing guides")

	// Neither another template nor loose formats switch the guide.
	next, err := f.svc.Draft(f.ctx, dict, customformat.Radarr, "p")
	f.must(err)
	next.ID, next.Revision = old.ID, old.Revision
	_, err = f.svc.Replace(f.ctx, next)
	f.refused(err, "can't be switched to Dictionarry")
	next.MixGuides = true
	_, err = f.svc.Replace(f.ctx, next)
	f.refused(err, "can't be switched to Dictionarry")
	loose := f.manual(map[uuid.UUID]int{f.format(dict, "a").ID: 1})
	before := f.dump()
	loose.ID, loose.Revision = old.ID, old.Revision
	_, err = f.svc.Replace(f.ctx, loose)
	f.refused(err, "can't be switched to Dictionarry")
	if f.dump() != before {
		t.Error("a refused switch changed something")
	}

	// Replacing within the guide works, and so does adding the other by choice.
	same, err := f.svc.Draft(f.ctx, trash, customformat.Radarr, "p")
	f.must(err)
	same.ID, same.Revision, same.MixGuides = old.ID, old.Revision, true
	same.SetScore(f.format(dict, "a").ID, ptr(5))
	same, err = f.svc.Refresh(f.ctx, same)
	f.must(err)
	got, err := f.svc.Replace(f.ctx, same)
	f.must(err)
	if len(got.Overlaps) != 1 || got.Overlaps[0].Scoring[0] != f.format(trash, "a").ID {
		t.Errorf("the overlap safeguard: %+v", got.Overlaps)
	}
}

// Every reason in one preview calls the profile by the same name.
func TestEffectsUseOneName(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "a")))
	f.linked(trash)
	next := snapshot(trash, "2", map[string]int{"a": 20}, format("a", "a"))
	next.Profiles[0].Name, next.Profiles[0].Settings.MinUpgradeScore = "Renamed", 7
	effects := f.accept(next)
	if len(effects) != 3 {
		t.Fatalf("%s", encode(effects))
	}
	for _, e := range effects {
		if !strings.HasPrefix(e.Reason, `"Renamed": `) {
			t.Errorf("%s %s: %s", e.Kind, e.Item, e.Reason)
		}
	}
}

// The user's choice may leave out a penalty, but the preview of the update
// that brings the penalty says so.
func TestPreviewShowsAPenaltyLeftOut(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 10}, format("a", "av1")))
	f.accept(snapshot(dict, "1", nil, format("d", "av1")))
	a, d := f.format(trash, "a").ID, f.format(dict, "d").ID
	p := f.update(f.linked(trash).ID, func(p *profile.Profile) {
		p.MixGuides = true
		p.SetScore(d, ptr(4))
		p.Choose([]uuid.UUID{a, d}, []uuid.UUID{d})
	})
	effects := f.accept(snapshot(trash, "2", map[string]int{"a": -10000}, format("a", "av1")))
	if e := effect(effects, EffectOverlap, `["dictionarry/radarr/d","trash/radarr/a"]`); !strings.Contains(e, `"leaves_out":-10000`) {
		t.Errorf("the preview hides it: %s", encode(effects))
	}
	got := f.get(p.ID)
	if o := got.Overlaps[0]; !o.ByUser || !slices.Equal(o.Scoring, []uuid.UUID{d}) || !strings.Contains(o.Reason, "leaves out a penalty of -10000") {
		t.Errorf("your choice must stay, and say what it does: %+v", o)
	}
}
