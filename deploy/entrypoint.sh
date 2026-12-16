#!/bin/sh
# Runs curator as PUID:PGID (default 1000:1500), like linuxserver.io images.
# Started as root: takes ownership of CURATOR_CONFIG_DIR for that user, then
# drops privileges. Started with `user:` / --user: runs as given.
set -eu

# `docker run curator -version` passes only flags; run them through curator.
case "${1:-}" in
  -*) set -- curator "$@" ;;
esac

die() { echo "curator entrypoint: $*" >&2; exit 1; }

UMASK="${UMASK:-022}"
case "$UMASK" in
  [0-7][0-7][0-7] | [0-7][0-7][0-7][0-7]) umask "$UMASK" ;;
  *) die "UMASK \"$UMASK\" must be an octal mask such as 022 or 002" ;;
esac

if [ "$(id -u)" != 0 ]; then
  exec "$@"
fi

PUID="${PUID:-1000}"
PGID="${PGID:-1500}"
for v in PUID PGID; do
  eval "val=\$$v"
  case "$val" in
    '' | *[!0-9]*) die "$v \"$val\" must be a number, such as the output of \`id -u\` or \`id -g\` on the host" ;;
  esac
done
if [ "$PUID" = 0 ]; then
  echo "curator entrypoint: warning: PUID=0 runs Curator as root; set PUID and PGID to a normal user" >&2
fi

dir="${CURATOR_CONFIG_DIR:-/config}"
mkdir -p "$dir"
# Only touch what isn't already theirs, so restarts stay fast.
find "$dir" \( ! -user "$PUID" -o ! -group "$PGID" \) -exec chown "$PUID:$PGID" {} + ||
  die "cannot give $dir to $PUID:$PGID; check the volume for $dir in the compose file"

exec setpriv --reuid="$PUID" --regid="$PGID" --clear-groups --inh-caps=-all --no-new-privs -- "$@"
