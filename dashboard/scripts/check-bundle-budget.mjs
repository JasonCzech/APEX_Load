import { readdir, readFile } from 'node:fs/promises'
import { extname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'

const kib = (value) => value * 1024
const mib = (value) => value * 1024 * 1024

// These limits are based on the deterministic production build. The raw JS cap
// includes modest headroom for structural scanners and other parser-heavy code;
// compressed aggregate and route-specific limits remain the transfer/startup
// regression guards. They are not an assertion that the current bundle has
// reached its long-term size target. The aggregate ceilings were recalibrated
// after the deterministic 2026-08-25 CloudTest parity, composition-timeline,
// report-export expansion, and the ART-aware production-profile sizing UI.
// Modal-only dependencies remain off the Scripts route, and the tighter
// per-asset and route budgets continue to catch loading regressions
// independently of intentionally deferred feature chunks.
// The 2026-10-05 committed HEAD baseline independently measured 6.93 MiB JS /
// 1.93 MiB gzip and 888.47 KiB CSS / 159.10 KiB gzip. The composed candidate
// includes deferred resource inspection and measures 6.99 MiB / 1.95 MiB JS
// and 890.47 KiB / 160.75 KiB CSS after the access-style split. The scoped
// composed-review QA bundle retains both builds and their exact inventories.
// Reconcile only aggregate inventory limits with modest measured headroom;
// individual assets, route budgets and forbidden startup dependencies remain
// separate strict guards. Deferred feature inventory is not startup cost.
//
// 2026-10-16 recalibration. The check had failed on main since at least
// 2026-10-06, so builds of main were measured day by day:
// - JS: 7.11 MiB on 10/06, 7.42 on 10/09, 7.78 on 10/12, 7.99 on 10/14
//   and 8.12 on 10/15.
// - ScriptEditor raw: 628, 647, 689, 761 and 766 KiB over the same days.
// - CSS: 897 KiB to 999 KiB.
// The growth is shipped features in deferred chunks: the editor's replay
// debugger, source mapping and full-source review; LoadRunner parity; native
// analytics and RCA views; and live monitoring evidence.
// Two structural regressions were fixed rather than budgeted:
// - Routes imported the shell entry. A moved navigation guard, unpinned
//   shared modules, and one unordered chunk group (whose first-visited
//   module claimed the others' dependencies) put them in the entry.
// - The execution route statically loaded the saved-archive view and the
//   report composer.
// The fixed build measures:
// - JS: 8.13 MiB / 2.32 MiB gzip, largest asset ScriptEditor at 758 KiB
//   raw / 202 KiB gzip.
// - CSS: 996 KiB / 181 KiB gzip, largest asset index.css at 225 KiB /
//   36.5 KiB gzip.
// - Initial shell 199 KiB gzip (the 10/15 desktop shell integration),
//   Scripts route 227 KiB, Test execution route 406 KiB.
// Limits keep about 4-6% headroom over those numbers. The per-asset gzip
// ceiling and every forbidden asset or entry stay as they were.
// 2026-10-20 precision-consent integration: an independent main-source build
// measures 2.40 MiB gzip; the candidate measures 2.43 MiB. The newly bundled,
// lazily loaded native analytics Help article accounts for about 24 KiB of the
// 25.5 KiB increase; the remaining growth is the deferred precision-review UI.
// Initial shell, Scripts and Test execution remain about 200/228/411 KiB gzip.
// Allow that measured inventory at 2.45 MiB; keep raw, per-asset, CSS and every
// route/startup guard unchanged. Evidence: roadmap-e2e-isolation-2026-10-20.
//
// 2026-10-24 recalibration. The aggregates were already over at 33125479c
// (PR #267 merged): 8.54 MiB / 2.46 MiB gzip JS, Test execution route
// 417.98 KiB. PR #269 (Help data model) had MarkdownRenderer statically load
// the ER diagram renderer and its parser (route 422.11 KiB); PR #270
// (telemetry policy segments) had the live status panels statically load
// the segments list and budget-change form (route 427.54 KiB). Main at
// da21eec8b measured 8.63 MiB / 2.48 MiB gzip JS and a 427.53 KiB route.
// Both route regressions were fixed rather than budgeted:
// - The status panels load the segments list only when a run has two or
//   more segments and the change form only for an editor of a running or
//   paused run (423.39 KiB).
// - MarkdownRenderer loads the ER diagram renderer only for a Mermaid block
//   that declares an erDiagram, showing its source until then (419.71 KiB).
// The fixed build measures:
// - JS: 8.63 MiB (8836 KiB) / 2.48 MiB (2541 KiB) gzip, largest asset
//   ScriptEditor at 765 KiB raw / 204 KiB gzip.
// - CSS: 1005 KiB / 183 KiB gzip, largest asset index.css at 225 KiB /
//   36.5 KiB gzip.
// - Initial shell 202 KiB gzip, Scripts route 230 KiB, Test execution route
//   420 KiB.
// The JS aggregate limits move to 9.0 MiB raw and 2.6 MiB gzip (4.3% and
// 4.8% headroom). Per-asset, CSS and every route/startup guard stay as they
// were.
//
// 2026-10-26 per-asset recalibration. Main's script debugger work
// (819563141 completion summary and retained HAR downloads, 746c34f6a HAR
// capture controls and transaction breakdowns) grows the lazily loaded
// ScriptEditor chunk from 788 KiB to 808.25 KiB raw (218.30 KiB gzip),
// past the 800 KiB per-asset limit; a build of main alone measures the same.
// The growth is the editor's own deferred debugger, not startup cost: the
// chunk stays off every route's static graph. The merged build (7ad740fde)
// measures JS 8.73 MiB / 2.52 MiB gzip, CSS 1013 KiB / 184 KiB gzip,
// Scripts route 230.59 KiB and Test execution route 420.41 KiB. The JS
// per-asset limits move to 850 KiB raw and 230 KiB gzip (5.2% and 5.4%
// headroom). Aggregates, CSS and every route/startup guard stay as they were.
//
// 2026-10-29 Help Center documentation consolidation & coverage recalibration.
// Bundling the newly added deferred Help Center articles (AI-assisted
// workflows, recording profiles, Azure Event Hubs, protocol diagnostics,
// Prometheus target monitoring, object activity, and Azure App Service
// deployment — ~81 KiB raw / ~32 KiB gzip of lazily loaded .md?raw chunks)
// brings the aggregate JS inventory to 9.00 MiB (9212.80 KiB) raw /
// 2.60 MiB (2663.82 KiB) gzip. Initial shell (203.36 KiB gzip), Scripts
// route (230.85 KiB gzip), and Test execution route (423.32 KiB gzip) stay
// off those deferred Help chunks and within their existing route guards.
// Move only the aggregate JS inventory limits to 9.3 MiB raw and 2.7 MiB gzip
// (~3.3% and ~3.8% headroom); per-asset, CSS, and every route/startup guard
// stay unchanged.
//
// 2026-11-02 Salesforce HAR & Aura envelope authoring recalibration.
// Main's Aura envelope editor, draft registry, and grouped debugger problems
// drawer (d1969918a) plus the consolidated 3-zone HAR Review workbench and
// component stylesheets (HarCorrelationStudio.css, AuraEnvelopeEditor.css,
// HarCaptureGuideButton.css, ProtocolAssetImport.css) grow the deferred
// ScriptEditor chunk to 852.51 KiB raw / 230.57 KiB gzip and aggregate CSS
// inventory to 1042.5 KiB raw / 189.47 KiB gzip. Initial shell (204.66 KiB
// gzip), Scripts route (232.71 KiB gzip), Test execution route (424.39 KiB
// gzip), aggregate JS (9.16 MiB raw / 2.65 MiB gzip), and per-asset CSS
// (225.93 KiB raw / 36.61 KiB gzip) stay within their existing guards. Move
// the JS per-asset ceiling to 865 KiB raw / 236 KiB gzip and aggregate CSS
// inventory to 1065 KiB raw / 194 KiB gzip (~1.5-2.5% headroom); all route
// and startup guards remain unchanged.
//
// 2026-11-04 LLM performance testing. PR #322's live LLM tab, signals card,
// goal flags and metric mappers took the Test execution route from 424.39 KiB
// to 426.34 KiB gzip. The regression was fixed rather than budgeted: the
// signals card and the graph wall's LLM tiles load only for a run that sends
// LLM requests, and the run monitor sources editor loads the Prometheus
// source fields only for a prometheus-query source (route 420.44 KiB).
// Every limit stays as it was.
//
// 2026-11-06 Script Author outline transaction editing. PRs #327/#328 add
// outline multi-select, the row context menu, the transaction naming dialog
// and the pure wrap/rename/remove rules (outlineTransactionEdits.ts, which
// follows sub-transactions, if/else ends and think time). Those rules run
// while the outline renders (menu and selection-bar enablement), so they
// belong to the deferred ScriptEditor chunk, now 887.36 KiB raw / 241.83 KiB
// gzip, and take aggregate JS to 9.32 MiB raw / 2.70 MiB gzip. Initial shell
// (204.88 KiB gzip), Scripts route (236.94 KiB gzip) and Test execution route
// (420.45 KiB gzip) stay within their existing guards and off ScriptEditor.
// Move the JS per-asset ceiling to 905 KiB raw / 246 KiB gzip and aggregate
// JS to 9.5 MiB raw / 2.76 MiB gzip (~2% headroom); CSS and every route and
// startup guard stay unchanged.
//
// 2026-11-07 Debugger waterfall and run modes. PR #329 adds the Debug Timeline
// waterfall (debugTimelineWaterfallModel.ts: redirect hop chains, phase spans,
// connection reuse) and PR #330 the Debug run-mode menu and HTTP network trace
// evidence. Both render inside the Debug workspace, so they belong to the
// deferred ScriptEditor chunk: #329 alone measures 900.54 KiB raw / 246.16 KiB
// gzip, #330 alone 899.33 KiB raw / 245.29 KiB gzip, and the two together add
// about 25 KiB raw / 7.8 KiB gzip to the 11-06 baseline (~912.5 KiB raw /
// ~249.6 KiB gzip). Aggregate JS (9.34 MiB raw / 2.70 MiB gzip each), Initial
// shell (204.89 KiB gzip), Scripts route (236.94 KiB gzip) and Test execution
// route (420.45 KiB gzip) stay within their existing guards. Move the JS
// per-asset ceiling to 930 KiB raw / 254 KiB gzip (~2% headroom over both
// PRs, so either may merge first); aggregate JS, CSS and every route and
// startup guard stay unchanged.
// 2026-11-08 Debug summary waterfall, sortable/filterable issue and parameter
// tables, Request/Response highlighting, and Add Parameter modal dialog. Main's
// Debug Summary waterfall and tabs (b517bdbbc), collapsible right rail with Run
// Configuration table (247292bf9), Request/Response log/code highlighting,
// sortable/filterable Errors and warnings table, Variables subtabs (Current
// values + sortable/filterable Parameter sources & refresh cadence), and the
// Add Parameter popup dialog all belong to the deferred ScriptEditor chunk,
// which now measures 936.62 KiB raw / 255.10 KiB gzip, with aggregate CSS at
// 1066 KiB raw / 193.05 KiB gzip. Aggregate JS (9.39 MiB raw / 2.72 MiB gzip),
// Initial shell (204.87 KiB gzip), Scripts route (236.95 KiB gzip) and Test
// execution route (421.71 KiB gzip) stay within their existing guards. Move
// the JS per-asset ceiling to 950 KiB raw / 260 KiB gzip and aggregate CSS
// inventory to 1080 KiB raw / 196 KiB gzip (~1.5-2% headroom); aggregate JS,
// per-asset CSS and every route and startup guard stay unchanged.
//
// 2026-11-10 Time anatomy waterfalls, iteration replay, baseline anatomy diff
// and debug vs load. PR #336's shared waterfall module, Debug Summary
// waterfall drawer and run diff, plus R4's iteration replay panel, R5's
// anatomy diff in the baseline comparison drawer and R6's Debug vs load
// sub-tab (with their models and stylesheets) take aggregate JS to 9793 KiB
// raw / 2834 KiB gzip and aggregate CSS to 1101 KiB raw / 200.14 KiB gzip.
// Lazy loading would not help here: deferred chunks still count toward the
// totals. The shared debugRunDiff/waterfall code now splits out of
// ScriptEditor, which measures 949.69 KiB raw / 257.91 KiB gzip, inside its
// ceiling. Initial shell (205.21 KiB gzip), Scripts route (237.00 KiB gzip)
// and Test execution route (421.74 KiB gzip) stay within their guards. Move
// aggregate JS to 9.75 MiB raw / 2.83 MiB gzip and aggregate CSS to 1125 KiB
// raw / 204 KiB gzip (~2% headroom); per-asset and every route and startup
// guard stay unchanged.
//
// 2026-11-10 Live dashboard Phase 3 (L1 live waterfall, L3 trace exemplars,
// L4 connection health). The waterfall panel (with the shared Waterfall and
// vendor-virtual), the exemplar drawer and the connection health panel load
// lazily, and the route now forbids those chunks statically. What stays on
// the route is the per-window retention every live run keeps (exemplar ring
// and first-stable-minute sums in the metrics stream), the phase vector model
// and the chart click-through: the Test execution route measures 425.74 KiB
// gzip against 421.61 KiB at the 11-08 baseline. Move the route guard to
// 430 KiB gzip (~1% headroom).
// The new lazy chunks are new code, not duplication: the shared Waterfall
// (34.5 KiB raw / 11.7 KiB gzip) now sits in its own chunk that ScriptEditor
// imports, and ScriptEditor shrank by about the same (-34.9 KiB raw / -11.5
// KiB gzip); livePhaseModel and the waterfall phase table are each emitted
// once. LiveWaterfallPanel, LiveExemplarDrawer, TestExecutionConnectionHealth,
// livePhaseModel and the route's retention code add about 40 KiB raw /
// 15.5 KiB gzip, taking aggregate JS from 9.51 MiB raw / 2.75 MiB gzip
// (2,883,977 B at PR #336) to 9.55 MiB raw / 2.77 MiB gzip (10,011,739 B /
// 2,899,866 B). Move aggregate JS to 9.75 MiB raw / 2.82 MiB gzip (~2%
// headroom). Phase 3 is stacked on the R4-R6 entry above, whose aggregate
// JS (2.83 MiB gzip) and CSS (1125 KiB / 204 KiB gzip) ceilings already hold
// it (Phase 3 adds LiveWaterfallPanel.css, ~1.6 KiB gzip). The per-asset,
// Initial shell and Scripts route guards are not changed here.
// 2026-11-10 After merging main (#337), R4-R6 moved the Debug vs load and run
// comparison panels into lazy chunks to keep ScriptEditor inside 950 KiB raw /
// 260 KiB gzip. Phase 3's shared Waterfall changes (legend, scale and tooltip
// fixes the live waterfall needs) then leave ScriptEditor at 950.02 KiB raw /
// 259.22 KiB gzip. Move the per-asset raw ceiling to 955 KiB (~0.5% headroom);
// the gzip ceiling, which tracks transfer size, is unchanged.
//
// 2026-11-10 Live phase percentiles, thresholds and heatmap (L2/L5/L6) merged
// with the report drawer waterfall (#346). #346's shared-waterfall report
// styles plus L2/L5/L6's live waterfall percentile table, connection tiles,
// phase rule editor and phase share heatmap stylesheets take aggregate CSS to
// 1.09 MiB raw / 204.16 KiB gzip against the 204 KiB gzip total. Each change
// fits alone; together they cross by 0.16 KiB. Lazy loading does not help: the
// total counts deferred chunks. Move the aggregate CSS gzip total to 208 KiB
// (~2% headroom); raw total, per-asset and every route and startup guard stay
// unchanged.
//
// 2026-11-11 Script Author & Debug UX Audit (P2.2): outline identity & Hide
// markers, JSON authoring unlock with schema-backed goal_config/transaction_rules
// completion and hover docs, and Runtime Settings transaction/phase SLA rule
// authoring. Main at 2456830f0 measured 10,210,299 B (9.74 MiB) raw /
// 2,967,448 B (2.8300 MiB) gzip JS — 22 B under the 2.83 MiB aggregate gzip
// ceiling. The 3 deferred P2.2 slices add 11.5 KiB raw / 3.6 KiB gzip in
// deferred authoring chunks (ScriptEditor measures 942.31 KiB raw / 258.12 KiB
// gzip, inside its 955 KiB / 260 KiB ceiling), taking aggregate JS to
// 10,222,122 B (9.75 MiB) raw / 2,971,155 B (2.8335 MiB) gzip while Initial
// shell (205.56 KiB gzip), Scripts route (237.06 KiB gzip) and Test execution
// route (426.82 KiB gzip) remain within their existing route guards. Move only
// the aggregate JS inventory limits to 9.85 MiB raw / 2.86 MiB gzip (~1%
// headroom); per-asset, CSS and every route and startup guard stay unchanged.
//
// 2026-11-15 Runtime settings unification (Phase 3/4B and its remediation).
// The check had not run in CI since the e2e step began failing (the step now
// runs whenever the job was not cancelled). The audited Phase 4B build
// measured ScriptEditor at 990.28 KiB raw / 270.13 KiB gzip, aggregate JS at
// 10.04 MiB / 2.91 MiB gzip, CSS at 1129.71 KiB and the Test execution route
// at 661.30 KiB gzip. Two structural regressions were fixed rather than
// budgeted:
// - The execution route's effective-settings view reached CodeMirror: the
//   runtime settings models imported the blank action templates and
//   sanitizeVarName from scriptEditorUtils, which imports @codemirror/lang-json
//   and so the whole 554 KiB language chunk. Those now live in
//   scriptActionTemplates.ts and scriptEditorHelpers.ts, and
//   src/routeStaticImports.test.ts walks each guarded route's static imports
//   (-182 KiB gzip on the route).
// - ScriptEditor loads the Runtime Settings document (ScriptRuntimeSettingsView
//   and its protocol sections) on demand and preloads it on mount; the sidebar
//   summary moved to ScriptRuntimeSettingsSidebar.tsx. ScriptEditor measures
//   820.63 KiB raw / 235.70 KiB gzip, inside its unchanged ceiling.
// What stays on the execution route is the feature itself: the queued
// scenario preview and the run manifest show effective runtime settings, which
// need the generated runtime config catalog, the canonical taxonomy and the
// override resolvers (~60 KiB gzip with their models). The fixed build
// measures JS 10,780,973 B (10.28 MiB) raw / 3,114,764 B (2.97 MiB) gzip, CSS
// 1129.25 KiB raw / 206.37 KiB gzip, Initial shell 205.89 KiB, Scripts route
// 237.17 KiB and Test execution route 509.54 KiB gzip. Move aggregate JS to
// 10.5 MiB raw / 3.03 MiB gzip, aggregate CSS raw to 1150 KiB and the Test
// execution route guard to 520 KiB gzip (~2% headroom each); per-asset, CSS
// gzip, the Initial shell and Scripts route guards and every forbidden asset
// stay unchanged.
//
// 2026-11-15 Parameters and data remediation (PR #377). Merged without the
// bundle check, it measured (e948f1f27) a 665.58 KiB gzip Test execution
// route that imported the shell entry and vendor-virtual, a 252.24 KiB
// Scripts route, ScriptEditor at 266.25 KiB gzip, and aggregate JS of
// 10,999,456 B / 3,187,026 B gzip and CSS of 208.83 KiB gzip. The route and
// per-asset regressions were fixed rather than budgeted:
// - The execution route's Inputs card (the inputs panel with its data-source
//   editors, shared assets page, import dropzone and the run inputs dialog)
//   loads when the card is shown. Its import dropzone reached the desktop
//   drop modules the shell also holds, so the route had imported the entry.
// - The live tables panel loads the row grid (and vendor-virtual) only for a
//   requested preview.
// - The run manifest formats a selection strategy from dataSelectionStrategy.ts
//   instead of the binding model and its script data-usage scanning; run
//   payloads check parameter patches with parameterPatch.ts instead of the
//   inputs model and the parameter catalog; the runtime summaries' think-time
//   label lives in thinkTimeConfig.ts.
// - The Scripts library loads the shared assets dialog on use.
// - ScriptEditor loads the Data and parameters document
//   (ScriptEditorParameterDataDialog.tsx, with the dataset workspace and the
//   allocation preview) on demand, preloading it on mount like Runtime
//   Settings, and the move-to-data-pool dialog on use.
// The fixed build measures Initial shell 206.20 KiB, Scripts route 194.22 KiB
// and Test execution route 517.96 KiB gzip (518.30 KiB at 860c6d2ec), and
// ScriptEditor 886.94 KiB raw / 254.82 KiB gzip. What remains over is
// shipped feature code in deferred chunks, which the totals count: aggregate
// JS 11,034,797 B (10.52 MiB) raw / 3,203,655 B (3.06 MiB) gzip against
// 10,873,979 B / 3,143,195 B at 860c6d2ec, and CSS 1131.72 KiB raw /
// 208.05 KiB gzip (207.68 KiB at 860c6d2ec). Move aggregate JS to 10.75 MiB
// raw / 3.12 MiB gzip and the aggregate CSS gzip total to 212 KiB (~2%
// headroom); per-asset, CSS raw and every route and startup guard stay
// unchanged.
//
// 2026-11-17 Linked datasets (PRs 1-5 combined: link resolution and replay,
// the Author page column facts, move/replace with the session ledger, and
// import relinking with replay provenance). Each PR fit alone; combined, the
// deferred ScriptEditor chunk measures 901.58 KiB raw / 260.06 KiB gzip,
// 0.06 KiB over its gzip ceiling, after the replay provenance reads and their
// editor wiring moved into the shared useLinkedDataPool chunk and the replay
// model into the shared preflight chunk. Move the per-asset gzip ceiling to
// 261 KiB (~0.4% headroom); raw per-asset, aggregate, CSS and every route and
// startup guard stay unchanged.
//
// 2026-11-18 Script Editor UX redesign, Runtime Settings & multi-surface
// contextual Help/Agent companion rails, DSL cursor/help catalog, and AI agent
// integration settings merged onto Linked datasets + Settings UX P0-P2
// (origin/main 428ff4461: JS 11,177,964 B / 3,250,743 B gzip, CSS 1136.07 KiB
// raw / 209.56 KiB gzip; branch 66bd66cca alone: JS 11,223,810 B / 3,268,134 B
// gzip, CSS 1145.64 KiB raw / 211.85 KiB gzip). Each branch fit inside the
// aggregate totals on its own; code-splitting ScriptRuntimeSettingsSidebar,
// RuntimeSettingsAgentPanel, ScriptContextualHelpPanel and
// DebugRuntimeSettingsWorkspace, keeping AIAgentIntegrationPanel inside lazy
// SettingsPage, and keeping AI agent admin calls in useAIAgentApi (out of
// useSystemApi) keeps ScriptEditor at ~240.09 KiB gzip (<= 261 KiB) and
// Initial shell (207.89 KiB <= 208 KiB), Scripts library and Test execution
// route guards unchanged. Combined deferred feature chunks measure JS ~10.82 MiB
// raw / 3.16 MiB gzip and CSS ~1147.54 KiB raw / 212.02 KiB gzip; move aggregate
// JS to 11.00 MiB raw / 3.22 MiB gzip and aggregate CSS to 1168 KiB raw /
// 216 KiB gzip (~1.5-2% headroom), leaving every per-asset, route, and startup
// guard unchanged.
//
// 2026-11-19 review-fix pass (fixes for the #353-#396 review findings): main
// 0415b9ce4 measured JS 10.99 MiB raw / 3.20 MiB gzip; the fixes (bound-value
// name policy port, credential-name narrowing parity, staged-edit validation,
// re-plan in the retention confirmation, and similar) add ~20 KiB raw and land
// at 11.01 MiB / 3.21 MiB.
//
// 2026-11-19/20 Access UX (#403, consolidating #397/#398/#402/#403 across
// AccessPage and SettingsPage accessSettings views + merged origin/main
// review fixes): combined build measures JS 11.09 MiB raw / 3.23 MiB gzip
// and CSS 1166.80 KiB (1.14 MiB) raw / 216.31 KiB gzip (Initial shell 207.48 KiB
// gzip); keep per-asset, route, and Initial shell (<= 208 KiB) limits unchanged,
// while holding aggregate totals at 11.22 MiB raw / 3.28 MiB gzip JS and
// 1182 KiB raw / 218 KiB gzip CSS (~0.8-1.4% headroom).
//
// 2026-11-20 Monitoring UX (feat/monitoring-ux merged with origin/main e3531ef6e,
// PR #407 DatabaseBrowserPage): combining deferred MonitoringRightRail / table
// accessibility CSS (~0.93 KiB gzip) with lazy DatabaseBrowserPage CSS (~1.2 KiB
// gzip) puts aggregate CSS at 1.15 MiB raw / 218.46 KiB gzip while JS (11.17 MiB
// raw / 3.26 MiB gzip), per-asset CSS/JS, Scripts route (197.49 KiB), Test
// execution route (486.35 KiB), and Initial shell (207.66 KiB <= 208.00 KiB)
// stay inside their existing guards. Recalibrate only the aggregate CSS ceiling
// to 1190 KiB raw / 221 KiB gzip (~1.16% headroom).
//
// 2026-11-21 Scripts UX (feat/scripts-ux stacked PRs after origin/main #407 and
// #419-#423): measured totals are 11.22 MiB raw / 3.27 MiB gzip JS and CSS
// 1.15 MiB raw / 218.83 KiB gzip (Initial shell 206.23 KiB <= 208.00 KiB,
// Scripts library 198.24 KiB <= 238.00 KiB). Keep per-asset, CSS, and route
// ceilings unchanged while recalibrating aggregate JS totals to 11.35 MiB raw /
// 3.31 MiB gzip (~1.15% headroom for lazy Scripts UX chunks across PR 1-4).
//
// 2026-11-21 Admin support channel & triage inbox (feat/admin-support-teams on
// origin/main 7d167351a): AdminSupportLauncher, AdminSupportDialog, and
// AdminSupportSettingsPanel are lazy chunks (with AdminSupportDialog and
// AdminSupportSettingsPanel explicitly forbidden from Initial shell). What
// intentionally runs from first paint in Initial shell is AdminSupportProvider
// plus the 25-entry session-isolated client/API error rings in
// clientErrorReporting.ts, apiClient.ts, and AuthGate.tsx (+1.35 KiB gzip ->
// 209.01 KiB gzip). Deferred support chunks, Settings catalog/help metadata,
// and Help Center / Admin Guide documentation bring aggregate JS to 11.28 MiB
// raw / 3.29 MiB gzip and aggregate CSS to 1189 KiB raw / 220.83 KiB gzip,
// while Scripts route (198.03 KiB <= 238 KiB), Test execution route (486.99 KiB
// <= 520 KiB), and all per-asset JS/CSS ceilings stay unchanged. Move Initial
// shell to 212 KiB gzip and aggregate totals to 11.45 MiB raw / 3.34 MiB gzip
// JS and 1204 KiB raw / 224 KiB gzip CSS (~1.4% headroom).
//
// 2026-11-22 Recording UX (Slices 1-6 merged with origin/main cc70a48d4 on
// feat/recording-ux): deferred RecordingStudio, RecordingReviewWorkspace,
// BrowserRecorderControlPanel, DeviceCapturePanel, RecordingProfilesCard, and
// lazy RecordingRightRail UI alongside origin/main AdminSupport, Scripts UX,
// and Entra chunks measures 11.48 MiB raw / 3.34 MiB gzip JS and 1.17 MiB raw
// (1194.18 KiB) / 222.58 KiB gzip CSS while keeping Initial shell (209.21 KiB
// <= 212.00 KiB), Scripts route (199.07 KiB <= 238.00 KiB), Test execution route
// (487.52 KiB <= 520.00 KiB), per-asset JS/CSS, and aggregate CSS limits
// unchanged. Recalibrate aggregate JS totals to 11.60 MiB raw / 3.38 MiB gzip
// (~1.1–1.2% headroom).
//
// 2026-11-22 Scripts UX consolidated (PRs 2-4 + follow-ups merged with
// origin/main #427 AdminSupport + #429 Recording UX): combined lazy chunks
// measure 11.58 MiB raw / 3.39 MiB gzip JS (371 .js files; largest gzip asset
// 185.93 KiB <= 261 KiB) and 1.12 MiB raw / 218.21 KiB gzip CSS (97 .css
// files; largest gzip asset 35.56 KiB <= 38 KiB) while keeping Initial shell
// (208.96 KiB <= 212.00 KiB), Scripts library route (201.87 KiB <= 238.00 KiB),
// Test execution route (488.09 KiB <= 520.00 KiB), per-asset JS/CSS, and
// aggregate CSS ceilings strict. Recalibrate only aggregate JS totals to
// 11.72 MiB raw / 3.43 MiB gzip (~1.1-1.2% headroom).
//
// 2026-11-23 Scenario Builder UX consolidated (stacked PRs 1-4 merged with
// origin/main b7d424f4b, PRs #410 Database Browser, #411 Help links, #438 WP3.1
// baseline): combined chunks measure 11.72 MiB (12,289,775 B) raw / 3.44 MiB
// (3,608,421 B) gzip JS (389 .js files; largest gzip asset 186.11 KiB <=
// 261 KiB) and 1.13 MiB raw / 220.45 KiB gzip CSS (100 .css files; largest
// gzip asset 35.77 KiB <= 38 KiB) while keeping Initial shell (210.64 KiB <=
// 212.00 KiB), Scripts library route (204.37 KiB <= 238.00 KiB), Test execution
// route (489.78 KiB <= 520.00 KiB), per-asset JS/CSS, and aggregate CSS limits
// unchanged. Recalibrate only aggregate JS totals to 11.86 MiB raw / 3.48 MiB
// gzip (~1.1-1.2% headroom).
//
// 2026-11-24 Library & Repository UX streamlining (right-rail Details & Help
// panels + help catalogs + lazy virtualizer chunk on Scripts, Scenarios,
// Results, and Repository) + Multi-VUser debug run (WP1-WP5b merged with
// origin/main a57e46323, PRs #452 WP5.3, #453 Library UX, #454 WP5.4):
// combined lazy chunks measure 12.03 MiB raw / 3.52 MiB gzip JS (405 .js
// files; largest gzip asset 194.47 KiB <= 261 KiB) and 1.16 MiB raw /
// 225.85 KiB gzip CSS (105 .css files; largest gzip asset 35.70 KiB <= 38 KiB)
// while keeping Initial shell (211.91 KiB <= 212.00 KiB), Scripts library route
// (213.82 KiB <= 238.00 KiB), Test execution route (490.60 KiB <= 520.00 KiB),
// CSS aggregate limits (1204 KiB raw / 228 KiB gzip), and all per-asset
// ceilings unchanged. Recalibrate only aggregate JS totals to 12.18 MiB raw /
// 3.57 MiB gzip (~1.3% headroom).
// 2026-11-25 Debug summary -> Recording diff UX & correlation redesign
// (RecordingDiffPanel.css deferred chunk at 8.64 KiB raw / 1.79 KiB gzip
// layered onto origin/main 223d9d5c9 after PR #460): aggregate inventory
// measures 12.08 MiB raw / 3.54 MiB gzip JS (405 .js files; largest gzip
// asset 194.53 KiB <= 261 KiB) and 1.17 MiB raw / 228.39 KiB gzip CSS
// (106 .css files; largest gzip asset 35.70 KiB <= 38 KiB) while keeping
// Initial shell (211.94 KiB <= 212.00 KiB), Scripts library route
// (213.83 KiB <= 238.00 KiB), Test execution route (490.62 KiB <= 520.00 KiB),
// aggregate JS totals, and all per-asset ceilings unchanged. Recalibrate only
// aggregate CSS totals to 1220 KiB raw / 232 KiB gzip (~1.5% headroom).
// 2026-11-26 Saved debug runs center-panel tab (DebugSavedRuns.css deferred
// chunk at 11.28 KiB raw / 2.33 KiB gzip layered onto origin/main 3ad025624
// / PR #469): aggregate inventory measures 12.14 MiB raw / 3.55 MiB gzip JS
// (406 .js files; largest gzip asset 198.89 KiB <= 261 KiB) and 1228.57 KiB
// raw / 233.55 KiB gzip CSS (107 .css files; largest gzip asset 35.88 KiB <=
// 38 KiB) while keeping Initial shell (211.96 KiB <= 212.00 KiB), Scripts
// library route (215.99 KiB <= 238.00 KiB), Test execution route (491.28 KiB
// <= 520.00 KiB), aggregate JS totals, and all per-asset ceilings unchanged.
// Recalibrate only aggregate CSS totals to 1248 KiB raw / 237 KiB gzip
// (~1.5% headroom).
// 2026-11-28 Command Center tabbed right rail and Details cursor readout layered
// onto origin/main f8809c3ff (PR #473): aggregate inventory measures 12.20 MiB
// raw / 3.57 MiB gzip JS (407 .js files; largest gzip asset 206.98 KiB <= 261 KiB)
// and 1.20 MiB raw / 234.26 KiB gzip CSS (107 .css files; largest gzip asset
// 35.88 KiB <= 38 KiB) while keeping Initial shell (211.99 KiB <= 212.00 KiB),
// Scripts library route (216.02 KiB <= 238.00 KiB), Test execution route
// (497.29 KiB <= 520.00 KiB), CSS ceilings, and all per-asset ceilings within
// budget. Recalibrate only aggregate JS totals to 12.38 MiB raw / 3.63 MiB gzip
// (~1.5% headroom).
// 2026-11-29 Live-run UX audit & deep-link routing layered onto origin/main
// 67b7f8b20 (already at 211.99 KiB / 212.00 KiB Initial shell): adding
// openRun -> Command Center routing, live-tables focus handoff, scenario/script
// inspect routes, and `#/command-center/<id>` returnTo matching with zero new
// static startup dependencies brings Initial shell to 212.20 KiB gzip
// (aggregate JS 12.20 MiB raw / 3.58 MiB gzip, CSS 1.20 MiB raw / 233.17 KiB
// gzip, Scripts route 216.04 KiB, Test execution route 498.04 KiB). Raise only
// Initial shell to 213 KiB gzip (~0.4% headroom); all other ceilings unchanged.
// 2026-11-30 Dashboard UX consistency remediation & left sidebar controls:
// adding shared deferred UX chrome (ModalDialog, SlideOverDrawer, EditorPaneResizer,
// AuditEventDetailsCard, ReturnBanner, DatabaseBrowserPage details rail slot,
// form guards, and sidebar workspace expand/keep-visible toggle) measures 12.40 MiB
// raw / 3.64 MiB gzip JS (412 .js files; largest gzip asset 212.47 KiB <= 261 KiB)
// and 1.21 MiB raw / 235.19 KiB gzip CSS (109 .css files; largest gzip asset
// 36.12 KiB <= 38 KiB) while keeping Initial shell (212.82 KiB <= 213.00 KiB),
// Scripts library route (217.76 KiB <= 238.00 KiB), Test execution route (508.47 KiB
// <= 520.00 KiB), CSS totals, and all per-asset ceilings within budget.
// Recalibrate only aggregate JS totals to 12.56 MiB raw / 3.69 MiB gzip (~1.4% headroom).
// 2026-12-01 Script Editor Runtime settings & Data and parameters UX remediation:
// adding responsive container-query layout rules, table alignment, and ModalDialog
// rules inside deferred ScriptEditor/dialog CSS chunks measures 1.22 MiB raw /
// 237.25 KiB gzip CSS (109 .css files; largest gzip asset index.css 36.12 KiB <= 38 KiB)
// while keeping JS totals (12.46 MiB / 3.65 MiB gzip), Initial shell (212.87 KiB),
// Scripts library (218.77 KiB), and Test execution (508.49 KiB) within budget.
// Recalibrate only aggregate CSS totals to 1264 KiB raw / 240 KiB gzip (~1.1% headroom).
// 2026-12-02 Load Impact heatmap cell distribution graph:
// adding lazy LoadImpactDistributionChart + pure loadImpactDistributionModel
// (only loaded on cell selection; forbidden on static Test execution route)
// alongside merged origin/main f478e6e06 (PR #493) measures 12.58 MiB raw /
// 3.69 MiB gzip JS (421 .js files; largest gzip asset 217.55 KiB <= 261 KiB)
// and 1.24 MiB raw (1268.26 KiB) / 240.76 KiB gzip CSS (110 .css files;
// largest gzip asset 35.85 KiB <= 38 KiB) while keeping Initial shell
// (210.65 KiB <= 213.00 KiB), Scripts library (220.71 KiB <= 238.00 KiB),
// and Test execution route (518.67 KiB <= 520.00 KiB) within budget.
// Recalibrate aggregate JS/CSS totals to 12.70 MiB raw / 3.72 MiB gzip JS and
// 1278 KiB raw / 243 KiB gzip CSS (~0.8%–0.9% headroom), and forbid
// LoadImpactDistributionChart from Test execution.
// 2026-12-02 Run Results accordion, disclosure & Lookup & forensics UX remediation:
// unified 2-tier disclosure chrome (.run-report-disclosure/.run-report-subdisclosure),
// responsive grids, Lookup & forensics form/table overhauls, and execution-path right-rail
// topology inspection combined with origin/main 417acdaf9 (PR #494) measures
// 12.61 MiB raw / 3.69 MiB gzip JS (421 .js files) and 1.25 MiB raw / 243.19 KiB gzip
// CSS (110 .css files; largest gzip asset 35.85 KiB <= 38 KiB) while keeping
// Initial shell (210.65 KiB <= 213.00 KiB), Scripts library (220.91 KiB <= 238.00 KiB),
// and Test execution (519.54 KiB <= 520.00 KiB) within budget.
// Recalibrate aggregate CSS totals to 1296 KiB raw / 246 KiB gzip (~1% headroom).
// 2026-12-05 Script data links PR 9 (read-only scenario Data review, lazy
// scenarioData module): 12.70 MiB raw (13,318,093 bytes) / 3.72 MiB gzip
// (3,905,496 bytes) JS, 4.7 KiB gzip over the old limit after removing the
// scenario binding editor. Raised to 12.71 MiB raw / 3.73 MiB gzip with the
// owner's approval; route budgets unchanged (Test execution 518.84 KiB).
// 2026-12-05 Run Results PT1 (metric vocabulary, one time rule, view state in
// the URL): 12.71 MiB raw (13,330,792 bytes) / 3.73 MiB gzip (3,910,996 bytes)
// JS, 3.3 KiB over the raw limit. Raised to 12.75 MiB raw / 3.75 MiB gzip
// with the owner's approval to cover the remaining PT1 packages; route budgets
// unchanged (Test execution 519.04 KiB, Initial shell 211.30 KiB).
// 2026-12-05 Metric SLAs WP0.1 — lazy run monitor timeline: RunMonitorTimeline
// (with its evidence panels and MonitorTimelinePlot) moved out of
// RunMonitoring into its own chunk that TestExecution loads only on the
// Diagnostics tab. With origin/main bd6cf83c9 (PR #507) merged the Test
// execution route measures 477.10 KiB gzip (62 static .js files) against the
// unchanged 520 KiB guard: 42.90 KiB of headroom, where the same route
// measured 519.79 KiB (74 files) before the move at 94103ca9e. Initial shell
// (211.03 KiB) and Scripts library (221.42 KiB) stay within their unchanged
// budgets. A RunMonitorTimeline asset is now forbidden on the Test execution
// route; routeStaticImports.test.ts guards the source import graph itself, so
// a static import cannot pull it back under another chunk name.
// 2026-12-05 Metric SLAs slices 1-3 (run report scoreboard, baseline and
// composer tables, findings line; all in lazy route chunks): with origin/main
// 086cb10f1 (PR #508) merged, JS totals 12.72 MiB raw (13,337,854 bytes),
// 10.5 KiB over the 12.71 MiB limit; main alone is 13,318,234 bytes. Raw
// total raised to 12.73 MiB (10.3 KiB of headroom) with the owner's approval.
// The gzip total (3.73 MiB) and every route budget are unchanged.
// 2026-12-05 Metric SLAs slice 4 (Settings defaults editor, scenario editor
// and its dimension/provider-pinned fields; the editors are lazy chunks): with
// origin/main c2adec3a9 (PR #509) merged, JS totals 12.76 MiB raw
// (13,382,629 bytes) / 3.74 MiB gzip, over both limits. Raised to 12.78 MiB
// raw (17.7 KiB of headroom) and 3.75 MiB gzip (about 8 KiB) with the owner's
// approval. Every route budget is unchanged; Test execution measures
// 477.21 KiB of 520.
// 2026-12-06 Metric SLAs slices 5-6 (live "Metric SLAs so far" table, chart
// limit lines, Command Center tab, guides bundled into Help; the table is a
// lazy chunk): with origin/main 2a7e0a227 (PR #511, Run Results PT1) merged, JS
// totals 12.83 MiB raw (13,453,019 bytes) / 3.77 MiB gzip, over both limits.
// Raised to 12.85 MiB raw (about 21 KiB of headroom) and 3.78 MiB gzip (about
// 14 KiB) with the owner's approval. Every route budget is unchanged; Test
// execution measures 480.83 KiB of 520.
// 2026-12-06 Run Results PT1 slice 3 (slim rail, Findings list, sign-off
// drawer, Events card) with main merged: CSS totals 245.99 KiB gzip after
// removing unused report-page rules, about 10 bytes under the 246 KiB limit.
// CSS gzip total raised to 300 KiB with the owner's approval; the CSS raw
// total, per-asset CSS limits, JS limits and route budgets are unchanged.
// 2026-12-06 Run Results PT2 (question-led sections and charts: SLA margin,
// run shape, scalability, latency distribution, time anatomy, connection and
// payload cards, Errors and Infrastructure sections): main at 6de2f755c
// measures 13,473,440 bytes raw JS, about 0.7 KiB under 12.85 MiB. JS raw
// total raised to 12.95 MiB ahead of PT2 with the owner's approval; the gzip
// total, CSS limits and route budgets are unchanged.
// 2026-12-06 The owner set the aggregate JS limits to 15 MiB raw / 5 MiB gzip
// to stop near-daily raises. The aggregate is now a coarse ceiling: route
// budgets (Initial shell, Scripts library, Test execution), the per-asset
// limits and the forbidden-asset rules remain the regression guards for what
// users load. Main measured 13,473,440 bytes raw / 3,957,039 bytes gzip.
// 2026-12-06 Export track EX3 (block registry, report builder): the builder is
// its own lazy chunk (ReportBuilder, 56.6 KiB raw / 19.1 KiB gzip, plus a
// 0.4 KiB TimelineStage chunk), loaded from RunReportPage, which now also
// loads ReportComposer lazily. JS totals 13.00 MiB raw / 3.82 MiB gzip within
// the unchanged aggregate limits; Initial shell 211.71 KiB, Scripts library
// 221.74 KiB, Test execution 481.42 KiB. A /ReportBuilder/ asset is forbidden
// on the Test execution route.
export const DEFAULT_BUNDLE_BUDGETS = Object.freeze({
  '.js': Object.freeze({
    label: 'JavaScript',
    maxAssetBytes: kib(955),
    maxAssetGzipBytes: kib(261),
    maxTotalBytes: mib(15),
    maxTotalGzipBytes: mib(5),
  }),
  '.css': Object.freeze({
    label: 'CSS',
    maxAssetBytes: kib(236),
    maxAssetGzipBytes: kib(38),
    // Raw total follows the owner's 300 KiB gzip ceiling (2026-12-06) so the
    // two aggregate CSS limits stay in step; Run Results PT2 measured 1,329,194 bytes.
    maxTotalBytes: kib(1440),
    maxTotalGzipBytes: kib(300),
  }),
})

export const DEFAULT_ROUTE_BUDGETS = Object.freeze([
  Object.freeze({
    id: 'initial-shell',
    label: 'Initial shell',
    entryKey: 'index.html',
    maxGzipBytes: kib(213),
    forbiddenAssets: [/codemirror/i, /vendor-three/i, /ScriptEditor/i, /AdminSupportDialog/i, /AdminSupportSettingsPanel/i],
  }),
  Object.freeze({
    id: 'scripts-library',
    label: 'Scripts library route',
    entryFile: /ScriptsPage-.*\.js$/,
    forbiddenEntryKeys: ['index.html'],
    maxGzipBytes: kib(238),
    forbiddenAssets: [/codemirror/i, /ScriptEditor/i],
  }),
  Object.freeze({
    id: 'test-execution',
    label: 'Test execution route',
    entryKey: 'src/components/TestExecution.tsx',
    forbiddenEntryKeys: ['index.html'],
    maxGzipBytes: kib(520),
    forbiddenAssets: [/codemirror/i, /vendor-three/i, /LoadImpact3DHeatmap/i, /LoadImpactDistributionChart/i, /assets\/Waterfall-/, /vendor-virtual/i, /LiveWaterfallPanel/i, /LiveExemplarDrawer/i, /TestExecutionConnectionHealth/i, /RunMonitorTimeline/i, /assets\/MetricSlaLiveStatus-/, /ReportBuilder/],
  }),
])

const FORBIDDEN_TEST_DIRECTORY_PATTERN = /(?:^|\/)(?:test|tests|testdata|__tests__|__fixtures__|e2e|e2e-recording)\//

const FORBIDDEN_TEST_MODULE_PATTERNS = [
  /\.(?:test|spec|node-test)\.[cm]?[jt]sx?$/i,
  FORBIDDEN_TEST_DIRECTORY_PATTERN,
]

const FORBIDDEN_TEST_ARTIFACT_PATTERNS = [
  ...FORBIDDEN_TEST_MODULE_PATTERNS,
  /\.(?:test|spec|node-test)-[^/]+\.(?:js|css)$/i,
]

/** Returns true when a built bundle path corresponds to a test or E2E artifact. */
function isForbiddenTestArtifact(relativePath) {
  const normalized = relativePath.replaceAll('\\', '/')
  return FORBIDDEN_TEST_ARTIFACT_PATTERNS.some((pattern) => pattern.test(normalized))
}

/** Collects violations for any test or E2E source entry present in a Vite manifest. */
function inspectManifestTestModules(manifest) {
  const violations = []
  for (const key of Object.keys(manifest).sort()) {
    const normalized = key.replaceAll('\\', '/').split('?')[0]
    if (FORBIDDEN_TEST_MODULE_PATTERNS.some((pattern) => pattern.test(normalized))) {
      violations.push(`Vite manifest unexpectedly includes test module ${key.replaceAll('\\', '/')}`)
    }
  }
  return violations
}

async function collectFiles(directory) {
  const entries = await readdir(directory, { withFileTypes: true })
  const files = []

  for (const entry of entries.sort((left, right) => left.name.localeCompare(right.name))) {
    const path = join(directory, entry.name)
    if (entry.isDirectory()) {
      files.push(...(await collectFiles(path)))
    } else if (entry.isFile()) {
      files.push(path)
    }
  }
  return files
}

export function formatBytes(bytes) {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`
  return `${(bytes / 1024).toFixed(2)} KiB`
}

function findRouteEntry(manifest, budget) {
  if (budget.entryKey && manifest[budget.entryKey]) return budget.entryKey
  return Object.entries(manifest).find(([, entry]) => (
    entry.isDynamicEntry && budget.entryFile?.test(entry.file)
  ))?.[0]
}

function collectStaticRouteEntries(manifest, entryKey, collected = new Set()) {
  if (!entryKey || collected.has(entryKey) || !manifest[entryKey]) return collected
  collected.add(entryKey)
  for (const importedKey of manifest[entryKey].imports || []) {
    collectStaticRouteEntries(manifest, importedKey, collected)
  }
  return collected
}

export async function inspectRouteBudgets(root, routeBudgets = DEFAULT_ROUTE_BUDGETS) {
  const manifestPath = join(root, '.vite', 'manifest.json')
  let manifest
  try {
    manifest = JSON.parse(await readFile(manifestPath, 'utf8'))
    if (!manifest || typeof manifest !== 'object' || Array.isArray(manifest)) {
      throw new Error('manifest must be a JSON object')
    }
  } catch (error) {
    return {
      routes: [],
      violations: [`Route budgets: unable to read ${relative(root, manifestPath)} (${error instanceof Error ? error.message : String(error)})`],
    }
  }

  const routes = []
  const violations = [...inspectManifestTestModules(manifest)]
  for (const budget of routeBudgets) {
    const entryKey = findRouteEntry(manifest, budget)
    if (!entryKey) {
      violations.push(`${budget.label}: route entry was not found in the Vite manifest`)
      continue
    }
    const entryKeys = Array.from(collectStaticRouteEntries(manifest, entryKey))
    const assets = []
    for (const key of entryKeys) {
      const file = manifest[key]?.file
      if (!file || extname(file) !== '.js') continue
      const contents = await readFile(join(root, file))
      assets.push({ path: file, gzipBytes: gzipSync(contents, { level: 9 }).byteLength })
    }
    const totalGzipBytes = assets.reduce((total, asset) => total + asset.gzipBytes, 0)
    routes.push({ ...budget, entryKey, assets, totalGzipBytes })
    if (totalGzipBytes > budget.maxGzipBytes) {
      violations.push(
        `${budget.label} static JavaScript is ${formatBytes(totalGzipBytes)} gzip ` +
          `(limit ${formatBytes(budget.maxGzipBytes)})`,
      )
    }
    for (const forbiddenEntry of budget.forbiddenEntryKeys || []) {
      if (entryKeys.includes(forbiddenEntry)) {
        violations.push(`${budget.label} unexpectedly imports the ${forbiddenEntry} entry`)
      }
    }
    for (const asset of assets) {
      const forbidden = budget.forbiddenAssets?.find(pattern => pattern.test(asset.path))
      if (forbidden) violations.push(`${budget.label} unexpectedly includes ${asset.path}`)
    }
  }
  return { routes, violations }
}

export async function inspectBundle(directory, budgets = DEFAULT_BUNDLE_BUDGETS, routeBudgets = null) {
  const root = resolve(directory)
  const files = await collectFiles(root)
  const groups = {}
  const violations = []

  for (const path of files) {
    const relPath = relative(root, path).replaceAll('\\', '/')
    if (isForbiddenTestArtifact(relPath)) {
      violations.push(`Bundle unexpectedly includes test artifact ${relPath}`)
    }
  }

  for (const [extension, budget] of Object.entries(budgets)) {
    const assets = []
    for (const path of files.filter((file) => extname(file) === extension)) {
      const contents = await readFile(path)
      assets.push({
        path: relative(root, path),
        bytes: contents.byteLength,
        gzipBytes: gzipSync(contents, { level: 9 }).byteLength,
      })
    }

    assets.sort((left, right) => left.path.localeCompare(right.path))
    const totalBytes = assets.reduce((total, asset) => total + asset.bytes, 0)
    const totalGzipBytes = assets.reduce((total, asset) => total + asset.gzipBytes, 0)
    groups[extension] = { ...budget, assets, totalBytes, totalGzipBytes }

    if (assets.length === 0) {
      violations.push(`${budget.label}: no ${extension} assets found`)
      continue
    }
    for (const asset of assets) {
      if (asset.bytes > budget.maxAssetBytes) {
        violations.push(
          `${budget.label} asset ${asset.path} is ${formatBytes(asset.bytes)} ` +
            `(limit ${formatBytes(budget.maxAssetBytes)})`,
        )
      }
      if (asset.gzipBytes > budget.maxAssetGzipBytes) {
        violations.push(
          `${budget.label} asset ${asset.path} is ${formatBytes(asset.gzipBytes)} gzip ` +
            `(limit ${formatBytes(budget.maxAssetGzipBytes)})`,
        )
      }
    }
    if (totalBytes > budget.maxTotalBytes) {
      violations.push(
        `${budget.label} total is ${formatBytes(totalBytes)} ` +
          `(limit ${formatBytes(budget.maxTotalBytes)})`,
      )
    }
    if (totalGzipBytes > budget.maxTotalGzipBytes) {
      violations.push(
        `${budget.label} total is ${formatBytes(totalGzipBytes)} gzip ` +
          `(limit ${formatBytes(budget.maxTotalGzipBytes)})`,
      )
    }
  }

  let routes = []
  if (routeBudgets) {
    const routeResult = await inspectRouteBudgets(root, routeBudgets)
    routes = routeResult.routes
    violations.push(...routeResult.violations)
  } else {
    const manifestRelPath = '.vite/manifest.json'
    if (files.some((path) => relative(root, path).replaceAll('\\', '/') === manifestRelPath)) {
      try {
        const manifest = JSON.parse(await readFile(join(root, manifestRelPath), 'utf8'))
        if (!manifest || typeof manifest !== 'object' || Array.isArray(manifest)) {
          throw new Error('manifest must be a JSON object')
        }
        violations.push(...inspectManifestTestModules(manifest))
      } catch (error) {
        violations.push(
          `Bundle manifest: unable to read ${manifestRelPath} (${error instanceof Error ? error.message : String(error)})`,
        )
      }
    }
  }

  return { root, groups, routes, violations }
}

export function formatBundleReport(result) {
  const lines = [`Bundle budget report: ${result.root}`]
  for (const [extension, group] of Object.entries(result.groups)) {
    const largest = [...group.assets].sort((left, right) => right.gzipBytes - left.gzipBytes)[0]
    lines.push(
      `${group.label}: ${group.assets.length} ${extension} files, ` +
        `${formatBytes(group.totalBytes)} raw / ${formatBytes(group.totalGzipBytes)} gzip`,
    )
    if (largest) {
      lines.push(
        `  largest gzip asset: ${largest.path} ` +
          `(${formatBytes(largest.bytes)} raw / ${formatBytes(largest.gzipBytes)} gzip)`,
      )
    }
  }
  for (const route of result.routes || []) {
    lines.push(
      `${route.label}: ${route.assets.length} static .js files, ` +
        `${formatBytes(route.totalGzipBytes)} gzip ` +
        `(limit ${formatBytes(route.maxGzipBytes)})`,
    )
  }
  if (result.violations.length === 0) {
    lines.push('Bundle is within the configured regression budgets.')
  } else {
    lines.push('Bundle budget violations:')
    lines.push(...result.violations.map((violation) => `  - ${violation}`))
  }
  return `${lines.join('\n')}\n`
}

async function main() {
  const directory = process.argv[2]
  if (!directory) throw new Error('Usage: node scripts/check-bundle-budget.mjs <build-directory>')
  const result = await inspectBundle(directory, DEFAULT_BUNDLE_BUDGETS, DEFAULT_ROUTE_BUDGETS)
  process.stdout.write(formatBundleReport(result))
  process.exitCode = result.violations.length > 0 ? 1 : 0
}

const invokedPath = process.argv[1] ? resolve(process.argv[1]) : ''
if (invokedPath === fileURLToPath(import.meta.url)) {
  main().catch((error) => {
    process.stderr.write(`${error instanceof Error ? error.message : String(error)}\n`)
    process.exitCode = 1
  })
}
