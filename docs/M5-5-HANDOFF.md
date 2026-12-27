# M5.5 handoff: quality profiles and guide integration

Base: `e500bff` (PR #21 merged). Branch `m5-5-5-claude`. No M5.6, M5.7 or UI work is included, and no Codex-owned package is changed.

## What is new

| Where | What |
|---|---|
| `internal/db/migrations/00011_profiles.sql` | `quality_profiles`, `quality_profile_scores`, `quality_profile_choices`, `library_profiles`, `title_profiles`; `guide_accepted` also takes `profile`; `custom_formats` gets `UNIQUE (id, app)` |
| `internal/profile` | `Store` and `Tx` (PostgreSQL), validation, overlaps, scoring, warnings |
| `internal/profile/guidesync` | `Adapter` (`guide.ProfileSync`) and `Service` (profiles made from accepted templates) |
| `internal/customformat/equivalent.go` | `ConditionKey`: a normal form for comparing two formats' conditions |
| `cmd/curator/guide_jobs.go` | `guide.NewSync` now gets the real adapter. Downloads still only offer changes. |

`guide` imports `profile`, so `profile` knows nothing of snapshots. `guidesync` imports both.

Migration 00011's Down removes accepted templates and the accepted groups that name one, since version 10 can't hold them. The guide offers both again after the next upgrade.

## Who owns what

- `Name`, `Settings` and `Score.Guide` are the guide's. Only the adapter and `guidesync.Service` write them.
- `Edits`, `Delay`, `Score.User`, `MixGuides`, `Prefer`, `Choices` and `Groups` are the user's. An update never changes them. A user score equal to the guide's, or zero, is still the user's.
- Accepting a template makes no profile, so a deleted profile stays deleted.
- An update that would make the user's edits invalid is refused whole, with the reason.
- `Store.Detach` turns a linked profile into the user's own with the values in use.

## One guide per profile, unless the user mixes

The rules (Ian, 2026-12-27) and how M5.5 keeps them:

| Rule | How |
|---|---|
| The user picks TRaSH or Dictionarry in Settings | `guide.Store.Default` and `SetDefault`. The screen comes in step 10. |
| New profiles use only that guide, beside the user's own formats | `Service.Draft` takes one guide and adds only its formats and groups. `Store.Formats(ctx, app, guide)` offers that guide's formats and the user's own. |
| One profile can use the other guide | Name that guide in `Draft` and `Formats`. |
| Mixing is explicit | `Profile.MixGuides`, off by default. Without it, saving a profile that takes a template, group or format from both guides is refused, whichever way it is saved. It can't be turned off while both are in use. |
| Changing the guide in Settings changes no profile | Nothing in a profile refers to the setting. |
| Switching a profile's guide needs a reviewed preview | The preview isn't built. `Service.Replace` refuses to switch, also with `MixGuides` on. |

The rule is checked in Go, not by the database, as it depends on the scores. `Store.Update` lets the user change a hand-built profile's formats one by one, so moving such a profile to the other guide by hand is possible. A profile linked to a guide can only be detached or replaced.

## Formats by origin, and overlaps

This matters for profiles that mix guides, or that use the user's own formats beside a guide's.

Formats are kept apart by origin: TRaSH's, Dictionarry's and the user's own are separate formats, also when they do the same thing. The user decides which origin a profile uses where they overlap (Ian, 2026-12-27):

1. `Profile.Prefer` is the origin whose format scores. It starts as the profile's own guide, or for one built by hand the default guide of that moment. The user can change it. Changing the default guide later changes no profile.
2. `Profile.Choices` settle one overlap differently, or count several of its formats. They outrank `Prefer`, survive updates, and wait while their formats don't overlap.
3. If the preferred origin has no format in an overlap, another guide's scores, then the user's own.

Two formats overlap if they come from different origins and either have the same conditions (`ConditionKey`) or are in `reviewedPairs` (`overlap.go`). Look-alikes within one guide are never grouped: the guide means both to count. Scores are never rescaled.

`Store.Warnings` and `Service.Warnings` only inform: formats that matched nearly the same release names (`similar_formats`), scores on another guide's scale (`other_scale`), and formats a guide says not to combine (`guide_conflict`).

## Adapter

- **ApplyGuideProfile** updates the link, name and settings of the profiles that follow a template. It refuses to remove a template that is followed, or one that scores a format that isn't accepted.
- **ReconcileGuide** works out the guide's scores in every profile again from the accepted snapshot, by the formats' present guide IDs. Template scores come first; a score set only supplies formats added by a group. User scores stay on their format's UUID. Then it settles overlaps, validates, and writes only what differs.
- **GuardFormatRemoval** refuses while any profile has a score for the format, an overlap choice about it, or has it turned on or off in a group.
- `rename-retirement:` IDs are never resolved to a format and never shown.
- **Effects** have the kinds `setting`, `score` and `overlap`. Guide formats are named `origin/app/guide ID`. A plain rename has no effect; an undone merge shows the names as they were.

## Lock order

1. Guide sources, TRaSH then Dictionarry (`customformat.Guides`).
2. The profile lock (`profile.Lock`).
3. Profile rows by ID.

Never lock a source while holding the profile lock. An approval holds only its own source, and may insert score rows only for its own guide's formats; `Tx.Save` writes only differences for that reason. Assignments take only the profile lock.

## For M5.6 (decision engine)

- `Store.ForTitle` gives the profile that applies and why (`ByTitle`, `ByLibrary`).
- `Profile.Effective()` gives the settings in use.
- `Profile.Score(results)` needs one `MatchResult` for each format in the profile and returns the total and, for each format, its score, whether it counted, and if not why and which formats scored instead. `Undecided` lists formats that could still change the total: treat that total as not final.

## For M5.7 (recommendations, Codex)

- **Pick one guide.** `Preferences.Guide` if set, else `guide.Store.Default`. Use only that guide's accepted content and the user's own formats (`Store.Formats(ctx, app, guide)`).
- **Never set `MixGuides`.** Keep it if the profile being changed already has it. If an answer can only be met with the other guide's formats, report that instead of mixing.
- **Never switch guides.** For an existing profile use the guide it already follows. If the user picked the other guide, recommend a new profile. `Service.Replace` refuses the switch in any case.
- In `recommend.Preferences`, an empty `Guide` already means the default guide, so no shared type has to change.
- `Service.Draft` builds an unsaved profile from an accepted template. Change only what is the user's, then `Service.Refresh` works out scores and overlaps again.
- `Service.Create` saves a new one. `Service.Replace` saves over an existing one and keeps its assignments; it needs that profile's `ID` and `Revision`.
- Both return `profile.ErrStale` if the guide's side isn't what is accepted now. Refresh, show the difference, and save again.
- `Refused` errors carry the text to show.
- `recommend` itself is unchanged. Codex hasn't confirmed these points yet; they are for the review of this PR.

## Test results (2026-12-27)

- `go test -race -count=1 ./...` passes on PostgreSQL 15 and 18, in disposable containers. One PG18 run failed `internal/health` `TestHealthy`: its 5-second limit ran out waiting for the migration lock while six heavy jobs shared the machine. It then passed five times alone, and the full PG18 suite passed when run by itself. Both full suites passed again after the one-guide rule was added.
- `go vet`, staticcheck 2026.2.2, govulncheck v1.11.0, `go mod tidy -diff`, gofmt and `git diff --check` are clean.
- All 18 merge combinations from the PR #21 review pass with the real adapter, applied and undone, with the preview checked against the outcome.
- Real guides (TRaSH `b839273`, Dictionarry `7f8638a`): all 84 templates become valid profiles, and a made-up update of every TRaSH score gives 1,389 effects, one per change. TRaSH master at `51ee012` had no differences for Curator. This test needs `CURATOR_TRASH_SNAPSHOT` and `CURATOR_DICTIONARRY_SNAPSHOT` (each a `guide.Snapshot` as JSON), so CI skips it.
- 16 deliberate faults in the protections (locks, lock order, guards, stale saves, user scores) are each caught by a test.
- Tests cover simultaneous approvals from both guides with creation, edits, deletion and assignment.

## Known limits

- Whoever later lets users change a format's conditions must lock the guide sources, then the profiles, and call `Tx.Recalculate` in the same transaction.
- Groups a guide newly turns on by default are not added to existing profiles.
- The database checks formats, apps and assignments; score limits and settings are checked in Go.
- Left from PR #19, not touched here: `customformat.Fixes()` shares its `GuideIDs` maps with callers, and `fix_target_test.go` calls `fixedAt` without using the result.

## Later work

- The Settings screen for the guide (step 10).
- The preview for switching a profile to the other guide: scores, settings and groups before and after, and what happens to the user's edits and scores. `Service.Replace` is where the refusal goes away.

## For Ian to decide

- **The reviewed pairs.** `reviewedPairs` says which TRaSH and Dictionarry formats mean the same although their conditions differ. They were compared on the parser's release names. Formats meant to block releases (BR-DISK and Full Disc, Extras, Upscaled) are left out, so neither block can be lost.
