import type { ReactNode } from 'react'

import type { ThinkTimeConfig } from '../types/scripts'
import { inheritedPlaceholder } from './runtimeFieldParsers'

const PERCENT_KEYS = ['min_percent', 'max_percent'] as const
const PERCENT_LABELS: Readonly<Record<(typeof PERCENT_KEYS)[number], string>> = {
  min_percent: 'Minimum recorded think time (%)',
  max_percent: 'Maximum recorded think time (%)',
}

/**
 * The random-percentage bounds. Erasing a bound unsets it (undefined), never 0.
 * On an override layer (`inherited` given) `value` is that layer's own think
 * time: an unset bound inherits and shows the inherited value as its
 * placeholder, and `renderField` wraps each bound with its badge and reset.
 */
export default function ThinkTimePercentageInputs({ value, onChange, disabled = false, inherited, renderField }: {
  value?: Partial<ThinkTimeConfig>
  onChange: (next: Partial<ThinkTimeConfig>) => void
  disabled?: boolean
  inherited?: Partial<ThinkTimeConfig>
  renderField?: (path: string, label: string, control: ReactNode) => ReactNode
}) {
  return <>{PERCENT_KEYS.map(key => {
    const label = PERCENT_LABELS[key]
    const control = <label key={key} data-catalog-path={`config.think_time.${key}`}>
      <span>{label}</span>
      <input className="settings-input" type="number" min={0} max={10000} step="any" disabled={disabled}
        value={value?.[key] ?? ''}
        placeholder={inherited ? inheritedPlaceholder(inherited[key]) : '0'}
        onChange={event => onChange({ [key]: event.target.value === '' ? undefined : Number(event.target.value) })} />
    </label>
    return renderField ? renderField(`think_time.${key}`, label, control) : control
  })}</>
}
