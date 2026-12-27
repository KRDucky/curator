package guide

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// ProfileEffect describes a prospective change to an existing active profile.
// Item must be a stable logical identifier (guide/app/guide ID for a newly
// accepted format), never an ID generated inside the preview transaction.
// Values must omit transient timestamps and other nondeterministic data.
type ProfileEffect struct {
	ProfileID uuid.UUID       `json:"profile_id"`
	Kind      string          `json:"kind"`
	Item      string          `json:"item"`
	Before    json.RawMessage `json:"before"`
	After     json.RawMessage `json:"after"`
	Reason    string          `json:"reason"`
}

type ReviewPreview struct {
	Effects []ProfileEffect `json:"effects"`
	Token   string          `json:"token"`
}

var errPreviewRollback = errors.New("rollback review preview")

func previewToken(origin customformat.Origin, revision string, ids []uuid.UUID, decision ChangeState, effects []ProfileEffect) (string, error) {
	canonical := make([]json.RawMessage, 0, len(effects))
	for _, effect := range effects {
		if effect.ProfileID == uuid.Nil || effect.Kind == "" || effect.Item == "" || effect.Reason == "" {
			return "", fmt.Errorf("incomplete profile effect")
		}
		for _, raw := range []*json.RawMessage{&effect.Before, &effect.After} {
			if len(*raw) == 0 {
				*raw = json.RawMessage("null")
			}
			if !json.Valid(*raw) {
				return "", fmt.Errorf("invalid profile effect JSON")
			}
			d := json.NewDecoder(bytes.NewReader(*raw))
			d.UseNumber()
			var value any
			if e := d.Decode(&value); e != nil {
				return "", e
			}
			b, e := json.Marshal(value)
			if e != nil {
				return "", e
			}
			*raw = b
		}
		b, e := json.Marshal(effect)
		if e != nil {
			return "", e
		}
		canonical = append(canonical, b)
	}
	slices.SortFunc(canonical, func(a, b json.RawMessage) int { return bytes.Compare(a, b) })
	sorted := slices.Clone(ids)
	slices.SortFunc(sorted, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	b, e := json.Marshal([]any{origin, revision, sorted, decision, canonical})
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// PreviewReview executes the exact review and all guards, then rolls back.
// ReviewWithPreview recomputes effects and refuses a stale token.
func (s *Sync) PreviewReview(ctx context.Context, origin customformat.Origin, ids []uuid.UUID, decision ChangeState) (ReviewPreview, error) {
	return s.review(ctx, origin, ids, decision, "preview", true, "")
}
func (s *Sync) ReviewWithPreview(ctx context.Context, origin customformat.Origin, ids []uuid.UUID, decision ChangeState, reason, token string) error {
	if token == "" {
		return fmt.Errorf("missing review preview token")
	}
	_, e := s.review(ctx, origin, ids, decision, reason, false, token)
	return e
}

const offeredAgainPrefix = "Offered again: "

// OfferAgain creates a fresh pending review of the same current candidate,
// without destroying skipped or undone history. Stale decisions are rejected.
func (s *Sync) OfferAgain(ctx context.Context, origin customformat.Origin, ids []uuid.UUID, reason string) error {
	if len(ids) == 0 || strings.TrimSpace(reason) == "" {
		return fmt.Errorf("offer again needs changes and a reason")
	}
	return s.store.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		src, e := lockSource(ctx, tx, origin)
		if e != nil {
			return e
		}
		if src.Snapshot == nil {
			return fmt.Errorf("guide has no downloaded snapshot")
		}
		catalog, e := acceptedCatalog(ctx, tx, origin)
		if e != nil {
			return e
		}
		candidates, e := plan(*src.Snapshot, catalog, nil)
		if e != nil {
			return e
		}
		byKey := map[itemKey]Change{}
		for _, c := range candidates {
			byKey[changeKey(c)] = c
		}
		for _, id := range ids {
			var old Change
			e = tx.NewSelect().Model(&old).Where("id = ? AND guide = ?", id, origin).Scan(ctx)
			if errors.Is(e, sql.ErrNoRows) {
				return fmt.Errorf("change %s not found for %s", id, origin)
			}
			if e != nil {
				return e
			}
			if group := choiceID(old); group != uuid.Nil && group != old.ID {
				return fmt.Errorf("offer the continuing format choice %s again, not individual retirements", group)
			}
			if old.State != ChangeSkipped && old.State != ChangeUndone {
				return fmt.Errorf("change %s is %s", id, old.State)
			}
			newer, e := tx.NewSelect().Model((*Change)(nil)).Where("guide = ? AND app = ? AND item = ? AND item_id = ? AND (state = 'pending' OR (state NOT IN ('pending','superseded') AND decided_at > ?))", origin, old.App, old.Kind, old.ItemID, old.DecidedAt).Exists(ctx)
			if e != nil {
				return e
			}
			if newer {
				return fmt.Errorf("change %s already has a newer review", id)
			}
			c, ok := byKey[changeKey(old)]
			if !ok || !equalContent(c.After, old.After) {
				return fmt.Errorf("change %s is no longer the current guide candidate; refresh review", id)
			}
			c.Reason = offeredAgainPrefix + reason
			if _, e = tx.NewInsert().Model(&c).Exec(ctx); e != nil {
				return e
			}
		}
		return nil
	})
}

// ConfirmShrink accepts a structurally valid, smaller download for review,
// not for application. It requires the exact previously accepted download
// revision and a user reason. Other validation errors stay fatal.
func (s *Sync) ConfirmShrink(ctx context.Context, snapshot Snapshot, previousRevision, reason string) error {
	if previousRevision == "" || strings.TrimSpace(reason) == "" {
		return fmt.Errorf("shrink confirmation needs the previous revision and a reason")
	}
	return s.refresh(ctx, snapshot, &previousRevision, reason)
}
