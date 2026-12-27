package guide

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// ProfileSync is the transaction boundary with M5.5. Implementations write
// the guide layer only; preserve explicit user settings, scores, overlaps and
// delay. Apply must also guard removing a linked profile. The map contains
// accepted formats of the same app, after this review's adds/renames.
// GuardFormatRemoval refuses while any profile (including user profiles or
// profiles from another guide) refers to the format, avoiding cascades.
// Implementations must use the supplied transaction, not a separate DB.
type ProfileSync interface {
	ApplyGuideProfile(context.Context, bun.IDB, customformat.Origin, *Profile, *Profile, map[string]uuid.UUID) ([]ProfileEffect, error)
	GuardFormatRemoval(context.Context, bun.IDB, uuid.UUID) error
	// ReconcileGuide runs once per accepted batch, after format/profile
	// writes. Profile.Scores are final; score sets only supply group-added
	// formats. Recalculate guide-driven scores/overlaps (including mixed
	// guides), preserve explicit user overrides, and return deterministic
	// active-profile effects. Re-derive guide scores of ALL linked profiles
	// by logical ID from the accepted after.Profiles, even when template JSON
	// is unchanged: an occupied-target rename can transfer that logical ID
	// to another UUID without calling ApplyGuideProfile. During reconciliation
	// a retiring row may have a temporary rename-retirement: ID; exclude it
	// from logical-ID resolution and user-visible effects. Explicit user UUID
	// references are protected by GuardFormatRemoval, never silently moved.
	// A failure rolls back the batch.
	ReconcileGuide(context.Context, bun.IDB, Snapshot, Snapshot) ([]ProfileEffect, error)
}

// Sync coordinates fetching and accepting guide changes. Readers produce
// Snapshots independently; only this service writes the review ledger.
type Sync struct {
	store    *Store
	profiles ProfileSync
}

func NewSync(store *Store, profiles ProfileSync) *Sync {
	return &Sync{store: store, profiles: profiles}
}

// lockSource serializes a guide's refresh and review across processes.
func lockSource(ctx context.Context, tx bun.Tx, origin customformat.Origin) (Source, error) {
	row := Source{Guide: origin}
	if !origin.IsGuide() {
		return row, fmt.Errorf("unknown guide %q", origin)
	}
	if _, err := tx.NewInsert().Model(&row).On("CONFLICT (guide) DO NOTHING").Exec(ctx); err != nil {
		return row, err
	}
	err := tx.NewSelect().Model(&row).Where("guide = ?", origin).For("UPDATE").Scan(ctx)
	return row, err
}

func (s *Store) Source(ctx context.Context, origin customformat.Origin) (Source, error) {
	row := Source{Guide: origin}
	if !origin.IsGuide() {
		return row, fmt.Errorf("unknown guide %q", origin)
	}
	err := s.db.NewSelect().Model(&row).Where("guide = ?", origin).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return row, err
}

// Pending returns the review queue of one guide. A caller may review a batch
// atomically (e.g. a profile together with the new formats it needs).
func (s *Store) Pending(ctx context.Context, origin customformat.Origin) ([]Change, error) {
	var out []Change
	if !origin.IsGuide() {
		return nil, fmt.Errorf("unknown guide %q", origin)
	}
	err := s.db.NewSelect().Model(&out).Where("guide = ? AND state = ?", origin, ChangePending).Order("app", "item", "item_id").Scan(ctx)
	return out, err
}

// acceptedCatalog uses the separately accepted ancillary rows and the
// accepted format history. For the formats, actual rows are also
// checked: an edited name or pattern is in Edits, not in guide content. The
// history retains non-evaluation format metadata. Profile templates are accepted rows.
func acceptedCatalog(ctx context.Context, tx bun.IDB, origin customformat.Origin) (map[itemKey]Item, error) {
	m := map[itemKey]Item{}
	var rows []Accepted
	if err := tx.NewSelect().Model(&rows).Where("guide = ?", origin).Scan(ctx); err != nil {
		return nil, err
	}
	for _, row := range rows {
		i, e := itemFrom(row.Kind, row.Content)
		if e != nil {
			return nil, e
		}
		if i.ID != row.ItemID || i.App != row.App {
			return nil, fmt.Errorf("accepted %s identity mismatch", row.Kind)
		}
		m[keyOf(i)] = i
	}
	var history []Change
	if err := tx.NewSelect().Model(&history).Where("guide = ? AND item = 'format' AND state IN ('applied','undone')", origin).Order("decided_at", "id").Scan(ctx); err != nil {
		return nil, err
	}
	for _, c := range history {
		from, to := c.Before, c.After
		if c.State == ChangeUndone {
			from, to = to, from
		}
		if len(from) > 0 {
			i, e := itemFrom(c.Kind, from)
			if e != nil {
				return nil, e
			}
			delete(m, keyOf(i))
		}
		if len(to) > 0 {
			i, e := itemFrom(c.Kind, to)
			if e != nil {
				return nil, e
			}
			m[keyOf(i)] = i
		}
	}
	var formats []customformat.Format
	if err := tx.NewSelect().Model(&formats).Where("origin = ?", origin).Scan(ctx); err != nil {
		return nil, err
	}
	stored := map[itemKey]bool{}
	for _, f := range formats {
		k := itemKey{f.App, ItemFormat, f.GuideID}
		stored[k] = true
		if recorded, ok := m[k]; ok {
			var x Format
			if e := json.Unmarshal(recorded.Content, &x); e != nil {
				return nil, e
			}
			x.Definition.FormerIDs = x.RenamedFrom
			expected, e := json.Marshal(x.Definition)
			if e != nil {
				return nil, e
			}
			actual, e := json.Marshal(f.Definition)
			if e != nil {
				return nil, e
			}
			if !equalContent(expected, actual) {
				return nil, fmt.Errorf("accepted format %s differs from its stored guide definition", f.GuideID)
			}
		} else { // A pre-existing guide row, e.g. imported by hand.
			x := Format{App: f.App, GuideID: f.GuideID, Definition: f.Definition, RenamedFrom: f.Definition.FormerIDs}
			b, e := json.Marshal(x)
			if e != nil {
				return nil, e
			}
			m[k] = Item{App: f.App, Kind: ItemFormat, ID: f.GuideID, Content: b}
		}
	}
	for k := range m {
		if k.kind == ItemFormat && !stored[k] {
			return nil, fmt.Errorf("accepted format %s has no stored row", k.id)
		}
	}
	return m, nil
}

// AcceptedSnapshot contains only accepted items. With partial acceptance it
// is not any single commit; its revision is "accepted-mixed" in that case.
func (s *Sync) AcceptedSnapshot(ctx context.Context, origin customformat.Origin) (Snapshot, error) {
	var result Snapshot
	err := s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		var e error
		result, e = s.AcceptedSnapshotTx(ctx, tx, origin)
		return e
	})
	return result, err
}

// AcceptedSnapshotTx obtains the same source lock as review and holds it
// through the caller's transaction. Profile creation must read and write
// from this transaction so no guide review can slip between them. Lock
// multiple sources in the same fixed origin order, before profile locks.
func (s *Sync) AcceptedSnapshotTx(ctx context.Context, tx bun.Tx, origin customformat.Origin) (Snapshot, error) {
	src, e := lockSource(ctx, tx, origin)
	if e != nil {
		return Snapshot{}, e
	}
	m, e := acceptedCatalog(ctx, tx, origin)
	if e != nil {
		return Snapshot{}, e
	}
	rev := "accepted-mixed"
	if src.Snapshot != nil {
		items, e := src.Snapshot.Items()
		if e != nil {
			return Snapshot{}, e
		}
		same := len(items) == len(m) && !slices.ContainsFunc(src.Snapshot.Problems, func(p Problem) bool { return p.Kind.valid() && !p.NotApplicable })
		for _, i := range items {
			if !equalContent(i.Content, m[keyOf(i)].Content) {
				same = false
				break
			}
		}
		if same {
			rev = src.Revision
		}
	} else if len(m) == 0 {
		rev = "unfetched"
	}
	return snapshotFromItems(origin, rev, m)
}

// RecordFailure keeps the fetched and accepted data intact, even on a bad
// HTTP response, untrusted archive, or an incomplete download.
func (s *Sync) RecordFailure(ctx context.Context, origin customformat.Origin, cause error) error {
	return s.recordFailure(ctx, origin, cause, nil)
}

func (s *Sync) recordFailure(ctx context.Context, origin customformat.Origin, cause error, expected *string) error {
	if cause == nil {
		return fmt.Errorf("missing failure reason")
	}
	return s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		src, e := lockSource(ctx, tx, origin)
		if e != nil {
			return e
		}
		if expected != nil && src.Revision != *expected {
			return nil
		}
		_, e = tx.NewUpdate().Model((*Source)(nil)).Set("checked_at = now()").Set("check_error = ?", cause.Error()).Where("guide = ?", origin).Exec(ctx)
		return e
	})
}

// Refresh stores a last-good snapshot and pending differences in one
// transaction. It does not apply any change. Rechecking identical items
// preserves their pending IDs; skips and undos suppress only that version.
func (s *Sync) Refresh(ctx context.Context, snapshot Snapshot) error {
	return s.refresh(ctx, snapshot, nil, "")
}

func (s *Sync) refresh(ctx context.Context, snapshot Snapshot, expected *string, confirmation string) error {
	var invalid error
	var lockedRevision *string
	err := s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		src, e := lockSource(ctx, tx, snapshot.Guide)
		if e != nil {
			return e
		}
		if expected != nil && src.Revision != *expected {
			return fmt.Errorf("guide changed while download was in progress; retry")
		}
		revision := src.Revision
		lockedRevision = &revision
		invalid = validateDownload(snapshot, src.Snapshot)
		var shrink *ShrinkError
		if confirmation != "" {
			if !errors.As(invalid, &shrink) {
				if invalid != nil {
					return fmt.Errorf("shrink confirmation cannot override: %w", invalid)
				}
				return fmt.Errorf("confirmation requires a valid but suspiciously smaller guide")
			}
			audit, e := json.Marshal(map[string]any{"previous": src.Revision, "revision": snapshot.Revision, "reason": confirmation, "counts": shrink.Counts})
			if e != nil {
				return e
			}
			if _, e = tx.NewRaw("INSERT INTO settings (key,value,updated_at) VALUES (?, ?::jsonb, now()) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()", "guide.sync.confirmed."+string(snapshot.Guide)+"."+snapshot.Revision, string(audit)).Exec(ctx); e != nil {
				return e
			}
			invalid = nil
		}
		if invalid != nil {
			_, e = tx.NewUpdate().Model((*Source)(nil)).Set("checked_at = now()").Set("check_error = ?", invalid.Error()).Where("guide = ?", snapshot.Guide).Exec(ctx)
			return e
		}
		catalog, e := acceptedCatalog(ctx, tx, snapshot.Guide)
		if e != nil {
			return e
		}
		var history []Change
		if e = tx.NewSelect().Model(&history).Where("guide = ? AND state NOT IN ('pending','superseded')", snapshot.Guide).Order("decided_at DESC", "id DESC").Scan(ctx); e != nil {
			return e
		}
		decided := map[itemKey]Change{}
		for _, c := range history {
			// A grouped retirement is a decision about the merge, not an
			// independent removal. Never let it suppress a later deletion.
			if group := choiceID(c); group != uuid.Nil && group != c.ID {
				continue
			}
			if _, ok := decided[changeKey(c)]; !ok {
				decided[changeKey(c)] = c
			}
		}
		var pending []Change
		if e = tx.NewSelect().Model(&pending).Where("guide = ? AND state = 'pending'", snapshot.Guide).Scan(ctx); e != nil {
			return e
		}
		for _, c := range pending {
			if strings.HasPrefix(c.Reason, offeredAgainPrefix) || choiceID(c) == c.ID {
				if old, ok := decided[changeKey(c)]; ok && equalContent(old.After, c.After) {
					delete(decided, changeKey(c))
				}
			}
		}
		changes, e := plan(snapshot, catalog, decided)
		if e != nil {
			return e
		}
		changes, e = keepChoices(changes, pending, catalog, snapshot.Revision)
		if e != nil {
			return e
		}
		byKey := map[itemKey]Change{}
		for _, c := range changes {
			byKey[changeKey(c)] = c
		}
		for _, old := range pending {
			next, ok := byKey[changeKey(old)]
			if ok && choiceID(old) == choiceID(next) && equalContent(old.Before, next.Before) && equalContent(old.After, next.After) {
				if old.Blocked != next.Blocked {
					if _, e = tx.NewUpdate().Model((*Change)(nil)).Set("blocked = ?", next.Blocked).Where("id = ?", old.ID).Exec(ctx); e != nil {
						return e
					}
				}
				delete(byKey, changeKey(old))
				continue
			}
			if ok && strings.HasPrefix(old.Reason, offeredAgainPrefix) && equalContent(old.After, next.After) {
				next.Reason = old.Reason
				byKey[changeKey(old)] = next
			}
			if _, e = tx.NewUpdate().Model((*Change)(nil)).Set("state = ?", ChangeSuperseded).Set("reason = 'new guide revision or accepted content'").Set("decided_at = clock_timestamp()").Where("id = ?", old.ID).Exec(ctx); e != nil {
				return e
			}
		}
		for _, c := range changes {
			if next, ok := byKey[changeKey(c)]; ok {
				if _, e = tx.NewInsert().Model(&next).Exec(ctx); e != nil {
					return e
				}
			}
		}
		now := time.Now()
		if src.Revision != snapshot.Revision || src.FetchedAt == nil {
			src.FetchedAt = &now
		}
		src.Revision = snapshot.Revision
		src.Snapshot = &snapshot
		src.CheckedAt = &now
		src.CheckError = ""
		_, e = tx.NewUpdate().Model(&src).Column("revision", "snapshot", "fetched_at", "checked_at", "check_error").WherePK().Exec(ctx)
		return e
	})
	if err != nil {
		if lockedRevision != nil {
			return errors.Join(err, s.recordFailure(ctx, snapshot.Guide, err, lockedRevision))
		}
		return err
	}
	return invalid
}

// Review applies, skips or undoes an atomic batch of changes for a single
// guide. No invalid intermediate combination is visible to other readers.
// Review uses the accepted catalog to catch stale decisions and missing
// dependencies: select the related changes in the same batch to proceed.
func (s *Sync) Review(ctx context.Context, origin customformat.Origin, ids []uuid.UUID, decision ChangeState, reason string) error {
	_, err := s.review(ctx, origin, ids, decision, reason, false, "")
	return err
}

func (s *Sync) review(ctx context.Context, origin customformat.Origin, ids []uuid.UUID, decision ChangeState, reason string, preview bool, token string) (ReviewPreview, error) {
	var result ReviewPreview
	if len(ids) == 0 || strings.TrimSpace(reason) == "" {
		return result, fmt.Errorf("review needs changes and a reason")
	}
	if decision != ChangeApplied && decision != ChangeSkipped && decision != ChangeUndone {
		return result, fmt.Errorf("invalid review decision %q", decision)
	}
	err := s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		src, e := lockSource(ctx, tx, origin)
		if e != nil {
			return e
		}
		var changes []Change
		seen := map[uuid.UUID]bool{}
		for _, id := range ids {
			if seen[id] {
				return fmt.Errorf("duplicate change %s", id)
			}
			seen[id] = true
			var c Change
			if e = tx.NewSelect().Model(&c).Where("id = ? AND guide = ?", id, origin).For("UPDATE").Scan(ctx); e != nil {
				if errors.Is(e, sql.ErrNoRows) {
					return fmt.Errorf("change %s not found for %s", id, origin)
				}
				return e
			}
			if decision == ChangeUndone && c.State != ChangeApplied || decision != ChangeUndone && c.State != ChangePending {
				return fmt.Errorf("change %s is %s", id, c.State)
			}
			if decision == ChangeUndone {
				newer, err := tx.NewSelect().Model((*Change)(nil)).Where("guide = ? AND app = ? AND item = ? AND item_id = ? AND state = 'applied' AND decided_at > ?", c.Guide, c.App, c.Kind, c.ItemID, c.DecidedAt).Exists(ctx)
				if err != nil {
					return err
				}
				if newer {
					return fmt.Errorf("change %s has a newer review; undo that first", id)
				}
			}
			if decision != ChangeSkipped && c.Blocked != "" {
				return fmt.Errorf("change %s: %s", id, c.Blocked)
			}
			changes = append(changes, c)
		}
		undo := decision == ChangeUndone
		if e = requireChoiceGroups(ctx, tx, origin, changes); e != nil {
			return e
		}
		orderChoices(changes, undo)
		if decision != ChangeSkipped {
			catalog, e := acceptedCatalog(ctx, tx, origin)
			if e != nil {
				return e
			}
			next := maps.Clone(catalog)
			for _, c := range changes {
				if e = changeContent(next, c, undo); e != nil {
					return e
				}
			}
			if e = validateRenameScoreTransitions(catalog, next, changes, undo, src.Snapshot); e != nil {
				return fmt.Errorf("review dependencies: %w", e)
			}
			before, e := snapshotFromItems(origin, src.Revision, catalog)
			if e != nil {
				return e
			}
			after, e := snapshotFromItems(origin, src.Revision, next)
			if e != nil {
				return fmt.Errorf("review dependencies: %w", e)
			}
			// Production reviews must use the M5.5 adapter before accepting
			// data that may affect an existing profile. The downloader uses
			// nil and only fetches/reviews pending data, never applies it.
			if s.profiles == nil {
				return fmt.Errorf("applying or undoing guide changes requires the M5.5 profile writer")
			}

			staged, e := stageChoiceRetirements(ctx, tx, changes, undo)
			if e != nil {
				return e
			}
			// Upsert formats first, then apply profile and ancillary changes, then
			// guard and remove formats. Any failure rolls back the entire batch.
			for _, c := range changes {
				if c.Kind == ItemFormat && len(target(c, undo)) > 0 {
					if e = s.writeFormat(ctx, tx, c, undo); e != nil {
						return e
					}
				}
			}
			for _, c := range changes {
				if c.Kind == ItemFormat {
					continue
				}
				if c.Kind == ItemProfile {
					var effects []ProfileEffect
					effects, e = s.writeProfile(ctx, tx, c, undo)
					if e != nil {
						return e
					}
					result.Effects = append(result.Effects, effects...)
				}
				if e = writeAccepted(ctx, tx, c, undo); e != nil {
					return e
				}
			}
			// Reconcile against the prospective accepted catalog before
			// physical removals, so guide-derived references can be cleared
			// while the format's UUID still exists. User references survive
			// and the guard then refuses to delete any such format.
			effects, e := s.profiles.ReconcileGuide(ctx, tx, before, after)
			if e != nil {
				return fmt.Errorf("reconcile affected profiles: %w", e)
			}
			result.Effects = append(result.Effects, effects...)
			for _, c := range changes {
				if c.Kind == ItemFormat && len(target(c, undo)) == 0 {
					if physical, ok := staged[c.ID]; ok {
						c = physical
					}
					if e = s.writeFormat(ctx, tx, c, undo); e != nil {
						return e
					}
				}
			}
		}
		result.Token, e = previewToken(origin, src.Revision, ids, decision, result.Effects)
		if e != nil {
			return e
		}
		if preview {
			return errPreviewRollback
		}
		if (token != "" || len(result.Effects) > 0) && token != result.Token {
			return fmt.Errorf("profile effects require a current review preview")
		}
		for _, c := range changes {
			auditReason := reason
			if undo {
				auditReason = "Applied: " + c.Reason + "; undone: " + reason
			}
			if id := choiceID(c); id != uuid.Nil {
				auditReason = choiceReason(id, c.Reason+"; "+string(decision)+": "+reason)
			} else if strings.HasPrefix(auditReason, choicePrefix) {
				auditReason = "Reviewed: " + auditReason
			}
			if _, e = tx.NewUpdate().Model((*Change)(nil)).Set("state = ?", decision).Set("reason = ?", auditReason).Set("decided_at = clock_timestamp()").Where("id = ?", c.ID).Exec(ctx); e != nil {
				return e
			}
		}
		// A download may already offer a later version of an undone item. Its
		// Before is now stale; supersede it rather than silently accepting it.
		if undo {
			for _, c := range changes {
				if _, e = tx.NewUpdate().Model((*Change)(nil)).Set("state = ?", ChangeSuperseded).Set("reason = 'accepted content was undone'").Set("decided_at = clock_timestamp()").Where("guide = ? AND app = ? AND item = ? AND item_id = ? AND state = 'pending'", origin, c.App, c.Kind, c.ItemID).Exec(ctx); e != nil {
					return e
				}
			}
		}
		return nil
	})
	if preview && errors.Is(err, errPreviewRollback) {
		err = nil
	}
	return result, err
}

func target(c Change, undo bool) json.RawMessage {
	if undo {
		return c.Before
	}
	return c.After
}
func prior(c Change, undo bool) json.RawMessage {
	if undo {
		return c.After
	}
	return c.Before
}

func (s *Sync) writeFormat(ctx context.Context, tx bun.Tx, c Change, undo bool) error {
	var old, next *Format
	if b := prior(c, undo); len(b) > 0 {
		old = &Format{}
		if e := json.Unmarshal(b, old); e != nil {
			return e
		}
	}
	if b := target(c, undo); len(b) > 0 {
		next = &Format{}
		if e := json.Unmarshal(b, next); e != nil {
			return e
		}
	}
	f := customformat.Format{App: c.App, Origin: c.Guide}
	if old != nil {
		if e := tx.NewSelect().Model(&f).Where("origin = ? AND app = ? AND guide_id = ?", c.Guide, c.App, old.GuideID).For("UPDATE").Scan(ctx); e != nil {
			return e
		}
	}
	if next == nil {
		if f.Edited() {
			return fmt.Errorf("%s has local edits; cannot remove it", f.Definition.Name)
		}
		if s.profiles == nil {
			return fmt.Errorf("format removal requires the profile reference guard (M5.5)")
		}
		if e := s.profiles.GuardFormatRemoval(ctx, tx, f.ID); e != nil {
			return e
		}
		_, e := tx.NewDelete().Model(&f).WherePK().Exec(ctx)
		return e
	}
	f.GuideID = next.GuideID
	f.Definition = next.Definition
	f.Definition.FormerIDs = next.RenamedFrom
	if e := f.Validate(); e != nil {
		return fmt.Errorf("%s: %w", next.GuideID, e)
	}
	if e := f.Definition.CheckPatterns(); e != nil {
		return e
	}
	if e := f.Effective().CheckPatterns(); e != nil {
		return e
	}
	if old == nil {
		f.ID = db.NewID()
		_, e := tx.NewInsert().Model(&f).Exec(ctx)
		return e
	}
	_, e := tx.NewUpdate().Model(&f).Column("guide_id", "definition").Set("updated_at = now()").WherePK().Exec(ctx)
	return e
}

func (s *Sync) writeProfile(ctx context.Context, tx bun.Tx, c Change, undo bool) ([]ProfileEffect, error) {
	if s.profiles == nil {
		return nil, fmt.Errorf("profile changes require the M5.5 profile writer")
	}
	var old, next *Profile
	if b := prior(c, undo); len(b) > 0 {
		old = &Profile{}
		if e := json.Unmarshal(b, old); e != nil {
			return nil, e
		}
	}
	if b := target(c, undo); len(b) > 0 {
		next = &Profile{}
		if e := json.Unmarshal(b, next); e != nil {
			return nil, e
		}
	}
	var fs []customformat.Format
	if e := tx.NewSelect().Model(&fs).Where("origin = ? AND app = ?", c.Guide, c.App).Scan(ctx); e != nil {
		return nil, e
	}
	ids := map[string]uuid.UUID{}
	for _, f := range fs {
		ids[f.GuideID] = f.ID
	}
	return s.profiles.ApplyGuideProfile(ctx, tx, c.Guide, old, next, ids)
}

func writeAccepted(ctx context.Context, tx bun.Tx, c Change, undo bool) error {
	b := target(c, undo)
	var next, old Item
	var e error
	if len(b) > 0 {
		next, e = itemFrom(c.Kind, b)
		if e != nil {
			return e
		}
	}
	if raw := prior(c, undo); len(raw) > 0 {
		old, e = itemFrom(c.Kind, raw)
		if e != nil {
			return e
		}
		if len(b) == 0 || old.ID != next.ID {
			if _, e = tx.NewDelete().Model((*Accepted)(nil)).Where("guide = ? AND app = ? AND item = ? AND item_id = ?", c.Guide, c.App, c.Kind, old.ID).Exec(ctx); e != nil {
				return e
			}
		}
	}
	if len(b) == 0 {
		return nil
	}
	rev := c.Revision
	if undo {
		var previous Change
		err := tx.NewSelect().Model(&previous).Where("guide = ? AND app = ? AND item = ? AND item_id = ? AND id <> ? AND after = ?::jsonb AND state IN ('applied','undone')", c.Guide, c.App, c.Kind, next.ID, c.ID, string(b)).Order("created_at DESC").Limit(1).Scan(ctx)
		if err == nil {
			rev = previous.Revision
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	row := Accepted{Guide: c.Guide, App: c.App, Kind: c.Kind, ItemID: next.ID, Revision: rev, Content: b}
	_, e = tx.NewInsert().Model(&row).On("CONFLICT (guide, app, item, item_id) DO UPDATE").Set("revision = EXCLUDED.revision").Set("content = EXCLUDED.content").Set("accepted_at = now()").Exec(ctx)
	return e
}
