package library

import (
	"context"
	"encoding/json"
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
	Staged               bool
	SourceIssue          SourceIssue `json:",omitempty"`
	Root                 uuid.UUID   // its root folder
}

func (s *Store) Browse(ctx context.Context, lib, search, tracked, files string, offset int) ([]TitleSummary, error) {
	return s.BrowseSorted(ctx, lib, search, tracked, files, offset, "")
}

var ErrTitleSort = errors.New("unknown title sort")

// BrowseSorted applies ordering before pagination. Keys are selected from
// fixed SQL fragments. Missing dates sort last in either direction.
func (s *Store) BrowseSorted(ctx context.Context, lib, search, tracked, files string, offset int, sort string) ([]TitleSummary, error) {
	var dates bun.Safe
	date, order := bun.Safe("NULL::text"), bun.Safe("t.sort_name,t.id")
	switch sort {
	case "", "name":
	case "name-desc":
		order = "t.sort_name DESC,t.id"
	case "release", "release-asc":
		// FirstAired is the premiere for a series or the release for a movie.
		// Retain year-only precision when the primary provider has no cached date.
		date = `COALESCE(d.released,NULLIF(t.year,0)::text)`
		dates = `LEFT JOIN (
   SELECT DISTINCT ON (m.id) m.id,left(c.payload->>'FirstAired',10) AS released
   FROM matched m JOIN metadata_cache c ON c.provider=m.source_provider AND c.key=m.source_id
   AND c.resource=CASE WHEN m.source_provider='anilist' THEN 'media' WHEN m.source_provider='anidb' THEN 'anime' WHEN m.kind='movie' THEN 'movie'
     WHEN m.source_provider='tmdb' THEN 'tv' WHEN m.source_provider='tvdb' THEN 'series' END
   WHERE c.expires_at>now() AND c.payload->>'Source'=m.source_provider
   AND c.payload->>'SourceID'=m.source_id AND c.payload->>'Kind'=m.kind
   AND c.payload->>'FirstAired' ~ '^[1-9][0-9]{3}-[0-9]{2}-[0-9]{2}T'
   ORDER BY m.id,c.fetched_at DESC,c.language
 ) d ON d.id=t.id`
	case "episode", "episode-asc":
		date = `to_char(d.aired AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"')`
		dates = `LEFT JOIN (
   SELECT e.title_id,max(e.aired) AS aired FROM episodes e JOIN matched m ON m.id=e.title_id
   WHERE e.aired<=now() GROUP BY e.title_id
 ) d ON d.title_id=t.id`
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
	err := s.db.NewRaw(`WITH matched AS (
 SELECT t.id,t.name,t.sort_name,t.year,t.library,t.tracked,t.kind,t.source_provider,t.source_id,t.staged,t.root_folder_id,t.source_issue
 FROM titles t WHERE (?='' OR t.library=?) AND strpos(lower(t.name),lower(?))>0
 AND (?='' OR t.tracked::text=?)
 AND (?='' OR (?='source' AND t.source_issue<>'') OR (?='empty' AND NOT EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL))
 OR (?='missing' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL))
 OR (?='present' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL)))
)
SELECT ? AS sort_date,t.id,t.name,COALESCE(t.year,0) AS year,t.library,t.tracked,t.staged,t.source_issue,t.root_folder_id AS root,
 count(*) OVER () AS total,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL) AS files,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL) AS missing
 FROM matched t ?
 ORDER BY ? LIMIT 60 OFFSET ?`, lib, lib, search, tracked, tracked, files, files, files, files, files, date, dates, order, offset).Scan(ctx, &rows)
	return rows, err
}

type FileSummary struct {
	Quality     string
	Path        string
	Size        int64
	Missing     bool
	ProbeNeeded bool
	Probe       json.RawMessage // probe.Info; null while there is none for the file as it is
	ProbeError  string
	Episodes    json.RawMessage // IDs of the episodes that it holds
}

func (s *Store) BrowseFiles(ctx context.Context, id uuid.UUID) ([]FileSummary, error) {
	var rows []FileSummary
	err := s.db.NewRaw("SELECT path,size,COALESCE(parsed->>'quality','') AS quality,missing_since IS NOT NULL AS missing,probe_needed,CASE WHEN NOT probe_needed THEN probe END AS probe,probe_error,(SELECT COALESCE(jsonb_agg(ef.episode_id),'[]') FROM episode_files ef WHERE ef.file_id=media_files.id) AS episodes FROM media_files WHERE title_id=? ORDER BY path", id).Scan(ctx, &rows)
	return rows, err
}
