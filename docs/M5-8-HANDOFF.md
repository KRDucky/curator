# Release compatibility

Run from the checkout root with a dedicated scratch directory.

```sh
scratch=/mnt/tank/claude-vms/scratch/curator-m58
python3 -I internal/compat/parity/refresh.py check "$scratch"
python3 -I internal/compat/parity/refresh.py refresh "$scratch"
```

The first command downloads three commit-pinned, SHA-256 checked archives if absent and runs the offline Go comparison. The archives stay outside Git. The hash of each complete imported snapshot guards profile settings, format definitions, scores and other guide data. The second command also starts two disposable, loopback-only reference containers by digest on the default Docker context. Each starts with an empty database and receives the app's formats via the v3 API. Generated names isolate duplicate display names. The runner compares every returned match by guide and ID, stops both containers, and leaves fresh JSON in scratch for review. It never approves a changed answer automatically.

Pull requests run the first command. Monday and manually dispatched jobs run the second and retain the fresh responses as a review artifact for 14 days. A changed guide, corpus, exception or upstream answer needs review. Compare the fresh files against the reference and differences files in internal/compat/parity/testdata. Each difference must name the exact expected Curator result and include a reason. Delete resolved exceptions. The reference files hold each upstream answer by release name.

## Local results on 28 December 2026

| Reference | Formats | Distinct inputs | Agreement | Parse acceptance differs | Match set differs when both parse |
|---|---:|---:|---:|---:|---:|
| Sonarr 5.0.0.3190 | 477 | 3,214 | 3,133 | 29 | 52 |
| Radarr 7.1.2.11103 | 491 | 3,214 | 3,112 | 71 | 31 |

All parser corpus names go to both apps, including movie names sent to Sonarr, path cases, and isolated parser tokens. Sonarr returns a placeholder for 594 names (season −1 without episodes, absolute numbers, air date or special). Treating those as unparsed agrees with Curator for 585 names. Other differences include anime numbering, provider tags, multi-season packs and disc detection. Curator fixes are enabled. The inputs provide only names. The comparison covers recognition and matching format sets, without a configured remote title, original language, indexer flags, sizes, profile-specific upgrade verdicts or existing files. Curator's separate decision tests cover those checks.

The initial database-backed runs used the three pinned fixture paths and `go test -race -count=1 -p 2 -json ./...`. Both PostgreSQL 15 and 18 reported 5,151 tests and subtests passed and 11 skipped. The skips were the crash subprocess helper, four opt-in live provider tests, the separate real-guide snapshot test, language cases 260 and 262 in two suites each, and anime case 084. The final refresh command independently reproduced both reference files.
