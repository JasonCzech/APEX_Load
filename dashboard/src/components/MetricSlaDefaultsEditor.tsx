import { useRef, type ReactNode } from 'react'
import type { MetricSLA } from '../types/metricSla'
import type { MetricSlaCatalog } from '../hooks/api/useMetricSlaApi'
import EmptyState from './ux/EmptyState'
import MetricSlaFields, { type MetricSlaFieldAccessibility } from './MetricSlaFields'
import { MAX_METRIC_SLA_DEFAULTS, describeMetricSla, metricSlaSeverityLabel, newMetricSla } from './metricSlaModel'
import './MetricSlaEditor.css'

interface Props {
  defaults: MetricSLA[]
  onChange: (defaults: MetricSLA[]) => void
  /** Lets the page shift its touched-field indexes when a row is removed. */
  onRemove?: (index: number) => void
  /** What a monitored-metric SLA can name. Route latency works without it. */
  catalog?: MetricSlaCatalog
  catalogError?: string
  onRetryCatalog?: () => void
  /** Ids already stored: what those SLAs judge can no longer change. */
  savedIds: ReadonlySet<string>
  fieldAccessibility?: MetricSlaFieldAccessibility
  renderFieldIssues?: (field: string) => ReactNode
}

/**
 * Deployment-wide metric SLA defaults (Settings › Metric SLAs). Each default is
 * a native disclosure so a read-only viewer, whose fieldset is disabled, can
 * still open a row and read it.
 */
export default function MetricSlaDefaultsEditor({ defaults, onChange, onRemove, catalog, catalogError = '', onRetryCatalog, savedIds, fieldAccessibility, renderFieldIssues = () => null }: Props) {
  // Stable row keys: an index key would move a row's open state and half-typed filters to its neighbour on removal.
  const rowIds = useRef<number[]>([])
  const nextRowId = useRef(0)
  rowIds.current.length = Math.min(rowIds.current.length, defaults.length)
  while (rowIds.current.length < defaults.length) rowIds.current.push(nextRowId.current++)
  const atLimit = defaults.length >= MAX_METRIC_SLA_DEFAULTS
  const update = (index: number, patch: Partial<MetricSLA>) => onChange(defaults.map((sla, i) => (i === index ? { ...sla, ...patch } : sla)))
  const add = () => onChange([...defaults, newMetricSla()])
  const addButton = (
    <button type="button" className="btn btn-secondary btn-sm" onClick={add} disabled={atLimit} title={atLimit ? `Metric SLAs are limited to ${MAX_METRIC_SLA_DEFAULTS}.` : undefined}>Add metric SLA</button>
  )
  return (
    <div className="metric-sla-editor">
      {catalogError && (
        <p className="metric-sla-hint" role="status">
          Monitored metric suggestions could not be loaded; route latency metrics are still available. {catalogError}{' '}
          {onRetryCatalog && <button type="button" className="btn btn-ghost btn-sm" onClick={onRetryCatalog}>Retry</button>}
        </p>
      )}
      {renderFieldIssues('metric_slas.defaults')}
      {defaults.length === 0 ? (
        <EmptyState title="No metric SLAs yet." hint="Add a default to judge every run that reports the metric." action={addButton} compact />
      ) : (
        <>
          <ul className="metric-sla-list" aria-label="Metric SLA defaults">
            {defaults.map((sla, index) => {
              const field = `metric_slas.defaults.${index}`
              const name = `Metric SLA ${index + 1}`
              return (
                <li key={sla.id ? `id:${sla.id}` : `row:${rowIds.current[index]}`}>
                  <details className="metric-sla-row" data-setting-field={field} open={!sla.id || undefined}>
                    <summary>
                      <span className="metric-sla-row-sentence">{sla.name ? `${sla.name}: ` : ''}{describeMetricSla(sla)}</span>
                      <span className="metric-sla-chip">{metricSlaSeverityLabel(sla.severity)}</span>
                      {!sla.enabled && <span className="metric-sla-chip">Off</span>}
                      {sla.pack && <span className="metric-sla-chip">Pack {sla.pack}</span>}
                    </summary>
                    <div className="metric-sla-row-body">
                      <MetricSlaFields
                        sla={sla}
                        onChange={patch => update(index, patch)}
                        field={field}
                        name={name}
                        scope="default"
                        catalog={catalog}
                        lockIdentity={Boolean(sla.id) && savedIds.has(sla.id)}
                        fieldAccessibility={fieldAccessibility}
                        renderFieldIssues={renderFieldIssues}
                      />
                      <div className="metric-sla-row-actions">
                        <button type="button" className="btn btn-ghost btn-sm" aria-label={`Remove ${name.toLowerCase()}`} onClick={() => { rowIds.current.splice(index, 1); if (onRemove) onRemove(index); else onChange(defaults.filter((_, i) => i !== index)) }}>Remove</button>
                      </div>
                    </div>
                  </details>
                </li>
              )
            })}
          </ul>
          <div>{addButton}{atLimit && <span className="metric-sla-hint"> Metric SLAs are limited to {MAX_METRIC_SLA_DEFAULTS}.</span>}</div>
        </>
      )}
    </div>
  )
}
