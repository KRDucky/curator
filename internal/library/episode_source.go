package library

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
)

// A library can take its series' seasons and episodes from another provider
// than their details (DESIGN.md "Separate source for seasons and episodes").
// New titles follow the library's choice; those already there only change
// through a preview, one at a time or all that have no open question.

// preferredEpisodes picks where a new series' episodes come from: the first of
// the library's choices that is linked to it and lists any. Zero: from its own
// source.
func (s *Service) preferredEpisodes(ctx context.Context, lib metadata.Library, item metadata.Item, source metadata.ID, m metadata.Title) (metadata.ID, []string, error) {
	want, err := metadata.NewStore(s.store.pool).EpisodeProviders(ctx, lib)
	if err != nil {
		return metadata.ID{}, nil, err
	}
	var notes []string
	for _, p := range want {
		if p == source.Provider {
			// A list that can't be had right now is no reason to go elsewhere.
			seasons, _, err := s.meta.Episodes(ctx, source, "")
			if err != nil || len(flatten(seasons)) > 0 {
				return metadata.ID{}, notes, ctx.Err()
			}
			notes = append(notes, fmt.Sprintf("%s lists no episodes for it yet", p.Name()))
			continue
		}
		v, ok := item.Get(p)
		if !ok {
			continue
		}
		id := metadata.ID{Provider: p, Value: v}
		it, other, err := s.meta.Get(ctx, lib.Kind(), id)
		switch {
		case ctx.Err() != nil:
			return metadata.ID{}, notes, ctx.Err()
		case err != nil:
			notes = append(notes, fmt.Sprintf("%s couldn't be asked for the episodes: %v", p.Name(), err))
			continue
		case it.ID != item.ID, source.Provider.OnePerTitle(lib.Kind()) && !corroborated(lib.Kind(), source, m, id, other):
			notes = append(notes, fmt.Sprintf("%s wasn't used for the episodes: it doesn't look like the same title", tagText(id)))
			continue
		}
		seasons, _, err := s.meta.Episodes(ctx, id, "")
		if ctx.Err() != nil {
			return metadata.ID{}, notes, ctx.Err()
		}
		switch {
		case err != nil:
			notes = append(notes, fmt.Sprintf("%s couldn't be asked for the episodes: %v", p.Name(), err))
		case len(flatten(seasons)) > 0:
			return id, notes, nil
		default:
			notes = append(notes, fmt.Sprintf("%s lists no episodes for it yet", p.Name()))
		}
	}
	return metadata.ID{}, notes, nil
}

// EpisodeReview is one title in a library's preview.
type EpisodeReview struct {
	Title      uuid.UUID `bun:"title_id"`
	Name       string    `bun:"name"`
	State      string    `bun:"state"`
	Provider   string    `bun:"provider"`
	Files      int       `bun:"files"`
	Moved      int       `bun:"moved"`
	NeedsYou   int       `bun:"needs_you"`
	Reason     string    `bun:"reason"`
	ProviderID string    `bun:"provider_id" json:"-"`
	Token      string    `bun:"token" json:"-"`
}

// States of an EpisodeReview. A title that needs the user is never changed
// together with others.
const (
	ReviewWaiting  = "waiting"
	ReviewReady    = "ready"
	ReviewNeedsYou = "review"
	ReviewApplying = "applying"
	ReviewApplied  = "applied"
)

// EpisodeReviews lists a library's preview.
func (s *Store) EpisodeReviews(ctx context.Context, lib metadata.Library) ([]EpisodeReview, error) {
	out := []EpisodeReview{}
	err := s.db.NewRaw(`SELECT r.title_id, t.name, r.state, r.provider, r.provider_id, r.token, r.files, r.moved, r.needs_you, r.reason
		FROM episode_source_reviews r JOIN titles t ON t.id = r.title_id WHERE t.library = ? ORDER BY t.sort_name, t.id`, lib).Scan(ctx, &out)
	return out, err
}

// ReviewLibraryEpisodes starts a preview of giving the library's series the
// episode source chosen for it. It changes no title.
func (s *Service) ReviewLibraryEpisodes(ctx context.Context, lib metadata.Library) (int, error) {
	want, err := metadata.NewStore(s.store.pool).EpisodeProviders(ctx, lib)
	if err != nil {
		return 0, err
	}
	if len(want) == 0 {
		return 0, refuse("choose and save where this library's seasons and episodes come from first")
	}
	var titles []uuid.UUID
	err = s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "LOCK TABLE episode_source_reviews IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		busy, err := tx.NewSelect().TableExpr("episode_source_reviews r JOIN titles t ON t.id = r.title_id").
			Where("t.library = ? AND r.state = ?", lib, ReviewApplying).Exists(ctx)
		if err != nil {
			return err
		}
		if busy {
			return refuse("the last preview is still being applied; wait until it's done")
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM episode_source_reviews r USING titles t WHERE t.id = r.title_id AND t.library = ?", lib); err != nil {
			return err
		}
		// Another episode order was chosen by hand, and stays.
		if err := tx.NewRaw(`INSERT INTO episode_source_reviews (title_id)
			SELECT id FROM titles WHERE library = ? AND kind = 'series' AND ordering = ''
				AND COALESCE(NULLIF(episode_provider, ''), source_provider) <> ?
			RETURNING title_id`, lib, want[0]).Scan(ctx, &titles); err != nil {
			return err
		}
		for _, t := range titles {
			// Not once: a job that is at the title now works for the last preview.
			if _, err := jobs.Enqueue(ctx, tx, JobEpisodeReview, rescanTitlePayload{Title: t}); err != nil {
				return err
			}
		}
		return nil
	})
	return len(titles), err
}

// reviewEpisodes previews one title for its library. If a new preview starts
// meanwhile, its own job looks at the title again.
func (s *Service) reviewEpisodes(ctx context.Context, title uuid.UUID) error {
	var since time.Time
	err := s.store.db.NewRaw("SELECT updated_at FROM episode_source_reviews WHERE title_id = ? AND state = ?", title, ReviewWaiting).Scan(ctx, &since)
	if db.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	t, err := s.store.Title(ctx, title)
	if errors.Is(err, ErrNoTitle) {
		return nil
	}
	if err != nil {
		return err
	}
	want, err := metadata.NewStore(s.store.pool).EpisodeProviders(ctx, t.Library)
	if err != nil {
		return err
	}
	item, err := s.items.Get(ctx, t.ItemID)
	if err != nil {
		return err
	}
	r := EpisodeReview{Title: title, State: ReviewNeedsYou, Reason: "no provider chosen for this library's episodes is linked to it"}
	for _, p := range want {
		if p == t.EpisodeSource().Provider {
			r.Reason = "no provider placed before the one it uses now can serve it"
			break
		}
		v, ok := item.Get(p)
		if !ok {
			continue
		}
		plan, err := s.PreviewEpisodeSource(ctx, title, metadata.ID{Provider: p, Value: v}, "")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if _, ok := IsRefused(err); !ok {
				s.log.Warn("episode source not previewed", "title", t.Name, "provider", p, "error", err)
				err = fmt.Errorf("%s couldn't be read", p.Name())
			}
			r.Reason = err.Error()
			continue
		}
		r = EpisodeReview{Title: title, State: ReviewReady, Provider: string(p), ProviderID: v, Token: plan.Token, Files: len(plan.Files)}
		for _, f := range plan.Files {
			switch f.Outcome {
			case MoveRenumbered:
				r.Moved++
			case MoveNeedsYou:
				r.NeedsYou, r.Reason = r.NeedsYou+1, f.Reason
			}
		}
		for _, f := range plan.Films {
			if f.Outcome == MoveNeedsYou {
				r.NeedsYou, r.Reason = r.NeedsYou+1, f.Reason
			}
		}
		if r.NeedsYou > 0 {
			r.State = ReviewNeedsYou
		}
		break
	}
	_, err = s.store.db.NewRaw(`UPDATE episode_source_reviews SET state = ?, provider = ?, provider_id = ?, token = ?,
		files = ?, moved = ?, needs_you = ?, reason = ?, updated_at = now() WHERE title_id = ? AND state = ? AND updated_at = ?`,
		r.State, r.Provider, r.ProviderID, r.Token, r.Files, r.Moved, r.NeedsYou, r.Reason, title, ReviewWaiting, since).Exec(ctx)
	return err
}

// ApplyLibraryEpisodes applies the preview to the titles in it without an open
// question.
func (s *Service) ApplyLibraryEpisodes(ctx context.Context, lib metadata.Library) (int, error) {
	var titles []uuid.UUID
	err := s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := tx.NewRaw(`UPDATE episode_source_reviews r SET state = ?, updated_at = now() FROM titles t
			WHERE t.id = r.title_id AND t.library = ? AND r.state = ? RETURNING r.title_id`, ReviewApplying, lib, ReviewReady).Scan(ctx, &titles); err != nil {
			return err
		}
		for _, t := range titles {
			if err := jobs.EnqueueOnce(ctx, tx, JobEpisodeApply, rescanTitlePayload{Title: t}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && len(titles) == 0 {
		err = refuse("nothing in the preview can be applied; preview the library again")
	}
	return len(titles), err
}

// applyEpisodeReview changes one title as previewed. Doing it again after an
// interruption only records that it was done.
func (s *Service) applyEpisodeReview(ctx context.Context, title uuid.UUID) error {
	var r EpisodeReview
	err := s.store.db.NewRaw("SELECT title_id, state, provider, provider_id, token FROM episode_source_reviews WHERE title_id = ?", title).Scan(ctx, &r)
	if db.IsNoRows(err) || err == nil && r.State != ReviewApplying {
		return nil
	}
	if err != nil {
		return err
	}
	t, err := s.store.Title(ctx, title)
	if err != nil {
		return err
	}
	to := metadata.ID{Provider: metadata.Provider(r.Provider), Value: r.ProviderID}
	state, reason := ReviewApplied, ""
	if t.EpisodeSource() != to {
		if err := s.ChangeSource(ctx, SourceChange{Title: title, To: to, Episodes: true, Token: r.Token}); err != nil {
			refusal, ok := IsRefused(err)
			if !ok {
				return err // tried again
			}
			state, reason = ReviewNeedsYou, refusal.Reason
		}
	}
	_, err = s.store.db.NewRaw("UPDATE episode_source_reviews SET state = ?, reason = ?, updated_at = now() WHERE title_id = ?", state, reason, title).Exec(ctx)
	return err
}

// giveUpReview records that a title's job failed for good, so that the preview
// doesn't wait for it forever.
func (s *Service) giveUpReview(ctx context.Context, title uuid.UUID) error {
	_, err := s.store.db.NewRaw(`UPDATE episode_source_reviews SET state = ?, reason = ?, updated_at = now()
		WHERE title_id = ? AND state IN (?, ?)`, ReviewNeedsYou, "it failed several times; the log says why. Nothing was changed",
		title, ReviewWaiting, ReviewApplying).Exec(ctx)
	return err
}
