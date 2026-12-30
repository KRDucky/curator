package library

import (
	"context"
	"github.com/google/uuid"
)

type TitleSummary struct {
	ID                   uuid.UUID
	Name, Library        string
	Year, Files, Missing int
	Tracked              bool
	Total                int
}

func (s *Store) Browse(ctx context.Context, lib, search, tracked, files string, offset int) ([]TitleSummary, error) {
	var rows []TitleSummary
	err := s.db.NewRaw(`SELECT t.id,t.name,COALESCE(t.year,0) AS year,t.library,t.tracked,
 count(*) OVER () AS total,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL) AS files,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL) AS missing
 FROM titles t WHERE (?='' OR t.library=?) AND strpos(lower(t.name),lower(?))>0
 AND (?='' OR t.tracked::text=?)
 AND (?='' OR (?='empty' AND NOT EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL))
 OR (?='missing' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL))
 OR (?='present' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL)))
 ORDER BY t.sort_name,t.id LIMIT 60 OFFSET ?`, lib, lib, search, tracked, tracked, files, files, files, files, offset).Scan(ctx, &rows)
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
