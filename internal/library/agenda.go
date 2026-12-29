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
