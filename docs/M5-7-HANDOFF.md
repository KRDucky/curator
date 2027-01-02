# M5.7 — Profile recommendations and explicit format conversion

Owner: Codex. Branch `m5-5-7-codex`, based on `bb41e08` (merged M5.6, PR #24). Review by Claude. Initial implementation was committed in PR #25 at `503652fe096d33cac8d4872b7896d262af35b1ed`. The review correction commit containing this handoff includes the user-approved shared migration 00013. The exact published SHA is recorded in the PR review-request comment. No service wiring or UI changes. The unrelated `tools/` directory is not part of this task.

## Contract for the wizard (later UI work)

1. `recommend.Questions()` returns the stable question/choice catalogue. Unanswered questions preserve the current value, including previous wizard answers. Choices with no verified Dictionarry equivalent, or a deliberately blocked TRaSH dubbed-only preference, have `unavailable_in`; conflicts are still enforced by the preview. The nine questions cover resolution, source, HDR, audio, language, anime audio, anime release preference, codec, and upgrades. Questions specific to anime have a library filter. `Preferences.Validate` refuses unknown choices, wrong-library questions and malformed answers.
2. Load the default guide setting and **accepted**, not last downloaded, snapshots. `recommend.Select(preferences, defaultGuide, accepted, current)` reports the selected guide and template identity, or conflicts. TRaSH is the default when not explicitly configured. Dictionarry is an alternative, never a hidden secondary score source. On reruns the existing profile's guide is authoritative, not its overlap preference. Never enable mixing or switch guides in the wizard. An explicitly mixed existing profile retains its existing choices, but the wizard adds no other-guide formats.
3. For a new profile, call `guidesync.Service.Draft` for the returned template. Load the actual stored formats (stable Curator UUIDs, user edits, and accepted definitions); supply them, the accepted snapshots, and that draft in `recommend.Input`. For reruns, supply `Current` instead. `recommend.Preview` clones the profile, applies only explicit answers, returns the scored formats, accepted quality-size set, reasons, conflicts and a deterministic diff. A conflict is not a valid recommendation to save. No SQL or writes occur inside this package.
4. Display the selected guide, score changes, guide/user layers, conflicts, explanations and any overlap decisions. Explicit score answers are local overrides marked with the generating stable question ID even if they equal the previous guide value. Manual scores (including pre-migration overrides) remain manual. Manual edits clear the marker even at the same value. On a rerun only that question's marked overrides are retired, restoring the accepted guide score where one exists. Unrelated scores, settings and overlap choices remain intact. A contradictory manual score is a conflict, not permission to erase it. Use `guidesync.Service.Refresh` and show the resulting changes before Create/Replace. If the guide layer or format conditions changed since the preview, reload accepted inputs and recompute the full preview (especially hard rejection scores). On a stale save, obtain a new preview, never silently accept it. Existing M5.5 locking/stale protection is still the persistence boundary.
5. Use the same decision engine and accepted quality-size limits for the release tester; the wizard does not implement its own release matcher.

### One guide with explicit borrowing

`recommend.ConvertFormat(ConversionInput)` accepts a stored source-guide format, the other target guide, and the selected app's existing target/user formats. In either direction it produces an **unsaved user-owned** definition, standard Arr JSON, source reference, optional explicitly supplied score, notes, equivalents and conflicts. It does not import the source score. Copying the source's effective definition preserves user-edited conditions and materializes any enabled Curator pattern fix. An ambiguous fix target, unreadable condition or invalid pattern is refused rather than guessed at. Same app only; Sonarr/Radarr conditions are not interchangeable. Equivalent detection is structural, not a proof of arbitrary regex equivalence. A name collision or equivalent is surfaced for review. The default display name includes source-guide provenance; the preview also carries the source ID. There is no durable link back to the guide, so updates will not overwrite the local copy. A different display name is allowed.

The later editor should display the preview and require a deliberate target-scale score (or explicitly leave the format unscored), save it under a fresh UUID through custom-format creation/import, and assign it through the profile store. The current implementation is an export/preview, not a custom-format CRUD endpoint. Do not create a target guide row, copy scores across scales, or use it as an implicit fallback when a wizard answer is missing. No whole-profile conversion or guide-switch migration is implemented. A user can also simply reuse an equivalent existing format.

## Policy and boundaries

- Select pinned known templates/roles by stable upstream identity or verified rename lineage; refuse ambiguous or unsupported matches and locally changed match conditions that no longer mean the requested preference. TRaSH anime templates remain anime templates even if 4K is selected. Dictionarry's generic templates are used for anime where no dedicated template exists; the answer-specific anime roles are then applied.
- Resolution is an explicit ceiling and source preference filters the quality groups. With upgrades enabled, a rerun raising the best allowed quality moves the cutoff and shows the diff. A Dictionarry answer that requires another template is a conflict, not a guide/template migration. Unanswered resolution/source/HDR choices are interpreted using the accepted template identity (including unambiguous verified rename history), not the highest allowed quality or a mutable display name. Rerunning a TRaSH WEB profile for Remux changes the quality ordering and cutoff, but does not import the Remux template’s audio scores; create a fresh Remux profile or explicitly choose audio preferences if those scores are wanted. Split groups are named for the surviving qualities. The accepted template's quality-size set, or the selected guide's app/library default, is retained; no new bitrate limits or guessed size conversion are introduced.
- HDR/DV, dual audio, and codec scoring use the selected guide's actual definitions. Incoming AV1 and identified DV without HDR fallback receive blocking scores below the profile minimum even if every currently configured positive bonus matches. Existing AV1 files use M5.6 codec retention, including genuine quality upgrades. A later accepted guide update may change the positive-score bound; re-run the preview instead of assuming a fixed score always protects against every future guide version.
- Guide patterns apply to release-name evidence; actual HDR fallback, audio tracks, subtitles, Direct Play and codec recognition require the later media-probing work. For example, TRaSH's DV-without-fallback detection has its own WEB/source scope and does not prove actual stream compatibility. Dictionarry's resolution-specific HEVC/H264 formats are not universal codec preferences. General HEVC/H264, fansub and raw roles absent or unverified in the chosen guide are reported rather than approximated. The local conversion feature can help a user supply missing formats deliberately.
- This task does not change metadata identification/adoption, which remains a separate Claude follow-up. M5.8 owns real Sonarr/Radarr comparisons and permanent pinned fixtures.

## PR #25 review corrections

Claude's [review of 503652f](https://github.com/KRDucky/curator/pull/25#issuecomment-8160348788) found two P1, two P2 and two P3 issues. Ian approved the shared score provenance change. The contract is also recorded in [the PR discussion](https://github.com/KRDucky/curator/pull/25#issuecomment-8160644618).

| Finding | Correction |
|---|---|
| P1: Higher resolution/source on rerun leaves cutoff too low | Advance the cutoff when best allowed quality increases; a Dictionarry template change is a conflict requiring a new profile. |
| P1: Old preferences remain scored | `profile.Score.WizardQuestion`, `SetWizardScore`, `ClearWizardScores`, migration 00013 and store read/write. Only marked scores belonging to the answered question are cleared. Manual takeover (even equal-value), guide sync and rollback preserve actual scores. Detaching makes all scores manual. |
| P2: HEVC/HDR answers contradict hard guide restrictions | Identify HD-only x265 blocking formats by verified upstream identity, report the blocking score and offer a compatible template. Do not lift strong negative guide scores on positively requested roles; explicitly score HDR10+ for HDR/DV preferences. |
| P2: English-only anime language contradicts dual/dubbed audio | Report the conflict with the effective language or previous owned preference and recommend Any language. |
| P3: Split quality groups retain misleading names | Rename the surviving allowed group for its actual quality keys. |
| P3: Unsupported Dictionarry options offered | Catalogue advertises the unavailable choices for frontends; backend still reports missing roles rather than borrowing. |

The migration is intentionally conservative: existing overrides cannot be attributed to a wizard after the fact, so they are manual. An incompatible value is preserved and flagged for review. The HD restriction checks cover known pinned guide identities and their verified rename lineage, not arbitrary future or user-authored regex restrictions; the release tester is still the final verdict. No automatic mixing, guide switching, or template migration.

## Named regression scenarios


`convert_test.go`

- `TestConversionBothDirectionsKeepsGuideAndScoreSeparate`
- `TestConversionEquivalentTargetAndUserFormatsAreReported`
- `TestConversionUnreadableConditionIsRefused`
- `TestConversionCopiesEffectiveEditsAndEnabledCuratorFix`
- `TestConversionCanSupplementTRaSHWithoutMixingGuides`

`pinned_test.go`

- `TestRecommendationPinnedTRaSH`
- `TestRecommendationPinnedDictionarry`

`preview_test.go`

- `TestRecommendationTRaSHDefaultAcrossAllLibraries`
- `TestRecommendationDictionarrySettingAndExplicitTRaSH`
- `TestRecommendationNeverSwitchesExistingGuide`
- `TestRecommendationUnsupportedAnswerDoesNotBorrow`
- `TestRecommendationMissingPrimaryTemplateDoesNotFallback`
- `TestRecommendationRerunPreservesUserEditsAndReportsExplicitDiff`
- `TestRecommendationRenamedDictionarryRole`
- `TestRecommendationModifiedFormatIsAConflict`
- `TestRecommendationContradictoryAnimeLanguage`
- `TestRecommendationQualityGroupAndCutoff`
- `TestRecommendationDVWithHDRFallbackDecision`
- `TestRecommendationDualAudioAnimeDecision`
- `TestRecommendationAV1RejectsIncomingRetainsExistingAndAllowsUpgrade`
- `TestRecommendationQuestionCatalogueStableAndIndependent`
- `TestRecommendationFixturesAreValidAcceptedSnapshots`
- `TestRecommendationNewAnime4KKeepsAnimeTemplateAndHighestCutoff`
- `TestRecommendationSizeSetFromSelectedGuideAndTemplate`
- `TestRecommendationAV1BlockSurvivesAllPositiveBonuses`
- `TestRecommendationDoesNotOverrideExplicitOverlapChoice`

`recommend_test.go`

- `TestPreferencesValidate`

`store_test.go`

- `TestRecommendationAcceptedDraftRefreshCreateReplace`

`rerun_test.go` (plus equivalent pinned-guide subtests)

- `TestRecommendationRerunHigherResolutionUpgradesExistingFile`
- `TestRecommendationRerunBetterSourceUpgradesExistingFile`
- `TestRecommendationRerunNeedingAnotherTemplateIsAConflict`
- `TestRecommendationRerunSDRToHDRPrefersHDR` (including HDR10+)
- `TestRecommendationRerunCodecChangeDropsTheOldPreference`
- `TestRecommendationRerunKeepsScoresTheUserTyped`
- `TestRecommendationRerunStandardToLosslessDropsOldPenalties`
- `TestRecommendationHEVCBlockedByTemplateIsAConflict`
- `TestRecommendationHDRBlockedByTemplateIsAConflict`
- `TestRecommendationEnglishWithDualAudioIsAConflict`
- `TestRecommendationEnglishWithDubbedIsAConflict`
- `TestRecommendationDictionarryUnavailableChoicesAdvertised`
- `TestRecommendationSplitGroupNameDescribesSurvivors`

`internal/profile/wizard_test.go`

- `TestWizardScoreOwnershipManualTakeoverAndClear`
- `TestWizardScoreMigrationPreservesNumbers` (database-backed up/down/up and invariant)
- The existing `TestRecommendationAcceptedDraftRefreshCreateReplace` now checks marker preservation across guide sync and equal-value manual takeover through the actual store.

The pinned tests additionally exercise four libraries × two resolutions (1080p/2160p) × three sources (WEB/Bluray/Remux) on each complete guide; HDR/DV is requested in the 2160p combinations because some HD templates deliberately reject it. Separate HD tests cover the intentional conflict and Dictionarry Blu-ray HDR success. They use the Frieren corpus name and controlled anime/movie release variants, actual guide formats, and the M5.6 engine to test dual audio, HDR/DV, new AV1 rejection, codec-only retention (H264/HEVC), and genuine resolution upgrades. Their drafts reproduce accepted template/group expansion with deterministic test UUIDs; the separate database test exercises the real Draft/Refresh/Create/Replace path. Controlled decision variants do not test actual media streams.

## Verification

### Before review corrections (commit 503652f)

Claude independently ran the full race-enabled suite on PostgreSQL 15.20 and 18.7: 4,919 passed, 0 failed, 18 skipped on each; 28 top-level recommendation/conversion/preferences tests with the real guides passed on each with no skips. Static, vulnerability and GitHub CI checks were clean. The review comment lists the skips and the exact pin revisions. These are **baseline** results, not verification of the migration or fixes.

### First review corrections (commit a0fce1b)

| Check | Result |
|---|---|
| `go test -race -count=1 -p 1 ./...` | Passed all 29 test-bearing packages (no PostgreSQL or pinned environment). Database/pin-dependent cases did not run. |
| `go test -race -count=1 -p 1 -json ./internal/profile/recommend` with both pinned guides | 40 top-level tests and 88 subtests passed, 0 failed, 1 skipped (database-backed `TestRecommendationAcceptedDraftRefreshCreateReplace`); 34.340s. Includes the named reruns and supported HD Blu-ray HDR case. |
| `go vet ./...`, `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...`, formatting and whitespace | Passed. |
| Vulnerability check, image build, CI | Pending on the updated commit. |
| PostgreSQL 18 integration | Passed all six targeted packages with race detection and `TEST_DATABASE_URL` set to a disposable postgres:18 container, as reported by Ian on 2026-12-28. Recommend 2.355s; profile 28.059s; guidesync 21.836s; db 4.329s; decision 13.869s; guide 6.254s. Includes migration 00013 and score persistence tests. |
| PostgreSQL 15 integration | Pending on the corrected code; run in CI before merge. |
| Real Sonarr/Radarr parity | Not run; M5.8. |

Local reproduction (with PostgreSQL 18 or 15 via a disposable container, or an isolated test database):

```bash
# Supply TEST_DATABASE_URL for an isolated test database first.
go test -race -count=1 -p 1 ./internal/profile/recommend ./internal/profile ./internal/profile/guidesync ./internal/db ./internal/decision ./internal/guide
```

Pinned full-guide tests run offline with the same checkouts used for M5.3 and M5.4:

```bash
CURATOR_TRASH_FIXTURE=/path/to/trash-b839273 \
CURATOR_DICTIONARRY_SCHEMA=/path/to/schema-e1c2bd7 \
CURATOR_DICTIONARRY_DATABASE=/path/to/database-7f8638a \
  go test -race -count=1 -v ./internal/profile/recommend
```

TRaSH `b839273` (477 formats, 62 templates), Dictionarry database `7f8638abd4fc34e7b97f5269d939d7702011e154` (22 templates) and schema `e1c2bd73d7003f254ad135eeefbbed7b47f095b1`. The two pinned tests skip with an explicit reason if these paths are not provided. In the full ordinary suite they were skipped; the separately configured pinned run exercises them.

First review correction source manifest SHA-256 (sorted sha256sum output for changed/new Go and SQL files relative to 503652f): `e0309243ee1f32bcdedbea464f01a4029a252d200e83b30e127de4e03697863e`. This manifest identifies the tested working-tree code and SQL; the exact published commit SHA is recorded in the PR review-request comment.


### Second independent review and rerun correction

Claude independently verified commit `a0fce1b9007a7a43d64ccd3d35e755a983ca63f0` on PostgreSQL 15.20 and 18.7: 4,934 passed, 0 failed, 18 skipped on each full race-enabled suite; all 47 named tests with the pinned guides passed on both, none skipped. Migration 00013 up/down/up, manual score provenance, static/vulnerability checks and CI passed. These results refer to **a0fce1b**, not the subsequent selector change. See the [independent review](https://github.com/KRDucky/curator/pull/25#issuecomment-8161152781) for the full evidence and skip list.

- P2: the unchanged Dictionarry profile falsely requested a new template when no source answer had been given. The selector now interprets omitted answers from the accepted stable template identity, not the highest allowed source. Efficient may fit WEB or Blu-ray; a recognized current ID takes precedence, and an unrecognized renamed ID must have compatible recognized aliases. A genuine incompatible template choice remains a conflict. No migration or shared profile contract change.
- P3: TRaSH's dubbed-only preference is now advertised as unavailable; the preview still reports the hard guide block.
- P3: documented that a TRaSH WEB-to-Remux rerun does not copy the different template's audio scores. This is deliberate until template migration has a reviewed preview; a new Remux profile can use those scores.

Named regressions for this revision:

| Scenario | Test | Before fix | After fix |
|---|---|---|---|
| Same resolution without source, and HDR-only at 2160p, across all four libraries | `TestRecommendationDictionarryRerunUnansweredSource`, pinned Dictionarry `rerun-unanswered-source` | Reproduced false conflict for TV/movies 1080p and 2160p in small fixtures | Pass (small fixtures and pinned guide) |
| Renamed Balanced template; genuine Remux request still refused | `TestRecommendationDictionarryRerunRenamedTemplate` | False conflict reproduced | Pass |
| TRaSH unavailable dubbed-only choice | `TestRecommendationTRaSHDubbedChoiceAdvertisedUnavailable`, pinned TRaSH `dubbed-only-unavailable` | Catalogue test failed | Pass, both anime libraries report the guide block |
| HDR template retains unanswered HDR; explicit SDR requires new template | `TestRecommendationDictionarryRerunHDTemplateKeepsOmittedHDR` | Not run before fix | Pass |
| Ambiguous rename history does not silently choose a template | `TestRecommendationDictionarryRerunAmbiguousRenameIsConflict` | Not run before fix | Pass |
| 720p Balanced fallback retained, Remux request still refused | `TestRecommendationDictionarryRerun720pFallbackKeepsTemplate` | Not run before fix | Pass |

| Final local verification | Result |
|---|---|
| `go test -race -count=1 -p 1 -json ./internal/profile/recommend` with the pinned TRaSH and Dictionarry paths above | 46 top-level tests + 106 subtests passed, 0 failed, 1 skipped; 26.760s. Only `TestRecommendationAcceptedDraftRefreshCreateReplace` skipped (no test PostgreSQL URL in this environment). |
| `go vet ./internal/profile/recommend` and `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./internal/profile/recommend` | Passed. |
| gofmt and `git diff --check` | Clean. |
| Full suite on PG15/18, static/vulnerability checks across the repo, container build and CI on the second correction | The final independent [PR #25 review](https://github.com/KRDucky/curator/pull/25) reports passing PostgreSQL 15 and 18 suites, vet, formatting, tidy, staticcheck 2026.2.2, govulncheck v1.11.0, image build and version check, and CI on fb0270a. |
| Real Sonarr/Radarr parity | M5.8, not run. |

No change to SQL, the persisted profile model, guide synchronization or decision engine in the second correction. Re-run the full database-backed suites in CI before merging.

### Final independent review and merged verification (2026-12-28)

Claude's [final independent review of PR #25](https://github.com/KRDucky/curator/pull/25#issuecomment-8163072257) reviewed head `fb0270a9253c5fdf574ffdd371112db8d4c7b04e` and found no remaining merge blockers. PR #26 (identity/adoption) merged first as `549265b`. The trial merge tree `68a5c5e` is identical to merged main `93b77d95daa6fdb0d9366abd303e92843c2fdf08` (PR #25).

| Independent check with pinned guides | PostgreSQL 15 | PostgreSQL 18 |
|---|---:|---:|
| Full suite on PR #25 | 5,047 passed, 0 failed, 11 skipped (second run) | 5,047 passed, 0 failed, 11 skipped |
| Named M5.7 and migration regressions | 53 passed, 0 skipped | 53 passed, 0 skipped |
| Full suite combined with PR #26 | 5,150 passed, 0 failed, 11 skipped | 5,150 passed, 0 failed, 11 skipped |

Claude also reported clean static checks, vulnerability scanning, image build and CI. The first PG15 run's `TestHealthy` timed out on the migration lock; running the suite again without simultaneous heavy jobs passed. This is a known test contention risk, not an asserted code fix. The remaining 11 skips were four live provider tests (network/keys), one guide test requiring its own downloaded copies, one helper process, and five intentionally skipped name-parser cases. Real Sonarr/Radarr decision parity remains M5.8 work. Claude subsequently confirmed all five CI jobs passed on merged main `93b77d9` (PG15, PG18, static, design and container). These final independent results supersede the pending verification rows above; they are not new M5.8 tests.
