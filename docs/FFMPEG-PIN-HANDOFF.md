# FFmpeg pin repair

Branch `fix-ffmpeg-pin`, from `main` at `e500bff`. It changes the pin in `deploy/Dockerfile`, the sentence about it in `docs/DESIGN.md`, and adds this file.

**Tested commit: `4e7005fd414330a53493748f586885af2da60a1a`** (2026-12-27). The commit after it only adds this file.

## The problem

BtbN deletes daily builds after about two weeks. The pinned build of 15 December returns 404, so the image can't be built, on `main` or any branch. BtbN keeps the last build of each month, so the pin is now the one of November.

| | Previous | Replacement |
|---|---|---|
| Release | `autobuild-2026-12-15-12-47` (deleted) | `autobuild-2026-11-30-12-45` |
| Build | `ffmpeg-n9.1-36-g6a99270c64` | `ffmpeg-n9.1-7-gb19b76de55` |
| Series and licence | 9.1, GPL | 9.1, GPL |

The replacement is 29 commits older on the same 9.1 branch. Fixes made in those commits are not in it; which ones they are wasn't reviewed.

## Artifacts

| Architecture | URL | SHA256 |
|---|---|---|
| AMD64 | https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/download/autobuild-2026-11-30-12-45/ffmpeg-n9.1-7-gb19b76de55-linux64-gpl-9.1.tar.xz | `1baa4ab43583a6c9882e7c7e61ed3bf16f8f09254c9a4265d616c30fe1fdf173` |
| ARM64 | https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/download/autobuild-2026-11-30-12-45/ffmpeg-n9.1-7-gb19b76de55-linuxarm64-gpl-9.1.tar.xz | `4d1269102e02fc809d6564c8c914b955e8210c7cda4a0ae6abaa8601a6388c0f` |

Both files were downloaded and match the release's `checksums.sha256` and the Dockerfile (`sha256sum -c`: OK, OK).

## Summary

| Check | AMD64 | ARM64 |
|---|---|---|
| Download and checksum | passed | passed |
| `ffmpeg` stage builds from GitHub | passed | passed |
| `ffmpeg` and `ffprobe` run | passed, natively in the image | passed, **emulated** (QEMU), outside the image |
| Encode, probe and decode samples | passed, 6 of 6 | passed, 6 of 6, **emulated** |
| Same features as before | passed, against the previous image | passed, against the 16 December build; the previous build is gone |
| Full image builds | passed | **failed here**: this machine can't run ARM64 build steps (`exec /bin/sh: exec format error`) |
| Container starts and is healthy | passed | **not tested** |
| Mirror override | passed | passed |
| Wrong file refused | passed | passed |
| Real ARM64 hardware | – | **not tested** |

The failed ARM64 image build stops at the first `RUN` of the runtime stage, not at FFmpeg. CI builds AMD64 only.

## Versions

`ffmpeg -version` and `ffprobe -version`, first line:

- AMD64, in the image: `ffmpeg version n9.1-7-gb19b76de55-20261130`, `ffprobe version n9.1-7-gb19b76de55-20261130`
- ARM64, under QEMU: the same two versions
- Previous image, AMD64: `n9.1-36-g6a99270c64-20261215` for both

## Compatibility

Each list is the output of `ffmpeg -hide_banner -<list>`, compared byte for byte. The numbers are lines of output, headings included. "Previous" is the image built on 15 December for AMD64, and build `n9.1-53-gc00b149001` of 16 December for ARM64 (checksum OK), the nearest one still available then.

| List | AMD64 previous / new | AMD64 | ARM64 reference / new | ARM64 (emulated) |
|---|---|---|---|---|
| codecs | 558 / 558 | identical | 558 / 558 | identical |
| decoders | 571 / 571 | identical | 561 / 561 | identical |
| encoders | 241 / 241 | identical | 234 / 234 | identical |
| demuxers | 383 / 383 | identical | 383 / 383 | identical |
| muxers | 198 / 198 | identical | 198 / 198 | identical |
| bitstream filters | 59 / 59 | identical | 59 / 59 | identical |
| protocols | 80 / 80 | identical | 80 / 80 | identical |
| filters | 575 / 575 | identical | 568 / 568 | identical |
| pixel formats | 278 / 278 | identical | 278 / 278 | identical |
| sample formats | 14 / 14 | identical | 14 / 14 | identical |
| channel layouts | 83 / 83 | identical | 83 / 83 | identical |
| hardware acceleration | 9 / 9 | identical | 8 / 8 | identical |
| build options and external libraries (`-buildconf`) | 103 / 103 | only the date in `--extra-version` differs | 104 / 104 | only the date in `--extra-version` differs |

ARM64 has less than AMD64, as in the reference build: upstream builds it without `libvpl` (Intel Quick Sync: 9 decoders, 6 encoders, 7 filters and `qsv`), `libdavs2` and `libxavs2` (AVS2).

Parsers aren't compared: FFmpeg has no option that lists them. The build options, which decide them, are the same.

### Samples

A one-second test video and tone, encoded to Matroska, read by `ffprobe`, then decoded. Every encode and decode exited 0, on AMD64 and on emulated ARM64:

| Encoders | `ffprobe` reads |
|---|---|
| libx264, aac | `h264,aac` |
| libx265, ac3 | `hevc,ac3` |
| libsvtav1, libopus | `av1,opus` |
| libvpx-vp9, libvorbis | `vp9,vorbis` |
| mpeg2video, flac | `mpeg2video,flac` |
| ffv1, dca | `ffv1,dts` |

## Container (AMD64)

Started with a new PostgreSQL 18 database, both removed afterwards:

```
health: healthy after 6 checks
healthcheck command exit 0
Uid: 1000  Gid: 1500
Debian GNU/Linux 13 (trixie)
msg="database ready" schema_version=10 postgres=180007
msg=listening addr=[::]:5500
```

`ffprobe -version` also ran in it as 1000:1500.

## Mirror and wrong checksums

`FFMPEG_MIRROR` pointed at a local web server, whose log shows the four requests.

| Case | Output | Result |
|---|---|---|
| Mirror with the right file, AMD64 | `/tmp/ff.tar.xz: OK` | builds: passed |
| Mirror with the right file, ARM64 | `/tmp/ff.tar.xz: OK` | builds: passed |
| Mirror with a wrong file, AMD64 | `FAILED`, `1 computed checksum did NOT match` | build stops, exit 1: passed |
| Mirror with a wrong file, ARM64 | `FAILED`, `1 computed checksum did NOT match` | build stops, exit 1: passed |

## Commands

Docker 29.10.2 on an AMD64 machine. The `ffmpeg` stage was never taken from the cache; other layers could be.

| Command | Exit | Time |
|---|---|---|
| `curl -fsSL -O <url>` for the files above and the 16 December ARM64 build | 0 | 7.5s |
| `sha256sum -c` | 0 | 0.1s |
| `docker build --no-cache-filter ffmpeg -f deploy/Dockerfile --platform linux/amd64 .` | 0 | 10.6s |
| the same with `--platform linux/arm64 --target ffmpeg` | 0 | 8.2s |
| the same with `--platform linux/arm64`, whole image | **1** | 2.9s |
| the lists, previous image | 0 | 0.2s |
| the lists, new image | 0 | 0.2s |
| `ffmpeg -f lavfi -i testsrc2=d=1:s=320x240:r=10 -f lavfi -i sine=d=1 -map 0 -map 1 -c:v <video> -c:a <audio> -strict -2 t.mkv`, `ffprobe -show_entries stream=codec_name t.mkv`, `ffmpeg -i t.mkv -f null -`, six pairs, AMD64 | 0 | 0.5s |
| the lists for both ARM64 builds and the six pairs, with `qemu-aarch64 -L <Debian 13 ARM64 files> ffmpeg …` | 0 | 21.5s, with installing QEMU |
| `docker run` with PostgreSQL 18, until healthy, and the checks above | 0 | 5.3s |
| `docker build … --target ffmpeg --build-arg FFMPEG_MIRROR=http://127.0.0.1:8799/a`, AMD64 / ARM64 | 0 / 0 | 7.3s / 6.3s |
| the same with a wrong file, AMD64 / ARM64 | 1 / 1, as intended | 4.5s / 3.6s |

QEMU 10.0.13 came from Debian's `qemu-user`, inside a container. The ARM64 system files are from `arm64v8/debian:trixie-slim` (`sha256:e1c0ce43b5e1…`), not the exact Debian image the Dockerfile pins. The first QEMU run failed because those files were missing (Docker wouldn't fetch the pinned image for a second architecture); the results above are from the second.

## Not tested

- The full ARM64 image: building, starting, health check.
- ARM64 on real hardware. Emulation shows that the programs run, not how fast or on which processors.
- Hardware encoding and decoding (NVENC, Quick Sync, VAAPI, AMF, Vulkan) on either architecture. They are listed, not used.
- Codecs, filters and protocols other than the six pairs above. They are listed, not used.
- Real media files.

## Still open

- The pin must be renewed by hand. Take the last build of a month.
- The automatically kept decision lines in `CLAUDE.md` and `AGENTS.md` still name the 15 December build. This branch leaves them alone.
