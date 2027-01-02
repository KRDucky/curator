# Importing a folder: handoff

Asked for and approved by Ian, 2027-01-01. Branch `folder-import`, on `main` at `b2360d6`. The rules are in DESIGN.md "Importing a folder", the steps for users in MIGRATE.md "Import a folder".

## What it does
- **Import library** (was Migrate, and Adopt folder in the top bar) starts with a folder. Sonarr, Radarr and Scryer are the other choices, and work as before.
- Adding a folder scans it: Curator lists the folders no title owns, with the title each one is, and adds nothing.
- The user checks the list, picks titles where Curator isn't sure, sets tracking and quality profile, and imports what is ticked.

## Where
- Migration 00033: `folder_scans` (one for each root folder) and `folder_scan_rows`.
- `internal/library/folderimport.go`: looking, choosing and importing. Jobs `library.look` and `library.import-folder`. Both go on where they were after a stop, and say so on the page when they fail for good.
- `internal/library/adopt.go`: `AdoptFolder` and the import share `adopt` and `sureMatch`, so they match by the same rules. A folder that an import refuses isn't put under Unmatched files.
- `internal/server/folderimport.go`, `web/dist/folders.js`, and `importPage` in `web/dist/migration.js`.

## HTTP contract
- `GET /api/v1/folder-import?root=&offset=`: `scan` (null before the first look) with `id`, `state` (`looking`, `ready`, `importing`, `failed`), `total`, `existing`, `loose`, `message`; `counts` by folder state; up to 500 `rows` by path, and `more`.
- `POST` with `action: look` and `root`, or `action: import`, `scan` and `rows` (`id`, `track`, and if wanted `match` and `profile`). 409 with the reason when refused.
- `GET`/`POST /api/v1/manage` are unchanged. `action: scan` still adopts without a list; the page no longer uses it.

## Rollback
The migration's Down drops both tables. Imported titles stay.

## After the first review
- A new scan waits for an import that's being queued from the last one, and then refuses, so it can't take the list away.
- The scan becomes ready and its AniDB check is queued in one transaction, so a retry can't leave the check out.
- `folder_scan_rows.profile_id` has no foreign key: a profile deleted before the import is reported on the folder, not replaced by the default.
- A folder that already is a title says which one.
- `folder_scan_rows.interrupted` marks an import that stopped halfway for good. Importing that folder again reads its files, where a folder that is a title for another reason is left alone.
- A list that's open while the folder is scanned again elsewhere is replaced by the new one.

## Limits
- One title folder each, directly in the root folder. Videos without a folder are only counted.
- An import can't be stopped halfway from the page.
- Titles from a folder import are live at once. Only libraries imported from another manager are staged.
