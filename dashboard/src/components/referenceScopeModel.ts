// What a step can reference, and what it references that nothing defines. One
// scanner serves the reference picker, the unresolved-reference warnings, the
// "This step produces" panel and (later) the data panel. It follows the
// engine's template roots (pkg/engine/vuser_resolve.go): var, param, data,
// env, secret, file, run, fn and fake.
import type { ScriptActionDefinition, ScriptDataSource, ScriptDefinition } from '../types/scripts'
import type { SecretBoundValue } from '../types/secrets'
import { dataSourceColumns } from './inlineDataCodec'

type Action = ScriptActionDefinition
type Json = Record<string, unknown>
export type ReferencePhase = 'init' | 'action' | 'teardown'

export type ReferenceGroup = 'parameters' | 'data' | 'steps' | 'environment' | 'secrets' | 'functions'

export const REFERENCE_GROUP_LABELS: Record<ReferenceGroup, string> = {
  parameters: 'Parameters',
  data: 'Data',
  steps: 'Earlier steps',
  environment: 'Environment and run',
  secrets: 'Secrets',
  functions: 'Functions',
}

/** Where a step sits: its phase, top-level index and nested path ("then[0]", "branches[1].steps[0]"). */
export interface StepPosition {
  phase: ReferencePhase
  actionIndex: number
  stepPath?: string[]
}

export interface ReferenceItem {
  group: ReferenceGroup
  /** The expression inside the braces: "param.user", "var.row.record_id". */
  expression: string
  /** What it is, in a few words. */
  detail: string
  /** Set only on some paths to here (inside an if, a switch case or a loop). */
  mayBeUnset?: boolean
  /** The step that sets it (earlier steps only). */
  source?: StepPosition & { name: string }
}

export interface ReferenceScope {
  items: ReferenceItem[]
  byExpression: Map<string, ReferenceItem>
  /** Variables set only by later steps, for "is set only by a later step". */
  laterVariables: Map<string, StepPosition & { name: string }>
  parameterNames: Set<string>
  dataSources: Map<string, string[]>
  /** Row prefixes bound by the for_each loops around the step: prefix -> the looped source and its known columns (empty = unknown). */
  rowPrefixes: Map<string, { source: string; columns: string[] }>
  /**
   * The bound value names of each stored secret, by canonical secret name,
   * when a secret catalog was given; a {{secret.NAME:field}} the secret lacks
   * is then unresolved.
   */
  secretBoundValues?: Map<string, Set<string>>
}

/** A stored secret the picker can offer, with its plain bound values. */
export interface SecretCatalogEntry {
  name: string
  boundValues?: SecretBoundValue[]
}

/** A secret name as the controller compares it (upper case, `.`/`-` as `_`). */
function canonicalSecretName(name: string): string {
  return name.trim().toUpperCase().replace(/[.-]/g, '_')
}

const TEMPLATE = /\{\{\s*([^{}]+?)\s*\}\}/g

export interface TemplateToken {
  /** The whole token, braces included. */
  text: string
  expression: string
  root: string
  from: number
  to: number
}

/** The `{{...}}` references in a text, in order. */
export function templateTokens(text: string): TemplateToken[] {
  const tokens: TemplateToken[] = []
  for (const match of text.matchAll(TEMPLATE)) {
    const expression = match[1].trim()
    const dot = expression.indexOf('.')
    tokens.push({ text: match[0], expression, root: dot < 0 ? expression : expression.slice(0, dot), from: match.index!, to: match.index! + match[0].length })
  }
  return tokens
}

export const BUILTIN_FUNCTIONS: Array<{ expression: string; detail: string }> = [
  { expression: 'fn.uuid', detail: 'A random UUID, new each use' },
  { expression: 'fn.timestamp.iso8601', detail: 'The current time, ISO 8601' },
  { expression: 'fn.timestamp.unix', detail: 'The current time, Unix seconds' },
  { expression: 'fn.timestamp.unix_ms', detail: 'The current time, Unix milliseconds' },
  { expression: 'fn.random(1,100)', detail: 'A random whole number between two bounds' },
  { expression: 'fn.random_string(8)', detail: 'A random string of the given length' },
  { expression: 'fake.email', detail: 'A made-up email address' },
  { expression: 'fake.uuid', detail: 'A made-up UUID' },
]

/** A step's position in execution order: a segment per level (the branch list and the index in it). */
export interface Segment { branch: string; index: number; conditional: boolean; lane: boolean }

function isRecord(value: unknown): value is Json {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function phaseActions(script: ScriptDefinition, phase: ReferencePhase): Action[] {
  return (phase === 'init' ? script.init : phase === 'teardown' ? script.teardown : script.actions) || []
}

/** A control step's child lists, with the step-path segment each child gets. */
function childLists(action: Action): Array<{ branch: string; steps: Action[]; segment: (index: number) => string; conditional: boolean; lane: boolean }> {
  const control = action.control as Json | undefined
  if (!control) return []
  const type = (action.type || '').trim().toLowerCase()
  const lists: Array<{ branch: string; steps: Action[]; segment: (index: number) => string; conditional: boolean; lane: boolean }> = []
  const steps = (value: unknown) => Array.isArray(value) ? value as Action[] : []
  if (type === 'control_if') {
    lists.push({ branch: 'then', steps: steps(control.steps), segment: index => `then[${index}]`, conditional: true, lane: false })
    lists.push({ branch: 'else', steps: steps(control.else), segment: index => `else[${index}]`, conditional: true, lane: false })
  } else if (type === 'control_loop') {
    lists.push({ branch: 'loop', steps: steps(control.steps), segment: index => `loop[${index}]`, conditional: true, lane: false })
  } else if (type === 'ws_on_message') {
    lists.push({ branch: 'then', steps: steps(control.steps), segment: index => `then[${index}]`, conditional: true, lane: false })
  } else if (type === 'control_switch') {
    steps(control.cases).forEach((item, caseIndex) => lists.push({ branch: `case[${caseIndex}]`, steps: steps((item as unknown as Json).steps), segment: index => `case[${caseIndex}][${index}]`, conditional: true, lane: false }))
    lists.push({ branch: 'default', steps: steps(control.default), segment: index => `default[${index}]`, conditional: true, lane: false })
  } else if (type === 'control_parallel') {
    steps(control.branches).forEach((item, branchIndex) => lists.push({ branch: `branches[${branchIndex}]`, steps: steps((item as unknown as Json).steps), segment: index => `branches[${branchIndex}].steps[${index}]`, conditional: false, lane: true }))
  } else if (type === 'http_async_start') {
    steps(control.branches).forEach((item, branchIndex) => lists.push({ branch: `branches[${branchIndex}]`, steps: steps((item as unknown as Json).steps), segment: index => `branches[${branchIndex}].steps[${index}]`, conditional: true, lane: false }))
  }
  return lists
}

export interface PlacedStep { action: Action; position: StepPosition; segments: Segment[] }

/** Every step of a script in execution order, with its position. */
export function placeSteps(script: ScriptDefinition): PlacedStep[] {
  const placed: PlacedStep[] = []
  const visit = (action: Action, position: StepPosition, segments: Segment[]) => {
    placed.push({ action, position, segments })
    for (const list of childLists(action)) {
      list.steps.forEach((child, index) => visit(child, { ...position, stepPath: [...(position.stepPath || []), list.segment(index)] }, [...segments, { branch: `${segments.length}:${list.branch}`, index, conditional: list.conditional, lane: list.lane }]))
    }
  }
  const phases: ReferencePhase[] = ['init', 'action', 'teardown']
  phases.forEach((phase, phaseIndex) => phaseActions(script, phase).forEach((action, index) => visit(action, { phase, actionIndex: index }, [{ branch: `phase`, index: phaseIndex * 1_000_000 + index, conditional: false, lane: false }])))
  return placed
}

/**
 * Whether a producer runs before a step, and whether always: 'before' or
 * 'maybe' (only on some paths), or null when it does not come first (later,
 * the step itself or inside it, or another branch of the same if, switch or
 * parallel block).
 */
function precedes(producer: Segment[], step: Segment[]): 'before' | 'maybe' | null {
  let depth = 0
  while (depth < producer.length && depth < step.length && producer[depth].branch === step[depth].branch && producer[depth].index === step[depth].index) depth += 1
  if (depth === producer.length) return null // the step itself, or a block that contains it
  if (depth === step.length) return null // inside the step
  if (producer[depth].branch !== step[depth].branch) return null // another branch or lane of one block
  if (producer[depth].index > step[depth].index) return null
  // Inside an earlier sibling: conditional nesting below this level makes it optional.
  return producer.slice(depth + 1).some(segment => segment.conditional) ? 'maybe' : 'before'
}

/** Where a new step goes: at the end of a phase, or before, after or inside an existing step. */
export interface InsertionPoint { phase: ReferencePhase; position: 'end' | 'before' | 'after' | 'inside'; anchor?: StepPosition; insideSlot?: string }

const samePosition = (left: StepPosition, right: StepPosition) => left.phase === right.phase && left.actionIndex === right.actionIndex && (left.stepPath || []).join('/') === (right.stepPath || []).join('/')

/**
 * The steps that run before a step put at `point`, in execution order, on
 * its path only: another branch of an if, a switch or a parallel block is
 * left out, and one that runs only on some paths counts.
 */
export function stepsBefore(script: ScriptDefinition, point: InsertionPoint): PlacedStep[] {
  const placed = placeSteps(script)
  const find = (position: StepPosition) => placed.find(item => samePosition(item.position, position))
  // A part that is not a step of its own (a sequence's request) stands for the step it is in.
  const anchor = point.position === 'end' || !point.anchor ? undefined : find(point.anchor) || find({ phase: point.anchor.phase, actionIndex: point.anchor.actionIndex })
  // Where the new step lands, as placeSteps would number it.
  let at: Segment[]
  if (!anchor) {
    const phases: ReferencePhase[] = ['init', 'action', 'teardown']
    at = [{ branch: 'phase', index: phases.indexOf(point.phase) * 1_000_000 + 999_999, conditional: false, lane: false }]
  } else if (point.position === 'inside') {
    // Inside a container slot (defaulting to the container's primary slot): after that slot's last step.
    const anchorType = (anchor.action.type || '').trim().toLowerCase()
    const defaultSlot = anchorType === 'http_sequence'
      ? 'requests'
      : anchorType === 'control_loop'
        ? 'loop'
        : anchorType === 'control_switch'
          ? ((anchor.action.control?.cases?.length || 0) > 0 ? 'case[0]' : 'default')
          : anchorType === 'control_parallel'
            ? 'branches[0]'
            : anchorType === 'http_async_start'
              ? 'on_response'
              : 'then'
    const rawSlot = point.insideSlot || defaultSlot
    let branch = rawSlot.replace(/\.steps$/, '')
    if (anchorType === 'http_async_start' && ['on_request', 'on_response', 'on_body_chunk'].includes(rawSlot)) {
      const branches = anchor.action.control?.branches || []
      const branchIdx = branches.findIndex(item => (item.name || '').trim() === rawSlot)
      branch = `branches[${branchIdx >= 0 ? branchIdx : branches.length}]`
    }
    const lane = anchorType === 'control_parallel'
    at = [...anchor.segments, { branch: `${anchor.segments.length}:${branch}`, index: Number.MAX_SAFE_INTEGER, conditional: !lane, lane }]
  } else {
    const last = anchor.segments[anchor.segments.length - 1]
    at = [...anchor.segments.slice(0, -1), { ...last, index: last.index + (point.position === 'after' ? 0.5 : -0.5) }]
  }
  return placed.filter(item => precedes(item.segments, at) !== null)
}

/**
 * The steps that run after the step at `position`, on a path through it
 * (another branch or lane is left out; the step's own inner steps too).
 */
export function stepsAfter(script: ScriptDefinition, position: StepPosition): PlacedStep[] {
  const placed = placeSteps(script)
  const anchor = placed.find(item => samePosition(item.position, position)) || placed.find(item => samePosition(item.position, { phase: position.phase, actionIndex: position.actionIndex }))
  return anchor ? placed.filter(item => precedes(anchor.segments, item.segments) !== null) : []
}

export interface StepOutput { expression: string; detail: string; kind?: 'record_id' | 'record_version' | 'lease' }

// Per step object: an edit replaces only the step it changes, so typing in
// one step rescans only that step.
const outputCache = new WeakMap<Action, StepOutput[]>()
const textCache = new WeakMap<Action, string>()

/** The variables a step sets, by expression, with what each is. */
export function stepOutputs(action: Action): StepOutput[] {
  const cached = outputCache.get(action)
  if (cached) return cached
  const outputs = computeStepOutputs(action)
  outputCache.set(action, outputs)
  return outputs
}

function computeStepOutputs(action: Action): StepOutput[] {
  const outputs: StepOutput[] = []
  const actionType = (action.type || '').trim().toLowerCase()
  const params = isRecord(action.params) ? action.params : {}
  // A sequence's requests (or an async conversation's request) save values too.
  const requests = actionType === 'http_sequence' && Array.isArray(params.requests)
    ? params.requests.filter(isRecord)
    : actionType === 'http_async_start' && isRecord(params.request)
      ? [params.request]
      : []
  for (const owner of [action as unknown as Json, ...requests]) {
    for (const extractor of Array.isArray(owner.extractors) ? owner.extractors.filter(isRecord) : []) {
      const name = typeof extractor.name === 'string' ? extractor.name.trim() : ''
      if (name && !outputs.some(output => output.expression === `var.${name}`)) outputs.push({ expression: `var.${name}`, detail: `Saved by ${owner === (action as unknown as Json) ? 'its' : 'a request’s'} ${typeof extractor.type === 'string' ? extractor.type : 'extractor'} extractor` })
    }
  }
  const saved = (key: string) => typeof params[key] === 'string' && (params[key] as string).trim() ? (params[key] as string).trim() : ''
  if (actionType === 'http_oauth2_token') outputs.push({ expression: `var.${saved('save_as') || 'access_token'}`, detail: 'The access token' })
  if (['source_json', 'source_parameter', 'source_xml'].includes(actionType) && saved('save_param')) outputs.push({ expression: `var.${saved('save_param')}`, detail: 'Saved by the source call' })
  const prefix = saved('result_prefix')
  if (prefix && actionType === 'live_table') {
    for (const [field, detail] of [['status', 'The operation’s status'], ['revision', 'The table revision'], ['record_id', 'The row’s record ID'], ['record_version', 'The row’s version']] as const) {
      outputs.push({ expression: `var.${prefix}.${field}`, detail, ...(field === 'record_id' || field === 'record_version' ? { kind: field } : {}) })
    }
    const columns = new Set<string>()
    if (Array.isArray(params.columns)) for (const column of params.columns) if (typeof column === 'string') columns.add(column)
    for (const key of ['values', 'expected']) if (isRecord(params[key])) for (const column of Object.keys(params[key] as Json)) columns.add(column)
    for (const column of columns) outputs.push({ expression: `var.${prefix}.values.${column}`, detail: `The row’s ${column}` })
  } else if (prefix && actionType === 'native_javascript') {
    outputs.push({ expression: `var.${prefix}`, detail: 'Fields the script returns appear under this name' })
  }
  return outputs
}

function envKeys(script: ScriptDefinition): string[] {
  const config = (script.config || {}) as unknown as Json
  const keys = new Set<string>()
  for (const source of [config.environment, config.variables, config.env]) {
    if (isRecord(source)) Object.keys(source).forEach(key => keys.add(key))
  }
  return [...keys].sort()
}

const secretCache = new WeakMap<Action, string[]>()

/** The secret names a step references, cached per step object. */
function stepSecretNames(action: Action): string[] {
  const cached = secretCache.get(action)
  if (cached) return cached
  const names = templateTokens(stepTemplateText(action)).filter(token => token.root === 'secret').map(token => token.expression.slice('secret.'.length))
  secretCache.set(action, names)
  return names
}

/** Every `{{...}}` in a step's executable values (not imported evidence in metadata). */
export function stepTemplateText(action: Action): string {
  const cached = textCache.get(action)
  if (cached !== undefined) return cached
  // A block's own fields only: its steps are scanned as steps.
  const text = JSON.stringify({ target: action.target, selector: action.selector, value: action.value, headers: action.headers, header_list: action.header_list, body: action.body, params: action.params, auth: action.auth, assertions: action.assertions, extractors: action.extractors, condition: (action.control as Json | undefined)?.condition })
  textCache.set(action, text)
  return text
}

/** What a read of a linked dataset's data pool gives steps, by lower-cased dataset name (useLinkedDataPools). */
export type LinkedColumns = Record<string, {
  columns: string[]
  poolName: string
  /** Columns no active row fills (run_columns empty_columns). */
  emptyColumns?: string[]
  /** The read reached every stored row, so emptyColumns is certain. */
  complete?: boolean
}>

/**
 * The columns steps can read from a script dataset: for a link whose data
 * pool was read, the data pool's columns now; otherwise the dataset's own
 * (for a link, its saved column list).
 */
export function referenceColumns(source: Partial<ScriptDataSource>, linkedColumns?: LinkedColumns): { columns: string[]; linked: boolean; poolName: string } {
  const linked = (source.type || '').trim().toLowerCase() === 'data_pool' ? linkedColumns?.[(source.name || '').trim().toLowerCase()] : undefined
  return {
    columns: (linked?.columns || dataSourceColumns(source as ScriptDataSource)).filter(Boolean),
    linked: Boolean(linked),
    poolName: linked?.poolName || source.pool_name || '',
  }
}

/**
 * What the step at `position` can reference: parameters, data columns, what
 * earlier steps set (an optional value set on some paths only says so),
 * environment and run values, secret names and built-in functions.
 */
export function buildReferenceScope(script: ScriptDefinition, position: StepPosition, options: {
  secretNames?: string[]
  /** Stored secrets (project and application) with their bound values. */
  secretCatalog?: SecretCatalogEntry[]
  dataAliases?: Record<string, string[]>
  unboundAliases?: ReadonlySet<string>
  /**
   * The columns a linked dataset's data pool has now, by lower-cased dataset
   * name (useLinkedDataPools). A link left out uses its saved column list.
   */
  linkedColumns?: LinkedColumns
} = {}): ReferenceScope {
  const items: ReferenceItem[] = []
  const parameterNames = new Set((script.parameters || []).map(parameter => parameter.name).filter((name): name is string => Boolean(name)))
  for (const parameter of script.parameters || []) {
    if (!parameter.name) continue
    const sample = parameter.values?.[0]
    items.push({ group: 'parameters', expression: `param.${parameter.name}`, detail: `${parameter.type || 'list'} parameter${sample !== undefined && sample !== '' ? ` · e.g. ${String(sample).slice(0, 40)}` : ''}` })
  }
  const dataSources = new Map<string, string[]>()
  for (const source of script.data_sources || []) {
    if (!source.name) continue
    const key = source.name.trim().toLowerCase()
    const { columns, linked, poolName } = referenceColumns(source, options.linkedColumns)
    dataSources.set(key, columns)
    const detail = linked ? `Column of the data pool ${poolName || source.name}` : `Column of data source ${source.name}`
    for (const column of columns) items.push({ group: 'data', expression: `data.${source.name}.${column}`, detail })
  }
  const aliasColumnsByKey = new Map<string, string[]>()
  const unboundAliasKeys = new Set(Array.from(options.unboundAliases || [], alias => alias.trim().toLowerCase()))
  for (const [alias, columns] of Object.entries(options.dataAliases || {})) {
    const key = alias.trim().toLowerCase()
    aliasColumnsByKey.set(key, columns)
    if (dataSources.has(key)) continue
    const binding = unboundAliasKeys.has(key) ? 'no scenario binds it yet' : 'bound by a scenario at run time'
    for (const column of columns) items.push({ group: 'data', expression: `data.${alias}.${column}`, detail: `Column of ${alias}, ${binding}` })
  }
  const placed = placeSteps(script)
  let current = placed.find(item => samePosition(item.position, position))
  // A sequence's request is not a step of its own: it runs where its sequence
  // does, after the sequence's earlier requests when they run in order.
  const path = position.stepPath || []
  const request = current ? null : /^requests\[(\d+)\]$/.exec(path[path.length - 1] || '')
  const siblings: Array<{ action: Action; position: StepPosition; order: 'before' | null }> = []
  if (request) {
    current = placed.find(item => samePosition(item.position, { ...position, stepPath: path.length > 1 ? path.slice(0, -1) : undefined }))
    const sequence = current
    const params = isRecord(sequence?.action.params) ? sequence!.action.params : {}
    const inOrder = String(params.execution_mode || '').trim().toLowerCase() !== 'concurrent'
    const at = Number(request[1])
    if (sequence) (Array.isArray(params.requests) ? params.requests : []).forEach((child, index) => {
      if (index === at || !isRecord(child)) return
      siblings.push({ action: child as unknown as Action, position: { ...sequence.position, stepPath: [...(sequence.position.stepPath || []), `requests[${index}]`] }, order: inOrder && index < at ? 'before' : null })
    })
  }
  const laterVariables = new Map<string, StepPosition & { name: string }>()
  const seen = new Map<string, ReferenceItem>()
  // Inside an enclosing http_async_start's on_response/on_request branch, the
  // conversation's params.request extractors have already run (on_response:
  // before every callback; on_request: after a prior response).
  const asyncExtractorOrder = (producer: PlacedStep): 'before' | 'maybe' | null => {
    if (!current || (producer.action.type || '').trim().toLowerCase() !== 'http_async_start') return null
    const ownerPath = producer.position.stepPath || []
    const atPath = current.position.stepPath || []
    if (producer.position.phase !== current.position.phase || producer.position.actionIndex !== current.position.actionIndex) return null
    if (ownerPath.length >= atPath.length || !ownerPath.every((segment, index) => segment === atPath[index])) return null
    const branchMatch = /^branches\[(\d+)\]\.steps\[\d+\]$/.exec(atPath[ownerPath.length] || '')
    if (!branchMatch) return null
    const branchName = (producer.action.control?.branches?.[Number(branchMatch[1])]?.name || '').trim()
    if (branchName === 'on_response') return 'before'
    if (branchName === 'on_request') {
      const pattern = String((producer.action.params as Json | undefined)?.pattern || '').trim().toLowerCase()
      return pattern === 'once' ? null : 'maybe'
    }
    return null
  }
  // In execution order; a request's own sequence is its other requests, one by one.
  const producers = placed.flatMap((producer): Array<{ action: Action; position: StepPosition; order: 'before' | 'maybe' | null; self: boolean }> => producer === current && request
    ? siblings.map(sibling => ({ ...sibling, self: false }))
    : [{ action: producer.action, position: producer.position, order: current ? (precedes(producer.segments, current.segments) ?? asyncExtractorOrder(producer)) : 'before', self: producer === current }])
  for (const producer of producers) {
    const outputs = stepOutputs(producer.action)
    if (!outputs.length) continue
    const { order } = producer
    const source = { ...producer.position, name: producer.action.name || producer.action.type || 'Request' }
    for (const output of outputs) {
      if (order === null) {
        if (current && !laterVariables.has(output.expression) && !producer.self) laterVariables.set(output.expression, source)
        continue
      }
      const existing = seen.get(output.expression)
      // A later definition on every path supersedes an optional earlier one.
      if (existing && (existing.mayBeUnset !== true || order === 'maybe')) continue
      const item: ReferenceItem = { group: 'steps', expression: output.expression, detail: `${output.detail} · ${source.name}`, ...(order === 'maybe' ? { mayBeUnset: true } : {}), source }
      if (existing) items.splice(items.indexOf(existing), 1, item)
      else items.push(item)
      seen.set(output.expression, item)
    }
  }
  const rowPrefixes = new Map<string, { source: string; columns: string[] }>()
  if (current) {
    const at = current.position
    const atPath = at.stepPath || []
    const addLoopItem = (expression: string, detail: string) => {
      if (seen.has(expression)) return
      const item: ReferenceItem = { group: 'steps', expression, detail }
      items.push(item)
      seen.set(expression, item)
    }
    // The loop itself (its condition reads these) and every loop around the step, outermost first.
    const loops = placed.filter(item => (item.action.type || '').trim().toLowerCase() === 'control_loop'
      && item.position.phase === at.phase && item.position.actionIndex === at.actionIndex
      && (item.position.stepPath || []).length <= atPath.length
      && (item.position.stepPath || []).every((segment, index) => segment === atPath[index]))
    for (const loop of loops) {
      const loopName = loop.action.name || 'Loop'
      addLoopItem('var.loop_index', `The loop’s current pass, starting at 1 · ${loopName}`)
      const forEach = (loop.action.control as Json | undefined)?.for_each
      const prefix = isRecord(forEach) && typeof forEach.var === 'string' ? forEach.var.trim() : ''
      const sourceName = isRecord(forEach) && typeof forEach.source === 'string' ? forEach.source.trim() : ''
      if (!prefix || !sourceName) continue
      const sourceKey = sourceName.toLowerCase()
      const scriptColumns = dataSources.get(sourceKey)
      const aliasColumns = aliasColumnsByKey.get(sourceKey)
      if (!scriptColumns && !aliasColumns) continue
      // A scenario-bound alias lists only the columns the script names, so its full set is unknown.
      rowPrefixes.set(prefix, { source: sourceName, columns: scriptColumns || [] })
      for (const column of scriptColumns || aliasColumns || []) addLoopItem(`var.${prefix}.${column}`, `Column ${column} of the row the loop is on · ${loopName}`)
    }
    // Variables exposed by any enclosing http_async_start callback branch.
    const asyncOwners = placed.filter(item => (item.action.type || '').trim().toLowerCase() === 'http_async_start'
      && item.position.phase === at.phase && item.position.actionIndex === at.actionIndex
      && (item.position.stepPath || []).length < atPath.length
      && (item.position.stepPath || []).every((segment, index) => segment === atPath[index]))
    for (const owner of asyncOwners) {
      const asyncPath = owner.position.stepPath || []
      const branchMatch = /^branches\[(\d+)\]\.steps\[\d+\]$/.exec(atPath[asyncPath.length] || '')
      if (!branchMatch) continue
      const branchName = (owner.action.control?.branches?.[Number(branchMatch[1])]?.name || '').trim()
      const ownerName = owner.action.name || 'Async conversation'
      addLoopItem('var.async_conversation_id', `ID of the background HTTP conversation · ${ownerName}`)
      if (branchName === 'on_response') {
        addLoopItem('var.async_response_status', `HTTP status code of the async response · ${ownerName}`)
        addLoopItem('var.async_response_success', `Whether the async response succeeded · ${ownerName}`)
        addLoopItem('var.async_response_body', `Body of the async response · ${ownerName}`)
      } else if (branchName === 'on_body_chunk') {
        addLoopItem('var.async_chunk', `Streamed chunk or response body · ${ownerName}`)
      }
    }
  }
  for (const key of seen.keys()) laterVariables.delete(key)
  for (const key of envKeys(script)) items.push({ group: 'environment', expression: `env.${key}`, detail: 'Set by the run’s environment' })
  items.push({ group: 'environment', expression: 'run.id', detail: 'The run’s ID, set at run time' })
  const secrets = new Map<string, string>()
  const secretDetail = (target: string) => target.includes(':') ? 'Bound value; plain text, shown in run evidence' : 'Name only; the value is never shown'
  for (const name of options.secretNames || []) secrets.set(name, secretDetail(name))
  for (const entry of options.secretCatalog || []) {
    secrets.set(entry.name, secretDetail(entry.name))
    for (const bound of entry.boundValues || []) secrets.set(`${entry.name}:${bound.name}`, `Bound value · ${bound.value}`)
  }
  for (const placedStep of placed) for (const name of stepSecretNames(placedStep.action)) if (!secrets.has(name)) secrets.set(name, secretDetail(name))
  for (const name of [...secrets.keys()].sort()) items.push({ group: 'secrets', expression: `secret.${name}`, detail: secrets.get(name)! })
  const secretBoundValues = options.secretCatalog
    ? new Map(options.secretCatalog.map(entry => [canonicalSecretName(entry.name), new Set((entry.boundValues || []).map(bound => bound.name.toLowerCase()))]))
    : undefined
  for (const fn of BUILTIN_FUNCTIONS) items.push({ group: 'functions', ...fn })
  return { items, byExpression: new Map(items.map(item => [item.expression, item])), laterVariables, parameterNames, dataSources, rowPrefixes, secretBoundValues }
}

export interface UnresolvedReference {
  token: TemplateToken
  message: string
  /** Defined names close to the misspelled one, best first. */
  suggestions: string[]
  /** The variable or parameter name, for "add an extractor" / "make it a parameter". */
  name: string
}

function distance(left: string, right: string): number {
  const previous = Array.from({ length: right.length + 1 }, (_, index) => index)
  for (let i = 1; i <= left.length; i += 1) {
    let diagonal = previous[0]
    previous[0] = i
    for (let j = 1; j <= right.length; j += 1) {
      const above = previous[j]
      previous[j] = Math.min(previous[j] + 1, previous[j - 1] + 1, diagonal + (left[i - 1].toLowerCase() === right[j - 1].toLowerCase() ? 0 : 1))
      diagonal = above
    }
  }
  return previous[right.length]
}

function similar(expression: string, candidates: string[]): string[] {
  const limit = Math.max(2, Math.floor(expression.length / 4))
  return candidates
    .map(candidate => ({ candidate, score: distance(expression, candidate) }))
    .filter(entry => entry.score <= limit)
    .sort((left, right) => left.score - right.score || left.candidate.localeCompare(right.candidate))
    .slice(0, 3)
    .map(entry => entry.candidate)
}

/**
 * The references in `text` that nothing defines before the step: an
 * unknown parameter, a variable no earlier step sets, a column a data
 * source lacks, or an unknown root. Environment, run, secret, file and
 * function values are resolved at run time and are not flagged.
 */
export function unresolvedReferences(text: string, scope: ReferenceScope): UnresolvedReference[] {
  const unresolved: UnresolvedReference[] = []
  const candidates = [...scope.byExpression.keys()]
  for (const token of templateTokens(text)) {
    const rest = token.expression.slice(token.root.length + 1)
    let message = ''
    if (token.root === 'param') {
      if (!scope.parameterNames.has(rest)) message = `{{${token.expression}}} is not a parameter of this script`
    } else if (token.root === 'var') {
      const prefix = [...scope.rowPrefixes.keys()].find(candidate => rest.startsWith(`${candidate}.`))
      if (prefix) {
        const row = scope.rowPrefixes.get(prefix)!
        const column = rest.slice(prefix.length + 1)
        if (row.columns.length && !row.columns.includes(column)) message = `{{${token.expression}}}: ${row.source} has no column ${column}`
      } else if (!scope.byExpression.has(token.expression) && !scope.parameterNames.has(rest)) {
        // A var name falls back to a parameter of that name at run time.
        const later = scope.laterVariables.get(token.expression)
        message = later ? `{{${token.expression}}} is set only by a later step (${later.name})` : `{{${token.expression}}} is not set by an earlier step`
      }
    } else if (token.root === 'data') {
      const [source, ...column] = rest.split('.')
      const columns = scope.dataSources.get(source.trim().toLowerCase())
      if (columns && column.length && columns.length && !columns.includes(column.join('.'))) message = `{{${token.expression}}}: ${source} has no column ${column.join('.')}`
    } else if (token.root === 'secret' && scope.secretBoundValues && rest.includes(':')) {
      // A bound value the known secret does not carry; an unknown secret may
      // come from a provider the catalog does not list, so it is not flagged.
      const [secretName, field] = rest.split(':')
      const fields = scope.secretBoundValues.get(canonicalSecretName(secretName))
      if (fields && !fields.has(field.trim().toLowerCase())) message = `{{${token.expression}}}: secret ${secretName.trim()} has no bound value ${field.trim()}`
    } else if (!['env', 'secret', 'file', 'run', 'fn', 'fake'].includes(token.root)) {
      message = `{{${token.expression}}} does not start with var, param, data, env, secret, file, run, fn or fake`
    }
    if (!message) continue
    unresolved.push({ token, message, suggestions: similar(token.expression, candidates.filter(candidate => candidate.split('.')[0] === token.root || token.root.length < 3)), name: rest || token.expression })
  }
  return unresolved
}
