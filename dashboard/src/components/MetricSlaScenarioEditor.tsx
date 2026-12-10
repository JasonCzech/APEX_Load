import { useEffect, useId, useMemo, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { MetricSLA, MetricSLAConfig, MetricSLAOverride } from '../types/metricSla'
import type { MonitorBinding, MonitorRule } from '../types/runMonitoring'
import MetricSlaFields from './MetricSlaFields'
import MonitorRuleEditor from './MonitorRuleEditor'
import LoadingState from './ux/LoadingState'
import { useMetricSlaCatalog } from './useMetricSlaCatalog'
import {
  MAX_METRIC_SLA_ADDITIONAL,
  METRIC_SLA_COMPARATOR_OPTIONS,
  METRIC_SLA_SEVERITY_OPTIONS,
  applyMetricSlaOverride,
  describeMetricSla,
  metricSlaApplicability,
  metricSlaDefaultLimitText,
  metricSlaOverrideChoice,
  metricSlaOverrideForChoice,
  metricSlaSeverityLabel,
  metricSlaUnitSuffix,
  newMetricSla,
  sameMetricSlaConfig,
  sameMetricSlaValue,
  newMetricSlaId,
  validateMetricSlas,
  type MetricSlaOverrideChoice,
} from './metricSlaModel'
import './MetricSlaEditor.css'

/** The two goal-config fields this editor owns, as one draft so a host wires a single state. */
export interface MetricSlaDraft {
  metric_slas?: MetricSLAConfig
  monitor_rules?: MonitorRule[]
}

interface Props {
  projectId?: string
  /** A saved scenario: its monitor bindings are loaded for the hints when `attachedSourceIds` is not given. */
  scenarioId?: string
  value: MetricSlaDraft
  onChange: (value: MetricSlaDraft) => void
  /** 'scenario' edits what a scenario saves; 'run' edits one run's copy of it. */
  surface: 'scenario' | 'run'
  /** Run surface: the scenario's saved layer, to mark and undo what this run changed. */
  inheritedValue?: MetricSlaDraft
  /** The monitors the scenario or run attaches; undefined when not known yet. */
  attachedSourceIds?: readonly string[]
  canEdit?: boolean
  /** Jumps to where monitors are attached. */
  onOpenMonitors?: () => void
}


/**
 * Metric SLAs of a scenario (or of one run): which system defaults it keeps,
 * overrides or turns off, the SLAs it adds, and its provider-pinned ones.
 * Validation is pure (validateGoalConfig), so this editor may unmount freely.
 */
export default function MetricSlaScenarioEditor({ projectId, scenarioId, value, onChange, surface, inheritedValue, attachedSourceIds, canEdit = true, onOpenMonitors }: Props) {
  const catalog = useMetricSlaCatalog(projectId)
  const subject = surface === 'run' ? 'this run' : 'this scenario'
  const editorId = useId()
  const [savedBindings, setSavedBindings] = useState<string[] | undefined>()
  const monitoringEnabled = catalog.data?.monitoring_enabled
  useEffect(() => {
    setSavedBindings(undefined)
    if (attachedSourceIds !== undefined || !scenarioId || monitoringEnabled !== true) return
    const controller = new AbortController()
    void request<{ sources: MonitorBinding[] }>(`/scenarios/${encodeURIComponent(scenarioId)}/monitor-bindings`, { signal: controller.signal })
      .then(result => { if (!controller.signal.aborted) setSavedBindings((result.sources || []).map(binding => binding.source_id)) })
      .catch(() => {})
    return () => controller.abort()
  }, [attachedSourceIds, monitoringEnabled, scenarioId])
  const attached = attachedSourceIds ?? savedBindings

  const config = value.metric_slas ?? {}
  const overrides = config.overrides ?? {}
  const additional = config.additional ?? []
  const pinned = value.monitor_rules ?? []
  // A response of an unexpected shape is treated as empty rather than trusted.
  const allDefaults = useMemo(() => (Array.isArray(catalog.data?.defaults) ? catalog.data.defaults : []) as MetricSLA[], [catalog.data])
  const defaults = useMemo(() => allDefaults.filter(sla => sla.enabled), [allDefaults])
  // Attached monitors first: they are the ones a new SLA can be judged from.
  const sources = useMemo(() => {
    const all = Array.isArray(catalog.data?.sources) ? catalog.data.sources : []
    return [...all].sort((a, b) => Number(attached?.includes(b.id) ?? false) - Number(attached?.includes(a.id) ?? false))
  }, [attached, catalog.data])
  const orphaned = catalog.data ? Object.keys(overrides).filter(id => !allDefaults.some(sla => sla.id === id)) : []
  const issues = validateMetricSlas(additional, { prefix: 'metric_slas.additional', limit: MAX_METRIC_SLA_ADDITIONAL, scope: 'scenario' })
  const issuesFor = (field: string) => {
    const messages = issues.filter(issue => issue.field === field).map(issue => issue.message)
    return messages.length ? <span role="alert" className="field-error">{messages.join(' ')}</span> : null
  }

  // Empty containers are never written, so adding and then removing something leaves the layer as it was.
  const writeConfig = (next: MetricSLAConfig) => {
    const cleaned: MetricSLAConfig = {
      ...(Object.keys(next.overrides ?? {}).length ? { overrides: next.overrides } : {}),
      ...((next.additional ?? []).length ? { additional: next.additional } : {}),
    }
    onChange({ ...value, metric_slas: Object.keys(cleaned).length ? cleaned : undefined })
  }
  const setOverride = (id: string, override: MetricSLAOverride | undefined) => {
    const next = { ...overrides }
    if (override) next[id] = override
    else delete next[id]
    writeConfig({ ...config, overrides: next })
  }
  const setAdditional = (next: MetricSLA[]) => writeConfig({ ...config, additional: next })
  const hint = (sla: MetricSLA, owner: 'default' | 'scenario' = 'default') => metricSlaApplicability(sla, { sources, sourcesLoaded: catalog.data !== undefined, attachedSourceIds: attached, monitoringEnabled, subject, owner })
  const changedForRun = (current: unknown, inherited: unknown) => surface === 'run' && inheritedValue !== undefined && !sameMetricSlaValue(current, inherited)
  const runChanged = surface === 'run' && inheritedValue !== undefined && (!sameMetricSlaConfig(value.metric_slas, inheritedValue.metric_slas) || !sameMetricSlaValue(value.monitor_rules?.length ? value.monitor_rules : null, inheritedValue.monitor_rules?.length ? inheritedValue.monitor_rules : null))
  const notApplicableCount = defaults.filter(sla => metricSlaOverrideChoice(overrides[sla.id]) !== 'off' && ['not_applicable', 'unit_mismatch'].includes(hint(applyMetricSlaOverride(sla, overrides[sla.id])).state)).length

  return (
    <fieldset className="run-monitor-controls metric-sla-editor" disabled={!canEdit} aria-label="Metric SLAs" data-scenario-field="run.metric_slas">
      <legend>Metric SLAs</legend>
      <p>Pass/fail limits on route latency and monitored metrics, judged when the run ends and shown in the run report. They never alert or stop a run.</p>
      {runChanged && (
        <p className="metric-sla-hint">
          <span className="metric-sla-chip">Changed for this run</span>{' '}
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => onChange({ ...value, metric_slas: inheritedValue?.metric_slas, monitor_rules: inheritedValue?.monitor_rules })}>Reset to scenario settings</button>
        </p>
      )}

      <h4 className="metric-sla-group-title">System defaults</h4>
      {!projectId ? <p className="metric-sla-hint">Choose a project to see the system defaults.</p>
        : catalog.loading ? <LoadingState what="metric SLAs" inline />
          : catalog.error ? <p className="metric-sla-hint"><span role="alert">{catalog.error}</span> <button type="button" className="btn btn-ghost btn-sm" onClick={catalog.retry}>Retry</button></p>
            : defaults.length === 0 ? <p className="metric-sla-hint">No system defaults apply to {subject}. An administrator sets them in Settings › Metric SLAs.</p>
              : (
                <ul className="metric-sla-list" aria-label="System default metric SLAs">
                  {defaults.map((base, index) => {
                    const override = overrides[base.id]
                    const choice = metricSlaOverrideChoice(override)
                    const effective = applyMetricSlaOverride(base, override)
                    const name = `Default ${index + 1}`
                    const unit = metricSlaUnitSuffix(base.unit)
                    const applicability = hint(effective)
                    return (
                      <li key={base.id} className="metric-sla-default-row" data-metric-sla-default={base.id}>
                        <span className="metric-sla-row-sentence">{base.name ? `${base.name}: ` : ''}{describeMetricSla(effective)}</span>
                        <span className="metric-sla-chip">{choice === 'off' ? `Off in ${subject}` : choice === 'override' ? `Overridden in ${subject}` : 'System default'}</span>
                        {changedForRun(override, inheritedValue?.metric_slas?.overrides?.[base.id]) && <span className="metric-sla-chip">Changed for this run</span>}
                        <label className="settings-inline-field">
                          <span className="sr-only">{name}: {describeMetricSla(base)}</span>
                          <select aria-label={`${describeMetricSla(base)}: use, override or turn off`} className="settings-input settings-select" value={choice} onChange={event => setOverride(base.id, metricSlaOverrideForChoice(event.target.value as MetricSlaOverrideChoice, base, override))}>
                            <option value="default">Use default</option>
                            <option value="override">Override</option>
                            <option value="off">Off</option>
                          </select>
                        </label>
                        {choice === 'override' && (
                          <div className="metric-sla-override-fields">
                            <label className="settings-inline-field">
                              <span>Comparison</span>
                              <select aria-label={`${name} override comparison`} className="settings-input settings-select" value={effective.comparator} onChange={event => setOverride(base.id, { ...override, comparator: event.target.value as MetricSLA['comparator'] })}>
                                {METRIC_SLA_COMPARATOR_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                              </select>
                            </label>
                            <label className="settings-inline-field">
                              <span>Limit{unit ? ` (${unit})` : ''}</span>
                              <input aria-label={`${name} override limit${unit ? ` (${unit})` : ''}`} className="settings-input settings-input-number" type="number" step="any" value={Number.isFinite(effective.threshold) ? effective.threshold : ''} aria-invalid={!Number.isFinite(effective.threshold) || undefined} aria-describedby={!Number.isFinite(effective.threshold) ? `${editorId}-override-${index}` : undefined} onChange={event => setOverride(base.id, { ...override, threshold: event.target.value.trim() === '' ? Number.NaN : Number(event.target.value) })} />
                            </label>
                            <label className="settings-inline-field">
                              <span>On breach</span>
                              <select aria-label={`${name} override on breach`} className="settings-input settings-select" value={effective.severity} onChange={event => setOverride(base.id, { ...override, severity: event.target.value as MetricSLA['severity'] })}>
                                {METRIC_SLA_SEVERITY_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                              </select>
                            </label>
                            <span className="metric-sla-hint">Default: {metricSlaDefaultLimitText(base)}</span>
                            {!Number.isFinite(effective.threshold) && <span id={`${editorId}-override-${index}`} role="alert" className="field-error">Enter a limit.</span>}
                          </div>
                        )}
                        {choice !== 'off' && <span className="metric-sla-hint" style={{ flexBasis: '100%' }}>{applicability.text}</span>}
                      </li>
                    )
                  })}
                </ul>
              )}
      {notApplicableCount > 0 && monitoringEnabled !== false && <p className="metric-sla-hint">{notApplicableCount} {notApplicableCount === 1 ? 'default does' : 'defaults do'} not apply to {subject} with the monitors attached now.{onOpenMonitors && <> <button type="button" className="btn btn-ghost btn-sm" onClick={onOpenMonitors}>Review monitors</button></>}</p>}
      {orphaned.map(id => (
        <p key={id} className="metric-sla-default-row">
          <span className="metric-sla-row-sentence">{id}</span>
          <span className="metric-sla-chip">Default removed</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setOverride(id, undefined)}>Remove override</button>
        </p>
      ))}

      <h4 className="metric-sla-group-title">{surface === 'run' ? 'Metric SLAs for this run' : 'Scenario metric SLAs'}</h4>
      {catalog.data && monitoringEnabled === false && <p className="metric-sla-hint">Run monitoring is off for this project, so only route latency can be judged.</p>}
      {additional.length === 0 ? <p className="metric-sla-hint">No metric SLAs of its own yet.</p> : (
        <ul className="metric-sla-list" aria-label={surface === 'run' ? 'Metric SLAs for this run' : 'Scenario metric SLAs'}>
          {additional.map((sla, index) => {
            const name = `Metric SLA ${index + 1}`
            const field = `metric_slas.additional.${index}`
            return (
              <li key={sla.id || index}>
                <details className="metric-sla-row" data-scenario-row-index={index} open>
                  <summary>
                    <span className="metric-sla-row-sentence">{sla.name ? `${sla.name}: ` : ''}{describeMetricSla(sla)}</span>
                    <span className="metric-sla-chip">{metricSlaSeverityLabel(sla.severity)}</span>
                    {!sla.enabled && <span className="metric-sla-chip">Off</span>}
                    {changedForRun(sla, inheritedValue?.metric_slas?.additional?.find(item => item.id === sla.id)) && <span className="metric-sla-chip">Changed for this run</span>}
                  </summary>
                  <div className="metric-sla-row-body">
                    <MetricSlaFields
                      sla={sla}
                      onChange={patch => setAdditional(additional.map((item, i) => (i === index ? { ...item, ...patch } : item)))}
                      field={field}
                      name={name}
                      scope="scenario"
                      catalog={catalog.data?.catalog}
                      sources={sources}
                      attachedSourceIds={attached}
                      monitoringAvailable={monitoringEnabled !== false}
                      disabled={!canEdit}
                      renderFieldIssues={issuesFor}
                    />
                    <p className="metric-sla-hint">{hint(sla, 'scenario').text}</p>
                    <div className="metric-sla-row-actions">
                      <button type="button" className="btn btn-ghost btn-sm" aria-label={`Remove ${name.toLowerCase()}`} onClick={() => setAdditional(additional.filter((_, i) => i !== index))}>Remove</button>
                    </div>
                  </div>
                </details>
              </li>
            )
          })}
        </ul>
      )}
      {issuesFor('metric_slas.additional')}
      <div>
        <button type="button" className="btn btn-secondary btn-sm" disabled={additional.length >= MAX_METRIC_SLA_ADDITIONAL} onClick={() => setAdditional([...additional, newMetricSla(newMetricSlaId())])}>Add metric SLA</button>
      </div>

      <details className="metric-sla-advanced" open={pinned.length > 0 || undefined}>
        <summary>Provider-pinned metric SLAs{pinned.length > 0 ? ` (${pinned.length})` : ''}</summary>
        <p className="metric-sla-hint">For limits that need one provider&apos;s own evaluation: an exact series, an exact terminal window, a total or sample freshness.</p>
        <MonitorRuleEditor projectId={projectId} value={pinned} canEdit={canEdit} onChange={rules => onChange({ ...value, monitor_rules: rules })} />
        {/* The pinned editor lists Dynatrace, Prometheus and Elastic sources only, and shows nothing without one. */}
        {catalog.data && pinned.length === 0 && !sources.some(source => source.enabled && ['dynatrace', 'prometheus-query', 'elastic'].includes(source.pack)) && <p className="metric-sla-hint">This project has no Dynatrace, Prometheus or Elastic monitor source to pin an SLA to.{onOpenMonitors && <> <button type="button" className="btn btn-ghost btn-sm" onClick={onOpenMonitors}>Open monitoring</button></>}</p>}
      </details>
    </fieldset>
  )
}
