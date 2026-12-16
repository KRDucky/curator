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
- ffprobe/ffmpeg run as external processes (bundled BtbN FFmpeg-Builds GPL build, path override). Container images are Debian-based, no Alpine (Ian, 2026-12-16).
- `tsnet` for the built-in Tailscale node.

## Rules
- Database is the only state. No side caches, nothing important only in memory.
- Titles are identified by provider IDs, never by path or title.
- User configuration is data edited through forms. No scripting/rules language.
- Keep Sonarr/Radarr API, TRaSH JSON (and Dictionarry imports), Sonarr naming tokens and webhook payloads compatible.
- Every skip, rejection or failure records a human-readable reason.
- Security: follow DESIGN.md "Security baseline" (Ian: solid, not paranoid). Curator is a LAN app, not WAN-facing; the only WAN feature is reverse-proxy support. Signed in by default, secrets encrypted and never sent back to the UI, file operations confined to root folders, no shell for untrusted names, nothing secret in logs.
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
- Parser and CF matching: table-driven tests over a release-name corpus (`testdata/parser/`). Names and scores must match what TRaSH-Guides (first) and Dictionarry (second) intend; real Sonarr/Radarr are the baseline in the CI compatibility suite, and a deliberate difference is recorded in the corpus with the upstream result and why (Ian, 2026-12-16).
- Every migration tested up, down and up again against PostgreSQL (`TEST_DATABASE_URL`; DB tests skip locally without it and fail in CI).
- Primary keys are `uuid` holding UUIDv7 from `db.NewID()`; timestamps `timestamptz`; structured data `jsonb`.
- Imports and renames tested against temp directories, including hardlinks and missing files.

<!-- handoff:learnings:begin -->
## Session Learnings (auto-updated by handoff)

### Implicit Rules
- Go 1.27 module github.com/KRDucky/curator; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider API; regexp2 for release regex
- Env: DATABASE_URL required (postgres://), CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT text|json; TEST_DATABASE_URL for DB tests (skip locally without, fail in CI)
- Test Postgres containers: docker --context default, label curator-test=1, remove after; never touch existing Postgres containers
- Scratch/build dirs in /mnt/tank/claude-vms/scratch, never /tmp
- Edit UI only in design/source/*.dc.html, then python3 -I design/shell.py and design/build_prototype.py (both --check); tests: python3 -I -m unittest discover -s design -p 'test_*.py'; screenshots via /mnt/tank/claude-vms/scratch/curator-ui/shoot.sh (Playwright chromium-1259)
- Commit only when user asks; messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
- Mockup data is sample data; untracked .agents/, .claude/, skills-lock.json intentionally left alone

### Key Decisions
- Decision: PostgreSQL 15+ only, no SQLite — Reason: owner choice 2026-12-15; startup checks server_version_num
- Decision: uuid PKs holding UUIDv7 via db.NewID() — Reason: sortable, owner choice
- Decision: Docker first — Reason: owner; image is product, updates by image pull (no self-updater), errors name env var/compose lines, container paths, logs to stdout
- Decision: Curator's own UI vocabulary, Shelf/Find/Pipeline sidebar, Queue+Wanted merged into Pipeline, Sonarr terms only as Ctrl K aliases and in compat API — Reason: owner wants non-copy UI
- Decision: settings autosave per field with Undo; big-effect changes preview first — Reason: owner choice
- Decision: no request approval in Curator; roles Admin/Viewer/Service — Reason: owner, Jellyseerr handles requests via Service key
- Decision: design/shell.py stamps sidebar/phone tabs/base CSS into every design/source/*.dc.html; build_prototype.py rebuilds prototype.html from screens.json with per-screen CSS via style#screen-css — Reason: single source, no drift
- Decision: shell.py owns helmet lines by exact match (owned_lines = FONTS+BASE_CSS+SHELL_CSS lines + LEGACY_LINES from pre-2026-12-15 helmets) — Reason: prefix match deleted screen rules like .sb-note, a{...}, h1,h2{...}

<!-- handoff:learnings:end -->
