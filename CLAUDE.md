# CLAUDE.md

## What this is
Read [the project charter](docs/PROJECT-CHARTER.md) and [architectural scope guardrails](docs/SCOPE-GUARDRAILS.md) before planning or implementing work. They define product boundaries, core acceptance gates, UI collaboration and review requirements. Follow the existing design and milestone ownership; do not expand scope without Ian's approval.

Curator: a self-hosted media manager (TV, Anime, Movies, Anime Movies) replacing Sonarr/Radarr. Ground-up rewrite inspired by pyMedusa. Read `docs/DESIGN.md` first; it holds every architecture decision. The UI is fully designed: open `design/prototype.html` (all screens) or any `design/source/*.dc.html` straight in a browser (rendered by `design/source/support.js`), and see `design/screens/*.png`, for exact layout, colours and copy. The binding UI rules (Arr words for Arr things, status colours, tokens, buttons, autosave, destructive actions, states, speed) are in DESIGN.md "UI rules". `docs/BUILD-PLAN.md` has the planned package layout and milestone 1.
- Edit screens only in `design/source/`. `python3 -I design/shell.py` stamps the shared sidebar, phone tabs and base CSS into every screen; `python3 -I design/build_prototype.py` rebuilds `prototype.html` from `design/screens.json`. Both have `--check`; test them with `python3 -I -m unittest discover -s design -p 'test_*.py'`.

## Stack (decided, don't revisit without asking)
- **Docker first** (Ian, 2026-12-15): the container image is the product. Updates are image pulls (no self-updater); errors name the env var or compose lines to change; paths shown are container paths; logs go to stdout. See DESIGN.md "Docker first".
- **TrueNAS SCALE 25** (Ian, 2026-12-16) is a second target: the same image as a TrueNAS catalog app, defined in `deploy/truenas/curator/`. See DESIGN.md "Docker first".
- **HexOS** (Ian, 2026-12-16) is a third target: an install script in `deploy/hexos/` that installs Curator's TrueNAS catalog app with HexOS's folders. See DESIGN.md "Docker first".
- Go, single binary, UI embedded.
- PostgreSQL only (18 or newer; Ian, 2027-01-01), via `DATABASE_URL`; no SQLite (Ian, 2026-12-15). Versioned goose migrations tested in CI.
- `uptrace/bun` as the query layer (`pgdialect`). Env settings use the `CURATOR_` prefix.
- `dlclark/regexp2` for all release/custom-format regex (.NET semantics, case-insensitive by default).
- ffprobe/ffmpeg run as external processes (bundled BtbN FFmpeg-Builds GPL build, path override). Container images are Debian-based, no Alpine (Ian, 2026-12-16).
- `tsnet` for the built-in Tailscale node.

## Rules
- Database is the only state. No side caches, nothing important only in memory.
- Titles are identified by provider IDs, never by path or title.
- Extract explicit IMDb/TMDB/TVDB/AniDB/AniList IDs from files and relevant parent folders during indexing; recognise both `provider` and `providerid` tags, reconcile all IDs with NFOs and kind/episode mappings, and flag conflicts (DESIGN.md "Provider IDs in files and folders").
- Read and write Kodi/Jellyfin-compatible NFO metadata in all four libraries. Use validated NFO provider IDs during adoption and indexing, preserve existing sidecars, and keep PostgreSQL authoritative (DESIGN.md "Local metadata (NFO read and write)").
- User configuration is data edited through forms. No scripting/rules language.
- Keep Sonarr/Radarr API, TRaSH JSON (and Dictionarry imports), Sonarr naming tokens and webhook payloads compatible.
- Every skip, rejection or failure records a human-readable reason.
- Security: follow DESIGN.md "Security baseline" (Ian: solid, not paranoid). Curator is a LAN app, not WAN-facing; the only WAN feature is reverse-proxy support. Signed in by default, secrets encrypted and never sent back to the UI, file operations confined to root folders, no shell for untrusted names, nothing secret in logs.
- Out of scope: subtitles (Bazarr), encoding (FileFlows), indexer management (Prowlarr, Jackett, NZBHydra2: Curator syncs from them and takes manual Newznab/Torznab feeds, but has no tracker definitions), and IRC/XDCC download execution (standalone [Packwright](https://github.com/KRDucky/xdcc-core), with its own WebUI and API). Curator may discover/score XDCC releases and dispatch them through a future external download-client adapter; no embedded IRC, CTCP or DCC engine, bot queue, transfer worker or IRC credentials/settings. The legacy XDCC mockups are superseded on this boundary.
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
4. Libraries, series/movie models, linked films, root folders, adopt-in-place import, reverse parsing, NFO reading/writing and provider-ID indexing.
5. Custom formats with regexp2 + TRaSH import/sync; quality profiles; decision engine with stored traces; release tester.
6. Prowlarr, Jackett and NZBHydra2 sync + manual Newznab/Torznab; SABnzbd + qBittorrent; move-after-seeding.
7. ffprobe integration; naming token engine; rename.
8. FileFlows round trip.
9. Sonarr-compatible API subset that Bazarr needs; Radarr-compatible subset.
10. Web UI: build the shared app shell first (sidebar + top bar, identical on every screen in `design/source/`), then the screens in the order above.
Later: remaining external clients, debrid, optional Packwright API adapter (after core gates and a verified service contract), import lists, collections, categories, users/OIDC, tsnet, migration importers.

## Testing
- Parser and CF matching: table-driven tests over a release-name corpus (`testdata/parser/`). Names and scores must match what TRaSH-Guides (first) and Dictionarry (second) intend; real Sonarr/Radarr are the baseline in the CI compatibility suite, and a deliberate difference is recorded in the corpus with the upstream result and why (Ian, 2026-12-16).
- Every migration tested up, down and up again against PostgreSQL (`TEST_DATABASE_URL`; DB tests skip locally without it and fail in CI).
- Primary keys are `uuid` holding UUIDv7 from `db.NewID()`; timestamps `timestamptz`; structured data `jsonb`.
- Imports and renames tested against temp directories, including hardlinks and missing files.

<!-- handoff:learnings:begin -->
## Session Learnings (auto-updated by handoff)

### Implicit Rules
- Go 1.27 module github.com/KRDucky/curator, toolchain go1.27.5; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider
- Env: DATABASE_URL required, CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT; container PUID 1000 PGID 1500 UMASK 022; TEST_DATABASE_URL for DB tests (fail in CI)
- Use docker --context default; test containers labelled curator-test=1 and removed after; never touch existing Postgres containers
- Port 5500 busy on mediamouse; manual tests use 5599 (compose override with ports !override)
- Scratch in /mnt/tank/claude-vms/scratch, never /tmp
- Commit/push only when user asks; commit messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>; PR bodies end with Claude Code line
- Container images Debian only, no Alpine
- Untracked .agents/, .claude/, skills-lock.json intentionally left alone
- Commit/push needs Ian's explicit approval each time; a past approval does not carry over
- internal/library/nfo/ belongs to Codex: Claude must not implement or modify that package
- Task 8 scope excluded changes to migrations, metadata identity storage and library models
- Open item: CLAUDE.md commit trailer says Opus 5.5, harness says Opus 5.6; 8e4c9a0 used 5.5, ed90f77 used 5.6; Ian told, not yet decided; keep the existing CLAUDE.md line as is

### Key Decisions
- Decision: security baseline section in DESIGN.md — LAN app, sign-in by default, only WAN feature reverse-proxy support — Reason: owner wants safe, not paranoid
- Decision: CI GitHub Actions, actions pinned by commit SHA, read-only token, staticcheck 2026.2.2 + govulncheck v1.11.0 by version, tests on a PG 18 service, design tool tests, image build without push — Reason: task 7 + supply-chain hygiene
- Decision: go.mod toolchain go1.27.5 — Reason: govulncheck found GO-2026-7052 (http2) and GO-2026-7038 (encoding/json) in 1.27.4
- Decision: all Docker stages Debian (golang:1.27.5-trixie, debian:trixie-20261123-slim), pinned by digest — Reason: owner banned Alpine 2026-12-16; BtbN binaries need glibc anyway
- Decision: ffmpeg AND ffprobe from BtbN FFmpeg-Builds GPL n9.1, dated autobuild-2026-12-15-12-47, sha256 per arch, ffplay dropped; FFMPEG_MIRROR build arg for local copy — Reason: owner wants all codec support and ffmpeg available even if unused
- Decision: entrypoint drops to numeric PUID:PGID via setpriv --no-new-privs, no named user, UMASK default 022, runs as-is when started non-root — Reason: simpler, no gid clash, nothing needs passwd entry
- Decision: curator -healthcheck flag for HEALTHCHECK — Reason: no curl/wget in image
- Decision: compose bundles postgres:18-alpine unpublished, password from .env, stop_grace_period 45s — Reason: jobs drain up to 30s; Docker default kills at 10s
- Decision: stacked PRs #5 → #6 → #7 — Reason: CI only triggers on pull_request/push to main
- Decision: parser/provider_ids.go is pure (ExtractIDs, ExtractPathIDs, StripIDs); it only reports, library decides — Reason: keeps identity rules in the domain package; parsers work on stripped names, ReleaseTitle keeps tags
- Decision: library/identify.go Evidence is source-neutral (ID, kind, scope, origin, component, tag); stored in existing parsed jsonb, no migration — Reason: NFO evidence can join path evidence later without schema change
- Decision: every ID on a folder must lead to the same metadata item; conflict, ambiguity, wrong kind, user-removed link, or an ID looked up in vain → Needs you — Reason: a wrong tag must never silently adopt the wrong title
- Decision: IDs with no way to look them up are only noted — Reason: no evidence to act on
- Decision: TMDB/TVDB movie and series namespaces kept separate; refuse when folder name fits the other kind and no other provider backs the ID — Reason: the two providers reuse numbers across kinds
- Decision: untagged series folder counts a file tag only if it appears on two or more files — Reason: one file may carry an episode's ID rather than the series'
- Decision: bare anime number under a season's ID → Needs you when season-relative and absolute readings differ — Reason: numbering can land on the wrong episode
- Decision: recorded files are never rechecked — Reason: preserve verified associations

<!-- handoff:learnings:end -->
