package library

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// ShelfFacts is what the shelf shows of a title beside its name. It comes
// only from what is stored and cached; no provider is asked.
type ShelfFacts struct {
	ID       uuid.UUID
	Poster   string // the user's choice, or the first that a linked provider lists
	Overview string
	Status   string
	Network  string // or the studio
	Runtime  int
	Genres   json.RawMessage
	Seasons  int   // specials don't count here or below
	Aired    int   // aired episodes that are tracked or on disk
	Have     int   // of those, the ones on disk
	Size     int64 // of the files that are there
	Video    json.RawMessage
}

// Shelf gives the facts of each title. The title's own source goes before
// the other providers that are linked to it.
func (s *Store) Shelf(ctx context.Context, ids []uuid.UUID) ([]ShelfFacts, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []ShelfFacts
	err := s.db.NewRaw(`WITH cached AS (
   SELECT t.id,c.payload,row_number() OVER (PARTITION BY t.id
     ORDER BY m.provider=t.source_provider AND m.provider_id=t.source_id DESC,m.provider,c.fetched_at DESC,c.language) AS place
   FROM titles t JOIN metadata_ids m ON m.item_id=t.item_id JOIN metadata_cache c ON c.provider=m.provider AND c.key=m.provider_id
   WHERE t.id IN (?) AND c.expires_at>now() AND c.resource=CASE
     WHEN m.provider='anilist' THEN 'media' WHEN m.provider='anidb' THEN 'anime' WHEN m.kind='movie' THEN 'movie'
     WHEN m.provider='tmdb' THEN 'tv' WHEN m.provider='tvdb' THEN 'series' END
   AND c.payload->>'Source'=m.provider AND c.payload->>'SourceID'=m.provider_id AND c.payload->>'Kind'=t.kind
 )
 SELECT t.id,COALESCE(NULLIF(chosen.value#>>'{}',''),listed.url,'') AS poster,
 COALESCE(facts.payload->>'Overview','') AS overview,COALESCE(facts.payload->>'Status','') AS status,
 COALESCE(facts.payload->'Networks'->>0,facts.payload->'Studios'->>0,'') AS network,
 COALESCE((facts.payload->>'Runtime')::int,0) AS runtime,facts.payload->'Genres' AS genres,
 COALESCE(ep.seasons,0) AS seasons,COALESCE(ep.aired,0) AS aired,COALESCE(ep.have,0) AS have,
 COALESCE(held.size,0) AS size,held.video
 FROM titles t
 LEFT JOIN settings chosen ON chosen.key='art.'||t.id||'.poster'
 LEFT JOIN cached facts ON facts.id=t.id AND facts.place=1
 LEFT JOIN LATERAL (
   SELECT art.value->>'URL' AS url FROM cached
   CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(cached.payload->'Artwork')='array' THEN cached.payload->'Artwork' ELSE '[]' END) WITH ORDINALITY AS art(value,n)
   WHERE cached.id=t.id AND art.value->>'Type'='poster' ORDER BY cached.place,art.n LIMIT 1
 ) listed ON true
 LEFT JOIN LATERAL (
   SELECT count(DISTINCT e.season) AS seasons,count(*) FILTER (WHERE present OR (tracked AND aired<=now())) AS aired,count(*) FILTER (WHERE present) AS have
   FROM (SELECT e.season,e.tracked,e.aired,`+episodePresent+` AS present FROM episodes e WHERE e.title_id=t.id AND e.season>0) e
 ) ep ON true
 LEFT JOIN LATERAL (
   SELECT sum(f.size) AS size,mode() WITHIN GROUP (ORDER BY jsonb_build_object('codec',v->'codec','width',v->'width','height',v->'height','bitDepth',v->'bitDepth','hdr',v->'hdr')) FILTER (WHERE jsonb_typeof(v)='object') AS video
   FROM (SELECT size,CASE WHEN NOT probe_needed THEN probe->'video' END AS v FROM media_files WHERE title_id=t.id AND missing_since IS NULL) f
 ) held ON true
 WHERE t.id IN (?)`, bun.List(ids), bun.List(ids)).Scan(ctx, &rows)
	return rows, err
}

// Letter is where the titles with one first letter begin.
type Letter struct {
	Letter string
	Offset int
}

// Letters indexes the shelf in name order, with the filters of Browse.
// Everything that doesn't begin with A to Z is under "#".
func (s *Store) Letters(ctx context.Context, lib, search, tracked, files string) ([]Letter, error) {
	var rows []Letter
	err := s.db.NewRaw(`SELECT letter,min(n)-1 AS "offset" FROM (
   SELECT CASE WHEN upper(left(t.sort_name,1)) ~ '^[A-Z]$' THEN upper(left(t.sort_name,1)) ELSE '#' END AS letter,
   row_number() OVER (ORDER BY t.sort_name,t.id) AS n
   FROM titles t WHERE (?='' OR t.library=?) AND strpos(lower(t.name),lower(?))>0 AND (?='' OR t.tracked::text=?)
   AND (?='' OR (?='source' AND t.source_issue<>'') OR (?='empty' AND NOT EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL))
   OR (?='missing' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL))
   OR (?='present' AND EXISTS(SELECT 1 FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL)))
 ) x GROUP BY letter ORDER BY 2`, lib, lib, search, tracked, tracked, files, files, files, files, files).Scan(ctx, &rows)
	return rows, err
}
