# Curator

A self-hosted media manager for **TV, Anime, Movies and Anime Movies**: one app in place of Sonarr and Radarr, rebuilt from scratch with pyMedusa as inspiration.

Status: **milestone 1** (server skeleton: config, database, job queue, health check, container; see `docs/BUILD-PLAN.md`). Nothing to manage media with yet.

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
