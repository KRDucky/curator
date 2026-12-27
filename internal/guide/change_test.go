package guide

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestConflictID(t *testing.T) {
	id := func(formats ...string) string { return Conflict{Formats: formats}.ID() }
	if id("a", "b") != id("b", "a") {
		t.Error("the order changes the ID")
	}
	if id("a", "b") == id("a,b") || id("a", "b") == id("a", "c") {
		t.Error("different conflicts share an ID")
	}
}

// ledger walks the review states with plain SQL. It shows that the tables
// can hold them; the real sync is milestone 5, task 3.
type ledger struct {
	t   *testing.T
	ctx context.Context
	db  *db.DB
}

func (l ledger) exec(q string, args ...any) {
	l.t.Helper()
	if _, err := l.db.Bun.NewRaw(q, args...).Exec(l.ctx); err != nil {
		l.t.Fatal(err)
	}
}

// accepted is the content in use, or nil.
func (l ledger) accepted(i Item) json.RawMessage {
	l.t.Helper()
	var a []Accepted
	if err := l.db.Bun.NewSelect().Model(&a).Where("guide = 'trash' AND app = ? AND item = ? AND item_id = ?", i.App, i.Kind, i.ID).Scan(l.ctx); err != nil {
		l.t.Fatal(err)
	}
	if len(a) == 0 {
		return nil
	}
	return a[0].Content
}

func (l ledger) accept(i Item, content json.RawMessage, rev string) {
	l.t.Helper()
	l.exec("DELETE FROM guide_accepted WHERE guide = 'trash' AND app = ? AND item = ? AND item_id = ?", i.App, i.Kind, i.ID)
	if content == nil {
		return
	}
	a := Accepted{Guide: customformat.TRaSH, App: i.App, Kind: i.Kind, ItemID: i.ID, Revision: rev, Content: content}
	if _, err := l.db.Bun.NewInsert().Model(&a).Exec(l.ctx); err != nil {
		l.t.Fatal(err)
	}
}

// fetch stores a new snapshot and returns the changes it offers, following
// the rule in Change's documentation. Formats and profiles are left to the
// other tables; the caller checks that they didn't change.
func (l ledger) fetch(s Snapshot) []Change {
	l.t.Helper()
	now := time.Now()
	src := Source{Guide: s.Guide, Revision: s.Revision, Snapshot: &s, FetchedAt: &now, CheckedAt: &now}
	if _, err := l.db.Bun.NewInsert().Model(&src).On("CONFLICT (guide) DO UPDATE").Set("revision = EXCLUDED.revision, snapshot = EXCLUDED.snapshot").Exec(l.ctx); err != nil {
		l.t.Fatal(err)
	}
	l.exec("UPDATE guide_changes SET state = 'superseded', reason = 'newer revision', decided_at = now() WHERE guide = ? AND state = 'pending'", s.Guide)
	items, err := s.Items()
	if err != nil {
		l.t.Fatal(err)
	}
	var offered []Change
	for _, i := range items {
		if i.Kind == ItemFormat || i.Kind == ItemProfile {
			continue
		}
		var known bool
		if err := l.db.Bun.NewRaw(`SELECT
			EXISTS (SELECT 1 FROM guide_accepted WHERE guide = 'trash' AND app = ?0 AND item = ?1 AND item_id = ?2 AND content = ?3::jsonb)
			OR COALESCE((SELECT state IN ('skipped', 'undone') AND after = ?3::jsonb FROM guide_changes
				WHERE guide = 'trash' AND app = ?0 AND item = ?1 AND item_id = ?2 AND state NOT IN ('pending', 'superseded')
				ORDER BY decided_at DESC LIMIT 1), false)`, i.App, i.Kind, i.ID, string(i.Content)).Scan(l.ctx, &known); err != nil {
			l.t.Fatal(err)
		}
		if known {
			continue
		}
		c := Change{ID: db.NewID(), Guide: s.Guide, App: i.App, Kind: i.Kind, ItemID: i.ID, Revision: s.Revision, Before: l.accepted(i), After: i.Content, State: ChangePending}
		if _, err := l.db.Bun.NewInsert().Model(&c).Exec(l.ctx); err != nil {
			l.t.Fatal(err)
		}
		offered = append(offered, c)
	}
	return offered
}

func (l ledger) decide(c Change, state ChangeState) {
	l.t.Helper()
	l.exec("UPDATE guide_changes SET state = ?, reason = 'by you', decided_at = clock_timestamp() WHERE id = ?", state, c.ID)
}

func same(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	norm := func(r json.RawMessage) string {
		if r == nil {
			return ""
		}
		var v any
		if err := json.Unmarshal(r, &v); err != nil {
			t.Fatal(err)
		}
		out, _ := json.Marshal(v)
		return string(out)
	}
	return norm(a) == norm(b)
}

// A revision may change only a conflict or a table of sizes, with every
// format and profile as before. That must still wait for the user, and
// skip, apply and undo must hold across later fetches.
func TestAncillaryChangesAreReviewable(t *testing.T) {
	newConflict := func(reason string) func(*Snapshot) {
		return func(s *Snapshot) {
			s.Conflicts = append(s.Conflicts, Conflict{App: customformat.Radarr, Formats: []string{"c", "a"}, Reason: reason})
		}
	}
	maxSize := func(n float64) func(*Snapshot) { return func(s *Snapshot) { s.QualitySizes[0].Sizes[0].Max = n } }
	for name, tc := range map[string]struct {
		kind         ItemKind
		first, later func(*Snapshot)
	}{
		"conflict only":      {ItemConflict, newConflict(""), newConflict("same thing")},
		"quality sizes only": {ItemQualitySizes, maxSize(2500), maxSize(3000)},
		"score set only": {ItemScoreSet, func(s *Snapshot) { s.ScoreSets[0].Scores = map[string]int{"a": -1} },
			func(s *Snapshot) { s.ScoreSets[0].Scores = map[string]int{"a": -2} }},
		"group only": {ItemGroup, func(s *Snapshot) { s.Groups[0].Default = true }, func(s *Snapshot) { s.Groups[0].Name = "HDR v3" }},
	} {
		t.Run(name, func(t *testing.T) {
			l := ledger{t, context.Background(), dbtest.Migrated(t)}
			revision := func(rev string, change func(*Snapshot)) Snapshot {
				s := snapshot()
				third := s.Formats[0]
				third.GuideID = "c"
				s.Formats = append(s.Formats, third)
				s.Revision = rev
				change(&s)
				if err := s.Validate(); err != nil {
					t.Fatal(err)
				}
				return s
			}
			base := revision("r1", func(*Snapshot) {})
			baseItems, err := base.Items()
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range baseItems {
				if i.Kind != ItemFormat && i.Kind != ItemProfile {
					l.accept(i, i.Content, "r1")
				}
			}
			if got := l.fetch(base); len(got) != 0 {
				t.Fatalf("an unchanged guide offers %d changes", len(got))
			}

			r2, r3 := revision("r2", tc.first), revision("r3", tc.later)
			items, _ := r2.Items()
			for n, i := range items[:len(base.Formats)+len(base.Profiles)] {
				if !same(t, i.Content, baseItems[n].Content) {
					t.Fatalf("%s %s changed too", i.Kind, i.ID)
				}
			}
			offer := func(s Snapshot) (Change, Item) {
				t.Helper()
				got := l.fetch(s)
				if len(got) != 1 || got[0].Kind != tc.kind {
					t.Fatalf("%s offers %+v, want one %s", s.Revision, got, tc.kind)
				}
				return got[0], Item{App: got[0].App, Kind: got[0].Kind, ID: got[0].ItemID}
			}

			c, item := offer(r2)
			before := l.accepted(item)
			if !same(t, before, c.Before) || same(t, before, c.After) {
				t.Error("fetching changed what is in use")
			}
			l.decide(c, ChangeSkipped)
			if got := l.fetch(r2); len(got) != 0 {
				t.Errorf("a skipped change was offered again: %+v", got)
			}

			c, _ = offer(r3) // different content, so it is offered
			l.accept(item, c.After, "r3")
			l.decide(c, ChangeApplied)
			if !same(t, l.accepted(item), c.After) {
				t.Error("applying didn't take effect")
			}
			if got := l.fetch(r3); len(got) != 0 {
				t.Errorf("an applied change was offered again: %+v", got)
			}

			l.accept(item, c.Before, "r1")
			l.decide(c, ChangeUndone)
			if !same(t, l.accepted(item), before) {
				t.Error("undo didn't restore what was in use")
			}
			if got := l.fetch(r3); len(got) != 0 {
				t.Errorf("an undone change was offered again: %+v", got)
			}
			offer(r2) // it moved on from what was undone
		})
	}
}
