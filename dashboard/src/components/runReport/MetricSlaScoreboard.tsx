import { Fragment, useId, useMemo, useState } from 'react'

import type { MetricSLAResult, MetricSLAStatus } from '../../types/metricSla'
import {
  formatMetricSlaCoverage,
  formatMetricSlaValue,
  metricSlaLimitText,
  metricSlaLiveStatusLabel,
  metricSlaNotApplicableText,
  metricSlaOriginLabel,
  metricSlaScopeText,
  metricSlaSentence,
  metricSlaSeriesLabel,
  metricSlaSeriesNote,
  metricSlaSeriesSummary,
  metricSlaSeverityLabel,
  metricSlaStatusRank,
  normalizeMetricSlaStatus,
} from '../metricSlaModel'
import { metricSlaStatusKind, slaStatusLabel } from './metricVocabulary'
import './MetricSlaScoreboard.css'

/**
 * A metric SLA's status in the page's one SLA vocabulary: a warning-only limit
 * that was missed reads as such, not as a near pass.
 */
function metricSlaResultLabel(status: string | undefined): string {
  return slaStatusLabel(metricSlaStatusKind(status), { warningOnly: true })
}

type ResultFilter = 'all' | Exclude<MetricSLAStatus, 'not_applicable'>
type SortKey = 'result' | 'name'
type SortDir = 'asc' | 'desc'

const RESULT_FILTERS: readonly ResultFilter[] = ['all', 'fail', 'warning', 'not_evaluated', 'pass']

interface Props {
  results: readonly MetricSLAResult[] | null | undefined
  /** The archive view's form: no controls, severity and origin folded into the second line. */
  compact?: boolean
  reportFocus?: string
  selectedId?: string
  onSelect?: (result: MetricSLAResult) => void
}

export function MetricSlaStatus({ status, live = false }: { status: string | undefined; live?: boolean }) {
  const normalized = normalizeMetricSlaStatus(status)
  return (
    <span className={`metric-sla-status metric-sla-status-${normalized}`}>
      <span className="sr-only">SLA status: </span>
      {live ? metricSlaLiveStatusLabel(normalized) : metricSlaResultLabel(normalized)}
    </span>
  )
}

/** The judged series of one metric SLA. `live` words each status as provisional. */
export function MetricSlaSeriesTable({ result, id, live = false }: { result: MetricSLAResult; id: string; live?: boolean }) {
  const series = result.series ?? []
  const note = metricSlaSeriesNote(result)
  const unit = result.unit || result.sla.unit
  return (
    <div id={id}>
      {series.length > 0 ? (
        <table className="metric-sla-series-table" data-table-pagination="off">
          <caption className="sr-only">Series judged for {metricSlaSentence(result.sla)}</caption>
          <thead>
            <tr>
              <th scope="col">Series</th>
              <th scope="col">{live ? 'Observed so far' : 'Observed'}</th>
              <th scope="col">Coverage</th>
              <th scope="col">Samples</th>
              <th scope="col">{live ? 'Status so far' : 'Result'}</th>
            </tr>
          </thead>
          <tbody>
            {series.map((item, index) => (
              <tr key={`${metricSlaSeriesLabel(item)}-${index}`}>
                <td>
                  {metricSlaSeriesLabel(item)}
                  {item.message && <span className="metric-sla-secondary">{item.message}</span>}
                </td>
                <td>{formatMetricSlaValue(item.observed, unit)}</td>
                <td>{formatMetricSlaCoverage(item.coverage_pct)}</td>
                <td>{item.samples}</td>
                <td><MetricSlaStatus status={item.status} live={live} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        <p className="metric-sla-secondary">No series were judged.</p>
      )}
      {note && <p className="metric-sla-secondary">{note}</p>}
    </div>
  )
}

export default function MetricSlaScoreboard({
  results,
  compact = false,
  reportFocus = 'metric-slas',
  selectedId,
  onSelect,
}: Props) {
  const idPrefix = useId()
  const [resultFilter, setResultFilter] = useState<ResultFilter>('all')
  const [textFilter, setTextFilter] = useState('')
  const [sortKey, setSortKey] = useState<SortKey>('result')
  const [sortDir, setSortDir] = useState<SortDir>('asc')
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set())

  const all = useMemo(() => results ?? [], [results])
  const judged = useMemo(
    () => all.map((result, index) => ({ result, index })).filter(item => normalizeMetricSlaStatus(item.result.status) !== 'not_applicable'),
    [all],
  )
  const notApplicable = useMemo(() => all.filter(result => normalizeMetricSlaStatus(result.status) === 'not_applicable'), [all])

  const rows = useMemo(() => {
    const needle = textFilter.trim().toLowerCase()
    const factor = sortDir === 'asc' ? 1 : -1
    return judged
      .filter(({ result }) => compact || resultFilter === 'all' || normalizeMetricSlaStatus(result.status) === resultFilter)
      .filter(({ result }) => compact || !needle
        || metricSlaSentence(result.sla).toLowerCase().includes(needle)
        || metricSlaScopeText(result.sla).toLowerCase().includes(needle)
        || (result.sla.name ?? '').toLowerCase().includes(needle))
      .sort((a, b) => {
        const primary = sortKey === 'name'
          ? metricSlaSentence(a.result.sla).localeCompare(metricSlaSentence(b.result.sla))
          : metricSlaStatusRank(a.result.status) - metricSlaStatusRank(b.result.status)
        return factor * primary || a.index - b.index
      })
  }, [compact, judged, resultFilter, sortDir, sortKey, textFilter])

  if (all.length === 0) return null

  const heading = 'Metric SLAs'
  const footerText = metricSlaNotApplicableText(all)
  const rowKey = (result: MetricSLAResult, index: number) => `${result.sla.id || 'sla'}-${index}`
  const toggle = (key: string) => setExpanded(current => {
    const next = new Set(current)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    return next
  })
  const sort = (key: SortKey) => {
    if (sortKey === key) {
      setSortDir(current => (current === 'asc' ? 'desc' : 'asc'))
      return
    }
    setSortKey(key)
    setSortDir('asc')
  }
  const sortHeader = (label: string, key: SortKey) => {
    const active = sortKey === key
    if (compact) return <th scope="col">{label}</th>
    return (
      <th scope="col" aria-sort={active ? (sortDir === 'asc' ? 'ascending' : 'descending') : undefined}>
        <button className="run-report-table-sort" type="button" onClick={() => sort(key)}>
          {label}<span aria-hidden="true">{active ? (sortDir === 'asc' ? ' ↑' : ' ↓') : ''}</span>
        </button>
      </th>
    )
  }
  const columnCount = compact ? 5 : 7
  const HeadingTag = compact ? 'h3' : 'h2'

  return (
    <section
      className={compact ? 'metric-sla-compact' : 'run-report-panel run-report-scoreboard'}
      aria-label={heading}
      data-report-focus={reportFocus}
      data-help-topic="metric-slas"
    >
      <div className={compact ? undefined : 'run-report-section-heading'}>
        <div>
          <HeadingTag>{heading}</HeadingTag>
          <p>
            Pass/fail limits on route latency and monitored metrics, judged when the run ended.
            {!compact && judged.length > 0 && ` ${rows.length} of ${judged.length} shown.`}
          </p>
        </div>
        {!compact && judged.length > 0 && (
          <div className="run-report-table-controls">
            <input
              aria-label="Filter metric SLAs"
              value={textFilter}
              onChange={event => setTextFilter(event.currentTarget.value)}
              placeholder="Filter metric SLA"
            />
            <select
              aria-label="Filter by metric SLA result"
              value={resultFilter}
              onChange={event => setResultFilter(event.currentTarget.value as ResultFilter)}
            >
              {RESULT_FILTERS.map(value => (
                <option key={value} value={value}>{value === 'all' ? 'All results' : metricSlaResultLabel(value)}</option>
              ))}
            </select>
          </div>
        )}
      </div>
      {judged.length > 0 && (
        <div className={compact ? 'advanced-group-table-wrap' : 'run-report-table-wrap'} tabIndex={0} role="region" aria-label="Metric SLA results">
          <table className={compact ? 'advanced-group-table' : 'run-report-table'} data-table-pagination="off">
            <caption className="sr-only">Metric SLA results</caption>
            <thead>
              <tr>
                {sortHeader('Result', 'result')}
                {sortHeader('Metric SLA', 'name')}
                <th scope="col">Observed</th>
                <th scope="col">Limit</th>
                <th scope="col">Series</th>
                {!compact && <th scope="col">Severity</th>}
                {!compact && <th scope="col">Origin</th>}
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 && (
                <tr><td colSpan={columnCount}>No metric SLAs match these filters.</td></tr>
              )}
              {rows.map(({ result, index }) => {
                const key = rowKey(result, index)
                const seriesId = `${idPrefix}-series-${index}`
                const isExpanded = expanded.has(key)
                const sentence = metricSlaSentence(result.sla)
                const scope = metricSlaScopeText(result.sla)
                const status = normalizeMetricSlaStatus(result.status)
                const canExpand = (result.series?.length ?? 0) > 0 || Boolean(metricSlaSeriesNote(result))
                const summary = metricSlaSeriesSummary(result)
                const selected = Boolean(selectedId) && selectedId === result.sla.id
                return (
                  <Fragment key={key}>
                    <tr className={selected ? 'selected' : undefined}>
                      <td><MetricSlaStatus status={status} /></td>
                      <td>
                        {onSelect ? (
                          <button type="button" className="metric-sla-name-button" aria-pressed={selected} onClick={() => onSelect(result)}>
                            {sentence}
                          </button>
                        ) : sentence}
                        {result.sla.name && <span className="metric-sla-secondary">{result.sla.name}</span>}
                        {scope && <span className="metric-sla-secondary">{scope}</span>}
                        {compact && (
                          <span className="metric-sla-secondary">{metricSlaOriginLabel(result)} · {metricSlaSeverityLabel(result.sla.severity)}</span>
                        )}
                        {status !== 'pass' && result.message && <span className="metric-sla-secondary">{result.message}</span>}
                      </td>
                      <td>{formatMetricSlaValue(result.observed, result.unit || result.sla.unit)}</td>
                      <td>{metricSlaLimitText(result.sla)}</td>
                      <td>
                        {canExpand ? (
                          <button
                            type="button"
                            className="metric-sla-series-toggle"
                            aria-expanded={isExpanded}
                            aria-controls={seriesId}
                            aria-label={`${summary}. ${isExpanded ? 'Hide' : 'Show'} series for ${sentence}`}
                            onClick={() => toggle(key)}
                          >
                            {summary}
                          </button>
                        ) : summary}
                      </td>
                      {!compact && <td>{metricSlaSeverityLabel(result.sla.severity)}</td>}
                      {!compact && <td>{metricSlaOriginLabel(result)}</td>}
                    </tr>
                    {canExpand && (
                      <tr hidden={!isExpanded}>
                        <td className="metric-sla-series-cell" colSpan={columnCount}>
                          <MetricSlaSeriesTable result={result} id={seriesId} />
                        </td>
                      </tr>
                    )}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {notApplicable.length > 0 && (
        <details className="metric-sla-footer">
          <summary>{footerText}</summary>
          <ul>
            {notApplicable.map((result, index) => (
              <li key={`${result.sla.id || 'sla'}-na-${index}`}>
                {metricSlaSentence(result.sla)} · {metricSlaOriginLabel(result)}
                {result.message && <span className="metric-sla-secondary">{result.message}</span>}
              </li>
            ))}
          </ul>
        </details>
      )}
    </section>
  )
}
