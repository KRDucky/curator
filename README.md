# Curator

A self-hosted media manager for **TV, Anime, Movies and Anime Movies**: one app in place of Sonarr and Radarr, rebuilt from scratch with pyMedusa as inspiration.

**In development.** You can [preview and import an existing library](docs/MIGRATE.md) from Sonarr, Radarr or Scryer in the browser or using the container command. The interim browser interface supports local admin setup, sign-in, library search, title tracking, profile selection, file and history inspection, and release testing. Download automation is still in progress.

- `docs/DESIGN.md`: architecture and feature spec
- `CLAUDE.md`: instructions for Claude Code
- `design/prototype.html`: clickable UI prototype (open in a browser; sample data)
- `design/screens/`: a screenshot of every screen
- `design/source/`: per-screen mockup markup; each file opens in a browser on its own (via `support.js`)
- `docs/BUILD-PLAN.md`: planned package layout and milestone 1

## Running it
Curator is Docker first. No image is published yet, so build it from a checkout:

```sh
cd deploy
echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)" > .env
docker compose up -d --build
```

Then open `http://<server>:5500`. `deploy/compose.yaml` bundles PostgreSQL and explains each setting. `PUID`/`PGID` (default 1000/1500) set the user Curator runs as; `docker ps` shows the container as unhealthy while the database is unreachable.

On first launch, open Curator directly from a private network and create the admin account before sharing the address. Sign in with that account to browse the library. Sessions expire after seven days. This build supports a single local admin. Use a direct LAN connection during setup. Forwarded headers are ignored and a reverse proxy that changes the browser origin cannot submit forms yet.

**[Back up the config volume with the database](docs/RECOVERY.md).** On first start Curator writes `secret.key` there; provider keys and passwords in the database are encrypted with it, so a database restored without its `secret.key` means entering them again.

Metadata provider keys: TMDB needs your own free API key or read-access token, TVDB v4 your own project key (plus a PIN if it's a subscriber key). Use **Provider keys** in the browser, or put them in `deploy/.env` and uncomment the matching lines (`CURATOR_TMDB_API_KEY`, `CURATOR_TVDB_API_KEY`, `CURATOR_TVDB_PIN`) in `deploy/compose.yaml`. AniList needs no key.

## Highlights
- Go, single binary; PostgreSQL
- TRaSH-Guides custom formats, synced natively, with .NET-compatible regex
- Sonarr/Radarr-compatible APIs, so Bazarr, Prowlarr, Jellyseerr and Recyclarr keep working
- Linked films: movie specials live in the movie libraries, linked to their series
- Movie collections, including whole cinematic universes built from lists
- Categories across all providers (K-Drama, Isekai, Documentary, Kids…) for filtering and search
- FileFlows round trip with ffprobe checks and automatic rename
- Usenet, torrents, debrid and XDCC
- Built-in Tailscale node for remote access

## License
Copyright (c) 2026 Ian Comings.

Curator is free software: you can redistribute it and/or modify it under the terms of the **GNU General Public License** as published by the Free Software Foundation, either **version 3 of the License, or (at your option) any later version** (SPDX: `GPL-3.0-or-later`). It comes with no warranty. See `LICENSE` for the full text.
