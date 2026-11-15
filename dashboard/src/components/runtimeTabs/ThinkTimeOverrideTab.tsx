import type { ReactNode } from 'react'

import type { RuntimeSettingsOverride } from '../../types'
import { THINK_TIME_DISTRIBUTION_OPTIONS, THINK_TIME_TYPE_OPTIONS } from '../runtime-settings/scenarioOverrideOptions'
import { editorRuntimeFieldLabel as catalogLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { inheritLabel, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { applyRuntimeOverrideEdit, resetOverrideField, setOverrideField } from '../runtimeSettingsModel'
import ThinkTimeMultiplierInput from '../ThinkTimeMultiplierInput'
import ThinkTimePercentageInputs from '../ThinkTimePercentageInputs'
import {
  canonicalThinkTimeType,
  normalizeThinkTimeMultiplier,
  thinkTimeConfigForType,
  thinkTimeUsesBounds,
  thinkTimeUsesMean,
  thinkTimeUsesStdDeviation,
} from '../thinkTimeConfig'
import { hasRuntimeOverrideValue as hasValue, type RuntimeOverrideTabContext } from './runtimeOverrideTabContext'
import { DurationHint } from '../MillisecondsInput'

type ThinkTimeSettings = NonNullable<RuntimeSettingsOverride['think_time']>

/**
 * The leaves that belong to the think time type, which Distribution: Inherit
 * returns to inherited. The multiplier, limit and ignore leaves apply to every
 * type and keep their own reset actions; the random distribution is reset only
 * where the type change forced it (see thinkTimeTypeResetPaths).
 */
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
  const { row, draft, commit, editSection, resetPaths, overridden, overrideValue, field } = ctx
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

  // Distribution: Inherit resets the type leaves. A type change forced the
  // random distribution when it cleared it (an explicit empty) or paired it with
  // the exponential type; a distribution the user chose on its own is kept.
  const thinkTimeTypeResetPaths = (): string[] => {
    const paths: string[] = [...THINK_TIME_TYPE_PATHS]
    if (overridden('think_time.distribution')) {
      const distribution = String(overrideValue('think_time.distribution') ?? '').trim().toLowerCase()
      const type = canonicalThinkTimeType(String(overrideValue('think_time.type') ?? ''))
      if (distribution === '' || (distribution === 'exponential' && type === 'exponential')) paths.push('think_time.distribution')
    }
    return paths
  }
  return (
    <>
      <div className="scenario-browser-grid">
        {field('think_time.type', catalogLabel('think_time.type'), (
          <label>
            <span>{catalogLabel('think_time.type')}</span>
            <select
              className="settings-input"
              value={effectiveThink.ignore ? '' : canonicalThinkTimeType(draft.think_time?.type)}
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
              <option value="">{inheritLabel(inheritedThink.type, THINK_TIME_TYPE_OPTIONS)}</option>
              {THINK_TIME_TYPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ), false, () => resetPaths(...thinkTimeTypeResetPaths()))}
        {field('think_time.distribution', catalogLabel('think_time.distribution'), (
          <label>
            <span>{catalogLabel('think_time.distribution')}</span>
            <select
              className="settings-input"
              value={overridden('think_time.distribution') ? String(overrideValue('think_time.distribution') ?? '') : ''}
              disabled={Boolean(effectiveThink.ignore)}
              onChange={event => (event.target.value ? patchThinkTime({ distribution: event.target.value } as Partial<ThinkTimeSettings>) : resetPaths('think_time.distribution'))}
            >
              <option value="">Inherit ({THINK_TIME_DISTRIBUTION_OPTIONS.find(option => option.value === ((inheritedThink as { distribution?: string }).distribution || 'uniform'))?.label ?? (inheritedThink as { distribution?: string }).distribution})</option>
              {THINK_TIME_DISTRIBUTION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {effectiveThink.type === 'random_percentage' && <ThinkTimePercentageInputs value={effectiveThink} disabled={Boolean(effectiveThink.ignore)} onChange={patchThinkTime} />}
        {thinkTimeUsesMean(effectiveThink.type) && field('think_time.mean_ms', catalogLabel('think_time.mean_ms'), (
          <label>
            <span>{catalogLabel('think_time.mean_ms')}</span>
            <input className="settings-input" type="number" min={0} value={draft.think_time?.mean_ms ?? ''} disabled={Boolean(effectiveThink.ignore)} onChange={event => patchThinkTime({ mean_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.mean_ms)} /><DurationHint valueMs={draft.think_time?.mean_ms} />
          </label>
        ))}
        {thinkTimeUsesStdDeviation(effectiveThink.type) && field('think_time.std_ms', catalogLabel('think_time.std_ms'), (
          <label>
            <span>{catalogLabel('think_time.std_ms')}</span>
            <input className="settings-input" type="number" min={0} value={draft.think_time?.std_ms ?? ''} onChange={event => patchThinkTime({ std_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.std_ms)} /><DurationHint valueMs={draft.think_time?.std_ms} />
          </label>
        ))}
        {thinkTimeUsesBounds(effectiveThink.type) && (
          <>
            {field('think_time.min_ms', catalogLabel('think_time.min_ms'), (
              <label>
                <span>{catalogLabel('think_time.min_ms')}</span>
                <input className="settings-input" type="number" min={0} value={draft.think_time?.min_ms ?? ''} onChange={event => patchThinkTime({ min_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.min_ms)} /><DurationHint valueMs={draft.think_time?.min_ms} />
              </label>
            ))}
            {field('think_time.max_ms', catalogLabel('think_time.max_ms'), (
              <label>
                <span>{catalogLabel('think_time.max_ms')}</span>
                <input className="settings-input" type="number" min={0} value={draft.think_time?.max_ms ?? ''} onChange={event => patchThinkTime({ max_ms: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder={inh(inheritedThink.max_ms)} /><DurationHint valueMs={draft.think_time?.max_ms} />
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
      </div>
      <div className="scenario-option-grid">
        <label className={`scenario-option-card ${effectiveThink.ignore ? 'selected' : ''}`}>
          <input
            type="checkbox"
            checked={Boolean(effectiveThink.ignore)}
            onChange={event => patchThinkTime({ ignore: event.target.checked })}
          />
          <div><strong>Ignore think time</strong><span>Bypass scripted think times.</span></div>
        </label>
      </div>
      {children}
    </>
  )
}
