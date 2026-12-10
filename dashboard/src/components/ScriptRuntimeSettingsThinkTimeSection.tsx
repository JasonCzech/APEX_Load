import { useMemo, useState } from 'react'
import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import MillisecondsInput from './MillisecondsInput'
import ThinkTimeMultiplierInput from './ThinkTimeMultiplierInput'
import ThinkTimePercentageInputs from './ThinkTimePercentageInputs'
import { collectActionThinkTimeEntries, type ActionThinkTimeEntry, type ScriptStepPhase } from './runtimeThinkTimeModel'
import { EXPONENTIAL_THINK_TIME_CAP_FACTOR, effectiveThinkTimeLabel, exponentialThinkTimeStopMs } from './runtimeWorkspaceModel'
import {
  canonicalThinkTimeType,
  effectiveThinkTimeMode,
  thinkTimeConfigForType,
  thinkTimeMaxBoundLabel,
  thinkTimeShowsBounds,
  thinkTimeUsesMean,
  thinkTimeUsesStdDeviation,
} from './thinkTimeConfig'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'
import { THINK_TIME_TYPE_OPTIONS } from './runtime-settings/scenarioOverrideOptions'

// The DSL think-time type carries every field this editor sets (distribution included).
type ExtendedThinkTimeConfig = NonNullable<ScriptConfig['think_time']>

function buildThinkTimeConfigForType(
  current: Partial<ExtendedThinkTimeConfig> | undefined,
  nextTypeRaw: string,
): ExtendedThinkTimeConfig {
  const extendedCurrent = current
  if (nextTypeRaw === 'exponential') {
    const next: ExtendedThinkTimeConfig = {
      type: 'exponential',
      distribution: 'exponential',
      mean_ms: extendedCurrent?.mean_ms ?? 0,
      min_ms: extendedCurrent?.min_ms ?? 0,
      max_ms: extendedCurrent?.max_ms ?? 0,
      multiplier: extendedCurrent?.multiplier ?? 1,
      limit_ms: extendedCurrent?.limit_ms ?? 0,
    }
    if (extendedCurrent?.ignore) {
      next.ignore = true
    }
    if (extendedCurrent?.force) {
      next.force = true
    }
    return next
  }
  const cleanedCurrent: Partial<ExtendedThinkTimeConfig> = { ...(extendedCurrent || {}) }
  delete cleanedCurrent.distribution
  const base = thinkTimeConfigForType(
    cleanedCurrent as ScriptDefinition['config']['think_time'],
    nextTypeRaw,
  ) as ExtendedThinkTimeConfig
  if (extendedCurrent?.distribution === 'uniform' && nextTypeRaw === 'uniform') {
    base.distribution = 'uniform'
  }
  if (extendedCurrent?.force) {
    base.force = true
  }
  return base
}

/**
 * Help for the exponential cap base. Mirrors engine computeThinkTime: the
 * draw is capped at max_ms × 4, then the multiplier applies, then the limit.
 */
function exponentialThinkTimeCapHelp(think: { max_ms?: number; multiplier?: number } | undefined): string {
  const tail = `${runtimeConfigFieldDisplayLabel('config.think_time.min_ms')} must not exceed this value. Use ${runtimeConfigFieldDisplayLabel('config.think_time.limit_ms')} for a hard maximum.`
  const stopMs = exponentialThinkTimeStopMs(think)
  if (stopMs <= 0) return `Exponential draws stop at ${EXPONENTIAL_THINK_TIME_CAP_FACTOR} × this value. ${tail}`
  const multiplier = think?.multiplier
  if (typeof multiplier === 'number' && Number.isFinite(multiplier) && multiplier > 0 && multiplier !== 1) {
    return `Exponential draws stop at ${EXPONENTIAL_THINK_TIME_CAP_FACTOR} × this value, then the × ${multiplier} multiplier applies (${stopMs / 1000} s). ${tail}`
  }
  return `Exponential draws stop at ${EXPONENTIAL_THINK_TIME_CAP_FACTOR} × this value (${stopMs / 1000} s). ${tail}`
}

export interface ThinkTimeRuntimeSectionProps extends RuntimeSettingsSectionProps {
  /** Scopes the multiplier's unsaved draft to this editor. */
  draftScope?: string
  readOnly?: boolean
  onFocusStep?: (phase: ScriptStepPhase, actionIndex: number) => void
}

/** The Author view's Think time section: the distribution, its bounds, the multiplier and the limit. */
export function ThinkTimeRuntimeSection({
  script,
  sectionIsActive,
  onSelectSection,
  onUpdateField,
  draftScope,
  readOnly = false,
  onFocusStep,
}: ThinkTimeRuntimeSectionProps) {
  const companionRail = useRuntimeCompanionRail()
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const [stepOverridesOpen, setStepOverridesOpen] = useState(false)
  const [showInactiveSteps, setShowInactiveSteps] = useState(false)
  const stepEntries = useMemo(() => collectActionThinkTimeEntries(script), [script])
  const rawThinkTime = script.config.think_time as ExtendedThinkTimeConfig | undefined
  // The engine samples exponentially whenever the distribution is exponential, whatever the type.
  const thinkTimeType = effectiveThinkTimeMode(rawThinkTime) === 'exponential'
    ? 'exponential'
    : canonicalThinkTimeType(rawThinkTime?.type || 'fixed')
  const updateThinkTime = (patch: Partial<ExtendedThinkTimeConfig>) => {
    updateField('config.think_time', buildThinkTimeConfigForType({
      ...rawThinkTime,
      ...patch,
    }, thinkTimeType))
  }
  return (
    <div className={`settings-section ${runtimeSectionIsActive('think') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('think')} onClick={() => selectRuntimeSettingsSection('think')}>
        <RuntimeSectionIcon section="think" />
        <span className="section-label">Think time</span>
        <span className="section-summary">
          {effectiveThinkTimeLabel(script.config)}
        </span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('think') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('think') && (
        <div className="section-body">
          <label className="checkbox-label" data-catalog-path="config.think_time.ignore"><input type="checkbox" aria-label="Enable think time" checked={!script.config.think_time?.ignore && thinkTimeType !== 'none'} onChange={event => updateField('config.think_time', { ...script.config.think_time, ignore: !event.target.checked, type: thinkTimeType === 'none' ? 'fixed' : thinkTimeType })} />Enable think time</label>
          {!companionRail && <p>{effectiveThinkTimeLabel(script.config)}. Think time occurs between actions; iteration pacing controls when the next iteration begins.</p>}
          <fieldset disabled={script.config.think_time?.ignore || thinkTimeType === 'none'}><legend className="sr-only">Think time settings</legend><div className="form-grid">
            <label data-catalog-path="config.think_time.type">
              <span>{runtimeConfigFieldDisplayLabel('config.think_time.type')}</span>
              <select value={thinkTimeType}
                onChange={e => updateField(
                  'config.think_time',
                  buildThinkTimeConfigForType(script.config.think_time, e.target.value),
                )}>
                {/* None is the Enable think time checkbox above, not a mode. */}
                {THINK_TIME_TYPE_OPTIONS.filter(option => option.value !== 'none').map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            {thinkTimeType === 'random_percentage' && <ThinkTimePercentageInputs value={script.config.think_time} onChange={updateThinkTime} />}
            {(thinkTimeUsesMean(thinkTimeType) || thinkTimeType === 'exponential') && (
              <label data-catalog-path="config.think_time.mean_ms">
                <span>{runtimeConfigFieldDisplayLabel('config.think_time.mean_ms')}</span>
                <MillisecondsInput valueMs={script.config.think_time?.mean_ms}
                  onChangeMs={value => updateThinkTime({ mean_ms: value ?? 0 })} />
              </label>
            )}
            {thinkTimeUsesStdDeviation(thinkTimeType) && (
              <label data-catalog-path="config.think_time.std_ms">
                <span>{runtimeConfigFieldDisplayLabel('config.think_time.std_ms')}</span>
                <MillisecondsInput valueMs={script.config.think_time?.std_ms}
                  onChangeMs={value => updateThinkTime({ std_ms: value ?? 0 })} />
              </label>
            )}
            {thinkTimeShowsBounds(thinkTimeType) && (
              <>
                <label data-catalog-path="config.think_time.min_ms">
                  <span>{runtimeConfigFieldDisplayLabel('config.think_time.min_ms')}</span>
                  <MillisecondsInput valueMs={script.config.think_time?.min_ms}
                    onChangeMs={value => updateThinkTime({ min_ms: value ?? 0 })} />
                </label>
                <label data-catalog-path="config.think_time.max_ms">
                  <span>{thinkTimeType === 'exponential' ? thinkTimeMaxBoundLabel(thinkTimeType, 'ms') : runtimeConfigFieldDisplayLabel('config.think_time.max_ms')}</span>
                  <MillisecondsInput valueMs={script.config.think_time?.max_ms}
                    onChangeMs={value => updateThinkTime({ max_ms: value ?? 0 })} />
                  {thinkTimeType === 'exponential' && (
                    <small data-testid="exponential-think-cap-help">
                      {exponentialThinkTimeCapHelp(script.config.think_time)}
                    </small>
                  )}
                </label>
              </>
            )}
            <ThinkTimeMultiplierInput
              draftScope={draftScope}
              label="Multiplier"
              value={script.config.think_time?.multiplier}
              onValueChange={multiplier => updateThinkTime({ multiplier })}
            />
            <label data-catalog-path="config.think_time.limit_ms">
              <span>{runtimeConfigFieldDisplayLabel('config.think_time.limit_ms')}</span>
              <MillisecondsInput valueMs={script.config.think_time?.limit_ms} placeholder="0 = no limit"
                onChangeMs={value => updateThinkTime({ limit_ms: value ?? 0 })} />
            </label>
            {script.config.think_time?.force && (
              // The engine reads force only from an action's think_time; the
              // script-level policy drops it, so it is not offered as a control.
              <p className="full-width" role="note" data-testid="script-think-time-force-notice" data-catalog-path="config.think_time.force">
                Force exact think time is set on the script, where runs ignore it: it applies only to an action&apos;s own think time.{' '}
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={() => {
                    const nextThinkTime = { ...script.config.think_time }
                    delete nextThinkTime.force
                    updateField('config.think_time', nextThinkTime)
                  }}
                >
                  Clear script-level force
                </button>
              </p>
            )}

          </div></fieldset>
          {(stepEntries.active.length > 0 || stepEntries.inactive.length > 0) && (() => {
            const renderStepEntry = (entry: ActionThinkTimeEntry) => (
              <li key={entry.path} className="runtime-think-step-row">
                <div className="runtime-think-step-main">
                  <code>{entry.path}</code>
                  <span className="runtime-think-step-name">{entry.actionName}</span>
                  <span className="runtime-think-step-timing">{entry.label}</span>
                </div>
                {onFocusStep && !readOnly && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => onFocusStep(entry.phase, entry.actionIndex)}
                  >
                    Edit step →
                  </button>
                )}
              </li>
            )
            return (
              <details
                className="runtime-think-step-overrides"
                data-testid="runtime-think-step-overrides"
                onToggle={event => setStepOverridesOpen(event.currentTarget.open)}
              >
                <summary>
                  <span>Step think-time overrides</span>
                  <span className="ux-type-chip">{stepEntries.active.length} active</span>
                  {stepEntries.inactive.length > 0 && (
                    <span className="runtime-think-inactive-hint">{stepEntries.inactive.length} without wait enabled</span>
                  )}
                </summary>
                {stepOverridesOpen && (
                  <div className="runtime-think-step-overrides-body">
                    {stepEntries.active.length === 0 ? (
                      <p className="runtime-think-step-empty" role="status">
                        0 actions apply step-level think time. Enable &ldquo;Apply think time after this action&rdquo; on an action to override script timing.
                      </p>
                    ) : (
                      <ul className="runtime-think-step-list">{stepEntries.active.map(renderStepEntry)}</ul>
                    )}
                    {stepEntries.inactive.length > 0 && (
                      <div className="runtime-think-inactive-controls">
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost"
                          aria-pressed={showInactiveSteps}
                          onClick={() => setShowInactiveSteps(value => !value)}
                        >
                          Show actions without step think time ({stepEntries.inactive.length})
                        </button>
                        {showInactiveSteps && (
                          <ul className="runtime-think-step-list is-inactive">{stepEntries.inactive.map(renderStepEntry)}</ul>
                        )}
                      </div>
                    )}
                  </div>
                )}
              </details>
            )
          })()}
        </div>
      )}
    </div>
  )
}
