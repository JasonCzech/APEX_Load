import type { ScriptConfig } from '../types/scripts'
import type { RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { getCanonicalGroupForSection, type CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { runtimeConfigGroupLabel } from '../types/generated/runtimeConfigCatalog'
import { effectiveThinkTimeMode } from './thinkTimeConfig'
import { formatMillisecondsRangeWithHint, formatMillisecondsWithHint, formatThinkTimeMean } from './runtimeTiming'

/** The engine caps an exponential think-time draw at this multiple of max_ms. */
export const EXPONENTIAL_THINK_TIME_CAP_FACTOR = 4

/**
 * Longest exponential think time before Limit (s), in ms, mirroring
 * engine computeThinkTime: the draw is capped at max_ms × 4, then the
 * multiplier (<= 0 means 1) is applied, then limit_ms. Returns 0 when
 * max_ms is unset (no cap).
 */
export function exponentialThinkTimeStopMs(think: { max_ms?: number; multiplier?: number } | undefined): number {
  const maxMs = think?.max_ms ?? 0
  if (!(maxMs > 0)) return 0
  const multiplier = typeof think?.multiplier === 'number' && Number.isFinite(think.multiplier) && think.multiplier > 0 ? think.multiplier : 1
  return maxMs * EXPONENTIAL_THINK_TIME_CAP_FACTOR * multiplier
}

/**
 * Runtime spelling of run_logic.workload_model, mirroring
 * dsl.CanonicalWorkloadModel: trimmed, lowercased, empty = "closed". The
 * engine treats "Open" or " open " as the open arrival-rate model.
 */
export function canonicalWorkloadModel(value: string | undefined | null): string {
  const normalized = (value ?? '').trim().toLowerCase()
  return normalized === '' ? 'closed' : normalized
}

export function isOpenWorkloadModel(config: Pick<ScriptConfig, 'run_logic'>): boolean {
  return canonicalWorkloadModel(config.run_logic?.workload_model) === 'open'
}

/** The visible column headings of a rate stage table (Author and scenario), in input order. */
export const RATE_STAGE_COLUMNS = ['Duration (s)', 'Target TPS', 'End TPS', 'Warm-up'] as const

/**
 * Runtime spelling of pacing.type, mirroring dsl.CanonicalPacingType:
 * trimmed, lowercased, empty = "none". Stored "TPS" or " tps " is TPS pacing.
 */
export function canonicalPacingType(value: string | undefined | null): string {
  const normalized = (value ?? '').trim().toLowerCase()
  return normalized === '' ? 'none' : normalized
}

/**
 * Mirrors dsl.ValidateWorkloadSettingsIssues for open workloads: pacing must
 * canonicalize to tps, and either pacing.tps is finite and positive or at
 * least one rate stage has a positive target_tps or end_tps.
 */
export function openWorkloadPacingIsValid(pacing: ScriptConfig['pacing'] | undefined): boolean {
  if (canonicalPacingType(pacing?.type) !== 'tps') return false
  const tps = pacing?.tps
  if (typeof tps === 'number' && Number.isFinite(tps) && tps > 0) return true
  const stages = pacing?.rate_stages
  return Array.isArray(stages) && stages.some(stage => (stage?.target_tps ?? 0) > 0 || (typeof stage?.end_tps === 'number' && stage.end_tps > 0))
}

const RUNTIME_WORKSPACE_SECTIONS: {
  id: RuntimeSettingsSectionId
  label: string
  fields: (keyof ScriptConfig)[]
}[] = [
  { id: 'script_config', label: 'Script configuration', fields: ['base_url', 'native_services', 'jmeter', 'sampler_schedules'] },
  { id: 'runlogic', label: 'Run logic', fields: ['run_logic', 'pacing'] },
  { id: 'pacing', label: 'Iteration pacing', fields: ['pacing'] },
  { id: 'think', label: 'Think time', fields: ['think_time'] },
  // A browser script edits config.browser on the HTTP transport section's
  // Playwright tab, so its edits mark this section modified.
  { id: 'http', label: 'HTTP transport', fields: ['http', 'browser'] },
  { id: 'browser_emulation', label: 'Browser emulation', fields: ['browser_emulation'] },
  { id: 'errors', label: 'Error handling', fields: ['error_handling', 'results'] },
  { id: 'log', label: 'Logging', fields: ['log'] },
  { id: 'soap', label: 'SOAP settings', fields: ['soap'] },
  { id: 'java_http', label: 'Java over HTTP', fields: ['java_http'] },
  { id: 'java_vuser', label: 'Java VUser', fields: ['java_vuser'] },
  { id: 'jms', label: 'JMS runtime', fields: ['jms'] },
  { id: 'kafka', label: 'Kafka runtime', fields: ['kafka'] },
  { id: 'eventhubs', label: 'Event Hubs runtime', fields: ['eventhubs'] },
  { id: 'websocket', label: 'WebSocket runtime', fields: ['websocket'] },
  { id: 'grpc', label: 'gRPC runtime', fields: ['grpc'] },
  { id: 'database', label: 'Database runtime', fields: ['database'] },
  { id: 'network', label: 'Network runtime', fields: ['network'] },
  { id: 'appium', label: 'Appium device', fields: ['appium'] },
  { id: 'web_runtime', label: 'Web HTTP/HTML compatibility', fields: ['web_runtime'] },
  { id: 'imported_source', label: 'Imported source runtime settings', fields: [] },
]

/**
 * The Author view's runtime categories, each under the canonical group the
 * taxonomy places its section in (getCanonicalGroupForSection), with that
 * group's catalog label, so a regrouped section or renamed group follows here.
 */
export const RUNTIME_WORKSPACE_CATEGORIES: {
  canonicalGroupId: CanonicalRuntimeGroupId
  group: string
  id: RuntimeSettingsSectionId
  label: string
  fields: (keyof ScriptConfig)[]
}[] = RUNTIME_WORKSPACE_SECTIONS.map(section => {
  const canonicalGroupId = getCanonicalGroupForSection(section.id)
  return { ...section, canonicalGroupId, group: runtimeConfigGroupLabel(canonicalGroupId) }
})

export function runtimeStopConditions(config: ScriptConfig): string[] {
  const logic = config.run_logic
  return [
    logic?.iterations ? isOpenWorkloadModel(config) ? `${logic.iterations} × assigned workers total arrivals` : `${logic.iterations} iterations per VUser` : '',
    logic?.global_iterations ? `${logic.global_iterations} shared iterations` : '',
    logic?.max_transactions ? `${logic.max_transactions} transactions` : '',
    'Duration set by the scenario or run',
  ].filter(Boolean)
}

/** A timing issue with the Author section whose fields it is about. */
export interface RuntimeTimingIssue {
  section: Extract<RuntimeSettingsSectionId, 'runlogic' | 'pacing' | 'think'>
  message: string
}

/** The timing issues of a script config, each with the section it belongs to. */
export function runtimeTimingIssueEntries(config: ScriptConfig): RuntimeTimingIssue[] {
  const issues: RuntimeTimingIssue[] = []
  const push = (section: RuntimeTimingIssue['section'], message: string) => issues.push({ section, message })
  if (isOpenWorkloadModel(config) && !openWorkloadPacingIsValid(config.pacing)) push('pacing', 'Open arrival-rate requires TPS pacing and a target greater than zero.')
  if (
    config.run_logic?.termination_mode === 'iterations' &&
    ((config.run_logic?.iterations ?? 0) <= 0 ||
      canonicalWorkloadModel(config.run_logic?.workload_model) !== 'closed' ||
      (config.run_logic?.global_iterations ?? 0) > 0 ||
      (config.run_logic?.max_transactions ?? 0) > 0)
  ) {
    push('runlogic', 'Iteration termination requires positive per-user iterations, closed workload, and no shared execution limits.')
  }
  const pacing = config.pacing
  const pacingType = canonicalPacingType(pacing?.type)
  if (pacingType === 'random_delay' && (pacing?.max_delay_ms ?? 0) < (pacing?.min_delay_ms ?? 0)) push('pacing', 'Maximum pacing delay must be at least the minimum delay.')
  if (pacingType === 'random_interval' && (pacing?.max_interval_ms ?? 0) < (pacing?.min_interval_ms ?? 0)) push('pacing', 'Maximum pacing interval must be at least the minimum interval.')
  const arrivalProcess = pacing?.arrival_process?.trim().toLowerCase()
  const burstiness = pacing?.burstiness
  if (arrivalProcess === 'gamma' && !(typeof burstiness === 'number' && Number.isFinite(burstiness) && burstiness > 0 && burstiness <= 1000)) push('pacing', 'Gamma arrivals need a burstiness above 0 and at most 1000.')
  const think = config.think_time
  const thinkMode = effectiveThinkTimeMode(think)
  const thinkIsExponential = thinkMode === 'exponential'
  // DSL validation (validate.go validateThinkTime) rejects min_ms > max_ms for
  // every type whenever max_ms > 0, exponential included. The engine's 4 ×
  // max_ms exponential cap is explained as help text only.
  if (!think?.ignore && (think?.max_ms ?? 0) > 0 && (think?.max_ms ?? 0) < (think?.min_ms ?? 0)) push('think', thinkIsExponential ? 'Cap base must be at least the minimum think time.' : 'Maximum think time must be at least the minimum think time.')
  if (thinkMode === 'random_percentage' && think && ((think.min_percent ?? 0) < 0 || (think.max_percent ?? 0) > 10000 || (think.max_percent ?? 0) < (think.min_percent ?? 0))) push('think', 'Think-time percentages must satisfy 0 ≤ minimum ≤ maximum ≤ 10000.')
  return issues
}

export function effectiveThinkTimeLabel(config: ScriptConfig): string {
  const think = config.think_time
  // The mode the engine samples: an empty, none or unknown type runs no delay.
  const effectiveType = effectiveThinkTimeMode(think)
  if (!think || think.ignore || effectiveType === 'none') return 'No think-time delay'
  const base = effectiveType === 'random_percentage' ? `${think.min_percent ?? 0}–${think.max_percent ?? 0}% of recorded action delays` : effectiveType === 'recorded' ? 'Recorded action delays' : effectiveType === 'uniform' ? `Uniform · ${formatMillisecondsRangeWithHint(think.min_ms, think.max_ms)}` : formatThinkTimeMean(effectiveType, think?.mean_ms)
  return `${base} × ${think?.multiplier || 1}${think?.limit_ms ? `, capped at ${formatMillisecondsWithHint(think.limit_ms)}` : ''}`
}

export const RUNTIME_SEARCH_TERMS: Partial<Record<RuntimeSettingsSectionId, string>> = {
  http: 'proxy timeout redirect cookies headers cache connection tls certificate socket keep alive http2',
  think: 'delay distribution mean gaussian uniform recorded multiplier limit ignore',
  pacing: 'rate tps interval random delay',
  runlogic: 'iterations global transactions arrival open closed max in flight rate cap',
  errors: 'continue fail retry backoff handling transaction sla phase sla transaction_rules dns connect tls server download',
  log: 'diagnostic capture verbosity level',
  browser_emulation: 'user agent language device browser cache session identity',
  imported_source: 'block scheduling action sequence order preserved source',
  kafka: 'brokers bootstrap topic sasl oauth tls acks idempotence compression batching linger consumer group offset isolation schema registry serialization avro',
  jms: 'broker destination queue topic properties acknowledgement delivery tls',
  eventhubs: 'namespace hub partition consumer processor checkpoint owner level tail',
  grpc: 'reflection proto metadata authority plaintext',
  database: 'driver sqlite postgres dsn rows connections read only rollback',
  network: 'smtp from to recipients ldap base dn ftp tcp udp dns',
  java_vuser: 'jvm classpath startup action timeout parameter braces delimiters',
}

export function runtimeTimingIssues(config: ScriptConfig): string[] {
  return runtimeTimingIssueEntries(config).map(issue => issue.message)
}
