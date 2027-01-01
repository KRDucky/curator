# Beta 6: staging of imported libraries

Owner: Claude. Branch `library-staging`. Migration 00028, on top of 00024 (#82) to 00027 (#87). It also contains #83, #84 and #88. The rules are in DESIGN.md "Staging".

## What it does

- **A root folder that a library import creates is staged**, and so are its titles (`root_folders.staged`, `titles.staged`). An import into a root folder that Curator already had stays live. Existing installations stay live too.
- **The lock** (`library.Live`, `Title.Live`): refused for a staged title are renames, imports, replacements, deleting files, season merges and their undo, NFO writing, a source change that renames the folder, collection sync, and sending a release to a client. Scheduled searches, RSS and the automatic NFO job pass over it. Media servers and webhooks hear nothing. Scanning, probing, metadata, corrections, profiles and tracking still work.
- **Preview, apply, stop and undo** (`internal/rename/staging.go`) are the rename engine of #87 limited to one root folder, with its rollback and recovery. There is no second engine.
- An apply takes the picked titles out of the preview into a rename of their own. The preview keeps the rest under a new revision. Undo covers only the group applied last.
- A title goes live in the transaction that ends its rename. The root folder goes live with its last title.

## For the UI

`GET /api/v1/staging?root=&offset=&show=needs|changes|all`, 50 titles a page:

    {root, library, path, state, message, revision,
     counts: {titles, live, ready, needs, skipped, renames, unread},
     writable: {ok, problem}, job: null | {id, completed, total, title, message},
     undo: null | {id, titles, problem}, rows, more}

- `state`: `scanning`, `staged`, `applying`, `undoing`, `stopped`, `failed` or `live`. An empty `revision` means that there is no preview to apply: post `preview`.
- Row: `{title, name, year, id: {provider, value}, state, problem, folder, newFolder, files: [{path, newPath, problem}], filesMore}`. Order: `skipped`, `needs`, `applying`, `ready`, `live`. `show=needs` includes the skipped ones. Folders are below the root folder, files below the title's folder. `files` holds only names that change or can't; for the rest of them, `?root=&title=&fileOffset=` gives `{files, more}`, 200 at a time.
- `POST {action, root, …}`: `preview`; `apply` with `revision`, `names: "rename"|"keep"` and `titles: "all"|[id]`; `stop` with `id` (that of `job`); `undo` with `id` (that of `undo`). If another group was applied or runs by now, both answer 409 and change nothing. All answer 202, with `{id}` except `stop`. 409: out of date, busy, or an import is still running. 422: a folder can't be written to, and nothing has begun. 404: nothing to stop or undo.
- `"all"` means the `ready` titles. `needs` and `skipped` ones have to be picked by ID.

Different from the agreed contract: no `matchedBy` (Curator doesn't record it per title); new are the states `undoing` and `failed`, `message`, `undo` and `counts.skipped`.

`GET /api/v1/manage`: root folders have `Staged` and `StagedTitles`, titles `Staged` and `Root`. The import's report has `stagedRoots`. Whatever is refused because a title is staged answers 409 `{error, staged: true}`.

## Tested

- `staged_test.go` in library, importer, search, rename, connections and server, `TestImportIntoLiveRoot` and `TestReportNamesStagedRoots` in migrate: the lock.
- `internal/rename/staging_test.go`: preview, apply, keep, parts, stop, undo, changes since the preview, interruption, folders without write access. `TestStagingOverHTTP`: the endpoint with the real job runner.
- Each rule was removed once to see a test fail (26 in the lock, 39 in the rest). All were noticed, some only after a test was added.
- The tests of the preview and apply part were written before the code but not run before it, so they were first seen failing in that check.
- In the built image: a movie folder mounted `:ro` was previewed, applying it was refused with 422 and changed nothing, the staged library was still there after recreating the container with write access, and apply and undo then worked, with a subtitle beside the film. The staged records were written with SQL, not by an import from a real Radarr.
- Counts of the full suite are in the pull request.

## Limits

- Not tried on Ian's library.
- Corrections don't update the preview by themselves; it has to be made again. Until then the corrected title is skipped with that reason.
- Right after an import most titles are `needs` with the presets that name codecs, because Curator hasn't read the files yet. The row says so, and `counts.unread` counts down. The user (or the page, when it reaches 0) has to preview again then.
- Undo is refused once a title that went live has a download under way, which automatic searches may start soon after.
- Only library imports stage. Root folders added by hand are live from the start.
