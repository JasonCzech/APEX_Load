import { formatThresholdAlertSummary, thresholdAlertMetricLabel, type ThresholdAlertEntry } from '../thresholdAlerts'
import type {
  LiveMetrics,
  TelemetryDiagnosticEntry,
  TestNote,
  TestRunManifest,
  TestRunManifestRuntimeChange,
  TestStatus,
  TestSummary,
} from '../types'
import type { LiveObservationState } from '../utils/liveObservation'
import { formatRunClock } from '../utils/timeUtils'
import type { CommandGroup } from './commandCenterScenarioRows'
import { judgedMetricSlas, type MetricSlaLiveStatus } from './useMetricSlaLiveStatus'

export type RunEventCategory = 'alert' | 'error' | 'infra' | 'change'
export type RunEventSeverity = 'danger' | 'warning' | 'info'

export interface ErrorPatternInput {
  id: string
  signature: string
  title: string
  group: string
  transaction: string
  count: number
  rate: number
  firstSeen: string
  firstSeenIso?: string
  latestSeen: string
  severity: 'warning' | 'danger'
  statusCode?: number
}

export type RunEventAction =
  | { kind: 'ack_alert'; alertKey: string; label: string }
  | { kind: 'inspect_error'; errorId: string }
  | { kind: 'view_infrastructure' }
  | { kind: 'view_metric_slas' }
  | { kind: 'adjust_run' }
  | { kind: 'open_notes' }

export interface RunEventItem {
  id: string
  category: RunEventCategory
  severity: RunEventSeverity
  timestampMs: number
  wallTime: string
  elapsedLabel?: string
  title: string
  detail?: string
  badge?: string
  active?: boolean
  acknowledged?: boolean
  alertKey?: string
  occurrences?: number
  action?: RunEventAction
}

export interface RunEventStreamAccumulator {
  testId: string
  events: RunEventItem[]
  optimisticChanges: RunEventItem[]
  seenErrorMilestones: Record<string, number>
  txSlaStates: Record<string, string>
  metricSlaStates: Record<string, string>
  generatorStates: Record<string, string>
  capacitySignature: string
  routeProbeStates: Record<string, string>
  goalGuardrailSignature: string
  liveTableNoteSignature: string
  streamState: string
  observationState: string
  redactionDroppedSignature: string
}

export interface RunEventStreamSnapshot {
  items: RunEventItem[]
  pinnedAlerts: ThresholdAlertEntry[]
  unacknowledgedAlertCount: number
  counts: Record<'all' | RunEventCategory, number>
}

const MAX_ACCUMULATED_EVENTS = 150
const MAX_STREAM_ITEMS = 200
const ERROR_SURGE_MILESTONES = [10, 50, 250, 1000, 5000, 25000]

export function createEmptyRunEventStreamAccumulator(testId = ''): RunEventStreamAccumulator {
  return {
    testId,
    events: [],
    optimisticChanges: [],
    seenErrorMilestones: {},
    txSlaStates: {},
    metricSlaStates: {},
    generatorStates: {},
    capacitySignature: '',
    routeProbeStates: {},
    goalGuardrailSignature: '',
    liveTableNoteSignature: '',
    streamState: 'connected',
    observationState: 'current',
    redactionDroppedSignature: '',
  }
}

function parseMs(iso?: string, fallbackMs = Date.now()): number {
  if (!iso) return fallbackMs
  const parsed = Date.parse(iso)
  return Number.isFinite(parsed) ? parsed : fallbackMs
}

function formatWallTime(timestampMs: number): string {
  try {
    return new Date(timestampMs).toLocaleTimeString([], {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    })
  } catch {
    return ''
  }
}

function formatElapsedOffset(timestampMs: number, runStartedMs: number | undefined): string | undefined {
  if (runStartedMs === undefined || !Number.isFinite(runStartedMs) || timestampMs < runStartedMs - 1000) {
    return undefined
  }
  const seconds = Math.max(0, Math.floor((timestampMs - runStartedMs) / 1000))
  return `+${formatRunClock(seconds)}`
}

function formatAlertDuration(firstIso: string, endIso: string): string | undefined {
  const start = Date.parse(firstIso)
  const end = Date.parse(endIso)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) return undefined
  return formatRunClock(Math.max(1, Math.round((end - start) / 1000)))
}

function formatAlertValueWithUnit(metric: string, value: number): string {
  const formatted = Number.isInteger(value) ? String(value) : value.toFixed(2)
  if (metric.startsWith('anomaly/')) return `${formatted}σ`
  if (metric === 'error_pattern') return `${formatted}×`
  if (metric === 'throughput_gap_pct' || metric === 'throughput_over_pct') return `${formatted} TPS`
  if (metric.endsWith('_ms')) return `${formatted} ms`
  if (metric.endsWith('_pct')) return `${formatted}%`
  return formatted
}

function appendBounded(events: RunEventItem[], next: RunEventItem[]): RunEventItem[] {
  if (next.length === 0) return events
  const byId = new Set(events.map(item => item.id))
  const uniqueNext = next.filter(item => !byId.has(item.id))
  if (uniqueNext.length === 0) return events
  const merged = [...uniqueNext, ...events]
  return merged.length > MAX_ACCUMULATED_EVENTS ? merged.slice(0, MAX_ACCUMULATED_EVENTS) : merged
}

function nextErrorMilestone(count: number): number {
  let milestone = 1
  for (const step of ERROR_SURGE_MILESTONES) {
    if (count >= step) milestone = step
  }
  return milestone
}

function parseTimeStringToMs(timeOrIso: string, fallbackMs: number): number {
  const direct = Date.parse(timeOrIso)
  return Number.isFinite(direct) ? direct : fallbackMs
}

export interface AdvanceStreamInput {
  test: TestSummary
  runStatus: TestStatus
  groups: CommandGroup[]
  metrics?: LiveMetrics
  errorPatterns: ErrorPatternInput[]
  metricSlaStatus?: MetricSlaLiveStatus
  liveStreamState: 'connected' | 'connecting' | 'disconnected'
  observationState: LiveObservationState
  nowMs?: number
}

/**
 * Advances the per-run transition accumulator without mutating inputs.
 * Returns the same accumulator reference when no new state transitions occurred.
 */
export function advanceRunEventStreamAccumulator(
  prev: RunEventStreamAccumulator,
  input: AdvanceStreamInput,
): RunEventStreamAccumulator {
  const testId = input.test.id || ''
  const base = prev.testId === testId ? prev : createEmptyRunEventStreamAccumulator(testId)
  const nowMs = input.nowMs ?? Date.now()
  const sampleMs = parseMs(input.metrics?.timestamp, nowMs)
  const startedMsRaw = Date.parse(input.test.started_at || input.test.start_time || '')
  const runStartedMs = Number.isFinite(startedMsRaw) ? startedMsRaw : undefined

  const makeEvent = (
    partial: Omit<RunEventItem, 'wallTime' | 'elapsedLabel'>,
  ): RunEventItem => ({
    ...partial,
    wallTime: formatWallTime(partial.timestampMs),
    elapsedLabel: formatElapsedOffset(partial.timestampMs, runStartedMs),
  })

  const added: RunEventItem[] = []
  let seenErrorMilestones = base.seenErrorMilestones
  let txSlaStates = base.txSlaStates
  let metricSlaStates = base.metricSlaStates
  let generatorStates = base.generatorStates
  let routeProbeStates = base.routeProbeStates
  let capacitySignature = base.capacitySignature
  let goalGuardrailSignature = base.goalGuardrailSignature
  let liveTableNoteSignature = base.liveTableNoteSignature
  let streamState = base.streamState
  let observationState = base.observationState
  let redactionDroppedSignature = base.redactionDroppedSignature

  // 1. Error pattern onsets and milestone surges
  for (const pattern of input.errorPatterns) {
    const prevMilestone = seenErrorMilestones[pattern.id] ?? 0
    const milestone = nextErrorMilestone(pattern.count)
    if (prevMilestone === 0 && pattern.count > 0) {
      if (seenErrorMilestones === base.seenErrorMilestones) seenErrorMilestones = { ...base.seenErrorMilestones }
      seenErrorMilestones[pattern.id] = milestone
      const onsetMs = parseTimeStringToMs(pattern.firstSeenIso || pattern.firstSeen, sampleMs)
      added.push(makeEvent({
        id: `err-onset:${pattern.id}`,
        category: 'error',
        severity: pattern.severity,
        timestampMs: onsetMs,
        title: `New error signature: ${pattern.title}`,
        detail: `${pattern.group} · ${pattern.transaction}${pattern.statusCode ? ` · HTTP ${pattern.statusCode}` : ''} · ${pattern.count.toLocaleString()} observed`,
        badge: 'Error onset',
        action: { kind: 'inspect_error', errorId: pattern.id },
      }))
    } else if (milestone > prevMilestone) {
      if (seenErrorMilestones === base.seenErrorMilestones) seenErrorMilestones = { ...base.seenErrorMilestones }
      seenErrorMilestones[pattern.id] = milestone
      added.push(makeEvent({
        id: `err-surge:${pattern.id}:${milestone}`,
        category: 'error',
        severity: pattern.severity,
        timestampMs: sampleMs,
        title: `Error surge (${pattern.count.toLocaleString()}×): ${pattern.title}`,
        detail: `${pattern.group} · ${pattern.rate.toFixed(1)}% share of errors`,
        badge: `${milestone.toLocaleString()}+ hits`,
        action: { kind: 'inspect_error', errorId: pattern.id },
      }))
    }
  }

  // 2. Transaction response-time SLA transitions
  for (const sla of input.metrics?.transaction_response_time_sla || []) {
    const key = `${sla.group}::${sla.transaction}`
    const prevState = txSlaStates[key]
    if (sla.status !== prevState) {
      if (txSlaStates === base.txSlaStates) txSlaStates = { ...base.txSlaStates }
      txSlaStates[key] = sla.status
      if (sla.status === 'fail') {
        added.push(makeEvent({
          id: `tx-sla-fail:${key}:${sampleMs}`,
          category: 'alert',
          severity: 'danger',
          timestampMs: sampleMs,
          title: `Transaction SLA missed: ${sla.transaction}`,
          detail: `${sla.group || 'Run'} · ${sla.missed_pct.toFixed(1)}% missed (target ≤ ${sla.threshold_ms} ms for ≥ ${sla.required_met_pct}%)`,
          badge: 'SLA alert',
          active: true,
        }))
      } else if (prevState === 'fail' && sla.status === 'pass') {
        added.push(makeEvent({
          id: `tx-sla-pass:${key}:${sampleMs}`,
          category: 'alert',
          severity: 'info',
          timestampMs: sampleMs,
          title: `Transaction SLA recovered: ${sla.transaction}`,
          detail: `${sla.group || 'Run'} · ${sla.met_pct.toFixed(1)}% within ${sla.threshold_ms} ms`,
          badge: 'Resolved',
        }))
      }
    }
  }

  // 3. Metric SLA status transitions
  if (input.metricSlaStatus) {
    const applicableIds = new Set(
      judgedMetricSlas(input.metricSlaStatus).map(sla => sla.id || sla.name || sla.metric || 'sla'),
    )
    for (const item of input.metricSlaStatus.results) {
      const id = item.sla.id || item.sla.name || item.sla.metric || 'sla'
      if (applicableIds.size > 0 && !applicableIds.has(id)) continue
      const prevState = metricSlaStates[id]
      if (item.status !== prevState) {
        if (metricSlaStates === base.metricSlaStates) metricSlaStates = { ...base.metricSlaStates }
        metricSlaStates[id] = item.status
        if (item.status === 'fail' || item.status === 'warning') {
          added.push(makeEvent({
            id: `metric-sla-${item.status}:${id}:${sampleMs}`,
            category: 'alert',
            severity: item.status === 'fail' ? 'danger' : 'warning',
            timestampMs: sampleMs,
            title: `Metric SLA ${item.status === 'fail' ? 'breached' : 'warning'}: ${item.sla.name || item.sla.metric}`,
            detail: item.message || undefined,
            badge: 'Metric SLA',
            active: true,
            action: { kind: 'view_metric_slas' },
          }))
        } else if ((prevState === 'fail' || prevState === 'warning') && item.status === 'pass') {
          added.push(makeEvent({
            id: `metric-sla-pass:${id}:${sampleMs}`,
            category: 'alert',
            severity: 'info',
            timestampMs: sampleMs,
            title: `Metric SLA recovered: ${item.sla.name || item.sla.metric}`,
            detail: item.message || undefined,
            badge: 'Resolved',
            action: { kind: 'view_metric_slas' },
          }))
        }
      }
    }
  }

  // 4. Generator saturation transitions
  for (const gen of Object.values(input.metrics?.generator_resources || {})) {
    const state = gen.saturation_state || 'unknown'
    const prevState = generatorStates[gen.generator_id]
    if (state !== prevState) {
      if (generatorStates === base.generatorStates) generatorStates = { ...base.generatorStates }
      generatorStates[gen.generator_id] = state
      if (state === 'warning' || state === 'danger') {
        added.push(makeEvent({
          id: `gen-sat:${gen.generator_id}:${state}:${sampleMs}`,
          category: 'infra',
          severity: state === 'danger' ? 'danger' : 'warning',
          timestampMs: sampleMs,
          title: `Generator ${gen.generator_id} reporting ${state === 'danger' ? 'critical saturation' : 'resource pressure'}`,
          detail: gen.impact_reasons?.join(', ') || `${gen.active_vusers.toLocaleString()} active VUsers`,
          badge: 'Generator',
          action: { kind: 'view_infrastructure' },
        }))
      } else if ((prevState === 'warning' || prevState === 'danger') && state === 'clear') {
        added.push(makeEvent({
          id: `gen-clear:${gen.generator_id}:${sampleMs}`,
          category: 'infra',
          severity: 'info',
          timestampMs: sampleMs,
          title: `Generator ${gen.generator_id} pressure cleared`,
          badge: 'Recovered',
          action: { kind: 'view_infrastructure' },
        }))
      }
    }
  }

  // 5. Capacity status transitions
  const cap = input.metrics?.capacity_status
  if (cap) {
    const nextCapSig = `${cap.saturated ? 1 : 0}:${cap.queued_vusers}:${cap.rejected_vusers}`
    if (nextCapSig !== capacitySignature) {
      const hadPressure = capacitySignature !== '' && capacitySignature !== '0:0:0'
      capacitySignature = nextCapSig
      if (cap.saturated || cap.queued_vusers > 0 || cap.rejected_vusers > 0) {
        added.push(makeEvent({
          id: `cap-pressure:${nextCapSig}:${sampleMs}`,
          category: 'infra',
          severity: cap.rejected_vusers > 0 ? 'danger' : 'warning',
          timestampMs: sampleMs,
          title: cap.rejected_vusers > 0
            ? `Capacity rejected ${cap.rejected_vusers.toLocaleString()} VUsers`
            : cap.queued_vusers > 0
              ? `Capacity queuing ${cap.queued_vusers.toLocaleString()} VUsers`
              : 'Generator fleet capacity saturated',
          detail: `${cap.allocated_vusers.toLocaleString()} allocated · ${cap.recommended_generators}/${cap.available_generators} generators`,
          badge: 'Capacity',
          action: { kind: 'view_infrastructure' },
        }))
      } else if (hadPressure) {
        added.push(makeEvent({
          id: `cap-clear:${sampleMs}`,
          category: 'infra',
          severity: 'info',
          timestampMs: sampleMs,
          title: 'Generator fleet capacity headroom restored',
          badge: 'Recovered',
          action: { kind: 'view_infrastructure' },
        }))
      }
    }
  }

  // 6. Route latency probe failures / degradations
  for (const target of input.metrics?.latency?.targets || []) {
    const key = `${target.name}::${target.endpoint}`
    const state = !target.last_success
      ? 'failed'
      : target.route_status && target.route_status !== 'clear'
        ? target.route_status
        : 'clear'
    const prevState = routeProbeStates[key]
    if (state !== prevState) {
      if (routeProbeStates === base.routeProbeStates) routeProbeStates = { ...base.routeProbeStates }
      routeProbeStates[key] = state
      if (state !== 'clear') {
        added.push(makeEvent({
          id: `route:${key}:${state}:${sampleMs}`,
          category: 'infra',
          severity: state === 'failed' || state === 'danger' ? 'danger' : 'warning',
          timestampMs: sampleMs,
          title: state === 'failed'
            ? `Route probe failed: ${target.name}`
            : `Route probe ${state}: ${target.name}`,
          detail: `${target.endpoint}${target.latency_ms !== undefined ? ` · ${target.latency_ms.toFixed(0)} ms` : ''}`,
          badge: 'Route probe',
          action: { kind: 'view_infrastructure' },
        }))
      } else if (prevState && prevState !== 'clear') {
        added.push(makeEvent({
          id: `route-clear:${key}:${sampleMs}`,
          category: 'infra',
          severity: 'info',
          timestampMs: sampleMs,
          title: `Route probe recovered: ${target.name}`,
          detail: target.endpoint,
          badge: 'Recovered',
          action: { kind: 'view_infrastructure' },
        }))
      }
    }
  }

  // 7. Goal-controller guardrail / live table note
  const goalStatus = input.metrics?.goal_status
  const maxGuardrail = goalStatus?.max_vusers ?? input.test.goal_config?.max_vusers
  const totalCurrent = input.groups.reduce((sum, g) => sum + g.current, 0)
  const hitMaxVusers = input.test.scenario_mode === 'goal_oriented'
    && maxGuardrail !== undefined
    && totalCurrent >= maxGuardrail
    && input.groups.some(g => g.throughputTargetMissed)
  const nextGuardrailSig = hitMaxVusers ? `max:${maxGuardrail}` : ''
  if (nextGuardrailSig !== goalGuardrailSignature) {
    goalGuardrailSignature = nextGuardrailSig
    if (hitMaxVusers) {
      added.push(makeEvent({
        id: `goal-guardrail:${maxGuardrail}:${sampleMs}`,
        category: 'infra',
        severity: 'warning',
        timestampMs: sampleMs,
        title: `Goal controller reached ${maxGuardrail?.toLocaleString()} VUser ceiling`,
        detail: 'Throughput remains below target while VUsers are capped by the scenario guardrail.',
        badge: 'Guardrail',
        action: input.runStatus === 'RUNNING' ? { kind: 'adjust_run' } : undefined,
      }))
    }
  }
  const nextLiveTableNote = goalStatus?.live_table_note || ''
  if (nextLiveTableNote !== liveTableNoteSignature) {
    liveTableNoteSignature = nextLiveTableNote
    if (nextLiveTableNote) {
      added.push(makeEvent({
        id: `goal-livetable:${sampleMs}`,
        category: 'infra',
        severity: 'warning',
        timestampMs: sampleMs,
        title: 'Goal scaling constrained by live table data',
        detail: nextLiveTableNote,
        badge: 'Live table',
      }))
    }
  }

  // 8. Stream & observation health transitions
  if (input.liveStreamState !== streamState) {
    const prevStream = streamState
    streamState = input.liveStreamState
    if (input.liveStreamState === 'disconnected') {
      added.push(makeEvent({
        id: `stream-disconnected:${nowMs}`,
        category: 'infra',
        severity: 'warning',
        timestampMs: nowMs,
        title: 'Live metric stream disconnected',
        detail: 'Run status is polled separately; live figures may be stale until reconnected.',
        badge: 'Stream',
      }))
    } else if (input.liveStreamState === 'connected' && prevStream === 'disconnected') {
      added.push(makeEvent({
        id: `stream-reconnected:${nowMs}`,
        category: 'infra',
        severity: 'info',
        timestampMs: nowMs,
        title: 'Live metric stream reconnected',
        badge: 'Stream',
      }))
    }
  }

  if (input.observationState !== observationState) {
    const prevObs = observationState
    observationState = input.observationState
    if (input.observationState === 'stale') {
      added.push(makeEvent({
        id: `obs-stale:${nowMs}`,
        category: 'infra',
        severity: 'warning',
        timestampMs: nowMs,
        title: 'Telemetry observation stale',
        detail: 'Latest values reflect the last received sample; current load and recovery are unconfirmed.',
        badge: 'Telemetry',
      }))
    } else if (input.observationState === 'current' && prevObs === 'stale') {
      added.push(makeEvent({
        id: `obs-current:${nowMs}`,
        category: 'infra',
        severity: 'info',
        timestampMs: nowMs,
        title: 'Live telemetry observations resumed',
        badge: 'Telemetry',
      }))
    }
  }

  // 9. Redaction matcher limit notice (one-time per group set)
  const droppedGroups = input.test.script_sourced_redaction_dropped_groups || []
  const nextRedactionSig = droppedGroups.join('\u001f')
  if (nextRedactionSig && nextRedactionSig !== redactionDroppedSignature) {
    redactionDroppedSignature = nextRedactionSig
    added.push(makeEvent({
      id: `redaction-dropped:${nextRedactionSig}`,
      category: 'infra',
      severity: 'warning',
      timestampMs: runStartedMs ?? nowMs,
      title: 'Script credential redaction limit exceeded',
      detail: `Skipped for ${droppedGroups.map(g => `"${g}"`).join(', ')}; secret-store values remain redacted.`,
      badge: 'Security',
    }))
  }

  if (
    added.length === 0
    && seenErrorMilestones === base.seenErrorMilestones
    && txSlaStates === base.txSlaStates
    && metricSlaStates === base.metricSlaStates
    && generatorStates === base.generatorStates
    && capacitySignature === base.capacitySignature
    && routeProbeStates === base.routeProbeStates
    && goalGuardrailSignature === base.goalGuardrailSignature
    && liveTableNoteSignature === base.liveTableNoteSignature
    && streamState === base.streamState
    && observationState === base.observationState
    && redactionDroppedSignature === base.redactionDroppedSignature
    && base.testId === testId
  ) {
    return prev
  }

  return {
    ...base,
    testId,
    events: appendBounded(base.events, added),
    seenErrorMilestones,
    txSlaStates,
    metricSlaStates,
    generatorStates,
    capacitySignature,
    routeProbeStates,
    goalGuardrailSignature,
    liveTableNoteSignature,
    streamState,
    observationState,
    redactionDroppedSignature,
  }
}

export function appendOptimisticRunChange(
  prev: RunEventStreamAccumulator,
  test: TestSummary,
  title: string,
  detail?: string,
  nowMs = Date.now(),
): RunEventStreamAccumulator {
  const startedMsRaw = Date.parse(test.started_at || test.start_time || '')
  const runStartedMs = Number.isFinite(startedMsRaw) ? startedMsRaw : undefined
  const entry: RunEventItem = {
    id: `optimistic:${nowMs}:${prev.optimisticChanges.length}`,
    category: 'change',
    severity: 'info',
    timestampMs: nowMs,
    wallTime: formatWallTime(nowMs),
    elapsedLabel: formatElapsedOffset(nowMs, runStartedMs),
    title,
    detail,
    badge: 'Operator',
  }
  return {
    ...prev,
    testId: test.id || prev.testId,
    optimisticChanges: [entry, ...prev.optimisticChanges].slice(0, 25),
  }
}

function optimisticMatchesManifestChange(opt: RunEventItem, change: TestRunManifestRuntimeChange): boolean {
  if (Math.abs(parseMs(change.created_at) - opt.timestampMs) > 30_000) return false
  const optTitle = opt.title.toLowerCase()
  const changeAction = `${change.action} ${change.label || ''}`.toLowerCase()
  const changeGroup = typeof change.details?.group === 'string' ? change.details.group.toLowerCase() : ''

  if (optTitle.startsWith('adjusted run')) {
    return /adjust|vuser|tps|duration|load/.test(changeAction) && !/runtime_settings|input|param/.test(changeAction)
  }
  if (optTitle.startsWith('runtime settings updated')) {
    if (!/runtime_settings|settings/.test(changeAction)) return false
    const groupMatch = optTitle.match(/runtime settings updated for (.+)$/)
    if (groupMatch && changeGroup) return groupMatch[1].trim() === changeGroup
    return true
  }
  if (optTitle.startsWith('inputs updated')) {
    if (!/input|param/.test(changeAction)) return false
    const groupMatch = optTitle.match(/inputs updated for (.+)$/)
    if (groupMatch && changeGroup) return groupMatch[1].trim().includes(changeGroup)
    return true
  }
  const changeText = `${changeAction} ${formatManifestChangeDetail(change) || ''}`.toLowerCase()
  if (changeText.includes(optTitle) || optTitle.includes(changeAction)) return true
  const optTokens = new Set(optTitle.split(/[^a-z0-9]+/).filter(token => token.length >= 3))
  const changeTokens = changeText.split(/[^a-z0-9]+/).filter(token => token.length >= 3)
  const overlap = changeTokens.filter(token => optTokens.has(token)).length
  return overlap >= 2
}

function formatManifestChangeDetail(change: TestRunManifestRuntimeChange): string | undefined {
  const parts: string[] = []
  const actor = change.actor_display_name || change.actor_subject || change.actor_type
  if (actor) parts.push(actor)
  if (change.details) {
    const group = typeof change.details.group === 'string' ? change.details.group : ''
    const target = change.details.target_vusers ?? change.details.target_tps ?? change.details.new_duration ?? change.details.scenario_duration
    if (group && target !== undefined) parts.push(`${group} → ${String(target)}`)
    else if (target !== undefined) parts.push(String(target))
  }
  return parts.length > 0 ? parts.join(' · ') : undefined
}

export function buildRunEventStream({
  accumulator,
  test,
  thresholdAlerts,
  telemetryDiagnostics = [],
  manifest,
  notes = [],
}: {
  accumulator: RunEventStreamAccumulator
  test: TestSummary
  thresholdAlerts: ThresholdAlertEntry[]
  telemetryDiagnostics?: TelemetryDiagnosticEntry[]
  manifest?: TestRunManifest | null
  notes?: TestNote[]
}): RunEventStreamSnapshot {
  const startedMsRaw = Date.parse(test.started_at || test.start_time || '')
  const runStartedMs = Number.isFinite(startedMsRaw) ? startedMsRaw : undefined

  const alertItems: RunEventItem[] = thresholdAlerts.map(alert => {
    const metricLabel = thresholdAlertMetricLabel(alert.metric)
    const duration = !alert.active && alert.resolvedAt
      ? formatAlertDuration(alert.firstSeenAt, alert.resolvedAt)
      : undefined
    const peakText = formatAlertValueWithUnit(alert.metric, alert.peakValue ?? alert.value)
    const statusParts: string[] = []
    if (!alert.active) {
      statusParts.push(`Resolved${duration ? ` after ${duration}` : ''}`)
      statusParts.push(`peak ${peakText}`)
    } else if (alert.occurrences > 1) {
      statusParts.push(`peak ${peakText}`)
    }
    if (alert.dependencyTarget) statusParts.push(alert.dependencyTarget)
    const tsMs = parseMs(alert.active ? alert.lastSeenAt : alert.resolvedAt || alert.lastSeenAt)
    return {
      id: `threshold:${alert.key}`,
      category: 'alert',
      severity: !alert.active
        ? 'info'
        : alert.action === 'stop_requested' || alert.metric === 'error_pct'
          ? 'danger'
          : 'warning',
      timestampMs: tsMs,
      wallTime: formatWallTime(tsMs),
      elapsedLabel: formatElapsedOffset(tsMs, runStartedMs),
      title: formatThresholdAlertSummary(alert),
      detail: statusParts.length > 0 ? statusParts.join(' · ') : undefined,
      badge: !alert.active
        ? 'Resolved'
        : alert.action === 'stop_requested'
          ? 'Auto-stop'
          : alert.action === 'advisory'
            ? 'Anomaly'
            : alert.acknowledged
              ? 'Acknowledged'
              : 'Active breach',
      active: alert.active,
      acknowledged: alert.acknowledged,
      alertKey: alert.key,
      occurrences: alert.occurrences,
      action: alert.active && !alert.acknowledged
        ? { kind: 'ack_alert', alertKey: alert.key, label: `Ack ${metricLabel} alert` }
        : undefined,
    }
  })

  const seenDiagKeys = new Map<string, number>()
  const diagItems: RunEventItem[] = telemetryDiagnostics.map((entry) => {
    const baseKey = `diag:${entry.timestamp}:${entry.diagnostic.summary}`
    const occ = seenDiagKeys.get(baseKey) ?? 0
    seenDiagKeys.set(baseKey, occ + 1)
    const id = occ === 0 ? baseKey : `${baseKey}:${occ}`
    const tsMs = parseMs(entry.timestamp)
    const sev = entry.diagnostic.severity === 'danger'
      ? 'danger'
      : entry.diagnostic.severity === 'warning'
        ? 'warning'
        : 'info'
    return {
      id,
      category: 'infra',
      severity: sev,
      timestampMs: tsMs,
      wallTime: formatWallTime(tsMs),
      elapsedLabel: formatElapsedOffset(tsMs, runStartedMs),
      title: entry.diagnostic.summary,
      detail: entry.diagnostic.conditions?.join(' · ') || undefined,
      badge: 'Telemetry',
      action: { kind: 'view_infrastructure' },
    }
  })

  const manifestChanges = manifest?.runtime_changes || []
  const changeItems: RunEventItem[] = manifestChanges.map(change => {
    const tsMs = parseMs(change.created_at)
    return {
      id: `change:${change.id || `${change.action}:${change.created_at}`}`,
      category: 'change',
      severity: 'info',
      timestampMs: tsMs,
      wallTime: formatWallTime(tsMs),
      elapsedLabel: formatElapsedOffset(tsMs, runStartedMs),
      title: change.label || change.action,
      detail: formatManifestChangeDetail(change),
      badge: change.status || 'Recorded',
    }
  })

  // Keep optimistic local receipts until a matching durable manifest change arrives for each one.
  const matchedManifestIndices = new Set<number>()
  const dedupedOptimistic = accumulator.optimisticChanges.filter(opt => {
    const matchIndex = manifestChanges.findIndex((mc, index) => (
      !matchedManifestIndices.has(index) && optimisticMatchesManifestChange(opt, mc)
    ))
    if (matchIndex >= 0) {
      matchedManifestIndices.add(matchIndex)
      return false
    }
    return true
  })

  const noteItems: RunEventItem[] = notes.map(note => {
    const tsMs = parseMs(note.updated_at || note.created_at)
    return {
      id: `note:${note.id}`,
      category: 'change',
      severity: 'info',
      timestampMs: tsMs,
      wallTime: formatWallTime(tsMs),
      elapsedLabel: formatElapsedOffset(tsMs, runStartedMs),
      title: `Run note${note.created_by ? ` · ${note.created_by}` : ''}`,
      detail: note.body,
      badge: 'Note',
      action: { kind: 'open_notes' },
    }
  })

  const combined = [
    ...alertItems,
    ...accumulator.events,
    ...diagItems,
    ...changeItems,
    ...dedupedOptimistic,
    ...noteItems,
  ]
    .sort((left, right) => right.timestampMs - left.timestampMs || left.id.localeCompare(right.id))
    .slice(0, MAX_STREAM_ITEMS)

  const counts: Record<'all' | RunEventCategory, number> = {
    all: combined.length,
    alert: 0,
    error: 0,
    infra: 0,
    change: 0,
  }
  for (const item of combined) {
    counts[item.category] += 1
  }

  const pinnedAlerts = thresholdAlerts.filter(alert => alert.active && !alert.acknowledged)
  return {
    items: combined,
    pinnedAlerts,
    unacknowledgedAlertCount: pinnedAlerts.length,
    counts,
  }
}
