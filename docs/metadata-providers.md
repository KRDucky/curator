# Metadata providers for Curator: auth, terms, limits, endpoints, anime ID maps

Research date: 2026-12-16. Recheck terms and limits before relying on them; providers change them.

Confidence markers: **[official]** = provider's own docs/terms/source; **[source]** = read from a project's public
source code; **[community]** = forum/third-party, with age noted; **not found** = could not verify.

---

## 1. TMDB (The Movie Database), API v3 / v4

### Auth
- Two equivalent application credentials, both from the account's API settings page: a v3 **API key** (`api_key` query
  parameter) or an **API Read Access Token** sent as `Authorization: Bearer ...`. "Both authentication methods provide the
  same level of access"; the bearer token also works for v4. [official]
  https://developer.themoviedb.org/docs/authentication-application
- v4 adds user-auth (lists, account) only; Curator needs only v3 read endpoints. [official, same page]
- Who obtains it: TMDB has no per-user requirement. Existing projects embed **one project key in open-source code**:
  - Radarr embeds a v4 read-access token in `RadarrCloudRequestBuilder.cs` and calls `api.themoviedb.org` directly, plus
    its own proxy `api.radarr.video/v1`. [source]
    https://github.com/Radarr/Radarr/blob/develop/src/NzbDrone.Common/Cloud/RadarrCloudRequestBuilder.cs
  - Jellyfin embeds a v3 key as `TmdbUtils.ApiKey`. [source]
    https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Providers/Plugins/Tmdb/TmdbUtils.cs
- Terms do not mention open-source or key embedding explicitly (**not found**); the licence is "non-transferable,
  non-sublicensable" and you must not "cloak or conceal Your identity" (s.1.A, 1.C). [official]

### Terms (API Terms of Use, last updated 2023-10-20) [official]
https://www.themoviedb.org/api-terms-of-use
- **Caching:** "You must not ... Cache, for longer than 6 months, any information obtained through or from TMDB or the
  TMDB APIs." (s.1.C). On termination you must "purge all TMDB Content, including any cached content" (s.1.D).
- **Commercial:** Licence "does not permit any commercial use"; deriving revenue directly or indirectly requires a
  separate written agreement (s.2). FAQ: free "for non-commercial purposes as long as you attribute TMDB"; "commercial if
  the primary purpose is to create revenue for the benefit of the owner". https://developer.themoviedb.org/docs/faq
- **Attribution:** must use a TMDB logo, less prominent than your own marks, plus this notice "prominently in or on Your
  Application": *"This [application] uses TMDB and the TMDB APIs but is not endorsed, certified, or otherwise approved by
  TMDB."* (s.3). Approved logos only, unmodified (FAQ). Logos: https://www.themoviedb.org/about/logos-attribution
- Other restrictions relevant to us: no use "in connection with ... a machine learning (ML) or artificial intelligence
  (AI) based Application"; no "derivatives of the TMDB APIs or TMDB Content"; no excessive bandwidth; no using TMDB as an
  image host for ads (s.1.C).

### Rate limits [official]
https://developer.themoviedb.org/docs/rate-limiting (page updated 2025-10-20)
- Legacy 40 req / 10 s was disabled 2019-12-16. Current upper limit "somewhere in the 40 requests per second range",
  "could change at any time". Signalled with **HTTP 429**; no rate-limit headers documented (Retry-After: **not found**).

### Endpoints (all `https://api.themoviedb.org/3`) [official reference https://developer.themoviedb.org/reference]
- Search: `/search/tv`, `/search/movie` (also `/search/multi`).
- Details: `/tv/{id}`, `/movie/{id}`; `append_to_response=` on movie, TV, season, episode and person details
  (comma list; max count not stated on the doc page). https://developer.themoviedb.org/docs/append-to-response
- Seasons/episodes: `/tv/{id}/season/{n}`, `/tv/{id}/season/{n}/episode/{e}`.
- Episode groups (alt orderings): `/tv/{series_id}/episode_groups` then `/tv/episode_group/{group_id}`. Group `type`:
  1 Original air date, 2 Absolute, 3 DVD, 4 Digital, 5 Story arc, 6 Production, 7 TV.
  https://developer.themoviedb.org/reference/tv-series-episode-groups ,
  https://developer.themoviedb.org/reference/tv-episode-group-details
- External IDs: `/find/{external_id}?external_source=` with `imdb_id`, `tvdb_id`, `wikidata_id`, `facebook_id`,
  `instagram_id`, `tiktok_id`, `twitter_id`, `youtube_id`; returns movie/tv/tv_episode/tv_season/person results.
  https://developer.themoviedb.org/reference/find-by-id . Reverse: `/tv/{id}/external_ids`, `/movie/{id}/external_ids`.
  Note: **no AniDB/AniList/MAL** source in `/find`.
- Titles: `/tv/{id}/alternative_titles`, `/movie/{id}/alternative_titles`, `/tv/{id}/translations`,
  `/movie/{id}/translations`.
- Artwork: `/tv/{id}/images`, `/movie/{id}/images`; URL = base + size + file_path, e.g.
  `https://image.tmdb.org/t/p/w500/<path>.jpg`; base and sizes from `/configuration`; SVG logos only at `original`.
  https://developer.themoviedb.org/docs/image-basics
- Change feeds: `/tv/changes`, `/movie/changes` (+ per-item `/tv/{id}/changes`), `start_date`/`end_date`, "up to 14 days
  at a time", 100 ids per page. https://developer.themoviedb.org/reference/changes-tv-list

---

## 2. TheTVDB, API v4

### Auth model [official]
- `POST https://api4.thetvdb.com/v4/login` with `apikey`; "If you have a user-supported key, also provide your subscriber
  PIN as `pin`. Otherwise completely remove `pin`." Returns a bearer token valid **1 month**.
  Swagger v4.9.0 (repo commits 2026-11-15/17): https://thetvdb.github.io/v4-api/ (file `swagger.yml`)
- Two key models (v4-api README, https://github.com/thetvdb/v4-api):
  1. **Licensed / negotiated** key: project signs a contract, "generally requiring attribution"; end users need no
     subscription.
  2. **User-supported** key: "requires that each of your users has a $12/year TheTVDB subscription"; users enter their
     subscriber **PIN** in the app.
- FAQ "Which API model is right": "All API keys are required to have either a commercial license, or have subscriptions
  enabled for end users." Keys are **per project, not per individual**. https://support.thetvdb.com/kb/faq.php?id=62
- FAQ "How can I apply for a v4 API key": pick licensed vs user-supported at creation; **user-supported keys are approved
  automatically**; negotiated keys sit inactive in a review queue until sales finalises terms.
  https://support.thetvdb.com/kb/faq.php?id=81
- FAQ "Do I need a user subscription": not if the project has a licensed key; PIN is "for access restriction only".
  https://support.thetvdb.com/kb/faq.php?id=82
- Pricing for licensed keys (signup page, revenue-based): **< $50k/yr revenue: Free, requires attribution**;
  $50k-250k: $1,000/yr; $250k-1M: $10,000/yr; >$1M: contact. https://thetvdb.com/api-information/signup
  API info page: free and open-source projects get "significant discounts"; attribution with a direct link required.
  https://thetvdb.com/api-information
- User subscription: **$11.99/year**, includes a PIN "for use with subscription-based projects (not required for most
  projects)" and ad-free site. https://thetvdb.com/subscribe

**Can an open-source project ship one project key with users supplying a PIN?** Yes, that is exactly the user-supported
model, and it is what Jellyfin does in source; but the PIN is then **mandatory** for every user, at $11.99/yr each. If the
project instead gets a **licensed** key (free tier with attribution if < $50k revenue, needs manual approval), the PIN is
optional/unused. Jellyfin ships one key with an *optional* PIN field, which implies a licensed key. There is no official
statement that end users may each register their own key for personal use; the FAQ says keys are per project.

**Embedding the key in source:** ToS s.4: "You are responsible for maintaining the confidentiality of your account
password, and API key" (ToS last updated 2020-10-23, https://thetvdb.com/tos). In practice open-source projects embed it
(Jellyfin, Medusa, Kodi). No explicit open-source permission or prohibition found.

### What others do
- **Sonarr: confirmed Skyhook proxy.** `SonarrCloudRequestBuilder.cs` uses
  `https://skyhook.sonarr.tv/v2/tvdb/{route}/` on `develop` (v1 path with `{language}` on `main`); no TVDB key in client.
  [source] https://github.com/Sonarr/Sonarr/blob/develop/src/NzbDrone.Common/Cloud/SonarrCloudRequestBuilder.cs .
  Forum reports (2019-2026) describe it as a caching proxy, English-only data, occasional 500s. [community]
  https://forums.sonarr.tv/t/skyhook-missing-episode-titles-for-tvdb-477412-gto-2026/40598
- **Radarr:** own proxy `api.radarr.video/v1` plus direct TMDB with embedded token (above). [source]
- **Jellyfin TVDB plugin (GPLv3):** `PluginConfiguration.ProjectApiKey` constant embedded; `SubscriberPIN` user setting
  (default empty) passed to `/login`; default caches 1 h / 7 days, update task every 2 h. [source]
  https://github.com/jellyfin/jellyfin-plugin-tvdb/blob/master/Jellyfin.Plugin.Tvdb/Configuration/PluginConfiguration.cs
- **Medusa:** still uses the legacy v2/v3 API (`api.thetvdb.com`) with an embedded `TVDB_API_KEY`, falls back to Plex's
  proxy `https://tvdb2.plex.tv`, and scrapes `api4.thetvdb.com/web/search` for search. [source]
  https://github.com/pymedusa/Medusa/blob/develop/medusa/indexers/tvdbv2/api.py . TVDB FAQ: v3 still accessible via a
  legacy key obtained by subscribing; end date not given. https://support.thetvdb.com/kb/faq.php?id=80
- **Kodi:** official "The TVDB v4" scrapers (TV v1.1.6, 2024-04-06); the movie add-on wiki lists an optional subscriber
  PIN setting. https://kodi.wiki/view/Add-on:The_TVDB_v4_(Movies) [official Kodi wiki; TV add-on settings not verified]

### Terms affecting us
- **Attribution** (licensed keys): "attribution with a direct link to TheTVDB.com must be displayed to end users viewing
  metadata"; sample text "Metadata provided by TheTVDB. Please consider adding missing information or subscribing." with
  logo. CLI/libraries may put it in about/readme. https://thetvdb.com/api-information . Logos and colours:
  https://support.thetvdb.com/kb/faq.php?id=79 (page ~5 years old).
- **Caching/storage:** TVDB **encourages** it: "We strongly recommend maintaining your own copy of the database or making
  use of a caching proxy"; reference endpoints "can safely cache ... for a week or even longer". No maximum retention
  found. [official README]
- **Commercial:** ToS general licence is "personal, non-commercial use"; ToS does not grant image rights ("this license
  does not give you the right to use or display images"); no redistribution/sublicensing of API or data (s.2).
- Subscriptions are personal: "you may not share your account, password, or PIN" (s.6).
- TVDB reserves the right to change "interfaces, fees, or licensing terms at any point without notice".

### Rate limits
- **Not found** in official docs (README, swagger, ToS). ToS prohibits "excessive calls ... as determined by us".
  Anecdotal 429s on v4 (Emby forum, 2022). [community]
  https://emby.media/community/topic/109553-tvdb-v4-toomanyrequests-error

### Endpoints (`https://api4.thetvdb.com/v4`, swagger 4.9.0) [official]
- Search: `/search?query=&type=series|movie&year=&primaryLanguage=&remote_id=&offset=&limit=` (index max 5k results).
- External-ID lookup: `/search/remoteid/{remoteId}` (IMDb, EIDR, ...); records carry `remoteIds`.
- Details: `/series/{id}`, `/series/{id}/extended?meta=translations|episodes&short=`, `/movies/{id}`,
  `/movies/{id}/extended`, `/seasons/{id}/extended`, `/episodes/{id}/extended`.
- Episodes by ordering: `/series/{id}/episodes/{season-type}[/{lang}]?page=`, season-type = `default`, `official`
  (Aired), `dvd`, `absolute`, `alternate`, `regional`, `altdvd`, `alttwo`. Episode records have `absoluteNumber`.
  README: series record names its default season type; season types can be named (e.g. "Netflix").
- Titles: `aliases`, `nameTranslations` on records; `/series/{id}/translations/{language}`,
  `/movies/{id}/translations/{language}`, `/episodes/{id}/translations/{language}`.
- Artwork: `/series/{id}/artworks`, `/artwork/{id}`, `/artwork/types`; best poster already on base record.
- Change feed: `/updates?since=<unix seconds>&type=series|episodes|movies|...&action=create|update|delete&page=`;
  **`since` must be < 90 days ago** (400 otherwise; if your copy is older, re-fetch tracked records). Deletions due to
  merges include `mergeToType`/`mergeToId`.

---

## 3. AniList (GraphQL)

### Auth [official]
- Endpoint `https://graphql.anilist.co`. "If you are just using the AniList API to get publicly available data, you do
  not need to deal with authentication." OAuth2 only for private/mutating data (tokens valid 1 year, no refresh).
  https://docs.anilist.co/guide/auth/ . So **no key at all** for Curator.

### Terms [official] https://docs.anilist.co/guide/terms-of-use
- Free for non-commercial use; commercial apps under **$150/month revenue** free without permission; above that need a
  licence (contact@anilist.co).
- "Using the AniList API as a backup or data storage service is strictly prohibited."
- "Hoarding or mass collection of data from the AniList API is strictly prohibited."
- No use in "competing, non-complementary services" (anime/manga list or tracker services). Curator is not a tracker.
- Naming: don't name the app "AniList"; if used, append "UNOFFICIAL" or "for AniList".
- Attribution requirement: **not found**. Caching duration: **not stated** (beyond the no-hoarding/no-backup rules).

### Rate limits [official] https://docs.anilist.co/guide/rate-limiting
- Normal **90 req/min**; page currently says the API "is currently in a degraded state and is limited to **30 requests
  per minute**" (temporary). Complex queries may cost more. Plus a burst limiter.
- Headers `X-RateLimit-Limit`, `X-RateLimit-Remaining`; on excess **429** with `Retry-After` and `X-RateLimit-Reset`, and a
  1-minute timeout. Clients ignoring 429/Retry-After "may be automatically blocked" (unban by email).

### Fields we'd use (Media type, from the public schema; field names are standard but verify with introspection)
- `Page { media(search:, type: ANIME, format_in:) }`, `Media(id:)` / `Media(idMal:)`.
- `id`, `idMal`, `title { romaji english native userPreferred }`, `synonyms`, `format` (TV, TV_SHORT, MOVIE, SPECIAL,
  OVA, ONA, MUSIC), `episodes`, `duration`, `status`, `season`, `seasonYear`, `startDate`, `endDate`,
  `nextAiringEpisode`, `airingSchedule`, `relations { edges { relationType node { id idMal type format title } } }`
  (SEQUEL, PREQUEL, SIDE_STORY, ...), `coverImage { extraLarge large }`, `bannerImage`, `externalLinks`, `isAdult`.
- No TVDB/TMDB/AniDB IDs in AniList; mapping must come from the lists in section 6.

---

## 4. AniDB (HTTP API), brief

The wiki is behind a Cloudflare challenge and could not be fetched directly; facts below are from search snippets of
the official wiki/forum and are partly old. Re-verify in a browser before relying on numbers.
- **Auth:** every request carries `client`, `clientver`, `protover=1`; "All users of the HTTP XML API need to be
  registered" (client registered **by the project**, not per user). Request form:
  `http://api.anidb.net:9001/httpapi?request=anime&client=...&clientver=...&protover=1&aid=<id>` (format from wiki
  snippets/third-party clients). https://wiki.anidb.net/HTTP_API_Definition
- **Limits:** no more than one request per **2 seconds** (wiki; forum moderators advise ~2.5 s, page snippets ~4-6 years
  old); requesting the same dataset more than once a day can get you **banned**; bans decay ~24 h without traffic
  [community, AniDB forum]. https://anidb.net/forum/thread/78853 , https://anidb.net/forum/thread/101170
- **Terms:** must not "download" AniDB via the API. Commercial terms: **not found**.
- **Titles dump:** `anime-titles.xml.gz` (daily; download at most once per day per third-party clients). Anime-Lists
  keeps a copy as `animetitles.xml`.
- Design note: AniDB is only practical as a low-volume, heavily cached secondary source (titles dump + rare per-anime
  calls). Not needed for an MVP if we use the mapping lists.
- **Used since 2026-12-31** with stricter limits of our own (DESIGN.md "AniDB"). Not confirmed against the official pages,
  which couldn't be read: the episode type numbers (1 regular, 2 special), the image host `cdn.anidb.net/images/main/`,
  the title list's address, and the exact error texts.

---

## 5. TVMaze, brief [official] https://www.tvmaze.com/api

- **Auth:** none for the public API (user-level API for Premium members only).
- **Licence:** "Use of the TVmaze API is licensed by CC BY-SA"; usable for any purpose with credit (link back to TVmaze)
  and ShareAlike; Enterprise licence available otherwise.
- **Rate limit:** at least **20 calls / 10 s per IP**; **429** => back off a few seconds and retry. Responses are
  CDN-cached 60 min; full schedule/show index up to 24 h.
- **Endpoints:** `/search/shows?q=`, `/singlesearch/shows?q=`, `/lookup/shows?thetvdb=<id>` / `?imdb=<tt>` (301 to show,
  or 404), `/shows/:id?embed=episodes`, `/shows/:id/episodes`, `/shows/:id/alternatelists` (alternate orderings),
  `/shows/:id/akas`, `/updates/shows?since=day|week|month`.
- Design note: good free, key-less fallback for TV episode lists and TVDB/IMDb cross-IDs; CC BY-SA ShareAlike would
  apply to any redistributed database (not to Curator's code).

---

## 6. Anime ID mapping sources

### Anime-Lists/anime-lists (anime-list-master.xml)
- Repo: https://github.com/Anime-Lists/anime-lists (moved from ScudLee/anime-lists, last pushed there 2023-04-25).
- **Maintained:** yes. Recent commits: 2026-12-04 "New mappings (#651)", 2026-11-29 animetitles update, ~1-3 merged
  mapping PRs per week through Oct-Nov 2026, each followed by an automated "Generate lists" commit.
- **Licence:** **none declared** (GitHub licence API 404; README has no licence section). Treat as all rights reserved;
  widely consumed (HAMA, Kometa, Jellyseerr, Fribb, Kodi AniDB scraper, Jellyfin Ani-Sync). `animetitles.xml` is a copy
  of AniDB's data.
- **IDs mapped:** AniDB -> TVDB series (`tvdbid`, `defaulttvdbseason` incl. `a` = absolute, `episodeoffset`), TMDB TV
  (`tmdbtv`, `tmdbseason`, `tmdboffset`), TMDB movie (`tmdbid`, comma list), IMDb (`imdbid`, comma list), plus per-episode
  `mapping-list` (anidbseason/tvdbseason/tmdbseason, start/end/offset, `;a-b;` pairs, `+` for one-to-many, specials
  `before`). No AniList/MAL/Kitsu IDs. Files: `anime-list-master.xml` (source of truth), `anime-list.xml`,
  `anime-list-full.xml`, `anime-movieset-list.xml`.

### Fribb/anime-lists (anime-list-full.json)
- Repo: https://github.com/Fribb/anime-lists ; generator https://github.com/Fribb/anime-lists-generator
- **Maintained:** yes, automated weekly ("automated list update", Tuesdays ~17:04 UTC; last 2026-12-15).
- **Licence:** **none declared** (licence API 404, nothing in README). Built from Anime-Lists (no licence) and
  **cedya77/anime-offline-database**, which is ODbL-1.0 / DbCL-1.0 (share-alike + attribution for redistributed
  databases).
- **IDs mapped:** `anidb_id`, `anilist_id`, `mal_id`, `kitsu_id`, `anisearch_id`, `anime-planet_id`, `livechart_id`,
  `animenewsnetwork_id`, `simkl_id`, `animecountdown_id`, `imdb_id[]`, `themoviedb_id {tv | movie[]}`, `tvdb_id`,
  `season {tvdb, tmdb}`, `episode_offset {tvdb, tmdb}`, `type`. Files: `anime-list-full.json`, `anime-list-mini.json`,
  `anime-lists-reduced.json`, `anime-offline-database-reduced.json`. It does **not** carry Anime-Lists' per-episode
  `mapping-list`, only season + offset.
- Upstream change in 2026: **manami-project/anime-offline-database was archived 2026-07-04** (final release 2026-27);
  Fribb now uses the continuation **cedya77/anime-offline-database** (pushed 2026-12-13, ODbL).
  https://github.com/cedya77/anime-offline-database
- Alternative: Kometa-Team/Anime-IDs (MIT, auto-updated, last 2026-12-13). https://github.com/Kometa-Team/Anime-IDs

---

## 7. What forces a design decision

1. **TVDB key arrangement (biggest decision).** Options:
   a. Curator project applies for a **licensed key** (free tier < $50k revenue, "requires attribution", open-source
      discount; manual review) and ships it in the binary; users need nothing; optional PIN field. This is the Jellyfin
      model. Requires the attribution + link UI.
   b. Project creates a **user-supported key** (auto-approved) and ships it; every TVDB user must enter a PIN
      ($11.99/yr). Simple but puts a paywall on TVDB for every user.
   c. Run a Skyhook-style proxy (Sonarr). Contradicts "each install calls providers directly"; adds hosted infra.
   d. Each user brings their own key: not the intended model ("keys are per project").
   Recommend (a), with env overrides (`CURATOR_TVDB_API_KEY`, `CURATOR_TVDB_PIN`) so a user with their own
   arrangement can substitute, and the PIN stored as an encrypted secret. Embedding conflicts on paper with ToS s.4
   ("confidentiality of ... API key"); ask TVDB about it in the application.
2. **TMDB caching cap:** stored TMDB data must not be older than **6 months**. Our DB-as-only-state design is fine if
   every TMDB-sourced row has `fetched_at` and a job refreshes anything nearing 6 months; nightly `/tv/changes` and
   `/movie/changes` (<= 14-day window) keeps active items fresh. If the change job falls behind >14 days, fall back to
   per-item refresh. Purge on licence termination.
3. **TVDB `/updates` window is 90 days:** if an install is offline >90 days, re-fetch tracked series instead.
4. **AniList:** no key; must not mirror ("backup", "hoarding"). Store only what's needed for titles in the user's
   library; respect 30/min (degraded) - 90/min, honour `Retry-After`. Fetch AniList on demand, not bulk.
5. **Attribution UI:** TMDB logo + exact notice; TVDB attribution with link (licensed key); TVMaze link + CC BY-SA; an
   About/credits page plus small source badges on detail views covers all.
6. **Rate limiting per provider in the job queue:** TMDB ~40 rps (429), TVDB undocumented (back off on 429), AniList
   90/min headers, TVMaze 20/10 s, AniDB 1 per 2+ s with daily-dedupe. All need persistent backoff state in the DB.
7. **Anime mapping:** use Anime-Lists master XML for AniDB<->TVDB/TMDB episode-level mapping and Fribb JSON for
   AniList/MAL<->AniDB bridging. Neither declares a licence; downloading at runtime per install (not redistributing in
   the image) is the safer posture; Fribb's data includes ODbL-derived content. Credit both on the About page.
8. **Commercial clauses:** TMDB is non-commercial only, TVDB free tier < $50k revenue, AniList < $150/month. Curator
   as free GPL software is fine; a paid hosted Curator offering would need agreements with all three.
