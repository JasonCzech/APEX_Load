import type {
  ScriptConfig,
  ScriptDefinition,
  TransactionSLAConfig,
  TransactionSLATarget,
} from '../types/scripts'

export const BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT = 95
export const MAX_TRANSACTION_SLA_THRESHOLD_MS = 3_600_000
export const MAX_TRANSACTION_SLA_ENTRIES = 256
export const MAX_TRANSACTION_SLA_NAME_BYTES = 256

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || code === 0x7f) return true
  }
  return false
}

export function validateTransactionSlaName(
  raw: string,
): { valid: true; name: string } | { valid: false; error: string } {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { valid: false, error: 'Enter a transaction name.' }
  }
  if (hasControlChar(trimmed)) {
    return { valid: false, error: 'Transaction name must not contain control characters.' }
  }
  if (new TextEncoder().encode(trimmed).length > MAX_TRANSACTION_SLA_NAME_BYTES) {
    return {
      valid: false,
      error: `Transaction name must be at most ${MAX_TRANSACTION_SLA_NAME_BYTES} bytes.`,
    }
  }
  return { valid: true, name: trimmed }
}

export interface ScriptTransactionSlaEntryMatch {
  key: string
  target: TransactionSLATarget
}

export type EffectiveScriptTransactionSlaStatus =
  | 'explicit'
  | 'inherits_default'
  | 'excluded'
  | 'none'

export interface EffectiveScriptTransactionSla {
  status: EffectiveScriptTransactionSlaStatus
  thresholdMs?: number
  requiredMetPct: number
  explicitEntryKey?: string
  target?: TransactionSLATarget
}

export interface TransactionSlaDialogDraft {
  thresholdMs?: number
  requiredMetPct?: number
  disabled?: boolean
}

function normalizeSlaName(name: string): string {
  return name.trim().toLowerCase()
}

function cloneTarget(target: TransactionSLATarget): TransactionSLATarget | null {
  const next: TransactionSLATarget = {}
  if (target.disabled) next.disabled = true
  if (!next.disabled && typeof target.threshold_ms === 'number' && Number.isFinite(target.threshold_ms)) {
    next.threshold_ms = target.threshold_ms
  }
  if (!next.disabled && typeof target.required_met_pct === 'number' && Number.isFinite(target.required_met_pct)) {
    next.required_met_pct = target.required_met_pct
  }
  if (!next.disabled && next.threshold_ms === undefined && next.required_met_pct === undefined) {
    return null
  }
  return next
}

/**
 * Strip empty transaction targets and empty container objects from a script's
 * `config.transaction_sla` block without mutating the input.
 */
export function pruneTransactionSlaConfig(
  sla: TransactionSLAConfig | undefined,
): TransactionSLAConfig | undefined {
  if (!sla) return undefined
  const next: TransactionSLAConfig = {}
  if (typeof sla.default_threshold_ms === 'number' && Number.isFinite(sla.default_threshold_ms)) {
    next.default_threshold_ms = sla.default_threshold_ms
  }
  if (typeof sla.default_required_met_pct === 'number' && Number.isFinite(sla.default_required_met_pct)) {
    next.default_required_met_pct = sla.default_required_met_pct
  }
  if (sla.transactions) {
    const cleanedTransactions: Record<string, TransactionSLATarget> = {}
    for (const [rawKey, rawTarget] of Object.entries(sla.transactions)) {
      const trimmedKey = rawKey.trim()
      if (!trimmedKey || !rawTarget) continue
      const cleaned = cloneTarget(rawTarget)
      if (cleaned) {
        cleanedTransactions[trimmedKey] = cleaned
      }
    }
    if (Object.keys(cleanedTransactions).length > 0) {
      next.transactions = cleanedTransactions
    }
  }
  if (
    next.default_threshold_ms === undefined
    && next.default_required_met_pct === undefined
    && (!next.transactions || Object.keys(next.transactions).length === 0)
  ) {
    return undefined
  }
  return next
}

function withUpdatedTransactionSlaConfig(
  script: ScriptDefinition,
  nextSla: TransactionSLAConfig | undefined,
): ScriptDefinition {
  const pruned = pruneTransactionSlaConfig(nextSla)
  const nextConfig: ScriptConfig = { ...script.config }
  if (pruned) {
    nextConfig.transaction_sla = pruned
  } else {
    delete nextConfig.transaction_sla
  }
  return {
    ...script,
    config: nextConfig,
  }
}

export interface ScriptTransactionSlaContainer {
  config?: {
    transaction_sla?: TransactionSLAConfig
  }
}

/**
 * Look up an explicit entry in `script.config.transaction_sla.transactions`,
 * matching trimmed transaction names case-insensitively.
 */
export function getScriptTransactionSlaEntry(
  script: ScriptTransactionSlaContainer,
  name: string,
): ScriptTransactionSlaEntryMatch | null {
  const needle = normalizeSlaName(name)
  const transactions = script.config?.transaction_sla?.transactions
  if (!needle || !transactions) return null
  for (const [key, target] of Object.entries(transactions)) {
    if (normalizeSlaName(key) === needle && target) {
      return { key, target }
    }
  }
  return null
}

/**
 * Return a new ScriptDefinition with `target` stored for `name` (replacing any
 * case-insensitively matching key in place). An empty target removes the entry.
 */
export function setScriptTransactionSlaEntry(
  script: ScriptDefinition,
  name: string,
  target: TransactionSLATarget,
): ScriptDefinition {
  const trimmed = name.trim()
  if (!trimmed) return script
  const cleaned = cloneTarget(target)
  if (!cleaned) {
    return clearScriptTransactionSlaEntry(script, trimmed)
  }
  const existing = script.config?.transaction_sla
  const match = getScriptTransactionSlaEntry(script, trimmed)
  const nextTransactions: Record<string, TransactionSLATarget> = {}
  if (existing?.transactions) {
    for (const [key, value] of Object.entries(existing.transactions)) {
      if (match && key === match.key) {
        nextTransactions[trimmed] = cleaned
      } else {
        nextTransactions[key] = value
      }
    }
  }
  if (!match) {
    nextTransactions[trimmed] = cleaned
  }
  return withUpdatedTransactionSlaConfig(script, {
    ...existing,
    transactions: nextTransactions,
  })
}

/**
 * Return a new ScriptDefinition with any case-insensitively matching entry
 * for `name` removed from `config.transaction_sla.transactions`.
 */
export function clearScriptTransactionSlaEntry(
  script: ScriptDefinition,
  name: string,
): ScriptDefinition {
  const needle = normalizeSlaName(name)
  const existing = script.config?.transaction_sla
  if (!needle || !existing?.transactions) return script
  let removed = false
  const nextTransactions: Record<string, TransactionSLATarget> = {}
  for (const [key, value] of Object.entries(existing.transactions)) {
    if (normalizeSlaName(key) === needle) {
      removed = true
      continue
    }
    nextTransactions[key] = value
  }
  if (!removed) return script
  return withUpdatedTransactionSlaConfig(script, {
    ...existing,
    transactions: nextTransactions,
  })
}

/**
 * Return a new ScriptDefinition with updated script-wide transaction SLA defaults.
 * Passing `undefined` clears that default field cleanly.
 */
export function setScriptTransactionSlaDefaults(
  script: ScriptDefinition,
  defaults: { thresholdMs?: number; requiredMetPct?: number },
): ScriptDefinition {
  const existing = script.config?.transaction_sla
  const nextSla: TransactionSLAConfig = {
    ...(existing || {}),
  }
  if ('thresholdMs' in defaults) {
    if (defaults.thresholdMs === undefined) {
      delete nextSla.default_threshold_ms
    } else {
      nextSla.default_threshold_ms = defaults.thresholdMs
    }
  }
  if ('requiredMetPct' in defaults) {
    if (defaults.requiredMetPct === undefined) {
      delete nextSla.default_required_met_pct
    } else {
      nextSla.default_required_met_pct = defaults.requiredMetPct
    }
  }
  return withUpdatedTransactionSlaConfig(script, nextSla)
}

/**
 * Compute the effective script-level SLA for a single named transaction by
 * combining `config.transaction_sla.transactions[name]` with script defaults.
 */
export function resolveEffectiveScriptTransactionSla(
  script: ScriptTransactionSlaContainer,
  name: string,
): EffectiveScriptTransactionSla {
  const sla = script.config?.transaction_sla
  const defaultThreshold =
    typeof sla?.default_threshold_ms === 'number'
    && Number.isFinite(sla.default_threshold_ms)
    && sla.default_threshold_ms > 0
      ? sla.default_threshold_ms
      : undefined
  const defaultPct =
    typeof sla?.default_required_met_pct === 'number'
    && Number.isFinite(sla.default_required_met_pct)
    && sla.default_required_met_pct > 0
      ? sla.default_required_met_pct
      : BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT

  const match = getScriptTransactionSlaEntry(script, name)
  if (match?.target.disabled) {
    return {
      status: 'excluded',
      requiredMetPct: defaultPct,
      explicitEntryKey: match.key,
      target: match.target,
    }
  }

  const explicitThreshold =
    typeof match?.target.threshold_ms === 'number'
    && Number.isFinite(match.target.threshold_ms)
    && match.target.threshold_ms > 0
      ? match.target.threshold_ms
      : undefined
  const explicitPct =
    typeof match?.target.required_met_pct === 'number'
    && Number.isFinite(match.target.required_met_pct)
    && match.target.required_met_pct > 0
      ? match.target.required_met_pct
      : undefined

  const requiredMetPct = explicitPct ?? defaultPct

  if (explicitThreshold !== undefined) {
    return {
      status: 'explicit',
      thresholdMs: explicitThreshold,
      requiredMetPct,
      explicitEntryKey: match?.key,
      target: match?.target,
    }
  }

  if (defaultThreshold !== undefined) {
    return {
      status: explicitPct !== undefined ? 'explicit' : 'inherits_default',
      thresholdMs: defaultThreshold,
      requiredMetPct,
      explicitEntryKey: match?.key,
      target: match?.target,
    }
  }

  return {
    status: 'none',
    requiredMetPct,
    explicitEntryKey: match?.key,
    target: match?.target,
  }
}

export function formatTransactionSlaThresholdLabel(thresholdMs: number): string {
  if (!Number.isFinite(thresholdMs) || thresholdMs <= 0) return ''
  if (thresholdMs < 1000) {
    return `≤ ${Math.round(thresholdMs)} ms`
  }
  const seconds = thresholdMs / 1000
  const formatted = Number(seconds.toFixed(2)).toString()
  return `≤ ${formatted} s`
}

/**
 * Format a compact outline badge string for an effective script transaction SLA.
 * Returns `''` when no SLA applies (neither explicit nor default).
 */
export function formatTransactionSlaBadge(
  sla: Pick<EffectiveScriptTransactionSla, 'status' | 'thresholdMs' | 'requiredMetPct'>,
): string {
  if (sla.status === 'excluded') {
    return 'No SLA'
  }
  if (sla.status === 'none' || sla.thresholdMs === undefined) {
    return ''
  }
  const thresholdLabel = formatTransactionSlaThresholdLabel(sla.thresholdMs)
  if (!thresholdLabel) return ''
  if (sla.requiredMetPct !== BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT) {
    return `${thresholdLabel} · ${Number(sla.requiredMetPct.toFixed(1))}%`
  }
  return thresholdLabel
}

/**
 * Summarize script transaction SLA coverage for headers and overview chips.
 */
export function summarizeScriptTransactionSlaCoverage(
  script: ScriptTransactionSlaContainer,
  emittingNames: string[],
): string {
  const sla = script.config?.transaction_sla
  const hasDefault =
    typeof sla?.default_threshold_ms === 'number'
    && Number.isFinite(sla.default_threshold_ms)
    && sla.default_threshold_ms > 0

  if (emittingNames.length === 0) {
    if (hasDefault && sla?.default_threshold_ms) {
      return `Default ${formatTransactionSlaThresholdLabel(sla.default_threshold_ms)}`
    }
    const configuredCount = Object.values(sla?.transactions || {}).filter(
      target => target && !target.disabled && typeof target.threshold_ms === 'number' && target.threshold_ms > 0,
    ).length
    if (configuredCount > 0) {
      return `${configuredCount} configured`
    }
    return 'None'
  }

  let covered = 0
  let explicitOrExcluded = 0
  for (const name of emittingNames) {
    const resolved = resolveEffectiveScriptTransactionSla(script, name)
    if (resolved.status === 'explicit' || resolved.status === 'inherits_default') {
      covered += 1
    }
    if (resolved.status === 'explicit' || resolved.status === 'excluded') {
      explicitOrExcluded += 1
    }
  }

  if (hasDefault && explicitOrExcluded === 0 && sla?.default_threshold_ms) {
    return `Default ${formatTransactionSlaThresholdLabel(sla.default_threshold_ms)}`
  }
  if (covered === 0) {
    return 'None'
  }
  return `${covered} of ${emittingNames.length} transactions`
}

export function formatTransactionSlaSecondsInput(ms?: number | null): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return ''
  return String(Number((ms / 1000).toFixed(3)))
}

export function formatTransactionSlaMsInput(ms?: number | null): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return ''
  return String(ms)
}

export function parseTransactionSlaThresholdMs(
  raw: string,
): { valid: true; ms?: number } | { valid: false; error: string } {
  const trimmed = raw.trim()
  if (!trimmed) return { valid: true, ms: undefined }
  const ms = Number(trimmed)
  if (!Number.isFinite(ms) || ms <= 0) {
    return { valid: false, error: 'Default transaction response-time SLA must be a finite duration greater than 0 ms.' }
  }
  if (ms > MAX_TRANSACTION_SLA_THRESHOLD_MS) {
    return { valid: false, error: 'Default transaction response-time SLA must be at most 3,600,000 ms.' }
  }
  return { valid: true, ms }
}

export function formatTransactionSlaPctInput(pct?: number | null): string {
  if (typeof pct !== 'number' || !Number.isFinite(pct) || pct <= 0) return ''
  return String(Number(pct.toFixed(2)))
}

export function parseTransactionSlaThresholdSeconds(
  raw: string,
): { valid: true; ms?: number } | { valid: false; error: string } {
  const trimmed = raw.trim()
  if (!trimmed) return { valid: true, ms: undefined }
  const seconds = Number(trimmed)
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return { valid: false, error: 'Response-time SLA must be greater than 0 seconds.' }
  }
  const ms = Math.round(seconds * 1000)
  if (ms <= 0) {
    return { valid: false, error: 'Response-time SLA must be at least 0.001 seconds.' }
  }
  if (ms > MAX_TRANSACTION_SLA_THRESHOLD_MS) {
    return {
      valid: false,
      error: `Response-time SLA must be at most ${MAX_TRANSACTION_SLA_THRESHOLD_MS / 1000} seconds (1 hour).`,
    }
  }
  return { valid: true, ms }
}

export function parseTransactionSlaRequiredMetPct(
  raw: string,
): { valid: true; pct?: number } | { valid: false; error: string } {
  const trimmed = raw.trim()
  if (!trimmed) return { valid: true, pct: undefined }
  const pct = Number(trimmed)
  if (!Number.isFinite(pct) || pct <= 0 || pct > 100) {
    return { valid: false, error: 'Must meet (%) must be greater than 0 and at most 100.' }
  }
  return { valid: true, pct }
}
