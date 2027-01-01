# Beta 3b, part 1: the naming engine

Owner: Claude. Branch `naming`, on top of `media-naming` (#85). Review by Codex. No migration, no endpoint, and nothing on disk is renamed yet: the settings, the preview and the rename job come next and use this.

## What it does

`internal/naming` is pure: values in, a name or an error out.

- `FileName`, `FolderName` and `SeasonFolderName` make the names. `Validate` checks a format for its field, `Tokens` lists what can be used, and `NeedsMedia` says whether a format needs what ffprobe found.
- `Presets(library)` start with the default, TRaSH's formats with the folder tagged by its source (`{[Source Id]}`). Then come TRaSH's own (plain, Plex, Jellyfin, Emby, scene names, release names) and the Sonarr or Radarr default. The guide's two files are embedded unchanged.
- The rules and the deliberate differences from Sonarr and Radarr are in DESIGN.md "Naming and import".

`internal/parser` has one fix that this turned up: a name ending in several brackets and no group (`... [WEBDL-1080p][EAC3 5.1][h265].mkv`) was read as if the brackets were the group. So such a name now counts as having no release group for custom formats too: TRaSH's "No-RlsGroup" (−10,000) and Dictionarry's "Release Group (Missing)" match it, as they do any other name without one. Sonarr matches neither; the parity suite records that as a deliberate difference, with the answers of Sonarr 5.0.0.3190 and Radarr 7.1.2.11103.

## Tested

- Sonarr's and Radarr's own test cases, plus Curator's. Every format in the guide's files is valid.
- `TestPresetsReadBack`: what each preset writes, except release names, reads back as the same provider ID, season, episodes, quality and group.
- `FuzzFileName`: no name is too long, hidden, or holds a character that Windows or a share refuses.
- Counts of the full suite are in the pull request.

## Limits

- Names were compared with upstream's own test cases, not with a running Sonarr or Radarr.
- The Sonarr and Radarr defaults have no group, so a group can't be read back from those.

## For the UI

Nothing yet. `GET /api/v1/naming` will follow `web/dist/naming.js`: `fields`, `presets` and `tokens` come from this package.
