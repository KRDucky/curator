package library

import (
	"context"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/uptrace/bun"
)

// EpisodeRecovery either fills an empty listing from the selected source or
// offers a source-change preview. A provider's episode count is never used to
// infer season boundaries, air dates, numbering or file associations.
type EpisodeRecovery struct {
	Count   int
	Preview *SourcePlan
	Notes   []string
}

func (s *Service) RecoverEpisodes(ctx context.Context, t Title) (EpisodeRecovery, error) {
	var out EpisodeRecovery
	if t.Kind != metadata.Series {
		return out, refuse("Only series have episodes.")
	}
	have, err := s.store.Episodes(ctx, t.ID)
	if err != nil {
		return out, err
	}
	// AniList's count is only a stopgap, so a fuller list can still be looked for.
	if slices.ContainsFunc(have, func(e Episode) bool { return !e.Pending && !e.counted() }) {
		return out, refuse("The episode list has changed. Reopen the title.")
	}
	if listsEpisodes(t.EpisodeSource().Provider) {
		seasons, stale, err := s.meta.Episodes(ctx, t.EpisodeSource(), t.Ordering)
		if err == nil && len(flatten(seasons)) > 0 {
			if stale != "" {
				out.Notes = append(out.Notes, "Using the cached episode list.")
			}
			// Fetch before locking. Recheck source, tracking state and listing while
			// holding the title row, then let the normal sync preserve pending files.
			err = s.store.HoldFiles(ctx, t.ID, func(ctx context.Context) error {
				return s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
					var now Title
					if err := tx.NewSelect().Model(&now).Where("id=?", t.ID).For("UPDATE").Scan(ctx); err != nil {
						return err
					}
					listed, err := tx.NewSelect().Table("episodes").Where("title_id=? AND NOT pending", t.ID).Exists(ctx)
					if err != nil {
						return err
					}
					if listed || now.EpisodeSource() != t.EpisodeSource() || now.Ordering != t.Ordering || now.ItemID != t.ItemID {
						return refuse("The title changed. Reopen it before retrying.")
					}
					_, err = syncEpisodes(ctx, tx, now, seasons, "", s.now())
					return err
				})
			})
			if err != nil {
				return EpisodeRecovery{}, err
			}
			out.Count = len(flatten(seasons))
			s.queueAutomaticNFO(ctx, t, &out.Notes)
			more, filmErr := s.findFilms(ctx, t, seasons)
			out.Notes = append(out.Notes, more...)
			if filmErr != nil {
				out.Notes = append(out.Notes, "Episodes were saved, but related films could not be checked.")
			}
			return out, nil
		}
		out.Notes = append(out.Notes, t.EpisodeSource().Provider.Name()+" did not return a usable episode list.")
	}
	if entrySource(t.EpisodeSource().Provider) {
		n, note, err := s.syncAniListOrLater(ctx, t, false)
		if err != nil {
			return out, err
		}
		out.Notes = append(out.Notes, note)
		if n > 0 {
			out.Count = n
			return out, nil
		}
	}
	// Refresh the selected ID's mapping, including anime lists that may have
	// arrived after adoption. Never search by name or use a different item.
	item, _, err := s.details(ctx, t, t.Source())
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.Notes = append(out.Notes, "Could not refresh the title’s provider links from "+t.SourceProvider.Name()+". The links stored before were used.")
		if s.items == nil {
			return out, nil
		}
		if item, err = s.items.Get(ctx, t.ItemID); err != nil {
			return out, err
		}
	}
	if item.ID != t.ItemID || !item.Has(t.Source()) {
		return out, refuse("The provider links changed. Reopen the title and check its metadata source.")
	}
	lookup, err := s.newLookup(ctx, t.Library)
	if err != nil {
		return out, err
	}
	for _, provider := range lookup.prio {
		if provider == t.EpisodeSource().Provider || !listsEpisodes(provider) {
			continue
		}
		value, ok := item.Get(provider)
		if !ok {
			continue
		}
		id := metadata.ID{Provider: provider, Value: value}
		// PreviewSource resolves the alternative ID, checks the same item and
		// corroborates one-to-one providers again before exposing a plan.
		// Only the episodes change, so the title and its folder stay as they are.
		plan, err := s.PreviewEpisodeSource(ctx, t.ID, id, "")
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			out.Notes = append(out.Notes, provider.Name()+" could not prepare a safe source change. Check provider access and the title folder.")
			continue
		}
		out.Preview = &plan
		out.Count = len(plan.incoming)
		return out, nil
	}
	if entrySource(t.EpisodeSource().Provider) {
		n, note, err := s.syncAniListOrLater(ctx, t, true)
		if err != nil {
			return out, err
		}
		if n > 0 {
			// The fallback may repeat the initial AniDB explanation.
			if len(out.Notes) > 0 && strings.Contains(note, out.Notes[0]) {
				out.Notes = out.Notes[1:]
			}
			out.Notes = append(out.Notes, note)
			if !slices.ContainsFunc(have, Episode.counted) { // else they were there already
				out.Count = n
			}
			return out, nil
		}
	}
	out.Notes = append(out.Notes, "No usable linked episode listing. Check TVDB or TMDB access, library provider order and the title’s linked IDs.")
	return out, nil
}
