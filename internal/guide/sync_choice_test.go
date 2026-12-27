package guide

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

func choiceSnapshots(occupied bool) (Snapshot, Snapshot) {
	base := formatOnlySnapshot()
	base.ScoreSets = nil
	next := formatOnlySnapshot()
	next.ScoreSets = nil
	next.Revision = "merge"
	next.Formats = slices.Delete(next.Formats, 1, 2)
	if occupied {
		next.Formats[0].GuideID = "b"
		next.Formats[0].RenamedFrom = []string{"a"}
	} else {
		next.Formats[0].GuideID = "c"
		next.Formats[0].RenamedFrom = []string{"a", "b"}
	}
	return base, next
}

func TestChoicePlanAndRefresh(t *testing.T) {
	for _, occupied := range []bool{false, true} {
		base, next := choiceSnapshots(occupied)
		catalog := itemsMap(t, base)
		planned, e := plan(next, catalog, nil)
		if e != nil || len(planned) != 1 || planned[0].Blocked == "" {
			t.Fatalf("plan: %+v %v", planned, e)
		}
		candidates, e := choiceCandidates(planned[0], catalog)
		if e != nil {
			t.Fatal(e)
		}
		for _, survivor := range []string{"a", "b"} {
			group, e := makeChoice(planned[0], candidates, survivor, "test")
			if e != nil || len(group) != 2 {
				t.Fatalf("group: %+v %v", group, e)
			}
			if choiceID(group[0]) != group[0].ID || choiceID(group[1]) != group[0].ID || changeKey(group[0]) == changeKey(group[1]) {
				t.Fatal("invalid group keys")
			}
			keep, e := keepChoices(slices.Clone(planned), group, catalog, next.Revision)
			if e != nil || len(keep) != 2 || keep[0].ID != group[0].ID {
				t.Fatalf("same revision lost choice: %+v %v", keep, e)
			}
			nextRevision := next
			nextRevision.Revision = "later"
			replan, e := plan(nextRevision, catalog, nil)
			if e != nil {
				t.Fatal(e)
			}
			keep, e = keepChoices(replan, group, catalog, nextRevision.Revision)
			if e != nil || len(keep) != 1 || keep[0].Blocked == "" {
				t.Fatalf("stale choice retained: %+v %v", keep, e)
			}
			items := maps.Clone(catalog)
			orderChoices(group, false)
			for _, c := range group {
				if e = changeContent(items, c, false); e != nil {
					t.Fatal(e)
				}
			}
			if _, e = snapshotFromItems(next.Guide, next.Revision, items); e != nil {
				t.Fatal(e)
			}
			orderChoices(group, true)
			for _, c := range group {
				if e = changeContent(items, c, true); e != nil {
					t.Fatal(e)
				}
			}
			if len(items) != len(catalog) {
				t.Fatal("undo count differs")
			}
			for k, i := range catalog {
				if !equalContent(i.Content, items[k].Content) {
					t.Fatal("undo differs", k)
				}
			}
		}
	}
}

func TestResolveFormatRenamePostgres(t *testing.T) {
	for _, tc := range []struct {
		name     string
		occupied bool
		survivor string
	}{{"new target", false, "a"}, {"occupied target keep current", true, "b"}, {"occupied target choose former", true, "a"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReviewFixture(t, testProfiles{})
			base, next := choiceSnapshots(tc.occupied)
			f.must(f.sync.Refresh(f.ctx, base))
			f.all(ChangeApplied)
			original := f.format(tc.survivor).ID
			f.must(f.sync.Refresh(f.ctx, next))
			blocked := f.pending()
			if len(blocked) != 1 || blocked[0].Blocked == "" {
				t.Fatalf("not blocked: %+v", blocked)
			}
			group, e := f.sync.ResolveFormatRename(f.ctx, f.origin, blocked[0].ID, original, "explicit choice")
			f.must(e)
			ids := changeIDs(group)
			if len(ids) != 2 {
				t.Fatal("expected two decisions")
			}
			f.must(f.sync.Refresh(f.ctx, next))
			got := changeIDs(f.pending())
			for _, id := range ids {
				if !slices.Contains(got, id) {
					t.Fatal("lost group on refresh")
				}
			}
			for _, c := range group {
				for _, d := range []ChangeState{ChangeApplied, ChangeSkipped} {
					if e = f.sync.Review(f.ctx, f.origin, []uuid.UUID{c.ID}, d, "partial"); e == nil || !strings.Contains(e.Error(), "same review") {
						t.Fatalf("partial %s: %v", d, e)
					}
				}
			}
			// Skip keeps the group out of the queue; offer it again via
			// its parent and make a fresh explicit survivor selection.
			f.must(f.sync.Review(f.ctx, f.origin, ids, ChangeSkipped, "skip"))
			f.must(f.sync.Refresh(f.ctx, next))
			if len(f.pending()) != 0 {
				t.Fatal("skipped choice returned")
			}
			f.must(f.sync.OfferAgain(f.ctx, f.origin, []uuid.UUID{group[0].ID}, "try again"))
			group, e = f.sync.ResolveFormatRename(f.ctx, f.origin, f.pending()[0].ID, original, "choose again")
			f.must(e)
			ids = changeIDs(group)
			slices.Reverse(ids) // physical and ledger order must be independent of caller.
			preview, e := f.sync.PreviewReview(f.ctx, f.origin, ids, ChangeApplied)
			f.must(e)
			if f.format(tc.survivor).ID != original {
				t.Fatal("preview persisted")
			}
			f.must(f.sync.ReviewWithPreview(f.ctx, f.origin, ids, ChangeApplied, "apply", preview.Token))
			target := next.Formats[0].GuideID
			if f.format(target).ID != original {
				t.Fatal("continuing UUID lost")
			}
			accepted, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
			f.must(e)
			if len(accepted.Formats) != 2 {
				t.Fatal("accepted merged catalog incorrect")
			}
			if e = f.sync.Review(f.ctx, f.origin, ids[:1], ChangeUndone, "partial undo"); e == nil {
				t.Fatal("partial undo allowed")
			}
			f.must(f.sync.Review(f.ctx, f.origin, ids, ChangeUndone, "undo"))
			if f.format(tc.survivor).ID != original {
				t.Fatal("undo lost continuing UUID")
			}
			accepted, e = f.sync.AcceptedSnapshot(f.ctx, f.origin)
			f.must(e)
			if len(accepted.Formats) != 3 {
				t.Fatal("undo failed to restore catalog")
			}
		})
	}
}

type guardedChoiceProfiles struct {
	testProfiles
	refuse uuid.UUID
}

func (p guardedChoiceProfiles) GuardFormatRemoval(_ context.Context, _ bun.IDB, id uuid.UUID) error {
	if id == p.refuse {
		return &missingFormat{id.String()}
	}
	return nil
}
func TestChoiceGuardRollsBackOccupiedTarget(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	base, next := choiceSnapshots(true)
	f.must(f.sync.Refresh(f.ctx, base))
	f.all(ChangeApplied)
	a, b := f.format("a").ID, f.format("b").ID
	f.sync = NewSync(f.store, guardedChoiceProfiles{refuse: b})
	f.must(f.sync.Refresh(f.ctx, next))
	group, e := f.sync.ResolveFormatRename(f.ctx, f.origin, f.pending()[0].ID, a, "keep a")
	f.must(e)
	if e = f.sync.Review(f.ctx, f.origin, changeIDs(group), ChangeApplied, "apply"); e == nil {
		t.Fatal("deleted referenced format")
	}
	if f.format("a").ID != a || f.format("b").ID != b {
		t.Fatal("failed review mutated rows")
	}
	// Refresh to another revision: the old choice and preview must not
	// allow a partial deletion or an acceptance of new content.
	next.Revision = "later"
	f.must(f.sync.Refresh(f.ctx, next))
	p := f.pending()
	if len(p) != 1 || p[0].Blocked == "" {
		t.Fatalf("stale choice not reblocked: %+v", p)
	}
	if e = f.sync.Review(f.ctx, f.origin, changeIDs(group), ChangeApplied, "stale"); e == nil {
		t.Fatal("stale choice applied")
	}
}

// A group retirement is contingent on the merge—not a separate opinion
// about deleting the losing format after the upstream target disappears.
func TestDeclinedMergeDoesNotHideLaterRemoval(t *testing.T) {
	for _, decision := range []ChangeState{ChangeSkipped, ChangeUndone} {
		t.Run(string(decision), func(t *testing.T) {
			f := newReviewFixture(t, testProfiles{})
			base, merge := choiceSnapshots(false)
			// Keep another Radarr format so the disappearance of the target
			// does not trigger the unrelated whole-app shrink safeguard.
			extra := base.Formats[0]
			extra.GuideID, extra.Definition.Name = "d", "D"
			base.Formats = append(base.Formats, extra)
			merge.Formats = append(merge.Formats, extra)
			f.must(f.sync.Refresh(f.ctx, base))
			f.all(ChangeApplied)
			f.must(f.sync.Refresh(f.ctx, merge))
			choice, e := f.sync.ResolveFormatRename(f.ctx, f.origin, f.pending()[0].ID, f.format("a").ID, "keep a")
			f.must(e)
			ids := changeIDs(choice)
			if decision == ChangeUndone {
				f.must(f.sync.Review(f.ctx, f.origin, ids, ChangeApplied, "apply"))
			}
			f.must(f.sync.Review(f.ctx, f.origin, ids, decision, "decline merge"))
			f.must(f.sync.Refresh(f.ctx, merge))
			if len(f.pending()) != 0 {
				t.Fatal("declined merge was offered again at the same revision")
			}

			deleted := merge
			deleted.Revision = "target disappeared"
			deleted.Formats = slices.Delete(slices.Clone(merge.Formats), 0, 1)
			f.must(f.sync.Refresh(f.ctx, deleted))
			removals := f.pending()
			var names []string
			for _, c := range removals {
				if c.Kind != ItemFormat || len(c.Before) == 0 || len(c.After) != 0 || choiceID(c) != uuid.Nil {
					t.Fatalf("not an independent removal: %+v", c)
				}
				names = append(names, c.ItemID)
			}
			slices.Sort(names)
			if !slices.Equal(names, []string{"a", "b"}) {
				t.Fatalf("later deletions hidden after %s: %v", decision, names)
			}
			f.all(ChangeApplied)
			got, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
			f.must(e)
			if got.Revision != deleted.Revision {
				t.Fatalf("not fully accepted: %s", got.Revision)
			}
		})
	}
}
