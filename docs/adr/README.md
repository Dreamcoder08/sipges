# Architecture Decision Records

Format: [Michael Nygard ADR](https://cognitect.com/blog/2011/11/15/documenting-architecture-decisions) — context, decision, consequences. One decision per file; superseded ADRs stay and link forward.

| ADR | Title | Status |
|---|---|---|
| [0001](0001-monorepo-and-toolchain.md) | Monorepo and toolchain | Accepted |
| [0002](0002-hexagonal-architecture-and-bounded-contexts.md) | Hexagonal architecture and bounded contexts | Accepted |
| [0003](0003-persistence-and-tenant-isolation.md) | Persistence and tenant isolation | Accepted |
| [0004](0004-identity-and-session-security.md) | Identity and session security | Accepted |
| [0005](0005-processing-ports-and-native-adapters.md) | Processing ports and Go/Rust adapter policy | Superseded by 0032 |
| [0006](0006-frontend-architecture.md) | Frontend architecture | Accepted |
| [0007](0007-http-contract-and-errors.md) | HTTP contract compatibility and errors | Accepted |
| [0008](0008-behavior-contract-corrections.md) | Corrections to Python behavior defects | Accepted |
| [0009](0009-internet-exposure-hardening.md) | Internet exposure hardening | Accepted |
| [0010](0010-google-sign-in.md) | Sign in with Google | Accepted |
| [0011](0011-ontology-links-and-provenance.md) | Ontology, links and provenance | Accepted |
| [0012](0012-observability-and-classification.md) | Observability and classification markings | Accepted |
| [0013](0013-cited-analyst-briefings.md) | Cited analyst briefings | Accepted |
| [0014](0014-automation-and-integration.md) | Automation and integration | Accepted |
| [0015](0015-mobile-first-shell.md) | Mobile-first shell | Accepted |
| [0016](0016-territorial-intelligence-runtime.md) | Territorial intelligence runtime | Accepted |
| [0017](0017-maplibre-deckgl-territorial-engine.md) | MapLibre + deck.gl territorial engine | Accepted |
| [0018](0018-design-system-tokens-and-themes.md) | Design system: semantic tokens, themes and primitives | Accepted |
| [0019](0019-oled-dark-and-conversational-ui.md) | OLED dark theme and a conversational-app visual language | Accepted |
| [0020](0020-sipges-4-situations.md) | SIPGES: related situations, explained alerts and mailbox | Accepted; §1 superseded by 0027 |
| [0021](0021-media-monitoring-and-project-phase.md) | Media monitoring by RSS and project phase weights | Accepted |
| [0022](0022-territorial-operations-dossier.md) | Territorial operations dossier: signals, alerts, actions and commitments by typed links | Accepted |
| [0023](0023-decision-receipts.md) | SIPGES: decision receipts on preventive actions | Accepted |
| [0024](0024-proportional-territorial-practices.md) | SIPGES: proportional practices for territorial risk work | Accepted |
| [0025](0025-postgis-areas-of-influence.md) | Areas of influence around concessions with PostGIS and a geodesic fallback | Accepted |
| [0026](0026-territorial-3d-view.md) | 3D terrain with CesiumJS and open elevation, under the strict CSP | Accepted |
| [0027](0027-sipges-4-only.md) | SIPGES is the only behaviour: the per-project switch is retired | Accepted |
| [0028](0028-cloudflare-workers-hosting.md) | Cloudflare Workers as the host, through Hyperdrive to PostgreSQL | Accepted; backend hosting amended by 0032 |
| [0029](0029-retire-vercel-host.md) | Retire the Vercel host: Workers is the only host | Accepted |
| [0030](0030-external-ai-egress-guard.md) | External AI egress guard: switch, allowlists, pseudonyms and access log | Accepted |
| [0031](0031-conflict-risk-prediction.md) | Conflict-risk prediction: transparent score calibrated on the project's history | Accepted |
| [0032](0032-go-backend-rust-engines.md) | Go backend, Rust engines and tools, TypeScript frontend | Accepted; Rust placement amended by 0034; TypeScript removal amended by 0036 |
| [0033](0033-pdf-text-in-wasm.md) | PDF text through pdf.js on QuickJS in wasm | Accepted |
| [0034](0034-rust-placement-criterion.md) | Rust placement criterion: measured need, not a fixed list | Accepted |
| [0035](0035-local-install-two-api-replicas.md) | Local install: an optional second API behind Caddy, taken in turns with health checks | Accepted |
| [0036](0036-desktop-go-with-bundled-postgresql.md) | Desktop install on the Go API with a bundled PostgreSQL 18 | Accepted |
| [0037](0037-desktop-remote-signed-updates.md) | Remote signed desktop updates over HTTPS with offline Ed25519 trust | Accepted |

Behavioral baseline: [`docs/migration/behavior-contract.md`](../migration/behavior-contract.md).

Vista transversal: [arquitectura TypeScript con Archify](../ARQUITECTURA.md), con las enmiendas vigentes y el estado del ODD.
