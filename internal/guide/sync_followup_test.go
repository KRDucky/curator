package guide

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
)

func renamedScoredSnapshot() Snapshot {
	s := formatOnlySnapshot()
	s.Revision = "renamed"
	s.Formats[0].GuideID = "c"
	s.Formats[0].RenamedFrom = []string{"a"}
	s.ScoreSets[0].Scores["c"] = s.ScoreSets[0].Scores["a"]
	delete(s.ScoreSets[0].Scores, "a")
	return s
}

func TestUnreadableRenameProtectsEarlierAcceptedNames(t *testing.T) {
	base := formatOnlySnapshot()
	catalog := itemsMap(t, base)
	s := renamedScoredSnapshot()
	s.Formats = slices.Delete(s.Formats, 0, 1)
	s.Problems = []Problem{{App: customformat.Radarr, Kind: ItemFormat, ItemID: "c", RenamedFrom: []string{"a"}, Item: "c", Reason: "bad pattern"}}
	if e := s.Validate(); e != nil {
		t.Fatal(e)
	}
	cs, e := plan(s, catalog, nil)
	if e != nil || len(cs) != 1 || cs[0].Kind != ItemScoreSet {
		t.Fatalf("unreadable rename turned into removal: %+v %v", cs, e)
	}
	next := maps.Clone(catalog)
	if e = changeContent(next, cs[0], false); e != nil {
		t.Fatal(e)
	}
	if e = validateRenameScoreTransitions(catalog, next, cs, false, &s); e == nil || !strings.Contains(e.Error(), "unreadable") || !strings.Contains(e.Error(), "bad pattern") {
		t.Fatalf("unreadable rename lost score: %v", e)
	}
	// Recovery at the same SHA offers a rename, not an add/remove pair.
	recovered := renamedScoredSnapshot()
	cs, e = plan(recovered, catalog, nil)
	if e != nil || len(cs) != 2 {
		t.Fatalf("recovered rename: %v %v", cs, e)
	}
	for _, c := range cs {
		if c.Kind == ItemFormat {
			old, e := itemFrom(c.Kind, c.Before)
			if e != nil || old.ID != "a" || c.ItemID != "c" {
				t.Fatalf("not a rename: %+v %v", c, e)
			}
		}
	}
	// Scoped problem aliases obey the same exclusivity as usable items.
	bad := s
	bad.Problems = slices.Clone(s.Problems)
	bad.Problems[0].RenamedFrom = []string{"b"}
	if e = bad.Validate(); e == nil {
		t.Fatal("problem claimed current name")
	}
	bad.Problems[0].RenamedFrom = []string{"a", "a"}
	if e = bad.Validate(); e == nil {
		t.Fatal("duplicate problem alias")
	}
	bad.Problems[0].RenamedFrom = []string{"c"}
	if e = bad.Validate(); e == nil {
		t.Fatal("problem claims itself")
	}
	bad.Problems[0].RenamedFrom = []string{"a"}
	bad.Formats = slices.Clone(s.Formats)
	other := bad.Formats[0]
	other.RenamedFrom = []string{"a"}
	bad.Formats[0] = other
	if e = bad.Validate(); e == nil {
		t.Fatal("valid format and problem both claim same alias")
	}
}

func TestRenameAndScoreSetMustBeReviewedTogether(t *testing.T) {
	base := formatOnlySnapshot()
	// Explicit zero remains an accepted score, not an absent score.
	base.ScoreSets[0].Scores["a"] = 0
	next := renamedScoredSnapshot()
	next.ScoreSets[0].Scores["c"] = 0
	before := itemsMap(t, base)
	cs, e := plan(next, before, nil)
	if e != nil || len(cs) != 2 {
		t.Fatalf("rename plan: %+v %v", cs, e)
	}
	for _, c := range cs {
		prospective := maps.Clone(before)
		if e = changeContent(prospective, c, false); e != nil {
			t.Fatal(e)
		}
		if e = validateRenameScoreTransitions(before, prospective, []Change{c}, false, &next); e == nil || !strings.Contains(e.Error(), "same review") {
			t.Fatalf("isolated %s accepted: %v", c.Kind, e)
		}
	}
	after := maps.Clone(before)
	for _, c := range cs {
		if e = changeContent(after, c, false); e != nil {
			t.Fatal(e)
		}
	}
	if e = validateRenameScoreTransitions(before, after, cs, false, &next); e != nil {
		t.Fatal(e)
	}
	for _, c := range cs {
		prospective := maps.Clone(after)
		if e = changeContent(prospective, c, true); e != nil {
			t.Fatal(e)
		}
		if e = validateRenameScoreTransitions(after, prospective, []Change{c}, true, &next); e == nil {
			t.Fatalf("isolated %s undo accepted", c.Kind)
		}
	}
	if e = validateRenameScoreTransitions(after, before, cs, true, &next); e != nil {
		t.Fatal(e)
	}
}

func TestReviewScoredRenameAndUndoInPostgres(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	base := formatOnlySnapshot()
	f.must(f.sync.Refresh(f.ctx, base))
	f.all(ChangeApplied)
	original := f.format("a").ID
	next := renamedScoredSnapshot()
	f.must(f.sync.Refresh(f.ctx, next))
	cs := f.pending()
	if len(cs) != 2 {
		t.Fatalf("pending %+v", cs)
	}
	for _, c := range cs {
		if e := f.sync.Review(f.ctx, f.origin, []uuid.UUID{c.ID}, ChangeApplied, "isolated"); e == nil {
			t.Fatalf("isolated %s accepted", c.Kind)
		}
	}
	got, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if got.ScoreSets[0].Scores["a"] != base.ScoreSets[0].Scores["a"] || f.format("a").ID != original {
		t.Fatal("failed review changed accepted state")
	}
	f.all(ChangeApplied)
	got, e = f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if got.ScoreSets[0].Scores["c"] != base.ScoreSets[0].Scores["a"] || f.format("c").ID != original {
		t.Fatal("rename lost score or ID")
	}
	for _, c := range cs {
		if e = f.sync.Review(f.ctx, f.origin, []uuid.UUID{c.ID}, ChangeUndone, "isolated undo"); e == nil {
			t.Fatalf("isolated %s undo accepted", c.Kind)
		}
	}
	f.must(f.sync.Review(f.ctx, f.origin, changeIDs(cs), ChangeUndone, "undo together"))
	got, e = f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if got.ScoreSets[0].Scores["a"] != base.ScoreSets[0].Scores["a"] || f.format("a").ID != original {
		t.Fatal("undo lost score or ID")
	}
}

func TestAcceptedSnapshotTxLocksSourceAndUsesCallerTransaction(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	base := formatOnlySnapshot()
	f.must(f.sync.Refresh(f.ctx, base))
	f.all(ChangeApplied)
	f.must(f.d.Bun.RunInTx(f.ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		// Change an accepted score in the caller's transaction. A helper
		// opening its own transaction could not observe this write.
		changed := base.ScoreSets[0]
		changed.Scores = map[string]int{"a": 123, "b": 42}
		raw, e := json.Marshal(changed)
		if e != nil {
			return e
		}
		_, e = tx.NewUpdate().Model((*Accepted)(nil)).Set("content = ?::jsonb", string(raw)).Where("guide = ? AND app = ? AND item = ? AND item_id = ?", f.origin, changed.App, ItemScoreSet, changed.Name).Exec(ctx)
		if e != nil {
			return e
		}
		got, e := f.sync.AcceptedSnapshotTx(ctx, tx, f.origin)
		if e != nil {
			return e
		}
		if got.ScoreSets[0].Scores["a"] != 123 {
			return errors.New("snapshot ignored caller transaction")
		}
		// Independent connection cannot take the exact lock Review uses.
		e = f.d.Bun.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, other bun.Tx) error {
			var source Source
			return other.NewSelect().Model(&source).Where("guide = ?", f.origin).For("UPDATE NOWAIT").Scan(ctx)
		})
		var pg *pgconn.PgError
		if !errors.As(e, &pg) || pg.Code != "55P03" {
			return errors.New("source lock was not held in caller transaction")
		}
		return nil
	}))
	next := renamedScoredSnapshot()
	f.must(f.sync.Refresh(f.ctx, next))
	f.all(ChangeApplied)
}

func TestShrinkReportsEveryAffectedAppAndItemKind(t *testing.T) {
	old := snapshot()
	for _, app := range customformat.Apps {
		for i := range 12 {
			f := old.Formats[0]
			f.App = app
			f.GuideID = string(app) + strings.Repeat("x", i+1)
			old.Formats = append(old.Formats, f)
		}
	}
	next := snapshot()
	next.Revision = "smaller"
	next.Profiles = nil
	next.Groups = nil
	next.Conflicts = nil
	next.QualitySizes = nil
	e := validateDownload(next, &old)
	var shrink *ShrinkError
	if !errors.As(e, &shrink) {
		t.Fatalf("not shrink: %v", e)
	}
	if len(shrink.Counts) != 6 {
		t.Fatalf("not all shrink counts: %+v", shrink.Counts)
	}
	for _, want := range []string{"radarr format", "sonarr format", "radarr profile", "radarr group", "radarr conflict", "radarr quality_sizes"} {
		if !strings.Contains(shrink.Error(), want) {
			t.Errorf("%q absent in %s", want, shrink.Error())
		}
	}
}

func TestDeclinedShrinkIsPermanentJobFailure(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	old := formatOnlySnapshot()
	for i := range 12 {
		x := old.Formats[0]
		x.GuideID += strings.Repeat("x", i+1)
		old.Formats = append(old.Formats, x)
	}
	f.must(f.sync.Refresh(f.ctx, old))
	f.all(ChangeApplied)
	next := formatOnlySnapshot()
	next.Revision = "smaller"
	downloads, e := NewDownloads(f.sync, map[customformat.Origin]FetchFunc{f.origin: func(context.Context, Source) (Snapshot, error) { return next, nil }})
	f.must(e)
	e = downloads.Check(f.ctx, f.origin)
	var shrink *ShrinkError
	if !jobs.IsPermanent(e) || !errors.As(e, &shrink) {
		t.Fatalf("shrink is retryable: %v", e)
	}
	src, e := f.store.Source(f.ctx, f.origin)
	f.must(e)
	if src.Revision != old.Revision || !strings.Contains(src.CheckError, "suspicious") {
		t.Fatalf("failure not persisted: %+v", src)
	}
	f.must(downloads.ConfirmShrink(f.ctx, f.origin, old.Revision, next.Revision, "confirmed cleanup"))
	// Normal network errors remain retryable, not classified as shrink.
	downloads.fetchers[f.origin] = func(context.Context, Source) (Snapshot, error) { return Snapshot{}, errors.New("network failure") }
	if e = downloads.Check(f.ctx, f.origin); e == nil || jobs.IsPermanent(e) {
		t.Fatalf("network error classification: %v", e)
	}
}

// Compile-time check that the public transaction helper uses the concrete
// transaction type required to retain source locks through profile writes.
var _ func(*Sync, context.Context, bun.Tx, customformat.Origin) (Snapshot, error) = (*Sync).AcceptedSnapshotTx

func TestUnreadableRenamedProfileProtectsAcceptedTemplate(t *testing.T) {
	base := snapshot()
	catalog := itemsMap(t, base)
	next := snapshot()
	next.Revision = "profile-rename"
	next.Profiles = nil
	next.Groups = nil
	next.Problems = []Problem{
		{App: customformat.Radarr, Kind: ItemProfile, ItemID: "new-profile", RenamedFrom: []string{"p"}, Item: "profile", Reason: "unsupported setting"},
		{App: customformat.Radarr, Kind: ItemGroup, ItemID: "g", Item: "group", Reason: "unreadable profile"},
	}
	if e := next.Validate(); e != nil {
		t.Fatal(e)
	}
	changes, e := plan(next, catalog, nil)
	if e != nil || len(changes) != 0 {
		t.Fatalf("unreadable renamed profile or group offered as deletion: %v %v", changes, e)
	}
}
