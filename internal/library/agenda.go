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
	ScheduleOnly           bool `json:",omitempty"`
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

// Agenda keeps the original endpoint contract for older callers.
func (s *Store) Agenda(ctx context.Context, now time.Time, lib, view string, offset int) ([]Airing, error) {
	return s.Calendar(ctx, now, lib, view, offset)
}

// Calendar combines tracked episodes and schedule-only notices before counting
// and paging. A broadcast notice never implies that a file is missing.
func (s *Store) Calendar(ctx context.Context, now time.Time, lib, view string, offset int) ([]Airing, error) {
	var rows []Airing
	where, order := "e.aired>=? AND e.aired<?", "ASC"
	until := now.Add(7 * 24 * time.Hour)
	args := []any{lib, lib, now, until}
	switch view {
	case "recent":
		args[2], args[3] = now.Add(-7*24*time.Hour), now
		order = "DESC"
	case "missing":
		where, order = "e.aired<? AND NOT "+episodePresent, "DESC"
		args = args[:3]
	}
	query := `SELECT t.id,t.name,t.library,t.sort_name,e.name AS episode,e.season,e.number,e.aired,
 ` + episodePresent + ` AS present,false AS schedule_only
 FROM episodes e JOIN titles t ON e.title_id=t.id
 WHERE t.tracked AND e.tracked AND NOT e.pending AND (?='' OR t.library=?)
 AND NOT EXISTS(SELECT 1 FROM linked_films l WHERE l.episode_id=e.id AND l.linked)
 AND ` + where
	if view == "upcoming" && (lib == "" || lib == "anime") {
		enabled, err := s.schedulesEnabled(ctx)
		if err != nil {
			return nil, err
		}
		if enabled {
			query += ` UNION ALL
 SELECT DISTINCT t.id,t.name,t.library,t.sort_name,'',0,a.episode,to_timestamp(a."airingAt"),false,true
 FROM (` + airingTitles + `) t JOIN ` + airingCache + `
 CROSS JOIN LATERAL jsonb_to_recordset(c.payload) AS a("mediaId" bigint,episode integer,"airingAt" bigint)
 WHERE c.expires_at>? AND a."mediaId"::text=t.provider_id AND a.episode>0
 AND to_timestamp(a."airingAt")>=? AND to_timestamp(a."airingAt")<?`
			args = append(args, now, now, until)
		}
	}
	err := s.db.NewRaw(`SELECT id,name,library,episode,season,number,aired,present,schedule_only,count(*) OVER() AS total
 FROM (`+query+`) notices ORDER BY aired `+order+`,sort_name,id,season,number LIMIT 100 OFFSET ?`, append(args, offset)...).Scan(ctx, &rows)
	return rows, err
}
