# M5.8 compatibility fixtures

The source inputs, Curator importer fingerprints, and actual upstream results
are three separate things. Never generate an upstream oracle from Curator.

## Pinned guide source

The ZIPs contain only the source data needed by the importers, with original
relative paths and byte contents. Entries are lexically ordered, use a fixed
1980-01-01 ZIP timestamp and regular-file mode 0644; SHA-256 and full upstream
revision are in `guides/manifest.json`. The pinned TRaSH source was retained from
the M5.3 independent checks; its full commit and MIT license were resolved on
GitHub. The Dictionarry schema and database come from the clean M5.4 pinned
checkouts. Their revision IDs were verified against Git HEAD. The database's
`pcd.json` names Dictionarry Team and explicitly declares MIT; the schema and
TRaSH bundles retain their exact license files. No upstream executable or Git
metadata is bundled. The database has no separate LICENSE at that revision.

- TRaSH: `b83927339a6e098a154ef9e166270f46c38de6d2`, 628 data/manifest files + LICENSE.
- Dictionarry schema: `e1c2bd73d7003f254ad135eeefbbed7b47f095b1`, schema 1.1.0, 6 files.
- Dictionarry database: `7f8638abd4fc34e7b97f5269d939d7702011e154`, 494 files (pcd.json + SQL operations).
- `guide-releases.json` projects the 1,734 `test_releases` rows to name + app
  from the independently replayed pinned SQLite data, retaining all rows.
  `TestPinnedReplayParity` re-verifies the projection against the SQL replay.

`importer-fingerprints.json` is a map of stable item identities to SHA-256 of
each imported item, plus revisions and the sorted problem lists. It was generated
by Curator at the start of M5.8, not by the upstream applications. The
independent Node SQLite replay and existing round-trip and wizard tests provide
additional coverage. A changed digest must be reviewed as an importer change,
not automatically blessed by regenerating this file.

## Actual Sonarr/Radarr parse comparison

From the repository root:

```bash
bash scripts/compat/pinned.sh
go test -race -count=1 ./internal/compatcheck
go run ./cmd/curator-compat plan > /tmp/curator-plan.json
DOCKER_SUDO=1 python3 scripts/compat/capture.py --output /tmp/curator-upstream-candidate.json
go run ./cmd/curator-compat compare testdata/compat/upstream-capture.json testdata/compat/allowlist.json > /tmp/curator-differences.json
```

Omit `DOCKER_SUDO=1` on CI or if Docker is accessible without sudo. The capture
will pull the configured images (default LinuxServer develop tags), resolve
immutable image IDs, create new isolated containers, map random loopback ports,
load the actual API's specification schemas, verify each saved format, and
capture every release name. `--sonarr-image` and `--radarr-image` accept exact
image digest references; `--sonarr-version` and `--radarr-version` can additionally
enforce expected application versions. The runner records actual versions and
image digests and refuses to overwrite an existing capture. It does not mount
host configs or libraries or contact existing instances. Failures abort the
capture instead of treating missing API results as non-matches.

The plan includes 4,114 distinct app/name pairs (1,991 Sonarr and 2,123 Radarr)
and all 968 accepted formats (477 Sonarr, 491 Radarr). Deduplication retains
source row references. Fixed-date test rows, path and standalone helper cases,
and explicit corpus skips remain in the ordinary parser tests. An exact
plan digest binds the saved results to the corpus and exported conditions.

The report records parsed/not parsed and format matches, including the exact
upstream outcome and Curator outcome for each disagreement. A reviewed
`allowlist.json` is an array of those individual disagreements, each with an
explicit `why`. A new, changed or stale exemption fails the gate. No wildcard
format groups or counts are sufficient. The saved capture and allowlist now exist. PR CI compares them, and the weekly
refresh produces a new candidate without overwriting the checked-in baseline.
The initial capture is from Sonarr 5.0.0.3190 and Radarr 7.2.0.11156,
2026-12-28. See the [M5.8 handoff](../../docs/M5-8-HANDOFF.md) for exact
image digests, the capture checksum, test results and the 181 recorded
deviations that remain after fixing one bilingual-season parser gap. To
review a new candidate, pass its path to the compare command instead of
the saved capture; never overwrite the saved oracle without review.

**Scope:** the Arr parse endpoint has zero size, no indexer flags, no matched
library title and no existing media. It cannot prove full score/grab/upgrade
parity. Existing checked-in parser and custom-format results remain valid;
the separate controlled real-app decision stage below supplies search-verdict
evidence, not download/import integration evidence.


## Real decision comparison

`decision-probe.json` is the schema-only report from the two pinned isolated
containers. `decision-smoke.json` contains four genuine results from their
interactive release APIs; it is intentionally rejected by the full-oracle
gate. No production database, metadata connection, or NZB was used.
The development-only Newznab fixture server serves no downloads.

```bash
go run ./cmd/curator-compat decision-plan
go test -race -count=1 -run TestPinnedDecisionMatrix ./internal/compatcheck
DOCKER_SUDO=1 python3 scripts/compat/decision_capture.py --output /tmp/curator-decision-candidate.json
go run ./cmd/curator-compat compare-decisions testdata/compat/decision-capture.json testdata/compat/decision-allowlist.json
```

All 114 Curator policy cases pass. The corrected live capture returned all 92
selected search outcomes (84 interactive, 8 RSS). Twenty-two cases are explicitly
Curator-only. The strict decision gate passes with 20 individual, exact
verdict deviations: 12 existing-AV1-retention cases and eight title/provider
identity contradictions. No release-score or selected-format mismatches remain.
Curator's not-needed verdict and upstream's hard rejection both normalize
to rejected for the acquisition-admission comparison; original rejection
reasons are retained.

`decision-capture-initial.json` preserves the first 92-result run; it is
**not** a valid oracle. Four blocklist cases used different publication dates
in the seed and the offered NZB. The corrected harness verifies blocklist
API readback, mapped title, indexer, protocol and identical publication time;
the real apps now reject all four with "Release is blocklisted". The
corrected capture (previously named `decision-capture-corrected.json`) is
preserved byte-for-byte as `decision-capture.json`. Eight identity cases also
verify the actual returned indexer-provided IDs. Neither capture was derived
from Curator.

The scheduled decision refresh reruns the reviewed immutable images and
retains candidate results and differences for independent review. Bumping
the image versions requires fresh schema probes and a reviewed decision
oracle; the moving-tag parser refresh is separate. A new or stale exception
fails the comparison. See the M5.8 handoff for specific scenarios and scope.

No real media was downloaded, no manual-grab endpoint was invoked, and no
production Arr or library data was used. These fixtures verify returned
search decisions, not end-to-end download/import behavior.
