package serviceapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

type Request struct {
	TMDBID, TVDBID, QualityProfileID int
	RootFolderPath                   string
	Monitored                        *bool
	Seasons                          []struct {
		SeasonNumber int
		Monitored    bool
	}
	Tags       []int
	AddOptions struct{ SearchForMovie, SearchForMissingEpisodes bool }
}

func source(app string, n int) (metadata.Kind, metadata.ID) {
	if app == "sonarr" {
		return metadata.Series, metadata.ID{Provider: metadata.TVDB, Value: strconv.Itoa(n)}
	}
	return metadata.Movie, metadata.ID{Provider: metadata.TMDB, Value: strconv.Itoa(n)}
}

// Lookups use provider IDs only. Do not turn an arbitrary title string
// into an identity, and never reassign an existing title.
func (s Store) Lookup(ctx context.Context, app, term string, meta library.Metadata) (any, int) {
	prefix, raw, ok := strings.Cut(term, ":")
	n, err := strconv.Atoi(raw)
	kind, id := source(app, n)
	if !ok || err != nil || n < 1 || prefix != string(id.Provider) || id.Check() != nil {
		return nil, 400
	}
	var number int
	err = s.DB.SQL.QueryRowContext(ctx, `SELECT i.number FROM titles t JOIN service_ids i ON i.kind='titles' AND i.object_id=t.id
 JOIN metadata_ids m ON m.item_id=t.item_id WHERE m.kind=$1 AND m.provider=$2 AND m.provider_id=$3`, kind, id.Provider, id.Value).Scan(&number)
	if err == nil {
		row, err := s.Read(ctx, app, string(kind), number, true)
		if err != nil {
			return nil, 500
		}
		return []any{row}, 200
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, 500
	}
	provider, ok := meta.(interface {
		PreviewLinked(context.Context, metadata.Kind, metadata.ID) (metadata.Title, error)
	})
	if !ok {
		return nil, 503
	}
	t, err := provider.PreviewLinked(ctx, kind, id)
	if err != nil {
		slog.Warn("request metadata lookup failed", "app", app, "error", err)
		return nil, 502
	}
	row := map[string]any{"title": t.Name, "year": t.Year, "overview": t.Overview, prefix + "Id": n, "images": []any{}, "tags": []int{}}
	if kind == metadata.Series {
		seasons, _, err := meta.Episodes(ctx, id, "")
		if err != nil {
			slog.Warn("request metadata lookup failed", "app", app, "error", err)
			return nil, 502
		}
		list := []any{}
		for _, v := range seasons {
			list = append(list, map[string]any{"seasonNumber": v.Number, "monitored": false})
		}
		row["seasons"] = list
	}
	return []any{row}, 200
}

// Add accepts a new title under a registered root only. The requesting app
// cannot choose a title path, send a release or change an existing title.
// Assign the profile before activating tracking.
func (s Store) Add(ctx context.Context, app string, raw []byte, lib *library.Service) (any, int) {
	var in Request
	if json.Unmarshal(raw, &in) != nil {
		return nil, 400
	}
	if len(in.Tags) > 0 || in.AddOptions.SearchForMovie || in.AddOptions.SearchForMissingEpisodes {
		return nil, 422
	}
	n := in.TMDBID
	if app == "sonarr" {
		n = in.TVDBID
	}
	kind, id := source(app, n)
	if n < 1 || id.Check() != nil || in.RootFolderPath == "" {
		return nil, 400
	}
	roots, err := lib.Store().RootFolders(ctx)
	if err != nil {
		return nil, 500
	}
	var root library.RootFolder
	for _, r := range roots {
		if r.Path == in.RootFolderPath && r.Library.Kind() == kind {
			root = r
		}
	}
	if root.ID == uuid.Nil {
		return nil, 422
	}
	var pid uuid.UUID
	if in.QualityProfileID != 0 {
		if err := s.DB.SQL.QueryRowContext(ctx, "SELECT i.object_id FROM service_ids i JOIN quality_profiles p ON p.id=i.object_id WHERE i.kind='quality_profiles' AND i.number=$1 AND p.app=$2", in.QualityProfileID, app).Scan(&pid); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, 500
			}
			return nil, 422
		}
	}
	seasons := map[int]bool{}
	for _, v := range in.Seasons {
		if _, dup := seasons[v.SeasonNumber]; dup || v.SeasonNumber < 0 {
			return nil, 422
		}
		seasons[v.SeasonNumber] = v.Monitored
	}
	monitored := in.Monitored == nil || *in.Monitored
	var row json.RawMessage
	_, err = lib.AddRequested(ctx, root, id, monitored, seasons, func(ctx context.Context, tx bun.Tx, t library.Title) error {
		if pid != uuid.Nil {
			if _, e := tx.ExecContext(ctx, "INSERT INTO title_profiles(title_id,title_kind,app,profile_id) VALUES(?,?,?,?)", t.ID, t.Kind, app, pid); e != nil {
				return e
			}
		}
		var number int
		if e := tx.NewRaw("SELECT number FROM service_ids WHERE kind='titles' AND object_id=?", t.ID).Scan(ctx, &number); e != nil {
			return e
		}
		return tx.Tx.QueryRowContext(ctx, titles, kind, number, 0).Scan(&row)
	})
	if errors.Is(err, library.ErrFilmLinksPending) {
		var created map[string]json.RawMessage
		if json.Unmarshal(row, &created) == nil && created != nil {
			created["curatorWarning"], _ = json.Marshal(library.ErrFilmLinksPending.Error())
			return created, 201
		}
		return row, 201
	}
	if err != nil {
		if _, ok := library.IsRefused(err); ok {
			return nil, 409
		}
		if errors.Is(err, library.ErrRequestEpisodes) {
			slog.Warn("request metadata lookup failed", "app", app, "error", err)
			return nil, 502
		}
		slog.Error("could not create requested title", "app", app, "provider_id", n, "error", err)
		return nil, 500
	}
	return row, 201
}
