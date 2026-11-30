import { useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'

import type { RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from '../../types'
import type { ScriptConfig, TransactionSLATarget } from '../../types/scripts'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { formatRuntimeUnitValue } from '../runtimeTiming'
import { DurationHint } from '../MillisecondsInput'
import type { RuntimeLayerInput } from '../runtimeSettingsModel'
import {
  BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
  formatTransactionSlaBadge,
  formatTransactionSlaPctInput,
  formatTransactionSlaSecondsInput,
  MAX_TRANSACTION_SLA_ENTRIES,
  parseTransactionSlaRequiredMetPct,
  parseTransactionSlaThresholdSeconds,
  validateTransactionSlaName,
} from '../scriptTransactionSlaModel'
import { TransactionSlaDecimalInput } from '../TransactionSlaTargetFields'
import {
  buildEffectiveTransactionSlaRows,
  findTransactionMapKey,
  lookupResolvedTransactionSla,
  resolveTransactionSlaPolicy,
  transactionSlaLayerFromOverride,
  transactionSlaSourceLabel,
  type EffectiveGroupTransactionSlaRow,
  type TransactionSLASource,
} from '../runtime-settings/transactionSlaPolicyResolver'
import { INHERIT_SCRIPT_VALUE } from '../runtime-settings/inheritedScriptValueState'
import type { RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

export interface TransactionSlaMemberGroupInfo {
  scriptConfig?: ScriptConfig
  emittingTransactionNames?: readonly string[]
}

export interface TransactionSlaOverrideTableProps {
  draftScope?: string
  layerRow?: RuntimeLayerInput
  scenarioRow?: RuntimeLayerInput
  scriptConfig?: Pick<ScriptConfig, 'transaction_sla'>
  emittingTransactionNames?: readonly string[]
  memberGroups?: readonly TransactionSlaMemberGroupInfo[]
  editingScenarioRow?: boolean
  legacyScenarioBlanketMs?: number
  legacyGroupBlanketMs?: number
  groupBadgeLabel?: string
  scenarioBadgeLabel?: string
  onSaveTransaction: (transactionName: string, target: TransactionSLATarget, existingFocusKey?: string) => void
  onResetTransaction: (transactionName: string, existingFocusKey?: string) => void
  onValidationChange?: (error: string | null) => void
}

function formatPct(pct: number): string {
  return `${Number(pct.toFixed(1))}%`
}

function formatEffectiveTargetText(thresholdMs?: number, requiredMetPct?: number, disabled?: boolean): string {
  if (disabled) return 'Excluded from default SLA'
  if (thresholdMs !== undefined && thresholdMs > 0) {
    const badge = formatTransactionSlaBadge({
      status: 'explicit',
      thresholdMs,
      requiredMetPct: requiredMetPct ?? BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
    })
    const pct = requiredMetPct ?? BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT
    return `${badge ?? `${formatTransactionSlaSecondsInput(thresholdMs)} s`} · ${formatPct(pct)}`
  }
  if (requiredMetPct !== undefined && requiredMetPct > 0) {
    return `Pass share ${formatPct(requiredMetPct)} (no target)`
  }
  return 'No SLA'
}

function formatScriptCell(
  row: EffectiveGroupTransactionSlaRow,
  scriptDefaultMs?: number,
  scriptDefaultPct?: number,
): string {
  if (row.scriptEntry) {
    if (row.scriptEntry.disabled) return 'Excluded in script'
    const parts: string[] = []
    if (row.scriptEntry.threshold_ms !== undefined && row.scriptEntry.threshold_ms > 0) {
      parts.push(
        formatTransactionSlaBadge({
          status: 'explicit',
          thresholdMs: row.scriptEntry.threshold_ms,
          requiredMetPct: row.scriptEntry.required_met_pct ?? scriptDefaultPct ?? BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
        }) ?? `${formatTransactionSlaSecondsInput(row.scriptEntry.threshold_ms)} s`,
      )
    } else if (scriptDefaultMs !== undefined && scriptDefaultMs > 0) {
      parts.push(`Default (${formatTransactionSlaSecondsInput(scriptDefaultMs)} s)`)
    }
    if (row.scriptEntry.required_met_pct !== undefined && row.scriptEntry.required_met_pct > 0) {
      parts.push(formatPct(row.scriptEntry.required_met_pct))
    } else if (parts.length > 0 && scriptDefaultPct !== undefined && scriptDefaultPct > 0) {
      parts.push(formatPct(scriptDefaultPct))
    }
    return parts.join(' · ') || 'No script SLA'
  }
  if (scriptDefaultMs !== undefined && scriptDefaultMs > 0) {
    return `Inherits script default (${formatTransactionSlaSecondsInput(scriptDefaultMs)} s)`
  }
  return 'No script SLA'
}

function sourceBadgeKey(source?: TransactionSLASource): 'group' | 'scenario' | 'script' | 'engine' {
  switch (source) {
    case 'group_override':
    case 'group_default':
      return 'group'
    case 'scenario_override':
    case 'scenario_default':
      return 'scenario'
    case 'script':
    case 'script_default':
      return 'script'
    default:
      return 'engine'
  }
}

function OverrideTransactionRow({
  row,
  rowKeyPrefix,
  multiGroupMode,
  memberUsageText,
  scriptDefaultMs,
  scriptDefaultPct,
  hasAnyDefaultTarget,
  groupBadgeLabel,
  scenarioBadgeLabel,
  onSave,
  onReset,
  onErrorChange,
}: {
  row: EffectiveGroupTransactionSlaRow
  rowKeyPrefix: string
  multiGroupMode: boolean
  memberUsageText?: string
  scriptDefaultMs?: number
  scriptDefaultPct?: number
  hasAnyDefaultTarget: boolean
  groupBadgeLabel?: string
  scenarioBadgeLabel?: string
  onSave: (target: TransactionSLATarget) => void
  onReset: () => void
  onErrorChange?: (transactionName: string, error: string) => void
}) {
  const errId = useId()
  const [thresholdError, setThresholdError] = useState('')
  const [pctError, setPctError] = useState('')
  const rowError = thresholdError || pctError

  const committedThreshold = formatTransactionSlaSecondsInput(row.focusEntry?.threshold_ms)
  const committedPct = formatTransactionSlaPctInput(row.focusEntry?.required_met_pct)
  const focusExcluded = Boolean(row.focusEntry?.disabled)
  const effectiveExcluded = row.effectiveDisabled
  const onErrorChangeRef = useRef(onErrorChange)
  onErrorChangeRef.current = onErrorChange

  useEffect(() => {
    onErrorChangeRef.current?.(row.name, focusExcluded ? '' : rowError)
  }, [focusExcluded, row.name, rowError])

  useEffect(() => () => {
    onErrorChangeRef.current?.(row.name, '')
  }, [row.name])
  const canExclude = multiGroupMode || hasAnyDefaultTarget || row.inScript || Boolean(row.inheritedThresholdMs) || focusExcluded

  const commitField = (field: 'threshold' | 'pct', rawValue: string) => {
    const nextThresholdStr = field === 'threshold' ? rawValue : committedThreshold
    const nextPctStr = field === 'pct' ? rawValue : committedPct
    const parsedT = parseTransactionSlaThresholdSeconds(nextThresholdStr)
    const parsedP = parseTransactionSlaRequiredMetPct(nextPctStr)
    if (!parsedT.valid || !parsedP.valid) return
    if (parsedT.ms === undefined && parsedP.pct === undefined) {
      if (focusExcluded) {
        onSave({ disabled: true })
      } else {
        onReset()
      }
      return
    }
    onSave({
      ...(parsedT.ms !== undefined ? { threshold_ms: parsedT.ms } : {}),
      ...(parsedP.pct !== undefined ? { required_met_pct: parsedP.pct } : {}),
    })
  }

  const thresholdPlaceholder = focusExcluded
    ? 'Cleared'
    : row.inheritedThresholdMs !== undefined && row.inheritedThresholdMs > 0
      ? `Inherit (${formatTransactionSlaSecondsInput(row.inheritedThresholdMs)} s)`
      : 'Inherit (none)'

  const pctPlaceholder = focusExcluded
    ? ''
    : `Inherit (${row.inheritedRequiredMetPct !== undefined && row.inheritedRequiredMetPct > 0 ? row.inheritedRequiredMetPct : BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT}%)`

  const effectiveSourceText = transactionSlaSourceLabel(row.effectiveSource, {
    groupLabel: groupBadgeLabel,
    scenarioLabel: scenarioBadgeLabel,
  })
  const notInScript = !multiGroupMode && row.emitsInScript === false

  return (
    <tr data-sla-override-row={row.name}>
      <td>
        <div className="runtime-sla-name-cell">
          <strong>{row.name}</strong>
          {notInScript && (
            <span className="runtime-sla-flag warning" title="This transaction name is not emitted by the script and will report not_observed unless emitted dynamically.">
              Not in script
            </span>
          )}
        </div>
        {rowError && !focusExcluded && (
          <small id={errId} className="txn-name-problem" role="alert">
            {rowError}
          </small>
        )}
      </td>
      <td>
        {multiGroupMode
          ? <span className="cell-muted">{memberUsageText ?? '—'}</span>
          : <span>{formatScriptCell(row, scriptDefaultMs, scriptDefaultPct)}</span>}
      </td>
      <td>
        <TransactionSlaDecimalInput
          className="runtime-sla-cell-input"
          aria-label={`Override target (s) for ${row.name}`}
          draftScope={`${rowKeyPrefix}:${row.name}:threshold`}
          value={focusExcluded ? '' : committedThreshold}
          disabled={focusExcluded}
          placeholder={thresholdPlaceholder}
          aria-describedby={rowError && !focusExcluded ? errId : undefined}
          validateRaw={parseTransactionSlaThresholdSeconds}
          onDraftValidityChange={setThresholdError}
          onCommit={val => commitField('threshold', val)}
        />
      </td>
      <td>
        <TransactionSlaDecimalInput
          className="runtime-sla-cell-input"
          aria-label={`Override must meet (%) for ${row.name}`}
          draftScope={`${rowKeyPrefix}:${row.name}:pct`}
          value={focusExcluded ? '' : committedPct}
          disabled={focusExcluded}
          placeholder={pctPlaceholder}
          aria-describedby={rowError && !focusExcluded ? errId : undefined}
          validateRaw={parseTransactionSlaRequiredMetPct}
          onDraftValidityChange={setPctError}
          onCommit={val => commitField('pct', val)}
        />
      </td>
      <td>
        {canExclude ? (
          <label className="runtime-sla-exclude-label">
            <input
              type="checkbox"
              aria-label={`Exclude ${row.name} from SLA`}
              checked={focusExcluded}
              onChange={event => {
                if (event.target.checked) {
                  onSave({ disabled: true })
                } else {
                  onReset()
                }
              }}
            />
            <span>Exclude</span>
          </label>
        ) : (
          <span className="cell-muted">—</span>
        )}
      </td>
      <td>
        <div className="runtime-sla-name-cell">
          <span>
            {formatEffectiveTargetText(row.effectiveThresholdMs, row.effectiveRequiredMetPct, effectiveExcluded)}
          </span>
          {effectiveSourceText && (
            <span className={`runtime-source-badge source-${sourceBadgeKey(row.effectiveSource)}`}>
              {effectiveSourceText}
            </span>
          )}
        </div>
      </td>
      <td className="runtime-sla-actions-cell">
        <div className="runtime-sla-actions-inner">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            disabled={!row.focusOverridden}
            onClick={onReset}
            aria-label={`Reset ${row.name} SLA override`}
          >
            Reset
          </button>
        </div>
      </td>
    </tr>
  )
}

/**
 * Reusable per-transaction SLA override table embedded in both the Runtime settings
 * tab and the inline SLA panel.
 */
export function TransactionSlaOverrideTable({
  draftScope,
  layerRow,
  scenarioRow,
  scriptConfig,
  emittingTransactionNames,
  memberGroups,
  editingScenarioRow = false,
  legacyScenarioBlanketMs,
  legacyGroupBlanketMs,
  groupBadgeLabel,
  scenarioBadgeLabel,
  onSaveTransaction,
  onResetTransaction,
  onValidationChange,
}: TransactionSlaOverrideTableProps) {
  const [newTxName, setNewTxName] = useState('')
  const [addError, setAddError] = useState('')
  const [pendingAddedNames, setPendingAddedNames] = useState<string[]>([])
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({})
  const onValidationChangeRef = useRef(onValidationChange)
  onValidationChangeRef.current = onValidationChange

  const handleRowErrorChange = useCallback((name: string, err: string) => {
    setRowErrors(prev => {
      if (!err && !(name in prev)) return prev
      if (prev[name] === err) return prev
      const next = { ...prev }
      if (err) next[name] = err
      else delete next[name]
      return next
    })
  }, [])

  useEffect(() => {
    setPendingAddedNames([])
    setNewTxName('')
    setAddError('')
    setRowErrors({})
  }, [draftScope])

  const multiGroupMode = Boolean(
    editingScenarioRow || (!scriptConfig && emittingTransactionNames === undefined && memberGroups && memberGroups.length > 0),
  )

  const effectiveEmittingNames = useMemo(() => {
    const base: string[] = []
    const seen = new Set<string>()
    const addName = (raw: string) => {
      const trimmed = raw.trim()
      if (!trimmed) return
      const lower = trimmed.toLowerCase()
      if (!seen.has(lower)) {
        seen.add(lower)
        base.push(trimmed)
      }
    }
    if (emittingTransactionNames) {
      for (const name of emittingTransactionNames) addName(name)
      return base
    }
    if (multiGroupMode && memberGroups) {
      for (const group of memberGroups) {
        if (!group.emittingTransactionNames) continue
        for (const name of group.emittingTransactionNames) {
          if (base.length >= MAX_TRANSACTION_SLA_ENTRIES) break
          addName(name)
        }
        if (base.length >= MAX_TRANSACTION_SLA_ENTRIES) break
      }
      if (base.length > 0) return base
    }
    return undefined
  }, [emittingTransactionNames, memberGroups, multiGroupMode])

  const { inheritedPolicy, effectivePolicy, rows } = useMemo(
    () =>
      buildEffectiveTransactionSlaRows({
        emittingNames: effectiveEmittingNames,
        extraNames: pendingAddedNames,
        scriptConfig,
        scenarioRow,
        groupRow: layerRow,
        editingScenarioRow,
        legacyScenarioBlanketMs,
        legacyGroupBlanketMs,
      }),
    [effectiveEmittingNames, pendingAddedNames, scriptConfig, scenarioRow, layerRow, editingScenarioRow, legacyScenarioBlanketMs, legacyGroupBlanketMs],
  )

  const focusLayerCount = Object.keys(transactionSlaLayerFromOverride(layerRow).config?.transactions ?? {}).length
  const tableValidationError = useMemo(() => {
    if (addError) return addError
    for (const row of rows) {
      if (rowErrors[row.name]) return rowErrors[row.name]
    }
    return ''
  }, [addError, rowErrors, rows])

  useEffect(() => {
    onValidationChangeRef.current?.(tableValidationError || null)
  }, [tableValidationError])

  useEffect(() => () => {
    onValidationChangeRef.current?.(null)
  }, [])
  const hasAnyDefaultTarget = Boolean(
    (effectivePolicy.default_threshold_ms && effectivePolicy.default_threshold_ms > 0)
    || (inheritedPolicy.default_threshold_ms && inheritedPolicy.default_threshold_ms > 0),
  )

  const memberUsageFor = (name: string): string | undefined => {
    if (!memberGroups || memberGroups.length === 0) return undefined
    const lower = name.trim().toLowerCase()
    const knownGroups = memberGroups.filter(
      g => g.emittingTransactionNames !== undefined || g.scriptConfig !== undefined,
    )
    if (knownGroups.length === 0) return undefined
    const usedCount = memberGroups.filter(g => {
      if (g.emittingTransactionNames?.some(tx => tx.trim().toLowerCase() === lower)) return true
      return Boolean(findTransactionMapKey(g.scriptConfig?.transaction_sla?.transactions, name))
    }).length
    return `Used by ${usedCount} of ${memberGroups.length} ${memberGroups.length === 1 ? 'group' : 'groups'}`
  }

  const handleAddTransaction = () => {
    const trimmed = newTxName.trim()
    const nameCheck = validateTransactionSlaName(trimmed)
    if (!nameCheck.valid) {
      setAddError(nameCheck.error)
      return
    }
    if (rows.some(r => r.name.trim().toLowerCase() === trimmed.toLowerCase())) {
      setAddError(`"${trimmed}" is already in the table. Edit its row directly.`)
      return
    }
    if (focusLayerCount >= MAX_TRANSACTION_SLA_ENTRIES) {
      setAddError(`Cannot configure more than ${MAX_TRANSACTION_SLA_ENTRIES} transaction overrides.`)
      return
    }
    setAddError('')
    setPendingAddedNames(prev => [...prev, nameCheck.name])
    setNewTxName('')
  }

  return (
    <div className="runtime-sla-overrides-block">
      {rows.length > 0 ? (
        <div className="runtime-sla-table-wrap">
          <table className="runtime-sla-table" aria-label="Transaction SLA overrides" data-table-pagination="off">
            <thead>
              <tr>
                <th>Transaction</th>
                <th>{multiGroupMode ? 'Group usage' : 'Script value'}</th>
                <th>Override target (s)</th>
                <th>Override must meet (%)</th>
                <th>Exclude</th>
                <th>Effective SLA</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              {rows.map(row => (
                <OverrideTransactionRow
                  key={row.name.toLowerCase()}
                  row={row}
                  rowKeyPrefix={draftScope ?? 'sla-override'}
                  multiGroupMode={multiGroupMode}
                  memberUsageText={multiGroupMode ? memberUsageFor(row.name) : undefined}
                  scriptDefaultMs={scriptConfig?.transaction_sla?.default_threshold_ms}
                  scriptDefaultPct={scriptConfig?.transaction_sla?.default_required_met_pct}
                  hasAnyDefaultTarget={hasAnyDefaultTarget}
                  groupBadgeLabel={groupBadgeLabel}
                  scenarioBadgeLabel={scenarioBadgeLabel}
                  onSave={target => {
                    setPendingAddedNames(prev => prev.filter(n => n.trim().toLowerCase() !== row.name.trim().toLowerCase()))
                    onSaveTransaction(row.name, target, row.focusKey)
                  }}
                  onReset={() => {
                    setPendingAddedNames(prev => prev.filter(n => n.trim().toLowerCase() !== row.name.trim().toLowerCase()))
                    onResetTransaction(row.name, row.focusKey)
                  }}
                  onErrorChange={handleRowErrorChange}
                />
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="form-hint">
          No per-transaction SLAs are set yet. Add a transaction name below to override its target or exclude it from a default SLA.
        </p>
      )}

      <div className="runtime-sla-add-row runtime-override-kv-row">
        <label>
          <span className="sr-only">Add transaction override name</span>
          <input
            type="text"
            className="settings-input"
            value={newTxName}
            placeholder="Transaction name (e.g. Login or Checkout||Pay)"
            aria-label="Add transaction override"
            onChange={event => {
              setNewTxName(event.target.value)
              if (addError) setAddError('')
            }}
            onKeyDown={event => {
              if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
                event.preventDefault()
                handleAddTransaction()
              }
            }}
          />
        </label>
        <button type="button" className="btn btn-sm btn-secondary" onClick={handleAddTransaction}>
          Add transaction override
        </button>
        {addError && (
          <small className="txn-name-problem" role="alert">
            {addError}
          </small>
        )}
      </div>
    </div>
  )
}

export interface TransactionSlaOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  draftScope?: string
  scriptConfig?: ScriptConfig
  emittingTransactionNames?: readonly string[]
  scenarioRow?: RuntimeSettingsOverride
  groupRow?: ScenarioRuntimeSettingsDraft
  editingScenarioRow?: boolean
  multiGroupWithoutScript?: boolean
  scriptValueUnknown?: boolean
  memberGroups?: readonly TransactionSlaMemberGroupInfo[]
  legacyScenarioBlanketMs?: number
  legacyGroupBlanketMs?: number
  groupBadgeLabel?: string
  scenarioBadgeLabel?: string
  fieldErrors?: Readonly<Record<string, string>>
  onSaveTransaction: (transactionName: string, target: TransactionSLATarget, existingFocusKey?: string) => void
  onResetTransaction: (transactionName: string, existingFocusKey?: string) => void
  onSetDefaultThresholdMs: (thresholdMs?: number) => void
  onSetDefaultRequiredMetPct: (pct?: number) => void
  onValidationChange?: (error: string | null) => void
  children?: ReactNode
}

function parseTransactionSlaThresholdMs(raw: string): { valid: true; ms?: number } | { valid: false; error: string } {
  const trimmed = raw.trim()
  if (!trimmed) return { valid: true, ms: undefined }
  const ms = Number(trimmed)
  if (!Number.isFinite(ms) || ms <= 0) {
    return { valid: false, error: 'Default transaction response-time SLA must be a finite duration greater than 0 ms.' }
  }
  if (ms > 3_600_000) {
    return { valid: false, error: 'Default transaction response-time SLA must be at most 3,600,000 ms.' }
  }
  return { valid: true, ms }
}

function formatTransactionSlaMsInput(ms?: number): string {
  if (ms === undefined || !Number.isFinite(ms) || ms <= 0) return ''
  return String(ms)
}

/**
 * Scenario / run override tab for `config.transaction_sla`: edits the layer's
 * default target & pass share alongside per-transaction overrides while merging
 * field-by-field with inherited script/scenario values.
 */
export default function TransactionSlaOverrideTab({
  ctx,
  draftScope,
  scriptConfig,
  emittingTransactionNames,
  scenarioRow,
  groupRow,
  editingScenarioRow = false,
  multiGroupWithoutScript = false,
  scriptValueUnknown = false,
  memberGroups,
  legacyScenarioBlanketMs,
  legacyGroupBlanketMs,
  groupBadgeLabel,
  scenarioBadgeLabel,
  fieldErrors,
  onSaveTransaction,
  onResetTransaction,
  onSetDefaultThresholdMs,
  onSetDefaultRequiredMetPct,
  onValidationChange,
  children,
}: TransactionSlaOverrideTabProps) {
  const [defaultThresholdError, setDefaultThresholdError] = useState('')
  const [defaultPctError, setDefaultPctError] = useState('')
  const [tableError, setTableError] = useState<string | null>(null)
  const onValidationChangeRef = useRef(onValidationChange)
  onValidationChangeRef.current = onValidationChange

  const tabValidationError = defaultThresholdError || defaultPctError || tableError || ''
  useEffect(() => {
    onValidationChangeRef.current?.(tabValidationError || null)
  }, [tabValidationError])
  useEffect(() => () => {
    onValidationChangeRef.current?.(null)
  }, [])

  const thresholdOverridden = ctx.overridden('transaction_sla.default_threshold_ms')
  const rawThresholdMs = thresholdOverridden ? ctx.overrideValue('transaction_sla.default_threshold_ms') : undefined
  const committedThresholdMs = formatTransactionSlaMsInput(typeof rawThresholdMs === 'number' ? rawThresholdMs : undefined)

  const pctOverridden = ctx.overridden('transaction_sla.default_required_met_pct')
  const rawPct = pctOverridden ? ctx.overrideValue('transaction_sla.default_required_met_pct') : undefined
  const committedPctStr = formatTransactionSlaPctInput(typeof rawPct === 'number' ? rawPct : undefined)

  const inheritedPolicy = useMemo(() => {
    if (editingScenarioRow) {
      return resolveTransactionSlaPolicy(undefined, {}, {}, legacyScenarioBlanketMs, undefined)
    }
    return resolveTransactionSlaPolicy(
      scriptConfig?.transaction_sla,
      transactionSlaLayerFromOverride(scenarioRow),
      {},
      legacyScenarioBlanketMs,
      undefined,
    )
  }, [editingScenarioRow, scriptConfig?.transaction_sla, scenarioRow, legacyScenarioBlanketMs])

  const defaultThresholdPlaceholder = (() => {
    if (thresholdOverridden && rawThresholdMs == null) return 'Cleared (no default)'
    if (inheritedPolicy.default_threshold_ms !== undefined && inheritedPolicy.default_threshold_ms > 0) {
      return `Inherit (${formatRuntimeUnitValue(inheritedPolicy.default_threshold_ms, 'ms')})`
    }
    if (multiGroupWithoutScript || scriptValueUnknown) return INHERIT_SCRIPT_VALUE
    return 'Inherit (none)'
  })()

  const defaultPctPlaceholder = (() => {
    if (pctOverridden && rawPct == null) return `Inherit (${BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT})`
    if (multiGroupWithoutScript && inheritedPolicy.default_required_met_pct_source === 'builtin') {
      return INHERIT_SCRIPT_VALUE
    }
    return `Inherit (${inheritedPolicy.default_required_met_pct})`
  })()

  const activeLegacyBlanket = editingScenarioRow ? legacyScenarioBlanketMs : legacyGroupBlanketMs
  const activeRuntimeDefaultMs = typeof rawThresholdMs === 'number' && rawThresholdMs > 0 ? rawThresholdMs : undefined
  const bothDefaultAndLegacySet = Boolean(activeLegacyBlanket && activeLegacyBlanket > 0 && activeRuntimeDefaultMs)
  const effectiveDefaultLookup = useMemo(
    () =>
      lookupResolvedTransactionSla(
        resolveTransactionSlaPolicy(
          editingScenarioRow ? undefined : scriptConfig?.transaction_sla,
          editingScenarioRow ? transactionSlaLayerFromOverride(groupRow) : transactionSlaLayerFromOverride(scenarioRow),
          editingScenarioRow ? {} : transactionSlaLayerFromOverride(groupRow),
          legacyScenarioBlanketMs,
          legacyGroupBlanketMs,
        ),
        '__default_probe__',
      ),
    [editingScenarioRow, scriptConfig?.transaction_sla, groupRow, scenarioRow, legacyScenarioBlanketMs, legacyGroupBlanketMs],
  )
  const effectiveHintMs = thresholdOverridden && rawThresholdMs == null
    ? undefined
    : activeRuntimeDefaultMs
      ?? (inheritedPolicy.default_threshold_ms && inheritedPolicy.default_threshold_ms > 0
        ? inheritedPolicy.default_threshold_ms
        : (!editingScenarioRow && legacyGroupBlanketMs && legacyGroupBlanketMs > 0 ? legacyGroupBlanketMs : undefined))

  return (
    <>
      <div className="scenario-browser-grid">
        {ctx.field('transaction_sla.default_threshold_ms', catalogLabel('transaction_sla.default_threshold_ms'), (
          <label>
            <span>{catalogLabel('transaction_sla.default_threshold_ms')}</span>
            <TransactionSlaDecimalInput
              className="settings-input"
              aria-label={catalogLabel('transaction_sla.default_threshold_ms')}
              draftScope={`${draftScope ?? 'sla'}:default_threshold`}
              value={committedThresholdMs}
              placeholder={defaultThresholdPlaceholder}
              validateRaw={parseTransactionSlaThresholdMs}
              onDraftValidityChange={setDefaultThresholdError}
              onCommit={raw => {
                const parsed = parseTransactionSlaThresholdMs(raw)
                if (!parsed.valid) return
                onSetDefaultThresholdMs(parsed.ms)
              }}
            />
            <DurationHint valueMs={effectiveHintMs} />
            {defaultThresholdError && !fieldErrors?.['transaction_sla.default_threshold_ms'] && (
              <small className="txn-name-problem" role="alert">{defaultThresholdError}</small>
            )}
          </label>
        ))}

        {ctx.field('transaction_sla.default_required_met_pct', catalogLabel('transaction_sla.default_required_met_pct'), (
          <label>
            <span>{catalogLabel('transaction_sla.default_required_met_pct')}</span>
            <TransactionSlaDecimalInput
              className="settings-input"
              aria-label={catalogLabel('transaction_sla.default_required_met_pct')}
              draftScope={`${draftScope ?? 'sla'}:default_pct`}
              value={committedPctStr}
              placeholder={defaultPctPlaceholder}
              validateRaw={parseTransactionSlaRequiredMetPct}
              onDraftValidityChange={setDefaultPctError}
              onCommit={raw => {
                const parsed = parseTransactionSlaRequiredMetPct(raw)
                if (!parsed.valid) return
                onSetDefaultRequiredMetPct(parsed.pct)
              }}
            />
            {defaultPctError && !fieldErrors?.['transaction_sla.default_required_met_pct'] && (
              <small className="txn-name-problem" role="alert">{defaultPctError}</small>
            )}
          </label>
        ))}
      </div>

      {bothDefaultAndLegacySet && activeRuntimeDefaultMs !== undefined && activeLegacyBlanket !== undefined && effectiveDefaultLookup.thresholdMs && (
        <p className="form-hint" role="note" data-testid="transaction-sla-blanket-precedence-note">
          Runtime override default ({formatRuntimeUnitValue(activeRuntimeDefaultMs, 'ms')}) is in effect ahead of the Goal/Group SLA blanket ({formatRuntimeUnitValue(activeLegacyBlanket, 'ms')}).
        </p>
      )}
      {!bothDefaultAndLegacySet && activeLegacyBlanket !== undefined && activeLegacyBlanket > 0 && !activeRuntimeDefaultMs && (
        <p className="form-hint" role="note" data-testid="transaction-sla-legacy-blanket-note">
          Goal/Group SLA blanket ({formatRuntimeUnitValue(activeLegacyBlanket, 'ms')}) applies when no transaction entry or runtime default overrides it.
        </p>
      )}

      {ctx.field('transaction_sla.transactions', catalogLabel('transaction_sla.transactions'), (
        <TransactionSlaOverrideTable
          draftScope={draftScope}
          layerRow={groupRow}
          scenarioRow={scenarioRow}
          scriptConfig={editingScenarioRow ? undefined : scriptConfig}
          emittingTransactionNames={emittingTransactionNames}
          memberGroups={memberGroups}
          editingScenarioRow={editingScenarioRow}
          legacyScenarioBlanketMs={legacyScenarioBlanketMs}
          legacyGroupBlanketMs={legacyGroupBlanketMs}
          groupBadgeLabel={groupBadgeLabel}
          scenarioBadgeLabel={scenarioBadgeLabel}
          onSaveTransaction={onSaveTransaction}
          onResetTransaction={onResetTransaction}
          onValidationChange={setTableError}
        />
      ), true)}

      {children}
    </>
  )
}
