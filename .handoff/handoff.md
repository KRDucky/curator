---
date: 2026-12-15T11:41:33.100Z
project: curator
session: d1efcca0
schema_version: 1
next_steps_count: 6
has_blockers: false
keywords: curator, m1-skeleton, shell.py, ui rules, job queue, postgres, docker first, prototype
headline: Curator: self-hosted Go media manager replacing Sonarr/Radarr. Goal: milestone 1 skeleton (config, PostgreSQL layer, mig
---

# Session Handoff Snapshot
> **Generated:** 12/15/2026, 11:41:33 AM

## 🎯 High-Level Objective
* **Goal:** Curator: self-hosted Go media manager replacing Sonarr/Radarr. Goal: milestone 1 skeleton (config, PostgreSQL layer, migrations, job queue, HTTP/health, UI shell, CI, Docker) + finished UI design spec developers build from. Intent: solid, Docker-first, Postgres-backed foundation; UI original (not Sonarr clone), consistent, fast.

## 📌 Current State & Next Steps
* **Status:** Done: M1 tasks 1-4; UI design rework committed+pushed; shell.py fix staged (shell.py, test_shell.py, new .gitignore, CLAUDE.md test-command line, design/__pycache__ untracked). Remaining: commit decision on staged fix; M1 tasks 5-8; owner answers on 5 open UI questions.
* **Next Action:** Ask user whether to commit staged shell.py fix (shell.py, test_shell.py, .gitignore, CLAUDE.md, pycache untrack) and push

### Remaining Queue
- [ ] Get owner answers: add CURATOR_BASE_PATH env var; daily GitHub update check default; replace real indexer names in Indexers sample; header button Secondary while side panel open (Indexers, Users); confirm title-page Files tab removal
- [ ] M1 task 5: HTTP server + /api/v1/health, wire jobs runner into main with ordered shutdown
- [ ] M1 task 6: embedded UI placeholder via go:embed
- [ ] M1 task 7: CI on PG 15 and 18, run design unittest too
- [ ] M1 task 8: Dockerfile (static binary, ffmpeg/ffprobe, tzdata, HEALTHCHECK, PUID/PGID 1000/1500, port 5500) + compose with bundled postgres

## 🛠️ Modified Files Delta
* design/shell.py: OWNED_PREFIXES replaced by LEGACY_LINES + owned_lines(); helmet() keeps any non-exact-owned line (staged)
* design/test_shell.py: new, 4 unittest cases incl. one failing without fix (staged)
* .gitignore: new, __pycache__/ and *.pyc (staged)
* CLAUDE.md: design test command added; BUILD-PLAN sentence moved back to intro (staged)
* design/__pycache__/build_prototype.cpython-314.pyc: untracked (was committed by mistake in 89b1bb4)

## 🚫 Failed Approaches (DO NOT RETRY)
* Approach: literal '?' inside SQL string in bun raw query → Result: args shifted, job tests hung 10 min → Lesson: bun replaces every ?, avoid ? in literals
* Approach: goose default lock retry → Result: concurrent migrate test 15s → Lesson: lock.WithLockTimeout(1,300)
* Approach: trusted agent-written component scripts → Result: one unescaped apostrophe blanked whole prototype → Lesson: node --check every extracted x-dc script
* Approach: prototype built from templates only → Result: screens lost helmet CSS, layout broke → Lesson: carry helmet style per screen
* Approach: screens reading location.hash.slice(1) as state → Result: broke prototype #/Name routing → Lesson: accept only /^#[a-z-]+$/
* Approach: headless Chrome at 375px → Result: min ~500px → Lesson: use iframe harness /mnt/tank/claude-vms/scratch/curator-ui/find/narrow.sh
* Approach: OWNED_PREFIXES prefix match in shell.py → Result: dropped screen-specific CSS → Lesson: exact-line ownership

## 🔑 Crucial Context & Implicit Rules
* Go 1.27 module github.com/KRDucky/curator; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider API; regexp2 for release regex
* Env: DATABASE_URL required (postgres://), CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT text|json; TEST_DATABASE_URL for DB tests (skip locally without, fail in CI)
* Test Postgres containers: docker --context default, label curator-test=1, remove after; never touch existing Postgres containers
* Scratch/build dirs in /mnt/tank/claude-vms/scratch, never /tmp
* Edit UI only in design/source/*.dc.html, then python3 -I design/shell.py and design/build_prototype.py (both --check); tests: python3 -I -m unittest discover -s design -p 'test_*.py'; screenshots via /mnt/tank/claude-vms/scratch/curator-ui/shoot.sh (Playwright chromium-1259)
* Commit only when user asks; messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
* Mockup data is sample data; untracked .agents/, .claude/, skills-lock.json intentionally left alone

## Key Decisions
- Decision: PostgreSQL 15+ only, no SQLite — Reason: owner choice 2026-12-15; startup checks server_version_num
- Decision: uuid PKs holding UUIDv7 via db.NewID() — Reason: sortable, owner choice
- Decision: Docker first — Reason: owner; image is product, updates by image pull (no self-updater), errors name env var/compose lines, container paths, logs to stdout
- Decision: Curator's own UI vocabulary, Shelf/Find/Pipeline sidebar, Queue+Wanted merged into Pipeline, Sonarr terms only as Ctrl K aliases and in compat API — Reason: owner wants non-copy UI
- Decision: settings autosave per field with Undo; big-effect changes preview first — Reason: owner choice
- Decision: no request approval in Curator; roles Admin/Viewer/Service — Reason: owner, Jellyseerr handles requests via Service key
- Decision: design/shell.py stamps sidebar/phone tabs/base CSS into every design/source/*.dc.html; build_prototype.py rebuilds prototype.html from screens.json with per-screen CSS via style#screen-css — Reason: single source, no drift
- Decision: shell.py owns helmet lines by exact match (owned_lines = FONTS+BASE_CSS+SHELL_CSS lines + LEGACY_LINES from pre-2026-12-15 helmets) — Reason: prefix match deleted screen rules like .sb-note, a{...}, h1,h2{...}

## 🙋 User Contribution (human-authored)
Fixed own settings.json comma, rotated GitHub token, chmod 600. Set all product decisions listed in userDecisions. Asked for UI/UX overhaul, commit and push of m1-skeleton, and the shell.py OWNED_PREFIXES fix with a failing-first test.

## 🙋 User Decisions (made by the human)
- **PostgreSQL only, drop SQLite**
  - Rejected: Supporting SQLite and Postgres
- **Native uuid columns holding UUIDv7**
- **Curator's own wording, Sonarr terms as Ctrl K aliases**
- **Merge Queue and Wanted into one Pipeline screen**
- **Autosave settings per field**
- **Leave request approval to Jellyseerr**
- **License GPL-3.0-or-later**
  - Reason: custom xdcc-core tool being built for Curator's XDCC
- **Curator is a Docker-first application**

## Summary
Branch m1-skeleton pushed to origin (KRDucky/curator). Commits: 8bd1f63 config+Postgres layer+goose migrations; f1f0898 DB job queue (SKIP LOCKED, leases, heartbeat, fencing, reaper, kill -9 test); 9f90995 relicense GPL-3.0-or-later; 89b1bb4 UI rework of 57 mockups (7 parallel agents, shell generator, prototype builder, DESIGN.md UI rules + Docker first). Latest: fixed design/shell.py helmet-CSS ownership bug (prefix match dropped screen rules) with exact-line ownership + unit tests; staged, not committed.

---
*A short hint surfaces on session start; full context loads only if your next prompt matches a keyword above, or via manual `/handoff-resume`. The same record is available as a sibling `.json` file for external tools.*