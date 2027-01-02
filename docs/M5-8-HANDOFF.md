# M5.8 — Compatibility and regression testing (in progress)

Owner: Codex. Branch `m5-5-8-codex` from merged main
`93b77d95daa6fdb0d9366abd303e92843c2fdf08` (PRs #25 and #26).
Claude confirmed all five prior CI jobs passed on main. M5.7's handoff now
records the final independent test results. Nothing in this task is committed,
pushed or merged yet; the unrelated `tools/Curator_Task_Dispatcher.html` is untouched.

## Implemented

- Three compact pinned source guide archives with manifest SHA-256s and exact
  upstream revisions, plus attribution. See `testdata/compat/README.md`.
- Per-item importer regression fingerprints including conditions, scores,
  templates, groups, conflicts, sizes and omitted items. There are 1,173
  item/revision/problem entries. These are **Curator-generated fingerprints**,
  not expected real-app behavior.
- Actual-app plan: 4,114 distinct app/name pairs, including every applicable
  full release-name parser/quality/language case and all 1,734 Dictionarry
  test-release rows (deduplicated by app and name). The projection is checked
  against the replayed database. Sonarr: 1,991 names × 477 formats. Radarr:
  2,123 names × 491 formats. These are the planned maximum pairs; the observed match comparisons
  exclude names that either parser refused (see actual capture below). Helper/path/provider-ID/fixed-date/skip cases remain
  covered by their original tests (explicit exclusion totals in the plan).
- Real capture uses only newly created labeled containers, random loopback
  ports, immutable resolved image IDs, actual specification schemas and
  post-create format readback. It exports neither host media nor host Arr
  settings. Versions and digests are captured; failures do not create a partial
  baseline. Each candidate is written to a new filename.
- Exact upstream versus Curator comparison; any new or changed discrepancy
  or stale reviewed exception fails. The comparison uses Curator's active
  disc fixes; the existing original/fixed focused tests are retained.
- CI runs the existing pinned-guide checks without manual downloads. The
  saved-oracle gate now has the actual first capture and exact exception ledger.
  The scheduled candidate refresh runs weekly, retains actual candidate
  and differences as an artifact, and never commits or approves exceptions.

## Actual upstream capture and review

Ian ran the isolated Docker capture on 2026-12-28. Both applications imported
and read back every planned format, then returned a result for every planned
name. The initial `cat: /config/config.xml: No such file or directory` was a
startup retry before each app wrote its config, not a failed capture.

| App | Actual version | Formats | Names | API parsed | Both parsed after fix | Exact remaining parse differences | Exact remaining format differences |
|---|---|---:|---:|---:|---:|---:|---:|
| Sonarr | 5.0.0.3190 | 477 | 1,991 | 1,989 | 1,933 | 58 | 70 |
| Radarr | 7.2.0.11156 | 491 | 2,123 | 1,815 | 1,814 | 18 | 35 |
| Total | | 968 | 4,114 | 3,804 | 3,747 | 76 | 105 |

- Actual capture time: `2026-12-28T20:35:28.732869Z`.
- Sonarr resolved image/repository digest (as recorded):
  `sha256:32c580d56da3fd982399f559d265301c72829fabddddf43e9403ae13a72772c1`.
- Radarr resolved image/repository digest (as recorded):
  `sha256:bcc17c8298fa5ee98407a9ac65af40bdf434417f04081c85ebfa7a71cb7aaaca`.
- Capture file SHA-256:
  `825b98ff07cebbf7d71d7d7460ebae48c7fdc4e4e45754fba9beb7a19b5b2f5a`.
- Comparison plan digest:
  `81a8ee4ead10036f0ea35051ceafb35b45805d88a80c267bb7ea5fb88d466ba5`.
- 1,992,100 planned name/format pairs; 1,812,715 actual comparable format
  outcomes on names both parsed. Do not count a refused parse as hundreds
  of matching format outcomes. The API can return Sonarr's season-title
  fallback even when normal episode parsing fails; this is not evidence of
  usable identity or safe acquisition.

Initial comparison: 182 differences across 138 distinct app/name pairs.
Review identified one genuine parser gap: the explicit bilingual
`Title(Сезон 1) / Title(Season 1)` season-only layout. The regression failed
before changing the parser. A narrow pattern requires both numbers to agree,
preserves native and Latin titles, and does not infer an individual episode.
The conflicting-number regression verifies the refusal. The recapture was
not needed because neither the corpus inputs nor the exported format
definitions changed. The unchanged captured oracle now has one fewer
difference, and no new differences.

The remaining 181 differences across 137 app/name pairs (128 Sonarr
differences, 53 Radarr differences) are individually recorded in
`testdata/compat/allowlist.json` with exact upstream/Curator values, original
release name, source corpus row, and specific rationale. These are Codex's
reviewed exceptions, still subject to Claude's independent review.

| Category | Differences | Reason |
|---|---:|---|
| Parsed/not parsed | 76 | Safety bounds, ambiguous/missing episode evidence, malformed/obfuscated names and dates, provider tags, extended fansub parsing |
| Disc format and quality policies | 50 | 36 Dictionarry Full Disc, 9 TRaSH BR-DISK, 5 Full Disc (Quality Match) |
| Disc resolution classification consequences | 5 | Correct 2160p fansub encode rather than BR-DISK/1080p |
| Single/multi episode or season pack | 43 | Explicit multi-season, absolute episode range, native-language numbering and special corrections |
| Missing release group | 7 | Provider ID tags are excluded; real group retained |
| Total | 181 | No unapproved or stale exceptions in strict comparison |

The 45 pattern-fix exceptions were independently exercised with the actual
fix switches disabled and then enabled: each reproduces the upstream match
with fixes off and the intended non-match with fixes on. The other five
disc-quality exceptions are parser quality behavior, not format switches.
The quality and episode classification outcomes are not a comparison of
real acquisition/upgrade decisions.

## Named regression scenarios

| Scenario | Named test |
|---|---|
| Pinned importer output changes or item is missing/added | `TestPinnedGuideFingerprints` |
| Plan loses a guide, format, or app/name case | `TestCompatibilityPlanCoverage` |
| Stale plan digest, missing case or immutable image provenance | `TestBaselineRequiresExactCompleteOracle/stale-plan`, `missing-case`, `missing-image` |
| Wrong-app, unknown, duplicate or missing format IDs | `TestBaselineRequiresExactCompleteOracle/wrong-app-match`, `unknown-match`, `duplicate-match`, `missing-match-list` |
| Refused parse falsely reported as a match; fake upstream undecided | `TestBaselineRequiresExactCompleteOracle/unparsed-with-match`, `upstream-undecided` |
| Exact mismatch fails until reviewed; stale, changed, missing rationale, duplicate and wildcard exemptions refused | `TestDifferencesRequireExactReviewedValues` and named subtests |
| Bilingual attached parentheses, same season, both titles, no fabricated episode | `TestBilingualSeasonWithoutSpace` |
| Bilingual attached parentheses with conflicting season numbers must be refused | `TestBilingualSeasonWithoutSpaceConflictingNumbers` |
| All 45 captured disc-format exceptions reproduce upstream match with corrections disabled and non-match with corrections enabled | `TestCapturedDiscCorrectionsMatchOriginalWhenDisabled` (45 named app/name/format subtests) |
| Real parser and matcher distinguish AV1, HEVC and unrecognized names | `TestEvaluateRunsParserAndFormatMatcher` |
| API schema conversion preserves values, flags and implementation; wrong readback refused | `CaptureTests.test_schema_mapping_preserves_required_negate_and_values` |
| Returned numeric IDs map to stable identities, not display names | `CaptureTests.test_capture_uses_returned_ids_not_display_names` |
| Refused parse distinguished from malformed API response or missing evaluated formats | `CaptureTests.test_unparsed_is_not_a_transport_failure` |
| TRaSH's 477 formats round-trip without losing upstream fields | `TestPinnedTRaSH` |
| Independent Node SQLite replay and all Dictionarry test-release names | `TestPinnedReplayParity` |
| Real pinned guide wizard, source/HDR conflicts, dual audio, AV1 retention and DV fallback | `TestRecommendationPinnedTRaSH`, `TestRecommendationPinnedDictionarry` and named subtests |

## Test evidence at the current working tree

| Run | Observed result |
|---|---|
| `go test -race -count=1 -v ./internal/compatcheck` | Passed (39.374s; 4 top-level, 14 subtests before the additional evaluator test). Verified 1,173 fingerprints and exact plan counts. |
| `go test -race -count=1 -v -run 'TestBaseline\|TestDifferences\|TestEvaluate' ./internal/compatcheck` | Passed (1.086s; 3 top-level, 14 subtests; final strengthened digest and evaluator tests). |
| `PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/compat -p 'test_*.py'` | 3 passed, 0 failed. Mocked protocol only, not live Docker. |
| `bash scripts/compat/pinned.sh` | 4 top-level + 92 subtests passed, 0 failed/0 skipped; TRaSH 2.659s, Dictionarry 115.995s, recommend 29.297s. Independent SQLite matched 35 tables/11,201 rows; 1,678 guide names parsed, 56 refused; 414,721 evaluations, 0 undecided. The Node run did not load external Profilarr source; the later focused replay uses the pinned source. |
| `go vet ./internal/compatcheck ./cmd/curator-compat ./internal/customformat/dictionarry`, `git diff --check` | Passed. |
| Final focused Dictionarry replay, including derived corpus assertion and actual pinned Profilarr transformer | Passed (121.653s); 35 tables/11,201 rows, all 1,734 release names, 491 format and 22 profile conversions, 414,721 evaluations and 0 undecided. |
| Ian's actual Docker capture | Passed; all 4,114 names and 968 verified formats, 3m 7s. Both apps used isolated containers. |
| First compare without exceptions | Failed as intended; 182 unapproved, zero stale. |
| `go test -count=1 ./internal/parser -run TestBilingualSeasonWithoutSpace` | Before: matching-season scenario failed; conflicting-number scenario passed. After: both passed. |
| `go test -race -count=1 ./internal/parser/... ./internal/compatcheck` | Passed: parser 83.221s, language 3.842s, quality 3.838s, rx 1.404s, compatcheck 48.402s (before adding the new disc-toggle test). |
| Second compare without exceptions | Failed as intended; only 181 unapproved, zero stale; exactly one prior difference removed, none introduced. |
| `go run ./cmd/curator-compat compare testdata/compat/upstream-capture.json testdata/compat/allowlist.json` | Passed; all 181 exact deviations present and no new/stale deviations, exit 0. |
| `go test -race -count=1 -run TestCapturedDiscCorrectionsMatchOriginalWhenDisabled ./internal/compatcheck` | Passed, 20.684s, all 45 actual-capture subtests. |
| `go vet ./internal/parser/... ./internal/compatcheck ./cmd/curator-compat`, `git diff --check` | Passed. |
| Full PostgreSQL 15/18 suites, static and vulnerability checks | PostgreSQL 15: 5,281 test/subtest passes, 18 skips, 0 failures. PostgreSQL 18: 5,280 passes, 19 skips, 0 failures; the additional root-skipped permission regression passed separately as a non-root user. Staticcheck clean; host govulncheck found no vulnerabilities. Image build, refresh jobs and CI remain pending. See final verification below. |

## Remaining merge blockers / next steps

1. **Completed:** first real capture and exact comparison. Preserve the actual
   file unchanged. Do not regenerate it from Curator.
2. **Completed by Codex:** review differences, fix the bilingual season gap,
   write the exact exception ledger and rerun the strict gate. Claude must
   independently review these results before merge.
3. **Completed by Codex:** controlled actual-app title/profile/release fixture stage for
   **decision** parity, not just parse/format parity: title/episode and
   multiple-provider contradictions, quality and size, indexer flags and
   language, minimum score, upgrade/cutoff, delay, never-grab, override.
   Specifically run AV1 retention under both guides and both apps, covering
   incoming AV1 blocked, library AV1 retained against codec-only
   H.264/HEVC bonus or penalty, other group penalty still applies,
   genuinely superior quality still upgrades, and probe/name disagreement.
   Use synthetic indexer/library fixtures without downloading real media
   or touching existing instances. Document all intentional differences,
   including Curator's stricter identity evidence and AV1 protection.

4. Verify full suites on PostgreSQL 15 and 18 with race detection,
   static/vulnerability checks, image build and workflow; have Claude
   independently review the actual tested commit and all recorded
   deviations. **M5.8 and milestone 5 are not complete.**

## Controlled decision fixtures — live comparison complete

The original release-name capture is not an acquisition verdict oracle. The
new stage uses the actual pinned application versions' interactive release
search and, separately, RSS results for the delay cases. No grab endpoint is
called. No real indexer, download client, metadata account or library is
connected; the disposable app containers have no network, published port or
host mount. The fixture-only Newznab server binds to container loopback,
serves a single synthetic item and refuses all NZB/download requests.

Ian ran `DOCKER_SUDO=1 python3 scripts/compat/decision_probe.py --output
testdata/compat/decision-probe.json` on the actual pinned images. Sonarr
verified 10 table schemas and Radarr 11, in 28s. Both fresh databases were
empty of library titles, download clients, indexers, formats and root
folders. The report contains only fresh fixture schema/API resource shapes
and version provenance, not credentials or production databases. Sonarr's
profile has per-quality size limits and no direct language selection;
Radarr's profile has a language selection and quality sizes are global.

`TestPinnedDecisionMatrix` runs 114 independently named fixture cases on the
actual Curator decision engine, with distinct synthetic title identities per
case. Both guides' pinned AV1 and HD HEVC definitions are used, along with
TRaSH's real x264 rule and explicitly local H.264/group/scene fixtures where
appropriate. All four guide/app combinations use controlled scores rather
than claiming the synthetic profiles are the guides' default templates.
84 cases returned live interactive results, 8 returned live RSS results, and 22 explicitly
remain Curator-only (probe/name semantics, user Never grab, safe override,
Sonarr direct language requirement). The original pinned wizard template tests remain. Only the 92 captured cases are compared to actual upstream decisions.

Each name below is a subtest of `TestPinnedDecisionMatrix/<guide>/<app>/...`
unless explicitly limited to Sonarr:

- `wanted-missing-file`
- `disallowed-720p`
- `size-below-minimum`
- `size-above-maximum`
- `incoming-av1-below-minimum-score`
- `library-av1-ignores-codec-penalty`
- `library-av1-ignores-h264-only-bonus`
- `library-av1-ignores-hevc-only-bonus`
- `library-av1-keeps-non-codec-penalty`
- `library-av1-allows-superior-quality`
- `non-av1-codec-penalty-still-counts`
- `probed-av1-with-stale-hevc-name`
- `probed-hevc-with-stale-av1-name`
- `same-quality-no-improvement`
- `upgrades-disabled`
- `quality-cutoff-reached`
- `minimum-score-gain-not-reached`
- `score-cutoff-reached`
- `wrong-title-even-with-indexer-echoed-id`
- `matching-name-conflicting-provider-id`
- `wrong-episode-number` (Sonarr only)
- `required-english-rejects-french`
- `scene-flag-penalty`
- `delay-waits-for-young-release`
- `delay-expired-release`
- `never-grab-user-block`
- `failed-download-blocklist`
- `manual-override-of-score`
- `manual-override-refuses-wrong-title`

Additional fixture-harness regression tests:
`DecisionProbeTests.test_only_disposable_no_network_containers_are_accepted`,
`test_tar_only_reads_exact_regular_file`,
`test_get_uses_container_loopback_and_secret_stdin`,
`test_optional_route_only_ignores_not_found`;
`DecisionCaptureTests.test_release_endpoint_cannot_grab`,
`test_seed_real_pinned_schemas_and_file_links`,
`test_offered_provider_ids_require_real_readback`,
`test_blocklist_release_requires_exact_publication_date`,
`test_profile_deduplicates_grouped_qualities_and_sets_only_selected_scores`;
`TestFixtureNewznabCapsAndEmptyFeed`,
`TestFixtureNewznabPreservesWrongTitleIdentityAndAttributes`,
`TestFixtureNewznabNeverServesDownloadsOrAcceptsWrites`.

| New check | Actual result |
|---|---|
| Schema probe against real containers | Both pinned versions succeeded; 21 table schemas total, 28s |
| Curator matrix, race detector, unique target names and shared size limits | 114/114 pass, 22.825s; strengthened acquisition/retention score assertions also pass (24.904s) |
| Python capture/probe/seed tests | 12/12 pass, 0 failures after adding readback and publication-date tests; seed tests use real captured SQL schema in an isolated in-memory SQLite database |
| Go fixture server tests with race detector | Pass, 1.008s |
| Live four-case smoke capture | Both applications verified two profiles and targets; all four actual search resources returned, 57s. Both approved the missing-file release and the codec-penalty-only AV1 replacement. Curator deliberately retains the latter. |
| First full upstream decision capture | 92 returned, 4m 31s; 24 verdict differences (four are invalid blocklist seed/offer timestamp comparisons), no score or selected-format differences. Preserved for audit, not accepted by the strengthened oracle. |
| Corrected full upstream decision capture | 92 returned, 4m 34s; 20 intentional verdict differences, no release-score or selected-format differences. Strict gate with the 20 reviewed exact exceptions passes. |

First live smoke command (four cases only, intentionally **not** a complete
oracle):

```bash
DOCKER_SUDO=1 python3 scripts/compat/decision_capture.py --smoke --output testdata/compat/decision-smoke.json
```

The smoke capture succeeded on the live pinned apps. The capture uses the
fresh database only to seed synthetic metadata/file associations after API
profile creation, checks the schema against the probe, verifies the API
profile and library/file readback and requires the local indexer to have
actually served the candidate before recording a result. A release filtered
out before a verdict is separately recorded as not returned, not assumed to
be a rejection.

### Full real decision capture and exact ledger

Ian ran the full capture twice on 2026-12-28. The first captured all 92 cases
at `2026-12-28T21:30:17.768426Z` (4m 31s), but the four failed-download
fixtures were incorrectly seeded with a 2024 publication time while the
offered release had a current date. Arr's Usenet blocklist matching relies
on the publication time. Do not approve those four differences or interpret
them as proof that Curator's blocklist is stricter. The first file is
preserved as `testdata/compat/decision-capture-initial.json` (SHA-256
`ea3978443eeae77d6f850a9f45f0136c2c2edaebcc9c478ad21c25de2380a994`).
It is rejected by the strengthened oracle.

The corrected capture (4m 34s) returned every planned case, read back the
actual IDs in the eight identity cases and verified the four failed download
entries against the API. The publication timestamp, mapped title, indexer
and Usenet protocol match the offered release; all four applications/guide
combinations now return "Release is blocklisted". The new harness tests
reject mismatched dates, identities, indexers and protocols. These are
fixture corrections only, not changes to Curator's decision engine.

- Corrected capture time: `2026-12-28T21:47:37.289175Z`.
- Decision plan SHA-256: `66ab393d9a20efb5e5b74c15dc1ceb7993b81b886748070ba825bf25efebf1c8`.
- Corrected capture SHA-256: `30713c92dd13ff252ffec37f50e269dfaf61ba54d27cad949f24653482175860`.
- Exact ledger SHA-256: `96a791ec99182a6647109efd603140c0f3879ede5ad12b3903f9d4bda7b39813`.
- Exact pinned Sonarr/Radarr versions and image IDs are unchanged from
  the parser capture above. The corrected file is now
  `testdata/compat/decision-capture.json`, renamed without editing bytes.
  The initial and smoke files are not complete valid decision oracles.

| Guide/app | Interactive returned | RSS returned | Matching normalized admission verdicts | Intentional differences | Release-score / selected-format differences |
|---|---:|---:|---:|---:|---:|
| TRaSH/Sonarr | 21 | 2 | 18 | 5 | 0 / 0 |
| TRaSH/Radarr | 21 | 2 | 18 | 5 | 0 / 0 |
| Dictionarry/Sonarr | 21 | 2 | 18 | 5 | 0 / 0 |
| Dictionarry/Radarr | 21 | 2 | 18 | 5 | 0 / 0 |
| Total | 84 | 8 | 72 | 20 | 0 / 0 |

The five cases below differ in all four guide/app combinations. Each has
its own exact entry in `testdata/compat/decision-allowlist.json` (no
wildcard). The live upstream result is approved in all 20 cases.

| Named scenario | Count | Actual Curator verdict | Reviewed rationale |
|---|---:|---|---|
| library-av1-ignores-codec-penalty | 4 | not_needed | Keep equal-quality existing AV1; the -10000 acquisition codec score does not drive replacement. |
| library-av1-ignores-h264-only-bonus | 4 | not_needed | Credit the +100 H.264-only preference to existing AV1 for retention comparison. |
| library-av1-ignores-hevc-only-bonus | 4 | not_needed | Credit the +100 HEVC-only preference to existing AV1 for retention comparison. |
| wrong-title-even-with-indexer-echoed-id | 4 | rejected | Matching TVDB/TMDB ID supplied only by the indexer cannot override a contradictory release name. |
| matching-name-conflicting-provider-id | 4 | rejected | Matching name does not override a conflicting returned IMDb ID. |

This is an admission comparison, not a claim of identical internal verdict
taxonomy. Curator's not_needed and rejection normalize to rejected against
Arr's approval flags; actual raw rejection reasons in the capture remain
available. 22 Curator-only cases have no external oracle; an actual grab,
download, import, and equivalent upstream media-probe semantics remain
outside these controlled search fixtures.

Strict comparison commands:

```bash
go run ./cmd/curator-compat compare testdata/compat/upstream-capture.json testdata/compat/allowlist.json
go run ./cmd/curator-compat compare-decisions testdata/compat/decision-capture.json testdata/compat/decision-allowlist.json
DOCKER_SUDO=1 python3 scripts/compat/decision_capture.py --output /tmp/curator-decision-candidate.json
go run ./cmd/curator-compat compare-decisions /tmp/curator-decision-candidate.json testdata/compat/decision-allowlist.json
```

The corrected comparison without a ledger failed as intended with exactly
20 unapproved differences, 0 stale exceptions. With the exact reviewed
ledger it passed (exit 0). The gate checks plan hash, exact image provenance,
case coverage, indexer-served evidence, required verdict flags, size,
selected format IDs, returned identity values and blocklist evidence. It
refuses unverified or filtered identity/blocklist offers.

`TestDecisionCaptureRejectsSmokeAndIncompleteEvidence` uses the genuine
four-case smoke report as an in-memory test projection and verifies
malformed evidence and filtered results. `TestDecisionOracleRequiresIdentityAndBlocklistReadback`
checks unverified, missing or wrong offered provider IDs and blocklist
readback, including a different publication date, mapped title, indexer,
or protocol. Both passed with race detection (19.922s). CI checks both
saved actual-app oracles. The scheduled refresh also reruns decisions on
the reviewed immutable images; a moving-tag parser candidate is separate.
A new upstream version requires schema probe and capture review, not
automatic approval or substitution.

### Final local checks and importer fuzzing

The M5 acceptance criteria require both importers to be fuzz-tested. The
new `FuzzTRaSHGuideDocuments` mutates complete guide document kinds while
holding other fixture documents valid; `FuzzDictionarryGuideOperations`
mutates complete SQL operations against the real pinned PCD schema in
fresh bounded in-memory SQLite databases. Both assert that a failed
import returns no partial revision and that a successful snapshot validates.
The existing `FuzzArrJSON` exercises the shared Arr format codec. PR CI runs
10-second bounded fuzz runs for all three in addition to their seed cases.

| Test or check | Observed result |
|---|---|
| `go test -race -count=1 ./internal/compatcheck ./cmd/curator-compat-indexer ./internal/customformat/trash ./internal/customformat/dictionarry` | All four packages passed: 111.705s, 1.018s, 1.564s, 10.696s respectively. |
| `TestDecisionCaptureRejectsSmokeAndIncompleteEvidence/initial-capture-without-readback-is-not-an-oracle` and `corrected-live-oracle-and-exact-reviewed-ledger` | Final targeted race-enabled run passed (32.796s), including both new named subtests. |
| `FuzzTRaSHGuideDocuments`, 30s, 2 workers | Passed; 46,163 reported executions, 1 new interesting input, no failure (31.022s). Initial 15s run also passed. |
| `FuzzDictionarryGuideOperations`, 30s, 2 workers | Passed; 616 reported executions, 1 new interesting input, no failure (31.226s). Initial 15s run also passed. |
| `FuzzArrJSON`, 15s, 1 worker | Passed; 133,520 reported executions, 10 new interesting inputs, no failure (16.021s). |
| Python capture/probe tests | 12 passed, 0 failed. |
| Design tools | 13 passed, 0 failed; both generated-screen checks passed. |
| gofmt, go vet, go mod tidy -diff, git diff --check | Clean. |
| staticcheck 2026.2.2 | Passed after redirecting the sandbox cache and lowercasing one diagnostic flagged by ST1005; no behavior changed. |
| govulncheck v1.11.0 | Ian ran on the host: **No vulnerabilities found.** The agent cache had been read-only and could not fetch the scanner. |

Fuzz runs are bounded samples, not exhaustive proof. The sandbox could not
access the Docker daemon (permission denied), so Ian ran the database
verification on the host.

### Final PostgreSQL and vulnerability verification

2026-12-28: the first full host run used
`CI=1 TEST_DATABASE_URL=... go test -race -count=1 -p 1 -json ./...`
against a newly created, labeled PostgreSQL 15 container on a random
loopback port. The image pull resolved
`sha256:5d4ebd8c2a83b1322d09de54bbc5cf9aa452dad0437209204f6410603599b538`.
The raw Go JSON log was independently read from
`/tmp/curator-m58-verify.PAiN07/pg-15.json`, SHA-256
`2d6d6d955f3f808819fca17a07e61534e0fdeff9186626bfec13470b65446936`.
First/last test event: 16:12:24–16:20:48 CST, about 8m 23s.
The shell's 18m 54s includes image acquisition, compilation, sudo timeouts
and the vulnerability scan; it is not the test duration.

| Check | PostgreSQL 15 | PostgreSQL 18 |
|---|---:|---:|
| Top-level passes | 725 | 724 (inferred from identical skips plus the additional top-level root skip) |
| Subtest passes | 4,556 | 4,556 (inferred) |
| Total test/subtest passes | 5,281 | 5,280 |
| Test/subtest failures | 0 | 0 |
| Test/subtest skips | 18 | 19 |
| Package passes | 31 | 31 |
| Packages with no tests | 2 | 2 |

The 18 skips are from the log, not inferred from a previous milestone:

| Package / named test | Reason |
|---|---|
| dictionarry / TestFetchPinnedCorpus, TestPinnedReplayParity, TestPinnedDictionarry | External pinned schema/database paths not configured in this run; focused pinned replay/real transformer exercised separately as documented above. |
| dictionarry / TestPinnedSchemaSmoke | External pinned schema path not configured. |
| trash / TestPinnedTRaSH | External pinned TRaSH checkout not configured; pinned archive and focused checks exercised separately. |
| profile/recommend / TestRecommendationPinnedTRaSH, TestRecommendationPinnedDictionarry | External fixture paths not configured; both explicitly exercised by pinned suite above. |
| profile/guidesync / TestRealGuides | Optional live snapshot paths not configured. |
| jobs / TestCrashHelper | Helper subprocess only. |
| metadata/anilist and metadata/animelists / TestLive | Live provider toggle not enabled. |
| metadata/tmdb and metadata/tvdb / TestLive | Live API keys not supplied. |
| parser / TestEpisodeCorpus/anime/084_Moozzi2_Bocchi_the_Rock | Existing explicit skip: season pack plus specials not correctly identified by either parser. |
| parser and parser/language / language.json/260_The_Danish_Movie_2015 (two tests) | Existing explicit skip: language appears inside title, upstream corpus uses title substitution. |
| parser and parser/language / language.json/262_Movie.Title.2010.720p.BluRay.x264.-[YTS.LT] (two tests) | Existing explicit skip: language-like text appears in group, upstream corpus substitutes group. |

No database tests skipped for a missing connection. PostgreSQL 15
finished successfully, but the sudo ticket expired during cleanup and
the shell aborted before PostgreSQL 18 began; the test container may
remain running. Only an identified disposable test container should
be stopped. The original test log remains available. Ian then ran
`go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...` on the host:
**No vulnerabilities found.**

2026-12-28: Ian reran the full race-enabled suite on an isolated
PostgreSQL 18 container from a root shell, after the sudo timeout on the
first script. His terminal reported 5,280 passed, 0 failed, 19 skipped
and successful cleanup. The raw log is at
`/tmp/curator-m58-pg18.LaVn76/pg-18.json` but its parent directory is
root-owned and not readable by the agent; the PG18 totals are from the
user's terminal transcript, not an independently parsed log. The one
additional skip is
`internal/library/TestSourceChangeUnwritableFolderChangesNothing`:
the test explicitly skips when effective UID is zero because root can
bypass the folder write permissions being tested. It passed in the
non-root PostgreSQL 15 run. No other skip changed from the PostgreSQL 15
transcript.

Ian then exercised that exact regression as a non-root user against a
fresh isolated PostgreSQL 18 container:
`go test -race -count=1 -v -run "^TestSourceChangeUnwritableFolderChangesNothing$" ./internal/library`.
The terminal reported PASS (test 0.32s, package 1.403s). Thus the one
additional root-only skip has been covered separately. The full PG18
run's recorded totals remain 5,280 passes and 19 skips; including the
separate named test, all 5,281 scenarios that passed on PG15 have now
passed on PG18 as well. Eighteen other skips remain as documented above.

Both full database suites passed, including the separately verified
non-root PostgreSQL 18 permission scenario. Image build, CI, scheduled refresh execution and Claude's independent
review remain pending. The prior M5.7/M4 CI does not constitute fresh
M5.8 verification.
