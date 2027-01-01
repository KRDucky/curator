# Architectural scope guardrails

**Status:** proposed for maintainer approval; complements the [charter](PROJECT-CHARTER.md), [design spec](DESIGN.md) and [build plan](BUILD-PLAN.md). Requirements below are acceptance targets, not assertions that all capabilities exist today.

## 1. Responsibility boundaries

| Domain | Curator owns | External responsibility |
|---|---|---|
| Identity and metadata | Provider adapters, IDs, corroboration, episode mapping, caching, artwork and NFO policy | TMDB, TVDB, AniList and other approved providers supply metadata |
| Library lifecycle | Four library types, monitoring, roots, adoption, import, naming, file validation, history, collections and policies | Filesystem/storage platform provides mounts and storage |
| Search and decisions | Query coordination, RSS, parsing, scores, profiles, guide sync, ranking, trace, dispatch and reconciliation | Indexer managers such as Prowlarr, Jackett and NZBHydra2; direct configured Newznab/Torznab APIs are permitted |
| Downloads | Client configuration, category and path mapping, submission, status, retry safety, completed-download import and cleanup policy | SABnzbd, NZBGet/Weaver, qBittorrent, planned standalone Packwright and other approved clients own fetching, repair, unpacking, seeding and download queues |
| Media inspection | Measure and store actual codec, container, HDR/Dolby Vision, audio, subtitles, quality and integrity; apply policy and naming | Bundled FFprobe/FFmpeg are bounded inspection/validation utilities, not an encoding product |
| External processing | Decide eligibility, optional FileFlows handoff, durable status, validate output, safe reimport and replacement, new probe/naming evidence | FileFlows (approved M8 integration), or a separately approved adapter, owns encode pipelines, CPU/GPU selection, NVENC/QSV/VAAPI/AMF, scheduling and worker infrastructure |
| Playback and refresh | Notify mapped servers of committed changes; scoped APIs and connections | Jellyfin, Plex, Emby, Kodi own streaming, playback, playback transcodes and user media consumption |
| Subtitles | Expose file/metadata state and documented compatibility | Bazarr or equivalent owns finding, downloading and managing subtitles |
| Requests and access | Verified title creation, monitoring policy, scoped service keys, compatibility endpoints, local app auth | Seerr/Jellyseerr/Overseerr own request approval; identity providers and reverse proxies own external access infrastructure |

**Prohibited inside Curator:** native encoding/transcoding pipelines (CPU or GPU), codec conversion recipes, GPU worker farms, media playback/streaming servers, generic downloader or tracker scraper, embedded IRC/CTCP/XDCC/DCC transport, subtitle downloader, central indexer-manager database, container/network management platform, general automation engine. Including a powerful dependency or executable does not authorize implementing those products.

Later specialized acquisition options (XDCC and debrid) and access features (tsnet, OIDC) remain deferred pending core acceptance. The maintainer's XDCC decision on 2027-01-01 supersedes the earlier built-in client design: Packwright is a separate application, not a Curator subsystem. Other built-in transports that would make Curator a general downloader require a separate scope decision. No change to the already-approved LAN security baseline.

### External XDCC client contract

[Packwright](https://github.com/KRDucky/xdcc-core) is the standalone application; XDCC Core is its reusable protocol engine, not a Curator dependency. Packwright owns IRC networks and credentials, channel membership, bot communication and queues, CTCP/DCC negotiation, download scheduling, file transfer, resume/recovery, completed-file finalization, its own persistent state, WebUI and deployment. It must be independently usable without Curator. Curator may use configured packlist/indexer sources for release discovery and scoring, subject to the existing indexer-management boundary, and delegate download execution through an optional versioned API adapter under `internal/downloadclient`. Do not import, vendor or run the XDCC protocol library in Curator, share databases, or require Packwright to start Curator. Do not put IRC credentials, network configuration or DCC ports in Curator.

- Verify Packwright's published API and capabilities before implementation; do not invent endpoint names, a compatibility API, or claim integration is available today. Configure URL, protected API credentials, enabled state, priority, categories and remote path mappings through the normal download-client settings.
- Carry the structured network/channel/bot/pack reference through Curator's existing release and dispatch pipeline. Use stable external job IDs and idempotent submission/correlation where supported; an uncertain response must reconcile before another grab. Distinguish client-local and remote bot waiting states; preserve unknown status and report failures without fabricating progress.
- Apply existing client authentication, category, path mapping, import and cleanup safeguards. Only import finalized files from permitted mapped paths; unknown, failed or interrupted jobs cannot trigger destructive cleanup or duplicate acquisition. Validate pause/resume/cancel/retry/delete semantics against the actual contract and expose only supported actions.
- Before enabling XDCC acquisition, test configuration/auth, search-to-dispatch, duplicate/lost-response recovery, bot rejection/queue waiting, client outage and restart, status updates, finalized-file import and safe cleanup in disposable environments. Curator remains usable with no Packwright configured or reachable. XDCC does not add a prerequisite to G1–G8.
- Curator's UI may offer XDCC release search and external-client status/settings; direct IRC network administration and transfer controls beyond the supported client API belong in Packwright's WebUI. The historical IRC/XDCC prototypes and screenshots are not implementation contracts for the superseded built-in engine; update them during the approved design handoff.

### External processor contract

Keep the planned M8 FileFlows round trip optional and asynchronous. The core app must remain fully usable with no processor configured, no GPU, no access to GPU device nodes, and no external processor available. No internal encoding fallback. Curator may probe and perform bounded read-only decode checks, but must not convert media.

The handoff must use the job identity, recorded source identity and expected output from the design spec; authenticate callbacks, validate mapped/staged paths, reject stale or duplicate results, persist progress, bound retries and timeouts. A failure, incompatible result, lost response or restart must not remove the original or trigger an uncontrolled reacquisition. Replace only after validation and the explicitly configured policy; use the new file's probe data for naming and decisions. Keep a documented reconciliation path for retries and recovery. External integration expansion beyond FileFlows requires approval.

A future dedicated transcoder, if needed, belongs in a separate independently deployable project with its own API, UI, lifecycle and CPU/GPU support. It must be useful without Curator. Do not start such a project as part of a Curator issue.

## 2. Core completeness gates

These gates are all required before describing Curator as a production-ready Sonarr/Radarr replacement or approving unrelated scope expansion. They supplement, not replace, existing milestone criteria. Prioritize functional beta and dependency review order; fix defects in an existing core flow even when a later feature is blocked. The approved FileFlows integration is an opt-in follow-on and not a prerequisite for replacing Arr.

| Gate | Required evidence |
|---|---|
| G1 — Library and metadata | Real end-to-end adopt, scan, refresh, rescan, add, monitor/unmonitor and review for all four libraries. Verified IDs and NFOs, conflicting evidence flagged, anime absolute/cour and linked-film mapping, provider outage/empty episode lists, explicit source-switch preview. Stored title details and artwork visible. |
| G2 — Acquisition and decisions | Automatic and interactive search, configured indexer feeds/sync, RSS where enabled, release selection and rejection with trace, guide choice/sync preview and local score preservation. Real Sonarr/Radarr comparison on pinned corpus with intentional differences documented. Test correct handling of existing intentionally encoded AV1 files versus incoming release policy, HDR/DoVi and unknown attributes; don't infer provenance from codec alone. |
| G3 — Client lifecycle | Real disposable SABnzbd, NZBGet, Weaver (NZBGet API) and qBittorrent workflows: test configuration/auth, category/path mapping, dispatch, follow, failed/uncertain response, resume, import, cleanup and torrent seeding. Unknown state must not trigger duplicate downloads or destructive cleanup. Client-specific behavior and unsupported versions documented. |
| G4 — Library file operations | Live FFprobe, naming tokens and presets, preview/apply and recover/undo where promised; manual folder import via the existing importer with explicit adopt/copy/move/hardlink, matching corrections, selected rows, sidecars and progress/errors. Test stale previews, same-path collisions, path escape, read-only/unavailable mounts, cross-device or failed hardlinks, restart and partial failures. No silent overwrite/delete. Saving a template must never rename files. |
| G5 — Everyday UI | All supported core workflows accessible in the runtime UI, no fake data or dead controls represented as functional. Settings cover library roots, naming, guides/profiles, metadata, indexers, clients, general preferences, connections and API key issue/rotation/revocation; clear distinction for environment-only settings. Shared confined folder picker, useful library overview/title detail, actionable queue and history, visible errors and decision reasons. Desktop/tablet/phone and keyboard checks against real endpoints; approved visual direction and contract preservation. |
| G6 — Interoperability | Demonstrate the supported compatibility subset and existing tools' critical flows with disposable real clients where feasible: indexer manager sync, Bazarr reads, request manager verified additions, target-specific media-server refresh, notifications. Exercise auth scope, key revocation, redaction and retries. Document unimplemented endpoints; don't claim full compatibility based on a status response. |
| G7 — Safe migration and cutover | Sonarr/Radarr and supported Scryer migration scopes documented; actual preview and import on representative data, stable inventory revision, ambiguous matches reviewed, staged/non-mutating review before enabling writes where implemented, duplicate and interrupted import recovery. Preserve profile, monitoring, identity and stated history semantics; explain non-imported data. Verify one full acquisition/import before enabling automation; never run two active managers against the same library. |
| G8 — Operational readiness | Existing CI and applicable parity checks pass, PostgreSQL 18 supported tests with migration up/down/up, production image build and startup, disposable backup/restore of DB plus configuration encryption key, safe restart/job recovery, permissions/secrets/safe defaults and useful health information. Exercise a representative large library, record measured latency/resource behavior and agree limits with maintainer. |

### Gate evidence and release decisions

- Gates are **Open**, **Verified** or **Blocked**, not percent complete. The maintainer approves verification against named, reproducible scenarios on a specific Git SHA; outstanding failures/limitations and evidence links belong in the corresponding milestone/release handoff. A narrower beta may ship with explicit blockers and warnings; it must not claim replacement readiness.
- Verify the complete real workflow across backend, database, file system, external service and runtime UI where applicable. Unit tests, sample screens, mocked APIs, fixture-only browser checks and earlier SHA results are valuable but do not alone close an end-to-end gate. Record skipped or unavailable live checks; an untested required capability remains open.
- Before adding scope outside a current milestone: state the user problem, name a gate it advances (or explain why none), show why an extension or integration cannot solve it, assess dependencies, maintenance, security and failure isolation, and obtain explicit maintainer approval. Approval of one task is not general approval of a new subsystem. The maintainer may explicitly revise the gates; do not silently waive them.
- Priorities: protect existing libraries and fix broken core workflows first; then close core gates; then optimize and add approved follow-on features. Visual exploration can run independently, but cannot divert implementation from unfinished gates or remove core functions.

## 3. Review baseline (2026-12-31)

Reviewed GitHub `main` at `4eb4802296cf7a915a68c9c357e58cb70d2a3a08` (merge of #83), repository layout, README, contributor instructions, design/build plan, beta handoffs, selected backend routes and CI definition. The following is a planning snapshot, not an independent execution/test audit:

- Existing core packages cover parsing, metadata/library, guide and custom formats, decisions, search/indexers, download clients, importer/transfer, jobs, migration, browse, service access and connections. Keep domain logic in those packages rather than duplicating it in UI or handlers.
- [Beta 2](BETA-2-HANDOFF.md) documents the shared NZBGet/Weaver adapter and live-client evidence. The [functional beta UI](beta-ui/README.md) documents working settings, title detail, browsing, API keys and client flows but identifies manual import and naming as browser-contract fixtures. The [service contracts](beta-ui/contracts.md) are explicit about the limited compatible API. Do not relabel these as full workflow coverage.
- Open review branches at inspection: #76 (M5.8 parity), #85 (probe), #86–87 (naming engine then rename), #88 (rename notifications), #89–90 (UI/guide improvements), #91 (staged migration), #92 (anime episode listings) and #93 (optional local auth). Their PR descriptions report progress, not merged capability. Respect their dependencies and ownership; review against the latest branch before changing them.
- The functional beta plan puts migration stability, NZBGet/Weaver, M7 probing/naming, manual folder import and browsing ahead of other milestones. Finish and integrate those flows; do not begin M8 or broaden scope simply because mockups exist. No gate is certified by this documentation change.
- [CI](../.github/workflows/ci.yml) already covers format, vet, module tidy, Staticcheck, vulnerabilities, PostgreSQL 18 race tests, design checks and image build. [Recovery](RECOVERY.md), [migration](MIGRATE.md), [FFmpeg pin](FFMPEG-PIN-HANDOFF.md) and the handoffs supply existing acceptance context. Do not treat CI alone as proof of live integration.
  
## 4. Rules for Claude, Codex and other contributors

### Before implementation

1. Read the charter, these guardrails, `CLAUDE.md`, `AGENTS.md`, the relevant DESIGN/BUILD-PLAN section, current handoffs and GitHub branch/PR state. Use the actual current implementation, not an old prototype or local checkout assumption.
2. Identify the assigned milestone, gate, owner and related PRs/dependencies. State the smallest coherent change, explicit exclusions and acceptance scenarios. Do not touch another contributor's owned package (including the existing NFO ownership rule) or claim an unassigned milestone without coordination.
3. Preserve approved stack/architecture: Go single binary, embedded UI, PostgreSQL-only durable state and queue, versioned goose migrations, existing domain packages and .NET-compatible regex. Preserve Docker-first/security baseline and existing dependency pins. Changes to these are separate decisions, not incidental refactors.
4. Stop and request maintainer direction for conflicting specifications, new external services/subsystems, incompatible API or schema changes beyond the task, changes to product boundaries, or unsafe migration/data-loss risk. Do not remove a previously approved feature unilaterally.

### During implementation

- Deliver a vertical slice: domain behavior, authorization/validation, persisted state, runtime UI where applicable, tests, documentation and actionable failures. Use existing APIs/domain logic rather than parallel implementations. A backend-only prerequisite is acceptable when its UI dependency and gate status are explicit.
- Preserve file integrity: preview before bulk/destructive changes, verify current source and destination, fail closed for ambiguous identity/path/collision, clean up only proven safe files, use durable recovery and avoid duplicate jobs. Keep secrets out of logs, fixtures and responses; test in disposable databases and media, not production.
- Keep real and mock capabilities separate. Route/feature discovery may guard incomplete UI, but a flag or placeholder does not make an operation supported. Do not add buttons that silently do nothing.
- Coordinate contracts with the UI owners, including Claude Design/Figma outputs. Preserve accessibility, naming, path semantics, real data, service keys, validation and failure states; make no scope changes via redesign.
- No speculative abstractions, dependencies, architecture replacement, unrelated cleanup, opportunistic feature creep, or changes to CI that hide failures. Keep generated handoff blocks intact and use repository-established workflow for updating them.

### Review and handoff

Every implementation PR must include the following (documentation-only PRs may mark runtime items not applicable with reasons):

- Intended scope, relevant gate(s), dependencies/ownership and explicitly excluded work.
- Summary of working behavior, affected contracts/routes/migrations and risks, compatibility differences and rollback/recovery if relevant.
- Exact tested SHA/environment, commands, pass/fail/skip counts or results, named regression cases, applicable real integration and browser checks, and known gaps. Follow existing CI, handoff and parity rules; use PostgreSQL 18 where required. Report failed, skipped or unavailable checks transparently. Never present historical or mock results as fresh live evidence.
- For UI changes, evidence of live endpoint behavior, responsive screenshots/checks, keyboard/focus and accessible labels, all error states, and no lost workflows; for migrations/file operations, safety and recovery tests using disposable data.
- Independent cross-review by Claude/Codex when assigned; review latest diff and branch ordering before merge. No contributor may declare its own gate closed without maintainer acceptance.

Only commit or push with Ian's explicit authorization for the current task. Keep working changes on a review branch; do not merge, force-push, bypass checks, operate against production, or publish an image without separate authorization. Keep the existing project instructions, owner decisions and attribution practices; use truthful attribution for work actually performed.

## 5. Required scope question

Before adding any feature: **Does this make Curator better at managing media, or does it turn Curator into another application?**

If it is the latter, integrate with the appropriate external service or defer. A useful feature in the wrong application is still the wrong architecture.
