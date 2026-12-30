package connections

import (
	"context"
	"encoding/json"

	"github.com/KRDucky/curator/internal/library"
	"github.com/google/uuid"
)

// Capture the recorded import now. A delayed notification must not pick up a
// later upgrade, or include credentials, the original feed URL or client URL.
func webhook(ctx context.Context, q queryer, t library.Title, download uuid.UUID) (json.RawMessage, error) {
	var payload []byte
	err := q.QueryRowContext(ctx, `
 WITH files AS (
 SELECT f.id,f.episodes,jsonb_array_length(f.replaces)>0 AS upgrade,
 jsonb_build_object('id',n.number,'relativePath',substr(f.root||'/'||f.target,length(t.path)+2),'path',f.root||'/'||f.target,'size',f.size,
 'sceneName',d.release_name,'quality',coalesce(f.parsed->>'quality','Unknown')) AS detail
 FROM import_files f JOIN downloads d ON d.id=f.download_id
 JOIN titles t ON t.id=d.title_id
 LEFT JOIN media_files m ON m.title_id=t.id AND m.path=f.root||'/'||f.target
 LEFT JOIN service_ids n ON n.kind='media_files' AND n.object_id=m.id
 WHERE f.download_id=$1 AND d.title_id=$2 AND f.kind='video' AND f.state='recorded'
 ), info AS (
 SELECT jsonb_build_object('id',n.number,'title',t.name,'folderPath',t.path,'path',t.path,'year',coalesce(t.year,0),
 'tvdbId',coalesce((SELECT provider_id::bigint FROM metadata_ids WHERE item_id=t.item_id AND provider='tvdb' AND provider_id ~ '^[0-9]{1,10}$' ORDER BY provider_id LIMIT 1),0),
 'tmdbId',coalesce((SELECT provider_id::bigint FROM metadata_ids WHERE item_id=t.item_id AND provider='tmdb' AND provider_id ~ '^[0-9]{1,10}$' ORDER BY provider_id LIMIT 1),0),
 'imdbId',coalesce((SELECT provider_id FROM metadata_ids WHERE item_id=t.item_id AND provider='imdb' ORDER BY provider_id LIMIT 1),'')) AS title,t.kind
 FROM titles t LEFT JOIN service_ids n ON n.kind='titles' AND n.object_id=t.id WHERE t.id=$2)
 SELECT jsonb_build_object('eventType','Download','instanceName','Curator','downloadId',d.item_id,
 'release',jsonb_build_object('releaseTitle',d.release_name),'downloadClient',d.client,'releaseTitle',d.release_name,'isUpgrade',EXISTS(SELECT FROM files WHERE upgrade))
 || CASE WHEN info.kind='movie' THEN jsonb_build_object('movie',info.title,'movieFile',(SELECT detail FROM files ORDER BY id LIMIT 1))
 ELSE jsonb_build_object('series',info.title,'episodeFile',(SELECT detail FROM files ORDER BY id LIMIT 1),
 'episodeFiles',(SELECT jsonb_agg(detail ORDER BY id) FROM files),
 'episodes',(SELECT jsonb_agg(jsonb_build_object('id',n.number,'seasonNumber',e.season,'episodeNumber',e.number,'title',e.name) ORDER BY e.season,e.number)
 FROM episodes e JOIN service_ids n ON n.kind='episodes' AND n.object_id=e.id
 WHERE e.title_id=$2 AND EXISTS(SELECT FROM files WHERE files.episodes ? e.id::text))) END
 FROM downloads d CROSS JOIN info WHERE d.id=$1 AND d.title_id=$2 AND EXISTS(SELECT FROM files)`, download, t.ID).Scan(&payload)
	return payload, err
}
