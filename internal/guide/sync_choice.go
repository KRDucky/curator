package guide

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// A selection is an atomic review group, with its membership recorded in the
// existing review ledger. No schema or new profile-write dependency is needed.
// The parent is the proposed continuing format; every other accepted claimant
// is an explicit retirement. Reason retains the group even after a decision.
const choicePrefix = "Rename choice "

func choiceID(c Change) uuid.UUID {
	if !strings.HasPrefix(c.Reason, choicePrefix) {
		return uuid.Nil
	}
	id, _, ok := strings.Cut(strings.TrimPrefix(c.Reason, choicePrefix), ": ")
	if !ok {
		return uuid.Nil
	}
	u, _ := uuid.Parse(id)
	return u
}

func choiceReason(id uuid.UUID, reason string) string {
	return choicePrefix + id.String() + ": " + reason
}

func choiceCandidates(c Change, catalog map[itemKey]Item) ([]Item, error) {
	if c.Kind != ItemFormat || !strings.HasPrefix(c.Blocked, "ambiguous rename:") {
		return nil, fmt.Errorf("change is not an ambiguous format rename")
	}
	n, e := itemFrom(c.Kind, c.After)
	if e != nil {
		return nil, e
	}
	aliases, e := formerIDs(n)
	if e != nil {
		return nil, e
	}
	var out []Item
	for _, id := range append([]string{n.ID}, aliases...) {
		if i, ok := catalog[itemKey{n.App, n.Kind, id}]; ok {
			out = append(out, i)
		}
	}
	if len(out) < 2 {
		return nil, fmt.Errorf("rename no longer ambiguous; refresh review")
	}
	return out, nil
}

// ResolveFormatRename does not accept or delete anything. It turns the
// current blocked candidate into a new review group, requiring the user to
// identify the actual continuing UUID. The losing formats remain intact
// until the entire group passes the ordinary review and profile guards.
func (s *Sync) ResolveFormatRename(ctx context.Context, origin customformat.Origin, blockedID, survivorID uuid.UUID, reason string) ([]Change, error) {
	if survivorID == uuid.Nil || strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("rename choice needs a continuing format UUID and a reason")
	}
	var result []Change
	err := s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		src, e := lockSource(ctx, tx, origin)
		if e != nil {
			return e
		}
		var blocked Change
		if e = tx.NewSelect().Model(&blocked).Where("id = ? AND guide = ? AND state = 'pending'", blockedID, origin).For("UPDATE").Scan(ctx); e != nil {
			return fmt.Errorf("select pending rename: %w", e)
		}
		if src.Snapshot == nil {
			return fmt.Errorf("guide has no downloaded snapshot")
		}
		catalog, e := acceptedCatalog(ctx, tx, origin)
		if e != nil {
			return e
		}
		// Recompute the candidate rather than trusting a stale blocked row.
		planned, e := plan(*src.Snapshot, catalog, nil)
		if e != nil {
			return e
		}
		at := slices.IndexFunc(planned, func(c Change) bool {
			return changeKey(c) == changeKey(blocked) && equalContent(c.After, blocked.After) && c.Blocked == blocked.Blocked
		})
		if at < 0 {
			return fmt.Errorf("rename candidate changed; refresh review")
		}
		candidates, e := choiceCandidates(planned[at], catalog)
		if e != nil {
			return e
		}
		var survivor customformat.Format
		if e = tx.NewSelect().Model(&survivor).Where("id = ? AND origin = ? AND app = ?", survivorID, origin, blocked.App).For("UPDATE").Scan(ctx); e != nil {
			return fmt.Errorf("select continuing format: %w", e)
		}
		group, e := makeChoice(planned[at], candidates, survivor.GuideID, reason)
		if e != nil {
			return e
		}
		if _, e = tx.NewUpdate().Model((*Change)(nil)).Set("state = 'superseded'").Set("reason = ?", "explicit rename choice: "+reason).Set("decided_at = clock_timestamp()").Where("id = ?", blocked.ID).Exec(ctx); e != nil {
			return e
		}
		for _, c := range group {
			if _, e = tx.NewInsert().Model(&c).Exec(ctx); e != nil {
				return e
			}
		}
		result = group
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func makeChoice(blocked Change, candidates []Item, survivor, reason string) ([]Change, error) {
	at := slices.IndexFunc(candidates, func(i Item) bool { return i.ID == survivor })
	if at < 0 {
		return nil, fmt.Errorf("selected format is not a claimant of %q", blocked.ItemID)
	}
	parent := blocked
	parent.ID = db.NewID()
	parent.Before = candidates[at].Content
	parent.Blocked = ""
	parent.Reason = choiceReason(parent.ID, reason)
	out := []Change{parent}
	for n, i := range candidates {
		if n == at {
			continue
		}
		// When the new spelling already exists, its retirement and the
		// rename share a logical name. Give the retirement a distinct ledger
		// key; its real identity remains in Before.
		c := Change{ID: db.NewID(), Guide: parent.Guide, App: parent.App, Kind: ItemFormat, ItemID: i.ID, Revision: parent.Revision, Before: i.Content, State: ChangePending, Reason: parent.Reason}
		if i.ID == parent.ItemID {
			c.ItemID = "rename-retirement:" + c.ID.String()
		}
		out = append(out, c)
	}
	return out, nil
}

// A refresh retains a selection only for the exact downloaded revision and
// claimant documents. Otherwise it returns to a blocked choice. A refresh
// must never turn a retirement into an independently applicable removal.
func keepChoices(changes, pending []Change, catalog map[itemKey]Item, revision string) ([]Change, error) {
	for _, parent := range pending {
		if choiceID(parent) != parent.ID {
			continue
		}
		at := slices.IndexFunc(changes, func(c Change) bool {
			return changeKey(c) == changeKey(parent) && c.Revision == revision && equalContent(c.After, parent.After)
		})
		if at < 0 || parent.Revision != revision || !strings.HasPrefix(changes[at].Blocked, "ambiguous rename:") {
			continue
		}
		candidates, e := choiceCandidates(changes[at], catalog)
		if e != nil {
			return nil, e
		}
		var group []Change
		for _, c := range pending {
			if choiceID(c) == parent.ID {
				group = append(group, c)
			}
		}
		if len(group) != len(candidates) {
			continue
		}
		valid := true
		for _, i := range candidates {
			if !slices.ContainsFunc(group, func(c Change) bool { return equalContent(c.Before, i.Content) }) {
				valid = false
				break
			}
		}
		if valid {
			changes = append(slices.Delete(changes, at, at+1), group...)
		}
	}
	return changes, nil
}

// Require the full selection for apply, skip and undo, even if callers pass
// individual IDs in an arbitrary order. The ledger remains an audit trail.
func requireChoiceGroups(ctx context.Context, tx bun.Tx, origin customformat.Origin, changes []Change) error {
	for _, c := range changes {
		id := choiceID(c)
		if id == uuid.Nil {
			continue
		}
		var group []Change
		if e := tx.NewSelect().Model(&group).Where("guide = ? AND reason LIKE ?", origin, choicePrefix+id.String()+": %").Scan(ctx); e != nil {
			return e
		}
		if len(group) < 2 {
			return fmt.Errorf("rename choice has inconsistent membership")
		}
		for _, member := range group {
			if !slices.ContainsFunc(changes, func(v Change) bool { return v.ID == member.ID }) {
				return fmt.Errorf("rename choice %s requires the continuing format and all retirements in the same review", id)
			}
		}
	}
	return nil
}

// Catalog and audit ordering: retire any old claimant before renaming into
// its name. Undo reverses this order. Physical writes still guard retirement
// after profile reconciliation, using a temporary name if necessary.
func orderChoices(changes []Change, undo bool) {
	slices.SortStableFunc(changes, func(a, b Change) int {
		rank := func(c Change) int {
			if choiceID(c) == uuid.Nil {
				return 1
			}
			if len(c.After) == 0 {
				if undo {
					return 2
				}
				return 0
			}
			if undo {
				return 0
			}
			return 2
		}
		return rank(a) - rank(b)
	})
}

// Temporarily vacate a losing current name to allow the chosen old UUID to
// take it. No other transaction sees this, and the loser is not yet deleted.
// Guard it by UUID after profile reconciliation, exactly like other removals.
func stageChoiceRetirements(ctx context.Context, tx bun.Tx, changes []Change, undo bool) (map[uuid.UUID]Change, error) {
	staged := map[uuid.UUID]Change{}
	if undo {
		return staged, nil
	}
	for _, c := range changes {
		if choiceID(c) == uuid.Nil || len(c.After) != 0 {
			continue
		}
		var old Format
		if e := json.Unmarshal(c.Before, &old); e != nil {
			return nil, e
		}
		parent := slices.IndexFunc(changes, func(v Change) bool { return v.ID == choiceID(c) })
		if parent < 0 || old.GuideID != changes[parent].ItemID {
			continue
		}
		var f customformat.Format
		if e := tx.NewSelect().Model(&f).Where("origin = ? AND app = ? AND guide_id = ?", c.Guide, c.App, old.GuideID).For("UPDATE").Scan(ctx); e != nil {
			return nil, e
		}
		if f.Edited() {
			return nil, fmt.Errorf("%s has local edits; cannot retire it", f.Definition.Name)
		}
		old.GuideID = "rename-retirement:" + c.ID.String()
		if _, e := tx.NewUpdate().Model(&f).Set("guide_id = ?", old.GuideID).WherePK().Exec(ctx); e != nil {
			return nil, e
		}
		raw, e := json.Marshal(old)
		if e != nil {
			return nil, e
		}
		c.Before = raw
		staged[c.ID] = c
	}
	return staged, nil
}
