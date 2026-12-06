import { useId, useMemo } from 'react'

import type { TransactionSLARule } from '../types/goals'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import { validateGoalConfig } from './goalConfigValidation'
import { MessageDetailFields } from './MessageDetailFields'
import PropertyAnalyticsFields from './PropertyAnalyticsFields'
import { RUN_EVIDENCE_REDACTION_LABEL, RUN_EVIDENCE_REDACTION_NOTE } from './runEvidenceRedactionCopy'
import { DraftTextInput } from './RuntimeDraftTextInput'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import { defaultValueLabel } from './runtime-settings/runtimeEffectiveDefaults'
import { DurationHint, RuntimeUnitHint } from './MillisecondsInput'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'
import FieldHelpTip from './ux/FieldHelpTip'
import { LOG_LEVEL_OPTIONS, RETRY_BACKOFF_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { isExchangeCaptureApplicable } from './runtimeSettingsModel'
import { ENGINE_RETRY_DELAY_MS, formatMillisecondsAsSecondsValue } from './runtimeTiming'
import {
  MAX_SCRIPT_TRANSACTION_SLA_RULES,
  SCRIPT_TRANSACTION_SLA_COMPARATOR_OPTIONS,
  SCRIPT_TRANSACTION_SLA_DURATION_METRICS,
  SCRIPT_TRANSACTION_SLA_NON_PHASE_METRICS,
  SCRIPT_TRANSACTION_SLA_PHASE_OPTIONS,
  SCRIPT_TRANSACTION_SLA_SEVERITY_OPTIONS,
  collectScriptTransactionEntries,
  isTransactionSLADurationMetric,
  parseCommaList,
} from './scriptEditorRuntimeSettingsModel'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import { runtimeCatalogPathAppliesToProtocol } from './runtime-settings/canonicalRuntimeTaxonomy'
import type { ScriptDefinition } from '../types/scripts'

type ScriptResults = NonNullable<ScriptDefinition['config']['results']>
type ProtocolMix = NonNullable<ScriptResults['protocol_mix']>

const PROTOCOL_MIX_FIELDS = [
  { key: 'max_fallback_ratio', step: '0.01', max: 1, integer: false },
  { key: 'max_quic_failure_ratio', step: '0.01', max: 1, integer: false },
  { key: 'min_samples', step: '1', max: 1000000, integer: true },
] as const satisfies ReadonlyArray<{ key: keyof ProtocolMix; step: string; max: number; integer: boolean }>

const TRACE_CARRIER_OPTIONS = [
  { value: '', label: 'Default (none)' },
  { value: 'none', label: 'None' },
  { value: 'w3c', label: 'W3C trace context' },
] as const

/** The catalog default of a numeric field, as a placeholder. */
function catalogDefaultPlaceholder(path: string): string {
  const fallback = runtimeConfigField(path)?.default
  return fallback === undefined ? 'Default' : `${String(fallback)} by default`
}

/**
 * Result diagnostics and observability the Error handling section holds
 * beside message detail and property analytics: the HTTP/3 protocol-mix
 * thresholds (HTTP family), the messaging trace carrier (Kafka, JMS, Event
 * Hubs), and read-only lists of the external metric targets and CSV exports,
 * which are edited in the script source.
 */
function ResultDiagnosticsFields({ script, updateField }: { script: ScriptDefinition; updateField: RuntimeSettingsSectionProps['onUpdateField'] }) {
  const companionRail = useRuntimeCompanionRail()
  const protocolMix = script.config.results?.protocol_mix
  const showProtocolMix = runtimeCatalogPathAppliesToProtocol('results.protocol_mix.min_samples', script.protocol)
  const showTraceCarrier = runtimeCatalogPathAppliesToProtocol('observability.trace_carrier', script.protocol)
  const externalMetrics = script.config.observability?.external_metrics ?? []
  const csvExports = script.config.results?.csv_exports ?? []
  const patchProtocolMix = (key: keyof ProtocolMix, value: number | undefined) => {
    const next: ProtocolMix = { ...protocolMix }
    if (value === undefined) delete next[key]
    else next[key] = value
    const results: ScriptResults = { ...script.config.results }
    if (Object.keys(next).length > 0) results.protocol_mix = next
    else delete results.protocol_mix
    updateField('config.results', results)
  }
  const setTraceCarrier = (raw: string) => {
    const observability = { ...script.config.observability }
    if (raw === 'none' || raw === 'w3c') observability.trace_carrier = raw
    else delete observability.trace_carrier
    updateField('config.observability', Object.keys(observability).length > 0 ? observability : undefined)
  }
  return (
    <>
      {showProtocolMix && (
        <div className="settings-sub-group" data-testid="script-protocol-mix-fields">
          <h5>HTTP/3 protocol mix</h5>
          <div className="form-grid">
            {PROTOCOL_MIX_FIELDS.map(spec => {
              const path = `config.results.protocol_mix.${spec.key}`
              const label = runtimeConfigFieldDisplayLabel(path)
              return (
                <label key={spec.key} data-catalog-path={path}>
                  <span>{label}</span>
                  <input
                    type="number"
                    min={0}
                    max={spec.max}
                    step={spec.step}
                    aria-label={label}
                    placeholder={catalogDefaultPlaceholder(path)}
                    value={protocolMix?.[spec.key] ?? ''}
                    onChange={e => {
                      const raw = e.target.value.trim()
                      if (raw === '') {
                        patchProtocolMix(spec.key, undefined)
                        return
                      }
                      const parsed = Number(raw)
                      if (!Number.isFinite(parsed)) return
                      const bounded = Math.min(spec.max, Math.max(0, spec.integer ? Math.trunc(parsed) : parsed))
                      patchProtocolMix(spec.key, bounded)
                    }}
                  />
                </label>
              )
            })}
          </div>
          {!companionRail && <p className="form-hint">Ratios run from 0 to 1. The run report flags the protocol mix when a run with at least the minimum sample count exceeds a ratio.</p>}
        </div>
      )}
      <div className="settings-sub-group" data-testid="script-observability-fields">
        <h5>Observability</h5>
        <div className="form-grid">
          {showTraceCarrier && (
            <label data-catalog-path="config.observability.trace_carrier">
              <span>{runtimeConfigFieldDisplayLabel('config.observability.trace_carrier')}</span>
              <select
                aria-label={runtimeConfigFieldDisplayLabel('config.observability.trace_carrier')}
                value={script.config.observability?.trace_carrier ?? ''}
                onChange={e => setTraceCarrier(e.target.value)}
              >
                {TRACE_CARRIER_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
          )}
          <div className="full-width" data-catalog-path="config.observability.external_metrics" data-testid="script-external-metrics-readonly">
            <span>{runtimeConfigFieldDisplayLabel('config.observability.external_metrics')}</span>
            {externalMetrics.length === 0
              ? <p className="form-hint">None. Add scrape targets in the script source.</p>
              : (
                <ul className="runtime-readonly-list">
                  {externalMetrics.map((metric, metricIndex) => (
                    <li key={`${metric.name ?? ''}:${metricIndex}`}>
                      <strong>{metric.name || `Target ${metricIndex + 1}`}</strong>
                      {metric.url ? ` · ${metric.url}` : ''}
                      {metric.metric_name ? ` · ${metric.metric_name}` : ''}
                    </li>
                  ))}
                </ul>
              )}
            {externalMetrics.length > 0 && <p className="form-hint">Read-only here; edit the scrape targets in the script source.</p>}
          </div>
          <div className="full-width" data-catalog-path="config.results.csv_exports" data-testid="script-csv-exports-readonly">
            <span>{runtimeConfigFieldDisplayLabel('config.results.csv_exports')}</span>
            {csvExports.length === 0
              ? <p className="form-hint">None. Add CSV exports in the script source.</p>
              : (
                <ul className="runtime-readonly-list">
                  {csvExports.map((exported, exportIndex) => (
                    <li key={`${exported.id}:${exportIndex}`}>
                      <strong>{exported.file_name || exported.id}</strong>
                      {` · ${exported.action_name} · ${exported.columns.length} ${exported.columns.length === 1 ? 'column' : 'columns'}`}
                    </li>
                  ))}
                </ul>
              )}
            {csvExports.length > 0 && <p className="form-hint">Read-only here; edit the CSV exports in the script source.</p>}
          </div>
        </div>
      </div>
    </>
  )
}

/**
 * The Author view's Errors, logging & diagnostics sections: error handling
 * (continue on error, retries, transaction SLA rules, message detail and
 * property analytics capture) and the VUser log.
 */
export function ErrorHandlingRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const companionRail = useRuntimeCompanionRail()
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const transactionDatalistId = useId()
  const transactionRules = script.goal_config?.transaction_rules || []
  // Settings edits keep the step lists, so the walk reruns only when the steps change.
  const { init: initSteps, actions: actionSteps, teardown: teardownSteps } = script
  const knownTransactionNames = useMemo(() => collectScriptTransactionEntries({ init: initSteps, actions: actionSteps, teardown: teardownSteps }).map(entry => entry.name), [initSteps, actionSteps, teardownSteps])
  const commitTransactionRules = (nextRules: TransactionSLARule[]) => {
    updateField('goal_config', {
      ...(script.goal_config || {}),
      transaction_rules: nextRules.length > 0 ? nextRules : undefined,
    })
  }
  const addTransactionRule = () => {
    if (transactionRules.length >= MAX_SCRIPT_TRANSACTION_SLA_RULES) return
    const nextRule: TransactionSLARule = {
      transaction: knownTransactionNames[0] || 'Checkout',
      metric: 'p95_duration_ms',
      comparator: 'lte',
      threshold: 500,
      severity: 'fail',
    }
    commitTransactionRules([...transactionRules, nextRule])
  }
  const updateTransactionRule = (index: number, patch: Partial<TransactionSLARule>) => {
    const nextRules = transactionRules.map((rule, ruleIndex) => {
      if (ruleIndex !== index) return rule
      const next: TransactionSLARule = { ...rule, ...patch }
      if (Object.prototype.hasOwnProperty.call(patch, 'phase') && !patch.phase) {
        delete next.phase
      }
      return next
    })
    commitTransactionRules(nextRules)
  }
  const removeTransactionRule = (index: number) => {
    commitTransactionRules(transactionRules.filter((_, ruleIndex) => ruleIndex !== index))
  }
  const transactionSLAValidationError = transactionRules.length > 0
    ? validateGoalConfig({ ...(script.goal_config || {}), transaction_rules: transactionRules })
    : null
  return (
    <div className={`settings-section ${runtimeSectionIsActive('errors') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('errors')} onClick={() => selectRuntimeSettingsSection('errors')}>
        <RuntimeSectionIcon section="errors" />
        <span className="section-label">Error handling</span>
        <span className="section-summary">
          {script.config.error_handling?.continue_on_error === undefined
            ? 'Defer to scenario'
            : script.config.error_handling?.continue_on_error
              ? 'Continue on error'
              : 'Stop on error'}
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('errors') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('errors') && (
        <div className="section-body">
          <div className="form-grid">
            <div className="runtime-checkbox-list">
              <label data-catalog-path="config.error_handling.continue_on_error" className="form-field">
                <span>Continue on error</span>
                <select
                  aria-label="Continue on error"
                  value={
                    script.config.error_handling?.continue_on_error === undefined
                      ? ''
                      : script.config.error_handling.continue_on_error
                        ? 'true'
                        : 'false'
                  }
                  onChange={e => {
                    const raw = e.target.value
                    const nextVal = raw === '' ? undefined : raw === 'true'
                    updateField('config.error_handling', {
                      ...script.config.error_handling,
                      continue_on_error: nextVal,
                    })
                  }}
                >
                  <option value="">Default (defer to scenario)</option>
                  <option value="true">Continue</option>
                  <option value="false">Stop</option>
                </select>
              </label>
              {/* Older New Script drafts stamped an explicit false the author never chose. */}
              {script.config.error_handling?.continue_on_error === false && (
                <p className="form-hint full-width" role="note" data-testid="continue-on-error-explicit-stop-notice">
                  This script sets continue on error to Stop, so its runs stop at the first error. Scripts saved from older
                  editor drafts can carry this value without the author choosing it: choose Default to clear it and use the
                  default (continue on error).
                </p>
              )}
              <label data-catalog-path="config.error_handling.snapshot_on_error" className="checkbox-label">
                <input type="checkbox" checked={script.config.error_handling?.snapshot_on_error || false}
                  onChange={e => updateField('config.error_handling', { ...script.config.error_handling, snapshot_on_error: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.error_handling.snapshot_on_error')}</span>
              </label>
              <label data-catalog-path="config.error_handling.fail_transaction_on_error_message" className="checkbox-label">
                <input type="checkbox" checked={script.config.error_handling?.fail_transaction_on_error_message || false}
                  onChange={e => updateField('config.error_handling', { ...script.config.error_handling, fail_transaction_on_error_message: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.error_handling.fail_transaction_on_error_message')}</span>
              </label>
            </div>
            <label data-catalog-path="config.error_handling.max_retries">
              <span>{runtimeConfigFieldDisplayLabel('config.error_handling.max_retries')}</span>
              <input type="number" value={script.config.error_handling?.max_retries || 0}
                onChange={e => updateField('config.error_handling', { ...script.config.error_handling, max_retries: Number(e.target.value) })} />
            </label>
            <label data-catalog-path="config.error_handling.retry_on" htmlFor="runtime-retry-on-conditions">
              <span>Retry on conditions</span>
              <DraftTextInput
                id="runtime-retry-on-conditions"
                type="text"
                aria-label="Retry on conditions"
                placeholder="429, 5xx, timeout, network"
                value={(script.config.error_handling?.retry_on || []).join(', ')}
                normalize={raw => parseCommaList(raw).join(', ')}
                onCommit={raw => {
                  const tokens = parseCommaList(raw)
                  updateField('config.error_handling', {
                    ...script.config.error_handling,
                    retry_on: tokens.length > 0 ? tokens : undefined,
                  })
                }}
              />
            </label>
            <label className="checkbox-label" data-catalog-path="config.error_handling.honor_retry_after">
              <input
                type="checkbox"
                aria-label={runtimeConfigFieldDisplayLabel('config.error_handling.honor_retry_after')}
                checked={script.config.error_handling?.honor_retry_after || false}
                onChange={e => updateField('config.error_handling', { ...script.config.error_handling, honor_retry_after: e.target.checked })}
              />
              <span>{runtimeConfigFieldDisplayLabel('config.error_handling.honor_retry_after')}</span>
            </label>
            <label data-catalog-path="config.error_handling.retry_after_max_ms">
              <span>{runtimeConfigFieldDisplayLabel('config.error_handling.retry_after_max_ms')}</span>
              <input
                type="number"
                min={0}
                aria-label={runtimeConfigFieldDisplayLabel('config.error_handling.retry_after_max_ms')}
                placeholder={defaultValueLabel('config.error_handling.retry_after_max_ms')}
                value={script.config.error_handling?.retry_after_max_ms ?? ''}
                onChange={e => updateField('config.error_handling', {
                  ...script.config.error_handling,
                  retry_after_max_ms: e.target.value.trim() === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                })}
              />
              <RuntimeUnitHint path="config.error_handling.retry_after_max_ms" value={script.config.error_handling?.retry_after_max_ms} />
            </label>
            {(script.config.error_handling?.max_retries || 0) > 0 && (
              <>
                <label data-catalog-path="config.error_handling.retry_delay_ms">
                  <span>{runtimeConfigFieldDisplayLabel('config.error_handling.retry_delay_ms', { short: true })}</span>
                  {/* The engine runs an unset or 0 delay as 1000 ms, so an emptied field (or 0) clears the value. */}
                  <input
                    type="number"
                    min={0}
                    step={1}
                    aria-label={runtimeConfigFieldDisplayLabel('config.error_handling.retry_delay_ms', { short: true })}
                    placeholder={`${ENGINE_RETRY_DELAY_MS} (engine default)`}
                    value={script.config.error_handling?.retry_delay_ms || ''}
                    onChange={e => {
                      const raw = e.target.value.trim()
                      const parsed = raw === '' ? 0 : Math.trunc(Number(raw))
                      if (!Number.isFinite(parsed) || parsed < 0) return
                      updateField('config.error_handling', { ...script.config.error_handling, retry_delay_ms: parsed > 0 ? parsed : undefined })
                    }}
                  />
                  <small className="form-hint" data-testid="script-retry-delay-hint">
                    {script.config.error_handling?.retry_delay_ms
                      ? `${script.config.error_handling.retry_delay_ms} ms (${formatMillisecondsAsSecondsValue(script.config.error_handling.retry_delay_ms)} s)`
                      : `Engine default: ${ENGINE_RETRY_DELAY_MS} ms (${formatMillisecondsAsSecondsValue(ENGINE_RETRY_DELAY_MS)} s)`}
                  </small>
                </label>
                <label data-catalog-path="config.error_handling.retry_backoff">
                  <span>{runtimeConfigFieldDisplayLabel('config.error_handling.retry_backoff')}</span>
                  <select value={script.config.error_handling?.retry_backoff || 'fixed'}
                    onChange={e => updateField('config.error_handling', { ...script.config.error_handling, retry_backoff: e.target.value })}>
                    {RETRY_BACKOFF_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                  </select>
                </label>
              </>
            )}
          </div>
          {isExchangeCaptureApplicable(script.protocol) && <MessageDetailFields value={script.config.results?.message_detail} onChange={value => updateField('config.results', { ...script.config.results, message_detail: value })} />}
          <PropertyAnalyticsFields value={script.config.results?.property_analytics} onChange={value => updateField('config.results', { ...script.config.results, property_analytics: value })} />
          <ResultDiagnosticsFields script={script} updateField={updateField} />
          <fieldset data-testid="script-transaction-sla-rules">
            <legend>End-of-run aggregate SLA rules</legend>
            {!companionRail && <p>Evaluated by apexctl at the end of a CLI run against aggregate transaction metrics across all phases or an individual network phase (DNS, Connect, TLS, Server, or Download). For per-sample response-time SLAs shared across dashboard runs, scenarios, and charts, use Transaction SLAs.</p>}
            <datalist id={transactionDatalistId}>
              {knownTransactionNames.map(name => (
                <option key={name} value={name}>{name}</option>
              ))}
            </datalist>
            {transactionSLAValidationError && (
              <p className="form-error" role="alert">{transactionSLAValidationError}</p>
            )}
            {transactionRules.map((rule, index) => {
              const standardMetricOptions = rule.phase
                ? SCRIPT_TRANSACTION_SLA_DURATION_METRICS
                : [...SCRIPT_TRANSACTION_SLA_DURATION_METRICS, ...SCRIPT_TRANSACTION_SLA_NON_PHASE_METRICS]
              const hasCustomMetric = Boolean(rule.metric) && !standardMetricOptions.some(option => option.value === rule.metric)
              return (
                <div key={index} className="form-grid runtime-repeat-card">
                  <label>
                    <span>Transaction</span>
                    <input
                      aria-label={`Transaction SLA rule ${index + 1} transaction`}
                      list={transactionDatalistId}
                      value={rule.transaction}
                      placeholder="Checkout"
                      onChange={e => updateTransactionRule(index, { transaction: e.target.value })}
                    />
                  </label>
                  <label>
                    <span>Phase</span>
                    <select
                      aria-label={`Transaction SLA rule ${index + 1} phase`}
                      value={rule.phase || ''}
                      onChange={e => {
                        const nextPhase = e.target.value as '' | NonNullable<TransactionSLARule['phase']>
                        const nextMetric = nextPhase && !isTransactionSLADurationMetric(rule.metric)
                          ? 'p95_duration_ms'
                          : rule.metric
                        updateTransactionRule(index, {
                          phase: nextPhase || undefined,
                          metric: nextMetric,
                        })
                      }}
                    >
                      {SCRIPT_TRANSACTION_SLA_PHASE_OPTIONS.map(option => (
                        <option key={option.value} value={option.value}>{option.label}</option>
                      ))}
                    </select>
                  </label>
                  <label>
                    <span>Metric</span>
                    <select
                      aria-label={`Transaction SLA rule ${index + 1} metric`}
                      value={rule.metric}
                      onChange={e => updateTransactionRule(index, { metric: e.target.value as TransactionSLARule['metric'] })}
                    >
                      {standardMetricOptions.map(option => (
                        <option key={option.value} value={option.value}>{option.label}</option>
                      ))}
                      {hasCustomMetric && <option value={rule.metric}>{rule.metric}</option>}
                    </select>
                  </label>
                  <label>
                    <span>Comparator</span>
                    <select
                      aria-label={`Transaction SLA rule ${index + 1} comparator`}
                      value={rule.comparator}
                      onChange={e => updateTransactionRule(index, { comparator: e.target.value as TransactionSLARule['comparator'] })}
                    >
                      {SCRIPT_TRANSACTION_SLA_COMPARATOR_OPTIONS.map(option => (
                        <option key={option.value} value={option.value}>{option.label}</option>
                      ))}
                    </select>
                  </label>
                  <label>
                    <span>Threshold</span>
                    <input
                      aria-label={`Transaction SLA rule ${index + 1} threshold`}
                      type="number"
                      min={0}
                      step="any"
                      value={Number.isFinite(rule.threshold) ? rule.threshold : ''}
                      onChange={e => updateTransactionRule(index, {
                        threshold: e.target.value.trim() === '' ? Number.NaN : Number(e.target.value),
                      })}
                    />
                    {isTransactionSLADurationMetric(rule.metric) && <DurationHint valueMs={rule.threshold} />}
                  </label>
                  <label>
                    <span>Severity</span>
                    <select
                      aria-label={`Transaction SLA rule ${index + 1} severity`}
                      value={rule.severity || 'fail'}
                      onChange={e => updateTransactionRule(index, { severity: e.target.value as NonNullable<TransactionSLARule['severity']> })}
                    >
                      {SCRIPT_TRANSACTION_SLA_SEVERITY_OPTIONS.map(option => (
                        <option key={option.value} value={option.value}>{option.label}</option>
                      ))}
                    </select>
                  </label>
                  <div>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      aria-label={`Remove transaction SLA rule ${index + 1}`}
                      onClick={() => removeTransactionRule(index)}
                    >
                      Remove
                    </button>
                  </div>
                </div>
              )
            })}
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={transactionRules.length >= MAX_SCRIPT_TRANSACTION_SLA_RULES}
              onClick={addTransactionRule}
            >
              Add transaction SLA rule
            </button>
          </fieldset>
        </div>
      )}
    </div>
  )
}

export function LoggingRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const companionRail = useRuntimeCompanionRail()
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  return (
    <div className={`settings-section ${runtimeSectionIsActive('log') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('log')} onClick={() => selectRuntimeSettingsSection('log')}>
        <RuntimeSectionIcon section="log" />
        <span className="section-label">Logging</span>
        <span className="section-summary">{LOG_LEVEL_OPTIONS.find(option => option.value === (script.config.log?.level || 'standard'))?.label || script.config.log?.level || 'Standard'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('log') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('log') && (
        <div className="section-body">
          <div className="logging-settings-layout">
            <label data-catalog-path="config.log.level">
              <span>{runtimeConfigFieldDisplayLabel('config.log.level')}</span>
              <select value={script.config.log?.level || 'standard'}
                onChange={e => updateField('config.log', { ...script.config.log, level: e.target.value })}>
                {LOG_LEVEL_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            <label data-catalog-path="config.log.error_buffer_bytes"><span>{runtimeConfigFieldDisplayLabel('config.log.error_buffer_bytes')}</span><input type="number" min={0} max={1048576} value={script.config.log?.error_buffer_bytes ?? ''} placeholder="102400 by default" onChange={e => updateField('config.log', { ...script.config.log, error_buffer_bytes: e.target.value === '' ? undefined : Number(e.target.value) })} /><RuntimeUnitHint path="config.log.error_buffer_bytes" value={script.config.log?.error_buffer_bytes} /></label>
            <label data-catalog-path="config.log.max_response_bytes"><span>{runtimeConfigFieldDisplayLabel('config.log.max_response_bytes')}</span><input type="number" min={0} max={1048576} aria-label={runtimeConfigFieldDisplayLabel('config.log.max_response_bytes')} value={script.config.log?.max_response_bytes ?? ''} placeholder="Engine bound (4 MiB)" onChange={e => updateField('config.log', { ...script.config.log, max_response_bytes: e.target.value === '' ? undefined : Math.min(1048576, Math.max(0, Number(e.target.value) || 0)) })} /><RuntimeUnitHint path="config.log.max_response_bytes" value={script.config.log?.max_response_bytes} /><small>Empty or 0 keeps the engine&apos;s 4 MiB response-evidence bound; a value up to 1 MiB lowers it.</small></label>
            <div className="logging-checkbox-group runtime-checkbox-list">
              <label data-catalog-path="config.log.on_error_only" className="checkbox-label">
                <input type="checkbox" checked={script.config.log?.on_error_only || false}
                  onChange={e => updateField('config.log', { ...script.config.log, on_error_only: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.log.on_error_only')}</span>
              </label>
              {/* Governs RUN OUTPUT only and defaults OFF. Turning it on never edits the
                  script; the stored script always keeps its literal credential values. */}
              <div className="field-label-with-help">
                <label data-catalog-path="config.log.redact_run_evidence" className="checkbox-label">
                  <input type="checkbox" checked={Boolean(script.config.log?.redact_run_evidence)}
                    onChange={e => updateField('config.log', { ...script.config.log, redact_run_evidence: e.target.checked })} />
                  <span>{RUN_EVIDENCE_REDACTION_LABEL}</span>
                </label>
                {companionRail && (
                  <FieldHelpTip label="About run evidence redaction" title="Run evidence redaction">
                    {RUN_EVIDENCE_REDACTION_NOTE}
                  </FieldHelpTip>
                )}
              </div>
              {!companionRail && <p className="form-hint">{RUN_EVIDENCE_REDACTION_NOTE}</p>}
              <label data-catalog-path="config.log.extended_options" className="checkbox-label">
                <input type="checkbox" checked={script.config.log?.extended_options?.includes('parameter_substitution') || false}
                  onChange={e => updateField('config.log', {
                    ...script.config.log,
                    extended_options: e.target.checked
                      ? [...new Set([...(script.config.log?.extended_options || []), 'parameter_substitution'])]
                      : (script.config.log?.extended_options || []).filter(option => option !== 'parameter_substitution'),
                  })} />
                <span>Parameter substitution</span>
              </label>
              <label data-catalog-path="config.log.extended_options" className="checkbox-label">
                <input type="checkbox" checked={script.config.log?.extended_options?.includes('data_returned') || false}
                  onChange={e => updateField('config.log', {
                    ...script.config.log,
                    extended_options: e.target.checked
                      ? [...new Set([...(script.config.log?.extended_options || []), 'data_returned'])]
                      : (script.config.log?.extended_options || []).filter(option => option !== 'data_returned'),
                  })} />
                <span>Data returned by server</span>
              </label>
              <div className="field-label-with-help">
                <label data-catalog-path="config.log.extended_options" className="checkbox-label">
                  <input type="checkbox" checked={script.config.log?.extended_options?.includes('advanced_trace') || false}
                    onChange={e => updateField('config.log', {
                      ...script.config.log,
                      extended_options: e.target.checked
                        ? [...new Set([...(script.config.log?.extended_options || []), 'advanced_trace'])]
                        : (script.config.log?.extended_options || []).filter(option => option !== 'advanced_trace'),
                    })} />
                  <span>Advanced trace</span>
                </label>
                <FieldHelpTip label="About advanced trace" title="Advanced trace">
                  Captures DNS/connect/TLS/TTFB timings, socket reuse, TLS cipher/ALPN, compression ratios, and cookie counts when extended logging is active.
                </FieldHelpTip>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
