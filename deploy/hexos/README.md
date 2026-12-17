# HexOS install script

`curator.json` is Curator's install script for the HexOS app catalog,
https://github.com/eshtek/hexos-app-catalog (contributing guide:
https://docs.hexos.com/features/apps/install-scripts/contributing). It is copied as-is to the
root of that repository when submitting.

It installs Curator's TrueNAS catalog app (`deploy/truenas/curator/`) and fills in that app's
install form, the way HexOS's own Sonarr and Mealie scripts do. HexOS fills in the macros:
`$LOCATION(...)` (folders set in HexOS Settings > Locations), `$PORT(30670)`,
`$RANDOM_STRING(32)` (the database password), `$MEMORY(...)`, `$HOST_PATH(...)` and
`$MOUNTED_HOST_PATH(...)`. Its `app_values` must match the TrueNAS app's `questions.yaml`; change
both together.

## Choices

- **A script for the TrueNAS catalog app, not a HexOS custom app** (Ian, 2026-12-16). A custom
  app with several containers (HexOS script version 7) may only mount folders the script creates,
  so Curator couldn't mount the Downloads, Shows and Movies locations themselves, and HexOS's
  uninstall could treat a library folder the script created as the app's own. This way the script
  depends on Curator being in the TrueNAS catalog first.
- **Folders:** config under `ApplicationsPerformance/curator/config` (owned by `apps`) and the
  database under `ApplicationsPerformance/curator/postgres_data` (owned by `netdata:docker`, uid
  999, as the TrueNAS app's PostgreSQL runs), both snapshotted. Downloads, Shows and Movies are
  mounted at `/data/downloads`, `/data/shows` and `/data/movies`. Anime goes under Shows and
  Movies as Curator root folders.
- **Hardlinks:** HexOS locations are usually separate datasets, so files from Downloads are copied
  into Shows and Movies rather than hardlinked. Curator's planned setup check (DESIGN.md
  "Docker first") will say so.
- **Provider keys** are left empty; users enter them in Curator's Settings.

## Test it

1. HexOS's validator, in a checkout of their catalog with `curator.json` copied in:
   `bun _lib/validate.ts`. Passed on 2026-12-16 with no errors or warnings for this script.
2. The TrueNAS app with these values: expand the macros as HexOS's macro reference shows, save the
   result as a test values file and run the TrueNAS catalog's `ci.py` (see
   `deploy/truenas/README.md`). Create the config folder as 568 and the database folder as 999
   first, as HexOS does. Done on 2026-12-16: healthy, all media folders mounted.
3. On a HexOS box: Custom Install in Expert Mode, then an update with a second script version.
   Not done yet.

## Before submitting (at the MVP)

- Curator must be in the TrueNAS catalog first; HexOS installs that app.
- Bump `script.version` with every change; servers compare it with semver to offer updates.
- HexOS hooks (sign-in, root folders, download clients, as in their `servarr/` scripts) need
  Curator's API, so they come later.
