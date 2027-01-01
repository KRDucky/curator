package library

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

// SourceIssue is what's wrong with where a title gets its metadata from.
type SourceIssue string

const (
	IssueDropped  SourceIssue = "dropped"  // the provider no longer has the title
	IssueEpisodes SourceIssue = "episodes" // its episode list lost too much to be used
)

// queueRefreshes queues a refresh of every title.
func (s *Service) queueRefreshes(ctx context.Context) error {
	var titles []uuid.UUID
	if err := s.store.db.NewRaw("SELECT id FROM titles ORDER BY added_at, id").Scan(ctx, &titles); err != nil {
		return fmt.Errorf("list titles to refresh: %w", err)
	}
	for _, t := range titles {
		if err := jobs.EnqueueOnce(ctx, s.store.db, JobRefreshTitle, rescanTitlePayload{Title: t}); err != nil {
			return err
		}
	}
	return nil
}

// refreshTitle brings a title up to date, and says on the title when its
// provider dropped it or its episodes. That never removes an episode or
// changes the source: the user picks another one through the preview.
func (s *Service) refreshTitle(ctx context.Context, id uuid.UUID) error {
	t, err := s.store.Title(ctx, id)
	if err != nil {
		return err
	}
	issue, warning, err := s.refreshed(ctx, t)
	if err != nil {
		return err
	}
	if issue != t.SourceIssue || warning != t.SourceWarning {
		// Only if the source is still the one that was asked.
		res, err := s.store.db.NewRaw(`UPDATE titles SET source_issue = ?, source_warning = ?, updated_at = now()
			WHERE id = ? AND (source_provider, source_id, episode_provider, episode_id) = (?, ?, ?, ?)`,
			string(issue), warning, t.ID, string(t.SourceProvider), t.SourceID, string(t.EpisodeProvider), t.EpisodeID).Exec(ctx)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 && warning != "" {
			s.log.Warn("a title's metadata source needs attention", "title", t.Name, "reason", warning)
		}
	}
	return nil
}

func (s *Service) refreshed(ctx context.Context, t Title) (SourceIssue, string, error) {
	_, m, getErr := s.details(ctx, t, t.Source())
	var seasons []metadata.Season
	var listErr error
	if t.Kind == metadata.Series && listsEpisodes(t.EpisodeSource().Provider) {
		seasons, _, listErr = s.meta.Episodes(ctx, t.EpisodeSource(), t.Ordering)
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if getErr == nil {
		if err := s.store.UpdateTitleInfo(ctx, t, m); err != nil {
			return "", "", err
		}
	}
	// A provider that has dropped the title is noticed when it's asked, just
	// now or by the metadata service's own refresh. A copy of its answer may
	// still be there, so that alone is no failure.
	if issue, warning, err := s.dropped(ctx, t.Kind, t.Source(), t.EpisodeSource()); err != nil || issue != "" {
		return issue, warning, err
	}
	if getErr != nil {
		if _, ok := IsRefused(getErr); !ok {
			return "", "", getErr
		}
		// AniDB is off, or its answer isn't here yet. Another provider's
		// episodes don't wait for that.
		if !listsEpisodes(t.EpisodeSource().Provider) {
			return t.SourceIssue, t.SourceWarning, nil
		}
	}
	if t.Kind != metadata.Series || entrySource(t.EpisodeSource().Provider) {
		return "", "", nil // the jobs for AniList and AniDB bring the episodes
	}
	name := t.EpisodeSource().Provider.Name()
	if errors.Is(listErr, provider.ErrNotFound) {
		return IssueEpisodes, name + " no longer has this title's episode list. Nothing was removed.", nil
	}
	if listErr != nil {
		return "", "", listErr
	}
	have, err := s.store.Episodes(ctx, t.ID)
	if err != nil {
		return "", "", err
	}
	if why := lostEpisodes(have, flatten(seasons), s.now()); why != "" {
		return IssueEpisodes, fmt.Sprintf("%s %s. The list wasn't used, so nothing was removed.", name, why), nil
	}
	return "", "", s.takeList(ctx, t, seasons)
}

// dropped says which of a title's sources no longer has it, if one doesn't.
func (s *Service) dropped(ctx context.Context, kind metadata.Kind, sources ...metadata.ID) (SourceIssue, string, error) {
	meta := metadata.NewStore(s.store.pool)
	for _, id := range sources {
		why, err := meta.DroppedReason(ctx, kind, id)
		if err != nil {
			return "", "", err
		}
		if why != "" {
			s.log.Info("a title's provider dropped it", "source", id.String(), "reason", why)
			return IssueDropped, id.Provider.Name() + " no longer has this title. Nothing was removed; choose another source for it.", nil
		}
	}
	return "", "", nil
}

// takeList puts a list in place, and has sidecars written if that changed
// anything. It refuses if the title has another source by now.
func (s *Service) takeList(ctx context.Context, t Title, seasons []metadata.Season) error {
	var res SyncResult
	err := s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var now Title
		if err := tx.NewSelect().Model(&now).Where("id = ?", t.ID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if now.EpisodeSource() != t.EpisodeSource() || now.Ordering != t.Ordering {
			return refuse("the title's metadata source changed meanwhile")
		}
		var err error
		res, err = syncEpisodes(ctx, tx, now, seasons, "", s.now())
		return err
	})
	if err != nil {
		return err
	}
	_, err = s.findFilms(ctx, t, seasons)
	// The list is in place whatever became of the films, and a retry would find
	// nothing new in it.
	if res.Added+res.Updated+res.Filled+res.Removed > 0 {
		var notes []string
		s.queueAutomaticNFO(ctx, t, &notes)
	}
	return err
}

// AcceptEpisodeList uses a list that was held back because it lost episodes.
func (s *Service) AcceptEpisodeList(ctx context.Context, id uuid.UUID) error {
	t, err := s.store.Title(ctx, id)
	if err != nil {
		return err
	}
	if t.SourceIssue != IssueEpisodes {
		return refuse("there's no episode list waiting for this title; reopen it")
	}
	seasons, _, err := s.meta.Episodes(ctx, t.EpisodeSource(), t.Ordering)
	if err != nil {
		return err
	}
	if len(flatten(seasons)) == 0 {
		return refuse(fmt.Sprintf("%s lists no episodes at all; choose another source instead", t.EpisodeSource().Provider.Name()))
	}
	if err := s.takeList(ctx, t, seasons); err != nil {
		return err
	}
	return s.settled(ctx, t)
}

// settled clears the warning t has, unless there's a newer one or another
// source.
func (s *Service) settled(ctx context.Context, t Title) error {
	_, err := s.store.db.NewRaw(`UPDATE titles SET source_issue = '', source_warning = '', updated_at = now()
		WHERE id = ? AND (source_provider, source_id, episode_provider, episode_id, source_issue, source_warning) = (?, ?, ?, ?, ?, ?)`,
		t.ID, string(t.SourceProvider), t.SourceID, string(t.EpisodeProvider), t.EpisodeID, string(t.SourceIssue), t.SourceWarning).Exec(ctx)
	return err
}

// lostEpisodes says what a new list lost of the aired episodes a title has, if
// that's too much for a correction: a whole season, or more than half. One
// that only moved to another number isn't lost. An empty list loses every
// episode, aired or not.
func lostEpisodes(have []Episode, in []metadata.Episode, now time.Time) string {
	byID, slots := map[string]bool{}, map[[2]int]bool{}
	for _, e := range in {
		byID[e.SourceID], slots[[2]int{e.Season, e.Number}] = true, true
	}
	all, left, listed := 0, 0, false
	was, still := map[int]int{}, map[int]int{}
	for _, e := range have {
		if e.Pending || e.Note != "" {
			continue
		}
		listed = true
		if e.Season == 0 || e.Aired.IsZero() || e.Aired.After(now) {
			continue
		}
		all++
		was[e.Season]++
		if byID[e.SourceID] || slots[[2]int{e.Season, e.Number}] {
			left++
			still[e.Season]++
		}
	}
	switch {
	case listed && len(in) == 0:
		return "lists no episodes for this title any more"
	case left == all:
		return ""
	case left*2 < all:
		return fmt.Sprintf("now lists only %d of this title's %d aired episodes", left, all)
	}
	gone := 0
	for season := range was {
		if still[season] == 0 && (gone == 0 || season < gone) {
			gone = season
		}
	}
	if gone > 0 {
		return fmt.Sprintf("no longer lists season %d of this title", gone)
	}
	return ""
}
