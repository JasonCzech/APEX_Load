import { useId, type ReactNode } from 'react'
import { RuntimeSectionHeading } from './RuntimeHeadingContext'

import { type RuntimeSettingsOverride, type ScenarioRuntimeSettingsDraft } from '../../types'
import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import { inheritLabel, inheritedPlaceholder as inh, parseIntegerInput } from '../runtimeFieldParsers'
import { MessageDetailFields } from '../MessageDetailFields'
import PropertyAnalyticsFields from '../PropertyAnalyticsFields'
import { RUN_EVIDENCE_REDACTION_LABEL, RUN_EVIDENCE_REDACTION_NOTE } from '../runEvidenceRedactionCopy'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { useRuntimeCompanionRail } from '../runtime-settings/RuntimeCompanionRailContext'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { runtimeFieldEffectiveDefault } from '../runtime-settings/runtimeEffectiveDefaults'
import {
  LOG_LEVEL_OPTIONS,
  LOG_MAX_RESPONSE_BYTES,
  RETRY_BACKOFF_OPTIONS,
  RETRY_ON_OPTIONS,
} from '../runtime-settings/scenarioOverrideOptions'
import { DurationHint, RuntimeUnitHint } from '../MillisecondsInput'

/** log.error_buffer_bytes: its validator's bound, and the ring buffer 0 (unset) uses. */
const LOG_ERROR_BUFFER_MAX_BYTES = 1048576
const LOG_ERROR_BUFFER_DEFAULT_BYTES = 102400

/** The extended log options (one list leaf, log.extended_options). */
const EXTENDED_LOG_TOGGLES: ReadonlyArray<{ value: string; label: string; hint: string }> = [
  { value: 'parameter_substitution', label: 'Parameter substitution', hint: 'Log each parameter substitution.' },
  { value: 'data_returned', label: 'Data returned', hint: 'Log the data returned by the server.' },
  { value: 'advanced_trace', label: 'Advanced trace', hint: 'Capture DNS/connect/TLS/TTFB timings, socket reuse, TLS cipher/ALPN, compression ratios, and cookie counts.' },
]

/** Continue on error is on unless a layer disables it; on a mount with no single script, a script may. */
const CONTINUE_ON_ERROR_SCRIPT_INHERIT_LABEL = 'Inherit (on unless a script disables it)'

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
  const companionRail = useRuntimeCompanionRail()
  const loggingHeadingId = useId()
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

  // An on/off setting: Inherit, or this layer's Enabled / Disabled, with its badge and reset.
  const boolField = (path: string, hint: string, inheritedValue: boolean, effectiveValue: boolean, write: (next: boolean) => void, label = catalogLabel(path)) => renderField(path, label, (
    <TriStateOverrideSelect
      label={label}
      hint={companionRail ? undefined : hint}
      value={boolOverride(path)}
      inheritedValue={triInherited(path, inheritedValue, effectiveValue)}
      onChange={next => (next === undefined ? resetPaths(path) : write(next))}
    />
  ))

  return (
    <>
      {showMessageDetail && renderField('results.message_detail', catalogLabel('results.message_detail'), <MessageDetailFields value={draft.results?.message_detail ?? inheritedResults?.message_detail} onChange={value => (value === undefined ? resetPaths('results.message_detail') : setPath('results.message_detail', value))} />, true)}
      {showPropertyAnalytics && renderField('results.property_analytics', catalogLabel('results.property_analytics'), <PropertyAnalyticsFields value={draft.results?.property_analytics ?? inheritedResults?.property_analytics} onChange={value => (value === undefined ? resetPaths('results.property_analytics') : setPath('results.property_analytics', value))} />, true)}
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
            scriptValueInheritLabel={CONTINUE_ON_ERROR_SCRIPT_INHERIT_LABEL}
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
        {boolField('error_handling.snapshot_on_error', 'Capture diagnostics when a step fails.', Boolean(inheritedError.snapshot_on_error), Boolean(effectiveError.snapshot_on_error), next => patchErrorHandling({ snapshot_on_error: next }))}
        {renderField('error_handling.max_retries', catalogLabel('error_handling.max_retries'), (
          <label>
            <span>{catalogLabel('error_handling.max_retries')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              value={draft.max_retries ?? ''}
              onChange={event => patchErrorHandling({ max_retries: parseIntegerInput(event.target.value) })}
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
              onChange={event => patchErrorHandling({ retry_delay_ms: parseIntegerInput(event.target.value) })}
              placeholder={inh(inheritedError.retry_delay_ms)}
            />
            <DurationHint valueMs={draft.retry_delay_ms} />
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
              placeholder={inh(inheritedError.retry_after_max_ms, inheritLabel(runtimeFieldEffectiveDefault('error_handling.retry_after_max_ms')))}
            />
            <DurationHint valueMs={overridden('error_handling.retry_after_max_ms') ? Number(overrideValue('error_handling.retry_after_max_ms')) : undefined} />
          </label>
        ))}
        {renderField('error_handling.retry_on', catalogLabel('error_handling.retry_on'), (
          <fieldset className="runtime-override-checkbox-row" aria-label={catalogLabel('error_handling.retry_on')}>
            <legend>{catalogLabel('error_handling.retry_on')}</legend>
            <div className="runtime-override-checkbox-pills">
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
            </div>
            {!companionRail && (
              <p className="form-hint" data-testid="retry-on-hint">
                No ticked condition means no filter: every failed step is retried, including 4xx and assertion failures. To stop retries, set Max retries to 0.
              </p>
            )}
          </fieldset>
        ), true)}
      </div>
      <section aria-labelledby={loggingHeadingId} data-testid="error-handling-logging">
        <RuntimeSectionHeading id={loggingHeadingId}>Logging</RuntimeSectionHeading>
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
                placeholder={inh(inheritedLog.max_response_bytes, inheritLabel(runtimeFieldEffectiveDefault('log.max_response_bytes')))}
              />
              <RuntimeUnitHint path="log.max_response_bytes" value={overridden('log.max_response_bytes') ? overrideValue('log.max_response_bytes') : undefined} />
            </label>
          ))}
          {renderField('log.error_buffer_bytes', catalogLabel('log.error_buffer_bytes'), (
            <label>
              <span>{catalogLabel('log.error_buffer_bytes')}</span>
              {/* This layer's own value; the inherited one is the placeholder, so
                  erasing it inherits again instead of refilling the field. */}
              <input
                className="settings-input"
                type="number"
                min={0}
                max={LOG_ERROR_BUFFER_MAX_BYTES}
                value={overridden('log.error_buffer_bytes') ? String(overrideValue('log.error_buffer_bytes') ?? '') : ''}
                onChange={event => patchLog({ error_buffer_bytes: parseIntegerInput(event.target.value, 0, LOG_ERROR_BUFFER_MAX_BYTES) })}
                placeholder={inh(inheritedLog.error_buffer_bytes, `Inherit (${LOG_ERROR_BUFFER_DEFAULT_BYTES})`)}
              />
              <RuntimeUnitHint path="log.error_buffer_bytes" value={overridden('log.error_buffer_bytes') ? overrideValue('log.error_buffer_bytes') : undefined} />
            </label>
          ))}
          {boolField('log.on_error_only', 'Use extended logging only when a step fails.', Boolean(inheritedLog.on_error_only), Boolean(effectiveLog.on_error_only), next => patchLog({ on_error_only: next }))}
          {/* Defaults off. Governs run output only: the script keeps its literal
              credential values either way. */}
          {boolField('log.redact_run_evidence', RUN_EVIDENCE_REDACTION_NOTE, Boolean(inheritedLog.redact_run_evidence), Boolean(effectiveLog.redact_run_evidence), next => patchLog({ redact_run_evidence: next }), RUN_EVIDENCE_REDACTION_LABEL)}
          {/* The three options are one list leaf: a toggle writes the whole effective list. */}
          {renderField('log.extended_options', catalogLabel('log.extended_options'), (
            <fieldset className="runtime-override-checkbox-row" aria-label={catalogLabel('log.extended_options')}>
              <legend>{catalogLabel('log.extended_options')}</legend>
              <div className="runtime-override-checkbox-pills">
                {EXTENDED_LOG_TOGGLES.map(option => (
                  <label key={option.value} title={option.hint}>
                    <input type="checkbox" checked={Boolean(effectiveLog.extended_options?.includes(option.value))} onChange={event => toggleLogOption(option.value, event.target.checked)} />
                    <span>{option.label}</span>
                  </label>
                ))}
              </div>
              {!companionRail && <p className="form-hint">{EXTENDED_LOG_TOGGLES.map(option => `${option.label}: ${option.hint}`).join(' ')}</p>}
            </fieldset>
          ), true)}
        </div>
      </section>
      {children}
    </>
  )
}
