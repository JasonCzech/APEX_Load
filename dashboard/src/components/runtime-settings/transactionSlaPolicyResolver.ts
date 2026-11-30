import type { ScriptConfig, TransactionSLAConfig, TransactionSLATarget } from '../../types/scripts'
import { prepareRuntimeOverrideReader, type RuntimeLayerInput } from '../runtimeSettingsModel'
import { BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT } from '../scriptTransactionSlaModel'

export type TransactionSLASource =
  | 'group_override'
  | 'scenario_override'
  | 'script'
  | 'group_default'
  | 'scenario_default'
  | 'script_default'
  | 'builtin'

export interface ResolvedTransactionSLAEntry {
  name: string
  threshold_ms?: number
  required_met_pct?: number
  disabled?: boolean
  threshold_source?: TransactionSLASource
  required_met_pct_source?: TransactionSLASource
  disabled_source?: TransactionSLASource
}

export interface ResolvedTransactionSLAPolicy {
  default_threshold_ms?: number
  default_required_met_pct: number
  default_threshold_source?: TransactionSLASource
  default_required_met_pct_source?: TransactionSLASource
  transactions?: Record<string, ResolvedTransactionSLAEntry>
}

export interface TransactionSLALayer {
  config?: TransactionSLAConfig
  overrideFields?: readonly string[]
}

interface ParsedSLALayer {
  defaultThresholdMs?: number
  defaultRequiredMetPct?: number
  transactions?: Map<string, { name: string; target: TransactionSLATarget }>
  replaceDefaultTarget: boolean
  replaceDefaultPct: boolean
  replaceTransactions: boolean
}

function cloneTarget(target: TransactionSLATarget): TransactionSLATarget {
  return {
    ...(target.threshold_ms !== undefined ? { threshold_ms: target.threshold_ms } : {}),
    ...(target.required_met_pct !== undefined ? { required_met_pct: target.required_met_pct } : {}),
    ...(target.disabled ? { disabled: true } : {}),
  }
}

function parseFullSLALayer(config?: TransactionSLAConfig): ParsedSLALayer {
  const out: ParsedSLALayer = {
    replaceDefaultTarget: false,
    replaceDefaultPct: false,
    replaceTransactions: false,
  }
  if (!config) return out
  if (config.default_threshold_ms !== undefined) out.defaultThresholdMs = config.default_threshold_ms
  if (config.default_required_met_pct !== undefined) out.defaultRequiredMetPct = config.default_required_met_pct
  if (config.transactions && Object.keys(config.transactions).length > 0) {
    out.transactions = new Map()
    for (const key of Object.keys(config.transactions).sort()) {
      const trimmed = key.trim()
      if (!trimmed) continue
      out.transactions.set(trimmed.toLowerCase(), {
        name: trimmed,
        target: cloneTarget(config.transactions[key]),
      })
    }
  }
  return out
}

function parseOverrideSLALayer(layer: TransactionSLALayer): ParsedSLALayer {
  const fields = layer.overrideFields ?? []
  if (fields.length === 0) {
    if (!layer.config) {
      return {
        replaceDefaultTarget: false,
        replaceDefaultPct: false,
        replaceTransactions: false,
      }
    }
    const out = parseFullSLALayer(layer.config)
    out.replaceDefaultTarget = true
    out.replaceDefaultPct = true
    out.replaceTransactions = true
    return out
  }
  const out: ParsedSLALayer = {
    replaceDefaultTarget: false,
    replaceDefaultPct: false,
    replaceTransactions: false,
  }
  const txSet = new Set<string>()
  let includeAllTx = false
  for (const field of fields) {
    let trimmed = field.trim()
    if (trimmed.toLowerCase().startsWith('config.')) {
      trimmed = trimmed.slice('config.'.length).trim()
    }
    const lower = trimmed.toLowerCase()
    if (lower === 'transaction_sla') {
      const full = parseFullSLALayer(layer.config)
      full.replaceDefaultTarget = true
      full.replaceDefaultPct = true
      full.replaceTransactions = true
      return full
    }
    if (lower === 'transaction_sla.transactions') {
      out.replaceTransactions = true
      includeAllTx = true
      continue
    }
    if (lower === 'transaction_sla.default_threshold_ms') {
      out.replaceDefaultTarget = true
      if (layer.config?.default_threshold_ms !== undefined) {
        out.defaultThresholdMs = layer.config.default_threshold_ms
      }
      continue
    }
    if (lower === 'transaction_sla.default_required_met_pct') {
      out.replaceDefaultPct = true
      if (layer.config?.default_required_met_pct !== undefined) {
        out.defaultRequiredMetPct = layer.config.default_required_met_pct
      }
      continue
    }
    if (lower.startsWith('transaction_sla.transactions.')) {
      const name = trimmed.slice('transaction_sla.transactions.'.length).trim()
      if (name) txSet.add(name.toLowerCase())
    }
  }
  if ((includeAllTx || txSet.size > 0) && layer.config?.transactions && Object.keys(layer.config.transactions).length > 0) {
    out.transactions = new Map()
    for (const key of Object.keys(layer.config.transactions).sort()) {
      const trimmed = key.trim()
      if (!trimmed) continue
      const lower = trimmed.toLowerCase()
      if (includeAllTx || txSet.has(lower)) {
        out.transactions.set(lower, {
          name: trimmed,
          target: cloneTarget(layer.config.transactions[key]),
        })
      }
    }
  }
  return out
}

/**
 * Extracts a TransactionSLALayer from a stored runtime override row or draft using
 * prepareRuntimeOverrideReader so partial `override_fields` semantics are preserved.
 */
export function transactionSlaLayerFromOverride(row?: RuntimeLayerInput): TransactionSLALayer {
  if (!row) return {}
  const reader = prepareRuntimeOverrideReader(row)
  const relevantFields = reader.fields.filter(
    path => path === 'transaction_sla' || path.startsWith('transaction_sla.'),
  )
  if (relevantFields.length === 0) return {}
  if (relevantFields.includes('transaction_sla')) {
    const whole = reader.value('transaction_sla')
    return {
      config: whole && typeof whole === 'object' && !Array.isArray(whole) ? structuredClone(whole as TransactionSLAConfig) : undefined,
      overrideFields: ['transaction_sla'],
    }
  }
  const config: TransactionSLAConfig = {}
  if (relevantFields.includes('transaction_sla.default_threshold_ms')) {
    const val = reader.value('transaction_sla.default_threshold_ms')
    if (typeof val === 'number' && Number.isFinite(val)) config.default_threshold_ms = val
  }
  if (relevantFields.includes('transaction_sla.default_required_met_pct')) {
    const val = reader.value('transaction_sla.default_required_met_pct')
    if (typeof val === 'number' && Number.isFinite(val)) config.default_required_met_pct = val
  }
  const transactions: Record<string, TransactionSLATarget> = {}
  if (relevantFields.includes('transaction_sla.transactions')) {
    const rawMap = reader.value('transaction_sla.transactions')
    if (rawMap && typeof rawMap === 'object' && !Array.isArray(rawMap)) {
      for (const [k, v] of Object.entries(rawMap as Record<string, unknown>)) {
        if (v && typeof v === 'object' && !Array.isArray(v)) {
          transactions[k] = cloneTarget(v as TransactionSLATarget)
        }
      }
    }
  } else {
    for (const path of relevantFields) {
      if (!path.startsWith('transaction_sla.transactions.')) continue
      const raw = reader.value(path)
      if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
        const key = path.slice('transaction_sla.transactions.'.length).trim()
        if (key) transactions[key] = cloneTarget(raw as TransactionSLATarget)
      }
    }
  }
  if (Object.keys(transactions).length > 0) config.transactions = transactions
  return {
    config: Object.keys(config).length > 0 ? config : undefined,
    overrideFields: relevantFields,
  }
}

/**
 * Pure TS mirror of `dsl.ResolveTransactionSLAPolicy` (pkg/dsl/transaction_sla_policy.go).
 * Computes the effective per-group SLA policy and provenance sources across script,
 * scenario root, group override, and legacy blanket layers.
 */
export function resolveTransactionSlaPolicy(
  script?: TransactionSLAConfig,
  root: TransactionSLALayer = {},
  group: TransactionSLALayer = {},
  legacyScenarioBlanketMs?: number,
  legacyGroupBlanketMs?: number,
): ResolvedTransactionSLAPolicy {
  const scriptLayer = parseFullSLALayer(script)
  const rootLayer = parseOverrideSLALayer(root)
  const groupLayer = parseOverrideSLALayer(group)

  if (rootLayer.replaceDefaultTarget) scriptLayer.defaultThresholdMs = undefined
  if (rootLayer.replaceDefaultPct) scriptLayer.defaultRequiredMetPct = undefined
  if (rootLayer.replaceTransactions) scriptLayer.transactions = undefined
  if (groupLayer.replaceDefaultTarget) {
    rootLayer.defaultThresholdMs = undefined
    scriptLayer.defaultThresholdMs = undefined
  }
  if (groupLayer.replaceDefaultPct) {
    rootLayer.defaultRequiredMetPct = undefined
    scriptLayer.defaultRequiredMetPct = undefined
  }
  if (groupLayer.replaceTransactions) {
    rootLayer.transactions = undefined
    scriptLayer.transactions = undefined
  }

  const policy: ResolvedTransactionSLAPolicy = {
    default_required_met_pct: BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
    default_required_met_pct_source: 'builtin',
  }

  // Default target precedence:
  // group default > legacy group blanket > scenario default > legacy scenario blanket > script default
  if (groupLayer.defaultThresholdMs !== undefined && groupLayer.defaultThresholdMs > 0) {
    policy.default_threshold_ms = groupLayer.defaultThresholdMs
    policy.default_threshold_source = 'group_default'
  } else if (legacyGroupBlanketMs !== undefined && legacyGroupBlanketMs > 0) {
    policy.default_threshold_ms = legacyGroupBlanketMs
    policy.default_threshold_source = 'group_default'
  } else if (rootLayer.defaultThresholdMs !== undefined && rootLayer.defaultThresholdMs > 0) {
    policy.default_threshold_ms = rootLayer.defaultThresholdMs
    policy.default_threshold_source = 'scenario_default'
  } else if (legacyScenarioBlanketMs !== undefined && legacyScenarioBlanketMs > 0) {
    policy.default_threshold_ms = legacyScenarioBlanketMs
    policy.default_threshold_source = 'scenario_default'
  } else if (scriptLayer.defaultThresholdMs !== undefined && scriptLayer.defaultThresholdMs > 0) {
    policy.default_threshold_ms = scriptLayer.defaultThresholdMs
    policy.default_threshold_source = 'script_default'
  }

  // Default pass-share precedence: group default > scenario default > script default > builtin (95)
  if (groupLayer.defaultRequiredMetPct !== undefined && groupLayer.defaultRequiredMetPct > 0) {
    policy.default_required_met_pct = groupLayer.defaultRequiredMetPct
    policy.default_required_met_pct_source = 'group_default'
  } else if (rootLayer.defaultRequiredMetPct !== undefined && rootLayer.defaultRequiredMetPct > 0) {
    policy.default_required_met_pct = rootLayer.defaultRequiredMetPct
    policy.default_required_met_pct_source = 'scenario_default'
  } else if (scriptLayer.defaultRequiredMetPct !== undefined && scriptLayer.defaultRequiredMetPct > 0) {
    policy.default_required_met_pct = scriptLayer.defaultRequiredMetPct
    policy.default_required_met_pct_source = 'script_default'
  }

  // Preferred display spelling: script > root > group
  const allKeys = new Map<string, string>()
  for (const layer of [scriptLayer, rootLayer, groupLayer]) {
    if (!layer.transactions) continue
    for (const lower of [...layer.transactions.keys()].sort()) {
      if (!allKeys.has(lower)) {
        allKeys.set(lower, layer.transactions.get(lower)!.name)
      }
    }
  }

  if (allKeys.size > 0) {
    const out: Record<string, ResolvedTransactionSLAEntry> = {}
    for (const lower of [...allKeys.keys()].sort()) {
      const displayName = allKeys.get(lower)!
      const entry: ResolvedTransactionSLAEntry = { name: displayName }
      const gEntry = groupLayer.transactions?.get(lower)
      const rEntry = rootLayer.transactions?.get(lower)
      const sEntry = scriptLayer.transactions?.get(lower)

      if (gEntry) {
        if (gEntry.target.disabled) {
          entry.disabled = true
          entry.disabled_source = 'group_override'
        }
      } else if (rEntry) {
        if (rEntry.target.disabled) {
          entry.disabled = true
          entry.disabled_source = 'scenario_override'
        }
      } else if (sEntry) {
        if (sEntry.target.disabled) {
          entry.disabled = true
          entry.disabled_source = 'script'
        }
      }

      if (entry.disabled) {
        out[displayName] = entry
        continue
      }

      if (gEntry?.target.threshold_ms !== undefined && gEntry.target.threshold_ms > 0) {
        entry.threshold_ms = gEntry.target.threshold_ms
        entry.threshold_source = 'group_override'
      } else if (rEntry?.target.threshold_ms !== undefined && rEntry.target.threshold_ms > 0) {
        entry.threshold_ms = rEntry.target.threshold_ms
        entry.threshold_source = 'scenario_override'
      } else if (sEntry?.target.threshold_ms !== undefined && sEntry.target.threshold_ms > 0) {
        entry.threshold_ms = sEntry.target.threshold_ms
        entry.threshold_source = 'script'
      } else if (policy.default_threshold_ms !== undefined && policy.default_threshold_ms > 0) {
        entry.threshold_ms = policy.default_threshold_ms
        entry.threshold_source = policy.default_threshold_source
      }

      if (entry.threshold_ms !== undefined) {
        if (gEntry?.target.required_met_pct !== undefined && gEntry.target.required_met_pct > 0) {
          entry.required_met_pct = gEntry.target.required_met_pct
          entry.required_met_pct_source = 'group_override'
        } else if (rEntry?.target.required_met_pct !== undefined && rEntry.target.required_met_pct > 0) {
          entry.required_met_pct = rEntry.target.required_met_pct
          entry.required_met_pct_source = 'scenario_override'
        } else if (sEntry?.target.required_met_pct !== undefined && sEntry.target.required_met_pct > 0) {
          entry.required_met_pct = sEntry.target.required_met_pct
          entry.required_met_pct_source = 'script'
        } else {
          entry.required_met_pct = policy.default_required_met_pct
          entry.required_met_pct_source = policy.default_required_met_pct_source
        }
      } else {
        if (gEntry?.target.required_met_pct !== undefined && gEntry.target.required_met_pct > 0) {
          entry.required_met_pct = gEntry.target.required_met_pct
          entry.required_met_pct_source = 'group_override'
        } else if (rEntry?.target.required_met_pct !== undefined && rEntry.target.required_met_pct > 0) {
          entry.required_met_pct = rEntry.target.required_met_pct
          entry.required_met_pct_source = 'scenario_override'
        } else if (sEntry?.target.required_met_pct !== undefined && sEntry.target.required_met_pct > 0) {
          entry.required_met_pct = sEntry.target.required_met_pct
          entry.required_met_pct_source = 'script'
        }
      }

      out[displayName] = entry
    }
    policy.transactions = out
  }

  return policy
}

export function lookupResolvedTransactionSla(
  policy: ResolvedTransactionSLAPolicy,
  name: string,
): {
  thresholdMs?: number
  requiredMetPct?: number
  thresholdSource?: TransactionSLASource
  requiredMetPctSource?: TransactionSLASource
  disabled?: boolean
  disabledSource?: TransactionSLASource
} {
  const lower = name.trim().toLowerCase()
  if (lower && policy.transactions) {
    for (const entry of Object.values(policy.transactions)) {
      if (entry.name.trim().toLowerCase() === lower) {
        if (entry.disabled) {
          return { disabled: true, disabledSource: entry.disabled_source }
        }
        return {
          thresholdMs: entry.threshold_ms,
          requiredMetPct: entry.threshold_ms !== undefined ? (entry.required_met_pct ?? policy.default_required_met_pct) : entry.required_met_pct,
          thresholdSource: entry.threshold_source,
          requiredMetPctSource: entry.threshold_ms !== undefined ? (entry.required_met_pct_source ?? policy.default_required_met_pct_source) : entry.required_met_pct_source,
        }
      }
    }
  }
  if (policy.default_threshold_ms !== undefined && policy.default_threshold_ms > 0) {
    return {
      thresholdMs: policy.default_threshold_ms,
      requiredMetPct: policy.default_required_met_pct,
      thresholdSource: policy.default_threshold_source,
      requiredMetPctSource: policy.default_required_met_pct_source,
    }
  }
  return {}
}

export function transactionSlaSourceLabel(
  source?: TransactionSLASource,
  labels?: { groupLabel?: string; scenarioLabel?: string },
): string | undefined {
  switch (source) {
    case 'group_override':
    case 'group_default':
      return labels?.groupLabel ?? 'Group override'
    case 'scenario_override':
    case 'scenario_default':
      return labels?.scenarioLabel ?? 'Scenario default'
    case 'script':
    case 'script_default':
      return 'Script value'
    case 'builtin':
      return 'Built-in (95%)'
    default:
      return undefined
  }
}

export function findTransactionMapKey(map: Record<string, TransactionSLATarget> | undefined, name: string): string | undefined {
  if (!map) return undefined
  const lower = name.trim().toLowerCase()
  if (!lower) return undefined
  return Object.keys(map).find(key => key.trim().toLowerCase() === lower)
}

export interface EffectiveGroupTransactionSlaRow {
  /** Preferred display name (emitting spelling > script spelling > override spelling). */
  name: string
  /** Exact key on the focused override row if currently present. */
  focusKey?: string
  emitsInScript?: boolean
  inScript: boolean
  scriptEntry?: TransactionSLATarget
  inheritedThresholdMs?: number
  inheritedRequiredMetPct?: number
  inheritedDisabled?: boolean
  focusEntry?: TransactionSLATarget
  focusOverridden: boolean
  effectiveThresholdMs?: number
  effectiveRequiredMetPct?: number
  effectiveDisabled: boolean
  effectiveSource?: TransactionSLASource
  effectiveThresholdSource?: TransactionSLASource
  effectiveRequiredMetPctSource?: TransactionSLASource
  effectiveDisabledSource?: TransactionSLASource
}

/**
 * Combines emitting script transaction names with configured script, scenario, and
 * group SLA entries so scenario override editors render every relevant row with
 * inherited placeholders, current layer values, and effective policy provenance.
 */
export function buildEffectiveTransactionSlaRows({
  emittingNames,
  extraNames,
  scriptConfig,
  scenarioRow,
  groupRow,
  editingScenarioRow = false,
  legacyScenarioBlanketMs,
  legacyGroupBlanketMs,
}: {
  emittingNames?: readonly string[]
  extraNames?: readonly string[]
  scriptConfig?: Pick<ScriptConfig, 'transaction_sla'>
  scenarioRow?: RuntimeLayerInput
  groupRow?: RuntimeLayerInput
  editingScenarioRow?: boolean
  legacyScenarioBlanketMs?: number
  legacyGroupBlanketMs?: number
}): {
  inheritedPolicy: ResolvedTransactionSLAPolicy
  effectivePolicy: ResolvedTransactionSLAPolicy
  rows: EffectiveGroupTransactionSlaRow[]
} {
  const scriptSla = scriptConfig?.transaction_sla
  const rootLayer = editingScenarioRow ? transactionSlaLayerFromOverride(groupRow) : transactionSlaLayerFromOverride(scenarioRow)
  const groupLayer = editingScenarioRow ? {} : transactionSlaLayerFromOverride(groupRow)

  const inheritedPolicy = resolveTransactionSlaPolicy(
    editingScenarioRow ? undefined : scriptSla,
    editingScenarioRow ? {} : rootLayer,
    {},
    legacyScenarioBlanketMs,
    editingScenarioRow ? undefined : legacyGroupBlanketMs,
  )
  const effectivePolicy = resolveTransactionSlaPolicy(
    scriptSla,
    rootLayer,
    groupLayer,
    legacyScenarioBlanketMs,
    legacyGroupBlanketMs,
  )

  const focusLayer = editingScenarioRow ? rootLayer : groupLayer
  const reader = prepareRuntimeOverrideReader(groupRow)
  const focusMap = focusLayer.config?.transactions

  const orderedNames = new Map<string, { name: string; emitsInScript: boolean }>()
  if (emittingNames) {
    for (const raw of emittingNames) {
      const trimmed = raw.trim()
      if (!trimmed) continue
      const lower = trimmed.toLowerCase()
      if (!orderedNames.has(lower)) orderedNames.set(lower, { name: trimmed, emitsInScript: true })
    }
  }
  const collectKeys = (map: Record<string, TransactionSLATarget> | undefined) => {
    if (!map) return
    for (const key of Object.keys(map)) {
      const trimmed = key.trim()
      if (!trimmed) continue
      const lower = trimmed.toLowerCase()
      if (!orderedNames.has(lower)) orderedNames.set(lower, { name: trimmed, emitsInScript: false })
    }
  }
  if (!editingScenarioRow) collectKeys(scriptSla?.transactions)
  if (!editingScenarioRow) collectKeys(rootLayer.config?.transactions)
  collectKeys(focusMap)
  // Include empty-cleared keys listed in override_fields so users see they exist on the focus layer
  for (const path of reader.fields) {
    if (!path.startsWith('transaction_sla.transactions.')) continue
    const trimmed = path.slice('transaction_sla.transactions.'.length).trim()
    if (!trimmed) continue
    const lower = trimmed.toLowerCase()
    if (!orderedNames.has(lower)) orderedNames.set(lower, { name: trimmed, emitsInScript: false })
  }
  if (extraNames) {
    for (const raw of extraNames) {
      const trimmed = raw.trim()
      if (!trimmed) continue
      const lower = trimmed.toLowerCase()
      if (!orderedNames.has(lower)) orderedNames.set(lower, { name: trimmed, emitsInScript: false })
    }
  }

  const emittingKnown = emittingNames !== undefined
  const rows: EffectiveGroupTransactionSlaRow[] = []
  for (const [lower, meta] of orderedNames.entries()) {
    const scriptKey = findTransactionMapKey(scriptSla?.transactions, meta.name)
    const scriptEntry = scriptKey ? scriptSla?.transactions?.[scriptKey] : undefined
    const focusKey = findTransactionMapKey(focusMap, meta.name)
      ?? reader.fields.find(p => p.startsWith('transaction_sla.transactions.') && p.slice('transaction_sla.transactions.'.length).trim().toLowerCase() === lower)?.slice('transaction_sla.transactions.'.length).trim()
    const focusEntry = focusKey && focusMap ? focusMap[focusKey] : undefined
    const focusPath = `transaction_sla.transactions.${focusKey ?? meta.name}`
    const focusOverridden = reader.isOverridden(focusPath)

    const inherited = lookupResolvedTransactionSla(inheritedPolicy, meta.name)
    const effective = lookupResolvedTransactionSla(effectivePolicy, meta.name)
    const effectiveSource = effective.disabled
      ? effective.disabledSource
      : (effective.thresholdSource ?? effective.requiredMetPctSource)

    rows.push({
      name: meta.name,
      focusKey,
      emitsInScript: emittingKnown ? meta.emitsInScript : undefined,
      inScript: Boolean(scriptEntry),
      scriptEntry,
      inheritedThresholdMs: inherited.thresholdMs,
      inheritedRequiredMetPct: inherited.requiredMetPct,
      inheritedDisabled: inherited.disabled,
      focusEntry,
      focusOverridden,
      effectiveThresholdMs: effective.thresholdMs,
      effectiveRequiredMetPct: effective.requiredMetPct,
      effectiveDisabled: Boolean(effective.disabled),
      effectiveSource,
      effectiveThresholdSource: effective.thresholdSource,
      effectiveRequiredMetPctSource: effective.requiredMetPctSource,
      effectiveDisabledSource: effective.disabledSource,
    })
  }

  return { inheritedPolicy, effectivePolicy, rows }
}
