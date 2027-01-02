# Curator

A self-hosted media manager for **TV, Anime, Movies and Anime Movies**: one app in place of Sonarr and Radarr, rebuilt from scratch with pyMedusa as inspiration.

**In development.** You can [preview and import an existing library](docs/MIGRATE.md) from Sonarr, Radarr or Scryer in the browser or using the container command. The interim browser interface supports local admin setup, sign-in, library search, title tracking, profile selection, file and history inspection, and release testing. Curator can search indexers, send releases to SABnzbd or qBittorrent, follow downloads and import completed files. Automatic searching starts off. [Test one download before switching managers](docs/MIGRATE.md#switch-managers).

**Planned XDCC support:** [Packwright](https://github.com/KRDucky/xdcc-core) is the planned standalone Go download application with its own WebUI, API and deployment. XDCC Core is its reusable protocol engine; the repository remains `KRDucky/xdcc-core`. Curator will integrate with it as an optional external download client, not embed an IRC/DCC engine. The adapter is not implemented yet. See the [integration boundary](docs/SCOPE-GUARDRAILS.md#external-xdcc-client-contract); legacy IRC/XDCC prototype screens predate this decision.

- [Project charter](docs/PROJECT-CHARTER.md) and [architectural scope guardrails](docs/SCOPE-GUARDRAILS.md)
- [Functional beta UI](docs/beta-ui/README.md) and [service access and mount configuration](docs/beta-ui/contracts.md)
- `docs/DESIGN.md`: architecture and feature spec
- `CLAUDE.md`: instructions for Claude Code
- `design/prototype.html`: clickable UI prototype (open in a browser; sample data)
- `design/screens/`: a screenshot of every screen
- `design/source/`: per-screen mockup markup; each file opens in a browser on its own (via `support.js`)
- `docs/BUILD-PLAN.md`: planned package layout and milestone 1

## Running it
For a **fresh checkout** on Linux with Docker Compose 2.24.4 or later, GNU coreutils, Bash and OpenSSL, choose the parent folder containing your media. The helper prepares a private database password, an isolated Compose project, a fresh Debian PostgreSQL 18 instance and a read-only media mount. It refuses existing configuration or data directories. Run as the media owner or set PUID and PGID explicitly.

```sh
cd deploy
./prepare.sh /path/to/media 5500
docker --context default compose up -d --build --wait
```

Open `http://<server>:5500` on your trusted LAN. Change the port argument if needed. The media parent appears as `/data` inside Curator. For example, `/path/to/media/TV` is `/data/TV` in **Import library**. Keep the mount read-only for inspection. After verifying the import and backups, edit `compose.override.yaml` to allow writes when needed and recreate the service. Store the generated files privately and keep the same project name.

Existing installs should keep their database image and configuration. See [backup and recovery](docs/RECOVERY.md) before changing images. For custom deployments, see [the Compose example](deploy/compose.yaml). No image is published yet.

On first launch, open Curator directly from a private network and create the admin account before sharing the address. Sign in with that account to browse the library. Sessions expire after seven days. This build supports a single local admin. Use a direct LAN connection during setup. Curator ignores forwarded headers by default.

To use Curator at home without a password, turn on **No sign-in for local addresses** (`POST /api/v1/sign-in` until its page is ready). Visitors from the internet always need the password. List your reverse proxy first if you have one.

For an HTTPS reverse proxy serving Curator at the site root, open Curator at its direct address and list the proxy IP, as seen by Curator, under Settings → Remote access. Or set `CURATOR_TRUSTED_PROXIES` in the Curator service environment, which replaces that list. Multiple IPs or dedicated proxy CIDRs can be comma-separated. Only trust addresses used exclusively by the proxy. Leave this setting unset if direct clients share that address through NAT. Configure the proxy to overwrite `X-Forwarded-Host` with the public host including any nonstandard port, `X-Forwarded-Proto` with `https` and `X-Forwarded-For` with the actual client IP. For a proxy chain, each subsequent trusted hop must append its peer to the address list. Curator checks the browser origin, uses the nearest untrusted address for login limits and sets secure session cookies over HTTPS. Each forwarded header must appear exactly once. Use one comma-separated address list for multiple hops. Requests where every address belongs to the proxy list are rejected, including a browser that shares the proxy IP. Subpaths and proxy-based single sign-on are unsupported.

**[Back up the config volume with the database](docs/RECOVERY.md).** On first start Curator writes `secret.key` there; provider keys and passwords in the database are encrypted with it, so a database restored without its `secret.key` means entering them again.

Metadata provider keys: TMDB needs your own free API key or read-access token, TVDB v4 your own project key (plus a PIN if it's a subscriber key). Use **Provider keys** in the browser, or put them in `deploy/.env` and uncomment the matching lines (`CURATOR_TMDB_API_KEY`, `CURATOR_TVDB_API_KEY`, `CURATOR_TVDB_PIN`) in `deploy/compose.yaml`. AniList needs no key.

## Current scope

- Import a folder: check the titles found in it, then record the files in place. Review unmatched folders, search providers, and track titles or episodes.
- Bring over Sonarr and Radarr profiles, monitoring choices and history. Scryer currently supplies title inventory only.
- Review release decisions, edit local format scores, and check file counts and missing profiles before switching.
- Configure Prowlarr indexer sync, Jackett, NZBHydra2, Newznab and Torznab feeds, SABnzbd, NZBGet, Weaver and qBittorrent.

Keep your current automation available until you verify the entire download and import cycle. General Sonarr and Radarr API compatibility, additional clients, FileFlows and remote access are design goals. See [the design](docs/DESIGN.md) for the planned scope.

## License
Copyright (c) 2026 Ian Comings.

Curator is free software: you can redistribute it and/or modify it under the terms of the **GNU General Public License** as published by the Free Software Foundation, either **version 3 of the License, or (at your option) any later version** (SPDX: `GPL-3.0-or-later`). It comes with no warranty. See `LICENSE` for the full text.
