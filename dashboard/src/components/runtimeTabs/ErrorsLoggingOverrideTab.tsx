import { type ReactNode } from 'react'

import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../../types'
import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import type { RedactionRule } from '../../types/runtimeSettings'
import RedactionRulesOverrideEditor from './RedactionRulesOverrideEditor'
import { inheritLabel, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { MessageDetailFields } from '../MessageDetailFields'
import PropertyAnalyticsFields from '../PropertyAnalyticsFields'
import { RUN_EVIDENCE_REDACTION_LABEL, RUN_EVIDENCE_REDACTION_NOTE } from '../runEvidenceRedactionCopy'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import {
  LOG_LEVEL_OPTIONS,
  LOG_MAX_RESPONSE_BYTES,
  RETRY_BACKOFF_OPTIONS,
  RETRY_ON_OPTIONS,
} from '../runtime-settings/scenarioOverrideOptions'

/** The HTTP/3 protocol-mix thresholds; Inherit names the catalog default. */
const PROTOCOL_MIX_FIELDS = [
  { key: 'max_fallback_ratio', step: '0.01', max: 1, integer: false },
  { key: 'max_quic_failure_ratio', step: '0.01', max: 1, integer: false },
  { key: 'min_samples', step: '1', max: 1000000, integer: true },
] as const

type ErrorHandlingSettings = NonNullable<RuntimeSettingsOverride['error_handling']>
type LogSettings = NonNullable<RuntimeSettingsOverride['log']>
type ResultsSettings = NonNullable<ScenarioRuntimeSettingsDraft['results']>

export interface ErrorsLoggingOverrideTabProps {
  /** This layer's row. */
  draft: ScenarioRuntimeSettingsDraft
  /** The results block the layers below supply. */
  inheritedResults?: ResultsSettings
  /** Message detail capture applies to the group's protocols. */
  showMessageDetail: boolean
  showPropertyAnalytics: boolean
  /** The HTTP/3 protocol-mix thresholds apply to the group's protocols (HTTP family, SOAP, Java HTTP). */
  showProtocolMix?: boolean
  /**
   * This layer's redaction rules and how many the layers below supply; unset
   * hides the editor (a host that cannot save them).
   */
  redactionRules?: { own: readonly RedactionRule[] | undefined; inheritedCount: number }
  /** The error_handling and log sections the layers below supply, and the ones this layer runs with. */
  inheritedError: ErrorHandlingSettings
  effectiveError: ErrorHandlingSettings
  inheritedLog: LogSettings
  effectiveLog: LogSettings
  /** A scenario or script continue_on_error; inside a scenario it is on unless a layer disables it. */
  explicitInheritedContinueOnError?: boolean
  overridden: (path: string) => boolean
  overrideValue: (path: string) => unknown
  boolOverride: (path: string) => boolean | undefined
  triInherited: (path: string, inheritedValue: boolean, sectionValue: boolean) => boolean
  /** Lists the changed leaves of a section edit on this layer (an undefined leaf inherits). */
  editSection: (section: string, next: object) => void
  /** Sets one path on this layer. */
  setPath: (path: string, value: unknown) => void
  resetPaths: (...paths: string[]) => void
  /** Wraps a control with its provenance badge and reset action. */
  renderField: (path: string, label: string, control: ReactNode, wide?: boolean) => ReactNode
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/**
 * Errors, logging and diagnostics overrides for a group (or scenario default):
 * continue on error, retries, the VUser log level and extended log options,
 * run evidence redaction, message detail and property analytics capture.
 */
export default function ErrorsLoggingOverrideTab({
  draft,
  inheritedResults,
  showMessageDetail,
  showPropertyAnalytics,
  showProtocolMix = false,
  redactionRules,
  inheritedError,
  effectiveError,
  inheritedLog,
  effectiveLog,
  explicitInheritedContinueOnError,
  overridden,
  overrideValue,
  boolOverride,
  triInherited,
  editSection,
  setPath,
  resetPaths,
  renderField,
  children,
}: ErrorsLoggingOverrideTabProps) {
  const patchLog = (next: Partial<LogSettings>) => editSection('log', next)
  const patchErrorHandling = (next: Partial<ErrorHandlingSettings>) => editSection('error_handling', next)
  const toggleLogOption = (option: string, on: boolean) => {
    const current = effectiveLog.extended_options ?? []
    const nextOptions = on ? Array.from(new Set([...current, option])) : current.filter(o => o !== option)
    patchLog({ extended_options: nextOptions })
  }
  // retry_on is one override leaf: a toggle writes the whole effective list. An
  // empty list is no filter (the engine retries every failed step), so the last
  // ticked condition cannot be unticked on its own: the user picks
  // 'Any error (no filter)' explicitly, or sets Max retries to 0 to stop retrying.
  const effectiveRetryOn = (effectiveError.retry_on ?? []).map(condition => condition.trim().toLowerCase())
  const retryOnAnyError = effectiveRetryOn.length === 0
  const writeRetryOn = (next: string[]) => {
    if (next.length === 0 && !(inheritedError.retry_on?.length)) resetPaths('error_handling.retry_on')
    else setPath('error_handling.retry_on', next)
  }
  const toggleRetryOn = (condition: string, on: boolean) => {
    const next = on ? Array.from(new Set([...effectiveRetryOn, condition])) : effectiveRetryOn.filter(item => item !== condition)
    if (next.length === 0) return
    writeRetryOn(next)
  }

  return (
    <>
      {showMessageDetail && <MessageDetailFields value={draft.results?.message_detail ?? inheritedResults?.message_detail} onChange={value => (value === undefined ? resetPaths('results.message_detail') : setPath('results.message_detail', value))} />}
      {showPropertyAnalytics && <PropertyAnalyticsFields value={draft.results?.property_analytics ?? inheritedResults?.property_analytics} onChange={value => (value === undefined ? resetPaths('results.property_analytics') : setPath('results.property_analytics', value))} />}
      {showProtocolMix && (
        <div className="scenario-browser-grid" data-testid="scenario-protocol-mix-overrides">
          {PROTOCOL_MIX_FIELDS.map(spec => {
            const path = `results.protocol_mix.${spec.key}`
            const label = catalogLabel(path)
            const inherited = inheritedResults?.protocol_mix?.[spec.key]
            return renderField(path, label, (
              <label>
                <span>{label}</span>
                <input
                  className="settings-input"
                  type="number"
                  min={0}
                  max={spec.max}
                  step={spec.step}
                  aria-label={label}
                  value={overridden(path) ? String(overrideValue(path) ?? '') : ''}
                  placeholder={inh(inherited, `Inherit (${String(runtimeConfigField(`config.${path}`)?.default ?? 'not set')})`)}
                  onChange={event => {
                    const raw = event.target.value.trim()
                    if (raw === '') {
                      resetPaths(path)
                      return
                    }
                    const parsed = Number(raw)
                    if (!Number.isFinite(parsed)) return
                    setPath(path, Math.min(spec.max, Math.max(0, spec.integer ? Math.trunc(parsed) : parsed)))
                  }}
                />
              </label>
            ))
          })}
        </div>
      )}
      <div className="scenario-browser-grid">
        {renderField('error_handling.continue_on_error', catalogLabel('error_handling.continue_on_error'), (
          <TriStateOverrideSelect
            label={catalogLabel('error_handling.continue_on_error')}
            value={boolOverride('error_handling.continue_on_error')}
            // Inside a scenario continue-on-error is on unless a layer disables it.
            inheritedValue={triInherited('error_handling.continue_on_error', explicitInheritedContinueOnError ?? true, effectiveError.continue_on_error ?? true)}
            onChange={next => (next === undefined ? resetPaths('error_handling.continue_on_error') : patchErrorHandling({ continue_on_error: next }))}
          />
        ))}
        {renderField('error_handling.fail_transaction_on_error_message', catalogLabel('error_handling.fail_transaction_on_error_message'), (
          <TriStateOverrideSelect
            label={catalogLabel('error_handling.fail_transaction_on_error_message')}
            value={boolOverride('error_handling.fail_transaction_on_error_message')}
            inheritedValue={triInherited('error_handling.fail_transaction_on_error_message', Boolean(inheritedError.fail_transaction_on_error_message), Boolean(effectiveError.fail_transaction_on_error_message))}
            onChange={next => patchErrorHandling({ fail_transaction_on_error_message: next })}
          />
        ))}
      </div>
      <div className="scenario-option-grid">
        <label className={`scenario-option-card ${effectiveError.snapshot_on_error ? 'selected' : ''}`}>
          <input type="checkbox" checked={effectiveError.snapshot_on_error ?? false} onChange={event => patchErrorHandling({ snapshot_on_error: event.target.checked })} />
          <div><strong>Snapshot on error</strong><span>Capture diagnostics when a step fails.</span></div>
        </label>
      </div>
      <div className="scenario-browser-grid">
        {renderField('log.level', catalogLabel('log.level'), (
          <label>
            <span>{catalogLabel('log.level')}</span>
            <select className="settings-input" value={draft.log?.level ?? draft.log_level ?? ''} onChange={event => patchLog({ level: event.target.value || undefined })}>
              <option value="">{inheritLabel(inheritedLog.level, LOG_LEVEL_OPTIONS)}</option>
              {LOG_LEVEL_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {renderField('error_handling.max_retries', catalogLabel('error_handling.max_retries'), (
          <label>
            <span>{catalogLabel('error_handling.max_retries')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              value={draft.max_retries ?? ''}
              onChange={event => patchErrorHandling({ max_retries: event.target.value === '' ? undefined : Number(event.target.value) })}
              placeholder={inh(inheritedError.max_retries, 'Inherit (0)')}
            />
          </label>
        ))}
        {renderField('error_handling.retry_delay_ms', catalogLabel('error_handling.retry_delay_ms'), (
          <label>
            <span>{catalogLabel('error_handling.retry_delay_ms')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              value={draft.retry_delay_ms ?? ''}
              onChange={event => patchErrorHandling({ retry_delay_ms: event.target.value === '' ? undefined : Number(event.target.value) })}
              placeholder={inh(inheritedError.retry_delay_ms)}
            />
          </label>
        ))}
        {renderField('error_handling.retry_backoff', catalogLabel('error_handling.retry_backoff'), (
          <label>
            <span>{catalogLabel('error_handling.retry_backoff')}</span>
            <select
              className="settings-input"
              value={draft.retry_backoff || ''}
              onChange={event => patchErrorHandling({ retry_backoff: event.target.value || undefined })}
            >
              <option value="">{inheritLabel(inheritedError.retry_backoff, RETRY_BACKOFF_OPTIONS)}</option>
              {RETRY_BACKOFF_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {renderField('error_handling.honor_retry_after', catalogLabel('error_handling.honor_retry_after'), (
          <TriStateOverrideSelect
            label={catalogLabel('error_handling.honor_retry_after')}
            value={boolOverride('error_handling.honor_retry_after')}
            inheritedValue={triInherited('error_handling.honor_retry_after', Boolean(inheritedError.honor_retry_after), Boolean(effectiveError.honor_retry_after))}
            onChange={next => patchErrorHandling({ honor_retry_after: next })}
          />
        ))}
        {renderField('error_handling.retry_after_max_ms', catalogLabel('error_handling.retry_after_max_ms'), (
          <label>
            <span>{catalogLabel('error_handling.retry_after_max_ms')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              value={overridden('error_handling.retry_after_max_ms') ? String(overrideValue('error_handling.retry_after_max_ms') ?? '') : ''}
              onChange={event => patchErrorHandling({ retry_after_max_ms: event.target.value === '' ? undefined : Math.max(0, Number(event.target.value) || 0) })}
              placeholder={inh(inheritedError.retry_after_max_ms)}
            />
          </label>
        ))}
        {renderField('error_handling.retry_on', catalogLabel('error_handling.retry_on'), (
          <fieldset className="runtime-override-checkbox-row" aria-label={catalogLabel('error_handling.retry_on')}>
            <legend>{catalogLabel('error_handling.retry_on')}</legend>
            <label>
              <input
                type="checkbox"
                aria-label="Any error (no filter)"
                checked={retryOnAnyError}
                // Leaving 'Any error' means ticking a specific condition.
                disabled={retryOnAnyError}
                onChange={event => { if (event.target.checked) writeRetryOn([]) }}
              />
              <span>Any error (no filter)</span>
            </label>
            {RETRY_ON_OPTIONS.map(option => {
              const checked = effectiveRetryOn.includes(option.value)
              const onlyCondition = checked && effectiveRetryOn.length === 1
              return (
                <label key={option.value}>
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={onlyCondition}
                    title={onlyCondition ? 'Choose Any error (no filter) to retry on every error' : undefined}
                    onChange={event => toggleRetryOn(option.value, event.target.checked)}
                  />
                  <span>{option.label}</span>
                </label>
              )
            })}
            <p className="form-hint" data-testid="retry-on-hint">
              No ticked condition means no filter: every failed step is retried, including 4xx and assertion failures. To stop retries, set Max retries to 0.
            </p>
          </fieldset>
        ), true)}
        {renderField('log.max_response_bytes', catalogLabel('log.max_response_bytes'), (
          <label>
            <span>{catalogLabel('log.max_response_bytes')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              max={LOG_MAX_RESPONSE_BYTES}
              value={overridden('log.max_response_bytes') ? String(overrideValue('log.max_response_bytes') ?? '') : ''}
              onChange={event => patchLog({ max_response_bytes: event.target.value === '' ? undefined : Math.min(LOG_MAX_RESPONSE_BYTES, Math.max(0, Math.trunc(Number(event.target.value) || 0))) })}
              placeholder={inh(inheritedLog.max_response_bytes)}
            />
          </label>
        ))}
      </div>
      <div className="scenario-option-grid">
        <label><span>Error history buffer (bytes)</span><input type="number" min={0} max={1048576} value={effectiveLog.error_buffer_bytes ?? ''} placeholder="102400 by default" onChange={event => patchLog({ error_buffer_bytes: event.target.value === '' ? undefined : Number(event.target.value) })} /></label>
        <label className={`scenario-option-card ${effectiveLog.on_error_only ? 'selected' : ''}`}>
          <input type="checkbox" checked={Boolean(effectiveLog.on_error_only)} onChange={event => patchLog({ on_error_only: event.target.checked })} />
          <div><strong>Extended logging on error only</strong><span>Use extended logging only when a step fails.</span></div>
        </label>
        {/* Defaults OFF: an absent value reads as unchecked. Governs run output only — the script keeps
            its literal credential values either way. */}
        <label className={`scenario-option-card ${effectiveLog.redact_run_evidence ? 'selected' : ''}`}>
          <input type="checkbox" checked={Boolean(effectiveLog.redact_run_evidence)} onChange={event => patchLog({ redact_run_evidence: event.target.checked })} />
          <div><strong>{RUN_EVIDENCE_REDACTION_LABEL}</strong><span>{RUN_EVIDENCE_REDACTION_NOTE}</span></div>
        </label>
        <label className={`scenario-option-card ${effectiveLog.extended_options?.includes('parameter_substitution') ? 'selected' : ''}`}>
          <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes('parameter_substitution'))} onChange={event => toggleLogOption('parameter_substitution', event.target.checked)} />
          <div><strong>Parameter substitution</strong><span>Log each parameter substitution.</span></div>
        </label>
        <label className={`scenario-option-card ${effectiveLog.extended_options?.includes('data_returned') ? 'selected' : ''}`}>
          <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes('data_returned'))} onChange={event => toggleLogOption('data_returned', event.target.checked)} />
          <div><strong>Data returned</strong><span>Log the data returned by the server.</span></div>
        </label>
        <label className={`scenario-option-card ${effectiveLog.extended_options?.includes('advanced_trace') ? 'selected' : ''}`}>
          <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes('advanced_trace'))} onChange={event => toggleLogOption('advanced_trace', event.target.checked)} />
          <div><strong>Advanced trace</strong><span>Capture DNS/connect/TLS/TTFB timings, socket reuse, TLS cipher/ALPN, compression ratios, and cookie counts.</span></div>
        </label>
      </div>
      {redactionRules && renderField('redaction_rules', catalogLabel('redaction_rules'), (
        <RedactionRulesOverrideEditor
          rules={redactionRules.own}
          inheritedCount={redactionRules.inheritedCount}
          onChange={next => (next === undefined ? resetPaths('redaction_rules') : setPath('redaction_rules', next))}
        />
      ), true)}
      {children}
    </>
  )
}
