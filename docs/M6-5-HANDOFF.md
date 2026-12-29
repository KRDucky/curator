# M6.5: merging duplicate season folders

Owner: Claude. Branch `m6-5-seasons`. Review by Codex. Migration 00022.

## What it does

The rules are in DESIGN.md "Naming and import". `internal/importer/seasons.go`:

- After an import, `title.seasons` looks at the seasons that got files. `Season 1`, `Season 01` and `S01` become `Season 01`. Names that say more are left alone, and so is a season with one folder.
- The plan is stored (`season_merges`, `season_moves`) before anything moves, and an interrupted one is finished.
- Everything in the folders moves. Nothing is overwritten: a different file of the same name gets ` (2)`, along with the subtitles and NFO named after it. An identical copy goes to `.curator-recycle`. Files are compared in full, once when planning and again right before the move.
- `internal/library/moved.go`: the records follow a file in the transaction that marks it as moved. IDs, episodes and the ownership of NFOs stay.
- For an identical copy, `season_moves.dropped` keeps its record, episodes, NFO row and import, and what the file that stays gained. Undo restores them. Episodes that were changed since on the file that stays are kept.
- `Store.HoldFiles` is a lock per title. A rescan, an NFO export and a change of source hold it, and so does a merge from its plan to its last file. It must not be nested. A change of source is refused while a merge or an undo is open.
- `db.DB.Hold` is behind that lock and the importer's own. At most 6 of the 10 connections may hold locks, so that queries always get one, and a lock within a lock shares its connection.

It stops, with a reason and without moving anything, if there's a link or special file in a folder, another title has files there or in the folder that all goes into, an import for the title isn't finished, or one of Curator's downloads is still using the folder. A file that another program adds meanwhile is moved too, in a merge of its own. It also stops for names that aren't valid UTF-8, that would get too long, or that the file system can't rename safely. The newest merge of a season is tried again every hour if it stopped, unless it was undone.

## For the UI

`Application.Importer`:

- `Merges(ctx, titleID)`: newest first, with `Moves`.
- `UndoMerge(ctx, id)` checks that every file is unchanged and its old place is free, then queues the work. It returns `search.ErrNotFound` or a `*decision.Refused`. It's possible for `done`, and for `stopped` with moves.

## Limits

- The target is always `Season 01` until the naming engine exists.
- Two videos of one episode are both kept, but not yet listed under "Needs you".
- Folders whose names say more aren't offered as a preview yet.
- Curator only knows its own downloads. A torrent that you added yourself and that seeds from inside a season folder loses its files' place; Undo restores it.
