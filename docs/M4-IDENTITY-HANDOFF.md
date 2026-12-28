# M4 follow-up handoff: corroborating evidence and choosing providers

Branch `m4-identity-evidence`, from `main` at `bb41e08f1864f83a741cf595814c3cf27ffd384b` (PR #24 merged). Tested commit: `b96b0a128ad019e98fa2b26496ee2b0776b48fd3`, git tree `ce7b4bbf72ba0318ae7d4c3ef0b38f45cb1c5f86`. The final results below were run on that tree just before it was committed. The commit after it changes only this file.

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

## Rules worth knowing

- **Source of a new title.** The TVDB or TMDB tag in the title folder's own name (or AniList, for anime films) decides, once all evidence agrees on the title. Without one: the first provider in the library's order whose episode list isn't empty, has no gaps and isn't cut short.
- **A tag wins over completeness.** A folder tagged TVDB stays on TVDB even if TVDB lists nothing. The result says which provider would do better.
- **An ID on a file must fit exactly.** A folder may carry the ID of its first part and stand for the season or series.
- **Lists that don't say** which episodes an ID has count against nothing.
- **Changing the source** renames the tag in the folder's name. It's refused if the folder's IDs or NFOs are in conflict, the new ID isn't linked to the title or doesn't look like it, the target folder exists, or anything changed since the preview.
- **Disk and database.** The rename is the last step before the commit, and undone if the commit fails. If Curator stops in between, running the change again recognises the renamed folder by its recorded files and finishes.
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
4. By number alone, only if the season's other episodes all keep theirs, or the old source listed nothing.

Anything else needs you, with the reason, as do two episodes that would land on one. An episode that has a place keeps its database row, and so its Tracked choice and linked film. A file without a place stays recorded without an episode and is listed under "Needs you", unless it's placed by hand in the same change. All IDs stay on the title.

## Changing the source: the folder

| Case | What happens |
|---|---|
| the new name is taken, by a folder or a file | refused, nothing changes |
| the folder can't be renamed (read-only, no permission) | refused, the database is rolled back |
| the folder holds a root folder, or is outside all of them | refused |
| the name would be longer than 255 bytes | refused |
| saving fails after the rename | the folder is renamed back. If the database can't be asked which name it has, the folder stays, and the error says to run the change again. |
| Curator stops between the rename and the commit | the job runs again: the old folder is gone and the new one has all recorded files with their sizes, so only the database is updated |
| the new folder doesn't match the recorded files | refused |

The collision check comes just before the rename and isn't atomic with it. Linux refuses to rename a folder over one that has anything in it, so at worst an empty folder created in that instant is replaced. Of the table, the taken name, the unwritable folder and the finished rename have tests; the other rows don't.

## Named regression scenarios

54 tests, all passing with `-race` on both versions.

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
| **Anime lists** | | |
| `TestIndexTranslate` | pass | pass |

How they were proven:
- The first 24 were run on the unfixed code. 19 failed as expected. Five passed, as they guard behaviour that was already right: valid cours, absolute numbers and specials, recorded files, the unreleased series and the removed link. The last two were later made stricter, and each then exposed a bug in the new code, now fixed.
- The other source-change and folder tests were run before their code existed, and failed. `TestProviderFolderTagOfAnotherTitleIsNotFollowed`, `TestSourceChangeWholeSeasonOnOneDayKeepsNumbers` and `TestSourceChangeRunsAsAJob` guard what already worked by then.
- Seven were written after the code they cover: different episode counts, a further season, another IMDb ID, a later cour's name, the refresh suggestion, the unlinked lookalike, and `TestIndexTranslate`.
- 22 rules were broken one at a time in a scratch copy. Tests caught 20. The two that survived (unreleased series, change to another title) got stricter tests, which catch them.

## Results

Go 1.27.5, PostgreSQL 15.20 and 18.7 in disposable containers (`curator-test=1`, ports 55625 and 55628).

| Command | PostgreSQL 15 | PostgreSQL 18 |
|---|---|---|
| `TEST_DATABASE_URL=… go test -race -count=1 -json ./...` | 4950 passed, 0 failed, 16 skipped | 4950 passed, 0 failed, 16 skipped |
| `… go test -race -count=1 -v -run '^(TestEvidence\|TestProvider\|TestName\|TestSourceChange\|TestIndexTranslate)' ./internal/library ./internal/metadata/animelists` | 54 passed | 54 passed |
| `… go test -race -count=1 -v -run Migrat ./internal/db` | passed | passed |

The counts include subtests. `TEST_DATABASE_URL` is `postgres://postgres:test@127.0.0.1:<port>/curator?sslmode=disable`.

Also passed: `gofmt -l .`, `go mod tidy -diff`, `git diff --check`, `go vet ./...`, staticcheck 2026.2.2, govulncheck v1.11.0, the design tool tests and `--check`s, and the image build with `-version`.

**Skipped**, the same on both versions:

| Tests | Why |
|---|---|
| `TestLive` in tmdb, tvdb, anilist, animelists | need network access or keys |
| `TestFetchPinnedCorpus`, `TestPinnedReplayParity`, `TestPinnedSchemaSmoke`, `TestPinnedDictionarry`, `TestPinnedTRaSH`, `TestRealGuides` | need downloaded guide snapshots |
| `TestCrashHelper` | a helper process for another test |
| 5 corpus cases: language 260 and 262 (in two tests each), anime 084 | marked as skipped in the corpus |

**Not tested:** real provider answers, the full anime lists, a real library, and Curator being killed mid-change. The interrupted rename is tested by renaming the folder first, not by a crash. The job's payload and handler function are tested, not a run through the job runner.

## Limitations

- "Incomplete" is judged from the lists: empty, gaps, or a season that ends earlier than another provider's. A whole missing season is only noted.
- Only the title folder is renamed. File names, season folders and ID tags on files keep their old text until the naming engine (build step 7).
- A folder without a source tag isn't given one.
- If the user renames a folder's tag themselves, Curator doesn't yet take that as a change of source.
- "Keep old numbering" for one file isn't offered: such a file is placed by hand or left under "Needs you". Undo means changing back, which doesn't restore files left without an episode.
- Daily shows whose dates differ by a day between providers mostly need you, as they can't be told from a shifted list.
- Curator doesn't check whether a download client is seeding from the folder. There are no clients yet; build step 6 has to add it.

## Separate future task

Titles no provider has: home videos, VHS, Betamax and DVD-only releases, and titles described by hand. DESIGN.md "Titles no provider has" has the design and BUILD-PLAN.md lists it as planned. Nothing of it is in this branch.
