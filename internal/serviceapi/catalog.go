package serviceapi

import (
	"context"
	"encoding/json"
	"errors"
)

var ErrNotFound = errors.New("record not found")
var ErrUnsupported = errors.New("unsupported resource")

// fileResource is shared by the file endpoints and nested movie/episode
// records. Keep the same numeric ID in all representations.
const fileResource = `jsonb_build_object('id',m.number,CASE WHEN t.kind='series' THEN 'seriesId' ELSE 'movieId' END,s.number,
'path',f.path,'relativePath',CASE WHEN starts_with(f.path,t.path||'/') THEN substr(f.path,length(t.path)+2) ELSE '' END,
'size',f.size,'dateAdded',f.added_at,'sceneName',f.release_name,'languages','[]'::jsonb,
'quality',jsonb_build_object('quality',jsonb_build_object('name',coalesce(nullif(f.parsed->>'quality',''),'Unknown'),
'resolution',coalesce(substring(f.parsed->>'quality' from '([0-9]{3,4})p')::int,0))))`
const fileTables = ` FROM media_files f JOIN titles t ON t.id=f.title_id
JOIN service_ids m ON m.kind='media_files' AND m.object_id=f.id
JOIN service_ids s ON s.kind='titles' AND s.object_id=t.id `
const titles = `SELECT jsonb_build_object('id',i.number,'title',t.name,'sortTitle',t.sort_name,'year',coalesce(t.year,0),'path',t.path,
'qualityProfileId',coalesce(q.number,0),'alternateTitles','[]'::jsonb,
'seriesType',CASE WHEN t.library='anime' THEN 'anime' ELSE 'standard' END,
'monitored',t.tracked,'added',t.added_at,'rootFolderPath',r.path,'tags','[]'::jsonb,'images','[]'::jsonb,
'tvdbId',coalesce(ids.tvdb,0),'tmdbId',coalesce(ids.tmdb,0),'imdbId',coalesce(ids.imdb,''),
'hasFile',mf.file IS NOT NULL) || CASE WHEN t.kind='movie' AND mf.file IS NOT NULL THEN jsonb_build_object('movieFile',mf.file) WHEN t.kind='series' THEN jsonb_build_object('seasons',coalesce((
 SELECT jsonb_agg(jsonb_build_object('seasonNumber',season,'monitored',tracked) ORDER BY season)
 FROM (SELECT season,bool_or(tracked) tracked FROM episodes WHERE title_id=t.id GROUP BY season) seasons),'[]'::jsonb))
 ELSE '{}'::jsonb END
FROM titles t JOIN service_ids i ON i.kind='titles' AND i.object_id=t.id JOIN root_folders r ON r.id=t.root_folder_id
LEFT JOIN title_profiles tp ON tp.title_id=t.id LEFT JOIN library_profiles lp ON lp.library=t.library
LEFT JOIN service_ids q ON q.kind='quality_profiles' AND q.object_id=coalesce(tp.profile_id,lp.profile_id)
LEFT JOIN LATERAL (SELECT ` + fileResource + ` AS file` + fileTables + ` WHERE f.title_id=i.object_id AND f.missing_since IS NULL ORDER BY f.added_at DESC,m.number LIMIT 1) mf ON true
LEFT JOIN LATERAL (SELECT max(provider_id::bigint) FILTER (WHERE provider='tmdb' AND provider_id ~ '^[0-9]{1,10}$') tmdb,
 max(provider_id::bigint) FILTER (WHERE provider='tvdb' AND provider_id ~ '^[0-9]{1,10}$') tvdb,
 max(provider_id) FILTER (WHERE provider='imdb') imdb FROM metadata_ids WHERE item_id=t.item_id) ids ON true
WHERE t.kind=$1 AND ($2=0 OR i.number=$2)
 AND ($3::bigint=0 OR CASE WHEN t.kind='series' THEN ids.tvdb ELSE ids.tmdb END=$3)
 ORDER BY i.number`
const episodes = `SELECT jsonb_build_object('id',i.number,'seriesId',s.number,'seasonNumber',e.season,'episodeNumber',e.number,
'title',e.name,'monitored',e.tracked,'airDateUtc',e.aired,'hasFile',link.file IS NOT NULL,'episodeFileId',coalesce(link.number,0)) || CASE WHEN link.file IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('episodeFile',link.file) END
FROM episodes e JOIN service_ids i ON i.kind='episodes' AND i.object_id=e.id
JOIN service_ids s ON s.kind='titles' AND s.object_id=e.title_id
LEFT JOIN LATERAL (SELECT m.number,` + fileResource + ` AS file` + fileTables + `
 JOIN episode_files ef ON ef.file_id=f.id WHERE ef.episode_id=e.id AND f.missing_since IS NULL ORDER BY f.added_at DESC,m.number LIMIT 1) link ON true
WHERE $1='series' AND (CASE WHEN $3::boolean THEN i.number ELSE s.number END)=$2 ORDER BY e.season,e.number`
const files = `SELECT ` + fileResource + fileTables + ` WHERE t.kind=$1 AND (CASE WHEN $3::boolean THEN m.number ELSE s.number END)=$2 AND f.missing_since IS NULL ORDER BY m.number`
const roots = `SELECT jsonb_build_object('id',i.number,'path',r.path) FROM root_folders r
 JOIN service_ids i ON i.kind='root_folders' AND i.object_id=r.id WHERE
 NOT r.staged AND (r.library IN ('tv','anime'))=($1='series') AND $2::int=0 ORDER BY i.number`
const profiles = `SELECT jsonb_build_object('id',i.number,'name',p.name) FROM quality_profiles p JOIN service_ids i ON i.kind='quality_profiles' AND i.object_id=p.id
 WHERE (p.app='sonarr')=($1='series') AND $2::int=0 ORDER BY i.number`

func (s Store) Read(ctx context.Context, app, path string, id int, single bool) (any, error) {
	return s.ReadFiltered(ctx, app, path, id, single, 0)
}

func (s Store) ReadFiltered(ctx context.Context, app, path string, id int, single bool, providerID int64) (any, error) {
	kind := "series"
	if app == "radarr" {
		kind = "movie"
	}
	var q string
	switch {
	case path == "system/status":
		return map[string]string{"appName": "Curator", "version": "4.0.4.0", "urlBase": "/" + app}, nil
	case path == "tag":
		return []string{}, nil
	case path == kind:
		q = titles
	case path == "rootfolder":
		q = roots
	case path == "qualityprofile":
		q = profiles
	case path == "episode" && kind == "series" && id > 0:
		q = episodes
	case id > 0 && (path == "episodefile" && kind == "series" || path == "moviefile" && kind == "movie"):
		q = files
	default:
		return nil, ErrUnsupported
	}
	args := []any{kind, id}
	if q == titles {
		args = append(args, providerID)
	}
	if q == files || q == episodes {
		args = append(args, single)
	}
	rows, err := s.DB.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if single {
		if len(out) == 0 {
			return nil, ErrNotFound
		}
		return out[0], nil
	}
	return out, nil
}
