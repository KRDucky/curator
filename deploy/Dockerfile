# syntax=docker/dockerfile:1
#
# Curator container image. Build from the repository root:
#   docker build -f deploy/Dockerfile -t curator:local .
#
# Base images are pinned by digest; bump the tag and digest together.

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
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

# Static ffmpeg and ffprobe (musl, no shared libraries).
FROM mwader/static-ffmpeg:9.1@sha256:dd09509d8c2152bfa601c8c20e3dd166bde906d37951b9f7e8bbd922267f5ac9 AS ffmpeg

FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG VERSION=dev
LABEL org.opencontainers.image.title="Curator" \
      org.opencontainers.image.description="Self-hosted media manager for TV, anime and movies" \
      org.opencontainers.image.source="https://github.com/KRDucky/curator" \
      org.opencontainers.image.licenses="GPL-3.0-or-later" \
      org.opencontainers.image.version="${VERSION}"

# su-exec drops from root to PUID:PGID in the entrypoint.
RUN apk add --no-cache ca-certificates tzdata su-exec

COPY --from=ffmpeg /ffmpeg /ffprobe /usr/local/bin/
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
