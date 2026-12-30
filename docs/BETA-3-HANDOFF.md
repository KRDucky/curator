# Beta 3a: what a file holds

Owner: Claude. Branch `media-naming`. Review by Codex. Migration 00026: merge it after 00024 (Codex) and 00025 (NZBGet and Weaver), because goose refuses a lower number later. Naming comes in a pull request of its own and builds on this.

## What it does

The rules are in DESIGN.md "What a file holds".

- `internal/probe` runs ffprobe and turns its answer into `probe.Info`. HDR10 and HDR10+ need a second call that reads one frame.
- `internal/library/probe.go` is the job `library.probe`: every 30 seconds, for at most 25 seconds, the newest file first.
- A result is stored only if the file and its row are still what they were before reading. A rescan that sees another file clears the old failure and its waiting time.
- `internal/decision` takes codec and resolution from the stored result (`TestDecisionServiceUsesStoredProbes`). The AV1 rules themselves haven't changed.

## For the UI

`GET /api/v1/titles/{id}` has three more fields per file, from `library.FileSummary`:

- `ProbeNeeded`: the file hasn't been read as it is now.
- `Probe`: null while `ProbeNeeded`; otherwise
  - `container`, `duration` (nanoseconds, 0 unknown)
  - `video` (null for none): `codec`, `profile`, `width`, `height`, `bitDepth`, `hdr`, `dvProfile`, `interlaced`, `frameRate`
  - `audio` (can be null): `codec`, `profile`, `channels`, `language`, `title`, `default`, `comment`
  - `subtitles` (can be null): `codec`, `language`, `title`, `default`, `forced`, `impaired`
- `ProbeError`: why it couldn't be read. With `ProbeNeeded` it's tried again within the hour; without, once the file changes.

`hdr` is empty or one of `PQ`, `HDR10`, `HDR10Plus`, `HLG`, `DV`, `DV HDR10`, `DV HDR10Plus`, `DV HLG`, `DV SDR`.

## Tested

- The full suite's counts are in the pull request.
- **The built image** with PostgreSQL 18, as uid 1000, with files made by ffmpeg: AV1, HEVC with HDR10, HEVC with HLG, H.264 in a file whose name says HEVC and has `-odd %d` in it, a text file and a playlist, both named `.mkv`. The first four were read correctly, the other two got a reason. The titles and files were put into the database by hand, not adopted.
- `TestLiveProbe` reads the same files: `CURATOR_TEST_PROBE=<folder> go test -run TestLive -v ./internal/probe`. `TestLivePlaylistsOpenNothing` makes DASH, concat and HLS playlists with a video's name that point to a file elsewhere; the image's ffprobe opened it through the first two before formats were limited, and opens none now. `TestLiveKindsOfFile` read one file made by ffmpeg for 21 of the 28 kinds of file Curator takes for a video; `.mk3d`, `.mts`, `.mpeg`, `.qt`, `.rmvb` and `.xvid` are other names for some of these, and `.iso` isn't tested.
- 13 of 15 changes to the storage rules, one at a time, made a test fail. The other two don't change what the program does.

## Limits

- Dolby Vision and HDR10+ are only tested with made-up ffprobe output, not with real files.
- The job reads one file at a time. The first pass over a large library takes a while; until then the names count, as before.
- The parsed quality from the name isn't corrected by the result; only the comparison with a release uses it.
