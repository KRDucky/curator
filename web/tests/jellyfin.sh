#!/usr/bin/env bash
# Disposable, loopback-only Jellyfin. Never reads an existing server or key.
set -eu
root=$(mktemp -d "${TMPDIR:?choose scratch}/jellyfin.XXXXXX")
for n in 1 2; do
 mkdir -p "$root/Example$n"
 ffmpeg -loglevel error -f lavfi -i color=c=blue:s=160x90:r=1:d=3 -c:v mpeg4 "$root/Example$n/Example$n.mkv"
 printf '<movie><title>Example%s</title><year>2024</year><uniqueid type="tmdb" default="true">12%s</uniqueid><tmdbid>12%s</tmdbid></movie>' "$n" "$n" "$n" > "$root/Example$n/movie.nfo"
done
cid=$(docker --context default run -d --rm --label curator-test=1 -p 127.0.0.1::8096 --tmpfs /config --tmpfs /cache -v "$root:/movies:ro" jellyfin/jellyfin:10.11.5)
trap 'docker --context default stop "$cid"' EXIT
export CURATOR_TEST_JELLYFIN="http://$(docker --context default port "$cid" 8096)"
python3 - <<'PY'
import os,json,secrets,time,subprocess,urllib.request
base=os.environ['CURATOR_TEST_JELLYFIN']
token=None
def call(route,data=None):
    body=None if data is None else json.dumps(data).encode()
    req=urllib.request.Request(base+route,body,headers={'Content-Type':'application/json','Authorization':'MediaBrowser Client="Curator", Device="Test", DeviceId="curator-beta", Version="1"'})
    if token: req.add_header('X-Emby-Token',token)
    with urllib.request.urlopen(req,timeout=10) as r:
        return json.loads(r.read() or 'null')
for i in range(90):
    try:
        if call('/Startup/Configuration'):break
    except OSError:time.sleep(1)
else:raise RuntimeError('Jellyfin startup timed out')
password=secrets.token_hex(24)
call('/Startup/Configuration',dict(UICulture='en-US',MetadataCountryCode='US',PreferredMetadataLanguage='en'))
call('/Startup/User')
call('/Startup/User',dict(Name='testuser',Password=password))
call('/Startup/Complete',{})
auth=call('/Users/AuthenticateByName',dict(Username='testuser',Pw=password))
os.environ['CURATOR_TEST_JELLYFIN_KEY']=auth['AccessToken']
token=auth['AccessToken']
options={'EnableInternetProviders':False,'EnableRealtimeMonitor':False,'EnableChapterImageExtraction':False,
         'EnableAutomaticSeriesGrouping':False,'PathInfos':[{'Path':'/movies'}],
         'TypeOptions':[{'Type':'Movie','MetadataFetchers':[],'ImageFetchers':[]}]}
call('/Library/VirtualFolders?name=Movies&collectionType=movies&refreshLibrary=true',{'LibraryOptions':options})
def wait_for(route,count):
    for _ in range(60):
        rows=call(route)['Items']
        if len(rows)==count:return rows
        time.sleep(1)
    raise RuntimeError('missing fixture items at '+route)
movies=wait_for('/Items?Recursive=true&IncludeItemTypes=Movie&Fields=ProviderIds,Path',2)
movies.sort(key=lambda m:m['Path'])
def identify(item_id,tmdb):
    info=call('/Users/'+auth['User']['Id']+'/Items/'+item_id)
    info['ProviderIds']={'Tmdb':tmdb}
    info['LockData']=True
    call('/Items/'+item_id,info)
for i,movie in enumerate(movies):
    identify(movie['Id'],str(121+i))
box=call('/Collections?name=TestCollection&ids='+movies[0]['Id'],{})['Id']
identify(box,'999')
for kind in ['Movie','BoxSet']:
    print([(m['Path'],m.get('ProviderIds')) for m in call('/Items?Recursive=true&Fields=ProviderIds,Path&IncludeItemTypes='+kind)['Items']],flush=True)
os.environ['CURATOR_TEST_JELLYFIN_COLLECTION']='1'
subprocess.run(['go','test','-race','-count=1','-v','./internal/connections','-run','^TestDisposableJellyfin$'],check=True)
rows=wait_for('/Items?ParentId='+box,2)
assert {item['Id'] for item in rows}=={m['Id'] for m in movies}
print('Jellyfin kept original member and added the requested movie')
PY
