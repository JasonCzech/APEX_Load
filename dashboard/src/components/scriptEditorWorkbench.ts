// scriptEditorWorkbench — pure workbench logic extracted from ScriptEditor.tsx
// (behavior-preserving). These helpers have no React/DOM dependencies and are
// unit-tested in scriptEditorWorkbench.test.ts.
import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import type { ProtocolEvidence } from '../types'
import { SCRIPT_EDITOR_TAB_IDS, normalizeScriptEditorTab, type ScriptEditorTabId } from '../scriptImportLaunchers'
import { httpSequenceRequests } from './scriptActionHelpers'
import { resolveNestedAction } from './scriptEditorJsonModel'

// Compatibility exports for callers that still treat the workbench module as
// the Script JSON utility entry point. New code should import from
// scriptEditorJsonModel directly.
export {
  findParameterReferencesInJson,
  formatScriptJson,
  parseScriptJsonDraft,
} from './scriptEditorJsonModel'
export type { JsonDraftParseResult } from './scriptEditorJsonModel'

export type ScriptActionPhase = 'init' | 'action' | 'teardown'

export type ScriptPhaseActionRow = {
  phase: ScriptActionPhase
  phaseLabel: string
  actionIndex: number
  globalIndex: number
  action: ScriptActionDefinition
}

export type DebuggerResizeKind = 'rail' | 'vars' | 'bottom'

export type CenterWorkbenchTabId = ScriptEditorTabId

export interface CenterTabsState {
  tabs: CenterWorkbenchTabId[]
  activeTabId: CenterWorkbenchTabId
}

export type BrowserEngineName = 'chromium' | 'webkit'

export type BrowserDeviceProfileOption = {
  name: string
  engine: BrowserEngineName
}

export const BROWSER_DEVICE_PROFILES: readonly BrowserDeviceProfileOption[] = [
  { name: 'desktop_1080p', engine: 'chromium' },
  { name: 'galaxy_s24', engine: 'chromium' },
  { name: 'ipad_air', engine: 'webkit' },
  { name: 'iphone_15_pro', engine: 'webkit' },
  { name: 'iphone_se', engine: 'webkit' },
  { name: 'pixel_8', engine: 'chromium' },
]

export const ACTION_LIST_TAB_ID: CenterWorkbenchTabId = 'action-list'
export const SCRIPT_JSON_TAB_ID: CenterWorkbenchTabId = 'source'
export const CENTER_TABS_STORAGE_PREFIX = 'scriptEditorCenterTabs'
export const CENTER_WORKBENCH_TAB_IDS: readonly CenterWorkbenchTabId[] = SCRIPT_EDITOR_TAB_IDS

export const DEBUGGER_LAYOUT_DEFAULTS: Record<DebuggerResizeKind, number> = {
  // The outline plus its breakpoint gutter, at the room Author's outline has.
  rail: 300,
  vars: 360,
  bottom: 220,
}

export const DEBUGGER_LAYOUT_LIMITS: Record<DebuggerResizeKind, { max: number; min: number; step: number }> = {
  rail: { min: 180, max: 560, step: 24 },
  // The effective maximum is the available workbench width, not a fixed pixel cap.
  vars: { min: 220, max: Number.POSITIVE_INFINITY, step: 24 },
  // The effective maximum is 50% of the window height, not a fixed pixel cap.
  bottom: { min: 140, max: Number.POSITIVE_INFINITY, step: 24 },
}

export function isCenterWorkbenchTabId(value: unknown): value is CenterWorkbenchTabId {
  return typeof value === 'string' && CENTER_WORKBENCH_TAB_IDS.includes(value as CenterWorkbenchTabId)
}

export function normalizeCenterWorkbenchTabId(value: unknown): CenterWorkbenchTabId | null {
  return normalizeScriptEditorTab(value)
}

export function defaultCenterTabsState(): CenterTabsState {
  return {
    tabs: [ACTION_LIST_TAB_ID, SCRIPT_JSON_TAB_ID, 'runtime-settings'],
    activeTabId: ACTION_LIST_TAB_ID,
  }
}

export function readCenterTabsState(storageKey: string): CenterTabsState {
  if (typeof window === 'undefined') return defaultCenterTabsState()
  try {
    const raw = window.localStorage.getItem(storageKey)
    if (!raw) return defaultCenterTabsState()
    const parsed = JSON.parse(raw) as Partial<CenterTabsState>
    const storedTabs = Array.isArray(parsed.tabs)
      ? parsed.tabs
        .map(normalizeCenterWorkbenchTabId)
        .filter((tab): tab is CenterWorkbenchTabId => Boolean(tab))
      : []
    const normalizedTabs = [
      ACTION_LIST_TAB_ID,
      SCRIPT_JSON_TAB_ID,
      ...storedTabs.filter((tab, index, tabs) => (
        tab !== ACTION_LIST_TAB_ID &&
        tab !== SCRIPT_JSON_TAB_ID &&
        tabs.indexOf(tab) === index
      )),
    ]
    // A fixed tab can be active without being in the open list; the editor
    // falls back to the action editor when the script does not offer it.
    const activeTabId = normalizeCenterWorkbenchTabId(parsed.activeTabId) ?? ACTION_LIST_TAB_ID
    return {
      tabs: normalizedTabs,
      activeTabId,
    }
  } catch {
    return defaultCenterTabsState()
  }
}

export function clampDebuggerPaneSize(kind: DebuggerResizeKind, value: number) {
  const limits = DEBUGGER_LAYOUT_LIMITS[kind]
  return Math.min(limits.max, Math.max(limits.min, Math.round(value)))
}

export function codePathForDebugRow(row?: { phase: string; actionIndex: number } | null) {
  if (!row) return ''
  if (row.phase === 'action') return `script.actions[${row.actionIndex}]`
  if (row.phase === 'init') return `script.init[${row.actionIndex}]`
  if (row.phase === 'teardown') return `script.teardown[${row.actionIndex}]`
  return ''
}

// resolveDebugRowForEvent maps a replay event to its top-level action row by the
// event's OWN (phase, action_index) rather than by positionally indexing the flat
// event list with the event index. The two diverge as soon as a script has an
// http_sequence sub-request or a control-flow iteration before the selection
// (one event per sub-leaf/iteration, one row per top-level action), which made
// the code pane highlight — and breakpoints toggle — the wrong action. Returns
// null when no row matches the event's coordinates.
export function resolveDebugRowForEvent(
  rows: ScriptPhaseActionRow[],
  event: { phase?: unknown; action_index?: unknown } | null | undefined,
): ScriptPhaseActionRow | null {
  if (!event) return null
  const rawPhase = String(event.phase ?? 'action')
  const phase: ScriptActionPhase = rawPhase === 'init' || rawPhase === 'teardown' ? rawPhase : 'action'
  const actionIndex = Number(event.action_index)
  if (!Number.isInteger(actionIndex)) return null
  return rows.find((r) => r.phase === phase && r.actionIndex === actionIndex) ?? null
}

/** Where a keyboard breakpoint goes: an action, one request of a sequence, or a nested step. */
export type ShortcutBreakpointTarget =
  | { phase: string; actionIndex: number; requestIndex?: number }
  | { phase: string; actionIndex: number; stepPath: string[] }

export interface ShortcutBreakpointContext {
  /** The script as it is now: an open replay event may be from an older draft. */
  script: ScriptDefinition
  workspaceTab: string
  /** The replay event whose evidence is open in Debug. */
  selectedEvent?: { phase?: string; action_index?: number; request_index?: number; step_path?: string[] } | null
  /**
   * The open event comes from a replay of the steps as they are now. After a
   * structural edit its action index may name a different step, so it takes
   * no breakpoint, as its Edit action is unavailable.
   */
  selectedEventFromCurrentDraft?: boolean
  /**
   * The step selected in the outline (Author's, which Debug's outline shows
   * too), at any phase and depth, with the step itself when the caller
   * resolved it: a nested block is not a breakpoint location.
   */
  focus?: { phase: string; actionIndex: number; stepPath?: string[]; action?: ScriptActionDefinition | null } | null
  activeAction: number | null
  firstRow?: { phase: string; actionIndex: number } | null
}

function shortcutBreakpointLocation(phase: string, actionIndex: number, stepPath?: readonly string[]): ShortcutBreakpointTarget {
  if (!stepPath?.length) return { phase, actionIndex }
  // Top-level sequence requests keep request_index so "All requests" and
  // existing top-level keys stay compatible; nested sequence requests use the
  // full step_path so sibling sequences never alias on request_index.
  const request = stepPath.length === 1 ? /^requests\[(\d+)\]$/.exec(stepPath[0]) : null
  return request ? { phase, actionIndex, requestIndex: Number(request[1]) } : { phase, actionIndex, stepPath: [...stepPath] }
}

/**
 * The step F9 and Cmd/Ctrl+B toggle a breakpoint on, when no outline row has
 * keyboard focus (the outline handles both keys for its focused row): in Debug
 * the open replay event's step; otherwise the selected step, which may be in
 * init or teardown or nested in a block; then the active action; then the
 * script's first step. A nested block (If, Switch, Loop, Parallel, Sequence)
 * selected in the outline takes none: replay pauses only before the steps it
 * runs, never on a nested block's own path, and the outline shows no
 * breakpoint on a block row, so one set there would never fire or show.
 */
export function shortcutBreakpointTarget({ script, workspaceTab, selectedEvent, selectedEventFromCurrentDraft, focus, activeAction, firstRow }: ShortcutBreakpointContext): ShortcutBreakpointTarget | null {
  if (workspaceTab === 'debug' && selectedEvent && typeof selectedEvent.action_index === 'number') {
    const phase = selectedEvent.phase || 'action'
    // Evidence from a replay of an older draft names steps by their place
    // then: that place may now hold another step, or none. It takes no
    // breakpoint, which would land on the wrong step or never show or fire.
    if (!selectedEventFromCurrentDraft) return null
    const root = scriptActionsForPhase(script, phase === 'init' || phase === 'teardown' ? phase : 'action')[selectedEvent.action_index]
    const eventPath = selectedEvent.step_path?.length ? selectedEvent.step_path : selectedEvent.request_index != null ? [`requests[${selectedEvent.request_index}]`] : []
    if (!root || (eventPath.length && (!resolveNestedAction(root, eventPath) || isInsideWsCallbackPath(root, eventPath)))) return null
    return shortcutBreakpointLocation(phase, selectedEvent.action_index, eventPath.length ? eventPath : undefined)
  }
  if (focus) {
    if (focus.stepPath?.length) {
      const root = scriptActionsForPhase(script, focus.phase === 'init' || focus.phase === 'teardown' ? focus.phase : 'action')[focus.actionIndex]
      if (isInsideWsCallbackPath(root, focus.stepPath)) return null
      if (focus.action && debugContainerKind(focus.action)) return null
    }
    return shortcutBreakpointLocation(focus.phase, focus.actionIndex, focus.stepPath)
  }
  if (activeAction !== null) return { phase: 'action', actionIndex: activeAction }
  return firstRow ? { phase: firstRow.phase, actionIndex: firstRow.actionIndex } : null
}

export function scriptActionsForPhase(script: ScriptDefinition, phase: ScriptActionPhase): ScriptActionDefinition[] {
  if (phase === 'init') return script.init || []
  if (phase === 'teardown') return script.teardown || []
  return script.actions || []
}

export function formatDebugPhaseLabel(phase: string): string {
  return phase.replace(/_/g, ' ').replace(/\b\w/g, char => char.toUpperCase())
}

export function buildScriptPhaseActionRows(script: ScriptDefinition): ScriptPhaseActionRow[] {
  const rows: ScriptPhaseActionRow[] = []
  ;(['init', 'action', 'teardown'] as ScriptActionPhase[]).forEach(phase => {
    scriptActionsForPhase(script, phase).forEach((action, actionIndex) => {
      rows.push({
        phase,
        phaseLabel: formatDebugPhaseLabel(phase),
        actionIndex,
        globalIndex: rows.length,
        action,
      })
    })
  })
  return rows
}

// debugSequenceKey is the collapse/breakpoint key for a top-level action row
// (matches debugBreakpointKey(phase, actionIndex) on the React side).
export function debugSequenceKey(phase: string, actionIndex: number): string {
  return `${phase}:${actionIndex}`
}

export type DebugContainerKind = 'http_sequence' | 'control_if' | 'control_switch' | 'control_loop' | 'control_parallel'

export type OutlineContainerKind = DebugContainerKind | 'ws_on_message' | 'http_async_start'

// debugContainerKind reports which replay-breakable container an action is,
// mirroring the engine's replayContainerKind (http_sequence + control_if/control_switch/control_loop/control_parallel).
// ws_on_message and http_async_start execute as leaf registration steps during replay.
export function debugContainerKind(action: ScriptActionDefinition): '' | DebugContainerKind {
  const t = (action.type || '').toLowerCase().trim()
  if (t === 'http_sequence') return t
  if (t === 'control_if' || t === 'control_switch' || t === 'control_loop' || t === 'control_parallel') return t
  return ''
}

// outlineContainerKind reports which actions expand as containers in the
// Author/Debug outline (replay containers, ws_on_message callbacks, and
// http_async_start steps that have callback branches).
export function outlineContainerKind(action: ScriptActionDefinition): '' | OutlineContainerKind {
  const kind = debugContainerKind(action)
  if (kind) return kind
  const t = (action.type || '').toLowerCase().trim()
  if (t === 'ws_on_message') return 'ws_on_message'
  if (t === 'http_async_start' && (action.control?.branches?.length ?? 0) > 0) return 'http_async_start'
  return ''
}

// isInsideWsCallbackPath returns true when stepPath descends into a
// ws_on_message or http_async_start callback list (the registration step
// itself returns false).
export function isInsideWsCallbackPath(
  root: ScriptActionDefinition | undefined,
  stepPath: readonly string[] | undefined,
): boolean {
  if (!root || !stepPath?.length) return false
  let current: ScriptActionDefinition | null = root
  for (let depth = 0; depth < stepPath.length; depth += 1) {
    if (!current) return false
    const t = (current.type || '').toLowerCase().trim()
    if (t === 'ws_on_message' || t === 'http_async_start') return true
    current = resolveNestedAction(current, [stepPath[depth]])
  }
  return false
}

// debugStepPathKey is the breakpoint/lookup key for a control-flow leaf, keyed by
// its static step path (distinct namespace from the http_sequence requestIndex key).
export function debugStepPathKey(phase: string, actionIndex: number, stepPath: string[]): string {
  return `${phase}:${actionIndex}#${stepPath.join('/')}`
}

// containerExpandKey identifies a (possibly nested) container node for expand state.
function containerExpandKey(phase: string, actionIndex: number, stepPath: string[]): string {
  return stepPath.length ? `${debugSequenceKey(phase, actionIndex)}|${stepPath.join('/')}` : debugSequenceKey(phase, actionIndex)
}

// containerChildSteps returns the static child steps of a container action paired
// with the step-path segment the engine assigns each (requests[i] / then[i] /
// else[i] / case[n][i] / default[i] / loop[i]).
export function containerChildSteps(action: ScriptActionDefinition, kind: string): Array<{ action: ScriptActionDefinition; segment: string; requestIndex?: number }> {
  if (kind === 'http_sequence') {
    return httpSequenceRequests(action).map((child, i) => ({ action: child, segment: `requests[${i}]`, requestIndex: i }))
  }
  if (kind === 'control_if') {
    const then = (action.control?.steps || []).map((child, i) => ({ action: child, segment: `then[${i}]` }))
    const els = (action.control?.else || []).map((child, i) => ({ action: child, segment: `else[${i}]` }))
    return [...then, ...els]
  }
  if (kind === 'control_loop') {
    return (action.control?.steps || []).map((child, i) => ({ action: child, segment: `loop[${i}]` }))
  }
	if (kind === 'control_switch') {
		const cases = (action.control?.cases || []).flatMap((switchCase, caseIndex) =>
			(switchCase.steps || []).map((child, stepIndex) => ({ action: child, segment: `case[${caseIndex}][${stepIndex}]` })),
		)
		const fallback = (action.control?.default || []).map((child, stepIndex) => ({ action: child, segment: `default[${stepIndex}]` }))
		return [...cases, ...fallback]
	}
  if (kind === 'control_parallel' || kind === 'http_async_start') {
    return (action.control?.branches || []).flatMap((branch, branchIndex) =>
      (branch.steps || []).map((child, stepIndex) => ({ action: child, segment: `branches[${branchIndex}].steps[${stepIndex}]` })),
    )
  }
  if (kind === 'ws_on_message') {
    return (action.control?.steps || []).map((child, i) => ({ action: child, segment: `then[${i}]` }))
  }
  return []
}

// DebugRailRenderRow is the flattened, render-ready row list for the debugger's
// ACTION LIST. Container actions (http_sequence / control_if / control_switch / control_loop)
// become collapsible `container` rows; when expanded they are followed by their
// child steps (`leaf`, or nested `container`). Plain actions pass through as
// `action`, so non-container scripts render exactly as before.
export type DebugRailRenderRow =
  | { kind: 'action'; key: string; depth: number; row: ScriptPhaseActionRow }
  | { kind: 'container'; key: string; depth: number; row: ScriptPhaseActionRow; containerType: OutlineContainerKind; name: string; leafCount: number; expanded: boolean; stepPath: string[]; unbreakableCallback?: boolean }
  | { kind: 'leaf'; key: string; depth: number; row: ScriptPhaseActionRow; name: string; method: string; target: string; stepPath: string[]; requestIndex?: number; childAction: ScriptActionDefinition; unbreakableCallback?: boolean }

// debugRailItemTakesBreakpoint reports whether a rail row maps to a step the
// replay engine can pause on (top-level actions, non-callback leaves, and
// ws_on_message registration steps not nested inside another ws_on_message).
export function debugRailItemTakesBreakpoint(item: DebugRailRenderRow): boolean {
  if (item.kind === 'action') return true
  if (item.unbreakableCallback) return false
  if (item.kind === 'leaf') return true
  return item.containerType === 'ws_on_message' || item.containerType === 'http_async_start'
}

// debugRailItemMatchesFocus matches a rendered rail row to an Author/Debug
// focus coordinate by phase, action index, and stepPath (immune to '#' vs '|'
// key separators or omitted focus.key).
export function debugRailItemMatchesFocus(
  item: DebugRailRenderRow,
  focus: { phase: string; actionIndex: number; stepPath?: readonly string[] } | null | undefined,
): boolean {
  if (!focus || item.row.phase !== focus.phase || item.row.actionIndex !== focus.actionIndex) return false
  const itemPath = item.kind === 'action' ? [] : item.stepPath
  const focusPath = focus.stepPath || []
  return itemPath.length === focusPath.length && itemPath.every((seg, idx) => seg === focusPath[idx])
}

export interface DebugRunToTargetContext {
  script: ScriptDefinition
  selectedReplayEvent?: { phase?: string; action_index?: number; request_index?: number; step_path?: string[] } | null
  selectedEventFromCurrentDraft?: boolean
  selectedDebugRow?: ScriptPhaseActionRow | null
  authorCodeFocus?: { phase: ScriptActionPhase; actionIndex: number; stepPath?: string[] } | null
  debugSelectedItem?: DebugRailRenderRow
}

// resolveDebugRunToTarget computes the "Run to selected action" target without
// mixing selectedReplayEvent coordinates with stale authorCodeFocus coordinates.
export function resolveDebugRunToTarget({
  script,
  selectedReplayEvent,
  selectedEventFromCurrentDraft,
  selectedDebugRow,
  authorCodeFocus,
  debugSelectedItem,
}: DebugRunToTargetContext): { phase: string; action_index: number; request_index?: number; step_path?: string[] } | null {
  if (selectedReplayEvent) {
    if (!selectedEventFromCurrentDraft || !selectedDebugRow) return null
    const eventPath = selectedReplayEvent.step_path?.length
      ? selectedReplayEvent.step_path
      : selectedReplayEvent.request_index != null
        ? [`requests[${selectedReplayEvent.request_index}]`]
        : []
    const root = scriptActionsForPhase(script, selectedDebugRow.phase)[selectedDebugRow.actionIndex]
    if (!root || (eventPath.length > 0 && (!resolveNestedAction(root, eventPath) || isInsideWsCallbackPath(root, eventPath)))) {
      return null
    }
    const topRequestMatch = eventPath.length === 1 ? /^requests\[(\d+)\]$/.exec(eventPath[0]) : null
    return {
      phase: selectedDebugRow.phase,
      action_index: selectedDebugRow.actionIndex,
      ...(topRequestMatch
        ? { request_index: Number(topRequestMatch[1]) }
        : eventPath.length > 0
          ? { step_path: [...eventPath] }
          : {}),
    }
  }
  const focusPath = authorCodeFocus?.stepPath || []
  if (focusPath.length > 0 && authorCodeFocus) {
    const root = scriptActionsForPhase(script, authorCodeFocus.phase)[authorCodeFocus.actionIndex]
    if (isInsideWsCallbackPath(root, focusPath)) return null
    const targetAction = resolveNestedAction(root, focusPath)
    if (!targetAction || debugContainerKind(targetAction)) return null
    const requestMatch = focusPath.length === 1 ? /^requests\[(\d+)\]$/.exec(focusPath[0]) : null
    return {
      phase: authorCodeFocus.phase,
      action_index: authorCodeFocus.actionIndex,
      ...(requestMatch ? { request_index: Number(requestMatch[1]) } : { step_path: [...focusPath] }),
    }
  }
  if (
    debugSelectedItem
    && debugSelectedItem.kind !== 'action'
    && (debugSelectedItem.unbreakableCallback || (debugSelectedItem.kind === 'container' && debugSelectedItem.stepPath.length > 0 && !debugRailItemTakesBreakpoint(debugSelectedItem)))
  ) {
    return null
  }
  const row = selectedDebugRow || debugSelectedItem?.row
  if (!row) return null
  return { phase: row.phase, action_index: row.actionIndex }
}

// countContainerLeaves counts the static leaf steps under a container (recursively).
function countContainerLeaves(action: ScriptActionDefinition): number {
  const kind = outlineContainerKind(action)
  if (!kind) return 0
  return containerChildSteps(action, kind).reduce((n, step) => n + (outlineContainerKind(step.action) ? countContainerLeaves(step.action) : 1), 0)
}

export function buildDebugRailRenderRows(rows: ScriptPhaseActionRow[], expandedKeys: Set<string>): DebugRailRenderRow[] {
  const out: DebugRailRenderRow[] = []
  const emitContainer = (row: ScriptPhaseActionRow, action: ScriptActionDefinition, kind: OutlineContainerKind, stepPath: string[], depth: number, insideWsCallback: boolean) => {
    const expanded = expandedKeys.has(containerExpandKey(row.phase, row.actionIndex, stepPath))
    out.push({
      kind: 'container',
      key: containerExpandKey(row.phase, row.actionIndex, stepPath),
      depth, row, containerType: kind,
      name: action.name || (kind === 'http_sequence' ? 'Sequence' : kind === 'control_if' ? 'If / Else' : kind === 'control_switch' ? 'Switch' : kind === 'control_parallel' ? 'Parallel' : kind === 'ws_on_message' ? 'On message' : kind === 'http_async_start' ? 'Async conversation' : 'Loop'),
      leafCount: countContainerLeaves(action),
      expanded, stepPath,
      unbreakableCallback: insideWsCallback || undefined,
    })
    if (!expanded) return
    const childInsideWs = insideWsCallback || kind === 'ws_on_message' || kind === 'http_async_start'
    for (const step of containerChildSteps(action, kind)) {
      const childPath = [...stepPath, step.segment]
      const childKind = outlineContainerKind(step.action)
      if (childKind) {
        emitContainer(row, step.action, childKind, childPath, depth + 1, childInsideWs)
      } else {
        const leafRequestIndex = childPath.length === 1 ? step.requestIndex : undefined
        out.push({
          kind: 'leaf',
          key: leafRequestIndex != null ? `${debugSequenceKey(row.phase, row.actionIndex)}:${leafRequestIndex}` : debugStepPathKey(row.phase, row.actionIndex, childPath),
          depth: depth + 1, row,
          name: step.action.name || step.segment,
          method: step.action.method || step.action.type || 'request',
          target: step.action.target || '',
          stepPath: childPath,
          requestIndex: leafRequestIndex,
          childAction: step.action,
          unbreakableCallback: childInsideWs || undefined,
        })
      }
    }
  }

  for (const row of rows) {
    const kind = outlineContainerKind(row.action)
    if (kind) {
      emitContainer(row, row.action, kind, [], 0, false)
    } else {
      out.push({ kind: 'action', key: debugSequenceKey(row.phase, row.actionIndex), depth: 0, row })
    }
  }
  return out
}

// Pure, immutable list helpers for editing a sequence of actions — nested
// control-flow steps and (later) top-level phase actions. Each preserves the
// other entries verbatim, including unknown/advanced keys (R1), so structured
// editing never silently drops fields from an imported script.

export function appendActionStep(
  steps: ScriptActionDefinition[] | undefined,
  step: ScriptActionDefinition,
): ScriptActionDefinition[] {
  return [...(steps || []), step]
}

export function removeActionStep(
  steps: ScriptActionDefinition[],
  index: number,
): ScriptActionDefinition[] {
  return steps.filter((_, i) => i !== index)
}

/** Move the item at `index` by `delta` (-1/+1); out-of-range moves are no-ops. */
export function moveActionStep(
  steps: ScriptActionDefinition[],
  index: number,
  delta: number,
): ScriptActionDefinition[] {
  const target = index + delta
  if (index < 0 || index >= steps.length || target < 0 || target >= steps.length) return steps
  const next = [...steps]
  ;[next[index], next[target]] = [next[target], next[index]]
  return next
}

/** Update one field of the step at `index`, preserving its other (incl. unknown) keys. */
export function updateActionStepField(
  steps: ScriptActionDefinition[],
  index: number,
  field: keyof ScriptActionDefinition,
  value: unknown,
): ScriptActionDefinition[] {
  return steps.map((step, i) => (i === index ? { ...step, [field]: value } : step))
}

/**
 * A unique action name derived from `base`, avoiding collisions in `existing`.
 * Duplicate action names are flagged by the importer/validator, so a copied
 * action needs a fresh name.
 */
export function uniqueActionName(base: string, existing: string[]): string {
  const used = new Set(existing)
  const root = base || 'action'
  let candidate = `${root} (copy)`
  let n = 2
  while (used.has(candidate)) {
    candidate = `${root} (copy ${n})`
    n += 1
  }
  return candidate
}

function forEachNestedStep(action: ScriptActionDefinition, visit: (child: ScriptActionDefinition) => void) {
  const ctrl = action.control as unknown as Record<string, unknown> | undefined
  if (ctrl && typeof ctrl === 'object') {
    for (const key of ['steps', 'else', 'default'] as const) {
      if (Array.isArray(ctrl[key])) for (const child of ctrl[key] as ScriptActionDefinition[]) visit(child)
    }
    // Switch cases and parallel branches each hold their own steps.
    for (const key of ['cases', 'branches'] as const) {
      if (!Array.isArray(ctrl[key])) continue
      for (const group of ctrl[key] as Array<{ steps?: ScriptActionDefinition[] }>) {
        if (Array.isArray(group?.steps)) for (const child of group.steps) visit(child)
      }
    }
  }
  if (action.params && typeof action.params === 'object') {
    const params = action.params as Record<string, unknown>
    if (Array.isArray(params.requests)) {
      for (const child of params.requests as ScriptActionDefinition[]) {
        if (child && typeof child === 'object') visit(child)
      }
    }
    if (params.request && typeof params.request === 'object' && !Array.isArray(params.request)) {
      visit(params.request as ScriptActionDefinition)
    }
  }
}

function stripClonedActionImportProvenance(action: ScriptActionDefinition): void {
  if (action.metadata && typeof action.metadata === 'object') {
    const meta = action.metadata as Record<string, unknown>
    delete meta.import_action_uid
    delete meta.import_credential_targets
    delete meta.import_credential_target_keys
    delete meta.import_header_fidelity
    delete meta.import_multipart_fidelity
    delete meta.restored_body_protected
    const review = meta.import_review && typeof meta.import_review === 'object' && !Array.isArray(meta.import_review)
      ? meta.import_review as Record<string, unknown>
      : null
    const projectionGate = Boolean(meta.script_projection_response_gate_v1) || review?.source === 'script_projection'
    delete meta.script_projection_response_gate_v1
    if (projectionGate) {
      if (review?.source === 'script_projection') delete meta.import_review
      if (meta.execution_blocker === 'import_review_required') delete meta.execution_blocker
      if (Array.isArray(meta.execution_blockers)) {
        const filtered = meta.execution_blockers.filter(entry => entry !== 'import_review_required')
        if (filtered.length > 0) meta.execution_blockers = filtered
        else delete meta.execution_blockers
      }
    }
    if (Object.keys(meta).length === 0) {
      delete action.metadata
    }
  }
  forEachNestedStep(action, child => stripClonedActionImportProvenance(child))
}

export interface DuplicatedActionList {
  actions: ScriptActionDefinition[]
  removedMaskedValues: string[]
}

/**
 * Insert a deep copy of the action at `index` directly after it, with a unique
 * name. The clone is a full deep copy (all keys, incl. unknown/params.*, and
 * nested control steps) so editing it never mutates the original. Imported
 * single-action provenance IDs (`import_action_uid`) and import provenance
 * markers are stripped from the clone so saving never rejects the copy as a
 * duplicate provenance UID while keeping all authored/imported request values.
 */
export function duplicateActionInListWithReport(
  actions: ScriptActionDefinition[],
  index: number,
): DuplicatedActionList {
  const source = actions[index]
  if (!source) return { actions, removedMaskedValues: [] }
  const clone = JSON.parse(JSON.stringify(source)) as ScriptActionDefinition
  stripClonedActionImportProvenance(clone)
  clone.name = uniqueActionName(source.name || source.type || 'action', actions.map(a => a.name || ''))
  return {
    actions: [...actions.slice(0, index + 1), clone, ...actions.slice(index + 1)],
    removedMaskedValues: [],
  }
}

export function duplicateActionInList(
  actions: ScriptActionDefinition[],
  index: number,
): ScriptActionDefinition[] {
  return duplicateActionInListWithReport(actions, index).actions
}

// --- Transactions ----------------------------------------------------------
// A transaction is a named, timed unit the engine aggregates (TPS, percentiles,
// pass/fail) and SLAs attach to. The engine groups actions by the
// `metadata.source_transaction` tag (the same key the recorder and importers
// emit), so "wrapping" an action in a transaction is just tagging it — no new
// DSL shape. The legacy `loadrunner_transaction` key is read for back-compat.

const TRANSACTION_META_KEY = 'source_transaction'

/** The transaction name an action is tagged with, or '' if none. */
export function actionTransactionName(action: ScriptActionDefinition): string {
  const meta = action.metadata
  const raw = meta?.[TRANSACTION_META_KEY] ?? meta?.loadrunner_transaction
  return typeof raw === 'string' ? raw.trim() : ''
}

/**
 * Set (or, with an empty name, clear) an action's transaction tag, preserving
 * every other metadata and action key verbatim (R1). Metadata is dropped
 * entirely when it would otherwise become empty, to avoid noise in the JSON.
 */
export function setActionTransactionName(
  action: ScriptActionDefinition,
  name: string,
): ScriptActionDefinition {
  const trimmed = name.trim()
  const meta: Record<string, unknown> = { ...(action.metadata || {}) }
  if (trimmed) {
    meta[TRANSACTION_META_KEY] = trimmed
  } else {
    delete meta[TRANSACTION_META_KEY]
    delete meta.loadrunner_transaction
  }
  const next: ScriptActionDefinition = { ...action }
  if (Object.keys(meta).length > 0) next.metadata = meta
  else delete next.metadata
  return next
}

/** Tag the actions at `indices` with one transaction name (used for group wrap). */
export function tagActionsTransaction(
  actions: ScriptActionDefinition[],
  indices: number[],
  name: string,
): ScriptActionDefinition[] {
  const selected = new Set(indices)
  return actions.map((action, i) => (selected.has(i) ? setActionTransactionName(action, name) : action))
}

/** A default transaction name not already in use ("Transaction 1", "Transaction 2", ...). */
export function uniqueTransactionName(actions: ScriptActionDefinition[]): string {
  const existing = new Set(actions.map(action => actionTransactionMarker(action)?.name || actionTransactionName(action)).filter(Boolean))
  let n = 1
  while (existing.has(`Transaction ${n}`)) n += 1
  return `Transaction ${n}`
}

// A marker names its transaction in the call's argument, as an imported
// LoadRunner script does, so renaming the step never unpairs it; the end takes
// LR_AUTO, so a failed step inside fails the transaction.
function transactionMarker(name: string, fn: 'lr_start_transaction' | 'lr_end_transaction'): ScriptActionDefinition {
  return fn === 'lr_start_transaction'
    ? { name: `Start ${name} transaction`, type: 'source_transaction', params: { function: fn, args: [name] } } as unknown as ScriptActionDefinition
    : { name: `End ${name} transaction`, type: 'source_transaction', params: { function: fn, args: [name, 'LR_AUTO'] } } as unknown as ScriptActionDefinition
}

/**
 * Wrap the contiguous span [startIndex..endIndex] in a balanced
 * lr_start_transaction / lr_end_transaction marker pair for transaction `name`.
 * Unlike tagging, this measures the wall-clock SPAN of the region at runtime —
 * including think time and any non-selected actions that fall between the
 * endpoints — which is the classic LoadRunner transaction semantic. Returns the
 * list unchanged for an empty name or an out-of-range range.
 */
/**
 * Build a balanced lr_start_transaction / lr_end_transaction marker pair for
 * transaction `name`.
 */
export function buildTransactionMarkerPair(name: string): [ScriptActionDefinition, ScriptActionDefinition] {
  const trimmed = name.trim()
  return [
    transactionMarker(trimmed, 'lr_start_transaction'),
    transactionMarker(trimmed, 'lr_end_transaction'),
  ]
}

export function wrapActionsInTransactionMarkers(
  actions: ScriptActionDefinition[],
  startIndex: number,
  endIndex: number,
  name: string,
): ScriptActionDefinition[] {
  const trimmed = name.trim()
  const lo = Math.min(startIndex, endIndex)
  const hi = Math.max(startIndex, endIndex)
  if (!trimmed || lo < 0 || hi >= actions.length || lo > hi) return actions
  const [start, end] = buildTransactionMarkerPair(trimmed)
  return [
    ...actions.slice(0, lo),
    start,
    ...actions.slice(lo, hi + 1),
    end,
    ...actions.slice(hi + 1),
  ]
}

/**
 * If `action` is a transaction marker (a source_transaction start/end), return
 * its role and name; otherwise null. Used to render marker rows distinctly.
 * The name is the call's first argument, as LoadRunner pairs them: an import
 * names the step itself "Start_<name>_transaction" / "End_<name>_transaction".
 * `sub` marks lr_start_sub_transaction / lr_end_sub_transaction (and lr_end_sub_trans).
 */
export function actionTransactionMarker(
  action: ScriptActionDefinition,
): { role: 'start' | 'end'; name: string; sub?: true } | null {
  if ((action.type || '').toLowerCase() !== 'source_transaction') return null
  const params = action.params as Record<string, unknown> | undefined
  const fn = String(params?.function || '').toLowerCase()
  const args = Array.isArray(params?.args) ? params.args : []
  const name = (typeof args[0] === 'string' && args[0].trim()) || (action.name || '').trim()
  // lr_end_sub_trans is an alias the importer and engine accept.
  const sub = fn.includes('sub_trans') ? { sub: true as const } : {}
  if (fn.includes('start')) return { role: 'start', name, ...sub }
  // lr_stop_transaction pauses a transaction (lr_resume_transaction goes on); it does not end it.
  if (fn.includes('end')) return { role: 'end', name, ...sub }
  return null
}

/**
 * Remap an action index after a marker wrap of [lo..hi]: a start marker is
 * inserted at lo (so lo..hi shift +1) and an end marker after hi (so indices
 * past hi shift +2). Keeps debug breakpoints pinned to their actions.
 */
export function remapIndexAfterMarkerWrap(index: number, lo: number, hi: number): number {
  if (index < lo) return index
  if (index <= hi) return index + 1
  return index + 2
}

export interface TransactionBandCell {
  /** The transaction this row belongs to. */
  name: string
  /** First/last row of a contiguous run of the same transaction (for the caps). */
  first: boolean
  last: boolean
}

/**
 * Annotate a list of action rows with the transaction "band" each belongs to,
 * so the outline can bracket a transaction's rows with a left rail. Covers both
 * representations: a span marker pair (the lr_start row, the actions between,
 * and the lr_end row; sub-transaction markers stay inside it) and a contiguous
 * run of metadata-tagged rows. Bands pair
 * only within one phase. Returned map is keyed by `${phase}-${actionIndex}`.
 */
export function computeTransactionBands(rows: ScriptPhaseActionRow[]): Map<string, TransactionBandCell> {
  // Pass 1: the transaction name each row belongs to ('' = none).
  const bandName: string[] = new Array(rows.length).fill('')
  const openMarkers: string[] = []
  let phase: string | null = null
  rows.forEach((row, i) => {
    if (row.phase !== phase) { openMarkers.length = 0; phase = row.phase }
    // A sub-transaction is a step inside its parent's band, not a band of its own.
    const found = actionTransactionMarker(row.action)
    const marker = found?.sub ? null : found
    if (marker?.role === 'start') {
      bandName[i] = marker.name
      openMarkers.push(marker.name)
      return
    }
    if (marker?.role === 'end') {
      bandName[i] = marker.name
      const at = openMarkers.lastIndexOf(marker.name)
      if (at >= 0) openMarkers.splice(at, 1)
      else openMarkers.pop()
      return
    }
    if (openMarkers.length) { bandName[i] = openMarkers[openMarkers.length - 1]; return }
    bandName[i] = actionTransactionName(row.action)
  })
  // Pass 2: caps at the edges of contiguous same-name runs (same phase).
  const out = new Map<string, TransactionBandCell>()
  rows.forEach((row, i) => {
    const name = bandName[i]
    if (!name) return
    const prevSame = i > 0 && rows[i - 1].phase === row.phase && bandName[i - 1] === name
    const nextSame = i < rows.length - 1 && rows[i + 1].phase === row.phase && bandName[i + 1] === name
    out.set(`${row.phase}-${row.actionIndex}`, { name, first: !prevSame, last: !nextSame })
  })
  return out
}

/**
 * Filter outline action rows by a free-text query, matching an action's name,
 * type, target, or phase label (case-insensitive). An empty/whitespace query
 * returns the rows unchanged. Rows keep their original actionIndex/phase so the
 * outline's select/move/breakpoint handlers stay correct over a filtered view.
 */
export function filterScriptPhaseActionRows(
  rows: ScriptPhaseActionRow[],
  query: string,
): ScriptPhaseActionRow[] {
  const needle = query.trim().toLowerCase()
  if (!needle) return rows
  return rows.filter(({ action, phaseLabel }) =>
    (action.name || '').toLowerCase().includes(needle) ||
    (action.type || '').toLowerCase().includes(needle) ||
    (action.target || '').toLowerCase().includes(needle) ||
    phaseLabel.toLowerCase().includes(needle),
  )
}

export function formatProtocolEvidenceSummary(evidence?: ProtocolEvidence): string {
  if (!evidence) return ''
  const parts = [
    evidence.protocol,
    evidence.operation,
    evidence.status,
    evidence.target,
  ].filter((value): value is string => typeof value === 'string' && value.trim().length > 0)
  return parts.join(' / ')
}

export function lookupBrowserDeviceProfile(name?: string) {
  return BROWSER_DEVICE_PROFILES.find(profile => profile.name === name)
}

export function formatBrowserDeviceProfileLabel(profile: BrowserDeviceProfileOption) {
  return profile.engine === 'webkit' ? `${profile.name} (WebKit)` : profile.name
}
