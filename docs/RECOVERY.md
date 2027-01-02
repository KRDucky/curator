# Back up and restore the Compose installation

For existing installations using the earlier Alpine PostgreSQL image, keep that image and data directory together while exporting. The bundled database image remains unchanged for existing installations. A separate fresh installation can use Debian PostgreSQL 18. Restore the logical dump into a fresh data directory when changing images to avoid ownership and locale differences.

**Curator needs PostgreSQL 18 or newer.** On an older external server, dump the database, move the server to 18 and restore it before updating Curator. An older one is refused at startup and not changed.

Use this before importing or upgrading. These commands assume the bundled Compose file, a local Docker default context, Bash, GNU coreutils and the standard config mount. Run them as a user who can read the mounted secret.key. For an external database use your PostgreSQL backup tools and preserve the matching config volume.

## Save a checkpoint

From deploy/, choose a new absolute path on private storage outside the checkout. Let imports finish. For a quiet checkpoint stop only the Curator service, leaving PostgreSQL running.

```sh
docker --context default compose stop curator
./snapshot.sh save /private/backups/curator-before-import
docker --context default compose start curator
```

The script writes a consistent PostgreSQL dump, the encryption key and a checksum file. If it fails, restart Curator and use a new directory for the next attempt. A backup without SHA256SUMS is incomplete.

**Protect this directory like a password vault.** Together the dump and key give access to saved credentials. Use encrypted storage, restrict access and keep a second private copy off the server. Checksums detect accidental damage. Restore only trusted backups. Save your Compose overrides, .env, other config files and media separately. The snapshot does not include media.

## Rehearse recovery

Use a fresh checkout of the same release on an isolated host with no access to active download clients or managers. Use a fresh deploy/.env with POSTGRES_PASSWORD set. Leave config and postgres empty. If testing on the same Docker host, use a unique COMPOSE_PROJECT_NAME, different host ports and separate bind mounts. Do not start two schedulers against the same library.

```sh
cd deploy
docker --context default compose up -d --wait postgres
./snapshot.sh restore /private/backups/curator-before-import
```

Restore requires a stopped Curator service, an empty public schema and no existing config/secret.key. The database restore runs in one transaction. In case of failure, keep the original installation and retry in a fresh location.

Before starting Curator, check the media and download mount paths, ownership and environment overrides. Jobs and sessions are restored too. For a real cutover, stop the old instance before enabling access to external services. Start with `docker --context default compose up -d --build --wait`. Verify sign-in, title and file counts, provider settings and client connections before resuming automation.
