# CLAUDE.md

## What this is
Curator: a self-hosted media manager (TV, Anime, Movies, Anime Movies) replacing Sonarr/Radarr. Ground-up rewrite inspired by pyMedusa. Read `docs/DESIGN.md` first; it holds every architecture decision. The UI is fully designed: open `design/prototype.html` (all screens) or any `design/source/*.dc.html` straight in a browser (rendered by `design/source/support.js`), and see `design/screens/*.png`, for exact layout, colours and copy. The binding UI rules (Curator's own wording, status colours, tokens, buttons, autosave, destructive actions, states, speed) are in DESIGN.md "UI rules". `docs/BUILD-PLAN.md` has the planned package layout and milestone 1.
- Edit screens only in `design/source/`. `python3 -I design/shell.py` stamps the shared sidebar, phone tabs and base CSS into every screen; `python3 -I design/build_prototype.py` rebuilds `prototype.html` from `design/screens.json`. Both have `--check`; test them with `python3 -I -m unittest discover -s design -p 'test_*.py'`.

## Stack (decided, don't revisit without asking)
- **Docker first** (Ian, 2026-12-15): the container image is the product. Updates are image pulls (no self-updater); errors name the env var or compose lines to change; paths shown are container paths; logs go to stdout. See DESIGN.md "Docker first".
- Go, single binary, UI embedded.
- PostgreSQL only (15 or newer), via `DATABASE_URL`; no SQLite (Ian, 2026-12-15). Versioned goose migrations tested in CI.
- `uptrace/bun` as the query layer (`pgdialect`). Env settings use the `CURATOR_` prefix.
- `dlclark/regexp2` for all release/custom-format regex (.NET semantics, case-insensitive by default).
- ffprobe/ffmpeg run as external processes (bundled static build, path override).
- `tsnet` for the built-in Tailscale node.

## Rules
- Database is the only state. No side caches, nothing important only in memory.
- Titles are identified by provider IDs, never by path or title.
- User configuration is data edited through forms. No scripting/rules language.
- Keep Sonarr/Radarr API, TRaSH JSON, Sonarr naming tokens and webhook payloads compatible.
- Every skip, rejection or failure records a human-readable reason.
- Out of scope: subtitles (Bazarr), encoding (FileFlows), indexer management (Prowlarr, Jackett, NZBHydra2: Curator syncs from them and takes manual Newznab/Torznab feeds, but has no tracker definitions).
- Mockup data is sample data. Don't hard-code it.
- Container defaults: PUID 1000, PGID 1500. Default web port 5500 (5000 is often taken on home servers).

## Layout (planned; details in docs/BUILD-PLAN.md)
- `cmd/curator/` entrypoint. `internal/<domain>/` per responsibility: `config`, `db` (+ `db/migrations`), `jobs`, `server`, `health`, then `parser`, `metadata`, `library`, `customformat`, `decision`, `indexer`, `downloadclient`, `probe`, `naming`, `processing`, `compat/sonarr`, `compat/radarr`, `auth`, `remote`.
- `web/` UI source + `go:embed`; `testdata/` release-name corpus and fixtures; `deploy/` Dockerfile and compose.
- No `models`/`utils`/`common` packages. Handlers parse and render; rules and their queries live in the domain package, never in handlers.
- Background work runs only as jobs in the DB queue.

## Suggested build order (MVP first)
1. Repo skeleton, config, DB layer + migrations (PostgreSQL), job queue, health endpoint, CI running tests against PostgreSQL.
2. Release-name parser with a test corpus (scene, anime absolute, fansub, CRC32, batches).
3. Metadata: TMDB + TVDB + AniList with DB caching; internal IDs and provider-ID mapping.
4. Libraries, series/movie models, linked films, root folders, adopt-in-place import, reverse parsing.
5. Custom formats with regexp2 + TRaSH import/sync; quality profiles; decision engine with stored traces; release tester.
6. Prowlarr, Jackett and NZBHydra2 sync + manual Newznab/Torznab; SABnzbd + qBittorrent; move-after-seeding.
7. ffprobe integration; naming token engine; rename.
8. FileFlows round trip.
9. Sonarr-compatible API subset that Bazarr needs; Radarr-compatible subset.
10. Web UI: build the shared app shell first (sidebar + top bar, identical on every screen in `design/source/`), then the screens in the order above.
Later: remaining clients, debrid, XDCC, import lists, collections, categories, users/OIDC, tsnet, migration importers.

## Testing
- Parser and CF matching: table-driven tests over a release-name corpus; CF results must match real Sonarr/Radarr (compatibility suite in CI).
- Every migration tested up, down and up again against PostgreSQL (`TEST_DATABASE_URL`; DB tests skip locally without it and fail in CI).
- Primary keys are `uuid` holding UUIDv7 from `db.NewID()`; timestamps `timestamptz`; structured data `jsonb`.
- Imports and renames tested against temp directories, including hardlinks and missing files.
