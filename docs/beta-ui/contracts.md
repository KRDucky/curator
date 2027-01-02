# Beta integration contracts

## Deployment

Apply the migration inventory changes (00023) before service access (00024) and the NZBGet client constraint (00025) after it. The working checkouts are separate. Never point an isolated candidate with a missing migration at a production database. Preserve the existing configuration directory and its encryption key across upgrades. Back up the database and configuration together.

The picker lists only container paths below `CURATOR_BROWSE_ROOTS`. The default is `/data`. Use a colon-separated list of absolute mount paths, for example `/media/tv:/media/movies:/incoming`. An explicitly empty value disables listing. Recreate the container after changing mounts or environment. Limit the list to media mounts. Never expose secrets under those mounts. The picker performs no move, copy, directory creation or delete. The actual operations enforce their own policies.

## Settings in place of environment variables

- GET `/api/v1/preferences` returns `log` (`text` or `json`) and `logFrom` (`settings` or `environment`). POST `{"log":"json"}` saves it and applies at once. 422 when `CURATOR_LOG_FORMAT` is set.
- Settings → Remote access uses `/api/v1/sign-in` (`docs/SIGN-IN-HANDOFF.md`). A 401 there can mean a wrong password, so the page stays open instead of reloading.

## Service access

In **Settings → API access**, issue one key per service. Record the one-time value immediately. Rotation and revocation invalidate the previous key. Service keys do not authorize browser sessions or administrative endpoints. The audit view shows the last 100 events from seven days. Cleanup is incremental.

| Consumer | Configuration | Tested boundary |
| --- | --- | --- |
| Bazarr | Host and port reachable from Bazarr, base path `/sonarr` or `/radarr`, appropriate read-only key | Connection and parsing of synthetic TV, episode and movie files. No subtitle mutation |
| Seerr | Same paths, request permission enabled, configured root, immediate search off, no tags | Real client status, roots, profiles, tags, existing titles, new monitored movie and one selected TV season with cached provider responses |
| Jellyseerr and Overseerr | Use the corresponding app paths and request settings above | Compatibility target only. The individual legacy builds have not been run |
| Prowlarr | Existing dedicated Indexers integration | Separate credential and authorization path |
| Notifiarr | Use a private webhook URL from the service for the corresponding library | Import payload contract tested locally. No hosted delivery or monitoring guarantee |

Send `X-Api-Key` over HTTPS or a trusted private network. Seerr 3.5.2 uses the `apikey` query parameter, accepted only on request-enabled keys. Avoid recording full query strings at proxies and in client diagnostics. Do not pass both forms. The stored digest cannot be used to reveal the original value.

The v3 bases are `/sonarr/api/v3` and `/radarr/api/v3`. Status reports a protocol version. The response identifies Curator.

- Both accept GET for `system/status`, `rootfolder`, `qualityprofile` and `tag` (empty until tags exist).
- TV supports GET `series`, optional `tvdbId`, `episode?seriesId=` and `episodefile?seriesId=`. Movies support GET `movie`, optional `tmdbId`, and `moviefile?movieId=`. Numeric IDs after a slash select individual records.
- Request-enabled keys support GET `series/lookup?term=tvdb:123` and `movie/lookup?term=tmdb:123` plus POST to the relevant collection with the provider ID and an existing `rootFolderPath`. The server derives the folder. A nonzero `qualityProfileId` must belong to the app. Optional season selections control tracking.
- Unsupported operations include existing-title updates, tags on requests, immediate searches, command execution, queue and history APIs. The title, profile and episode selection commit together. Newly discovered episodes respect the requested seasons until the user changes the track-new setting. After a network failure check the shelf before retrying.

## Outbound connections

Connections store credentials and URLs encrypted with the configuration key. The list contains health and display fields only. Redirects are refused. A connection maps one local root and one corresponding server folder. Use separate entries for distinct library mappings. Test before enabling. Media tests query server identity or section availability. Notification tests send a message.

- Jellyfin and Emby receive a mapped title path via [Library/Media/Updated](https://dev.emby.media/reference/RestAPI/LibraryService/postLibraryMediaUpdated.html). Jellyfin 10.11.5 accepted the test and update. The collection test separately verified membership with two synthetic video files in a disposable library.
- [Plex](https://developer.plex.tv/pms/) uses a section ID and a path-limited refresh. [Kodi](https://kodi.wiki/view/JSON-RPC_API/v13.5) uses JSON-RPC Ping and VideoLibrary.Scan with a directory. Local HTTP tests cover request shape only.
- Jellyfin movie details can add one movie to an existing collection. The [Jellyfin 10.11.5 items controller](https://github.com/jellyfin/jellyfin/blob/v10.11.5/Jellyfin.Api/Controllers/ItemsController.cs) does not provide the requested provider-ID filter. Curator reads movie and box-set pages in batches of 200 for this explicit action. Large libraries may take longer. Both TMDB IDs must match uniquely and the mapped movie directory must agree. Confirmation rechecks the targets. Curator never creates, renames or removes a collection through this action. Automatic collection synchronization and Plex collection writes remain pending.
- Discord uses an HTTPS webhook with mentions disabled. ntfy uses a topic URL. Generic webhooks accept an optional bearer token and a URL without query parameters. Treat webhook paths as secrets. For Notifiarr, consult its [Sonarr](https://notifiarr.wiki/pages/integrations/sonarr/) and [Radarr](https://notifiarr.wiki/pages/integrations/radarr/) integration guides. Curator currently emits a subset for tests, recorded downloads and source-change renames. It does not emit grab, failure or health events.

Import and replacement notifications are queued after the import is recorded. A folder change through the source picker queues a rename notification. Each job allows four attempts, skips disabled or removed connections and never falls back to a full scan. The import marker and delivery jobs now commit together. Unreadable stored credentials, missing video records and out-of-scope roots appear in connection health and do not block imports. A lost HTTP response can cause a duplicate. The M7, manual import and deletion backends still need corresponding post-success hooks.

Kodi scans the mapped directories after a rename. A stale entry can remain until the next Kodi library clean. Curator never starts a whole-library clean.

Rename webhooks contain the original container folder in `previousPath` and the new folder under the movie or series. Media servers receive separate targeted refresh jobs for both locations. Jellyfin and Emby receive Modified updates at both paths so a delayed rename cannot delete a replacement. A server may retain stale entries until its next scan.

## Library controls

Use GET /api/v1/titles with the existing filters and an optional sort parameter. Supported values are name, name-desc, release, release-asc, episode and episode-asc. The default is name. Dates are newest first unless the user chooses oldest. Reset the offset when changing sort. The server sorts the entire filtered result before pagination. SortDate is optional. Release uses the selected provider's cached first air or release date, falling back to the title year. Episode uses the last recorded air time up to now. Missing dates come last. Movies have no episode sort in their own libraries.

Keep Library settings reachable from each shelf. Provider order applies to new titles. Changing a specific title requires a verified linked provider, a preview and explicit confirmation. Keep the episode mapping, folder change and recovery warnings visible. Never apply a library preference retroactively.

## Quality profile wizard

GET /api/v1/profiles?library=tv (or anime, movies, anime_movies) supplies profiles, available quality keys, questions, default guide and languages. Display language names and ISO 639 codes. Submit the stable Key as the spoken language. Preserve saved choices and keep original and any distinct.

The local wizard uses the existing create action and needs no accepted guide. A local profile allows just the selected resolution and listed sources at creation. The editor lets users change quality order, cutoffs and custom format scores afterward. Saving a profile and assigning a library default are separate actions.

Guide mode posts preview-wizard to the same endpoint with a wizard object containing guide, name and answers keyed by question ID with arrays of choice IDs. Include the existing profile id to rerun it. Only show questions for the active library and supported choices for the selected guide. Show conflicts without a save action. Otherwise display effective settings, scores, reasons and any changes. Submit save-wizard with the same input and the returned preview token inside wizard. A 409 requires another preview. The server recomputes the recommendation and saves through guide sync. Do not submit generated scores as manual overrides.

### Missing episode listings

On a series with no confirmed episode rows, Episodes shows the selected provider’s summary count when available. Pending file placeholders remain visible. Find episode listing posts action `recover-episodes` to the title source endpoint. A successful retry on the current provider saves the listing. A linked alternative returns a preview only. Preserve the folder and file impact review, confirmation and revision check before changing source. If no unique usable link exists, show the returned notes. Never generate episodes from a count or match by title text.

### Seasons and episodes from another provider

A series can take its seasons and episodes from TVDB or TMDB while its name, folder and details stay with its own source. `EpisodeProvider` and `EpisodeID` on a title say where they come from and are empty when that's the title's own source. Show that provider wherever the page explains episode numbers.

Post `episodes: true` with the actions `preview` and `change` of the title source endpoint. The plan then has `Episodes` set and the same folder before and after. "Find episode listing" returns such a plan too, so post its change with `episodes: true`.

GET and POST /api/v1/library-preferences carry `episodes`, the library's choice for new titles. Post it on its own; `[]` means each title's own source. For titles already there, GET /api/v1/episode-source?library= lists the last preview, and POST takes `action` `preview` or `apply`. Poll while a title's `State` is `waiting` or `applying`. Applying leaves out titles in `review`; show their `Reason` and link to the title.

### When a title's source fails

Titles carry `SourceIssue`: `dropped` (the provider no longer has the title), `episodes` (its episode list shrank too much to be used) or empty, and `SourceWarning`, the sentence to show. Nothing was removed in either case. Offer the source picker. For `episodes`, POST /api/v1/titles/{id}/source with `action` `accept-episodes` uses the shorter list and returns the title; confirm first. The title list takes `files=source` for titles with an issue, and its rows have `SourceIssue`.

A series can now change its whole source to `anilist` or `anidb`, which renames the folder's tag, and a title from either can go back to its own numbers with `episodes: true`. AniDB details may not be stored yet: the preview is then refused, with the reason to show.

### AniList in Upcoming

The agenda endpoint calls Store.Calendar. The Days and Month views combine confirmed episodes, movie releases and future AniList broadcasts before sorting and limiting the result. The legacy seven-day agenda also includes these notices. Rows with `ScheduleOnly: true` carry a title ID, episode number and exact broadcast time, including midnight UTC. Label them “AniList · Episode” with the broadcast number. Do not display season, file availability or episode actions for them. Selecting the title opens the existing detail page. Recent and missing views use the normal episode records only.

The library job checks up to 25 due tracked anime each minute. It uses the existing rate-limited AniList client, the selected AniList ID or a unique linked ID, and the PostgreSQL metadata cache. Successful answers, including empty schedules, refresh after six hours. Failed or omitted entries retry after 15 minutes and cannot extend a cached answer past 24 hours. Untracking, disabling AniList in the library order or acquiring a full provider episode list immediately hides the fallback. A numbered AniList episode without a date can still receive a schedule notice unless it is untracked or already on disk. No source, file or episode writes are made by this job.
