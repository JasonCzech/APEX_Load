import { useId, useRef, useState, type ReactNode } from 'react'
import type { MetricSLA } from '../types/metricSla'
import type { MetricSlaCatalog, MetricSlaSourceSummary } from '../hooks/api/useMetricSlaApi'
import MetricSlaDimensionFields from './MetricSlaDimensionFields'
import {
  DEFAULT_DEVICE_METRIC_SLA_MIN_COVERAGE_PCT,
  DEFAULT_METRIC_SLA_MIN_COVERAGE_PCT,
  DEVICE_METRICS,
  DEVICE_METRIC_SLA_DIMENSION,
  METRIC_SLA_COMPARATOR_OPTIONS,
  METRIC_SLA_SEVERITY_OPTIONS,
  METRIC_SLA_STATISTIC_OPTIONS,
  ROUTE_LATENCY_METRICS,
  metricSlaFilterValueLimit,
  metricSlaUnitSuffix,
} from './metricSlaModel'

export type MetricSlaFieldAccessibility = (field: string, descId?: string, ...companionFields: string[]) => {
  'aria-invalid'?: true
  'aria-describedby'?: string
  onBlur?: () => void
}

interface Props {
  sla: MetricSLA
  onChange: (patch: Partial<MetricSLA>) => void
  /** Field path of this SLA ("metric_slas.defaults.2"); issue lookups append the property. */
  field: string
  /** Names the SLA in accessible names ("Metric SLA 2"). */
  name: string
  /** A system default selects by metric and unit only; a scenario SLA may pin one monitor source. */
  scope: 'default' | 'scenario'
  catalog?: MetricSlaCatalog
  /** Scenario scope: the project's monitor sources, attached ones first. */
  sources?: readonly MetricSlaSourceSummary[]
  /** Scenario scope: which of those the scenario or run attaches (undefined when not known). */
  attachedSourceIds?: readonly string[]
  /** Whether monitored metrics can be judged at all (run monitoring is on for the project). */
  monitoringAvailable?: boolean
  /** The SLA is saved: what it judges (family, metric, unit) can no longer change. */
  lockIdentity?: boolean
  disabled?: boolean
  fieldAccessibility?: MetricSlaFieldAccessibility
  renderFieldIssues?: (field: string) => ReactNode
}

/** The device metrics that are running totals of events, which the crash gate judges. */
const DEVICE_COUNTER_METRICS: readonly string[] = ['app_crashes', 'app_not_responding']
/** The device metrics with no source on an iPad or iPhone. */
const ANDROID_ONLY_DEVICE_METRICS: readonly string[] = ['mem_pss_mb', 'mem_pss_growth_mb', 'cpu_pct', 'janky_frames_pct']

const optionalNumber = (value: string): number | undefined => {
  if (value.trim() === '') return undefined
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : Number.NaN
}

/** A blank number stays NaN (never 0) so clearing a field cannot silently save a limit of zero. */
const shown = (value: number | null | undefined) => (value === null || value === undefined || !Number.isFinite(value) ? '' : value)

interface Suggestion { metric: string; unit: string; label: string }

const list = <T,>(value: readonly T[] | undefined | null): readonly T[] => (Array.isArray(value) ? value : [])

/** Metrics an SLA can name: the pinned monitor's, else the attached monitors', then the fixed collector packs. */
function suggestions(catalog: MetricSlaCatalog | undefined, sources: readonly MetricSlaSourceSummary[], source: MetricSlaSourceSummary | undefined, attached: readonly string[] | undefined, pack: string | undefined): Suggestion[] {
  const out = new Map<string, Suggestion>()
  const add = (metric: string, unit: string, origin: string) => {
    const key = `${metric}\u0000${unit}`
    if (!out.has(key)) out.set(key, { metric, unit, label: `${unit ? `${unit} · ` : ''}${origin}` })
  }
  if (source) {
    list(source.metrics).forEach(entry => add(entry.metric, entry.unit, source.name || source.id))
    if (list(source.metrics).length > 0 || source.dynamic) return [...out.values()]
  } else {
    sources.filter(item => attached?.includes(item.id) && (!pack || item.pack === pack)).forEach(item => list(item.metrics).forEach(entry => add(entry.metric, entry.unit, item.name || item.id)))
  }
  list(catalog?.packs).filter(item => !pack || item.pack === pack).forEach(item => list(item.metrics).forEach(entry => add(entry.metric, entry.unit, item.pack)))
  return [...out.values()]
}

/**
 * The fields of one metric SLA, shared by the Settings defaults editor and the
 * scenario editor: what is judged (family, metric), how (statistic, comparison,
 * limit), what a breach does, and under "Evidence and window" the coverage,
 * offsets, pack and filters.
 */
export default function MetricSlaFields({ sla, onChange, field, name, scope, catalog, sources = [], attachedSourceIds, monitoringAvailable = true, lockIdentity = false, disabled = false, fieldAccessibility, renderFieldIssues = () => null }: Props) {
  const id = useId()
  // Without a host-provided hook, a field with an issue is still marked invalid for assistive technology.
  const access: MetricSlaFieldAccessibility = fieldAccessibility ?? (name => (renderFieldIssues(name) ? { 'aria-invalid': true } : {}))
  const routeMetrics = list(catalog?.route_latency).length ? list(catalog?.route_latency).map(entry => ({ metric: entry.metric, unit: entry.unit, displayName: entry.display_name || entry.metric })) : ROUTE_LATENCY_METRICS
  const deviceMetrics = list(catalog?.device).length ? list(catalog?.device).map(entry => ({ metric: entry.metric, unit: entry.unit, displayName: entry.display_name || entry.metric })) : DEVICE_METRICS
  // Route latency and device metrics come from a fixed catalogue, chosen from a list.
  const fixedMetrics = sla.family === 'network_latency' ? routeMetrics : sla.family === 'device' ? deviceMetrics : undefined
  const source = sources.find(item => item.id === sla.source_id)
  const monitorSuggestions = sla.family === 'monitor' ? suggestions(catalog, sources, source, attachedSourceIds, sla.pack) : []
  // The unit this editor filled in itself (never one the author typed), so only that one is replaced or cleared.
  const autoFilledUnit = useRef<string | null>(null)
  // Set once the author types in the unit field in this mount: such a unit is theirs even when it equals a catalogue unit.
  const unitTyped = useRef(false)
  const unitSuffix = metricSlaUnitSuffix(sla.unit)
  const packs = list(catalog?.packs)

  // "Exactly 0" and "at most 0" are the crash gate's limits. On any other metric they are limits no healthy run meets,
  // so they do not carry over: the form asks for a limit instead.
  const leavingCrashGate = (family: MetricSLA['family'], metric: string): Partial<MetricSLA> => {
    const gate = sla.family === 'device' && DEVICE_COUNTER_METRICS.includes(sla.metric) && (sla.comparator === 'eq' || sla.comparator === 'lte') && sla.threshold === 0
    return gate && !(family === 'device' && DEVICE_COUNTER_METRICS.includes(metric)) ? { comparator: 'lte', threshold: Number.NaN } : {}
  }
  const setFamily = (family: MetricSLA['family']) => {
    if (family === sla.family) return
    if (family === 'network_latency') return onChange({ ...leavingCrashGate(family, 'latency_ms'), family, metric: 'latency_ms', unit: 'ms', source_id: undefined, pack: undefined, dimensions: undefined })
    if (family === 'device') {
      // A device SLA starts as the crash gate; the stored series keep no minimum.
      return onChange({ family, metric: 'app_crashes', unit: 'count', source_id: undefined, pack: undefined, dimensions: undefined, statistic: 'max', comparator: 'eq', threshold: 0 })
    }
    onChange({ ...leavingCrashGate(family, ''), family, metric: '', unit: '', dimensions: undefined })
  }
  // Whether the SLA's metric and unit are exactly the one pair the catalogue declares for that metric.
  const currentSuggestions = monitorSuggestions.filter(item => item.metric === sla.metric)
  const catalogueUnit = currentSuggestions.length === 1 && currentSuggestions[0].unit === (sla.unit ?? '')
  // The unit is "ours" (from the catalogue, so free to follow what is judged) when it is empty, when this editor
  // filled it, or when the current metric and unit are exactly the catalogue's one pair and the author has not
  // typed the unit themselves. The last test also holds after a remount, when the ref has forgotten a fill.
  const unitIsOurs = () => (sla.unit ?? '') === '' || (sla.unit ?? '') === autoFilledUnit.current || (catalogueUnit && !unitTyped.current)
  // Changing the monitor or the pack changes which metrics are declared: a unit that is ours follows the new
  // declaration of the same metric, or is remembered as ours so the next metric choice can replace it.
  const scopePatch = (nextSource: MetricSlaSourceSummary | undefined, nextPack: string | undefined): Partial<MetricSLA> => {
    if (!unitIsOurs()) return {}
    const declared = suggestions(catalog, sources, nextSource, attachedSourceIds, nextPack).filter(item => item.metric === sla.metric)
    if (declared.length === 1) {
      autoFilledUnit.current = declared[0].unit
      return { unit: declared[0].unit }
    }
    autoFilledUnit.current = sla.unit ?? ''
    return {}
  }
  const setMonitorMetric = (metric: string) => {
    // Choosing a catalogue metric fills its unit; a free-typed name keeps the unit as typed.
    const matches = monitorSuggestions.filter(item => item.metric === metric)
    const unit = sla.unit ?? ''
    if (matches.length === 1 && unitIsOurs()) {
      autoFilledUnit.current = matches[0].unit
      unitTyped.current = false
      return onChange({ metric, unit: matches[0].unit })
    }
    // A catalogue unit does not carry over to a different metric; a unit the author typed stays.
    if (matches.length !== 1 && unit !== '' && unitIsOurs()) {
      autoFilledUnit.current = null
      return onChange({ metric, unit: '' })
    }
    onChange({ metric })
  }
  const text = (property: keyof MetricSLA) => `${field}.${property}`

  // A problem in a folded field must not stay hidden behind the disclosure.
  const advancedHasIssue = (['min_coverage_pct', 'start_offset_seconds', 'end_offset_seconds', 'pack', 'dimensions'] as const).some(property => Boolean(renderFieldIssues(text(property))))
  // Open while a folded field has an issue, and otherwise as the author left it: opening for an issue
  // latches, so it never closes under the author while they fix it.
  const [advancedOpen, setAdvancedOpen] = useState(false)
  if (advancedHasIssue && !advancedOpen) setAdvancedOpen(true)
  return (
    <div className="metric-sla-fields">
      <div className="metric-sla-field-grid">
        {lockIdentity ? (
          <div className="metric-sla-identity">
            <span className="metric-sla-field-label">Judges</span>
            <span>{sla.family === 'network_latency' ? 'Route latency' : sla.family === 'device' ? 'Device' : 'Monitored metric'} · {fixedMetrics ? (fixedMetrics.find(item => item.metric === sla.metric)?.displayName ?? sla.metric) : sla.metric}{unitSuffix ? ` (${unitSuffix})` : ''}</span>
            <span className="setting-desc">To judge a different metric, add a new SLA and remove this one.</span>
          </div>
        ) : (
          <>
            <label className="settings-inline-field" htmlFor={`${id}-family`}>
              <span>Family</span>
              <select id={`${id}-family`} {...access(text('family'))} aria-label={`${name} family`} className="settings-input settings-select" value={sla.family} disabled={disabled} onChange={event => setFamily(event.target.value as MetricSLA['family'])}>
                <option value="network_latency">Route latency</option>
                <option value="monitor" disabled={!monitoringAvailable && sla.family !== 'monitor'}>Monitored metric</option>
                <option value="device">Device</option>
              </select>
            </label>
            {fixedMetrics ? (
              <label className="settings-inline-field" htmlFor={`${id}-metric`}>
                <span>Metric</span>
                <select id={`${id}-metric`} {...access(text('metric'))} aria-label={`${name} metric`} className="settings-input settings-select" value={sla.metric} disabled={disabled} onChange={event => { const entry = fixedMetrics.find(item => item.metric === event.target.value); onChange({ ...leavingCrashGate(sla.family, event.target.value), metric: event.target.value, unit: entry?.unit ?? (sla.family === 'device' ? '' : 'ms') }) }}>
                  {!fixedMetrics.some(item => item.metric === sla.metric) && <option value={sla.metric}>{sla.metric || 'Choose a metric'}</option>}
                  {fixedMetrics.map(item => <option key={item.metric} value={item.metric}>{item.displayName}{sla.family === 'device' && ANDROID_ONLY_DEVICE_METRICS.includes(item.metric) ? ' (Android only)' : ''}</option>)}
                </select>
              </label>
            ) : (
              <>
                {scope === 'scenario' && (
                  <label className="settings-inline-field" htmlFor={`${id}-source`}>
                    <span>Monitor</span>
                    <select id={`${id}-source`} {...access(text('source_id'))} aria-label={`${name} monitor`} className="settings-input settings-select" value={sla.source_id ?? ''} disabled={disabled} onChange={event => onChange({ source_id: event.target.value || undefined, pack: undefined, ...scopePatch(sources.find(item => item.id === event.target.value), undefined) })}>
                      <option value="">Any attached monitor</option>
                      {sla.source_id && !source && <option value={sla.source_id}>{sla.source_id} (not in this project)</option>}
                      {sources.map(item => <option key={item.id} value={item.id}>{item.name || item.id}{attachedSourceIds && !attachedSourceIds.includes(item.id) ? ' (not attached)' : ''}</option>)}
                    </select>
                  </label>
                )}
                <label className="settings-inline-field metric-sla-metric-field" htmlFor={`${id}-metric`}>
                  <span>Metric</span>
                  <input id={`${id}-metric`} {...access(text('metric'))} aria-label={`${name} metric`} className="settings-input" list={`${id}-metrics`} value={sla.metric} disabled={disabled} maxLength={256} placeholder="For example cpu_usage" onChange={event => setMonitorMetric(event.target.value)} onBlur={event => { access(text('metric')).onBlur?.(); if (event.target.value !== event.target.value.trim()) setMonitorMetric(event.target.value.trim()) }} />
                  <datalist id={`${id}-metrics`}>{monitorSuggestions.map(item => <option key={`${item.metric}|${item.unit}`} value={item.metric}>{item.label}</option>)}</datalist>
                </label>
                <label className="settings-inline-field" htmlFor={`${id}-unit`}>
                  <span>Unit</span>
                  <input id={`${id}-unit`} {...access(text('unit'))} aria-label={`${name} unit`} className="settings-input metric-sla-unit-input" value={sla.unit ?? ''} disabled={disabled} maxLength={64} placeholder="None" onChange={event => { autoFilledUnit.current = null; unitTyped.current = true; onChange({ unit: event.target.value }) }} onBlur={event => { access(text('unit')).onBlur?.(); if (event.target.value !== event.target.value.trim()) onChange({ unit: event.target.value.trim() }) }} />
                </label>
              </>
            )}
          </>
        )}
        <label className="settings-inline-field" htmlFor={`${id}-statistic`}>
          <span>Statistic</span>
          <select id={`${id}-statistic`} {...access(text('statistic'))} aria-label={`${name} statistic`} className="settings-input settings-select" value={sla.statistic} disabled={disabled} onChange={event => onChange({ statistic: event.target.value as MetricSLA['statistic'] })}>
            {!METRIC_SLA_STATISTIC_OPTIONS.some(option => option.value === sla.statistic) && <option value={sla.statistic}>{sla.statistic || 'Choose'}</option>}
            {METRIC_SLA_STATISTIC_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
        <label className="settings-inline-field" htmlFor={`${id}-comparator`}>
          <span>Comparison</span>
          <select id={`${id}-comparator`} {...access(text('comparator'))} aria-label={`${name} comparison`} className="settings-input settings-select" value={sla.comparator} disabled={disabled} onChange={event => onChange({ comparator: event.target.value as MetricSLA['comparator'] })}>
            {METRIC_SLA_COMPARATOR_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
        <label className="settings-inline-field" htmlFor={`${id}-threshold`}>
          <span>Limit{unitSuffix ? ` (${unitSuffix})` : ''}</span>
          <input id={`${id}-threshold`} {...access(text('threshold'))} aria-label={`${name} limit${unitSuffix ? ` (${unitSuffix})` : ''}`} className="settings-input settings-input-number" type="number" step="any" value={shown(sla.threshold)} disabled={disabled} onChange={event => onChange({ threshold: optionalNumber(event.target.value) ?? Number.NaN })} />
        </label>
        <label className="settings-inline-field" htmlFor={`${id}-severity`}>
          <span>On breach</span>
          <select id={`${id}-severity`} {...access(text('severity'))} aria-label={`${name} on breach`} className="settings-input settings-select" value={sla.severity} disabled={disabled} onChange={event => onChange({ severity: event.target.value as MetricSLA['severity'] })}>
            {METRIC_SLA_SEVERITY_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
        <label className="settings-inline-field" htmlFor={`${id}-name`}>
          <span>Name (optional)</span>
          <input id={`${id}-name`} {...access(text('name'))} aria-label={`${name} name (optional)`} className="settings-input" value={sla.name ?? ''} disabled={disabled} maxLength={128} onChange={event => onChange({ name: event.target.value || undefined })} />
        </label>
        <label className="settings-inline-field metric-sla-enabled" htmlFor={`${id}-enabled`}>
          <span>Enabled</span>
          <input id={`${id}-enabled`} type="checkbox" aria-label={`${name} enabled`} checked={sla.enabled} disabled={disabled} onChange={event => onChange({ enabled: event.target.checked })} />
        </label>
      </div>
      {sla.family === 'monitor' && scope === 'default' && <p className="setting-desc">Applies to every run where an attached monitor reports this metric in this unit.</p>}
      {sla.family === 'network_latency' && <p className="setting-desc">Judged for each endpoint the run probes.</p>}
      {sla.family === 'device' && <p className="setting-desc">Judged for each device the run&apos;s device observers report (one series per device label); fails when any device fails. Memory, memory growth, CPU and janky frames are measured on Android only: an iPad or iPhone never reports them, so a run with such a rule set to fail the run cannot pass for that device. Crashes and not-responding events are running totals from the window start; judge them by maximum. Not-responding events: on an iPad or iPhone this counts only on your own Appium server, when the script turns the freeze check on (see the guide). Zero then means that no freeze of about 5 s was seen while a step looked. Otherwise it is not measured and never passes. Device series judge average or maximum only.</p>}
      {(['family', 'metric', 'unit', 'source_id', 'statistic', 'comparator', 'threshold', 'severity', 'name', 'id'] as const).map(property => <span key={property}>{renderFieldIssues(text(property))}</span>)}
      <details className="metric-sla-advanced" open={advancedOpen || advancedHasIssue} onToggle={event => { const element = event.currentTarget as HTMLDetailsElement; if (!element.open && advancedHasIssue) { element.open = true; return } if (element.open !== advancedOpen) setAdvancedOpen(element.open) }}>
        <summary>Evidence and window</summary>
        <div className="metric-sla-field-grid">
          <label className="settings-inline-field" htmlFor={`${id}-coverage`}>
            <span>Minimum coverage (%)</span>
            <input id={`${id}-coverage`} {...access(text('min_coverage_pct'))} aria-label={`${name} minimum coverage (%)`} className="settings-input settings-input-number" type="number" min={1} max={100} step="any" placeholder={String(sla.family === 'device' ? DEFAULT_DEVICE_METRIC_SLA_MIN_COVERAGE_PCT : DEFAULT_METRIC_SLA_MIN_COVERAGE_PCT)} value={sla.min_coverage_pct ? shown(sla.min_coverage_pct) : ''} disabled={disabled} onChange={event => { const next = optionalNumber(event.target.value); onChange({ min_coverage_pct: next === 0 ? undefined : next }) }} />
          </label>
          <label className="settings-inline-field" htmlFor={`${id}-start`}>
            <span>Start offset (s)</span>
            <input id={`${id}-start`} {...access(text('start_offset_seconds'))} aria-label={`${name} start offset (s)`} className="settings-input settings-input-number" type="number" min={0} step={1} placeholder="0" value={sla.start_offset_seconds ? shown(sla.start_offset_seconds) : ''} disabled={disabled} onChange={event => onChange({ start_offset_seconds: optionalNumber(event.target.value) })} />
          </label>
          <label className="settings-inline-field" htmlFor={`${id}-end`}>
            <span>End offset (s)</span>
            <input id={`${id}-end`} {...access(text('end_offset_seconds'))} aria-label={`${name} end offset (s)`} className="settings-input settings-input-number" type="number" min={1} step={1} placeholder="Run end" value={shown(sla.end_offset_seconds)} disabled={disabled} onChange={event => onChange({ end_offset_seconds: optionalNumber(event.target.value) })} />
          </label>
          {sla.family === 'monitor' && (
            <label className="settings-inline-field" htmlFor={`${id}-pack`}>
              <span>Monitor pack</span>
              <select id={`${id}-pack`} {...access(text('pack'))} aria-label={`${name} monitor pack`} className="settings-input settings-select" value={sla.pack ?? ''} disabled={disabled} onChange={event => onChange({ pack: event.target.value || undefined, ...scopePatch(source, event.target.value || undefined) })}>
                <option value="">Any pack</option>
                {sla.pack && !packs.some(item => item.pack === sla.pack) && <option value={sla.pack}>{sla.pack}</option>}
                {packs.map(item => <option key={item.pack} value={item.pack}>{item.pack}</option>)}
              </select>
            </label>
          )}
        </div>
        <p className="setting-desc">Coverage is the share of the window with evidence; below the minimum the SLA is not evaluated. Offsets are seconds from the start of load.</p>
        <MetricSlaDimensionFields value={sla.dimensions} onChange={dimensions => onChange({ dimensions })} knownKeys={sla.family === 'network_latency' ? ['target', 'endpoint'] : sla.family === 'device' ? [DEVICE_METRIC_SLA_DIMENSION] : []} name={name} disabled={disabled} valueLimit={key => metricSlaFilterValueLimit(sla.family, key)} />
        {(['min_coverage_pct', 'start_offset_seconds', 'end_offset_seconds', 'pack', 'dimensions'] as const).map(property => <span key={property}>{renderFieldIssues(text(property))}</span>)}
      </details>
    </div>
  )
}
