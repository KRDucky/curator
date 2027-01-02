# M6.4: following and importing downloads

Owner: Claude. Branch `m6-4-import`. Review by Codex. Migration 00021.

## What it does

The rules are in DESIGN.md "Following and importing". `internal/importer`:

- `follow.go`: asks the clients and decides whether a download is ready.
- `plan.go`: which files go where, or why not. Changes nothing.
- `place.go`: carries a plan out, finishes interrupted ones, cleans up, and the user's `Retry`, `ImportNow` and `Remove`.
- `jobs.go`: `download.follow` (30 seconds) and `download.import`.

Also changed: `internal/library` (`Store.ImportFile` records a file and drops what it replaces in one transaction; `Service.FilesImported` queues NFO writing), `internal/downloadclient` (qBittorrent gives each torrent its own folder), `internal/search` (new states; a failed download queues a search if automatic searching is on), `internal/jobs` (`EnqueueOnce`).

## For the UI

`Application.Importer`:

- `Retry(ctx, id)` for `blocked`, `ImportNow(ctx, id)` for `seeding`, `Remove(ctx, id, RemoveOptions{Files, NeverAgain})` for `downloading`, `unclear`, `seeding` and `blocked`.
- `search.ErrNotFound` means the state doesn't allow it. `*decision.Refused` and `*downloadclient.Error` have a reason for the user.
- `Download.InLibrary`: the files are imported and only the client is left. `Note` says how seeding is going. For these, `ImportNow` only ends the seeding.

## Order of an import

1. The plan is stored.
2. Per file: the old one moves to the recycle folder, the new one is put in place without overwriting, then both changes are recorded together.
3. Only then is the download removed at its client.

One import or removal at a time per title, under a database lock.

## Limits

- An old file's subtitles and NFO stay beside the new one when it's replaced.
- `.curator-recycle` is never emptied, and has no setting yet.
- Duplicate season folders: see M6-5-HANDOFF.md.
- A file that was changed within 2 seconds and kept its size counts as the same file, for filesystems with coarse times.
- Archives aren't unpacked. SABnzbd does that itself; a torrent with only archives waits for the user.

## Tested against real programs, in disposable containers

Curator's image with SABnzbd 5.2.0 and qBittorrent 5.3.2, and stand-in sites. No real indexer, client or media.

- Usenet: an obfuscated file was imported under its release's name, and the job and its folder were removed.
- A release holding another show's file was left alone with the reason. Removing it with its files deleted them.
- Two mounts: the torrent couldn't be hardlinked and waited. `ImportNow` moved it and removed the torrent.
- One mount: the torrent was hardlinked (link count 2) and kept seeding. After it was removed with its files, the library still had the episode.
- An upgrade from WEB-DL to Blu-ray moved the old file to the recycle folder.
- Not tested: reaching a seeding goal by waiting, NFS or SMB shares, Windows clients, a real tracker.
