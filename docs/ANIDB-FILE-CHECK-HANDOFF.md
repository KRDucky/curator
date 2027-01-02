# Checking files at AniDB: handoff

Asked for and approved by Ian, 2027-01-01. Branch `anidb-file-check`, on top of `folder-import`. The rules are in DESIGN.md "AniDB", under "File check".

## What it does
- During a folder import in an anime library, Curator can read one file of a folder and ask AniDB which anime it belongs to. Off by default; for unsure folders only, or for every folder.
- Settings, Metadata providers, AniDB has a part for each API: the HTTP client (name and version, no login), and for the UDP API the account, client and when to check files.

## Where
- Migration 00034: `anidb_udp` (settings and pauses), `anidb_files` (hashes and answers), and the columns `file_check` and `check_note` of `folder_scan_rows`.
- `internal/metadata/anidb`: `ed2k.go` (the hash), `udp.go` (the protocol), `files.go` (settings, limits, pauses, `AnimeOfFile`).
- `internal/library/filecheck.go`: job `library.check-files`, after the list is ready. During a pause it comes back when that ends.
- The password and key are the secrets `anidb.password` and `anidb.udp_key`.

## HTTP contract
- `GET /api/v1/anidb` also has `Files`: `{Mode, Username, HasPassword, HasKey, Client, ClientVersion, Port, Problem, Used, MaxCap, PausedUntil, PauseReason}`. Modes are `off`, `unsure` and `all`.
- `POST /api/v1/anidb` with `{files: {mode?, username?, password?, key?, client?, clientVersion?, port?}}`, on its own. An empty password or key removes it.
- `GET /api/v1/folder-import` also has `checking`, and each row `fileCheck` and `checkNote`.

## Rules added after the first review
- An unsure folder whose name points at other titles than AniDB's answer stays unsure, with all of them named.
- The file is read by its resolved path, and not if a link or another file was put there since.
- The user's ticks stay when an answer changes a folder.
- A refused login pauses for a day at most, also after earlier bans.

## Tested
- Against a local server that plays AniDB's UDP API, plain and encrypted. The protocol was written from AniDB's wiki.
- **Never against AniDB itself.** That needs a registered UDP client and an account.

## Limits
- Only folder imports use it. Retrying an entry under Unmatched files, and downloads, don't.
- A file whose size is an exact multiple of 9,728,000 bytes isn't looked up: programs disagree on its hash.
- The user name is sent in lower case.

## Rollback
Migrating 00034 down drops the tables and columns and removes the password and key.
