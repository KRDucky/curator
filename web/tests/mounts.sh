#!/usr/bin/env bash
set -eu
base=$(mktemp -d "${TMPDIR:?choose scratch}/mounts.XXXXXX")
mkdir "$base/media" "$base/config"
CGO_ENABLED=0 go test -c -o "$base/browse.test" ./internal/browse
docker --context default run --rm --label curator-test=1 --user "$(id -u):$(id -g)" --network none \
  -v "$base/browse.test:/browse.test:ro" -v "$base/media:/one:ro" -v "$base/media:/two:ro" \
  -v "$base/config:/config:ro" -v "$base/config:/private-copy:ro" -e CURATOR_TEST_BINDS=1 \
  postgres:18-trixie /browse.test -test.v
