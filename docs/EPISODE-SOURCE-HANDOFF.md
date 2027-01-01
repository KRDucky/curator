# Separate source for seasons and episodes: handoff

Approved by Ian, 2027-01-01. Branch `episode-source`, on top of `anilist-episodes` (#98), which is on `anidb` (#96). The rules are in DESIGN.md "Separate source for seasons and episodes".

## What it does
- A series keeps its title, description, folder and folder tag from one provider and takes seasons, episode numbers, names and air dates from TVDB or TMDB.
- **New titles** follow the library's choice (Settings, Metadata providers, "Seasons and episodes"). Without a choice nothing changes.
- **Existing titles** change only through a preview: on the title page under "Metadata source", or for the whole library. Applying the library preview leaves out every title with a file or linked film that has no sure place.
- "Find episode listing" now changes only the episodes, where it used to change the whole source.

## Where
- Migration 00031: `titles.episode_provider`, `titles.episode_id` (empty: the title's own source), `episode_source_reviews`.
- `internal/library/titles.go`: `EpisodeSource()`. Anything that numbers, places or looks up episodes uses it; names, folders and details use `Source()`.
- `internal/library/source_change.go`: `PreviewEpisodeSource`, and `SourceChange.Episodes`. Same plan, token and locks as a full change.
- `internal/library/episode_source.go`: the library's choice, its preview and applying it. Jobs `library.episode-review` and `library.episode-apply`, one per title.

## HTTP contract
- `POST /api/v1/titles/{id}/source`: `preview` and `change` take `episodes: true`. The plan has `Episodes`.
- `GET`/`POST /api/v1/library-preferences?library=`: `episodes`, a list of `tvdb` and `tmdb`; `[]` for each title's own source. Sent on its own.
- `GET /api/v1/episode-source?library=`: `titles` with `Title`, `Name`, `State` (`waiting`, `ready`, `review`, `applying`, `applied`), `Provider`, `Files`, `Moved`, `NeedsYou`, `Reason`. `POST` with `action` `preview` or `apply`.
- Titles have `EpisodeProvider` and `EpisodeID`, empty when the episodes come from the title's own source.

## Rollback
The migration's Down drops the columns and the preview table. Titles that were changed keep their episodes, but the older version would then ask the title's own source for them. Restore the backup instead.

## Limits
- An AniList title can't go back to AniList's own count. The page says so before the change. The next branch adds it.
- Nothing refreshes the episodes of TVDB and TMDB series after they're added. That was so before this change, and is the next branch too.
- Names and dates aren't filled in from a second provider, and artwork has no choice of its own yet.
- A title with a hand-picked episode order is left out of the library preview.
