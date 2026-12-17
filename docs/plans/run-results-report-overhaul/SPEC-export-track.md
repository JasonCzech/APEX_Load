# Run Results report overhaul — export track spec (EX1–EX6)

Status: Roadmap (design-level work packages; nothing implemented)

Date: 2026-12-05. Verified against the working tree at `fe08a7705` and `origin/main`.
Updated 2026-12-06 for the page as built (PT1 and PT2 merged, main `ac876d033`): see
"0. What changed on the page since this spec was written" first. Symbols and line numbers below
were checked on 2026-12-05 and have not been re-verified against `ac876d033`; re-check each
package's "Where" before starting it.
Companion files in this folder: `AUDIT.md`, `SPEC-page-track.md`.

This spec covers how an exported report becomes a saved view of the Run Results page.
It is written at design level: files, symbols, behaviour before and after, contract shapes,
tests by name and assertion, and done-when commands. It contains no function bodies.

---

## 0. What changed on the page since this spec was written

The page track replaced the five tabs this spec was written against. What it means for the
export track:

- **Sections.** The page is now Verdict, Performance, Where time goes, Errors, Infrastructure,
  Setup & evidence (Browser conditional; Comparison via the Compare bar). Anything below that
  says "tab", "Summary", "Diagnostics", "Workload" or "Evidence" means the card's new section
  (`SPEC-page-track.md` PT2.1 and its "As built" notes list where each card went). The block
  tray (EX3.6) groups blocks by these six sections.
- **New cards** (all in `dashboard/src/components/runReport/charts/`, hand-drawn SVG wrapped in
  `ExportableChart`, so `buildChartSVG` captures them like the timeline): SLA margin, run-shape
  strip, scalability curve, latency distribution (histogram / percentile curve / heatmap), stacked
  time anatomy, connection card, payload card, exemplar scatter. Plus section timelines
  (`runReport/SectionTimeline.tsx`) for phases over time, errors and infrastructure, the Errors
  one-line state, the Infrastructure system-under-test band and the Setup Targets card. Their
  block ids and fallbacks are added to 1.6.
- **Server fields that need no capture.** `RunArchiveReport.insights` (+ `insights_not_evaluated`),
  `.scalability` and `.targets` are computed once on the server (PT2.15, PT2.5, PT2.16). Their
  blocks should be server-rendered like the 1.4 list: add `section.insights`,
  `section.scalability` and `section.targets` to the section registry in EX1.1 and treat them as
  server-only. This also gives CLI and scheduled reports the findings and the scalability table
  without a browser.
- **Rules already moved by the page track.** PT1.8 made one SLA status vocabulary and PT1.2 the
  verdict reasons (now counting script transactions when origins are known); EX5.2 moves labels
  that already agree rather than reconciling two sets. PT1.6 made one percentile source; EX5.1
  still moves the KPI computation to the server.
- **Breach windows now come in two kinds.** The timeline shades raw intervals over the limit
  (`buildBreachWindows`); the run-shape strip shades *sustained* periods (rolling median over
  max(15 s, 1% of the run), merged). EX5.3 must produce both, or the export will not match the
  strip.
- **Latency distribution is not complete on every archive.** The route reports `coverage_pct`
  against the report's counts (CSI 2611: 97%). A captured distribution block must carry the
  coverage line into its scope.
- **Bundle.** The owner raised the aggregate limits on 2026-12-06 (JS 15 MiB raw / 5 MiB gzip,
  CSS 300 KiB gzip, CSS raw 1,440 KiB). Open decision 6 is settled: no recalibration is needed for
  the builder chunk. The route budgets still apply (Test execution 481.1 of 520 KiB gzip after
  PT2) and the `forbiddenAssets` entry for `/ReportBuilder/` still stands.
- **PR #504 has merged**, so the "after #504" gates in 1.8 are cleared.

## 1. Architecture in one page

**Engine.** The browser captures each dashboard card as *typed data plus figure images* and
posts that with a report definition. The server lays the document out in the existing report
shell and section registry, then reuses the existing PDF and Word paths. No client markup is
ever accepted.

Why this shape (each point checked in code):

| Fact | Where | Consequence |
|---|---|---|
| The Word converter skips `svg` and only swaps `svg[data-chart-id]` for a server-built PNG | `pkg/api/report_docx_html.go` `(*docxConverter).chartsBlock` (line 899) | Client figures must arrive as PNG; arbitrary dashboard markup would not convert |
| The Go tree has no HTML sanitiser | `go.mod`; `html.Parse` is used only by the DOCX converter | Snapshots are data: text goes through `html/template`, figures are `data:` images |
| PDF rendering runs Chromium with JavaScript off and the network blocked | `pkg/protocol/browser/html_pdf.go` `RenderHTMLToPDF(html string, opts HTMLPDFOptions)` | The composed document must be static; `data:` images already pass |
| Recharts cannot render to static markup; charts must be captured from a mounted DOM | `dashboard/src/components/exportableChartUtils.ts` `buildChartSVG` already clones a live `SVGSVGElement`, resolves paints and strips scripts | Capture reuses `buildChartSVG`; no new Go chart kinds are needed for captured blocks |
| One registry already drives HTML, PDF and CSV per section | `pkg/api/report_sections.go` `reportSectionRegistry`, `reportSectionsForProfile`, `reportApplicableSections` | Definitions extend this registry rather than replace it |

**Two kinds of block.**

- `section.<id>` — one of the 40 server sections already in `reportSectionRegistry`
  (`verdict`, `sla_detail`, `graphs`, `time_anatomy`, …). Always server-rendered.
- `card.<id>` — a dashboard card. Rendered from a browser snapshot when one is supplied;
  otherwise from its mapped server section (the *fallback*), or listed as not captured.

### 1.1 Report definition (stored)

```jsonc
ReportDefinition {
  "schema_version": 1,
  "id": "",                    // "builtin:executive" | "builtin:engineer" | "builtin:audit" | uuid
  "name": "",
  "base_profile": "executive", // executive | engineer | audit — keys commentary, verdict, annotations
  "population": "",            // "" = report default; action | transaction | unknown
  "blocks": [ ReportBlockRef ],
  "auto": { "on_run_end": false, "formats": [], "confluence": false }   // EX6.4, optional
}
ReportBlockRef {
  "id": "b1",                  // unique within the definition
  "block": "card.timeline",    // catalog id
  "title": "",                 // optional override, ≤ 512 bytes
  "note": "",                  // analyst note printed under the block, ≤ 4 KiB
  "hidden": false,
  "view": {                    // every key optional; unknown keys rejected
    "window": { "mode": "full|steady|absolute", "from_ms": 0, "to_ms": 0 },
    "transactions": [], "graphs": [],
    "sort": { "key": "", "dir": "asc|desc" },
    "filter": "", "mode": ""   // e.g. scoreboard result filter; "groups|stages"; "2d|3d"
  }
}
```

### 1.2 Block snapshot (request only, never stored)

```jsonc
BlockSnapshot {
  "ref": "b1",                 // ReportBlockRef.id
  "scope": "",                 // human scope line: population, window, transaction scope
  "captured_at": "",           // RFC 3339, from the browser; the server stamps its own receive time
  "facts":  [ { "label": "", "value": "", "tone": "neutral|good|warn|bad" } ],
  "tables": [ { "caption": "", "columns": [ { "label": "", "numeric": false } ], "rows": [[""]] } ],
  "figures":[ { "id": "", "title": "", "alt": "", "width": 0, "height": 0, "svg_b64": "", "png_b64": "" } ],
  "notes":  [ "" ]
}
ComposeRequest { "definition": ReportDefinition, "snapshots": [ BlockSnapshot ], "time_zone": "" }
```

### 1.3 Routes

| Route | Access (helper in `pkg/api/route_catalog.go`) | Phase |
|---|---|---|
| `GET /api/v1/reports/definitions?project_id=` | `viewerProjectAccess(resolveProjectIDFromQuery)` | EX1.5 (built-ins), EX4.3 (project templates) |
| `POST /api/v1/reports/definitions` | `editorImportAccess(resolveProjectIDFromQuery, 256<<10)` | EX4.3 |
| `PUT`, `DELETE /api/v1/reports/definitions/{id}` | same, with a revision precondition | EX4.3 |
| `GET /api/v1/tests/{id}/report/draft` | viewer, as `GET …/report/annotations` (`route_catalog.go:112`) | EX4.1 |
| `PUT /api/v1/tests/{id}/report/draft` | editor, as `PUT …/report/annotations` (`route_catalog.go:113`) | EX4.1 |
| `POST /api/v1/tests/{id}/report/compose?format=html\|pdf\|docx\|pptx` | `viewerProjectAccessWithBodyLimit(resolveTestProjectID, 8<<20)` | EX2.4 (`pptx` in EX6.3) |
| `GET /api/v1/tests/{id}/report` and `GET /api/v1/tests/{id}/archive/report?format=` | unchanged; gain `definition=` | EX1.4 |

A viewer-level `POST` that only reads has a precedent: `POST /api/v1/tests/archive/reports`
(`route_registry_archive.go:81`).

### 1.4 Server-only blocks

A snapshot addressed to any of these is refused with 400; they render from the archive only.

- Outcome and sign-off: `section.verdict`, `section.official_outcome`, `section.sla_rollup`,
  `section.signoff`, `section.recommendations`.
- Cross-run: `section.baseline_comparison` (from the saved `comparison_id` snapshot),
  `section.release_trend`.
- Evidence: `section.telemetry_acceptance`, `section.completeness`, `section.schema_compatibility`,
  `section.change_attribution`, `section.controller_failover`.
- Every remaining Audit section: `section.audit_identity`, `section.authorization`,
  `section.governance`, `section.provenance`, `section.evidence_tiers`,
  `section.artifact_integrity`, `section.report_authorship`.
- Computed facts added by the page track (2026-12-06, see section 0): `section.insights`,
  `section.scalability`, `section.targets` *(new sections, EX1.1)*.
- A definition whose `base_profile` is `audit` accepts no snapshots at all.

### 1.5 Snapshot caps

| Limit | Value |
|---|---|
| Request body | 8 MiB |
| Blocks per definition | 40 |
| Stored definition or draft | 256 KiB (matches `reportAnnotationsMaxStoredBytes`) |
| Figures per request / per block | 24 / 6 |
| SVG per figure | 512 KiB decoded |
| PNG per figure | 1 MiB decoded, at most 2000 × 2000 px |
| Tables per block | 4; 200 rows × 24 columns; cell ≤ 512 bytes |
| Facts per block | 24; label ≤ 128 bytes, value ≤ 256 bytes |
| Notes | 8 per block, each ≤ 1 KiB; `scope` ≤ 512 bytes |

### 1.6 What CLI, CI and auto-publish get (no browser)

| Block | Server rendering without a snapshot |
|---|---|
| `card.kpi_scorecard` | `section.executive_overview` (executive) or `section.technical_overview` |
| `card.timeline` | `section.graphs` (four fixed charts, whole run) |
| `card.sla_scoreboard` | `section.sla_detail` |
| `card.group_breakdown` (groups mode) | `section.actions` |
| `card.group_breakdown` (stages mode) | not captured |
| `card.time_anatomy` | `section.time_anatomy` |
| `card.network_phases` | `section.network_phases` |
| `card.resource_peaks` | `section.resources` |
| `card.error_patterns` | `section.errors` |
| `card.findings` | `section.risk_summary` (executive) or `section.root_cause` |
| `card.root_cause` | `section.rca` |
| `card.soap_breakdown` | `section.soap` |
| `card.llm` | `section.llm_performance` |
| `card.browser`, `card.browser_findings`, `card.interaction_map`, `card.journey_risk` | sections of the same name |
| `card.imported_dashboards` | `section.dashboard_panels` |
| `card.planned_observed_load`, `card.setup` | `section.test_setup` |
| `card.load_impact`, `card.exemplars`, `card.iteration_replay` | not captured |
| `card.sla_margin` *(PT2)* | `section.sla_detail` |
| `card.run_shape` *(PT2)* | `section.graphs` (P95 chart with breach shading) |
| `card.scalability` *(PT2)* | `section.scalability` *(new, server-only; see section 0)* |
| `card.latency_distribution` *(PT2)* | not captured (candidate for a server renderer, open decision 4) |
| `card.anatomy_stack` *(PT2)* | `section.time_anatomy` |
| `card.connection`, `card.payload` *(PT2)* | `section.network_phases` / `section.soap` |
| `card.exemplar_scatter` *(PT2)* | not captured |
| `card.phases_timeline`, `card.errors_timeline`, `card.infrastructure_timeline` *(PT2 section timelines)* | `section.graphs` only for the lanes it draws; otherwise not captured |
| `card.errors_state` *(PT2, the one-line "No errors" state)* | `section.errors` |
| `card.system_under_test` *(PT2)* | `section.dashboard_panels`, or the caveat sentence when nothing was observed |
| `card.targets` *(PT2)* | `section.targets` *(new, server-only; see section 0)* |
| `card.findings` (with server insights) | `section.insights` *(new)* plus `section.risk_summary` (executive) |

Two cards mapping to one section render it once. "Not captured" blocks are named in the
existing `NotCaptured` line of the report shell (`report_section_templates.go:243`).

### 1.7 Repo mechanics confirmed

- **Migrations.** The baseline is sealed at version 100 (`pkg/storage/schema_migrations.go`,
  `TestBaselineFingerprintIsFrozen`). A schema change is one appended entry in
  `schemaMigrations` (`pkg/storage/schema_migration_runner.go`), with separate `sqlite` and
  `postgres` statement lists that are sent as written — `rewriteSQL` does not touch them.
  Versions must be contiguous (`validateSchemaMigrations`). Six migrations exist (101–106), so
  the next is **107** at `origin/main` today; take the next free number at merge time.
- **What a new table must also update.** `pinnedSchemaMigrationFingerprints` in
  `schema_migration_runner_test.go` (`TestSchemaMigrationFingerprintsMatch`);
  `pkg/storage/testdata/schema-head.sqlite.json` and `schema-head.postgres.json`
  (regenerate with `-update-schema-head-catalog`, see `schema_golden_test.go`);
  `pkg/storage/schemacatalog/domains.go` (domain membership) and `browse_policy.go` (JSON
  columns hidden from the DB browser); `cmd/datamodeldoc/domains.go` and the generated
  `docs/DATA_MODEL.md` (`go generate ./pkg/storage`); the project-delete statement list at
  `pkg/storage/sqlite_projects.go:1827`; column expectations in `table_browser_test.go`.
- **Routes.** New routes are `newAuthenticatedAPIRoute(...)` entries in an `apiRouteCatalog`
  (pattern: `route_registry_confluence.go`), listed in `route_registry_foundation.go` and
  registered in `server.go` with `registerAPIRouteCatalog`. Each needs a key in
  `route_classes.go` (`TestAllControllerRoutesClassified`) and `go generate ./pkg/api`
  (swagger, `docs/api-endpoint-catalog.json`, `dashboard/src/types/generated/openapi.ts`).
  The pre-push hook (`scripts/git-hooks/pre-push`) also checks `docs/qa/DASHBOARD.md`
  freshness; regenerate with `scripts/qa-generate-dashboard.py` when routes change.
- **Generated TS catalogs.** `cmd/dslschema -catalog-ts` writes
  `dashboard/src/types/generated/runtimeConfigCatalog.ts`; `TestGeneratedConfigCatalogTSIsFresh`
  (`pkg/dsl/schemagen/schemagen_test.go`) fails when it is stale. EX1.2 copies this pattern.
- **Auto-publish.** Confluence auto-publish is a queue, not a hook: rows are inserted into
  `confluence_publications` in the archive-save transaction (`pkg/storage/sqlite_confluence.go:196`)
  and drained by `(*Server).retryConfluencePublications` from the sweep in
  `startArchiveFinalizationRetry` (`archive_finalization_outbox.go`), on the execution leader
  at slot 0 only. The non-durable `runArchiveAttached` hook (`telemetry_acceptance.go:711`) is
  not suitable for report generation.
- **Bundle budgets.** `dashboard/scripts/check-bundle-budget.mjs` (limits),
  `run-bundle-budget.mjs`, `chunk-strategy.mjs`, pinned by `src/viteChunkStrategy.test.ts`.
  JS total is capped at 12.70 MiB raw / 3.72 MiB gzip on `origin/main`; the Test execution
  route at 520 KiB gzip with a `forbiddenAssets` list. `RunReportPage` is its own lazy chunk
  (`App.tsx:200`) and statically imports `ReportComposer` (`RunReportPage.tsx:24`).
- **Docs checker.** `scripts/check-docs.py` reads tracked files only, requires an index row
  for `docs/*.md` and `docs/guides/*.md`, and skips route checks for files marked
  `Status: Roadmap` — which is why this file carries that line.

### 1.8 Dependencies

```
EX1 ──► EX2 ──► EX3 ──► EX4 ──► EX6
                 │               ▲
                 └──────► EX5 ───┘     EX5 starts only after PR #504 merges
```

*2026-12-06: PR #504 merged (`b8e5c882d`); EX5 may start after EX1.*

PR #504 (metric SLAs) touches `TransactionSlaScoreboard.tsx`, `ReportComposer.tsx`, the archive
report and the SLA sections. EX1 and EX2 add new Go files and append-only edits, so they can
land before it. EX3 wraps cards at their call sites and adds optional props only. EX5 and
EX6.2 restructure files #504 edits and must follow it.

---

## EX1 — Catalog and definition model (Go only, bundle impact 0)

### EX1.1 Block catalog

**Goal.** One table names every report block, its label, its kind and its fallback.

**Where.** New `pkg/api/report_block_catalog.go`.

**Before → after.** Section labels live in `reportSectionLabels` (`report_sections.go`) and card
titles live in JSX. After: `reportBlockCatalog()` returns every block; section blocks are
derived from `reportSectionRegistry` so the two cannot disagree.

**Contract.**
```
type reportBlockSpec struct {
  ID, Label, Kind string        // Kind: "section" | "card"
  ServerOnly bool               // §1.4
  SectionFallback []string      // card only; registry ids, per base profile where they differ
  ViewKeys []string             // which ReportBlockRef.view keys the block honours
  Accepts []string              // snapshot parts allowed: "facts" | "tables" | "figures"
}
func reportBlockCatalog() []reportBlockSpec
func lookupReportBlock(id string) (reportBlockSpec, bool)
```

**Edge cases.** A card with a profile-dependent fallback (`card.kpi_scorecard`,
`card.findings`) declares both; lookup takes the base profile.

**Tests.**
- `TestReportBlockCatalogCoversSectionRegistry` — every `reportSectionRegistry` id has exactly one `section.<id>` block and the labels match `reportSectionTitle`.
- `TestReportBlockCatalogFallbacksAreRegistered` — every `SectionFallback` id exists in the registry.
- `TestReportBlockCatalogServerOnlyMatchesSpec` — the server-only set equals the list in §1.4.

**Done when.** `go test ./pkg/api -run 'ReportBlockCatalog'` passes.

### EX1.2 Generated TypeScript catalog

**Goal.** The dashboard reads block ids, labels and the shared vocabulary from a generated file.

**Where.** New `cmd/reportcatalog/main.go`; output
`dashboard/src/types/generated/reportBlockCatalog.ts`; a `//go:generate` line beside the one in
`pkg/api/openapi_gen.go`; `AGENTS.md` `cmd/` inventory (enforced by `scripts/check-docs.py`
`check_package_inventory`).

**Before → after.** No shared catalog. After: the generated file exports the block list, a
`ReportBlockId` union, and three vocabularies seeded now and consumed in EX5 — metric labels
and units, SLA status labels, and the time rule.

**Contract.** `-out <path>` writes; `-check` exits non-zero when the committed file is stale
(same flags as `cmd/dslschema`).

**Edge cases.** Output must be deterministic (sorted, no timestamps) so the freshness test is stable.

**Tests.**
- `TestReportBlockCatalogTSIsFresh` — the committed file equals a fresh render (pattern: `TestGeneratedConfigCatalogTSIsFresh`).
- Dashboard `reportBlockCatalog.test.ts` — ids are unique and every card id has a label.

**Done when.** `go run ./cmd/reportcatalog -check` and `python3 scripts/check-docs.py` pass.
Bundle: +1–2 KiB gzip once imported (EX3).

### EX1.3 Definition model and built-in definitions

**Goal.** A validated `ReportDefinition` type, and the three profiles expressed as definitions.

**Where.** New `pkg/api/report_definition.go`. Reads `buildRunArchiveReportProfiles()` and
`lookupRunArchiveReportProfile` (`archive_report.go`); does not edit them.

**Before → after.** Profiles are the only report shape. After: `builtinReportDefinitions()`
returns `builtin:executive`, `builtin:engineer`, `builtin:audit`, each mapping the profile's
`SectionOrder` to `section.<id>` blocks. `IncludedSections` and `SectionOrder` are untouched,
so `TestRunArchiveReportProfilesAreConsistentAndRenderable` keeps passing unchanged.

**Contract.**
```
func builtinReportDefinitions() []ReportDefinition
func normalizeReportDefinition(def ReportDefinition) (ReportDefinition, error)
```
Normalisation: known `base_profile`; ≤ 40 blocks; unique block-ref ids; known catalog ids;
`view` keys limited to the block's `ViewKeys`; byte caps from §1.1; `window.mode=absolute`
requires `from_ms < to_ms`.

**Edge cases.** An unknown block id is an error on write and is skipped into `NotCaptured` on
read, so a definition saved by a newer build still renders on an older one.

**Tests.**
- `TestBuiltinReportDefinitionsMatchProfiles` — block order equals `reportSectionsForProfile` for each profile.
- `TestNormalizeReportDefinitionRejects` — table of invalid shapes, one assertion per rule above.

**Done when.** `go test ./pkg/api -run 'ReportDefinition|RunArchiveReportProfiles'` passes.

### EX1.4 Render a definition server-only

**Goal.** HTML, PDF, Word and CSV render from a definition with no snapshots.

**Where.** `report_sections.go` (additive: `reportSectionsForDefinition`, a definition-aware
sibling of `reportApplicableSections`); `report_generator.go`
(`renderRunArchiveHTMLReportWithAnnotations` gains a definition-taking sibling);
`handlers_archive.go` (`handleGetRunArchiveReport`, `handleGetTestHTMLReport` read `definition=`).

**Before → after.** Only `profile=` selects content. After: `definition=builtin:<id>` is
equivalent to `profile=<id>` byte for byte; other ids resolve in EX4.3. Section blocks render
through the registry; card blocks render their fallback once, de-duplicated; hidden blocks are
dropped; anything else lands in `NotCaptured`. Block `title` overrides the section heading and
`note` prints under it.

**Contract.** `definition` and `profile` together are a 400 unless they agree.

**Edge cases.** The audit integrity check (`handlers_archive.go:523`) keys on
`base_profile == "audit"`, not only on the query parameter.

**Tests.**
- `TestRenderBuiltinDefinitionEqualsProfile` — HTML and CSV identical for the three profiles.
- `TestRenderDefinitionDeduplicatesFallbackSections`.
- `TestRenderDefinitionSkipsUnknownBlocksIntoNotCaptured`.
- `TestRenderDefinitionAuditVerifiesIntegrity`.

**Done when.** `go test ./pkg/api -run 'RenderDefinition|RenderBuiltinDefinition|ArchiveReport'` passes.

### EX1.5 List definitions route

**Goal.** The dashboard and CLI can list available definitions.

**Where.** New `pkg/api/route_registry_reports.go` (`reportsAPIRouteCatalog`), listed in
`route_registry_foundation.go`, registered in `server.go`; new `handlers_report_definitions.go`;
`route_classes.go`.

**Before → after.** `GET /api/v1/reports/profiles` (`integration_profiles.go:279`) lists
profiles. After: `GET /api/v1/reports/definitions?project_id=` returns the built-ins (project
templates join in EX4.3) with the block catalog version. The profiles route is unchanged.

**Contract.** Response `{ "definitions": [ReportDefinition], "catalog_version": "" }`.

**Edge cases.** `project_id` is required; without it the route answers 400 rather than
returning built-ins unscoped, so the access rule is the same before and after EX4.

**Tests.**
- `TestListReportDefinitionsReturnsBuiltins`.
- `TestListReportDefinitionsRequiresProjectViewer`.
- `TestAllControllerRoutesClassified` covers the new key.

**Done when.** `go generate ./pkg/api` leaves no diff after commit;
`python3 scripts/qa-generate-dashboard.py` output is committed; `go test ./pkg/api -run 'ReportDefinitions|RoutesClassified|RouteCatalog'` passes.

---

## EX2 — Compose endpoint (Go only, bundle impact 0)

Depends on EX1.

### EX2.1 Snapshot model and validation

**Goal.** A snapshot is either valid and inert, or rejected.

**Where.** New `pkg/api/report_compose_snapshot.go`.

**Before → after.** Nothing accepts client report content. After: `validateBlockSnapshots`
checks a `ComposeRequest` against the definition and the caps in §1.5.

**Contract.**
```
func validateBlockSnapshots(def ReportDefinition, snaps []BlockSnapshot) ([]validatedSnapshot, error)
type validatedFigure struct { ID, Title, Alt string; Width, Height int; SVG, PNG []byte }
```
Rules: `ref` names a block in the definition; the block is not server-only and accepts each
supplied part; an SVG must parse as XML with root `svg` and contain no `script`,
`foreignObject`, event-handler attribute, or `href` other than a same-document fragment; a PNG
is decoded and re-encoded server-side (never passed through) and its real dimensions replace
the claimed ones; every figure has a PNG; all strings are valid UTF-8 without control characters.

**Edge cases.** Duplicate `ref`; a snapshot for a hidden block (ignored, not an error);
decompression bombs (bound the decoded pixel count before allocating).

**Tests.**
- `TestComposeRejectsMalformedOrOversizedFigures` — one case per rule and cap.
- `TestComposeRefusesSnapshotsForServerOnlyBlocks` — every id in §1.4, plus any snapshot under `base_profile=audit`.
- `TestComposeReencodesPNG` — output bytes differ from input and carry no ancillary chunks.

**Done when.** `go test ./pkg/api -run 'Compose'` passes.

### EX2.2 Captured-block rendering

**Goal.** A validated snapshot renders inside the existing report shell.

**Where.** One appended fragment in `report_section_templates.go` (captured block: heading,
scope line, facts grid, tables, figures, notes, provenance); `report_generator.go`
(`runArchiveHTMLReportData` gains a per-request map of captured blocks);
`report_sections.go` (a captured block is a `renderedReportSection` with the block ref's title).

**Before → after.** Sections come only from the registry. After: for a card block with a
snapshot, the captured fragment replaces the fallback; without one, EX1.4 behaviour applies.

**Contract.** Figures are emitted only as
`<img data-chart-id="…" alt="…" src="data:image/svg+xml;base64,…">` inside the existing
`.charts` wrapper. Each captured block ends with a provenance line: *"Dashboard view captured
by {actor} at {server receive time}; {scope}."* The actor comes from the request identity,
never from the body.

**Edge cases.** A table wider than the page keeps the shell's existing wide-table class; an
empty snapshot (no facts, tables or figures) is treated as absent.

**Tests.**
- `TestComposeEscapesSnapshotText` — markup in labels, cells, notes and titles is rendered as text.
- `TestComposeEmitsFiguresOnlyAsDataImages` — no inline `<svg>` from client input reaches the document.
- `TestComposeStampsProvenanceFromRequestIdentity`.
- `TestComposeFallsBackWithoutSnapshot`.

**Done when.** `go test ./pkg/api -run 'Compose'` passes.

### EX2.3 PDF and Word from a composed document

**Goal.** The composed HTML converts through the existing paths, figures included.

**Where.** `report_export_chromium.go` — extract the document-string half of
`renderRunArchiveReportPDFViaChromium` into a helper that takes finished HTML and a footer
label; `report_docx_html.go` — `chartsBlock` also accepts `img[data-chart-id]`;
`report_document_charts.go` — a constructor that builds a `reportDocumentChart` (PNG plus the
zlib RGB the text PDF needs) from a decoded image; `archive_report_docx.go` /
`archive_report_pdf.go` callers.

**Before → after.** PDF and Word charts are always the five server-built ones. After:
captured figures are added to the chart set under their `data-chart-id`, so Word embeds the
client PNG and the built-in text PDF (no Chromium) embeds the same raster.

**Edge cases.** Chart-id collisions between server charts and captured figures (namespace
captured ids by block ref); Chromium unavailable — see open decision 5.

**Tests.**
- `TestComposeDOCXEmbedsClientPNG` — the package contains one media part per captured figure, in document order.
- `TestComposePDFViaChromiumCarriesFigures` (guarded like the existing Chromium tests).
- `TestComposeTextPDFFallbackEmbedsRaster`.
- `TestProfileDOCXUnchanged` — a profile report's Word output is byte-identical before and after.

**Done when.** `go test ./pkg/api -run 'Compose|DOCX|ReportPDF'` passes.

### EX2.4 Compose route

**Goal.** One endpoint turns a definition plus snapshots into a file.

**Where.** New `pkg/api/report_compose.go` (handler); `route_registry_reports.go`;
`route_classes.go`.

**Before → after.** Exports are `GET` with query parameters only. After:
`POST /api/v1/tests/{id}/report/compose?format=html|pdf|docx` returns the document with the
same `Content-Disposition` conventions as `handleGetRunArchiveReport`.

**Contract.** Access `viewerProjectAccessWithBodyLimit(resolveTestProjectID, 8<<20)`. The
handler builds the report exactly as `handleGetRunArchiveReport` does (archive lease, report
cache, `enrichArchiveReportForProfile`, annotations for `base_profile`, population,
`comparison_id`), then renders. Nothing from the request is persisted.

**Edge cases.** Unknown `format` → 400; body over the cap → 413; a definition id that names a
stored template is resolved server-side and the inline body must match its revision or be
omitted; a run with no archive → the same error the `GET` route gives.

**Tests.**
- `TestComposeRouteRequiresProjectViewer`.
- `TestComposeRouteBodyLimit`.
- `TestComposeRouteDoesNotPersist` — annotations and drafts are unchanged after a call.
- `TestComposeRouteMatchesGetForBuiltinWithoutSnapshots`.

**Done when.** `go generate ./pkg/api` is clean; QA dashboard regenerated;
`go test ./pkg/api -run 'Compose|RoutesClassified'` passes.

---

## EX3 — Registry, first three cards, report builder

Depends on EX1 and EX2. Wraps PR #504's files at call sites only.

### EX3.1 Block registry

**Goal.** One TypeScript entry per card describes how to capture it.

**Where.** New `dashboard/src/components/runReport/blocks/registry.ts`, `types.ts`.

**Contract.**
```ts
interface ReportBlock<V extends JsonObject> {
  id: ReportBlockId                 // from the generated catalog
  defaultView: V
  snapshot(ctx: BlockContext, view: V, host: HTMLElement): Promise<BlockSnapshot>
  Stage: LazyExoticComponent<FC<{ ctx: BlockContext; view: V }>>   // fixed 820 px wide, animation off
}
interface BlockContext { report; summaries; resources; population; comparisonId; timeZone }
```

**Before → after.** Cards are hand-placed JSX with no shared identity. After: the registry is
the single list the builder iterates. `RunReportPage.tsx` keeps its layout.

**Edge cases.** A catalog card with no registry entry is allowed during rollout but reported
by a test allow-list that must shrink to empty by EX6.1.

**Tests.** `registry.test.ts` — every registered id exists in the generated catalog; every
`defaultView` survives a JSON round trip and uses only the block's `ViewKeys`.

**Done when.** `npx vitest run src/components/runReport/blocks` passes. Bundle: lives in the
`ReportBuilder` chunk (EX3.6).

### EX3.2 Figure capture and the off-screen stage

**Goal.** Turn a mounted chart into an SVG and a PNG at a fixed size.

**Where.** New `blocks/captureFigure.ts`, `blocks/BlockStage.tsx`. `captureFigure` calls
`buildChartSVG` from `exportableChartUtils.ts` but lives in a new file, because
`exportableChartUtils.ts` is on the Test execution route's static graph.

**Before → after.** Per-chart SVG download exists (`SeriesChartExport`). After: the same
sanitised SVG is also rasterised through a canvas to PNG at 2× for print.

**Contract.** `captureFigure(svg: SVGSVGElement, meta) → Promise<{ svg_b64, png_b64, width, height }>`.
`BlockStage` mounts a block's `Stage` in a hidden, fixed-width container, waits for layout,
captures, and unmounts.

**Edge cases.** Fonts not yet loaded (await `document.fonts.ready`); themes (capture resolves
computed paints, so the report always uses the light palette — force it on the stage); a
canvas tainted by an external image (cannot occur after `buildChartSVG` strips external URLs —
assert it); SVG over 512 KiB (downsample the series, then fail with a clear message).

**Tests.** `captureFigure.test.ts` — output has no `script`, handler attribute or external
`href`; dimensions equal the stage size; oversize input yields the documented error.

**Done when.** Vitest passes.

### EX3.3 Timeline view state

**Goal.** The synchronized timeline can report and restore what it is showing.

**Where.** `dashboard/src/components/runReport/SynchronizedTimeline.tsx` (state at lines
434–438: `zoomState`, `visibleLanes`, `visibleTransactions`, `selectedOnly`); `blocks/timeline.ts`.

**Before → after.** Lanes, transaction scope and zoom are component state, lost on reload.
After: two optional props, `viewState` and `onViewStateChange`. Omitted, behaviour is
unchanged. Supplied, the component is controlled for those four values.

**Contract.** `TimelineViewState { graphs: string[]; transactions: string[]; selectedOnly: boolean; window: { mode; from_ms; to_ms } }`.
The block's snapshot yields one figure per visible lane, plus a table of the window's summary
statistics.

**Edge cases.** A saved lane id that no longer exists or has no data for this run is dropped
with a note; `window.mode=steady` resolves against this run's load stages; absolute bounds
outside the run clamp to the recorded range.

**Tests.** `SynchronizedTimeline.test.tsx` — `viewState` restores lanes and window; without
the props, the existing tests pass untouched. `timeline.block.test.ts` — snapshot has one
figure per lane and a scope line naming the window.

**Done when.** Vitest passes. Coordinate with the page track's "view state in URL" package so
both use the same `TimelineViewState`.

### EX3.4 KPI scorecard and SLA scoreboard blocks

**Goal.** The two most-used non-chart cards are capturable.

**Where.** `blocks/kpiScorecard.ts` (reads the `kpis` already built by `buildReportKpis`);
`blocks/slaScoreboard.ts`; `TransactionSlaScoreboard.tsx` gains optional `viewState` /
`onViewStateChange` for sort and result filter (call site `RunReportPage.tsx:1301`).

**Before → after.** Scoreboard sort and filter are local state. After: optional controlled
props, default behaviour unchanged. The KPI block snapshots facts (label, value, tone); the
scoreboard block snapshots one table in the on-screen order with the active filter applied.

**Edge cases.** Rows hidden by the result filter are omitted and the scope line says so
("Fail and Warn only, 3 of 4 transactions"); approximate percentiles keep their "≈" marker;
the status text is taken from the generated catalog, not from the component.

**Tests.** `slaScoreboard.block.test.ts` — table order equals the sorted view; filter appears
in scope. `kpiScorecard.block.test.ts` — one fact per KPI, tone follows the KPI state.

**Done when.** Vitest passes. Depends on PR #504 only in that it must be rebased onto it if
#504 merges first; the props are additive either way.

### EX3.5 "Add to report" and the working draft

**Goal.** Any registered card can be added to the report with its current view.

**Where.** New `runReport/blocks/ReportBlockFrame.tsx` (thin; in the page chunk);
`runReport/blocks/draftStore.ts`; call-site wraps in `RunReportPage.tsx` for the three cards.

**Before → after.** Cards offer CSV and SVG. After: an **Add to report** control sits beside
them. It appends `{ block, view }` to the run's working draft and confirms in place
("Added — 4 blocks in report"). Adding the same card twice with different views is allowed.

**Contract.** `useReportDraft(testId) → { definition, add, update, remove, move, reset }`.
In EX3 the draft is held in memory for the session; EX4.1 persists it.

**Edge cases.** The 40-block cap (control disables with a reason); a card on a tab that has
no data (control hidden); keyboard and screen-reader labelling ("Add Synchronized timeline to
report").

**Tests.** `ReportBlockFrame.test.tsx` — adds with the captured view; respects the cap.
`draftStore.test.ts` — add, move, remove, reset.

**Done when.** Vitest passes. Bundle: +1–2 KiB gzip in the `RunReportPage` chunk.

### EX3.6 Report builder

**Goal.** A builder where the preview is the output.

**Where.** New lazy chunk `dashboard/src/components/ReportBuilder.tsx` with
`runReport/builder/*` (tray, template picker, preview frame); `RunReportExportDialog.tsx`
gains a "Build a report" entry; `RunReportPage.tsx` makes `ReportComposer` a lazy import.

**Before → after.** Export offers three fixed audiences. After:
- **Tray** — the definition as an outline: drag to reorder (with keyboard move up/down), hide,
  rename, a note field per block, and a page count read from the preview.
- **Start from** — "Exactly what I see" (the current tab's registered cards with their live
  view), Executive, Engineer, Audit (from `GET /api/v1/reports/definitions`).
- **Preview** — the HTML returned by `POST …/report/compose?format=html`, shown in a sandboxed
  iframe the way `ReportComposer.tsx` previews today. Downloads call the same endpoint with
  `pdf` or `docx`, so the preview and the file come from one request shape.

**Edge cases.** Capture runs block by block with progress and can be cancelled; a block that
fails to capture falls back to its server section and is flagged in the tray; Audit hides
"Add to report" for card blocks.

**Tests.** `ReportBuilder.test.tsx` — reorder, hide and note change the posted definition;
template switch replaces blocks after confirmation; a capture failure is surfaced.

**Done when.** Vitest passes; `npm run bundle:check` passes (see EX3.7).

### EX3.7 Bundle budget and end-to-end proof

**Goal.** The builder ships without loading on other routes, with one browser test of the path.

**Where.** `dashboard/scripts/chunk-strategy.mjs`, `src/viteChunkStrategy.test.ts`,
`dashboard/scripts/check-bundle-budget.mjs` (add `/ReportBuilder/` to the Test execution
route's `forbiddenAssets`; recalibrate the JS total with a dated comment in the file's
existing style); Playwright spec beside `tier0-report-results.spec.ts`.

**Before → after.** *(Updated 2026-12-06.)* The owner's aggregate limits (JS 15 MiB raw / 5 MiB
gzip) leave room for the builder chunk, so no recalibration is planned; record the measured
size in the PR. The Test execution route budget (481.1 of 520 KiB gzip after PT2) is the guard.

**Tests.**
- `viteChunkStrategy.test.ts` — `ReportBuilder` is its own chunk and is not in the initial shell or the Test execution route.
- Playwright `report builder exports the zoomed timeline` — zoom the timeline, add it, export HTML; the document contains the scope line with the window and one figure per visible lane.

**Done when.** `npm run bundle:check` and the Playwright spec pass. Bundle: est. +10–15 KiB
gzip in the new lazy chunk.

---

## EX4 — Templates and drafts

Depends on EX3.

### EX4.1 Persisted run draft

**Goal.** A run's report draft survives reloads and is shared as decided (open decision 1).

**Where.** `pkg/api/report_draft.go` (new); `handlers_report_definitions.go`; the store
accessors already exist — `GetRunReportAnnotations` and `CompareAndSwapRunReportAnnotations`
(`pkg/storage/run_report_records.go`) take any `profile` string.

**Before → after.** `run_report_annotations(test_id, profile, payload_json)` holds one row per
audience. After: the draft is stored in the same table under a reserved key that
`normalizeReportProfileID` can never produce (`@draft`, or `@draft:<subject>` if drafts are
per user). **No migration.** Draft accessors bypass `normalizeReportProfileID`; the annotation
handlers keep rejecting unknown profiles, so the reserved key is unreachable through them.

**Contract.** `GET` returns `{ definition, revision }`; `PUT` takes `{ definition, expected_revision }`
and answers 409 on a stale revision (compare-and-swap on the stored payload).

**Edge cases.** Rows cascade with the run (`REFERENCES tests(id) ON DELETE CASCADE`). The
dataset export (`run_dataset_export.go:332`) iterates known profiles only, so drafts are not
exported — state this in the route description. Snapshots are never stored in a draft.

**Tests.** `TestReportDraftRoundTrip`, `TestReportDraftCompareAndSwapConflict`,
`TestReportDraftKeyUnreachableThroughAnnotations`, `TestReportDraftNotInDatasetExport`,
`TestReportDraftRBAC`.

**Done when.** `go test ./pkg/api -run 'ReportDraft'` passes; routes regenerated.

### EX4.2 `report_definitions` migration and store

**Goal.** Project templates have durable, revisioned storage.

**Where.** `pkg/storage/schema_migration_runner.go` (append `reportDefinitionsMigration()`,
version 107 or next free); new `pkg/storage/report_definitions.go`; every file in §1.7
"What a new table must also update".

**Before → after.** No template storage. After: one table,
`report_definitions(id, project_id, name, owner, revision, definition_json, created_at, updated_at)`
with an index on `project_id` and a unique `(project_id, name)`.

**Dialect notes.** SQLite: `INTEGER` revision, `DATETIME` timestamps. PostgreSQL: `BIGINT`,
`TIMESTAMPTZ`. No boolean columns, so no `rewriteSQL` entries are needed; runtime queries use
`?` placeholders as elsewhere in `SQLiteStore`. Do not reuse `dashboard_definitions`: its
typed panel validation and 20-per-project cap would be shared.

**Contract.** `ReportDefinitionStore { List(projectID); Get(id); Create(def); Update(def, expectedRevision); Delete(id, projectID, expectedRevision) }`
— revision semantics copied from `dashboard_definitions.go`. Cap: 50 templates per project.

**Edge cases.** Project delete removes templates (add to `sqlite_projects.go:1827`);
`definition_json` is hidden in the DB browser (`browse_policy.go`).

**Tests.** `TestReportDefinitionRevisionConflict`, `TestReportDefinitionsDeletedWithProject`,
`TestReportDefinitionNameUniquePerProject`, a `postgres_integration` twin,
`TestSchemaMigrationFingerprintsMatch`, `TestSchemaHeadCatalogIsCurrent`.

**Done when.** `go test ./pkg/storage` passes on SQLite;
`go test -tags postgres_integration ./pkg/storage -run 'ReportDefinition|SchemaHead'` passes;
`go generate ./pkg/storage` leaves no diff.

### EX4.3 Template routes

**Goal.** Create, update, delete and list project templates.

**Where.** `handlers_report_definitions.go`, `route_registry_reports.go`, `route_classes.go`.

**Before → after.** EX1.5 lists built-ins. After: the list also returns the project's
templates; `POST`, `PUT` and `DELETE` manage them; `definition=<uuid>` resolves on the export
routes and on compose, scoped to the run's project.

**Contract.** Writes use `editorImportAccess(resolveProjectIDFromQuery, 256<<10)`; `PUT` and
`DELETE` require the current revision. Built-in ids are read-only (403 on write). Templates
are normalised by `normalizeReportDefinition` and, per open decision 2, reject
`window.mode=absolute`.

**Edge cases.** A template referenced from another project → 404, not 403; a template whose
blocks no longer exist renders with those blocks in `NotCaptured`.

**Tests.** `TestReportDefinitionCRUD`, `TestReportDefinitionWriteRequiresEditor`,
`TestReportDefinitionCrossProjectIsNotFound`, `TestBuiltinReportDefinitionsAreReadOnly`,
`TestTemplateRejectsAbsoluteWindow`.

**Done when.** `go test ./pkg/api -run 'ReportDefinition'` passes; routes and QA dashboard regenerated.

### EX4.4 Template and draft UI

**Goal.** Save the current report as a template, reuse it on any run, and keep a per-run draft.

**Where.** `runReport/builder/*`, `draftStore.ts` (now backed by the draft routes),
`hooks/api/` (new `useReportDefinitionsApi.ts`).

**Before → after.** The builder starts from built-ins and holds the draft in memory. After:
"Start from" lists project templates; **Save as template** stores the definition (absolute
windows become "full run" with a notice); **Update template** needs the current revision;
the draft autosaves with a visible state ("Saved", "Saving…", "Changed elsewhere — reload").

**Edge cases.** A 409 on the draft offers reload or overwrite; a viewer can build and export
but cannot save a draft or template (controls disabled with the reason); applying a template
to a run that lacks some blocks' data marks them "No data in this run" in the tray.

**Tests.** Vitest for save, update conflict, and viewer restrictions; Playwright
`saved template applies to another run`.

**Done when.** Vitest and the Playwright spec pass; `npm run bundle:check` passes. Bundle:
+2–3 KiB gzip in the `ReportBuilder` chunk.

---

## EX5 — Single computation

Starts only after PR #504 merges. Depends on EX1.2.

### EX5.1 KPIs computed once, on the server

**Goal.** The page and every export read the same headline numbers.

**Where.** `pkg/api/archive_report.go` / `report_headline.go` (new `kpis` field on
`RunArchiveReport`); `dashboard/src/components/runReport/runReportModel.ts` (`buildReportKpis`
reduced to formatting and baseline deltas); `types.ts`.

**Before → after.** `buildReportKpis` derives avg, P95, P99, error rate, peak TPS, goal TPS and
peak VUsers in the browser, per population. After: the report carries one KPI list per
population with value, unit, percentile source and "approximate" flag; the executive and
technical overview sections read the same list.

**Edge cases.** Older cached reports without the field (the dashboard falls back to the
current derivation for one release, behind a single guarded branch); the report cache key
(`archive_report_cache.go`) must change with the report schema version.

**Tests.** `TestReportKPIsMatchOverviewPerPopulation`; dashboard `runReportModel.test.ts` —
values pass through unformatted; `TestReportKPIsPercentileSourceIsDeclared`.

**Done when.** `go test ./pkg/api -run 'ReportKPI|ArchiveReport'` and vitest pass. Bundle: neutral.

### EX5.2 One SLA status vocabulary

**Goal.** A transaction at 94% of its limit reads the same on the page and in every export.

**Where.** `pkg/api/report_verdict.go` `evaluateSLARow` (today returns
`"Pass — N% of SLA"` with class `warn`, line 602); `TransactionSlaScoreboard.tsx` (maps kind
`warn` to "Warn", line 45); `report_block_catalog.go` status vocabulary; the generated TS.

**Before → after.** Two spellings of one state. The labels themselves are fixed earlier by
`SPEC-page-track.md` PT1.8 (its before → after table is the source; a near-limit pass reads
"Pass — near limit (94%)"). This package moves that vocabulary into the catalog: the status set
(`pass`, `warn`, `fail`, `not_observed`, `no_sla`) with one label and one detail template each,
read by both sides. If PT1.8 has not landed, this package applies its table as well.

**Edge cases.** CSV and the analysis ZIP (`transaction_sla.csv`) carry the stable status key
in a new column and keep the existing text column; CTRF and the agent brief are unchanged.

**Tests.** `TestSLAStatusVocabularyIsShared` — every status `evaluateSLARow` can return is in
the catalog; dashboard test asserts the scoreboard reads labels from the generated file.

**Done when.** Go and vitest suites pass; existing golden report fixtures are regenerated in
the same PR with the label change called out.

### EX5.3 Breach windows on the server

**Goal.** Breach bands on the timeline and in exported charts are the same intervals.

**Where.** *(2026-12-06: produce both kinds — raw intervals over the limit, as the timeline
shades them, and sustained periods as the run-shape strip computes them in
`runReport/charts/runShapeModel.ts` `sustainedBreachWindows`; the strip and the timeline then read
the server's lists.)* `archive_report.go` (new `breach_windows` on the report, built from
`SummaryTimeline` and the goal config); `runReportModel.ts` `buildBreachWindows` (kept only
for the zoomed-window recomputation, fed by server intervals); `report_charts.go` (shade the
same windows on the P95 and error charts).

**Edge cases.** Runs with no goal config (field omitted); a breach spanning an evidence gap is
split at the gap.

**Tests.** `TestBreachWindowsMergeAdjacentIntervals`, `TestBreachWindowsSplitAtEvidenceGap`,
dashboard `runReportModel.test.ts` — server windows clip correctly to a zoom window.

**Done when.** Go and vitest suites pass.

### EX5.4 RCA gating and one time rule

**Goal.** Remove two visible contradictions between page and export.

**Where.** `report_sections.go` `reportSectionApplies` (no entry for `rca` today, so it always
renders); the gates from `combineAnalysisGates` / `analysisGatesFromSettings`
(`project_analysis_settings.go`); `report_section_templates.go` (headers hard-coded as
"Time (UTC)", line 675); the catalog's time rule.

**Before → after.** The export prints a ranked root-cause section for a project whose page
says root-cause analysis is not enabled. After: `rca` applies only when the project's
`RootCause` gate is on or a saved analysis exists; otherwise it is listed under "Not
captured". Timestamps follow the single rule chosen in open decision 3, and every time column
names its zone.

**Tests.** `TestRCASectionFollowsProjectGate`, `TestReportTimeColumnsNameTheirZone`.

**Done when.** `go test ./pkg/api -run 'RCASection|ReportTime|ArchiveReport'` passes.

### EX5.5 Parity test

**Goal.** A captured card and its fallback section cannot drift apart silently.

**Where.** New `pkg/api/report_parity_test.go`; shared fixture under
`dashboard/src/components/runReport/__fixtures__/`; a small vitest that writes each
fallback-mapped block's snapshot table for the fixture.

**Contract.** For every card with a `SectionFallback`, the snapshot's table (label → value
set) must equal the rows the section's `reportSectionRenderer.CSV` writes for the same
fixture, after normalising number formatting.

**Edge cases.** Cards whose fallback is deliberately coarser (`card.timeline` → `graphs`) are
compared on the whole-run view only; exemptions are an explicit allow-list with a reason.

**Tests.** `TestCardSnapshotsMatchSectionCSV` (Go side reads the vitest output committed as a
golden); `blockParity.test.ts` (fails when the golden is stale).

**Done when.** Both suites pass and the allow-list has no unexplained entries.

---

## EX6 — Converge and new outputs

Depends on EX4 and EX5.

### EX6.1 Remaining cards adopt the registry

**Goal.** Every card on the page can be added to a report.

**Where.** `blocks/*` and call-site wraps, in this order *(re-ordered 2026-12-06 by section)*:
Verdict (SLA margin, run-shape strip, findings) → Performance (`RunReportGroupBreakdown` in
groups or stages mode, latency distribution, scalability curve with `LoadImpactHeatmap` as its
table) → Where time goes (anatomy stack, `TransactionTimeAnatomy`, connection, payload, phases
timeline, exemplar scatter, root cause) → Errors (errors timeline, error patterns, SOAP faults)
→ Infrastructure (load-generator band and lanes, system-under-test band) → Setup (Targets, the
embedded `TestExecutionArchive` views: SOAP, LLM, browser, imported dashboards, setup).

**Before → after.** Three cards are capturable. After: the EX3.1 allow-list is empty.

**Edge cases.** The 3D load-impact view captures as its 2D summary (the existing SVG export
already does this); exemplar and drill-down tables cap at 50 rows with the cap stated in scope.

**Tests.** `registry.test.ts` — no catalog card is unregistered; one block test per card.

**Done when.** Vitest passes; one PR per group above. Bundle: ~+1 KiB gzip per group, in the
`ReportBuilder` chunk.

### EX6.2 Retire the composer's edit layout

**Goal.** Two renderings of a report instead of three.

**Where.** `dashboard/src/components/ReportComposer.tsx` and `.css`; `TestExecution.tsx:76`
(lazy import); `RunReportPage.tsx:1779`.

**Before → after.** "Edit commentary" shows a separate React layout. After: commentary
(title, prepared by, executive narrative, per-section comments, verdict override, findings)
is edited in the builder tray beside the block it belongs to and saved through the existing
annotations routes; the composer's preview and print move into the builder.

**Edge cases.** The older Test execution workspace still links to the composer — point it at
the builder for the run. Must follow PR #504, which edits this file.

**Tests.** Port `ReportComposer.test.tsx` cases that cover saving annotations; delete layout
tests; Playwright `commentary edited in the builder appears in the PDF`.

**Done when.** Vitest and Playwright pass. Bundle: est. −5 to −8 KiB gzip.

### EX6.3 PowerPoint export

**Goal.** A deck with one block per slide.

**Where.** New `pkg/api/report_pptx.go`; `report_compose.go` (`format=pptx`).

**Approach.** Generated on the server, in Go, as a hand-written PresentationML package — the
same approach `writeReportDOCXPackage` takes for Word, with no new dependency. It consumes the
same inputs as the composed document: validated snapshots (facts, tables, PNG figures) and,
for server blocks, the section's CSV rows and the server charts as PNG
(`rasterizeReportCharts`). A browser-side library was rejected: it would add a large chunk
against a budget with 7 KiB of headroom.

**Before → after.** No deck output. After: title slide (run, verdict, prepared by); one slide
per block with title, scope line, figure or table, note as speaker notes; long tables split
across slides at 12 rows.

**Edge cases.** Blocks with neither a figure nor a table render facts as a tile grid;
server-only blocks render their CSV rows as a table.

**Tests.** `TestPPTXPackageIsWellFormed` (required parts and relationships),
`TestPPTXOneSlidePerBlock`, `TestPPTXSplitsLongTables`, `TestPPTXEscapesText`.

**Done when.** `go test ./pkg/api -run 'PPTX'` passes and the file opens in PowerPoint and
LibreOffice (manual check recorded in the PR). Bundle: 0.

### EX6.4 Generate and publish at run end

**Goal.** A project template can produce its report automatically when a run's archive is final.

**Where.** A second migration (next free version) for a small queue table
`report_auto_outputs(test_id, definition_id, format, status, attempts, error, artifact, created_at, updated_at)`;
`pkg/storage` enqueue in the archive-save transaction, beside the Confluence enqueue
(`sqlite_confluence.go:196`); `(*Server).retryReportAutoOutputs` called from the sweep in
`startArchiveFinalizationRetry` next to `retryConfluencePublications`; `confluence_client.go`
`confluencePageBody` (optionally built from the definition).

**Before → after.** Only Confluence auto-publishes, with a fixed two-table page. After: a
template with `auto.on_run_end` renders server-only (§1.6) in the chosen formats, stores each
file as a declared archive artifact, and, when `auto.confluence` is set, publishes a page
whose body follows the template's blocks.

**Edge cases.** Runs on the execution leader at slot 0 only, like the Confluence retry;
bounded attempts (3) with the failure recorded and visible on the run; never changes the
run's recorded outcome; a template deleted before the job runs abandons the job.

**Tests.** `TestReportAutoOutputEnqueuedAtArchiveCommit`, `TestReportAutoOutputRetriesAreBounded`,
`TestReportAutoOutputOnlyOnPrimaryLeader`, `TestReportAutoOutputAbandonedWhenTemplateDeleted`,
plus the migration tests listed in EX4.2.

**Done when.** `go test ./pkg/api ./pkg/storage -run 'ReportAutoOutput|SchemaMigration|SchemaHead'` passes.

### EX6.5 `apexctl report export`

**Goal.** Reports from the command line.

**Where.** New `cmd/apexctl/report.go`, registered in the command table in `main.go`
(alongside `archive` and `brief`); `api_client.go`.

**Contract.** `apexctl report export <run> [--definition <id|name> | --profile <id>] --format html|pdf|docx|pptx|csv [-o file]`;
`apexctl report definitions --project <id>`.

**Before → after.** The CLI can export the dataset and the agent brief only. After: it calls
the existing `GET` report routes with `definition=`. Output is server-rendered; the command
prints the blocks listed as not captured to stderr.

**Edge cases.** `--definition` by name is resolved within the run's project and must be
unambiguous; exit codes follow `exit_codes.go`.

**Tests.** `TestReportExportCommandBuildsRequest`, `TestReportExportWarnsOnNotCapturedBlocks`,
`TestReportExportRejectsDefinitionAndProfileTogether`.

**Done when.** `go test ./cmd/apexctl -run 'ReportExport'` passes.

### EX6.6 Documentation

**Goal.** Users and operators can find and understand the builder.

**Where.** New `docs/REPORT_BUILDER_GUIDE.md` with a row in `docs/INDEX.md` (required by
`check_index_membership`); the in-app help catalog `runReport/runReportHelpCatalog.ts`;
`AGENTS.md` (new `cmd/reportcatalog`, new routes).

**Content.** What a block is; captured versus server-rendered; the provenance line; what CLI
and scheduled reports include; caps; RBAC.

**Tests.** `python3 scripts/check-docs.py` (route strings in the guide must be registered,
so this lands after the routes).

**Done when.** `python3 scripts/check-docs.py` passes and the help bundle is rebuilt.

---

## Open decisions

| # | Decision | Recommended default | If you choose the alternative |
|---|---|---|---|
| 1 | Run draft: shared per run, or per user? | **Shared per run** (`@draft`), with compare-and-swap. One draft matches "one assessment per run" and lets a lead finish an engineer's draft. | Per user (`@draft:<subject>`): no conflicts, but drafts are invisible to colleagues, rows multiply per run, and "who has the current report" becomes a question. |
| 2 | Do templates store only relative windows ("full run", "steady state")? | **Yes.** Absolute windows are allowed in drafts only. | Allowing absolute windows in templates makes a template silently wrong on the next run, whose timestamps differ. |
| 3 | Export time zone: UTC, viewer-local, or both? | **Viewer-local with the zone named, plus UTC in the header.** Matches the page; the zone travels in `ComposeRequest.time_zone`. Server-only renders (CLI, auto) use UTC. | UTC only: unambiguous but disagrees with the page. Local only: ambiguous when a PDF is forwarded. |
| 4 | Which dashboard-only cards get a server renderer so CI and scheduled reports include them? *(2026-12-06: scalability, insights and targets no longer need one — they are server fields; the latency distribution is the main new candidate.)* | **Windowed timeline lines first** (`svgLineChart` is already multi-series), then load impact as a table. Exemplars and iteration replay stay browser-only. | Each added renderer is a second implementation to keep in step — the cause of today's drift. None at all means scheduled reports stay close to today's content. |
| 5 | No Chromium on the controller: fall back to the text PDF, or refuse? | **Fall back**, with raster figures and a first-page notice — the same behaviour as profile PDFs today. | Refusing gives a clearer failure but means PDF export stops working on hosts where it works now. |
| 6 | *(Settled 2026-12-06: the owner set JS 15 MiB raw / 5 MiB gzip; no recalibration needed.)* Recalibrate the aggregate JS budget for the builder chunk? | **Yes, by the measured size** (est. 10–15 KiB gzip), with a dated note; the Test execution route budget stays at 520 KiB and gains a `forbiddenAssets` entry. | Holding the total requires finding an equal offset first; EX6.2 returns 5–8 KiB but lands much later. |
| 7 | Captured figures are images without selectable text. Is alt text plus a data table under each figure enough? | **Yes** — every figure carries alt text and the block's summary table; the full series is available as the block's CSV. | Requiring selectable chart text means server-side chart rendering for every card, which is decision 4 taken to its limit. |

New decisions raised by this spec:

| # | Decision | Recommended default |
|---|---|---|
| 8 | EX6.4 needs a second small table for the auto-output queue. Accept a second migration, or defer auto-generation? | Accept it; reusing `confluence_publications` would overload a table with a different key. |
| 9 | Where do auto-generated files live — as declared artifacts in the run archive, or only as a Confluence page? | Archive artifacts (downloadable from the run, covered by retention), with Confluence optional per template. |
| 10 | Should drafts travel in the dataset export (`run_dataset.json`)? | No for now; commentary already travels through annotations. Revisit if imported runs need their report layout. |
| 11 | Template cap per project (spec assumes 50) and whether templates can be shared across projects in a domain. | 50, project-scoped only. |
