import { useMemo } from 'react'
import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import './runtimeRateStages.css'
import type { QuotaPacingConfig, ScriptConfig } from '../types/scripts'
import { DraftTextInput } from './RuntimeDraftTextInput'
import { RuntimeCountLimit } from './RuntimeCountLimit'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import MillisecondsInput from './MillisecondsInput'
import { formatPacingTiming } from './runtimeTiming'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { ARRIVAL_BURSTINESS_HELP, PACING_TYPE_OPTIONS, WORKLOAD_MODEL_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { RATE_STAGE_COLUMNS, canonicalPacingType, canonicalWorkloadModel, isOpenWorkloadModel } from './runtimeWorkspaceModel'
import {
  formatRunBlockActions,
  getRuntimeProtocolCapabilities,
  parseArrivalSeed,
  rebuildRunBlockChildren,
  runBlockActionsWeightsSurviveParsing,
  scriptHasLLMActions,
} from './scriptEditorRuntimeSettingsModel'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'

// The DSL pacing type carries every field this editor sets (arrival process, rate stages, quota).
type ExtendedPacingConfig = NonNullable<ScriptConfig['pacing']>

/**
 * The Author view's Run logic & pacing sections: iteration pacing (delay,
 * interval, TPS, the open-workload arrival settings and the LLM request quota)
 * and run logic (count limits, workload model, auto transactions, blocks).
 */
export function PacingRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const companionRail = useRuntimeCompanionRail()
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const pacingConfig = script.config.pacing as ExtendedPacingConfig | undefined
  const updatePacingConfig = (patch: Partial<ExtendedPacingConfig>) => {
    updateField('config.pacing', {
      ...(pacingConfig || {}),
      ...patch,
    })
  }
  // The engine builds the quota pacer whenever config.pacing.quota is set,
  // independent of pacing.type, and it throttles only LLM actions.
  // Settings edits keep the step lists, so the walk reruns only when the steps change.
  const { init: initSteps, actions: actionSteps, teardown: teardownSteps } = script
  const scriptUsesLLMActions = useMemo(() => scriptHasLLMActions({ init: initSteps, actions: actionSteps, teardown: teardownSteps }), [initSteps, actionSteps, teardownSteps])
  // dsl.CanonicalPacingType: a stored "TPS" or " tps " is TPS pacing at runtime.
  const pacingType = canonicalPacingType(pacingConfig?.type)
  const showQuotaEditor = scriptUsesLLMActions || pacingConfig?.quota !== undefined || pacingType === 'quota'
  // Arrival process, burstiness, seed and rate stages are read only by the
  // open-workload scheduler; closed TPS pacing uses a constant token bucket.
  const pacingIsOpenWorkload = isOpenWorkloadModel(script.config)
  // The engine and validation trim and lowercase the arrival process: a stored
  // "Gamma" runs gamma arrivals.
  const arrivalProcess = (pacingConfig?.arrival_process ?? '').trim().toLowerCase()
  const closedWorkloadHasOpenArrivalSettings = Boolean(
    pacingConfig?.arrival_process || pacingConfig?.burstiness !== undefined || pacingConfig?.seed !== undefined || pacingConfig?.rate_stages?.length,
  )
  const updatePacingQuota = (patch: Partial<QuotaPacingConfig>) => {
    updatePacingConfig({
      quota: {
        ...(pacingConfig?.quota || {}),
        ...patch,
      },
    })
  }
  return (
    <div className={`settings-section ${runtimeSectionIsActive('pacing') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('pacing')} onClick={() => selectRuntimeSettingsSection('pacing')}>
        <RuntimeSectionIcon section="pacing" />
        <span className="section-label">Iteration pacing</span>
        <span className="section-summary">{formatPacingTiming(script.config.pacing) || 'None'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('pacing') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('pacing') && (
        <div className="section-body">
          {!companionRail && (
            <p>TPS controls the group iteration rate: open mode schedules arrivals, and closed mode shares a limiter across VUsers. It is not the number of HTTP requests per second. Scenario distribution determines each generator&apos;s share.</p>
          )}
          {pacingIsOpenWorkload && <p>Open workloads require TPS pacing. Change the workload model in Run logic to choose a delay or interval mode.</p>}
          <div className="form-grid">
            <label className="full-width" data-catalog-path="config.pacing.type">
              <span>{runtimeConfigFieldDisplayLabel('config.pacing.type')}</span>
              <select disabled={pacingIsOpenWorkload} value={pacingType}
                onChange={e => updateField('config.pacing', { ...script.config.pacing, type: e.target.value })}>
                {/* Quota only paces nothing but the LLM request quota: offered where that quota applies. */}
                {PACING_TYPE_OPTIONS.filter(option => option.value !== 'quota' || showQuotaEditor).map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            {pacingType === 'quota' && (
              <p className="full-width" role="note" data-testid="pacing-quota-mode-notice">
                The quota mode does not pace iterations. The LLM request quota below applies in every pacing mode, so choose the iteration pacing you want here.
              </p>
            )}
            {pacingType === 'fixed_delay' && (
              <label data-catalog-path="config.pacing.delay_ms"><span>{runtimeConfigFieldDisplayLabel('config.pacing.delay_ms')}</span>
                <MillisecondsInput valueMs={script.config.pacing?.delay_ms}
                  onChangeMs={value => updateField('config.pacing', { ...script.config.pacing, delay_ms: value ?? 0 })} />
              </label>
            )}
            {pacingType === 'random_delay' && (
              <>
                <label data-catalog-path="config.pacing.min_delay_ms"><span>{runtimeConfigFieldDisplayLabel('config.pacing.min_delay_ms')}</span>
                  <MillisecondsInput valueMs={script.config.pacing?.min_delay_ms}
                    onChangeMs={value => updateField('config.pacing', { ...script.config.pacing, min_delay_ms: value ?? 0 })} />
                </label>
                <label data-catalog-path="config.pacing.max_delay_ms"><span>{runtimeConfigFieldDisplayLabel('config.pacing.max_delay_ms')}</span>
                  <MillisecondsInput valueMs={script.config.pacing?.max_delay_ms}
                    onChangeMs={value => updateField('config.pacing', { ...script.config.pacing, max_delay_ms: value ?? 0 })} />
                </label>
              </>
            )}
            {pacingType === 'fixed_interval' && (
              <label data-catalog-path="config.pacing.interval_ms"><span>{runtimeConfigFieldDisplayLabel('config.pacing.interval_ms')}</span>
                <MillisecondsInput valueMs={script.config.pacing?.interval_ms}
                  onChangeMs={value => updateField('config.pacing', { ...script.config.pacing, interval_ms: value ?? 0 })} />
              </label>
            )}
            {pacingType === 'random_interval' && (
              <>
                <label data-catalog-path="config.pacing.min_interval_ms"><span>{runtimeConfigFieldDisplayLabel('config.pacing.min_interval_ms')}</span>
                  <MillisecondsInput valueMs={script.config.pacing?.min_interval_ms}
                    onChangeMs={value => updateField('config.pacing', { ...script.config.pacing, min_interval_ms: value ?? 0 })} />
                </label>
                <label data-catalog-path="config.pacing.max_interval_ms"><span>{runtimeConfigFieldDisplayLabel('config.pacing.max_interval_ms')}</span>
                  <MillisecondsInput valueMs={script.config.pacing?.max_interval_ms}
                    onChangeMs={value => updateField('config.pacing', { ...script.config.pacing, max_interval_ms: value ?? 0 })} />
                </label>
              </>
            )}
            {/* Validation checks leftover arrival settings for every pacing
                mode, so the clear action shows whatever the closed workload's
                pacing mode is, not only for TPS. */}
            {!pacingIsOpenWorkload && closedWorkloadHasOpenArrivalSettings && (
              <p className="full-width" role="note" data-testid="pacing-open-only-settings-notice">
                Arrival process, burstiness, arrival seed and rate stages apply only to open workloads. {pacingType === 'tps'
                  ? 'This closed workload paces at a constant Target TPS and ignores them.'
                  : 'This closed workload ignores them, but invalid leftover values still fail validation.'}{' '}
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={() => updatePacingConfig({
                    arrival_process: undefined,
                    burstiness: undefined,
                    seed: undefined,
                    rate_stages: undefined,
                  })}
                >
                  Clear open-workload settings
                </button>
              </p>
            )}
            {pacingType === 'tps' && (
              <>
                <label data-catalog-path="config.pacing.tps"><span>{runtimeConfigFieldDisplayLabel('config.pacing.tps')}</span>
                  <input type="number" min="0" step="0.1" value={script.config.pacing?.tps ?? ''}
                    onChange={e => updateField('config.pacing', { ...script.config.pacing, tps: Number(e.target.value) })} />
                </label>
                {!pacingIsOpenWorkload && !closedWorkloadHasOpenArrivalSettings && (
                  <p className="full-width" data-testid="pacing-open-only-settings-hint">
                    Arrival process, arrival seed and rate stages are available when Run logic uses the open arrival-rate workload model.
                  </p>
                )}
                {pacingIsOpenWorkload && <>
                <label data-catalog-path="config.pacing.arrival_process">
                  <span>Arrival process</span>
                  <select
                    aria-label="Arrival process"
                    value={arrivalProcess}
                    onChange={e => {
                      const nextProcess = e.target.value || undefined
                      // Gamma arrivals fail validation without a burstiness above 0.
                      const needsBurstiness = nextProcess === 'gamma' && !((pacingConfig?.burstiness ?? 0) > 0)
                      updatePacingConfig({
                        arrival_process: nextProcess,
                        ...(needsBurstiness ? { burstiness: 1 } : {}),
                      })
                    }}
                  >
                    <option value="">Default (uniform)</option>
                    <option value="uniform">Uniform</option>
                    <option value="poisson">Poisson</option>
                    <option value="gamma">Gamma</option>
                  </select>
                </label>
                {arrivalProcess === 'gamma' && (
                  <label data-catalog-path="config.pacing.burstiness">
                    <span>Burstiness</span>
                    <input
                      type="number"
                      min="0.1"
                      max="1000"
                      step="0.1"
                      aria-label="Arrival burstiness"
                      value={pacingConfig?.burstiness ?? ''}
                      placeholder="Required: above 0, up to 1000"
                      onChange={e => {
                        const parsed = Number(e.target.value)
                        updatePacingConfig({
                          burstiness: e.target.value === '' || !Number.isFinite(parsed) ? undefined : parsed,
                        })
                      }}
                    />
                    <small>{ARRIVAL_BURSTINESS_HELP}</small>
                  </label>
                )}
                <label data-catalog-path="config.pacing.seed">
                  <span>Arrival seed</span>
                  <input
                    type="number"
                    step="1"
                    aria-label="Arrival seed"
                    value={pacingConfig?.seed ?? ''}
                    placeholder="Empty = random each run"
                    onChange={e => {
                      // Any number, 0 included, fixes the arrival sequence; only
                      // an unset seed is random per run.
                      updatePacingConfig({ seed: parseArrivalSeed(e.target.value) })
                    }}
                  />
                  <small>Any value, including 0, repeats the same arrival sequence. Leave empty for random arrivals.</small>
                </label>
                <div className="settings-sub-group full-width" data-testid="pacing-rate-stages-editor" data-catalog-path="config.pacing.rate_stages">
                  <div className="sub-header">
                    <h5>Rate stages</h5>
                    <button
                      type="button"
                      className="btn btn-sm btn-secondary"
                      onClick={() => updatePacingConfig({
                        rate_stages: [
                          ...(pacingConfig?.rate_stages || []),
                          { duration_seconds: 30, target_tps: pacingConfig?.tps ?? 10 },
                        ],
                      })}
                    >
                      Add rate stage
                    </button>
                  </div>
                  {(pacingConfig?.rate_stages || []).length > 0 && (
                    <div className="runtime-rate-stage-row runtime-rate-stage-header" style={{ marginTop: 8 }} data-testid="pacing-rate-stage-columns">
                      {RATE_STAGE_COLUMNS.map(column => <span key={column}>{column}</span>)}
                    </div>
                  )}
                  {(pacingConfig?.rate_stages || []).map((stage, stageIdx) => (
                    <div key={`rate-stage-${stageIdx}`} className="runtime-rate-stage-row" style={{ marginTop: 8 }}>
                      <input
                        type="number"
                        min="1"
                        max="3600"
                        aria-label={`Rate stage ${stageIdx + 1} duration`}
                        value={stage.duration_seconds ?? ''}
                        placeholder="Duration (s)"
                        onChange={e => {
                          const nextStages = [...(pacingConfig?.rate_stages || [])]
                          nextStages[stageIdx] = {
                            ...stage,
                            duration_seconds:
                              e.target.value === ''
                                ? undefined
                                : Math.min(3600, Math.max(1, Number(e.target.value) || 1)),
                          }
                          updatePacingConfig({ rate_stages: nextStages })
                        }}
                      />
                      <input
                        type="number"
                        min="0"
                        step="0.1"
                        aria-label={`Rate stage ${stageIdx + 1} target TPS`}
                        value={stage.target_tps ?? ''}
                        placeholder="Target TPS"
                        onChange={e => {
                          const nextStages = [...(pacingConfig?.rate_stages || [])]
                          nextStages[stageIdx] = {
                            ...stage,
                            target_tps: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                          }
                          updatePacingConfig({ rate_stages: nextStages })
                        }}
                      />
                      <input
                        type="number"
                        min="0"
                        step="0.1"
                        aria-label={`Rate stage ${stageIdx + 1} end TPS`}
                        value={stage.end_tps ?? ''}
                        placeholder="End TPS (optional)"
                        onChange={e => {
                          const nextStages = [...(pacingConfig?.rate_stages || [])]
                          nextStages[stageIdx] = {
                            ...stage,
                            end_tps: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                          }
                          updatePacingConfig({ rate_stages: nextStages })
                        }}
                      />
                      <input
                        type="checkbox"
                        aria-label={`Rate stage ${stageIdx + 1} warm-up`}
                        checked={Boolean(stage.warmup)}
                        onChange={e => {
                          const nextStages = [...(pacingConfig?.rate_stages || [])]
                          const nextStage = { ...stage }
                          if (e.target.checked) nextStage.warmup = true
                          else delete nextStage.warmup
                          nextStages[stageIdx] = nextStage
                          updatePacingConfig({ rate_stages: nextStages })
                        }}
                      />
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost"
                        aria-label={`Remove rate stage ${stageIdx + 1}`}
                        onClick={() => {
                          const nextStages = (pacingConfig?.rate_stages || []).filter((_, idx) => idx !== stageIdx)
                          updatePacingConfig({ rate_stages: nextStages.length > 0 ? nextStages : undefined })
                        }}
                      >
                        Remove
                      </button>
                    </div>
                  ))}
                </div>
                </>}
              </>
            )}
            {showQuotaEditor && (
              <div className="settings-sub-group full-width" data-testid="pacing-quota-editor">
                <div className="sub-header">
                  <h5>LLM request quota</h5>
                  {pacingConfig?.quota !== undefined && (
                    <button type="button" className="btn btn-sm btn-ghost" onClick={() => updatePacingConfig({ quota: undefined })}>
                      Clear quota
                    </button>
                  )}
                </div>
                <p>Applies in every pacing mode, and only to LLM actions: llm_request steps and HTTP steps marked with params.llm, llm_dialect or stream_profile.</p>
                {!scriptUsesLLMActions && (
                  <p role="note" data-testid="pacing-quota-no-llm-notice">This script has no LLM actions, so the quota throttles nothing.</p>
                )}
                <div className="form-grid">
                <label data-catalog-path="config.pacing.quota.tpm">
                  <span>Tokens per minute (TPM)</span>
                  <input
                    type="number"
                    min="0"
                    aria-label="Quota TPM"
                    value={pacingConfig?.quota?.tpm ?? ''}
                    placeholder="60000"
                    onChange={e => updatePacingQuota({
                      tpm: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    })}
                  />
                </label>
                <label data-catalog-path="config.pacing.quota.rpm">
                  <span>Requests per minute (RPM)</span>
                  <input
                    type="number"
                    min="0"
                    aria-label="Quota RPM"
                    value={pacingConfig?.quota?.rpm ?? ''}
                    placeholder="600"
                    onChange={e => updatePacingQuota({
                      rpm: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    })}
                  />
                </label>
                <label data-catalog-path="config.pacing.quota.estimated_tokens_per_request">
                  <span>Estimated tokens per request</span>
                  <input
                    type="number"
                    min="0"
                    aria-label="Estimated tokens per request"
                    value={pacingConfig?.quota?.estimated_tokens_per_request ?? ''}
                    placeholder="256"
                    onChange={e => updatePacingQuota({
                      estimated_tokens_per_request: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    })}
                  />
                </label>
                <label data-catalog-path="config.pacing.quota.burst_tokens">
                  <span>Burst tokens</span>
                  <input
                    type="number"
                    min="0"
                    aria-label="Quota burst tokens"
                    value={pacingConfig?.quota?.burst_tokens ?? ''}
                    placeholder="2000"
                    onChange={e => updatePacingQuota({
                      burst_tokens: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    })}
                  />
                </label>
                <label data-catalog-path="config.pacing.quota.default_tokens">
                  <span>Default tokens</span>
                  <input
                    type="number"
                    min="0"
                    aria-label="Quota default tokens"
                    value={pacingConfig?.quota?.default_tokens ?? ''}
                    placeholder="128"
                    onChange={e => updatePacingQuota({
                      default_tokens: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                    })}
                  />
                </label>
                <label data-catalog-path="config.pacing.quota.headroom_ratio">
                  <span>Headroom ratio</span>
                  <input
                    type="number"
                    min="0"
                    max="1"
                    step="0.05"
                    aria-label="Quota headroom ratio"
                    value={pacingConfig?.quota?.headroom_ratio ?? ''}
                    placeholder="0.9"
                    onChange={e => updatePacingQuota({
                      headroom_ratio: e.target.value === '' ? undefined : Math.min(1, Math.max(0, Number(e.target.value) || 0)),
                    })}
                  />
                </label>
                <label data-catalog-path="config.pacing.quota.adaptive_aimd" className="checkbox-label full-width">
                  <input
                    type="checkbox"
                    aria-label="Adaptive AIMD throttling"
                    checked={Boolean(pacingConfig?.quota?.adaptive_aimd)}
                    onChange={e => updatePacingQuota({ adaptive_aimd: e.target.checked })}
                  />
                  <span>Adaptive AIMD throttling</span>
                </label>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

export function RunLogicRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const companionRail = useRuntimeCompanionRail()
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const { init: initSteps, actions: actionSteps, teardown: teardownSteps } = script
  const webSocketSteps = useMemo(() => scriptUsesWebSocketSteps({ init: initSteps, actions: actionSteps, teardown: teardownSteps }), [initSteps, actionSteps, teardownSteps])
  const isJavaVuserScript = getRuntimeProtocolCapabilities(script.protocol, { webSocketSteps }).javaVuser
  const pacingIsOpenWorkload = isOpenWorkloadModel(script.config)
  return (
    <div className={`settings-section ${runtimeSectionIsActive('runlogic') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('runlogic')} onClick={() => selectRuntimeSettingsSection('runlogic')}>
        <RuntimeSectionIcon section="runlogic" />
        <span className="section-label">Run logic</span>
        <span className="section-summary">
          {['iterations', 'global_iterations', 'max_transactions'].filter(field => Number(script.config.run_logic?.[field as keyof NonNullable<ScriptConfig['run_logic']>]) > 0).length} active count limits
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('runlogic') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('runlogic') && (
        <div className="section-body">
          <div className="form-grid">
            <RuntimeCountLimit label={runtimeConfigFieldDisplayLabel('config.run_logic.iterations')!} catalogPath="config.run_logic.iterations" value={script.config.run_logic?.iterations} onChange={value => updateField('config.run_logic', { ...script.config.run_logic, iterations: value })} help={pacingIsOpenWorkload ? 'Open workloads convert this to an arrival budget multiplied by the assigned worker count.' : 'Per VUser. Zero means no per-VUser iteration cap.'} />
            <RuntimeCountLimit label={runtimeConfigFieldDisplayLabel('config.run_logic.global_iterations')!} catalogPath="config.run_logic.global_iterations" value={script.config.run_logic?.global_iterations} onChange={value => updateField('config.run_logic', { ...script.config.run_logic, global_iterations: value })} help="Shared execution budget. Already admitted work can finish when the budget is reached." />
            <RuntimeCountLimit label={runtimeConfigFieldDisplayLabel('config.run_logic.max_transactions')!} catalogPath="config.run_logic.max_transactions" value={script.config.run_logic?.max_transactions} onChange={value => updateField('config.run_logic', { ...script.config.run_logic, max_transactions: value })} help="Counts explicit business transactions and enabled auto-transactions; this is not an HTTP request count." />
            <label data-catalog-path="config.run_logic.workload_model">
              <span>{runtimeConfigFieldDisplayLabel('config.run_logic.workload_model')}</span>
              <select value={canonicalWorkloadModel(script.config.run_logic?.workload_model)}
                onChange={e => updateField('config', { ...script.config, run_logic: { ...script.config.run_logic, workload_model: e.target.value }, ...(e.target.value === 'open' ? { pacing: { ...script.config.pacing, type: 'tps', tps: Number.isFinite(script.config.pacing?.tps) && (script.config.pacing?.tps ?? 0) > 0 ? script.config.pacing!.tps : 1 } } : {}) })}>
                {WORKLOAD_MODEL_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            {pacingIsOpenWorkload && <>
              <label data-catalog-path="config.pacing.tps">
                <span>{runtimeConfigFieldDisplayLabel('config.pacing.tps')}</span>
                <input aria-label={runtimeConfigFieldDisplayLabel('config.pacing.tps')} type="number" min="0" step="any" value={script.config.pacing?.tps ?? ''} onChange={event => updateField('config.pacing', { ...script.config.pacing, type: 'tps', tps: Number(event.target.value) })} />
              </label>
              <label data-catalog-path="config.run_logic.max_in_flight">
                <span>{runtimeConfigFieldDisplayLabel('config.run_logic.max_in_flight')}</span>
                <input aria-label={runtimeConfigFieldDisplayLabel('config.run_logic.max_in_flight')} type="number" min="0" value={script.config.run_logic?.max_in_flight ?? 0} onChange={event => updateField('config.run_logic', { ...script.config.run_logic, max_in_flight: Number(event.target.value) })} />
                <small>0 uses the engine-derived limit. Excess arrivals are shed when the limit is reached.</small>
              </label>
            </>}
            <label data-catalog-path="config.run_logic.auto_transactions">
              <span>{runtimeConfigFieldDisplayLabel('config.run_logic.auto_transactions')}</span>
              <select value={script.config.run_logic?.auto_transactions || 'none'}
                onChange={e => updateField('config.run_logic', { ...script.config.run_logic, auto_transactions: e.target.value })}>
                <option value="none">None</option>
                <option value="per_action">Per action</option>
                <option value="per_iteration">Per iteration</option>
              </select>
            </label>
            <label data-catalog-path="config.run_logic.termination_mode">
              <span>Termination mode</span>
              <select aria-label="Termination mode" value={script.config.run_logic?.termination_mode || ''}
                onChange={e => updateField('config.run_logic', {
                  ...script.config.run_logic,
                  termination_mode: (e.target.value || undefined) as NonNullable<ScriptConfig['run_logic']>['termination_mode'],
                })}>
                <option value="">Default (duration)</option>
                <option value="duration">Duration</option>
                <option value="iterations">Iterations</option>
              </select>
            </label>
            {script.config.run_logic?.block_scheduling && (
              // HTTP/SOAP execution order comes from run blocks and each block's
              // mode; the imported top-level value is preserved, not executed.
              <p className="full-width" role="note" data-testid="run-logic-block-scheduling-notice" data-catalog-path="config.run_logic.block_scheduling">
                Imported block scheduling: {script.config.run_logic.block_scheduling}. This value is preserved from the import and does not change execution order; each run block&apos;s mode below does.
                {/* The engine's pooling gate (java_shared.go) compares the raw value exactly. */}
                {isJavaVuserScript && script.config.run_logic.block_scheduling !== 'sequential' && (
                  <>
                    {' On Java VUser scripts, a value other than sequential turns off shared-JVM pooling.'}{' '}
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      data-testid="run-logic-block-scheduling-reset"
                      onClick={() => updateField('config.run_logic', { ...script.config.run_logic, block_scheduling: 'sequential' })}
                    >
                      Reset to sequential
                    </button>
                  </>
                )}
              </p>
            )}
            <div className="settings-sub-group full-width" data-testid="run-logic-blocks-editor" data-catalog-path="config.run_logic.blocks">
              <div className="sub-header">
                <h5>Run blocks</h5>
                <button
                  type="button"
                  className="btn btn-sm btn-secondary"
                  onClick={() => {
                    const defaultAction = script.actions?.[0]?.name || 'Action'
                    updateField('config.run_logic', {
                      ...script.config.run_logic,
                      blocks: [
                        ...(script.config.run_logic?.blocks || []),
                        {
                          name: `Block ${(script.config.run_logic?.blocks?.length || 0) + 1}`,
                          mode: 'sequential',
                          iterations: 1,
                          children: [{ action: defaultAction }],
                        },
                      ],
                    })
                  }}
                >
                  Add run block
                </button>
              </div>
              {(script.config.run_logic?.blocks || []).map((block, blockIdx) => (
                <div key={`run-block-${blockIdx}`} className="runtime-run-block-row" style={{ marginTop: 8 }}>
                  <input
                    aria-label={`Run block ${blockIdx + 1} name`}
                    value={block.name || ''}
                    placeholder="Block name"
                    onChange={e => {
                      const nextBlocks = [...(script.config.run_logic?.blocks || [])]
                      nextBlocks[blockIdx] = { ...block, name: e.target.value }
                      updateField('config.run_logic', { ...script.config.run_logic, blocks: nextBlocks })
                    }}
                  />
                  <select
                    aria-label={`Run block ${blockIdx + 1} mode`}
                    value={block.mode || 'sequential'}
                    onChange={e => {
                      const nextMode = e.target.value as typeof block.mode
                      const nextBlocks = [...(script.config.run_logic?.blocks || [])]
                      const nextChildren =
                        nextMode === 'percentage'
                          ? (block.children || []).map(child =>
                              child.weight && child.weight > 0 ? child : { ...child, weight: 100 },
                            )
                          : block.children
                      nextBlocks[blockIdx] = { ...block, mode: nextMode, children: nextChildren }
                      updateField('config.run_logic', { ...script.config.run_logic, blocks: nextBlocks })
                    }}
                  >
                    <option value="sequential">Sequential</option>
                    <option value="random">Random</option>
                    <option value="percentage">Percentage</option>
                  </select>
                  <input
                    type="number"
                    min="0"
                    aria-label={`Run block ${blockIdx + 1} iterations`}
                    value={block.iterations ?? ''}
                    placeholder="Iterations"
                    onChange={e => {
                      const nextBlocks = [...(script.config.run_logic?.blocks || [])]
                      nextBlocks[blockIdx] = {
                        ...block,
                        iterations: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0),
                      }
                      updateField('config.run_logic', { ...script.config.run_logic, blocks: nextBlocks })
                    }}
                  />
                  <DraftTextInput
                    aria-label={`Run block ${blockIdx + 1} actions`}
                    value={formatRunBlockActions(block.children, block.mode)}
                    normalize={raw => runBlockActionsWeightsSurviveParsing(raw, block.mode) ? formatRunBlockActions(rebuildRunBlockChildren(block.children, raw, block.mode), block.mode) : null}
                    placeholder="Action, Checkout"
                    onCommit={raw => {
                      const nextBlocks = [...(script.config.run_logic?.blocks || [])]
                      nextBlocks[blockIdx] = {
                        ...block,
                        children: rebuildRunBlockChildren(block.children, raw, block.mode),
                      }
                      updateField('config.run_logic', { ...script.config.run_logic, blocks: nextBlocks })
                    }}
                  />
                  {(block.children || []).some(child => child.block) && (
                    <small>Nested blocks keep their place in this block&apos;s order.</small>
                  )}
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    aria-label={`Remove run block ${blockIdx + 1}`}
                    onClick={() => {
                      const nextBlocks = (script.config.run_logic?.blocks || []).filter((_, idx) => idx !== blockIdx)
                      updateField('config.run_logic', {
                        ...script.config.run_logic,
                        blocks: nextBlocks.length > 0 ? nextBlocks : undefined,
                      })
                    }}
                  >
                    Remove
                  </button>
                </div>
              ))}
            </div>
            {!companionRail && (
              <p className="full-width">Lifecycle: init → authored actions → teardown. When run blocks are set, they decide each iteration&apos;s action order. Imported block scheduling and action sequence values are preserved under Imported source runtime settings and do not change execution order.</p>
            )}

          </div>
        </div>
      )}
    </div>
  )
}
