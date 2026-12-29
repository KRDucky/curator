#!/usr/bin/env bash
# Exercise the existing pinned-guide importer and wizard regressions offline.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
python3 - "$tmp" <<'PY'
import hashlib, json, pathlib, stat, sys, zipfile
root = pathlib.Path("testdata/compat/guides")
out = pathlib.Path(sys.argv[1])
manifest = json.loads((root / "manifest.json").read_text())
for name in ("trash", "schema", "dictionarry"):
    data = manifest[name]
    path = root / (name + ".zip")
    if hashlib.sha256(path.read_bytes()).hexdigest() != data["sha256"]:
        raise SystemExit(f"{path}: checksum mismatch")
    with zipfile.ZipFile(path) as z:
        names = set()
        if len(z.infolist()) != data["files"]:
            raise SystemExit(f"{path}: file count mismatch")
        for info in z.infolist():
            p = pathlib.PurePosixPath(info.filename)
            if (p.is_absolute() or ".." in p.parts or "\\" in info.filename or
                    not stat.S_ISREG(info.external_attr >> 16) or info.filename in names):
                raise SystemExit(f"{path}: invalid archive entry {info.filename!r}")
            names.add(info.filename)
            dest = out / name / p
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_bytes(z.read(info))
PY
# A skipped Node oracle must not be reported as a successful parity run.
node -e 'require("node:sqlite")'
export CURATOR_TRASH_FIXTURE="$tmp/trash"
export CURATOR_DICTIONARRY_SCHEMA="$tmp/schema"
export CURATOR_DICTIONARRY_DATABASE="$tmp/dictionarry"
go test -race -count=1 -p 1 -v \
    -run '^(TestPinnedTRaSH|TestPinnedReplayParity|TestRecommendationPinnedTRaSH|TestRecommendationPinnedDictionarry)$' \
    ./internal/customformat/trash ./internal/customformat/dictionarry ./internal/profile/recommend
