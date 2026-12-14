# CLAUDE.md

## What this is
Curator: a self-hosted media manager (TV, Anime, Movies, Anime Movies) replacing Sonarr/Radarr. Ground-up rewrite inspired by pyMedusa. Read `docs/DESIGN.md` first; it holds every architecture decision. The UI is fully designed: open `design/prototype.html`, and see `design/screens/*.png` and `design/source/*.dc.html` for exact layout, colours and copy.

## Stack (decided, don't revisit without asking)
- Go, single binary, UI embedded.
- PostgreSQL + SQLite via one `DATABASE_URL`; versioned migrations tested on both engines in CI.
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
- Container defaults: PUID 1000, PGID 1500. Web port 5500 when run alongside other local apps (5000 is often taken).

## Suggested build order (MVP first)
1. Repo skeleton, config, DB layer + migrations (Postgres and SQLite), job queue, health endpoint, CI running tests on both DBs.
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
- Every migration tested on both engines.
- Imports and renames tested against temp directories, including hardlinks and missing files.
