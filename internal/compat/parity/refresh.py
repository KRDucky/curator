"""Compare the release corpus against disposable reference servers."""
import concurrent.futures
import json
import subprocess
import sys
import tempfile
import time
import os
import hashlib
import zipfile
import urllib.error
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET
from pathlib import Path

ROOT = Path(sys.argv[2]).resolve()
DOCKER = ["docker", "--context", "default"]


def docker(*args):
    return subprocess.check_output(DOCKER + list(args), text=True).strip()


def capture(app, container):
    batch = json.loads((ROOT / (app + ".json")).read_text())
    port = docker("port", container).split()[-1]
    if not port.startswith("127.0.0.1:"):
        raise RuntimeError("Expected loopback")
    key = ET.fromstring(docker("exec", container, "cat", "/config/config.xml")).findtext("ApiKey")

    def api(path, data=None):
        req = urllib.request.Request("http://" + port + "/api/v3/" + path,
                                     None if data is None else json.dumps(data).encode(),
                                     {"X-Api-Key": key, "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=60) as response:
                return json.loads(response.read() or "null")
        except urllib.error.HTTPError as exc:
            raise ValueError(path, exc.code, exc.read()[:500]) from exc

    version = api("system/status")["version"]
    print(app, version, flush=True)
    if api("customformat"):
        raise RuntimeError("Expected an empty reference database")
    mapping = {}
    for i, (ident, item) in enumerate(batch["Formats"].items()):
        name = "Fixture" + str(i)
        mapping[name] = ident
        item["name"] = name
        for spec in item["specifications"]:
            fields = spec["fields"]
            if isinstance(fields, dict):
                spec["fields"] = [{"name": k, "value": v} for k, v in fields.items()]
        try:
            api("customformat", item)
        except ValueError:
            print(ident, flush=True)
            raise
    if {f["name"] for f in api("customformat")} != set(mapping):
        raise RuntimeError("Incomplete format import")
    print(app, len(mapping), "loaded", flush=True)

    def parse(title):
        data = api("parse?" + urllib.parse.urlencode({"title": title})) or {}
        info = data.get("parsedEpisodeInfo" if app == "sonarr" else "parsedMovieInfo")
        # Sonarr's season-title fallback echoes an unparsed title as a pack.
        # Like Curator, require release evidence before evaluating its formats.
        if (app == "sonarr" and info and info.get("seasonNumber") == -1 and
                not any(info.get(k) for k in ("episodeNumbers", "absoluteEpisodeNumbers",
                                               "specialAbsoluteEpisodeNumbers", "airDate", "special"))):
            return title, {"Parsed": False, "Matches": []}
        return title, {"Parsed": bool(info), "Matches": sorted(mapping[x["name"]] for x in data.get("customFormats", []))}

    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        results = dict(pool.map(parse, batch["Cases"]))
    (ROOT / (app + "-upstream.json")).write_text(json.dumps({"version": version, "cases": results}))


HERE = Path(__file__).resolve().parent
PINS = [
    ("CURATOR_TRASH_FIXTURE", "TRaSH-Guides/Guides", "b83927339a6e098a154ef9e166270f46c38de6d2", "c59d8b4d531f498cbb35bec5d2d9bb67057b96a25aa4378d6a98dd7abedc3e0a"),
    ("CURATOR_DICTIONARRY_SCHEMA", "Dictionarry-Hub/schema", "e1c2bd73d7003f254ad135eeefbbed7b47f095b1", "2c3d9d15338f7165ee8ecf175182243c92f3fa7804270c38d66f14a742e452a9"),
    ("CURATOR_DICTIONARRY_DATABASE", "Dictionarry-Hub/database", "7f8638abd4fc34e7b97f5269d939d7702011e154", "00e9b8bde0c445a27ac7b0e281a53f59597123a1d6284b9bcd85bd9d3abec8b4"),
]
IMAGES = {
    "sonarr": (8989, "32c580d56da3fd982399f559d265301c72829fabddddf43e9403ae13a72772c1"),
    "radarr": (7878, "5e32c7d9ceaaac3b373dd2d3e7a2559ec908d45dc24589363d404e79d38dee01"),
}


def run_reference(app):
    port, digest = IMAGES[app]
    container = docker("run", "--rm", "-d", "--label", "curator-test=1",
                       "-p", f"127.0.0.1::{port}", f"lscr.io/linuxserver/{app}@sha256:{digest}")
    try:
        addr = docker("port", container, str(port))
        for _ in range(90):
            try:
                with urllib.request.urlopen("http://" + addr + "/ping", timeout=2):
                    break
            except OSError:
                time.sleep(1)
        else:
            raise RuntimeError(app + " did not start")
        capture(app, container)
    finally:
        docker("stop", container)
    fresh = json.loads((ROOT / (app + "-upstream.json")).read_text())
    target = HERE / "testdata" / (app + "-reference.json")
    if fresh["cases"] != json.loads(target.read_text()):
        raise RuntimeError(f"{app} changed. Review {ROOT}/{app}-upstream.json before updating expectations.")


def main():
    if sys.argv[1] not in ("check", "refresh"):
        raise SystemExit("Expected check or refresh and a scratch directory")
    ROOT.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ, CURATOR_PARITY_DIR=str(ROOT))
    for var, repo, revision, digest in PINS:
        archive = ROOT / (revision + ".zip")
        if not archive.exists() or hashlib.sha256(archive.read_bytes()).hexdigest() != digest:
            with tempfile.TemporaryDirectory(dir=ROOT) as staging:
                partial = Path(staging) / archive.name
                subprocess.run(["curl", "-fsSL", "--retry", "3", "--max-time", "180",
                                f"https://codeload.github.com/{repo}/zip/{revision}", "-o", partial], check=True)
                if hashlib.sha256(partial.read_bytes()).hexdigest() != digest:
                    raise RuntimeError("Archive checksum changed for " + repo)
                partial.replace(archive)
        with zipfile.ZipFile(archive) as z:
            z.extractall(ROOT)
        env[var] = str(ROOT / (repo.split("/")[1] + "-" + revision))
    subprocess.run(["go", "test", "-count=1", "-v", "."], cwd=HERE, env=env, check=True)
    if sys.argv[1] == "refresh":
        with concurrent.futures.ThreadPoolExecutor(2) as workers:
            list(workers.map(run_reference, IMAGES))


if __name__ == "__main__":
    main()
