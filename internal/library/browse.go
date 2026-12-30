package library

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

type TitleSummary struct {
	ID                   uuid.UUID
	Name, Library        string
	SortDate             string `json:",omitempty"`
	Year, Files, Missing int
	Tracked              bool
	Total                int
}

func (s *Store) Browse(ctx context.Context, lib, search, tracked, files string, offset int) ([]TitleSummary, error) {
	return s.BrowseSorted(ctx, lib, search, tracked, files, offset, "")
}

var ErrTitleSort = errors.New("unknown title sort")

// BrowseSorted applies ordering before pagination. Keys are selected from
// fixed SQL fragments. Missing dates sort last in either direction.
func (s *Store) BrowseSorted(ctx context.Context, lib, search, tracked, files string, offset int, sort string) ([]TitleSummary, error) {
	date, order := bun.Safe("NULL::text"), bun.Safe("t.sort_name,t.id")
	switch sort {
	case "", "name":
	case "name-desc":
		order = "t.sort_name DESC,t.id"
	case "release", "release-asc":
		// FirstAired is the premiere for a series or the release for a movie.
		// Retain year-only precision when the primary provider has no cached date.
		date = `COALESCE((SELECT left(c.payload->>'FirstAired',10) FROM metadata_cache c
  WHERE c.provider=t.source_provider AND c.key=t.source_id AND c.expires_at>now()
  AND c.resource=CASE WHEN t.source_provider='anilist' THEN 'media' WHEN t.kind='movie' THEN 'movie'
    WHEN t.source_provider='tmdb' THEN 'tv' WHEN t.source_provider='tvdb' THEN 'series' END
  AND c.payload->>'Source'=t.source_provider AND c.payload->>'SourceID'=t.source_id AND c.payload->>'Kind'=t.kind
  AND c.payload->>'FirstAired' ~ '^[1-9][0-9]{3}-[0-9]{2}-[0-9]{2}T'
  ORDER BY c.fetched_at DESC,c.language LIMIT 1),NULLIF(t.year,0)::text)`
	case "episode", "episode-asc":
		date = `(SELECT to_char(max(e.aired) AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"') FROM episodes e WHERE e.title_id=t.id AND e.aired<=now())`
	default:
		return nil, ErrTitleSort
	}
	if sort == "release" || sort == "episode" {
		order = "sort_date DESC NULLS LAST,t.sort_name,t.id"
	}
	if sort == "release-asc" || sort == "episode-asc" {
		order = "sort_date ASC NULLS LAST,t.sort_name,t.id"
	}
	var rows []TitleSummary
	err := s.db.NewRaw(`SELECT ? AS sort_date,t.id,t.name,COALESCE(t.year,0) AS year,t.library,t.tracked,
 count(*) OVER () AS total,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL) AS files,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL) AS missing
 FROM titles t WHERE (?='' OR t.library=?) AND strpos(lower(t.name),lower(?))>0
 AND (?='' OR t.tracked::text=?)
 AND (?='' OR (?='empty' AND NOT EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL))
 OR (?='missing' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL))
 OR (?='present' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL)))
 ORDER BY ? LIMIT 60 OFFSET ?`, date, lib, lib, search, tracked, tracked, files, files, files, files, order, offset).Scan(ctx, &rows)
	return rows, err
}

type FileSummary struct {
	Quality     string
	ProbeNeeded bool
	Path        string
	Size        int64
	Missing     bool
}

func (s *Store) BrowseFiles(ctx context.Context, id uuid.UUID) ([]FileSummary, error) {
	var rows []FileSummary
	err := s.db.NewRaw("SELECT path,size,probe_needed,COALESCE(parsed->>'quality','') AS quality,missing_since IS NOT NULL AS missing FROM media_files WHERE title_id=? ORDER BY path", id).Scan(ctx, &rows)
	return rows, err
}
