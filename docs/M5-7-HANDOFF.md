# M5.7 — Profile recommendations and explicit format conversion

Owner: Codex. Branch `m5-5-7-codex`, based on `bb41e08` (merged M5.6, PR #24). Review by Claude. Implementation is local and uncommitted; no migration, service wiring, or UI changes. The unrelated `tools/` directory is not part of this task.

## Contract for the wizard (later UI work)

1. `recommend.Questions()` returns the stable question/choice catalogue. Unanswered questions preserve the guide's setting. The nine questions cover resolution, source, HDR, audio, language, anime audio, anime release preference, codec, and upgrades. Questions specific to anime have a library filter. `Preferences.Validate` refuses unknown choices, wrong-library questions and malformed answers.
2. Load the default guide setting and **accepted**, not last downloaded, snapshots. `recommend.Select(preferences, defaultGuide, accepted, current)` reports the selected guide and template identity, or conflicts. TRaSH is the default when not explicitly configured. Dictionarry is an alternative, never a hidden secondary score source. On reruns the existing profile's guide is authoritative, not its overlap preference. Never enable mixing or switch guides in the wizard. An explicitly mixed existing profile retains its existing choices, but the wizard adds no other-guide formats.
3. For a new profile, call `guidesync.Service.Draft` for the returned template. Load the actual stored formats (stable Curator UUIDs, user edits, and accepted definitions); supply them, the accepted snapshots, and that draft in `recommend.Input`. For reruns, supply `Current` instead. `recommend.Preview` clones the profile, applies only explicit answers, returns the scored formats, accepted quality-size set, reasons, conflicts and a deterministic diff. A conflict is not a valid recommendation to save. No SQL or writes occur inside this package.
4. Display the selected guide, score changes, guide/user layers, conflicts, explanations and any overlap decisions. Explicit answers are user edits even if they equal the previous guide value; unrelated scores, settings and overlap choices remain intact. Use `guidesync.Service.Refresh` and show the resulting changes before Create/Replace. If the guide layer or format conditions changed since the preview, reload accepted inputs and recompute the full preview (especially hard rejection scores). On a stale save, obtain a new preview, never silently accept it. Existing M5.5 locking/stale protection is still the persistence boundary.
5. Use the same decision engine and accepted quality-size limits for the release tester; the wizard does not implement its own release matcher.

### One guide with explicit borrowing

`recommend.ConvertFormat(ConversionInput)` accepts a stored source-guide format, the other target guide, and the selected app's existing target/user formats. In either direction it produces an **unsaved user-owned** definition, standard Arr JSON, source reference, optional explicitly supplied score, notes, equivalents and conflicts. It does not import the source score. Copying the source's effective definition preserves user-edited conditions and materializes any enabled Curator pattern fix. An ambiguous fix target, unreadable condition or invalid pattern is refused rather than guessed at. Same app only; Sonarr/Radarr conditions are not interchangeable. Equivalent detection is structural, not a proof of arbitrary regex equivalence. A name collision or equivalent is surfaced for review. The default display name includes source-guide provenance; the preview also carries the source ID. There is no durable link back to the guide, so updates will not overwrite the local copy. A different display name is allowed.

The later editor should display the preview and require a deliberate target-scale score (or explicitly leave the format unscored), save it under a fresh UUID through custom-format creation/import, and assign it through the profile store. The current implementation is an export/preview, not a custom-format CRUD endpoint. Do not create a target guide row, copy scores across scales, or use it as an implicit fallback when a wizard answer is missing. No whole-profile conversion or guide-switch migration is implemented. A user can also simply reuse an equivalent existing format.

## Policy and boundaries

- Select pinned known templates/roles by stable upstream identity or verified rename lineage; refuse ambiguous or unsupported matches and locally changed match conditions that no longer mean the requested preference. TRaSH anime templates remain anime templates even if 4K is selected. Dictionarry's generic templates are used for anime where no dedicated template exists; the answer-specific anime roles are then applied.
- Resolution is an explicit ceiling and source preference filters the quality groups. Upgrades use the best allowed cutoff when requested. The accepted template's quality-size set, or the selected guide's app/library default, is retained; no new bitrate limits or guessed size conversion are introduced.
- HDR/DV, dual audio, and codec scoring use the selected guide's actual definitions. Incoming AV1 and identified DV without HDR fallback receive blocking scores below the profile minimum even if every currently configured positive bonus matches. Existing AV1 files use M5.6 codec retention, including genuine quality upgrades. A later accepted guide update may change the positive-score bound; re-run the preview instead of assuming a fixed score always protects against every future guide version.
- Guide patterns apply to release-name evidence; actual HDR fallback, audio tracks, subtitles, Direct Play and codec recognition require the later media-probing work. For example, TRaSH's DV-without-fallback detection has its own WEB/source scope and does not prove actual stream compatibility. Dictionarry's resolution-specific HEVC/H264 formats are not universal codec preferences. General HEVC/H264, fansub and raw roles absent or unverified in the chosen guide are reported rather than approximated. The local conversion feature can help a user supply missing formats deliberately.
- This task does not change metadata identification/adoption, which remains a separate Claude follow-up. M5.8 owns real Sonarr/Radarr comparisons and permanent pinned fixtures.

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

The pinned tests additionally exercise four libraries × two resolutions (1080p/2160p) × three sources (WEB/Bluray/Remux) on each complete guide. They use the Frieren corpus name and controlled anime/movie release variants, actual guide formats, and the M5.6 engine to test dual audio, HDR/DV, new AV1 rejection, codec-only retention (H264/HEVC), and genuine resolution upgrades. Their drafts reproduce accepted template/group expansion with deterministic test UUIDs; the separate database test exercises the real Draft/Refresh/Create/Replace path. Controlled decision variants do not test actual media streams.

## Verification

The working tree is based on `bb41e08`; these are uncommitted changes, not a tested commit SHA. Results for the final working tree are recorded below.

| Check | Result |
|---|---|
| `go test -race -count=1 -p 1 ./...` | Passed all 29 test-bearing packages, without PostgreSQL or pinned-guide environment variables. The earlier concurrent run failed in untouched Dictionarry heap-limit, compound AV1 decision and language corpus tests; all three passed on the serial rerun. Resource contention is suspected, not independently proven. |
| `go test -race -count=1 -v ./internal/profile/recommend` with pinned guide paths | Passed: 27 top-level tests, 0 failed, 1 skipped (the PostgreSQL-backed test); 23.943s. Both complete guide fixtures and their 48 library/resolution/source combinations passed. All five conversion tests passed. |
| `go vet ./...` | Passed. |
| `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...` | Passed (with a writable `XDG_CACHE_HOME`). |
| `gofmt -l internal/profile/recommend`, `git diff --check` | Clean. |
| PostgreSQL 18 integration (Ian, 2026-12-28) | Passed with a disposable PostgreSQL 18 container, `TEST_DATABASE_URL` set and `-race -count=1 -p 1`: recommend 1.822s, guidesync 14.314s, decision 13.210s, guide 5.671s. This is the user-reported terminal result, including the database-backed recommendation test. |
| PostgreSQL 15 / full database-backed suite | Not yet run for M5.7; verify through CI. The earlier local full-suite run had no database connection. |
| Vulnerability scan, container build, CI | Not run here; require the PR/CI pipeline. |
| Real Sonarr/Radarr parity | Not run; M5.8. |

Local reproduction (with PostgreSQL 18 or 15 via a disposable container, or an isolated test database):

```bash
# Supply TEST_DATABASE_URL for an isolated test database first.
go test -race -count=1 -p 1 ./internal/profile/recommend ./internal/profile/guidesync ./internal/decision ./internal/guide
```

Pinned full-guide tests run offline with the same checkouts used for M5.3 and M5.4:

```bash
CURATOR_TRASH_FIXTURE=/path/to/trash-b839273 \
CURATOR_DICTIONARRY_SCHEMA=/path/to/schema-e1c2bd7 \
CURATOR_DICTIONARRY_DATABASE=/path/to/database-7f8638a \
  go test -race -count=1 -v ./internal/profile/recommend
```

TRaSH `b839273` (477 formats, 62 templates), Dictionarry database `7f8638abd4fc34e7b97f5269d939d7702011e154` (22 templates) and schema `e1c2bd73d7003f254ad135eeefbbed7b47f095b1`. The two pinned tests skip with an explicit reason if these paths are not provided. In the full ordinary suite they were skipped; the separately configured pinned run exercises them.

Final tested recommendation source manifest SHA-256 (sorted `sha256sum internal/profile/recommend/*.go` output): `d0fb9ee6f694044099ff0428404bc2f409c6ff5aadc72bb6a265d17185eb65a5`. This identifies the package source at verification, not a Git commit.
