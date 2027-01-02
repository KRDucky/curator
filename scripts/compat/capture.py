#!/usr/bin/env python3
"""Capture release-name matches from disposable, real Arr containers only."""
import argparse
import copy
import datetime as dt
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import urllib.request
import urllib.parse
import xml.etree.ElementTree as ET

ROOT = Path(__file__).resolve().parents[2]
APPS = {"sonarr": (8989, "linuxserver/sonarr:develop", "parsedEpisodeInfo"),
        "radarr": (7878, "linuxserver/radarr:develop", "parsedMovieInfo")}


def docker(*args):
    cmd = (["sudo"] if os.environ.get("DOCKER_SUDO") == "1" else []) + [
        "docker", "--context", "default", *args]
    return subprocess.check_output(cmd, text=True, timeout=600).strip()


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise RuntimeError("unexpected redirect from Arr")


OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


def request(base, key, path, payload=None):
    req = urllib.request.Request(base + "/api/v3/" + path,
        data=None if payload is None else json.dumps(payload).encode(),
        headers={"X-Api-Key": key, "Content-Type": "application/json"})
    with OPENER.open(req, timeout=60) as response:
        raw = response.read(32 * 1024 * 1024 + 1)
        if len(raw) > 32 * 1024 * 1024:
            raise RuntimeError("oversized API response")
        if response.status == 204:
            return None
        return json.loads(raw)


def payload_for(fmt, schemas, label):
    raw = fmt["json"]
    specs = []
    for original in raw["specifications"]:
        impl = original["implementation"]
        if impl not in schemas:
            raise RuntimeError(f"app lacks {impl} for {fmt['id']}")
        spec = copy.deepcopy(schemas[impl])
        field_values = original["fields"]
        if isinstance(field_values, list):
            field_values = {f["name"]: f["value"] for f in field_values}
        field_map = {f["name"]: f for f in spec["fields"]}
        if not field_values.keys() <= field_map.keys():
            raise RuntimeError(f"schema field mismatch for {fmt['id']}: {impl}")
        for name, value in field_values.items():
            field_map[name]["value"] = value
        for key in ("name", "implementation", "negate", "required"):
            spec[key] = original[key]
        specs.append(spec)
    return {"name": label, "includeCustomFormatWhenRenaming":
            raw.get("includeCustomFormatWhenRenaming", False), "specifications": specs}


def verify_saved(expected, saved):
    if expected["name"] != saved["name"] or len(expected["specifications"]) != len(saved["specifications"]):
        raise RuntimeError("app changed custom format name or number of conditions")
    if expected["includeCustomFormatWhenRenaming"] != saved.get("includeCustomFormatWhenRenaming", False):
        raise RuntimeError("app changed include-when-renaming")
    for a, b in zip(expected["specifications"], saved["specifications"]):
        for key in ("name", "implementation", "negate", "required"):
            if a[key] != b[key]:
                raise RuntimeError(f"app changed custom format condition {key}")
        af = {x["name"]: x.get("value") for x in a["fields"]}
        bf = {x["name"]: x.get("value") for x in b["fields"]}
        if af != bf:
            raise RuntimeError("app changed custom format condition fields")


def parsed_result(body, info, ids):
    if not isinstance(body, dict) or "title" not in body:
        raise RuntimeError("parse returned an unexpected response")
    parsed = body.get(info) is not None
    matches = body.get("customFormats")
    if not parsed:
        if matches:
            raise RuntimeError("unparsed release returned custom formats")
        return {"parsed": False, "matches": []}
    if not isinstance(matches, list):
        raise RuntimeError("parsed release has no evaluated customFormats list")
    found = [ids[x["id"]] for x in matches]
    if len(set(found)) != len(found):
        raise RuntimeError("duplicate matched ID")
    return {"parsed": True, "matches": sorted(found)}


def capture(app, plan, image, expected_version):
    port, _, info = APPS[app]
    # Pull only the requested version/tag, then run by the resolved image ID.
    docker("pull", image)
    meta = json.loads(docker("image", "inspect", image))[0]
    image_id, digests = meta["Id"], meta.get("RepoDigests") or []
    if not digests:
        raise RuntimeError(f"{app}: image has no immutable repository digest")
    cid = docker("run", "--rm", "-d", "--label", "curator-test=1",
                 "-p", f"127.0.0.1::{port}", "-e", "TZ=UTC", image_id)
    try:
        address = docker("port", cid, f"{port}/tcp")
        if not re.fullmatch(r"127\.0\.0\.1:[0-9]+", address):
            raise RuntimeError("Docker did not bind to an isolated loopback port")
        base = "http://" + address
        deadline = time.monotonic() + 180
        while True:
            try:
                config = ET.fromstring(docker("exec", cid, "cat", "/config/config.xml"))
                key = config.findtext("ApiKey")
                if not key:
                    raise RuntimeError("API key not initialized")
                status = request(base, key, "system/status")
                break
            except (OSError, RuntimeError, ValueError, subprocess.CalledProcessError, ET.ParseError):
                if time.monotonic() >= deadline:
                    raise RuntimeError(f"{app}: startup timed out")
                time.sleep(2)
        version = status["version"]
        if status.get("appName", "").lower() != app:
            raise RuntimeError(f"unexpected app status: {app}")
        if expected_version and version != expected_version:
            raise RuntimeError(f"{app}: expected {expected_version}, got {version}")
        if request(base, key, "customformat") != []:
            raise RuntimeError("refusing a nonempty custom-format database")
        schemas = {s["implementation"]: s for s in request(base, key, "customformat/schema")}
        ids, expected = {}, {}
        formats = [f for f in plan["formats"] if f["app"] == app]
        for i, fmt in enumerate(formats, 1):
            label = f"Curator Compatibility {i:04d}"
            payload = payload_for(fmt, schemas, label)
            saved = request(base, key, "customformat", payload)
            fid = saved["id"]
            if not isinstance(fid, int) or fid <= 0 or fid in ids:
                raise RuntimeError("invalid or reused format ID")
            ids[fid] = fmt["id"]
            expected[fid] = payload
        saved = request(base, key, "customformat")
        if sorted(x["id"] for x in saved) != sorted(ids):
            raise RuntimeError("app did not persist exactly the imported formats")
        for row in saved:
            verify_saved(expected[row["id"]], row)
        cases = [c for c in plan["cases"] if c["app"] == app]
        print(f"{app} {version}: imported and verified {len(ids)} formats, {len(cases)} names",
              file=sys.stderr, flush=True)
        results = {}
        for i, case in enumerate(cases, 1):
            q = urllib.parse.urlencode({"title": case["name"]})
            try:
                results[case["id"]] = parsed_result(request(base, key, "parse?" + q), info, ids)
            except Exception as exc:
                raise RuntimeError(f"{app} case {case['id']} ({case['name']!r}): {exc}") from exc
            if i % 100 == 0:
                print(f"{app}: {i}/{len(cases)}", file=sys.stderr, flush=True)
        return {"version": version, "image_id": image_id, "repo_digests": sorted(digests)}, results
    finally:
        docker("stop", cid)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=Path)
    for app, (_, image, _) in APPS.items():
        parser.add_argument("--" + app + "-image", default=image)
        parser.add_argument("--" + app + "-version", help="refuse any other app version")
    args = parser.parse_args()
    output = args.output.resolve()
    # Never silently replace a reviewed oracle or write a partial result.
    if output.exists():
        raise RuntimeError(f"{output} exists; choose a new capture filename")
    plan = json.loads(subprocess.check_output(["go", "run", "./cmd/curator-compat", "plan"], cwd=ROOT))
    start = dt.datetime.now(dt.timezone.utc)
    baseline = {"plan_digest": plan["plan_digest"], "captured_at": start.isoformat(),
                "apps": {}, "results": {}}
    for app in APPS:
        meta, results = capture(app, plan, getattr(args, app + "_image"), getattr(args, app + "_version"))
        baseline["apps"][app] = meta
        baseline["results"].update(results)
    # Relative air dates cannot be compared across different UTC dates.
    if dt.datetime.now(dt.timezone.utc).date() != start.date():
        raise RuntimeError("capture crossed UTC midnight; rerun on one date")
    with tempfile.NamedTemporaryFile(dir=output.parent, mode="w", delete=False) as f:
        tmp = Path(f.name)
        json.dump(baseline, f, indent=2, sort_keys=True)
        f.write("\n")
    try:
        os.link(tmp, output)  # atomic and does not overwrite an existing oracle
    finally:
        tmp.unlink()
    print(f"Saved {len(baseline['results'])} actual parse results to {output}")


if __name__ == "__main__":
    main()
