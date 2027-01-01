# AGENTS.md

Read `CLAUDE.md` first (project rules, stack, layout, design tools), then `docs/DESIGN.md`. Read `docs/PROJECT-CHARTER.md` and `docs/SCOPE-GUARDRAILS.md` before choosing or implementing work; follow their scope, gate and review requirements. The block below is auto-updated by the handoff tool and only adds recent session notes.

Packwright is an optional external download application, not a built-in Curator client. Follow the [external XDCC client contract](docs/SCOPE-GUARDRAILS.md#external-xdcc-client-contract); the older IRC/XDCC mockups do not authorize embedded protocol or transfer code.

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
- Commit/push needs Ian's explicit approval each time; a past approval does not carry over
- internal/library/nfo/ belongs to Codex: Claude must not implement or modify that package
- Task 8 scope excluded changes to migrations, metadata identity storage and library models
- Open item: CLAUDE.md commit trailer says Opus 5.5, harness says Opus 5.6; 8e4c9a0 used 5.5, ed90f77 used 5.6; Ian told, not yet decided; keep the existing CLAUDE.md line as is

### Key Decisions
- Decision: security baseline section in DESIGN.md — LAN app, sign-in by default, only WAN feature reverse-proxy support — Reason: owner wants safe, not paranoid
- Decision: CI GitHub Actions, actions pinned by commit SHA, read-only token, staticcheck 2026.2.2 + govulncheck v1.11.0 by version, tests on a PG 18 service, design tool tests, image build without push — Reason: task 7 + supply-chain hygiene
- Decision: go.mod toolchain go1.27.5 — Reason: govulncheck found GO-2026-7052 (http2) and GO-2026-7038 (encoding/json) in 1.27.4
- Decision: all Docker stages Debian (golang:1.27.5-trixie, debian:trixie-20261123-slim), pinned by digest — Reason: owner banned Alpine 2026-12-16; BtbN binaries need glibc anyway
- Decision: ffmpeg AND ffprobe from BtbN FFmpeg-Builds GPL n9.1, dated autobuild-2026-12-15-12-47, sha256 per arch, ffplay dropped; FFMPEG_MIRROR build arg for local copy — Reason: owner wants all codec support and ffmpeg available even if unused
- Decision: entrypoint drops to numeric PUID:PGID via setpriv --no-new-privs, no named user, UMASK default 022, runs as-is when started non-root — Reason: simpler, no gid clash, nothing needs passwd entry
- Decision: curator -healthcheck flag for HEALTHCHECK — Reason: no curl/wget in image
- Decision: compose bundles postgres:18-alpine unpublished, password from .env, stop_grace_period 45s — Reason: jobs drain up to 30s; Docker default kills at 10s
- Decision: stacked PRs #5 → #6 → #7 — Reason: CI only triggers on pull_request/push to main
- Decision: parser/provider_ids.go is pure (ExtractIDs, ExtractPathIDs, StripIDs); it only reports, library decides — Reason: keeps identity rules in the domain package; parsers work on stripped names, ReleaseTitle keeps tags
- Decision: library/identify.go Evidence is source-neutral (ID, kind, scope, origin, component, tag); stored in existing parsed jsonb, no migration — Reason: NFO evidence can join path evidence later without schema change
- Decision: every ID on a folder must lead to the same metadata item; conflict, ambiguity, wrong kind, user-removed link, or an ID looked up in vain → Needs you — Reason: a wrong tag must never silently adopt the wrong title
- Decision: IDs with no way to look them up are only noted — Reason: no evidence to act on
- Decision: TMDB/TVDB movie and series namespaces kept separate; refuse when folder name fits the other kind and no other provider backs the ID — Reason: the two providers reuse numbers across kinds
- Decision: untagged series folder counts a file tag only if it appears on two or more files — Reason: one file may carry an episode's ID rather than the series'
- Decision: bare anime number under a season's ID → Needs you when season-relative and absolute readings differ — Reason: numbering can land on the wrong episode
- Decision: recorded files are never rechecked — Reason: preserve verified associations

<!-- handoff:learnings:end -->
