# TrueNAS SCALE app

`curator/` is Curator's app for the TrueNAS apps catalog (TrueNAS SCALE 25.04 and newer,
community train). It is copied as-is to `ix-dev/community/curator/` in a checkout of
https://github.com/truenas/apps when submitting. Everything else that catalog needs
(`templates/library/`, rendered files, the catalog index) is generated there; don't add it here.

## Test it with the catalog's own tooling

Needs Docker, `jq`, `openssl` and `uv`. Use a scratch directory, not this repository.

```sh
git clone --depth 1 https://github.com/truenas/apps truenas-apps
cd truenas-apps
uv sync --extra test --no-install-project
cp -r <curator checkout>/deploy/truenas/curator ix-dev/community/curator
docker build -f <curator checkout>/deploy/Dockerfile -t ghcr.io/krducky/curator:dev <curator checkout>
.venv/bin/python .github/scripts/ci.py --app curator --train community --test-file basic-values.yaml
.venv/bin/python .github/scripts/ci.py --app curator --train community --test-file media-values.yaml
.venv/bin/python .github/scripts/port_validation.py
```

`ci.py` keeps test data in `/opt/tests/mnt` (created as root). Clear it between test files,
or PostgreSQL keeps the first file's password: `docker run --rm -v /opt/tests:/t debian rm -rf /t/mnt`.

`ci.py` also fills in `lib_version_hash` and `run_as_context` in `app.yaml` and bumps `version`.
Copy `app.yaml` and `item.yaml` back, keeping `version` at what the catalog should see.

## Before submitting

- Publish versioned images to `ghcr.io/krducky/curator` and pin `ix_values.yaml` to
  `"<version>@sha256:<digest>"`; set `app_version` to the same version. The catalog's bot
  follows new version tags after that.
- Icon and screenshots: the catalog maintainers upload them to their CDN during review and
  give back the URLs for `app.yaml` and `item.yaml`.
- `README.md` here may only use paragraphs, links and bold/italic; the catalog's checks
  reject lists, headings and code.
- Open an issue in `truenas/apps` first, then a pull request with their app-addition template.
