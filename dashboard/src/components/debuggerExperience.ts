import type {
  BrowserReplayEvent,
  BrowserReplayReport,
  ScriptDebugBreakpoint,
  ScriptDebugConcurrencyOptions,
  ScriptDebugConcurrencySummary,
  ScriptDebugSession,
} from '../types/replay'
import type { ScriptDefinition } from '../types/scripts'
import type { DebugTransactionDefinition } from './debugTransactionModel'
import type { ReplayOptionsState } from './scriptEditorState'
import { appliedReplayExtractions } from './replayExtractionValues'
import { isHTTPFamilyProtocol } from './runtimeSettingsModel'

export type DebugCapture = 'diagnostic' | 'errors' | 'script'
export interface DebugRunRecord {
  transactions?: DebugTransactionDefinition[]
  scriptName?: string
  id: string
  report: BrowserReplayReport
  options: ReplayOptionsState
  breakpoints: ScriptDebugBreakpoint[]
  target: string
  draft: boolean
  dataSourceCount?: number
  failurePolicy: string
  inputs?: Array<{ name: string; source: string; selection: string; update?: string; startRow?: number; seed?: number }>
  /** The iteration count the run requested (1 unless a Run N iterations mode asked for more). */
  iterations?: number
  /** Multi-VUser run configuration when started via "Run with multiple VUsers…". */
  concurrency?: ScriptDebugConcurrencyOptions
  /** Aggregate multi-VUser summary attached once a concurrency run finishes. */
  concurrencySummary?: ScriptDebugConcurrencySummary
  /** Editor document fingerprint at run start for matching script content across runs. */
  contentFingerprint?: string
  /** Server-reported script content hash when available. */
  contentHash?: string
}
/**
 * Whether the debugger treats a protocol as HTTP-like (HTTP, SOAP, Java over
 * HTTP and the http/* variants; unset means HTTP): one rule for evidence
 * capture, HAR options, request inspection and the session override fields.
 */
export function isDebugHttpLikeProtocol(protocol?: string): boolean {
  return isHTTPFamilyProtocol((protocol || '').trim() || 'http')
}

export function captureScript(script: ScriptDefinition, capture: DebugCapture = 'diagnostic', networkTrace = true): ScriptDefinition {
  // Other protocols do not implement successful message detail. Leave their
  // native evidence mechanisms intact instead of sending unsupported settings.
  if (capture === 'script' || !isDebugHttpLikeProtocol(script.protocol)) return script
  const existingOptions = script.config.log?.extended_options || []
  const extendedOptions = !networkTrace
    ? existingOptions.filter(opt => opt !== 'advanced_trace')
    : capture === 'diagnostic' && !existingOptions.includes('advanced_trace')
      ? [...existingOptions, 'advanced_trace']
      : existingOptions
  return {
    ...script,
    config: {
      ...script.config,
      ...(capture === 'diagnostic' || !networkTrace ? { log: { ...script.config.log, extended_options: extendedOptions } } : {}),
      results: {
        ...script.config.results,
        message_detail: capture === 'errors'
          ? { ...script.config.results?.message_detail, mode: 'errors' }
          : { include_resources: script.config.results?.message_detail?.include_resources, mode: 'sampled', sample_rate: 1, max_items: 100, max_item_bytes: 65536, max_total_bytes: 4194304 },
      },
    },
  }
}
/**
 * @param starting the start request is still out: the controller has not
 *   admitted a session yet, so nothing runs until it answers.
 */
export function executionLabel(replaying: boolean, session: ScriptDebugSession | null, report: BrowserReplayReport | null, starting = false): string {
  if (!replaying) return !report ? 'Ready' : report.stopped ? 'Stopped' : report.success ? 'Passed' : 'Failed'
  if (starting && !session) return 'Checking replay readiness…'
  if (session?.status === 'stopped') return 'Stopping debugger'
  const action = session?.current_action
  const name = action?.action_name || 'next action'
  if (session?.status === 'paused') {
    const failed = session.current_event
    return failed && !failed.success && action && (failed.event_id && action.event_id ? failed.event_id === action.event_id : failed.phase === action.phase && (failed.action_index ?? 0) === action.action_index && failed.event_index === action.event_index)
      ? `Paused after failure: ${name}` : `Paused before: ${name}`
  }
  return action ? `Executing: ${name}` : session ? 'Running · waiting for next action' : 'Starting debugger'
}
/** One plain line for a response body that is not shown, and whether Debug options can change that. */
export function responseBodyMessage(state?: string): { text: string; capturable: boolean } {
  switch (state) {
    case 'empty': return { text: 'Empty body: the target returned no content.', capturable: false }
    case 'redacted': return { text: 'Body removed by the credential-redaction policy.', capturable: false }
    case 'expired': return { text: 'Body expired under the evidence-retention policy.', capturable: false }
    case 'not_retained': return { text: 'Body dropped by the evidence-retention limit.', capturable: false }
    default: return { text: 'Body not captured. In Debug options, set Evidence capture to Diagnostic and run again.', capturable: true }
  }
}
export function eventLocation(event: BrowserReplayEvent): string {
  return `${event.phase || 'action'} ${(event.action_index ?? 0) + 1}${event.step_path?.length ? ` › ${event.step_path.join(' › ')}` : event.request_index != null ? ` › request ${event.request_index + 1}` : ''}${event.iteration_path?.length ? ` · iteration ${event.iteration_path.join('.')}` : event.iteration != null ? ` · iteration ${event.iteration}` : ''}`
}
export function eventIdentity(event: BrowserReplayEvent): string {
  return JSON.stringify([event.phase || 'action', event.action_index ?? 0, event.step_path || [], event.request_index ?? null, event.iteration_path || [], event.iteration ?? null])
}
export function variablesAt(events: BrowserReplayEvent[], seed: Record<string, string>, index: number): Record<string, string> {
  const result: Record<string, string> = Object.assign(Object.create(null), seed)
  for (const event of events.slice(0, Math.max(0, index + 1))) Object.assign(result, appliedReplayExtractions(event))
  return result
}
export function compareRuns(before: BrowserReplayReport, after: BrowserReplayReport) {
  const equalFields = (a?: Record<string, string>, b?: Record<string, string>) => {
    if (!a || !b) return a === b
    return Object.keys(a).length === Object.keys(b).length && Object.keys(a).every(key => Object.prototype.hasOwnProperty.call(b, key) && a[key] === b[key])
  }
  // Occurrence number retains repeated executions even if a producer omits loop metadata.
  const indexed = (report: BrowserReplayReport) => {
    const counts = new Map<string, number>()
    return new Map(report.events.map(event => { const key = eventIdentity(event); const n = counts.get(key) || 0; counts.set(key, n + 1); return [`${key}:${n}`, event] }))
  }
  const left = indexed(before), right = indexed(after)
  return [...new Set([...left.keys(), ...right.keys()])].map(key => {
    const a = left.get(key), b = right.get(key)
    const fields: string[] = []
    if (!a || !b) fields.push(a ? 'Not executed in current run' : 'New execution')
    else {
      if (a.success !== b.success) fields.push('Outcome')
      if (a.error_message !== b.error_message || JSON.stringify(a.protocol_evidence?.assertion_failure) !== JSON.stringify(b.protocol_evidence?.assertion_failure)) fields.push('Assertion / diagnosis')
      const request = (event: BrowserReplayEvent) => ({
        method: event.snapshot?.request_method || event.method || event.action_type,
        url: event.snapshot?.request_url || event.target,
        headers: event.snapshot ? event.snapshot.request_headers : event.headers,
        body: event.snapshot ? event.snapshot.request_body : event.body,
      })
      const aRequest = request(a), bRequest = request(b)
      if (aRequest.method !== bRequest.method || aRequest.url !== bRequest.url || aRequest.body !== bRequest.body || !equalFields(aRequest.headers, bRequest.headers)) fields.push('Resolved request')
      const aVariables = appliedReplayExtractions(a), bVariables = appliedReplayExtractions(b)
      if (Object.keys(aVariables).length !== Object.keys(bVariables).length || Object.keys(aVariables).some(key => !Object.prototype.hasOwnProperty.call(bVariables, key) || aVariables[key] !== bVariables[key])) fields.push('Variables')
      if (a.status_code !== b.status_code || a.snapshot?.response_body !== b.snapshot?.response_body || !equalFields(a.snapshot?.response_headers, b.snapshot?.response_headers)) fields.push('Response')
    }
    return { key, before: a, after: b, fields }
  })
}
// A run identity is per run, like the group name, so a profile does not keep one.
export type DebugProfile = { name: string; options: Omit<ReplayOptionsState, 'variablesText' | 'groupName' | 'runId' | 'liveTableSeedsText'> }
export function safeProfile(name: string, options: ReplayOptionsState): DebugProfile {
  // Whitelist only execution controls. Never persist variables, URLs, group
  // names, captured evidence or copied credentials in named presets.
  const afterFailure = (['test-run', 'continue', 'stop'] as const).find(value => value === options.afterFailure) || 'test-run'
  return { name: name.trim().slice(0, 60), options: { ignoreThinkTime: options.ignoreThinkTime, startPaused: options.startPaused, breakOnFailure: options.breakOnFailure, logLevel: options.logLevel, capture: options.capture || 'diagnostic', networkTrace: options.networkTrace !== false, afterFailure,
  harBodies: (['none', 'request', 'response', 'both'] as const).find(value => value === options.harBodies) || 'none',
  harRedirects: options.harRedirects !== false, harTimings: options.harTimings !== false,
  harMaxBodyBytes: [16384, 65536, 262144, 1048576].includes(options.harMaxBodyBytes || 0) ? options.harMaxBodyBytes : 65536,
  harMaxTotalBodyBytes: [1048576, 4194304, 16777216].includes(options.harMaxTotalBodyBytes || 0) ? options.harMaxTotalBodyBytes : 4194304 } }
}
export function readProfiles(raw: string | null): DebugProfile[] {
  try {
    const parsed: unknown = JSON.parse(raw || '[]')
    if (!Array.isArray(parsed)) return []
    return parsed.filter(p => typeof p?.name === 'string' && p.name.trim() && typeof p?.options?.ignoreThinkTime === 'boolean' && typeof p.options.startPaused === 'boolean' && typeof p.options.breakOnFailure === 'boolean' && ['error', 'warn', 'info', 'debug', 'trace'].includes(p.options.logLevel) && ['diagnostic', 'errors', 'script'].includes(p.options.capture)).slice(0, 10).map(p => safeProfile(p.name, p.options))
  } catch { return [] }
}
