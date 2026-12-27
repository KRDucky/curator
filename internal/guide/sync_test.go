package guide

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

func itemsMap(t *testing.T, s Snapshot) map[itemKey]Item {
	t.Helper()
	items, err := s.Items()
	if err != nil {
		t.Fatal(err)
	}
	m := map[itemKey]Item{}
	for _, i := range items {
		m[keyOf(i)] = i
	}
	return m
}

func TestReviewPlanUsesAccepted(t *testing.T) {
	base := snapshot()
	m := itemsMap(t, base)
	next := snapshot()
	next.Revision = "r2"
	next.ScoreSets[0].Scores["a"] = 30
	changes, err := plan(next, m, nil)
	if err != nil || len(changes) != 1 || changes[0].Kind != ItemScoreSet {
		t.Fatalf("%+v %v", changes, err)
	}
	c := changes[0]
	c.State = ChangeSkipped
	changes, err = plan(next, m, map[itemKey]Change{changeKey(c): c})
	if err != nil || len(changes) != 0 {
		t.Fatalf("skip: %+v %v", changes, err)
	}
	next.ScoreSets[0].Scores["a"] = 40
	changes, err = plan(next, m, map[itemKey]Change{changeKey(c): c})
	if err != nil || len(changes) != 1 {
		t.Fatalf("changed: %+v %v", changes, err)
	}
	if err = changeContent(m, changes[0], false); err != nil {
		t.Fatal(err)
	}
	if err = changeContent(m, changes[0], false); err == nil {
		t.Fatal("stale apply accepted")
	}
	if err = changeContent(m, changes[0], true); err != nil {
		t.Fatal(err)
	}
	if !equalContent(m[changeKey(c)].Content, c.Before) {
		t.Fatal("undo did not restore accepted content")
	}
}

func TestReviewPlanRenames(t *testing.T) {
	old := Snapshot{Guide: customformat.Dictionarry, Revision: "old", Formats: snapshot().Formats[:2]}
	m := itemsMap(t, old)
	rename := old
	rename.Revision = "new"
	rename.Formats = append([]Format(nil), old.Formats...)
	rename.Formats[0].GuideID = "new"
	rename.Formats[0].RenamedFrom = []string{"a"}
	changes, err := plan(rename, m, nil)
	if err != nil || len(changes) != 1 || changes[0].Blocked != "" {
		t.Fatalf("rename %+v %v", changes, err)
	}
	from, e := itemFrom(ItemFormat, changes[0].Before)
	if e != nil || from.ID != "a" {
		t.Fatalf("rename before %v %v", from, e)
	}
	rename.Formats = rename.Formats[:1]
	rename.Formats[0].RenamedFrom = []string{"a", "b"}
	changes, err = plan(rename, m, nil)
	if err != nil || len(changes) != 1 || changes[0].Blocked == "" {
		t.Fatalf("ambiguous rename %+v %v", changes, err)
	}
}

// The test writer records guide templates in an isolated table. The actual
// M5.5 writer must preserve profile settings and scores in its own tables.
type testProfiles struct{}

func (testProfiles) ApplyGuideProfile(ctx context.Context, tx bun.IDB, origin customformat.Origin, before, after *Profile, ids map[string]uuid.UUID) ([]ProfileEffect, error) {
	if before != nil {
		if _, e := tx.ExecContext(ctx, "DELETE FROM test_guide_profiles WHERE origin = ? AND app = ? AND guide_id = ?", origin, before.App, before.GuideID); e != nil {
			return nil, e
		}
	}
	if after != nil {
		for id := range after.Scores {
			if ids[id] == uuid.Nil {
				return nil, &missingFormat{id}
			}
		}
		b, e := json.Marshal(after)
		if e != nil {
			return nil, e
		}
		_, e = tx.ExecContext(ctx, "INSERT INTO test_guide_profiles VALUES (?, ?, ?, ?::jsonb)", origin, after.App, after.GuideID, string(b))
		return nil, e
	}
	return nil, nil
}

type missingFormat struct{ id string }

func (m *missingFormat) Error() string                                            { return "missing format " + m.id }
func (testProfiles) GuardFormatRemoval(context.Context, bun.IDB, uuid.UUID) error { return nil }
func (testProfiles) ReconcileGuide(context.Context, bun.IDB, Snapshot, Snapshot) ([]ProfileEffect, error) {
	return nil, nil
}

func TestSyncReviewIntegration(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	store := NewStore(d)
	sync := NewSync(store, testProfiles{})
	// M5.5 owns migration 00011; emulate its accepted-template check in
	// this isolated test schema until that migration is merged.
	if _, e := d.Bun.ExecContext(ctx, "ALTER TABLE guide_accepted DROP CONSTRAINT IF EXISTS guide_accepted_item_check, ADD CONSTRAINT guide_accepted_item_check CHECK (item IN ('score_set','group','conflict','quality_sizes','profile'))"); e != nil {
		t.Fatal(e)
	}
	if _, e := d.Bun.ExecContext(ctx, "CREATE TABLE test_guide_profiles (origin text, app text, guide_id text, data jsonb, PRIMARY KEY (origin,app,guide_id))"); e != nil {
		t.Fatal(e)
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	pending := func(origin customformat.Origin) []Change {
		t.Helper()
		rows, e := store.Pending(ctx, origin)
		must(e)
		return rows
	}
	extract := func(cs []Change, filter func(Change) bool) []uuid.UUID {
		var ids []uuid.UUID
		for _, c := range cs {
			if filter(c) {
				ids = append(ids, c.ID)
			}
		}
		return ids
	}
	all := func(Change) bool { return true }
	base := snapshot()
	must(sync.Refresh(ctx, base))
	first := pending(base.Guide)
	if len(first) != 8 {
		t.Fatalf("first pending: %d", len(first))
	}
	var n int
	must(d.Bun.NewRaw("SELECT count(*) FROM custom_formats").Scan(ctx, &n))
	if n != 0 {
		t.Fatal("fetch applied formats")
	}
	// Pending IDs stay stable across repeated polls.
	must(sync.Refresh(ctx, base))
	second := pending(base.Guide)
	for i := range first {
		if first[i].ID != second[i].ID {
			t.Fatal("pending ID changed")
		}
	}
	// A profile without its accepted formats is a refused transaction.
	if e := sync.Review(ctx, base.Guide, extract(first, func(c Change) bool { return c.Kind == ItemProfile }), ChangeApplied, "premature"); e == nil {
		t.Fatal("profile without dependencies applied")
	}
	must(sync.Review(ctx, base.Guide, extract(first, all), ChangeApplied, "initial acceptance"))
	if n = len(pending(base.Guide)); n != 0 {
		t.Fatalf("pending after apply: %d", n)
	}
	var f customformat.Format
	must(d.Bun.NewSelect().Model(&f).Where("origin = ? AND app = 'radarr' AND guide_id = 'a'", base.Guide).Scan(ctx))
	originalID := f.ID
	name := "My format"
	f.Edits = &customformat.Edits{Name: &name}
	must(func() error { _, e := d.Bun.NewUpdate().Model(&f).Column("edits").WherePK().Exec(ctx); return e }())
	next := snapshot()
	next.Revision = "next"
	next.Formats[0].Definition.Name = "Upstream update"
	next.ScoreSets[0].Scores["a"] = 100
	must(sync.Refresh(ctx, next))
	cs := pending(base.Guide)
	if len(cs) != 2 {
		t.Fatalf("pending after update %+v", cs)
	}
	formats := extract(cs, func(c Change) bool { return c.Kind == ItemFormat })
	scores := extract(cs, func(c Change) bool { return c.Kind == ItemScoreSet })
	// Other guide checks cannot supersede this guide's review.
	other := snapshot()
	other.Guide = customformat.Dictionarry
	must(sync.Refresh(ctx, other))
	if len(pending(base.Guide)) != 2 {
		t.Fatal("other guide superseded pending changes")
	}
	must(sync.Review(ctx, base.Guide, formats, ChangeApplied, "accept updated definition"))
	must(sync.Review(ctx, base.Guide, scores, ChangeSkipped, "keep old score"))
	must(d.Bun.NewSelect().Model(&f).Where("id = ?", originalID).Scan(ctx))
	if f.Effective().Name != name || f.Definition.Name != "Upstream update" {
		t.Fatalf("edit lost: %+v", f)
	}
	must(sync.Review(ctx, base.Guide, formats, ChangeUndone, "prefer old definition"))
	must(sync.Refresh(ctx, next))
	if len(pending(base.Guide)) != 0 {
		t.Fatal("skipped/undone version offered again")
	}
	must(d.Bun.NewSelect().Model(&f).Where("id = ?", originalID).Scan(ctx))
	if f.Effective().Name != name || f.Definition.Name != base.Formats[0].Definition.Name {
		t.Fatalf("undo lost edit: %+v", f)
	}
	broken := next
	broken.Revision = "broken"
	broken.Formats = nil
	if e := sync.Refresh(ctx, broken); e == nil {
		t.Fatal("invalid download accepted")
	}
	src, e := store.Source(ctx, base.Guide)
	must(e)
	if src.Revision != next.Revision || src.CheckError == "" {
		t.Fatalf("last good copy lost: %+v", src)
	}
	accepted, e := sync.AcceptedSnapshot(ctx, base.Guide)
	must(e)
	if accepted.ScoreSets[0].Scores["a"] != base.ScoreSets[0].Scores["a"] {
		t.Fatal("skip changed accepted score")
	}
}

func TestValidateDownloadSafety(t *testing.T) {
	s := snapshot()
	prev := snapshot()
	for i := 0; i < 20; i++ {
		f := prev.Formats[0]
		f.GuideID += strings.Repeat("x", i+1)
		prev.Formats = append(prev.Formats, f)
	}
	if err := validateDownload(s, &prev); err == nil || !strings.Contains(err.Error(), "suspicious") {
		t.Fatalf("shrink check %v", err)
	}
}

// Profile reconciliation is inside the same SQL transaction as the guide
// rows, so a late overlap/score error may not leave a half-applied review.
type failingProfiles struct{ testProfiles }

func (failingProfiles) ReconcileGuide(context.Context, bun.IDB, Snapshot, Snapshot) ([]ProfileEffect, error) {
	return nil, errors.New("overlap conflict")
}
func TestReviewRollbackOnProfileReconciliation(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	store := NewStore(d)
	sync := NewSync(store, failingProfiles{})
	s := snapshot()
	s.Profiles = nil
	s.Groups = nil
	if e := sync.Refresh(ctx, s); e != nil {
		t.Fatal(e)
	}
	rows, e := store.Pending(ctx, s.Guide)
	if e != nil {
		t.Fatal(e)
	}
	var ids []uuid.UUID
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if e = sync.Review(ctx, s.Guide, ids, ChangeApplied, "review"); e == nil || !strings.Contains(e.Error(), "overlap conflict") {
		t.Fatalf("wanted profile reconciliation failure, got %v", e)
	}
	for _, table := range []string{"custom_formats", "guide_accepted"} {
		n, e := d.Bun.NewSelect().Table(table).Count(ctx)
		if e != nil || n != 0 {
			t.Fatalf("%s leaked %d rows: %v", table, n, e)
		}
	}
	remaining, e := store.Pending(ctx, s.Guide)
	if e != nil || len(remaining) != len(rows) {
		t.Fatalf("review queue changed: %v %v", remaining, e)
	}
}
