# Curator project charter

**Status:** proposed for maintainer approval.  
**Mission:** make Curator the next-generation successor to Sonarr and Radarr: one self-hosted, trustworthy media manager for TV, Anime, Movies and Anime Movies.

Curator should feel like what Sonarr and Radarr would become if their best ideas were reimagined without their historical limitations. The goal is not a clone, a collection of unrelated services, or feature count for its own sake. It is a genuinely better way to discover, organize, acquire, understand and maintain a media library.

## Product promises

- **One application, four first-class libraries.** Shared infrastructure and workflows; independent library roots, profiles, naming, metadata priorities and monitoring. Anime numbering, aliases, cours, specials and linked films must be handled deliberately, not treated as awkward conventional TV.
- **Trustworthy automation.** Users can leave automation running with confidence after an informed cutover. Never risk an existing library to obtain a higher score, make a cosmetic change, or recover a failed job. Ambiguity goes to review, not a guess.
- **Intelligent, explainable decisions.** TRaSH first, Dictionarry second; explicit guide selection, local overrides and transparent changes. Every release decision, skip, rejection, upgrade and import failure has a readable reason and supporting evidence. Distinguish candidate releases from existing files and preserve intentional encodes.
- **Interoperability without fragmentation.** Integrate with established download clients, indexer managers, media servers, request managers and subtitle managers. Preserve documented compatibility and provide a stable native API; never claim complete Servarr compatibility without endpoint-level evidence.
- **Useful and visually exceptional.** An original, cohesive interface that is attractive enough to enjoy opening and useful enough to run a real library from. Design for rapid orientation and then progressive detail, not a wall of metrics or a decorative dashboard.
- **Self-hosted simplicity.** Docker-first, predictable deployment, durable PostgreSQL state, backup and recovery, actionable diagnostics, safe defaults, and no unnecessary services or hardware requirements.

## What better looks like

| Outcome | Evidence |
|---|---|
| A user can retire separate Sonarr/Radarr instances | A representative four-library migration and cutover preserves identity, monitoring, profiles and media; the full acquisition-to-import lifecycle works without the old managers. |
| A user knows why Curator acted | Release test and stored decision trace explain the relevant scores, policy, evidence and rejection or selection; execution agrees with that decision. |
| A user can confidently correct the library | Review, manual import, naming preview, move/copy/hardlink/adopt, and recovery are verified against real disposable files; errors preserve originals. |
| A user sees what matters quickly | Library health, monitored/missing/upcoming titles, download progress, actionable exceptions and their next actions are visible from real server state. A title view gives poster/artwork, descriptions, provider identity, seasons/episodes or movie detail, file quality, monitoring, history and release actions when available. |
| A user can configure the system without editing internal state | Supported settings, provider credentials, root and path mappings, naming, guides, clients, connections and scoped API access have functional forms and understandable validation. Document deployment-only settings separately. |
| Curator is pleasant at scale | Responsive desktop/tablet/phone layouts, accessible keyboard and focus paths, readable hierarchy, bounded network and rendering work, and useful empty, loading, stale, denied and error states. |

### UI and design collaboration

Claude Design and Figma can explore a distinctive visual language and materially improve information architecture. The existing Archive UI, design prototypes and beta handoffs are references and working contracts, not a requirement to preserve every visual choice forever. The maintainer approves replacement visual direction. Design proposals may proceed alongside core implementation; they are not evidence of a shipped feature.

- Prefer a clear hierarchy: a useful overview, a specific actionable problem or decision, then focused detail. Prioritize actual information over vanity counters, filler badges, redundant copy and ornamental charts.
- Keep discoverability and power-user density in balance. Cards and artwork support browsing; accessible tables, filters, search, bulk operations and status explanations support administration. Never hide a necessary action just to simplify a screen.
- Make live versus inferred data apparent (e.g. filename claims versus measured probe results). Show unavailable art, unknown counts or unsupported actions honestly. Never substitute mocked status for live server state.
- Preserve all data contracts, confirmations, root boundaries, credentials, revisions and destructive-operation safeguards through redesign. Use the shared local folder picker; remote client paths remain remote strings. One-time keys stay one-time.
- A design handoff maps each screen/action to an existing or proposed API, identifies unsupported states, specifies desktop/tablet/phone and accessibility behavior, and records acceptance scenarios. Changes to APIs or scope require the owning contributor and maintainer review. Do not build an unrelated frontend stack or replace the working UI merely to match a mockup.
- Use the existing [beta UI handoff](beta-ui/README.md), [contracts](beta-ui/contracts.md) and [verification plan](beta-ui/verification.md) for implementation and regression checks until superseded by approved designs. Functional acceptance precedes visual sign-off; visual exploration can happen in parallel.

## Scope and sequencing

Curator owns media management decisions, library/file lifecycle and integration orchestration. It does not own general-purpose downloading, encoding, subtitle acquisition, indexer management or media playback. A useful companion service should be independently deployable and useful outside Curator. In particular, [Packwright](https://github.com/KRDucky/xdcc-core) is the standalone Go IRC/XDCC download application (its own WebUI, API, queue, and deployment), analogous to Weaver for Usenet. Curator owns release discovery, scoring, dispatch, status reconciliation and library import; it must not embed the XDCC protocol or transfer engine. XDCC integration is an optional follow-on, not a core replacement gate.

The [architectural scope guardrails](SCOPE-GUARDRAILS.md) define the release gates, external service boundary and contributor rules. The [design spec](DESIGN.md) remains the technical source for approved architecture, and the [build plan](BUILD-PLAN.md) governs milestone execution and ownership. This charter does not declare any incomplete feature shipped, change the approved stack, or authorize a new milestone.

**Core completeness before expansion.** Finish the management workflows, prove them end to end, and make them usable before broadening the product. A blocked core workflow takes precedence over a new subsystem.

## Governance

The maintainer owns product scope, major architecture choices, visual direction and release acceptance. Claude, Codex and other contributors implement bounded tasks against current GitHub state. Ideas beyond the current mission are proposals, not permission to implement.

Change this charter or its guardrails only in a deliberate, separately reviewed decision with the rationale, impact and maintainer approval. No automatic waiver through a milestone, mockup, dependency, feature flag or handoff.
