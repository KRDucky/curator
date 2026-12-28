# M5.6 handoff: decision engine and traces

Branch `m5-5-6-claude`, from `main` at `cdffe6995b91ecb7fcc6286586fabd1738e8cdc1` (PR #22 merged). Tested commit: `181ea98b140115d2f137a23332882f01fe0a0d27`, git tree `c55631cd0d3b7625a6cc533e320d7daadc4f29bc`. The tests ran on this tree just before it was committed. The commit after it adds only this file.

M5.6 decides; it downloads nothing. There is no M5.7, M5.8, HTTP endpoint, screen, download client or FileFlows integration here, and no Codex-owned package is changed.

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

**Title.** Any known name counts: main, English, romaji, native or alias. The trace says which. An ID that belongs to another title, or that the user removed from this one, rejects the release whatever its name says. An ID that only the indexer gives can't save a release whose name is another library title's, or can't be read, since indexers often repeat the ID they were asked for.

**Episodes.** Season and episode, absolute number, air date, and numbers counted from a tagged anime entry. A season pack is rejected while an episode airs more than 24 hours from now, as in Sonarr. A release that would replace a file must hold every episode that file has.

**Scores.** They come from `Profile.Score`; the engine adds no overlap rules. A penalty the user left out is named in the minimum score check.

**Undecided formats.** The engine works out the lowest and highest possible score. If that range crosses a limit, the check is `undecided` and nothing is grabbed.

**Files already here.**
- Their formats count as a release's do, penalties included. AV1 files are the one exception: see the next section.
- A file marked `Processed` counts as the release and quality it was made from.
- Otherwise a probe, when there is one, corrects the recorded resolution.
- Replacing one still takes a better quality or a better score, within the profile's limits.

### Getting AV1 and keeping AV1

Ian's rule (2026-12-28): codec preferences decide what is downloaded. They are no reason to replace an AV1 file that is already here, whoever made it. The code is `codec.go`.

**When a file is AV1.** Its probe says so, or its file name or recorded release name has AV1 as a word. No `Processed` record is needed.

**How a codec rule is recognised.** The engine matches every format on the file's name three times: as it is, with the release's codec in it, and with a codec no format knows. If the outcome changes, the format turns on the codec. This runs the formats' effective conditions, with user edits, Curator fixes and combined conditions. Format names and patterns are never inspected.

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
| `go test -race -count=1 -json ./...`, PG15 | 563 tests and 4,303 subtests passed, 0 failed, 16 skipped | 49.10s |
| the same, PG18 | 563 tests and 4,303 subtests passed, 0 failed, 16 skipped | 49.73s |
| `go test -count=1 -v -run '^(the names in the two tables below)$' ./internal/decision`, PG15 | 47 passed | 1.92s |
| the same, PG18 | 47 passed | 1.97s |
| `go test -race -count=1 -v -run Migrat ./internal/db`, PG15 | 4 passed | 4.81s |
| the same, PG18 | 4 passed | 3.81s |
| `go vet ./...` | clean | 0.22s |
| `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...` | clean | 0.63s |
| `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...` | no vulnerabilities found | 2.70s |
| `gofmt -l .` | no files | 0.05s |
| `go mod tidy -diff` | no difference | 0.03s |
| `go mod verify` | all modules verified | 1.42s |
| `docker --context default build --progress plain --label curator-test=1 -f deploy/Dockerfile --build-arg VERSION=ci -t curator-m56test:ci .` | built, all layers from cache: the same non-test code was compiled in a run minutes earlier (3.59s) | 0.52s |
| the image, started against PG18 | healthy, schema version 12, cleanup job ran and was queued again | 5.74s |

These are local runs. GitHub's CI results are on the pull request.

### The 8 tests on AV1 files

Before the change, 4, 5, 6, 7 and 8 failed. 1, 2 and 3 passed, as they cover what already worked.

| # | Test | PG15 | PG18 |
|---|---|---|---|
| 1 | `TestDecisionRejectsNewAV1Release` | passed, 0.00s | passed, 0.00s |
| 2 | `TestDecisionPreservesExistingAV1WithoutProvenance` | passed, 0.01s | passed, 0.01s |
| 3 | `TestDecisionPreservesFileFlowsAV1Encode` | passed, 0.00s | passed, 0.00s |
| 4 | `TestDecisionPreventsCodecBonusOnlyReplacementOfAV1` | passed, 0.03s | passed, 0.04s |
| 5 | `TestDecisionAllowsGenuineQualityUpgradeOfAV1` | passed, 0.00s | passed, 0.00s |
| 6 | `TestDecisionPreservesApplicableNonCodecPenalties` | passed, 0.00s | passed, 0.00s |
| 7 | `TestDecisionHandlesCompoundAV1Conditions` | passed, 0.01s | passed, 0.01s |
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
| 18 | `TestDecisionAcceptsEligibleUpgrade` | passed, 0.00s | passed, 0.00s |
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
| 30 | `TestDecisionPreservesFileFlowsAV1Encode` | passed, 0.00s | passed, 0.00s |
| 31 | `TestDecisionAllowsExplicitRuleOverride` | passed, 0.00s | passed, 0.00s |
| 32 | `TestDecisionCannotOverrideWrongTitle` | passed, 0.00s | passed, 0.00s |
| 33 | `TestDecisionCannotOverrideWrongEpisode` | passed, 0.00s | passed, 0.00s |
| 34 | `TestDecisionRequiresFailedOverridableCheck` | passed, 0.00s | passed, 0.00s |
| 35 | `TestDecisionTraceRoundTrip` | passed, 0.08s | passed, 0.08s |
| 36 | `TestDecisionRetentionPreservesGrabsAndOverrides` | passed, 0.06s | passed, 0.07s |
| 37 | `TestDecisionRetentionRemovesExpiredOrdinaryTraces` | passed, 0.06s | passed, 0.07s |
| 38 | `TestDecisionTesterMatchesProductionEvaluator` | passed, 1.12s | passed, 1.14s |
| 39 | `TestDecisionTesterHasNoPersistenceSideEffects` | passed, 0.09s | passed, 0.11s |
| 40 | `TestDecisionEvaluationIsDeterministic` | passed, 0.02s | passed, 0.02s |

Tests 1–34 and 40 don't use the database.

Other tests in the package, all passing on both versions: `TestDecisionCreditsOnlyWhatTheReleaseGetsForItsCodec`, `TestDecisionCutoffWithUndecidedPenalty`, `TestDecisionDoubtsIndexerIDs`, `TestDecisionKeepsAV1InEveryKindOfName`, `TestDecisionLibraryOnly`, `TestDecisionListPages`, `TestDecisionMovies`, `TestDecisionReadsAnimeIDsPerSeason`, `TestDecisionRefusesIncompleteInput`, `TestDecisionServiceChecksIDs`, `TestDecisionServiceGathersAndStores`, `TestDecisionServiceNeedsAProfile`, `TestDecisionServiceOverrides`, `TestDecisionServicePicksSizes`, `TestDecisionStoreRefuses`, `TestDecisionSweepJob`, `TestDecisionSweepSkipsLockedRows`, `TestDecisionSweepsRunTogether`, `TestDecisionWeighsCodecPenaltiesOnlyOnTheRelease`, `TestOverridableChecks`, `TestResultValidate`.

### Migration

`TestMigrationsEachFileUpAndDown` takes every migration, 00012 included, up, down and up again.

| Test | PG15 | PG18 |
|---|---|---|
| `TestMigrationsEachFileUpAndDown` | passed, 0.17s | passed, 0.19s |
| `TestConcurrentMigrateIsSafe` | passed, 3.04s | passed, 1.04s |
| `TestMigrateRefusesNewerSchema` | passed, 0.07s | passed, 1.07s |
| `TestProfilesMigrationDownWithData` | passed, 0.07s | passed, 0.08s |

### By package

From the race-enabled runs.

| Package | PG15 | PG18 |
|---|---|---|
| `cmd/curator` | passed, 2.3s | passed, 3.4s |
| `internal/config` | passed, 1.0s | passed, 1.0s |
| `internal/customformat` | passed, 8.2s | passed, 8.2s |
| `internal/customformat/dictionarry` | passed, 5.6s | passed, 5.8s |
| `internal/customformat/trash` | passed, 1.1s | passed, 1.1s |
| `internal/db` | passed, 7.5s | passed, 8.6s |
| `internal/db/dbtest` | no tests | no tests |
| `internal/decision` | passed, 20.6s | passed, 13.0s |
| `internal/guide` | passed, 24.6s | passed, 15.8s |
| `internal/health` | passed, 7.3s | passed, 4.3s |
| `internal/jobs` | passed, 11.1s | passed, 23.1s |
| `internal/library` | passed, 22.3s | passed, 29.9s |
| `internal/library/nfo` | passed, 1.3s | passed, 1.2s |
| `internal/metadata` | passed, 19.3s | passed, 16.0s |
| `internal/metadata/anilist` | passed, 1.2s | passed, 1.1s |
| `internal/metadata/animelists` | passed, 1.3s | passed, 1.2s |
| `internal/metadata/mappings` | passed, 4.3s | passed, 8.9s |
| `internal/metadata/provider` | passed, 1.2s | passed, 1.2s |
| `internal/metadata/tmdb` | passed, 1.1s | passed, 1.1s |
| `internal/metadata/tvdb` | passed, 1.1s | passed, 1.1s |
| `internal/parser` | passed, 47.0s | passed, 47.5s |
| `internal/parser/language` | passed, 2.3s | passed, 2.3s |
| `internal/parser/quality` | passed, 2.3s | passed, 2.2s |
| `internal/parser/rx` | passed, 1.4s | passed, 1.4s |
| `internal/profile` | passed, 20.5s | passed, 23.6s |
| `internal/profile/guidesync` | passed, 27.3s | passed, 26.7s |
| `internal/profile/recommend` | passed, 1.0s | passed, 1.1s |
| `internal/secrets` | passed, 3.4s | passed, 1.5s |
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
- One-off, not in the repository: with TRaSH's real formats at `b83927339a6e`, all 23 Sonarr profiles, 6 styles of name and 8 spellings of other codecs, each with the profile's formats alone and with every optional one, and test settings for qualities and limits, none of 2,208 releases that differed from an AV1 file only by codec was an upgrade. Dictionarry's formats and TRaSH's Radarr profiles weren't tried.
