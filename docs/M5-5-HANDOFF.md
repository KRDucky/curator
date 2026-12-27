# M5.5 handoff: quality profiles and guide integration

Base: `main` at `0cd5ece` (PR #23 merged). Branch `m5-5-5-claude`. No M5.6, M5.7 or UI work is included, and no Codex-owned package is changed.

## What is new

| Where | What |
|---|---|
| `internal/db/migrations/00011_profiles.sql` | `quality_profiles`, `quality_profile_scores`, `quality_profile_choices`, `library_profiles`, `title_profiles`; `guide_accepted` also takes `profile`; `custom_formats` gets `UNIQUE (id, app)` |
| `internal/profile` | `Store` and `Tx` (PostgreSQL), validation, overlaps, scoring, warnings |
| `internal/profile/guidesync` | `Adapter` (`guide.ProfileSync`) and `Service` (profiles made from accepted templates) |
| `internal/customformat/equivalent.go` | `ConditionKey`: a normal form for comparing two formats' conditions |
| `cmd/curator/guide_jobs.go` | `guide.NewSync` now gets the real adapter. Downloads still only offer changes. |

`guide` imports `profile`, so `profile` knows nothing of snapshots. `guidesync` imports both.

Migration 00011's Down removes accepted templates and the accepted groups that name one, since version 10 can't hold them. The guide offers both again after the next upgrade.

## Who owns what

- `Name`, `Settings` and `Score.Guide` are the guide's. Only the adapter and `guidesync.Service` write them.
- `Edits`, `Delay`, `Score.User`, `MixGuides`, `Prefer`, `Choices` and `Groups` are the user's. An update never changes them. A user score equal to the guide's, or zero, is still the user's.
- Accepting a template makes no profile, so a deleted profile stays deleted.
- An update that would make the user's edits invalid is refused whole, with the reason.
- `Store.Detach` turns a linked profile into the user's own with the values in use.

## One guide per profile, unless the user mixes

The rules (Ian, 2026-12-27) and how M5.5 keeps them:

| Rule | How |
|---|---|
| The user picks TRaSH or Dictionarry in Settings | `guide.Store.Default` and `SetDefault`. The screen comes in step 10. |
| New profiles use only that guide, beside the user's own formats | `Service.Draft` takes one guide and adds only its formats and groups. `Store.Formats(ctx, app, guide)` offers that guide's formats and the user's own. |
| One profile can use the other guide | Name that guide in `Draft` and `Formats`. |
| Mixing is explicit | `Profile.MixGuides`, off by default. Without it, saving a profile that takes a template, group or format from both guides is refused, whichever way it is saved. It can't be turned off while both are in use. |
| Changing the guide in Settings changes no profile | Nothing in a profile refers to the setting. |
| Switching a profile's guide needs a reviewed preview | The preview isn't built. Every save goes through `Tx.save`, which refuses to switch, also with `MixGuides` on. |

`Profile.Guide` is the guide a profile is built on. The store sets it the first time the profile takes anything from a guide (a template, group or format), and never changes it, not even after `Detach`. A caller can't set it. While the profile uses any guide, that one must be among them. So there is no way to switch in steps either: not by emptying the profile first, nor by mixing the guides and then taking out the first one's formats. `builtOn` in `store.go` checks this in `Tx.save`, which `Store.Update`, `Service.SetGroups`, `Service.Replace` and guide approvals all go through. A profile with only the user's formats has no guide yet and can start with either.

`Store.GuidesUsed(ctx, p)` says which guides a profile takes anything from now, also for an unsaved one. `Prefer` says neither: it only settles overlaps, and every profile has one.

## Formats by origin, and overlaps

This matters for profiles that mix guides, or that use the user's own formats beside a guide's.

Formats are kept apart by origin: TRaSH's, Dictionarry's and the user's own are separate formats, also when they do the same thing. The user decides which origin a profile uses where they overlap (Ian, 2026-12-27):

1. `Profile.Choices` settle one overlap, and may count several of its formats. They come first, survive guide updates, and wait while their formats don't overlap. A format the choice doesn't name scores along with a chosen one of its origin. A choice made before a penalty joined the overlap doesn't cover that penalty: it is set aside, and the reason says so.
2. Without a choice, a penalty is never left out for a milder score. If any format in the overlap has a negative score, the origin with the lowest total scores, whatever `Prefer` says. So the result is never higher than what any one origin gives.
3. Otherwise `Profile.Prefer` decides. It starts as the profile's own guide, or for one built by hand the default guide of that moment. The user can change it. Changing the default guide later changes no profile.
4. If the preferred origin has no format in the overlap, the profile's own guide scores, then another guide, then the user's own.

The origin that scores counts with all its formats in the overlap, so a guide's total stays what the guide intends. `Profile.Check` refuses formats of two origins scoring without a choice.

Two formats overlap only if they come from different origins and match exactly the same releases: the same `ConditionKey`, and neither with a Curator fix, since a fix changes what a format matches. Scores are never rescaled.

If a choice leaves out a penalty, `Overlap.LeavesOut` holds it and the reason says so. The preview of a guide update that brings such a penalty shows it as an overlap effect.

`reviewedPairs` (`overlap.go`) are TRaSH and Dictionarry formats with one purpose but different conditions. They never overlap by themselves: both count and the user gets a warning. Giving one of them 0 counts only the other. Equality is worked out from the conditions on every save, never from guide IDs, so it ends when either guide or the user changes them.

`Store.Warnings` and `Service.Warnings` only inform: formats that matched nearly the same release names or are a reviewed pair (`similar_formats`), scores on another guide's scale (`other_scale`), and formats a guide says not to combine (`guide_conflict`).

## Adapter

- **ApplyGuideProfile** updates the link, name and settings of the profiles that follow a template. It refuses to remove a template that is followed, or one that scores a format that isn't accepted.
- **ReconcileGuide** works out the guide's scores in every profile again from the accepted snapshot, by the formats' present guide IDs. Template scores come first; a score set only supplies formats added by a group. User scores stay on their format's UUID. Then it settles overlaps, validates, and writes only what differs.
- **GuardFormatRemoval** refuses while any profile has a score for the format, an overlap choice about it, or has it turned on or off in a group.
- `rename-retirement:` IDs are never resolved to a format and never shown.
- **Effects** have the kinds `setting`, `score` and `overlap`. Guide formats are named `origin/app/guide ID`. A plain rename has no effect; an undone merge shows the names as they were.

## Lock order

1. Guide sources, TRaSH then Dictionarry (`customformat.Guides`).
2. The profile lock (`profile.Lock`).
3. Profile rows by ID.

Never lock a source while holding the profile lock. An approval holds only its own source, and may insert score rows only for its own guide's formats; `Tx.Save` writes only differences for that reason. Assignments take only the profile lock.

## For M5.6 (decision engine)

- `Store.ForTitle` gives the profile that applies and why (`ByTitle`, `ByLibrary`).
- `Profile.Effective()` gives the settings in use.
- An overlap's formats match the same releases, so what scores doesn't depend on the release. `Overlap.LeavesOut` marks a penalty the user chose to leave out: show it in the trace.
- `Profile.Score(results)` needs one `MatchResult` for each format in the profile and returns the total and, for each format, its score, whether it counted, and if not why and which formats scored instead. `Undecided` lists formats that could still change the total: treat that total as not final.

## For M5.7 (recommendations, Codex)

- **Pick one guide.** `Preferences.Guide` if set, else `guide.Store.Default`. Use only that guide's accepted content and the user's own formats (`Store.Formats(ctx, app, guide)`).
- **Never set `MixGuides`.** Keep it if the profile being changed already has it. If an answer can only be met with the other guide's formats, explain that instead of mixing, and recommend a separate profile where that helps.
- **Never switch guides.** For an existing profile use the guide it is built on. If the user picked the other guide, recommend a new profile. Every save refuses the switch in any case. `Profile.Guide` is the guide to use for an existing profile, not `Prefer`.
- In `recommend.Preferences`, an empty `Guide` already means the default guide, so no shared type has to change.
- `Service.Draft` builds an unsaved profile from an accepted template. Change only what is the user's, then call `Service.Refresh`, which works out scores and overlaps again. Show that result.
- `Service.Create` saves a new one. `Service.Replace` saves over an existing one and keeps its assignments; it needs that profile's `ID` and `Revision`.
- Both return `profile.ErrStale` if the guide's side isn't what is accepted now, or if the overlaps come out otherwise than in the profile passed in. The second also happens when a guide changes what a format matches and no score, and when `Refresh` wasn't called after a change. Refresh, show the difference, and save again.
- `Refused` errors carry the text to show.
- `recommend` itself is unchanged. Codex confirmed these recommendation rules in its review of PR #22.

## Codex's review of PR #22 (at `05805bd`)

| Finding | Resolution |
|---|---|
| P1: a blocking score can disappear | If any overlapping format has a negative score, the origin with the lowest total scores, whatever `Prefer` says. Only a choice that names the penalty leaves it out, and that is shown. |
| P2: formats of one guide suppress each other | The origin that scores counts with all its formats. Overlaps are groups with equal conditions, so no format can bridge two others. |
| P2: reviewed pairs taken for equal | They only warn. Equality comes from the effective conditions, with the user's edits, and a format with a Curator fix equals no other. |
| P2: guide switches through other write paths | `Profile.Guide` and one check in `Tx.save`, for every path and across saves. |
| P3: a draft saved with other overlaps than shown | `Create` and `Replace` compare the overlaps too, and return `ErrStale`. |
| M5.7: tell actual guide use from `Prefer` | `Profile.Guide` and `Store.GuidesUsed`. |
| Graphify P2: a format in two overlaps | Not a bug: `Profile.Validate` refuses it, and every save runs that. Detection can't produce it either. |
| Graphify P3: two names in one preview | Fixed: every reason uses the new name. |

One existing check moved. `Validate` refused more than one scoring format in an overlap without a choice. A guide's two formats may now both score, so `Check`, which knows the origins, refuses formats of two origins instead. `TestOverlapKeepsAnOriginWhole` covers it.

### The 27 regression tests

26 were asked for. The 27th came from a last self-review: a guide with a penalty and a bonus on the same releases could still lose the penalty. "Before" is the same test run on `05805bd` (PostgreSQL 18). 19 failed there; the other 8 cover what already worked. All 27 pass on `498f23c`, on both PostgreSQL versions. They are in `internal/profile` (`overlap_test.go`, `store_test.go`) and `internal/profile/guidesync/switch_test.go`.

| # | Test | Before | What went wrong before | After, PG15 | After, PG18 |
|---|---|---|---|---|---|
| 1 | `TestOverlapPreservesUserBlockAgainstZeroGuideScore` | failed | -10000 block dropped: total 0 | passed, 0.00s | passed, 0.00s |
| 2 | `TestOverlapPreservesUserBlockAgainstPositiveGuideScore` | failed | block dropped: total 500 | passed, 0.00s | passed, 0.00s |
| 3 | `TestOverlapPreservesGuideBlockAgainstPositiveUserScore` | failed | block dropped: total 500 | passed, 0.00s | passed, 0.00s |
| 4 | `TestOverlapHonorsExplicitPenaltySuppression` | passed |  | passed, 0.00s | passed, 0.00s |
| 5 | `TestOverlapPreservesTwoTRaSHFormatsWithUserDuplicate` | failed | 200 instead of 300 | passed, 0.00s | passed, 0.00s |
| 6 | `TestOverlapPreservesTwoDictionarryFormatsWithUserDuplicate` | failed | 200 instead of 300 | passed, 0.00s | passed, 0.00s |
| 7 | `TestOverlapPreservesPreferredGuideWithTwoFormatsPerGuide` | failed | 200 instead of 300, and 40 instead of 70 | passed, 0.00s | passed, 0.00s |
| 8 | `TestOverlapPreservesScoresAcrossThreeOrigins` | failed | 200 instead of 300, and a block dropped: 200 instead of -10000 | passed, 0.00s | passed, 0.00s |
| 9 | `TestOverlapPreservesExplicitCountBothChoice` | passed |  | passed, 0.00s | passed, 0.00s |
| 10 | `TestDVBoostAndDolbyVisionHyphenatedMismatch` | failed | taken for equal: 0 instead of 30 | passed, 0.00s | passed, 0.00s |
| 11 | `TestDVBoostAndDolbyVisionAbbreviatedMismatch` | failed | taken for equal: 0 instead of 100 | passed, 0.00s | passed, 0.00s |
| 12 | `TestRepackProperAndRepack1RealProperMismatch` | failed | taken for equal: 0 instead of 30 | passed, 0.00s | passed, 0.00s |
| 13 | `TestReviewedOverlapInvalidatedWhenTRaSHConditionsChange` | failed | 100 instead of 130 after the change | passed, 0.00s | passed, 0.00s |
| 14 | `TestReviewedOverlapInvalidatedWhenDictionarryConditionsChange` | failed | 100 instead of 130 after the change | passed, 0.00s | passed, 0.00s |
| 15 | `TestReviewedOverlapInvalidatedByUserConditionEdit` | passed |  | passed, 0.00s | passed, 0.00s |
| 16 | `TestOverlapRespectsCuratorFixLayer` | failed | BR-DISK and Full Disc overlapped despite their Curator fixes | passed, 0.00s | passed, 0.00s |
| 17 | `TestNearEquivalentFormatsProduceWarningOnly` | passed |  | passed, 0.59s | passed, 0.60s |
| 18 | `TestManualProfileUpdateRejectsUnreviewedGuideSwitch` | failed | the switch was saved | passed, 0.06s | passed, 0.06s |
| 19 | `TestSetGroupsRejectsUnreviewedGuideSwitch` | failed | the switch was saved | passed, 0.07s | passed, 0.08s |
| 20 | `TestReplaceRejectsUnreviewedGuideSwitch` | passed |  | passed, 0.07s | passed, 0.08s |
| 21 | `TestDefaultGuideChangePreservesExistingProfiles` | passed |  | passed, 0.07s | passed, 0.07s |
| 22 | `TestSingleGuideProfileRejectsImplicitMixing` | passed |  | passed, 0.05s | passed, 0.06s |
| 23 | `TestSingleGuideProfileAllowsUserFormats` | passed |  | passed, 0.05s | passed, 0.06s |
| 24 | `TestDraftCreateRejectsChangedOverlapWithUnchangedScores` | failed | saved with overlaps not shown | passed, 0.07s | passed, 0.08s |
| 25 | `TestDraftReplaceRejectsChangedOverlapWithUnchangedScores` | failed | saved with overlaps not shown | passed, 0.07s | passed, 0.08s |
| 26 | `TestRefreshedDraftRequiresNewConfirmation` | failed | saved with overlaps not shown | passed, 0.09s | passed, 0.08s |
| 27 | `TestOverlapPenaltyBesideABonus` | failed | 10500 or 5000 instead of 500; 10500 instead of 300 | passed, 0.00s | passed, 0.00s |

### The 36 reviewed pairs

All 36 have the same outcome: warning only, both formats count. No pair has equal conditions (`TestNoReviewedPairOverlaps`, on the real definitions in `testdata/profile/reviewed-pairs.json`, from TRaSH `b839273` and Dictionarry `7f8638a`). The counts are Curator's own release names (`corpus.tsv`) that both match, or only one. A pair without a difference there isn't equal either: DV Boost and Dolby Vision differ on `Dolby-Vision` and `Dolby.V`.

| # | App | TRaSH | Dictionarry | Both | Only TRaSH | Only Dictionarry |
|---|---|---|---|---|---|---|
| 1 | Sonarr | DV Boost | Dolby Vision | 10 | 0 | 0 |
| 2 | Sonarr | HDR10+ Boost | HDR10+ | 3 | 0 | 1 |
| 3 | Sonarr | AAC | AAC | 162 | 0 | 0 |
| 4 | Sonarr | DD | Dolby Digital | 53 | 0 | 0 |
| 5 | Sonarr | DTS | DTS | 6 | 0 | 0 |
| 6 | Sonarr | DTS-ES | DTS-ES | 3 | 0 | 0 |
| 7 | Sonarr | DTS-HD HRA | DTS-HD HRA | 0 | 0 | 0 |
| 8 | Sonarr | DTS-HD MA | DTS-HD MA | 8 | 0 | 0 |
| 9 | Sonarr | FLAC | FLAC | 19 | 0 | 0 |
| 10 | Sonarr | German DL | German DL | 2 | 0 | 0 |
| 11 | Sonarr | AMZN | AMZN | 35 | 0 | 0 |
| 12 | Sonarr | ATVP | ATVP | 6 | 0 | 0 |
| 13 | Sonarr | DSNP | DSNP | 12 | 0 | 0 |
| 14 | Sonarr | HMAX | HMAX | 4 | 0 | 0 |
| 15 | Sonarr | HULU | HULU | 4 | 0 | 0 |
| 16 | Sonarr | iT | iT | 0 | 0 | 0 |
| 17 | Sonarr | MAX | MAX | 0 | 0 | 0 |
| 18 | Sonarr | PCOK | PCOK | 0 | 0 | 0 |
| 19 | Sonarr | PMTP | PMTP | 0 | 0 | 0 |
| 20 | Radarr | DV Boost | Dolby Vision | 12 | 0 | 0 |
| 21 | Radarr | HDR10+ Boost | HDR10+ | 5 | 0 | 0 |
| 22 | Radarr | AAC | AAC | 33 | 0 | 0 |
| 23 | Radarr | DD | Dolby Digital | 55 | 0 | 0 |
| 24 | Radarr | DTS | DTS | 22 | 0 | 0 |
| 25 | Radarr | DTS-ES | DTS-ES | 1 | 0 | 0 |
| 26 | Radarr | DTS-HD HRA | DTS-HD HRA | 0 | 0 | 0 |
| 27 | Radarr | DTS-HD MA | DTS-HD MA | 16 | 0 | 0 |
| 28 | Radarr | FLAC | FLAC | 13 | 0 | 0 |
| 29 | Radarr | German DL | German DL | 26 | 0 | 0 |
| 30 | Radarr | DSNP | DSNP | 0 | 0 | 0 |
| 31 | Radarr | MAX | MAX | 0 | 0 | 0 |
| 32 | Radarr | PCOK | PCOK | 2 | 0 | 0 |
| 33 | Radarr | PMTP | PMTP | 1 | 0 | 0 |
| 34 | Radarr | IMAX | IMAX | 4 | 0 | 0 |
| 35 | Radarr | Theatrical Cut | Theatrical | 2 | 1 | 0 |
| 36 | Radarr | Repack/Proper | Repack1 | 3 | 0 | 0 |

## Test results (2026-12-27)

**Tested commit: `498f23c01ece09a6a911c90ef857c13ab4cd8109`**, the merge of `main` with the FFmpeg repair (#23, `0cd5ece`). The commits after it change only this file. The merge had no conflicts and changed only `deploy/Dockerfile`, `docs/DESIGN.md` and `docs/FFMPEG-PIN-HANDOFF.md`; code and tests are those of `517d0ea`, which Codex reviewed. Everything below was run again on `498f23c`, except the "before" run. "Before" is `05805bdfbd6fbb41e9faabd6a40bd1110a1a822a`.

| Tool | Version |
|---|---|
| Go | 1.27.5 linux/amd64, 24 CPU threads |
| PostgreSQL | 15.20 and 18.7 (`postgres:15`, `postgres:18`), disposable containers, data in memory, `fsync=off`, `max_connections=400` |
| staticcheck | 2026.2.2 (0.8.2) |
| govulncheck | v1.11.0, database of 2026-12-16 |
| Docker | 29.10.2 |

### Commands

`TEST_DATABASE_URL` points at the PostgreSQL version named. Times are wall-clock; the checks ran with a warm build cache.

| Command | Result | Time |
|---|---|---|
| `go test -race -count=1 -json ./...`, PG15 | passed: 494 tests and 4,303 subtests, 0 failed, 16 skipped | 49.47s |
| the same, PG18 | passed: 494 tests and 4,303 subtests, 0 failed, 16 skipped | 49.10s |
| `go test -count=1 -v -run '^(<the 27 names>)$' ./internal/profile ./internal/profile/guidesync` at `05805bd`, PG18 | 19 failed, 8 passed (expected) | 1.9s |
| the same at `498f23c`, PG15 / PG18 | passed: 27 of 27 on each | 1.05s / 1.07s |
| `go test -race -count=1 -v -run 'MergeMatrix\|Migration\|Migrate\|Concurrent\|LockOrder\|LockIsShared\|Rollback\|RollsBack\|RefusedWhole\|Stale\|Retiring\|Guard' ./internal/profile/... ./internal/db ./internal/guide`, PG15 / PG18 | passed | 14.03s / 14.84s |
| `CURATOR_TRASH_SNAPSHOT=… CURATOR_DICTIONARRY_SNAPSHOT=… CURATOR_TRASH_SNAPSHOT_NEXT=… go test -count=1 -v -run '^(TestRealGuides\|TestReviewedPairs)$' ./internal/profile ./internal/profile/guidesync`, PG15 / PG18 | passed: 84 templates | 26.68s / 26.62s |
| `go vet ./...` | passed, no output | 0.13s |
| `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...` | passed, no output | 0.81s |
| `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...` | passed: "No vulnerabilities found." | 2.63s |
| `gofmt -l .` | passed, no files | 0.06s |
| `go mod tidy -diff` | passed, no difference | 0.03s |
| `go mod verify` | passed: "all modules verified" | 0.52s |
| `git diff --check origin/main HEAD` | passed, no output | 0.01s |
| `docker build --no-cache-filter ffmpeg -f deploy/Dockerfile --build-arg VERSION=ci .`, AMD64 | passed, FFmpeg downloaded again and `/tmp/ff.tar.xz: OK` | 9.95s |
| that image: versions, start with PostgreSQL 18, health check | passed, see Container | 6.08s |

For the "before" run, the new test files were copied onto `05805bd`; the three tests from `store_test.go` went into a file of their own.

Independent commands ran side by side, so their times overlap.

### Container (AMD64)

```
curator ci
ffprobe version n9.1-7-gb19b76de55-20261130
ffmpeg version n9.1-7-gb19b76de55-20261130
health: healthy after 6 checks
healthcheck command exit 0
Uid: 1000  Gid: 1500
msg="database ready" schema_version=11 postgres=180007
msg=listening addr=[::]:5500
```

Schema version 11 is this PR's migration, applied by the image to an empty database.

### Full suite by package (race detection on)

| Package | PG15 | PG18 |
|---|---|---|
| `cmd/curator` | passed, 6.4s | passed, 3.4s |
| `internal/config` | passed, 1.0s | passed, 1.0s |
| `internal/customformat` | passed, 7.2s | passed, 10.5s |
| `internal/customformat/dictionarry` | passed, 5.7s | passed, 5.7s |
| `internal/customformat/trash` | passed, 1.2s | passed, 1.3s |
| `internal/db` | passed, 6.6s | passed, 3.7s |
| `internal/db/dbtest` | no tests | no tests |
| `internal/decision` | passed, 1.1s | passed, 1.1s |
| `internal/guide` | passed, 24.6s | passed, 13.4s |
| `internal/health` | passed, 11.3s | passed, 6.3s |
| `internal/jobs` | passed, 23.1s | passed, 22.9s |
| `internal/library` | passed, 24.2s | passed, 29.3s |
| `internal/library/nfo` | passed, 1.3s | passed, 1.4s |
| `internal/metadata` | passed, 17.1s | passed, 21.5s |
| `internal/metadata/anilist` | passed, 1.1s | passed, 1.2s |
| `internal/metadata/animelists` | passed, 1.2s | passed, 1.2s |
| `internal/metadata/mappings` | passed, 6.0s | passed, 7.0s |
| `internal/metadata/provider` | passed, 1.1s | passed, 1.2s |
| `internal/metadata/tmdb` | passed, 1.1s | passed, 1.1s |
| `internal/metadata/tvdb` | passed, 1.1s | passed, 1.1s |
| `internal/parser` | passed, 47.7s | passed, 47.5s |
| `internal/parser/language` | passed, 2.4s | passed, 2.3s |
| `internal/parser/quality` | passed, 2.3s | passed, 2.2s |
| `internal/parser/rx` | passed, 1.4s | passed, 1.4s |
| `internal/profile` | passed, 22.6s | passed, 16.7s |
| `internal/profile/guidesync` | passed, 26.3s | passed, 23.4s |
| `internal/profile/recommend` | passed, 1.0s | passed, 1.0s |
| `internal/secrets` | passed, 6.4s | passed, 7.4s |
| `internal/server` | passed, 1.5s | passed, 1.6s |
| `web` | passed, 1.0s | passed, 1.0s |

### Migrations, concurrency and rollback

| Test | Covers | PG15 | PG18 |
|---|---|---|---|
| `TestMigrationsEachFileUpAndDown` | every migration, 00011 included: up, down, up again; then all down to 0 with no table left | passed, 1.16s | passed, 0.18s |
| `TestProfilesMigrationDownWithData` | 00011 with data: up, down to 10, up again; removes only what version 10 can't hold | passed, 0.08s | passed, 0.10s |
| `TestConcurrentMigrateIsSafe` | several instances migrating at once | passed, 4.05s | passed, 3.05s |
| `TestMigrateRefusesNewerSchema` | an older Curator refuses a newer schema | passed, 0.07s | passed, 0.09s |
| `TestConcurrentEverything` | approvals of both guides beside creation, edits, deletion and assignment | passed, 1.79s | passed, 1.97s |
| `TestConcurrentUpdatesAllCount` | simultaneous edits of one profile all count | passed, 0.18s | passed, 1.15s |
| `TestLockOrder` | the lock order holds between approvals and saves | passed, 3.24s | passed, 2.26s |
| `TestProfileLockIsShared` | one profile lock for all writers | passed, 0.13s | passed, 0.12s |
| `TestStaleSaveAndRecalculate` | a stale save is refused | passed, 12.21s | passed, 12.06s |
| `TestCreateRefusesAStaleDraft` | a draft older than the accepted guide is refused | passed, 0.14s | passed, 0.15s |
| `TestStalePreviewIsRejected` | a stale preview is refused | passed, 0.15s | passed, 0.17s |
| `TestInvalidUpdateIsRefusedWhole` | an update that would break a profile changes nothing | passed, 0.13s | passed, 0.12s |
| `TestGuardCoversEveryReference` | a format in use can't be removed | passed, 0.20s | passed, 0.24s |
| `TestReviewRollbackOnProfileReconciliation` | rollback when profiles can't follow | passed, 0.08s | passed, 3.10s |
| `TestProfilePreviewRollbackAndStaleness` | a preview leaves nothing behind | passed, 0.09s | passed, 0.11s |
| `TestChoiceGuardRollsBackOccupiedTarget` | rollback when a rename's target is taken | passed, 2.10s | passed, 3.11s |

### The 18 rename and merge combinations

`TestMergeMatrix`, with race detection. A guide turns formats a and b into one. `occupied`: the new ID already belongs to b. `keep`: which one the user keeps. `unchanged`/`both`: whether the template's scores change with it. `user`: which one has the user's own score. Two groups of three are left out because they can't occur: with a free ID and an unchanged template, the ID the template scores is the one that goes. Each applied case is also undone, and its preview is compared with the outcome.

| # | Combination | Outcome | PG15 | PG18 |
|---|---|---|---|---|
| 1 | `occupied=false/keep=a/both/user=none` | applied | passed, 0.16s | passed, 0.17s |
| 2 | `occupied=false/keep=a/both/user=survivor` | applied | passed, 0.16s | passed, 0.17s |
| 3 | `occupied=false/keep=a/both/user=loser` | refused whole, nothing changed: the user's own score is on the one that goes | passed, 0.12s | passed, 0.13s |
| 4 | `occupied=false/keep=b/both/user=none` | applied | passed, 0.15s | passed, 0.18s |
| 5 | `occupied=false/keep=b/both/user=survivor` | applied | passed, 0.17s | passed, 1.19s |
| 6 | `occupied=false/keep=b/both/user=loser` | refused whole, nothing changed: the user's own score is on the one that goes | passed, 0.14s | passed, 0.14s |
| 7 | `occupied=true/keep=a/unchanged/user=none` | applied | passed, 0.16s | passed, 0.17s |
| 8 | `occupied=true/keep=a/unchanged/user=survivor` | applied | passed, 0.16s | passed, 0.17s |
| 9 | `occupied=true/keep=a/unchanged/user=loser` | refused whole, nothing changed: the user's own score is on the one that goes | passed, 0.13s | passed, 0.14s |
| 10 | `occupied=true/keep=a/both/user=none` | applied | passed, 0.17s | passed, 0.18s |
| 11 | `occupied=true/keep=a/both/user=survivor` | applied | passed, 0.17s | passed, 0.19s |
| 12 | `occupied=true/keep=a/both/user=loser` | refused whole, nothing changed: the user's own score is on the one that goes | passed, 0.14s | passed, 0.14s |
| 13 | `occupied=true/keep=b/unchanged/user=none` | applied | passed, 1.16s | passed, 0.16s |
| 14 | `occupied=true/keep=b/unchanged/user=survivor` | applied | passed, 0.16s | passed, 0.15s |
| 15 | `occupied=true/keep=b/unchanged/user=loser` | refused whole, nothing changed: the user's own score is on the one that goes | passed, 0.12s | passed, 0.14s |
| 16 | `occupied=true/keep=b/both/user=none` | applied | passed, 0.18s | passed, 0.17s |
| 17 | `occupied=true/keep=b/both/user=survivor` | applied | passed, 0.18s | passed, 0.18s |
| 18 | `occupied=true/keep=b/both/user=loser` | refused whole, nothing changed: the user's own score is on the one that goes | passed, 0.14s | passed, 0.15s |

### The 84 guide templates

`TestRealGuides`, with TRaSH `b839273` and Dictionarry `7f8638a`. Each template was drafted, saved as a profile and read back with every score as its guide sets it, on PG15 and PG18. No template overlapped itself. A made-up update that raises every TRaSH score by one gave 1,389 effects, one for each score, in 1.0s (PG18). TRaSH `51ee012` had 0 changes for Curator.

| # | Guide | App | Template | Scores | Result |
|---|---|---|---|---|---|
| 1 | TRaSH-Guides | Sonarr | [Anime] Remux-1080p | 41 | passed |
| 2 | TRaSH-Guides | Sonarr | Base Profile | 1 | passed |
| 3 | TRaSH-Guides | Sonarr | [French MULTi.VF] HD Bluray + WEB (1080p) | 30 | passed |
| 4 | TRaSH-Guides | Sonarr | [French MULTi.VF] UHD Bluray + WEB (2160p) | 32 | passed |
| 5 | TRaSH-Guides | Sonarr | [French MULTi.VO] HD Bluray + WEB (1080p) | 30 | passed |
| 6 | TRaSH-Guides | Sonarr | [French MULTi.VO] UHD Bluray + WEB (2160p) | 32 | passed |
| 7 | TRaSH-Guides | Sonarr | [French VOSTFR] HD Bluray + WEB (1080p) | 31 | passed |
| 8 | TRaSH-Guides | Sonarr | [French VOSTFR] UHD Bluray + WEB (2160p) | 33 | passed |
| 9 | TRaSH-Guides | Sonarr | [German] Anime HD Bluray + WEB | 63 | passed |
| 10 | TRaSH-Guides | Sonarr | [German] HD Bluray + WEB | 22 | passed |
| 11 | TRaSH-Guides | Sonarr | [German] HD Remux + WEB | 19 | passed |
| 12 | TRaSH-Guides | Sonarr | [German] UHD Bluray + WEB (Alternative) | 24 | passed |
| 13 | TRaSH-Guides | Sonarr | [German] UHD Bluray + WEB | 22 | passed |
| 14 | TRaSH-Guides | Sonarr | [German] UHD Remux + WEB | 21 | passed |
| 15 | TRaSH-Guides | Sonarr | Remux 2160p (Alternative) | 9 | passed |
| 16 | TRaSH-Guides | Sonarr | Remux 2160p (Combined) | 9 | passed |
| 17 | TRaSH-Guides | Sonarr | Remux + WEB 1080p | 9 | passed |
| 18 | TRaSH-Guides | Sonarr | Remux + WEB 2160p | 9 | passed |
| 19 | TRaSH-Guides | Sonarr | WEB-1080p (Alternative) | 7 | passed |
| 20 | TRaSH-Guides | Sonarr | WEB-1080p | 7 | passed |
| 21 | TRaSH-Guides | Sonarr | WEB-2160p (Alternative) | 7 | passed |
| 22 | TRaSH-Guides | Sonarr | WEB-2160p (Combined) | 7 | passed |
| 23 | TRaSH-Guides | Sonarr | WEB-2160p | 7 | passed |
| 24 | TRaSH-Guides | Radarr | [Anime] Remux-1080p | 31 | passed |
| 25 | TRaSH-Guides | Radarr | Base Profile | 0 | passed |
| 26 | TRaSH-Guides | Radarr | [French MULTi.VF] HD Bluray + WEB | 26 | passed |
| 27 | TRaSH-Guides | Radarr | [French MULTi.VF] HD Remux (1080p) | 26 | passed |
| 28 | TRaSH-Guides | Radarr | [French MULTi.VF] UHD Bluray + WEB | 31 | passed |
| 29 | TRaSH-Guides | Radarr | [French MULTi.VF] UHD Remux (2160p) | 31 | passed |
| 30 | TRaSH-Guides | Radarr | [French MULTi.VO] HD Bluray + WEB | 26 | passed |
| 31 | TRaSH-Guides | Radarr | [French MULTi.VO] HD Remux (1080p) | 26 | passed |
| 32 | TRaSH-Guides | Radarr | [French MULTi.VO] UHD Bluray + WEB | 31 | passed |
| 33 | TRaSH-Guides | Radarr | [French MULTi.VO] UHD Remux (2160p) | 31 | passed |
| 34 | TRaSH-Guides | Radarr | [French VOSTFR] HD Bluray + WEB | 27 | passed |
| 35 | TRaSH-Guides | Radarr | [French VOSTFR] HD Remux (1080p) | 27 | passed |
| 36 | TRaSH-Guides | Radarr | [French VOSTFR] UHD Bluray + WEB | 32 | passed |
| 37 | TRaSH-Guides | Radarr | [French VOSTFR] UHD Remux (2160p) | 32 | passed |
| 38 | TRaSH-Guides | Radarr | [German] Anime HD Bluray + WEB | 58 | passed |
| 39 | TRaSH-Guides | Radarr | [German] HD Bluray + WEB | 23 | passed |
| 40 | TRaSH-Guides | Radarr | [German] HD Remux + WEB | 22 | passed |
| 41 | TRaSH-Guides | Radarr | [German] UHD Bluray + WEB (Alternative) | 28 | passed |
| 42 | TRaSH-Guides | Radarr | [German] UHD Bluray + WEB | 25 | passed |
| 43 | TRaSH-Guides | Radarr | [German] Remux + WEB 2160p | 24 | passed |
| 44 | TRaSH-Guides | Radarr | HD Bluray + WEB | 9 | passed |
| 45 | TRaSH-Guides | Radarr | Remux 2160p (Alternative) | 15 | passed |
| 46 | TRaSH-Guides | Radarr | Remux 2160p (Combined) | 15 | passed |
| 47 | TRaSH-Guides | Radarr | Remux + WEB 1080p | 9 | passed |
| 48 | TRaSH-Guides | Radarr | Remux + WEB 2160p | 9 | passed |
| 49 | TRaSH-Guides | Radarr | [SQP] SQP-1 (1080p) | 33 | passed |
| 50 | TRaSH-Guides | Radarr | [SQP] SQP-1 (2160p) | 37 | passed |
| 51 | TRaSH-Guides | Radarr | [SQP] SQP-1 WEB (1080p) | 35 | passed |
| 52 | TRaSH-Guides | Radarr | [SQP] SQP-1 WEB (2160p) | 38 | passed |
| 53 | TRaSH-Guides | Radarr | [SQP] SQP-2 | 19 | passed |
| 54 | TRaSH-Guides | Radarr | [SQP] SQP-3 (Audio) | 30 | passed |
| 55 | TRaSH-Guides | Radarr | [SQP] SQP-3 | 16 | passed |
| 56 | TRaSH-Guides | Radarr | [SQP] SQP-4 (MA Hybrid) | 33 | passed |
| 57 | TRaSH-Guides | Radarr | [SQP] SQP-4 | 16 | passed |
| 58 | TRaSH-Guides | Radarr | [SQP] SQP-5 | 19 | passed |
| 59 | TRaSH-Guides | Radarr | UHD Bluray + WEB | 9 | passed |
| 60 | TRaSH-Guides | Radarr | WEB 1080p | 6 | passed |
| 61 | TRaSH-Guides | Radarr | WEBDL 2160p (Combined) | 6 | passed |
| 62 | TRaSH-Guides | Radarr | WEB 2160p | 6 | passed |
| 63 | Dictionarry | Sonarr | 1080p Balanced | 102 | passed |
| 64 | Dictionarry | Sonarr | 1080p Compact | 121 | passed |
| 65 | Dictionarry | Sonarr | 1080p Efficient | 126 | passed |
| 66 | Dictionarry | Sonarr | 1080p Quality | 109 | passed |
| 67 | Dictionarry | Sonarr | 1080p Quality HDR | 115 | passed |
| 68 | Dictionarry | Sonarr | 1080p Remux | 126 | passed |
| 69 | Dictionarry | Sonarr | 2160p Balanced | 129 | passed |
| 70 | Dictionarry | Sonarr | 2160p Efficient | 137 | passed |
| 71 | Dictionarry | Sonarr | 2160p Quality | 136 | passed |
| 72 | Dictionarry | Sonarr | 2160p Remux | 143 | passed |
| 73 | Dictionarry | Sonarr | 720p Quality | 99 | passed |
| 74 | Dictionarry | Radarr | 1080p Balanced | 114 | passed |
| 75 | Dictionarry | Radarr | 1080p Compact | 131 | passed |
| 76 | Dictionarry | Radarr | 1080p Efficient | 134 | passed |
| 77 | Dictionarry | Radarr | 1080p Quality | 123 | passed |
| 78 | Dictionarry | Radarr | 1080p Quality HDR | 130 | passed |
| 79 | Dictionarry | Radarr | 1080p Remux | 141 | passed |
| 80 | Dictionarry | Radarr | 2160p Balanced | 147 | passed |
| 81 | Dictionarry | Radarr | 2160p Efficient | 145 | passed |
| 82 | Dictionarry | Radarr | 2160p Quality | 153 | passed |
| 83 | Dictionarry | Radarr | 2160p Remux | 161 | passed |
| 84 | Dictionarry | Radarr | 720p Quality | 111 | passed |

### Skipped, not repeated or not verified

| What | Status | Why |
|---|---|---|
| `TestRealGuides` in the full suite | skipped there, passed in its own run above | Needs guide snapshots (each a `guide.Snapshot` as JSON) that aren't in the repository, so CI skips it too |
| `TestPinnedTRaSH`, `TestPinnedDictionarry`, `TestPinnedReplayParity`, `TestPinnedSchemaSmoke`, `TestFetchPinnedCorpus` | skipped | Need upstream checkouts. They test the importers, which this PR doesn't change |
| `TestLive` for TVDB, TMDB, AniList and the anime lists | skipped | Need API keys or call outside services. Not part of M5.5 |
| 5 corpus names (2 language, the same 2 in the full parser, 1 episode) | skipped | Deliberate differences, with the reason in the corpus |
| `TestCrashHelper` | skipped | Only a helper process for another test |
| 16 deliberate faults in the protections | not repeated | Each was caught by a test before PR #22 was opened. After the review only the tests above were run, so the changed overlap rules have had no such check |
| `internal/health` `TestHealthy` | failed once on PG18 before the review, passed since | Its 5-second limit ran out waiting for the migration lock while six heavy jobs shared the machine. It passed five times alone and in every full run since |
| ARM64 container image | not tested | This machine can't run ARM64 build steps, and CI builds AMD64 only. `docs/FFMPEG-PIN-HANDOFF.md` has what was checked for ARM64 |
| The "before" run on `05805bd` | not repeated | Neither that commit nor the tests changed. Its result is the earlier one |

## Known limits

- Whoever later lets users change a format's conditions must lock the guide sources, then the profiles, and call `Tx.Recalculate` in the same transaction.
- Groups a guide newly turns on by default are not added to existing profiles.
- The database checks formats, apps and assignments; score limits and settings are checked in Go.
- Left from PR #19, not touched here: `customformat.Fixes()` shares its `GuideIDs` maps with callers, and `fix_target_test.go` calls `fixedAt` without using the result.

## Later work

- The Settings screen for the guide (step 10).
- The preview for switching a profile to the other guide: scores, settings and groups before and after, and what happens to the user's edits and scores. `builtOn` in `store.go` is where the refusal goes away.
