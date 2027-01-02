#!/usr/bin/env bash
# Real Bazarr client in an isolated network with synthetic media records.
set -eu
: "${TMPDIR:?Choose a scratch directory}"
base=$(mktemp -d "$TMPDIR/arr.XXXXXXXX")
# Without its client name Curator never contacts AniDB; tests mustn't.
CGO_ENABLED=0 go build -ldflags '-X github.com/KRDucky/curator/internal/metadata/anidb.Client= -X github.com/KRDucky/curator/internal/metadata/anidb.apiURL=http://127.0.0.1:1 -X github.com/KRDucky/curator/internal/metadata/anidb.titlesURL=http://127.0.0.1:1' -o "$base/curator" ./cmd/curator
network=curator-test-arr-$$
docker --context default network create --internal --label curator-test=1 "$network"
cleanup() {
 for id in ${app:-} ${pg:-}; do docker --context default stop "$id"; done
 docker --context default network rm "$network"
}
trap cleanup EXIT
args=(--rm --network "$network" --label curator-test=1)
pg=$(docker --context default run "${args[@]}" -d --network-alias db -e POSTGRES_PASSWORD=test postgres:18-trixie)
for i in {1..50};do if docker --context default exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null;then break;fi;sleep 1;done
app=$(docker --context default run "${args[@]}" -d --network-alias curator --tmpfs /config -v "$base/curator:/curator:ro" -e CURATOR_BIND=0.0.0.0 -e DATABASE_URL=postgres://postgres:test@db/postgres?sslmode=disable debian:trixie-slim /curator)
for i in {1..40};do if docker --context default exec "$app" /curator -healthcheck >/dev/null 2>&1;then break;fi;sleep 1;done
psql_test(){ docker --context default exec -i "$pg" psql -U postgres -v ON_ERROR_STOP=1 -v root=/movies; }
psql_test <web/tests/beta.sql
psql_test <<'SQL'
INSERT INTO service_keys(id,name,scope,digest) VALUES(uuidv7(),'Test only','both',sha256('cur_disposable'::bytea));
INSERT INTO root_folders(id,library,path) VALUES(uuidv7(),'tv','/tv');
WITH item AS (INSERT INTO metadata_items(id,kind) VALUES(uuidv7(),'series') RETURNING id)
INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new)
 SELECT uuidv7(),item.id,'series','tv','tvdb','321','Example','example','/tv/Example',root_folders.id,true,false FROM item,root_folders WHERE library='tv';
INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source) SELECT 'tvdb','series','321',id,'manual' FROM metadata_items WHERE kind='series';
INSERT INTO episodes(id,title_id,season,number,source_id,name,tracked) SELECT uuidv7(),id,1,2,'333','The pilot',true FROM titles WHERE kind='series';
INSERT INTO media_files(id,title_id,path,size,modified_at,parsed,import_method) SELECT uuidv7(),id,path||'/Example.S01E02.mkv',2000000000,now(),'{"quality":"webdl-1080p"}','adopted' FROM titles WHERE kind='series';
INSERT INTO episode_files(file_id,episode_id,title_id) SELECT f.id,e.id,e.title_id FROM media_files f JOIN episodes e ON f.title_id=e.title_id;
SQL
docker --context default run "${args[@]}" -i --entrypoint python -e PYTHONPATH=bazarr:custom_libs -e SZ_USER_AGENT=Bazarr ghcr.io/lavx/bazarr@sha256:0f097fd270387146ead3b11ddc55a97463a5a16e0fd41d2a73badba56aa8f982 - --config /config <<'PY'
from arr_instances.client import ArrClient
from sonarr.sync.parser import seriesParser,episodeParser
from radarr.sync.parser import movieParser
from app.config import settings
from app.database import init_db,TableShows,database
from sqlalchemy import insert
init_db()
settings.general.parse_embedded_audio_track=False
for kind in ('sonarr','radarr'):
    client=ArrClient(kind=kind,ip='curator',port=5500,base_url='/'+kind,api_key='cur_disposable')
    assert client.test_connection()['ok']
    def get(resource):
        r=client.get('/api/v3/'+resource)
        r.raise_for_status()
        return r.json()
    tags=get('tag')
    roots=get('rootfolder')
    assert len(roots)==1
    if kind=='sonarr':
        series=get('series/')[0]
        parsed=seriesParser(series,'insert',tags,[],None,[])
        assert parsed['tvdbId']==321
        database.execute(insert(TableShows).values(**parsed))
        episode=get('episode?includeEpisodeFile=true&seriesId='+str(series['id']))[0]
        file=get('episodeFile?seriesId='+str(series['id']))[0]
        assert file['id']==episode['episodeFileId']
        assert episodeParser(episode)['sonarrEpisodeId']==episode['id']
    else:
        movie=get('movie')[0]
        assert movieParser(movie,'insert',tags,[],None,[])['tmdbId']=='123'
    print('Bazarr read and parsed',kind)
PY
psql_test <<'SQL'
INSERT INTO metadata_cache(provider,resource,key,language,payload,fetched_at,refresh_after,expires_at) VALUES
 ('tmdb','movie','124','en-US','{"Kind":"movie","Source":"tmdb","SourceID":"124","Name":"New movie","Year":2024}',now(),now()+interval '1 day',now()+interval '2 days'),
 ('tvdb','series','322','en','{"Kind":"series","Source":"tvdb","SourceID":"322","Name":"New show","Year":2025}',now(),now()+interval '1 day',now()+interval '2 days'),
 ('tvdb','series_episodes','322/default','en','[{"Number":1,"Episodes":[{"Season":1,"Number":1,"SourceID":"334","Name":"Arrival"}]}]',now(),now()+interval '1 day',now()+interval '2 days');
INSERT INTO service_keys(id,name,scope,digest,requests) VALUES(uuidv7(),'Requests','both',sha256('cur_request'::bytea),true);
SQL
docker --context default run "${args[@]}" -i --entrypoint node ghcr.io/seerr-team/seerr@sha256:aadee014b40e28cf9aa4928bc9d1183a6eb08f8c44d543cddc9efdcb16549be2 - <<'JS'
const assert=require('node:assert/strict');
(async()=>{
 for(const app of ['sonarr','radarr']){
  const Client=require('./dist/api/servarr/'+app).default;
  const c=new Client({url:'http://curator:5500/'+app+'/api/v3',apiKey:'cur_request'});
  await c.getSystemStatus();
  await c.getProfiles();
  await c.getTags();
  const roots=await c.getRootFolders();
  assert.equal(roots.length,1);
  if(app==='sonarr'){
   const shows=await c.getLibrarySeriesByTvdbId(321);
   assert.equal(shows[0].tvdbId,321);
   assert.equal(shows[0].seasons[0].seasonNumber,1);
   assert.equal((await c.getLibrarySeriesByTvdbId(322)).length,0);
   assert.equal((await c.getSeriesByTvdbId(321)).title,'Example');
   await c.addSeries({tvdbid:322,title:'New show',profileId:0,monitored:true,seasons:[1],tags:[],rootFolderPath:'/tv',searchNow:false});
   const added=(await c.getLibrarySeriesByTvdbId(322))[0];
   assert(added.id&&added.monitored&&added.seasons[0].monitored);
  }else{
   assert.equal((await c.getMovieByTmdbId(123)).title,'The Glass Harbor');
   await c.addMovie({tmdbId:124,qualityProfileId:0,monitored:true,tags:[],rootFolderPath:'/movies',searchNow:false});
   const added=await c.getMovieByTmdbId(124);
   assert(added.id&&added.monitored);
  }
  console.log('Seerr',app,'status, profiles, tags, roots existing lookup and new request OK');
 }
})().then(()=>process.exit(0)).catch(e=>{console.error(e.message);process.exit(1)});
JS
