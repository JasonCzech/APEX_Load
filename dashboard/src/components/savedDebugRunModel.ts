import type { DashboardAuthStatus } from '../types/auth'
import type {
  BrowserReplayEvent,
  BrowserReplayReport,
  ScriptDebugConcurrencyOptions,
  ScriptDebugConcurrencySavedHeader,
  ScriptDebugConcurrencySummary,
  ScriptDebugConcurrencyTrimmedCounts,
  ScriptDebugLogEntry,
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

export const CONCURRENCY_SAVE_DISCLOSURE =
  'Saves the summary, sampled VUser events, failures, and logs, re-scrubbed for secrets. Raw HAR and unsampled logs stay in session export only. Project editors can open it for 90 days.'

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

function formatCountParts(entries: Array<[number | undefined, string, string]>): string {
  const parts: string[] = []
  for (const [count, singular, pluralWord] of entries) {
    if (typeof count === 'number' && count > 0) {
      parts.push(`${count} ${count === 1 ? singular : pluralWord}`)
    }
  }
  return parts.join(', ')
}

function formatTrimmedNoticeFromDetails(details: string): string {
  return details
    ? `Some evidence was trimmed when this run was saved (${details}).`
    : 'Some evidence was trimmed when this run was saved.'
}

export function formatTrimmedEvidenceCounts(counts?: ScriptDebugTrimmedCounts | null): string {
  return counts
    ? formatCountParts([
        [counts.screenshots, 'screenshot', 'screenshots'],
        [counts.html, 'HTML snapshot', 'HTML snapshots'],
        [counts.network_bodies, 'network body', 'network bodies'],
        [counts.snapshots, 'snapshot', 'snapshots'],
        [counts.raw_output_lines, 'raw output line', 'raw output lines'],
        [counts.debug_logs, 'debug log', 'debug logs'],
        [counts.compacted_events, 'compacted event', 'compacted events'],
        [counts.dropped_passing_events, 'dropped passing event', 'dropped passing events'],
        [counts.dropped_failed_events, 'dropped failed event', 'dropped failed events'],
        [counts.dropped_logs, 'dropped log', 'dropped logs'],
      ])
    : ''
}

export function formatTrimmedEvidenceNotice(counts?: ScriptDebugTrimmedCounts | null): string {
  return formatTrimmedNoticeFromDetails(formatTrimmedEvidenceCounts(counts))
}

function finiteNumber(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

export function extractConcurrencyHeader(header: unknown): ScriptDebugConcurrencySavedHeader | null {
  if (!header || typeof header !== 'object') return null
  const candidate = header as Partial<ScriptDebugConcurrencySavedHeader>
  if (
    finiteNumber(candidate.vusers) === null ||
    finiteNumber(candidate.iterations) === null ||
    finiteNumber(candidate.error_rate) === null
  ) {
    return null
  }
  return candidate as ScriptDebugConcurrencySavedHeader
}

export function formatConcurrencyTrimmedEvidenceCounts(counts?: ScriptDebugConcurrencyTrimmedCounts | null): string {
  return counts
    ? formatCountParts([
        [counts.dropped_sampled_success_events, 'sampled passing event', 'sampled passing events'],
        [counts.dropped_info_debug_logs, 'info/debug log', 'info/debug logs'],
        [counts.dropped_non_sample_failure_events, 'non-sample failure event', 'non-sample failure events'],
        [counts.dropped_error_warn_logs, 'error/warn log', 'error/warn logs'],
        [counts.dropped_sample_failure_events, 'sample failure event', 'sample failure events'],
      ])
    : ''
}

export function formatConcurrencyTrimmedEvidenceNotice(counts?: ScriptDebugConcurrencyTrimmedCounts | null): string {
  return formatTrimmedNoticeFromDetails(formatConcurrencyTrimmedEvidenceCounts(counts))
}

export function formatSavedRunKindLabel(run: Pick<ScriptDebugSavedRunHeader, 'mode' | 'vusers'>): string {
  const vusers = finiteNumber(run.vusers)
  if (run.mode === 'script_debug' || (vusers !== null && vusers <= 1)) return '1 VUser'
  if (vusers === null) return run.mode === 'concurrency' ? 'Multi-VUser' : '1 VUser'
  return `${vusers} VUsers`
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

export type SavedRunRevisionStatus = 'current' | 'modified' | 'older' | 'unknown'

export interface SavedRunRevisionContext {
  baselineRevision?: string | null
  scriptDirty?: boolean
}

export function classifySavedRunRevision(
  run: Pick<ScriptDebugSavedRunHeader, 'script_content_revision'>,
  ctx: SavedRunRevisionContext,
): SavedRunRevisionStatus {
  const runRevision = (run.script_content_revision || '').trim()
  const baselineRevision = (ctx.baselineRevision || '').trim()
  if (!runRevision || !baselineRevision) return 'unknown'
  if (runRevision !== baselineRevision) return 'older'
  if (ctx.scriptDirty) return 'modified'
  return 'current'
}

export function formatSavedRunRevisionLabel(status: SavedRunRevisionStatus): string {
  switch (status) {
    case 'current':
      return 'Matches current script'
    case 'modified':
      return 'Script has unsaved edits'
    case 'older':
      return 'Earlier script revision'
    default:
      return 'Revision unavailable'
  }
}

export function formatSavedRunMetricsSummary(run: ScriptDebugSavedRunHeader): string {
  const singleHeader = run.mode === 'script_debug' ? extractSingleUserHeader(run.header) : null
  if (singleHeader) {
    const passed = finiteNumber(singleHeader.passed_actions)
    const failed = finiteNumber(singleHeader.failed_actions)
    const iters = finiteNumber(singleHeader.iterations) ?? finiteNumber(run.iterations) ?? 1
    if (passed !== null || failed !== null) {
      const base = `${(passed ?? 0).toLocaleString()} passed, ${(failed ?? 0).toLocaleString()} failed`
      return iters > 1 ? `${base} · ${iters.toLocaleString()} iterations` : base
    }
    const iterLabel = iters === 1 ? 'iteration' : 'iterations'
    return `${iters.toLocaleString()} ${iterLabel}`
  }
  const concurrencyHeader = run.mode === 'concurrency' ? extractConcurrencyHeader(run.header) : null
  if (concurrencyHeader) {
    const errPct = Math.max(0, concurrencyHeader.error_rate * 100)
    const errLabel = errPct === 0
      ? '0% errors'
      : `${errPct < 0.1 ? errPct.toFixed(2) : errPct.toFixed(1)}% errors`
    const iterLabel = concurrencyHeader.iterations === 1 ? 'iteration' : 'iterations'
    return `${concurrencyHeader.iterations.toLocaleString()} ${iterLabel}, ${errLabel}`
  }
  const iters = finiteNumber(run.iterations) ?? 0
  const iterLabel = iters === 1 ? 'iteration' : 'iterations'
  return `${iters.toLocaleString()} ${iterLabel}`
}

export function savedRunDurationMs(run: ScriptDebugSavedRunHeader): number {
  const singleHeader = run.mode === 'script_debug' ? extractSingleUserHeader(run.header) : null
  const concurrencyHeader = run.mode === 'concurrency' ? extractConcurrencyHeader(run.header) : null
  const singleElapsed = finiteNumber(singleHeader?.elapsed_ms)
  if (singleElapsed !== null && singleElapsed >= 0) return singleElapsed
  const concurrencyElapsed = finiteNumber(concurrencyHeader?.elapsed_ms)
  if (concurrencyElapsed !== null && concurrencyElapsed >= 0) return concurrencyElapsed
  const topDuration = finiteNumber(run.duration_ms)
  if (topDuration !== null && topDuration >= 0) return topDuration
  return 0
}

export function formatSavedRunDuration(durationMs: number): string {
  if (!Number.isFinite(durationMs) || durationMs <= 0) return '0 ms'
  if (durationMs < 1000) return `${Math.round(durationMs)} ms`
  if (durationMs < 60_000) return `${(durationMs / 1000).toFixed(2)} s`
  const minutes = Math.floor(durationMs / 60_000)
  const seconds = (durationMs % 60_000) / 1000
  return `${minutes}m ${seconds.toFixed(1)}s`
}

export function formatSavedRunBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${Math.round(bytes)} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`
}

export function formatSavedRunExpiry(expiresAt: string, now = new Date()): string {
  if (!expiresAt) return ''
  const expiresMs = Date.parse(expiresAt)
  if (!Number.isFinite(expiresMs)) return ''
  const diffMs = expiresMs - now.getTime()
  if (diffMs <= 0) return 'Expired'
  const days = Math.floor(diffMs / 86_400_000)
  if (days < 1) return 'Expires today'
  return days === 1 ? '1 day left' : `${days} days left`
}

export type SavedRunSortField = 'name' | 'outcome' | 'mode' | 'duration' | 'created_at'
export type SavedRunSortDirection = 'asc' | 'desc'

export interface SavedRunFilterState {
  query: string
  outcome: 'all' | 'passed' | 'failed' | 'stopped'
  mode: 'all' | 'script_debug' | 'concurrency'
  revision: 'all' | 'current'
}

export const DEFAULT_SAVED_RUN_FILTER: SavedRunFilterState = {
  query: '',
  outcome: 'all',
  mode: 'all',
  revision: 'all',
}

const SAVED_RUN_COLLATOR = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })
const OUTCOME_RANK: Record<'failed' | 'stopped' | 'passed', number> = {
  failed: 0,
  stopped: 1,
  passed: 2,
}

export function filterAndSortSavedRuns(
  runs: readonly ScriptDebugSavedRunHeader[],
  filter: SavedRunFilterState,
  sort: { field: SavedRunSortField; direction: SavedRunSortDirection },
  revisionCtx: SavedRunRevisionContext = {},
): ScriptDebugSavedRunHeader[] {
  const needle = filter.query.trim().toLowerCase()
  const filtered = runs.filter(run => {
    const normalizedOutcome = formatSavedRunOutcomeLabel(run.outcome).toLowerCase() as 'passed' | 'failed' | 'stopped'
    if (filter.outcome !== 'all' && normalizedOutcome !== filter.outcome) return false
    if (filter.mode !== 'all' && run.mode !== filter.mode) return false
    if (filter.revision === 'current' && classifySavedRunRevision(run, revisionCtx) !== 'current') return false
    if (!needle) return true
    const haystack = [
      run.name,
      run.note,
      run.created_by,
      run.protocol,
      run.script_content_revision,
      formatSavedRunKindLabel(run),
      normalizedOutcome,
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return haystack.includes(needle)
  })

  const factor = sort.direction === 'asc' ? 1 : -1
  return [...filtered].sort((a, b) => {
    let cmp = 0
    switch (sort.field) {
      case 'name':
        cmp = SAVED_RUN_COLLATOR.compare(a.name || '', b.name || '')
        break
      case 'outcome': {
        const rankA = OUTCOME_RANK[formatSavedRunOutcomeLabel(a.outcome).toLowerCase() as 'passed' | 'failed' | 'stopped']
        const rankB = OUTCOME_RANK[formatSavedRunOutcomeLabel(b.outcome).toLowerCase() as 'passed' | 'failed' | 'stopped']
        cmp = rankA - rankB
        break
      }
      case 'mode': {
        const vusersA = finiteNumber(a.vusers) ?? (a.mode === 'script_debug' ? 1 : 0)
        const vusersB = finiteNumber(b.vusers) ?? (b.mode === 'script_debug' ? 1 : 0)
        cmp = vusersA - vusersB || SAVED_RUN_COLLATOR.compare(a.mode || '', b.mode || '')
        break
      }
      case 'duration':
        cmp = savedRunDurationMs(a) - savedRunDurationMs(b)
        break
      case 'created_at': {
        const timeA = Date.parse(a.created_at) || 0
        const timeB = Date.parse(b.created_at) || 0
        cmp = timeA - timeB
        break
      }
    }
    if (cmp !== 0) return cmp * factor
    const createdDiff = (Date.parse(b.created_at) || 0) - (Date.parse(a.created_at) || 0)
    if (createdDiff !== 0) return createdDiff
    return SAVED_RUN_COLLATOR.compare(a.id, b.id)
  })
}

export interface ReconstructedSingleUserSavedRun {
  mode: 'script_debug'
  detail: ScriptDebugSavedRunMeta
  singleHeader: ScriptDebugSingleUserHeader | null
  session: ScriptDebugSession
  report: BrowserReplayReport
  snapshot: DebugCompletionSnapshot
  record: DebugRunRecord
}

export interface ReconstructedConcurrencySavedRun {
  mode: 'concurrency'
  detail: ScriptDebugSavedRunMeta
  concurrencyHeader: ScriptDebugConcurrencySavedHeader | null
  session: ScriptDebugSession
  report: BrowserReplayReport
  summary: ScriptDebugConcurrencySummary
  snapshot: DebugCompletionSnapshot
  record: DebugRunRecord
}

export type ReconstructedSavedDebugRun =
  | ReconstructedSingleUserSavedRun
  | ReconstructedConcurrencySavedRun

function normalizeLogLevel(level?: string): ScriptDebugLogLevel {
  if (level === 'trace' || level === 'debug' || level === 'info' || level === 'warn' || level === 'error') {
    return level
  }
  return DEFAULT_REPLAY_OPTIONS.logLevel
}

function buildSavedRunShell(args: {
  detail: ScriptDebugSavedRunMeta
  evidenceResp: ScriptDebugSavedRunEvidenceResponse
  defaultMode: string
  sessionEvents: BrowserReplayEvent[]
  reportEvents: BrowserReplayEvent[]
  logs: ScriptDebugLogEntry[]
  startedAt: string
  completedAt: string
  scriptNameOverride?: string
  concurrency?: ScriptDebugSession['concurrency']
  concurrencyConfig?: ScriptDebugConcurrencyOptions
  concurrencySummary?: ScriptDebugConcurrencySummary
  defaultIgnoreThinkTime?: boolean
}) {
  const { detail, evidenceResp, defaultMode, sessionEvents, reportEvents, logs, startedAt, completedAt } = args
  const rawSession = (evidenceResp.evidence?.session || {}) as Partial<ScriptDebugSession>
  const clientCtx = evidenceResp.client_context || undefined
  const rawReport = (rawSession.report || null) as Partial<BrowserReplayReport> | null
  const configMap = (detail.config || {}) as Record<string, unknown>
  const group = rawReport?.group || rawSession.group || (typeof configMap.group === 'string' ? configMap.group : '') || 'default'
  const protocol = rawReport?.protocol || rawSession.protocol || detail.protocol || 'http'
  const status: ScriptDebugSession['status'] =
    rawSession.status ||
    (detail.outcome === 'stopped' ? 'stopped' : detail.outcome === 'failed' ? 'failed' : 'completed')

  const report: BrowserReplayReport = {
    ...(rawReport || {}),
    replay_session_id: rawReport?.replay_session_id || rawSession.id || detail.source_session_id || detail.id,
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
    mode: rawSession.mode || detail.mode || defaultMode,
    script_id: rawSession.script_id || detail.script_id,
    project_id: rawSession.project_id || detail.project_id,
    status,
    group,
    protocol,
    log_level: normalizeLogLevel(rawSession.log_level || (typeof configMap.log_level === 'string' ? configMap.log_level : undefined)),
    started_at: startedAt,
    completed_at: completedAt,
    current_event_index: typeof rawSession.current_event_index === 'number' ? rawSession.current_event_index : reportEvents.length,
    events: sessionEvents,
    logs,
    raw_output: Array.isArray(rawSession.raw_output) ? rawSession.raw_output : [],
    ...(args.concurrency ? { concurrency: args.concurrency } : {}),
    report,
  }

  const transactions = clientCtx
    ? (Array.isArray(clientCtx.transactions) ? clientCtx.transactions.map(restoreTransactionDefinition) : [])
    : undefined
  const scriptName = args.scriptNameOverride || clientCtx?.script_name || detail.name
  const capture = clientCtx?.capture
  const afterFailure = clientCtx?.after_failure
  const options: ReplayOptionsState = {
    ...DEFAULT_REPLAY_OPTIONS,
    groupName: group,
    logLevel: session.log_level,
    ignoreThinkTime: typeof clientCtx?.ignore_think_time === 'boolean'
      ? clientCtx.ignore_think_time
      : (args.defaultIgnoreThinkTime ?? true),
    capture: capture === 'diagnostic' || capture === 'errors' || capture === 'script' ? capture : DEFAULT_REPLAY_OPTIONS.capture,
    networkTrace: typeof clientCtx?.network_trace === 'boolean' ? clientCtx.network_trace : true,
    afterFailure: afterFailure === 'test-run' || afterFailure === 'continue' || afterFailure === 'stop' ? afterFailure : DEFAULT_REPLAY_OPTIONS.afterFailure,
    variablesText: DEFAULT_REPLAY_OPTIONS.variablesText,
    runtimeOverrides: undefined,
    runId: '',
  }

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
    failurePolicy: clientCtx?.failure_policy || (configMap.continue_on_error ? 'Continue on error' : 'Stop on error'),
    ...(Array.isArray(clientCtx?.inputs) ? { inputs: clientCtx.inputs.map(item => ({ ...item })) } : {}),
    iterations: clientCtx?.iterations || detail.iterations || 1,
    ...(transactions ? { transactions } : {}),
    ...(args.concurrencyConfig ? { concurrency: args.concurrencyConfig } : {}),
    ...(args.concurrencySummary ? { concurrencySummary: args.concurrencySummary } : {}),
    ...(detail.script_content_hash ? { contentHash: detail.script_content_hash } : {}),
  }

  return { session, report, snapshot, record }
}

export function reconstructSingleUserSavedRun(
  detail: ScriptDebugSavedRunMeta,
  evidenceResp: ScriptDebugSavedRunEvidenceResponse,
): ReconstructedSingleUserSavedRun {
  const rawSession = (evidenceResp.evidence?.session || {}) as Partial<ScriptDebugSession>
  const rawReport = (rawSession.report || null) as Partial<BrowserReplayReport> | null
  const sessionEvents = Array.isArray(rawSession.events)
    ? rawSession.events
    : (Array.isArray(rawReport?.events) ? rawReport.events : [])
  const reportEvents = Array.isArray(rawReport?.events) ? rawReport.events : sessionEvents
  const shell = buildSavedRunShell({
    detail,
    evidenceResp,
    defaultMode: 'script_debug',
    sessionEvents,
    reportEvents,
    logs: Array.isArray(rawSession.logs) ? rawSession.logs : [],
    startedAt: rawReport?.started_at || rawSession.started_at || detail.started_at,
    completedAt: rawReport?.completed_at || rawSession.completed_at || detail.completed_at,
  })
  return {
    mode: 'script_debug',
    detail,
    singleHeader: extractSingleUserHeader(evidenceResp.header ?? detail.header),
    ...shell,
  }
}

export function reconstructConcurrencySavedRun(
  detail: ScriptDebugSavedRunMeta,
  evidenceResp: ScriptDebugSavedRunEvidenceResponse,
): ReconstructedConcurrencySavedRun {
  const rawSession = (evidenceResp.evidence?.session || {}) as Partial<ScriptDebugSession>
  const rawReport = (rawSession.report || null) as Partial<BrowserReplayReport> | null
  const configMap = (detail.config || {}) as Record<string, unknown>
  const summary = detail.summary || rawSession.concurrency?.summary
  if (!summary) {
    throw new Error('Saved multi-VUser debug run is missing its summary.')
  }
  const concurrencyConfig = summary.config || rawSession.concurrency?.config || (configMap.concurrency as ScriptDebugConcurrencyOptions | undefined)
  const sessionEvents = Array.isArray(evidenceResp.evidence?.events)
    ? (evidenceResp.evidence.events as BrowserReplayEvent[])
    : (Array.isArray(rawSession.events) ? rawSession.events : (Array.isArray(rawReport?.events) ? rawReport.events : []))
  const logs = Array.isArray(evidenceResp.evidence?.logs)
    ? (evidenceResp.evidence.logs as ScriptDebugLogEntry[])
    : (Array.isArray(rawSession.logs) ? rawSession.logs : [])
  const shell = buildSavedRunShell({
    detail,
    evidenceResp,
    defaultMode: 'concurrency',
    sessionEvents,
    reportEvents: sessionEvents,
    logs,
    startedAt: summary.started_at || rawSession.started_at || detail.started_at,
    completedAt: summary.completed_at || rawSession.completed_at || detail.completed_at,
    scriptNameOverride: summary.script_name,
    concurrency: {
      ...(rawSession.concurrency || {}),
      config: concurrencyConfig,
      summary,
    },
    concurrencyConfig,
    concurrencySummary: summary,
    defaultIgnoreThinkTime: concurrencyConfig?.think_time === 'ignore',
  })
  return {
    mode: 'concurrency',
    detail,
    concurrencyHeader: extractConcurrencyHeader(evidenceResp.header ?? detail.header),
    summary,
    ...shell,
  }
}

export function reconstructSavedDebugRun(
  detail: ScriptDebugSavedRunMeta,
  evidenceResp: ScriptDebugSavedRunEvidenceResponse,
): ReconstructedSavedDebugRun {
  if (detail.mode === 'concurrency' || evidenceResp.mode === 'concurrency') {
    return reconstructConcurrencySavedRun(detail, evidenceResp)
  }
  return reconstructSingleUserSavedRun(detail, evidenceResp)
}

export function hasOpenModalDialog(): boolean {
  return typeof document !== 'undefined' && Boolean(
    document.querySelector('[role="dialog"]:not([hidden]), dialog[open], [role="alertdialog"]:not([hidden])'),
  )
}

export function isFocusOrphanedOrInactivePanel(active: Element | null, withinContainer?: HTMLElement | null): boolean {
  if (!active || active === document.body || active === document.documentElement) return true
  if (active instanceof HTMLButtonElement && active.disabled && (!withinContainer || withinContainer.contains(active))) {
    return true
  }
  return Boolean(active.closest('.center-tab-panel:not(.active)'))
}

export function shouldAutoFocusSummaryHeading(
  headingEl: HTMLElement | null,
  summaryEl: HTMLElement | null,
): boolean {
  if (typeof document === 'undefined' || !headingEl || !headingEl.isConnected) return false
  const panel = headingEl.closest('.center-tab-panel')
  if (panel && (!panel.classList.contains('active') || panel.hasAttribute('hidden'))) {
    return false
  }
  if (hasOpenModalDialog()) return false
  const active = document.activeElement
  if (summaryEl && active && summaryEl.contains(active)) return false
  if (!isFocusOrphanedOrInactivePanel(active)) return false
  if (panel && panel.hasAttribute('inert')) {
    panel.removeAttribute('inert')
  }
  return true
}
