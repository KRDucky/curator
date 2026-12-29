#!/usr/bin/env python3
"""Read the exact fixture schemas from the already captured, isolated Arr images.

This is a read-only schema probe, not an acquisition/upgrade oracle. It
never contacts an existing Arr instance, publishes a port, or grabs media.
"""
import argparse
import io
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import tarfile
import tempfile
import time
import xml.etree.ElementTree as ET

from capture import ROOT, APPS, docker

TABLES = {
    "sonarr": ("Series", "Episodes", "EpisodeFiles", "AlternativeTitles",
               "QualityProfiles", "QualityDefinitions", "DelayProfiles",
               "Indexers", "Blocklist", "CustomFormats", "RootFolders"),
    "radarr": ("Movies", "MovieMetadata", "MovieFiles", "AlternativeTitles",
               "QualityProfiles", "QualityDefinitions", "DelayProfiles",
               "Indexers", "Blocklist", "CustomFormats", "RootFolders"),
}
REQUIRED = {"sonarr": ("Series", "Episodes", "EpisodeFiles"),
            "radarr": ("Movies", "MovieMetadata", "MovieFiles")}


def docker_bytes(*args, data=None):
    command = (["sudo"] if os.environ.get("DOCKER_SUDO") == "1" else []) + [
        "docker", "--context", "default", *args]
    return subprocess.run(command, input=data, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, timeout=180, check=False)


def get(cid, port, key, path, *, optional=False):
    # Do not put the (disposable) API secret in a command line or error.
    if not re.fullmatch(r"[A-Za-z0-9]+", key) or not re.fullmatch(r"[a-zA-Z/]+", path):
        raise RuntimeError("unexpected API key or probe path")
    config = f'header = "X-Api-Key: {key}"\n'.encode()
    result = docker_bytes("exec", "-i", cid, "curl", "--silent", "--show-error",
                          "--noproxy", "*", "--max-time", "20", "--config", "-",
                          "--write-out", "\n%{http_code}",
                          f"http://127.0.0.1:{port}/api/v3/{path}", data=config)
    if result.returncode:
        raise RuntimeError(f"{path}: curl failed ({result.returncode})")
    body, _, status = result.stdout.rpartition(b"\n")
    if optional and status == b"404":
        return None
    if status != b"200":
        raise RuntimeError(f"{path}: HTTP {status.decode(errors='replace')}")
    if len(body) > 8 * 1024 * 1024:
        raise RuntimeError(f"{path}: oversized response")
    return json.loads(body)


def validate_isolation(info, image_id):
    host = info["HostConfig"]
    if (info["Image"] != image_id or host["NetworkMode"] != "none"
            or host.get("PortBindings") or host.get("Binds")
            or host.get("Privileged") or info["Config"]["Labels"].get("curator-test") != "1"
            or any(m["Type"] != "volume" for m in info.get("Mounts", []))):
        raise RuntimeError("refusing non-isolated fixture container")


def archive_file(raw, name):
    # Never unpack paths from a Docker tar stream.
    with tarfile.open(fileobj=io.BytesIO(raw), mode="r:*") as archive:
        members = archive.getmembers()
        if (len(members) != 1 or not members[0].isfile()
                or members[0].name != name or members[0].size > 64 * 1024 * 1024):
            raise RuntimeError(f"unexpected database archive for {name}")
        return archive.extractfile(members[0]).read()


def copy_file(cid, name, *, optional=False):
    result = docker_bytes("cp", f"{cid}:/config/{name}", "-")
    if result.returncode:
        if optional and (b"Could not find the file" in result.stderr
                         or b"no such file" in result.stderr.lower()):
            return None
        raise RuntimeError(f"could not copy disposable {name}")
    return archive_file(result.stdout, name)


def read_schema(cid, app):
    # Only the newly created database is copied. The report contains schema,
    # not database contents, generated secrets, API keys or log entries.
    with tempfile.TemporaryDirectory(prefix=".compat-probe-", dir=ROOT) as d:
        name = f"{app}.db"
        path = Path(d) / name
        path.write_bytes(copy_file(cid, name))
        wal = copy_file(cid, name + "-wal", optional=True)
        if wal:
            (Path(d) / (name + "-wal")).write_bytes(wal)
        with sqlite3.connect(path.as_uri() + "?mode=ro", uri=True) as db:
            rows = dict(db.execute("SELECT name, sql FROM sqlite_master WHERE type='table'"))
            if any(t not in rows for t in REQUIRED[app]):
                raise RuntimeError(f"{app}: missing synthetic fixture tables")
            for t in REQUIRED[app]:
                if db.execute(f'SELECT count(*) FROM "{t}"').fetchone()[0]:
                    raise RuntimeError(f"{app}: {t} is not empty")
            return {t: rows[t] for t in TABLES[app] if t in rows}


def probe(app, pin):
    port = APPS[app][0]
    image_id = pin["image_id"]
    digest = pin["repo_digests"][0]
    # Reuse the actual captured local image if available, otherwise fetch only
    # its immutable digest, never a moving develop tag.
    image = docker_bytes("image", "inspect", image_id)
    if image.returncode:
        docker("pull", digest)
    meta = json.loads(docker("image", "inspect", image_id))[0]
    if meta["Id"] != image_id or digest not in meta.get("RepoDigests", []):
        raise RuntimeError(f"{app}: image does not match parser capture")
    cid = docker("run", "-d", "--pull", "never", "--network", "none",
                 "--label", "curator-test=1", "-e", "TZ=UTC", image_id)
    if not re.fullmatch(r"[0-9a-f]{64}", cid):
        raise RuntimeError("unexpected container ID")
    try:
        validate_isolation(json.loads(docker("inspect", cid))[0], image_id)
        deadline = time.monotonic() + 180
        while True:
            try:
                config = docker_bytes("exec", cid, "cat", "/config/config.xml")
                if config.returncode:
                    raise RuntimeError("config not ready")
                key = ET.fromstring(config.stdout).findtext("ApiKey")
                if not key:
                    raise RuntimeError("key not ready")
                status = get(cid, port, key, "system/status")
                break
            except (ValueError, RuntimeError, ET.ParseError):
                if time.monotonic() >= deadline:
                    raise RuntimeError(f"{app}: isolated startup timed out") from None
                time.sleep(2)
        if status["version"] != pin["version"] or status["appName"].lower() != app:
            raise RuntimeError(f"{app}: wrong application/version")
        for endpoint in ("series" if app == "sonarr" else "movie",
                         "indexer", "downloadclient", "customformat", "rootfolder"):
            if get(cid, port, key, endpoint) != []:
                raise RuntimeError(f"{app}: {endpoint} is not empty")
        resources = {p: get(cid, port, key, p)
                     for p in ("qualityprofile", "qualitydefinition", "delayprofile")}
        resources["qualityprofile/schema"] = get(
            cid, port, key, "qualityprofile/schema", optional=True)
        resources["language"] = get(cid, port, key, "language", optional=True)
        indexers = get(cid, port, key, "indexer/schema")
        resources["indexer/schema"] = [r for r in indexers if r["implementation"] == "Newznab"]
        if not resources["indexer/schema"]:
            raise RuntimeError(f"{app}: Newznab schema missing")
        docker("stop", "-t", "30", cid)
        schemas = read_schema(cid, app)
        print(f"{app} {status['version']}: isolated schema verified ({len(schemas)} tables)", flush=True)
        return {"app": pin, "resources": resources, "tables": schemas}
    finally:
        # Only the container we just created and its anonymous volumes.
        docker("rm", "-f", "-v", cid)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    output = args.output.resolve()
    if output.exists():
        raise RuntimeError(f"{output} exists; choose a new report")
    pins = json.loads((ROOT / "testdata/compat/upstream-capture.json").read_text())["apps"]
    report = {"kind": "schema-only-not-a-decision-oracle",
              "apps": {app: probe(app, pins[app]) for app in APPS}}
    with tempfile.NamedTemporaryFile(dir=output.parent, mode="w", delete=False) as f:
        tmp = Path(f.name)
        json.dump(report, f, indent=2, sort_keys=True)
        f.write("\n")
    try:
        os.link(tmp, output)
    finally:
        tmp.unlink()
    print(f"Saved isolated fixture schema report to {output}")


if __name__ == "__main__":
    main()
