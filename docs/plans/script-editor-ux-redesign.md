# APEX Load Script Editor — Audited UX & State Architecture Specification

> **Status:** Active implementation specification on branch `feat/script-editor-ux-redesign` (reconciled atop `origin/main` + WS0–WS8 Data and Parameters remediation).
> **Note:** Documents placed under `docs/plans/` capture branch design and audit context without requiring `docs/INDEX.md` registration.

---

## 1. Architectural Invariants & Mode Roles

**Author** and **Debug** remain separate top-level workspace tabs in the Script Editor (`PageViewToggle`), enforcing strict separation between persistent script schema authoring and ephemeral session replay inspection.

| Surface | Author Mode | Debug Mode |
| --- | --- | --- |
| **Left Pane** | Step tree & groups only | Step tree + breakpoints (parameter accordion collapsed by default) |
| **Center Parameters** | Editable `Data and parameters` (Parameters, Shared tables & queues, Datasets) | Read-only inspector with `Edit in Author →` jump link; active Debug shard/row receipt preview |
| **Center Runtime** | Editable 7 canonical runtime groups (`ScriptRuntimeSettingsView`) | `DebugRuntimeSettingsWorkspace`: `Session overrides & effective` (default) vs `Script defaults (read-only)` |
| **Source Mapping** | `Action & correlation mapping` + `Runtime archive` (secrets masked with explicit reveal) | Hidden (link from Author if needed) |
| **Right Drawer** | `Insights` (action/DSL views) or click-to-insert parameter picker | `Variables` (default 360px, paused/watch receipts) + `Run configuration` |
| **Preflight Alerts** | Topbar issues badge opens Author Problems modal; `Insights` summarizes cleanly | Topbar `N issue(s)` badge opens and focuses bottom `Problems` dock tab |

### Cross-Pane Coordination Rules

1. **Single parameter surface in Author:** Auto-collapse the right contextual drawer whenever center `Data and parameters` is active, preserving the user's prior collapsed state when switching back to `Action editor` or `DSL`.
2. **Reclaim left tree height in Debug:** Render `<details className="debug-outline-parameters">` closed by default in Debug so the step outline tree keeps vertical room while keeping parameters reachable in center `Parameters` and right `Variables`.
3. **Coordinate Debug configuration panes:** When center `Runtime settings` is active in Debug, switch the right rail to `Variables` and hide the duplicate right-rail `Run configuration` tab. Reserve `Run configuration` for quick session edits alongside `Request/Response`, `Summary`, and `DSL`.
4. **Unify parameter reference counts:** Display reconciled references everywhere using `"{refs} refs · {actions} actions"` (singular/plural safe) alongside row counts or strategy tags.
5. **Enforce read-only Debug boundaries:** Suppress structural mutation actions (`+ Add parameter`, `Import CSV`, `Merge source files`, delete/rename controls) when `readOnly` is active in Debug; provide `Edit in Author →` jump triggers in headers.
6. **Single-VUser Debug contract:** Never present multi-VUser load-generator controls in Debug `Runtime settings`; state the explicit `1 VUser · Sequential step replay` execution boundary while keeping interactive multi-VUser row previewing inside `ParameterValuePreview`.

---

## 2. Global Chrome, Control Geometry & 5-Theme AA Tokens

Binding corner radius strictly to interactive role eliminates visual ambiguity across tabs, segmented switches, buttons, monospace tags, and status badges while keeping 100% WCAG AA (≥ 4.5:1) contrast across all five themes (`default`, `light`, `solarized-dark`, `solarized-light`, `monokai-dimmed`).

| Control Role | Radius Token | Visual Treatment |
| --- | --- | --- |
| **Underline Tabs** | `--radius-tab: 0px` | 2px bottom accent bar, transparent background, no outer pill frame |
| **Segmented Controls** | `--radius-control: 6px` | Joined track (`role="group"` with `aria-pressed` items), elevated active segment |
| **Buttons & Inputs** | `--radius-control: 6px` | Solid accent CTA (`--accent-contrast` on `--accent`), ghost secondary |
| **Type & Namespace Chips** | `--radius-chip: 4px` | Compact monospace badge (`FILE`, `RANDOM`, `CUSTOM`, token chips) |
| **Passive Status Badges** | `--radius-pill: 9999px` | Read-only counts, health indicators, and step issue counts |

### Semantic Token Additions (`dashboard/src/index.css` & `dashboard/src/components/ux/ux.css`)

- **Geometry tokens on `:root` only:** `--radius-tab: 0px`, `--radius-chip: 4px`, `--radius-control: 6px`, `--radius-pill: 9999px`.
- **Execution-state tokens across all 5 theme blocks:**
  - `--changed-accent` / `--changed-surface` (Amber/warning highlight for variables mutated on paused step)
  - `--override-accent` / `--override-surface` (Blue/info highlight for active Debug session overrides)
- **Constraint:** Preserve Solarized Dark `--text-muted: #a3b1b1` (never regress below `#a3b1b1`), and keep normal text on `--warning-text`, `--info-text`, `--accent-text`, and `--danger-text` rather than bare `--accent` or fill tokens (`dashboard/src/themeTokens.test.ts`).

### Topbar & Session Toolbar Consolidation

- Integrate `History` and `Close editor` cleanly into the global topbar contribution (`scriptTopbarContribution.secondaryActions`) whenever `useTopbarContribution` has an active provider (retaining fallback controls only for standalone headless renders).
- Wire topbar `N issue(s)` button in Debug mode to expand the bottom dock and select the `Problems` tab (`console | timeline | problems`).
- Merge the inline `.debug-session-summary` string (`1 VUser · ...`) into the `Debug options` summary trigger button in `.debug-session-bar` so session state stays scannable on one click target.

---

## 3. Center Panel — `Data and parameters` (Post-WS8 Compaction)

Preserves the post-WS0–WS8 three-section navigation model (`Parameters`, `Shared tables & queues`, `Datasets`), schema-driven `ParameterForm`, and `ParameterAllocationPreview` while removing legacy duplication:

- **Toolbar separation & sentence case:** Scope `Imported parameter files` and `Merge source files` actions to dataset context rather than mixing them into individual parameter configuration; co-locate `Delete parameter` alongside `+ Add parameter` in `.parameter-workspace-toolbar` when viewing `Parameters`; omit the duplicate `"Data and parameters"` heading and subtitle from `.parameter-workspace-toolbar` so the section switch and action buttons sit on a compact single toolbar row in both Author and Debug; keep `+ Add parameter` strictly sentence case.
- **High-signal master list & clean parameter detail top edge:** Replace duplicate third-line token text with `"X refs · Y actions"` and file/column metadata in the left `Parameters / Datasets` rail, and omit the redundant parameter summary header band (`Parameter: <name>`, type chip, `{{param.<name>}}` token chip, reference/record stats, `View rows →`) above `Settings / Data / Usage` in `.parameter-workspace-detail` since parameter identity, type, column mapping, usage, and dataset rows are already presented in the left rail and detail tabs.
- **Clean sub-tabs & pruned tables:** Render `Settings / Data / Usage` using `.ux-underline-tabs` (`--radius-tab: 0px`) and remove the redundant `Reference` and bottom `Data statistics` tables covered by the left rail, `Settings` form, and `Usage` tab.
- **Aligned single-row `Value preview` & 3-column Behavior grid:** Align `VUser` (retaining `aria-label="Preview virtual user"`), `Iteration`, `Occurrence`, `Preview value`, and the sunken `<output>` readout along `align-items: flex-end`. Lay out Behavior fields (`Update cadence`, `Iteration strategy`, `On exhaustion`) in a 3-column grid above concise guidance text. Mask secret/sealed preview values by default with an explicit `Reveal`/`Hide` toggle.
- **On-demand dataset read explanation & full-height data table:** Replace the inline `"How this data is read"` section inside `ParameterDatasetWorkspace` with a `"How this data is read"` trigger button opening an anchored non-blocking popup (`DatasetReadPopover`, returning focus to the trigger on Escape), and omit the inline `.new-test-inline-note` pool-move blocker paragraph above `DatasetSettings` (retaining the blocker reason on the disabled `Move to a data pool` button's `title`). Keep `.dataset-workspace` overflow visible so `DataRowGrid`'s `fillPane` measurement uses `.parameter-workspace-detail` down near the bottom of the window for large datasets while shrink-wrapping small row sets cleanly.
- **Compact parameter settings fields (`ParameterForm`):** Omit redundant per-field `.parameter-info-help` descriptions from `Data and parameters → Settings` controls across all parameter groups (`Values and selection`, `Format`, `Timezone`, `Allocation`, `Generated value`, etc.) while keeping `role="alert"` validation feedback and conditionally disabled hover hints.
- **No duplicate Debug read-only banner above `Data and parameters`:** Omit the top `DebugReadOnlyBanner` block above `ParameterDataDialog` in Debug mode because read-only boundaries, `Edit in Author`, and `Debug options` are already surfaced by the workspace toolbar and Debug session bar.

---

## 4. Unified Catalog-Backed Runtime Configuration & Hardened Archive

### Pure Effective Config Selector (`effectiveRuntimeConfigModel.ts`)

Instead of duplicating runtime schemas into a parallel ad-hoc store, compute effective runtime state directly from:
1. `script.config` (persisted script defaults),
2. Debug session quick options (`think_time_mode`, `log_level`, `stop_on_error`),
3. Active `sessionOverridePayload`, and
4. Backend-synced `RUNTIME_CONFIG_CATALOG` / `CANONICAL_RUNTIME_GROUPS` (`dashboard/src/types/generated/runtimeConfigCatalog.ts`).

Each catalog field resolves `(baselineValue, effectiveValue, source, isOverridden, sensitive)` across the 7 canonical runtime groups, ensuring zero drift against Go's `pkg/dsl/config_catalog.go` and `pkg/api/runtime_overrides.go`.

### Vertical Subcategory Tabs in Multi-Panel Runtime Groups (`ScriptRuntimeSettingsView`)

- When a canonical group contains multiple subcategories (for example `Transport & connections` holding `HTTP connection` and `HTTP timeouts`, or `Security, proxy & auth` holding `HTTP TLS`, `HTTP proxy`, and `HTTP authentication`), display those subcategories as a sticky vertical `<TabList aria-orientation="vertical">` beside the active panel so operators switch subcategories without vertical page scrolling (falling back to a single-row scrollable tab strip under 760 px).
- Place the subcategory `<TabList>` outside `<ReadOnlyFieldset>` so subcategory navigation remains interactive in Debug `Script defaults (read-only)` mode while form fields stay disabled.
- Keep inactive subcategory sections/panels mounted in DOM with `hidden` to preserve unapplied input drafts and keep catalog sweep/focus helpers consistent, while automatically switching to a matching hidden subcategory when search matches it.

### `DebugRuntimeSettingsWorkspace`

- Uses a `.ux-segmented-control` (`role="group"`, `aria-pressed`) toggle between `Session overrides & effective` (default) and `Script defaults (read-only)`. Does **not** introduce top-level mode tabs; vertical subcategory tabs inside `Script defaults (read-only)` belong solely to `ScriptRuntimeSettingsView`.
- Displays the single-VUser contract pill, quick session toggles, `Promote overrides to script` (calling `onPromoteSessionOverrides` when permitted), `Reset session overrides`, and `Edit script defaults in Author →`.
- Places each session override field's provenance pill (`Script value`, `Engine default`, `Session override`) in `DebugSessionOverridesPanel` inline immediately to the right of its input or select control instead of stacking it on a separate row underneath.
- Omits the `runtime-editor-active-group-summary` `<details>` accordion from `CanonicalRuntimeGroupRail` in Script Editor `author` and `debug` modes so the header displays only the mode/protocol pills, search input, and numbered group rail while keeping the folded summary/legend for `scenario` mounts.
- Suppresses legacy `ImportedRuntimeParityReview` inside Debug (rendered in Author as a compact single-line summary banner linking to `Source Mapping`).

### Active-Only Think-Time Step Override Disclosure

- Fix `RuntimeContextSummary` so only steps with an explicit `think_time_after` count toward `"N actions override think time"`.
- Relocate step-override disclosure rows out of the top summary banner into `ScriptRuntimeSettingsThinkTimeSection`, lazy-mounting rows when `<details>` expands, offering a `"Show actions without step think time (N)"` filter toggle, and making each row click through to that step in `Action editor`.
- Suppress `RuntimeFieldEvidence` when `readOnly` or when zero provenance chips apply.

### Hardened `ImportedSourceRuntimeSection` & `Source Mapping → Runtime archive`

- Mask secret-like INI keys (`isSensitiveCredentialPreviewName` / `isPasswordLikeFieldName`) with `"••••••"` and a per-key `Reveal`/`Hide` toggle.
- Trim bracketed `[section]` titles, clamp values longer than 120 characters with an expand toggle, default-collapse sections when total INI key count exceeds 25, and render `disposition.fields` (`config.*`) as interactive links jumping to the mapped runtime setting.
- Move full multi-file raw INI inspection into a `Runtime archive` view inside `Source Mapping`, leaving `Runtime settings → Legacy & imported` with a compact disposition summary and `"Inspect full INI archive in Source Mapping →"`.

---

## 5. Right Drawers (`Variables` & `Insights`)

- **360px Debug `Variables` rail:** Bump `DEBUGGER_LAYOUT_LIMITS.vars.default` from `320` to `360` in `scriptEditorWorkbench.ts`. Remove `min-width: 680px` horizontal overflow on `.debug-watch-table` in favor of a zero-overflow layout: a 28px icon pin toggle (`aria-pressed`), stacked monospace name + `.ux-type-chip` + step provenance inside `th[scope="row"]`, and a clean `—` (`title="Not resolved yet"`) unset indicator.
- **Mutation semantics & filters:** Apply a 3px `--changed-accent` left border and `--changed-surface` background tint to variables mutated at the paused step. Format filter controls (`All`, `Watchlist`, `Changed`, `Vars`, `Params`) using `.ux-segmented-control`. Fix the idle state so only one clear empty status renders before the first replay, and allow clicking a parameter row to open it in center `Parameters`.
- **Lean Author `Insights` drawer:** Collapse duplicate warning lists when no critical blockers remain into a clickable `N issues` pill that focuses `Problems`.

---

## 6. Cohesive Extensions Across Companion Tabs

- **`DSL` (`ScriptJsonAuthoringView`):** Render `Formatted / Compact` via `.ux-segmented-control` and surface a sticky `Unapplied DSL edits` banner (`Apply changes` / `Revert`) whenever raw JSON edits are dirty.
- **`Action editor` (`Timing` tab):** Add a `"View all step think-time overrides →"` shortcut linking directly to `Runtime settings` (`Think time`).
- **`Request/Response` Inspector:** Display active Debug session override chips (`--override-accent`) on replayed step headers so operators see why replay behavior diverged from script defaults, linking to `Run configuration` or `Runtime settings`.
- **Debug `Summary` vs bottom `Timeline`:** Focus center `Summary` on outcome KPIs and failure triage with a `"Open full step waterfall in Timeline ↓"` trigger rather than rendering a duplicate waterfall table simultaneously.

---

## 7. Verification, Accessibility & Copy Invariants

- All user-visible UI labels follow strict sentence case (`dashboard/src/labelCasing.test.ts` budget respected; use `"VUser"` / `"VUsers"` and `"load generator"` per repository conventions).
- Color contrast across all 5 themes verified by `dashboard/src/themeTokens.test.ts`; interactive controls checked with `npm run lint:a11y`.
- Documentation updated alongside UI changes (`docs/SCRIPT_DEBUGGER_GUIDE.md`, `docs/APPLICATION_USER_GUIDE.md`) and verified with `python3 scripts/check-docs.py`.
- Embedded static assets (`pkg/api/static/`) rebuilt cleanly before Go binary builds (`bin/controller`) and verified live in headless browser inspection.
