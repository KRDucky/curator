# Curator — design spec

Curator is a ground-up rewrite of pyMedusa as a self-hosted media manager for four libraries: **TV, Anime, Movies and Anime Movies**. It replaces Sonarr and Radarr in one app. Its job is to find, grab, import and rename media, and to hand files to an external encoder (FileFlows) and take them back. It is not an encoder, subtitle tool or indexer manager.

The UI is fully mocked up. See `design/prototype.html` (open in a browser), `design/screens/*.png` (one screenshot per screen) and `design/source/*.dc.html` (per-screen markup; exact colours, spacing and copy). The historical XDCC/IRC mockups (`Clients`, `Irc`, `Xdcc`, and settings links) predate the 2027-01-01 external-client decision. Their built-in client wording and IRC administration controls are superseded by the XDCC section below; do not implement them as drawn.

## Scope

See the [project charter](PROJECT-CHARTER.md) and [architectural scope guardrails](SCOPE-GUARDRAILS.md) for product boundaries, acceptance gates and contributor requirements. They do not replace the implementation details below. In particular, FFmpeg availability does not authorize built-in transcoding; external processing stays optional.

**In scope:** library management, metadata, release search and decisions, download clients, import and rename, external-processing handoff, import lists, collections, categories, notifications, users.

**Out of scope, on purpose:**
- Subtitles → Bazarr
- Encoding/transcoding → FileFlows
- IRC/XDCC protocol and download execution → [Packwright](https://github.com/KRDucky/xdcc-core), an independently deployed Go application with its own WebUI and API
- Indexer management → Prowlarr, Jackett or NZBHydra2. Curator syncs indexers from them and takes Newznab/Torznab feeds added by hand, but ships no tracker definitions and never logs in to or scrapes sites itself.

Keep it that way. Scope creep into encoding is the main reason for not using Scryer.

## Stack

| Area | Choice | Why |
|---|---|---|
| Language | **Go** | Single static binary, good concurrency for many clients/providers at once, fast to learn |
| Regex | **`github.com/dlclark/regexp2`** | Port of the .NET regex engine. TRaSH-Guides custom formats are written for Sonarr/Radarr (C#/.NET), so matching must behave exactly like .NET, case-insensitive by default. Go's RE2 can't do lookarounds. |
| Database | **PostgreSQL** only, 18 or newer (Ian, 2027-01-01; it was 15) | `DATABASE_URL=postgres://…`, required. SQLite was dropped: one engine means native types (`uuid`, `jsonb`, `timestamptz`), `SKIP LOCKED` queues and one test matrix. |
| Migrations | goose, versioned SQL embedded in the binary, run at startup under an advisory lock; CI runs every file up and down | |
| Queries | **bun** with `pgdialect`. Primary keys are `uuid` (UUIDv7 made by Curator), timestamps `timestamptz`, structured data `jsonb`. | |
| Job queue | Table in the DB, claimed with `FOR UPDATE SKIP LOCKED` | Crash-safe, restartable searches and imports, no Redis |
| Web | `net/http` + a router; UI served embedded in the binary | |
| ffmpeg/ffprobe | BtbN FFmpeg-Builds GPL build (every codec, plus libraries such as dav1d and aribcaption) bundled in the image, pinned to the last autobuild of a month (BtbN deletes the other daily builds after about two weeks), bumped by CI; path override setting. Both are kept even though Curator doesn't encode: better to have ffmpeg and not need it (Ian, 2026-12-16) | Run as a process and parse JSON output. Don't link libav. |
| Tailscale | **`tsnet`** | Curator joins a tailnet as its own node, no sidecar |
| IRC/XDCC | Optional external [Packwright](https://github.com/KRDucky/xdcc-core) API adapter (planned) | Standalone Go downloader with its own WebUI; no in-process IRC/DCC engine |

## Core principles

1. **The database is the only state.** No side cache DB, nothing important only in memory. Backup = dump the DB plus settings.
2. **Identity is provider IDs, never paths or titles.** Each title gets an internal ID and stores every provider ID it maps to.
3. **Everything a user configures is data, edited through forms.** No rules language (no Rego, no scripting) for normal use.
4. **Compatibility first:** Sonarr/Radarr API shapes, TRaSH JSON, Sonarr naming tokens, Sonarr/Radarr webhook payloads. Existing tools (Bazarr, Prowlarr, Jellyseerr, Recyclarr, Configarr, Notifiarr) should work unchanged.
5. **Explain everything.** Every decision, skip and failure has a readable reason the user can see.
6. **Docker first (Ian, 2026-12-15).** The container image is the product; a bare binary is for development. See "Docker first" below.
7. **Snappy.** Every screen paints from one request, lists page by keyset and stream updates live. Speed is a design rule, not a later optimisation (see "UI rules").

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
- **Corroborate like a curator** (Ian, 2026-12-28). Curator weighs what NFOs, folders, file names and every provider say, instead of taking the first answer. Agreement between independent sources identifies a title; genuine disagreement goes to "Needs you" with each side named.
  - **Identity and episode numbers are separate questions.** Every ID that leads to a title is kept, with where it came from. One provider is the title's *source*: it gives the details and numbers the episodes.
  - **The folder's tag chooses the source** (Ian, 2026-12-28), once the title is identified for certain: `[tvdbid-…]` means TVDB, `[tmdbid-…]` TMDB, and for anime films `[anilistid-…]` AniList. With tags for several, the library's order decides between them. Curator keeps to the tag even if that provider's episode list is poor, and says which provider would do better.
  - **Without such a tag, Curator picks the best**: the first provider in the library's order that can do the job. For a series that means a list of episodes that isn't empty, has no gaps, and doesn't stop while another provider's same season goes on. Otherwise the next provider linked to the title is tried, and the reason is noted. This is how Korean, Chinese, Japanese, Thai and other regional dramas that one provider barely covers are handled.
  - **Anime:** AniList and the anime lists say which anime it is. AniList has no full episode lists, so episodes come from the TVDB or TMDB series the ID leads to. If the title stays with AniList, they come from AniDB, or from AniList's own count until AniDB has them (see "AniDB"). Anime films use AniList when an ID links it.
  - Providers may count or split episodes differently, so a different count alone never makes a list "incomplete". A later season that only another provider lists is noted, not acted on: it may be a series of its own.
  - A series that hasn't been released yet keeps its provider, however empty.
  - A provider is only used for a title when an ID links the two, or when the folder was matched by name and both have that name and year with no ID that differs. One link can be a mistake, so a linked record also needs a name in common and a year that isn't more than one apart. Records that name each other's IDs, or the same third ID, may differ in name or in year, not in both. The same year alone never counts.
  - **Names:** titles of the same name at different providers have to be the same one (same year, or linked by ID). If not, the folder needs a year or an ID. With the right year, any known title counts, including native and romanised ones.
  - **An anime ID for one season or cour** has to fit the episodes in the file's name, wherever it's written: file, folder or NFO. IDs on a file must fit exactly. A folder may carry the ID of its first part and stand for the whole season or series. If the lists don't say which episodes an ID has, nothing is held against the file.
  - **Existing associations stay.** The source of a title in the library never changes by itself. A refresh that finds a better one says so.
- **Changing the source renames the folder to match** (Ian, 2026-12-28): `Show [tvdbid-1]` becomes `Show [tmdbid-2]`, in the same style, with everything in it. Other providers' tags stay, and a folder without a source tag keeps its name. It's done only when every ID in the folder's name and NFOs leads to the title and the new ID looks like the same one. An existing folder is never replaced, even one made at that very moment; on a filesystem that can't guarantee it, the change is refused. Files, database and folder change together or not at all. If Curator stops halfway, the job finishes it, but only if the renamed folder is certain to be the same one; if not, nothing changes and the message says what to do.
- **The preview** places each episode by the anime lists, and by air date and name. If those disagree, names differ, or only the number is the same, the file needs you: place it by hand, or it stays recorded without an episode and is listed under "Needs you". Tracked choices and linked films follow their episodes. What is applied is exactly what was shown: a preview is refused once the title, its files, the provider's list, the anime lists or the folder on disk changed.
- **Separate source for seasons and episodes** (Ian, 2027-01-01). A series can keep its title, description and folder from one provider, such as AniList, and take its seasons, episode numbers, names and air dates from TVDB or TMDB.
  - One source numbers the episodes; lists are never mixed. Only a provider linked to the title counts, never one found by a similar name.
  - The title's source, name, folder and folder tag stay as they are.
  - Each library (TV and Anime) can choose the provider, with a fallback for when the first lists no episodes, the title's own source included. New titles follow that choice: an AniList title then stays one, instead of moving to TVDB or TMDB. Without a choice nothing changes.
  - Titles already in the library change only through the preview above, one at a time or for the whole library. The library preview is kept in PostgreSQL. Applying it changes only titles whose files and linked films all have a sure place; the others are listed with the reason and can be changed one by one.
  - Episodes in a season the title has nothing of are added without being tracked, so the change starts no wave of downloads. Ones still to air follow "Track new episodes".
  - A title from AniList or AniDB can go back to its own entry's numbers the same way.
  - Artwork, and names and dates from yet another provider, are a later step.
- If a provider drops a title, flag it and suggest a provider that still has it.
- **Changing a series to AniList or AniDB (Ian, 2027-01-01).** A series can move to any linked source, and the folder's tag moves with it: `[tvdbid-…]` becomes `[anilist-…]` or `[anidb-…]`, and back. Tags of other providers stay. A change of the episode source alone never touches the tag.
  - An AniList or AniDB entry is one season. The anime lists say which of the title's episodes are its own. Files of other seasons keep their number and stay on the title. A file whose number the entry uses for another episode goes to "Needs you".
  - It's refused when none of the title's files belong to the entry.
  - AniDB is never asked on the spot. Without stored details the title is queued, and the change is refused with that reason.
- **A source that fails (Ian, 2027-01-01).** Titles are refreshed once a day, mostly from stored answers. Curator warns on the title, and never changes the source or removes episodes by itself, when the provider:
  - no longer has the title, or
  - lists no episodes any more, lost a whole season, or lost more than half of the aired episodes. The user can pick another source or accept the shorter list, which still keeps episodes that have a file.
- Cache aggressively in the DB. Respect rate limits (AniDB is strict). Each install calls providers directly. A shared metadata proxy is a later option.
- **Keys (Ian, 2026-12-16): users bring their own.** Curator ships no provider keys. TMDB takes a free personal key or read-access token. TVDB v4 takes a user's own project key, plus a PIN if the key is the subscriber kind ($11.99/yr). AniList and the ID mapping lists need no key. Keys and PINs are stored encrypted (Security baseline) and can be set with env vars (`CURATOR_TMDB_API_KEY`, `CURATOR_TVDB_API_KEY`, `CURATOR_TVDB_PIN`), which win over the stored value. Without a key, that provider shows as "needs a key" with a link to get one; adding titles still works through the providers that are set up.
- **Provider terms** (checked 2026-12-16; sources in `docs/metadata-providers.md`):
  - TMDB: cached data must be refreshed or dropped within 6 months; non-commercial; the TMDB logo and its notice ("uses TMDB and the TMDB APIs but is not endorsed, certified, or otherwise approved by TMDB") must be shown; about 40 requests/second, 429 when over. Change feeds cover at most 14 days.
  - TVDB: attribution with a link; no published rate limit or cache cap; `/updates` reaches back at most 90 days.
  - AniList: no bulk mirroring or "backup" use, so Curator stores only what the user looks up or adds; 90 requests/minute (currently cut to 30), with `X-RateLimit-*` and `Retry-After` headers that must be obeyed.
  - AniDB: see "AniDB" below; its names, episodes and artwork are credited with a link.
  - Anime-Lists and Fribb mapping lists declare no licence (Fribb is partly built from ODbL data), so each install downloads them; they're never bundled in the image.
  - A credits page in the UI lists every source with its required logo, notice and link.

### AniDB
Approved by Ian, 2026-12-31. Names, episodes and artwork come from the HTTP API, with the client name and version Ian registered, or the user's own (Ian, 2027-01-01), set in Settings. The HTTP API needs no login. The UDP API is used for one thing only, the file check below (Ian, 2027-01-01). Without a client (`internal/metadata/anidb`, `Client` and `ClientVersion`) nothing is ever sent, and Settings says so.

- **Limits.** One queue in PostgreSQL holds every request, the title list included. One request runs at a time. Titles the user opens go out at least 30 seconds after the last request ended, and at most 10 of them in an hour. Everything else waits 5 minutes. In all at most 200 in any 24 hours; users can lower that, not raise it. A user's own client changes none of this. AniDB publishes no limit; the first pace, 4 seconds, got Ian's address banned after 37 requests (2027-01-01). The same anime is never asked for twice within 24 hours, whatever happened the first time. Connections aren't reused and redirects aren't followed, so one step is one request.
- **Nothing is forgotten.** A request's time is saved before it's sent. The count, the pause and the queue survive a restart.
- **Bans.** "Banned" anywhere in an answer stops everything for 24 hours. Then one request is tried. If that's refused too, the wait doubles, up to 7 days. The next pause is saved before the try, so a crash can't win another one. Refreshing, restarting or switching AniDB off and on doesn't shorten it.
- **File check (Ian, 2027-01-01).** Off by default. A user can have Curator look up files over the UDP API, with their own AniDB account and a UDP client they registered, all entered in Settings. Curator ships no UDP client.
  - It runs during a folder import, for anime libraries only: for folders without a sure title, or for every folder. One file of each folder is read whole and hashed (ED2K); only its hash and size are sent. Hashes and answers are kept, so a file is asked for once. "Unknown" is asked again after 30 days.
  - The answer is evidence like any other. Where it contradicts an ID or the folder's name, the folder needs the user, with both titles named.
  - One packet in 10 seconds (AniDB allows one in 4) and 500 files in 24 hours, from one fixed local port. A ban stops it for 24 hours, then doubles up to 7 days; a ban of the HTTP API stops it too. A refused login waits until the account is changed, a day at most. Other failures wait as below.
  - The password and the UDP API key are stored encrypted and never shown again. With the key the login is encrypted; without it AniDB's API takes the password unencrypted, and Settings says so.
- **Other failures** wait 30 minutes, then twice as long each time, up to 24 hours. "Anime not found" is an answer, not a failure; that ID is left alone for 30 days.
- **Only what's used.** One entry per AniList series, the one its episodes come from. Entries of titles from other sources are asked for only when the title is opened and has just one.
- **Order:** titles the user opens, then airing ones and the title list, then the rest. Details are kept 7 days for airing anime and 30 for ended ones; an old copy is used until a new one arrives.
- **Title list.** Downloaded at most once in 24 hours. One that doesn't parse, or has under half the entries, is refused and the old copy stays. It has names in all languages and synonyms, and is used when no provider's search knows a folder's name. A match is evidence, not proof: several anime with that name, another year, more episodes in the folder than the anime has, a later part of a series, or no mapping to a title Curator can look up all go to "Needs you".
- **Episodes for AniList titles.** The anime lists lead from the AniList ID to one AniDB ID, which has to be among the title's IDs still. The records have to fit: years at most one apart, and no more episodes than AniList counts. AniDB counts every season as an anime of its own, so the lists say which season it is at TVDB, unless the files are numbered as season 1. The title's source stays AniList.
- **AniList's own count.** AniList says how many episodes an anime has. For recent shows it also has air dates, and for some it has names from the streaming sites it links to. That gives a title numbered episodes at once, with AniDB off or still waiting. Names are used only if their numbers start at 1 and none is beyond the last episode, because some sites count on from the season before. AniDB's list replaces the count when it comes and keeps the same episodes, files and tracking; the count never replaces a better list. A folder's files are read first: if they're numbered outside the count, no episodes are added and the title says why. Episodes without a date aren't searched for by themselves; a search by hand works. With "only future episodes", a show that's airing without any dates waits for them. AniDB isn't asked about an ended show whose episodes all have a name and a date. Series without episodes and those still airing are looked at every 6 hours, mostly from stored details.

### Titles no provider has
**Planned (Ian, 2026-12-28), not built yet.** Some things are in no database: releases that went straight to VHS, Betamax or DVD, and films you made yourself. Curator should let you add these by hand.
- **Add by hand** in all four libraries: name, original name, year, plot, genres, people, artwork, runtime; for a series also its seasons and episodes. It can start from a folder in "Needs you", with the file names filled in.
- **From an NFO:** a folder whose NFO has no provider ID that leads anywhere can be added from what the NFO says, after you confirm it. It's never done without asking, since most such folders are ordinary titles with a wrong or missing ID.
- Curator is the source of such a title, with an ID of its own that isn't passed off as a provider's. PostgreSQL holds the details, and they can be written out as NFOs for Jellyfin and Kodi.
- Refreshes and provider changes leave it alone, and it isn't searched for at indexers unless you turn that on. If a provider lists it later, you can link it, with the usual preview.
- The original medium (VHS, Betamax, LaserDisc, DVD, own recording) can be recorded, so quality rules don't look for upgrades that don't exist.

## Categories (genres, regional, anime themes, audience)
- Detected from every provider's genres, tags, keywords, origin country, original language, format and rating, merged into **one vocabulary**. A title can have many.
- Groups: Genre; Format & type; Origin & language (K-Drama, C-Drama, J-Drama, Thai, Turkish, Telenovela, Indian cinema, British TV, Nordic noir…); Anime (Shounen, Seinen, Shoujo, Josei, Isekai, Mecha, Iyashikei, Donghua…); Live-action specialties (Tokusatsu, Wuxia, Superhero…); Audience (Kids, Family, Teen, Mature).
- **Genre mapping table** normalises provider names (TVDB "Children" + TMDB "Kids" → Kids; TMDB "Sci-Fi & Fantasy" split via keywords).
- Each category: auto / suggest / off; rule with conditions; can add a tag, root folder, quality profile, media-server collection. Unclear cases go to a review list.
- Used everywhere: library filters and group-by, Add title search, Wanted filters, user access (Kids-only accounts).

## What a file holds
ffprobe says what a file really is; its name only says what someone claimed.
- **Read in the background**, newest file first, once per file. A file is read again when a rescan sees another size or modified time. The result is in PostgreSQL (`media_files.probe`): container, duration, the main video (codec, profile, size, bit depth, HDR, Dolby Vision profile, interlacing, frame rate), and every audio and subtitle track.
- **What ffprobe saw wins over the name** for codec and resolution when Curator compares a release with the file that's there. A result from before the file changed never counts.
- **Failures have a reason.** A damaged file is left alone until it changes. Anything else (no permission, too slow, changing at that moment) is tried again after an hour. If ffprobe itself can't start, no file is blamed.
- **Only files in the library are read**, never through a link that leads out of it. ffprobe gets the path as an argument after `--`, can't use the network and reads only the formats that hold video. So a playlist (DASH, concat, HLS) named `.mkv` can't make it open other files.
- **HDR names are those of Sonarr's token**, with one deliberate difference: a file marked as 10-bit BT.2020 (`bt2020-10`) isn't HDR here. Sonarr calls it HLG, but it's an SDR curve.

## Naming and import
- Token engine: superset of Sonarr's syntax (paste existing formats unchanged), plus MediaInfo tokens from ffprobe (codec, bit depth, HDR type, Dolby Vision profile, audio codec/channels/languages), IDs (`{tvdb-}`, `{tmdb-}`, `{imdb-}`, `{anidb-}`, `{anilist-}`), modifiers (case, padding, truncation, fallback `{X|default}`), segments that disappear when empty. TRaSH naming presets.
- **Rules of the engine** (`internal/naming`). A file name says which episodes or film it holds, a folder name has the title, and a season folder has its number; other formats are refused when saved. So is an unknown token, with its name.
  - A name has at most 255 bytes with its extension. The episode title is shortened first, then the longest other value. What still doesn't fit is an error, never a cut-off number.
  - An episode without an absolute number or air date gets `S01E02` in its place. A file with episodes of two seasons names each with its own season.
  - When a value is empty, the brackets and separators around it go too, but the dash of `-Group` stays.
  - A file that hasn't been read yet has no media tokens, so it isn't renamed by a format that needs them.
- **Tagged folders are the default** (Ian, 2026-12-30): `Show Name (2024) [tvdbid-000000]`. The tag is that of the provider the title gets its metadata from, because the tag is what chooses it; Curator's own token `{Source Id}` writes it. The formats that always name one provider (TRaSH's for Plex, Jellyfin and Emby) are there as presets.
  - A title added without a folder gets its name from the library's format. If a folder `Show Name (2024)` is there and no other title's, that one is used, untagged as it is.
  - Folders already in the library keep their names until the user has them renamed.
- **Differences from Sonarr and Radarr, on purpose:** names never start with a dot (it hides the file); commentary tracks don't count as the file's sound; provider tags work for every provider Curator knows; a missing group isn't replaced by the word "Sonarr"; lengths count characters.
- **Reverse parsing on import:** understands any naming scheme (Sonarr, Medusa, Plex `{tvdb-}` folders, scene, fansub). Validated provider IDs from local NFO metadata and path tags take precedence over title matching. Conflicting IDs require review, not a guess.
- Normalised comparison (Unicode folding, case, punctuation, "The", year) so differently named folders resolve to the same title. Match existing folders anywhere in the root folders before creating one.
- **Adopt in place**: record files where they are, rename later in bulk. The one exception is duplicate season folders, which are merged (below).
- **Renaming changes the folder that's there; it never makes a second one** (Ian, 2026-12-25). Adding an ID tag turns `Show Name (2024)` into `Show Name (2024) [tvdbid-000000]`, and a new season format turns `Season 1` into `Season 01`. A title has one folder per root folder, and a season has one folder inside it.
  - The folder is renamed in place, so everything in it moves too: extras, artwork, subtitles, NFOs and files Curator doesn't know. File paths in the database follow, and identities and episode links don't change. File names are then changed as the format says.
  - Existing folders are recognised by what they are, not by their exact name: a title's from its recorded files and provider IDs, a season's from its parsed number (`Season 1`, `Season 01`, `S01`).
  - **New imports use the existing folder** even when its name doesn't match the current format ("Only new files", or a rename that hasn't run yet).
  - **Duplicate season folders are merged during import** (Ian, 2026-12-25). When an existing show has both `Season 1` and `Season 01`, everything goes into one folder named by the naming format, and the emptied one is removed. It happens without asking, once the title is identified for certain, and gets a Log entry with Undo. A season with only one folder is left as it is until a rename.
    - Only plain names for the same season number are merged on their own. Names that say more (`Season 1 (1080p)`, `Season 1 Extras`), folders with different provider IDs, and two folders for the same title are offered as a preview instead.
    - Nothing is overwritten or lost. If both folders have a file of the same name, a byte-identical copy goes to `.curator-recycle`, so that Undo can bring it back; a different one moves in with ` (2)` added to its name, together with its own subtitles and NFO. Two videos of the same episode are both kept and listed under "Needs you" to choose from.
    - It's done right after an import, for the seasons that got files. Adopting, migrating and rescanning never move anything. A merge that has to wait is tried again every hour, and one that was undone isn't repeated.
    - Files a download client is still seeding from there wait until seeding ends. If the folders can't be changed (read-only, no permission), the show is still adopted where it is, with the reason.
  - If the new name belongs to another title, or the folder holds more than one title, nothing is renamed and the reason is shown. A name that differs only in capitals is still a rename on file systems that ignore case.
  - An interrupted rename is finished or undone at the next start, from what the job recorded in the database, so disk and database never stay out of step. Undo restores the old names.
  - **Nothing is renamed without a preview.** Saving formats changes no file. A rename does exactly what the preview showed: a title whose folder has changed since is skipped, and if one of a title's names can't be given, that title gets all its old names back.
- Duplicate check by episode identity + quality/score, not filename.
- Release parsing must be backed by a large test corpus of real release names.
- **Parser origin** (Ian, 2026-12-16): ported from Sonarr and Radarr (GPL-3.0, credited in `NOTICE`), then improved where they misparse. The goal is the correct parse, not bug-for-bug parity: every deliberate difference is a corpus case recording what upstream returns and why Curator differs (`testdata/parser/README.md`).

### Provider IDs in files and folders
**Required during adoption, library indexing and rename (Ian, 2026-12-24).** Extract provider IDs independently of release-title parsing, from the media basename and every relevant relative parent component below its configured root. A title folder ID applies to its descendants; season and episode associations still need their own numbering or mapping evidence. Preserve the original path and each tag's provider, value, location and scope as match evidence.

- Accept case-insensitive provider-qualified tags for IMDb, TMDB, TVDB, AniDB and AniList (also MAL/Kitsu when available). Recognise both `provider-ID` and `providerid-ID` spellings in square brackets, braces and parentheses, e.g. `[tmdbid-123]`, `{tmdb-123}`, `(TVDBID-456)`, `[imdb-tt1234567]`, `{anidb-789}`, `[anilistid-101]`. Accept clearly delimited `provider:ID`/`provider=ID` forms and standalone boundary-delimited `tt` IMDb IDs. Support Windows and Unix path syntax where applicable; colon-style input is accepted, not generated in portable filenames.
- Collect all tags, including several providers or repeated identical IDs. Validate and canonicalise them using provider-specific rules (positive decimal IDs for numeric providers, `tt` plus digits for IMDb, including explicitly labelled legacy numeric IMDb IDs). Never interpret an unlabelled number, year, episode number, CRC32 or resolution as a provider ID. Do not truncate longer valid IDs or scan a valid-looking prefix of a malformed tag.
- Resolve as `(provider, media kind, provider ID)`, not just a number. TMDB and TVDB use overlapping movie/series ID namespaces; a series ID does not identify an episode, and an anime season/cour can have its own AniDB or AniList ID. Use configured library context, metadata and Anime-Lists/Fribb mappings to establish kind, title and placement; never assume a movie or special is an episode. When context or mapping is insufficient, retain the candidate for review.
- All path-tag and NFO IDs must be reconciled with the existing metadata identity and user-rejected links. Multiple IDs that identify the same title corroborate the match; contradictory IDs or wrong-kind associations go to **Unmatched files / Needs you**, with evidence. Never let a filename tag silently override an existing verified association. If neither a cached mapping nor the provider can verify an ID, index the candidate with an explicit unverified status and retry later. Do not fall back to a contradictory fuzzy match.
- Feed the validated tags into the metadata identity lookup and keep them out of the title, season/episode, quality and release-group parsing inputs. Preserve them in the original name/path for traces. The naming engine can emit the user's preferred Sonarr/Radarr/Jellyfin-compatible provider-ID tokens without inventing an ID or duplicating one that is already there. Reindexing a renamed file must resolve to the same internal title and episode identity.

### Local metadata (NFO read and write)
**Required for all four libraries, starting with library management (Ian, 2026-12-24).** Local NFO sidecars help identify media when adopting an existing library, restore provider links during a rescan and give media servers portable metadata. PostgreSQL remains Curator's authoritative state; NFO files are input and an interoperable export, not a second database or a replacement for backups.

- Use Kodi-style UTF-8 XML compatible with Jellyfin and Kodi. Read `tvshow.nfo` in the series folder, `season.nfo` in season folders, `<video basename>.nfo` beside each episode or movie, and `movie.nfo` in a movie folder. Write `tvshow.nfo`, `season.nfo` (where season folders exist), and video-basename NFOs by default; support `movie.nfo` as an optional movie naming convention. Avoid creating competing sidecars for one movie. Read recognised legacy ID tags and provider-URL-only NFOs as well as `uniqueid` elements. Do not treat ordinary scene release-information NFOs as structured metadata.
- Index valid provider IDs (TMDB, TVDB, IMDb, AniList, AniDB, MAL and others supported by Curator), title, original title, sort title, aliases, year, genre, plot, runtime, release/air dates, season and episode numbers, and absolute episode numbers where available. Export the provider IDs in standard `uniqueid` elements, with the applicable default provider marked, and compatible legacy ID tags where needed. Keep series-level IDs distinct from episode-level IDs; preserve anime season/cour mappings and linked films, including files with several episodes. Only emit fields known to Curator; don't invent missing metadata or IDs.
- During adoption or rescan, read NFOs before filename matching, validate kind and provider IDs, and resolve through the existing metadata identity service. A valid explicit ID is stronger than a title match. Conflicts between a sidecar, path tag, existing library identity or provider mapping go to **Unmatched files / Needs you** with the competing IDs and paths; never silently merge or reassign a title based on conflicting data. Known IDs may be indexed locally while providers are unavailable, with unverified associations clearly flagged for later reconciliation. Persist sidecar provenance, file fingerprint and readable match/conflict reasons in PostgreSQL; skip unchanged files on repeated scans.
- **What stops a match and what is only noted** (2026-12-25). Evidence that disagrees always goes to "Needs you": IDs leading to different titles, an ID of the wrong kind, a link the user removed, or episode numbers that differ from the file name. These are only noted: a sidecar that can't be read when the path's own IDs, or a readable file name, already settle the answer; an ID in an NFO that no provider here knows, once another ID has identified the title; and an air date that differs when the number or ID agrees. An unknown ID the user put in a folder name still stops the match. Curator's own unchanged exports are never evidence against its database.
- Placeholders other software writes (`-1`, `0` or empty numbers and IDs) mean "not known", not "invalid".
- A plain numbered season folder supplies season context, not an episode number. An opaque video basename can be placed by its applicable episode NFO, but explicit filename episode numbers and known season context must agree with the NFO.
- Settings → Files & folders: per-library NFO reading (on by default) and automatic writing (off until explicitly enabled for a library; manual exports available), metadata detail level (identification IDs or full metadata), and explicit permission to update existing third-party NFOs. Support manual regeneration, bulk export and preview. Preserve unknown XML fields, user-authored metadata, media-server locks and playback state when updating existing files. Do not export credentials or machine-specific paths. Refresh generated metadata in accordance with provider terms, and do not export expired provider-cache data.
- Write/update sidecars after a successful import, adoption (when enabled), metadata update, rename or FileFlows replacement. Move or rename associated sidecars with their media; don't move a show-level NFO for an individual episode. Use bounded XML parsing (no DTD/external entity resolution or arbitrary URL fetching), root-folder/symlink validation, same-directory temporary files and atomic replacement. Invalid or unrelated NFOs, concurrent external changes, read-only paths and write failures get a visible reason; never destroy user metadata or roll back a successful media import solely because a sidecar failed. Retrying a write is idempotent.
- Compatibility references: [Jellyfin local NFO metadata](https://jellyfin.org/docs/general/server/metadata/nfo/), [Kodi movie NFOs](https://kodi.wiki/view/NFO_files/Movies), [Kodi TV show NFOs](https://kodi.wiki/view/NFO_files/TV_shows). Verify episode, season, multi-episode and provider-specific field conventions against consumer fixtures during implementation; additional media-server compatibility is tested rather than assumed.

## Decision engine
- RSS sync, backlog search (rate-capped), upgrades, cutoffs, delay profiles, blocklist on failure.
- **Every release considered gets a stored trace**: each check, pass/fail, custom-format matches and scores, verdict. Browse per title; "Why" links everywhere.
- **Only matching releases are offered** (Ian, 2026-12-16): search results for a title list only releases whose parsed name matches that title (by any of its names: English, romaji, native script, aliases, provider IDs). Each shows a match indicator saying what it matched on, e.g. "Matches · native title 葬送のフリーレン". Releases that don't match are hidden, but counted with their reason ("14 hidden · different title"), as every rejection records a reason. No translation is needed: the indicator is what tells the user a foreign-script name is the right thing.
- **A wrong grab is worse than a missed one.** Any evidence in a release that contradicts the title, its year, season or episode rejects it, and Grab anyway can't get past that.
  - A known name is enough; a release needs no provider ID.
  - An ID written in the release's name confirms the title, and can identify a name Curator doesn't know. It doesn't outweigh a wrong year or another library title's name.
  - An ID that only the indexer gives can reject a release but never vouch for it, since indexers often repeat the ID they were asked for. So it can't tell two titles of one name apart either: the name needs a year or an ID.
  - All entries of the anime lists for an ID are looked at, in any order. Several parts of one series agree; an entry for another series is a contradiction. The provider the title comes from decides where the others split a series differently.
  - An anime ID for one season or part only fits that part's episodes. A pack needs the IDs it has to cover all its episodes.
- **Release decision tester:** paste any name, see parse, CF matches, checks, verdict.
- Interactive search per episode/movie across Usenet, torrent, debrid and XDCC with reasons. Grabbing a rejected release asks to confirm and logs an override; rules don't change.
- **Getting a release and keeping a file are judged differently for AV1** (Ian, 2026-12-28). Codec preferences say what to download; they are no reason to replace an AV1 file that's already in the library, wherever it came from.
  - A new AV1 release gets its full score, so a profile can still reject AV1.
  - A penalty that is only about the codec isn't held against an AV1 file. Every other penalty is, such as one for a poor release group.
  - A bonus that a release gets only for its codec counts for the AV1 file too. So an equal H.264 or HEVC release is no upgrade. A better source, resolution, group or other score still is.
  - Curator doesn't need to know who encoded the file, only that it's AV1. ffprobe decides that when it has looked at the file; only without it does the name.
  - Files are matched against formats with the quality Curator knows they have, and with the codec ffprobe saw, not what an old name says.
  - Which formats are about the codec is worked out by matching them again with another codec in the file's name, never from their names. The rest of the name stays as it is, also when its title or group looks like a codec. So combined conditions work: "AV1 from group X" is a codec rule, while in "AV1 or group X" the group alone still counts.
  - The trace shows the file's score both ways, and why they differ.
- **Intentional difference from Sonarr and Radarr on identity:** Sonarr can match a release by the TVDB ID its indexer gives, and Radarr by an ID in the name whatever the year. Curator wants a name, or an ID in the name, and nothing against it.
- **Intentional difference from Sonarr and Radarr on AV1:** they score a file as if it were a new release. So with AV1 blocked and upgrades on, an equal release in another codec replaces an AV1 file, and so does one with a codec bonus. For files that aren't AV1, Curator scores as they do.

## Custom formats (TRaSH-Guides first, Dictionarry second)
- Same JSON schema as Sonarr/Radarr (specs: release title/group, source, resolution, quality modifier, language, indexer flags, size, release type, edition; negate/required).
- Import TRaSH files directly, keep `trash_id` and `trash_scores`. **Built-in TRaSH sync** with reviewable diffs per update; local score overrides survive. Sonarr sets → TV/Anime, Radarr sets → Movies/Anime Movies.
- **Dictionarry** (dictionarry.dev, the database behind Profilarr) is the second source, an alternative to TRaSH-Guides (Ian, 2026-12-16). Curator reads both formats natively: TRaSH's JSON files, and Dictionarry's database as published (v2 is a "PCD": numbered SQL operations applied over the Dictionarry-Hub/schema tables, MIT licence, with named regex patterns shared between formats, conditions per format, and profiles with scores). Import and sync both the same way, with the same diffs and local overrides. TRaSH is the default guide for new profiles and the wizard; the user can make Dictionarry the default instead, which leaves existing profiles alone (Ian, 2026-12-25). **One guide at a time is the normal way** (Ian, 2026-12-27): the user picks TRaSH or Dictionarry in Settings, and new profiles and the wizard use only that guide, beside the user's own formats. Curator never mixes the two by itself. Any one profile can use the other guide instead, and advanced users can turn on mixing for a profile. Changing the guide in Settings changes no existing profile; switching an existing profile to the other guide will go through a preview the user reviews (later; until then it is refused). Formats stay separate by origin (TRaSH, Dictionarry, your own). Overlap detection is the safeguard for mixed profiles: where formats match exactly the same releases, one origin's score, and the user decides which, can settle one overlap differently, or can count both. A penalty is never left out for a milder score unless the user chooses that. Formats that only look for the same thing are warned about, and both count. Dictionarry's operations are replayed in a throwaway in-memory SQLite, never against Curator's PostgreSQL database.
- **Borrow a format without mixing guides** (Ian, 2026-12-28): explicitly preview copying an accepted TRaSH format into a Dictionarry-based profile, or the reverse. Convert the same app's effective conditions (including enabled Curator fixes) into a new, independent user-owned custom format. Report equivalent definitions already present in the target guide or the user's formats, name collisions, and unreadable conditions; never silently duplicate a score. Show its source and require a separately chosen score on the target profile's scale. A copied format does not follow future changes to its source guide. M5.7 provides the pure conversion preview and standard Sonarr/Radarr JSON export; the custom-format editor and Settings UI will handle explicit save and assignment later. This is not a guide switch or an automatic fallback that mixes guides.
- **Names and scores must match the guides.** A release should get the custom formats and score that TRaSH-Guides (or Dictionarry) intend. Sonarr and Radarr are the reference for how the guides are written, but they misparse names, mismatch formats and confuse a release with its downloaded file; Curator doesn't copy those faults.
- **Guide fixes** (Ian, 2026-12-16): when a guide's pattern is plainly wrong, Curator applies a small, reviewed fix to that format (by `trash_id` or Dictionarry ID), shows it as "Curator fix" with the reason and the original pattern, and lets the user turn it off. Each fix has corpus cases. Fixes aren't reported to the guides (Ian, 2026-12-27). A fix outranks the guide (Ian, 2026-12-27): it stays in effect when the guide changes its pattern, until the user turns it off or a Curator release drops it because the guide is right. First one: TRaSH's **BR-DISK** format (Sonarr and Radarr) treats a bare "BD" tag plus a codec as a disc, and its 1080p HEVC exemption fails when the name starts with "[Group]", so fansub encodes such as "[Group] Title (2016) [BD 1080p HEVC FLAC]" score -10000. Dictionarry's **Full Disc** format (score -999999) has the same fault and two more: its extra term list isn't anchored, so "VC-1" matches inside "HEVC-10bit" and AVC, VC-1, MPEG-2, NTSC or PAL alone count, which catches encodes and broadcasts like "[Group] Title [BDRip 1080p HEVC-10bit FLAC]" and "Title 1080i HDTV MPEG2". Its fix asks for something that says disc (DVD5, DVD9, DVD-R, ISO, VIDEO_TS, VOB IFO, COMPLETE BLURAY, or a plain DVD with its region or MPEG-2). Its "Full Disc (Quality Match)" format uses the BR-DISK quality, so the parser fix covers that one. The parser already applies the fix to the BR-DISK quality (`internal/parser/quality/movie.go`). Curator's Dictionarry importer must apply the database's operations exactly as Profilarr does (some later operations re-insert rows that already exist).
- Validate each pattern on save/sync; reject constructs the engine can't run exactly.
- **CI gate:** run every TRaSH and Dictionarry CF against the release-name corpus in Curator and in real Sonarr/Radarr. A difference fails the build unless the corpus records it as a deliberate fix (upstream result plus why). Dictionarry's own pattern tests run too.
- **Profile wizard** (Ian, 2026-12-16), alongside adding custom formats and profiles by hand. It knows every custom format, score set and profile in TRaSH-Guides and Dictionarry, and asks plain questions per library (TV, Anime, Movies, Anime Movies) to build each quality profile with the right formats and scores. Example questions: what the screens and players handle (4K, HDR10, Dolby Vision, direct play), preferred source and size (WEB, Bluray encodes, Remux), audio wanted (Atmos, lossless), original language or dubbed, for anime subbed or dual audio and fansub vs. official releases, how far to keep upgrading. It shows the resulting profile and scores as a preview before saving, says which guide each choice comes from, and the result stays on guide sync like a hand-picked set. Used by first-run setup step 7 (Quality) and from Settings › Quality profiles; re-running it shows a diff against the current profile.
- Wizard score ownership is separate from the guide and manual scores: migration 00013 records the generating question. Legacy overrides remain manual and manual edits clear ownership even if the value is unchanged. Reruns replace only the answered question's owned scores, preserve other answers, and report conflicts rather than changing manual scores or lifting deliberate guide blocks. A higher selected quality moves the cutoff when upgrades are allowed; changing a Dictionarry template requires a new profile. English-only audio with a dual/dubbed anime preference is a conflict until release-language evidence can reliably establish English; offer Any language.
- **Guided builder** for common goals (block/prefer a group, block a word, codec, language, size, edition) that writes standard CF JSON; advanced editor for the rest.

## Indexers
Three ways in, usable together; every indexer, however it arrived, can be limited to libraries, tagged (proxy), reprioritised and paused, and those local changes survive the next sync.
- **Prowlarr:** Curator registers itself in Prowlarr as a Sonarr and a Radarr app (via the compatible APIs) and Prowlarr pushes indexers. Full sync: adds, changes, removals.
- **Jackett:** needs only Jackett's URL and API key. `GET /api/v2.0/indexers/all/results/torznab/api?apikey=…&t=indexers&configured=true` lists configured indexers (id, title, type, language, caps); each becomes its own Torznab feed at `/api/v2.0/indexers/{id}/results/torznab/`. Re-check on a schedule (default 6 h): new ones are added, removed ones disabled, not deleted. Options: one feed per indexer (default), the aggregate `all` feed, or a Jackett filter expression (`tag:anime`, `!status:failing`).
- **NZBHydra2:** one Newznab (`/api`) and one Torznab (`/torznab/api`) feed by default. Optional one entry per Hydra indexer using Hydra's `indexers=` search parameter; listing them needs "Allow stats access via API" in Hydra (verify the endpoint, see open items).
- **By hand:** Newznab or Torznab with presets, URL, API path, key; categories and search capabilities read from `t=caps`; libraries; RSS / automatic / interactive; priority; tags; download client; API-hit and grab limits; torrent seed goals and minimum seeders.
- **Duplicates:** the same tracker from two sources (e.g. Nyaa via Prowlarr and Jackett) is detected and only the higher-priority copy is used; the other shows as "Duplicate · paused" with the reason.
- Failures back off with increasing delays (1, 5, 15 and 30 minutes, then 1, 3, 6, 12 and 24 hours); limits the indexer reports are respected exactly. A refused key waits a day or until it's changed. An answer that only says "can't do this search" is no failure.
- A daily limit you set counts any 24 hours, and is checked and counted in one step, so searches running at once can't pass it.
- API keys are kept encrypted, never in the URL. Moving an indexer to another server asks for its key again, so a saved key can't be sent elsewhere.
- Two copies are one tracker when they come from different places, use the same protocol and have the same site, or the same name when a site isn't known. Two feeds you added by hand are never taken for copies.

## Download clients
- Usenet: SABnzbd, NZBGet (18 or newer), Weaver. Torrent: qBittorrent, ruTorrent/rTorrent, Deluge, Transmission. Debrid: Real-Debrid, AllDebrid, Premiumize, TorBox, plus rdt-client/Decypharr as qBittorrent stand-ins. XDCC: standalone Packwright via its versioned API (planned; not implemented).
- All clients: categories per library, priority, tags, remote path mappings.
- A release goes to the first client of its protocol that is up, in priority order. Before sending, Curator checks that the client answers and has the library's category. Once a release was sent, no other client gets it, whatever the answer, so nothing is downloaded twice. One release goes to one client in one step at a time, also with two titles or two Curators asking at once.
- Curator creates missing categories in qBittorrent. SABnzbd puts an unknown category under its default without a word, so there Curator refuses and says which one to add. NZBGet and Weaver make a folder for one they don't know.
- **NZBGet and Weaver are one kind of client**, because Weaver answers NZBGet's API. Where they differ, Curator goes by the version it reports:
  - Both count their jobs, and a new installation starts over. So Curator sends each NZB with a mark made from its content, and only takes a job for its own if the number and the mark fit.
  - Before sending, and after a lost answer, it looks for that mark. So an NZB that is there already isn't sent twice, also after a restart. One that failed is.
  - It never uses `HistoryDelete`: with it, Weaver deletes the files of a finished download and NZBGet doesn't. `HistoryFinalDelete` keeps them in both. For an unsuccessful download both delete what is left, so Curator refuses if you want to keep the files.
  - NZBGet puts jobs with one name into one folder. Then Curator leaves the files, and says so.
- A torrent the user added is never taken over: one that qBittorrent already has outside Curator's category is refused with the reason.
- Curator decides when seeding ends. Except with **Copy**, it turns off qBittorrent's own limits for its torrents, because a "remove torrent and files" rule would delete them before the import. New clients start with ratio 1 or 72 hours, whichever comes first.
- Failures wait 1, 5, 15, then 30 minutes; a refused sign-in waits an hour, because qBittorrent blocks an address after five. A paused client gets nothing new, but its downloads are still followed.
- A client's URL may be `http://`, as is usual on a home network. Then its password or API key crosses that network readable, with every client. Use `https://` if others are on it.
- Passwords and API keys are kept encrypted and never put in a URL. Moving a client to another server asks for its password again. Redirects aren't followed.
- **Every client needs a path mapping for its download folder**, even if Curator sees that folder at the same path. Curator imports from and deletes in mapped folders only, whatever path a client reports. The longest mapping that holds the path applies.
- **Default import method: move.** Torrents: **move after seeding** (ratio/time goal), while seeding the episode counts as downloaded so nothing else is grabbed. Options: hardlink now + clean up after seeding; stop and move now; copy.

### Following and importing
- Curator asks the clients every 30 seconds how its downloads are doing. A download that its client no longer lists for 10 minutes counts as removed there.
- **Every file is judged by its own name before it's imported.** One that names another show or episode stays where it is, and the download waits for you with the reason. A name that says nothing, such as `7f3a9c1b.mkv`, is taken for the release that was asked for, but only if it's the only video.
- A file replaces one in the library only if the profile says it's better. Samples and extras are left out. Subtitles that belong to a video come along.
- New files go into the title's existing season folder, whatever its name, else into `Season 01`. They keep the release's name until renaming exists.
- What an import will do is stored before anything on disk changes, so one that was interrupted is finished afterwards. Nothing is ever overwritten.
- **A replaced file moves to `.curator-recycle` in its root folder**, under the date. Nothing there is deleted automatically.
- Hardlinks need one filesystem and one mount. If a link can't be made, the torrent moves after seeding instead, and says so.
- Curator has a client delete files only when each video is recorded and on disk, nothing was left out, no other download needs them, and the client still has them where they were. SABnzbd, NZBGet and Weaver don't delete the files of finished jobs, so Curator deletes what they report itself: one file, or a folder with the job's name. Any other folder may be shared, and stays.
- A download folder must be outside every library folder. Curator doesn't follow links in it.

## Search and RSS
- **Curator only searches by itself once you turn it on.** Then it checks the indexers' newest releases (RSS) every 15 minutes, and searches for what's missing every hour, for at most 10 titles an hour. A title with something from the last two weeks is searched for daily, any other every two weeks. Turning it off, or untracking a title, also drops what was still waiting. A search you started yourself carries on.
- A search asks by provider ID, then by name, then episode by episode, and stops once everything wanted has a release that passes. Daily shows are asked for by date last. Anime is always asked for by name too. At most 20 requests and 3 pages per query go to one indexer.
- An indexer that can't do one query is still asked the others. One that is down, at a limit or refuses its key is left alone, and the result says so.
- The best release is chosen by the profile's quality order, then score, then the indexer's priority, seeders and age. A pack is preferred over single episodes only if it's at least as good for each of them.
- One download at a time per episode or movie. While one is on its way, or may be, nothing else is taken for it.
- A release that can't be fetched or is refused by the client gives way to the next, up to 10 in a row. A release that a client refused isn't taken again.
- **If a client's answer is lost, the release counts as possibly sent.** Nothing else is taken for the episode until you look, so nothing is downloaded twice.
- When every client is down or an indexer is at its limit, the best release waits and is judged again before it's taken.
- Decisions on this title's releases are stored. Releases for other titles are only counted, with a few examples and their reasons.
- Download links often hold a key, so they are kept encrypted and never sent to the UI.

## XDCC / IRC
**Decision (Ian, 2027-01-01): external download client, not built in.** [Packwright](https://github.com/KRDucky/xdcc-core) (application name; XDCC Core is the reusable engine, and the repository remains `KRDucky/xdcc-core`) will be a standalone Go application with a Weaver-inspired WebUI, persistent queue, documented versioned API and independent deployment. It owns all IRC network/session settings, credentials, channels, bot communication, transfer negotiation, ports, limits, retries, resume and file finalization. Curator must not embed its reusable protocol engine, administer IRC directly, or share its database.

- Curator may search configured packlists/indexers through the existing search boundaries, parse and score pack names like other releases, and retain structured network/channel/bot/pack identifiers. Manual and automatic XDCC search are planned, enabled only when the relevant search and client capabilities are verified and configured.
- Dispatch to Packwright through the existing download-client abstraction; configure client URL, API credentials, category/priority and mapped completed-download paths. Report remote statuses and errors in Curator's normal Pipeline/History; open Packwright's own WebUI for IRC and downloader administration. The adapter must negotiate or validate supported capabilities and preserve uncertain dispatch/import safety.
- Follow the [external XDCC client contract](SCOPE-GUARDRAILS.md#external-xdcc-client-contract). Integration is deferred until core gates and a verified published API; no new Curator startup dependency or mock controls advertised as functional.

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

## Docker first
Curator ships as one container image and is designed around it (Ian, 2026-12-15):
- **Image contents:** the static Curator binary, pinned BtbN ffmpeg/ffprobe, CA certificates and tzdata. Non-root, `PUID`/`PGID` (1000/1500), port 5500, `/config` volume. A `HEALTHCHECK` calls `/api/v1/health`.
- **Configuration:** the few startup settings come from env vars (`DATABASE_URL`, `CURATOR_*`). Everything else is data in PostgreSQL, edited in the UI. The example `compose.yaml` bundles a `postgres` service, so a new user runs one command.
- **Updates:** by pulling a newer image. Curator never updates itself. System shows the running image tag, the newest release and its notes, and the exact command to update. Migrations run on start.
- **Paths are container paths.** Every path field shows the container path and, when it can tell, which volume it sits on. Setup checks that the media and download paths are on the same filesystem (hardlinks and atomic moves need that) and says how to fix the compose mounts when they aren't.
- **Errors name the fix in Docker terms:** the env var to set or the compose lines to change, ready to copy.
- **Logs go to stdout** (text or JSON, chosen in Settings → General or with `CURATOR_LOG_FORMAT`) for `docker logs`; System also shows a live tail.
- **TrueNAS SCALE 25 is a second target (Ian, 2026-12-16).** Same image, shipped as an app in the TrueNAS catalog's community train (a pull request to `truenas/apps`, `ix-dev/community/curator/`). The app definition lives in `deploy/truenas/curator/` and is tested with the catalog's own `ci.py`; see `deploy/truenas/README.md`. TrueNAS starts the container as `apps` (568:568) with its own permissions container, so the entrypoint runs Curator as given and `PUID`/`PGID` don't apply; the catalog's bundled PostgreSQL 18 service is used, and the health check calls `curator -healthcheck`. Submitting needs published, versioned images (`ghcr.io/krducky/curator`, pinned by digest), an icon and screenshots, and a usable UI, so it waits for the MVP.
- **HexOS is a third target (Ian, 2026-12-16).** HexOS runs on TrueNAS and installs apps from its own catalog of JSON install scripts (`eshtek/hexos-app-catalog`). Curator's script, `deploy/hexos/curator.json`, installs Curator's TrueNAS catalog app and fills in its form (Ian chose this over a HexOS custom app, which may only mount folders it creates): config and database under ApplicationsPerformance, and the Downloads, Shows and Movies locations mounted under `/data`. So it needs Curator in the TrueNAS catalog first. Provider keys are entered in Settings. See `deploy/hexos/README.md`.

## Sonarr/Radarr compatibility
Base paths `/sonarr` and `/radarr` (Settings → Sonarr & Radarr API shows the URLs, connected apps by API key, and a 7-day request log; refused calls say why).
Serve both API shapes (separate base paths) so Bazarr, Prowlarr, Jellyseerr, Recyclarr/Configarr and Notifiarr talk to Curator as if it were Sonarr and Radarr. Webhooks use Sonarr/Radarr payloads.

## Auth, remote access, proxies
- Local users (argon2id), roles (Admin, Viewer, Service), access by library or category, per-user API keys. **No request approval in Curator** (Ian, 2026-12-15): Jellyseerr/Overseerr handle requests and talk to Curator through the Sonarr/Radarr API with a Service key.
- OIDC, and header SSO from Authelia/Authentik **only from a trusted-proxy IP list**.
- Remote access: built-in Tailscale node (tsnet; Tailscale or Headscale control server; tailnet HTTPS cert; optional auto sign-in as the tailnet user mapped to roles). Listen on and trust NetBird, ZeroTier, WireGuard interfaces. On trusted networks: any hostname accepted, websockets work, links use the address you came in on. Rate limiting stays on; remote sign-ins logged.
- Proxies: FlareSolverr, Byparr, HTTP, SOCKS5; assigned to indexers, providers and clients by tag.

### Security baseline (Ian, 2026-12-15: "solid without being anal; safe to use")
**Curator is a LAN app, not WAN-facing.** It still has sign-in and roles. Internet exposure isn't a goal: the only WAN-related feature is working correctly behind a reverse proxy, which is the user's choice and the user's TLS. Curator holds API keys and passwords for other services and deletes files, so these defaults cover the risks that matter on a home network. Each one is cheap, and none of them should get in the user's way.
- **Signed in by default.** Every page and API call needs a session or an API key. The only exceptions are `/api/v1/health` (container HEALTHCHECK, status only, no secrets), the sign-in page and first-run setup. "No sign-in for local addresses" is an opt-in setting, off by default.
- **No sign-in for local addresses (Ian, 2026-12-30): an internet address always needs the password**, directly or through the reverse proxy. The setting holds the proxies, and the names that Curator is opened at. Wherever a visitor from the internet can look like a local one, the password is needed too: proxy headers from an address that isn't a listed proxy, Curator's own machine (a tunnel may end there), a router's or Docker network's gateway (Curator's own, or an address that ends in .1), the carriers' shared range 100.64.0.0/10 and Tailscale's IPv6 range, a request in HTTP/1.0 (nginx's default before 1.29.7, which browsers don't use), a listed name without a listed proxy, and a name that is neither local nor listed (a website can point its own name at a local address). The page shows the address Curator sees and the reason. Changing the setting always takes the password, and a change that would shut the user out at once is refused. `CURATOR_TRUSTED_PROXIES` replaces the saved proxies. One case can't be told: a proxy that isn't listed, sends no headers and hides the name it was asked for. So the setting only takes effect once a proxy is listed or the user has confirmed that no proxy leads to Curator (Ian, 2027-01-01); a wrong confirmation leaves that gap open. A VPN that gives its visitors an address in the home network (a Tailscale subnet router does so by default) makes them local too; the page says so beside the setting.
- **Settings in place of environment variables (Ian, 2027-01-01).** What can change while Curator runs can be set in the app, and the compose file wins: a value set there is shown read-only with the variable's name. That holds for the trusted proxies (Settings → Remote access), the log format (Settings → General) and the provider keys. What Curator needs before it can read its database, or what Docker itself decides, stays in the compose file: `DATABASE_URL`, `CURATOR_CONFIG_DIR`, `CURATOR_PORT`, `CURATOR_BIND`, `PUID`, `PGID`, `UMASK`. So does `CURATOR_BROWSE_ROOTS`, which limits what the folder picker may show.
- **First-run setup** (creating the first admin) is served only while no admin exists, and only to private, loopback or Tailscale addresses.
- **Passwords** use argon2id. Failed sign-ins are slowed down and logged with the IP. Sessions are random tokens stored hashed in the database, in a cookie marked `HttpOnly` and `SameSite=Lax`, plus `Secure` when the request arrived over HTTPS (directly or via a trusted proxy). Unsafe methods (POST, PUT, PATCH, DELETE) from the browser must carry a matching `Origin`. API keys are stored hashed and shown in full only when created or regenerated.
- **Other services' secrets** (indexer keys, client passwords, provider tokens) are encrypted in the database with a key kept in `CURATOR_CONFIG_DIR`, so a database dump or backup alone doesn't expose them. The UI never receives them back: it shows them as set or not set, and a blank field means unchanged.
- **Files stay inside the library.** Every delete, move, rename and import is checked after resolving symlinks and `..`: the target must sit under a configured root folder or the download client's mapped path. Anything else is refused with the reason.
- **Release names, file names and indexer responses are untrusted.** Never pass them through a shell: external tools such as ffprobe and ffmpeg get an argument list, with `--` before paths. Custom-format regex runs with a regexp2 match timeout. Indexer and provider responses have size and time limits. The release parser refuses names over 300 characters and caps how long one parse can take.
- **Parsed fields are raw.** A release group, title or original name from the parser can contain `/`, `..`, NUL or line breaks (`[../../etc] Title - 01`). The parser keeps them as they are (the corpus and compatibility suite need raw values), so naming must clean every token before it becomes part of a file name: replace `/`, `\`, NUL and control characters, and never produce a `.` or `..` path component. Logs write these fields as structured values, never spliced into a line.
- **Reverse proxies** (the one WAN-related feature): a trusted-proxy list (IPs or CIDRs, empty by default). `X-Forwarded-For`, `-Proto` and `-Host` and header SSO (Authelia, Authentik) are honoured only from those addresses and ignored from anyone else. A base path (`CURATOR_BASE_PATH`) serves Curator at a subpath such as `/curator`. Links and redirects use the forwarded host and scheme.
- **HTTP:** security headers on every response (`nosniff`, a CSP, `frame-ancestors 'none'`, `Referrer-Policy: same-origin`). No CORS, since Sonarr/Radarr API clients call from servers, not browsers. Request bodies have size limits.
- **Logs and errors never contain secrets:** passwords in URLs, API keys and tokens are masked.
- **Container:** runs as `PUID`/`PGID`, not root, with no extra capabilities. CI runs `govulncheck`.
- **Out of scope:** Curator doesn't terminate TLS or force HTTPS (the reverse proxy or the Tailscale node does that). There's no internet hardening: no 2FA of its own (use OIDC through the proxy), no account lockouts or fail2ban-style bans, no WAF rules, and no compliance-grade audit log. Admins may point Curator at any URL; only admins can set URLs.

## Importing a folder
**Import library** starts with a folder, as Sonarr and Radarr do; another manager is the other choice (Ian, 2027-01-01).
- **Looking comes first and adds nothing.** Curator lists the folders in a root folder that no title owns, each with its title, how it was matched and how many videos it has. This runs as a job, so the page can be closed.
- **Curator never settles an unsure match.** The folder shows the reason and the titles it might be, and the user picks one or searches. Folders without a title stay in the list and aren't imported.
- **The user chooses what to import,** and for each folder what to track and which quality profile, or both for all ticked folders at once. Ready folders with videos start out ticked. One whose file is still to be checked at AniDB is ticked once that's done, unless the user ticks it first.
- **What the user saw is what's imported.** A folder that matches another title by then is refused, with the reason. A new look replaces the list, and choices from the old one are refused.
- **A stopped import finishes what it added.** A folder whose import stopped after adding its title stays in the list, also after a new look, with the choices made for it; importing it again reads its files and sets its profile. No other title can be picked for it. A title the import didn't add is left as it is.
- Files are recorded where they are (Adopt in place). Importing renames and moves nothing and starts no search. A staged root folder is applied first.

## Migration
Importers for Sonarr, Radarr (API), Medusa (`main.db`), Scryer: titles, provider IDs, root folders, profiles, CFs (matched by `trash_id`), history. Files adopted in place. Movie specials found in Season 00 become linked films. Offered as a step in first-run setup.
- **An import does what its preview showed.** A preview has a revision, and an import is refused if the source, folders, mapping or options have changed since, also when it continues after a restart. The refusal says what changed. The order of a source's reply is no change, and neither is one more file for a title that already had some.
- **One order:** titles are sorted by the source's own ID before anything else looks at them, so that an interrupted import continues with the right title.
- **The user chooses a library for every mapped root.** "Use source library" is one of the choices, never a silent default.
- **Titles in the source that share a provider ID or a folder all need review.** None of them is imported by itself.

### Staging (Ian, 2026-12-30)
An imported library is staged first: a virtual library the user can look through and correct before Curator changes a single file.
- **A staged root folder is read-only to Curator.** Its titles, files, identification and media details are recorded in the database, and nothing on disk is changed: no rename, import, upgrade, recycle, season merge or NFO. Automatic searches and downloads for its titles wait too, and media servers aren't told of it. Everything that changes a title's files asks first whether the title is live (`library.Live`), and a refusal says that it's staged. This is a check of its own: confining paths is for reading as well. A root folder is staged if an import created it. One that is live already stays live, and so do the titles imported into it.
- **It shows the library as it will be:** each title with the ID it was matched by, and each file's present and new path. What needs the user comes first: unmatched files, conflicts, and names that collide or can't be made. Files whose media details haven't been read yet are counted. After corrections or format changes the user looks again, and gets a new preview.
- **Apply does what was shown.** It has the revision of what the user looked at and is refused if files, titles or formats have changed since. The user can apply the new names, or keep the names as they are and only make the library live. Titles that still need the user stay staged unless they are picked one by one; the rest don't wait for them. What was picked becomes a rename of its own, and the rest of the preview stays valid.
- **Apply first checks that every folder can be written to**, season folders included. Curator can't change how a folder is mounted. If the container has it read-only, nothing begins, and the message names the compose lines to change (`read_only: true` or `:ro`). The staged library is in the database, so it's still there after the container is recreated.
- **Progress is a job in the database:** a bar with the titles and files done, the one in hand, what was skipped and why. It can be stopped between titles and continues after a restart. A title goes live in the same transaction that ends its rename. Undo takes back the group that was applied last: its old names return and its titles are staged again. It's refused once one of them has got other files, a download or another rename.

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
- **App shell on every desktop screen** (see any file in `design/source/`, e.g. `Pipeline.dc.html`):
  - Left sidebar (`#100E0B`, fixed 232px): logo mark, "Find anything" (Ctrl K / ⌘K), **Shelf** (TV, Anime, Movies, Anime Movies, Collections, Upcoming), **Find** (Add title, XDCC, Test a release), **Pipeline** (Pipeline, Unmatched files, Log), with icons and counts; Settings and System (health dot) pinned at the bottom above the account button (opens: Your API key, Change password, Sign out). The sidebar is sticky and full height, so those stay in view on long pages. Active item: `#28231B` background, bronze icon.
  - Widths: 1024px and up shows the full sidebar; 640–1023px collapses it to a 64px icon rail (labels stay readable to screen readers, the health dot stays visible); under 640px the sidebar is replaced by the phone bottom tabs. Grids use `minmax(min(Npx, 100%), 1fr)` so nothing scrolls sideways at 375px.
  - Slim top bar (60px): breadcrumbs left, page actions right (36px buttons).
  - Content: full width, max 1440px, 28px/32px padding, aligned with the breadcrumb.
- Type scale: page titles 24px/650, section titles 15px/600, body 14px, meta 12-13px.
- Text greys must pass WCAG AA (4.5:1) on every surface they sit on. Lowest greys in use: `#948C7D` (section labels, placeholders) and `#978E7F` (counts, meta). Don't go darker than `#948C7D` for text.
- Lists that offer "Search selected" or similar bulk actions show a selection column. Every status that needs the user (failed check, error) carries its action in the row, not only a colour.
- Hover states in the sidebar, visible focus outlines, short colour transitions.
- **Ctrl+K command palette** (see `Nav.dc.html`): titles, actions, settings, filters; understands "kdrama romcom".
- The first-run setup wizard has no sidebar on purpose.
- Phone layouts use bottom tabs (Shelf, Add, Pipeline, Upcoming, More), with the same icons and labels as the desktop sidebar. The Shelf tab's header switches between the four libraries. Every tap target is at least 44px tall; small filter chips keep their look inside a 44px hit area.

## UI rules (review 2026-12-15)
These come from the UI review of 2026-12-15 and Ian's decisions that day. They win over the older notes above where the two differ. Every screen in `design/source/` follows them.

### The glass look (Ian, 2026-12-30)
Replaces the bronze Archive colours below wherever the two differ. It lives in `web/dist/glass.css` and `look.js`; `archive.css` keeps the structure.
- **Panes:** translucent over a blurred backdrop, with a light top edge and a soft shadow. Only the top bar, dialogs and phone tabs blur what is behind them. Devices that ask for less transparency or more contrast get solid panes.
- **Colour:** ivory means "you can act" or "selected". Hue is only status, always with a shape and a word. Bronze is the logo. Text keeps 4.5:1 in the dark and the light theme.
- **Artwork:** the shelf shows posters or a list. The backdrop takes the artwork of the open title, or of the poster under the pointer. A title without a poster gets a coloured cover with its name. A title whose own source has no backdrop uses one from another provider it is already linked to (TMDB or TVDB), then AniList's banner; the source of its details doesn't change (Ian, 2026-12-31).
- **Library views** follow Sonarr and Radarr (Ian, 2026-12-31): Posters with a size slider, Overview, and a Table with thumbnails. Each shows progress as a bar, a count and a word, counting aired episodes that are tracked or on disk, without specials. The shelf reads on by itself, and has an A–Z bar when it is long.
- **Every settings page has All settings** in the window's header, next to its name, and it stays there in edit forms (Ian, 2027-01-01). A new page adds its name to `settingsPages` in `archive.js`.
- **Choose a release** opens with the indexers' answers when it's clear what to look for (a movie, a season, an episode); listing never downloads. Each release shows its format score, the difference from the file on disk, its tags and the one reason for the verdict. Opening it shows the points per format as bars, every check, and the file it would replace. Passing releases have Grab; the others need a reason, unless it's another title or episode (Ian, 2026-12-31).
- **Upcoming** covers the past as well (Ian, 2026-12-31): a calendar that fills the window, by month (the default) or week, a list of days (the default on phones), and everything missing. Several episodes of a show on one day are one entry. Each entry says On disk, Upcoming or Missing. What is on disk shows even if it isn't tracked. Movies appear on their release date. Tracked series without air dates are named there instead of leaving the page empty.
- **The sidebar collapses** to icons, and Shelf, Pipeline and Settings each fold to their heading (Ian, 2026-12-31). The browser remembers both. A folded menu still shows the open page and anything with a count waiting. From 721 to 1023px it is always icons.
- **A title is a page,** beside the rail and with its own address (`#title/<id>`), never a narrow dialog. The folder is named once at the top. Seasons start with the newest, and only that one is open.
- **File details are tags** (below 1024px the first two show and the rest fold behind a count; Ian, 2026-12-31)**:** resolution, codec, bit depth, HDR, spoken languages with codec and channels, subtitles, size. They come from reading the file; a guess from the name has a dashed border. The file name and every track open on demand. Full paths aren't repeated per file.
- **Motion** follows what the user does or work that is really running, and stops when the device asks for reduced motion.
- Fonts are embedded; nothing is loaded from a font service.

### Navigation and names
Curator uses its own structure and words, not Sonarr's (Ian, 2026-12-15). Sonarr's terms stay as **aliases in the Ctrl K palette**, so typing "cutoff unmet" still finds Upgrades, and they stay unchanged in the Sonarr/Radarr-compatible API.

| Curator says | Not | Notes |
|---|---|---|
| **Shelf** (sidebar section) | Libraries, Series | TV, Anime, Movies, Anime Movies, Collections, Upcoming |
| **Pipeline** | Queue + Wanted | One screen for everything not on the shelf yet (Ian: merge). Lanes: Wanted → Searching → Downloading → Seeding → Processing → Importing → Done today |
| **Needs you** | Needs attention, Attention, Needs your call, need a choice | Always with a count |
| **Wanted** (pipeline lane) | Missing | Episodes and films that should be on the shelf and aren't |
| **Upgrades** | Cutoff unmet | "Upgrade until" in profiles |
| **Never grab** | Blocklist | |
| **Unmatched files** | Manual import | Downloads Curator couldn't place by itself |
| **Log** | History | |
| **Upcoming** | Calendar | Shelf item; agenda first, week grid second |
| **Choose a release** | Interactive search | |
| **Test a release** | Release decisions, decision tester | A tool under Find. One stored decision is a **Trace** |
| **Tracked / Not tracked** | Monitored / Unmonitored | |
| **Files & folders** | Media management | Settings |
| **Import library** | Migrate, Adopt folder, Library import | Bring titles in: from a folder (the default), or from Sonarr, Radarr, Medusa or Scryer |
| **Edit selected** | Bulk editor, Edit many | Starts from a selection |
| **Change metadata source** | Switch provider, remap | |
| **Format score** | CF score | "Custom format" stays as the Settings name (TRaSH term) |
| **In library** (titles), **Downloaded** (episodes) | Owned, complete | |
| **Search missing** | Search all, Search all missing | |
| **Find anything** | Search (palette trigger) | |

- **Breadcrumbs:** sidebar section › item › object › sub-page, e.g. `Shelf › Anime › [title] › S01E12 › Choose a release`. Every crumb but the last is a link; the last has `aria-current="page"`. No "← Back" links; the breadcrumb is the way back.
- **One home per place.** System is only the pinned sidebar item (no Settings tile); Migrate and backups live in System. IRC is part of Download clients. Settings home gains **Users & access**, **Tags** and **General**.
- **Every screen has a way in.** Library has a selection column whose bar opens Edit selected. The title page's `⋯` menu and the "Metadata from" control open Change metadata source. The palette opens from the sidebar trigger, Ctrl K / ⌘K, and `/` on pages without a filter.
- **Account:** the sidebar's user block is a button with Your API key, Change password and Sign out. A Sign in screen covers local accounts, OIDC and "signed in through Tailscale".
- **First-run setup:** 1 Check (container and database: no choices, Docker fixes on failure) → 2 Admin account → 3 Libraries → 4 Migrate (with the map-to-libraries table) → 5 Downloads → 6 Indexers → 7 Quality → 8 Done. Future steps aren't clickable; Done has no Back. No theme picker (one theme); English only for now.

### Status and colour
- **Bronze is never status.** It marks actions, selection and the brand. Anything that needs a look is Warning.
- One colour per status everywhere:

| Status | Colour |
|---|---|
| In library, Downloaded, Imported, Upgraded, Grabbed | Good |
| Searching, Downloading, Seeding, Importing, Live | Active |
| Processing (FileFlows, external jobs) | Processing |
| Needs you, Wanted (missing), Waiting (delay profile), Override, Degraded | Warning |
| Failed, Rejected (rule said no) | Problem |
| Not needed (not an upgrade, same score), Not tracked, Unaired | Neutral grey text on `#2C261D` |

- Decision verdicts: **Grabbed** · **Not needed** · **Waiting** · **Rejected** · **Override**. Red is only for Rejected and Failed; "not an upgrade" is Not needed, never red.
- **Categories aren't statuses.** Protocol (Usenet, Torrent, Debrid, XDCC), role and library chips are neutral chips with an icon or letter, no hue. Calendar entries carry a library letter (T, A, M, AM), not a colour.
- Never colour alone: every status also has a word or icon.
- **Tokens** (no other hex values in screens): ground `#16130E`, surface `#1E1A14`, surface-2 `#231F17`, chip `#2C261D`, border `#2C271E`, border-strong `#3D3528`, divider `#27221A`, sidebar `#100E0B`, sidebar active `#28231B`; text `#EEEAE3`, text-2 `#DAD1C1`, text-3 `#ADA69B`, text-4 `#978E7F`, label `#948C7D`; accent `#C47645`, accent-hover `#D69974`, accent-ink `#1A1206`, accent-tint `#251B15` / `#F1D3BE`; the five status pairs above.
- **Links** use accent-hover `#D69974`, underlined on hover and focus. Teal is only for Active status.
- **Focus ring:** `outline: 2px solid #D69974; outline-offset: 2px`; on bronze buttons add a ground-coloured gap (`box-shadow: 0 0 0 2px #16130E, 0 0 0 4px #D69974`). Never `outline: none` without a `:focus-within` ring on the wrapper.

### Controls
- **Buttons:** three sizes: 36px (default, header and forms), 30px (compact, in table rows), 44px (phone, and a side panel's full-width submit). Four variants: **Primary** (solid bronze), **Secondary** (`#231F17`, border `#3D3528`), **Ghost** (text, hover background, 30px hit box, for in-row verbs), **Danger** (Problem text on its tint).
- **Header:** right slot holds page actions, at most one Primary. Section actions sit in the section header as Secondary.
- **Filters:** pill chips (with counts, selected = bronze outline) for status filters; a segmented control only for view modes; a select for dimensions with more than 5 values.
- **Type:** page title 24/650 Fraunces; detail title (a title, film or collection page) 28/650 Fraunces; editor title (object in a side panel) 18/650 Inter; section title 15/600 Inter; body 14; meta 12–13; section labels Inter 11/600 uppercase, `.08em`, `#948C7D`.
- **Grids** use `repeat(auto-fit, minmax(min(280px, 100%), 1fr))`, never a fixed column count.

### Saving and destructive actions
- **Settings autosave per field** (Ian, 2026-12-15): on change for toggles and selects, on blur for text, debounced. The field shows "Saved" with Undo for 10 s; errors show inline under the field. No page Save buttons. A setting with a large effect (a naming format that renames files, a root folder move) asks first with a preview: "This renames 4,912 files · Preview · Rename now · Only new files".
- **Reversible actions** (untrack, unlink, remove from Never grab, apply a TRaSH update, rename) act at once and show a toast with Undo for 10 s plus a Log entry. No dialog.
- **Irreversible actions** (delete files, restore a backup, revoke an API key, delete a user) use a dialog that names the exact effect ("Deletes 25 files, 31.4 GB, from /data/anime/…"), preselects the safe option ("Keep files"), and asks for the title to be typed before deleting files.
- **Test buttons** show both outcomes: success with what was read, failure with the cause and the fix.

### States
Every list, grid and panel has a designed **skeleton**, **empty** state (what it is and the next action), **error** state (what failed, what to do) and, for live views, a **Reconnecting…** state. Required at minimum: empty shelf (Add title, Adopt folder, Migrate), empty pipeline ("Nothing in flight · next RSS sync in 9 min"), no search results (per-source summary and why), provider down, database unreachable (full page, Docker fix), offline.

### Speed
- **One request per screen.** The shell loads from one cached `/api/shell` call (counts, health, user, libraries) plus a single **SSE stream** `/api/events` for live counts, progress, health and job results. No Refresh buttons; a small "Live / Reconnecting…" marker in the top bar.
- **Keyset pagination** on `(sort key, id)` everywhere; never OFFSET. Grids and long lists are **virtualised** (fetch 120 at a time) and keep scroll position on Back. Logs and history load older pages at the bottom and offer a date jump.
- **Posters** are resized on the server to two WebP sizes with immutable URLs, lazy-loaded, and their **dominant colour** is stored so the tinted placeholder shows instantly.
- **Title pages** render the open season only; others collapse to one summary line. Tabs swap only their panel under a header that never changes height.
- **Choose a release streams** results in as each source answers, with a per-source strip (pending, count, timed out, error), sorted by score as they arrive. It opens on the last cached results so it's never empty.
- **Bulk actions return at once:** they enqueue a job and the button becomes "Queued · 38 searches". Likely-to-succeed changes (track, category, profile) update optimistically and roll back with an error toast.
- **Fonts are self-hosted**, embedded in the binary as subset WOFF2: Inter 400/500/600, Fraunces 650, JetBrains Mono 400. `font-display: swap`. No request ever leaves the server for the UI.
- **Prefetch** a route on hover or focus of its link.
- **Keyboard:** Ctrl K / ⌘K palette; `/` focuses the page filter; `g` then `s` Shelf, `p` Pipeline, `u` Upcoming, `l` Log, `,` Settings; in lists `j`/`k` move, `x` select, `Shift+x` range, `s` search selected, `c` choose a release, `Enter` open; `?` shows all shortcuts. The palette and tooltips show shortcuts.

## Screen inventory (`design/screens/`, listed in `design/screens.json`)
Shelf: Library (Library grid (template for TV, Anime, Movies, Anime Movies)), Main (Title page — Episodes), TitleDecisions (Title page — Decisions), Movie (Movie page (Movies)), Film (Linked film (Anime Movies)), Collections, Collection (Collection detail), Upcoming (Upcoming (agenda and week)), EditSelected (Edit selected), ChangeSource (Change metadata source (preview)), ChooseRelease (Choose a release (one episode)) ·
Find: AddTitle (Add title), Xdcc (XDCC), TestRelease (Test a release) ·
Pipeline: Pipeline (Pipeline (in flight, wanted, upgrades, never grab)), Unmatched (Unmatched files), Log ·
Getting started: SignIn (Sign in (local, OIDC, Tailscale)), SetupCheck (Setup 1 — Check container and database), SetupAccount (Setup 2 — Admin account), SetupLibraries (Setup 3 — Libraries), SetupMigrate (Setup 4 — Migrate (optional)), SetupDownloads (Setup 5 — Downloads), SetupIndexers (Setup 6 — Indexers), SetupQuality (Setup 7 — Quality), SetupDone (Setup 8 — Done) ·
Settings: Settings (Settings — home), General, Files (Files & folders), Naming, Categories, Profiles (Quality profiles), Trash (Custom formats & TRaSH sync), CfGuide (New custom format (guided)), Providers (Metadata providers), Indexers, Clients (Download clients), Irc (legacy IRC/XDCC mockup; superseded, replace with external Packwright client configuration), Lists (Import lists), ListAdd (Import lists — add a list), Processing (External processing (FileFlows)), Connections (Media servers & notifications), Api (Sonarr & Radarr API), Security (Security & proxies), RemoteAccess (Remote access (Tailscale)), Users (Users & access), Tags ·
System: System (System (health, database, updates, logs)), Migrate (Migrate from Sonarr, Radarr, Medusa, Scryer) ·
Shell, patterns & phone: Nav (Find anything (Ctrl K), account menu, shortcuts), States (Loading, empty and error states), Dialogs (Undo, confirm and preview patterns), PhoneSeries (Phone — Shelf), PhoneAdd (Phone — Add title), PhonePipeline (Phone — Pipeline), PhoneUpcoming (Phone — Upcoming), PhoneMore (Phone — More).
Old file names (before 2026-12-15): Queue+Wanted→Pipeline, Calendar→Upcoming, ManualImport→Unmatched, History→Log, Decisions→TestRelease, Search→ChooseRelease, Bulk→EditSelected, Remap→ChangeSource, Media→Files, SetupDatabase→SetupCheck, SetupWelcome→SetupAccount, Setup→SetupMigrate, PhoneQueue→PhonePipeline, PhoneWanted→PhoneUpcoming. The Identity* explorations are in `design/explorations/`.

All names, IDs, counts, versions and release groups in the mockups are sample data.

## Open items to verify before coding against them
- Provider rate limits and API terms (TVDB, TMDB, AniList, AniDB, MAL, Trakt).
- Packwright: verify the external API, capabilities, structured pack references, job identity/status and completed-file mapping before implementing the adapter. IRC network preset verification belongs to Packwright.
- NZBHydra2: `POST /api/stats/indexers` with `{"apikey": "…"}` as JSON answered with an empty list on a fresh install (2026-12-28). Still to check: what it returns for real indexers, and whether it includes ones that were never used.
- Exact .NET regex features used across current TRaSH CFs (drives the compatibility test).
- The project name "Curator": check for conflicts.
