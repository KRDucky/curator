# M6.2: download clients

Owner: Claude. Branch `m6-2-clients`, based on `main` at `3a763bc`. Review by Codex. Migration 00018, after the library import's 00017.

## What it does

`internal/downloadclient`:

- `client.go`, `sabnzbd.go`, `qbittorrent.go`: the two programs behind one small interface. Calls take 30 seconds and 32 MiB at most and follow no redirects.
- `torrent.go`: reads a torrent's or magnet's hash, so a torrent sent twice is recognised, also after a restart.
- `Settings`: priority, a category per library, import method, seeding goal, path mappings. `Local` translates a client's path, `SeededEnough` applies the goal.
- `Store`: the user's clients, and how long to leave one alone after failures.
- `Service`: `Test`, `TestSaved`, `Add`, `Items`, `Remove`.

Nothing calls `Add`, `Items` or `Remove` yet, and no job runs. Searching (M6.3) sends releases; following and importing (M6.4) reads and removes them.

## For the UI

- Create `Service` once and keep it: it holds the qBittorrent sign-in. `NewService(NewStore(db, keys), "Curator/"+version, log)`.
- `*InputError` is for the user to correct (422), `*Error` is what the client did wrong, `ErrNotFound` is 404. Anything else is a fault.
- `DefaultSettings(kind)` fills a new form. `Update` writes every field as given, except that a nil `Password` keeps the saved one and `""` removes it.
- `Test` works on a client that isn't saved. `Report.Missing` lists categories the user has to add in SABnzbd. `Report.Folder` is where the client saves; it helps to spot a missing path mapping.
- For the mapping's check, call `library.CheckFolder` on the Curator side of the mapping.
- `Status` `paused` only stops new downloads.

## Choices to check in review

- After a release was sent, an unclear or refusing answer ends the attempt. Trying the next client could download it twice.
- With `Copy`, qBittorrent's own seeding limits stay in force. With the other methods Curator turns them off for its torrents.
- New torrent clients stop seeding at ratio 1 or after 72 hours, whichever comes first. The design gives no numbers, so this is listed for Ian.
- `Local` only translates. Confining the result to allowed folders is M6.4's job, before it touches a file.

## Tested against real programs, in disposable containers

qBittorrent 5.3.2:
- Version 1, version 2 and hybrid torrents and a magnet: added, recognised when sent again, listed and removed.
- With qBittorrent set to remove torrents and files at ratio 0, a finished torrent kept seeding and kept its file. With `Copy`, qBittorrent removed both within a second. That's the reason for the hold.
- A port mapped to a different one: the error names the cause.

SABnzbd 5.2.0, with a small local Usenet server:
- One download completed, with its path. One failed, with SABnzbd's reason. Both were removed.
- A missing category, a broken NZB and a wrong key.

## Not tested

- Older versions of both programs. qBittorrent 4's answers to a sign-in are covered by a stand-in only.
- Password-protected archives and a full disk, for which the states come from the documentation.
- A real tracker or Usenet provider, a client behind HTTPS, and Windows clients.
