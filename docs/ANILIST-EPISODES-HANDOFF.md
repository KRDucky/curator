# AniList episodes: handoff

Ian, 2027-01-01: "also make use of the anilist API". Branch `anilist-episodes`, stacked on `anidb` (#96), with `claude/glass-ui` 9c9e5c7 merged in. The rules are in DESIGN.md "AniDB", under "AniList's own count".

## What it does
- AniList series get numbered episodes at once, with AniDB off or still waiting.
- Dates come from `airingSchedule` and `nextAiringEpisode` (first 50 rows), names from `streamingEpisodes` if their numbers fit.
- AniDB's list replaces the count and keeps episode rows, files and tracking. The count never replaces a better list.
- An existing folder is read before its title gets episodes: on adoption, from Needs you and in a migration.
- "Find episode listing" tries AniDB, then a linked TVDB or TMDB listing, then the count. It stays available while names or dates are missing.

## Where
- `internal/metadata/anilist/episodes.go`, `convert.go`, `media.graphql`.
- `internal/library/anidb.go`: `syncAniList`, `aniDBSeasons`, `saveAniList`, `keepsList`, `trackFirstList`, `queueAniList`. Job `library.anilist`, every 6 hours.
- `internal/library/rescan.go`, `adopt.go`, `service.go`, `episode_recovery.go`.
- `web/dist/title.js`: when the listing notice shows.
- No migration and no change to an HTTP contract. Rollback: the older version reads the same rows.

## Limits
- One AniList entry is usually one season. Files of later seasons in the same folder stay as they were, without episodes from a provider. TVDB or TMDB as the source covers them.
- Undated episodes aren't searched for automatically.
- AniList gives no episode IDs; Curator's are `anilist-<media>-<number>`.
- Details stored before this version have no dates or names until they're next refreshed.

## Not included
Signing in to an AniList account, or importing its lists.
