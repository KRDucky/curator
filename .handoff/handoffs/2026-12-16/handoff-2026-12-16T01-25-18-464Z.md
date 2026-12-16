---
date: 2026-12-16T01:25:18.464Z
project: curator
session: 36f8b949
schema_version: 1
next_steps_count: 5
has_blockers: false
keywords: curator, milestone 1, dockerfile, btbn ffmpeg, ci workflow, puid pgid, stacked prs, health endpoint
headline: Curator (Go + PostgreSQL self-hosted media manager replacing Sonarr/Radarr). Goal: finish milestone 1 skeleton — HTTP se
---

# Session Handoff Snapshot
> **Generated:** 12/16/2026, 1:25:18 AM

## 🎯 High-Level Objective
* **Goal:** Curator (Go + PostgreSQL self-hosted media manager replacing Sonarr/Radarr). Goal: finish milestone 1 skeleton — HTTP server + health, embedded UI placeholder, security baseline, CI, Docker image. Intent: solid, tested, Docker-first foundation before parser work (build step 2).

## 📌 Current State & Next Steps
* **Status:** Done: tasks 5-8 coded, tested locally and in CI, pushed. Remaining: user merges #5 → rebase/retarget #6 to main, mark ready → merge → same for #7. Milestone 1 checkpoint B = all green on main. arm64 image build untested (no arm64 host/CI), only checksum pinned.
* **Next Action:** User merges PR #5 (m1-server); then rebase m1-ci onto main, retarget #6 to main, mark ready; after its merge do same for #7 (m1-container)

### Remaining Queue
- [ ] Ask user to mark five CI jobs as required checks in main branch protection
- [ ] After milestone 1 green on main: start build step 2, release-name parser with test corpus
- [ ] Open design questions: daily GitHub update check default; replace real indexer names in sample data; header button Secondary when side panel open; confirm title page Files tab removal
- [ ] Optional cleanup: /mnt/tank/claude-vms/scratch/btbn-check (verified amd64 tarball; stray root-owned dir from failed bind mount, remove via container)

## 🛠️ Modified Files Delta
* internal/health/health.go: new checker (database, schema, jobs) with failing list
* internal/server/server.go: mux, health route, UI fallback, recoverer, security headers, Run with graceful shutdown
* web/embed.go + web/dist/: embedded placeholder UI with own CSP
* cmd/curator/main.go: serve wiring with ordered shutdown; -healthcheck flag (healthURL, checkHealth)
* cmd/curator/main_test.go: SIGTERM subprocess test, port-in-use, healthURL/checkHealth tests
* internal/config/config.go: redact rewrite (no password leaks)
* internal/jobs/runner.go: Permanent error during shutdown marked failed
* .github/workflows/ci.yml: checks, tests PG15/18, design, image build jobs
* go.mod: toolchain go1.27.5
* deploy/Dockerfile: Debian build/download/runtime stages, BtbN ffmpeg+ffprobe, HEALTHCHECK
* deploy/entrypoint.sh: PUID/PGID/UMASK handling, setpriv
* deploy/compose.yaml: curator + bundled postgres example
* .dockerignore: whitelist go sources, web, entrypoint
* .gitignore: deploy/.env, deploy/config/, deploy/postgres/
* README.md: Running it section
* docs/DESIGN.md: Security baseline section; ffmpeg/ffprobe BtbN row
* docs/BUILD-PLAN.md: done notes tasks 5-8
* CLAUDE.md: security rule; ffmpeg/ffprobe BtbN + no Alpine

## 🚫 Failed Approaches (DO NOT RETRY)
* Approach: mwader/static-ffmpeg on Alpine → Result: worked but owner wanted BtbN → Lesson: use BtbN builds
* Approach: BtbN ffprobe on Alpine runtime → Result: exec not found (glibc-linked) → Lesson: Debian runtime required
* Approach: busybox tar -xJ on BtbN tarball → Result: corrupted data → Lesson: use xz -dc piped to tar
* Approach: downloading BtbN from GitHub on mediamouse → Result: ~33KB/s, HTTP/2 stream resets, 30+ min → Lesson: locally serve verified tarball via python http.server 127.0.0.1:8799 and build with --network=host --build-arg FFMPEG_MIRROR; CI downloads fine
* Approach: push branch expecting CI → Result: no run → Lesson: workflow triggers only on pull_request and push to main; open draft PR
* Approach: running govulncheck locally via go run → Result: blocked by auto-mode classifier → Lesson: rely on CI
* Approach: pgrep -f to find curator process → Result: matched own shell, killed it → Lesson: use PIDs from launch

## 🔑 Crucial Context & Implicit Rules
* Go 1.27 module github.com/KRDucky/curator, toolchain go1.27.5; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider
* Env: DATABASE_URL required, CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT; container PUID 1000 PGID 1500 UMASK 022; TEST_DATABASE_URL for DB tests (fail in CI)
* Use docker --context default; test containers labelled curator-test=1 and removed after; never touch existing Postgres containers
* Port 5500 busy on mediamouse; manual tests use 5599 (compose override with ports !override)
* Scratch in /mnt/tank/claude-vms/scratch, never /tmp
* Commit/push only when user asks; commit messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>; PR bodies end with Claude Code line
* Container images Debian only, no Alpine
* Untracked .agents/, .claude/, skills-lock.json intentionally left alone

## Key Decisions
- Decision: security baseline section in DESIGN.md — LAN app, sign-in by default, only WAN feature reverse-proxy support — Reason: owner wants safe, not paranoid
- Decision: CI GitHub Actions, actions pinned by commit SHA, read-only token, staticcheck 2026.2.2 + govulncheck v1.11.0 by version, tests on PG 15 and 18 services, design tool tests, image build without push — Reason: task 7 + supply-chain hygiene
- Decision: go.mod toolchain go1.27.5 — Reason: govulncheck found GO-2026-7052 (http2) and GO-2026-7038 (encoding/json) in 1.27.4
- Decision: all Docker stages Debian (golang:1.27.5-trixie, debian:trixie-20261123-slim), pinned by digest — Reason: owner banned Alpine 2026-12-16; BtbN binaries need glibc anyway
- Decision: ffmpeg AND ffprobe from BtbN FFmpeg-Builds GPL n9.1, dated autobuild-2026-12-15-12-47, sha256 per arch, ffplay dropped; FFMPEG_MIRROR build arg for local copy — Reason: owner wants all codec support and ffmpeg available even if unused
- Decision: entrypoint drops to numeric PUID:PGID via setpriv --no-new-privs, no named user, UMASK default 022, runs as-is when started non-root — Reason: simpler, no gid clash, nothing needs passwd entry
- Decision: curator -healthcheck flag for HEALTHCHECK — Reason: no curl/wget in image
- Decision: compose bundles postgres:18-alpine unpublished, password from .env, stop_grace_period 45s — Reason: jobs drain up to 30s; Docker default kills at 10s
- Decision: stacked PRs #5 → #6 → #7 — Reason: CI only triggers on pull_request/push to main

## 🙋 User Contribution (human-authored)
Directed scope: approved each commit/push, chose task order, set security stance (LAN, reverse proxy only WAN), required PUID/PGID, chose BtbN ffmpeg, banned Alpine, chose to keep ffmpeg despite size, offered to fetch BtbN build manually.

## 🙋 User Decisions (made by the human)
- **Curator is LAN app, not WAN-facing; keep login; only WAN feature is reverse-proxy support**
  - Reason: solid security without being anal about it
- **Use BtbN FFmpeg-Builds (latest, all supports baked in)**
  - Rejected: mwader/static-ffmpeg
- **No Alpine in images; use Debian/Ubuntu**
  - Reason: Alpine has had security issues lately
- **Keep full ffmpeg and ffprobe**
  - Reason: better to have the function than need it and not have it
  - Rejected: ffprobe only (saves ~179MB)
- **Docker container must support PUID and PGID**

## Summary
Milestone 1 code complete across three stacked PRs. #5 m1-server (task 5 server+health, task 6 UI placeholder, redact/permanent-error fixes, security baseline+headers) ready for review. #6 m1-ci draft (GitHub Actions CI; go.mod toolchain go1.27.5 after govulncheck flagged stdlib vulns). #7 m1-container draft (Debian image, BtbN ffmpeg+ffprobe, PUID/PGID entrypoint, compose with bundled Postgres, -healthcheck flag). CI green on all five jobs. Compose acceptance test passed on mediamouse (healthy vs PG 18.7, clean stop exit 0).

---
*A short hint surfaces on session start; full context loads only if your next prompt matches a keyword above, or via manual `/handoff-resume`. The same record is available as a sibling `.json` file for external tools.*