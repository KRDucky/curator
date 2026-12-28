# M4 follow-up handoff: corroborating evidence and choosing providers

Branch `m4-identity-evidence`, PR #26, from `main` at `bb41e08f1864f83a741cf595814c3cf27ffd384b` (PR #24 merged). Tested commit: `04e18d15dc56f1eaf28df6ec8904af82bca45823`, git tree `56e3866e4349ef5d4f94964c1a7a1e0d5cabad3d`. It fixes the findings on `85f7279`. The commit after it changes only this file.

Separate from M5.7. There is no migration, HTTP endpoint or screen, and `internal/library/nfo/` is unchanged. The rules are in DESIGN.md, "Corroborate like a curator".

## For the reviewer

This finishes the follow-up from the PR #24 re-review: a file named S01E01 with another season's anime ID is no longer adopted silently.

| Where | What |
|---|---|
| `library/parts.go` | an anime ID for one season or cour has to fit the episodes. One rule, `OtherPart`, for files and for releases (`internal/decision/identity.go`) |
| `library/source.go` | which provider a title gets its metadata from; `SuggestSource` |
| `library/source_folder.go` | the tag in the folder's name chooses the source, and follows it |
| `library/source_change.go` | `PreviewSource`, `ChangeSource`; job `library.change-source` |
| `library/adopt.go` | matching by name weighs all providers' answers |
| `library/nfo_review.go` | three lines: the cour check for NFOs of recorded files. Written by Codex, so please look at these. |
| `metadata/animelists` | `Index.Translate`: an episode's place at another provider |

## Corrections after the review of 85f7279

| Finding | Correction | Tests |
|---|---|---|
| P1: the same year alone, or the same name in any year, made two linked records one title | They need a shared name or alias and a year at most one apart. A year nobody gives isn't held against them. Instead, both records may name each other's ID or the same third one, but then name and year can't both differ. One rule, `corroborated`, for choosing a source and for changing it. | `TestProviderSameYearUnrelatedNamesAreNotCorroboration`, `TestProviderSameNameInDifferentYearsNeedsReview`, `TestProviderIDsBothRecordsGiveCorroborateATranslatedName`, `TestSourceChangeSameYearWronglyLinkedIDRenamesNothing` |
| P1: episodes with different names were matched by number | Names that both say something and differ rule out the number. Another episode's own name now also counts against the anime lists when both aired within a week. | `TestSourceChangeConflictingNamedEpisodesDoNotUseNumberAlone`, `TestSourceChangeAnimeListConflictsWithUniqueEpisodeNameOnSameDay` |
| P1: unsafe rename and recovery | The rename is atomic and never replaces (`renameat2` with `RENAME_NOREPLACE`), forward and back. The title folder has to be a real folder. The token holds the identity of the folder and its recorded files: inode, kind, size and time, without following links. A change that was cut short is finished only if the renamed folder still has that identity. A new preview never takes over a renamed folder. | `TestSourceChangeRecovery…` (6), `TestSourceChangeRefusesNonDirectorySource`, `TestSourceChangeNewPreviewNeverTakesOverARenamedFolder`, `TestSourceChangeAtomicRenameCollisionLeavesBothFolders`, `TestSourceChangeRenameNeverReplacesAFolderMadeMeanwhile`, `TestSourceChangeRollback…` (2), `TestSourceChangeFailedSaveRenamesTheFolderBack`, `TestSourceChangeMoveChecksTheFolderItself` |
| P2: the token didn't cover the plan | It covers every episode's place, all outcomes shown, both folder names, the title's file records, what waits for the user in the folder, and the folder on disk. The database part is compared again inside the transaction, the disk just before the rename. | `TestSourceChangeMappingRefreshInvalidatesPreview`, `TestSourceChangeFilePathOrSizeChangeInvalidatesPreview`, `TestSourceChangeFileReplacedOnDiskInvalidatesPreview` |
| P2: recovery skipped the identity check | NFOs and tags are checked in the folder where it is now. A folder that isn't there is refused if it has recorded files or is to be renamed. | `TestSourceChangeRecoveryChecksNFOsAtTheNewFolder`, `TestSourceChangeOfAMissingFolderIsRefused` |

For the re-review:
- **A wrong link doesn't send a title to "Needs you".** The title itself is identified; the odd record isn't used, a note names it where Curator picks the source, and changing to it is refused. `TestProviderSameNameInDifferentYearsNeedsReview` checks exactly that.
- **No migration.** The identity for finishing a change is in the token, and the token is in the job's payload.
- 20 of the 24 new tests fail on the code of `85f7279`, the race for the new name among them. Three pass there: the simple collision and the rollback, since Go's `os.Rename` has a check of its own that isn't atomic, and the failed save. `TestSourceChangeMoveChecksTheFolderItself` calls a function that didn't exist yet.
- 19 rules were broken one at a time in a scratch copy. Seven weren't noticed at first; stricter tests now catch all of them.

## Rules worth knowing

- **Source of a new title.** The TVDB or TMDB tag in the title folder's own name (or AniList, for anime films) decides, once all evidence agrees on the title. Without one: the first provider in the library's order whose episode list isn't empty, has no gaps and isn't cut short.
- **A tag wins over completeness.** A folder tagged TVDB stays on TVDB even if TVDB lists nothing. The result says which provider would do better.
- **An ID on a file must fit exactly.** A folder may carry the ID of its first part and stand for the season or series.
- **Lists that don't say** which episodes an ID has count against nothing.
- **Changing the source** renames the tag in the folder's name. It's refused if the folder's IDs or NFOs are in conflict, the new ID isn't linked to the title or doesn't look like it, the target folder exists, its filesystem can't rename safely, or anything changed since the preview.
- **Disk and database.** The rename is the last step before the commit, and undone if the commit fails. If Curator stops in between, the job's next try recognises the renamed folder by its identity and finishes.
- **Recorded files** keep their episodes, except through a previewed change.

## NFO identification and review

- **Adoption.** NFO IDs are weighed with folder tags as before, and all have to lead to one title. An ID in an NFO identifies the title but doesn't choose its source; only the folder's own tag does.
- **New files.** An anime ID from `season.nfo` (or another title-level NFO) now also has to fit the episodes in the file's name. If not, the file goes to "Needs you", naming the NFO.
- **Recorded files.** When an NFO is edited so that its anime ID contradicts the recorded episode, a rescan lists the file as `NFO review: …`. The file keeps its episode.
- **Changing the source** rereads the NFOs. If they now name another title, the change is refused.
- Reading, writing and the package `internal/library/nfo` are unchanged.

## Changing the source: numbering

Each episode of the old list is looked for in the new one, in this order:

1. By provider episode ID, when only the order changes.
2. By the anime lists. If air date and name clearly say another episode, it needs you.
3. By air date and name together; then the same number with a matching date or name, if the lists line up there; then a date or name that is unique.
4. By number alone, only if the season's other episodes all keep theirs, or the old source listed nothing, and the names don't differ.

Anything else needs you, with the reason, as do two episodes that would land on one. An episode that has a place keeps its database row, and so its Tracked choice and linked film. A file without a place stays recorded without an episode and is listed under "Needs you", unless it's placed by hand in the same change. All IDs stay on the title.

## Changing the source: the folder

| Case | What happens |
|---|---|
| the new name is taken, by a folder or a file | refused, nothing changes |
| the folder can't be renamed (read-only, no permission) | refused, the database is rolled back |
| the folder holds a root folder, or is outside all of them | refused |
| the name would be longer than 255 bytes | refused |
| saving fails after the rename | the folder is renamed back. If its old name is taken by then, or the database can't be asked, it keeps the new name and the error says so. |
| Curator stops between the rename and the commit | the job runs again: the old folder is gone and the new one is the very folder that was previewed, so only the database is updated |
| the new folder isn't certain to be that one | refused; the message says to rename it back |
| the title folder is a link or a file | refused |
| the filesystem can't rename without risking a replacement | refused, with that reason |

Of the table, these have no test of their own: a folder that holds a root folder, a name over 255 bytes, a database that can't be asked, and a filesystem without the safe rename.

## Named regression scenarios

78 tests, all passing with `-race` on both versions.

| Test | PG 15 | PG 18 |
|---|---|---|
| **Seasons, cours and specials** | | |
| `TestEvidenceWrongCourFileTagNeedsReview` | pass | pass |
| `TestEvidenceWrongCourSeasonFolderNeedsReview` | pass | pass |
| `TestEvidenceTitleFolderOfLaterCourNeedsReview` | pass | pass |
| `TestEvidencePendingEpisodeOfAnotherCourNeedsReview` | pass | pass |
| `TestEvidenceNFOAndFileNameCoursConflict` | pass | pass |
| `TestEvidenceValidCourPlacementsAccepted` | pass | pass |
| `TestEvidenceMultiEpisodeAcrossCoursNeedsBothIDs` | pass | pass |
| `TestEvidenceAbsoluteNumbersAndSpecialsStillPlaced` | pass | pass |
| `TestEvidenceSeriesTaggedWithItsFirstCourAccepted` | pass | pass |
| `TestEvidenceRecordedFilesKeepTheirEpisodes` | pass | pass |
| `TestEvidenceEditedNFOIsReviewedButKeepsTheFile` | pass | pass |
| **Choosing the provider** | | |
| `TestProviderAnimeIdentifiedByAniListGetsListedEpisodes` | pass | pass |
| `TestProviderAnimeWithoutListsUsesSameNameAndYear` | pass | pass |
| `TestProviderAnimeFilmPrefersAniList` | pass | pass |
| `TestProviderEmptyRegionalDramasFallBack` | pass | pass |
| `TestProviderIncompleteSeriesFallsBack` | pass | pass |
| `TestProviderUnreleasedSeriesKeepsItsProvider` | pass | pass |
| `TestProviderThatFailsFallsBack` | pass | pass |
| `TestProviderConfiguredOrderDecides` | pass | pass |
| `TestProviderUnlinkedLookalikeIsNotUsed` | pass | pass |
| `TestProviderWrongCrossLinkIsNotUsed` | pass | pass |
| `TestProviderRemovedLinkIsNotUsed` | pass | pass |
| `TestProviderFolderTagChoosesTheDatabase` | pass | pass |
| `TestProviderFolderTagStaysWhenItsListIsPoor` | pass | pass |
| `TestProviderFolderTagOfAnotherTitleIsNotFollowed` | pass | pass |
| `TestProviderDifferentEpisodeCountsAreNotIncomplete` | pass | pass |
| `TestProviderFurtherSeasonIsOnlyNoted` | pass | pass |
| `TestProviderSameNameWithAnotherIMDbIDIsNotUsed` | pass | pass |
| `TestProviderRefreshSuggestsButNeverSwitches` | pass | pass |
| **Names** | | |
| `TestNameSharedAcrossProvidersNeedsReview` | pass | pass |
| `TestNameAlternativeTitleWithYearIdentifiesDrama` | pass | pass |
| `TestNameOfALaterCourNeedsReview` | pass | pass |
| **Changing the source** | | |
| `TestSourceChangePreviewRenumbersByAnimeLists` | pass | pass |
| `TestSourceChangeAppliesThePreview` | pass | pass |
| `TestSourceChangeWithoutListsGoesByAirDateAndName` | pass | pass |
| `TestSourceChangeUncertainEpisodeNeedsYou` | pass | pass |
| `TestSourceChangeListsAgainstAirDatesNeedsYou` | pass | pass |
| `TestSourceChangeFillsPendingEpisodes` | pass | pass |
| `TestSourceChangeRefusesAnOldPreview` | pass | pass |
| `TestSourceChangeRefusesAnotherTitle` | pass | pass |
| `TestSourceChangeKeepsLinkedFilms` | pass | pass |
| `TestSourceChangeShiftedListsNeedYou` | pass | pass |
| `TestSourceChangeWholeSeasonOnOneDayKeepsNumbers` | pass | pass |
| `TestSourceChangeRenamesTheTaggedFolder` | pass | pass |
| `TestSourceChangeFolderNames` | pass | pass |
| `TestSourceChangeNeverOverwritesAFolder` | pass | pass |
| `TestSourceChangeUnwritableFolderChangesNothing` | pass | pass |
| `TestSourceChangeFinishesAnInterruptedRename` | pass | pass |
| `TestSourceChangeToAWronglyLinkedIDRenamesNothing` | pass | pass |
| `TestSourceChangeMovieRenamesItsFolder` | pass | pass |
| `TestSourceChangeRefusedWhileIdentityIsInDispute` | pass | pass |
| `TestSourceChangeRunsAsAJob` | pass | pass |
| `TestSourceChangeRefusesAnUnlinkedLookalike` | pass | pass |
| **Review corrections** | | |
| `TestProviderSameYearUnrelatedNamesAreNotCorroboration` | pass | pass |
| `TestProviderSameNameInDifferentYearsNeedsReview` | pass | pass |
| `TestProviderIDsBothRecordsGiveCorroborateATranslatedName` | pass | pass |
| `TestSourceChangeSameYearWronglyLinkedIDRenamesNothing` | pass | pass |
| `TestSourceChangeConflictingNamedEpisodesDoNotUseNumberAlone` | pass | pass |
| `TestSourceChangeAnimeListConflictsWithUniqueEpisodeNameOnSameDay` | pass | pass |
| `TestSourceChangeRecoveryRefusesSymlinkedDestination` | pass | pass |
| `TestSourceChangeRecoveryRefusesUnrelatedSameSizeFile` | pass | pass |
| `TestSourceChangeRecoveryRefusesAnotherFolderWithTheSameFiles` | pass | pass |
| `TestSourceChangeRecoveryRefusesAReplacedFile` | pass | pass |
| `TestSourceChangeRecoveryRefusesSymlinkedChild` | pass | pass |
| `TestSourceChangeRecoveryChecksNFOsAtTheNewFolder` | pass | pass |
| `TestSourceChangeNewPreviewNeverTakesOverARenamedFolder` | pass | pass |
| `TestSourceChangeRefusesNonDirectorySource` | pass | pass |
| `TestSourceChangeAtomicRenameCollisionLeavesBothFolders` | pass | pass |
| `TestSourceChangeRenameNeverReplacesAFolderMadeMeanwhile` | pass | pass |
| `TestSourceChangeRollbackDoesNotReplaceExistingFolder` | pass | pass |
| `TestSourceChangeFailedSaveRenamesTheFolderBack` | pass | pass |
| `TestSourceChangeMoveChecksTheFolderItself` | pass | pass |
| `TestSourceChangeRollbackLeavesAnotherFolderAlone` | pass | pass |
| `TestSourceChangeOfAMissingFolderIsRefused` | pass | pass |
| `TestSourceChangeMappingRefreshInvalidatesPreview` | pass | pass |
| `TestSourceChangeFilePathOrSizeChangeInvalidatesPreview` | pass | pass |
| `TestSourceChangeFileReplacedOnDiskInvalidatesPreview` | pass | pass |
| **Anime lists** | | |
| `TestIndexTranslate` | pass | pass |

How the first 54 were proven:
- The first 24 were run on the unfixed code. 19 failed as expected. Five passed, as they guard behaviour that was already right: valid cours, absolute numbers and specials, recorded files, the unreleased series and the removed link. The last two were later made stricter, and each then exposed a bug in the new code, now fixed.
- The other source-change and folder tests were run before their code existed, and failed. `TestProviderFolderTagOfAnotherTitleIsNotFollowed`, `TestSourceChangeWholeSeasonOnOneDayKeepsNumbers` and `TestSourceChangeRunsAsAJob` guard what already worked by then.
- Seven were written after the code they cover: different episode counts, a further season, another IMDb ID, a later cour's name, the refresh suggestion, the unlinked lookalike, and `TestIndexTranslate`.
- 22 rules were broken one at a time in a scratch copy. Tests caught 20. The two that survived (unreleased series, change to another title) got stricter tests, which catch them.

## Results

Go 1.27.5, PostgreSQL 15.20 and 18.7 in disposable containers (`curator-test=1`, ports 55625 and 55628).

| Command | PostgreSQL 15 | PostgreSQL 18 |
|---|---|---|
| `TEST_DATABASE_URL=… go test -race -count=1 -json ./...` | 4991 passed, 0 failed, 16 skipped | 4991 passed, 0 failed, 16 skipped |
| `… go test -race -count=1 -v -run '^(TestEvidence\|TestProvider\|TestName\|TestSourceChange\|TestIndexTranslate)' ./internal/library ./internal/metadata/animelists` | 78 passed | 78 passed |
| `… go test -race -count=1 -v -run Migrat ./internal/db` | passed | passed |

The counts include subtests. `TEST_DATABASE_URL` is `postgres://postgres:test@127.0.0.1:<port>/curator?sslmode=disable`.

On ZFS, with `TMPDIR` there: the 42 `TestSourceChange` tests passed on PostgreSQL 18. The runs above used tmpfs.

CI on the tested commit: PostgreSQL 15, PostgreSQL 18, checks and scans, design tools and image build all passed.

Also passed: `gofmt -l .`, `go mod tidy -diff`, `git diff --check`, `go vet ./...`, staticcheck 2026.2.2, govulncheck v1.11.0, the design tool tests and `--check`s, and the image build with `-version`.

**Skipped**, the same on both versions:

| Tests | Why |
|---|---|
| `TestLive` in tmdb, tvdb, anilist, animelists | need network access or keys |
| `TestFetchPinnedCorpus`, `TestPinnedReplayParity`, `TestPinnedSchemaSmoke`, `TestPinnedDictionarry`, `TestPinnedTRaSH`, `TestRealGuides` | need downloaded guide snapshots |
| `TestCrashHelper` | a helper process for another test |
| 5 corpus cases: language 260 and 262 (in two tests each), anime 084 | marked as skipped in the corpus |

**Not tested:** real provider answers, the full anime lists, a real library, and Curator being killed mid-change. The interrupted rename is tested by renaming the folder first, not by a crash. The failed save is a real one, refused by PostgreSQL at commit. The job's payload and handler function are tested, not a run through the job runner.

## Limitations

- Some network, FUSE and pooled filesystems may not support the safe rename. There, changing the source of a tagged folder is refused. Tested here: tmpfs and ZFS.
- Finishing a change that was cut short needs inode numbers that survive a rename and a restart. Where they don't, it's refused and the folder has to be renamed back by hand.
- Providers that name the same episode differently, as in two languages, and give no date leave it to the user.
- "Incomplete" is judged from the lists: empty, gaps, or a season that ends earlier than another provider's. A whole missing season is only noted.
- Only the title folder is renamed. File names, season folders and ID tags on files keep their old text until the naming engine (build step 7).
- A folder without a source tag isn't given one.
- If the user renames a folder's tag themselves, Curator doesn't yet take that as a change of source.
- "Keep old numbering" for one file isn't offered: such a file is placed by hand or left under "Needs you". Undo means changing back, which doesn't restore files left without an episode.
- Daily shows whose dates differ by a day between providers mostly need you, as they can't be told from a shifted list.
- Curator doesn't check whether a download client is seeding from the folder. There are no clients yet; build step 6 has to add it.

## Separate future task

Titles no provider has: home videos, VHS, Betamax and DVD-only releases, and titles described by hand. DESIGN.md "Titles no provider has" has the design and BUILD-PLAN.md lists it as planned. Nothing of it is in this branch.
