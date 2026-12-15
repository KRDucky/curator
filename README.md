# Curator

A self-hosted media manager for **TV, Anime, Movies and Anime Movies**: one app in place of Sonarr and Radarr, rebuilt from scratch with pyMedusa as inspiration.

Status: **milestone 1 in progress** (config, database and migrations done; see `docs/BUILD-PLAN.md`).

- `docs/DESIGN.md`: architecture and feature spec
- `CLAUDE.md`: instructions for Claude Code
- `design/prototype.html`: clickable UI prototype (open in a browser; sample data)
- `design/screens/`: a screenshot of every screen
- `design/source/`: per-screen mockup markup; each file opens in a browser on its own (via `support.js`)
- `docs/BUILD-PLAN.md`: planned package layout and milestone 1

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
