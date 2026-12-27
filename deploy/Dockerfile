# syntax=docker/dockerfile:1
#
# Curator container image. Build from the repository root:
#   docker build -f deploy/Dockerfile -t curator:local .
#
# Every stage is Debian (Ian, 2026-12-16: no Alpine). Base images are pinned
# by digest; bump the tag and digest together.

FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/curator ./cmd/curator

# ffmpeg and ffprobe from BtbN's FFmpeg-Builds: the GPL build with every
# codec, demuxer and parser plus external libraries such as dav1d and
# aribcaption (ffplay is left out). Pin the last
# autobuild of a month (never "latest"): BtbN deletes the other daily builds
# after about two weeks, and the image can't be built once its pin is gone.
# Take both checksums from the release's checksums.sha256. The binaries need
# glibc, hence the Debian runtime.
FROM --platform=$BUILDPLATFORM debian:trixie-20261123-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS ffmpeg
ARG TARGETARCH
ARG FFMPEG_RELEASE=autobuild-2026-11-30-12-45
ARG FFMPEG_BUILD=ffmpeg-n9.1-7-gb19b76de55
ARG FFMPEG_SERIES=9.1
ARG FFMPEG_SHA256_AMD64=1baa4ab43583a6c9882e7c7e61ed3bf16f8f09254c9a4265d616c30fe1fdf173
ARG FFMPEG_SHA256_ARM64=4d1269102e02fc809d6564c8c914b955e8210c7cda4a0ae6abaa8601a6388c0f
# Optional mirror holding the same tarball (the checksum is still checked).
ARG FFMPEG_MIRROR=
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
 && rm -rf /var/lib/apt/lists/*
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) arch=linux64; sum=$FFMPEG_SHA256_AMD64 ;; \
      arm64) arch=linuxarm64; sum=$FFMPEG_SHA256_ARM64 ;; \
      *) echo "no ffmpeg build for $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    name="$FFMPEG_BUILD-$arch-gpl-$FFMPEG_SERIES"; \
    base="${FFMPEG_MIRROR:-https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/download/$FFMPEG_RELEASE}"; \
    curl -fsSL --http1.1 --retry 5 --retry-all-errors -C - -o /tmp/ff.tar.xz "$base/$name.tar.xz"; \
    echo "$sum  /tmp/ff.tar.xz" | sha256sum -c -; \
    xz -dc /tmp/ff.tar.xz | tar -x -C /tmp "$name/bin/ffmpeg" "$name/bin/ffprobe" "$name/LICENSE.txt"; \
    install -D -m 0755 "/tmp/$name/bin/ffmpeg" "/tmp/$name/bin/ffprobe" -t /out/bin; \
    install -D -m 0644 "/tmp/$name/LICENSE.txt" /out/LICENSE.txt

FROM debian:trixie-20261123-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
ARG VERSION=dev
LABEL org.opencontainers.image.title="Curator" \
      org.opencontainers.image.description="Self-hosted media manager for TV, anime and movies" \
      org.opencontainers.image.source="https://github.com/KRDucky/curator" \
      org.opencontainers.image.licenses="GPL-3.0-or-later" \
      org.opencontainers.image.version="${VERSION}"

# setpriv (util-linux, already in the base) drops from root to PUID:PGID.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/*

COPY --from=ffmpeg /out/bin/ /usr/local/bin/
COPY --from=ffmpeg /out/LICENSE.txt /usr/share/doc/ffmpeg/LICENSE.txt
COPY --from=build /out/curator /usr/local/bin/curator
COPY --chmod=0755 deploy/entrypoint.sh /usr/local/bin/entrypoint.sh

ENV CURATOR_CONFIG_DIR=/config \
    PUID=1000 \
    PGID=1500 \
    UMASK=022 \
    HOME=/config

VOLUME /config
EXPOSE 5500

# Fails while the database is unreachable or the schema doesn't match, so
# `docker ps` shows the container as unhealthy, not just running.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 \
  CMD ["curator", "-healthcheck"]

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["curator"]
