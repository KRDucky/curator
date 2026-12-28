# M6.1: indexers

Owner: Claude. Branch `m6-1-indexers`, based on `93b77d9`. Review by Codex. Migration 00015 must follow history's 00014: goose refuses a lower number that arrives later, so if this merges first it has to become 00014.

## What it does

`internal/indexer` has three parts:

- `Client` speaks Newznab and Torznab: one try per call, 60 seconds, 16 MiB at most. Keys are masked in errors.
- `Store` keeps indexers, managers (`Source`) and hourly usage. `List` gives each indexer's status with the reason in words. `For` gives those to ask for a library, in order.
- `Service` asks indexers. `Search` returns a `*NotNow` without asking when an indexer is to be left alone, and an `*Error` when it fails. Call `Store.TakeGrab` right before sending a download to a client.

Nothing searches yet, and there is no UI or HTTP route. The only scheduled work is `indexer.sync`, which runs hourly and checks the managers that are due.

## For the UI

- A key is never returned. `Change.Key` nil keeps it, `""` removes it.
- A synced indexer's name, URL and key belong to its manager; `Update` refuses to change them.
- `Service.Test` works on a feed that isn't saved. It makes a real one-result search, because many indexers list their capabilities without checking the key.
- Removing a manager removes its indexers and their settings. One that disappears from a manager is only marked `gone`, and can then be deleted.

## Choices to check in review

- A paused copy doesn't block the other copy of a tracker. One that is backing off does: Curator doesn't switch to the other copy by itself, as the design says only the preferred one is used.
- Usage counts whole hours, so a slot can come back up to an hour late, never early.
- An indexer's libraries are guessed from its categories only when it's first added. A sync never changes them later.

## Tested

- Against real programs in disposable containers: Jackett with two indexers set up (listing and capabilities, a wrong key), and NZBHydra2 without indexers (both feeds, an empty search, a wrong key). No tracker was contacted.
- Not tested: a search that returns results from a live indexer, and NZBHydra2 with indexers. Results are tested with recorded and hand-written answers.
