import type { DashboardAuthStatus } from '../types/auth'
import type {
  BrowserReplayReport,
  ScriptDebugLogLevel,
  ScriptDebugSavedRunClientContext,
  ScriptDebugSavedRunEvidenceResponse,
  ScriptDebugSavedRunHeader,
  ScriptDebugSavedRunMeta,
  ScriptDebugSavedRunTransactionDef,
  ScriptDebugSession,
  ScriptDebugSingleUserHeader,
  ScriptDebugTrimmedCounts,
} from '../types/replay'
import type { DebugCompletionSnapshot } from './debugCompletionModel'
import { sessionOverridePaths } from './debugSessionOverrides'
import type { DebugTransactionDefinition } from './debugTransactionModel'
import type { DebugRunRecord } from './debuggerExperience'
import { DEFAULT_REPLAY_OPTIONS, type ReplayOptionsState } from './scriptEditorState'

export const SINGLE_USER_SAVE_DISCLOSURE =
  'Saves what this run showed, including runtime values. Secret-store values stay hidden. Project editors can open it for 90 days.'

export const DRAFT_SAVE_DISABLED_REASON = 'Save the script to keep runs; export is available'

export const EXPIRED_SAVE_DISABLED_REASON =
  'This debug session is no longer in server memory; export is still available in this tab.'

const EDITOR_GLOBAL_ROLES = new Set(['editor', 'project_admin', 'system_admin'])
const EDITOR_PROJECT_ROLES = new Set(['editor', 'project_admin'])

function hasAllowedRole(roles: readonly string[] | undefined, allowed: ReadonlySet<string>): boolean {
  if (!Array.isArray(roles)) return false
  return roles.some(role => allowed.has(role.trim().toLowerCase()))
}

/**
 * Mirrors route_access_profiles.go (`scopedEditorRouteAccess`): viewers see saved
 * run headers only; project editors, project admins, and system admins can save,
 * inspect evidence, export, and delete saved runs.
 */
export function canEditProjectDebugRuns(
  auth: DashboardAuthStatus | null | undefined,
  projectId?: string | null,
): boolean {
  if (!auth || !auth.enabled || auth.mode === 'disabled') return true
  if (!auth.authenticated) return false
  if (auth.mode === 'dev' && auth.dev_view_mode === 'user' && !auth.user) return false
  if (hasAllowedRole(auth.user?.global_roles, EDITOR_GLOBAL_ROLES)) return true
  const trimmedProject = (projectId || '').trim()
  if (trimmedProject && hasAllowedRole(auth.user?.project_roles?.[trimmedProject], EDITOR_PROJECT_ROLES)) {
    return true
  }
  return false
}

function padTwo(value: number): string {
  return String(value).padStart(2, '0')
}

const utf8Encoder = new TextEncoder()

export function utf8ByteLength(text: string): number {
  return utf8Encoder.encode(text).length
}

export function truncateUtf8ToMaxBytes(text: string, maxBytes: number): string {
  if (maxBytes <= 0 || !text) return ''
  if (utf8ByteLength(text) <= maxBytes) return text
  let bytes = 0
  let result = ''
  for (const ch of text) {
    const chBytes = utf8ByteLength(ch)
    if (bytes + chBytes > maxBytes) break
    result += ch
    bytes += chBytes
  }
  return result.trim()
}

export function formatSavedRunDefaultName(scriptName: string, now = new Date()): string {
  const base = (scriptName || '').trim() || 'Script debug run'
  const stamp = `${now.getFullYear()}-${padTwo(now.getMonth() + 1)}-${padTwo(now.getDate())} ${padTwo(now.getHours())}:${padTwo(now.getMinutes())}`
  return truncateUtf8ToMaxBytes(`${base} · ${stamp}`, 256)
}

function sanitizeContextText(value: string | undefined, maxBytes: number): string | undefined {
  if (!value) return undefined
  let cleaned = ''
  for (const ch of value) {
    const code = ch.codePointAt(0) ?? 0
    if (code >= 0x20 && code !== 0x7f) {
      cleaned += ch
    }
  }
  const trimmed = cleaned.trim()
  if (!trimmed) return undefined
  const bounded = truncateUtf8ToMaxBytes(trimmed, maxBytes)
  return bounded || undefined
}

function sanitizeClientTransaction(node: DebugTransactionDefinition): ScriptDebugSavedRunTransactionDef {
  return {
    key: node.key,
    name: node.name,
    kind: node.kind,
    mode: node.mode,
    phase: node.phase,
    loopDepth: node.loopDepth,
    ...(node.location ? { location: { phase: node.location.phase, actionIndex: node.location.actionIndex, path: [...node.location.path] } } : {}),
    ...(node.start ? { start: { phase: node.start.phase, actionIndex: node.start.actionIndex, path: [...node.start.path] } } : {}),
    ...(node.end ? { end: { phase: node.end.phase, actionIndex: node.end.actionIndex, path: [...node.end.path] } } : {}),
    children: (node.children || []).map(sanitizeClientTransaction),
  }
}

function restoreTransactionDefinition(node: ScriptDebugSavedRunTransactionDef): DebugTransactionDefinition {
  const validPhase = node.phase === 'init' || node.phase === 'teardown' ? node.phase : 'action'
  const validKind: DebugTransactionDefinition['kind'] =
    node.kind === 'subtransaction' || node.kind === 'page' || node.kind === 'step' || node.kind === 'container'
      ? node.kind
      : 'transaction'
  const validMode: DebugTransactionDefinition['mode'] =
    node.mode === 'span' || node.mode === 'sequence' || node.mode === 'control' || node.mode === 'action' || node.mode === 'manual'
      ? node.mode
      : 'markers'
  const toLocation = (loc?: ScriptDebugSavedRunTransactionDef['location']) => {
    if (!loc) return undefined
    const locPhase: DebugTransactionDefinition['phase'] =
      loc.phase === 'init' || loc.phase === 'teardown' ? loc.phase : 'action'
    return {
      phase: locPhase,
      actionIndex: loc.actionIndex,
      path: Array.isArray(loc.path) ? [...loc.path] : [],
    }
  }
  return {
    key: node.key,
    name: node.name,
    kind: validKind,
    mode: validMode,
    phase: validPhase,
    loopDepth: node.loopDepth,
    ...(node.location ? { location: toLocation(node.location) } : {}),
    ...(node.start ? { start: toLocation(node.start) } : {}),
    ...(node.end ? { end: toLocation(node.end) } : {}),
    children: Array.isArray(node.children) ? node.children.map(restoreTransactionDefinition) : [],
  }
}

export interface BuildSavedRunClientContextInput {
  scriptName?: string
  target?: string
  failurePolicy?: string
  iterations?: number
  dataSourceCount?: number
  options?: ReplayOptionsState
  seedVariableNames?: readonly string[]
  transactions?: readonly DebugTransactionDefinition[]
  inputs?: DebugRunRecord['inputs']
  multiVUser?: boolean
}

/**
 * Builds the non-sensitive editor context allowed on `POST /script-debug/sessions/{id}/save`.
 * Keeps seed variable names and override paths only — never variable values, override values,
 * breakpoints, or script bodies.
 */
export function buildSavedRunClientContext(input: BuildSavedRunClientContextInput): ScriptDebugSavedRunClientContext {
  const scriptName = sanitizeContextText(input.scriptName, 256)
  const target = sanitizeContextText(input.target, 2048)
  const failurePolicy = sanitizeContextText(input.failurePolicy, 128)
  const iterations = typeof input.iterations === 'number' && Number.isFinite(input.iterations) && input.iterations > 0
    ? Math.trunc(input.iterations)
    : undefined
  const dataSourceCount = typeof input.dataSourceCount === 'number' && Number.isFinite(input.dataSourceCount) && input.dataSourceCount >= 0
    ? Math.trunc(input.dataSourceCount)
    : undefined

  const rawOverridePaths = input.options?.runtimeOverrides
    ? sessionOverridePaths(input.options.runtimeOverrides, Boolean(input.multiVUser))
    : []
  const overridePaths = Array.from(new Set(
    rawOverridePaths
      .map(path => sanitizeContextText(path, 256))
      .filter((path): path is string => Boolean(path)),
  )).slice(0, 500)

  const seedNames = Array.from(new Set(
    (input.seedVariableNames || [])
      .map(name => sanitizeContextText(name, 256))
      .filter((name): name is string => Boolean(name)),
  )).slice(0, 1000)

  const transactions = (input.transactions || []).map(sanitizeClientTransaction)
  const inputs = (input.inputs || []).slice(0, 500).map(item => ({
    name: item.name,
    source: item.source,
    selection: item.selection,
    ...(item.update ? { update: item.update } : {}),
    ...(typeof item.startRow === 'number' ? { startRow: item.startRow } : {}),
    ...(typeof item.seed === 'number' ? { seed: item.seed } : {}),
  }))

  const capture = input.options?.capture
  const afterFailure = input.options?.afterFailure
  return {
    ...(scriptName ? { script_name: scriptName } : {}),
    ...(target ? { target } : {}),
    ...(failurePolicy ? { failure_policy: failurePolicy } : {}),
    ...(iterations !== undefined ? { iterations } : {}),
    ...(dataSourceCount !== undefined ? { data_source_count: dataSourceCount } : {}),
    ...(capture === 'diagnostic' || capture === 'errors' || capture === 'script' ? { capture } : {}),
    ...(typeof input.options?.networkTrace === 'boolean' ? { network_trace: input.options.networkTrace } : {}),
    ...(typeof input.options?.ignoreThinkTime === 'boolean' ? { ignore_think_time: input.options.ignoreThinkTime } : {}),
    ...(afterFailure === 'test-run' || afterFailure === 'continue' || afterFailure === 'stop' ? { after_failure: afterFailure } : {}),
    ...(seedNames.length > 0 ? { seed_variable_names: seedNames } : {}),
    ...(overridePaths.length > 0 ? { runtime_override_paths: overridePaths } : {}),
    ...(transactions.length > 0 ? { transactions } : {}),
    ...(inputs.length > 0 ? { inputs } : {}),
  }
}

export function extractSingleUserHeader(
  header: ScriptDebugSavedRunHeader['header'] | null | undefined,
): ScriptDebugSingleUserHeader | null {
  if (!header || typeof header !== 'object') return null
  const candidate = header as Partial<ScriptDebugSingleUserHeader>
  if (typeof candidate.outcome !== 'string' && typeof candidate.evidence_trimmed !== 'boolean') return null
  return candidate as ScriptDebugSingleUserHeader
}

export function formatTrimmedEvidenceCounts(counts?: ScriptDebugTrimmedCounts | null): string {
  if (!counts) return ''
  const parts: string[] = []
  const plural = (n: number | undefined, singular: string, pluralWord: string) => {
    if (typeof n === 'number' && n > 0) parts.push(`${n} ${n === 1 ? singular : pluralWord}`)
  }
  plural(counts.screenshots, 'screenshot', 'screenshots')
  plural(counts.html, 'HTML snapshot', 'HTML snapshots')
  plural(counts.network_bodies, 'network body', 'network bodies')
  plural(counts.snapshots, 'snapshot', 'snapshots')
  plural(counts.raw_output_lines, 'raw output line', 'raw output lines')
  plural(counts.debug_logs, 'debug log', 'debug logs')
  plural(counts.compacted_events, 'compacted event', 'compacted events')
  plural(counts.dropped_passing_events, 'dropped passing event', 'dropped passing events')
  plural(counts.dropped_failed_events, 'dropped failed event', 'dropped failed events')
  plural(counts.dropped_logs, 'dropped log', 'dropped logs')
  return parts.join(', ')
}

export function formatTrimmedEvidenceNotice(counts?: ScriptDebugTrimmedCounts | null): string {
  const details = formatTrimmedEvidenceCounts(counts)
  return details
    ? `Some evidence was trimmed when this run was saved (${details}).`
    : 'Some evidence was trimmed when this run was saved.'
}

export function formatSavedRunKindLabel(run: Pick<ScriptDebugSavedRunHeader, 'mode' | 'vusers'>): string {
  if (run.mode === 'script_debug' || run.vusers <= 1) return '1 VUser'
  return `${run.vusers} VUsers`
}

export function formatSavedRunOutcomeLabel(outcome: string): 'Passed' | 'Failed' | 'Stopped' {
  switch ((outcome || '').trim().toLowerCase()) {
    case 'failed':
      return 'Failed'
    case 'stopped':
      return 'Stopped'
    default:
      return 'Passed'
  }
}

export interface ReconstructedSingleUserSavedRun {
  detail: ScriptDebugSavedRunMeta
  singleHeader: ScriptDebugSingleUserHeader | null
  session: ScriptDebugSession
  report: BrowserReplayReport
  snapshot: DebugCompletionSnapshot
  record: DebugRunRecord
}

function normalizeLogLevel(level?: string): ScriptDebugLogLevel {
  if (level === 'trace' || level === 'debug' || level === 'info' || level === 'warn' || level === 'error') {
    return level
  }
  return DEFAULT_REPLAY_OPTIONS.logLevel
}

export function reconstructSingleUserSavedRun(
  detail: ScriptDebugSavedRunMeta,
  evidenceResp: ScriptDebugSavedRunEvidenceResponse,
): ReconstructedSingleUserSavedRun {
  const rawSession = (evidenceResp.evidence?.session || {}) as Partial<ScriptDebugSession>
  const clientCtx = evidenceResp.client_context || undefined
  const rawReport = (rawSession.report || null) as Partial<BrowserReplayReport> | null
  const sessionEvents = Array.isArray(rawSession.events)
    ? rawSession.events
    : (Array.isArray(rawReport?.events) ? rawReport.events : [])
  const reportEvents = Array.isArray(rawReport?.events) ? rawReport.events : sessionEvents
  const group = rawReport?.group || rawSession.group || (typeof detail.config?.group === 'string' ? detail.config.group : '') || 'default'
  const protocol = rawReport?.protocol || rawSession.protocol || detail.protocol || 'http'
  const startedAt = rawReport?.started_at || rawSession.started_at || detail.started_at
  const completedAt = rawReport?.completed_at || rawSession.completed_at || detail.completed_at
  const status: ScriptDebugSession['status'] =
    rawSession.status ||
    (detail.outcome === 'stopped' ? 'stopped' : detail.outcome === 'failed' ? 'failed' : 'completed')

  const report: BrowserReplayReport = {
    ...(rawReport || {}),
    replay_session_id: rawReport?.replay_session_id || rawSession.id || detail.source_session_id,
    group,
    protocol,
    started_at: startedAt,
    completed_at: completedAt,
    success: typeof rawReport?.success === 'boolean' ? rawReport.success : detail.outcome === 'passed',
    stopped: typeof rawReport?.stopped === 'boolean' ? rawReport.stopped : detail.outcome === 'stopped',
    events: reportEvents,
  }

  const session: ScriptDebugSession = {
    ...rawSession,
    id: rawSession.id || detail.source_session_id || detail.id,
    mode: rawSession.mode || detail.mode || 'script_debug',
    script_id: rawSession.script_id || detail.script_id,
    project_id: rawSession.project_id || detail.project_id,
    status,
    group,
    protocol,
    log_level: normalizeLogLevel(rawSession.log_level || (typeof detail.config?.log_level === 'string' ? detail.config.log_level : undefined)),
    started_at: startedAt,
    completed_at: completedAt,
    current_event_index: typeof rawSession.current_event_index === 'number' ? rawSession.current_event_index : reportEvents.length,
    events: sessionEvents,
    logs: Array.isArray(rawSession.logs) ? rawSession.logs : [],
    raw_output: Array.isArray(rawSession.raw_output) ? rawSession.raw_output : [],
    report,
  }

  const transactions = clientCtx
    ? (Array.isArray(clientCtx.transactions) ? clientCtx.transactions.map(restoreTransactionDefinition) : [])
    : undefined
  const scriptName = clientCtx?.script_name || detail.name
  const iterations = clientCtx?.iterations || detail.iterations || 1
  const capture = clientCtx?.capture
  const afterFailure = clientCtx?.after_failure
  const options: ReplayOptionsState = {
    ...DEFAULT_REPLAY_OPTIONS,
    groupName: group,
    logLevel: session.log_level,
    ignoreThinkTime: typeof clientCtx?.ignore_think_time === 'boolean' ? clientCtx.ignore_think_time : true,
    capture: capture === 'diagnostic' || capture === 'errors' || capture === 'script' ? capture : DEFAULT_REPLAY_OPTIONS.capture,
    networkTrace: typeof clientCtx?.network_trace === 'boolean' ? clientCtx.network_trace : true,
    afterFailure: afterFailure === 'test-run' || afterFailure === 'continue' || afterFailure === 'stop' ? afterFailure : DEFAULT_REPLAY_OPTIONS.afterFailure,
    variablesText: DEFAULT_REPLAY_OPTIONS.variablesText,
    runtimeOverrides: undefined,
    runId: '',
  }

  const singleHeader = extractSingleUserHeader(evidenceResp.header ?? detail.header)

  const snapshot: DebugCompletionSnapshot = {
    key: `saved:${detail.id}`,
    scriptName,
    draft: false,
    ...(transactions ? { transactions } : {}),
    report,
    session,
  }

  const record: DebugRunRecord = {
    id: `saved:${detail.id}`,
    scriptName,
    report,
    options,
    breakpoints: [],
    target: clientCtx?.target || '',
    draft: false,
    ...(typeof clientCtx?.data_source_count === 'number' ? { dataSourceCount: clientCtx.data_source_count } : {}),
    failurePolicy: clientCtx?.failure_policy || (detail.config?.continue_on_error ? 'Continue' : 'Stop'),
    ...(Array.isArray(clientCtx?.inputs) ? { inputs: clientCtx.inputs.map(item => ({ ...item })) } : {}),
    iterations,
    ...(transactions ? { transactions } : {}),
    ...(detail.script_content_hash ? { contentHash: detail.script_content_hash } : {}),
  }

  return {
    detail,
    singleHeader,
    session,
    report,
    snapshot,
    record,
  }
}
