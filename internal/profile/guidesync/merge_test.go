package guidesync

import (
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// Every combination of target, survivor, template and user score, from the
// review of PR #21: a and b become one format, called c or b.
func TestMergeMatrix(t *testing.T) {
	for _, occupied := range []bool{false, true} {
		for _, keep := range []string{"a", "b"} {
			for _, tpl := range []string{"unchanged", "both"} {
				for _, user := range []string{"none", "survivor", "loser"} {
					if !occupied && tpl == "unchanged" {
						continue // the ID the template scores is the one that goes
					}
					t.Run(fmt.Sprintf("occupied=%v/keep=%s/%s/user=%s", occupied, keep, tpl, user), func(t *testing.T) {
						f := newFixture(t)
						target := format("c", "a", "a", "b")
						if occupied {
							target = format("b", "a", "a")
						}
						was, now := map[string]int{"b": 20}, map[string]int{"b": 20}
						if tpl == "both" {
							was, now = map[string]int{"a": 10, "b": 20}, map[string]int{target.GuideID: 30}
						}
						f.accept(snapshot(dict, "1", was, format("a", "a"), format("b", "b")))
						plain, own := f.linked(dict), f.linked(dict)
						lose := map[string]string{"a": "b", "b": "a"}[keep]
						keepID, loseID := f.format(dict, keep).ID, f.format(dict, lose).ID
						if user != "none" {
							id := keepID
							if user == "loser" {
								id = loseID
							}
							own = f.update(own.ID, func(p *profile.Profile) { p.SetScore(id, ptr(77)) })
						}
						before := f.dump()

						f.refresh(snapshot(dict, "2", now, target))
						var blocked uuid.UUID
						for _, c := range f.pending(dict) {
							if c.Blocked != "" {
								blocked = c.ID
							}
						}
						_, err := f.sync.ResolveFormatRename(f.ctx, dict, blocked, keepID, "keep "+keep)
						f.must(err)
						all := ids(f.pending(dict))
						effects, err := f.decide(dict, all, guide.ChangeApplied)
						if user == "loser" {
							f.refused(err, `you gave it 77 points`)
							if f.dump() != before || f.format(dict, keep).ID != keepID || f.format(dict, lose).ID != loseID {
								t.Fatal("not rolled back")
							}
							return
						}
						f.must(err)
						if f.format(dict, target.GuideID).ID != keepID {
							t.Fatal("the wrong format went on")
						}
						if got := f.scores(plain.ID); !maps.Equal(got, now) {
							t.Errorf("linked profile %v, template %v", got, now)
						}
						want := maps.Clone(now)
						if user == "survivor" {
							want[target.GuideID] = 77
						}
						if got := f.scores(own.ID); !maps.Equal(got, want) {
							t.Errorf("profile with a user score %v, want %v", got, want)
						}
						checkEffects(t, effects, plain.ID, was, now, keep, target.GuideID)

						effects, err = f.decide(dict, all, guide.ChangeUndone)
						f.must(err)
						if got := f.scores(plain.ID); !maps.Equal(got, was) {
							t.Errorf("after undo %v, template %v", got, was)
						}
						checkEffects(t, effects, plain.ID, now, was, target.GuideID, keep)
						want = maps.Clone(was)
						if user == "survivor" {
							want[keep] = 77
						}
						if got := f.scores(own.ID); !maps.Equal(got, want) {
							t.Errorf("user score after undo %v, want %v", got, want)
						}
						if f.format(dict, keep).ID != keepID {
							t.Error("undo changed the survivor's ID")
						}
					})
				}
			}
		}
	}
}

// checkEffects compares a preview with what the names say. If the survivor
// only takes a new name, from goes on as to.
func checkEffects(t *testing.T, effects []guide.ProfileEffect, id uuid.UUID, was, now map[string]int, from, to string) {
	t.Helper()
	_, taken := was[to]
	_, stays := now[from]
	if v, ok := was[from]; ok && !taken && !stays {
		was = maps.Clone(was)
		delete(was, from)
		was[to] = v
	}
	want, got := map[string]string{}, map[string]string{}
	for name := range maps.Keys(maps.Collect(func(yield func(string, bool) bool) {
		for _, m := range []map[string]int{was, now} {
			for k := range m {
				if !yield(k, true) {
					return
				}
			}
		}
	})) {
		a, b := "null", "null"
		if v, ok := was[name]; ok {
			a = fmt.Sprint(v)
		}
		if v, ok := now[name]; ok {
			b = fmt.Sprint(v)
		}
		if a != b {
			want["dictionarry/radarr/"+name] = a + " -> " + b
		}
	}
	for _, e := range effects {
		if e.ProfileID == id && e.Kind == EffectScore {
			got[e.Item] = string(e.Before) + " -> " + string(e.After)
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("the preview shows %v, want %v", got, want)
	}
}

func TestPlainRename(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(dict, "1", map[string]int{"a": 10, "b": 20}, format("a", "a"), format("b", "b")))
	plain, own := f.linked(dict), f.linked(dict)
	a := f.format(dict, "a").ID
	f.update(own.ID, func(p *profile.Profile) { p.SetScore(a, ptr(77)) })
	next := snapshot(dict, "2", map[string]int{"z": 10, "b": 20}, format("z", "a", "a"), format("b", "b"))
	next.Profiles[0].GuideID, next.Profiles[0].RenamedFrom = "q", []string{"p"}
	if effects := f.accept(next); len(effects) != 0 {
		t.Errorf("a rename is no change to a profile: %s", encode(effects))
	}
	if f.format(dict, "z").ID != a || f.get(plain.ID).GuideID != "q" {
		t.Error("the format or template lost its identity")
	}
	if got := f.scores(plain.ID); !maps.Equal(got, map[string]int{"z": 10, "b": 20}) {
		t.Error(got)
	}
	if got := f.scores(own.ID); !maps.Equal(got, map[string]int{"z": 77, "b": 20}) {
		t.Error(got)
	}
}

func TestThreeWayMergeAppliedOnce(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(dict, "1", map[string]int{"a": 1, "b": 2, "d": 3}, format("a", "a"), format("b", "b"), format("d", "d")))
	p := f.linked(dict)
	keep := f.format(dict, "b").ID
	f.refresh(snapshot(dict, "2", map[string]int{"c": 9}, format("c", "c", "a", "b", "d")))
	for _, c := range f.pending(dict) {
		if c.Blocked != "" {
			_, err := f.sync.ResolveFormatRename(f.ctx, dict, c.ID, keep, "b")
			f.must(err)
		}
	}
	all := ids(f.pending(dict))
	pv, err := f.sync.PreviewReview(f.ctx, dict, all, guide.ChangeApplied)
	f.must(err)
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Go(func() { errs[i] = f.sync.ReviewWithPreview(f.ctx, dict, all, guide.ChangeApplied, "go", pv.Token) })
	}
	wg.Wait()
	ok := 0
	for _, e := range errs {
		if e == nil {
			ok++
		}
	}
	if ok != 1 || f.format(dict, "c").ID != keep || !maps.Equal(f.scores(p.ID), map[string]int{"c": 9}) {
		t.Fatalf("applied %d times: %v, %v", ok, errs, f.scores(p.ID))
	}
	_, err = f.decide(dict, all, guide.ChangeUndone)
	f.must(err)
	if got := f.scores(p.ID); f.format(dict, "b").ID != keep || !maps.Equal(got, map[string]int{"a": 1, "b": 2, "d": 3}) {
		t.Errorf("after undo: %v", got)
	}
}

// A choice about an overlap or a group protects a format as a score does.
func TestGuardCoversEveryReference(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", nil, format("t", "x")))
	first := snapshot(dict, "1", map[string]int{"k": 1}, format("a", "x"), format("k", "k"), format("g", "g"))
	first.Groups = []guide.Group{{App: customformat.Radarr, GuideID: "grp", Name: "G", Profiles: []string{"p"}, Formats: []guide.GroupFormat{{GuideID: "g"}}},
		{App: customformat.Radarr, GuideID: "stays", Name: "S", Formats: []guide.GroupFormat{{GuideID: "k"}}}}
	f.accept(first)
	tr, a, g := f.format(trash, "t").ID, f.format(dict, "a").ID, f.format(dict, "g").ID
	mixed := f.mixed(map[uuid.UUID]int{tr: 5, a: 6})
	f.update(mixed.ID, func(p *profile.Profile) { p.Choose([]uuid.UUID{tr, a}, []uuid.UUID{a}) })
	p := f.linked(dict)
	_, err := f.svc.SetGroups(f.ctx, p.ID, []profile.GroupUse{{Guide: dict, GroupID: "grp", On: []uuid.UUID{g}}})
	f.must(err)

	remove := func(id, want string) {
		t.Helper()
		next := snapshot(dict, "2"+id+want, map[string]int{"k": 1})
		for _, x := range first.Formats {
			if x.GuideID != id && x.App == customformat.Radarr {
				next.Formats = append(next.Formats, x)
			}
		}
		next.Problems = []guide.Problem{{App: customformat.Radarr, Kind: guide.ItemFormat, ItemID: id, Item: id, Reason: "none", NotApplicable: true}}
		next.Groups = first.Groups
		if id == "g" {
			next.Groups = first.Groups[1:]
		}
		f.refresh(next)
		_, err := f.decide(dict, ids(f.pending(dict)), guide.ChangeApplied)
		if want == "" {
			f.must(err)
			return
		}
		f.refused(err, want)
	}
	remove("a", "you gave it 6 points")
	f.update(mixed.ID, func(p *profile.Profile) { p.SetScore(a, nil) })
	remove("a", "whether it scores in an overlap") // dormant, but still the user's
	f.update(mixed.ID, func(p *profile.Profile) { p.Choose([]uuid.UUID{a}, nil) })
	remove("a", "")
	remove("g", "on or off in a format group")
	if strings.Contains(f.dump(), retiring) {
		t.Error("a temporary ID was stored")
	}
}
