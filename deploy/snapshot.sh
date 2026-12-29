#!/usr/bin/env bash
# From deploy/, with the bundled PostgreSQL and ./config bind mount.
set -euo pipefail
umask 077
die() { echo "$*" >&2; exit 1; }
compose() { docker --context default compose "$@"; }
pg() { compose exec -T postgres "$@"; }
validate_key() {
  [[ -f "$1" && ! -L "$1" ]] || die "Missing regular secret.key"
  local size
  size=$(base64 -d < "$1" | wc -c)
  [[ "$size" -eq 32 ]] || die "Invalid secret.key"
}
[[ -f compose.yaml && $# == 2 ]] || die "From deploy/ run ./snapshot.sh save|restore /absolute/new-backup-directory"
dir=$2
[[ "$dir" == /* ]] || die "Use an absolute backup directory outside the checkout"
case "$1" in
  save)
    validate_key config/secret.key
    pg psql -XAt -U curator -d curator -c 'SELECT count(*) FROM goose_db_version' >/dev/null
    mkdir -- "$dir"
    cp -- config/secret.key "$dir/secret.key"
    chmod 600 "$dir/secret.key"
    pg pg_dump -U curator -d curator --format=custom --no-owner --no-acl > "$dir/curator.dump"
    pg pg_restore --list < "$dir/curator.dump" >/dev/null
    (cd "$dir" && sha256sum curator.dump secret.key > SHA256SUMS)
    echo "Saved database and encryption key in $dir. Keep the directory private."
    ;;
  restore)
    validate_key "$dir/secret.key"
    (cd "$dir" && sha256sum curator.dump secret.key | cmp - SHA256SUMS)
    [[ ! -e config/secret.key && ! -L config/secret.key ]] || die "Use a fresh config directory"
    running=$(compose ps -q curator)
    [[ -z "$running" ]] || die "Curator must be stopped"
    objects=$(pg psql -XAt -U curator -d curator -c "SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace")
    [[ "$objects" == 0 ]] || die "Restore requires a fresh empty database"
    pg pg_restore --list < "$dir/curator.dump" >/dev/null
    mkdir -p config
    (set -C; cat "$dir/secret.key" > config/secret.key)
    pg pg_restore -U curator -d curator --single-transaction --no-owner --no-acl < "$dir/curator.dump"
    echo "Restored database and key. Check mounts and environment before starting Curator."
    ;;
  *) die "Choose save or restore" ;;
esac
