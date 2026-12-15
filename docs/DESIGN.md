# Curator — design spec

Curator is a ground-up rewrite of pyMedusa as a self-hosted media manager for four libraries: **TV, Anime, Movies and Anime Movies**. It replaces Sonarr and Radarr in one app. Its job is to find, grab, import and rename media, and to hand files to an external encoder (FileFlows) and take them back. It is not an encoder, subtitle tool or indexer manager.

The UI is fully mocked up. See `design/prototype.html` (open in a browser), `design/screens/*.png` (one screenshot per screen) and `design/source/*.dc.html` (per-screen markup; exact colours, spacing and copy).

## Scope

**In scope:** library management, metadata, release search and decisions, download clients, import and rename, external-processing handoff, import lists, collections, categories, notifications, users.

**Out of scope, on purpose:**
- Subtitles → Bazarr
- Encoding/transcoding → FileFlows
- Indexer management → Prowlarr, Jackett or NZBHydra2. Curator syncs indexers from them and takes Newznab/Torznab feeds added by hand, but ships no tracker definitions and never logs in to or scrapes sites itself.

Keep it that way. Scope creep into encoding is the main reason for not using Scryer.

## Stack

| Area | Choice | Why |
|---|---|---|
| Language | **Go** | Single static binary, good concurrency for many clients/providers at once, fast to learn |
| Regex | **`github.com/dlclark/regexp2`** | Port of the .NET regex engine. TRaSH-Guides custom formats are written for Sonarr/Radarr (C#/.NET), so matching must behave exactly like .NET, case-insensitive by default. Go's RE2 can't do lookarounds. |
| Database | **PostgreSQL** only, 15 or newer (Ian, 2026-12-15) | `DATABASE_URL=postgres://…`, required. SQLite was dropped: one engine means native types (`uuid`, `jsonb`, `timestamptz`), `SKIP LOCKED` queues and one test matrix. |
| Migrations | goose, versioned SQL embedded in the binary, run at startup under an advisory lock; CI runs every file up and down | |
| Queries | **bun** with `pgdialect`. Primary keys are `uuid` (UUIDv7 made by Curator), timestamps `timestamptz`, structured data `jsonb`. | |
| Job queue | Table in the DB, claimed with `FOR UPDATE SKIP LOCKED` | Crash-safe, restartable searches and imports, no Redis |
| Web | `net/http` + a router; UI served embedded in the binary | |
| ffmpeg/ffprobe | Pinned static build bundled in the image, bumped by CI; path override setting | Run as a process and parse JSON output. Don't link libav. |
| Tailscale | **`tsnet`** | Curator joins a tailnet as its own node, no sidecar |
| IRC/XDCC | Built-in IRC client (e.g. goirc). Reference: `ostafen/xdcc-cli`. | |

## Core principles

1. **The database is the only state.** No side cache DB, nothing important only in memory. Backup = dump the DB plus settings.
2. **Identity is provider IDs, never paths or titles.** Each title gets an internal ID and stores every provider ID it maps to.
3. **Everything a user configures is data, edited through forms.** No rules language (no Rego, no scripting) for normal use.
4. **Compatibility first:** Sonarr/Radarr API shapes, TRaSH JSON, Sonarr naming tokens, Sonarr/Radarr webhook payloads. Existing tools (Bazarr, Prowlarr, Jellyseerr, Recyclarr, Configarr, Notifiarr) should work unchanged.
5. **Explain everything.** Every decision, skip and failure has a readable reason the user can see.

## Libraries and data model

- Two media kinds: **Series** (seasons → episodes) and **Movie** (one file slot).
- An **anime flag** (per title, inherited from the library) changes metadata priority, parser mode (absolute numbering, fansub tags, CRC32, batches), naming format, root folders and profiles.
- Four libraries in the UI: TV, Anime (series), Movies, Anime Movies (movies).

### Linked films (movie specials)
A special under a TV or Anime series that is actually a movie belongs in **Movies** or **Anime Movies** (matching the parent), not under the show.
- Detection: anime-lists/TVDB→TMDB mapping to a movie ID, AniDB type "Movie", or a manual link. Runtime over ~60 min only *suggests* a link; recaps and long OVAs stay specials.
- The movie library owns the file, search, import, processing and naming. The series shows the special as "Linked film → Anime Movies" with live status.
- Searching specials on the series skips linked films. Via the Sonarr-compatible API the special appears unmonitored.
- Importing a file found in a `Season 00` folder that resolves to a linked film moves it to the movie library.
- Optional per-library setting: hardlink into the show's specials folder too (off by default).

### Collections (movies)
- **TMDB collections** (one per franchise series), automatic.
- **Universe collections** built from a list (TMDB, Trakt or MDBList) that contains several TMDB collections. Example: a whole cinematic universe isn't one TMDB collection. Story order comes from the list.
- Collection page: owned / missing / upcoming / excluded counts; filter; release order (grouped by phase) or story order; "Add N missing films"; auto-add future films; sync a matching Plex/Jellyfin collection.

## Metadata providers
- Sources: TVDB, TMDB, TVMaze, Trakt, IMDb (datasets), AniList, AniDB, MyAnimeList, Kitsu, plus anime-lists and Fribb mapping files.
- Priority list per library. **Active provider can be switched per title.**
- Switching provider remaps episode numbering (providers disagree), so it goes through a **preview**: unchanged / renumbered / stays linked / needs you, then apply. Renames optional.
- If a provider drops a title, flag it and suggest a provider that still has it.
- Cache aggressively in the DB. Respect rate limits (AniDB is strict). Each install calls providers directly with its own keys (TVDB v4 needs a paid key). A shared metadata proxy is a later option.

## Categories (genres, regional, anime themes, audience)
- Detected from every provider's genres, tags, keywords, origin country, original language, format and rating, merged into **one vocabulary**. A title can have many.
- Groups: Genre; Format & type; Origin & language (K-Drama, C-Drama, J-Drama, Thai, Turkish, Telenovela, Indian cinema, British TV, Nordic noir…); Anime (Shounen, Seinen, Shoujo, Josei, Isekai, Mecha, Iyashikei, Donghua…); Live-action specialties (Tokusatsu, Wuxia, Superhero…); Audience (Kids, Family, Teen, Mature).
- **Genre mapping table** normalises provider names (TVDB "Children" + TMDB "Kids" → Kids; TMDB "Sci-Fi & Fantasy" split via keywords).
- Each category: auto / suggest / off; rule with conditions; can add a tag, root folder, quality profile, media-server collection. Unclear cases go to a review list.
- Used everywhere: library filters and group-by, Add title search, Wanted filters, user access (Kids-only accounts).

## Naming and import
- Token engine: superset of Sonarr's syntax (paste existing formats unchanged), plus MediaInfo tokens from ffprobe (codec, bit depth, HDR type, Dolby Vision profile, audio codec/channels/languages), IDs (`{tvdb-}`, `{tmdb-}`, `{imdb-}`, `{anidb-}`, `{anilist-}`), modifiers (case, padding, truncation, fallback `{X|default}`), segments that disappear when empty. TRaSH naming presets.
- **Reverse parsing on import:** understands any naming scheme (Sonarr, Medusa, Plex `{tvdb-}` folders, scene, fansub). An ID tag in the path wins.
- Normalised comparison (Unicode folding, case, punctuation, "The", year) so differently named folders resolve to the same title. Match existing folders anywhere in the root folders before creating one.
- **Adopt in place**: record files where they are, rename later in bulk.
- Duplicate check by episode identity + quality/score, not filename.
- Release parsing must be backed by a large test corpus of real release names.

## Decision engine
- RSS sync, backlog search (rate-capped), upgrades, cutoffs, delay profiles, blocklist on failure.
- **Every release considered gets a stored trace**: each check, pass/fail, custom-format matches and scores, verdict. Browse per title; "Why" links everywhere.
- **Release decision tester:** paste any name, see parse, CF matches, checks, verdict.
- Interactive search per episode/movie across Usenet, torrent, debrid and XDCC with reasons. Grabbing a rejected release asks to confirm and logs an override; rules don't change.

## Custom formats (TRaSH-native)
- Same JSON schema as Sonarr/Radarr (specs: release title/group, source, resolution, quality modifier, language, indexer flags, size, release type, edition; negate/required).
- Import TRaSH files directly, keep `trash_id` and `trash_scores`. **Built-in TRaSH sync** with reviewable diffs per update; local score overrides survive. Sonarr sets → TV/Anime, Radarr sets → Movies/Anime Movies.
- Validate each pattern on save/sync; reject constructs the engine can't run exactly.
- **CI gate:** run every TRaSH CF against a release-name corpus in real Sonarr/Radarr and in Curator; any difference fails the build.
- **Guided builder** for common goals (block/prefer a group, block a word, codec, language, size, edition) that writes standard CF JSON; advanced editor for the rest.

## Indexers
Three ways in, usable together; every indexer, however it arrived, can be limited to libraries, tagged (proxy), reprioritised and paused, and those local changes survive the next sync.
- **Prowlarr:** Curator registers itself in Prowlarr as a Sonarr and a Radarr app (via the compatible APIs) and Prowlarr pushes indexers. Full sync: adds, changes, removals.
- **Jackett:** needs only Jackett's URL and API key. `GET /api/v2.0/indexers/all/results/torznab/api?apikey=…&t=indexers&configured=true` lists configured indexers (id, title, type, language, caps); each becomes its own Torznab feed at `/api/v2.0/indexers/{id}/results/torznab/`. Re-check on a schedule (default 6 h): new ones are added, removed ones disabled, not deleted. Options: one feed per indexer (default), the aggregate `all` feed, or a Jackett filter expression (`tag:anime`, `!status:failing`).
- **NZBHydra2:** one Newznab (`/api`) and one Torznab (`/torznab/api`) feed by default. Optional one entry per Hydra indexer using Hydra's `indexers=` search parameter; listing them needs "Allow stats access via API" in Hydra (verify the endpoint, see open items).
- **By hand:** Newznab or Torznab with presets, URL, API path, key; categories and search capabilities read from `t=caps`; libraries; RSS / automatic / interactive; priority; tags; download client; API-hit and grab limits; torrent seed goals and minimum seeders.
- **Duplicates:** the same tracker from two sources (e.g. Nyaa via Prowlarr and Jackett) is detected and only the higher-priority copy is used; the other shows as "Duplicate · paused" with the reason.
- Failures back off with increasing delays; limits the indexer reports are respected exactly.

## Download clients
- Usenet: SABnzbd, NZBGet. Torrent: qBittorrent, ruTorrent/rTorrent, Deluge, Transmission. Debrid: Real-Debrid, AllDebrid, Premiumize, TorBox, plus rdt-client/Decypharr as qBittorrent stand-ins. XDCC: built in.
- All clients: categories per library, priority, tags, remote path mappings.
- **Default import method: move.** Torrents: **move after seeding** (ratio/time goal), while seeding the episode counts as downloaded so nothing else is grabbed. Options: hardlink now + clean up after seeding; stop and move now; copy.

## XDCC / IRC
- Search packlists and indexers (nibl, SubsPlease packlist, animk, SunXDCC, xdcc.eu, xdcc.rocks); pack names are parsed and scored like any release; XDCC is included in automatic searches.
- Known-good networks shipped with the app: Rizon (`irc.rizon.net:6697`, #nibl, #subsplease), Xertion (`irc.xertion.org:6697`, #MK, #XDCCLeech). Abjects and SceneP2P listed off by default; **verify their addresses/channels before shipping**.
- Connect only when needed, join required channels, leave when idle. Nick + SASL/NickServ, passive-first DCC with active port range, per-bot and total parallel limits, resume, CRC32 check, route through a proxy tag, batch requests (`xdcc batch a-b`), option to only use bots on known-good networks.

## External processing (FileFlows round trip)
1. Hand off: write a job row (job ID, title/episode ID, source hash, expected output), place the file in `/processing/in/{jobId}/`.
2. FileFlows calls `POST /api/v1/processing/{jobId}/done` from a script node at the end of the flow; a folder watcher on `/processing/out/{jobId}/` is the fallback.
3. ffprobe the output and run checks: duration within tolerance, same audio/subtitle stream counts, video decodes at start and end, HDR/DoVi metadata matches routing. On failure keep the original and flag.
4. Rename using the **new** probe data, then replace or keep the original per rules.
- Routing rules by library, category and HDR type → FileFlows flow. Timeout per job.
- Probe data stored as full JSON, keyed by size + mtime + partial hash; re-probe only on change. HDR10+ needs a short frame read.

## Import lists
- Sources: AniList, MyAnimeList, Kitsu, Simkl, AniDB; Trakt, IMDb, TMDB (lists, collections, companies, keywords, people), Letterboxd, MDBList; Plex Watchlist, Jellyfin, Emby, Jellyseerr/Overseerr, Ombi; Sonarr, Radarr, another Curator, Medusa; RSS, JSON URL, text file, StevenLu. Paste any list URL to detect its source.
- Items are routed by type and format (e.g. AniList TV/ONA/OVA → Anime, Movie → Anime Movies, film specials → Anime Movies + link).
- Per list: monitor+search / monitor only / suggest only; monitor mode; sync interval; tags; add linked films. Global exclusions; titles you delete are never re-added.

## Add title
- One box: title, alternate title, IDs (`tmdb:`, `anilist:`, `tt…`), or **plain words** ("kdrama romcom" → K-Drama + Romance + Comedy).
- Genre/category chips combine; filters for type, year, origin, status, sort, hide owned.
- Add panel pre-fills library, profile, provider and categories from routing rules.

## Sonarr/Radarr compatibility
Base paths `/sonarr` and `/radarr` (Settings → Sonarr & Radarr API shows the URLs, connected apps by API key, and a 7-day request log; refused calls say why).
Serve both API shapes (separate base paths) so Bazarr, Prowlarr, Jellyseerr, Recyclarr/Configarr and Notifiarr talk to Curator as if it were Sonarr and Radarr. Webhooks use Sonarr/Radarr payloads.

## Auth, remote access, proxies
- Local users (argon2id), roles (Admin, Requester, Viewer, Service), access by library or category, per-user API keys, request approval.
- OIDC, and header SSO from Authelia/Authentik **only from a trusted-proxy IP list**.
- Remote access: built-in Tailscale node (tsnet; Tailscale or Headscale control server; tailnet HTTPS cert; optional auto sign-in as the tailnet user mapped to roles). Listen on and trust NetBird, ZeroTier, WireGuard interfaces. On trusted networks: any hostname accepted, websockets work, links use the address you came in on. Rate limiting stays on; remote sign-ins logged.
- Proxies: FlareSolverr, Byparr, HTTP, SOCKS5; assigned to indexers, providers and clients by tag.

## Migration
Importers for Sonarr, Radarr (API), Medusa (`main.db`), Scryer: titles, provider IDs, root folders, profiles, CFs (matched by `trash_id`), history. Files adopted in place. Movie specials found in Season 00 become linked films. Offered as a step in first-run setup.

## UI notes
- **Identity: "Archive"** (chosen 2026-12-14): a warm, collector's-shelf dark theme, so Curator doesn't look like another cool-grey dev dashboard.
  - Warm greys (hue about 38°) everywhere: ground `#16130E`, cards `#1E1A14` with `#2C271E` borders, row dividers `#27221A`, body text `#EEEAE3`.
  - Accent: **burnt bronze `#C47645`** (hover `#D69974`, ink on it `#1A1206`, soft tint `#251B15` with text `#F1D3BE`). Chosen 2026-12-14 to keep distance from Radarr's yellow. The accent is for actions, selection and brand only, never for status.
  - Status scale (warm, none in the accent's family), text on tint:
    - Good / done: `#A6CC8A` on `#1E2A17` (bars `#8DB86F`)
    - Active (seeding, downloading to library, info): `#86BBA6` on `#15271F` (bars `#5E9C85`)
    - Processing (FileFlows, external jobs): `#C4A8D9` on `#261D2C` (bars `#A88BC0`)
    - Warning (needs a look, degraded): `#D8C97E` on `#2B2816`
    - Problem (failed, rejected): `#EC8F8B` / `#F2B5B1` on `#33191A` (bars `#D9625E`)
  - Fraunces (serif) for page and section titles (h1/h2), the wordmark and phone headers. Inter for UI text, JetBrains Mono for paths, release names and IDs.
  - Logo: a bronze rounded square holding a dark open "C" with a dot (see the sidebar in any screen).
  - Posters lead: no provider badges on poster cards (the provider shows on the title page), and title headers get a soft wash tinted from the poster.
- **App shell on every desktop screen** (see any file in `design/source/`, e.g. `Queue.dc.html`):
  - Left sidebar (`#100E0B`): logo mark, Search (Ctrl K), Libraries (TV, Anime, Movies, Anime Movies, Collections), Find (Add title, XDCC), Activity (Queue, Manual import, History), Wanted (Missing, Calendar), with icons and counts; Settings and System (health dot) pinned at the bottom with the signed-in user. The sidebar is sticky and full height, so those stay in view on long pages. Active item: `#28231B` background, bronze icon.
  - Widths: 1024px and up shows the full sidebar; 640–1023px collapses it to a 64px icon rail (labels stay readable to screen readers, the health dot stays visible); under 640px the sidebar is replaced by the phone bottom tabs. Grids use `minmax(min(Npx, 100%), 1fr)` so nothing scrolls sideways at 375px.
  - Slim top bar (60px): breadcrumbs left, page actions right (36px buttons).
  - Content: full width, max 1440px, 28px/32px padding, aligned with the breadcrumb.
- Type scale: page titles 24px/650, section titles 15px/600, body 14px, meta 12-13px.
- Text greys must pass WCAG AA (4.5:1) on every surface they sit on. Lowest greys in use: `#948C7D` (section labels, placeholders) and `#978E7F` (counts, meta). Don't go darker than `#948C7D` for text.
- Lists that offer "Search selected" or similar bulk actions show a selection column. Every status that needs the user (failed check, error) carries its action in the row, not only a colour.
- Hover states in the sidebar, visible focus outlines, short colour transitions.
- **Ctrl+K command palette** (see `Nav.dc.html`): titles, actions, settings, filters; understands "kdrama romcom".
- The first-run setup wizard has no sidebar on purpose.
- Phone layouts use bottom tabs (Library, Add, Queue, Wanted, More). Every tap target is at least 44px tall; small filter chips keep their look inside a 44px hit area.

## Screen inventory (`design/screens/`)
Library & titles: Main (series detail), TitleDecisions (per-title decision history), Library, Film (linked film), Collections, Collection, AddTitle, Bulk, Remap ·
Search & activity: Queue, Search (interactive), Decisions (tester), Xdcc, ManualImport, History ·
Wanted: Wanted (missing/cutoff/blocklist), Calendar ·
Getting started: SetupWelcome, SetupDatabase, SetupLibraries, Setup (import existing), SetupDownloads, SetupIndexers, SetupQuality, SetupDone, Migrate ·
Settings: Settings (home), Media, Naming, Categories, Profiles, Trash (custom formats), CfGuide, Providers, Indexers, Clients, Irc, Lists, ListAdd, Processing, Connections, Api (Sonarr & Radarr API), Security, RemoteAccess, Users, System ·
Shell & phone: Nav, PhoneQueue, PhoneAdd, PhoneSeries, PhoneWanted, PhoneMore.

All names, IDs, counts, versions and release groups in the mockups are sample data.

## Open items to verify before coding against them
- Provider rate limits and API terms (TVDB, TMDB, AniList, AniDB, MAL, Trakt).
- XDCC network details for Abjects and SceneP2P.
- NZBHydra2: which endpoint (externalapi or `/api/stats`) lists configured indexers, and what auth it needs.
- Exact .NET regex features used across current TRaSH CFs (drives the compatibility test).
- The project name "Curator": check for conflicts.
