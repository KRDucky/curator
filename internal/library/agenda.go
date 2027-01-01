package library

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Airing is a scheduled episode of a tracked title. Linked films are managed
// in their movie library and have no separate episode to collect.
type Airing struct {
	ID                     uuid.UUID
	Name, Library, Episode string
	Season, Number         int
	Aired                  time.Time
	Present                bool
	Total                  int
}

const episodePresent = `EXISTS (SELECT 1 FROM episode_files ef
 JOIN media_files f ON f.id=ef.file_id WHERE ef.episode_id=e.id AND f.missing_since IS NULL)`

func (s *Store) PresentEpisodes(ctx context.Context, title uuid.UUID) (map[uuid.UUID]bool, error) {
	var ids []uuid.UUID
	err := s.db.NewRaw("SELECT e.id FROM episodes e WHERE e.title_id=? AND "+episodePresent, title).Scan(ctx, &ids)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func (s *Store) Agenda(ctx context.Context, now time.Time, lib, view string, offset int) ([]Airing, error) {
	var rows []Airing
	where, order := "e.aired>=? AND e.aired<?", "ASC"
	args := []any{lib, lib, now, now.Add(7 * 24 * time.Hour)}
	switch view {
	case "recent":
		args[2], args[3] = now.Add(-7*24*time.Hour), now
		order = "DESC"
	case "missing":
		where, order = "e.aired<? AND NOT "+episodePresent, "DESC"
		args = args[:3]
	}
	err := s.db.NewRaw(`SELECT t.id,t.name,t.library,e.name AS episode,e.season,e.number,e.aired,
 `+episodePresent+` AS present,count(*) OVER() AS total
 FROM episodes e JOIN titles t ON e.title_id=t.id
 WHERE t.tracked AND e.tracked AND NOT e.pending AND (?='' OR t.library=?)
 AND NOT EXISTS(SELECT 1 FROM linked_films l WHERE l.episode_id=e.id AND l.linked)
 AND `+where+` ORDER BY e.aired `+order+`,t.sort_name,t.id,e.season,e.number LIMIT 100 OFFSET ?`, append(args, offset)...).Scan(ctx, &rows)
	return rows, err
}

// Scheduled is one thing with a date: an episode, or a movie's release.
type Scheduled struct {
	ID            uuid.UUID
	Name, Library string
	// Episode, Season and Number are empty for a movie.
	Movie          bool
	Episode        string
	Season, Number int
	Aired          time.Time
	Present        bool
}

// MaxScheduled is the most a calendar lists at once.
const MaxScheduled = 2000

// Calendar lists what has a date from one time up to another, oldest first:
// what is tracked, and what is on disk even if it no longer is. lib "" is
// every library.
func (s *Store) Calendar(ctx context.Context, from, to time.Time, lib string) ([]Scheduled, error) {
	var rows []Scheduled
	err := s.db.NewRaw(`SELECT id,name,library,movie,episode,season,number,aired,present FROM (
 SELECT t.id,t.name,t.library,false AS movie,e.name AS episode,e.season,e.number,e.aired,p.present,t.sort_name
 FROM episodes e JOIN titles t ON t.id=e.title_id
 CROSS JOIN LATERAL (SELECT `+episodePresent+` AS present) p
 WHERE e.aired>=? AND e.aired<? AND NOT e.pending AND (t.tracked AND e.tracked OR p.present)
 AND NOT EXISTS(SELECT 1 FROM linked_films l WHERE l.episode_id=e.id AND l.linked)
 UNION ALL
 SELECT t.id,t.name,t.library,true,'',0,0,d.aired,p.present,t.sort_name
 FROM titles t
 CROSS JOIN LATERAL (SELECT EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL) AS present) p
 CROSS JOIN LATERAL (SELECT (left(c.payload->>'FirstAired',10)||'T00:00:00Z')::timestamptz AS aired FROM metadata_cache c
  WHERE c.provider=t.source_provider AND c.key=t.source_id AND c.expires_at>now()
  AND c.resource=CASE WHEN t.source_provider='anilist' THEN 'media' ELSE 'movie' END
  AND c.payload->>'Kind'='movie' AND c.payload->>'FirstAired' ~ '^[1-9][0-9]{3}-[0-9]{2}-[0-9]{2}T'
  ORDER BY c.fetched_at DESC,c.language LIMIT 1) d
 WHERE t.kind='movie' AND (t.tracked OR p.present) AND d.aired>=? AND d.aired<?
 ) x WHERE ?='' OR library=? ORDER BY aired,sort_name,id,season,number LIMIT ?`, from, to, from, to, lib, lib, MaxScheduled).Scan(ctx, &rows)
	return rows, err
}

// Undated is a tracked series that no calendar can show, because its
// provider lists no episodes with a date.
type Undated struct {
	ID            uuid.UUID
	Name, Library string
	Airing        bool // its provider says that more is to come
}

// Undated lists those series, the ones with more to come first.
func (s *Store) Undated(ctx context.Context, lib string) ([]Undated, error) {
	var rows []Undated
	err := s.db.NewRaw(`SELECT t.id,t.name,t.library,COALESCE(c.status IN ('airing','upcoming'),false) AS airing FROM titles t
 LEFT JOIN LATERAL (SELECT payload->>'Status' AS status FROM metadata_cache
  WHERE provider=t.source_provider AND key=t.source_id AND expires_at>now() AND payload->>'Kind'='series'
  AND resource=CASE t.source_provider WHEN 'anilist' THEN 'media' WHEN 'anidb' THEN 'anime' WHEN 'tmdb' THEN 'tv' ELSE 'series' END
  ORDER BY fetched_at DESC,language LIMIT 1) c ON true
 WHERE t.kind='series' AND t.tracked AND (?='' OR t.library=?)
 AND NOT EXISTS(SELECT 1 FROM episodes e WHERE e.title_id=t.id AND NOT e.pending AND e.aired IS NOT NULL)
 ORDER BY airing DESC,t.sort_name,t.id`, lib, lib).Scan(ctx, &rows)
	return rows, err
}
