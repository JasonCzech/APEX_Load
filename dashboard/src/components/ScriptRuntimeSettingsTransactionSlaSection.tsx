import { useId, useMemo, useState } from 'react'

import type { TransactionSLAConfig, TransactionSLATarget } from '../types/scripts'
import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import { DurationHint } from './MillisecondsInput'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import type { RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import {
  collectScriptTransactionEntries,
  GROUPED_TRANSACTION_TAG_DISABLED_REASON,
} from './scriptEditorRuntimeSettingsModel'
import {
  BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
  clearScriptTransactionSlaEntry,
  formatTransactionSlaMsInput,
  formatTransactionSlaPctInput,
  formatTransactionSlaSecondsInput,
  MAX_TRANSACTION_SLA_ENTRIES,
  parseTransactionSlaRequiredMetPct,
  parseTransactionSlaThresholdMs,
  parseTransactionSlaThresholdSeconds,
  resolveEffectiveScriptTransactionSla,
  setScriptTransactionSlaDefaults,
  setScriptTransactionSlaEntry,
  summarizeScriptTransactionSlaCoverage,
  validateTransactionSlaName,
} from './scriptTransactionSlaModel'
import { TransactionSlaDecimalInput } from './TransactionSlaTargetFields'

interface SlaRowModel {
  key: string
  name: string
  kind: 'emitting' | 'not_in_script' | 'grouped_tag'
  target?: TransactionSLATarget
  configuredKey?: string
  reason?: string
}

function TransactionSlaTableRow({
  row,
  hasDefault,
  defaultThresholdMs,
  defaultRequiredMetPct,
  effectiveStatus,
  effectiveThresholdMs,
  effectiveRequiredMetPct,
  onSaveTarget,
  onClear,
}: {
  row: SlaRowModel
  hasDefault: boolean
  defaultThresholdMs?: number
  defaultRequiredMetPct: number
  effectiveStatus: string
  effectiveThresholdMs?: number
  effectiveRequiredMetPct: number
  onSaveTarget: (target: TransactionSLATarget) => void
  onClear: () => void
}) {
  const rowId = useId()
  const [thresholdError, setThresholdError] = useState('')
  const [pctError, setPctError] = useState('')
  const rowError = thresholdError || pctError

  const committedThreshold = formatTransactionSlaSecondsInput(row.target?.threshold_ms)
  const committedPct = formatTransactionSlaPctInput(row.target?.required_met_pct)
  const disabledForGrouped = row.kind === 'grouped_tag'
  const excluded = Boolean(row.target?.disabled)
  const inputsDisabled = disabledForGrouped || (hasDefault && excluded)

  const commitField = (field: 'threshold' | 'pct', rawValue: string) => {
    const nextThresholdStr = field === 'threshold' ? rawValue : committedThreshold
    const nextPctStr = field === 'pct' ? rawValue : committedPct
    const nextT = parseTransactionSlaThresholdSeconds(nextThresholdStr)
    const nextP = parseTransactionSlaRequiredMetPct(nextPctStr)
    if (!nextT.valid || !nextP.valid) return
    if (nextT.ms === undefined && nextP.pct === undefined) {
      onClear()
      return
    }
    onSaveTarget({
      ...(nextT.ms !== undefined ? { threshold_ms: nextT.ms } : {}),
      ...(nextP.pct !== undefined ? { required_met_pct: nextP.pct } : {}),
    })
  }

  const statusText = (() => {
    if (row.kind === 'grouped_tag') return 'Grouped tag (no sample)'
    if (row.kind === 'not_in_script') return 'Not in script'
    if (excluded && !hasDefault) return 'Exclusion inactive (no default)'
    if (effectiveStatus === 'excluded') return 'Excluded from default'
    if (effectiveStatus === 'explicit') {
      return effectiveThresholdMs !== undefined
        ? `Explicit (${formatTransactionSlaSecondsInput(effectiveThresholdMs)} s · ${Number(effectiveRequiredMetPct.toFixed(1))}%)`
        : `Custom pass share (${Number(effectiveRequiredMetPct.toFixed(1))}%)`
    }
    if (effectiveStatus === 'inherits_default' && effectiveThresholdMs !== undefined) {
      return `Inherits default (${formatTransactionSlaSecondsInput(effectiveThresholdMs)} s · ${Number(effectiveRequiredMetPct.toFixed(1))}%)`
    }
    return 'No SLA'
  })()

  return (
    <tr data-sla-row={row.name} data-sla-row-kind={row.kind}>
      <td>
        <div className="runtime-sla-name-cell">
          <strong>{row.name}</strong>
          {row.kind === 'not_in_script' && (
            <span className="runtime-sla-flag warning">Not in script</span>
          )}
          {row.kind === 'grouped_tag' && (
            <span className="runtime-sla-flag muted">No sample</span>
          )}
        </div>
        {row.kind === 'grouped_tag' && (
          <small className="runtime-sla-row-note">{row.reason || GROUPED_TRANSACTION_TAG_DISABLED_REASON}</small>
        )}
        {rowError && !inputsDisabled && (
          <small id={`${rowId}-err`} className="txn-name-problem" role="alert">
            {rowError}
          </small>
        )}
      </td>
      <td>
        <TransactionSlaDecimalInput
          className="runtime-sla-cell-input"
          aria-label={`Response-time SLA (s) for ${row.name}`}
          draftScope={`${row.key}:threshold`}
          value={disabledForGrouped ? '' : committedThreshold}
          disabled={inputsDisabled}
          placeholder={
            disabledForGrouped
              ? '—'
              : inputsDisabled
                ? 'Excluded'
                : hasDefault && defaultThresholdMs
                  ? `${formatTransactionSlaSecondsInput(defaultThresholdMs)} (default)`
                  : 'None'
          }
          aria-describedby={rowError && !inputsDisabled ? `${rowId}-err` : undefined}
          validateRaw={parseTransactionSlaThresholdSeconds}
          onDraftValidityChange={setThresholdError}
          onCommit={val => commitField('threshold', val)}
        />
      </td>
      <td>
        <TransactionSlaDecimalInput
          className="runtime-sla-cell-input"
          aria-label={`Must meet (%) for ${row.name}`}
          draftScope={`${row.key}:pct`}
          value={disabledForGrouped ? '' : committedPct}
          disabled={inputsDisabled}
          placeholder={disabledForGrouped ? '—' : String(defaultRequiredMetPct)}
          aria-describedby={rowError && !inputsDisabled ? `${rowId}-err` : undefined}
          validateRaw={parseTransactionSlaRequiredMetPct}
          onDraftValidityChange={setPctError}
          onCommit={val => commitField('pct', val)}
        />
      </td>
      <td className="runtime-sla-status-cell">{statusText}</td>
      <td className="runtime-sla-actions-cell">
        <div className="runtime-sla-actions-inner">
          {row.kind === 'emitting' && hasDefault && (
            <label className="runtime-sla-exclude-label">
              <input
                type="checkbox"
                aria-label={`Exclude ${row.name} from default SLA`}
                checked={excluded}
                onChange={event => {
                  if (event.target.checked) {
                    onSaveTarget({ disabled: true })
                  } else {
                    onClear()
                  }
                }}
              />
              <span>Exclude</span>
            </label>
          )}
          {row.kind === 'not_in_script' ? (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={onClear}
            >
              Remove
            </button>
          ) : row.target ? (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={onClear}
            >
              Clear
            </button>
          ) : null}
        </div>
      </td>
    </tr>
  )
}

/**
 * Author Runtime Settings panel for `config.transaction_sla`: script-wide
 * defaults plus per-transaction response-time targets merged with the script's
 * emitting and grouped transaction names.
 */
export function TransactionSlaRuntimeSection({
  script,
  sectionIsActive,
  onSelectSection,
  onUpdateField,
}: RuntimeSettingsSectionProps) {
  const defaultErrId = useId()
  const slaConfig = script.config.transaction_sla
  const defaultThresholdMs =
    typeof slaConfig?.default_threshold_ms === 'number' && Number.isFinite(slaConfig.default_threshold_ms) && slaConfig.default_threshold_ms > 0
      ? slaConfig.default_threshold_ms
      : undefined
  const defaultRequiredMetPct =
    typeof slaConfig?.default_required_met_pct === 'number' && Number.isFinite(slaConfig.default_required_met_pct) && slaConfig.default_required_met_pct > 0
      ? slaConfig.default_required_met_pct
      : BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT

  const committedDefaultThreshold = formatTransactionSlaMsInput(defaultThresholdMs)
  const committedDefaultPct = formatTransactionSlaPctInput(slaConfig?.default_required_met_pct)
  const [defaultThresholdErr, setDefaultThresholdErr] = useState('')
  const [defaultPctErr, setDefaultPctErr] = useState('')
  const defaultError = defaultThresholdErr || defaultPctErr
  const [newTxName, setNewTxName] = useState('')
  const [addError, setAddError] = useState('')

  const entries = useMemo(() => collectScriptTransactionEntries(script), [script])
  const emittingEntries = useMemo(() => entries.filter(entry => entry.emits), [entries])
  const emittingNames = useMemo(() => emittingEntries.map(entry => entry.name), [emittingEntries])
  const nonEmittingEntries = useMemo(() => entries.filter(entry => !entry.emits), [entries])
  const summaryLabel = useMemo(
    () => summarizeScriptTransactionSlaCoverage(script, emittingNames),
    [emittingNames, script],
  )

  const commitTransactionSla = (nextConfig: TransactionSLAConfig | undefined) => {
    onUpdateField('config.transaction_sla', nextConfig)
  }

  const commitDefaultField = (field: 'threshold' | 'pct', rawValue: string) => {
    const thresholdStr = field === 'threshold' ? rawValue : committedDefaultThreshold
    const pctStr = field === 'pct' ? rawValue : committedDefaultPct
    const nextT = parseTransactionSlaThresholdMs(thresholdStr)
    const nextP = parseTransactionSlaRequiredMetPct(pctStr)
    if (!nextT.valid || !nextP.valid) return
    const nextScript = setScriptTransactionSlaDefaults(script, {
      thresholdMs: nextT.ms,
      requiredMetPct: nextP.pct,
    })
    commitTransactionSla(nextScript.config.transaction_sla)
  }

  const mergedRows = useMemo((): SlaRowModel[] => {
    const transactions = slaConfig?.transactions || {}
    const byLower = new Map<string, { key: string; target: TransactionSLATarget }>()
    for (const [key, target] of Object.entries(transactions)) {
      if (key.trim() && target) {
        byLower.set(key.trim().toLowerCase(), { key, target })
      }
    }
    const matchedKeys = new Set<string>()
    const rows: SlaRowModel[] = []

    for (const entry of emittingEntries) {
      const lower = entry.name.toLowerCase()
      const match = byLower.get(lower)
      if (match) matchedKeys.add(lower)
      rows.push({
        key: `emit:${lower}`,
        name: entry.name,
        kind: 'emitting',
        target: match?.target,
        configuredKey: match?.key,
      })
    }

    for (const [lower, match] of byLower.entries()) {
      if (matchedKeys.has(lower)) continue
      matchedKeys.add(lower)
      rows.push({
        key: `stale:${lower}`,
        name: match.key,
        kind: 'not_in_script',
        target: match.target,
        configuredKey: match.key,
      })
    }

    for (const entry of nonEmittingEntries) {
      const lower = entry.name.toLowerCase()
      rows.push({
        key: `grouped:${lower}`,
        name: entry.name,
        kind: 'grouped_tag',
        reason: entry.reason,
      })
    }
    return rows
  }, [emittingEntries, nonEmittingEntries, slaConfig?.transactions])

  const open = sectionIsActive('transaction_sla')

  const handleAddCustomTransaction = () => {
    const validated = validateTransactionSlaName(newTxName)
    if (!validated.valid) {
      setAddError(validated.error)
      return
    }
    const trimmed = validated.name
    if (mergedRows.some(row => row.name.toLowerCase() === trimmed.toLowerCase())) {
      setAddError(`"${trimmed}" is already in the table.`)
      return
    }
    if (Object.keys(slaConfig?.transactions || {}).length >= MAX_TRANSACTION_SLA_ENTRIES) {
      setAddError(`At most ${MAX_TRANSACTION_SLA_ENTRIES} per-transaction SLA entries are supported.`)
      return
    }
    const nextScript = setScriptTransactionSlaEntry(script, trimmed, {
      threshold_ms: defaultThresholdMs ?? 1000,
    })
    commitTransactionSla(nextScript.config.transaction_sla)
    setNewTxName('')
    setAddError('')
  }

  return (
    <div className={`settings-section ${open ? 'open' : ''}`}>
      <button
        type="button"
        className="section-toggle"
        aria-expanded={open}
        onClick={() => onSelectSection('transaction_sla')}
      >
        <RuntimeSectionIcon section="transaction_sla" />
        <span className="section-label">Transaction SLAs</span>
        <span className="section-summary">{summaryLabel}</span>
        <span className="chevron" aria-hidden="true">{open ? '▾' : '▸'}</span>
      </button>
      {open && (
        <div className="section-body">
          <p className="runtime-sla-intro">
            Per-sample response-time targets evaluated during the run and charted as SLA misses over time. Failed requests are excluded from SLA evaluation.
          </p>
          <div className="form-grid">
            <label>
              <span>{runtimeConfigFieldDisplayLabel('config.transaction_sla.default_threshold_ms')}</span>
              <TransactionSlaDecimalInput
                data-catalog-path="config.transaction_sla.default_threshold_ms"
                draftScope={`script-default:${script.id || script.name}:threshold`}
                value={committedDefaultThreshold}
                placeholder="None (e.g. 2000)"
                aria-describedby={defaultError ? defaultErrId : undefined}
                validateRaw={parseTransactionSlaThresholdMs}
                onDraftValidityChange={setDefaultThresholdErr}
                onCommit={val => commitDefaultField('threshold', val)}
              />
              <DurationHint valueMs={defaultThresholdMs} />
            </label>
            <label>
              <span>{runtimeConfigFieldDisplayLabel('config.transaction_sla.default_required_met_pct')}</span>
              <TransactionSlaDecimalInput
                data-catalog-path="config.transaction_sla.default_required_met_pct"
                draftScope={`script-default:${script.id || script.name}:pct`}
                value={committedDefaultPct}
                placeholder={`${BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT} (built-in default)`}
                aria-describedby={defaultError ? defaultErrId : undefined}
                validateRaw={parseTransactionSlaRequiredMetPct}
                onDraftValidityChange={setDefaultPctErr}
                onCommit={val => commitDefaultField('pct', val)}
              />
              <small>Percentage of judged successful samples that must meet the target</small>
            </label>
          </div>
          {defaultError && (
            <p id={defaultErrId} className="txn-name-problem" role="alert">
              {defaultError}
            </p>
          )}
          <div className="runtime-sla-table-section" data-catalog-path="config.transaction_sla.transactions">
            {mergedRows.length > 0 ? (
              <div className="runtime-sla-table-scroll" tabIndex={0} role="region" aria-label="Per-transaction SLA table">
                <table className="runtime-sla-table">
                  <thead>
                    <tr>
                      <th scope="col">Transaction</th>
                      <th scope="col">Response-time SLA (s)</th>
                      <th scope="col">Must meet (%)</th>
                      <th scope="col">Status</th>
                      <th scope="col">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {mergedRows.map(row => {
                      const effective = resolveEffectiveScriptTransactionSla(script, row.name)
                      return (
                        <TransactionSlaTableRow
                          key={row.key}
                          row={row}
                          hasDefault={defaultThresholdMs !== undefined}
                          defaultThresholdMs={defaultThresholdMs}
                          defaultRequiredMetPct={defaultRequiredMetPct}
                          effectiveStatus={effective.status}
                          effectiveThresholdMs={effective.thresholdMs}
                          effectiveRequiredMetPct={effective.requiredMetPct}
                          onSaveTarget={target => {
                            const nextScript = setScriptTransactionSlaEntry(script, row.name, target)
                            commitTransactionSla(nextScript.config.transaction_sla)
                          }}
                          onClear={() => {
                            const keyToClear = row.configuredKey || row.name
                            const nextScript = clearScriptTransactionSlaEntry(script, keyToClear)
                            commitTransactionSla(nextScript.config.transaction_sla)
                          }}
                        />
                      )
                    })}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="runtime-sla-empty">No named transactions found in this script yet. Wrap steps in the script outline or add a transaction SLA below.</p>
            )}
            <div className="runtime-sla-add-row">
              <label>
                <span>Add transaction SLA</span>
                <input
                  type="text"
                  value={newTxName}
                  placeholder="Dynamic or Java transaction name"
                  aria-invalid={Boolean(addError)}
                  onChange={event => {
                    setNewTxName(event.target.value)
                    if (addError) setAddError('')
                  }}
                  onKeyDown={event => {
                    if (event.key === 'Enter') {
                      event.preventDefault()
                      handleAddCustomTransaction()
                    }
                  }}
                />
              </label>
              <button type="button" className="btn btn-secondary btn-sm" onClick={handleAddCustomTransaction}>
                Add
              </button>
            </div>
            {addError && <p className="txn-name-problem" role="alert">{addError}</p>}
          </div>
        </div>
      )}
    </div>
  )
}
