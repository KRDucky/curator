#!/usr/bin/env bash
# From repository root with Playwright installed. Use only disposable data.
# "beta.sh folders" runs only the folder import test.
set -eu
test=${1:-beta}
: "${TMPDIR:?Choose a test scratch directory}"
base=$(mktemp -d "$TMPDIR/beta.XXXXXXXX")
export CURATOR_BROWSE_ROOTS=$base/movies CURATOR_CONFIG_DIR=$base/config CURATOR_BIND=127.0.0.1 CURATOR_PORT=5598
mkdir -p "$base/movies/Example2" "$base/config"
touch "$base/movies/Example2/Example.mkv"
# Without its client name Curator never contacts AniDB; tests mustn't.
go build -ldflags '-X github.com/KRDucky/curator/internal/metadata/anidb.Client= -X github.com/KRDucky/curator/internal/metadata/anidb.apiURL=http://127.0.0.1:1 -X github.com/KRDucky/curator/internal/metadata/anidb.titlesURL=http://127.0.0.1:1 -X github.com/KRDucky/curator/internal/metadata/anidb.udpAddr=127.0.0.1:1' -o "$base/curator" ./cmd/curator
cid=$(docker --context default run --rm -d --label curator-test=1 -p 127.0.0.1::5432 -e POSTGRES_PASSWORD=test postgres:18-trixie)
cleanup(){
 if [[ -n ${pid:-} ]];then kill "$pid" 2>/dev/null || true; wait "$pid" || true;fi
 if [[ -n ${weaver:-} ]];then docker --context default stop "$weaver";fi
 if [[ -n ${nzb:-} ]];then docker --context default stop "$nzb";fi
 docker --context default stop "$cid"
}
trap cleanup EXIT
for i in {1..50};do if docker --context default exec "$cid" pg_isready -U postgres -h 127.0.0.1 >/dev/null;then break;fi;sleep 1;done
export DATABASE_URL="postgres://postgres:test@$(docker --context default port "$cid" 5432)/postgres?sslmode=disable"
# These films are in the cache; anything else a provider is asked goes nowhere.
if [[ $test == folders ]];then export CURATOR_TMDB_API_KEY=test HTTPS_PROXY=http://127.0.0.1:1 https_proxy=http://127.0.0.1:1;fi
"$base/curator" >"$base/web.log" 2>&1 &
pid=$!
for i in {1..40};do if curl -fs http://127.0.0.1:5598/api/v1/health >/dev/null;then break;fi;sleep 1;done
kill -0 "$pid"
docker --context default exec -i "$cid" psql -U postgres -v ON_ERROR_STOP=1 -v root="$base/movies" <web/tests/beta.sql
docker --context default exec -i "$cid" psql -U postgres -v ON_ERROR_STOP=1 <web/tests/series.sql
if [[ $test == folders ]];then docker --context default exec -i "$cid" psql -U postgres -v ON_ERROR_STOP=1 <web/tests/folders.sql;fi
if [[ ${CURATOR_TEST_UI_NZB:-} == 1 ]];then
 export CURATOR_TEST_COMPLETED="$base/completed"
 mkdir "$CURATOR_TEST_COMPLETED"
 nzb=$(docker --context default run -d --label curator-test=1 --rm -p 127.0.0.1::6789 --tmpfs /config --tmpfs /downloads -e NZBGET_USER=example -e NZBGET_PASS=disposable nzbgetcom/nzbget@sha256:e6a2ddc2b87f34617d399b0282859e0ade0712317b0b08033e5105e1d8e8dac7)
 export CURATOR_UI_NZB="http://$(docker --context default port "$nzb" 6789)"
 weaver=$(docker --context default run --rm --label curator-test=1 --tmpfs /config --tmpfs /downloads -p 127.0.0.1::9090 -d ghcr.io/scryer-media/weaver@sha256:aa72920e3c6d6167cb199f5b5f9dbb76576e90515c0d4a5dc50f2bf30a3424aa)
 export CURATOR_WEAVER_URL="http://$(docker --context default port "$weaver" 9090)"
 for i in {1..30};do if curl -fs "$CURATOR_WEAVER_URL" >/dev/null;then break;fi;sleep 1;done
 WEAVER_SETUP=$(docker --context default logs "$weaver" 2>&1 | sed -n 's/.*setup code: \([^.]*\)\. Open Weaver.*/\1/p' | head -1)
 export WEAVER_SETUP
fi
node "web/tests/$test.cjs"
