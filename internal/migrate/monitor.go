package migrate

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

type Episode struct {
	SeriesID, SeasonNumber, EpisodeNumber, TvdbID int
	Monitored                                     *bool
}

func (s Source) Episodes(ctx context.Context, key string, id int) ([]Episode, error) {
	if s.App != "sonarr" || id < 1 {
		return nil, errors.New("expected a Sonarr series ID")
	}
	var episodes []Episode
	if err := s.fetch(ctx, key, "api/v3/episode?seriesId="+strconv.Itoa(id), nil, &episodes); err != nil {
		return nil, err
	}
	if episodes == nil {
		return nil, errors.New("missing Sonarr episode list")
	}
	seen := map[[2]int]bool{}
	ids := map[int]bool{}
	for _, ep := range episodes {
		number := [2]int{ep.SeasonNumber, ep.EpisodeNumber}
		if ep.SeriesID != id || ep.Monitored == nil || seen[number] || ep.TvdbID > 0 && ids[ep.TvdbID] {
			return nil, errors.New("invalid or repeated Sonarr episode")
		}
		seen[number] = true
		ids[ep.TvdbID] = true
	}
	return episodes, nil
}

// Source numbering may differ from the provider's. Never transfer a flag
// between two different TVDB episodes solely because their numbers match.
func monitoring(ctx context.Context, store *library.Store, title library.Title, source []Episode, apply bool) error {
	episodes, err := store.Episodes(ctx, title.ID)
	if err != nil {
		return err
	}
	films, err := store.LinkedFilms(ctx, title.ID)
	if err != nil {
		return err
	}
	linked := map[uuid.UUID]bool{}
	for _, f := range films {
		linked[f.EpisodeID] = f.Linked
	}
	byID := map[string]library.Episode{}
	byNumber := map[[2]int]library.Episode{}
	for _, ep := range episodes {
		if title.EpisodeSource().Provider == metadata.TVDB && ep.SourceID != "" {
			byID[ep.SourceID] = ep
		}
		byNumber[[2]int{ep.Season, ep.Number}] = ep
	}
	changes := map[bool][]uuid.UUID{}
	matched := map[uuid.UUID]bool{}
	missed := 0
	for _, ep := range source {
		dst, ok := byNumber[[2]int{ep.SeasonNumber, ep.EpisodeNumber}]
		if title.EpisodeSource().Provider == metadata.TVDB && ep.TvdbID > 0 {
			dst, ok = byID[strconv.Itoa(ep.TvdbID)]
		}
		if !ok {
			missed++
			continue
		}
		// One source row can match by ID and another by number after renumbering.
		if matched[dst.ID] {
			return errors.New("multiple Sonarr episodes match the same library episode, review monitoring")
		}
		matched[dst.ID] = true
		if linked[dst.ID] {
			continue
		}
		if dst.Tracked != *ep.Monitored {
			changes[*ep.Monitored] = append(changes[*ep.Monitored], dst.ID)
		}
	}
	if !apply {
		if count := missed + len(changes[true]) + len(changes[false]); count > 0 {
			return fmt.Errorf("%d existing episodes differ from the source or could not be matched", count)
		}
		return nil
	}
	for _, on := range []bool{false, true} {
		if err := store.SetEpisodesTracked(ctx, title.ID, changes[on], on); err != nil {
			return err
		}
	}
	if missed > 0 {
		return fmt.Errorf("%d source episodes need monitoring review", missed)
	}
	return nil
}

// ReadMonitoring blocks new titles when the source flags are unavailable.
// Existing titles can still be rescanned without changing their monitoring.
func (s Source) ReadMonitoring(ctx context.Context, key string, e *Entry) {
	eps, err := s.Episodes(ctx, key, e.SourceID)
	if err != nil {
		e.episodeError = err.Error()
		return
	}
	e.Episodes = eps
}
