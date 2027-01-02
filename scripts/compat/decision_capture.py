#!/usr/bin/env python3
"""Capture genuine Arr search decisions using only isolated synthetic fixtures.

Run --smoke first. A missing result is not assumed to be a rejected decision;
the fixture server must independently confirm it served the exact release.
No download client, host path, published port, real NZB, or POST /release.
"""
import argparse
import copy
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import tempfile
import time
import xml.etree.ElementTree as ET

from capture import ROOT, APPS, docker, payload_for, verify_saved
from decision_probe import docker_bytes, copy_file, validate_isolation

BASE = "http://127.0.0.1:18080"
FIXTURE = "/tmp/curator-compat-fixture"
QUALITY = {"webdl-720p": 5, "webdl-1080p": 3, "bluray-1080p": 7}
STAMP = "2024-01-02T00:00:00Z"


def api(cid, app, key, path, method="GET", payload=None):
    # Exact fixture resources only; in particular, release is GET-only.
    allowed = {
        "POST": r"customformat|qualityprofile|indexer|tag|delayprofile",
        "PUT": r"qualitydefinition/\d+|indexer/\d+",
        "GET": r"system/status|customformat(?:/schema)?|qualityprofile(?:/schema|/\d+)?|qualitydefinition|indexer(?:/schema)?|downloadclient|rootfolder|series|movie|episode(?:\?seriesId=\d+)?|episodefile\?seriesId=\d+|moviefile\?movieId=\d+|blocklist(?:\?page=1&pageSize=100)?|release(?:\?(?:episodeId|movieId)=\d+)?",
    }
    if method not in allowed or not re.fullmatch(allowed[method], path):
        raise RuntimeError(f"unsafe fixture request: {method} {path}")
    if not re.fullmatch(r"[A-Za-z0-9]+", key):
        raise RuntimeError("unexpected fixture API key")
    config = f'header = "X-Api-Key: {key}"\n'
    if payload is not None:
        config += 'header = "Content-Type: application/json"\n'
        config += "data = " + json.dumps(json.dumps(payload, separators=(",", ":"))) + "\n"
    result = docker_bytes("exec", "-i", cid, "curl", "--silent", "--show-error",
                          "--noproxy", "*", "--max-time", "90", "--config", "-",
                          "--request", method, "--write-out", "\n%{http_code}",
                          f"http://127.0.0.1:{APPS[app][0]}/api/v3/{path}",
                          data=config.encode())
    if result.returncode:
        raise RuntimeError(f"{method} {path}: curl exit {result.returncode}")
    body, _, status = result.stdout.rpartition(b"\n")
    if status not in (b"200", b"201", b"202", b"204"):
        raise RuntimeError(f"{method} {path}: HTTP {status.decode()}: {body[:1000].decode(errors='replace')}")
    if len(body) > 16 * 1024 * 1024:
        raise RuntimeError("oversized fixture API response")
    return json.loads(body) if body else None


def ready(cid, app, version):
    deadline = time.monotonic() + 180
    while True:
        try:
            config = docker_bytes("exec", cid, "cat", "/config/config.xml")
            key = ET.fromstring(config.stdout).findtext("ApiKey")
            status = api(cid, app, key or "", "system/status")
        except (RuntimeError, ValueError, ET.ParseError):
            if time.monotonic() >= deadline:
                raise RuntimeError(f"{app}: startup timed out") from None
            time.sleep(2)
            continue
        if status["appName"].lower() != app or status["version"] != version:
            raise RuntimeError(f"{app}: unexpected application/version")
        return key


def flatten(items):
    for item in items:
        if item["items"]:
            yield from flatten(item["items"])
        else:
            yield copy.deepcopy(item)


def profile_payload(app, schema, c, format_ids):
    p = copy.deepcopy(schema)
    p.pop("id", None)
    s = c["settings"]
    selected = set(QUALITY.values())
    leaves = {i["quality"]["id"]: i for i in flatten(p["items"])}
    if not selected <= leaves.keys():
        raise RuntimeError("missing fixture quality")
    items = [i for k, i in leaves.items() if k not in selected]
    for i in items:
        i["allowed"] = False
    for q in reversed(s["qualities"]):
        i = leaves[QUALITY[q["qualities"][0]]]
        i["allowed"] = q["allowed"]
        if app == "sonarr":
            i.update(minSize=0, maxSize=199.9, preferredSize=50)
            if i["quality"]["id"] == QUALITY["webdl-1080p"]:
                i.update(minSize=5, maxSize=100, preferredSize=50)
        items.append(i)
    by_id = {fid: c["scores"].get(name.split("/")[-1], 0)
             if name.startswith(f"{c['guide']}/{app}/") else 0
             for name, fid in format_ids.items()}
    p.update(name=c["id"], items=items, upgradeAllowed=s["upgrades_allowed"],
             cutoff=QUALITY[s["upgrade_until"]], minFormatScore=s["min_score"],
             cutoffFormatScore=s["upgrade_until_score"], minUpgradeFormatScore=s["min_upgrade_score"],
             formatItems=[{"format": fid, "score": score} for fid, score in by_id.items()])
    if app == "radarr":
        p["language"] = {"id": 1 if s["language"] == "english" else -1,
                         "name": "English" if s["language"] == "english" else "Any"}
    return p


def verify_profile(expected, saved, app):
    for k in ("name", "cutoff", "upgradeAllowed", "minFormatScore",
              "cutoffFormatScore", "minUpgradeFormatScore"):
        if expected[k] != saved[k]:
            raise RuntimeError(f"profile readback mismatch: {k}")
    if app == "radarr" and expected["language"]["id"] != saved["language"]["id"]:
        raise RuntimeError("profile language readback mismatch")
    def items(p):
        return [(x["quality"]["id"], x["allowed"], x.get("minSize"), x.get("maxSize"))
                for x in flatten(p["items"])]
    if items(expected) != items(saved):
        raise RuntimeError("profile quality order/limits readback mismatch")
    if {x["format"]: x["score"] for x in expected["formatItems"]} != {
            x["format"]: x["score"] for x in saved["formatItems"]}:
        raise RuntimeError("profile custom format score readback mismatch")


def insert(db, table, values):
    # Identifiers are constant strings, values are synthetic parameters.
    cols = ", ".join(f'"{k}"' for k in values)
    marks = ", ".join("?" for _ in values)
    return db.execute(f'INSERT INTO "{table}" ({cols}) VALUES ({marks})',
                      tuple(values.values())).lastrowid


def file_quality(key):
    return json.dumps({"quality": QUALITY[key], "revision": {"version": 1, "real": 0, "isRepack": False}})


def seed(db, app, c, profile_id, runtime, tag_id):
    published = None
    title = c["title"]
    clean = re.sub(r"[^a-z0-9]", "", title.lower())
    path = f"{FIXTURE}/library/{clean}"
    tags = json.dumps([tag_id] if c["mode"] == "rss" else [])
    common = dict(Title=title, CleanTitle=clean, OriginalTitle=title,
                  CleanOriginalTitle=clean, SortTitle=title, Year=2024,
                  Runtime=runtime, OriginalLanguage=1, Images="[]", Genres="[]",
                  Ratings="{}", ImdbId=c["imdb"], TmdbId=int(c["tmdb"]))
    if app == "sonarr":
        title_id = insert(db, "Series", dict(common, TvdbId=int(c["tvdb"]), TvRageId=0,
            TvMazeId=0, TitleSlug=clean, Status=1, Path=path, Monitored=1, SeasonFolder=1,
            FirstAired=STAMP, SeriesType=0, UseSceneNumbering=0, QualityProfileId=profile_id,
            Seasons='[{"seasonNumber":1,"monitored":true}]', Tags=tags, Added=STAMP, Actors="[]"))
    else:
        metadata_id = insert(db, "MovieMetadata", dict(common, Status=3, InCinemas=STAMP,
            PhysicalRelease=STAMP, DigitalRelease=STAMP, Recommendations="[]"))
        title_id = insert(db, "Movies", dict(Path=path, Monitored=1, QualityProfileId=profile_id,
            Added=STAMP, Tags=tags, MovieFileId=0, MinimumAvailability=3, MovieMetadataId=metadata_id))
    fid = 0
    if c.get("current"):
        file = dict(Quality=file_quality(c["current_quality"]), Size=1 << 30, DateAdded=STAMP,
                    SceneName=c["current"], RelativePath=c["current"]+".mkv", Languages="[1]",
                    ReleaseGroup=c["current"].rsplit("-", 1)[-1], IndexerFlags=0)
        if app == "sonarr":
            fid = insert(db, "EpisodeFiles", dict(file, SeriesId=title_id, SeasonNumber=1))
        else:
            fid = insert(db, "MovieFiles", dict(file, MovieId=title_id))
            db.execute("UPDATE Movies SET MovieFileId=? WHERE Id=?", (fid, title_id))
    ep = None
    if app == "sonarr":
        for i in (1, 2):
            eid = insert(db, "Episodes", dict(SeriesId=title_id, SeasonNumber=1, EpisodeNumber=i,
                Title=f"Fixture episode {i}", EpisodeFileId=fid if i == 1 else 0, AbsoluteEpisodeNumber=i,
                Monitored=1, AirDateUtc=STAMP, AirDate="2024-01-02", Ratings="{}", Images="[]",
                Runtime=runtime, UnverifiedSceneNumbering=0))
            if i == 1:
                ep = eid
    if c.get("blocked_by") == "failure":
        now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
        published = (now - dt.timedelta(minutes=c.get("age_minutes", 60))).isoformat()
        row = dict(SourceTitle=c["release"], Quality=file_quality("webdl-1080p"),
                   Date=now.isoformat(), PublishedDate=published, Size=c["size"], Protocol=1,
                   Indexer="Curator Fixture", Message="Synthetic failure", Languages="[1]",
                   IndexerFlags=0)
        if app == "sonarr":
            insert(db, "Blocklist", dict(row, SeriesId=title_id, EpisodeIds=json.dumps([ep])))
        else:
            insert(db, "Blocklist", dict(row, MovieId=title_id))
    return {"title_id": title_id, "file_id": fid, "episode_id": ep, "path": path,
            "blocklist_published": published}


def install_database(cid, app, cases, profiles, tag_id, runtime, schema, work):
    docker("stop", "-t", "30", cid)
    name = f"{app}.db"
    path = work / name
    path.write_bytes(copy_file(cid, name))
    wal = copy_file(cid, name+"-wal", optional=True)
    if wal:
        (work / (name+"-wal")).write_bytes(wal)
    db = sqlite3.connect(path)
    try:
        tables = dict(db.execute("SELECT name, sql FROM sqlite_master WHERE type='table'"))
        for t, sql in schema.items():
            if tables.get(t) != sql:
                raise RuntimeError(f"schema drift: {app}/{t}")
        rows = {c["id"]: seed(db, app, c, profiles[c["id"]], runtime, tag_id) for c in cases}
        db.commit()
        if db.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchone()[0] != 0:
            raise RuntimeError("fixture WAL checkpoint busy")
        if db.execute("PRAGMA integrity_check").fetchone()[0] != "ok":
            raise RuntimeError("invalid synthetic database")
    finally:
        db.close()
    # Stopped disposable database only. An empty WAL is safe; remove any
    # copied old WAL inside the same container after restart, before app start,
    # by copying a truncated WAL over it (SQLite ignores a zero-length WAL).
    docker("cp", str(path), f"{cid}:/config/{name}")
    if wal:
        empty = work / "empty"
        empty.write_bytes(b"")
        docker("cp", str(empty), f"{cid}:/config/{name}-wal")
    docker("start", cid)
    return rows


def start_indexer(cid, binary):
    docker("exec", cid, "mkdir", "-p", FIXTURE)
    docker("cp", str(binary), f"{cid}:{FIXTURE}/indexer")
    docker("exec", cid, "chmod", "755", f"{FIXTURE}/indexer")
    docker("exec", "-d", cid, "sh", "-c",
           f"exec {FIXTURE}/indexer -feed {FIXTURE}/feed.json >{FIXTURE}/indexer.log 2>&1")
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        check = docker_bytes("exec", cid, "curl", "--silent", "--fail",
                             "--noproxy", "*", BASE + "/api?t=caps")
        if check.returncode == 0 and b"Curator isolated fixture" in check.stdout:
            return
        time.sleep(.5)
    raise RuntimeError("fixture indexer did not start")


def set_feed(cid, work, feed):
    temp = work / "feed.json"
    temp.write_text(json.dumps(feed))
    docker("cp", str(temp), f"{cid}:{FIXTURE}/feed.new")
    docker("exec", cid, "mv", f"{FIXTURE}/feed.new", f"{FIXTURE}/feed.json")


def setup_indexer(cid, app, key):
    schemas = [s for s in api(cid, app, key, "indexer/schema") if s["implementation"] == "Newznab"]
    if len(schemas) != 1:
        raise RuntimeError("ambiguous Newznab schema")
    p = schemas[0]
    p.update(name="Curator Fixture", enableInteractiveSearch=True, enableAutomaticSearch=False, enableRss=False)
    fields = {v["name"]: v for v in p["fields"]}
    for k, v in {"baseUrl": BASE, "apiPath": "/api", "apiKey": "fixture",
                 "categories": [5040 if app == "sonarr" else 2040]}.items():
        fields[k]["value"] = v
    saved = api(cid, app, key, "indexer", "POST", p)
    return saved["id"]


def verify_library(cid, app, key, cases, rows, profiles):
    all_titles = api(cid, app, key, "series" if app == "sonarr" else "movie")
    if len(all_titles) != len(cases):
        raise RuntimeError(f"{app}: wrong number of fixture titles")
    titles = {t["id"]: t for t in all_titles}
    blocked = api(cid, app, key, "blocklist?page=1&pageSize=100")
    expected_count = sum(c.get("blocked_by") == "failure" for c in cases)
    if blocked["totalRecords"] != expected_count or len(blocked["records"]) != expected_count:
        raise RuntimeError(f"{app}: wrong number of blocklist entries")
    for c in cases:
        row = rows[c["id"]]
        target = titles[row["title_id"]]
        if (target["title"] != c["title"] or target["qualityProfileId"] != profiles[c["id"]]
                or target["path"] != row["path"]):
            raise RuntimeError(f"{c['id']}: incorrect title/profile readback")
        ident = row["title_id"]
        if c.get("blocked_by") == "failure":
            id_key = "seriesId" if app == "sonarr" else "movieId"
            matches = [b for b in blocked["records"] if b[id_key] == ident]
            if len(matches) != 1:
                raise RuntimeError(f"{c['id']}: missing or duplicate blocklist entry")
            b = matches[0]
            if (b["sourceTitle"] != c["release"] or b["indexer"] != "Curator Fixture"
                    or b["protocol"] not in ("usenet", 1)
                    or (app == "sonarr" and b["episodeIds"] != [row["episode_id"]])):
                raise RuntimeError(f"{c['id']}: blocklist readback mismatch")
            row["blocklist"] = dict(source_title=b["sourceTitle"], title_id=ident,
                indexer=b["indexer"], protocol="usenet", api_verified=True,
                seeded_published=row["blocklist_published"])
        if app == "sonarr":
            eps = api(cid, app, key, f"episode?seriesId={ident}")
            ep = next(e for e in eps if e["id"] == row["episode_id"])
            if (len(eps) != 2 or ep["seasonNumber"] != 1 or ep["episodeNumber"] != 1
                    or ep["episodeFileId"] != row["file_id"]):
                raise RuntimeError("episode file linkage mismatch")
            files = api(cid, app, key, f"episodefile?seriesId={ident}")
        else:
            files = api(cid, app, key, f"moviefile?movieId={ident}")
        if len(files) != bool(row["file_id"]):
            raise RuntimeError(f"{c['id']}: missing or unexpected existing file")
        if files:
            f = files[0]
            if (f["id"] != row["file_id"] or f["quality"]["quality"]["id"] != QUALITY[c["current_quality"]]
                    or f["sceneName"] != c["current"]):
                raise RuntimeError(f"{c['id']}: file quality/name readback mismatch")


def identity_value(value):
    return str(value).removeprefix("tt")


def verify_offered_identity(c, release):
    fields = {"tvdb": "tvdbId", "tmdb": "tmdbId", "imdb": "imdbId"}
    for ident in c.get("indexer_ids", []):
        field = fields[ident["Provider"]]
        if field not in release or identity_value(release[field]) != identity_value(ident["Value"]):
            raise RuntimeError(f"offered {field} not verified: expected {ident['Value']}, got {release.get(field)}")


def verify_blocklist_offer(app, row, release):
    evidence = row["blocklist"]
    published = dt.datetime.fromisoformat(release["publishDate"].replace("Z", "+00:00"))
    if (published != dt.datetime.fromisoformat(evidence["seeded_published"])
            or release["indexer"] != evidence["indexer"]
            or release["protocol"] not in ("usenet", 1)
            or release.get("mappedSeriesId" if app == "sonarr" else "mappedMovieId") != row["title_id"]):
        raise RuntimeError("blocklist offer differs from seeded failed release")


def run_case(cid, app, key, c, row, work, fmt_ids):
    guid = hashlib.sha256(c["id"].encode()).hexdigest()
    feed = {"app": app, "guid": guid, "release": c["release"], "size": c["size"],
            "published": row["blocklist_published"] or (dt.datetime.now(dt.timezone.utc).replace(microsecond=0)-dt.timedelta(minutes=c["age_minutes"])).isoformat(),
            "scene": "scene" in (c.get("flags") or []),
            "languages": ["fr"] if c.get("languages") else []}
    for ident in c.get("indexer_ids", []):
        feed[ident["Provider"]] = ident["Value"]
    # No ID by default: title-only admission is deliberately exercised.
    set_feed(cid, work, feed)
    path = "release"
    if c["mode"] == "interactive":
        path += f"?episodeId={row['episode_id']}" if app == "sonarr" else f"?movieId={row['title_id']}"
    releases = api(cid, app, key, path)
    logs = docker("exec", cid, "cat", f"{FIXTURE}/indexer.log")
    if f"served fixture {guid} " not in logs or "REFUSED:" in logs:
        raise RuntimeError(f"{c['id']}: feed not served or unexpected download attempted")
    if not isinstance(releases, list):
        raise RuntimeError("unexpected release response")
    hits = [r for r in releases if r["title"] == c["release"]]
    if not hits:
        if releases:
            raise RuntimeError(f"{c['id']}: returned unexpected releases")
        if c.get("indexer_ids") or c.get("blocked_by") == "failure":
            raise RuntimeError("missing returned identity/blocklist evidence")
        return {"mode": c["mode"], "returned": False, "served": True}
    if len(hits) != 1 or len(releases) != 1:
        raise RuntimeError(f"{c['id']}: unexpected multiple responses")
    r = hits[0]
    if r.get("guid") != guid:
        raise RuntimeError(f"{c['id']}: unexpected release GUID")
    verify_offered_identity(c, r)
    if row.get("blocklist"):
        verify_blocklist_offer(app, row, r)
    keys = ("publishDate", "indexer", "protocol", "tvdbId", "tmdbId", "imdbId",
            "mappedSeriesId", "mappedMovieId", "approved", "temporarilyRejected", "rejected", "rejections", "downloadAllowed",
            "customFormatScore", "quality", "size", "languages", "indexerFlags")
    if any(k not in r for k in ("approved", "rejected", "temporarilyRejected", "customFormatScore", "customFormats", "size")):
        raise RuntimeError(f"{c['id']}: not a complete decision resource")
    if r["size"] != c["size"]:
        raise RuntimeError("size mismatch")
    reverse = {fid: name for name, fid in fmt_ids.items()}
    result = {k: r[k] for k in keys if k in r}
    result["customFormats"] = sorted(reverse[x["id"]] for x in r["customFormats"])
    record = dict(mode=c["mode"], returned=True, served=True, decision=result)
    if row.get("blocklist"):
        record["blocklist"] = row["blocklist"]
    return record


def capture_app(app, pin, plan, cases, probe, binary, work):
    image = pin["image_id"]
    if docker_bytes("image", "inspect", image).returncode:
        docker("pull", pin["repo_digests"][0])
    meta = json.loads(docker("image", "inspect", image))[0]
    if meta["Id"] != image or not set(pin["repo_digests"]) <= set(meta["RepoDigests"]):
        raise RuntimeError("pinned image mismatch")
    cid = docker("run", "-d", "--pull", "never", "--network", "none",
                 "--label", "curator-test=1", "-e", "TZ=UTC", image)
    if not re.fullmatch(r"[0-9a-f]{64}", cid):
        raise RuntimeError("unexpected container ID")
    try:
        validate_isolation(json.loads(docker("inspect", cid))[0], image)
        key = ready(cid, app, pin["version"])
        for p in ("series" if app == "sonarr" else "movie", "customformat", "indexer", "downloadclient", "rootfolder"):
            if api(cid, app, key, p) != []:
                raise RuntimeError(f"fresh fixture {p} is not empty")
        start_indexer(cid, binary)
        set_feed(cid, work, {"app": app, "guid": "fixture-connection-test",
                             "release": cases[0]["release"], "size": 1 << 30,
                             "published": dt.datetime.now(dt.timezone.utc).isoformat()})
        indexer_id = setup_indexer(cid, app, key)
        docker("exec", cid, "rm", "-f", f"{FIXTURE}/feed.json")
        schemas = {x["implementation"]: x for x in api(cid, app, key, "customformat/schema")}
        fmt_ids = {}
        for n, (fid, f) in enumerate(sorted(plan["formats"].items())):
            if f["app"] != app:
                continue
            payload = payload_for(f, schemas, f"Fixture {n:02d} {f['name']}")
            saved = api(cid, app, key, "customformat", "POST", payload)
            verify_saved(payload, saved)
            fmt_ids[fid] = saved["id"]
        schema = api(cid, app, key, "qualityprofile/schema")
        profiles = {}
        for c in cases:
            p = profile_payload(app, schema, c, fmt_ids)
            saved = api(cid, app, key, "qualityprofile", "POST", p)
            verify_profile(p, api(cid, app, key, f"qualityprofile/{saved['id']}"), app)
            profiles[c["id"]] = saved["id"]
        if app == "radarr":
            q = next(x for x in api(cid, app, key, "qualitydefinition") if x["quality"]["id"] == 3)
            q.update(minSize=5, maxSize=100, preferredSize=50)
            api(cid, app, key, f"qualitydefinition/{q['id']}", "PUT", q)
            saved = next(x for x in api(cid, app, key, "qualitydefinition") if x["id"] == q["id"])
            if any(q[k] != saved[k] for k in ("minSize", "maxSize", "preferredSize")):
                raise RuntimeError("Radarr size limits readback mismatch")
        tag_id = None
        if any(c["mode"] == "rss" for c in cases):
            tag_id = api(cid, app, key, "tag", "POST", {"label": "fixture-delay"})["id"]
            api(cid, app, key, "delayprofile", "POST", dict(enableUsenet=True, enableTorrent=True,
                preferredProtocol="usenet", usenetDelay=90, torrentDelay=0, order=1,
                bypassIfHighestQuality=False, bypassIfAboveCustomFormatScore=False,
                minimumCustomFormatScore=0, tags=[tag_id]))
        # Materialize only sparse placeholders in the disposable container,
        # before inserting the records so a startup scan cannot see them gone.
        for c in cases:
            path = f"{FIXTURE}/library/" + re.sub(r"[^a-z0-9]", "", c["title"].lower())
            docker("exec", cid, "mkdir", "-p", path)
            if c.get("current"):
                docker("exec", cid, "truncate", "-s", str(1 << 30), path+"/"+c["current"]+".mkv")
        rows = install_database(cid, app, cases, profiles, tag_id, plan["runtime"], probe["tables"], work)
        key = ready(cid, app, pin["version"])
        start_indexer(cid, binary)
        verify_library(cid, app, key, cases, rows, profiles)
        print(f"{app}: verified {len(cases)} profiles and synthetic library targets", flush=True)
        results = {}
        # Fail early if the identity or blocklist evidence cannot be
        # verified, rather than completing dozens of unrelated cases first.
        for c in sorted(cases, key=lambda c: (c["mode"] == "rss",
                not (c.get("indexer_ids") or c.get("blocked_by") == "failure"))):
            if c["mode"] == "rss":
                idx = next(x for x in api(cid, app, key, "indexer") if x["id"] == indexer_id)
                if not idx["enableRss"]:
                    idx["enableRss"] = True
                    api(cid, app, key, f"indexer/{indexer_id}", "PUT", idx)
            try:
                results[c["id"]] = run_case(cid, app, key, c, rows[c["id"]], work, fmt_ids)
            except Exception as exc:
                raise RuntimeError(f"{c['id']}: {exc}") from exc
            r = results[c["id"]]
            print(f"{c['id']}: " + (str(r["decision"]["approved"]) if r["returned"] else "not returned"), flush=True)
        if api(cid, app, key, "downloadclient") != []:
            raise RuntimeError("unexpected download client")
        return results
    finally:
        docker("rm", "-f", "-v", cid)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--smoke", action="store_true", help="two interactive cases per app; not a full oracle")
    args = parser.parse_args()
    out = args.output.resolve()
    if out.exists():
        raise RuntimeError("output exists; choose a new filename")
    pins = json.loads((ROOT/"testdata/compat/upstream-capture.json").read_text())["apps"]
    probe = json.loads((ROOT/"testdata/compat/decision-probe.json").read_text())
    if probe["kind"] != "schema-only-not-a-decision-oracle" or any(probe["apps"][a]["app"] != pins[a] for a in APPS):
        raise RuntimeError("probe does not match pinned image versions")
    raw = subprocess.check_output(["go", "run", "./cmd/curator-compat", "decision-plan"], cwd=ROOT)
    plan = json.loads(raw)
    results = {}
    with tempfile.TemporaryDirectory(prefix=".compat-decision-", dir=ROOT) as d:
        work = Path(d)
        binary = work/"indexer"
        subprocess.run(["go", "build", "-o", str(binary), "./cmd/curator-compat-indexer"],
                       cwd=ROOT, env=dict(os.environ, CGO_ENABLED="0", GOOS="linux"), check=True)
        for app in APPS:
            cases = [c for c in plan["cases"] if c["app"] == app and c["mode"] != "curator-only"]
            if args.smoke:
                cases = [c for c in cases if c["guide"] == "trash" and c["id"].split("/")[-1] in (
                    "wanted-missing-file", "library-av1-ignores-codec-penalty")]
            results.update(capture_app(app, pins[app], plan, cases, probe["apps"][app], binary, work))
    report = {"kind": "smoke" if args.smoke else "decision-capture",
              "plan_sha256": hashlib.sha256(raw).hexdigest(), "apps": pins, "results": results,
              "captured_at": dt.datetime.now(dt.timezone.utc).isoformat()}
    with tempfile.NamedTemporaryFile(dir=out.parent, mode="w", delete=False) as f:
        tmp = Path(f.name)
        json.dump(report, f, indent=2, sort_keys=True)
        f.write("\n")
    try:
        os.link(tmp, out)
    finally:
        tmp.unlink()
    print(f"Saved {len(results)} actual search outcomes to {out}")


if __name__ == "__main__":
    main()
