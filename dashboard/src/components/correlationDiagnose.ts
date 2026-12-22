import type {
  CorrelationStep,
  ScriptActionDefinition,
  ScriptDefinition,
  ScriptExtractorDefinition,
  ScriptReplayActionEvent,
} from '../types/scripts'
import type { ReferencePhase, StepPosition } from './referenceScopeModel'

export type { ReferencePhase, StepPosition } from './referenceScopeModel'
export type ScriptStepPhase = ReferencePhase
export type ScriptStepRef = StepPosition

export type ResolvedStepTarget =
  | {
    kind: 'action'
    step: ScriptStepRef
    action: ScriptActionDefinition
    extractors: ScriptExtractorDefinition[]
  }
  | {
    kind: 'sequence_request'
    step: ScriptStepRef
    action: ScriptActionDefinition
    requestIndex: number
    request: ScriptActionDefinition
    extractors: ScriptExtractorDefinition[]
  }

export interface SuggestedExtractorFix {
  actionIndex: number
  step?: ScriptStepRef
  stepLocationLabel?: string
  extractor: ScriptExtractorDefinition
  failingActionIndex?: number
  failingStep?: ScriptStepRef
  failingStepLocationLabel?: string
  variableName: string
  sampleValue?: string
  producerSurfaceLabel?: string
  consumerSurfaceLabel?: string
  matchKind?: 'unresolved_variable' | 'literal_reuse'
  producerActionName?: string
  consumerActionName?: string
  reason: string
}

export interface FailedExtractorObservation {
  name: string
  extractor?: ScriptExtractorDefinition
  errorMessage: string
}

export interface CorrelationDiffRow {
  actionIndex: number
  step?: ScriptStepRef
  stepLocationLabel?: string
  eventIndex?: number
  actionName: string
  method: string
  target: string
  statusCode?: number
  success: boolean
  errorMessage?: string
  runIteration?: number
  extractedVariables: string[]
  observedExtractions: Record<string, string>
  unresolvedVariables: string[]
  failedExtractors?: FailedExtractorObservation[]
  suggestedFixes: SuggestedExtractorFix[]
}

export interface BrokenExtractorFinding {
  key: string
  eventIndex: number
  actionIndex: number
  step: ScriptStepRef
  stepLocationLabel: string
  actionName: string
  method: string
  statusCode?: number
  extractorName: string
  extractor?: ScriptExtractorDefinition
  errorMessage: string
}

export type UnresolvedVariableStatus =
  | 'blocked_by_upstream_failure'
  | 'evidence_trimmed'
  | 'missing_extractor'

export interface UnresolvedVariableStepRef {
  eventIndex: number
  actionIndex: number
  step: ScriptStepRef
  stepLocationLabel: string
  actionName: string
  statusCode?: number
  success: boolean
}

export interface UnresolvedVariableFinding {
  key: string
  variableName: string
  status: UnresolvedVariableStatus
  authoredOnSteps: Array<{
    step: ScriptStepRef
    stepLocationLabel: string
    actionName: string
  }>
  blockedBy?: {
    eventIndex?: number
    step?: ScriptStepRef
    stepLocationLabel?: string
    actionName?: string
    reason?: string
  }
  affectedSteps: UnresolvedVariableStepRef[]
}

export interface GroupedCorrelationCandidateConsumer {
  eventIndex: number
  actionIndex: number
  step: ScriptStepRef
  stepLocationLabel: string
  actionName: string
  method: string
  statusCode?: number
  success: boolean
  consumerSurfaceLabel?: string
  runIteration?: number
}

export interface GroupedCorrelationCandidate {
  key: string
  variableName: string
  producerActionIndex: number
  producerStep: ScriptStepRef
  producerStepLocationLabel: string
  producerActionName: string
  producerSurfaceLabel?: string
  sampleValue?: string
  fixesUnresolvedVariable: boolean
  extractor: ScriptExtractorDefinition
  fix: SuggestedExtractorFix
  consumers: GroupedCorrelationCandidateConsumer[]
}

export interface ReplayCorrelationSummary {
  rows: CorrelationDiffRow[]
  brokenExtractors: BrokenExtractorFinding[]
  unresolvedVariables: UnresolvedVariableFinding[]
  groupedCandidates: GroupedCorrelationCandidate[]
  cleanStepCount: number
  actionableCount: number
  multiVUserSkipped: boolean
  evidenceTrimmed: boolean
}

const correlationStepRefMap = new WeakMap<CorrelationStep, ScriptStepRef>()

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function normalizeStepPhase(phase?: string | null): ReferencePhase {
  if (phase === 'init') return 'init'
  if (phase === 'teardown') return 'teardown'
  return 'action'
}

function isSupportedReplayPhase(phase?: string | null): boolean {
  return !phase || phase === 'init' || phase === 'action' || phase === 'actions' || phase === 'teardown'
}

function hasReplayObservationEvidence(event: ScriptReplayActionEvent): boolean {
  if (!event.phase || event.phase === 'action' || event.phase === 'actions') return true
  const snapshot = event.snapshot
  return Boolean(
    snapshot?.request_url ||
    snapshot?.request_body !== undefined ||
    snapshot?.request_headers ||
    snapshot?.response_body !== undefined ||
    snapshot?.response_headers ||
    typeof snapshot?.response_status === 'number' ||
    event.target ||
    event.body !== undefined ||
    event.headers ||
    typeof event.status_code === 'number' ||
    (event.extractions && Object.keys(event.extractions).length > 0),
  )
}

export function normalizeEventStepPath(
  event: Pick<ScriptReplayActionEvent, 'step_path' | 'request_index'>,
): string[] | undefined {
  if (Array.isArray(event.step_path) && event.step_path.length > 0) {
    return [...event.step_path]
  }
  if (typeof event.request_index === 'number' && Number.isInteger(event.request_index) && event.request_index >= 0) {
    return [`requests[${event.request_index}]`]
  }
  return undefined
}

export function eventStep(
  event: Pick<ScriptReplayActionEvent, 'phase' | 'action_index' | 'step_path' | 'request_index'> | null | undefined,
): ScriptStepRef | null {
  if (!event || !isSupportedReplayPhase(event.phase)) return null
  if (typeof event.action_index !== 'number' || !Number.isInteger(event.action_index) || event.action_index < 0) {
    return null
  }
  const stepPath = normalizeEventStepPath(event)
  return {
    phase: normalizeStepPhase(event.phase),
    actionIndex: event.action_index,
    ...(stepPath?.length ? { stepPath } : {}),
  }
}

export function sameStepRef(left?: ScriptStepRef | null, right?: ScriptStepRef | null): boolean {
  if (!left || !right) return false
  return (
    normalizeStepPhase(left.phase) === normalizeStepPhase(right.phase) &&
    left.actionIndex === right.actionIndex &&
    (left.stepPath || []).join('/') === (right.stepPath || []).join('/')
  )
}

function escapeRegExpLiteral(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

function formatStepSegmentLabel(segment: string): string {
  const simple = /^(requests|then|else|loop|default|steps|try|catch|finally)\[(\d+)\]$/.exec(segment)
  if (simple) {
    const [, kind, raw] = simple
    const num = +raw + 1
    return kind === 'requests' ? `Request ${num}` : `${kind[0].toUpperCase()}${kind.slice(1)} #${num}`
  }
  const switchCase = /^case\[(\d+)\]\[(\d+)\]$/.exec(segment)
  if (switchCase) return `Case ${+switchCase[1] + 1} #${+switchCase[2] + 1}`
  const parallel = /^branches\[(\d+)\]\.steps\[(\d+)\]$/.exec(segment)
  if (parallel) return `Branch ${+parallel[1] + 1} #${+parallel[2] + 1}`
  return segment
}

export function formatStepLocation(step: ScriptStepRef): string {
  const phase = normalizeStepPhase(step.phase)
  const base = `${phase === 'init' ? 'Init ' : phase === 'teardown' ? 'Teardown ' : ''}#${step.actionIndex + 1}`
  return step.stepPath?.length ? [base, ...step.stepPath.map(formatStepSegmentLabel)].join(' · ') : base
}

function phaseActions(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null | undefined,
  phase: ReferencePhase,
): ScriptActionDefinition[] {
  const list = script?.[phase === 'action' ? 'actions' : phase]
  return Array.isArray(list) ? list : []
}

function rawSequenceRequests(action: ScriptActionDefinition): unknown[] {
  return Array.isArray(action.params?.requests) ? action.params.requests : []
}

function rawControlStepsField(action: ScriptActionDefinition, field: string): unknown[] {
  for (const bag of [action.control, action.params] as Array<Record<string, unknown> | undefined>) {
    if (bag && Array.isArray(bag[field])) return bag[field] as unknown[]
  }
  return []
}

export function resolveStepTarget(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null | undefined,
  step: ScriptStepRef | null | undefined,
): ResolvedStepTarget | null {
  if (!script || !step || !Number.isInteger(step.actionIndex) || step.actionIndex < 0) return null
  const phase = normalizeStepPhase(step.phase)
  const rootCandidate = phaseActions(script, phase)[step.actionIndex]
  if (!isRecord(rootCandidate)) return null
  let current = rootCandidate as unknown as ScriptActionDefinition
  const normalizedStep: ScriptStepRef = {
    phase,
    actionIndex: step.actionIndex,
    ...(step.stepPath?.length ? { stepPath: [...step.stepPath] } : {}),
  }
  const path = step.stepPath || []
  for (let i = 0; i < path.length; i++) {
    const segment = path[i]
    const reqMatch = /^(?:params\.)?requests\[(\d+)\]$/.exec(segment)
    if (reqMatch) {
      const requestIndex = +reqMatch[1]
      const rawRequest = rawSequenceRequests(current)[requestIndex]
      if (!isRecord(rawRequest)) return null
      const request = rawRequest as unknown as ScriptActionDefinition
      if (i === path.length - 1) {
        return {
          kind: 'sequence_request',
          step: normalizedStep,
          action: current,
          requestIndex,
          request,
          extractors: Array.isArray(request.extractors) ? request.extractors : [],
        }
      }
      current = request
      continue
    }
    const branchMatch = /^(then|else|loop|default|steps|try|catch|finally)\[(\d+)\]$/.exec(segment)
    if (branchMatch) {
      const [, kind, idx] = branchMatch
      const primary = rawControlStepsField(current, 'steps')
      const list = /^(then|loop|steps|try)$/.test(kind) && primary.length > 0 ? primary : rawControlStepsField(current, kind)
      const next = list[+idx]
      if (!isRecord(next)) return null
      current = next as unknown as ScriptActionDefinition
      continue
    }
    const groupMatch = /^(?:(case)\[(\d+)\]\[(\d+)\]|(cases)\[(\d+)\]\.steps\[(\d+)\]|(branches)\[(\d+)\]\.steps\[(\d+)\]|(branch)\[(\d+)\]\[(\d+)\])$/.exec(segment)
    if (groupMatch) {
      const isCase = Boolean(groupMatch[1] || groupMatch[4])
      const groupIdx = +(groupMatch[2] ?? groupMatch[5] ?? groupMatch[8] ?? groupMatch[11])
      const stepIdx = +(groupMatch[3] ?? groupMatch[6] ?? groupMatch[9] ?? groupMatch[12])
      const group = (isCase ? current.control?.cases : current.control?.branches)?.[groupIdx]
      const next = isRecord(group) && Array.isArray(group.steps) ? group.steps[stepIdx] : undefined
      if (!isRecord(next)) return null
      current = next as unknown as ScriptActionDefinition
      continue
    }
    return null
  }
  return {
    kind: 'action',
    step: normalizedStep,
    action: current,
    extractors: Array.isArray(current.extractors) ? current.extractors : [],
  }
}

const CONTAINER_ACTION_TYPES = new Set([
  'transaction', 'control_if', 'control_switch', 'control_loop', 'control_for_each',
  'control_try', 'control_parallel', 'http_sequence', 'ws_on_message', 'http_async_start',
])

function isContainerAction(action: ScriptActionDefinition): boolean {
  return (
    CONTAINER_ACTION_TYPES.has((action.type || '').trim().toLowerCase()) ||
    rawSequenceRequests(action).some(isRecord) ||
    ['steps', 'else', 'default'].some(field => rawControlStepsField(action, field).some(isRecord)) ||
    (action.control?.cases?.length ?? 0) > 0 ||
    (action.control?.branches?.length ?? 0) > 0
  )
}

export function walkScriptSteps(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null | undefined,
): ResolvedStepTarget[] {
  if (!script) return []
  const targets: ResolvedStepTarget[] = []
  const visitAction = (action: ScriptActionDefinition, step: ScriptStepRef) => {
    targets.push({ kind: 'action', step, action, extractors: Array.isArray(action.extractors) ? action.extractors : [] })
    const baseStepPath = step.stepPath || []
    rawSequenceRequests(action).forEach((rawRequest, requestIndex) => {
      if (!isRecord(rawRequest)) return
      const request = rawRequest as unknown as ScriptActionDefinition
      targets.push({
        kind: 'sequence_request',
        step: { phase: step.phase, actionIndex: step.actionIndex, stepPath: [...baseStepPath, `requests[${requestIndex}]`] },
        action,
        requestIndex,
        request,
        extractors: Array.isArray(request.extractors) ? request.extractors : [],
      })
    })
    const visitList = (items: unknown[], formatSegment: (idx: number) => string) => {
      items.forEach((child, idx) => {
        if (isRecord(child)) {
          visitAction(child as unknown as ScriptActionDefinition, {
            phase: step.phase,
            actionIndex: step.actionIndex,
            stepPath: [...baseStepPath, formatSegment(idx)],
          })
        }
      })
    }
    const type = (action.type || '').trim().toLowerCase()
    const primarySteps = rawControlStepsField(action, 'steps')
    if (primarySteps.length > 0) {
      const prefix = type === 'control_if' || type === 'ws_on_message' ? 'then'
        : type === 'control_loop' || type === 'control_for_each' ? 'loop'
          : type === 'control_try' ? 'try' : 'steps'
      visitList(primarySteps, idx => `${prefix}[${idx}]`)
    }
    visitList(rawControlStepsField(action, 'else'), idx => `else[${idx}]`)
    const visitGroupList = (groups: unknown, formatSegment: (gIdx: number, sIdx: number) => string) => {
      if (Array.isArray(groups)) {
        groups.forEach((group, gIdx) => {
          if (isRecord(group) && Array.isArray(group.steps)) visitList(group.steps, sIdx => formatSegment(gIdx, sIdx))
        })
      }
    }
    visitGroupList(action.control?.cases, (c, s) => `case[${c}][${s}]`)
    for (const field of ['default', 'catch', 'finally'] as const) visitList(rawControlStepsField(action, field), idx => `${field}[${idx}]`)
    visitGroupList(action.control?.branches, (b, s) => `branches[${b}].steps[${s}]`)
  }
  for (const phase of ['init', 'action', 'teardown'] as const) {
    phaseActions(script, phase).forEach((action, actionIndex) => {
      if (isRecord(action)) visitAction(action, { phase, actionIndex })
    })
  }
  return targets
}

export function stepRefForCorrelationStep(step: CorrelationStep | null | undefined): ScriptStepRef | null {
  if (!step) return null
  const mapped = correlationStepRefMap.get(step)
  if (mapped) return mapped
  const stepPath = Array.isArray(step.step_path) && step.step_path.length > 0
    ? [...step.step_path]
    : typeof step.request_index === 'number' && step.request_index >= 0
      ? [`requests[${step.request_index}]`]
      : undefined
  if (typeof step.id !== 'number' || step.id < 0) return null
  return {
    phase: 'action',
    actionIndex: step.id,
    ...(stepPath?.length ? { stepPath } : {}),
  }
}

// Build the recorded/replay observation lists for a record-vs-replay correlation
// diagnosis. The replay side comes from a finished replay's per-event snapshots;
// the recorded side comes either from a stored server-side baseline (preferred)
// or, as a fallback, a HAR the user uploads.

/**
 * Convert replay events into correlation steps across init, action, and teardown
 * phases (and nested container step paths). When all observations are in the
 * action phase, IDs remain equal to action_index so duplicate and nested step
 * detection preserve top-level action indices; when observations span init or
 * teardown phases, sequential IDs are assigned per (phase, actionIndex) while
 * preserving stepRef metadata for repair targeting.
 * Exported for tests.
 */
export function replayEventsToSteps(events: ScriptReplayActionEvent[] | undefined): CorrelationStep[] {
  if (!events) return []
  const candidates: Array<{ event: ScriptReplayActionEvent; stepRef: ScriptStepRef }> = []
  let hasNonActionPhase = false
  for (const event of events) {
    if (!hasReplayObservationEvidence(event)) continue
    const stepRef = eventStep(event)
    if (!stepRef) continue
    if (stepRef.phase !== 'action') {
      hasNonActionPhase = true
    }
    candidates.push({ event, stepRef })
  }
  if (candidates.length === 0) return []

  const phaseActionKeyToId = new Map<string, number>()
  let nextId = 0

  return candidates.map(({ event, stepRef }) => {
    let id = stepRef.actionIndex
    if (hasNonActionPhase) {
      const phaseActionKey = `${stepRef.phase}:${stepRef.actionIndex}`
      const existing = phaseActionKeyToId.get(phaseActionKey)
      if (existing !== undefined) {
        id = existing
      } else {
        id = nextId++
        phaseActionKeyToId.set(phaseActionKey, id)
      }
    }
    const snapshot = event.snapshot
    const step: CorrelationStep = {
      id,
      request_url: snapshot?.request_url || event.target || undefined,
      request_body: snapshot?.request_body ?? event.body ?? undefined,
      request_headers: snapshot?.request_headers ?? event.headers ?? undefined,
      response_body: snapshot?.response_body ?? undefined,
      response_headers: snapshot?.response_headers ?? undefined,
      response_status: snapshot?.response_status ?? event.status_code ?? undefined,
      response_success: event.success,
      parent_action_name: event.parent_action_name,
      request_index: event.request_index,
      step_path: stepRef.stepPath ? [...stepRef.stepPath] : undefined,
    }
    correlationStepRefMap.set(step, stepRef)
    Object.defineProperties(step, {
      step: { value: stepRef, configurable: true },
      stepLocationLabel: { value: formatStepLocation(stepRef), configurable: true },
    })
    return step
  })
}

export function duplicateCorrelationStepIds(steps: CorrelationStep[]): number[] {
  const seen = new Set<number>()
  const duplicates = new Set<number>()
  for (const step of steps) {
    if (seen.has(step.id)) duplicates.add(step.id)
    seen.add(step.id)
  }
  return [...duplicates].sort((a, b) => a - b)
}

export function nestedCorrelationStepIds(steps: CorrelationStep[]): number[] {
  return [...new Set(steps
    .filter(step => !!step.parent_action_name || typeof step.request_index === 'number' || (step.step_path?.length ?? 0) > 0)
    .map(step => step.id))].sort((a, b) => a - b)
}

export function unmappedNestedCorrelationStepIds(steps: CorrelationStep[]): number[] {
  return [...new Set(steps
    .filter(step => !!step.parent_action_name && typeof step.request_index !== 'number' && (step.step_path?.length ?? 0) === 0)
    .map(step => step.id))].sort((a, b) => a - b)
}

function normalizeUrlForMatch(url?: string): string {
  if (!url) return ''
  const trimmed = url.trim().replace(/\{\{\s*[^}]+\s*\}\}/g, '')
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed, 'https://example.invalid')
    return parsed.pathname.replace(/\/+$/, '') || '/'
  } catch {
    return trimmed.split('?')[0].replace(/\/+$/, '') || trimmed
  }
}

function targetActionOf(target: ResolvedStepTarget): ScriptActionDefinition {
  return target.kind === 'sequence_request' ? target.request : target.action
}

const HTTP_METHODS = new Set(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'])

function actionHttpMethod(action?: Pick<ScriptActionDefinition, 'method' | 'type'> | null): string {
  const raw = (action?.method || action?.type || 'GET').trim().toUpperCase()
  return HTTP_METHODS.has(raw) ? raw : 'GET'
}

function eventHttpMethod(event: ScriptReplayActionEvent, fallbackAction?: ScriptActionDefinition | null): string {
  const raw = (event.snapshot?.request_method || event.method || event.action_type || '').trim().toUpperCase()
  return HTTP_METHODS.has(raw) ? raw : actionHttpMethod(fallbackAction)
}

function matchTargetByUrlAndMethod(
  candidates: ResolvedStepTarget[],
  event: ScriptReplayActionEvent,
): ResolvedStepTarget | null {
  const leaves = candidates.filter(c => c.kind === 'sequence_request' || !isContainerAction(c.action))
  const pool = leaves.length > 0 ? leaves : candidates
  if (pool.length === 0) return null
  const eventUrl = event.snapshot?.request_url || event.target || ''
  const normUrl = normalizeUrlForMatch(eventUrl)
  const eventMethod = eventHttpMethod(event)
  const urlMatches = (action: ScriptActionDefinition) =>
    action.target === eventUrl || normalizeUrlForMatch(action.target) === normUrl
  if (normUrl) {
    const exact = pool.find(c => actionHttpMethod(targetActionOf(c)) === eventMethod && urlMatches(targetActionOf(c)))
    if (exact) return exact
    const urlOnly = pool.find(c => urlMatches(targetActionOf(c)))
    if (urlOnly) return urlOnly
  }
  return (event.action_name && pool.find(c => targetActionOf(c).name === event.action_name)) || pool[0] || null
}

function resolveEventStepTarget(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null | undefined,
  walked: ResolvedStepTarget[],
  event: ScriptReplayActionEvent,
): { step: ScriptStepRef; target: ResolvedStepTarget | null } | null {
  const rawStep = eventStep(event)
  if (!script || walked.length === 0) return rawStep ? { step: rawStep, target: null } : null
  if (rawStep) {
    const sameIndex = walked.filter(c => c.step.phase === rawStep.phase && c.step.actionIndex === rawStep.actionIndex)
    const direct = resolveStepTarget(script, rawStep)
    if (direct) {
      const directType = (direct.action.type || '').trim().toLowerCase()
      const eventType = (event.action_type || '').trim().toLowerCase()
      // Registration steps (http_async_start / ws_on_message) emit events of
      // their own type; keep those on the registration step while still
      // descending when the event belongs to a callback child step.
      const isRegistrationEvent = (directType === 'http_async_start' || directType === 'ws_on_message')
        && (eventType === directType || (!eventType && Boolean(event.action_name) && event.action_name === direct.action.name))
      if (direct.kind === 'sequence_request' || !isContainerAction(direct.action) || (rawStep.stepPath?.length ?? 0) > 0 || isRegistrationEvent) {
        return { step: direct.step, target: direct }
      }
      const matchedNested = matchTargetByUrlAndMethod(sameIndex.filter(c => (c.step.stepPath?.length ?? 0) > 0), event)
      return matchedNested ? { step: matchedNested.step, target: matchedNested } : { step: direct.step, target: direct }
    }
    const matchedSame = matchTargetByUrlAndMethod(sameIndex, event)
    if (matchedSame) return { step: matchedSame.step, target: matchedSame }
  }
  const preferredPhase = isSupportedReplayPhase(event.phase) ? normalizeStepPhase(event.phase) : 'action'
  const samePhase = walked.filter(c => c.step.phase === preferredPhase)
  const matchedPhase = matchTargetByUrlAndMethod(samePhase.length > 0 ? samePhase : walked, event)
  return matchedPhase ? { step: matchedPhase.step, target: matchedPhase } : rawStep ? { step: rawStep, target: null } : null
}

interface ProducedTokenCandidate {
  step: ScriptStepRef
  stepLocationLabel: string
  actionName: string
  variableName: string
  value: string
  producerSurfaceLabel: string
  extractor: ScriptExtractorDefinition
  alreadyExtracted: boolean
}

const TOKEN_KEY_PATTERN = /(token|csrf|xsrf|session|sid|nonce|state|ticket|auth|jwt|bearer|key|secret|id)$/i
const HEADER_TOKEN_KEY_PATTERN = /(token|csrf|xsrf|session|sid|nonce|ticket|auth|jwt|bearer|secret|api[-_]?key|session[-_]?id|xsrf[-_]?token|csrf[-_]?token)$/i
const TELEMETRY_HEADER_ID_PATTERN = /(^|[-_])(request|trace|span|correlation|debug|cloud|amzn|amz|sfdc|ms|cf)[-_]?id$/i
const HTML_TOKEN_INPUT_PATTERN = /(csrf|xsrf|token|nonce|state|ticket|viewstate|requestverification|authenticity|saml|relaystate|session|sid|code|^lt$|^cshc$)/i

const NON_CORRELATION_HEADER_NAMES = new Set([
  'request-id',
  'x-request-id',
  'sfdc-request-id',
  'x-correlation-id',
  'correlation-id',
  'x-amzn-requestid',
  'x-amz-request-id',
  'x-amz-id-2',
  'x-ms-request-id',
  'x-ms-client-request-id',
  'x-trace-id',
  'trace-id',
  'traceparent',
  'tracestate',
  'cf-ray',
  'x-b3-traceid',
  'x-b3-spanid',
  'x-cloud-trace-context',
  'etag',
  'date',
  'age',
  'server',
  'via',
  'x-powered-by',
  'content-length',
  'content-type',
  'cache-control',
  'x-cache',
  'x-served-by',
  'x-timer',
  'x-runtime',
  'x-frame-options',
  'strict-transport-security',
  'vary',
  'connection',
  'keep-alive',
  'transfer-encoding',
  'content-encoding',
  'expires',
  'last-modified',
  'pragma',
])

const TRIVIAL_LITERAL_VALUES = new Set([
  'true',
  'false',
  'null',
  'undefined',
  'yes',
  'no',
  'on',
  'off',
  'page',
  'us',
  'en',
  'en-us',
  'en_us',
  'utf-8',
  'utf8',
  '0',
  '1',
  '200',
  'ok',
  'none',
  'default',
  'auto',
])

const MASKED_SECRET_PATTERNS = [
  /^\*+$/,
  /^\[?redacted\]?$/i,
  /^<redacted>$/i,
  /^\[?masked\]?$/i,
  /^\[?secret\]?$/i,
]

const FAILING_EXTRACTOR_QUOTED = /extractor\s+"((?:[^"\\]|\\.)*)"\s+(?:found no match|failed|output rejected)\b/gi
const FAILING_EXTRACTOR_UNQUOTED = /extractor\s+([A-Za-z0-9_.-]+)\s+(?:found no match|failed|output rejected)\b/gi

type ReplayEventWithConcurrency = ScriptReplayActionEvent & {
  vuser_id?: number
  run_iteration?: number
}

function stepIdentityKey(step: ScriptStepRef): string {
  return `${normalizeStepPhase(step.phase)}:${step.actionIndex}#${(step.stepPath || []).join('/')}`
}

function hasMultipleVUsers(events: readonly ScriptReplayActionEvent[]): boolean {
  const vusers = new Set<number>()
  for (const event of events as readonly ReplayEventWithConcurrency[]) {
    if (typeof event.vuser_id === 'number') {
      vusers.add(event.vuser_id)
      if (vusers.size > 1) return true
    }
  }
  return false
}

function isMaskedOrTrivialValue(value: string, explicitTokenKey = false): boolean {
  const trimmed = value.trim()
  if (!trimmed) return true
  if (/\{\{.*\}\}/.test(trimmed)) return true
  if (MASKED_SECRET_PATTERNS.some(pattern => pattern.test(trimmed))) return true
  if (TRIVIAL_LITERAL_VALUES.has(trimmed.toLowerCase())) return true
  return trimmed.length < (explicitTokenKey ? 3 : 4)
}

function safeDecodeURIComponent(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

function hasTokenBoundaryMatch(haystack: string, needle: string): boolean {
  if (!haystack || !needle) return false
  const pattern = new RegExp(`(^|[^A-Za-z0-9_-])${escapeRegExpLiteral(needle)}($|[^A-Za-z0-9_-])`)
  return pattern.test(haystack)
}

function findJsonValuePath(value: unknown, needle: string, pathPrefix: string, depth = 0): string | null {
  if (depth > 6) return null
  if (typeof value === 'string') {
    return value === needle ? pathPrefix : null
  }
  if (Array.isArray(value)) {
    for (let index = 0; index < value.length; index++) {
      const found = findJsonValuePath(value[index], needle, `${pathPrefix}[${index}]`, depth + 1)
      if (found) return found
    }
    return null
  }
  if (isRecord(value)) {
    for (const [key, child] of Object.entries(value)) {
      const found = findJsonValuePath(child, needle, `${pathPrefix}.${key}`, depth + 1)
      if (found) return found
    }
  }
  return null
}

function findStructuredRequestMatch(
  value: string,
  requestUrl: string,
  requestBody: string | undefined,
  requestHeaders: Record<string, string>,
  enabledHeaderList: Array<{ name: string; value: string }>,
): string | null {
  if (!value || /\{\{.*\}\}/.test(value)) return null

  const allHeaders: Array<[string, string]> = [
    ...Object.entries(requestHeaders),
    ...enabledHeaderList.map(h => [h.name, h.value] as [string, string]),
  ]
  for (const [headerName, headerVal] of allHeaders) {
    if (!headerVal) continue
    if (headerName.trim().toLowerCase() === 'cookie') {
      for (const pair of headerVal.split(';')) {
        const eq = pair.indexOf('=')
        if (eq <= 0) continue
        const cookieName = pair.slice(0, eq).trim()
        const cookieVal = pair.slice(eq + 1).trim()
        if (cookieVal === value || safeDecodeURIComponent(cookieVal) === value) {
          return `Cookie "${cookieName}"`
        }
      }
      continue
    }
    const trimmed = headerVal.trim()
    if (
      trimmed === value ||
      trimmed === `Bearer ${value}` ||
      trimmed === `Basic ${value}` ||
      (value.length >= 4 && hasTokenBoundaryMatch(trimmed, value))
    ) {
      return `Header "${headerName}"`
    }
  }

  if (requestUrl) {
    const qIdx = requestUrl.indexOf('?')
    if (qIdx >= 0) {
      const queryPart = requestUrl.slice(qIdx + 1).split('#')[0]
      const params = new URLSearchParams(queryPart)
      for (const [key, val] of params.entries()) {
        if (val === value) return `Query param "${key}"`
      }
      for (const part of queryPart.split('&')) {
        const eq = part.indexOf('=')
        if (eq <= 0) continue
        if (part.slice(eq + 1) === value) return `Query param "${part.slice(0, eq)}"`
      }
    }
    try {
      const parsed = new URL(requestUrl, 'https://example.invalid')
      for (const segment of parsed.pathname.split('/')) {
        if (!segment) continue
        if (value.length >= 4 && (segment === value || safeDecodeURIComponent(segment) === value)) {
          return 'URL path'
        }
      }
    } catch {
      const pathOnly = (qIdx >= 0 ? requestUrl.slice(0, qIdx) : requestUrl).split('#')[0]
      for (const segment of pathOnly.split('/')) {
        if (value.length >= 4 && segment === value) return 'URL path'
      }
    }
  }

  if (typeof requestBody === 'string' && requestBody.length > 0) {
    const trimmedBody = requestBody.trim()
    if (trimmedBody.startsWith('{') || trimmedBody.startsWith('[')) {
      try {
        const jsonMatchPath = findJsonValuePath(JSON.parse(trimmedBody), value, '$')
        if (jsonMatchPath) return `Body JSON ${jsonMatchPath}`
      } catch {
        // Fall through to form/token-boundary matching.
      }
    }
    if (trimmedBody.includes('=') && !trimmedBody.startsWith('<')) {
      const formParams = new URLSearchParams(requestBody)
      for (const [key, val] of formParams.entries()) {
        if (val === value) return `Body field "${key}"`
        if ((val.startsWith('{') || val.startsWith('[')) && val.includes(value)) {
          try {
            if (findJsonValuePath(JSON.parse(val), value, '$')) return `Body field "${key}"`
          } catch {
            // Ignore non-JSON field contents.
          }
        }
      }
      for (const part of requestBody.split('&')) {
        const eq = part.indexOf('=')
        if (eq <= 0) continue
        if (part.slice(eq + 1) === value) return `Body field "${part.slice(0, eq)}"`
      }
    }
    if (value.length >= 6 && hasTokenBoundaryMatch(requestBody, value)) {
      return 'Request body'
    }
  }

  return null
}

function parseFailedExtractors(
  event: ScriptReplayActionEvent,
  existingExtractors: ScriptExtractorDefinition[],
): FailedExtractorObservation[] {
  if (event.success) return []
  const errorMessage = event.error_message || event.diagnosis?.cause || ''
  if (!errorMessage) return []
  const found = new Map<string, FailedExtractorObservation>()
  const record = (name: string) => {
    if (!name || found.has(name)) return
    found.set(name, {
      name,
      extractor: existingExtractors.find(ext => ext.name === name),
      errorMessage,
    })
  }
  for (const text of [event.error_message, event.diagnosis?.cause]) {
    if (!text) continue
    FAILING_EXTRACTOR_QUOTED.lastIndex = 0
    for (const match of text.matchAll(FAILING_EXTRACTOR_QUOTED)) {
      if (!match[1]) continue
      try {
        const unescaped = JSON.parse(`"${match[1]}"`) as unknown
        if (typeof unescaped === 'string') record(unescaped)
      } catch {
        record(match[1])
      }
    }
    FAILING_EXTRACTOR_UNQUOTED.lastIndex = 0
    for (const match of text.matchAll(FAILING_EXTRACTOR_UNQUOTED)) {
      if (match[1]) record(match[1])
    }
  }
  return [...found.values()]
}

function sanitizeVariableName(raw: string): string {
  const cleaned = raw
    .trim()
    .replace(/[^A-Za-z0-9_]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .toLowerCase()
  return cleaned || 'correlation_value'
}

function collectJsonTokenCandidates(
  value: unknown,
  pathPrefix: string,
  into: Array<{ variableName: string; value: string; expression: string; priority: boolean }>,
  depth = 0,
) {
  if (depth > 4 || !isRecord(value)) return
  for (const [key, child] of Object.entries(value)) {
    const jsonPath = pathPrefix ? `${pathPrefix}.${key}` : `$.${key}`
    if (typeof child === 'string' && child.trim().length >= 2) {
      into.push({
        variableName: sanitizeVariableName(key),
        value: child.trim(),
        expression: jsonPath,
        priority: TOKEN_KEY_PATTERN.test(key),
      })
    } else if (typeof child === 'number' && Number.isFinite(child) && TOKEN_KEY_PATTERN.test(key)) {
      into.push({
        variableName: sanitizeVariableName(key),
        value: String(child),
        expression: jsonPath,
        priority: true,
      })
    } else if (isRecord(child)) {
      collectJsonTokenCandidates(child, jsonPath, into, depth + 1)
    }
  }
}

function extractProducedTokens(
  step: ScriptStepRef,
  stepLocationLabel: string,
  actionName: string,
  event: ScriptReplayActionEvent,
  existingExtractors: ScriptExtractorDefinition[],
): ProducedTokenCandidate[] {
  const status = event.snapshot?.response_status ?? event.status_code
  if (!event.success || (typeof status === 'number' && status >= 400)) {
    return []
  }

  const candidates: ProducedTokenCandidate[] = []
  const existingNames = new Set(existingExtractors.map(ext => ext.name))
  const existingExpressions = new Set(existingExtractors.map(ext => `${ext.source}:${ext.type}:${ext.expression}`))
  const mkExt = (
    name: string,
    source: ScriptExtractorDefinition['source'],
    type: ScriptExtractorDefinition['type'],
    expression: string,
  ): ScriptExtractorDefinition => ({ name, source, type, expression, on_miss: 'fail' })

  const addCandidate = (
    variableName: string,
    value: string,
    extractor: ScriptExtractorDefinition,
    producerSurfaceLabel: string,
    explicitTokenKey = false,
  ) => {
    if (isMaskedOrTrivialValue(value, explicitTokenKey)) return
    const alreadyExtracted =
      existingNames.has(variableName) ||
      existingExpressions.has(`${extractor.source}:${extractor.type}:${extractor.expression}`)
    if (candidates.some(c => c.variableName === variableName && c.value === value)) return
    candidates.push({
      step,
      stepLocationLabel,
      actionName,
      variableName,
      value,
      producerSurfaceLabel,
      extractor,
      alreadyExtracted,
    })
  }

  const responseBody = event.snapshot?.response_body
  if (typeof responseBody === 'string' && responseBody.trim()) {
    try {
      const parsed = JSON.parse(responseBody)
      const jsonEntries: Array<{ variableName: string; value: string; expression: string; priority: boolean }> = []
      collectJsonTokenCandidates(parsed, '$', jsonEntries)
      jsonEntries.sort((a, b) => Number(b.priority) - Number(a.priority))
      for (const entry of jsonEntries) {
        addCandidate(
          entry.variableName,
          entry.value,
          mkExt(entry.variableName, 'body', 'jsonpath', entry.expression),
          `JSON ${entry.expression}`,
          entry.priority,
        )
      }
    } catch {
      for (const tagMatch of responseBody.matchAll(/<input\b[^>]*>/gi)) {
        const tag = tagMatch[0]
        const nameMatch = /\bname=["']([^"']+)["']/i.exec(tag)
        const valueMatch = /\bvalue=["']([^"']+)["']/i.exec(tag)
        if (!nameMatch || !valueMatch) continue
        const [, rawName] = nameMatch
        const [, val] = valueMatch
        const typeMatch = /\btype=["']([^"']+)["']/i.exec(tag)
        const isHidden = (typeMatch?.[1] || '').trim().toLowerCase() === 'hidden'
        if (!isHidden && !HTML_TOKEN_INPUT_PATTERN.test(rawName)) continue
        const varName = sanitizeVariableName(rawName)
        const nameBeforeValue = nameMatch.index <= valueMatch.index
        const expression = nameBeforeValue
          ? `name=["']${escapeRegExpLiteral(rawName)}["'][^>]*value=["']([^"']+)["']`
          : `value=["']([^"']+)["'][^>]*name=["']${escapeRegExpLiteral(rawName)}["']`
        addCandidate(
          varName,
          val,
          mkExt(varName, 'body', 'regex', expression),
          isHidden ? `HTML hidden input "${rawName}"` : `HTML input "${rawName}"`,
          isHidden || HTML_TOKEN_INPUT_PATTERN.test(rawName),
        )
      }
    }
  }

  const responseHeaders = event.snapshot?.response_headers
  if (responseHeaders) {
    for (const [headerName, headerValue] of Object.entries(responseHeaders)) {
      if (!headerValue) continue
      const lowerHeader = headerName.trim().toLowerCase()
      if (lowerHeader === 'set-cookie') {
        for (const line of headerValue.split('\n')) {
          const firstPair = line.split(';')[0]?.trim() || ''
          const eqIdx = firstPair.indexOf('=')
          if (eqIdx <= 0) continue
          const cookieName = firstPair.slice(0, eqIdx).trim()
          const cookieVal = firstPair.slice(eqIdx + 1).trim()
          const varName = sanitizeVariableName(cookieName)
          addCandidate(
            varName,
            cookieVal,
            mkExt(varName, 'header', 'regex', `${escapeRegExpLiteral(cookieName)}=([^;\\s]+)`),
            `Set-Cookie "${cookieName}"`,
            true,
          )
        }
      } else if (
        !NON_CORRELATION_HEADER_NAMES.has(lowerHeader) &&
        !TELEMETRY_HEADER_ID_PATTERN.test(lowerHeader) &&
        HEADER_TOKEN_KEY_PATTERN.test(headerName)
      ) {
        const varName = sanitizeVariableName(headerName.replace(/^x-/i, ''))
        addCandidate(
          varName,
          headerValue.trim(),
          mkExt(varName, 'header', 'header', headerName),
          `Response header "${headerName}"`,
          true,
        )
      }
    }
  }

  if (event.extractions) {
    for (const [name, value] of Object.entries(event.extractions)) {
      addCandidate(
        name,
        value,
        existingExtractors.find(ext => ext.name === name) ?? mkExt(name, 'body', 'jsonpath', `$.${name}`),
        `Extracted value "${name}"`,
        true,
      )
    }
  }

  return candidates
}

function collectTemplateVarNames(texts: Array<string | undefined>): string[] {
  const vars = new Set<string>()
  const pattern = /\{\{\s*var\.([A-Za-z0-9_.-]+)\s*\}\}/g
  for (const text of texts) {
    if (!text) continue
    for (const match of text.matchAll(pattern)) {
      vars.add(match[1])
    }
  }
  return [...vars]
}

/**
 * Walk all 3 lifecycle phases (init, actions, teardown) and nested container
 * steps (transaction, control_if, control_switch, control_loop, control_for_each,
 * control_try, control_parallel, and http_sequence child requests) to diagnose
 * correlation state and suggest extractor fixes across the full script lifecycle.
 */
export function diagnoseCorrelations(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null | undefined,
  events: ScriptReplayActionEvent[] | undefined,
): CorrelationDiffRow[] {
  if (!events || events.length === 0 || hasMultipleVUsers(events)) return []
  const walked = walkScriptSteps(script)
  const rows: CorrelationDiffRow[] = []
  const producedSoFar: ProducedTokenCandidate[] = []
  const availableVariables = new Set<string>()

  for (let eventIndex = 0; eventIndex < events.length; eventIndex++) {
    const event = events[eventIndex] as ReplayEventWithConcurrency
    if (!hasReplayObservationEvidence(event)) continue
    const resolved = resolveEventStepTarget(script, walked, event)
    if (!resolved) continue

    const { step, target } = resolved
    const stepLocationLabel = formatStepLocation(step)
    const actionDef = target ? targetActionOf(target) : undefined
    const existingExtractors = target
      ? target.kind === 'sequence_request'
        ? target.request.extractors || []
        : target.action.extractors || []
      : []

    const requestUrl = event.snapshot?.request_url || event.target || actionDef?.target || ''
    const requestBody = event.snapshot?.request_body ?? event.body ?? actionDef?.body
    const requestHeaders: Record<string, string> = {
      ...(actionDef?.headers || {}),
      ...(event.headers || {}),
      ...(event.snapshot?.request_headers || {}),
    }
    const enabledHeaderList = Array.isArray(actionDef?.header_list)
      ? actionDef!.header_list!.filter(h => isRecord(h) && h.enabled !== false)
      : []

    const actionName = event.action_name || actionDef?.name || `${eventHttpMethod(event, actionDef)} ${requestUrl}`
    const failedExtractors = parseFailedExtractors(event, existingExtractors)
    const failedExtractorNames = new Set(failedExtractors.map(item => item.name))

    const extractedVariables = [
      ...new Set([
        ...existingExtractors.map(ext => ext.name).filter(Boolean),
        ...Object.keys(event.extractions || {}),
      ]),
    ]
    const observedExtractions: Record<string, string> = { ...(event.extractions || {}) }

    const authoredAndRuntimeTexts: Array<string | undefined> = [
      actionDef?.target,
      actionDef?.body,
      ...(actionDef?.headers ? Object.values(actionDef.headers) : []),
      ...enabledHeaderList.map(h => h.value),
      requestUrl,
      requestBody,
      ...Object.values(requestHeaders),
    ]

    const referencedVars = collectTemplateVarNames(authoredAndRuntimeTexts)
    const unresolvedSet = new Set<string>(event.diagnosis?.unresolved_variables || [])
    for (const varName of referencedVars) {
      if (!availableVariables.has(varName)) {
        unresolvedSet.add(varName)
      }
    }

    const suggestedFixes: SuggestedExtractorFix[] = []

    const pushSuggestedFix = (
      producer: ProducedTokenCandidate,
      variableName: string,
      extractor: ScriptExtractorDefinition,
      preposition: 'before' | 'for',
      matchKind: 'unresolved_variable' | 'literal_reuse',
      consumerSurfaceLabel?: string,
    ) => {
      suggestedFixes.push({
        actionIndex: producer.step.actionIndex,
        step: producer.step,
        stepLocationLabel: producer.stepLocationLabel,
        extractor,
        failingActionIndex: step.actionIndex,
        failingStep: step,
        failingStepLocationLabel: stepLocationLabel,
        variableName,
        sampleValue: producer.value,
        producerSurfaceLabel: producer.producerSurfaceLabel,
        consumerSurfaceLabel,
        matchKind,
        producerActionName: producer.actionName,
        consumerActionName: actionName,
        reason: `Extract ${variableName} from ${producer.stepLocationLabel} ${preposition} ${stepLocationLabel}.`,
      })
    }

    const reversedProducers = [...producedSoFar].reverse()
    for (const unresolvedVar of unresolvedSet) {
      const matchingProducer = reversedProducers.find(candidate => candidate.variableName === unresolvedVar)
      if (matchingProducer && !matchingProducer.alreadyExtracted) {
        const matchedSurface = findStructuredRequestMatch(
          matchingProducer.value,
          requestUrl,
          requestBody,
          requestHeaders,
          enabledHeaderList,
        )
        pushSuggestedFix(
          matchingProducer,
          unresolvedVar,
          { ...matchingProducer.extractor, name: unresolvedVar },
          'before',
          'unresolved_variable',
          matchedSurface || `Template {{var.${unresolvedVar}}}`,
        )
      }
    }

    for (const producer of producedSoFar) {
      if (producer.alreadyExtracted) continue
      if (suggestedFixes.some(fix => sameStepRef(fix.step, producer.step) && fix.variableName === producer.variableName)) {
        continue
      }
      const consumerSurface = findStructuredRequestMatch(
        producer.value,
        requestUrl,
        requestBody,
        requestHeaders,
        enabledHeaderList,
      )
      if (consumerSurface) {
        pushSuggestedFix(
          producer,
          producer.variableName,
          producer.extractor,
          'for',
          'literal_reuse',
          consumerSurface,
        )
      }
    }

    const stepProduced = extractProducedTokens(step, stepLocationLabel, actionName, event, existingExtractors)
    for (const item of stepProduced) {
      if (item.alreadyExtracted && !(item.variableName in observedExtractions)) {
        observedExtractions[item.variableName] = item.value
      }
      const existingIdx = producedSoFar.findIndex(
        existing => sameStepRef(existing.step, item.step) && existing.variableName === item.variableName,
      )
      if (existingIdx >= 0) {
        producedSoFar[existingIdx] = item
      } else {
        producedSoFar.push(item)
      }
    }
    for (const varName of extractedVariables) {
      if (!failedExtractorNames.has(varName)) {
        availableVariables.add(varName)
      }
    }

    rows.push({
      actionIndex: step.actionIndex,
      step,
      stepLocationLabel,
      eventIndex,
      actionName,
      method: eventHttpMethod(event, actionDef),
      target: requestUrl,
      statusCode: event.snapshot?.response_status ?? event.status_code,
      success: event.success,
      ...(event.error_message ? { errorMessage: event.error_message } : {}),
      ...(typeof event.run_iteration === 'number' ? { runIteration: event.run_iteration } : {}),
      extractedVariables,
      observedExtractions,
      unresolvedVariables: [...unresolvedSet],
      ...(failedExtractors.length > 0 ? { failedExtractors } : {}),
      suggestedFixes,
    })
  }

  return rows
}

/**
 * Produce the grouped correlation diagnosis summary for the Recording diff UI:
 * elevates broken extractors (root causes), distinguishes upstream-blocked or
 * trimmed-evidence unresolved variables from truly missing extractors, and
 * groups repeated downstream token matches into single candidate cards.
 */
export function diagnoseReplaySummary(
  script: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null | undefined,
  events: ScriptReplayActionEvent[] | undefined,
  options?: { evidenceTrimmed?: boolean },
): ReplayCorrelationSummary {
  const evidenceTrimmed = Boolean(options?.evidenceTrimmed)
  if (!events || events.length === 0) {
    return {
      rows: [],
      brokenExtractors: [],
      unresolvedVariables: [],
      groupedCandidates: [],
      cleanStepCount: 0,
      actionableCount: 0,
      multiVUserSkipped: false,
      evidenceTrimmed,
    }
  }
  if (hasMultipleVUsers(events)) {
    return {
      rows: [],
      brokenExtractors: [],
      unresolvedVariables: [],
      groupedCandidates: [],
      cleanStepCount: 0,
      actionableCount: 0,
      multiVUserSkipped: true,
      evidenceTrimmed,
    }
  }

  const walked = walkScriptSteps(script)
  const stepOrderIndex = new Map<string, number>()
  const authoredExtractors = new Map<
    string,
    Array<{ step: ScriptStepRef; stepLocationLabel: string; actionName: string; extractor: ScriptExtractorDefinition }>
  >()
  walked.forEach((target, idx) => {
    const key = stepIdentityKey(target.step)
    stepOrderIndex.set(key, idx)
    const actionName = targetActionOf(target).name || formatStepLocation(target.step)
    const locationLabel = formatStepLocation(target.step)
    for (const ext of target.extractors) {
      if (!ext?.name) continue
      const list = authoredExtractors.get(ext.name) || []
      list.push({ step: target.step, stepLocationLabel: locationLabel, actionName, extractor: ext })
      authoredExtractors.set(ext.name, list)
    }
  })

  const rows = diagnoseCorrelations(script, events)
  const brokenExtractors: BrokenExtractorFinding[] = []
  const brokenKeys = new Set<string>()
  const failedStepsByKey = new Map<
    string,
    { eventIndex: number; step: ScriptStepRef; stepLocationLabel: string; actionName: string; reason?: string }
  >()
  let firstFailure:
    | { eventIndex: number; step: ScriptStepRef; stepLocationLabel: string; actionName: string; reason?: string }
    | undefined

  for (const row of rows) {
    const rowStep = row.step ?? { phase: 'action' as const, actionIndex: row.actionIndex }
    const rowStepKey = stepIdentityKey(rowStep)
    const rowLoc = row.stepLocationLabel || formatStepLocation(rowStep)
    const evIdx = row.eventIndex ?? 0

    if (!row.success) {
      const failureInfo = {
        eventIndex: evIdx,
        step: rowStep,
        stepLocationLabel: rowLoc,
        actionName: row.actionName,
        reason: row.errorMessage || (typeof row.statusCode === 'number' ? `HTTP ${row.statusCode}` : 'Step failed'),
      }
      if (!firstFailure) firstFailure = failureInfo
      if (!failedStepsByKey.has(rowStepKey)) failedStepsByKey.set(rowStepKey, failureInfo)
    }

    for (const failedExt of row.failedExtractors || []) {
      const key = `${rowStepKey}:${failedExt.name}`
      if (brokenKeys.has(key)) continue
      brokenKeys.add(key)
      brokenExtractors.push({
        key,
        eventIndex: evIdx,
        actionIndex: row.actionIndex,
        step: rowStep,
        stepLocationLabel: rowLoc,
        actionName: row.actionName,
        method: row.method,
        statusCode: row.statusCode,
        extractorName: failedExt.name,
        extractor: failedExt.extractor,
        errorMessage: failedExt.errorMessage,
      })
    }
  }

  const candidateMap = new Map<
    string,
    {
      candidate: GroupedCorrelationCandidate
      consumerKeys: Set<string>
    }
  >()
  const candidateVariableNames = new Set<string>()

  for (const row of rows) {
    const consumerStep = row.step ?? { phase: 'action' as const, actionIndex: row.actionIndex }
    const consumerLoc = row.stepLocationLabel || formatStepLocation(consumerStep)
    const evIdx = row.eventIndex ?? 0

    for (const fix of row.suggestedFixes) {
      const producerStep = fix.step ?? { phase: 'action' as const, actionIndex: fix.actionIndex }
      const producerLoc = fix.stepLocationLabel || formatStepLocation(producerStep)
      const groupKey = [
        stepIdentityKey(producerStep),
        fix.variableName,
        fix.extractor.source || '',
        fix.extractor.type || '',
        fix.extractor.expression || '',
      ].join('\u0000')
      candidateVariableNames.add(fix.variableName)

      let entry = candidateMap.get(groupKey)
      if (!entry) {
        entry = {
          candidate: {
            key: groupKey,
            variableName: fix.variableName,
            producerActionIndex: producerStep.actionIndex,
            producerStep,
            producerStepLocationLabel: producerLoc,
            producerActionName: fix.producerActionName || producerLoc,
            producerSurfaceLabel: fix.producerSurfaceLabel,
            sampleValue: fix.sampleValue,
            fixesUnresolvedVariable: fix.matchKind === 'unresolved_variable',
            extractor: fix.extractor,
            fix,
            consumers: [],
          },
          consumerKeys: new Set<string>(),
        }
        candidateMap.set(groupKey, entry)
      } else if (fix.matchKind === 'unresolved_variable') {
        entry.candidate.fixesUnresolvedVariable = true
      }

      const consumerKey = `${stepIdentityKey(consumerStep)}:${fix.consumerSurfaceLabel || ''}`
      if (!entry.consumerKeys.has(consumerKey)) {
        entry.consumerKeys.add(consumerKey)
        entry.candidate.consumers.push({
          eventIndex: evIdx,
          actionIndex: consumerStep.actionIndex,
          step: consumerStep,
          stepLocationLabel: consumerLoc,
          actionName: row.actionName,
          method: row.method,
          statusCode: row.statusCode,
          success: row.success,
          consumerSurfaceLabel: fix.consumerSurfaceLabel,
          runIteration: row.runIteration,
        })
      }
    }
  }

  const groupedCandidates = [...candidateMap.values()].map(entry => entry.candidate)

  const unresolvedAgg = new Map<
    string,
    {
      affectedSteps: UnresolvedVariableStepRef[]
      seenStepKeys: Set<string>
    }
  >()
  for (const row of rows) {
    const rowStep = row.step ?? { phase: 'action' as const, actionIndex: row.actionIndex }
    const rowStepKey = stepIdentityKey(rowStep)
    const rowLoc = row.stepLocationLabel || formatStepLocation(rowStep)
    const evIdx = row.eventIndex ?? 0
    for (const varName of row.unresolvedVariables) {
      let bucket = unresolvedAgg.get(varName)
      if (!bucket) {
        bucket = { affectedSteps: [], seenStepKeys: new Set<string>() }
        unresolvedAgg.set(varName, bucket)
      }
      if (!bucket.seenStepKeys.has(rowStepKey)) {
        bucket.seenStepKeys.add(rowStepKey)
        bucket.affectedSteps.push({
          eventIndex: evIdx,
          actionIndex: rowStep.actionIndex,
          step: rowStep,
          stepLocationLabel: rowLoc,
          actionName: row.actionName,
          statusCode: row.statusCode,
          success: row.success,
        })
      }
    }
  }

  const unresolvedVariables: UnresolvedVariableFinding[] = []
  for (const [variableName, bucket] of unresolvedAgg.entries()) {
    const authored = authoredExtractors.get(variableName) || []
    if (authored.length > 0) {
      const failedAuthored = authored
        .map(item => failedStepsByKey.get(stepIdentityKey(item.step)))
        .find(Boolean)
      const firstFailureOrder = firstFailure ? stepOrderIndex.get(stepIdentityKey(firstFailure.step)) : undefined
      const maxAuthoredOrder = Math.max(
        ...authored.map(item => stepOrderIndex.get(stepIdentityKey(item.step)) ?? -1),
      )
      const blockedEarlier =
        failedAuthored ||
        (firstFailure && (firstFailureOrder === undefined || maxAuthoredOrder < 0 || firstFailureOrder <= maxAuthoredOrder)
          ? firstFailure
          : undefined)

      const status: UnresolvedVariableStatus =
        !failedAuthored && evidenceTrimmed && !blockedEarlier
          ? 'evidence_trimmed'
          : 'blocked_by_upstream_failure'

      unresolvedVariables.push({
        key: `unresolved:${variableName}`,
        variableName,
        status,
        authoredOnSteps: authored.map(item => ({
          step: item.step,
          stepLocationLabel: item.stepLocationLabel,
          actionName: item.actionName,
        })),
        blockedBy: blockedEarlier,
        affectedSteps: bucket.affectedSteps,
      })
      continue
    }

    if (candidateVariableNames.has(variableName)) {
      continue
    }

    unresolvedVariables.push({
      key: `unresolved:${variableName}`,
      variableName,
      status: 'missing_extractor',
      authoredOnSteps: [],
      affectedSteps: bucket.affectedSteps,
    })
  }

  const cleanStepCount = rows.filter(
    row =>
      row.success &&
      (row.failedExtractors?.length ?? 0) === 0 &&
      row.unresolvedVariables.length === 0 &&
      row.suggestedFixes.length === 0,
  ).length

  const actionableCount =
    brokenExtractors.length +
    unresolvedVariables.filter(item => item.status === 'missing_extractor').length +
    groupedCandidates.length

  return {
    rows,
    brokenExtractors,
    unresolvedVariables,
    groupedCandidates,
    cleanStepCount,
    actionableCount,
    multiVUserSkipped: false,
    evidenceTrimmed,
  }
}

interface HarHeader { name?: string; value?: string }
interface HarEntry {
  _resourceType?: string
  request?: { method?: string; url?: string; postData?: { text?: string; encoding?: string }; headers?: HarHeader[] }
  response?: { status?: number; content?: { text?: string; mimeType?: string; encoding?: string }; headers?: HarHeader[] }
}

export interface HarToStepsLimits {
  maxEntries?: number
  maxDecodedChars?: number
}

export class HarToStepsLimitError extends Error {
  readonly kind: 'entries' | 'decoded_content'

  constructor(kind: 'entries' | 'decoded_content', message: string) {
    super(message)
    this.name = 'HarToStepsLimitError'
    this.kind = kind
  }
}

const STATIC_RESOURCE_TYPES = new Set(['image', 'stylesheet', 'font', 'media', 'script', 'manifest'])
const STATIC_MIME_PREFIXES = ['image/', 'font/', 'text/css', 'audio/', 'video/', 'application/javascript', 'text/javascript']
const STATIC_URL_EXTENSIONS = ['.css', '.js', '.mjs', '.map', '.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.ico', '.woff', '.woff2', '.ttf', '.eot', '.otf', '.mp4', '.webm', '.mp3', '.wav']

function headerArrayToMap(headers?: HarHeader[]): Record<string, string> | undefined {
  if (!Array.isArray(headers) || headers.length === 0) return undefined
  const map: Record<string, string> = {}
  const canonicalNames = new Map<string, string>()
  for (const header of headers) {
    if (!header.name) continue
    const normalized = header.name.toLowerCase()
    const existingName = canonicalNames.get(normalized)
    if (!existingName) {
      canonicalNames.set(normalized, header.name)
      map[header.name] = header.value ?? ''
      continue
    }
    // Correlation detection treats each newline-delimited value as one header
    // occurrence. Comma-folding is lossy (and invalid for Set-Cookie), while a
    // newline keeps every repeated occurrence independently diagnosable.
    map[existingName] += '\n' + (header.value ?? '')
  }
  return map
}

function isStaticAsset(entry: HarEntry): boolean {
  const method = (entry.request?.method || '').trim().toUpperCase()
  if (method && method !== 'GET' && method !== 'HEAD') return false
  const resourceType = (entry._resourceType || '').toLowerCase()
  if (resourceType && STATIC_RESOURCE_TYPES.has(resourceType)) return true
  const mime = (entry.response?.content?.mimeType || '').toLowerCase().split(';')[0].trim()
  if (STATIC_MIME_PREFIXES.some(prefix => mime.startsWith(prefix))) return true
  let path = entry.request?.url || ''
  try {
    const url = new URL(path, 'https://example.invalid')
    path = url.pathname
  } catch {
    // Keep the raw path for suffix checks.
  }
  const lowerPath = path.toLowerCase()
  return STATIC_URL_EXTENSIONS.some(ext => lowerPath.endsWith(ext))
}

function decodeHARText(text?: string, encoding?: string): string | undefined {
  if (text === undefined) return undefined
  if ((encoding || '').trim().toLowerCase() !== 'base64') return text
  try {
    const compact = text.replace(/\s+/g, '')
    const binary = atob(compact)
    const bytes = Uint8Array.from(binary, char => char.charCodeAt(0))
    return new TextDecoder().decode(bytes)
  } catch {
    return text
  }
}

/**
 * Parse a HAR document into correlation steps (the recorded side of the
 * fallback path), filtering out static assets so the sequence aligns with a
 * script's meaningful actions. Exported for tests.
 */
export function harToSteps(har: unknown, limits: HarToStepsLimits = {}): CorrelationStep[] {
  const log = (har as { log?: { entries?: unknown } } | null)?.log
  const entries = Array.isArray(log?.entries) ? (log!.entries as HarEntry[]) : []
  if (typeof limits.maxEntries === 'number' && entries.length > limits.maxEntries) {
    throw new HarToStepsLimitError('entries', `HAR contains more than ${limits.maxEntries} entries`)
  }
  const steps: CorrelationStep[] = []
  let decodedChars = 0
  const chargeDecodedContent = (value: string | undefined) => {
    if (value === undefined) return value
    decodedChars += value.length
    if (typeof limits.maxDecodedChars === 'number' && decodedChars > limits.maxDecodedChars) {
      throw new HarToStepsLimitError('decoded_content', `HAR decoded content exceeds ${limits.maxDecodedChars} characters`)
    }
    return value
  }
  const chargeHeaders = (headers?: HarHeader[]) => {
    if (!headers) return
    for (const header of headers) {
      chargeDecodedContent(header.name)
      chargeDecodedContent(header.value)
    }
  }
  let id = 0
  for (const entry of entries) {
    if (isStaticAsset(entry)) continue
    const requestBody = chargeDecodedContent(decodeHARText(entry.request?.postData?.text, entry.request?.postData?.encoding))
    const responseBody = chargeDecodedContent(decodeHARText(entry.response?.content?.text, entry.response?.content?.encoding))
    chargeDecodedContent(entry.request?.url)
    chargeHeaders(entry.request?.headers)
    chargeHeaders(entry.response?.headers)
    steps.push({
      id: id++,
      request_url: entry.request?.url,
      request_body: requestBody,
      request_headers: headerArrayToMap(entry.request?.headers),
      response_body: responseBody,
      response_headers: headerArrayToMap(entry.response?.headers),
      response_status: entry.response?.status,
    })
  }
  return steps
}
