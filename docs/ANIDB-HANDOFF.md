# AniDB

Owner: Claude. Branch `anidb`, on top of `claude/glass-ui` 6cf9625. Migrations 00029 and 00030. Gate G1 (library and metadata). Approved by Ian, 2026-12-31. The rules are in DESIGN.md "AniDB".

Registered by Ian as `curatorclient`, version 1, HTTP API (`Client` and `ClientVersion` in `internal/metadata/anidb/anidb.go`). First real run: 2027-01-01, on Ian's test install: 36 answered in under four minutes, the 37th timed out, and the one try half an hour later was answered "Banned". Since then requests go out far slower and only for entries that are used (DESIGN.md). That pace hasn't been run against AniDB yet. Every Curator at one address shares AniDB's limits but not this queue: run only one with AniDB switched on. Tests that start the whole app empty the client name (`TestMain` in `cmd/curator`, `-ldflags -X` in `web/tests`); without it nothing is queued or sent, and Settings says so.

## What it does

- `limit.go`: the queue and its limits, in the tables `anidb_state`, `anidb_queue` and `anidb_requests`. `Step` is the only way to a request.
- `client.go`, `parse.go`: one request, its answer, and Curator's own title and episodes from it. Stored in `metadata_cache` (`anidb`, `anime`).
- `titles.go`: the title list, stored whole in `anidb_titles`, with an index in memory rebuilt from it.
- `plan.go`: job `metadata.anidb.queue`, every 30 seconds; every 10 minutes it queues what the library needs.
- `internal/library/anidb.go`: episodes for AniList titles (job `library.anidb-episodes`, or adding, refreshing and "Find episode listing"), folder names from the title list, and which titles the user opened.
- `late_episodes`: "only future episodes" and the like, remembered until the episodes arrive.

## For the UI

- `GET /api/v1/anidb`: `{Ready, Problem, Enabled, DailyCap, MaxCap, Client, ClientVersion, Used, Waiting, PausedUntil, PauseReason, FullUntil, Titles, Entries}`. `Used` counts the last 24 hours, the title list included. `Waiting` is titles only. `Titles` is when the title list was downloaded. Times are null when they don't apply.
- `POST /api/v1/anidb` `{enabled?, dailyCap?, client?, clientVersion?}` answers the same. A client needs its version; an empty one goes back to Curator's. 422 outside 1 to 200 or for an impossible client. Neither changes a pause.
- `POST …/source` `{action: "check", refresh: true}` asks AniDB again too, when its limits allow.
- Shown in Settings, Metadata providers. Artwork comes from `cdn.anidb.net` straight to the browser, like the other providers', so it isn't part of the queue.

## Tested

- Against a local server that plays AniDB, with a clock the test moves. No test contacts AniDB. `TestJobWorksThroughTheQueue` uses the real job runner and clock.
- 27 rules were broken one at a time to see a test fail. 25 were noticed, four of them only after a test was added or made stricter. The other two change nothing that can be seen, because a second rule covers them: the gap saved when a request starts (the lock on the running request is longer), and the title list's age in the planner (the limiter's 24 hours).
- The tests of parts 2 to 4, and of the slower pace and own client, were written after the code. 13 of the later rules were broken one at a time: 10 were noticed, two after a test was added, and one (the gap saved when a request starts) can't be seen, as above.
- `web/tests/beta.sh` with axe: the settings at 1440, 800 and 390 pixels, saved, refused and shown again.
- Counts of the full suite are in the pull request.

## Limits

- AniDB's wiki couldn't be read. The first real run confirmed the episode types (1 regular, 2 special), the image address and the title list, and showed that `1970-01-01` means an unknown date. A ban's text is confirmed too. Other error texts aren't: an unknown one counts as a failure and waits.
- AniDB films give details and artwork, not a source to pick. AniDB isn't in the provider order.
- A season that starts halfway through a TVDB season is numbered as season 1.
- An anime the lists don't link to AniDB gets no episodes from it.

## Rollback

Migrating 00030 down drops the own client and the hourly count; 00029 down drops the five tables. Episodes already added stay. Details in `metadata_cache` expire.
