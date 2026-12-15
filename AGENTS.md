# AGENTS.md

<!-- handoff:learnings:begin -->
## Session Learnings (auto-updated by handoff)

### Implicit Rules
- Go 1.27 module github.com/KRDucky/curator; pgx v5 stdlib + uptrace/bun pgdialect; goose v3 Provider API; regexp2 for release regex
- Env: DATABASE_URL required (postgres://), CURATOR_PORT 5500, CURATOR_BIND, CURATOR_CONFIG_DIR /config, CURATOR_LOG_FORMAT text|json; TEST_DATABASE_URL for DB tests (skip locally without, fail in CI)
- Test Postgres containers: docker --context default, label curator-test=1, remove after; never touch existing Postgres containers
- Scratch/build dirs in /mnt/tank/claude-vms/scratch, never /tmp
- Edit UI only in design/source/*.dc.html, then python3 -I design/shell.py and design/build_prototype.py (both --check); tests: python3 -I -m unittest discover -s design -p 'test_*.py'; screenshots via /mnt/tank/claude-vms/scratch/curator-ui/shoot.sh (Playwright chromium-1259)
- Commit only when user asks; messages end with Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
- Mockup data is sample data; untracked .agents/, .claude/, skills-lock.json intentionally left alone

### Key Decisions
- Decision: PostgreSQL 15+ only, no SQLite — Reason: owner choice 2026-12-15; startup checks server_version_num
- Decision: uuid PKs holding UUIDv7 via db.NewID() — Reason: sortable, owner choice
- Decision: Docker first — Reason: owner; image is product, updates by image pull (no self-updater), errors name env var/compose lines, container paths, logs to stdout
- Decision: Curator's own UI vocabulary, Shelf/Find/Pipeline sidebar, Queue+Wanted merged into Pipeline, Sonarr terms only as Ctrl K aliases and in compat API — Reason: owner wants non-copy UI
- Decision: settings autosave per field with Undo; big-effect changes preview first — Reason: owner choice
- Decision: no request approval in Curator; roles Admin/Viewer/Service — Reason: owner, Jellyseerr handles requests via Service key
- Decision: design/shell.py stamps sidebar/phone tabs/base CSS into every design/source/*.dc.html; build_prototype.py rebuilds prototype.html from screens.json with per-screen CSS via style#screen-css — Reason: single source, no drift
- Decision: shell.py owns helmet lines by exact match (owned_lines = FONTS+BASE_CSS+SHELL_CSS lines + LEGACY_LINES from pre-2026-12-15 helmets) — Reason: prefix match deleted screen rules like .sb-note, a{...}, h1,h2{...}

<!-- handoff:learnings:end -->
