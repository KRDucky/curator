package guide

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

func formatOnlySnapshot() Snapshot {
	s := snapshot()
	s.Guide = customformat.Dictionarry
	s.Profiles = nil
	s.Groups = nil
	s.Conflicts = nil
	s.QualitySizes = nil
	s.Problems = nil
	s.ScoreSets[0].Scores["b"] = 42
	return s
}

func TestAcceptedScoresProjectionAndUnreadablePlan(t *testing.T) {
	s := formatOnlySnapshot()
	catalog := itemsMap(t, s)
	delete(catalog, itemKey{customformat.Radarr, ItemFormat, "b"})
	projected, e := snapshotFromItems(s.Guide, s.Revision, catalog)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := projected.ScoreSets[0].Scores["b"]; ok {
		t.Fatal("unaccepted format scored")
	}
	// Filtering never destroys the accepted raw score-set data.
	restored := itemsMap(t, s)
	catalog[itemKey{customformat.Radarr, ItemFormat, "b"}] = restored[itemKey{customformat.Radarr, ItemFormat, "b"}]
	projected, e = snapshotFromItems(s.Guide, s.Revision, catalog)
	if e != nil || projected.ScoreSets[0].Scores["b"] != 42 {
		t.Fatalf("score not restored: %v %v", projected, e)
	}
	// Unreadable known item is not converted into a removal.
	s.Formats = slices.Delete(s.Formats, 1, 2)
	s.Problems = []Problem{{App: customformat.Radarr, Kind: ItemFormat, ItemID: "b", Item: "b.json", Reason: "bad pattern"}}
	if e = s.Validate(); e != nil {
		t.Fatal(e)
	}
	changes, e := plan(s, catalog, nil)
	if e != nil || len(changes) != 0 {
		t.Fatalf("unreadable item offered as removal: %v %v", changes, e)
	}
}

func TestBlockedSkipSuppression(t *testing.T) {
	s := formatOnlySnapshot()
	s.ScoreSets = nil
	catalog := itemsMap(t, s)
	s.Formats = slices.Delete(s.Formats, 1, 2)
	s.Formats[0].GuideID = "c"
	s.Formats[0].RenamedFrom = []string{"a", "b"}
	cs, e := plan(s, catalog, nil)
	if e != nil || len(cs) != 1 || cs[0].Blocked == "" {
		t.Fatalf("expected blocked rename: %v %v", cs, e)
	}
	c := cs[0]
	c.State = ChangeSkipped
	cs, e = plan(s, catalog, map[itemKey]Change{changeKey(c): c})
	if e != nil || len(cs) != 0 {
		t.Fatalf("blocked skip resurfaced: %v %v", cs, e)
	}
}

func TestPreviewTokenCanonical(t *testing.T) {
	id, other := uuid.New(), uuid.New()
	e1 := ProfileEffect{ProfileID: id, Kind: "overlap", Item: "trash/radarr/a", Before: json.RawMessage(`{"a":1,"b":2}`), After: json.RawMessage(`true`), Reason: "test"}
	e2 := e1
	e2.Item = "trash/radarr/b"
	token := func(ids []uuid.UUID, effects []ProfileEffect) string {
		t.Helper()
		x, e := previewToken(customformat.TRaSH, "r", ids, ChangeApplied, effects)
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	a := token([]uuid.UUID{id, other}, []ProfileEffect{e1, e2})
	e1.Before = json.RawMessage(`{ "b":2, "a":1 }`)
	if a != token([]uuid.UUID{other, id}, []ProfileEffect{e2, e1}) {
		t.Fatal("order changed token")
	}
	e2.After = json.RawMessage(`false`)
	if a == token([]uuid.UUID{id, other}, []ProfileEffect{e1, e2}) {
		t.Fatal("changed effect retained token")
	}
}

type reviewFixture struct {
	t      *testing.T
	ctx    context.Context
	d      *db.DB
	store  *Store
	sync   *Sync
	origin customformat.Origin
}

func newReviewFixture(t *testing.T, p ProfileSync) *reviewFixture {
	d := dbtest.Migrated(t)
	s := NewStore(d)
	return &reviewFixture{t: t, ctx: context.Background(), d: d, store: s, sync: NewSync(s, p), origin: customformat.Dictionarry}
}
func (f *reviewFixture) must(e error) {
	f.t.Helper()
	if e != nil {
		f.t.Fatal(e)
	}
}
func (f *reviewFixture) pending() []Change {
	f.t.Helper()
	cs, e := f.store.Pending(f.ctx, f.origin)
	f.must(e)
	return cs
}
func changeIDs(cs []Change) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	return ids
}
func (f *reviewFixture) all(decision ChangeState) {
	f.t.Helper()
	f.must(f.sync.Review(f.ctx, f.origin, changeIDs(f.pending()), decision, "test"))
}
func (f *reviewFixture) format(id string) customformat.Format {
	f.t.Helper()
	var r customformat.Format
	f.must(f.d.Bun.NewSelect().Model(&r).Where("origin = ? AND app = 'radarr' AND guide_id = ?", f.origin, id).Scan(f.ctx))
	return r
}

func TestOfferAgainAndDenseScoreSets(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	s := formatOnlySnapshot()
	f.must(f.sync.Refresh(f.ctx, s))
	var skip Change
	for _, c := range f.pending() {
		if c.Kind == ItemFormat && c.App == customformat.Radarr && c.ItemID == "b" {
			skip = c
		}
	}
	f.must(f.sync.Review(f.ctx, f.origin, []uuid.UUID{skip.ID}, ChangeSkipped, "not needed"))
	first := changeIDs(f.pending())
	f.all(ChangeApplied)
	accepted, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if _, ok := accepted.ScoreSets[0].Scores["b"]; ok {
		t.Fatal("unaccepted format scored")
	}
	f.must(f.sync.OfferAgain(f.ctx, f.origin, []uuid.UUID{skip.ID}, "changed mind"))
	offered := f.pending()
	if len(offered) != 1 || offered[0].ID == skip.ID {
		t.Fatalf("bad offer: %v", offered)
	}
	f.must(f.sync.Refresh(f.ctx, s))
	if cs := f.pending(); len(cs) != 1 || cs[0].ID != offered[0].ID {
		t.Fatalf("offer lost after refresh: %v", cs)
	}
	f.all(ChangeApplied)
	accepted, e = f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if accepted.ScoreSets[0].Scores["b"] != 42 {
		t.Fatal("original accepted score lost")
	}
	first = append(first, offered[0].ID)
	f.must(f.sync.Review(f.ctx, f.origin, first, ChangeUndone, "undo entire import"))
	f.must(f.sync.Refresh(f.ctx, s))
	if len(f.pending()) != 0 {
		t.Fatal("undone changes resurfaced")
	}
	f.must(f.sync.OfferAgain(f.ctx, f.origin, first, "reimport"))
	f.must(f.sync.Refresh(f.ctx, s))
	if len(f.pending()) != len(first) {
		t.Fatal("reimport not offered")
	}
	f.all(ChangeApplied)
	var old Change
	f.must(f.d.Bun.NewSelect().Model(&old).Where("id = ?", skip.ID).Scan(f.ctx))
	if old.State != ChangeSkipped || old.Reason != "not needed" {
		t.Fatalf("original skip history lost: %+v", old)
	}
	if e = f.sync.Review(f.ctx, f.origin, []uuid.UUID{uuid.New()}, ChangeApplied, "unknown"); e == nil || !strings.Contains(e.Error(), "not found") {
		t.Fatalf("unknown change: %v", e)
	}
}

func TestRenamedFormatRemovalAndReusedName(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	s := formatOnlySnapshot()
	s.ScoreSets = nil
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	a := f.format("a")
	s.Revision = "renamed"
	s.Formats[0].GuideID = "c"
	s.Formats[0].RenamedFrom = []string{"a"}
	f.must(f.sync.Refresh(f.ctx, s))
	rename := changeIDs(f.pending())
	f.all(ChangeApplied)
	if f.format("c").ID != a.ID {
		t.Fatal("rename changed identity")
	}
	f.must(f.sync.Review(f.ctx, f.origin, rename, ChangeUndone, "undo rename"))
	if f.format("a").ID != a.ID {
		t.Fatal("undo rename changed identity")
	}
	f.must(f.sync.OfferAgain(f.ctx, f.origin, rename, "redo rename"))
	f.all(ChangeApplied)
	// Remove an unreferenced renamed format with an empty edits object.
	_, e := f.d.Bun.NewUpdate().Model((*customformat.Format)(nil)).Set("edits = '{}'::jsonb").Where("id = ?", a.ID).Exec(f.ctx)
	f.must(e)
	old := s.Formats[0]
	s.Revision = "removed"
	s.Formats = slices.Delete(s.Formats, 0, 1)
	f.must(f.sync.Refresh(f.ctx, s))
	removal := changeIDs(f.pending())
	f.all(ChangeApplied)
	f.must(f.sync.Review(f.ctx, f.origin, removal, ChangeUndone, "restore removed format"))
	restored := f.format("c")
	if restored.Definition.FormerIDs[0] != "a" {
		t.Fatal("restored lineage lost")
	}
	s.Revision = "reused"
	old.RenamedFrom = nil
	newA := old
	newA.GuideID = "a"
	newA.Definition.Name = "a new format"
	s.Formats = append(s.Formats, old, newA)
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	if f.format("c").ID != restored.ID || f.format("a").ID == restored.ID || f.format("a").ID == a.ID {
		t.Fatal("reused name conflated with old identity")
	}
}

func TestFailureRecordingAndShrinkConfirmation(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	s := formatOnlySnapshot()
	for i := range 12 {
		x := s.Formats[0]
		x.GuideID += strings.Repeat("x", i+1)
		s.Formats = append(s.Formats, x)
	}
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	smaller := formatOnlySnapshot()
	smaller.Revision = "smaller"
	e := f.sync.Refresh(f.ctx, smaller)
	var shrink *ShrinkError
	if !errors.As(e, &shrink) {
		t.Fatalf("expected shrink: %v", e)
	}
	src, e := f.store.Source(f.ctx, f.origin)
	f.must(e)
	if src.Revision != s.Revision || src.CheckError == "" {
		t.Fatal("shrink replaced good source")
	}
	if e = f.sync.ConfirmShrink(f.ctx, smaller, "wrong", "confirm"); e == nil {
		t.Fatal("stale confirmation accepted")
	}
	broken := smaller
	broken.Formats = nil
	if e = f.sync.ConfirmShrink(f.ctx, broken, s.Revision, "confirm"); e == nil {
		t.Fatal("structural error bypassed")
	}
	f.must(f.sync.ConfirmShrink(f.ctx, smaller, s.Revision, "upstream cleanup"))
	src, e = f.store.Source(f.ctx, f.origin)
	f.must(e)
	if src.Revision != smaller.Revision || src.CheckError != "" || len(f.pending()) != 12 {
		t.Fatalf("bad confirmation %v", src)
	}
	var audit string
	f.must(f.d.Bun.NewRaw("SELECT value::text FROM settings WHERE key = ?", "guide.sync.confirmed.dictionarry.smaller").Scan(f.ctx, &audit))
	if !strings.Contains(audit, "upstream cleanup") {
		t.Fatal("missing shrink audit")
	}
	_, e = f.d.Bun.NewDelete().Model((*customformat.Format)(nil)).Where("id = ?", f.format("a").ID).Exec(f.ctx)
	f.must(e)
	if e = f.sync.Refresh(f.ctx, smaller); e == nil {
		t.Fatal("missing accepted row ignored")
	}
	src, e = f.store.Source(f.ctx, f.origin)
	f.must(e)
	if !strings.Contains(src.CheckError, "no stored row") {
		t.Fatalf("failure not recorded: %q", src.CheckError)
	}
}

type effectProfiles struct {
	testProfiles
	id    uuid.UUID
	value string
}

func (p *effectProfiles) ReconcileGuide(_ context.Context, _ bun.IDB, _, _ Snapshot) ([]ProfileEffect, error) {
	return []ProfileEffect{{ProfileID: p.id, Kind: "overlap", Item: "trash/radarr/a", Before: json.RawMessage(`false`), After: json.RawMessage(p.value), Reason: "new overlap"}}, nil
}
func TestProfilePreviewRollbackAndStaleness(t *testing.T) {
	p := &effectProfiles{id: uuid.New(), value: "true"}
	f := newReviewFixture(t, p)
	s := formatOnlySnapshot()
	f.must(f.sync.Refresh(f.ctx, s))
	ids := changeIDs(f.pending())
	preview, e := f.sync.PreviewReview(f.ctx, f.origin, ids, ChangeApplied)
	f.must(e)
	if preview.Token == "" || len(preview.Effects) != 1 {
		t.Fatalf("preview: %+v", preview)
	}
	n, e := f.d.Bun.NewSelect().Table("custom_formats").Count(f.ctx)
	f.must(e)
	if n != 0 || len(f.pending()) != len(ids) {
		t.Fatal("preview committed writes")
	}
	if e = f.sync.Review(f.ctx, f.origin, ids, ChangeApplied, "no preview"); e == nil {
		t.Fatal("unconfirmed effects applied")
	}
	p.value = "false"
	if e = f.sync.ReviewWithPreview(f.ctx, f.origin, ids, ChangeApplied, "stale", preview.Token); e == nil {
		t.Fatal("stale preview accepted")
	}
	preview, e = f.sync.PreviewReview(f.ctx, f.origin, ids, ChangeApplied)
	f.must(e)
	f.must(f.sync.ReviewWithPreview(f.ctx, f.origin, ids, ChangeApplied, "confirmed", preview.Token))
	if len(f.pending()) != 0 {
		t.Fatal("review did not apply")
	}
}

// A new format which the user skips must not hold up updates to already
// accepted scores. Accepting it later makes the saved score visible.
func TestScoreUpdateAfterNewFormatSkipped(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	s := formatOnlySnapshot()
	s.Formats = slices.Delete(s.Formats, 1, 2)
	delete(s.ScoreSets[0].Scores, "b")
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	next := formatOnlySnapshot()
	next.Revision = "new-format"
	next.ScoreSets[0].Scores["a"] = 100
	f.must(f.sync.Refresh(f.ctx, next))
	var skip Change
	for _, c := range f.pending() {
		if c.Kind == ItemFormat {
			skip = c
		}
	}
	f.must(f.sync.Review(f.ctx, f.origin, []uuid.UUID{skip.ID}, ChangeSkipped, "do not use"))
	f.all(ChangeApplied)
	got, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if got.ScoreSets[0].Scores["a"] != 100 {
		t.Fatal("existing score update failed")
	}
	if _, ok := got.ScoreSets[0].Scores["b"]; ok {
		t.Fatal("skipped format appears in score set")
	}
}

func TestRenameThenOldNameReusedWithoutDeletion(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	s := formatOnlySnapshot()
	s.ScoreSets = nil
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	id := f.format("a").ID
	s.Formats[0].GuideID = "c"
	s.Formats[0].RenamedFrom = []string{"a"}
	s.Revision = "rename"
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	s.Formats[0].RenamedFrom = nil
	newA := s.Formats[0]
	newA.GuideID = "a"
	newA.Definition.Name = "A new format"
	s.Formats = append(s.Formats, newA)
	s.Revision = "reused"
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	if f.format("c").ID != id || f.format("a").ID == id {
		t.Fatal("old name collided with existing renamed row")
	}
}

type guardProfiles struct {
	testProfiles
	blocked uuid.UUID
}

func (p *guardProfiles) GuardFormatRemoval(_ context.Context, _ bun.IDB, id uuid.UUID) error {
	if p.blocked == id {
		return errors.New("profile still uses format")
	}
	return nil
}
func TestRenamedFormatRemovalStillProtectsEditsAndReferences(t *testing.T) {
	p := &guardProfiles{}
	f := newReviewFixture(t, p)
	s := formatOnlySnapshot()
	s.ScoreSets = nil
	s.Formats[0].RenamedFrom = []string{"old"}
	f.must(f.sync.Refresh(f.ctx, s))
	f.all(ChangeApplied)
	id := f.format("a").ID
	s.Formats = slices.Delete(s.Formats, 0, 1)
	s.Revision = "remove"
	f.must(f.sync.Refresh(f.ctx, s))
	ids := changeIDs(f.pending())
	name := "My edited name"
	row := f.format("a")
	row.Edits = &customformat.Edits{Name: &name}
	_, e := f.d.Bun.NewUpdate().Model(&row).Column("edits").WherePK().Exec(f.ctx)
	f.must(e)
	if e = f.sync.Review(f.ctx, f.origin, ids, ChangeApplied, "remove"); e == nil || !strings.Contains(e.Error(), "local edits") {
		t.Fatalf("edited removal: %v", e)
	}
	row.Edits = nil
	_, e = f.d.Bun.NewUpdate().Model(&row).Column("edits").WherePK().Exec(f.ctx)
	f.must(e)
	p.blocked = id
	if e = f.sync.Review(f.ctx, f.origin, ids, ChangeApplied, "remove"); e == nil || !strings.Contains(e.Error(), "profile still uses") {
		t.Fatalf("referenced removal: %v", e)
	}
	if f.format("a").ID != id || len(f.pending()) != 1 {
		t.Fatal("failed deletion changed accepted state")
	}
	p.blocked = uuid.Nil
	f.all(ChangeApplied)
}

func TestNotApplicableIsReviewableRemoval(t *testing.T) {
	base := formatOnlySnapshot()
	base.ScoreSets = nil
	next := formatOnlySnapshot()
	next.ScoreSets = nil
	next.Revision = "app applicability changed"
	// b is no longer applicable in Radarr; Sonarr's independent items remain.
	next.Formats = slices.Delete(next.Formats, 1, 2)
	next.Problems = []Problem{{App: customformat.Radarr, Kind: ItemFormat, ItemID: "b", Item: "b", Reason: "no applicable conditions", NotApplicable: true}}
	if e := next.Validate(); e != nil {
		t.Fatal(e)
	}
	changes, e := plan(next, itemsMap(t, base), nil)
	if e != nil || len(changes) != 1 || changes[0].ItemID != "b" || len(changes[0].After) != 0 {
		t.Fatalf("expected reviewable b retirement: %+v %v", changes, e)
	}
	// An unsupported or malformed condition, however, must preserve b.
	next.Problems[0].NotApplicable = false
	changes, e = plan(next, itemsMap(t, base), nil)
	if e != nil || len(changes) != 0 {
		t.Fatalf("unreadable format became a removal: %+v %v", changes, e)
	}
}

func TestNotApplicableAcceptedRevisionPostgres(t *testing.T) {
	f := newReviewFixture(t, testProfiles{})
	base := formatOnlySnapshot()
	base.ScoreSets = nil
	f.must(f.sync.Refresh(f.ctx, base))
	f.all(ChangeApplied)
	next := base
	next.Revision = "not applicable"
	next.Formats = slices.Delete(slices.Clone(base.Formats), 1, 2)
	next.Problems = []Problem{{App: customformat.Radarr, Kind: ItemFormat, ItemID: "b", Item: "b", Reason: "no applicable conditions", NotApplicable: true}}
	f.must(f.sync.Refresh(f.ctx, next))
	mixed, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if mixed.Revision != "accepted-mixed" {
		t.Fatal("unreviewed retirement was fully accepted")
	}
	if cs := f.pending(); len(cs) != 1 || cs[0].ItemID != "b" || len(cs[0].After) > 0 {
		t.Fatalf("missing explicit removal: %+v", cs)
	}
	f.all(ChangeApplied)
	accepted, e := f.sync.AcceptedSnapshot(f.ctx, f.origin)
	f.must(e)
	if accepted.Revision != next.Revision || len(accepted.Formats) != len(next.Formats) {
		t.Fatalf("fully accepted snapshot has wrong revision: %+v", accepted)
	}
}
