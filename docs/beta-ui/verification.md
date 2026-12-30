# Beta review and verification

## Revisions

All SHA values except the base are **local Git tree objects** made with an isolated index. These results predate PR submission. Test archives and logs are under `/mnt/tank/claude-vms/scratch/curator-m58`.

| Revision | Contents |
| --- | --- |
| `0d3b83be773ddcc9760c7c45784e64d4de2edc2c` | Fetched main at the start |
| `f07bb41f3e03550c972662de8a22d95940de2652` | Claude's inventory changes with bounded diagnostics |
| `f4a4f1278bdf45608889c610529388f23b5fcd30` | Claude's NZBGet and Weaver review candidate |
| `8cf172d48583a66552a3ba535cfc1b3fe66de25f` | Frontend, service APIs, picker, metadata, integrations and tests |
| `2571ec3a9d184512795b8ee485fab063ef2cac43` | Combined race suite and service tests, including the 00023–00025 sequence |
| `0fbe00837ba15c3a8e846ec4642371167c697063` | UI follow-up including typed file validation, axe checks and real Weaver fixture |
| `8f6d4b286893d4f5f73ba17aa162a7a1e6e25a4b` | Combined UI retest with the same Go and SQL files as 2571ec3. Only browse.js and browser tests changed |
| `74ceb9347d7401b823aeba414f916e635fe59f60` | Claude’s revised NZBGet adapter. Concurrent submission and uncertain failure handling reviewed |
| `7666cac6f48ab829bd9ee70d4c07e79ac5bb7efb` | Review fixes for request transactions, season monitoring, atomic job enqueue, numeric Kodi replies and preference autosave |
| `aba8b609cfc0ef853cc5bb6f08a816867bded650` | Combined full race run after those fixes and Claude’s NZBGet changes |
| `7e3048c52537d97149a1daad888779d4db471e69` | Follow-up for destination isolation, errors, Compose and real Jellyfin membership |
| `69107b696695542c3929057a8ad52aae7d99e5aa` | Combined review retest with the same guide code as aba8b609 |
| `21ab6ce7c8ed38ee44d85e05880b224f4df48c23` | UI-only follow-up with probe display and Weaver persistence tests |
| `ac70895ffb1d2e8b4acb7e4f774b0bb6be34246d` | Combined browser verification of that follow-up. Go and SQL unchanged from 69107b6 |

The handoff documents and captures are separate from the test trees. Local tree IDs are not durable remote references. Recheck the final PR commits after review.

## Runbook

Use the repository Go toolchain, a writable scratch directory, installed Playwright Chromium and isolated, disposable databases. Never run the test fixture SQL against a shared database. The release runs used the local pinned guide snapshots, parity fixtures, reference profiles, Dictionarry schema and TRaSH guide checkout.

```bash
export CURATOR_PARITY_DIR=/mnt/tank/claude-vms/scratch/curator-m58
export TMPDIR=$CURATOR_PARITY_DIR GOTMPDIR=$CURATOR_PARITY_DIR
export CURATOR_REFERENCE_PROFILES=$CURATOR_PARITY_DIR
export CURATOR_TRASH_FIXTURE=$(echo "$TMPDIR"/Guides-*)
export CURATOR_DICTIONARRY_SCHEMA=$(echo "$TMPDIR"/schema-*)
export CURATOR_DICTIONARRY_DATABASE=$(echo "$TMPDIR"/database-*)
export CURATOR_TRASH_SNAPSHOT=$TMPDIR/rc-trash.json
export CURATOR_DICTIONARRY_SNAPSHOT=$TMPDIR/rc-dictionarry.json
# Run once with v=15 and once with v=18, each in a separate shell.
set -eu
cid=$(docker --context default run --rm -d --label curator-test=1 -p 127.0.0.1::5432 -e POSTGRES_PASSWORD=test postgres:$v-trixie)
trap 'docker --context default stop "$cid"' EXIT
until docker --context default exec "$cid" pg_isready -h 127.0.0.1 -U postgres; do sleep 1; done
export TEST_DATABASE_URL="postgres://postgres:test@$(docker --context default port "$cid" 5432)/postgres?sslmode=disable"
go test -race -timeout=20m -count=1 -p 3 -json ./... > "$CURATOR_PARITY_DIR/beta-release-pg$v.log"
```

```bash
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...
go test -race -count=1 ./web
for f in web/dist/*.js web/tests/*.cjs; do node --check "$f"; done
for f in web/tests/*.sh; do bash -n "$f"; done
bash web/tests/mounts.sh
bash web/tests/jellyfin.sh
bash web/tests/bazarr.sh
export NODE_PATH=$GOTMPDIR/axe-check/node_modules:/home/ian/.npm/_npx/2ca69c37ec51ffae/node_modules
export CURATOR_AXE=1 CURATOR_SHOTS=$GOTMPDIR/axe-shots CURATOR_TEST_UI_NZB=1
bash web/tests/beta.sh
```

The Jellyfin membership test requires ffmpeg for the synthetic videos. The last flag requires the combined client backend. Omit it for the UI-only checkout. Playwright and axe-core 4.10.3 are external test dependencies. The browser script uses loopback port 5598 and creates its own PostgreSQL 18 instance. The bind test runs without root and uses two bind mounts of one directory. The service scripts start their own test containers and stop them on exit.

## Coverage and limitations

- On 2571ec3, vet, Staticcheck, bind tests, Jellyfin connection and targeted POST, Bazarr 2.8.0 client parsing, Seerr 3.5.2 client reads and additions and Chromium with NZBGet passed. No hosted webhooks, live provider keys or production media were used.
- On 8f6d4b2, the web race suite, vet, Staticcheck, JS and shell syntax and Chromium with NZBGet 26.3 and Weaver 0.18.1 passed. The browser checks administrator setup, settings filtering, Tab and Enter, Escape, date preferences, mount browsing, typed file validation, fallback poster, artwork selection, stored credits and episode synopsis, connection lifecycle and API-key issuance, use and revocation.
- The screenshots cover 1440 × 960, 800 × 1024 and 390 × 844. No page or dialog overflow was detected. Axe reported zero violations on Settings, General, picker, movie and episodes at each width using wcag2a, wcag2aa, wcag21a and wcag21aa. Manual import and naming contract interception starts only after live checks and uses no file operations.
- Focused regressions include TestBrowseConfined, TestBrowseNeverListsConfig, TestBrowseConfigAliasAndExecuteOnlyParent, TestBrowseBindMounts, TestPickerAndSettingsRequireLogin, TestDisplaySettingsRoundTrip, TestPresentationRejectsConflictsAndHonorsSelectedSource, TestDisplayCreditsAndRating, TestServiceAccessScopeRotateRevoke, TestQueryKeyRestrictedAndRemovedBeforeAudit, TestRequestManagerOnlyAddsByVerifiedID, TestTargetedRefreshOnly, TestConnectionEncryptionAndDisabledJob, TestRejectRedirectAndHideCredentials, TestImportWebhookUsesExactRecordedDownload and TestCollectionRequiresVerifiedIDsPathAndApproval.
- Earlier f6b78401281a846f9b796a6441903b568ba4ce84 plus f07bb41 ran 5,652 passing and 15 skipped on each PostgreSQL version. Earlier Staticcheck runs flagged ST1005 and ST1013, fixed and rerun. The first client-enabled parallel race run on 10a0de7 was terminated with signal 15 during importer tests. Its containers were stopped. Independent replacement runs use 2571ec3.

## Review corrections

Both 2571ec3 suites finished with 5,782 passing, 17 skipped and zero failures per PostgreSQL version. Their passing results predate the independent review. New regressions cover rollback and retry, including TestRequestAtomicAndTracksSelectedSeasonOnRefresh, the expanded TestImportWebhookUsesExactRecordedDownload, TestNotificationSkipsUnmappedAndMissingVideo and TestCollectionRejectsDuplicateOnLaterPage.

The first real collection fixture had missing TMDB IDs and correctly failed closed. After explicit fixture identification, the server ignored the provider filter. Replacing the filter with paginated verification fixed the second failure. The test checks that both the previous member and the selected new member remain.

A malformed generated shell command for the last rerun stopped before starting the loop. The corrected review runs use the same race commands above with `-skip '^TestRealGuides$'` and output prefix `beta-review-pg`. The full runs use prefix `beta-rc-pg`. The full run on aba8b609 passed 5,786 tests, with 17 skipped and zero failed on each database version, including TestRealGuides and TestNzbgetSameReleaseAtOnceIsSentOnce in the passes. The review retest on 69107b6 passed 5,787 tests, with 17 skipped and zero failed on each database version. The explicit exclusion is additional to those skips. The guide suite is exercised in the full run, with no changes in that package between these snapshots.

## Additional device and filesystem checks

The 69107b6 combined candidate passed the browser, axe, mount, Jellyfin, Bazarr and Seerr checks, vet and Staticcheck. The newer ac70895 capture run also passed Chromium, axe, the web race suite, vet and Staticcheck. The captures come from ac70895. The browser saved a Weaver client, read back its mapping, category, import method and priority, verified key isolation and tested the saved connection. A browser fixture exercised probe rendering and stale result suppression. The storage and probe endpoint integration has not run. Both NZBGet and Weaver were fresh real containers. The browser did not submit any downloads. The newer Go adapter and its migration match 74ceb934. Claude separately reported live download tests. These were not repeated here.

The full database runs skip the opt-in bind-mount, Jellyfin and live NZBGet tests, a crash helper, an invalid UTF-8 case, four live metadata tests (AniList, anime lists, TMDB, TVDB), one anime parser fixture and two language fixtures in each of two parser suites, and three transfer mount or group cases. The bind and Jellyfin tests ran separately above. The transfer cases also passed separately with the race detector on 8f6d4b2 in a non-root disposable environment.

```bash
base=$(mktemp -d "$TMPDIR/transfer.XXXX")
go test -race -c -o "$base/check" ./internal/transfer
docker --context default run --rm --label curator-test=1 --network none \
  --tmpfs /other:mode=1777 --tmpfs /tiny:size=1m,mode=1777 --tmpfs /share:mode=0770,gid=1500 \
  -e CURATOR_TEST_SHARED_FILE=/share/source -e CURATOR_TEST_OTHER_MOUNT=/other \
  -e CURATOR_TEST_SMALL_MOUNT=/tiny -v "$base/check:/check:ro" postgres:18-trixie sh -ec '
    printf sample >/share/source
    chown 1001:1500 /share/source
    chmod 0640 /share/source
    exec setpriv --reuid 1000 --regid 1500 --clear-groups /check -test.run "^Test(DifferentMount|FullMount|SharedGroup)$" -test.v'
```

## Historical patch packaging

Six sequential patches are available locally in `/mnt/tank/claude-vms/scratch/curator-m58/review-series.v5wT`. They are based on 0d3b83b. Apply only in a clean, separate checkout. Do not apply on top of the already modified worktree. The integration branch must include Claude’s 00023 first and 00025 after 00024. Resolve any overlapping routes, importer and migration UI edits there.

| Order | Local tree | Package |
| --- | --- | --- |
| 1 | `8a52445125984e5db287e0ac8b10100e21f8e122` | Settings, picker and local client path controls |
| 2 | `91e22a812c9c23dd56d899789ea5712c3c59f98d` | Service access, requests, monitoring and migration 00024 |
| 3 | `230be35453457fcbfe916c1b895a91d8bd1b5de6` | Connections, notifications, provider data and import transaction |
| 4 | `5385664d463fd23d9c980ba5e876e9ecefabb6fb` | Title details and artwork |
| 5 | `7e3048c52537d97149a1daad888779d4db471e69` | Gated naming and manual import clients and combined browser tests |
| 6 | `21ab6ce7c8ed38ee44d85e05880b224f4df48c23` | Optional probe presentation and Weaver persistence coverage |

The first five trees passed `go test -run '^$' ./cmd/curator ./internal/server ./web` and JS syntax checks. Replaying all six patches using `git apply --check` and `git apply` reproduced the final tree exactly. Include these handoff files with the documentation review. The patches are local review material only. Rerun combined checks on the actual PR heads.

Claude reviewed the picker and 8cf172d, then rechecked the server delta on 7666cac6. The review identified an import blockage when credentials cannot be read. Claude confirmed his regression passes on 7e3048c and reported no further blockers after reading the UI and server changes and running connections, server and search with the race detector on PostgreSQL 18. The UI-only 21ab6ce follow-up was sent for separate review. Codex reviewed the inventory tree and the NZBGet tree, including overlapping download folders, failure classification and concurrent append behavior. The later PRs supersede these patches.

## Integration run on December 30, 2026

Use the PR branches for review. Do not apply the historical patches. Settings and browsing (#81, b2894c550ad63b3c83996346692d2dbd1ea004eb) merged at d54e8a7fda3be6ecf61b5dd7938d91c6d51ac384. The remaining service and UI packages require independent clearance from Claude and Graphify. Migration order is #82 (00024), #84 (00025), then #85 (00026).

The disposable integration tree eafe0ed9e797e94f22c8978eb0cfd11f5ca96bfc used these exact inputs.

| PR | Revision |
| --- | --- |
| #82 | 33a775db8585cafff324992a5faa34f2dd6a8656 |
| #83 | 97dcfeb81b816d45133771b8ab66917ce2145dfa |
| #84 | f15468463eada67c2a4af6059714dd982d225631 |
| #85 | c5297e004e28f7e91e879c282574dc5305520acf |

Combined #83 and #84 using git merge-tree and applied the #85 diff from d54e8a7 with a separate index. In internal/library/browse.go retain both the parsed quality and the probe fields in FileSummary and the SELECT. This test tree is local. It does not claim these PRs have merged.

- Used the fixture environment above and separate disposable databases. Ran `go test -race -timeout=20m -count=1 -p 3 -json ./...` including TestRealGuides. Both PostgreSQL 15 and 18 recorded 5,832 passed, 20 skipped and zero failed tests including subtests. Local logs are all-prs-final-pg15.log and all-prs-final-pg18.log under the scratch directory. Skips include optional external fixtures, helper processes, filesystem and parser cases.
- Passed `CURATOR_TEST_UI_NZB=1 CURATOR_AXE=1 bash web/tests/beta.sh`, `bash web/tests/mounts.sh`, `bash web/tests/jellyfin.sh`, `bash web/tests/bazarr.sh`, `go vet ./...` and `go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...`. Used actual disposable NZBGet, Weaver, Jellyfin, Bazarr and Seerr instances. These checks remain limited to the operations in those scripts.
- Later naming UI changes use a simulated contract. Test field-level errors, skipped rows across pages, the confirmation and submitted revision, all-skipped behavior and loading locks with `CURATOR_AXE=1 bash web/tests/beta.sh`. Manual import also uses a simulated contract for corrections and revision changes. Neither fixture authorizes real file changes. Verify both with the eventual backend before enabling them.
