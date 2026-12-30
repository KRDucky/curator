package library

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
)

// ErrFilmLinksPending means creation committed but supplemental links need a refresh.
// The caller must return the created title with a warning, never retry creation.
var ErrFilmLinksPending = errors.New("title added, but film links need a metadata refresh")

var ErrRequestEpisodes = errors.New("requested series episode list unavailable")

// AddRequested fetches the provider data before opening a transaction.
// Profile assignment, episode selection and the service response must all
// succeed before the title is visible to the scheduler.
func (s *Service) AddRequested(ctx context.Context, root RootFolder, id metadata.ID, monitored bool, selected map[int]bool, finish func(context.Context, bun.Tx, Title) error) (Title, error) {
	item, m, err := s.meta.Get(ctx, root.Library.Kind(), id)
	if err != nil {
		return Title{}, errors.Join(ErrRequestEpisodes, err)
	}
	var seasons []metadata.Season
	if root.Library.Kind() == metadata.Series {
		seasons, _, err = s.meta.Episodes(ctx, id, "")
		if err != nil {
			return Title{}, errors.Join(ErrRequestEpisodes, err)
		}
	}
	mode := TrackNone
	if monitored {
		mode = TrackAll
	}
	n := NewTitle{Library: root.Library, Item: item, Source: id, Name: m.Name, Year: m.Year, Path: filepath.Join(root.Path, TitleFolder(m.Name, m.Year)), Track: mode}
	t, err := s.store.addTitle(ctx, n, func(ctx context.Context, tx bun.Tx, t Title) error {
		if t.RootFolderID != root.ID {
			return refuse("library root changed during request")
		}
		if t.Kind == metadata.Series {
			if len(selected) > 0 {
				raw, err := json.Marshal(selected)
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "INSERT INTO requested_seasons(title_id,seasons) VALUES(?,?::jsonb)", t.ID, string(raw)); err != nil {
					return err
				}
			}
			if _, err := syncEpisodes(ctx, tx, t, seasons, mode, s.now()); err != nil {
				return err
			}
		}
		return finish(ctx, tx, t)
	})
	if err != nil || t.Kind != metadata.Series {
		return t, err
	}
	notes, e := s.findFilms(ctx, t, seasons)
	if e == nil && len(notes) > 0 {
		// Individual resolution failures can contain provider URLs. Surface
		// the count without leaking those details to logs or service clients.
		s.log.Warn("could not resolve film identifiers", "title", t.ID, "unresolved", len(notes))
		return t, ErrFilmLinksPending
	}
	if e != nil {
		reason := "failed to read or persist episode links"
		var pg *pgconn.PgError
		switch {
		case errors.As(e, &pg):
			reason = "database SQLSTATE " + pg.Code + " " + pg.Routine + " " + pg.ConstraintName
		case errors.Is(e, context.Canceled):
			reason = "request cancelled"
		case errors.Is(e, context.DeadlineExceeded):
			reason = "request timed out"
		}
		s.log.Warn("film links pending refresh", "title", t.ID, "reason", reason)
		return t, ErrFilmLinksPending
	}
	return t, nil
}
