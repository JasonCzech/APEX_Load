import { RUNTIME_CONFIG_FIELDS, runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import type { ScriptConfig } from '../types/scripts'

/** The catalog's config.jmeter rows, in catalog order. */
const JMETER_FIELD_PATHS = RUNTIME_CONFIG_FIELDS
  .map(field => field.path)
  .filter(path => path.startsWith('config.jmeter.'))

function readOnlyText(value: unknown): string {
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  if (value === null || value === undefined) return ''
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}

function formatDuration(seconds: number): string {
  if (seconds < 60) return `${seconds} s`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  return rest === 0 ? `${minutes} min` : `${minutes} min ${rest} s`
}

/**
 * The imported JMeter compatibility metadata and sampler rate schedules a
 * script carries, read-only: they come from the JMeter conversion and are
 * kept for scenario conversion, so Author shows them and never edits them.
 */
export function ImportedScheduleMetadata({ config }: { config: ScriptConfig }) {
  const jmeter = (config.jmeter ?? {}) as Record<string, unknown>
  const knownPaths = new Set(JMETER_FIELD_PATHS.map(path => path.slice('config.jmeter.'.length)))
  const jmeterRows = [
    ...JMETER_FIELD_PATHS.map(path => path.slice('config.jmeter.'.length)),
    ...Object.keys(jmeter).filter(key => !knownPaths.has(key)),
  ]
    .filter(key => jmeter[key] !== undefined && jmeter[key] !== '')
    .map(key => ({ key, label: runtimeConfigFieldDisplayLabel(`config.jmeter.${key}`) ?? key, value: readOnlyText(jmeter[key]) }))
  const schedules = config.sampler_schedules ?? []
  if (jmeterRows.length === 0 && schedules.length === 0) return null
  return (
    <div data-testid="readonly-schedule-metadata">
      {jmeterRows.length > 0 && (
        <dl className="runtime-readonly-list" aria-label="JMeter compatibility">
          {jmeterRows.map(row => (
            <div key={row.key} data-catalog-path={`config.jmeter.${row.key}`}>
              <dt>{row.label}</dt>
              <dd>{row.value}</dd>
            </div>
          ))}
        </dl>
      )}
      {schedules.length > 0 && (
        <dl className="runtime-readonly-list" aria-label={runtimeConfigFieldDisplayLabel('config.sampler_schedules')} data-catalog-path="config.sampler_schedules">
          {schedules.map((schedule, index) => {
            const segments = schedule.segments ?? []
            const totalSeconds = segments.reduce((sum, segment) => sum + (Number(segment.duration_seconds) || 0), 0)
            const rates = segments.flatMap(segment => [segment.start_rps, segment.end_rps]).filter(rate => Number.isFinite(rate))
            const rateRange = rates.length > 0 ? `, ${Math.min(...rates)}–${Math.max(...rates)} requests/s` : ''
            return (
              <div key={`${schedule.id}:${index}`}>
                <dt>{schedule.id || `Schedule ${index + 1}`}</dt>
                <dd>{`${segments.length} ${segments.length === 1 ? 'segment' : 'segments'}, ${formatDuration(totalSeconds)}${rateRange}`}</dd>
              </div>
            )
          })}
        </dl>
      )}
    </div>
  )
}
