# Changing the source when a provider drops a title: handoff

Asked for by Ian, 2027-01-01. Branch `source-dropped`, on top of `episode-source` (#99). The rules are in DESIGN.md, after "If a provider drops a title".

## What it does
- A series can change its whole source to AniList or AniDB, and back to TVDB or TMDB. The folder's tag changes with it, e.g. `[tvdbid-6000]` to `[anilist-1400]`.
- A title from AniList or AniDB whose episodes come from TVDB or TMDB can go back to its own entry's numbers.
- Every title is refreshed once a day. Before this, nothing refreshed the episodes of TVDB and TMDB series after they were added.
- A refresh that finds the title dropped, or its episode list mostly gone, removes nothing and says so on the title. The list page can filter on it.

## Where
- Migration 00032: `titles.source_issue`, `titles.source_warning`.
- `internal/library/entry_source.go`: an anime entry as the source: its details, its season, and which episodes are its own.
- `internal/library/refresh.go`: jobs `library.refresh` (daily, first 30 minutes after start) and `library.refresh-title` (one per title), and what counts as a lost list.
- `internal/library/source_folder.go`: the tags.
- `internal/metadata/service.go`: any request that gets a 404 for a linked title marks it dropped, not only the sweep.
- HTTP: "When a title's source fails" in `docs/beta-ui/contracts.md`.

## Rollback
The migration's Down drops the two columns. Titles already changed to AniDB need this version: restore the backup instead.

## Limits
- AniList and AniDB list each season as its own entry, so a changed title follows only that one. Episodes of other seasons stay only where there's a file, and Curator stops looking for the rest. The preview says how many.
- Adopting a folder tagged `[anilist-…]` may still choose TVDB or TMDB as the source, as before.
- A library's "Seasons and episodes from" choice has no AniList or AniDB option; that's per title.
- `library.Service.Refresh` still has no caller outside tests; the jobs use `refreshTitle`.
- Automated tests use fake providers. It hasn't run against the real TVDB, TMDB, AniList or AniDB.
