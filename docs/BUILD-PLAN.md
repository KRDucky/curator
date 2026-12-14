# Build plan: layout and milestone 1

Written before any Go code exists, so the first build session starts from agreed structure. `docs/DESIGN.md` wins where the two differ. Items marked **(proposal)** are not yet decided; change them freely before milestone 1 starts. Ian's decisions are recorded at the end.

## Repository layout

Packages are named after what they own, not after layers. There are no `models`, `utils` or `common` packages. Everything app-specific lives under `internal/`, so nothing is a public Go API by accident.

```
cmd/curator/              main: read config, open DB, run migrations, start jobs + HTTP, shut down cleanly
internal/
  config/                 settings from env (and later the settings table); defaults live here
  db/                     open by DATABASE_URL scheme, dialect differences, transactions
    migrations/           goose SQL files, embedded; each one must run on Postgres and SQLite
  jobs/                   DB-backed job queue: enqueue, claim, heartbeat, retry, fail with a reason
  server/                 net/http server, router, middleware, serves the embedded UI
  health/                 health checks; feeds /api/v1/health and the System screen
  # later milestones, one package per domain (names are a guide, not a contract)
  parser/                 release-name parsing (scene, anime absolute, fansub, CRC32, batches)
  metadata/               provider clients (tmdb, tvdb, anilist, ...) + ID mapping + DB cache
  library/                series, movies, episodes, root folders, linked films, adopt in place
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
| Postgres driver | `github.com/jackc/pgx/v5` via `database/sql` (`pgx/v5/stdlib`) | Same `*sql.DB` type for both engines |
| SQLite driver | `modernc.org/sqlite` | Pure Go, so `CGO_ENABLED=0` and a static binary still work |
| Migrations | `github.com/pressly/goose/v3`, SQL files embedded with `embed.FS` | Named in DESIGN.md; supports both engines |
| Query layer | `github.com/uptrace/bun` (decided by Ian, 2026-12-14) | One model with a dialect per engine (`pgdialect`, `sqlitedialect`) over the same `*sql.DB`; sqlc would have needed two generated packages and a wrapper. Use it from task 2 on. |
| Router | **(proposal)** standard library `http.ServeMux` (method + path patterns) | Enough for health and the API shapes; add a router later only if Sonarr-compatible paths need it |
| Logging | `log/slog`, JSON in the container, text in dev | |

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `DATABASE_URL` | `sqlite:///config/curator.db` | `postgres://…` selects Postgres. Kept unprefixed: it is the conventional name |
| `CURATOR_PORT` | `5500` | 5000 is often taken on home servers |
| `CURATOR_BIND` | `0.0.0.0` | |
| `CURATOR_CONFIG_DIR` | `/config` | SQLite file, tsnet state, logs |
| `PUID` / `PGID` | `1000` / `1500` | Handled by the container entrypoint, not by Go |

Everything else a user configures lives in the database and is edited through forms.

## Milestone 1: skeleton that runs on both databases

Goal: `curator` starts and migrates either database. It runs jobs that survive a restart, answers `/api/v1/health`, and CI proves all of this on Postgres and SQLite. There is no media logic yet.

Dependency order: config → db → migrations → jobs → server/health → embedded UI → CI → container. CI is useful from task 3 onwards, so it can be pulled earlier.

### Task 1: Module, entrypoint and config (S)
- `go.mod`, `cmd/curator/main.go` and `internal/config`.
- Accept: `curator --version` prints the version. Config loads from env with the defaults above, and an invalid `DATABASE_URL` or port fails at startup with a readable message.
- Verify: `go build ./...` passes. Table-driven tests for config parsing.

### Task 2: Database open and dialect (S)
- `internal/db`: choose the driver by URL scheme. On SQLite, turn on WAL, `busy_timeout` and `foreign_keys`, and use one writer connection. Add a small `Dialect` that holds the few real differences, such as the locking clause and upsert syntax.
- Accept: the same test opens and pings both engines. No SQLite-only features: no `INSERT OR REPLACE`, no `rowid`, and timestamps and booleans use real types.
- Verify: `go test ./internal/db/...` with `TEST_DATABASE_URL` set to each engine.

### Task 3: Migrations (S)
- goose with embedded SQL in `internal/db/migrations`, run at startup. The first migration creates `jobs` and `settings`.
- Accept: running up and then down on an empty DB works on both engines. Running it again is a no-op. Startup refuses a DB that is newer than the binary and says why.
- Verify: a migration test iterates every file on both engines.

**Checkpoint A:** build, vet and tests pass on both engines locally. Review with Ian before the queue.

### Task 4: Job queue (M)
- `internal/jobs`: `Enqueue(kind, payload, runAt)`, workers that claim with a lease, heartbeat, and complete or fail. Failures are retried with backoff and record a human-readable `last_error`. A claim whose lease has expired is reclaimed after a crash.
- Postgres claims with `FOR UPDATE SKIP LOCKED`. SQLite claims in a single `BEGIN IMMEDIATE` writer transaction.
- Accept: a job survives a restart mid-run and runs again. Two workers on Postgres never claim the same job. Every failed job has a reason.
- Verify: tests on both engines, including a concurrent-claim test on Postgres and a kill-and-restart test.

### Task 5: HTTP server and health (S)
- `internal/server` and `internal/health`: `GET /api/v1/health` returns the DB reachable status, migration version, queue depth, oldest pending job and version. Graceful shutdown drains jobs and HTTP.
- Accept: health returns 200 with JSON when healthy, and 503 with the failing check named when not. SIGTERM exits cleanly within a timeout.
- Verify: `httptest` tests and a manual `curl localhost:5500/api/v1/health`.

### Task 6: Embedded UI placeholder (XS)
- `web/embed.go` serves a static placeholder page at `/` from `go:embed`. The real UI is built in step 10 of CLAUDE.md.
- Accept: the single binary serves the page with no files next to it.

### Task 7: CI (S)
- GitHub Actions: `gofmt` check, `go vet`, `staticcheck`, and `go test -race`, run as a matrix with `sqlite` and `postgres` (a service container).
- Accept: a red migration or a test failing on either engine fails the PR.

### Task 8: Container (S)
- `deploy/Dockerfile` (static binary, non-root, `PUID`/`PGID` 1000/1500, port 5500, `/config` volume) and an example `compose.yaml` with Postgres.
- Accept: `docker compose up` on mediamouse gives a healthy `/api/v1/health` against both SQLite and Postgres.
- Build the image locally only. CI starts publishing images once the web UI does enough to be worth testing (Ian, 2026-12-14), not in milestone 1.

**Checkpoint B (end of milestone 1):** all of the above is green in CI. Then pick up build step 2 (release-name parser), which has no dependency on metadata and can start straight away.

## Risks

| Risk | Impact | Mitigation |
|---|---|---|
| SQLite write contention once jobs and HTTP both write | Medium | One writer connection plus `busy_timeout`. Load-test the queue in task 4 before more writers arrive |
| Migrations that drift between engines | High | Use one SQL set. Put an engine-specific file in a subfolder only when unavoidable, and CI runs every migration on both |
| `modernc.org/sqlite` speed vs CGO sqlite | Low | Fine for a single-user home server; benchmark in task 4 |

## Decisions (Ian, 2026-12-14)
- Query layer: **bun**.
- Env variables keep the **`CURATOR_` prefix** (except `DATABASE_URL`, `PUID`, `PGID`, which are conventional names).
- Container image: **no published image yet.** CI starts building and pushing one when the web UI has enough function to be worth testing.
