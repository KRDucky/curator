# Beta 3b, part 2: naming settings, preview, rename and undo

Owner: Claude. Branch `naming-rename`, on top of `naming` (#86). Review by Codex. Migration 00027, after 00024 (#82), 00025 (#84) and 00026 (#85).

## What it does

- **Settings per library** (`rename.Settings`, in the `settings` table): the formats of the title folder, season folder, specials folder and file. Saving never renames anything.
- **Preview** (`Service.Preview`, job `library.rename`): works out every title's new names and writes them down. It changes nothing on disk. Only the saved formats can be previewed.
- **Rename** (`Service.Apply`): does the preview the user looked at, by its revision. A preview that isn't the newest, or whose formats are no longer the saved ones, is refused. Each title is looked at again just before it's touched; if anything in its folder changed, it's skipped with that reason.
- **One title at a time:** its files first, its folder last. The database follows each step: files, NFO records, and the import targets that seeding torrents are looked for by.
- **Rollback:** if one name can't be given, the whole title gets its old names back, with the reason. The other titles go on.
- **Recovery:** a rename that was cut short goes on a minute later, or at the next start, from what the job wrote down.
- **Undo** gives all old names back, as long as no later rename was done. Where something is in the way it says so, and can be tried again.
- **What goes along:** subtitles, artwork and NFOs named after a video get its new name. A season's other files follow when all of its videos go to one folder. Everything else in the title's folder moves with that folder.
- **What is left alone, with the reason:** a folder that holds another title or a root folder, a folder that is a link, a new name that's taken, two titles wanting the same folder, and a video whose format needs media details that haven't been read.
- Imports, season merges and provider changes wait while a title is being renamed, and a rename waits for them. Until it ends, the title can't be deleted either.
- New imports and merged seasons name a season's folder by the library's format, no longer always `Season 01`.

## Only the capitals change

On a filesystem that ignores case (a Windows or Mac share, a casefolded dataset), Linux takes both names for one, does nothing and reports success. So `transfer.Recase` goes by way of a third name, `.curator-rename-<hash>`, and `transfer.Settle` gives the old name back after a crash in the middle. The provider change's folder rename uses the same.

## For the UI

`/api/v1/naming?library=tv|anime|movies|anime_movies`, signed in like the rest, as `web/dist/naming.js` has it:

- `GET` → `{fields:[{id,label,value}], presets:[{name,formats}], tokens:[{token,description}]}`. Movies have the fields `folder` and `file`; series also `season` and `specials`.
- `POST {action:"preview"|"save", formats}` → 200 `{preview:[paths]}`, or 200 `{errors:{field: reason}}`.
- `POST {action:"impact", formats}` → 202 `{id}`; 409 if the formats aren't saved or another rename is busy.
- `POST {action:"rename", formats, revision, titles:"all"}` → 202 `{id}`; 409 if the preview is out of date.
- `POST {action:"undo", id}` → 202 `{id}`; 404 if there is nothing to undo, 409 if a later rename is in the way.
- `GET …&id=&offset=` → `{state, message, revision, changes, problems, rows:[{from,to,problem}], more}`, 100 rows a page. `changes` and `problems` count the rows of all pages, so a rename can be offered without loading them all. States: `queued`, `scanning`, `ready`, `renaming`, `done`, `failed`. While undoing the state is `renaming`, afterwards `done`.
- Every row without a `problem` is a real change.

## Tested

- `TestRenameSurvivesACrashAnywhere`, `TestRollbackSurvivesACrashAnywhere`: the database fails at each write in turn, after the disk has changed, while renaming, rolling back and undoing. Every run ends with the same files and records as an undisturbed one.
- `TestRenameAfterACrashLooksAgain`: files changed, deleted or put in the way before the next start, and a disk that isn't mounted.
- `TestNamingPage`: the endpoints with the real job runner, from saving to undo.
- `FuzzPlanFiles`: no two files get one name, and no order of moves replaces a file.
- `TestRenameOnlyCapitals` runs everywhere, but only a filesystem that ignores case shows the fault above. To run it there, without root (Linux 6.13 or newer):

      go test -c -o /path/rename.test ./internal/rename
      cd internal/rename && unshare -Urm sh -c 'mount -t tmpfs -o casefold=utf8-12.1.0 none /path/dir &&
        mkdir /path/dir/x && chattr +F /path/dir/x &&
        TMPDIR=/path/dir/x CURATOR_TEST_IGNORES_CASE=1 /path/rename.test -test.count=1'

  The suites of `rename`, `transfer`, `library` and `importer` pass there. CI doesn't run this.
- Counts of the full suite are in the pull request.

## Limits

- Not tried on Ian's library, nor on a real SMB or NFS share.
- All titles of a library are renamed together; single titles can't be chosen yet.
- New files keep their release's name on import. Renaming on import, and after FileFlows, isn't built.
- Where case is ignored, a season folder's own capitals stay (`season 01`), since it's the same folder. The title folder and files do change.
- A filesystem that can't rename without the risk of replacing a file is refused.
- A title's folder can't be a link: a new title is refused there, with the reason. Adoption still offers a linked folder but reads no files in it, as it did before this branch.
- Media servers aren't told about new names until #82's and #83's connections are merged. `rename.Config.Renamed` is the place. It gets the title with its folder before and after, once for each title that was renamed and once if the user undoes it, never for one that got its old names back because something failed. The folder can be the same, when only files changed. It gets the transaction that ends the title's rename, so that a crash neither loses nor repeats the notice: `connections.Store.Renamed` needs a form that writes its jobs in a given transaction, as `AfterImport` does.
