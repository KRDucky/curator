#!/usr/bin/env bash
# Prepare the bundled stack for a first import. Does not invoke Docker.
set -euo pipefail
umask 077
set -C
die() { echo "$*" >&2; exit 1; }
cd "$(dirname "$0")"
[[ $# == 1 || $# == 2 ]] || die 'Usage: ./prepare.sh /absolute/media/parent [host-port]'
[[ -f compose.yaml ]] || die 'Run from a checkout of Curator'
for path in .env compose.override.yaml compose.override.yml config postgres; do
  [[ ! -e "$path" && ! -L "$path" ]] || die "$path already exists. Use the existing installation or a fresh checkout."
done
[[ "$1" == /* && -d "$1" ]] || die 'Supply an existing absolute media directory.'
IFS= read -r -d "" media < <(realpath -ez -- "$1") || die "Cannot resolve the media folder."
case "$media" in
  /|*\'*|*$'\n'*|*$'\r'*|*\\*|*'$'*) die 'Use a specific media folder without quotes, backslashes, dollar signs or line breaks.' ;;
esac
case "$(pwd -P)/" in "$media"/*) die 'Keep the Curator deployment outside the mounted media tree.' ;; esac
port=${2:-5500}
[[ "$port" =~ ^[1-9][0-9]{0,4}$ && "$port" -le 65535 ]] || die 'Choose a host port between 1 and 65535.'
uid=${PUID:-$(id -u)}
gid=${PGID:-$(id -g)}
[[ "$uid" =~ ^[1-9][0-9]*$ && "$gid" =~ ^[0-9]+$ ]] || die 'Set PUID and PGID to a non-root media user and its group.'
project=curator-$(openssl rand -hex 5)
password=$(openssl rand -hex 24)
cat > compose.override.yaml <<'YAML'
# Generated for a new installation. Keep the PostgreSQL image with its data.
services:
  postgres:
    image: postgres:18-trixie
  curator:
    image: curator:${COMPOSE_PROJECT_NAME}
    environment:
      PUID: "${CURATOR_MEDIA_UID}"
      PGID: "${CURATOR_MEDIA_GID}"
    ports: !override
      - "${CURATOR_HOST_PORT}:5500"
    volumes:
      - type: bind
        source: "${CURATOR_MEDIA_PATH:?set CURATOR_MEDIA_PATH in .env}"
        target: /data
        read_only: true
        bind:
          create_host_path: false
YAML
cat > .env <<SETTINGS
COMPOSE_PROJECT_NAME=$project
POSTGRES_PASSWORD=$password
CURATOR_MEDIA_UID=$uid
CURATOR_MEDIA_GID=$gid
CURATOR_HOST_PORT=$port
CURATOR_MEDIA_PATH='$media'
SETTINGS
echo "Prepared $project on port $port. Curator sees $media at /data (read-only)."
echo "From deploy/ run docker --context default compose up -d --build --wait"
