import type { ScriptResultsConfig } from '../types/scripts'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'

type Rule = NonNullable<ScriptResultsConfig['property_analytics']>[number]

export default function PropertyAnalyticsFields({ value = [], onChange }: { value?: Rule[]; onChange: (value: Rule[]) => void }) {
  const companionRail = useRuntimeCompanionRail()
  const patch = (index: number, update: Partial<Rule>) => onChange(value.map((item, i) => (i === index ? { ...item, ...update } : item)))
  return (
    <fieldset className="property-analytics-fieldset runtime-diagnostic-card" data-catalog-path="config.results.property_analytics">
      <legend>Response property analytics</legend>
      {!companionRail && (
        <p className="form-hint">
          Promote only non-sensitive categories. Approved values are retained as labels; other values aggregate into “other” and absent extractions into “missing”. Maximum four properties and sixteen categories each.
        </p>
      )}
      {value.map((rule, index) => (
        <div key={index} className="property-analytics-row">
          <label>
            <span>Property name</span>
            <input className="settings-input" maxLength={64} value={rule.name} onChange={event => patch(index, { name: event.target.value })} />
          </label>
          <label>
            <span>Extraction key</span>
            <input className="settings-input" maxLength={64} value={rule.extraction} onChange={event => patch(index, { extraction: event.target.value })} />
          </label>
          <label>
            <span>Approved categories (comma separated)</span>
            <input className="settings-input" maxLength={1039} value={rule.values.join(',')} onChange={event => patch(index, { values: event.target.value.split(',').map(item => item.trim()) })} />
          </label>
          <button
            type="button"
            className="btn btn-secondary btn-sm property-analytics-remove"
            aria-label={rule.name.trim() ? `Remove property ${index + 1} (${rule.name.trim()})` : undefined}
            onClick={() => onChange(value.filter((_, i) => i !== index))}
          >
            Remove property {index + 1}
          </button>
        </div>
      ))}
      <div className="property-analytics-actions">
        <button type="button" className="btn btn-secondary btn-sm" disabled={value.length >= 4} onClick={() => onChange([...value, { name: '', extraction: '', values: [] }])}>
          Promote extraction
        </button>
      </div>
    </fieldset>
  )
}
