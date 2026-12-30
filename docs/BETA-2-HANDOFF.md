# Beta 2: NZBGet and Weaver

Owner: Claude. Branch `nzbget-weaver`, based on `main` at `0d3b83b`. Review by Codex. Migration 00025: merge it after 00023 (beta 1) and 00024 (Codex), because goose refuses a lower number later.

## What it does

One new kind of download client, `nzbget`, for both programs (`internal/downloadclient/nzbget.go`). Priorities, categories, path mappings, encrypted passwords, following, importing and cleaning up are what SABnzbd has. The rules are in DESIGN.md "Download clients".

What the real programs do (NZBGet 26.3, Weaver 0.18.1), where the documentation is silent or differs:

| | NZBGet | Weaver |
|---|---|---|
| Version reported | `26.3` | `16.0-weaver` |
| `HistoryDelete` of a finished job | files stay | **files are deleted** |
| `HistoryFinalDelete` of a finished job | files stay | files stay |
| `HistoryFinalDelete` of a failed job | files are deleted | files are deleted |
| Editing an ID it doesn't have | `false` | `true` |
| Same NZB again, `SCORE` or `ALL` | a new job, `DELETED/COPY` | `0` |
| Same NZB again after it failed, `ALL` | `DELETED/COPY` | a new job |
| Two jobs with one name | **one folder** | `Name` and `Name.#10009` |
| Unknown category | makes a folder | makes a folder |
| NZB it can't read | a job, `FAILURE/SCAN` | `0` |

So Curator sends with `FORCE` and does the checking for duplicates itself, never uses `HistoryDelete`, and trusts only the lists after a removal.

- **ID of a download:** the job's number and a mark, `12:0f3a…`. The mark is from the NZB's content and is sent as `DupeKey`. Both programs keep it over a restart. A number that is used again after a new installation isn't taken for the download.
- **Lost answer:** Curator looks for the mark for about 3 seconds. If it's there, the download is followed. If not, the state is `unclear`, and no other client gets the release.
- **Two at once:** `Service.Add` holds a PostgreSQL lock for the client and the release while it looks and sends. This covers all kinds of clients. Test: `TestNzbgetSameReleaseAtOnceIsSentOnce`, with two services on one database.
- **Failed or blocked:** only what proves the release bad is `failed`, because it's never taken again then. `FAILURE/FETCH` and any failure Curator doesn't know are `blocked`, and wait for the user.
- **Next client:** only if the look before sending failed, or if the client said no (sign-in, permission, invalid call). A refused NZB counts as a bad release, as with SABnzbd.
- **Shared folder:** `Item.Shared` is set if another job has the same folder, one inside or one around it, or, with NZBGet, if a queued one has the same name. Then the importer deletes nothing, and the download stays in the client.

## For the UI

`/api/v1/clients`, no new fields:

- `defaults.nzbget` is there. `Kind` is `nzbget`. `Username` is NZBGet's; leave it empty for Weaver. `Password` is NZBGet's password or Weaver's API key, which must be allowed to "Control the queue".
- `report.Version` names the program: `NZBGet 26.3`, `Weaver (NZBGet API 16.0)`. `report.Missing` is always empty.
- `drafts` can hold `nzbget`, with the username.
- The form in `web/dist/clients.js` is Codex's. This branch alone has no form for the new kind.

## Tested

These results are for the Git tree `74ceb9347d7401b823aeba414f916e635fe59f60` (without this file), based on `0d3b83b`. After `main` was merged in, the suite was run again; the counts are in the pull request.

- `go test -race -count=1 ./...` as uid 1000 with `TEST_DATABASE_URL` set, on PostgreSQL 15 and on 18: **5,732 passed, 0 failed, 17 skipped** on each (subtests included). The skips are those of beta 1 and `TestLiveNzbget`, which needs the containers and was run by itself.
- `gofmt -l .`, `go vet ./...`, `go mod tidy -diff`, staticcheck 2026.2.2, govulncheck v1.11.0: clean. `docker build -f deploy/Dockerfile .`: builds.
- **`TestLiveNzbget` against real containers of both**, with a stand-in for the news server and synthetic posts: finished, repaired with par2, unpacked, damaged beyond repair, password needed, articles missing, a read-only key, a wrong key, a name with `:`, `"` and non-ASCII letters, two jobs with one name, removal with and without files. Each program is killed during a download and started again; the same NZB is then found, not sent again. Passed.
- **The built image with both programs**, as uid 1000, with a synthetic indexer: search, download, import, cleanup. A failed release gave way to the next at the second search. A download with another show in it stayed, with the reason, and kept its files when removed. With Weaver stopped NZBGet got the release. Curator was killed during that download and imported it once afterwards. The saved passwords were in no answer of `/api/v1/clients` and not in the log.
- Weaver with `--base-url /weaver` answers at `/weaver/jsonrpc`. It answers at `/jsonrpc` too.
- 22 changes to the rules, one at a time, each made a test fail.

To repeat the live test: `CURATOR_TEST_NZBGET=<file> go test -run TestLiveNzbget -v ./internal/downloadclient`. The file's format is in the test. The NZBs are `Plain`, `Again`, `Slow` (a video each, `Slow` takes 2 seconds an article), `Good` (split 7z), `Repair` (one article missing, enough par2), `Broken` (two parts missing, too little par2), `Secret` (7z with a password) and `Missing` (every article missing).

## Limits

- HTTPS, and NZBGet versions other than 26.3, weren't tried for real. Versions below 18 are refused.
- A full disk, a failed move and a failed script are only tested with a stand-in.
- Both programs list all jobs with every question. A history of many thousands makes that slow.
- A job that was hidden in NZBGet's history is no longer listed with its folder. If a new job has the same name, Curator doesn't know that the folder is shared. It still keeps every video that it didn't import.
- With files to keep, Curator refuses to remove an unsuccessful download from the history, because both programs would delete them.
