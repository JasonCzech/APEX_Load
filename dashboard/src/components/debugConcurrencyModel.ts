import type {
  BrowserReplayEvent,
  ScriptDebugConcurrencyOptions,
  ScriptDebugLogEntry,
  ScriptDebugSession,
} from '../types/replay'

export const CONCURRENCY_DEBUG_PROTOCOLS = new Set(['http', 'soap', 'websocket', 'grpc'])

export const DEBUG_CONCURRENCY_STORAGE_KEY = 'apexload.debug.concurrency.v1'

export interface ConcurrencyDialogDraft {
  vusers: number
  stopMode: 'duration' | 'iterations'
  durationSeconds: number
  iterationsPerVUser: number
  rampUpSeconds: number
  thinkTime: 'script' | 'ignore'
  sampledVUsers: number
}

export const DEFAULT_CONCURRENCY_DIALOG_DRAFT: ConcurrencyDialogDraft = {
  vusers: 5,
  stopMode: 'iterations',
  durationSeconds: 30,
  iterationsPerVUser: 3,
  rampUpSeconds: 0,
  thinkTime: 'script',
  sampledVUsers: 3,
}

export function normalizeConcurrencyDialogDraft(
  raw: unknown,
  limits?: Partial<{ max_vusers: number; max_duration_seconds: number; max_iterations: number }> | null,
): ConcurrencyDialogDraft {
  const rec = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {}
  const maxVUsers = Math.max(2, limits?.max_vusers ?? 50)
  const maxDuration = Math.max(1, limits?.max_duration_seconds ?? 600)
  const maxIterations = Math.max(1, limits?.max_iterations ?? 100)
  const intOr = (val: unknown, fallback: number, min: number, max: number) => {
    const num = typeof val === 'number' && Number.isFinite(val) ? Math.trunc(val) : fallback
    return Math.min(max, Math.max(min, num))
  }
  const vusers = intOr(rec.vusers, DEFAULT_CONCURRENCY_DIALOG_DRAFT.vusers, 2, maxVUsers)
  const stopMode = rec.stopMode === 'duration' ? 'duration' : 'iterations'
  const durationSeconds = intOr(rec.durationSeconds, DEFAULT_CONCURRENCY_DIALOG_DRAFT.durationSeconds, 1, maxDuration)
  const iterationsPerVUser = intOr(rec.iterationsPerVUser, DEFAULT_CONCURRENCY_DIALOG_DRAFT.iterationsPerVUser, 1, maxIterations)
  const rampMax = stopMode === 'duration' ? Math.max(0, Math.min(300, durationSeconds - 1)) : 300
  const rampUpSeconds = intOr(rec.rampUpSeconds, DEFAULT_CONCURRENCY_DIALOG_DRAFT.rampUpSeconds, 0, rampMax)
  const thinkTime = rec.thinkTime === 'ignore' ? 'ignore' : 'script'
  const sampledVUsers = intOr(rec.sampledVUsers, DEFAULT_CONCURRENCY_DIALOG_DRAFT.sampledVUsers, 1, Math.min(10, vusers))
  return {
    vusers,
    stopMode,
    durationSeconds,
    iterationsPerVUser,
    rampUpSeconds,
    thinkTime,
    sampledVUsers,
  }
}

export function toConcurrencyOptions(draft: ConcurrencyDialogDraft): ScriptDebugConcurrencyOptions {
  return {
    vusers: draft.vusers,
    stop: draft.stopMode === 'duration'
      ? { mode: 'duration', duration_seconds: draft.durationSeconds }
      : { mode: 'iterations', iterations_per_vuser: draft.iterationsPerVUser },
    ramp_up_seconds: draft.rampUpSeconds,
    think_time: draft.thinkTime,
    capture: { sampled_vusers: draft.sampledVUsers },
  }
}

export function concurrencyDialogDraftFromConfig(
  config: ScriptDebugConcurrencyOptions | null | undefined,
): Partial<ConcurrencyDialogDraft> | null {
  if (!config) return null
  return {
    vusers: config.vusers,
    stopMode: config.stop.mode === 'duration' ? 'duration' : 'iterations',
    ...(config.stop.duration_seconds != null ? { durationSeconds: config.stop.duration_seconds } : {}),
    ...(config.stop.iterations_per_vuser != null ? { iterationsPerVUser: config.stop.iterations_per_vuser } : {}),
    rampUpSeconds: config.ramp_up_seconds ?? 0,
    thinkTime: config.think_time === 'ignore' ? 'ignore' : 'script',
    sampledVUsers: config.capture?.sampled_vusers ?? DEFAULT_CONCURRENCY_DIALOG_DRAFT.sampledVUsers,
  }
}

export function concurrencyDebugProtocolUnsupportedReason(protocol?: string): string | null {
  const normalized = (protocol || 'http').trim().toLowerCase() || 'http'
  if (CONCURRENCY_DEBUG_PROTOCOLS.has(normalized)) return null
  return `Multi-VUser debug supports HTTP, SOAP, WebSocket, and gRPC scripts only (current protocol: ${normalized}).`
}

export function isConcurrencySession(session: ScriptDebugSession | null | undefined, config?: ScriptDebugConcurrencyOptions | null): boolean {
  return Boolean(session?.mode === 'concurrency' || session?.concurrency || config)
}

export function highestConcurrencyEventCursor(events: readonly BrowserReplayEvent[] | undefined): number {
  if (!events?.length) return -1
  let maxIdx = -1
  for (let i = 0; i < events.length; i += 1) {
    const idx = events[i]?.event_index
    if (typeof idx === 'number' && Number.isInteger(idx) && idx > maxIdx) maxIdx = idx
  }
  return maxIdx
}

export function highestConcurrencyLogCursor(logs: readonly ScriptDebugLogEntry[] | undefined): number {
  if (!logs?.length) return -1
  let maxSeq = -1
  for (let i = 0; i < logs.length; i += 1) {
    const seq = logs[i]?.seq
    if (typeof seq === 'number' && Number.isInteger(seq) && seq > maxSeq) maxSeq = seq
  }
  return maxSeq
}

export function mergeConcurrencyCursorEvents(
  prevEvents: readonly BrowserReplayEvent[] | undefined,
  deltaEvents: readonly BrowserReplayEvent[] | undefined,
): BrowserReplayEvent[] {
  const existing = Array.isArray(prevEvents) ? prevEvents : []
  if (!deltaEvents?.length) return [...existing]
  const indexed = new Map<number, BrowserReplayEvent>()
  let nextIndex = 0
  existing.forEach((entry, index) => {
    if (!entry) return
    const key = typeof entry.event_index === 'number' && entry.event_index >= 0 ? entry.event_index : index
    indexed.set(key, entry)
    if (key >= nextIndex) nextIndex = key + 1
  })
  for (const ev of deltaEvents) {
    if (!ev) continue
    const key = typeof ev.event_index === 'number' && ev.event_index >= 0 ? ev.event_index : nextIndex
    if (key >= nextIndex) nextIndex = key + 1
    indexed.set(key, { ...ev, event_index: key })
  }
  return [...indexed.entries()].sort(([left], [right]) => left - right).map(([, entry]) => entry)
}

export function mergeConcurrencyCursorLogs(
  prevLogs: readonly ScriptDebugLogEntry[] | undefined,
  deltaLogs: readonly ScriptDebugLogEntry[] | undefined,
): ScriptDebugLogEntry[] {
  const existing = Array.isArray(prevLogs) ? prevLogs : []
  const incoming = Array.isArray(deltaLogs) ? deltaLogs : []
  if (incoming.length === 0) return existing === prevLogs ? [...existing] : []
  const byKey = new Map<string, ScriptDebugLogEntry>()
  const keyFor = (entry: ScriptDebugLogEntry, fallbackIndex: number) =>
    typeof entry.seq === 'number' ? `seq:${entry.seq}` : entry.id ? `id:${entry.id}` : `idx:${fallbackIndex}`
  existing.forEach((entry, index) => byKey.set(keyFor(entry, index), entry))
  incoming.forEach((entry, index) => byKey.set(keyFor(entry, existing.length + index), entry))
  return [...byKey.values()].sort((left, right) => {
    const lSeq = typeof left.seq === 'number' ? left.seq : Number.MAX_SAFE_INTEGER
    const rSeq = typeof right.seq === 'number' ? right.seq : Number.MAX_SAFE_INTEGER
    if (lSeq !== rSeq) return lSeq - rSeq
    return (left.id || '').localeCompare(right.id || '')
  })
}

export function compareConcurrencyVUserIds(a: number, b: number): number {
  if (a === b) return 0
  if (a < 0) return 1
  if (b < 0) return -1
  return a - b
}

export function availableCapturedVUsers(
  events: readonly BrowserReplayEvent[] | undefined,
  logs: readonly ScriptDebugLogEntry[] | undefined,
): number[] {
  const ids = new Set<number>()
  for (const ev of events || []) {
    if (typeof ev?.vuser_id === 'number') ids.add(ev.vuser_id)
  }
  for (const entry of logs || []) {
    if (typeof entry?.vuser_id === 'number') ids.add(entry.vuser_id)
  }
  return [...ids].sort(compareConcurrencyVUserIds)
}

export function formatConcurrencyVUserLabel(vuserId: number): string {
  return vuserId < 0 ? 'Lifecycle (at once)' : `VUser ${vuserId}`
}

export function formatConcurrencyStopCondition(config?: ScriptDebugConcurrencyOptions | null): string {
  if (!config) return ''
  if (config.stop.mode === 'duration') {
    const secs = config.stop.duration_seconds ?? 0
    return `${secs}s duration`
  }
  const iters = config.stop.iterations_per_vuser ?? 1
  return `${iters} ${iters === 1 ? 'iteration' : 'iterations'} per VUser`
}

export function formatConcurrencyClock(ms: number): string {
  const totalSeconds = Math.max(0, Math.floor(ms / 1000))
  const hours = Math.floor(totalSeconds / 3600)
  const minutes = Math.floor((totalSeconds % 3600) / 60)
  const seconds = totalSeconds % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return hours > 0 ? `${pad(hours)}:${pad(minutes)}:${pad(seconds)}` : `${pad(minutes)}:${pad(seconds)}`
}
