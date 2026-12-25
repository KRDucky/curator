---
date: 2026-12-25T05:02:09.649Z
project: curator
session: 5eb980cf
schema_version: 1
next_steps_count: 5
has_blockers: true
keywords: provider ids, identify, needs you, m4-library, task 8, nfo codec, adopt, parser stripping
headline: Curator Milestone 4 Task 8: provider-ID extraction and conflict reconciliation. Titles are identified by provider IDs, s
---

# Session Handoff Snapshot
> **Generated:** 12/25/2026, 5:02:09 AM

## 🎯 High-Level Objective
* **Goal:** Curator Milestone 4 Task 8: provider-ID extraction and conflict reconciliation. Titles are identified by provider IDs, so a wrong or conflicting tag must never silently adopt the wrong title.

## 📌 Current State & Next Steps
* **Status:** Done. Committed 8e4c9a0 and pushed to origin/m4-library (parent ed90f77, earlier M4 library work, also pushed this session). main untouched at 318c16d. No PR opened; CI has not run on this branch (CI runs only on PRs and pushes to main). Ian approved this commit and push for this task only; it was not a standing approval. Checks: gofmt, go mod tidy, build, vet, staticcheck clean; full race suite passed on PostgreSQL 18; library/metadata/db passed on PostgreSQL 15; 20 s fuzz passed; mutations of key rules each caught by a test. Not run: govulncheck, live metadata providers, a real library. Test containers stopped, scratch copies removed.
* **Blocker:** "None."
* **Next Action:** Codex builds the NFO codec in internal/library/nfo/ (Claude must not implement or modify it)

### Remaining Queue
- [ ] Connect NFO evidence in internal/library/adopt.go (matchFolder and addFiles); these read only path evidence now
- [ ] Open a PR from m4-library when Ian asks, so CI runs
- [ ] Try the adoption flow on a real library (not yet done)
- [ ] Ian to decide the commit trailer model question (Opus 5.5 vs 5.6) and then update CLAUDE.md

## 🛠️ Modified Files Delta
* docs/BUILD-PLAN.md: Task 8 status and notes updated
* docs/DESIGN.md: one-line change
* internal/library/adopt.go: adoption now uses identify results; reworked folder and file matching
* internal/library/films.go: small adjustment for movie identity
* internal/library/identify.go: new; provider-ID evidence, reconciliation, Needs you reasons (803 lines)
* internal/library/identify_test.go: new; identity rule tests (493 lines)
* internal/library/reverse.go: reverse parsing uses stripped names and IDs
* internal/library/reverse_test.go: test updates for stripped names
* internal/parser/episode_parse.go: parse on stripped names
* internal/parser/movie.go: parse on stripped names
* internal/parser/movie_parse.go: parse on stripped names
* internal/parser/movie_releasegroup.go: release group parse on stripped names
* internal/parser/releasegroup.go: release group parse on stripped names
* internal/parser/provider_ids.go: new; ExtractIDs, ExtractPathIDs, StripIDs (383 lines)
* internal/parser/provider_ids_test.go: new; provider-ID parser tests (234 lines)
* testdata/parser/README.md: corpus notes for ID fixtures
* testdata/parser/provider-ids.json: new; ID tag corpus (123 lines)
* testdata/parser/episode-provider-ids.json: new; episode ID fixtures
* testdata/parser/movie-provider-ids.json: new; movie ID fixtures

## 🚫 Failed Approaches (DO NOT RETRY)
* Approach: treat metadata ConflictError from Get as 'title found' → Result: item is empty, nil-item lookup aborted adoption → Lesson: only the title is usable then, never the item
* Approach: take the first search hit for an IMDb ID → Result: ambiguous ID silently adopted → Lesson: compare all hits
* Approach: ignore title-folder anime season IDs when numbering → Result: '01' in a second-season folder landed on S01E01 → Lesson: title-scope season IDs must be considered

## 🔑 Crucial Context & Implicit Rules
* Go 1.27 module github.com/KRDucky/curator, toolchain go1.27.5; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider
* Env: DATABASE_URL required, CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT; container PUID 1000 PGID 1500 UMASK 022; TEST_DATABASE_URL for DB tests (fail in CI)
* Use docker --context default; test containers labelled curator-test=1 and removed after; never touch existing Postgres containers
* Port 5500 busy on mediamouse; manual tests use 5599 (compose override with ports !override)
* Scratch in /mnt/tank/claude-vms/scratch, never /tmp
* Commit/push only when user asks; commit messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>; PR bodies end with Claude Code line
* Container images Debian only, no Alpine
* Untracked .agents/, .claude/, skills-lock.json intentionally left alone
* Commit/push needs Ian's explicit approval each time; a past approval does not carry over
* internal/library/nfo/ belongs to Codex: Claude must not implement or modify that package
* Task 8 scope excluded changes to migrations, metadata identity storage and library models
* Open item: CLAUDE.md commit trailer says Opus 5.5, harness says Opus 5.6; 8e4c9a0 used 5.5, ed90f77 used 5.6; Ian told, not yet decided; keep the existing CLAUDE.md line as is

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
- Decision: parser/provider_ids.go is pure (ExtractIDs, ExtractPathIDs, StripIDs); it only reports, library decides — Reason: keeps identity rules in the domain package; parsers work on stripped names, ReleaseTitle keeps tags
- Decision: library/identify.go Evidence is source-neutral (ID, kind, scope, origin, component, tag); stored in existing parsed jsonb, no migration — Reason: NFO evidence can join path evidence later without schema change
- Decision: every ID on a folder must lead to the same metadata item; conflict, ambiguity, wrong kind, user-removed link, or an ID looked up in vain → Needs you — Reason: a wrong tag must never silently adopt the wrong title
- Decision: IDs with no way to look them up are only noted — Reason: no evidence to act on
- Decision: TMDB/TVDB movie and series namespaces kept separate; refuse when folder name fits the other kind and no other provider backs the ID — Reason: the two providers reuse numbers across kinds
- Decision: untagged series folder counts a file tag only if it appears on two or more files — Reason: one file may carry an episode's ID rather than the series'
- Decision: bare anime number under a season's ID → Needs you when season-relative and absolute readings differ — Reason: numbering can land on the wrong episode
- Decision: recorded files are never rechecked — Reason: preserve verified associations

## 🙋 User Contribution (human-authored)
Ian supplied the Task 8 spec and requirements, and said Codex works from the GitHub repo. Ian approved the commit and push.

## 🙋 User Decisions (made by the human)
- **Commit and push Task 8 (8e4c9a0) to origin/m4-library**
  - Reason: Ian approved this commit and push; not a standing approval
- **Assign the NFO codec in internal/library/nfo/ to Codex**
  - Reason: Ian's split of work; Codex works from the GitHub repo
- **Keep GitHub up to date so Codex has the new information**
  - Reason: Codex reads the repo, not the local checkout

## Summary
Task 8 adds provider-ID handling for files and folders. Parser reads IMDb, TMDB, TVDB, AniDB, AniList, MyAnimeList and Kitsu tags from folder and file names. A folder is adopted on its IDs only when they all lead to the same title. IDs that conflict, are ambiguous, are the wrong kind, were removed by the user, or cannot be looked up go to Needs you with reason and candidates. Parser is pure and only reports; library decides. Evidence is source-neutral so an NFO reader (Codex, in progress) can add evidence without changing the rules. No migration, metadata identity storage or library model changes.

---
*A short hint surfaces on session start; full context loads only if your next prompt matches a keyword above, or via manual `/handoff-resume`. The same record is available as a sibling `.json` file for external tools.*