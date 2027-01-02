# Build plan: layout and milestone 1

The [project charter](PROJECT-CHARTER.md) and [scope guardrails](SCOPE-GUARDRAILS.md) define core completeness gates and the scope-expansion policy. Follow current functional-beta priorities and task ownership; the gates add acceptance evidence, not a new implementation milestone.

Written before any Go code exists, so the first build session starts from agreed structure. `docs/DESIGN.md` wins where the two differ. Items marked **(proposal)** are not yet decided; change them freely before milestone 1 starts. Ian's decisions are recorded at the end.

## Repository layout

Packages are named after what they own, not after layers. There are no `models`, `utils` or `common` packages. Everything app-specific lives under `internal/`, so nothing is a public Go API by accident.

```
cmd/curator/              main: read config, open DB, run migrations, start jobs + HTTP, shut down cleanly
internal/
  config/                 settings from env (and later the settings table); defaults live here
  db/                     open by DATABASE_URL scheme, dialect differences, transactions
    migrations/           goose SQL files, embedded, PostgreSQL
  jobs/                   DB-backed job queue: enqueue, claim, heartbeat, retry, fail with a reason
  server/                 net/http server, router, middleware, serves the embedded UI
  health/                 health checks; feeds /api/v1/health and the System screen
  # later milestones, one package per domain (names are a guide, not a contract)
  parser/                 release-name parsing (scene, anime absolute, fansub, CRC32, batches)
  metadata/               provider clients (tmdb, tvdb, anilist, ...) + ID mapping + DB cache
  library/                series, movies, episodes, root folders, linked films, adopt in place
    nfo/                  local NFO metadata reading, validation and interoperable writing
  customformat/           TRaSH CF schema, regexp2 matching, sync
  decision/               decision engine and stored traces, release tester
  indexer/                Prowlarr / Jackett / NZBHydra2 sync, Newznab/Torznab feeds
  downloadclient/         SABnzbd, qBittorrent, ... ; move after seeding
  probe/                  ffprobe runner and stored probe JSON
  naming/                 Sonarr-compatible token engine, rename
  processing/             FileFlows round trip
  compat/sonarr, compat/radarr   Sonarr/Radarr-shaped APIs and webhook payloads
  auth/, remote/          users/roles/OIDC; tsnet node
web/                      UI source; embed.go exposes the built files to server via go:embed
testdata/                 release-name corpus, CF fixtures, sample media trees
deploy/                   Dockerfile, example compose file
docs/                     DESIGN.md, this plan
design/                   mockup (sample data only)
.github/workflows/        CI
```

Rules for the layout:
- Transport (`server`, `compat/*`) parses and renders. Domain packages hold the rules and their own queries (in a `store.go`); `db` owns connections, dialect and migrations. A rule such as "a linked film is owned by the movie library" lives in one domain package, never in a handler.
- Interfaces are declared by the package that uses them, and only where there is a real seam: provider clients, download clients and the clock in tests. Don't add an interface just so something can be mocked.
- Jobs are the only background work. A domain package registers job kinds with `jobs` and never starts its own goroutines that hold state. (This follows from "the database is the only state".)

## Stack choices for milestone 1

| Need | Choice | Why |
|---|---|---|
| Go | Current stable (1.27 at the time of writing), pinned in `go.mod` | |
| Postgres driver | `github.com/jackc/pgx/v5` via `database/sql` (`pgx/v5/stdlib`) | bun and goose both take a `*sql.DB`; pure Go, so `CGO_ENABLED=0` |
| Migrations | `github.com/pressly/goose/v3`, SQL files embedded with `embed.FS`, `Provider` API with a Postgres session lock | Named in DESIGN.md; no package globals |
| Query layer | `github.com/uptrace/bun` with `pgdialect` (decided by Ian, 2026-12-14) | Use it from task 2 on. |
| Router | **(proposal)** standard library `http.ServeMux` (method + path patterns) | Enough for health and the API shapes; add a router later only if Sonarr-compatible paths need it |
| Logging | `log/slog`, JSON in the container, text in dev | |

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `DATABASE_URL` | none, required | `postgres://…` or `postgresql://…`. Kept unprefixed: it is the conventional name |
| `CURATOR_PORT` | `5500` | 5000 is often taken on home servers |
| `CURATOR_BIND` | `0.0.0.0` | |
| `CURATOR_CONFIG_DIR` | `/config` | tsnet state, logs |
| `CURATOR_LOG_FORMAT` | `text` | `json` in the container |
| `PUID` / `PGID` | `1000` / `1500` | Handled by the container entrypoint, not by Go |

Everything else a user configures lives in the database and is edited through forms.

## Milestone 1: skeleton that runs on both databases

Goal: `curator` starts and migrates PostgreSQL. It runs jobs that survive a restart, answers `/api/v1/health`, and CI proves all of this against PostgreSQL. There is no media logic yet.

Dependency order: config → db → migrations → jobs → server/health → embedded UI → CI → container. CI is useful from task 3 onwards, so it can be pulled earlier.

### Task 1: Module, entrypoint and config (S)
- `go.mod`, `cmd/curator/main.go` and `internal/config`.
- Accept: `curator --version` prints the version. Config loads from env with the defaults above, and an invalid `DATABASE_URL` or port fails at startup with a readable message.
- Verify: `go build ./...` passes. Table-driven tests for config parsing.

### Task 2: Database open and dialect (S)
- `internal/db`: open PostgreSQL through pgx, check the server is 18 or newer, and hand out bun. `db.NewID()` makes UUIDv7 primary keys.
- Accept: tests open and ping the server; uuid, jsonb, timestamptz and boolean values round-trip; an unreachable server's error hides the password.
- Verify: `go test ./internal/db/...` with `TEST_DATABASE_URL` set.

### Task 3: Migrations (S)
- goose with embedded SQL in `internal/db/migrations`, run at startup. The first migration creates `jobs` and `settings`.
- Accept: running up and then down on an empty DB works. Running it again is a no-op. Two processes starting at once don't both migrate. Startup refuses a DB that is newer than the binary and says why.
- Verify: a migration test runs every file up, down and up again.

**Checkpoint A:** build, vet and tests pass against PostgreSQL locally. Review with Ian before the queue.

### Task 4: Job queue (M)
- `internal/jobs`: `Enqueue(kind, payload, runAt)`, workers that claim with a lease, heartbeat, and complete or fail. Failures are retried with backoff and record a human-readable `last_error`. A claim whose lease has expired is reclaimed after a crash.
- Workers claim with `FOR UPDATE SKIP LOCKED`.
- Accept: a job survives a restart mid-run and runs again. Two workers on Postgres never claim the same job. Every failed job has a reason.
- Verify: tests against PostgreSQL, including a concurrent-claim test and a kill-and-restart test.

### Task 5: HTTP server and health (S)
- `internal/server` and `internal/health`: `GET /api/v1/health` returns the DB reachable status, migration version, queue depth, oldest pending job and version. Graceful shutdown drains jobs and HTTP.
- Accept: health returns 200 with JSON when healthy, and 503 with the failing check named when not. SIGTERM exits cleanly within a timeout.
- Verify: `httptest` tests and a manual `curl localhost:5500/api/v1/health`.
- **Done (2026-12-15).** `internal/health` runs three checks: `database` (ping, PostgreSQL version), `schema` (database version against the binary's latest migration) and `jobs` (pending, due, running, failed, oldest due). The response is 503 with `"failing": [names]` when any check fails; if the database is down, the other two are `skipped`. A long queue is reported but is not a failure, so Docker never restarts a container that is only busy. `internal/server` uses `http.ServeMux`, a panic recoverer, and `ReadHeaderTimeout` with no `WriteTimeout` (SSE comes later). `main` listens before it starts any work, so a busy port fails at startup and names `CURATOR_PORT`. On SIGTERM it stops HTTP and job claiming together, drains both, then closes the database. Tests: `httptest` for routes and codes, a real-socket drain test, health against PostgreSQL, and a subprocess test that sends SIGTERM to a real `curator`.

### Task 6: Embedded UI placeholder (XS)
- `web/embed.go` serves a static placeholder page at `/` from `go:embed`. The real UI is built in step 10 of CLAUDE.md.
- Accept: the single binary serves the page with no files next to it.
- **Done (2026-12-15).** `web/dist/` (index, CSS and a script that shows live health) is embedded by `web/embed.go` and mounted at `GET /`, with a strict CSP, `nosniff`, and `no-cache` on the index. Unknown `/api/…` paths get a JSON 404, never the page. Checked by running the binary from an empty folder.

### Task 7: CI (S)
- GitHub Actions: `gofmt` check, `go vet`, `staticcheck`, `govulncheck` (security baseline), and `go test -race`, against a PostgreSQL 18 service container.
- Accept: a red migration or a failing test fails the PR.
- Done (2026-12-15): `.github/workflows/ci.yml`. Three jobs: checks (gofmt, `go mod tidy -diff`, vet, staticcheck, govulncheck), tests on PostgreSQL 15 and 18 (`postgres:N-alpine` services, `TEST_DATABASE_URL`; Actions sets `CI`, so DB tests fail instead of skipping), and the design tool tests plus `--check`. Actions are pinned by commit SHA; staticcheck and govulncheck by version. Since 2027-01-01 tests run on PostgreSQL 18 only (Ian). To make a red run block merging, mark the jobs as required checks in the branch protection for `main`.

### Task 8: Container (S)
- `deploy/Dockerfile` (static binary, non-root, `PUID`/`PGID` 1000/1500, port 5500, `/config` volume) and an example `compose.yaml` with Postgres.
- Docker first: the image also carries pinned BtbN ffmpeg/ffprobe, CA certificates and tzdata, and a `HEALTHCHECK`; logs go to stdout.
- Accept: `docker compose up` on mediamouse gives a healthy `/api/v1/health` against the bundled Postgres.
- `PUID`/`PGID` (Ian, 2026-12-15): the entrypoint starts as root, creates or adjusts the user and group to those IDs, makes `/config` theirs, then drops privileges (`setpriv`/`su-exec`) before running `curator`, as linuxserver.io images do. Without them it runs as 1000:1500.
- Stop grace: the job runner drains for up to 30 s and HTTP for up to 10 s, but Docker kills after 10 s by default. The example compose file sets `stop_grace_period: 45s`.
- Done (2026-12-16): `deploy/Dockerfile`, `deploy/entrypoint.sh`, `deploy/compose.yaml`, root `.dockerignore`, and `curator -healthcheck` for the `HEALTHCHECK`. Every stage is Debian (golang:1.27.5-trixie build, debian trixie-slim runtime), pinned by digest; no Alpine (Ian, 2026-12-16). ffmpeg and ffprobe come from BtbN FFmpeg-Builds (GPL, 9.1 series), pinned to a dated autobuild and checked against its sha256 for amd64 and arm64; `FFMPEG_MIRROR` can point the download at a local copy. Both are kept although Curator does not encode (Ian: better to have it). The entrypoint drops to the numeric `PUID:PGID` with `setpriv` instead of creating a named user, honours `UMASK` (default 022), and runs as given when started with `user:`. CI builds the image without pushing.
- Build the image locally only. CI starts publishing images once the web UI does enough to be worth testing (Ian, 2026-12-14), not in milestone 1.

**Checkpoint B (end of milestone 1):** all of the above is green in CI. Then pick up build step 2 (release-name parser), which has no dependency on metadata and can start straight away.

## Milestone 2: release-name parser (build step 2)

Ported from Sonarr and Radarr, then improved where they misparse (Ian, 2026-12-16). Names and scores must come out as TRaSH-Guides (first) and Dictionarry (second) intend; see DESIGN.md "Custom formats" and `testdata/parser/README.md`.

Packages:
- `internal/parser/rx`: regexp2 with .NET options and a per-match timeout (indexer names are untrusted).
- `internal/parser/quality`: one Curator quality list with stable keys, mapped to Sonarr's and Radarr's IDs (they clash), source/resolution/modifier, revision. `ParseSeries` follows Sonarr, `ParseMovie` follows Radarr.
- `internal/parser/language`: one language list mapped to each app's IDs (custom formats use them), with Sonarr and Radarr parsing.
- `internal/parser`: episode titles and paths (Sonarr), movie titles, years and editions (Radarr), release groups, hashes, title normalisation; one entry point per library mode that fills in quality and languages.

Corpus: every case from the upstream parser fixtures, plus Curator cases for names upstream gets wrong. Each deliberate difference records the upstream result from the app's `/api/v3/parse` and why. Later, the CI compatibility suite runs the same names through real Sonarr/Radarr.

Not in this step: matching a parse to a title in the database (Sonarr's ParsingService), which needs metadata (step 3) and libraries (step 4).

- Done (2026-12-16): about 3,500 corpus cases across `testdata/parser/*.json`. Every ported case passes, and the parser was compared with live Sonarr 5.0.0.3119 and Radarr 7.1.1.11035 (`/api/v3/parse`) on several thousand names: quality, languages, titles and numbers match except the recorded Curator fixes (anime batches and specials, native plus Latin titles, Chinese/Japanese fansub forms, fansub anime movies, multi-season packs, and BR-DISK for "[BD 1080p HEVC]" encodes). Hardened after review: names over 300 characters and names with NUL are refused, each regex match times out at about 25 ms, one parse stops after about 200 ms, and episode ranges over 1,000 (100 seasons) are refused.

## Milestone 3: metadata (build step 3)

Providers: **TMDB, TVDB and AniList, plus the Anime-Lists and Fribb ID mapping lists** (Ian, 2026-12-16). TVMaze, Trakt, MAL and Kitsu come later. AniDB: approved 2026-12-31, see Task 9. Users bring their own TMDB and TVDB keys; see DESIGN.md "Metadata providers" and `docs/metadata-providers.md` for terms and limits.

What this step delivers: given a search or a provider ID, Curator finds the title at each provider, stores it under one internal ID with every provider ID it maps to, caches the answers in PostgreSQL and keeps them fresh. Libraries, series and movies (step 4) build on it; nothing here touches files.

### Task 1: Encrypted secrets (S)
`internal/secrets`: AES-256-GCM, with a 32-byte key in `CURATOR_CONFIG_DIR/secret.key` (created 0600 on first start; Curator refuses to start if it exists but is unreadable or the wrong size, and says so). Table `secrets (name, ciphertext, updated_at)`, the name bound in as associated data so a value can't be moved to another name. Env overrides (`CURATOR_TMDB_API_KEY`, `CURATOR_TVDB_API_KEY`, `CURATOR_TVDB_PIN`) win over stored values. Values never reach logs or errors. Losing the key file means re-entering keys, not losing the library; the error says so.
- Done (2026-12-16): migration 00002, `internal/secrets`. The key file is written to a temporary file and hard-linked into place, so two processes starting at once agree on one key. `config` reads the override variables (an empty one is an error like any other) and never prints their values. Startup checks the key, so a broken config volume stops Curator at once. README and `deploy/compose.yaml` explain the key file and the override variables.

### Task 2: Provider HTTP plumbing (S)
`internal/metadata/provider`: one HTTP client per provider with a timeout and a response size cap, a rate limiter per provider (TMDB about 40/s, AniList from its `X-RateLimit-*` headers, TVDB conservative), `Retry-After` and backoff on 429 and 5xx, and errors that name the provider and what to do ("TMDB rejected the key: check CURATOR_TMDB_API_KEY or Settings → Metadata providers"). Limiter state lives in memory: it's not important state, and a restart starting slow is fine.
- Done (2026-12-16): `internal/metadata/provider` on `golang.org/x/time/rate`. A 429's `Retry-After` pauses every call to that provider; a wait over 60 s returns `ErrRateLimited` with the time, so a job reschedules instead of holding a worker. An `Inspect` hook lets a client slow down from its provider's own headers. Errors carry kind sentinels (`ErrAuth`, `ErrNotFound`…) and never the query string or headers.

### Task 3: Schema: internal IDs, provider IDs, cache (M)
Migration with `metadata_items` (internal uuid, kind series or movie), `metadata_ids` (item, provider, provider ID; unique per provider and kind, so one TMDB ID can't belong to two items), and `metadata_cache` (provider, resource, ID, language, payload jsonb, fetched_at, refresh_after). Merging two items when an ID shows they're the same title goes through one function that records why.
- Done (2026-12-16): migration 00003, `internal/metadata` (`ids.go`, `cache.go`, `model.go`). An ID's kind must match its item's (composite foreign key). `Resolve` runs under one advisory lock, folds newer items into the oldest, and records each merge; an old Curator ID still resolves through `metadata_merges`. A title may hold several AniList, AniDB, MAL or Kitsu IDs (anime seasons), but only one TMDB, TVDB, IMDb, TVMaze or Trakt ID: a merge that breaks that is refused as a conflict. Cache rows past `expires_at` are never served and the sweep deletes them. `model.go` holds Curator's own title, season, episode, artwork and ordering types that every client returns.

### Task 4: TMDB client (M)
Search TV and movies, details with alternative titles, translations and external IDs, seasons and episodes, episode groups (absolute and the other orderings), `/find` by IMDb or TVDB ID, collections, and the change feeds. Normalised into Curator's own types, not TMDB's JSON.

### Task 5: TVDB client (M)
Login with key and optional PIN (the token lasts a month; renewed on 401), search, series and movie extended records, episodes by season type (default, official, dvd, absolute, alternate…), `/search/remoteid`, artwork, translations, and `/updates` (at most 90 days back; older installs refresh tracked titles one by one).

### Task 6: AniList client (S)
GraphQL search and media by ID: romaji, English and native titles, synonyms, format, episode count, season and year, `idMal`, relations (sequels, prequels, side stories) and external links. Stores only what was looked up (AniList forbids bulk mirroring).

### Task 7: Anime ID mapping lists (S)
Daily job downloads Anime-Lists `anime-list-master.xml` and Fribb `anime-list-full.json` (with ETag, size cap and checksum logging) into tables, keeps the previous copy if a download is broken, and answers "what are this title's other IDs" and "which TVDB season and offset is this AniDB entry". Hand-made overrides win.
- Done (2026-12-16): parsers and index in `internal/metadata/animelists`; storage and job in `internal/metadata/mappings` (its own package because `animelists` imports `metadata`; the service sees it through `metadata.AnimeIDs`). Migration 00004 stores each list's raw body with ETag, sha256 and entry count, plus `anime_mapping_overrides`. Job `metadata.mapping_lists.download` runs daily at a random minute; a 304 only moves `checked_at`, and a body that doesn't parse or has under half the stored entries is refused (the job fails with the reason, the previous copy stays). The in-memory index is a derived cache, rebuilt from the rows at startup and after each download; with no list stored, lookups return nothing and say why. For a series the lists add AniDB/AniList/MAL/Kitsu IDs and the TVDB and TMDB series; for a movie the TMDB film and IMDb ID when the entry names one film. Overrides win: one that sets an AniDB, AniList, MAL or Kitsu ID another entry holds takes it from that entry (which then says so). An override that's invalid, or a row that can't be read, is left out alone with a note (`Mappings.Notes`); the rest still apply, and startup never stops on one. `AddOverride` checks and inserts in one transaction under an advisory lock. A stored list that no longer parses is left out with a note, and its next download sends no ETag (and skips the half-the-entries check), so it can't get 304 forever.

### Task 8: Lookup and refresh (M)
`metadata.Lookup` (search across a library's provider priority list, or resolve any provider ID to an item with all its IDs) and refresh jobs: TMDB change feed nightly, TVDB `/updates` nightly, and a sweep that refreshes anything older than its limit (TMDB under 6 months, as its terms require) or drops it if it's no longer used. Every skip or failure records a reason.
- Done (2026-12-16): `metadata.Service` (`service.go`, `library.go`, `refresh.go`), built in `main` from the store, the secrets store, the four clients and the mappings. `Search` asks a library's providers in priority order (setting `metadata.priority`; defaults TV tvdb, tmdb; Anime anilist, tvdb, tmdb; Movies tmdb; Anime Movies anilist, tmdb) and returns every usable provider's results, with each skipped provider and its reason (no key, error) and any answer served stale; it also takes `tmdb:`, `tvdb:`, `anilist:`, `imdb:tt…` and bare `tt…`. `Get` caches Curator's own `Title` JSON (TMDB refresh 7 d / expire 180 d, TVDB 7 d / 365 d, AniList 3 d / 90 d; searches 6 h / 24 h), serves a stale copy when the provider fails, and stores the provider's and the lists' IDs in one transaction (`ResolveFrom`), so a conflict writes nothing. IDs from the lists that clash with the provider's own (or lists giving one title two TMDB or TVDB IDs, as real lists do) are left out with a note in `Item.Notes`; only a clash among the provider's own IDs is a conflict. `Store.Unlink` records the removal in `metadata_rejected_links` (reason, default "removed by user"; carried over on merges), so later lookups never link that ID to that item again and say why; `RemoveRejection` undoes it. A cache hit is checked against the kind asked for (AniList's key has none). `Episodes` caches per series, ordering and language, and returns the reason when it serves a stale copy. Jobs `metadata.refresh.changes` (TMDB feeds within 14 days, TVDB `/updates` within 89; older or first runs skip the feed with a note) and `metadata.refresh.sweep` (deletes expired rows, re-fetches up to 500 stale or near-expiry titles an item still uses) record what they did in settings. The sweep leaves out, in SQL, rows of providers without a key and rows in a language Curator no longer uses (counted as skipped, with a note), so they never take the budget. A failed re-fetch sets `refresh_after` 1, 2, 4… days on (at most 32, never past `expires_at`, which it doesn't touch) and counts `failures`; a 404 also flags the title in `metadata_dropped` with the providers that still list it (`Store.Dropped`), cleared when a later fetch finds it. Provider pauses (`Retry-After`, `Inspect`) are capped at 1 h. `jobs.EnsureScheduled` and `jobs.ScheduleNext` keep one queued run per recurring kind. Part of this step: `Title.Certifications` (TMDB and TVDB), provider `AllowNotModified` and `ErrorDetail` (AniList keeps its GraphQL error message). No HTTP endpoints yet.

### Task 11: separate source for seasons and episodes (M)
Approved by Ian, 2027-01-01. Rules in DESIGN.md "Separate source for seasons and episodes"; handoff in `docs/EPISODE-SOURCE-HANDOFF.md`.
- Built: migration 00031 (`titles.episode_provider`, `titles.episode_id`, `episode_source_reviews`), `internal/library/episode_source.go`, `Title.EpisodeSource()`, `PreviewEpisodeSource`, `GET`/`POST /api/v1/episode-source`, jobs `library.episode-review` and `library.episode-apply`.
- Then (branch `source-dropped`, docs/SOURCE-DROPPED-HANDOFF.md): a series can change to AniList or AniDB with its folder tag and go back to its own entry, and a daily refresh of every title that warns when a source drops a title or its episodes. Migration 00032 (`titles.source_issue`, `titles.source_warning`), `internal/library/entry_source.go` and `refresh.go`, jobs `library.refresh` and `library.refresh-title`.
- Next, not started: the same choice for artwork, for names and dates, and for the description.
- Suggested by Ian, 2027-01-01, each its own task: TVmaze, Trakt (lists), and sources for Asian dramas. MyDramaList only with an official API key; no scraping.

### Task 9: AniDB (M)
Approved by Ian, 2026-12-31. A persistent limiter, the offline title list, episodes for AniList titles, and settings. Rules in DESIGN.md "AniDB".
- Built; its first run against AniDB (2027-01-01) ended in a ban, so the pace was cut: migrations 00029 and 00030, `internal/metadata/anidb` (`limit.go`, `client.go`, `parse.go`, `titles.go`, `plan.go`), `internal/library/anidb.go`, `GET`/`POST /api/v1/anidb`. Job `metadata.anidb.queue` runs every 30 seconds, `library.anidb-episodes` after an answer. Registered as `curatorclient`, version 1 (Ian, 2027-01-01). Handoff: `docs/ANIDB-HANDOFF.md`.

Tests: providers are tested against recorded responses served by `httptest`, so CI needs no keys. A separate live test runs only when `CURATOR_TEST_TMDB_API_KEY` / `CURATOR_TEST_TVDB_API_KEY` are set and is never run in CI.
- Built (2027-01-01): episodes numbered by AniList itself while AniDB has none, `internal/metadata/anilist/episodes.go` and `syncAniList` in `internal/library/anidb.go`; job `library.anilist`. No migration. See `docs/ANILIST-EPISODES-HANDOFF.md`.

## Milestone 4: libraries, titles and adopting files (build step 4)

What this step delivers: the four libraries with their root folders; series (seasons are derived from episodes), episodes and movies stored under the internal IDs from step 3; linked films; and adopting existing folders in place (files recorded where they are, nothing moved or renamed), with every folder or file it can't place kept with a reason. No HTTP endpoints or UI yet; naming, ffprobe and renaming are step 7, downloads step 6.

Decisions (Ian, 2026-12-17):
- **Auto-adopt sure matches only.** A folder is adopted without asking when its path has a provider ID tag (`{tmdb-…}`, `[tvdb-…]`, `[anidb-…]`, `[anilist-…]`, `{imdb-tt…}`), or its normalised title and year match exactly one result. Everything else is "Needs you" with the reason.
- **Adopted titles are tracked, all episodes.** A Sonarr/Radarr migration (later) keeps its own tracked state.

Decisions from the designs (no question needed):
- The four libraries are fixed (TV, Anime, Movies, Anime Movies); they're the `metadata.Library` values, not a table.
- A library has several root folders (Files screen, EditSelected). A title's folder must sit under some root folder, not necessarily its own library's (Migrate puts tagged anime under `/tv`).
- Tracking modes: all, future, first season, none; plus a tracked flag per episode. Seasons have no tracked flag of their own.
- Linked films go to the movie library matching the parent (DESIGN.md "Linked films"): Movies for TV, Anime Movies for Anime. The Migrate mockups' "become linked films on Anime Movies" only covers anime series.
- A file may have no episode yet (pending, or "Needs you"); a file may cover several episodes.

### Task 1: Root folders and confined paths (S)
Table `root_folders` (library, container path, unique). `internal/library`: add, list, remove (stops using it, deletes nothing), and a check per folder: exists, is a directory, writable, the volume it sits on, free space, and whether it shares a filesystem with another path (hardlinks). One helper confines every path Curator touches: resolve symlinks and `..`, then require it under a root folder, or refuse with the reason.
- Done (2026-12-17): migration 00005, `internal/library` (`paths.go`, `rootfolders.go`, `fscheck.go`). Root folders may not overlap (also through symlinks); adding one is serialised with a table lock. A root folder can't be removed while titles live in it. `Confiner` resolves symlinks and `..` before checking a path; `CheckFolder` reports existence, writability, the volume from `/proc/self/mountinfo` and free space; `HardlinksWork` makes a real test link and names the compose fix on EXDEV.

### Task 2: Titles, episodes, files (M)
Tables for titles (series and movies: library, metadata item, metadata source, folder, tracking, added), episodes (season, number, absolute, provider episode ID, air date, tracked, pending), media files (path, size, modified time, the release name and what the parser read from it) and a file-to-episode link. Store functions to add a title, read it back with its episodes and files, and change tracking.
- Done (2026-12-17): migration 00006, `titles.go`. One title per metadata item and per folder; a race between two adds is refused with a reason (`db.IsUniqueViolation`). Episodes and files cascade with their title; a file can only hold its own title's episodes (composite keys). `media_files.probe_needed` marks files ffprobe hasn't read as they are now. `metadata.Store.OnMerge` hooks let a title (and linked films) follow its metadata item when two merge; two library titles that turn out to be one stop the merge with the reason.

### Task 3: Episodes from metadata (S)
Fill and refresh a series' episodes from `metadata.Service.Episodes` in the title's ordering, keeping Curator's own fields (tracked, file links). Episodes the provider drops are kept while a file points at them, with a note. Tracking mode applies to new episodes.
- Done (2026-12-17): `episodes.go`, `service.go`. Episodes match by provider episode ID, then by slot; swaps are safe. A pending episode (made for a file the provider didn't list yet) is filled in, and a listed episode moving onto a pending slot takes over its files. Specials are never tracked by default. `Service.Add` and `Refresh` fetch through `metadata.Service`; failing episodes don't lose the title.

### Task 4: Linked films (S)
Find specials that are movies (anime-lists mapping to a TMDB movie, TVDB→TMDB, a manual link), store the link with its source, and unlink or link again. A linked special is not tracked on the series.
- Done (2026-12-17): migration 00007, `films.go`. Sources: TVDB's episode `linkedMovie` (in the v4 spec's `EpisodeBaseRecord`; now `metadata.Episode.Film`), the anime lists (an entry with one TMDB film that maps to a special in the series' default order), and manual. TVDB wins when both name a special. A manual link or unlink is never replaced automatically (an unlink is kept as a row). The film is stored as a metadata item (no fetch). A linked special isn't tracked and can't be; unlinking tracks it again if the series is.

### Task 5: Reverse parsing of library paths (M)
Read a title folder and its files under any naming scheme: ID tags in the path win, then folder name and year, season folders, episode numbers (absolute for anime). Normalised comparison (Unicode folding, case, punctuation, leading "The", year) to find an existing title or folder. Table-driven tests over real folder layouts (Sonarr, Radarr, Medusa, Plex `{tvdb-}` folders, scene, fansub).
- Done (2026-12-17): `reverse.go`. ID tags in Plex, Sonarr, Radarr and Jellyfin forms (`{tvdb-}`, `[tmdbid-]`, `[tvdbid=]`, `[anidb-]`, `[anilist-]`, `{imdb-tt}`), the nearest winning in the initial implementation (since Task 8 all are read and must agree). Folder names: "Title (Year)" first, then release-style names through the parser; a bare year is never taken from a title ("1923", "Blade Runner 2049"). `MatchKey` folds accents, case, "&", apostrophes, punctuation and a leading article. Files: a `Specials` folder is season 0; in anime, a bare 3–4 digit number the release rules read as season and episode ("One Piece - 1071" → S10E71) is read as the absolute number. Extras folders and suffixes (Plex/Jellyfin) and samples are skipped with the reason.

### Task 6: Adopt a folder and scan a root folder (M)
Jobs: adopt one folder, and scan a root folder for folders no title owns. Match with the rules above, record titles and files in place, link files to episodes, and record anything else as "Needs you" (folder or file, the reason, candidate titles). Nothing on disk changes.
- Done (2026-12-17): migration 00008 (`unmatched`: the "Unmatched files" list), `adopt.go`, `jobs.go`. Jobs `library.adopt` and `library.scan`. A tag is looked up in the library's provider order (an AniDB tag through the anime lists). Without a tag, the first provider in the library's order that has the exact name decides (since task 10: all providers' answers have to agree); a folder year must equal the result's year. Unmatched folders keep up to five candidates. Files are placed by season and episode (unlisted ones become pending episodes), absolute number or air date; anything else is an unmatched file of its title. Symlinks leading out of the root folders are skipped with a note; hidden and NAS housekeeping folders are ignored. A scan forgets entries for folders and files that are gone.

### Task 7: Rescan (S)
A rescan job per title and per library: new files are recorded, missing files are marked (what happens next follows the "When a file disappears" setting, default: mark it wanted), changed size or modified time is noted for ffprobe later.
- Done (2026-12-17): `rescan.go`, jobs `library.rescan-title` and `library.rescan-library`. A gone folder (unmounted volume) marks files missing and deletes nothing. Only the default behaviour exists yet (a missing file doesn't count as having its episode); the "When a file disappears" setting comes with the settings screens. Unmatched files are tried again on every rescan, so they're placed once the provider lists their episodes.

### Task 8: Provider IDs in files and folders (M)
One reader for the ID tags in names, for all four libraries: IMDb, TMDB, TVDB, AniDB, AniList, MyAnimeList and Kitsu, as `provider-ID` or `providerid-ID` (also `=` and `:`), in brackets, braces, parentheses or between separators, in any case, and a bare `tt1234567`.
- Done (2026-12-25): `internal/parser/provider_ids.go`. `ExtractIDs` reads a name, `ExtractPathIDs` a Linux or Windows path below a library root. Both return every distinct ID, nearest first, with each place it was found (input, component, tag, offsets, level, and whether that is the name itself, a season folder or another folder). Pure functions: no database, network or disk.
- They only report. IDs that disagree are all returned, and none is typed as movie, series, season or cour: the library and metadata domains decide.
- Never an ID: a number without a label, zero, more than 10 digits, over 32 bits (IMDb excepted), or any part of a malformed ID (`{tvdb-12345abc}`, `{tvdb-123-456}`). `tt` IDs need 7 to 10 digits; a labelled number (`imdb-133093`) becomes `tt0133093`. Unbracketed `mal-5` and `kitsu-5` aren't tags, because `Kitsu-01.mkv` is an episode.
- `StripIDs` gives the working title without tags. The episode and movie parsers use it, so a tag is no longer read as part of the title, a year, an episode number or a release group; `ReleaseTitle` keeps the tags. Differences from Sonarr and Radarr are recorded in the corpus (`*provider-ids.json`).
- Done (2026-12-25): `internal/library/identify.go`. `Evidence` is one ID with where it was found (title folder, season folder, other folder, file), its origin, the name it was in and the tag as written. `Service.Identify` takes evidence from any origin, so an NFO reader only has to supply more of it. The evidence is stored with files and unmatched entries (`parsed`, no migration).
- Every ID on a folder must lead to the same metadata item, through `metadata.Service` and, for AniDB, AniList, MyAnimeList and Kitsu, the anime lists; several seasons' IDs on one series agree. Anything else is "Needs you" with the reason and candidates: different titles, an ID for two titles, an ID looked up in vain beside a good one, a link the user removed, or the wrong kind. TMDB and TVDB number movies and series separately, so when the folder's name fits the other kind's title and no other provider backs the ID, it isn't taken. An ID Curator has no way to look up is only noted.
- An untagged folder is identified by the tags on its season folders and files (in a series folder, only file tags found on two or more files, since one may be an episode's), then by name.
- New files are checked against the title they sit in, on adoption and rescan. A file whose own ID names another title, another episode, or nothing Curator can find becomes an unmatched file. Files already recorded aren't checked again.
- A bare anime number under one season's ID may count from that season. When that and the absolute number are different episodes, the file is "Needs you".

### Task 9: Local NFO metadata (M) — implemented, PostgreSQL 18 library tests passed

NFO read/write is part of milestone 4, not a later media-server integration (Ian, 2026-12-24). Only explicitly enabled sidecar writes may change the filesystem during adoption; media files themselves remain untouched. See DESIGN.md "Local metadata (NFO read and write)".

- **NFO codec:** `internal/library/nfo` reads and writes Kodi-style movie, show, season and episode metadata, including provider-qualified IDs, legacy ID tags and recognised URL-only references. Use fixtures for Jellyfin/Kodi and representative existing manager exports; keep the codec free of filesystem and database dependencies.
- Implemented (2026-12-24): `internal/library/nfo` bounded XML/URL reader, UTF-8 exporter (full or identification-only), scoped candidate discovery, read fingerprints and protected, atomic write helpers. Synthetic fixtures cover movies, shows, specials and multi-episode files; unknown fields and user values remain intact during explicit fill-missing updates. See the package README for the integration contract and filesystem limitations.
- **Library scanning:** the library domain discovers applicable sidecars in configured roots, records provenance/fingerprints, and passes validated IDs to metadata resolution before reverse parsing. Preserve anime cour/absolute numbering and multi-episode file associations. Queue ambiguous or conflicting matches without destructive operations.
- **NFO export:** persist the per-library settings, queue writes after successful adoption/import or metadata changes, preserve pre-existing third-party NFOs by default, and support explicit regenerate/export. Reuse the same sidecar association rules for later naming, move and FileFlows jobs. Keep export errors separate from media ownership and file-import status.
- Implemented (2026-12-25): `nfo_index.go`, `nfo_episodes.go`, `nfo_review.go` and migration 00009 integrate sidecar evidence with the Task 8 resolver. Movie/show IDs and anime cour IDs are reconciled as title evidence; episode IDs are checked only against the title's listed episodes. Explicit episode numbering can identify an otherwise opaque filename; conflicting numbering or IDs require review. Already-recorded media keeps its associations while changed NFOs are reviewed. The PostgreSQL index stores full parsed sidecar evidence, fingerprints, read errors and separate export ownership/status; unchanged valid snapshots reuse parsed records. `nfo_export.go` provides preview, manual protected export, preview-approved fill-missing, regeneration of owned sidecars, and a per-title/bulk job API. Per-library read defaults on; automatic writing defaults off until explicitly enabled, to avoid writing across an existing collection on upgrade. Enabled adoption, rescan and metadata refresh queue independent export jobs; naming, downloader imports and FileFlows will use these hooks when implemented.
- Verification (2026-12-25): Ian's ordinary race-enabled Go suite passed; his PostgreSQL 18 run initially passed all packages except two NFO integration tests (opaque multi-episode TV file and opaque anime cour file). Both titles resolved correctly, but the parser's folder fallback mistook a plain season directory's number for an absolute episode number. The parser now keeps a plain season folder from inventing episode numbers, and reverse parsing retains its season context for NFO validation. Both cases reproduce and pass in database-independent placement tests, with additional coverage for tagged season folders, numbered basenames and explicit conflicts. Integration fixtures cover all four library kinds, path/NFO conflicts, multi-episode associations, changed NFO review, automatic job enqueue, and protected/owned exports. When providers cannot resolve a new title, local sidecar evidence stays indexed and the folder stays Needs you rather than creating an unverified library identity. API/UI exposure is later, as planned.
- After the parser fix, `go test -race -count=1 ./...` passed locally, including the full parser corpus (DB-backed tests skipped without TEST_DATABASE_URL); `go vet ./internal/parser ./internal/library ./internal/library/nfo` passed.
- Ian reran `go test -race -count=1 ./internal/library` against disposable PostgreSQL 18 on 2026-12-25: PASS (8.892 s). Both previously failing integration tests now pass. Before merging, run the complete race-enabled suite against PostgreSQL 15 and 18 in CI; live Jellyfin/Kodi interoperability remains to be checked.
- Follow-up (2026-12-25): sidecars as other software really writes them no longer stop adoption. Read correctly now: Jellyfin's and Emby's `-1` season and episode in `tvshow.nfo`, zero runtimes, empty and zero IDs, `<seasonnumber>`, `<imdb_id>`, `<episodenumberend>` (whose ID may be any episode in the range), web addresses after the XML or several on their own (Sonarr, Radarr), and an XML header per episode. Scene NFOs in any encoding are "not metadata". DESIGN.md lists what stops a match and what is only noted. Curator's own unchanged export can no longer send a title to Needs you or block its own regeneration. Stored documents carry the reader's version (`nfo.ReaderVersion`) and are read again when it goes up. Checked against Jellyfin 12.4 offline: it read Curator's show, season, episode, two-episode and movie NFOs correctly, and Curator read the ones it wrote back. Also checked with samples from Ian's library (Emby/Jellyfin style). Kodi itself hasn't been tried.
- **Acceptance:** adopt a TV series, anime series, movie and anime movie with NFOs without renaming them; correctly resolve explicit provider IDs from files and ancestor folders even with misleading filenames and no NFO present; rebuild identity/index associations from surviving NFOs; report conflicting IDs; generate valid sidecars for Jellyfin/Kodi. Repeat scans and writes without duplicates or unnecessary changes, and confirm ID-bearing names produced by Curator round-trip to the same title. Test legacy/URL-only/scene NFOs, UTF-8 and XML escaping, malformed/oversized input, invalid IDs, multi-episode files, read-only roots, symlink escapes, concurrent edits, preservation of unknown tags, atomic updates and rename/replacement behavior. PostgreSQL tests cover provenance and identity resolution; filesystem fixtures cover read/write and recovery.

### Task 10: corroborating evidence and choosing providers (follow-up)
DESIGN.md "Corroborate like a curator" (Ian, 2026-12-28). A separate branch from M5.7. No migration, HTTP endpoint or screen, and `internal/library/nfo/` is unchanged.
- `parts.go`: an anime ID for one season or cour has to fit the episodes, for file, folder and NFO evidence alike. Decisions on releases (`internal/decision`) use the same rule, `OtherPart`.
- `source.go`: which linked provider a title gets its metadata from, by library order and completeness; `SuggestSource` for titles already in the library.
- `adopt.go`: matching by name weighs all providers' answers.
- `source_folder.go`: the tag in a title folder's name chooses the source, and follows it when it's changed.
- `source_change.go` and job `library.change-source`: `PreviewSource` and `ChangeSource`, the service side of the "Change metadata source" screen. `animelists.Index.Translate` maps an episode between TVDB and TMDB.
- Not here: the screen and its endpoints, "Keep old numbering" for a single file, and Undo beyond changing back.
- Results and limitations: [M4 identification handoff](M4-IDENTITY-HANDOFF.md).

### Planned: titles no provider has
DESIGN.md "Titles no provider has" (Ian, 2026-12-28): adding direct-to-video releases and own recordings by hand or from an NFO. It needs its own source, stored details and a migration, so it's a task of its own. When to build it is still open.

## Milestone 5: custom formats, guides, quality profiles and decisions (build step 5)

What this step delivers: both guides imported and kept up to date without losing the user's changes; quality profiles, built by hand or from a few plain answers; and one engine that gives any release name an explained verdict. No HTTP endpoints or UI yet, and nothing is grabbed: search and downloads are step 6, screens step 10.

Decisions (2026-12-25):
- **Dictionarry is imported natively.** Its database is a list of SQL operations in SQLite's dialect (493 when checked). Curator replays them in a throwaway in-memory SQLite, reads the result and stores that in PostgreSQL. The operations never run against Curator's own database, and SQLite never holds Curator's data, so "PostgreSQL only" still stands.
- **One guide per profile, unless the user chooses to mix** (Ian, 2026-12-27). The user picks TRaSH or Dictionarry in Settings. New profiles and recommendations use only that guide, beside the user's own formats; one profile can use the other guide, and mixing both in a profile is an explicit choice for advanced users. In a mixed profile, formats that overlap are detected and only one origin's score (task 5).
- **TRaSH is the default guide, and the user can change that** (Ian, 2026-12-25). The default guide is what new profiles and the wizard start from; any one profile can still start from the other. Changing it never alters existing profiles. Switching an existing profile to the other guide needs a preview the user reviews; that preview is later work, and until then a switch is refused (Ian, 2026-12-27).
- **Profile wizard:** the recommendation engine is built now, its screens in step 10.

Shared rules:
- Packages: `internal/customformat` (formats, matching), `customformat/trash`, `customformat/dictionarry`, `internal/guide` (storage, sync), `internal/profile`, `internal/profile/recommend`, `internal/decision`.
- Migrations, numbered now to avoid clashes: 00010 formats and guide sources, 00011 profiles, 00012 decision traces. All three are Claude's.
- One owner per package (the table in task 1). Changing another owner's interface needs a small pull request of its own first.
- Both start from `main`. Nobody starts task 3 or later until task 1 is merged.

### Task 1: Shared data structures (S) — Claude, first
- Types: `Format`, `Condition`, `Release` (parsed name, size, indexer flags, languages, release type), `MatchResult` with a reason per condition, `Profile`, `Verdict`, `Check`.
- `GuideSnapshot`: what both importers produce (formats, score sets, profiles, groups, conflicts, source revision).
- `Preferences` and `Recommendation`: what the wizard logic takes and returns.
- Migration 00010. Every format keeps its source (TRaSH, Dictionarry or the user), its guide ID, and the user's changes apart from the guide's own values. The default guide is a stored setting, TRaSH unless changed.
- **Acceptance:** Codex has reviewed the types; Sonarr and Radarr JSON reads and writes without loss, unknown fields included; the migration goes up, down and up.
- Written 2026-12-26. Codex's first review found four gaps, fixed the same day: ancillary guide changes, explicit profile edits, rename history, and conditions an app doesn't have. Three smaller validation gaps found by Graphify were closed too: preferred sizes, repeated formats in an overlap, and overrides. Merged in PR #18. The contract is below.

#### The contract
The Go doc comments are the full reference. This is what each package holds and the rules that aren't obvious from the types.

| Package | Task 1 types | Owner from here |
|---|---|---|
| `internal/customformat` | `App`, `Origin`, `Format`, `Definition`, `Edits`, `Condition`, `Flag`, `Release`, `MatchResult`, `ConditionResult`; `ParseArr`, `Definition.ArrJSON` | Claude |
| `internal/guide` | `Snapshot` (the `GuideSnapshot` above) and its parts, `Item`, `Source`, `Accepted`, `Change`; `Store.Default`, `Store.SetDefault` | Codex (storage and sync, task 3) |
| `internal/profile` | `Profile`, `Settings`, `Edits`, `QualityItem`, `Delay`, `Score`, `Overlap` | Claude |
| `internal/profile/recommend` | `Question`, `Preferences`, `Recommendation` | Codex |
| `internal/decision` | `Verdict`, `Check`, `FormatScore`, `Result` | Claude |

- **One app per item.** Every format, profile and score set belongs to Sonarr (TV, Anime) or Radarr (Movies, Anime Movies). An importer turns a Dictionarry item that serves both into two, each with only that app's conditions and scores.
- **Guide IDs** are unique per guide and app: TRaSH's `trash_id`; for Dictionarry the name, its only stable ID. A renamed item lists its old names in `RenamedFrom`, or the user's edits would be lost. The importer takes them from a faithful replay of the guide's own operations, never from similar names. Within an app and kind, two items can't claim one old name. The stored format keeps its UUID. If several stored formats fit one renamed item, the change is stored with `Blocked` set, and the user picks which one continues.
- **A format with no conditions is refused**, as it would match every release. Many Dictionarry formats have conditions for one app only (checked at `7f8638a`): the importer leaves out the empty half and records a `Problem`.
- **Conditions use Curator's names and units** (source `web`, sizes in bytes), never an app's numbers, which differ between the two. In a source condition an empty modifier means any: Radarr's Bluray includes remuxes, Sonarr's doesn't.
- **Conditions must suit the app.** `Validate` refuses a typed condition the app doesn't have (an edition in Sonarr, a release type in Radarr), in the guide's version and in the user's edits. An importer that meets one leaves out that format for that app, with a `Problem`: dropping just the condition would change what matches. One extension is allowed: a size or year with a single limit, which Curator evaluates itself but `ArrJSON` won't write.
- **Lossless JSON.** `ArrJSON` returns what `ParseArr` read, apart from key order and spacing. What Curator doesn't use stays in `Raw`. A condition it can't read becomes `unsupported` with a reason. A condition the app can't express is an error, never left out.
- **`Undecided` isn't "no match".** An unsupported condition or a timed-out pattern gives `Undecided`, and callers must handle it, or a blocking rule would fail open.
- **The user's changes stay apart.** Formats: `Definition` is the guide's, `Edits` the user's, `Effective()` the result. Profiles work the same way: `Settings` is the guide's, `Edits` the user's, `Effective()` the result. Scores: `Guide` and `User`. An edit stays the user's even while it equals the guide's value, until the user clears it; nothing works out edits by comparing values. An update that makes an edit unusable is shown to the user, and the edit kept.
- **Scores in a guide's profile are final.** The importer has already looked them up in the score set, falling back to the default set.
- **Best quality first** in `Settings.Qualities`; the apps' APIs list the worst first.
- **Every outcome has a reason**, and the `Validate` methods refuse one without. They don't compile patterns; that is task 2.
- **An override needs a failed check that can be overridden.** That is any check except title and episodes: the user may set aside their own rules, but not file a release under something it isn't. A wrong match is corrected first.
- **A preferred size lies within its limits.** A maximum of 0 means no limit, as in every Dictionarry size table at `7f8638a`.
- **An overlap lists each format once**, both among its formats and among those scoring.
- **Fetched isn't accepted.** `guide_sources` holds what the guide says; what Curator uses is in `custom_formats` (formats), `guide_accepted` (score sets, groups, conflicts, quality sizes) and, from task 5, the profile tables. Fetching writes only `guide_sources` and `guide_changes`. Recommendations get a `Snapshot` of accepted content.
- **Every kind of guide item is reviewable.** `Snapshot.Items()` splits a snapshot into items with stable IDs per app and kind; a conflict's ID is a hash of its formats. New content is compared with the accepted content. Content the user last skipped or undid isn't offered again until it changes. An accepted item may refer only to accepted items, so a change is applied together with the ones it needs, or refused with the reason.

Migration 00010 has four tables: `custom_formats`, `guide_sources`, `guide_accepted` and `guide_changes`, which has one row per item to apply or skip, with a reason once decided. The last two are there for task 3, which has no migration of its own. The default guide is the setting `guide.default`; no row means TRaSH.

Planned entry points, to be written in the tasks named:
- `trash.Read(fsys fs.FS, revision string) (guide.Snapshot, error)` (3) and `dictionarry.Read(schema, database fs.FS, revision string) (guide.Snapshot, error)` (4)
- `customformat.Evaluate(Format, Release) MatchResult` for one release; `NewMatcher(Format, FixesOff)` keeps the patterns compiled for many (2, written)
- `recommend.Questions() []Question` and `recommend.Recommend(Preferences, guide.Snapshot, []customformat.Format, *profile.Profile) (Recommendation, error)` (7)

### Task 2: Format evaluation (M) — Claude
- All conditions: title, group, edition, source, resolution, quality modifier, language, size, indexer flag, release type, year; with negate and required, grouped as Sonarr and Radarr do.
- .NET regex through `internal/parser/rx`. A pattern that won't compile is refused on save. One that times out is reported in the trace, never silently "no match", or a block rule could fail open.
- "Curator fix" layer: BR-DISK and Full Disc first, each switchable, with the original pattern and corpus cases.
- **Acceptance:** table tests for every condition type, and the corpus gives the formats the guides intend.
- Written 2026-12-26. What other packages need to know:
  - **Whoever saves a format calls `Definition.CheckPatterns()` after `Validate`**, and refuses it on an error. An importer leaves the format out, with a `Problem`. `Validate` still doesn't compile. A stored pattern that doesn't compile is `Undecided`, never "no match".
  - **A pattern that compiles means the same as in .NET.** Refused besides what .NET refuses: Unicode blocks (`\p{IsGreek}`), which the engine lacks, and syntax only the engine has (`\x{53}`, `\pL`, `(?u)`). Emoji count as two characters, as in .NET. Each match may take 100 ms.
  - **`NotMet` and `Met` are final.** They are returned only when no undecided condition could change them; otherwise the format is `Undecided` and names the condition.
  - **Unknown facts follow the apps:** an unknown size, year or original language isn't met, so it is met when negated. A missing release group matches no pattern; a missing edition matches as empty text.
  - **One difference from the apps:** for a file, they match a title pattern against the original release name and the file's current name. Curator matches only the name in `Release.Parsed`.
  - **Curator fixes** (`br-disk`, `full-disc`) are applied when matching and never stored in the format. Each is a setting, `customformat.fix.<id>`, on unless turned off (`Store.FixesOff`, `Store.SetFix`). A fix outranks the guide (Ian, 2026-12-27): it is tied to the format's guide ID and stays in effect when the guide changes its pattern. Only the switch, or the user's own edit of that pattern, sets it aside. `Format.Fix` gives the reason and the guide's current pattern to show, `Format.WhyNotFixed` why it isn't used; a match result says so too.
  - **Save an edited condition list with `Format.EditConditions`.** It records in `Edits.FixAt` which condition is still the guide's own, so a fix survives unrelated edits and later guide updates, and never touches a condition the user wrote. Once the user has replaced it, or Curator can't tell which one it was, the fix stays off, even if a pattern equals the guide's again. Only an explicit choice brings it back: `Format.AttachFix`, or clearing the list. A guide update writes only `Definition` and leaves `Edits` as they are.
  - **A renamed Dictionarry format keeps its fix** through `Definition.FormerIDs`: the importer copies `guide.Format.RenamedFrom` into it.
  - **An unreadable condition keeps its `required`.** If that is what can't be read, it counts as required, so the format can't be met without it.

### Task 3: TRaSH importer and sync (M) — Codex
- Follow the guide repo's `metadata.json`: formats, profiles, score sets, groups, quality sizes and conflicts, for both Sonarr and Radarr.
- The importer is a pure reader: folder or archive in, `GuideSnapshot` out. The archive is untrusted: limit size, file count and paths.
- Sync for both guides: a daily job downloads, compares and stores a reviewable change. Nothing applies until accepted. The user's scores and edits survive every update. Apply, skip and undo each record a reason. A broken or much smaller download keeps the old copy.
- **Acceptance:** every format in a pinned copy of the guide imports and compiles; an update after local edits keeps them.
- **In progress:** see [M5.3 handoff](M5-3-HANDOFF.md) for reader/sync implementation, pinned guide validation, passing focused PostgreSQL 18 integration tests before and after PR #20 review corrections (offer-again, partial score sets, scoped omissions, rename/removal safety, shrink confirmation), the M5.5 transactional preview boundary, and remaining CI/profile integration gates. Re-review follow-up: protect former names of unreadable items, review scored renames with matching score-set changes, expose transactional `AcceptedSnapshotTx` for profile creation, aggregate shrink warnings and retry incomplete same-SHA snapshots. M5.5 extends migration 00011 to allow `profile` in `guide_accepted`; M5.3 writes the accepted templates.

### Task 4: Dictionarry importer (M) — Codex
- Replay the schema, then the operations in numeric order, exactly as Profilarr does. In memory only, with no file access, `ATTACH` or extensions, and with time and size limits.
- Convert to `GuideSnapshot`, keeping Sonarr and Radarr scores apart.
- **Acceptance:** the result matches Profilarr's for a pinned revision; hostile operations fail with a reason and leave PostgreSQL untouched; the database's own pattern tests run.
- **In progress:** [M5.4 handoff](M5-4-HANDOFF.md) — isolated PCD replay, separate app conversions, actual Profilarr parity and download registration implemented; explicit custom-format survivor selection implemented; focused race tests on PostgreSQL 18, full race suite without a database and pinned parity suite pass; Claude independently validated PostgreSQL 15/18 and upstream history. PR #21 review fixes: verified SQLite heap cap, declined merge retirement handling, scoped unsupported conditions, logical-ID score recalculation contract, and explicit not-applicable omissions; re-review and green CI remain.

### Task 5: Quality profiles (M) — Claude
- Migration 00011: qualities and groups in order, upgrade-until quality and score, minimum score, smallest upgrade, language, delay, scores; a default per library and a profile per title.
- Refuse impossible settings, such as a minimum score above the upgrade-until score. A profile made from a guide's stays linked to it.
- **Mixing is explicit.** A profile keeps to one guide unless its `MixGuides` is on; saving one that uses both without it is refused.
- **Overlaps when guides are mixed.** Formats overlap when their conditions are the same. Pairs on a reviewed list, and pairs that nearly always match the same corpus names, are only warned about, since each can match what the other misses. Formats stay separate by origin, and the user decides which origin a profile uses where they overlap (Ian, 2026-12-27). It starts as the guide the profile was made from, or the default guide if it was built by hand. All of that origin's formats in the overlap score. A penalty is never left out for a milder score unless the user chooses that. The user can settle one overlap differently, or choose to count both. Traces show the formats that matched but didn't score, and why.
- The two guides score on different scales, so adding a format from the other guide shows its score beside the profile's own limits before saving. Curator never rescales silently.
- **Acceptance:** a mixed profile scores an overlapping pair once; changing the default guide leaves existing profiles and their scores as they were; a guide update that creates a new overlap is part of the reviewable change.
- **Written, awaiting Codex's review:** see [M5.5 handoff](M5-5-HANDOFF.md) for the profile store, the guide adapter, lock order, overlap and scoring rules, the interfaces for tasks 6 and 7, and test results.

### Task 6: Decision engine and traces (L) — Claude
- A pure function: release, title, current file, profile and settings in; ordered checks and one verdict out.
- Checks: right title (any known name or ID), right episodes, quality allowed, language, size, minimum score, upgrade or not, cutoff, delay, never-grab list. Verdicts: Grabbed, Not needed, Waiting, Rejected, Override. Every check says why.
- Codec preferences decide what is downloaded, not whether an AV1 file already here is replaced, whoever made it (Ian, 2026-12-28). A penalty only about the codec isn't held against an AV1 file, and a bonus the release gets only for its codec counts for both. Other penalties and genuine upgrades count as usual. See DESIGN.md "Decision engine".
- An ID that only the indexer gives can reject a release but not identify it. Contradicting evidence on title, year, season or episode always rejects, also with Grab anyway.
- Migration 00012: every decision stored and listed per title; kept 90 days, grabs and overrides for good.
- Release tester: any name plus a title or library gives the parse, formats, score, checks and verdict from the same engine, and stores nothing.
- **Acceptance:** every verdict and check has a test; the tester and a real decision agree on the same input.
- **Written, awaiting Codex's review:** see [M5.6 handoff](M5-6-HANDOFF.md) for the engine's contract, how to use it for task 7, choices for Ian, known limits and test results.

### Task 7: Profile recommendations (M) — Codex, after 1, 3 and 4
- Per library, `Preferences` in and a `Recommendation` out: the profile, its formats and scores, the guide and reason behind each choice, and a diff against the current profile. Pure logic; saving goes through task 5.
- Recommendations use only one guide, beside the user's own formats: the guide chosen in Settings, unless the user picks the other for that profile. They never turn on mixing themselves, and never switch an existing profile's guide (Ian, 2026-12-27). See "For M5.7" in the [M5.5 handoff](M5-5-HANDOFF.md).
- Questions and answers are data, as DESIGN.md "Profile wizard" lists them. Answers that contradict each other are reported, not guessed at.
- TRaSH is the initial default; Dictionarry is an explicit alternative, not an automatic extra score source. If the selected accepted guide cannot supply an answer, explain the conflict and offer a separate profile or an explicit local-format conversion. Copying a format in either direction preserves its effective matching conditions, reports equivalences and conflicts, strips its guide identity, and requires a separately chosen target score (Ian, 2026-12-28). The wizard does not import or persist formats; the later editor will save the reviewed copy.
- **Acceptance:** these three answers each give a working profile without touching a custom format, proven by verdicts on real release names: prefer Dolby Vision with HDR10 fallback (Dolby Vision without a fallback layer is not preferred); prefer dual-audio anime; reject AV1 releases while keeping AV1 files FileFlows made.
- Migration 00013 records the wizard question that generated a score; existing local scores stay manual. An explicit manual edit (including an equal-value edit) clears ownership. Reruns only retire the answered question's marked scores, preserve other answers and manual edits, and raise conflicts for deliberate template blocks or incompatible manual scores. A higher allowed quality moves the cutoff when upgrades are enabled; a Dictionarry template change requires a new profile. The catalogue flags choices with no verified Dictionarry role and TRaSH’s blocked dubbed-only anime choice. Reruns use accepted template identities or verified rename history for unanswered selections, not the highest allowed source. TRaSH WEB-to-Remux reruns change quality ordering/cutoff, but retain the existing template’s audio scores; a new Remux profile uses its own template scores.
- **Merged (PR #25):** `internal/profile/recommend` provides questions, guide/template selection, pure previews, deterministic diffs, and conversion previews. See [M5.7 handoff](M5-7-HANDOFF.md) for contracts, regression cases, verification and outstanding integration checks.

### Task 8: Compatibility and regression tests (M) — Codex, reviewed by Claude
- Run the corpus and every guide format through real Sonarr and Radarr in containers and save the results. Pull requests compare Curator with the saved results; a scheduled run refreshes them.
- A difference fails the build unless the corpus records it with the upstream result and the reason.
- Pinned guide revisions as fixtures, so an importer change that alters formats or scores is caught.
- **In progress:** pinned offline fixtures, exact per-item fingerprints, release-name capture/compare harness and refresh workflow implemented. Actual Sonarr 5.0.0.3190/Radarr 7.2.0.11156 capture completed (4,114 names, 968 formats); strict comparison passes with 181 individually explained deviations after one parser correction. Controlled 114-case Curator decision matrix passes using pinned guides; real pinned applications returned all 92 selected search outcomes (84 interactive, 8 RSS). Strict decision comparison passes with 20 individually explained verdict deviations (12 AV1 retention, 8 identity), no score or selected-format differences. Both guides’ failed-download blocklist scenarios agree after correcting fixture publication dates. CI compares both saved oracles, and scheduled jobs independently refresh parser candidates and pinned decision evidence. Host full race suites passed on PostgreSQL 15 (5,281 test/subtest passes, 18 skips, 0 failures) and 18 (5,280 passes, 19 skips, 0 failures; the one additional root-only skip passed a focused non-root PG18 race test). Govulncheck found no vulnerabilities. Independent review and final CI remain pending; do not mark M5 complete. See [M5.8 handoff](M5-8-HANDOFF.md).

Order of work:
1. Claude: 1, reviewed by Codex and merged.
2. Claude: 2, then 5. Codex: 3, then 4.
3. Claude: 6. Codex: 7, then 8.
4. Each reviews the other's work.

M5 is done when both guides import, update and keep the user's changes; each library has a profile built from plain answers; any release name gets an explained verdict that matches Sonarr and Radarr apart from recorded differences; and tests pass on PostgreSQL 15 and 18, with the importers fuzz-tested.

## Milestone 6: indexers, download clients and searching (build step 6)

Claude builds it, Codex reviews. One pull request per task.

### Task 1: Indexers (M) — built
- `internal/indexer`: one client for Newznab and Torznab; indexers added by hand; Jackett (one feed each) and NZBHydra2 (one usenet and one torrent feed) checked every 6 hours; limits, back-off and duplicates, each with a reason. Migration 00015.
- Later: Prowlarr (needs the Sonarr and Radarr compatible API), Jackett's `all` feed and filters as choices, one entry per NZBHydra2 indexer, changing a manager's URL in place, tags with proxies, choosing a download client per indexer.

### Task 2: Download clients (M)
- `internal/downloadclient`: SABnzbd and qBittorrent (since beta 1 NZBGet and Weaver too, see `docs/BETA-2-HANDOFF.md`), categories per library, path mappings between containers.
- Done, awaiting review: migration 00018, `internal/downloadclient` (`client.go`, `sabnzbd.go`, `qbittorrent.go`, `torrent.go`, `settings.go`, `store.go`, `service.go`). Nothing sends releases yet; see `docs/M6-2-HANDOFF.md`.
- Later: NZBGet, Deluge, Transmission, rTorrent, debrid services, tags, a proxy per client; optional external Packwright API adapter (see follow-on below).

### Task 3: Search and RSS (L)
- `internal/search`: searches by hand (take the best, or choose), the regular search for what's missing, the RSS check and waiting releases, each as a job. Migration 00020. The rules are in DESIGN.md "Search and RSS"; see `docs/M6-3-HANDOFF.md`.
- Done, awaiting review. Following downloads and importing them is task 4.
- Later: regular searches for upgrades, settings for the intervals, debrid and XDCC release discovery/dispatch through external Packwright.

### Task 4: Following and importing downloads (L)
- Finished downloads go into the library, with hardlinks where possible and moving after seeding. The only task that changes media files on disk.
- `internal/importer`: follows downloads, plans an import, puts the files into the library and cleans up at the client. Migration 00021. The rules are in DESIGN.md "Following and importing"; see `docs/M6-4-HANDOFF.md`.
- Done, awaiting review.
- Later: merging duplicate season folders with Undo, emptying the recycle folder, renaming on import (the naming engine), ffprobe checks before a file replaces another.

### Deferred follow-on: external Packwright integration (Ian, 2027-01-01)
- [Packwright](https://github.com/KRDucky/xdcc-core) is a standalone Go download client with its own WebUI, persistent queue and versioned API. Do not build an IRC/DCC engine or network administration into Curator.
- After core acceptance and maintainer assignment, inspect Packwright's published API and verify the integration contract in [scope guardrails](SCOPE-GUARDRAILS.md#external-xdcc-client-contract). Plan an `internal/downloadclient` adapter, release-reference support in the existing search/dispatch pipeline, client settings, status reconciliation and completed-download import using existing mapped-path safeguards.
- Acceptance: configuration and auth, structured request submission, stable job identity, lost-response/duplicate prevention, queue/status and failure/restart handling, mapped finalized-file import, safe cleanup, and Curator operating normally without the service. Verify with contract tests and a disposable live instance; do not claim availability before that evidence exists.
- Coordinate the design handoff: supersede built-in IRC mockups with external download-client configuration, retain XDCC search as acquisition functionality, and link to Packwright's own WebUI for network and transfer administration. No changes to the current beta or G1–G8 ordering.

## Functional beta (Ian, 2026-12-29)

Ian is testing Curator with a real library. These come before the rest of the milestones. Claude does the backend, Codex the UI, settings and external integrations.
1. **Migration inventory stability.** Migration 00023. Done, awaiting review; see `docs/BETA-1-HANDOFF.md`.
2. NZBGet and Weaver download client: one adapter for both.
3. M7: media probing and naming. Probing: migration 00026, done, awaiting review; see `docs/BETA-3-HANDOFF.md`. Naming: the engine and its presets (`internal/naming`) are done, see `docs/BETA-4-HANDOFF.md`. Settings, preview, renaming and undo (`internal/rename`): migration 00027, done, awaiting review; see `docs/BETA-5-HANDOFF.md`. Renaming on import is still to do.
   Staging of imported libraries (`internal/library/staged.go`, `internal/rename/staging.go`): migration 00028, done, awaiting review; see `docs/BETA-6-HANDOFF.md`.
4. Manual folder import, on the existing importer.
5. Folder browsing API for the folder picker.

## TrueNAS SCALE 25 app (Ian, 2026-12-16)

Second distribution target: the TrueNAS apps catalog, community train. Same image as the plain Docker one.
- Done (2026-12-16): app definition in `deploy/truenas/curator/` (app metadata, install form, compose template on catalog library 2.3.23, two test value files), minimum TrueNAS version 25.04. Default port 30670, unique in the catalog. It passed the catalog's `ci.py` against a locally built image: both test files came up healthy, migrations ran, `secret.key` was created as 568:568, and provider keys and a password needing URL escaping got through.
- Before submitting (at the MVP): publish versioned images to `ghcr.io/krducky/curator` and pin `ix_values.yaml` to `<version>@sha256:…`; set `app_version`; make an icon and screenshots; open an issue in `truenas/apps` first, as their guide asks; re-run `ci.py` against the then-current catalog and library.

## HexOS install script (Ian, 2026-12-16)

Third distribution target: the HexOS app catalog (`eshtek/hexos-app-catalog`). The script installs Curator's TrueNAS catalog app, so it follows the TrueNAS submission.
- Done (2026-12-16): `deploy/hexos/curator.json` (script version 6, no hooks; port 30670; config and database folders under ApplicationsPerformance; Downloads, Shows and Movies mounted under `/data`). HexOS's validator passes with no errors or warnings for it, and the TrueNAS app deployed healthy with its values expanded.
- Before submitting (after the TrueNAS catalog accepts Curator): test Custom Install and an update on a HexOS box; hooks for sign-in, root folders and download clients once Curator has its API.

## Risks

| Risk | Impact | Mitigation |
|---|---|---|
| A Down migration that doesn't undo its Up | Medium | CI runs every file up, down and up again |
| Home users who don't run PostgreSQL yet | Medium | The example compose file bundles a `postgres` service; first-run setup explains it |

## Decisions (Ian, 2026-12-14)
- Query layer: **bun**.
- Env variables keep the **`CURATOR_` prefix** (except `DATABASE_URL`, `PUID`, `PGID`, which are conventional names).
- Container image: **no published image yet.** CI starts building and pushing one when the web UI has enough function to be worth testing.

## Checkpoint A: choices made in tasks 1–3 (for review, 2026-12-15)
Tasks 1–3 are done on branch `m1-skeleton`. `go build`, `go vet`, `staticcheck` and `go test -race` pass against PostgreSQL 15 and 18. These choices go beyond the plan above:
- **PostgreSQL only (Ian, 2026-12-15).** SQLite was dropped after tasks 1–3 first ran on both. `DATABASE_URL` is required, a `sqlite://` URL is refused with a reason, and startup refuses a server older than 18 (15 until 2027-01-01).
- **Primary keys are `uuid` holding UUIDv7 (Ian, 2026-12-15)** from `db.NewID()`, with no database default. `uuidv7()` needs PostgreSQL 18, and `gen_random_uuid()` makes unsorted v4 IDs.
- **Migrations run under a Postgres advisory lock**, so two Curator processes starting together don't both migrate. A waiting process retries every second for up to five minutes.
- **An env variable that is set but empty is an error**, not the default. That's almost always a broken compose file. Every config problem is reported at once, and passwords are hidden in errors and logs.
- **`jobs` table:** `state` is `pending`/`running`/`done`/`failed`, with partial indexes for due and expired work. CHECKs make a running job hold a lease and a failed job carry `last_error`. Payload is `jsonb`.
- **Tests:** `TEST_DATABASE_URL=postgres://…` gives each test a fresh schema via `search_path`. Without it, DB tests skip locally and fail in CI (`CI` set).
- **Design follow-up (done 2026-12-15):** the setup flow now starts with `design/source/SetupCheck.dc.html` (container + PostgreSQL check, no database choice); the admin account comes second.
