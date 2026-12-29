# M6.3: search and RSS

Owner: Claude. Branch `m6-3-search`. Review by Codex. Migration 00020, after Prowlarr's 00019.

## What it does

The rules are in DESIGN.md "Search and RSS". `internal/search`:

- `query.go`: what to ask an indexer, in rounds. `pick.go`: which releases to take.
- `store.go`: searches, offers, downloads, what the RSS check has seen, and the switch for automatic searching.
- `service.go`: runs a search, takes releases, and `Take` for one the user picks.
- `jobs.go`: `search.run`, `search.rss` (15 minutes), `search.missing` (hourly), `search.waiting` (5 minutes), `search.sweep` (daily).

Also changed: `internal/decision` (`Case` judges many releases for one title, `Finder` tells which titles a release may be for, `PassOver`, `Postpone`), `internal/indexer` (`Download` fetches a release), `internal/secrets` (`Seal` for links in rows), `internal/downloadclient` (a failure to record no longer hides that a release was sent; `Ready` checks for a usable client before an indexer's download is spent), `internal/db` (reading the schema version no longer waits for the migration lock, so the health check answers while another Curator migrates).

## For the UI

`Application.Searches`:

- `Start(ctx, Ask{Title, Season, Episodes, Choose})` queues a search. Follow it with `Store().Get`. `Summary` is a sentence for the user.
- `Store().Offers(ctx, search)` lists what a search with `Choose` found, best first. `Take(ctx, offer, reason)` downloads one.
- `Store().Downloads`, `Store().Forget`, `Store().Automatic`, `Store().SetAutomatic`.
- `*decision.Refused` is for the user, `ErrNotFound` is 404.

## Choices to check in review

- A download is claimed under a lock on its title before it's sent, so two searches can't take one episode.
- A release that was being sent when Curator stopped becomes `unclear` after 10 minutes. Nothing is sent again by itself.
- Better releases that are still waiting stay after a lesser one was taken. They are judged as an upgrade later.
- An RSS check that breaks off marks nothing as seen, so the next one reads the same stretch again.

## Limits

- `downloading` is as far as it goes. Following, importing and seeding are M6.4, so a finished download still counts as on its way until the user forgets it.
- No regular search for upgrades. RSS and a search by season or episode do upgrade.
- The intervals can't be changed yet.

## Tested against real programs, in disposable containers

- Prowlarr in front of a stand-in Newznab site, SABnzbd 5.2.0: a movie was found by its IMDb ID, fetched through Prowlarr and queued. With its category missing in SABnzbd, the release waits and no download is spent at the indexer.
- A stand-in Torznab site, qBittorrent 5.3.2: an episode was found by name, sent and listed under its hash.
- Both downloads were removed again through Curator. No real indexer was asked.
