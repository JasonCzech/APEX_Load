# APEX Load — Competitive Comparison and Migration Reference

**Audience:** internal engineering, product, and evaluators.

APEX Load is a Kubernetes-native HTTP/API load testing platform built on goroutine-based VUsers, an open JSON DSL, and first-class migration paths from enterprise script archives, JMeter, DevWeb, and HAR. It is architecturally cleaner and more usable than LoadRunner Enterprise for day-to-day HTTP/API testing. It trails in correlation intelligence, browser fidelity, offline analysis depth, and battle-tested scale.

This document consolidates all competitor positioning, support matrices, the evaluator summary/trust pack, the REST API comparison, and migration/import reference into one place. The [Migration and Import Reference](#migration-and-import-reference) appendix contains the functional tables (RTS mappings, protocol routing, protocol bundle coverage) that the product's evidence API cites.

---

## Table of Contents

- [Support Matrix](#support-matrix)
- [Per-Competitor Comparison](#per-competitor-comparison)
  - [LoadRunner / LRE](#loadrunner)
  - [Akamai CloudTest](#akamai-cloudtest)
  - [k6](#k6)
  - [NeoLoad](#neoload)
  - [JMeter](#jmeter)
  - [Kobiton](#kobiton)
  - [DevWeb](#devweb)
- [Competitive Parity Areas](#competitive-parity-areas)
  - [Developer Experience](#developer-experience)
  - [Specialized Enterprise Protocols](#specialized-enterprise-protocols)
  - [Packaging, Samples, and Trust](#packaging-samples-and-trust)
- [Gap Analysis](#gap-analysis)
  - [APM Observability Correlation](#apm-observability-correlation)
- [Evaluator Summary and Trust Pack](#evaluator-summary-and-trust-pack)
  - [One-page summary](#one-page-summary)
  - [Evaluator trust pack](#evaluator-trust-pack)
- [REST API Comparison](#rest-api-comparison)
- [Migration and Import Reference](#migration-and-import-reference)
  - [Enterprise Script Archive Routing](#enterprise-script-archive-routing)
  - [Enterprise Archive Runtime Settings Reference](#enterprise-archive-runtime-settings-reference)
  - [Web 2.0 Browser Profile](#web-20-browser-profile)
  - [JMeter Import](#jmeter-import)
  - [DevWeb Import](#devweb-import)
  - [Protocol Bundle Coverage](#protocol-bundle-coverage)

---

## Support Matrix

Evidence last rechecked 2026-08-25. External baselines: Grafana Cloud k6, Tricentis NeoLoad 2025.3, OpenText LoadRunner Enterprise 26.x, and current Akamai CloudTest product/documentation pages.

**Status vocabulary:**

| Status | Meaning |
| --- | --- |
| Supported | Implemented runtime, API, or dashboard workflow with code/test/docs evidence. |
| Partial | Meaningful support; one or more runtime, UX, evidence, or scale claims remain incomplete. |
| Import/review | APEX Load can ingest and preserve the asset, but it is not a full native runtime equivalent. |
| Evidence required | Feature exists; release claims require benchmark, deployment, or external integration artifacts. |
| Gap | No equivalent support today. |
| Non-goal | Should not be claimed without a new product decision. |

### Competitive Parity API Dimensions

These dimensions are returned by `GET /api/v1/system/parity-status` in the `competitive_parity` array. Each maps to a section in this document.

| API dimension | Status | Section |
| --- | --- | --- |
| Developer Script-As-Code Experience | Partial | [Developer Experience](#developer-experience) |
| Managed Scale And Load Zones | Partial | [LoadRunner — load zones](#loadrunner) |
| Authoring, Recording, And Guided Repair | Supported | [Support Matrix — authoring flows](#source-and-authoring-flows) |
| Browser Testing And Client UX Evidence | Partial | [LoadRunner — browser testing](#loadrunner) |
| Analysis, APM, And Root-Cause Integrations | Supported | [APM Observability Correlation](#apm-observability-correlation) |
| Specialized Enterprise Protocol Breadth | Gap | [Specialized Enterprise Protocols](#specialized-enterprise-protocols) |
| Packaging, Samples, And Trust | Partial | [Packaging, Samples, and Trust](#packaging-samples-and-trust) |
| Visual Composition And Timed Tracks | Partial | [CloudTest — composition](#akamai-cloudtest) |
| Streaming Analytics And Safe Result Drill-Down | Partial | [CloudTest — analytics](#akamai-cloudtest) |
| Run-Bound Private-Network Monitoring | Partial | [CloudTest — monitoring](#akamai-cloudtest) |

### Source and Authoring Flows

| Source flow | APEX Load status | Evidence | Remaining gap |
| --- | --- | --- | --- |
| Native APEX Load JSON DSL | Supported | `pkg/dsl`, `/api/v1/scripts`, `docs/DSL_ACTION_REFERENCE.md` | More first-party examples. |
| Dashboard guided script creation | Supported | `ScriptEditor.tsx`, `/api/v1/scripts/authoring/sessions` | Expand packaged demo projects. |
| Enterprise Script Archive HTTP import | Supported | `/api/v1/scripts/import/enterprise-script-archive`, `pkg/convert/enterprisearchive` | Long-tail historical protocol families outside planned scope. |
| TrueClient Mobile Web | Partial | `docs/ROADMAP.md#browser-and-mobile` | Browser VUsers are diagnostic canaries; desktop TruClient parity is out of scope. |
| JMeter plan import | Supported | `/api/v1/scripts/import/jmeter`, `/api/v1/scripts/import/jmeter/support-matrix` | Expand fixture coverage and trend overlays. |
| OpenAPI import | Supported | `/api/v1/scripts/import/openapi`, `pkg/convert/openapi` | Dashboard guided create flow. |
| WSDL import | Supported | `/api/v1/scripts/import/wsdl`, `pkg/convert/wsdl` | Complex XSD payload synthesis remains review-scaffolded. |
| DevWeb import | Supported for import-review scope | `/api/v1/scripts/import/devweb`, `/api/v1/scripts/import/devweb/support-matrix` | Dynamic JavaScript runtime compatibility is review-only. |
| HAR import | Supported | `/api/v1/scripts/import/sample`, `pkg/convert/har` | More guided repair affordances. |
| Raw HTTP / cURL / REST samples | Supported | `/api/v1/scripts/import/sample`, `pkg/convert/sample` | Expand canonical sample projects. |
| Bruno collections | Native HTTP import supported | `/api/v1/scripts/import/bruno/*`, `pkg/convert/bruno` | Runner retired; conversion findings require review before replay. |
| k6 script import/export | Supported for constrained HTTP subset | `/api/v1/scripts/import/k6`, `/api/v1/scripts/export/k6`, `/api/v1/scripts/import/k6/support-matrix` | Broader fixture coverage; APEX Load does not run k6 JavaScript. |
| k6 result import | Supported for summary ingestion | `/api/v1/results/import` | Richer trend overlays after script conversion work. |
| Gatling result import | Supported for summary ingestion | `/api/v1/results/import` | Gatling-specific fixture packs. |
| NeoLoad project import | Gap | — | Demand-gate; prioritize coexistence and result ingestion first. |

### Protocol and Runtime Support

| Capability | APEX Load status | k6 | NeoLoad | Evidence | Remaining gap |
| --- | --- | --- | --- | --- | --- |
| HTTP/HTTPS protocol load (HTTP/1.1, HTTP/2, preview HTTP/3) | Supported (`APEXLOAD_HTTP3=true` for HTTP/3) | Strong | Strong | `pkg/protocol/http`, `pkg/engine`, `docs/guides/HTTP3_AND_QUIC.md` | Publish repeatable density benchmarks. |
| REST / OpenAPI | Supported | Supported | Supported | `/api/v1/scripts/import/openapi` | Dashboard guided create flow. |
| SOAP / WSDL | Supported | Via HTTP scripting | Supported | `pkg/protocol/soap`, `pkg/convert/wsdl` | Complex XSD generation is scaffolded. |
| Java-over-HTTP | Supported | Not primary | Enterprise coverage | `pkg/protocol/java_http` | Enterprise fixtures on demand. |
| Java Vuser (governed JVM runner) | Supported (opt-in local/sidecar runner, Shared JVMs, LR thread mode, AppCDS) | N/A | Enterprise Java | `pkg/javarunner`, `pkg/javasidecar`, `docs/PROTOCOL_SUPPORT.md#java-vuser-execution` | Persistent lifecycle requires Windows Job Object or delegated Linux cgroup v2 subtree. |
| Bruno collections | Native HTTP import supported | N/A | Varies | `pkg/convert/bruno` | Runner retired; canonical source execution unavailable. |
| JMS / broker | Partial (Solace and Azure Service Bus real adapters opt-in) | Extensions | Enterprise | `pkg/protocol/jms` | IBM MQ adapter (`jms-ibmmq`) is registered in mock-only mode; Service Bus requires `-tags jms_servicebus_real`. |
| Kafka / event streaming | Supported (mock default; real adapter opt-in) | Extensions | Enterprise | `pkg/protocol/kafka`, `pkg/convert/asyncapi` | Mock broker + AsyncAPI import; live execution via `-tags kafka_real`. |
| Azure Event Hubs (native AMQP) | Supported (mock default; real adapter opt-in) | Extensions | Varies | `pkg/protocol/eventhubs`, `docs/EVENT_HUBS_HOWTO.md` | Live AMQP execution via `-tags eventhubs_real`; live Azure failover/recovery qualification remains open. |
| Database (SQL) & Network (DNS/TCP/UDP/FTP/SMTP/POP3/IMAP/LDAP) | Supported | Extensions | Enterprise | `pkg/protocol/database`, `pkg/protocol/network` | Oracle 2-Tier thick client and MAPI/Tuxedo remain external-runner or review-only. |
| WebSocket | Supported | Supported | Supported | `pkg/protocol/websocket` | More subscription-protocol fixtures. |
| gRPC | Supported | Supported | Varies | `pkg/protocol/grpc` | Service-specific proto fixtures. |
| Mobile device observer (Appium) | Supported (device observer) | N/A | Mobile integration | `pkg/protocol/appium`, `docs/PROTOCOL_SUPPORT.md#mobile-device-observer-appium` | One real device or simulator per VUser, at most 20 in an observer group, beside HTTP/API load; not high-density mobile UI load. Real devices (iPad or Android) and the device clouds are untested: see [Kobiton](#kobiton). |
| Browser UX canaries | Partial | k6 browser (Playwright-based) | RealBrowser (packaged) | `/api/v1/system/browser-benchmarks`, `docs/ROADMAP.md#browser-and-mobile` | Attach benchmark artifacts before raising density claims. |
| High-density browser load | Non-goal until evidence | Resource intensive | Packaged sizing guidance | — | Do not claim without hardware-specific benchmark evidence. |
| SAP GUI / Citrix / Oracle Forms | Gap / non-goal | Not core | Packaged | — | Complete demand assessment first. |

### Load Modeling, Execution, and Operations

| Capability | APEX Load status | Evidence | Remaining gap |
| --- | --- | --- | --- |
| Open + closed workload, pacing, think time | Supported | `pkg/engine/open_workload.go`, `pacing.go` | Benchmark-backed goal evidence. |
| Staged ramps and arrival modeling | Supported | `pkg/engine`, `/api/v1/scenarios/validate-load-model` | Published benchmark evidence. |
| Thresholds, SLAs, release gates | Partial | `docs/ROADMAP.md#runtime-telemetry-sla`, archive report endpoints | First-class dashboard authoring for checks/thresholds. |
| Distributed execution | Supported | `pkg/api/distributed_execution_backend.go`, `/api/v1/fleet/load-zones` | Publish benchmark envelopes per named self-hosted load zone. |
| Scheduling and governance | Supported | `/api/v1/scenarios/{id}/schedules`, `/api/v1/schedules/health` | External environment calendar/conflict evidence. |
| Auth, RBAC, audit, service accounts | Supported | `docs/AUTH_RBAC_OPERATIONS_RUNBOOK.md`, `/api/v1/auth/access-matrix` | Native SAML out of scope; trusted-header/OIDC is the path. |

### Monitoring, Reporting, and Evidence

| Capability | APEX Load status | Evidence | Remaining gap |
| --- | --- | --- | --- |
| Live metrics and WebSocket | Supported | `/api/v1/ws`, `/metrics`, dashboard Monitoring page | More operator dashboards as release evidence. |
| OpenTelemetry and Prometheus | Supported | `/metrics`, `/api/v1/integrations/apm/profiles` | More provider setup guides. |
| Archive reports and comparison | Supported | `/api/v1/tests/{id}/archive/report`, `/api/v1/tests/{id}/archive/comparison` | More profile-specific export fixtures. |
| External result ingestion | Supported | `/api/v1/results/import` | Richer release trend overlays. |
| Root-cause and augmented analysis | Supported | `/api/v1/tests/{id}/archive/root-cause`, `/api/v1/integrations/apm/profiles` | Deeper vendor-specific causal scoring. |

### Competitive Claim Rules

1. A claim can be marketed as **Supported** only if it appears as such in this matrix and has code/test/docs evidence.
2. **Partial** items can be demonstrated, but demos must include the remaining gap.
3. Browser feature support and browser density claims are separate. Browser canary support does not imply high-density browser load.
4. k6 compatibility means import/export or result ingestion only — APEX Load does not run k6 JavaScript.
5. NeoLoad SAP GUI / Citrix / Oracle Forms parity is a gap/non-goal unless a customer-backed decision changes it.
6. Benchmark claims require reproducible artifacts with hardware, generator class, protocol mix, and run metadata.
7. Native mobile is observer-scoped: APEX Load measures devices beside the load and does not make load with them. The device observer is supported within that scope; native mobile automation as a whole is Partial. Say that real devices (iPad or Android), BrowserStack and Kobiton are untested until they have been run.

---

## Per-Competitor Comparison

### Akamai CloudTest

**Positioning:** APEX targets CloudTest outcome parity: preserve high-value
composition, execution, analytics, monitoring, automation, and migration
workflows using APEX's scripts, scenario groups, collectors, archives, and
Kubernetes-native capacity model. It does not copy CloudTest repository types or
its Band/Maestro/alpha-instance architecture. The canonical status and evidence
ledger is [CloudTest outcome parity
roadmap](ROADMAP.md#cloudtest-outcome-parity) and is also published by
`GET /api/v1/system/parity-status`.

Current official evidence confirms visual composition, reusable Clips,
automated Grids, Preview Mode, adjustable live load, live analytics, multi-CDN
testing, HLS/HDS/CMAF claims, SCommand automation, and Word/HTML reporting. The
[CloudTest HTTP target documentation](https://techdocs.akamai.com/cloudtest/docs/edit-target-information)
also documents HTTP/2; APEX must not claim CloudTest lacks it.

| Outcome | CloudTest | APEX Load now | Status / decision |
| --- | --- | --- | --- |
| HTTP/2 load | Documented target option | Native HTTP protocol support | **Supported / parity** |
| Visual multi-track composition | Compositions, Tracks, Clips, timing | Scripts are reusable clips; scenario groups carry active-time offsets, round-trip through the draggable composition timeline, and use overlap-aware launch admission; richer track editing remains | **Partial** |
| Conditional and parallel containers | Repository control elements | If/loop, ordered CEL switch, and project-gated bounded parallel execution exist with isolated protocol instances, deterministic extraction namespaces, replay, and safety admission | **Partial** |
| Page/resource execution | Page and resource hierarchy | HTTP document action already loads static/dynamic resources and emits network entries; typed page hierarchy remains | **Partial** |
| Preview and live ramp adjustment | Preview Mode and adjustable load | Tentative runtime-adjustment preview and apply are implemented | **Supported** |
| Regional live analytics | Location dimensions and live dashboards | Bounded `by_region` is carried through local/distributed live metrics, archives, and the regional activity view; geographic polish remains | **Partial** |
| Message drill-down and waterfall | Request/response and waterfall analysis | The transaction archive supports bounded success/detail capture, regional/hierarchy filters, redacted inspection, and network waterfalls; formal annotation phases remain | **Partial** |
| Shared dashboards | Composable dashboards and slideshows | Versioned project dashboards support optimistic revisions, bounded analytics definitions, save/import from private workspace drafts, and viewer-visible shared reopening; Grafana imports remain intact | **Supported** |
| Private infrastructure monitoring | CloudTest monitors | Signed run-bound Linux/Prometheus collector jobs, retry spooling, durable samples and archive overlays exist; additional connectors remain | **Partial** |
| Elastic cloud grid | Automated multi-cloud Grid | Kubernetes/KEDA, Azure and AWS capacity backends exist; fenced prepare mode reuses these backends; all-target acceptance and capacity/spot policy remain | **Partial** |
| HTTP media streaming | HLS/HDS/CMAF and multi-CDN marketing claims | Streaming-response pacing exists; bounded HLS/DASH playback metrics remain | **Partial** |
| CLI and transaction thresholds | SCommand repository/run/monitor/report workflows | Run/wait/status, JSON/JUnit, global and exact archived transaction rules, and library export/import exist; run-bound monitor, preparation and analysis verbs are implemented | **Partial** |
| Report output | Word/HTML and widget image/CSV export | HTML/PDF/DOCX/CSV/JSON/JSONL/Parquet exist; report charts export accessible CSV/SVG, while remaining operational charts still need the shared export wrapper | **Partial** |
| Native mobile automation | TouchTest remains in current terminology | Appium device observer (`protocol: "appium"`, one real device or simulator per VUser beside HTTP load, at most 20 in an observer group) plus browser mobile emulation. TouchTest assets import as review evidence only. High-density mobile UI load, an APEX-owned device lab and TouchTest playback remain out of scope | **Partial / observer-scoped** |

#### CloudTest outcome-parity implementation rules

- A CloudTest Clip maps to a stored APEX script referenced by a scenario group.
  Do not add a generator-side repository lookup or runtime `call_script` without
  a fixture proving irreducible nested launch semantics.
- Extend `/archive/transactions` and the current inspector; do not create a
  duplicate message archive/viewer.
- Add hierarchy to the existing HTTP resource loader; do not add a duplicate
  Page transport action.
- Keep optional message-detail capture independent from
  `error_handling.snapshot_on_error`, and never globally broadcast bodies.
- Extend the restricted-network collector for monitors. The controller must not
  dial arbitrary customer endpoints.
- Spot capacity uses an availability-oriented on-demand floor and spot ceiling;
  no non-spot alpha role exists in APEX's topology.
- HDS, raw OpenStack VM provisioning, CA Introscope, unrestricted commands, and
  arbitrary imported JavaScript are demand-gated or non-goals.

**Evidence/fixture gate:** current docs establish product outcomes, not export
wire shapes. XML/ZIP mappings remain provisional until sanitized,
dependency-complete exports prove them. Each recognized import element must be
classified `executable_exact`, `executable_bounded`, `blocked_draft`, or
`rejected`.

### LoadRunner

> Source: June 2026 repository reality-check across the protocol support matrix, import coverage docs, API comparison, and evaluator trust pack. Deliberately unvarnished. Protocol breadth is excluded from this comparison — APEX Load is treated as having sufficient protocol coverage.

**One-line verdict:** APEX wins on architecture and day-to-day usability; LRE wins on migration intelligence, analysis depth, and battle-tested scale.

> **REST API / integration layer:** for a focused comparison of the programmable surface (auth, versioning, streaming, test-as-code, results extraction, CI/webhooks) and the bidirectional API gap analysis, see [REST API Comparison](#rest-api-comparison). The rows below cover product capability; that section covers the API layer.

#### Capability Matrix

Legend: **▲ APEX leads** · **= parity** · **▼ APEX trails** · **▼▼ APEX trails badly**

**Authoring and Recording**

| Capability | APEX | LRE 26.x | Verdict |
| --- | --- | --- | --- |
| Script authoring UI | Web editor, multi-protocol, single pane | Thick-client VuGen, protocol-specific | **▲** |
| HTTP/WS recording | MITM proxy, TLS, WS frames, binary/compressed, cookies | VuGen recorder (mature) | **=** |
| Browser/SPA recording | Embedded **DOM-aware record/replay** (Playwright-Go + CDP): shadow-piercing capture, ranked selectors + replay self-heal, sections/transactions, device emulation, conditional HAR (proxy recorder remains for HTTP/WS) | TruClient DOM-level record/replay | **▼** (DOM recorder shipped; TruClient still ahead on at-scale browser replay maturity) |
| Script format | Open JSON DSL | Proprietary C/JS VUser | **▲** |
| Import from other tools | LR, JMeter, Postman, OpenAPI, WSDL, DevWeb, HAR, cURL | LR-native; limited import | **▲** |

**Correlation**

| Capability | APEX | LRE 26.x | Verdict |
| --- | --- | --- | --- |
| Auto-correlation | Response-family rule packs, replay-failure detection, stale-literal evidence, and guided/batch repair (`pkg/convert/correlate/`) | Full rules engine per protocol + design studio + learning from record/replay | **▼** |
| Correlation depth | Improved for HTTP/API, HTML, JSON, XML/SOAP, redirects, WebSocket, and JMS IDs; still narrower than VuGen | LRE's defining moat | **▼** |

**Load Modeling and Execution**

| Capability | APEX | LRE 26.x | Verdict |
| --- | --- | --- | --- |
| Open + closed workload, pacing, think time | Implemented incl. arrival-rate scheduler | Implemented | **=** |
| Goal-oriented mode | First-class | First-class | **=** |
| Live VUser scaling / pause-resume / duration adjust | Smooth, API-driven, transaction-integrity-preserving | Possible mid-run but heavier | **▲** |
| Distributed execution | Real gRPC multi-generator fleet | Controller + LGs (mature) | **=** |
| Region / load-zone distribution | Named self-hosted load zones and weighted geo/pool workload distribution (`/api/v1/fleet/load-zones`, `/api/v1/fleet/pools`, `assignment`, `by_region` metrics); no managed SaaS cloud LGs | Named hosts/locations, managed cloud LGs | **▼** (managed SaaS LGs and per-zone benchmark envelopes) |

**Analysis and Reporting**

| Capability | APEX | LRE 26.x | Verdict |
| --- | --- | --- | --- |
| Offline analysis depth | Archive report/comparison plus merged graph and transaction drilldown (`/api/v1/tests/{id}/archive/analysis`); still lighter than Analysis | Analysis: graph merge, page diagnostics, deep drill-down | **▼** |
| Multi-run trending | Release trend cards; `GET /api/v1/releases/{id}/trend` | Rich trend reports | **▼** |
| Report output | HTML + archive comparison + baseline pin + executive/engineer PDF and DOCX; custom templates remain narrower | HTML/PDF/Word, custom templates | **▼** |
| Open results format | Parquet/JSONL | Proprietary .lrr/.lra | **▲** |
| Root-cause | Deterministic correlation summary | APM-correlated diagnostics | **▼** |

**Enterprise and Governance**

| Capability | APEX | LRE 26.x | Verdict |
| --- | --- | --- | --- |
| AuthN/SSO | OIDC + trusted-header | LDAP/SAML/SSO | **=** |
| RBAC + service accounts + audit | Implemented | Domains/projects/roles | **=** |
| Scheduling | Cron + approvals + blackout windows | Timeslot/calendar reservation | **=** |
| Notifications | Slack/Teams/Dynatrace/generic JSON webhooks with bounded retries; no email | Email + integrations | **=** |
| Secrets / PKI | Project secret providers (`env`, encrypted store with master-key/Azure Key Vault/AWS KMS wrapping, Azure Key Vault, AWS Secrets Manager) + controller↔generator gRPC mTLS & HTTP client certs; no native CyberArk/HashiCorp Vault adapter | CyberArk/Vault, client certs | **▼** (CyberArk / HashiCorp Vault native adapters) |
| CI/CD ecosystem | GitHub Actions, signed canonical action, JUnit/JSON; no maintained cross-platform marketplace plugins | Maintained Jenkins/ADO plugins, Git sync | **▼** |

**Architecture and Scale**

| Capability | APEX | LRE 26.x | Verdict |
| --- | --- | --- | --- |
| Engine efficiency | Goroutine-per-VUser, KEDA autoscaling + StatefulSet generator fleet | Process/thread VUsers on LG VMs | **▲** |
| Single pane of glass | Author → run → analyze → admin in one web app | Three tools: web portal + VuGen + Analysis | **▲** |
| Proven scale | No benchmark artifacts for 10k/50k targets | Decade-hardened, reference-scaled | **▼** |
| Persistence | SQLite default; Postgres via pgx (unproven at scale) | Enterprise DB-backed | **▼** |

#### Honesty Corrections

These overstatements existed in earlier docs and are now corrected:

1. **AI/LLM generation** — the default provider is `deterministic-local` (`pkg/api/ai_assistance.go`). No OpenAI/Azure/Anthropic client is wired. Describe as governed deterministic assisted-authoring with external LLM policy-gated.
2. **Storage stack** — SQLite is the runtime default; PostgreSQL (via `pgx`) is an optional enterprise backend (unbenchmarked at high scale), Redis/Valkey is optional for HA live state, and run archives write to the local filesystem by default with optional S3, Azure Blob, and GCS backends.
3. **Browser parity** — browser VUsers are diagnostic canaries for *load execution* (not RealBrowser-class high-density browser load). The *recorder/replay* is now a first-class **DOM-aware** embedded recorder (Playwright-Go + CDP) with selector self-heal — the "proxy-only, no DOM capture" caveat no longer applies.
4. **Scale targets** — 10k VUsers/pod and 50k total are design targets with no published benchmark artifacts.
5. **OpenTelemetry** — controller/generator binaries provide opt-in OTLP traces for API requests, test lifecycle/orchestration, sampled engine actions, and controller↔generator gRPC; W3C context continues into HTTP requests to the system under test. OTel metrics/log export and desktop OTLP export are not implemented.

#### Prioritized Gaps (LoadRunner parity)

| Priority | Gap | Effort |
| --- | --- | --- |
| P0 | Correlation intelligence — broaden response-family fixtures and UI-assisted medium-confidence review | M |
| P0 | CI/CD ecosystem — maintained marketplace plugins, Git script sync | M |
| P1 | Offline analysis depth — multi-run trend polish and report profile hardening | M |
| P1 | Benchmark evidence — publish one reproducible density benchmark | S–M |
| P2 | RealBrowser-class high-density browser **load** (DOM-aware record/replay already shipped; at-scale browser VUsers remain canary-scoped) | L |
| P2 | Publish per-load-zone benchmark envelopes (named load zones, weighted geo/pool distribution, and `by_region` metrics are shipped) | S–M |
| P3 | Enterprise hardening — CyberArk/HashiCorp Vault secret adapters (Azure Key Vault, AWS Secrets Manager, and gRPC mTLS are shipped) and hard quota enforcement | M each |

---

### k6

**Positioning:** APEX Load competes as a Kubernetes-native self-hosted platform with open telemetry, auditable archives, and strong import paths. It does not claim JavaScript compatibility or drop-in k6 portability.

**Where APEX leads k6:**
- Protocol breadth (SOAP, Java-over-HTTP, JMS, Kafka, WebSocket, gRPC native)
- Single-pane authoring + execution + analysis + admin
- Enterprise Script Archive/JMeter/HAR migration paths
- Governed scheduling, RBAC, and audit out of the box for self-hosted

**Where APEX trails k6:**
- JavaScript-first scripting familiarity and community ecosystem
- Grafana Cloud managed infrastructure / load zones
- Extension ecosystem and CLI usability
- Published developer-facing examples and quick-start materials

**Do not claim:**
- Drop-in k6 or JavaScript-runtime compatibility; APEX Load supports only the tested static HTTP import/export subset
- High-density browser load parity until benchmark evidence exists
- Managed SaaS control plane

---

### NeoLoad

**Positioning:** APEX Load offers stronger migration paths from LoadRunner, more transparent DSL scripting, and Kubernetes-native self-hosting. NeoLoad wins on specialized enterprise protocol breadth (SAP GUI, Citrix, Oracle Forms), established deployment history, and packaged APM/analysis integration maturity.

**Where APEX leads NeoLoad:**
- Open JSON DSL vs proprietary project format
- Enterprise Script Archive/JMeter/HAR migration paths
- Goroutine-based engine efficiency
- Single-pane web experience

**Where APEX trails NeoLoad:**
- SAP GUI, Citrix, Oracle Forms, desktop UI protocols (gap/non-goal)
- Packaged APM correlation and analysis depth
- Established enterprise deployment benchmarks
- RealBrowser-class browser load (APEX browser VUsers are canaries only)

---

### JMeter

**Where APEX leads:**
- Modern web dashboard; no XML test plan editing
- Kubernetes-native execution; no per-generator JVM tuning
- First-class migration path from JMeter (`.jmx` import → DSL with support matrix review)
- Parquet/JSONL archives; better pipeline integration

**APEX JMeter import status:** Supported. See [JMeter Import](#jmeter-import) for details. Result import for trend centralization is also supported via `/api/v1/results/import`.

---

### Kobiton

**Positioning:** Kobiton is a real-device cloud: it runs an app on real phones and tablets and records what happens there. Its pages describe scripts and HAR files for load tools (JMeter, k6 and NeoLoad), and name no load generator of its own. APEX Load generates the load and measures a few devices beside it, in the same run and report. The two can work together: with the `kobiton` device provider, a device observer opens its session on a Kobiton device.

**What was tested.** iPad support was checked on a simulated iPad only, Android support on emulators only, and lists of several iPads against a fake server only. The `kobiton` and `browserstack` providers are written from public documentation and tested against fake servers only. No real iPad, no real Android device and no live cloud account has been used yet.

Statements about Kobiton come from the pages listed in [Device provider capabilities](guides/DEVICE_PROVIDER_CAPABILITIES.md#sources) (read 22 December 2026) and from Kobiton's [mobile performance testing](https://kobiton.com/capabilities/mobile-performance-testing/) and [scriptless test automation](https://kobiton.com/capabilities/scriptless-test-automation/) pages (read 24 December 2026). None was checked on a live account.

#### What APEX Load measures on a device

This table shows what a device observer gives on an iPad and on Android. The [user guide](APPLICATION_USER_GUIDE.md#measuring-a-real-device-under-load) has the details.

| Outcome | On an iPad | On Android |
| --- | --- | --- |
| Step time to the next screen | Yes. A step whose next screen was already there passes, but is not timed | Yes |
| App launch time, cold and warm | Yes, until an element you name can be found. iOS gives no launch time of its own to compare with | Yes, with Android's own launch time beside it when Android reports one |
| Crashes | Yes, when the script names the app (`appium:bundleId` or an App ID) and APEX Load has seen it in front: it sees that the app stopped. It reads the reason from the iOS log only on your own Appium server, not on a device cloud | Yes, from the device log, with the exception |
| Freezes | Only on request: off by default, on your own Appium server only, with XCUITest driver 12.22.4 or later. Otherwise the report says "not measured on iOS" | Yes, "not responding" (ANR) events from the device log |
| CPU and memory of the app | **Not measured** | Yes |
| Battery | The level only; a simulator reports none | Level and temperature |
| Network bytes, janky frames | **Not measured** | Yes; the bytes are the whole device's, not the app's. Frames, and the temperature above, only with the `local` and `kobiton` providers |
| Video of the screen | Yes, off by default. On your own Appium server a real iPad needs iPadOS 18 or newer and a tunnel on the Mac | Yes, off by default |
| Whole device log | **Not kept** | Yes, off by default |
| Device timeline | Yes: a lane for each device under the load graphs of the run report | Yes |
| Report section | Yes: **Device experience**, in the Engineer and Audit profiles and the exports | Yes |
| SLAs | A built-in target of 2 seconds for screen changes, targets of your own for steps and launches, and device SLAs on crashes and battery drop; on freezes only with the check above | The same, and device SLAs on freezes, memory, CPU and janky frames |
| Baselines | Step and launch times (P90) can be judged for each device, with at least 100 timed samples on each side. Crash counts are only listed: use a device SLA to fail a run on crashes | The same; the memory maximum is listed too |
| Several devices in one run | Up to 20 in an observer group, one VUser each | The same |

Device metrics are on by default for every provider except Generic, which is the default provider: turn on **Device metrics** there. With `local`, frames and temperature also need Appium started with `--allow-insecure=uiautomator2:adb_shell`.

On BrowserStack and Kobiton the video is the cloud's own recording, which APEX Load downloads after the session.

#### What Kobiton has and APEX Load has not, or leaves to it

- **The devices.** APEX Load has no device lab. The device is yours, on your own Appium server, or a cloud's.
- **Network capture on the device.** Kobiton documents a HAR capture, on dedicated devices only. A device observer captures no traffic, and APEX Load does not fetch the cloud's capture.
- **Load scripts from the device's traffic.** Kobiton's page describes scripts for JMeter, k6 and NeoLoad made from the captured payloads. APEX Load can record an app's traffic from a phone or tablet through its own recording proxy and make a load script from it (Recording Studio, **Phone or tablet**), or from a HAR file that you import. Apps that do not trust the proxy's certificate cannot be recorded, which is most Android apps. It makes no script from a device observer's session, and does not fetch the cloud's capture.
- **Device log.** Kobiton documents a downloadable device log for a session. APEX Load keeps none for an iPad and does not fetch the cloud's.
- **Device metrics in the cloud's own session page.** Kobiton documents memory, CPU, network, battery and temperature, for its `xium` runtime. APEX Load does not read them, so an iPad on Kobiton gets no CPU or memory in the APEX Load report.
- **Frame rate.** APEX Load measures no frame rate. On Android it has the share of janky frames and the P90 frame time; on an iPad it has neither. The metrics Kobiton documents on the pages we read do not include it either.
- **Scriptless authoring.** Kobiton's page describes making a test, and an Appium script, from a manual session. APEX Load records no device steps: you write them in the script editor or as JSON.

**Do not claim:**

- That a real device (iPad or Android), Kobiton or BrowserStack has been tested, until it has been
- CPU, memory, frame or network figures from an iPad
- High-density mobile UI load, or a device lab
- That APEX Load replaces Kobiton for functional or manual device testing

---

### DevWeb

DevWeb (OpenText's JavaScript-based HTTP testing engine) overlaps heavily with APEX Load's HTTP/WebSocket/gRPC protocol coverage. The key differentiator is runtime model: APEX Load uses Go goroutines rather than a JavaScript VM.

**Coverage:** APEX Load's HTTP, WebSocket, and gRPC protocols cover DevWeb's core transport scenarios natively. A DevWeb `.js` script import path converts DevWeb constructs to APEX Load DSL with a construct-by-construct support matrix. Full JavaScript runtime compatibility is not a goal — dynamic JavaScript execution remains review-only.

See [DevWeb Import](#devweb-import) for the construct support matrix and API surface.

---

## Competitive Parity Areas

These areas correspond to the `competitive_parity` dimensions in `GET /api/v1/system/parity-status`.

### Developer Experience

**Status: Partial.** APEX Load has CLI execution, local script validation/explain commands, governed explain output, CI templates, k6 result ingestion, and constrained k6 HTTP subset import/export, but it is not a JavaScript-first local/cloud workflow.

**Evidence:** `README.md#build--run`, `.github/actions/apexload-run/action.yml`, `/api/v1/results/import`, `/api/v1/scripts/import/k6`, `/api/v1/scripts/export/k6`

**Remaining:** Expand k6 fixture coverage and keep unsupported JavaScript/browser constructs review-only.

**Decision:** differentiate — APEX Load's controlled JSON DSL and governed CI APIs are deliberate architectural choices, not gaps to replicate.

---

### Specialized Enterprise Protocols

**Status: Gap.** APEX Load covers HTTP/API, SOAP, Java-over-HTTP, JMS, Kafka, WebSocket, gRPC, HAR, JMeter, DevWeb, AsyncAPI, and enterprise script archive migration paths. SAP GUI, Citrix, Oracle Forms, and desktop UI protocols are demand-gated non-goals.

**Evidence:** `docs/PROTOCOL_SUPPORT.md`, `docs/ROADMAP.md#browser-and-mobile`, `/api/v1/protocol-bundles/support-matrix`

**Remaining:** Complete customer-backed demand assessment. Publish explicit non-goals or coexistence guidance for unsupported legacy protocols. JMS/broker-specific diagnostics (queue depth, DLQ, consumer lag) are partially implemented.

**Decision:** demand-gated non-goal unless a customer-funded product decision changes it.

---

### Packaging, Samples, and Trust

**Status: Partial.** APEX Load has docs, a support matrix, CI templates, dashboard workflows, canonical sample projects, one-command demo seeding, and release evidence manifests. Evaluators still need release-specific benchmark deltas attached before scale claims are raised.

**Evidence:** `README.md#quick-start`, `docs/CICD_INTEGRATION.md`, `docs/COMPETITIVE_COMPARISON.md#evaluator-summary-and-trust-pack`, `docs/GITHUB_ACTIONS_RELEASE_AND_DEPLOYMENT.md#release-evidence-manifest`, `scripts/seed-evaluator-demo.sh`

**Remaining:** Attach release notes with benchmark deltas for each release candidate.

---

## Gap Analysis

A comprehensive audit of APEX Load against enterprise performance testing platform capabilities, compared against LoadRunner Enterprise, Gatling Enterprise, k6 Cloud, NeoLoad, and Locust.

**Already built (representative):** goroutine VUser engine, multi-protocol support, JSON DSL, real-time dashboard, CLI, REST API, Enterprise Script Archive/JMeter import, distributed execution, live VUser controls, Parquet/JSONL archives, system metrics, duration-sketch percentiles, telemetry pipeline, capacity planning, browser recording, script editor, project/folder organization, shared data pools, error snapshots, browser replay, settings management.

**Remaining significant gaps:**

| Gap | Impact | Status |
| --- | --- | --- |
| CI/CD pipeline integration — JUnit XML, maintained marketplace plugins, Git script sync | Critical | GitHub Actions + JUnit/JSON delivered; cross-platform marketplace plugins out of scope |
| Offline report depth — graph merge, per-txn drill-down, multi-run trend, PDF export | High | Archive + trend analysis, graph/drilldown API/dashboard UX, and executive/engineer PDF export delivered; heavier custom report tooling pending |
| Correlation intelligence depth | High | Response-family rule packs + replay stale-literal evidence delivered; full VuGen-class parity pending |
| Named load zones with benchmark envelopes | High | Named self-hosted zones delivered; benchmark envelopes pending |
| Browser/SPA recording fidelity | Medium | DOM-aware embedded recorder (Playwright-Go + CDP) + replay self-heal delivered; high-density browser *load* execution remains canary-scoped (separate effort) |
| PDF/Word report export | Medium | Executive/engineer PDF and DOCX export emitted from the common archive report profiles; richer custom report tooling remains |
| CyberArk / HashiCorp Vault adapters | Low | Azure Key Vault, AWS Secrets Manager, KMS/Key Vault envelope wrapping, and controller↔generator gRPC mTLS are delivered; native CyberArk/HashiCorp Vault adapters remain open |
| OpenTelemetry signal expansion | Low | Opt-in OTLP traces cover control-plane and sampled action paths; metrics/log export and desktop OTLP export remain |
| SAML | Medium | OIDC + trusted-header is the recommended path; SAML out of scope |
| Hosted/managed control plane | Non-goal | Self-hosted first |

### APM Observability Correlation

**Status: Supported.** HTTP and SOAP execution propagates W3C `traceparent` headers; `trace_id` and `span_id` are archived alongside JSONL/Parquet transaction events. Prometheus controller and generator inventory metrics are available with region-labeled gauges. Dynatrace Events API v2 lifecycle notifications are supported (test start/stop/pause/resume/completion/failure events). Scripts can declare Prometheus-format external metric scrapes under `config.observability.external_metrics`; samples attach to live `resources.external_metrics`, JSONL archives, and Parquet `external_metrics_json`.

**Evidence:** `/metrics`, `/api/v1/integrations/apm/profiles`, `/api/v1/monitoring/packs`, `pkg/api/notifications.go`

**Remaining:** Deepen vendor-specific causal scoring. OTLP span export is implemented for controller HTTP, lifecycle/orchestration, sampled actions, and controller↔generator gRPC; OpenTelemetry metrics/log export and desktop OTLP export remain deferred.

---

## Evaluator Summary and Trust Pack

Point-in-time (rechecked June 2026); this document is authoritative. Consolidated 2026-09-24 from the former evaluator one-pager and trust pack.

### One-page summary

#### Positioning

APEX Load is a self-hosted, Kubernetes-native performance testing platform for HTTP/API-heavy enterprise workloads. It is strongest where teams need open JSON DSL assets, controller APIs, governance, CI gates, migration paths, and auditable archives.

#### Supported Today

| Area | Status |
| --- | --- |
| HTTP/API (HTTP/1.1, HTTP/2, preview HTTP/3), SOAP, WebSocket, gRPC, Java-over-HTTP, governed Java Vuser (dedicated/sidecar/Shared JVMs), Database, Network, Kafka/Event Hubs, Appium device observer | Supported (real broker adapters and Java runner are opt-in) |
| JMeter, Enterprise Script Archive HTTP, HAR, OpenAPI, WSDL, DevWeb import-review workflows | Supported for documented scopes |
| CI/CD gating with JSON and JUnit XML | Supported |
| Live metrics, archive reports, comparison, release trends, Prometheus/Dynatrace hooks | Supported for current scope |
| Self-hosted named load zones | Supported as region-derived generator pools |

#### Partial / Evidence-Gated

| Area | Current boundary |
| --- | --- |
| k6 compatibility | Constrained HTTP import/export and result ingestion only; APEX does not run k6 JavaScript. |
| Browser testing | Diagnostic browser canaries paired with protocol load; no high-density browser claim without release benchmark artifacts. |
| Native mobile | The Appium device observer is supported beside protocol load; native mobile automation as a whole is not: no high-density mobile UI load. iPad support checked on a simulated iPad only, Android support on emulators only, device clouds against fake servers only. |
| LoadRunner correlation parity | Rules, replay diagnostics, and guided repair exist; VuGen-class breadth remains deeper. |
| Published scale | Design targets require release evidence before customer-facing claims. |

#### Non-Goals Unless Customer-Backed

- Managed SaaS load-zone control plane.
- SAP GUI, Citrix, Oracle Forms, and native desktop UI protocols.
- Full k6 JavaScript runtime compatibility.
- Full TruClient/native desktop automation parity.
- High-density mobile UI load, an APEX-owned device lab, and TouchTest playback.

#### Fast Evaluation Path

1. Seed demos with `./scripts/seed-evaluator-demo.sh`.
2. Validate local authoring with `apexctl script validate`.
3. Inspect `/api/v1/system/parity-status` and `/api/v1/fleet/load-zones`.
4. Run HTTP/API protocol load with a small browser canary group.
5. Review archive report, comparison, and CI/JUnit output.

### Evaluator trust pack

This pack gives evaluators a short, reproducible path through the current competitive claims without implying unsupported parity.

#### One-Command Seed

Run a controller locally, then seed the canonical demo assets:

```bash
APEXLOAD_API=http://localhost:8080 PROJECT_ID=default ./scripts/seed-evaluator-demo.sh
```

The seed script loads:

| Area | Asset |
| --- | --- |
| HTTP/API | `examples/web-api/ecommerce-http.json` |
| Mixed protocol + browser canary | `examples/web-api/browser-canary-plus-protocol-load.json` |
| SOAP | `examples/web-api/soap-account-service.json` |
| gRPC | `examples/web-api/grpc-inventory.json` |
| WebSocket | `examples/web-api/websocket-order-feed.json` |
| JMS | `examples/web-api/jms-order-flow.json` |

#### Evidence Rules

- Treat browser VUsers as diagnostic canaries unless a release evidence manifest includes controlled raw benchmark output.
- Treat load zones as self-hosted named generator pools, not managed SaaS infrastructure.
- Treat k6 compatibility as constrained import/export and result ingestion, not JavaScript runtime compatibility.
- Treat SAP GUI, Citrix, Oracle Forms, and native desktop automation as demand-gated non-goals.

#### Acceptance Checklist

- `/api/v1/system/parity-status` shows the competitive parity dimensions and evidence levels.
- `/api/v1/fleet/load-zones` returns named self-hosted load zones derived from generator regions.
- `apexctl script validate --script examples/web-api/ecommerce-http.json --format json` returns `valid: true`.
- `POST /api/v1/scripts/import/k6` returns executable HTTP DSL for statically parseable k6 HTTP scripts and review diagnostics for unsupported JavaScript/browser constructs.

---

## REST API Comparison

Scope: the **REST API / integration layer** of APEX Load against **OpenText LoadRunner Enterprise (LRE) 26.x**: how each platform is driven as-code and wired into automation, and where each falls short of the other. Non-API dimensions (VuGen correlation depth, desktop-protocol breadth, offline Analysis depth, proven scale) are in the [LoadRunner](#loadrunner) section. Point-in-time (evidence rechecked 2026-06-15); LRE's REST surface varies by patch level and some admin resources are deployment-specific. This section is also the **living scorecard** for the API-parity program: its "APEX trails" rows map to dimensions in `GET /api/v1/system/parity-status` (see [Parity program linkage](#parity-program-linkage)).

### Legend

Verdict (APEX-relative): **▲ APEX leads** · **= parity** · **▼ APEX trails** · **▼▼ APEX trails badly**

Status vocabulary (shared with the competitive matrix): **Supported** · **Partial** · **Gap** ·
**Evidence required** · **Non-goal**.


### REST API verdict

- **APEX leads on modern API ergonomics and test-as-code.** Stateless OIDC + scoped API-key auth,
  explicit `/api/v1` versioning, generated OpenAPI, JSON throughout, WebSocket live-metrics streaming,
  full script/test CRUD via REST + open JSON DSL, JSON KPI/transaction/trend extraction, and native
  GitHub/GitOps with PR check-runs.
- **LRE leads on enterprise resource governance exposed at the admin layer** — first-class timeslot
  reservations, domain/project administration, test-sets/test-instances, host pools, AUT registry, and
  ALM/Quality Center traceability — backed by a maintained CI-marketplace plugin ecosystem (Jenkins,
  Azure DevOps).
- **The headline asymmetry:** LRE's REST API **cannot create or modify test/script definitions** (VuGen/
  UI only) and **cannot stream live metrics** (poll-only; KPIs locked in proprietary `.lrr`/`.lra`
  result archives). APEX's REST API now ships **load-bearing forward-booking timeslot reservations**
  (`/api/v1/capacity/timeslots`), **managed fleet/pool provisioning** (`/api/v1/fleet/*`), **ordered
  execution plans** (`/api/v1/execution-plans`), and **outbound notification webhooks**, leaving
  ALM/Quality Center requirements traceability and third-party CI marketplace plugins as the primary
  deliberate API-layer non-goals.


### Chart A — API ergonomics & protocol design

| Dimension | LRE 26.x | APEX Load | Verdict |
| --- | --- | --- | --- |
| Resource model / base path | Domains → Projects → Tests → Runs; `/LoadTest/rest/domains/{domain}/projects/{project}/...` | Flat `/api/v1/...` with project/domain scoping via params + RBAC | **=** |
| Authentication | LWSSO cookie (stateful); HTTP Basic → `Set-Cookie: LWSSO_COOKIE_KEY`; re-auth on mid-flight 401 | Stateless: OIDC sessions, `Authorization: Bearer`/`X-APEXLoad-API-Key` (SHA-256-hashed), trusted-header mode (`pkg/api/middleware.go`) | **▲** |
| Authorization / RBAC | Domain/project roles, ALM-linked permissions | 4 roles (`system_admin`/`project_admin`/`editor`/`viewer`) × global/project/domain/repo scopes, single-source policy (`pkg/api/access_policy.go`) | **=** |
| Multi-tenancy | Domains + Projects (strong, mature) | Projects (primary) + Domains (app-repo sharing) | **=** |
| API versioning | None in path; implicit cross-version compatibility | Explicit `/api/v1` prefix | **▲** |
| Machine-readable contract | No published OpenAPI/Swagger | Generated OpenAPI 3.0.3 (`docs/swagger.yaml` via `cmd/swaggergen`, freshness test-enforced) | **▲** |
| Response schemas in contract | n/a (no spec) | Present but mostly generic `200 Successful operation` (concrete schemas in progress) | **▲** (caveated) |
| Payload format | JSON (`Accept: application/json`) | JSON; multipart for uploads; CSV export on some endpoints | **=** |
| Error envelope | `{ExceptionMessage, ErrorMessage, Message, ErrorCode}` | `{error, ref}`; opaque `ref` + server log on 5xx (`writeError`, `pkg/api/handlers.go`) | **=** |
| Live metrics over API | Not REST-exposed; online stats behind the run dashboard | `GET /api/v1/tests/{id}/metrics` snapshot + WebSocket streams | **▲** |
| Async / streaming | Polling only (no webhooks/SSE/WebSocket) | Polling + WebSocket (`/api/v1/ws`, `/api/v1/tests/{id}/stream`); async jobs poll (GitHub sync-jobs) | **▲** |
| Inbound webhooks | None documented | GitHub receiver with HMAC-SHA256 (`POST /api/v1/integrations/github/webhook`) | **▲** |
| Outbound completion webhooks | None | Slack, Microsoft Teams, Dynatrace Events API v2, and generic JSON webhooks on run lifecycle, SLA, run-validity, and RCA completion events with bounded retries (`pkg/api/notifications.go`) | **▲** |
| Idempotency | Convention only (`RunComment` marker) | `Idempotency-Key` header, actor-scoped, 409 on conflict (coordination store) | **▲** |
| Rate limiting | Not documented | Per-service-account `X-RateLimit-*` headers (env-configurable) | **▲** |
| Pagination / filtering | `?query={...}` server filter; no cursor/limit/offset | Offset (`limit`/`offset`) on some lists, not yet standardized; no cursor | **=** |
| CORS / browser security | n/a (server-rendered) | Allow-list CORS, CSP/HSTS/`nosniff`/`DENY` headers (`pkg/api/middleware.go`) | **▲** |
| Request size limits | Not documented | Global 128 MiB backstop + per-route `MaxBytesReader` overrides | **▲** |
| Agent-tool surface (MCP/LLM) | None | MCP server exposes the REST API as tools with confirm/reason gating (`mcp/apexload_mcp/`) | **▲** |


### Chart B — Capability surface (what each API can actually do)

| Capability | LRE 26.x | APEX Load | Verdict |
| --- | --- | --- | --- |
| Test/script definition as code | **Cannot** create/modify test or script definitions via REST (VuGen/UI only) | Full CRUD + validate + replay + export over JSON DSL (`/api/v1/scripts*`) | **▲▲** |
| Run lifecycle control | Create+start, stop, abort; duration/VUsers fixed at creation | Start/stop/abort/pause/resume **plus** mid-run scale-VUsers, adjust duration, adjust goal targets | **▲** |
| Capacity model | First-class **timeslot reservation** (forward booking, calendar, conflict prevention) | Real-time admission control + estimate/preflight + scenario schedules/approvals, **plus load-bearing forward-booking timeslots** (`/api/v1/capacity/timeslots`: CRUD, availability/conflict, approval, atomic bind) — a run binds a `timeslot_id` strictly at create and admission control is **reservation-aware** (an approved, bound timeslot reserves generators for its window; other tenants are held PENDING) | **≈** (at parity) |
| Results & KPI extraction | Download result zip; parse proprietary `.lrr`/`.lra`/Analysis; only `RunSLAStatus` on the run entity | JSON metrics/transactions/trend/comparison endpoints; Parquet/JSONL archives; error evidence | **▲** |
| Trend / regression analysis | Analysis tool (offline); limited REST | `GET /api/v1/releases/{id}/trend` (+ export), pinned-baseline comparison, SLA governance | **▲** |
| Scheduling / run calendar | Timeslot calendar (reservation-centric) | Cron schedules, occurrences, approvals, governance windows, `/api/v1/run-calendar` | **=** |
| Test-set / ordered execution | Test Sets / Test Instances (ordered collections) | **Execution plans** (`/api/v1/execution-plans`): ordered scenario entries with per-entry data-pool/timeslot/runtime overrides + failure policy; **dependency-gated sequential execution** (run N+1 awaits run N's terminal state) with persisted, queryable plan-run progress | **✓** (parity) |
| Imports / interop | LR-native; one-way archive import | 18 import formats/launchers (LR Enterprise Script Archive, JMeter, Bruno, k6, DevWeb, HAR, Salesforce HAR, Recorder/Playwright export, OpenAPI, Postman, WSDL, AsyncAPI, RAML, Akamai CloudTest, Event Hubs Capture, Broker Config, cURL/raw HTTP sample, and Oracle E-Business/Siebel review, plus YAML format chooser and Grafana dashboard query adoption) | **▲** |
| Fleet / host administration | Host pools, load generators, monitor-over-firewall, SiteScope (admin layer) | Managed pools, persistent generator metadata/labels/cordon, provisioning requests (`/api/v1/fleet/pools\|generators\|provision-requests`), a **real in-cluster Kubernetes provisioner** that scales the generator StatefulSet, pool-aware inventory + pool-scoped run assignment (cloud backends future) | **✓** (parity) |
| Monitoring integration | SiteScope + monitor-over-firewall agents (registered collectors) | Inbound monitoring **plus a full collector loop** (`/api/v1/monitoring/collectors`: register, SHA-256 scoped token + rotation, metric packs, health) with **collector-token heartbeat/metric ingestion** (`…/{id}/heartbeat`, `…/{id}/metrics`) routed to live monitoring + a **dependency-free agent runtime** (`cmd/apexload-collector-agent`) | **✓** (parity) |
| Entitlements / consumption | License-tier model + usage | **Read-only entitlements** (`/api/v1/system/entitlements[/usage]`, `/api/v1/projects/{id}/entitlements/usage`): edition, enabled bundles, per-limit used-vs-cap (concurrent tests + active VUsers, global and per project), per-bundle historical consumption, and a per-project breakdown (surfaced, not enforced) | **=** (read parity; APEX doesn't enforce by design) |
| Correlation as-code | Per-protocol rules engine + design studio (persistent, learned) | detect/diagnose/diff engine (`pkg/convert/correlate/`) + persisted per-script recorded baselines (`/api/v1/scripts/{id}/recording/status`, `/api/v1/scripts/{id}/diagnose-replay`) **plus learned, reusable project-scoped correlation rulesets** (`/api/v1/correlation-rulesets`) — `discover-from-script` saves the correlations a baseline reveals, `{id}/apply-to-script` previews or writes the extractors + value-templating into a target script | **≈** (at parity) |
| Browser object repository | VuGen/TruClient object repository | Selector model + **persisted project-scoped object repositories** (`/api/v1/object-repositories`, seedable `from-script`) with **script↔repository binding** (action `object_ref`, resolved controller-side into selectors + fallbacks for replay and load) and **repair-on-replay write-back** (self-heals feed the working locator back into the bound object) | **≈** (at parity) |
| CI/CD integration | Maintained Jenkins + Azure DevOps marketplace plugins | GitHub-native (push/pull, PR check-runs, webhooks, sync-jobs) + CI templates; **no marketplace plugins** | **=** |
| Git / GitOps | No native Git script sync | Native GitHub script push/pull, drift status, project policy | **▲** |
| ALM / requirements traceability | Quality Center / ALM integration | None (out of scope) | **▼** |


### Where APEX falls short of LRE (and what closes it)

These are the API-layer gaps the parity program addresses. Each maps to a build family.

1. **Forward-booking capacity reservation — *supported*.** APEX exposes timeslot reservations
   (`/api/v1/capacity/timeslots`: CRUD, availability/conflict checks, an approval state, atomic
   single-test binding — `pkg/api/handlers_timeslots.go`, `pkg/storage/sqlite_timeslots.go`) that are
   now **load-bearing**: `POST /api/v1/tests` accepts a `timeslot_id` and binds it strictly at create
   (the create fails if it can't be bound), and `pkg/api/capacity.go` admission control is
   **reservation-aware** — an approved, bound timeslot reserves generators for its window
   (`pkg/api/timeslot_reservation.go`), so other tenants are held PENDING for that capacity. Tracked
   as the `capacity_reservation` dimension (now `supported`) in `parity-status`.
2. **Fleet pool & provisioning management — *supported*.** APEX exposes managed generator pools,
   persistent generator metadata (labels/region/cordon/pool membership), and provisioning requests
   (`/api/v1/fleet/pools|generators|provision-requests`). A **real in-cluster Kubernetes provisioner**
   (`APEXLOAD_GENERATOR_PROVISIONER=kubernetes`) scales the generator StatefulSet's replicas via the
   controller service account on `POST /fleet/provision-requests` (lifecycle `provisioning → success/failed`
   with events — **no new cloud credentials**; same RBAC as `/system/restart`). The live inventory is
   **pool-aware** (`GeneratorInventoryEntry.fleet_pool_id/pool_name/cordoned` from persisted metadata) and a
   run can target a pool (`assignment.pool_id`, resolved to the pool's members at placement)
   (`pkg/api/fleet_provisioner.go`, `pkg/kubeops/client.go`). Cloud (AWS/Azure/GCP) backends remain future via
   the `GeneratorProvisioner` registry. Tracked as `fleet_management` (now `supported`).
3. **Ordered cross-run execution plan — *supported*.** APEX exposes execution plans
   (`/api/v1/execution-plans`: CRUD + `POST /{id}/runs`) with per-entry runtime overrides, **per-entry
   data-pool overrides**, **optional per-entry timeslot binding**, and failure policy. **Sequential plans
   are dependency-gated** — each entry's run starts only after the prior run reaches a terminal state
   (honoring halt/skip), driven by an in-memory orchestrator on the runner
   (`pkg/api/execution_plan_orchestrator.go`); parallel plans stage all entries. Plan-run progress is
   persisted and queryable (`GET /{id}/runs`, `GET /{id}/runs/{runId}`) and streamed via
   `execution_plan_*` WebSocket events. Tracked as `execution_planning` (now `supported`).
4. **Monitoring collectors — *supported*.** Restricted-network collectors register via
   `/api/v1/monitoring/collectors` with SHA-256 scoped tokens (one-time issue + rotation) and allowed metric
   packs, then push **collector-token-authenticated heartbeats** (`POST …/{id}/heartbeat`) that record
   health + last-seen and ingest **in-scope** metric packs; the latest snapshot is routed to live monitoring
   (`monitoring_collector_heartbeat` WebSocket event + `GET …/{id}/metrics`). A dependency-free **agent
   runtime** (`cmd/apexload-collector-agent`) collects host metrics and pushes on an interval
   (`pkg/api/collector_metrics.go`, `pkg/collectoragent`). Live snapshot is in-memory (like running-test
   metrics); durable history is future work. Tracked as `monitoring_collectors` (now `supported`).
5. **Entitlements read model — *supported*.** `/api/v1/system/entitlements[/usage]` and
   `/api/v1/projects/{id}/entitlements/usage` project edition, enabled bundles, **per-limit used-vs-cap**
   (concurrent tests + active VUsers, global and per project), **per-bundle historical consumption**, and
   a **per-project breakdown** — a pure read-only projection over existing usage accounting + quota config
   (`pkg/api/entitlement_usage.go`, `handlers_entitlements.go`). Surfaced, never enforced (no licensing
   engine by design). Tracked as `entitlements` (now `supported`).
6. **Object repositories and correlation rulesets are both load-bearing (supported).**
   Project-scoped object repositories are stored, bound to scripts by logical name (action
   `object_ref`, resolved controller-side into selectors + fallbacks for replay and load), and
   replay self-heals write the working locator back into the bound object. Per-script recorded
   correlation baselines are stored, and learned **reusable project-scoped correlation rulesets**
   are discoverable from a baseline and applicable to other scripts (preview or write the extractors
   + value-templating into a new version).
   → Cross-project / org-wide ruleset sharing (future).
7. **No ALM/Quality Center traceability and no CI-marketplace plugins.** Out of scope for this program;
   GitOps/PR-check-runs are the deliberate alternative. ALM remains a documented non-goal.

Note: LRE's most cited advantages (VuGen correlation, desktop protocols, offline Analysis depth, proven scale) are **not REST-API features**; see [LoadRunner](#loadrunner).

### Where LRE falls short of APEX (deliberately not "fixed" — APEX advantages to keep)

1. **No test-as-code.** The REST API cannot create/modify test or script definitions; everything must
   pre-exist in VuGen/UI. APEX is API-first over an open JSON DSL.
2. **Stateful, token-less auth.** LWSSO cookie + Basic, no API keys/JWT/scoped service accounts.
3. **No API versioning and no OpenAPI spec.** Clients reverse-engineer; no codegen, no contract tests.
4. **No live-metrics REST surface and no streaming.** Poll-only; no WebSocket/SSE. KPIs require
   downloading and parsing proprietary `.lrr`/`.lra` Analysis archives — there are no JSON
   KPI/transaction/trend endpoints.
5. **No native Git / GitOps / PR check integration.**
6. **No idempotency keys** (only the `RunComment` marker convention) and **no documented rate-limit
   contract**.
7. **No agent-tool (MCP) surface.**

The build program explicitly **does not** chase these — they are documented as APEX-ahead so effort
isn't spent regressing toward LRE's model.

### Shared gaps / parity

- Neither offers cursor pagination (LRE has none; APEX has offset on some lists, not standardized).
- Neither publishes rate-limit SLOs (APEX at least emits `X-RateLimit-*`).
- Both are JSON-over-HTTP at the wire level.


### Parity program linkage

The "▼ APEX trails" rows above are tracked as dimensions in `GET /api/v1/system/parity-status`
(`pkg/api/parity_status.go`): `capacity_reservation`, `fleet_management`, `execution_planning`,
`monitoring_collectors`, `entitlements`, `correlation_persistence`, `object_repository`. As each family
lands, its dimension flips `gap → partial → supported`, and the corresponding row here is updated in the
same change so this scorecard never drifts from the endpoint.

### Honesty caveats

- **LRE's admin REST surface is broader than a minimal run-orchestration client exercises.** Timeslots,
  hosts, test-sets, AUT, and monitor management exist at the administration layer in LRE; exact
  availability is patch-/deployment-specific. This doc represents them as present without claiming an
  exhaustive 26.x endpoint inventory.
- **APEX claims are code-grounded.** Every APEX row cites `pkg/...` or `/api/v1/...`. Where a capability
  is partial (response schemas, entitlements, pagination standardization), it is marked partial, not
  supported.
- **API-scope only.** Verdicts here rate the *programmable surface*, not the underlying engine,
  analysis depth, or proven scale.

### Evidence & sources

- **APEX Load (code-owned):** `pkg/api/server.go`, `pkg/api/access_policy.go`, `pkg/api/middleware.go`,
  `pkg/api/handlers.go`, `pkg/api/capacity.go`, `pkg/api/parity_status.go`, `docs/swagger.yaml`,
  `docs/API_USER_GUIDE.md`, `mcp/apexload_mcp/`.
- **LoadRunner Enterprise 26.x:** OpenText LoadRunner Enterprise REST API Reference
  (OpenText LoadRunner Enterprise 26.x documentation portal); LWSSO/run/results wire behavior corroborated
  against an internal LRE orchestration adapter.
- **Companion:** [COMPETITIVE_COMPARISON.md](#loadrunner) (non-API dimensions).

---

## Migration and Import Reference

The following stable anchors are referenced by `pkg/api/` evidence fields. Detailed import contracts now live in the linked import and runtime guides; protocol-bundle coverage remains below. Preserve these headings for existing evidence links.

### Shared HTTP Import Safety Contract

See [Shared HTTP Import Safety Contract](IMPORT_FIDELITY_AND_REPAIRS.md#shared-http-import-safety-contract) for the maintained contract and evidence.

### Enterprise Script Archive Routing

See [Enterprise Script Archive Routing](IMPORT_FIDELITY_AND_REPAIRS.md#enterprise-script-archive-routing) for the maintained contract and evidence.

### Enterprise Archive Runtime Settings Reference

See [Enterprise Archive Runtime Settings Reference](RUNTIME_SETTINGS_PARITY.md#enterprise-archive-runtime-settings-reference) for the maintained contract and evidence.

### Web 2.0 Browser Profile

See [Web 2.0 Browser Profile](IMPORT_FIDELITY_AND_REPAIRS.md#web-20-browser-profile) for the maintained contract and evidence.

### JMeter Import

See [JMeter Import](IMPORT_FIDELITY_AND_REPAIRS.md#jmeter-import) for the maintained contract and evidence.

### DevWeb Import

See [DevWeb Import](IMPORT_FIDELITY_AND_REPAIRS.md#devweb-import) for the maintained contract and evidence.

### Protocol Bundle Coverage

APEX Load's protocol bundle support is code-owned. Bundle entitlements, runner-pool placement, and the Database / Network / Oracle E-Business / Templates / SAP rows are published through `GET /api/v1/protocol-bundles/support-matrix`, whose `web_api` entries cover native Bruno HTTP import. The protocol-level **Web / API** rows are published through `GET /api/v1/scripts/web-api/support-matrix` (HTTP, SOAP/WSDL, Java-over-HTTP, WebSocket, gRPC, JMS, browser canaries) and `GET /api/v1/protocols/native-support-matrix` (WebSocket, gRPC, JMS Solace / Azure Service Bus / IBM MQ, Kafka).

Bundles correspond to OpenText LoadRunner Enterprise protocol-bundle groups.

| Bundle | Protocol | APEX Load status | Runner class |
| --- | --- | --- | --- |
| **Web / API** | HTTP/HTTPS (HTTP/1.1, HTTP/2, preview HTTP/3 via `APEXLOAD_HTTP3=true`), WebSocket, gRPC | Supported | Go generator (Linux) |
| **Web / API** | SOAP/WSDL | Supported | Go generator (Linux) |
| **Web / API** | Java-over-HTTP | Supported (bounded codec) | Go generator (Linux) |
| **Web / API** | Bruno collections | Supported as native HTTP conversion; compatibility runner retired | Native HTTP engine |
| **Web / API** | JMS (Solace, IBM MQ, Azure Service Bus) | Partial (Solace and Service Bus real adapters opt-in via `-tags jms_solace_real` / `-tags jms_servicebus_real`; IBM MQ `jms-ibmmq` is mock-only) | Go generator (Linux) |
| **Web / API** | Kafka (event streaming) | Supported (mock default; real adapter opt-in via `-tags kafka_real`) | Go generator (Linux) |
| **Web / API** | Azure Event Hubs (native AMQP `eventhubs`) | Supported (mock default; real adapter opt-in via `-tags eventhubs_real`) | Go generator (Linux) |
| **Web / API** | Mobile device observer (`appium`) & Browser UX canaries (`browser`) | Supported (low-density device/browser observers paired with protocol load) | Go generator + Appium / Playwright |
| **Database (DB1)** | SQL / ODBC-style (database/sql) | Supported | Go generator (Linux) |
| **Database (DB1)** | Oracle-2 Tier | External-runner required | Governed Oracle client runner |
| **Network (NET1)** | DNS, FTP (control), SMTP, POP3, IMAP, LDAP, Winsock (TCP/UDP) | Supported | Go generator (Linux) |
| **Network (NET1)** | MAPI, Tuxedo | Review-only | Client-runner candidate |
| **Oracle E-Business (OEB1)** | Oracle-Web, Siebel-Web (via HTTP + correlation pack) | Supported for HTTP + review pack | Go generator (Linux) |
| **Oracle E-Business (OEB1)** | Oracle NCA | External-runner / review artifact | Client runner TBD |
| **Oracle E-Business (OEB1)** | DevWeb and JMeter import paths | Supported | Go generator (Linux) |
| **Oracle E-Business (OEB1)** | Gatling script migration | Review-only classification; result-summary ingestion is supported separately | Import review |
| **Templates (TPL1)** | Java Vuser (`java_vuser`) | Supported (opt-in local/sidecar JVM runner, Shared JVMs, LoadRunner thread mode, AppCDS) | Governed Java Vuser JVM runner (`java_vuser_jvm_runner`) |
| **Templates (TPL1)** | C/C#/VB.NET Template VUsers | Review artifact; worker SDK planned | Sandboxed external worker |
| **SAP (SAP1)** | SAP-Web / Fiori (via HTTP/browser canary) | Supported for HTTP load plus browser-canary evidence | Go generator (Linux) |
| **SAP (SAP1)** | SAP GUI desktop | Foundation entitlement + runner architecture planned | Windows SAP GUI runner pool |

**Entitlement model:** Project governance controls protocol entitlements independently of runtime availability. The scheduler places protocols on appropriate runner pools (Linux Go generators vs. Windows/client runners) based on bundle, OS, client prerequisites, and drain state.

**Parity principles:**
1. Do not compromise high-density Linux protocol execution — HTTP-like protocols stay on Go pods.
2. Protocol bundle support is code-owned and API-published, not docs-only.
3. Proprietary desktop protocols (SAP GUI, Oracle NCA, MAPI) need explicit placement, prerequisites, density limits, and audit evidence.
4. Import and review come before execution — classify assets, preserve source metadata, show gaps before attempting native execution.
5. Separate entitlement from capability — the UI/API distinguishes whether a project is entitled, whether the runtime exists, and whether required runner pools are available.

**Implementation checkpoint (2026-10-29):**

| Workstream | Status |
| --- | --- |
| B0 — Bundle registry, entitlement, support matrix | Implemented |
| DB1 — Database (native SQL path; Oracle-2 Tier external-runner) | Implemented |
| NET1 — Network (standards-based native; MAPI/Tuxedo review-only) | Implemented |
| OEB1 — Oracle E-Business (HTTP-backed + NCA review governance) | Implemented |
| TPL1 — Template VUser execution | Java Vuser (`java_vuser`) runtime implemented; C/C#/VB.NET template worker SDK planned |
| SAP1 — SAP GUI foundation entitlement and runner architecture | Foundation entitlement planned |
