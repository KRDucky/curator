# Beta 1: migration inventory stability

Owner: Claude. Branch `migration-inventory`, based on `main` at `0d3b83b`. Review by Codex. Migration 00023.

## What was wrong

"The inventory changed. Preview again before importing." appeared although nothing had changed. The revision hashed the source's reply as it came. Reproduced against a real Sonarr 4.0.20:

- **Order.** A Sonarr that keeps its data in PostgreSQL moves a series to the end of its list whenever it's edited. Any edit in Sonarr between preview and import, even one Curator doesn't import, refused the import.
- **File counts.** Each episode that Sonarr imported changed its count. A stand-in reproduces this one.
- **Raw JSON of custom formats and profiles.** Another order of formats, scores or object keys counted as a change. So did the order of a Scryer title's IDs and files.

An interrupted import continues by position, so the order also decided which title came next.

## What it does now

- `Inventory` sorts titles by the source's own ID, and each title's IDs, before anything else uses them.
- `internal/migrate/revision.go`: the revision is the hash of a `snapshot` of what the preview showed. File counts are left out, and the import reads them again. Whether a title has any files is kept.
- `library_previews` keeps the last 10 snapshots, and the one of a running import. A refusal compares them and says what changed, with at most three names of each kind.
- Revisions start with `v2:`. A preview or a queued import from an earlier version is refused with that reason.
- Every mapped root needs a library. `source` keeps the source's own classification.
- All titles that share a provider ID with another title of the source need review, also if the other one is outside the mapped roots. Before, that one was ignored.

## For the UI

`POST /api/v1/migration`, no new fields:

- `source.rootLibraries` takes `source` besides the four libraries, and needs an entry for every root. Titles of a root without one come back with a `Problem`.
- The 409 `error` says what changed. It holds names from the source: show it as text, never as HTML.

The interim form asks for the library and starts without a choice. "Reuse mappings" of an older import leaves it open too.

## Tested

The commit that adds this file holds the tested code. Its Git tree without this file is `f07bb41f3e03550c972662de8a22d95940de2652`.

- `go test -race -count=1 ./...` as uid 1000 with `TEST_DATABASE_URL` set, on PostgreSQL 15 and on 18: **5,634 passed, 0 failed, 16 skipped** on each (subtests included).
- An earlier run on 15 failed once in `TestPortInUseFailsWithAFix`: its 30 seconds ran out waiting for the migration lock, while two suites and an image build ran at once. It passed 15 of 15 times alone, and in the final run.
- `gofmt -l .`, `go vet ./...`, `go mod tidy -diff`, staticcheck 2026.2.2, govulncheck v1.11.0, `node --check web/dist/*.js`, `python3 -I -m unittest discover -s design -p 'test_*.py'`: clean.
- `docker build -f deploy/Dockerfile .`: builds and starts.
- **Real Sonarr 4.0.20 with PostgreSQL 18.7**, disposable, with 1,500 synthetic series, and the built image: a changed monitoring flag was refused and named; a reordered list was imported; Curator was killed after 128 titles, the list was reordered again, and the import finished with every title once and in order. No TVDB key was set, so each title ended with that as its reason: adding titles is only covered by the existing tests.
- The form in Chromium at 1280 and 390 pixels wide.
- Taking out each rule by itself made a test fail (11 changes).
- The Sonarr, image and browser runs came before one change from Codex's review, which only affects how titles that share an ID are listed. The suites ran after it.

Named scenarios, all in `internal/migrate/revision_test.go`:
- `TestIdenticalInventoryDifferentOrder`, `TestIdenticalScryerInventoryDifferentOrder`, `TestIdenticalInventoryDifferentMapOrder`, `TestAnotherFileKeepsPreview`, `TestUnchangedInventoryAllowsImport`
- `TestGenuineChangesInvalidatePreview`: added and removed titles, changed identity, duplicate ID, folder mapping, destination library, source folder, monitoring, all files gone, options, missing folder
- `TestManySharedIDsStayCheap`
- `TestDuplicateIDsStayInReviewInAnyOrder`, `TestDuplicateIDOutsideMappedRootsNeedsReview`, `TestRootWithoutLibraryChoiceNeedsReview`
- `TestResumedImportPreservesStableTitleOrder`, `TestResumedImportRefusesChangedInventory`, `TestImportFromEarlierVersionIsRefused`

The 16 skips are the same as before: 5 live metadata checks and reference profiles that need keys or exports, 2 that need pinned guides, 3 that need special mounts, 1 helper process, and 5 corpus cases whose difference from Sonarr or Radarr is recorded with its reason.

## Limits

- Not tested against a real Radarr or Scryer: only against stand-ins with their format.
- Sonarr's episode monitoring is read at import. It isn't in the preview, so a change to it isn't noticed.
- An import that is refused while continuing keeps the titles it had added. Preview and import again to go on.
- `-migrate-library -apply` on the command line reads the source and imports at once. It has no preview to compare with.
- CLI files need `library` or `rootLibraries` now.
