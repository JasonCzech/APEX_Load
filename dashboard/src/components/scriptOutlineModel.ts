// The Author outline as a tree: phases, transactions, sub-transactions and
// steps, with the names a reader recognises. A sub-transaction around one step
// folds into that step's row (VuGen draws it as three rows: a start marker, the
// request under a generated name, and an end marker). Pure, so the outline and
// the debug rail draw the same tree and tests can check it without a DOM.
import type { ScriptActionDefinition, TransactionSLAConfig } from '../types/scripts'
import { humanActionType } from './authorExperience'
import {
  formatTransactionSlaBadge,
  resolveEffectiveScriptTransactionSla,
  type EffectiveScriptTransactionSlaStatus,
} from './scriptTransactionSlaModel'
import {
  actionTransactionMarker,
  actionTransactionName,
  buildDebugRailRenderRows,
  containerChildSteps,
  outlineContainerKind,
  debugSequenceKey,
  type DebugRailRenderRow,
  type ScriptActionPhase,
  type ScriptPhaseActionRow,
} from './scriptEditorWorkbench'

/** A script with more steps than this opens with its transactions collapsed. */
export const OUTLINE_COLLAPSE_STEP_THRESHOLD = 200

const PHASES: ScriptActionPhase[] = ['init', 'action', 'teardown']
const PHASE_LABELS: Record<ScriptActionPhase, string> = { init: 'Init', action: 'Actions', teardown: 'Teardown' }

/** A sub-transaction that measures exactly one step, folded into it. */
export interface OutlineMeasure {
  /** The marker's full name, e.g. "Login||ACTION$execute_getUser". */
  name: string
  start: ScriptPhaseActionRow
  end: ScriptPhaseActionRow
  slaBadge?: string
  slaStatus?: EffectiveScriptTransactionSlaStatus
}

export interface OutlineStep {
  kind: 'step'
  key: string
  row: ScriptPhaseActionRow
  label: string
  /** A shorter name to show when the label does not fit (an Aura step's method). */
  short?: string
  title: string
  badge: string
  measuredAs?: OutlineMeasure
  occurrence?: number
  slaBadge?: string
  slaStatus?: EffectiveScriptTransactionSlaStatus
}

export interface OutlineGroup {
  kind: 'transaction' | 'subtransaction'
  key: string
  /** The transaction's full name (a sub-transaction's includes its parent). */
  name: string
  label: string
  start?: ScriptPhaseActionRow
  end?: ScriptPhaseActionRow
  children: OutlineNode[]
  /** Steps inside at any depth, not counting markers. */
  stepCount: number
  occurrence?: number
  slaBadge?: string
  slaStatus?: EffectiveScriptTransactionSlaStatus
}

/** A marker drawn as its own row: "Show markers" is on, or it has no partner. */
export interface OutlineMarker {
  kind: 'marker'
  key: string
  row: ScriptPhaseActionRow
  role: 'start' | 'end'
  sub: boolean
  name: string
  label: string
}

export type OutlineNode = OutlineStep | OutlineGroup | OutlineMarker

export interface OutlinePhase {
  phase: ScriptActionPhase
  key: string
  label: string
  children: OutlineNode[]
  stepCount: number
}

export interface OutlineModel {
  phases: OutlinePhase[]
  /** Steps in the script, not counting markers. */
  stepCount: number
  /** For every action ("phase:index"), the key of the row that shows it. */
  rowKeyByAction: Map<string, string>
  /** For every row key, the keys of the groups (and phase) above it, outermost first. */
  ancestorsByKey: Map<string, string[]>
  /** Each folded step's sub-transaction, by the step's action key. */
  measureByAction: Map<string, OutlineMeasure>
  /** Every step, by its row key. */
  stepsByKey: Map<string, OutlineStep>
  /** Every transaction and sub-transaction, by its key. */
  groupsByKey: Map<string, OutlineGroup>
}

// --- Names -------------------------------------------------------------------

/** The sub-transaction's own name and its parent's, from "Parent||child". */
export function splitMeasureName(name: string): { parent: string; child: string } {
  const at = name.lastIndexOf('||')
  return at < 0 ? { parent: '', child: name } : { parent: name.slice(0, at), child: name.slice(at + 2) }
}

/** A sub-transaction's own name ("child" of "Parent||child"), or the whole name when that is empty. */
function ownName(name: string): string {
  return splitMeasureName(name).child || name
}

const SEPARATORS = '_-.|:/ '

/** The class part of an Aura descriptor head: "ui.force.x.RecordGvpController" → "RecordGvpController". */
function auraController(head: string): string {
  let name = head.replace(/\/+$/, '').replace(/^aura_/, '')
  name = name.slice(name.lastIndexOf('.') + 1)
  name = name.slice(name.lastIndexOf('/') + 1)
  // Imports name a framework action "aura_<Controller>_<Controller>": say it once.
  const half = (name.length - 1) / 2
  if (Number.isInteger(half) && name[half] === '_' && name.slice(0, half) === name.slice(half + 1)) name = name.slice(0, half)
  return name
}

const apexCallCache = new WeakMap<ScriptActionDefinition, Array<{ classname: string; method: string }>>()

/** The Apex calls an Aura request makes (ApexActionController execute), from its message. */
export function auraApexCalls(action: ScriptActionDefinition): Array<{ classname: string; method: string }> {
  const cached = apexCallCache.get(action)
  if (cached) return cached
  let calls: Array<{ classname: string; method: string }> = []
  const body = typeof action.body === 'string' ? action.body : ''
  if (body.includes('classname')) {
    let text = body
    try { text = decodeURIComponent(body.replace(/\+/g, ' ')) } catch { /* a body that is not URL-encoded is read as is */ }
    const classnames = [...text.matchAll(/"classname"\s*:\s*"([^"]+)"/g)].map(match => match[1])
    const methods = [...text.matchAll(/"method"\s*:\s*"([^"]+)"/g)].map(match => match[1])
    if (classnames.length === methods.length) calls = classnames.map((classname, index) => ({ classname, method: methods[index] }))
  }
  apexCallCache.set(action, calls)
  return calls
}

/** An Aura step name's class and method, when it names an Aura action. */
export function auraNameParts(name: string, action?: ScriptActionDefinition): { controller: string; method: string } | null {
  const at = name.indexOf('ACTION$')
  if (at < 0) return null
  let method = name.slice(at + 'ACTION$'.length)
  let controller = at > 0 ? auraController(name.slice(0, at)) : ''
  if (!controller && method.startsWith('execute_') && method.length > 'execute_'.length) {
    method = method.slice('execute_'.length)
    controller = (action && auraApexCalls(action).find(call => call.method === method)?.classname) || ''
  }
  return method ? { controller, method } : null
}

/**
 * A step name as an Apex or Aura developer reads it. Salesforce names an Apex
 * method Class.method (as in `@salesforce/apex/ContactController.getContactList`),
 * so "…FlexipageControllerV2/ACTION$getPage" reads "FlexipageControllerV2.getPage"
 * and an ApexActionController call "ACTION$execute_getUser" reads
 * "UserController.getUser" when the request names its class. Other names are
 * returned unchanged.
 */
export function readableStepName(name: string, action?: ScriptActionDefinition): string {
  const parts = auraNameParts(name, action)
  if (!parts) return name
  return parts.controller ? `${parts.controller}.${parts.method}` : parts.method
}

/** The name without a leading prefix it shares with its transaction ("T02_Login_aura_2" in T02_Login → "aura_2"). */
export function dropNamePrefix(name: string, prefix: string): string {
  if (!prefix || name.length <= prefix.length + 1 || !name.startsWith(prefix)) return name
  const rest = name.slice(prefix.length)
  if (!SEPARATORS.includes(rest[0])) return name
  const trimmed = rest.replace(/^[_\-.|:/ ]+/, '')
  return trimmed || name
}

/** The longest prefix, ending at a separator, that every name shares; '' when one name would be left empty. */
export function commonNamePrefix(names: string[]): string {
  if (names.length < 2) return ''
  let prefix = names[0]
  for (const name of names.slice(1)) {
    let length = 0
    while (length < prefix.length && length < name.length && prefix[length] === name[length]) length += 1
    prefix = prefix.slice(0, length)
  }
  // Cut back to the last separator so no word is split.
  let cut = prefix.length
  while (cut > 0 && !SEPARATORS.includes(prefix[cut - 1])) cut -= 1
  prefix = prefix.slice(0, cut)
  if (!prefix || names.some(name => name.length <= prefix.length)) return ''
  return prefix.replace(/[_\-.|:/ ]+$/, '')
}

/** The places a name may be cut: after a separator, at a camelCase hump, or between letters and digits. */
function nameBreaks(name: string): number[] {
  const breaks: number[] = []
  for (let index = 1; index < name.length; index += 1) {
    const before = name[index - 1]
    const here = name[index]
    if (SEPARATORS.includes(before) && !SEPARATORS.includes(here)) breaks.push(index)
    else if (/[a-z]/.test(before) && /[A-Z]/.test(here)) breaks.push(index)
    else if (/[A-Za-z]/.test(before) && /\d/.test(here)) breaks.push(index)
  }
  return breaks
}

/**
 * The name as it fits in `width`: whole; else `shorter` whole (an Aura step's
 * method without its class); else cut at the end on a word boundary with an
 * ellipsis, never inside an identifier. `measure` returns a string's width in
 * the same unit as `width`.
 */
export function fitOutlineName(name: string, width: number, measure: (text: string) => number, shorter?: string): string {
  if (!(width > 0) || measure(name) <= width) return name
  if (shorter && measure(shorter) <= width) return shorter
  const base = shorter || name
  const breaks = nameBreaks(base)
  for (let index = breaks.length - 1; index >= 0; index -= 1) {
    const head = base.slice(0, breaks[index]).replace(/[_\-.|:/ ]+$/, '')
    if (head && measure(`${head}…`) <= width) return `${head}…`
  }
  return '…'
}

function stepBadge(action: ScriptActionDefinition): string {
  const kind = outlineContainerKind(action)
  // Imported LoadRunner calls are all "source_*" types; the prefix says nothing here.
  return humanActionType((kind || action.method || action.type).replace(/^source_/i, ''))
}

// --- Building ------------------------------------------------------------------

interface OpenGroup {
  group: OutlineGroup
  /** A marker pair (closed by its end marker), or a run of tagged steps. */
  byMarkers: boolean
}

function buildPhase(rows: ScriptPhaseActionRow[], phase: ScriptActionPhase, showMarkers: boolean, occurrences: Map<string, number>): OutlinePhase {
  const root: OutlinePhase = { phase, key: `phase:${phase}`, label: PHASE_LABELS[phase], children: [], stepCount: 0 }
  const stack: OpenGroup[] = []
  const container = () => (stack.length ? stack[stack.length - 1].group.children : root.children)
  const nextKey = (kind: string, name: string) => {
    const id = `${phase}:${name}`
    const count = (occurrences.get(`${kind}:${id}`) || 0) + 1
    occurrences.set(`${kind}:${id}`, count)
    return `${kind}:${id}#${count}`
  }
  const closeTaggedRuns = () => {
    while (stack.length && !stack[stack.length - 1].byMarkers) stack.pop()
  }
  for (const row of rows) {
    const marker = actionTransactionMarker(row.action)
    const actionKey = debugSequenceKey(row.phase, row.actionIndex)
    if (marker) {
      closeTaggedRuns()
      const asRow = (): OutlineMarker => ({
        kind: 'marker', key: actionKey, row, role: marker.role, sub: Boolean(marker.sub), name: marker.name,
        label: marker.role === 'end' ? `End ${ownName(marker.name)}` : ownName(marker.name),
      })
      if (marker.role === 'start' && !(marker.sub && showMarkers)) {
        const group: OutlineGroup = { kind: marker.sub ? 'subtransaction' : 'transaction', key: nextKey(marker.sub ? 'sub' : 'transaction', marker.name), name: marker.name, label: marker.name, start: row, children: [], stepCount: 0 }
        container().push(group)
        stack.push({ group, byMarkers: true })
        continue
      }
      if (marker.role === 'end' && !(marker.sub && showMarkers)) {
        const kind = marker.sub ? 'subtransaction' : 'transaction'
        let at = -1
        for (let index = stack.length - 1; index >= 0; index -= 1) {
          if (stack[index].group.kind === kind && stack[index].group.name === marker.name) { at = index; break }
        }
        if (at >= 0) {
          stack[at].group.end = row
          // An end marker shows as a row only when markers are shown.
          if (showMarkers) stack[at].group.children.push(asRow())
          stack.length = at
          continue
        }
      }
      container().push(asRow())
      continue
    }
    // A run of steps tagged with one transaction (no markers) is a group too,
    // inside a marker transaction as well, unless the tag names a transaction
    // already open around it (an import tags each step with its own).
    const tag = actionTransactionName(row.action)
    const top = stack[stack.length - 1]
    if (top && !top.byMarkers && top.group.name !== tag) stack.pop()
    const taggedByEnclosing = stack.some(open => open.byMarkers && open.group.name.toLowerCase() === tag.toLowerCase())
    if (tag && !taggedByEnclosing && !(stack.length && !stack[stack.length - 1].byMarkers)) {
      const group: OutlineGroup = { kind: 'transaction', key: nextKey('transaction', tag), name: tag, label: tag, children: [], stepCount: 0 }
      container().push(group)
      stack.push({ group, byMarkers: false })
    }
    container().push({ kind: 'step', key: actionKey, row, label: '', title: '', badge: stepBadge(row.action) })
  }
  return root
}

/** Fold sub-transactions around one step, count steps, and name everything. */
function finishNodes(nodes: OutlineNode[], transactionName: string, measures: Map<string, OutlineMeasure>): OutlineNode[] {
  const out: OutlineNode[] = []
  for (const node of nodes) {
    if (node.kind !== 'subtransaction' && node.kind !== 'transaction') {
      out.push(node)
      continue
    }
    const inner = node.kind === 'transaction' ? node.name : transactionName
    node.children = finishNodes(node.children, inner, measures)
    node.stepCount = node.children.reduce((count, child) => count + (child.kind === 'step' ? 1 : child.kind === 'marker' ? 0 : child.stepCount), 0)
    const only = node.children.length === 1 ? node.children[0] : undefined
    if (node.kind === 'subtransaction' && node.start && node.end && only?.kind === 'step' && !only.measuredAs) {
      only.measuredAs = { name: node.name, start: node.start, end: node.end }
      measures.set(only.key, only.measuredAs)
      out.push(only)
      continue
    }
    out.push(node)
  }
  // Names: the readable form, without the enclosing transaction's prefix.
  for (const node of out) {
    if (node.kind === 'step') {
      const raw = node.row.action.name || `${node.row.phaseLabel} ${node.row.actionIndex + 1}`
      const measured = node.measuredAs ? ownName(node.measuredAs.name) : ''
      const parts = auraNameParts(measured || raw, node.row.action)
      node.label = dropNamePrefix(readableStepName(measured || raw, node.row.action), transactionName)
      if (parts?.controller) node.short = parts.method
      node.title = measured ? `${measured} — ${raw}` : raw
    } else if (node.kind === 'subtransaction') {
      node.label = dropNamePrefix(readableStepName(ownName(node.name), node.children.find((child): child is OutlineStep => child.kind === 'step')?.row.action), transactionName)
    } else if (node.kind === 'transaction') {
      node.label = dropNamePrefix(node.name, transactionName)
    }
  }
  // Nested transactions that share a prefix are told apart by the rest (the
  // script's top-level ones are compared across all phases, in buildOutlineModel).
  if (transactionName) {
    const transactions = out.filter((node): node is OutlineGroup => node.kind === 'transaction')
    const shared = commonNamePrefix(transactions.map(node => node.label))
    if (shared) for (const node of transactions) node.label = dropNamePrefix(node.label, shared)
  }
  // A name used more than once among its siblings gets an occurrence number.
  const counts = new Map<string, number>()
  for (const node of out) if (node.kind === 'step' || node.kind === 'subtransaction') counts.set(node.label, (counts.get(node.label) || 0) + 1)
  const seen = new Map<string, number>()
  for (const node of out) {
    if (node.kind !== 'step' && node.kind !== 'subtransaction') continue
    if ((counts.get(node.label) || 0) < 2) { delete node.occurrence; continue }
    const occurrence = (seen.get(node.label) || 0) + 1
    seen.set(node.label, occurrence)
    node.occurrence = occurrence
  }
  return out
}

function stepEmittingSlaName(action: ScriptActionDefinition): string {
  const kind = outlineContainerKind(action)
  if (kind !== 'http_sequence') return ''
  const meta = action.metadata as Record<string, unknown> | undefined
  const params = action.params as Record<string, unknown> | undefined
  const transparent = meta?.transparent_request_group === true && params?.execution_mode === 'concurrent'
  if (transparent) return ''
  if (params?.execution_mode === 'concurrent') {
    const requests = containerChildSteps(action, 'http_sequence')
    if (requests.length > 0 && requests.every(req => {
      const tag = (req.action.metadata as Record<string, unknown> | undefined)?.source_request_transaction
      return typeof tag === 'string' && Boolean(tag.trim())
    })) {
      return ''
    }
  }
  return (action.name || '').trim()
}

function attachSlaDisplay(
  target: { slaBadge?: string; slaStatus?: EffectiveScriptTransactionSlaStatus },
  slaConfig: TransactionSLAConfig | undefined,
  name: string,
) {
  if (!slaConfig || !name.trim()) return
  const resolved = resolveEffectiveScriptTransactionSla({ config: { transaction_sla: slaConfig } }, name)
  const badge = formatTransactionSlaBadge(resolved)
  if (badge) target.slaBadge = badge
  if (resolved.status !== 'none') target.slaStatus = resolved.status
}

function indexNodes(nodes: OutlineNode[], ancestors: string[], model: OutlineModel, slaConfig?: TransactionSLAConfig) {
  for (const node of nodes) {
    model.ancestorsByKey.set(node.key, ancestors)
    if (node.kind === 'step') {
      model.stepCount += 1
      model.rowKeyByAction.set(node.key, node.key)
      model.stepsByKey.set(node.key, node)
      if (node.measuredAs) {
        attachSlaDisplay(node.measuredAs, slaConfig, node.measuredAs.name)
        model.rowKeyByAction.set(debugSequenceKey(node.measuredAs.start.phase, node.measuredAs.start.actionIndex), node.key)
        model.rowKeyByAction.set(debugSequenceKey(node.measuredAs.end.phase, node.measuredAs.end.actionIndex), node.key)
      } else {
        const sequenceName = stepEmittingSlaName(node.row.action)
        if (sequenceName) attachSlaDisplay(node, slaConfig, sequenceName)
      }
    } else if (node.kind === 'marker') {
      model.rowKeyByAction.set(node.key, node.key)
    } else {
      model.groupsByKey.set(node.key, node)
      // Only marker groups emit a BusinessTransaction sample at runtime; grouped_tag runs do not.
      if (node.start) {
        attachSlaDisplay(node, slaConfig, node.name)
      }
      if (node.start) model.rowKeyByAction.set(debugSequenceKey(node.start.phase, node.start.actionIndex), node.key)
      if (node.end) model.rowKeyByAction.set(debugSequenceKey(node.end.phase, node.end.actionIndex), node.key)
      indexNodes(node.children, [...ancestors, node.key], model, slaConfig)
    }
  }
}

/** The outline of a script's rows (from buildScriptPhaseActionRows). */
export function buildOutlineModel(
  rows: ScriptPhaseActionRow[],
  options: { showMarkers?: boolean; transactionSla?: TransactionSLAConfig } = {},
): OutlineModel {
  const model: OutlineModel = { phases: [], stepCount: 0, rowKeyByAction: new Map(), ancestorsByKey: new Map(), measureByAction: new Map(), stepsByKey: new Map(), groupsByKey: new Map() }
  const occurrences = new Map<string, number>()
  for (const phase of PHASES) {
    const built = buildPhase(rows.filter(row => row.phase === phase), phase, Boolean(options.showMarkers), occurrences)
    built.children = finishNodes(built.children, '', model.measureByAction)
    model.phases.push(built)
  }
  // A script's transactions often share a long prefix ("iPadTest_LrgeBANs_…");
  // each is told apart by the rest, in every phase.
  const topTransactions = model.phases.flatMap(phase => phase.children.filter((node): node is OutlineGroup => node.kind === 'transaction'))
  const shared = commonNamePrefix(topTransactions.map(node => node.label))
  if (shared) for (const node of topTransactions) node.label = dropNamePrefix(node.label, shared)
  for (const phase of model.phases) {
    const before = model.stepCount
    indexNodes(phase.children, [phase.key], model, options.transactionSla)
    phase.stepCount = model.stepCount - before
  }
  return model
}

// --- Visible rows ------------------------------------------------------------------

export interface OutlineRow {
  key: string
  /** aria-level: a phase is 1. */
  level: number
  kind: 'phase' | 'transaction' | 'subtransaction' | 'step' | 'marker' | 'nested'
  label: string
  /** A shorter name to show when the label does not fit. */
  short?: string
  occurrence?: number
  title: string
  /** The method or type ("POST"), or a group's step count. */
  badge: string
  slaBadge?: string
  slaStatus?: EffectiveScriptTransactionSlaStatus
  expandable: boolean
  expanded: boolean
  parentKey: string | null
  /** What selecting the row selects; a group selects its start marker. */
  select?: DebugRailRenderRow
  /** The rows inside a group (for its problem and breakpoint flags). */
  rows: ScriptPhaseActionRow[]
  measuredAs?: OutlineMeasure
  /** Debug only: an open sequence's "All requests" row, with how many requests it covers. */
  allRequests?: number
  posInSet: number
  setSize: number
}

export interface OutlineViewState {
  isExpanded: (key: string) => boolean
  /** Containers (sequences, control flow) the reader opened, as buildDebugRailRenderRows keys them. */
  expandedContainers: Set<string>
  query: string
  /** Debug: an open sequence starts with an "All requests" row, for a breakpoint on every request. */
  allRequestsRows?: boolean
  /** Show only HTTP request steps, sequences, and containers/groups that wrap them. */
  httpRequestsOnly?: boolean
}

const HTTP_METHODS = new Set(['GET', 'POST', 'PUT', 'DELETE', 'PATCH', 'HEAD', 'OPTIONS'])
const HTTP_ACTION_TYPES = new Set([
  'request',
  'http',
  'http_request',
  'http_sequence',
  'web_url',
  'web_submit_data',
  'web_submit_form',
  'web_custom_request',
  'source_web_url',
  'source_web_submit_data',
  'source_web_submit_form',
  'source_web_custom_request',
])

/** Whether an action is an HTTP request step, an HTTP sequence, or a container wrapping at least one HTTP step. */
export function isHttpOutlineAction(action: ScriptActionDefinition): boolean {
  if (!action) return false
  const rawType = (action.type || '').trim()
  const lowerType = rawType.toLowerCase()
  const kind = outlineContainerKind(action)
  if (kind) {
    return kind === 'http_sequence' || lowerType === 'http_sequence' || containerChildSteps(action, kind).some(child => isHttpOutlineAction(child.action))
  }
  if (lowerType === 'group' || lowerType === 'parallel') {
    const rawSteps = (action as unknown as { steps?: ScriptActionDefinition[] }).steps
    const steps = action.control?.steps || (Array.isArray(rawSteps) ? rawSteps : [])
    const branches = (action.control?.branches || []).flatMap(branch => branch.steps || [])
    return [...steps, ...branches].some(child => isHttpOutlineAction(child))
  }
  if (HTTP_ACTION_TYPES.has(lowerType) || HTTP_METHODS.has(rawType.toUpperCase())) return true
  if (action.method && HTTP_METHODS.has(action.method.trim().toUpperCase())) return true
  if (action.target && /^https?:\/\//i.test(action.target.trim())) return true
  return false
}

function nodeHasHttp(node: OutlineNode): boolean {
  if (node.kind === 'step') return isHttpOutlineAction(node.row.action)
  if (node.kind === 'marker') return false
  return node.children.some(nodeHasHttp)
}

function nestedItemAction(item: DebugRailRenderRow): ScriptActionDefinition | null {
  const direct = (item as { action?: ScriptActionDefinition }).action
  if (direct) return direct
  if (item.kind === 'leaf') return item.childAction
  if (item.kind === 'action') return item.row.action
  let current: ScriptActionDefinition | undefined = item.row.action
  for (const segment of item.stepPath) {
    if (!current) return null
    const kind = outlineContainerKind(current)
    if (!kind) return null
    current = containerChildSteps(current, kind).find(step => step.segment === segment)?.action
  }
  return current ?? null
}

function rowItem(row: ScriptPhaseActionRow): DebugRailRenderRow {
  return { kind: 'action', key: debugSequenceKey(row.phase, row.actionIndex), depth: 0, row }
}

/** The phase rows a node covers: a group's markers and every step inside it, a folded step's markers. */
export function outlineNodeRows(node: OutlineNode): ScriptPhaseActionRow[] {
  if (node.kind === 'step') return node.measuredAs ? [node.measuredAs.start, node.row, node.measuredAs.end] : [node.row]
  if (node.kind === 'marker') return [node.row]
  return [...(node.start ? [node.start] : []), ...node.children.flatMap(outlineNodeRows), ...(node.end ? [node.end] : [])]
}

/** Whether a request or step inside a sequence or block (at any depth) matches the search. */
function blockHasMatch(action: ScriptActionDefinition, needle: string, httpOnly = false): boolean {
  const kind = outlineContainerKind(action)
  return Boolean(kind) && containerChildSteps(action, kind).some(({ action: child }) => {
    if (httpOnly && !isHttpOutlineAction(child)) return false
    return [child.name, child.type, child.target].some(value => Boolean(value && value.toLowerCase().includes(needle))) || blockHasMatch(child, needle, httpOnly)
  })
}

/** The open blocks plus every block inside a step's own, so a match deep inside shows. */
function openingEveryBlock(row: ScriptPhaseActionRow, open: Set<string>): Set<string> {
  const keys = new Set(open)
  for (let size = -1; size !== keys.size;) {
    size = keys.size
    for (const item of buildDebugRailRenderRows([row], keys)) if (item.kind === 'container') keys.add(item.key)
  }
  return keys
}

/** Every container key (sequences and control-flow blocks, including nested ones) in the outline. */
export function outlineContainerKeys(model: OutlineModel): Set<string> {
  const keys = new Set<string>()
  for (const step of model.stepsByKey.values()) {
    if (!outlineContainerKind(step.row.action)) continue
    for (const key of openingEveryBlock(step.row, new Set())) keys.add(key)
  }
  return keys
}

function nodeMatches(node: OutlineNode | OutlinePhase, needle: string, httpOnly = false): boolean {
  const has = (value?: string) => Boolean(value && value.toLowerCase().includes(needle))
  if ('phase' in node) return has(node.label)
  if (node.kind === 'step') {
    const action = node.row.action
    return has(node.label) || has(node.title) || has(action.name) || has(action.type) || has(action.target) || has(node.measuredAs?.name) || blockHasMatch(action, needle, httpOnly)
  }
  if (node.kind === 'marker') return has(node.label) || has(node.name)
  return has(node.label) || has(node.name)
}

function nodeHasMatch(node: OutlineNode, needle: string, httpOnly = false): boolean {
  if (httpOnly && !nodeHasHttp(node)) return false
  return nodeMatches(node, needle, httpOnly) || ((node.kind === 'transaction' || node.kind === 'subtransaction') && node.children.some(child => nodeHasMatch(child, needle, httpOnly)))
}

/**
 * The rows the outline draws, in order. A search keeps each match's groups
 * open and visible, and opens a sequence or block whose requests or steps
 * match; a group whose own name matches shows as it is.
 */
export function visibleOutlineRows(model: OutlineModel, view: OutlineViewState): OutlineRow[] {
  const needle = view.query.trim().toLowerCase()
  const httpOnly = Boolean(view.httpRequestsOnly)
  const out: OutlineRow[] = []
  const walk = (nodes: OutlineNode[], level: number, parentKey: string, filtered: boolean) => {
    for (const node of nodes) {
      if (httpOnly && !nodeHasHttp(node)) continue
      const matches = !filtered || nodeMatches(node, needle, httpOnly)
      if (filtered && !matches && !nodeHasMatch(node, needle, httpOnly)) continue
      if (node.kind === 'step') {
        const container = outlineContainerKind(node.row.action)
        const searchOpens = filtered && blockHasMatch(node.row.action, needle, httpOnly)
        const expanded = Boolean(container) && (searchOpens || view.expandedContainers.has(node.key))
        out.push({
          key: node.key, level, kind: 'step', label: node.label, short: node.short, occurrence: node.occurrence, title: node.title, badge: node.badge,
          slaBadge: node.slaBadge ?? node.measuredAs?.slaBadge, slaStatus: node.slaStatus ?? node.measuredAs?.slaStatus,
          expandable: Boolean(container), expanded, parentKey, select: rowItem(node.row), rows: outlineNodeRows(node), measuredAs: node.measuredAs, posInSet: 0, setSize: 0,
        })
        if (expanded) {
          const [head, ...nested] = buildDebugRailRenderRows([node.row], searchOpens ? openingEveryBlock(node.row, view.expandedContainers) : view.expandedContainers)
          if (view.allRequestsRows && head?.kind === 'container' && head.containerType === 'http_sequence' && head.leafCount > 0) {
            out.push({
              key: `${node.key}|all-requests`, level: level + 1, kind: 'nested', label: 'All requests', title: 'All requests',
              badge: `${head.leafCount} request${head.leafCount === 1 ? '' : 's'}`, expandable: false, expanded: false, parentKey: node.key,
              select: rowItem(node.row), rows: [node.row], allRequests: head.leafCount, posInSet: 0, setSize: 0,
            })
          }
          const parents: string[] = [node.key]
          for (const item of nested) {
            if (httpOnly) {
              const itemAction = nestedItemAction(item)
              if (!itemAction || !isHttpOutlineAction(itemAction)) continue
            }
            parents.length = item.depth
            const nestedParent = parents[item.depth - 1] || node.key
            out.push({
              key: item.key, level: level + item.depth, kind: 'nested',
              label: item.kind === 'leaf' || item.kind === 'container' ? item.name : '',
              title: item.kind === 'leaf' || item.kind === 'container' ? item.name : '',
              badge: item.kind === 'leaf' ? humanActionType(item.method) : item.kind === 'container' ? humanActionType(item.containerType) : '',
              expandable: item.kind === 'container', expanded: item.kind === 'container' && item.expanded, parentKey: nestedParent,
              select: item, rows: [node.row], posInSet: 0, setSize: 0,
            })
            parents[item.depth] = item.key
          }
        }
        continue
      }
      if (node.kind === 'marker') {
        out.push({
          key: node.key, level, kind: 'marker', label: node.label, title: node.name,
          badge: node.role === 'start' ? (node.sub ? 'Sub-transaction' : 'Transaction') : '',
          expandable: false, expanded: false, parentKey, select: rowItem(node.row), rows: [node.row], posInSet: 0, setSize: 0,
        })
        continue
      }
      // A search opens every group on the way to a match.
      const forced = filtered && !matches
      const expanded = forced || view.isExpanded(node.key)
      out.push({
        key: node.key, level, kind: node.kind, label: node.label, occurrence: node.occurrence, title: node.name,
        badge: `${node.stepCount} step${node.stepCount === 1 ? '' : 's'}`,
        slaBadge: node.slaBadge, slaStatus: node.slaStatus,
        expandable: node.children.length > 0, expanded: expanded && node.children.length > 0, parentKey,
        select: node.start ? rowItem(node.start) : undefined, rows: outlineNodeRows(node), posInSet: 0, setSize: 0,
      })
      if (expanded) walk(node.children, level + 1, node.key, forced)
    }
  }
  for (const phase of model.phases) {
    // An empty Init or Teardown takes no room; Actions always shows unless filtered out.
    if (!phase.children.length && phase.phase !== 'action') continue
    if (httpOnly && !phase.children.some(nodeHasHttp)) continue
    const phaseMatches = !needle || nodeMatches(phase, needle, httpOnly)
    const childMatch = needle && phase.children.some(child => nodeHasMatch(child, needle, httpOnly))
    if (needle && !phaseMatches && !childMatch) continue
    const expanded = (needle && !phaseMatches) || view.isExpanded(phase.key)
    out.push({
      key: phase.key, level: 1, kind: 'phase', label: phase.label, title: phase.label,
      badge: `${phase.stepCount} step${phase.stepCount === 1 ? '' : 's'}`,
      expandable: phase.children.length > 0, expanded: Boolean(expanded) && phase.children.length > 0, parentKey: null,
      rows: [], posInSet: 0, setSize: 0,
    })
    if (expanded) walk(phase.children, 2, phase.key, Boolean(needle) && !phaseMatches)
  }
  // Position among visible siblings, for assistive technology.
  const siblings = new Map<string | null, OutlineRow[]>()
  for (const row of out) {
    const list = siblings.get(row.parentKey) || []
    list.push(row)
    siblings.set(row.parentKey, list)
  }
  for (const list of siblings.values()) list.forEach((row, index) => { row.posInSet = index + 1; row.setSize = list.length })
  return out
}

/**
 * The key `group` (of an earlier model) has in `model`, found by its first row,
 * which a rename does not move: its start marker, or a tagged run's first step
 * (whose innermost enclosing group is the run). Null when no group is there.
 */
export function outlineGroupKeyAfterEdit(model: OutlineModel, group: OutlineGroup): string | null {
  const first = group.start ?? outlineNodeRows(group)[0]
  if (!first) return null
  const key = model.rowKeyByAction.get(debugSequenceKey(first.phase, first.actionIndex))
  if (!key) return null
  if (model.groupsByKey.has(key)) return key
  const ancestors = model.ancestorsByKey.get(key) || []
  const innermost = ancestors[ancestors.length - 1]
  return innermost && model.groupsByKey.has(innermost) ? innermost : null
}

/**
 * Where the groups `keys` of `before` are in `after`, the outline of the same
 * script after an edit. Group keys hold a name and an occurrence number, so a
 * key can change (a rename) or come to name another group (one named alike was
 * removed). A group is followed by the step it starts with, when the edit kept
 * that step as it was; else a key still in use stays; else (a renamed group,
 * whose start marker changed) by the position of its first row, when that
 * leads to a key that is new.
 */
export function carryGroupKeys(before: OutlineModel, after: OutlineModel, keys: Iterable<string>): string[] {
  const firstAction = (group: OutlineGroup) => (group.start ?? outlineNodeRows(group)[0])?.action
  const afterByAction = new Map<object, string>()
  for (const [key, group] of after.groupsByKey) {
    const action = firstAction(group)
    if (action && !afterByAction.has(action)) afterByAction.set(action, key)
  }
  const followed = new Map<string, string>()
  for (const [key, group] of before.groupsByKey) {
    const action = firstAction(group)
    const next = action ? afterByAction.get(action) : undefined
    if (next) followed.set(key, next)
  }
  const claimed = new Set(followed.values())
  const out = new Set<string>()
  for (const key of keys) {
    const followedTo = followed.get(key)
    if (followedTo) { out.add(followedTo); continue }
    if (after.groupsByKey.has(key) && !claimed.has(key)) { out.add(key); continue }
    const group = before.groupsByKey.get(key)
    const renamed = group ? outlineGroupKeyAfterEdit(after, group) : null
    if (renamed && !claimed.has(renamed) && !before.groupsByKey.has(renamed)) out.add(renamed)
  }
  return [...out]
}

/** Rows that can join the outline's multi-selection: not a phase, not Debug's "All requests". */
export function outlineRowSelectable(row: OutlineRow): boolean {
  return row.kind !== 'phase' && !row.allRequests
}

/** The groups that start collapsed: all of them in a long script, none otherwise. */
export function outlineStartsCollapsed(model: OutlineModel): boolean {
  return model.stepCount > OUTLINE_COLLAPSE_STEP_THRESHOLD
}

// --- Editing markers ---------------------------------------------------------------

/** A transaction marker renamed from `from` to `to`, everywhere an import wrote the name. */
export function renameTransactionMarker(action: ScriptActionDefinition, from: string, to: string): ScriptActionDefinition {
  const params: Record<string, unknown> = { ...((action.params as Record<string, unknown> | undefined) || {}) }
  if (Array.isArray(params.args) && params.args[0] === from) params.args = [to, ...params.args.slice(1)]
  if (Array.isArray(params.call_args)) {
    const [first, ...rest] = params.call_args as unknown[]
    if (first && typeof first === 'object' && (first as Record<string, unknown>).value === from) {
      params.call_args = [{ ...(first as Record<string, unknown>), value: to, raw: JSON.stringify(to) }, ...rest]
    }
  }
  const name = action.name && action.name.includes(from) ? action.name.split(from).join(to) : action.name
  return { ...action, name, params } as ScriptActionDefinition
}
