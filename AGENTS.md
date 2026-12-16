# AGENTS.md

Read `CLAUDE.md` first (project rules, stack, layout, design tools), then `docs/DESIGN.md`. The block below is auto-updated by the handoff tool and only adds recent session notes.

<!-- handoff:learnings:begin -->
## Session Learnings (auto-updated by handoff)

### Implicit Rules
- Go 1.27 module github.com/KRDucky/curator, toolchain go1.27.5; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider
- Env: DATABASE_URL required, CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT; container PUID 1000 PGID 1500 UMASK 022; TEST_DATABASE_URL for DB tests (fail in CI)
- Use docker --context default; test containers labelled curator-test=1 and removed after; never touch existing Postgres containers
- Port 5500 busy on mediamouse; manual tests use 5599 (compose override with ports !override)
- Scratch in /mnt/tank/claude-vms/scratch, never /tmp
- Commit/push only when user asks; commit messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>; PR bodies end with Claude Code line
- Container images Debian only, no Alpine
- Untracked .agents/, .claude/, skills-lock.json intentionally left alone

### Key Decisions
- Decision: security baseline section in DESIGN.md — LAN app, sign-in by default, only WAN feature reverse-proxy support — Reason: owner wants safe, not paranoid
- Decision: CI GitHub Actions, actions pinned by commit SHA, read-only token, staticcheck 2026.2.2 + govulncheck v1.11.0 by version, tests on PG 15 and 18 services, design tool tests, image build without push — Reason: task 7 + supply-chain hygiene
- Decision: go.mod toolchain go1.27.5 — Reason: govulncheck found GO-2026-7052 (http2) and GO-2026-7038 (encoding/json) in 1.27.4
- Decision: all Docker stages Debian (golang:1.27.5-trixie, debian:trixie-20261123-slim), pinned by digest — Reason: owner banned Alpine 2026-12-16; BtbN binaries need glibc anyway
- Decision: ffmpeg AND ffprobe from BtbN FFmpeg-Builds GPL n9.1, dated autobuild-2026-12-15-12-47, sha256 per arch, ffplay dropped; FFMPEG_MIRROR build arg for local copy — Reason: owner wants all codec support and ffmpeg available even if unused
- Decision: entrypoint drops to numeric PUID:PGID via setpriv --no-new-privs, no named user, UMASK default 022, runs as-is when started non-root — Reason: simpler, no gid clash, nothing needs passwd entry
- Decision: curator -healthcheck flag for HEALTHCHECK — Reason: no curl/wget in image
- Decision: compose bundles postgres:18-alpine unpublished, password from .env, stop_grace_period 45s — Reason: jobs drain up to 30s; Docker default kills at 10s
- Decision: stacked PRs #5 → #6 → #7 — Reason: CI only triggers on pull_request/push to main

<!-- handoff:learnings:end -->
