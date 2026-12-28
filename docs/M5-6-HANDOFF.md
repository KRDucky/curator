# M5.6 handoff: decision engine and traces

Branch `m5-5-6-claude`, from `main` at `cdffe6995b91ecb7fcc6286586fabd1738e8cdc1` (PR #22 merged). Tested commit: `66aa749ed5109454cd9dd11d4aec161767357f9c`, git tree `269e918854ab39873e1d26bc9556110e93cef49a`. All results below are from that commit. The commit after it changes only this file.

M5.6 decides; it downloads nothing. This version has the corrections for Codex's review of pull request 24; see "Review corrections". There is no M5.7, M5.8, HTTP endpoint, screen, download client or FileFlows integration here, and no Codex-owned package is changed.

## Review corrections

All eight findings of Codex's review were right and are fixed.

| # | Finding | Now |
|---|---|---|
| 1 | an ID echoed by the indexer let through other titles and years | it can only count against a release |
| 2 | the first matching anime-list entry decided | all entries are weighed; any contradiction rejects |
| 3 | an ID for one season passed for another | the ID must have the release's episodes |
| 4 | formats on a file ignored its known resolution | they use the quality the comparison uses |
| 5 | trying another codec also changed the group | only words for the codec change |
| 6 | an old AV1 name outranked the probe | the probe decides, both ways |
| 7 | the note on missing metadata came too early | it's written last, and names only what is missing |
| 8 | cached metadata was ignored without a client | `Stored` needs no client. It keeps kind, language and expiry, and writes nothing. |

For 8, `metadata.ServiceConfig` has a new optional `TMDBLanguage`, used only without a TMDB client. The other package changes are `animelists.Index.Holds` and its `Slot`. There is no migration, and no Codex-owned package is changed.

The review's P3 note, on closing listeners, is left as it was: it isn't a blocker.

## What is new

| Where | What |
|---|---|
| `internal/decision` | the engine (`engine.go`, `identity.go`, `files.go`, `codec.go`), its input and trace (`input.go`, `trace.go`), storage and cleanup (`store.go`), and the service that gathers the facts, with the release tester (`service.go`) |
| `internal/db/migrations/00012_decisions.sql` | table `decisions` |
| `cmd/curator/decision_jobs.go` | the daily cleanup job, `decision.sweep` |
| `internal/library/release.go` | `PlaceRelease`: which episodes a release name holds, by the same rules as files on disk; `ReleaseIDs` |

Small changes to other packages, all Claude's from M3 and M4:

| Where | What |
|---|---|
| `library/reverse.go`, `library/identify.go` | parts of the file rules pulled out as functions, so releases use them too. Same behaviour. |
| `metadata/service.go` | `Service.Stored`: a title from the cache, never asking a provider |
| `metadata/ids.go` | `Provider.OnePerTitle` and `ID.Check` made public |
| `parser/parse.go` | `ParseAt`: `Parse` with the time given, since the parser refuses air dates in the future |

## The contract

```go
engine, err := decision.NewEngine(rules)  // Rules: profile, formats, fixes, sizes, blocked, anime lists
d, err := engine.Decide(input)            // Input: release, library, title, wanted episodes, files, time
```

- **Pure.** The engine reads no database, clock or network. The same input gives the same decision, byte for byte. One engine can be used from many goroutines.
- **An error means the input can't be judged**, such as a profile whose format wasn't given. Anything wrong with the release is in the decision.
- **`Decision`** has the ten checks in the order of `CheckKinds`, each with an outcome and a reason, one verdict with its reason, every format with its score, and how the release, title, episodes and files were read. It stands alone: later changes to a title or profile don't change it.
- **Check outcomes** are `passed`, `failed`, `undecided` and `skipped`. `undecided` stops a grab just as `failed` does.
- **Verdict**, the first that applies:

| Verdict | When |
|---|---|
| Rejected | title, episodes, quality, language, size, minimum score or never-grab stops it |
| Not needed | upgrade or cutoff stops it |
| Waiting | only the delay stops it; `WaitUntil` says until when |
| Grabbed | nothing stops it. Acting on it is for the caller. |
| Override | the user grabs it anyway, with a reason |

### The service

`decision.NewService(ServiceConfig)` gathers the input from PostgreSQL and calls the engine.

| Method | What |
|---|---|
| `Decide` | judges releases for one title and stores the decisions, all or none |
| `Test` | the release tester: the same path, and stores nothing. With only a library, `Against` is `library`, the title check is skipped, and the reason says the title wasn't checked. |
| `Override` | judges the release again with what Curator knows now, then stores the override with the user's reason |

`Store` has `Save`, `Get`, `List` (per title, newest first, in pages) and `Sweep`. Nothing calls `Decide` yet; that comes with the indexers in milestone 6.

## Rules worth knowing

**Title.** Any known name counts: main, English, romaji, native or alias. The trace says which. No provider ID is needed.

| Evidence | What it does |
|---|---|
| a known name, with the right year or none | identifies the release |
| an ID in the release's name | confirms the title, or identifies a name Curator doesn't know. `Verified` is true. |
| an ID only the indexer gives | is mentioned beside a name that fits. It never identifies a release, as it may be the ID the indexer was asked for. |
| a wrong year, or another library title's name | rejects, whatever the IDs say |
| an ID of another title, or one the user removed, from the name or the indexer | rejects, whatever the name says |
| a name two library titles share, with no year | rejects, unless the name has an ID |

An ID the lists have in several entries is judged by all of them, in any order. An entry for another series is a conflict; several parts of this series are not. The provider the title comes from decides, since others may split a series differently. A direct conflict, such as another IMDb ID than the title's, isn't excused by an indirect match.

**Episodes.** Season and episode, absolute number, air date, and numbers counted from a tagged anime entry. An AniDB, AniList, MAL or Kitsu ID for one season or part only fits that part's episodes, whether it comes from the name or the indexer (`animelists.Index.Holds`). Every such ID must have one of the release's episodes, and together they must have all of them. If the lists don't place an entry, nothing is held against the release. A season pack is rejected while an episode airs more than 24 hours from now, as in Sonarr. A release that would replace a file must hold every episode that file has.

**Scores.** They come from `Profile.Score`; the engine adds no overlap rules. A penalty the user left out is named in the minimum score check.

**Undecided formats.** The engine works out the lowest and highest possible score. If that range crosses a limit, the check is `undecided` and nothing is grabbed.

**Files already here.**
- Their formats count as a release's do, penalties included. AV1 files are the one exception: see the next section.
- A file marked `Processed` counts as the release and quality it was made from.
- Otherwise a probe, when there is one, corrects the recorded resolution, and its codec replaces the one in the name. A note says so when they differ.
- Formats with a resolution or source condition go by that same quality, also if the file's name has none.
- Replacing one still takes a better quality or a better score, within the profile's limits.

### Getting AV1 and keeping AV1

Ian's rule (2026-12-28): codec preferences decide what is downloaded. They are no reason to replace an AV1 file that is already here, whoever made it. The code is `codec.go`.

**When a file is AV1.** Its probe decides, either way. Without one, its file name or recorded release name has to have AV1 as a word for the codec; a title or release group with AV1 in it doesn't count. No `Processed` record is needed.

**How a codec rule is recognised.** The engine matches every format on the file's name three times: as it is, with the release's codec in it, and with a codec no format knows. Only the words for the codec change. The title and the release group stay, also when they look like a codec, as in `WEB-DL.AV1-AVC`. If the outcome changes, the format turns on the codec. This runs the formats' effective conditions, with user edits, Curator fixes and combined conditions. Format names and patterns are never inspected.

| Format | New AV1 release | AV1 file already here |
|---|---|---|
| penalty that turns on the codec | counts | doesn't count |
| any other penalty, such as a poor group | counts | counts |
| bonus the release has only for its codec | | the file gets it too |
| the file's own codec bonus, such as one for AV1 | counts | counts. The larger of its own and the release's codec bonuses is used, never both. |
| any other bonus | counts | counts |

Combined conditions follow from this. "AV1 and group X" turns on the codec, so it isn't held against the file. In "AV1 or group X" a file from X matches either way, so it is. "HEVC and a good group" goes to the file only if its own group is a good one.

A codec penalty the release itself gets still counts against the release, also when both are AV1.

**In the trace**, `FileTrace` has `score` (what a release must beat), `score_low` and `score_high`, `acquisition_score` (what the name would score as a new release) and `codec_credit`. `score` is the counted `formats` plus `codec_credit`. `notes` say why they differ, and so does the upgrade check's reason.

**Intentional differences from Sonarr and Radarr**

| Case | Sonarr and Radarr | Curator |
|---|---|---|
| AV1 has a penalty, the file is AV1, an equal H.264 or HEVC release turns up | replaced, as the file scores lower | kept |
| H.264 or HEVC has a bonus, the file is AV1, an equal release with that codec turns up | replaced | kept |
| the file isn't AV1 | scored like a release | the same |

And on identity:

| Case | Sonarr and Radarr | Curator |
|---|---|---|
| unknown name, but the indexer gives the right TVDB ID | Sonarr matches it by that ID | rejected |
| two titles share a name, and only the indexer's ID tells them apart | Sonarr goes by the ID | rejected until the name has a year or an ID |
| the right ID in a movie's name, but the wrong year | Radarr goes by the ID | rejected, even if one year off |

These come from their published rules, not from a comparison run. M5.8 should record them as intentional.

**Size limits** come from the profile's guide: the set its template names, or else the guide's set for that kind of library. A profile without a guide has none. An unknown size or running time skips the check.

**Cleanup.** Ordinary decisions go after 90 days, grabs and overrides never. It deletes 500 at a time and skips rows another run holds, so it can run again or twice at once.

## For M5.7 (Codex)

Prove a recommendation with verdicts on real names, without a database:

1. Turn the recommendation into a `profile.Profile` with its `Scores`, and a `customformat.Format` for each scored format. `NewEngine` refuses a profile whose format is missing.
2. Build `Rules{Profile, Formats, Sizes}` and one engine per profile.
3. Call `Decide` with `Library` and `Title` set. `Now` is required. Leave `Files` empty for a first grab. `internal/decision/engine_test.go` has fixtures to copy (`testRules`, `offer`, `fileOf`).
4. Check `Verdict`, and the check that caused it. Don't compare whole reasons: their wording may change.

For "reject AV1, keep the AV1 files that are here", give AV1 a penalty below the minimum score and prove it with these decisions. There is nothing else to configure, so please don't add an "is it from FileFlows" question, a softer penalty or a format of your own for existing files.

| Release | File here | Expect |
|---|---|---|
| AV1 | none | Rejected, by `min_score` |
| H.264 or HEVC, otherwise the same | AV1, with `Processed` nil | Not needed, by `upgrade` |
| the same, in a profile with a bonus for that codec | AV1, with `Processed` nil | Not needed, by `upgrade` |
| a better source or resolution | AV1 | Grabbed |

**What the review corrections change for M5.7.** No type or function of `decision` that you call has changed. Three things to know when writing tests:

- Identify releases by a known name or an ID in the name. `Release.IDs` alone no longer gets one grabbed.
- `File.Quality` now also decides resolution and source conditions, so set it to what the test means.
- If a test sets `Probe`, its `Codec` outranks the file's name. Leave it empty to go by the name.


The wizard's text should say the same: "Don't download AV1. AV1 files you already have stay until something better than a codec change comes along." Preferring H.264 or HEVC doesn't re-download AV1 files either. The eight tests below are examples to copy.

Nothing `decision` uses imports `profile/recommend`, so its tests can import `decision`. If something is missing from the contract, please ask rather than change `internal/decision`.

## Decisions for Ian

These are choices the brief left open. Each works as described now.

1. **Codec preferences and AV1 files.** Decided (2026-12-28): see "Getting AV1 and keeping AV1".
2. **An undecided check blocks the grab.** The user can override it.
3. **A pack of several seasons is rejected, and can't be overridden**, as it fails the episodes check. Sonarr rejects them too. The same goes for a season still airing.
4. **An override judges the release again**, so it is refused if the title or episodes turn out wrong since.
5. **A proper or repack is an upgrade only through formats that score it.** There is no separate setting.
6. **A delay is skipped if the protocol or posting time isn't known.**

## Outstanding

- **Codec retention isn't tested against Dictionarry or Radarr yet.** The rule was tried with TRaSH's real Sonarr formats only. Parity testing with Dictionarry's formats, for both apps, and with TRaSH's Radarr formats and profiles remains to be done. The one movie test uses made-up formats.
- **Curator can't tell AV1 from the video itself yet.** That depends on the later media-probing implementation (ffprobe, milestone 7). The engine already takes a probe's codec, and tests cover that, but nothing supplies one. Until then only a file's name or recorded release name shows that it's AV1.

## Known limits

- **No "Never grab" list is stored yet.** The engine and service take one (`ServiceConfig.Blocked`); the table and its screen are later work.
- **A release group's bonus can still replace an AV1 file.** TRaSH gives good groups up to 1,700 and more. A file renamed without its group, such as `Title - S01E01 - Name[WEBDL-1080p][AV1][Opus][2.0]`, scores 0, so an H.264 release from a top group replaces it. In a one-off try the release outscored such a file in 19 of TRaSH's 23 Sonarr profiles, `WEB-1080p` among them. In 5 of the 19, German ones, both scores were far below zero because neither was in German. The try used TRaSH's formats and scores, with test settings for qualities and limits. That is a group rule, not a codec rule, so the engine lets it through. Sonarr does the same if it doesn't know the original release.
- **An AV1 file that no name marks as AV1** can lose to a release with a codec bonus, until probing exists (see Outstanding). `fileFrom` in `service.go` is where probe and processing records go in.
- **Other effects of encoding aren't codec rules.** A format on file size or audio still counts against an encode.
- **Being strict costs some releases.** One whose name Curator doesn't know is rejected, even if the indexer gives the right ID. An alias or an ID in the name solves it.
- **The anime lists don't say how many episodes a part has.** A part ends where the next one of that season starts; the last one is open-ended. An ID in the lists that doesn't place its entry can't be checked.
- **A user's own episode order** (such as DVD) isn't what the lists number by, so seasons aren't checked there.
- **Files on disk aren't checked this way.** In a one-off try, adoption (M4) took a file named S01E01 that had a season 2 ID, without asking. That is outside this milestone and unchanged.
- **Season names of anime** ("X 2nd Season") match only if the provider lists them as an alias.
- **A title without cached metadata** is matched by its library name alone. The trace has a note saying so.
- **A season without any air dates** counts as aired.
- **Not compared with real Sonarr and Radarr.** The rules follow theirs, but that comparison is M5.8.
- **Trace size.** With TRaSH's real profiles, traces in a one-off try were 3–97 kB as JSON (1–6 kB gzipped). Many indexer results over 90 days add up; worth watching in milestone 6.

## Test results (2026-12-28)

| Tool | Version |
|---|---|
| Go | 1.27.5 linux/amd64 |
| PostgreSQL | 15.20 and 18.7, disposable containers |
| staticcheck | 2026.2.2 (0.8.2) |
| govulncheck | v1.11.0, database of 2026-12-16 |
| Docker | 29.10.2 |

### Commands

`TEST_DATABASE_URL` points at the PostgreSQL version named. Times are wall-clock with a warm build cache; several commands ran at once.

| Command | Result | Time |
|---|---|---|
| `go test -race -count=1 -json ./...`, PG15 | 585 tests and 4,303 subtests passed, 0 failed, 16 skipped | 52.73s |
| the same, PG18 | 585 tests and 4,303 subtests passed, 0 failed, 16 skipped | 52.85s |
| `go test -count=1 -v -run '^(the names in the three tables below)$' ./internal/decision ./internal/metadata ./internal/metadata/animelists`, PG15 | 69 passed | 2.81s |
| the same, PG18 | 69 passed | 2.75s |
| `go test -race -count=1 -v -run Migrat ./internal/db`, PG15 | 4 passed | 6.07s |
| the same, PG18 | 4 passed | 4.26s |
| `CURATOR_TRASH_FIXTURE=<TRaSH at b839273> go test -count=1 -v -run '^TestPinnedTRaSH$' ./internal/customformat/trash` | passed | 1.71s |
| `go test -count=1 -v -run '^(TestRealGuides\|TestReviewedPairs)$' ./internal/profile ./internal/profile/guidesync`, with M5.5's saved TRaSH and Dictionarry snapshots, PG18 | 2 passed | 27.39s |
| one-off comparison with TRaSH's real formats, see "How the tests were checked" | 2 passed | 23.00s |
| `go vet ./...` | clean | 0.51s |
| `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...` | clean | 1.79s |
| `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...` | no vulnerabilities found | 3.15s |
| `gofmt -l .` | no files | 0.09s |
| `go mod tidy -diff` | no difference | 0.04s |
| `go mod verify` | all modules verified | 1.36s |
| `docker --context default build --progress plain --label curator-test=1 -f deploy/Dockerfile --build-arg VERSION=ci -t curator-m56test:ci .` | built; Curator itself was compiled anew, the other layers came from cache | 4.64s |
| the image, started against PG18 | healthy, schema version 12, cleanup job ran and was queued again | 5.75s |

These are local runs. GitHub's CI results are on the pull request.

### The 22 tests of the review corrections

"Finding" is the number in Codex's review of pull request 24. "Before" is the reviewed commit `a9911e8` with today's tests, race-enabled, on PG18. 19 of the 22 failed there. Two cover what already worked and must stay, and one tests a function that didn't exist. Tests 1–7 are Codex's, with their names and contents kept.

| # | Test | Finding | What it covers | Before | After, PG15 | After, PG18 |
|---|---|---|---|---|---|---|
| 1 | `TestReviewIndexerEchoUntrackedWrongTitle` | 1 | another title with the requested ID echoed | **failed** | passed, 0.00s | passed, 0.00s |
| 2 | `TestReviewIndexerEchoWrongYear` | 1 | the wrong year with the requested ID echoed | **failed** | passed, 0.00s | passed, 0.00s |
| 3 | `TestReviewAmbiguousMapping` | 2 | an anime ID that the lists give to two series | **failed** | passed, 0.00s | passed, 0.00s |
| 4 | `TestReviewSeasonSpecificIDConflictsWithEpisode` | 3 | a season 2 ID on S01E01 | **failed** | passed, 0.00s | passed, 0.00s |
| 5 | `TestReviewAV1GroupPenaltyNotCodec` | 5 | a penalty for a group called like a codec | **failed** | passed, 0.00s | passed, 0.00s |
| 6 | `TestReviewAV1KnownResolutionForCompoundBonus` | 4 | codec and resolution bonus, resolution known but not in the name | **failed** | passed, 0.00s | passed, 0.00s |
| 7 | `TestReviewAV1ProbeOverridesDeprecatedFileName` | 6 | named AV1, probed as another codec | **failed** | passed, 0.00s | passed, 0.00s |
| 8 | `TestDecisionMatchesKnownNamesWithoutAnyID` | 1 | name-only matches in every kind of name | passed | passed, 0.00s | passed, 0.00s |
| 9 | `TestDecisionTaggedIDDoesNotOutweighYearOrOtherTitle` | 1 | IDs in the name: alone, with a wrong year, with another title; movies too | **failed** | passed, 0.01s | passed, 0.01s |
| 10 | `TestDecisionCannotOverrideEchoedOrContradictoryIDs` | 1, 3 | Grab anyway on a wrong title, year or season | **failed** | passed, 0.00s | passed, 0.00s |
| 11 | `TestDecisionRejectsDirectIDConflictDespiteAnimeLists` | 2 | another TVDB or IMDb ID that the lists tie to this title | **failed** | passed, 0.00s | passed, 0.00s |
| 12 | `TestDecisionRejectsDirectIDConflictBesideAListedMatch` | 2 | another TMDB or IMDb ID in an entry of this series | **failed** | passed, 0.00s | passed, 0.00s |
| 13 | `TestDecisionRejectsAnimeListConflictInAnyOrder` | 2 | both orders of a contradictory mapping | **failed** | passed, 0.00s | passed, 0.00s |
| 14 | `TestDecisionAcceptsSeveralCoursOfOneSeries` | 2 | one ID on two parts, and parts other providers list apart | passed | passed, 0.00s | passed, 0.00s |
| 15 | `TestDecisionSeasonIDLimitsTheEpisodes` | 3 | 30 cases: name and indexer IDs, absolute numbers, offsets, packs, specials, films, no override | **failed** | passed, 0.03s | passed, 0.03s |
| 16 | `TestDecisionCodecWordsInGroupAndTitleAreNotTheCodec` | 5 | AV1 as a group or in a title | **failed** | passed, 0.01s | passed, 0.01s |
| 17 | `TestDecisionCodecLikeGroupKeepsItsRules` | 5 | groups AVC, HEVC and x265: penalties, bonuses, compound rules, name styles | **failed** | passed, 0.04s | passed, 0.04s |
| 18 | `TestDecisionValuesFilesByTheirKnownQuality` | 4 | stored quality without a probe, unreadable names, movies, source conditions, real upgrades | **failed** | passed, 0.01s | passed, 0.01s |
| 19 | `TestDecisionProbeDecidesTheCodec` | 6 | both directions, no probe, a probe without a codec, processed files | **failed** | passed, 0.01s | passed, 0.01s |
| 20 | `TestDecisionServiceNotesOnlyWhatIsMissing` | 7 | nothing missing, another provider's copy used, one field missing, no copy at all | **failed** | passed, 0.12s | passed, 1.09s |
| 21 | `TestStoredServesCopiesOfAProviderNoLongerSetUp` | 8 | no TMDB, TVDB or AniList client: kind, language and expiry respected, nothing written | **failed** | passed, 0.14s | passed, 0.11s |
| 22 | `TestIndexHolds` | 3 | which episodes an anime entry has | couldn't run: tests a new function | passed, 0.00s | passed, 0.00s |

For the "before" run of test 21, the setting for TMDB's language was left out, as it's new.

Three older tests held the old rule that an indexer's ID can identify a release: `TestDecisionMatchesVerifiedProviderID`, `TestDecisionDoubtsIndexerIDs` and `TestDecisionRejectsWrongTitle`. They now expect it to be rejected, and use a year or an ID in the name instead. The first two fail on the reviewed commit; the third passes there, as it only swaps the evidence.

### The 8 tests on AV1 files

Before the change, 4, 5, 6, 7 and 8 failed. 1, 2 and 3 passed, as they cover what already worked.

| # | Test | PG15 | PG18 |
|---|---|---|---|
| 1 | `TestDecisionRejectsNewAV1Release` | passed, 0.00s | passed, 0.00s |
| 2 | `TestDecisionPreservesExistingAV1WithoutProvenance` | passed, 0.02s | passed, 0.02s |
| 3 | `TestDecisionPreservesFileFlowsAV1Encode` | passed, 0.00s | passed, 0.01s |
| 4 | `TestDecisionPreventsCodecBonusOnlyReplacementOfAV1` | passed, 0.06s | passed, 0.08s |
| 5 | `TestDecisionAllowsGenuineQualityUpgradeOfAV1` | passed, 0.01s | passed, 0.01s |
| 6 | `TestDecisionPreservesApplicableNonCodecPenalties` | passed, 0.01s | passed, 0.01s |
| 7 | `TestDecisionHandlesCompoundAV1Conditions` | passed, 0.02s | passed, 0.01s |
| 8 | `TestDecisionExplainsAcquisitionAndRetentionScoreDifferences` | passed, 0.00s | passed, 0.00s |

Two older tests changed with the rule. `TestDecisionServiceGathersAndStores` expected an H.264 bonus to replace a stored AV1 file; it now expects the file to be kept, and a better group's release to replace it. The fixture of `TestDecisionTraceRoundTrip` had an AV1 release replacing an AV1 file for an AV1 bonus; it now has a better source.

### The 40 tests of the first brief

`TestDecisionPreservesFileFlowsAV1Encode` is in both lists, so there are 47 in all.

| # | Test | PG15 | PG18 |
|---|---|---|---|
| 1 | `TestDecisionMatchesEnglishTitle` | passed, 0.00s | passed, 0.00s |
| 2 | `TestDecisionMatchesRomajiTitle` | passed, 0.00s | passed, 0.00s |
| 3 | `TestDecisionMatchesNativeTitle` | passed, 0.00s | passed, 0.00s |
| 4 | `TestDecisionMatchesTitleAlias` | passed, 0.00s | passed, 0.00s |
| 5 | `TestDecisionMatchesVerifiedProviderID` | passed, 0.00s | passed, 0.00s |
| 6 | `TestDecisionRejectsConflictingProviderID` | passed, 0.00s | passed, 0.00s |
| 7 | `TestDecisionRejectsWrongTitle` | passed, 0.00s | passed, 0.00s |
| 8 | `TestDecisionRejectsWrongEpisode` | passed, 0.00s | passed, 0.00s |
| 9 | `TestDecisionMatchesAnimeAbsoluteEpisode` | passed, 0.00s | passed, 0.00s |
| 10 | `TestDecisionMatchesMultiEpisodeRelease` | passed, 0.00s | passed, 0.00s |
| 11 | `TestDecisionHandlesSeasonPackCoverage` | passed, 0.00s | passed, 0.00s |
| 12 | `TestDecisionRejectsDisallowedQuality` | passed, 0.00s | passed, 0.00s |
| 13 | `TestDecisionRespectsQualityGroups` | passed, 0.00s | passed, 0.00s |
| 14 | `TestDecisionRejectsRequiredLanguageMismatch` | passed, 0.00s | passed, 0.00s |
| 15 | `TestDecisionRejectsSizeBelowMinimum` | passed, 0.00s | passed, 0.00s |
| 16 | `TestDecisionRejectsSizeAboveMaximum` | passed, 0.00s | passed, 0.00s |
| 17 | `TestDecisionRejectsScoreBelowMinimum` | passed, 0.00s | passed, 0.00s |
| 18 | `TestDecisionAcceptsEligibleUpgrade` | passed, 0.00s | passed, 0.01s |
| 19 | `TestDecisionRejectsDowngrade` | passed, 0.00s | passed, 0.00s |
| 20 | `TestDecisionRespectsMinimumUpgradeImprovement` | passed, 0.00s | passed, 0.00s |
| 21 | `TestDecisionRespectsQualityCutoff` | passed, 0.00s | passed, 0.00s |
| 22 | `TestDecisionRespectsScoreCutoff` | passed, 0.00s | passed, 0.00s |
| 23 | `TestDecisionWaitsForDelay` | passed, 0.00s | passed, 0.00s |
| 24 | `TestDecisionRejectsNeverGrabRelease` | passed, 0.00s | passed, 0.00s |
| 25 | `TestDecisionRejectsBlocklistedRelease` | passed, 0.00s | passed, 0.00s |
| 26 | `TestDecisionDoesNotTreatUndecidedFormatAsNoMatch` | passed, 0.00s | passed, 0.00s |
| 27 | `TestDecisionPreservesOverlapScoring` | passed, 0.00s | passed, 0.00s |
| 28 | `TestDecisionReportsSuppressedPenalty` | passed, 0.00s | passed, 0.00s |
| 29 | `TestDecisionRejectsAV1Release` | passed, 0.00s | passed, 0.00s |
| 30 | `TestDecisionPreservesFileFlowsAV1Encode` | passed, 0.00s | passed, 0.01s |
| 31 | `TestDecisionAllowsExplicitRuleOverride` | passed, 0.00s | passed, 0.00s |
| 32 | `TestDecisionCannotOverrideWrongTitle` | passed, 0.00s | passed, 0.00s |
| 33 | `TestDecisionCannotOverrideWrongEpisode` | passed, 0.00s | passed, 0.00s |
| 34 | `TestDecisionRequiresFailedOverridableCheck` | passed, 0.00s | passed, 0.00s |
| 35 | `TestDecisionTraceRoundTrip` | passed, 0.09s | passed, 0.09s |
| 36 | `TestDecisionRetentionPreservesGrabsAndOverrides` | passed, 0.13s | passed, 0.11s |
| 37 | `TestDecisionRetentionRemovesExpiredOrdinaryTraces` | passed, 1.10s | passed, 0.12s |
| 38 | `TestDecisionTesterMatchesProductionEvaluator` | passed, 0.17s | passed, 0.16s |
| 39 | `TestDecisionTesterHasNoPersistenceSideEffects` | passed, 0.18s | passed, 0.17s |
| 40 | `TestDecisionEvaluationIsDeterministic` | passed, 0.05s | passed, 0.06s |

Tests 1–34 and 40 don't use the database.

Other tests in the package, all passing on both versions: `TestDecisionCreditsOnlyWhatTheReleaseGetsForItsCodec`, `TestDecisionCutoffWithUndecidedPenalty`, `TestDecisionDoubtsIndexerIDs`, `TestDecisionKeepsAV1InEveryKindOfName`, `TestDecisionLibraryOnly`, `TestDecisionListPages`, `TestDecisionMovies`, `TestDecisionReadsAnimeIDsPerSeason`, `TestDecisionRefusesIncompleteInput`, `TestDecisionServiceChecksIDs`, `TestDecisionServiceGathersAndStores`, `TestDecisionServiceNeedsAProfile`, `TestDecisionServiceOverrides`, `TestDecisionServicePicksSizes`, `TestDecisionStoreRefuses`, `TestDecisionSweepJob`, `TestDecisionSweepSkipsLockedRows`, `TestDecisionSweepsRunTogether`, `TestDecisionWeighsCodecPenaltiesOnlyOnTheRelease`, `TestOverridableChecks`, `TestResultValidate`.

### Migration

`TestMigrationsEachFileUpAndDown` takes every migration, 00012 included, up, down and up again.

| Test | PG15 | PG18 |
|---|---|---|
| `TestMigrationsEachFileUpAndDown` | passed, 1.20s | passed, 0.24s |
| `TestConcurrentMigrateIsSafe` | passed, 3.04s | passed, 2.08s |
| `TestMigrateRefusesNewerSchema` | passed, 0.08s | passed, 0.11s |
| `TestProfilesMigrationDownWithData` | passed, 0.09s | passed, 0.12s |

### By package

From the race-enabled runs.

| Package | PG15 | PG18 |
|---|---|---|
| `cmd/curator` | passed, 13.3s | passed, 12.3s |
| `internal/config` | passed, 1.0s | passed, 1.0s |
| `internal/customformat` | passed, 6.5s | passed, 8.4s |
| `internal/customformat/dictionarry` | passed, 6.0s | passed, 6.0s |
| `internal/customformat/trash` | passed, 1.2s | passed, 1.1s |
| `internal/db` | passed, 6.7s | passed, 10.6s |
| `internal/db/dbtest` | no tests | no tests |
| `internal/decision` | passed, 14.7s | passed, 24.4s |
| `internal/guide` | passed, 22.1s | passed, 20.0s |
| `internal/health` | passed, 1.6s | passed, 6.4s |
| `internal/jobs` | passed, 26.3s | passed, 36.1s |
| `internal/library` | passed, 34.7s | passed, 29.3s |
| `internal/library/nfo` | passed, 1.2s | passed, 1.3s |
| `internal/metadata` | passed, 10.9s | passed, 12.9s |
| `internal/metadata/anilist` | passed, 1.2s | passed, 1.1s |
| `internal/metadata/animelists` | passed, 1.2s | passed, 1.2s |
| `internal/metadata/mappings` | passed, 7.1s | passed, 15.0s |
| `internal/metadata/provider` | passed, 1.1s | passed, 1.1s |
| `internal/metadata/tmdb` | passed, 1.1s | passed, 1.1s |
| `internal/metadata/tvdb` | passed, 1.1s | passed, 1.1s |
| `internal/parser` | passed, 47.8s | passed, 47.8s |
| `internal/parser/language` | passed, 2.4s | passed, 2.4s |
| `internal/parser/quality` | passed, 2.4s | passed, 2.3s |
| `internal/parser/rx` | passed, 1.4s | passed, 1.4s |
| `internal/profile` | passed, 16.8s | passed, 20.6s |
| `internal/profile/guidesync` | passed, 33.4s | passed, 33.2s |
| `internal/profile/recommend` | passed, 1.1s | passed, 1.1s |
| `internal/secrets` | passed, 1.6s | passed, 3.6s |
| `internal/server` | passed, 1.6s | passed, 1.6s |
| `web` | passed, 1.0s | passed, 1.0s |

### Skipped

The same 16 on both versions. They need a live provider, an API key or a pinned guide download, are helpers, or are recorded parser differences. None is new.

- `internal/customformat/dictionarry`: `TestFetchPinnedCorpus`
- `internal/customformat/dictionarry`: `TestPinnedDictionarry`
- `internal/customformat/dictionarry`: `TestPinnedReplayParity`
- `internal/customformat/dictionarry`: `TestPinnedSchemaSmoke`
- `internal/customformat/trash`: `TestPinnedTRaSH`
- `internal/jobs`: `TestCrashHelper`
- `internal/metadata/anilist`: `TestLive`
- `internal/metadata/animelists`: `TestLive`
- `internal/metadata/tmdb`: `TestLive`
- `internal/metadata/tvdb`: `TestLive`
- `internal/parser`: `TestEpisodeCorpus/anime/084_[Moozzi2]_Bocchi_the_Rock!_[_x265-10Bit_Ver._]_-_TV_+_SP`
- `internal/parser`: `TestLanguageCorpusFullParse/language.json/260_The_Danish_Movie_2015`
- `internal/parser`: `TestLanguageCorpusFullParse/language.json/262_Movie.Title.2010.720p.BluRay.x264.-[YTS.LT]`
- `internal/parser/language`: `TestCorpus/language.json/260_The_Danish_Movie_2015`
- `internal/parser/language`: `TestCorpus/language.json/262_Movie.Title.2010.720p.BluRay.x264.-[YTS.LT]`
- `internal/profile/guidesync`: `TestRealGuides`

### How the tests were checked

- The tests were written first and seen to fail, apart from those for `ParseAt` and `Stored`, which were written just after the code.
- The engine passed its first full run, so 33 faults were put into the code one at a time to see whether a test noticed. 24 were caught, 6 weren't, and 3 didn't compile.
- Tests were added for 4 of the 6. Those 4, the 3 rewritten and 1 new fault were then all caught. For the other 2, a second check still refuses the case.
- A last read-through found that an indexer's ID could get another title's release grabbed. `TestDecisionDoubtsIndexerIDs` failed before the fix. The faults weren't run again after it; everything in the tables above was.
- For the AV1 change, 22 more faults were put in. Tests were added for those that went unnoticed; at the end 21 were caught. The last changes nothing, as a second check covers the same case.
- For the review corrections, 37 more faults were put in. Tests were added for those that went unnoticed, and at the end 35 were caught. The other 2 lead to the same verdict by another branch.
- One-off, not in the repository: `Holds` was tried on the real lists of anime (4,397 TVDB series). It accepts the first episode of every entry that has a place. That try first showed that a later part could claim the episodes before it, which is fixed.
- One-off, not in the repository, run again on this commit: with TRaSH's real formats at `b83927339a6e`, all 23 Sonarr profiles, 6 styles of name and 8 spellings of other codecs, each with the profile's formats alone and with every optional one, and test settings for qualities and limits, none of 2,208 releases that differed from an AV1 file only by codec was an upgrade. Nor was any when the file's name had no codec and only a probe said AV1. Dictionarry's formats and TRaSH's Radarr profiles weren't tried.
