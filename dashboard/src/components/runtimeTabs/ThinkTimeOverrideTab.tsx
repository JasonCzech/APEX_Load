import type { ReactNode } from 'react'

import type { RuntimeSettingsOverride } from '../../types'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { THINK_TIME_TYPE_OPTIONS } from '../runtime-settings/scenarioOverrideOptions'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { inheritLabel, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { applyRuntimeOverrideEdit, resetOverrideField, setOverrideField } from '../runtimeSettingsModel'
import ThinkTimeMultiplierInput from '../ThinkTimeMultiplierInput'
import ThinkTimePercentageInputs from '../ThinkTimePercentageInputs'
import { formatMillisecondsAsSecondsValue } from '../runtimeTiming'
import { EXPONENTIAL_THINK_TIME_CAP_FACTOR, exponentialThinkTimeStopMs } from '../runtimeWorkspaceModel'
import {
  canonicalThinkTimeType,
  effectiveThinkTimeMode,
  normalizeThinkTimeMultiplier,
  thinkTimeConfigForType,
  thinkTimeMaxBoundLabel,
  thinkTimeShowsBounds,
  thinkTimeUsesMean,
  thinkTimeUsesStdDeviation,
} from '../thinkTimeConfig'
import { hasRuntimeOverrideValue as hasValue, type RuntimeOverrideTabContext } from './runtimeOverrideTabContext'
import { DurationHint } from '../MillisecondsInput'
import { useRuntimeCompanionRail } from '../runtime-settings/RuntimeCompanionRailContext'

type ThinkTimeSettings = NonNullable<RuntimeSettingsOverride['think_time']>

/**
 * The leaves that belong to the think time type, which Think time mode:
 * Inherit returns to inherited, with the random distribution this control also
 * owns. The multiplier, limit and ignore leaves apply to every type and keep
 * their own reset actions.
 */
const THINK_TIME_DISTRIBUTION_PATH = 'think_time.distribution'
const THINK_TIME_TYPE_PATHS = [
  'think_time.type',
  'think_time.mean_ms',
  'think_time.std_ms',
  'think_time.min_ms',
  'think_time.max_ms',
  'think_time.min_percent',
  'think_time.max_percent',
] as const

export interface ThinkTimeOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  /** The think time this layer runs with, and the one the layers below supply. */
  effective: Partial<ThinkTimeSettings>
  inherited: Partial<ThinkTimeSettings>
  /** Scopes the multiplier's unsaved draft to this layer and group. */
  draftScope: string
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/** The scenario editor's Think time tab: the distribution, its bounds, the multiplier, the limit and Ignore. */
export default function ThinkTimeOverrideTab({ ctx, effective, inherited, draftScope, children }: ThinkTimeOverrideTabProps) {
  const companionRail = useRuntimeCompanionRail()
  const { row, draft, commit, editSection, resetPaths, overridden, overrideValue, boolOverride, triInherited, field } = ctx
  const effectiveThink = effective
  const inheritedThink = inherited
  // A distribution change normalizes the effective think time for that type
  // (default percentages, dropping fields the type does not use); only the
  // leaves that change are overridden.
  const patchThinkTime = (next: Partial<ThinkTimeSettings>) => {
    if (next.type === undefined) {
      editSection('think_time', next)
      return
    }
    const normalized = thinkTimeConfigForType({ ...effectiveThink, ...next }, next.type || 'fixed') as unknown as Record<string, unknown>
    const before = effectiveThink as Record<string, unknown>
    const leaves: Record<string, unknown> = { ...next }
    for (const key of new Set([...Object.keys(before), ...Object.keys(normalized)])) {
      if (key in leaves || key === 'distribution') continue
      if (JSON.stringify(before[key]) !== JSON.stringify(normalized[key])) leaves[key] = normalized[key]
    }
    // The engine samples exponentially whenever distribution is exponential,
    // whatever the type, so a type change drops the distribution as the Author
    // editor does: only uniform keeps a uniform distribution. A distribution
    // from a lower layer is cleared with an explicit empty; this layer's resets.
    const nextType = canonicalThinkTimeType(next.type)
    const effectiveDistribution = String(before.distribution ?? '').trim().toLowerCase()
    const keepsDistribution = 'distribution' in leaves
      || effectiveDistribution === ''
      || nextType === 'exponential'
      || (nextType === 'uniform' && effectiveDistribution === 'uniform')
    let updated = applyRuntimeOverrideEdit(row, 'think_time', leaves)
    if (!keepsDistribution) {
      const inheritedDistribution = (inheritedThink as { distribution?: string }).distribution
      updated = hasValue(inheritedDistribution)
        ? setOverrideField(updated, 'think_time.distribution', undefined)
        : resetOverrideField(updated, 'think_time.distribution')
    }
    commit(updated)
  }

  // Think time mode is the one control for the sampled mode: the engine
  // samples exponentially whenever the random distribution is exponential,
  // whatever the type, so the distribution has no select of its own (two
  // selects could contradict each other). Inherit returns both.
  const thinkTimeTypeResetPaths = (): string[] => (
    overridden(THINK_TIME_DISTRIBUTION_PATH) ? [...THINK_TIME_TYPE_PATHS, THINK_TIME_DISTRIBUTION_PATH] : [...THINK_TIME_TYPE_PATHS]
  )
  const effectiveMode = effectiveThinkTimeMode(effectiveThink)
  // The fields follow that mode; where no layer names a type (a scope-wide
  // mount, each script decides) the mean stays editable on its own.
  const fieldMode = effectiveThink.type || (effectiveThink as { distribution?: string }).distribution ? effectiveMode : ''
  const inheritedMode = effectiveThinkTimeMode(inheritedThink)
  const ownType = overridden('think_time.type') ? canonicalThinkTimeType(String(overrideValue('think_time.type') ?? '')) : ''
  const ownDistribution = overridden(THINK_TIME_DISTRIBUTION_PATH) ? String(overrideValue(THINK_TIME_DISTRIBUTION_PATH) ?? '').trim().toLowerCase() : ''
  // The select names the mode this layer runs with whenever this layer picks it.
  const layerPicksMode = ownType !== '' || ownDistribution === 'exponential'
  const selectedMode = effectiveThink.ignore || !layerPicksMode ? '' : effectiveMode
  const optionLabel = (mode: string) => THINK_TIME_TYPE_OPTIONS.find(option => option.value === mode)?.label ?? mode
  // A stored type the distribution overrides (a lower layer's exponential
  // distribution, or an older row), and a stored distribution the type ignores.
  const distributionOverridesType = !effectiveThink.ignore && effectiveMode === 'exponential' && ownType !== '' && ownType !== 'exponential'
  const leftoverDistribution = ownDistribution !== '' && ownDistribution !== 'exponential' && !(ownDistribution === 'uniform' && effectiveMode === 'uniform')
  const minLabel = catalogLabel('think_time.min_ms')
  // Exponential reads max_ms as the cap base (the field keeps its catalog name).
  const maxLabel = effectiveMode === 'exponential' ? thinkTimeMaxBoundLabel('exponential', 'ms') : catalogLabel('think_time.max_ms')
  const exponentialStopMs = exponentialThinkTimeStopMs(effectiveThink)
  return (
    <>
      <div className="scenario-browser-grid">
        {field('think_time.type', catalogLabel('think_time.type'), (
          <>
            <label>
              <span>{catalogLabel('think_time.type')}</span>
              <select
                className="settings-input"
                value={selectedMode}
                disabled={Boolean(effectiveThink.ignore)}
                onChange={event => {
                  const type = event.target.value
                  if (!type) {
                    resetPaths(...thinkTimeTypeResetPaths())
                    return
                  }
                  // Exponential think time samples from the exponential distribution.
                  patchThinkTime(type === 'exponential' ? { type, distribution: 'exponential' } as Partial<ThinkTimeSettings> : { type })
                }}
              >
                <option value="">{inheritLabel(inheritedThink.type || (inheritedThink as { distribution?: string }).distribution ? inheritedMode : undefined, THINK_TIME_TYPE_OPTIONS)}</option>
                {THINK_TIME_TYPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            {distributionOverridesType && (
              <small className="form-hint" role="note" data-testid="think-time-distribution-conflict">
                The random distribution {ownDistribution === 'exponential' ? 'this layer stores' : 'inherited from below'} is exponential, so VUsers sample exponential think time, not {optionLabel(ownType)}.{' '}
                <button type="button" className="link-button" onClick={() => patchThinkTime({ type: ownType })}>Use {optionLabel(ownType)}</button>
              </small>
            )}
            {leftoverDistribution && (
              <small className="form-hint" role="note" data-testid="think-time-distribution-leftover">
                This layer also stores the random distribution &quot;{ownDistribution}&quot;, which has no effect: only an exponential distribution changes how think time is sampled.{' '}
                <button type="button" className="link-button" onClick={() => resetPaths(THINK_TIME_DISTRIBUTION_PATH)}>Reset random distribution</button>
              </small>
            )}
          </>
        ), false, () => resetPaths(...thinkTimeTypeResetPaths()), [THINK_TIME_DISTRIBUTION_PATH])}
        {fieldMode === 'random_percentage' && <ThinkTimePercentageInputs value={draft.think_time} inherited={inheritedThink} disabled={Boolean(effectiveThink.ignore)} onChange={patchThinkTime} renderField={field} />}
        {thinkTimeUsesMean(fieldMode) && field('think_time.mean_ms', catalogLabel('think_time.mean_ms'), (
          <label>
            <span>{catalogLabel('think_time.mean_ms')}</span>
            <input className="settings-input" type="number" min={0} value={draft.think_time?.mean_ms ?? ''} disabled={Boolean(effectiveThink.ignore)} onChange={event => patchThinkTime({ mean_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.mean_ms)} /><DurationHint valueMs={draft.think_time?.mean_ms} />
          </label>
        ))}
        {thinkTimeUsesStdDeviation(fieldMode) && field('think_time.std_ms', catalogLabel('think_time.std_ms'), (
          <label>
            <span>{catalogLabel('think_time.std_ms')}</span>
            <input className="settings-input" type="number" min={0} value={draft.think_time?.std_ms ?? ''} onChange={event => patchThinkTime({ std_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.std_ms)} /><DurationHint valueMs={draft.think_time?.std_ms} />
          </label>
        ))}
        {thinkTimeShowsBounds(fieldMode) && (
          <>
            {field('think_time.min_ms', catalogLabel('think_time.min_ms'), (
              <label>
                <span>{minLabel}</span>
                <input className="settings-input" type="number" min={0} value={draft.think_time?.min_ms ?? ''} onChange={event => patchThinkTime({ min_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.min_ms)} /><DurationHint valueMs={draft.think_time?.min_ms} />
              </label>
            ))}
            {field('think_time.max_ms', catalogLabel('think_time.max_ms'), (
              <label>
                <span>{maxLabel}</span>
                <input className="settings-input" type="number" min={0} value={draft.think_time?.max_ms ?? ''} onChange={event => patchThinkTime({ max_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.max_ms)} /><DurationHint valueMs={draft.think_time?.max_ms} />
                {effectiveMode === 'exponential' && (
                  // Mirrors engine computeThinkTime: the draw is capped at max_ms × 4, then the multiplier applies, then the cap.
                  <small className="form-hint" data-testid="think-time-exponential-cap-help">
                    {companionRail
                      ? (exponentialStopMs > 0
                        ? `Cap: ${exponentialStopMs} ms (${formatMillisecondsAsSecondsValue(exponentialStopMs)} s)`
                        : `Cap: ${EXPONENTIAL_THINK_TIME_CAP_FACTOR}× base`)
                      : (
                        <>
                          Exponential draws stop at {EXPONENTIAL_THINK_TIME_CAP_FACTOR} × this value, then the multiplier applies
                          {exponentialStopMs > 0 ? ` (${exponentialStopMs} ms (${formatMillisecondsAsSecondsValue(exponentialStopMs)} s))` : ''}. {minLabel} must not exceed this value; use {catalogLabel('think_time.limit_ms')} for a hard maximum.
                        </>
                      )}
                  </small>
                )}
              </label>
            ))}
          </>
        )}
        {field('think_time.multiplier', catalogLabel('think_time.multiplier'), (
          <ThinkTimeMultiplierInput
            draftScope={draftScope}
            label={catalogLabel('think_time.multiplier')}
            className="settings-input"
            value={draft.think_time?.multiplier}
            fallbackValue=""
            onValueChange={multiplier => patchThinkTime({ multiplier })}
            placeholder={inh(normalizeThinkTimeMultiplier(inheritedThink.multiplier))}
          />
        ))}
        {field('think_time.limit_ms', catalogLabel('think_time.limit_ms'), (
          <label>
            <span>{catalogLabel('think_time.limit_ms')}</span>
            <input className="settings-input" type="number" min={0} value={draft.think_time?.limit_ms ?? ''} onChange={event => patchThinkTime({ limit_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.limit_ms)} /><DurationHint valueMs={draft.think_time?.limit_ms} />
          </label>
        ))}
        {field('think_time.ignore', catalogLabel('think_time.ignore'), (
          <TriStateOverrideSelect
            label={catalogLabel('think_time.ignore')}
            hint={companionRail ? undefined : 'Bypass scripted think times.'}
            value={boolOverride('think_time.ignore')}
            inheritedValue={triInherited('think_time.ignore', Boolean(inheritedThink.ignore), Boolean(effectiveThink.ignore))}
            onChange={next => (next === undefined ? resetPaths('think_time.ignore') : patchThinkTime({ ignore: next }))}
          />
        ))}
      </div>
      {children}
    </>
  )
}
