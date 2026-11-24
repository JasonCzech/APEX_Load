import type { ReactNode } from 'react'
import { RuntimeSectionHeading } from './RuntimeHeadingContext'

import '../runtime-settings/ScenarioOverrideFields.css'
import '../runtimeRateStages.css'

import type { RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from '../../types'
import type { PacingRateStage, QuotaPacingConfig } from '../../types/scripts'
import {
  ARRIVAL_BURSTINESS_HELP,
  ARRIVAL_PROCESS_OPTIONS,
  AUTO_TRANSACTIONS_OPTIONS,
  MAX_ARRIVAL_BURSTINESS,
  PACING_TYPE_OPTIONS,
  TERMINATION_MODE_OPTIONS,
  WORKLOAD_MODEL_OPTIONS,
} from '../runtime-settings/scenarioOverrideOptions'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { useRuntimeCompanionRail } from '../runtime-settings/RuntimeCompanionRailContext'
import { inheritLabel, inheritedPlaceholder as inh, parseIntegerInput } from '../runtimeFieldParsers'
import { EMPTY_RUNTIME_DRAFT, applyRuntimeOverrideEdit, resetOverrideField, setOverrideField } from '../runtimeSettingsModel'
import { RATE_STAGE_COLUMNS, canonicalPacingType } from '../runtimeWorkspaceModel'
import MillisecondsInput from '../MillisecondsInput'
import { hasRuntimeOverrideValue as hasValue, type RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

type RunLogicSettings = NonNullable<RuntimeSettingsOverride['run_logic']>
type PacingSettings = NonNullable<RuntimeSettingsOverride['pacing']>
/** Pacing fields the open-workload scheduler and LLM quota read (pkg/dsl PacingConfig). */
export type ExtendedPacing = Partial<PacingSettings> & {
  arrival_process?: string
  burstiness?: number
  seed?: number
  rate_stages?: PacingRateStage[]
  quota?: QuotaPacingConfig
}

/**
 * The leaves that belong to the pacing type, which Pacing: Inherit returns to
 * inherited. The LLM quota and open-workload arrival leaves apply in every
 * pacing mode and keep their own reset actions.
 */
const PACING_TYPE_PATHS = [
  'pacing.type',
  'pacing.delay_ms',
  'pacing.min_delay_ms',
  'pacing.max_delay_ms',
  'pacing.interval_ms',
  'pacing.min_interval_ms',
  'pacing.max_interval_ms',
  'pacing.tps',
] as const

const QUOTA_NUMBER_FIELDS: ReadonlyArray<[keyof Omit<QuotaPacingConfig, 'adaptive_aimd'>, string, number | undefined]> = [
  ['tpm', 'Tokens per minute (TPM)', undefined],
  ['rpm', 'Requests per minute (RPM)', undefined],
  ['estimated_tokens_per_request', 'Estimated tokens per request', undefined],
  ['burst_tokens', 'Burst tokens', undefined],
  ['default_tokens', 'Default tokens', undefined],
  ['headroom_ratio', 'Headroom ratio', 1],
]

export interface PacingOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  /** The pacing this layer runs with, and the pacing the layers below supply. */
  effective: ExtendedPacing
  inherited: ExtendedPacing
  /** The effective workload model is open (arrivals need TPS pacing). */
  openWorkload: boolean
  /** A member script runs LLM actions (or the host does not know), so the quota editor shows. */
  usesLLMActions: boolean
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/**
 * The scenario editor's Iteration pacing tab: the pacing type and its delays,
 * TPS, the open-workload arrival settings and rate stages, and the LLM quota.
 */
export function PacingOverrideTab({ ctx, effective, inherited, openWorkload, usesLLMActions, children }: PacingOverrideTabProps) {
  const companionRail = useRuntimeCompanionRail()
  const { row, draft, commit, editSection, resetPaths, overridden, overrideValue, boolOverride, triInherited, field } = ctx
  const effectivePacing = effective
  const inheritedPacing = inherited
  const inheritedPacingExt = inherited
  const pacingIsOpenWorkload = openWorkload
  const groupUsesLLMActions = usesLLMActions
  const patchPacing = (next: Partial<PacingSettings>) => editSection('pacing', next)
  const pacingType = draft.pacing?.type || ''
  const effectivePacingType = canonicalPacingType(effectivePacing.type)
  // The delay, interval and TPS inputs follow the type this layer runs with, so
  // a group that inherits fixed_delay can override only its delay.
  const shownPacingType = pacingType ? canonicalPacingType(pacingType) : effectivePacingType
  const effectiveArrivalProcess = (effectivePacing.arrival_process ?? '').trim().toLowerCase()
  const inheritedArrivalProcess = (inheritedPacingExt.arrival_process ?? '').trim().toLowerCase()
  const closedWorkloadHasOpenArrivalSettings = Boolean(
    effectivePacing.arrival_process || effectivePacing.burstiness !== undefined || effectivePacing.seed !== undefined || effectivePacing.rate_stages?.length,
  )
  const showQuotaEditor = groupUsesLLMActions || effectivePacing.quota !== undefined || effectivePacingType === 'quota'
  // Clearing is an explicit empty where a lower layer supplies the value, so
  // the script's leftover arrival settings stop applying; otherwise a reset.
  const clearOpenArrivalSettings = () => {
    let next = row
    for (const leaf of ['arrival_process', 'burstiness', 'seed', 'rate_stages'] as const) {
      const path = `pacing.${leaf}`
      next = hasValue(inheritedPacingExt[leaf]) ? setOverrideField(next, path, undefined) : resetOverrideField(next, path)
    }
    commit(next ?? { ...EMPTY_RUNTIME_DRAFT })
  }
  // Rate stages are one override leaf: an edit writes the whole effective list.
  const writeRateStages = (stages: PacingRateStage[]) => {
    if (stages.length === 0 && !(inheritedPacingExt.rate_stages?.length)) {
      resetPaths('pacing.rate_stages')
      return
    }
    commit(setOverrideField(row, 'pacing.rate_stages', stages))
  }
  const patchRateStage = (stageIndex: number, patch: Partial<PacingRateStage>) => {
    writeRateStages((effectivePacing.rate_stages ?? []).map((stage, position) => (position === stageIndex ? { ...stage, ...patch } : stage)))
  }
  return (
    <>
      {!companionRail && <p>TPS sets the group iteration rate, not HTTP requests per second. Open workloads schedule arrivals; closed workloads share a limiter across VUsers.</p>}
      {pacingIsOpenWorkload && <p role="note" data-testid="pacing-open-workload-notice">Open workloads require TPS pacing. Change the workload model in Run logic to choose a delay or interval mode.</p>}
      <div className="scenario-browser-grid">
        {field('pacing.type', catalogLabel('pacing.type'), (
          <label>
            <span>{catalogLabel('pacing.type')}</span>
            <select
              className="settings-input"
              value={pacingType}
              disabled={pacingIsOpenWorkload && effectivePacingType === 'tps'}
              onChange={event => {
                const type = event.target.value as NonNullable<ScenarioRuntimeSettingsDraft['pacing']>['type'] | ''
                if (type) patchPacing({ type })
                else resetPaths(...PACING_TYPE_PATHS)
              }}
            >
              <option value="">Inherit ({PACING_TYPE_OPTIONS.find(option => option.value === canonicalPacingType(inheritedPacing.type))?.label ?? inheritedPacing.type})</option>
              {/* Quota only paces nothing but the LLM request quota: offered where that quota applies. */}
              {PACING_TYPE_OPTIONS.filter(option => option.value !== 'quota' || showQuotaEditor).map(option => (
                <option key={option.value} value={option.value}>{option.label}</option>
              ))}
            </select>
          </label>
        ), false, () => resetPaths(...PACING_TYPE_PATHS))}
        {shownPacingType === 'fixed_delay' && field('pacing.delay_ms', catalogLabel('pacing.delay_ms'), (
          <label>
            <span>{catalogLabel('pacing.delay_ms')}</span>
            <MillisecondsInput className="settings-input" valueMs={draft.pacing?.delay_ms} emptyWhenUndefined onChangeMs={delayMs => patchPacing({ delay_ms: delayMs })} placeholder={inh(inheritedPacing.delay_ms)} />
          </label>
        ))}
        {shownPacingType === 'random_delay' && (
          <>
            {field('pacing.min_delay_ms', catalogLabel('pacing.min_delay_ms'), (
              <label>
                <span>{catalogLabel('pacing.min_delay_ms')}</span>
                <MillisecondsInput className="settings-input" valueMs={draft.pacing?.min_delay_ms} emptyWhenUndefined onChangeMs={minDelayMs => patchPacing({ min_delay_ms: minDelayMs })} placeholder={inh(inheritedPacing.min_delay_ms)} />
              </label>
            ))}
            {field('pacing.max_delay_ms', catalogLabel('pacing.max_delay_ms'), (
              <label>
                <span>{catalogLabel('pacing.max_delay_ms')}</span>
                <MillisecondsInput className="settings-input" valueMs={draft.pacing?.max_delay_ms} emptyWhenUndefined onChangeMs={maxDelayMs => patchPacing({ max_delay_ms: maxDelayMs })} placeholder={inh(inheritedPacing.max_delay_ms)} />
              </label>
            ))}
          </>
        )}
        {shownPacingType === 'fixed_interval' && field('pacing.interval_ms', catalogLabel('pacing.interval_ms'), (
          <label>
            <span>{catalogLabel('pacing.interval_ms')}</span>
            <MillisecondsInput className="settings-input" valueMs={draft.pacing?.interval_ms} emptyWhenUndefined onChangeMs={intervalMs => patchPacing({ interval_ms: intervalMs })} placeholder={inh(inheritedPacing.interval_ms)} />
          </label>
        ))}
        {shownPacingType === 'random_interval' && (
          <>
            {field('pacing.min_interval_ms', catalogLabel('pacing.min_interval_ms'), (
              <label>
                <span>{catalogLabel('pacing.min_interval_ms')}</span>
                <MillisecondsInput className="settings-input" valueMs={draft.pacing?.min_interval_ms} emptyWhenUndefined onChangeMs={minIntervalMs => patchPacing({ min_interval_ms: minIntervalMs })} placeholder={inh(inheritedPacing.min_interval_ms)} />
              </label>
            ))}
            {field('pacing.max_interval_ms', catalogLabel('pacing.max_interval_ms'), (
              <label>
                <span>{catalogLabel('pacing.max_interval_ms')}</span>
                <MillisecondsInput className="settings-input" valueMs={draft.pacing?.max_interval_ms} emptyWhenUndefined onChangeMs={maxIntervalMs => patchPacing({ max_interval_ms: maxIntervalMs })} placeholder={inh(inheritedPacing.max_interval_ms)} />
              </label>
            ))}
          </>
        )}
        {shownPacingType === 'tps' && field('pacing.tps', catalogLabel('pacing.tps'), (
          <label>
            <span>{catalogLabel('pacing.tps')}</span>
            <input className="settings-input" type="number" min={0} value={draft.pacing?.tps ?? ''} onChange={event => patchPacing({ tps: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedPacing.tps, 'Inherit (0)')} />
          </label>
        ))}
      </div>
      {/* Validation checks leftover arrival settings in every pacing mode,
          so a closed workload offers to clear them whatever its mode. */}
      {!pacingIsOpenWorkload && closedWorkloadHasOpenArrivalSettings && (
        <p role="note" data-testid="pacing-open-only-settings-notice">
          Arrival process, burstiness, arrival seed and rate stages apply only to open workloads. {effectivePacingType === 'tps'
            ? 'This closed workload paces at a constant Target TPS and ignores them.'
            : 'This closed workload ignores them, but invalid leftover values still fail validation.'}{' '}
          <button type="button" className="btn btn-sm btn-ghost" onClick={clearOpenArrivalSettings}>Clear open-workload settings</button>
        </p>
      )}
      {!companionRail && !pacingIsOpenWorkload && !closedWorkloadHasOpenArrivalSettings && effectivePacingType === 'tps' && (
        <p className="form-hint" data-testid="pacing-open-only-settings-hint">
          Arrival process, arrival seed and rate stages are available when Run logic uses the open arrival-rate workload model.
        </p>
      )}
      {pacingIsOpenWorkload && effectivePacingType === 'tps' && (
        <>
          <div className="scenario-browser-grid">
            {field('pacing.arrival_process', catalogLabel('pacing.arrival_process'), (
              <label>
                <span>{catalogLabel('pacing.arrival_process')}</span>
                <select
                  className="settings-input"
                  aria-label={catalogLabel('pacing.arrival_process')}
                  value={overridden('pacing.arrival_process') ? String(overrideValue('pacing.arrival_process') ?? '').trim().toLowerCase() : ''}
                  onChange={event => {
                    const process = event.target.value
                    if (!process) {
                      resetPaths('pacing.arrival_process')
                      return
                    }
                    // Gamma arrivals fail validation without a burstiness above 0.
                    const needsBurstiness = process === 'gamma' && !((effectivePacing.burstiness ?? 0) > 0)
                    patchPacing({ arrival_process: process, ...(needsBurstiness ? { burstiness: 1 } : {}) } as Partial<PacingSettings>)
                  }}
                >
                  <option value="">Inherit ({ARRIVAL_PROCESS_OPTIONS.find(option => option.value === (inheritedArrivalProcess || 'uniform'))?.label ?? inheritedArrivalProcess})</option>
                  {ARRIVAL_PROCESS_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select>
              </label>
            ))}
            {effectiveArrivalProcess === 'gamma' && field('pacing.burstiness', catalogLabel('pacing.burstiness'), (
              <label>
                <span>{catalogLabel('pacing.burstiness')}</span>
                <input
                  className="settings-input"
                  type="number"
                  min={0.1}
                  max={MAX_ARRIVAL_BURSTINESS}
                  step={0.1}
                  aria-label="Arrival burstiness"
                  value={overridden('pacing.burstiness') ? String(overrideValue('pacing.burstiness') ?? '') : ''}
                  placeholder={inh(inheritedPacingExt.burstiness, 'Required: above 0, up to 1000')}
                  onChange={event => {
                    const parsed = Number(event.target.value)
                    patchPacing({ burstiness: event.target.value === '' || !Number.isFinite(parsed) ? undefined : parsed } as Partial<PacingSettings>)
                  }}
                />
                {!companionRail && <small className="form-hint">{ARRIVAL_BURSTINESS_HELP}</small>}
              </label>
            ))}
            {field('pacing.seed', catalogLabel('pacing.seed'), (
              <label>
                <span>{catalogLabel('pacing.seed')}</span>
                <input
                  className="settings-input"
                  type="number"
                  step={1}
                  aria-label={catalogLabel('pacing.seed')}
                  value={overridden('pacing.seed') ? String(overrideValue('pacing.seed') ?? '') : ''}
                  placeholder={inh(inheritedPacingExt.seed, 'Inherit (random each run)')}
                  onChange={event => {
                    // Any number, 0 included, fixes the arrival sequence.
                    const parsed = Math.trunc(Number(event.target.value))
                    patchPacing({ seed: event.target.value === '' || !Number.isFinite(parsed) ? undefined : parsed } as Partial<PacingSettings>)
                  }}
                />
              </label>
            ))}
          </div>
          {field('pacing.rate_stages', catalogLabel('pacing.rate_stages'), (
            <div className="runtime-override-kv-table" role="group" aria-label={catalogLabel('pacing.rate_stages')} data-testid="pacing-rate-stages-editor">
              <span>{catalogLabel('pacing.rate_stages')}</span>
              {(effectivePacing.rate_stages ?? []).length > 0 && (
                <div className="runtime-override-kv-row runtime-rate-stage-row runtime-rate-stage-header" data-testid="pacing-rate-stage-columns">
                  {RATE_STAGE_COLUMNS.map(column => <span key={column}>{column}</span>)}
                </div>
              )}
              {(effectivePacing.rate_stages ?? []).map((stage, stageIndex) => (
                <div key={stageIndex} className="runtime-override-kv-row runtime-rate-stage-row">
                  <input className="settings-input" type="number" min={1} max={3600} aria-label={`Rate stage ${stageIndex + 1} duration`} placeholder="Duration (s)" value={stage.duration_seconds ?? ''} onChange={event => patchRateStage(stageIndex, { duration_seconds: event.target.value === '' ? undefined : Math.min(3600, Math.max(1, Number(event.target.value) || 1)) })} />
                  <input className="settings-input" type="number" min={0} step={0.1} aria-label={`Rate stage ${stageIndex + 1} target TPS`} placeholder="Target TPS" value={stage.target_tps ?? ''} onChange={event => patchRateStage(stageIndex, { target_tps: event.target.value === '' ? undefined : Math.max(0, Number(event.target.value) || 0) })} />
                  <input className="settings-input" type="number" min={0} step={0.1} aria-label={`Rate stage ${stageIndex + 1} end TPS`} placeholder="End TPS (optional)" value={stage.end_tps ?? ''} onChange={event => patchRateStage(stageIndex, { end_tps: event.target.value === '' ? undefined : Math.max(0, Number(event.target.value) || 0) })} />
                  <input type="checkbox" aria-label={`Rate stage ${stageIndex + 1} warm-up`} checked={Boolean(stage.warmup)} onChange={event => patchRateStage(stageIndex, { warmup: event.target.checked ? true : undefined })} />
                  <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove rate stage ${stageIndex + 1}`} onClick={() => writeRateStages((effectivePacing.rate_stages ?? []).filter((_, position) => position !== stageIndex))}>Remove</button>
                </div>
              ))}
              <div>
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => writeRateStages([...(effectivePacing.rate_stages ?? []), { duration_seconds: 30, target_tps: effectivePacing.tps ?? 10 }])}>Add rate stage</button>
              </div>
            </div>
          ), true)}
        </>
      )}
      {showQuotaEditor && (
        <div className="runtime-override-kv-table" data-testid="pacing-quota-editor">
          <RuntimeSectionHeading>LLM request quota</RuntimeSectionHeading>
          {!companionRail && <p>Applies in every pacing mode, and only to LLM actions: llm_request steps and HTTP steps marked with params.llm, llm_dialect or stream_profile.</p>}
          <div className="scenario-browser-grid">
            {QUOTA_NUMBER_FIELDS.map(([leaf, label, max]) => field(`pacing.quota.${leaf}`, label, (
              <label>
                <span>{label}</span>
                <input
                  className="settings-input"
                  type="number"
                  min={0}
                  max={max}
                  step={leaf === 'headroom_ratio' ? 0.05 : 1}
                  value={overridden(`pacing.quota.${leaf}`) ? String(overrideValue(`pacing.quota.${leaf}`) ?? '') : ''}
                  placeholder={inh(inheritedPacingExt.quota?.[leaf])}
                  onChange={event => {
                    const parsed = Number(event.target.value)
                    const value = event.target.value === '' || !Number.isFinite(parsed) ? undefined : Math.min(max ?? Infinity, Math.max(0, parsed))
                    editSection('pacing', { quota: { [leaf]: value } })
                  }}
                />
              </label>
            )))}
            {field('pacing.quota.adaptive_aimd', catalogLabel('pacing.quota.adaptive_aimd'), (
              <TriStateOverrideSelect
                label={catalogLabel('pacing.quota.adaptive_aimd')}
                value={boolOverride('pacing.quota.adaptive_aimd')}
                inheritedValue={triInherited('pacing.quota.adaptive_aimd', Boolean(inheritedPacingExt.quota?.adaptive_aimd), Boolean(effectivePacing.quota?.adaptive_aimd))}
                onChange={next => editSection('pacing', { quota: { adaptive_aimd: next } })}
              />
            ))}
          </div>
        </div>
      )}
      {children}
    </>
  )
}

export interface RunLogicOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  /** The run logic this layer runs with, and the run logic the layers below supply. */
  effective: Partial<RunLogicSettings>
  inherited: RunLogicSettings
  inheritedIterations?: number
  /** The effective pacing: choosing Open also overrides it to TPS where it is not. */
  effectivePacing: ExtendedPacing
  effectiveAt: (path: string) => unknown
  javaVuserApplicable: boolean
  openWorkload: boolean
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/**
 * The scenario editor's Run logic tab: count limits, workload model,
 * termination mode, auto transactions, and the script's read-only blocks.
 */
export function RunLogicOverrideTab({ ctx, effective, inherited, inheritedIterations, effectivePacing, effectiveAt, javaVuserApplicable, openWorkload, children }: RunLogicOverrideTabProps) {
  const companionRail = useRuntimeCompanionRail()
  const { row, draft, commit, editSection, overridden, overrideValue, field } = ctx
  const effectiveRunLogic = effective
  const inheritedRunLogic = inherited
  const pacingIsOpenWorkload = openWorkload
  const patchRunLogic = (next: Partial<RunLogicSettings>) => editSection('run_logic', next)
  // Open workloads require TPS pacing at a positive rate, so choosing Open
  // also overrides pacing to TPS where the effective pacing is not.
  const setWorkloadModel = (model: string | undefined) => {
    let next = applyRuntimeOverrideEdit(row, 'run_logic', { workload_model: model })
    if (model === 'open') {
      const pacingPatch: Record<string, unknown> = {}
      if (canonicalPacingType(effectivePacing.type) !== 'tps') pacingPatch.type = 'tps'
      if (!(Number.isFinite(effectivePacing.tps) && (effectivePacing.tps ?? 0) > 0)) pacingPatch.tps = 1
      if (Object.keys(pacingPatch).length > 0) next = applyRuntimeOverrideEdit(next, 'pacing', pacingPatch)
    }
    commit(next)
  }
  return (
    <>
      <div className="scenario-browser-grid">
        {field('run_logic.iterations', catalogLabel('run_logic.iterations'), (
          <label>
            <span>{catalogLabel('run_logic.iterations')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              value={draft.run_logic?.iterations ?? draft.iterations ?? ''}
              onChange={event => patchRunLogic({ iterations: parseIntegerInput(event.target.value) })}
              placeholder={inh(inheritedIterations, 'Inherit (duration-driven)')}
            />
          </label>
        ))}
        {field('run_logic.auto_transactions', catalogLabel('run_logic.auto_transactions'), (
          <label>
            <span>{catalogLabel('run_logic.auto_transactions')}</span>
            <select className="settings-input" value={draft.run_logic?.auto_transactions ?? draft.auto_transactions ?? ''} onChange={event => patchRunLogic({ auto_transactions: event.target.value || undefined })}>
              <option value="">{inheritLabel(inheritedRunLogic.auto_transactions, AUTO_TRANSACTIONS_OPTIONS)}</option>
              {AUTO_TRANSACTIONS_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {field('run_logic.workload_model', catalogLabel('run_logic.workload_model'), (
          <label>
            <span>{catalogLabel('run_logic.workload_model')}</span>
            <select className="settings-input" value={draft.run_logic?.workload_model || ''} onChange={event => setWorkloadModel(event.target.value || undefined)}>
              <option value="">{inheritLabel(inheritedRunLogic.workload_model, WORKLOAD_MODEL_OPTIONS)}</option>
              {WORKLOAD_MODEL_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {pacingIsOpenWorkload && field('run_logic.max_in_flight', catalogLabel('run_logic.max_in_flight'), (
          <label>
            <span>{catalogLabel('run_logic.max_in_flight')}</span>
            <input
              className="settings-input"
              type="number"
              min={0}
              value={overridden('run_logic.max_in_flight') ? String(overrideValue('run_logic.max_in_flight') ?? '') : ''}
              placeholder={inh(inheritedRunLogic.max_in_flight, 'Inherit (engine-derived limit)')}
              onChange={event => patchRunLogic({ max_in_flight: event.target.value === '' ? undefined : Math.max(0, Math.trunc(Number(event.target.value) || 0)) })}
            />
          </label>
        ))}
        {field('run_logic.termination_mode', catalogLabel('run_logic.termination_mode'), (
          <label>
            <span>{catalogLabel('run_logic.termination_mode')}</span>
            <select
              className="settings-input"
              aria-label={catalogLabel('run_logic.termination_mode')}
              value={overridden('run_logic.termination_mode') ? String(overrideValue('run_logic.termination_mode') ?? '') : ''}
              onChange={event => patchRunLogic({ termination_mode: (event.target.value || undefined) as RunLogicSettings['termination_mode'] })}
            >
              <option value="">Inherit ({TERMINATION_MODE_OPTIONS.find(option => option.value === (inheritedRunLogic.termination_mode || 'duration'))?.label ?? inheritedRunLogic.termination_mode})</option>
              {TERMINATION_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {field('run_logic.global_iterations', catalogLabel('run_logic.global_iterations'), (
          <label>
            <span>{catalogLabel('run_logic.global_iterations')}</span>
            <input className="settings-input" type="number" min={0} value={draft.run_logic?.global_iterations ?? ''} onChange={event => patchRunLogic({ global_iterations: parseIntegerInput(event.target.value) })} placeholder={inh(inheritedRunLogic.global_iterations)} />
          </label>
        ))}
        {field('run_logic.max_transactions', catalogLabel('run_logic.max_transactions'), (
          <label>
            <span>{catalogLabel('run_logic.max_transactions')}</span>
            <input className="settings-input" type="number" min={0} value={draft.run_logic?.max_transactions ?? ''} onChange={event => patchRunLogic({ max_transactions: parseIntegerInput(event.target.value) })} placeholder={inh(inheritedRunLogic.max_transactions)} />
          </label>
        ))}
      </div>
      {effectiveRunLogic.termination_mode === 'iterations' && (
        <p className="form-hint" data-testid="run-logic-termination-iterations-hint">
          Iteration termination needs positive per-VUser iterations, the closed workload model, and no global iterations or max transactions. This group's VUsers stop after their iterations; the run itself ends by the scenario's own termination setting.
        </p>
      )}
      <div className="runtime-readonly-meta-strip">
        {field('run_logic.block_scheduling', catalogLabel('run_logic.block_scheduling'), (
          <div data-testid="run-logic-block-scheduling-preserved">
            <span>{catalogLabel('run_logic.block_scheduling')}</span>
            <p className="import-setting-value">{String(effectiveAt('run_logic.block_scheduling') || 'sequential')}</p>
            {!companionRail && <p className="form-hint">Preserved from the script&apos;s source. It does not change execution order: run logic blocks set the order.</p>}
            {javaVuserApplicable && String(effectiveAt('run_logic.block_scheduling') || 'sequential') !== 'sequential' && (
              <>
                <p className="form-hint">On Java VUsers a value other than sequential turns off shared-JVM pooling.</p>
                <button type="button" className="link-button runtime-override-action-link" onClick={() => patchRunLogic({ block_scheduling: 'sequential' })}>Set to sequential</button>
              </>
            )}
          </div>
        ))}
        {field('run_logic.action_sequence', catalogLabel('run_logic.action_sequence'), (
          <div data-testid="run-logic-action-sequence-preserved">
            <span>{catalogLabel('run_logic.action_sequence')}</span>
            <p className="import-setting-value">{(effectiveAt('run_logic.action_sequence') as string[] | undefined)?.join(', ') || 'Not set'}</p>
            {!companionRail ? (
              <p className="form-hint">
                Preserved from the script&apos;s source. It does not change execution order.
                {javaVuserApplicable ? ' On Java VUsers a non-empty sequence turns off shared-JVM pooling.' : ''}
              </p>
            ) : (
              javaVuserApplicable && ((effectiveAt('run_logic.action_sequence') as string[] | undefined)?.length ?? 0) > 0 && (
                <p className="form-hint">Turns off Java shared-JVM pooling while non-empty.</p>
              )
            )}
          </div>
        ))}
        {field('run_logic.blocks', catalogLabel('run_logic.blocks'), (
          <div className="runtime-override-kv-table" data-testid="run-logic-blocks-summary">
            <span>{catalogLabel('run_logic.blocks')}</span>
            {(effectiveRunLogic.blocks ?? []).length === 0
              ? <p className="form-hint">No run logic blocks{companionRail ? '.' : '; iterations follow the action sequence.'}</p>
              : (
                <ul>
                  {(effectiveRunLogic.blocks ?? []).map((block, blockIndex) => (
                    <li key={blockIndex}>{block.name || `Block ${blockIndex + 1}`} · {block.mode || 'sequential'}{block.iterations ? ` · ${block.iterations} iterations` : ''} · {block.children.length} {block.children.length === 1 ? 'step' : 'steps'}</li>
                  ))}
                </ul>
              )}
            {!companionRail && <p className="form-hint">Run logic blocks are read-only here; edit them in the script&apos;s Run logic.</p>}
          </div>
        ), true)}
      </div>
      {children}
    </>
  )
}
