import { Fragment, useId, useMemo, useState } from 'react'

import type { MetricSLAProvisional, MetricSLAResult, ResolvedMetricSLA } from '../types/metricSla'
import {
  METRIC_SLA_LIVE_FOOTNOTE,
  countMetricSlaResults,
  formatMetricSlaValue,
  metricSlaLimitText,
  metricSlaLiveCountsText,
  metricSlaLiveRows,
  metricSlaNotApplicableText,
  metricSlaOriginLabel,
  metricSlaScopeText,
  metricSlaSentence,
  metricSlaSeriesNote,
  metricSlaSeriesSummary,
  normalizeMetricSlaStatus,
} from './metricSlaModel'
import MetricSlaScoreboard, { MetricSlaSeriesTable, MetricSlaStatus } from './runReport/MetricSlaScoreboard'
import './runReport/MetricSlaScoreboard.css'
import './MetricSlaLiveStatus.css'

interface Props {
  slas: readonly ResolvedMetricSLA[] | null | undefined
  results: readonly MetricSLAResult[] | null | undefined
  provisional?: MetricSLAProvisional
  /** The run has ended: show its final results, with no provisional wording. */
  final?: boolean
  /** The run has ended, whether or not its final results have arrived. */
  ended?: boolean
  /** The run has ended and the server says its final results are still being prepared. */
  preparing?: boolean
  /** The run has ended and no final results can be had. */
  unavailable?: boolean
  /** The last refresh failed: the rows shown are the last ones received. */
  refreshFailed?: boolean
}

/** A time of day, with its date when that is not today (soak runs span days). */
function clockTime(value: string | null | undefined, now: Date = new Date()): string {
  if (!value) return ''
  const time = new Date(value)
  if (Number.isNaN(time.getTime())) return ''
  return time.toDateString() === now.toDateString() ? time.toLocaleTimeString() : time.toLocaleString()
}

/** What a finished run's table says until its final results are shown. */
function endedMessage(unavailable: boolean, refreshFailed: boolean, preparing: boolean): string {
  if (unavailable) return 'Final metric SLA results are not available for this run.'
  if (refreshFailed) return 'Could not load the final metric SLA results. Retrying.'
  if (preparing) return 'The run has ended. Its final metric SLA results are being prepared.'
  return 'The run has ended. Loading its final metric SLA results.'
}

/** One stable key per row: the SLA's id, so a refresh that reorders rows keeps each row's state and focus. */
function rowKeys(rows: readonly MetricSLAResult[]): string[] {
  const seen = new Map<string, number>()
  return rows.map(row => {
    const base = (row.sla.id || row.legacy_key || metricSlaSentence(row.sla)).replace(/[^A-Za-z0-9_-]+/g, '-') || 'sla'
    const count = seen.get(base) ?? 0
    seen.set(base, count + 1)
    return count === 0 ? base : `${base}-${count + 1}`
  })
}

/**
 * A run's metric SLAs while it runs: each one's status on the data collected
 * so far. Once the run has ended it shows the final results instead.
 */
export default function MetricSlaLiveStatus({ slas, results, provisional, final = false, ended = false, preparing = false, unavailable = false, refreshFailed = false }: Props) {
  const idPrefix = useId()
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set())
  const rows = useMemo(() => metricSlaLiveRows(slas ?? [], results ?? []), [results, slas])
  const keyed = useMemo(() => {
    const keys = rowKeys(rows)
    return rows.map((result, index) => ({ result, key: keys[index] }))
  }, [rows])
  const judged = useMemo(() => keyed.filter(row => normalizeMetricSlaStatus(row.result.status) !== 'not_applicable'), [keyed])
  const notApplicable = useMemo(() => keyed.filter(row => normalizeMetricSlaStatus(row.result.status) === 'not_applicable'), [keyed])

  if (final) return <MetricSlaScoreboard compact results={results} reportFocus="metric-slas-final" />
  if (rows.length === 0) return null

  const headingId = `${idPrefix}-heading`
  // A finished run's rows are never worded as "so far": until its final results arrive, only its SLAs are named.
  if (ended || unavailable) {
    return (
      <section className="tx-section metric-sla-live" aria-labelledby={headingId} data-help-topic="metric-slas">
        <h3 className="chart-title" id={headingId}>Metric SLAs</h3>
        <p className="metric-sla-secondary" role="status">
          {endedMessage(unavailable, refreshFailed, preparing)}
        </p>
        <ul className="metric-sla-live-pending">
          {keyed.map(({ result, key }) => (
            <li key={key}>
              {metricSlaSentence(result.sla)} · {metricSlaOriginLabel(result)}
            </li>
          ))}
        </ul>
      </section>
    )
  }
  const asOf = clockTime(provisional?.computed_at)
  const summary = metricSlaLiveCountsText(countMetricSlaResults(rows))
  const since = provisional?.partial_window ? clockTime(provisional.evidence_from) : ''
  const toggle = (key: string) => setExpanded(current => {
    const next = new Set(current)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    return next
  })

  return (
    <section className="tx-section metric-sla-live" aria-labelledby={headingId} data-help-topic="metric-slas">
      <div className="metric-sla-live-heading">
        <div>
          <h3 className="chart-title" id={headingId}>
            Metric SLAs so far <span className="metric-sla-live-pill">Provisional</span>
          </h3>
          <p>Pass/fail limits on route latency and monitored metrics, judged when the run ends.</p>
        </div>
        <span className="metric-sla-live-summary" aria-live="polite">{summary}</span>
      </div>
      {refreshFailed && (
        <p className="metric-sla-secondary">
          Could not refresh metric SLA status.{asOf ? ` Showing results as of ${asOf}.` : ' Showing the last results received.'}
        </p>
      )}
      {judged.length > 0 && (
        <div className="tx-table-scroll" role="region" aria-label="Metric SLAs so far table" tabIndex={0}>
          <table className="tx-table" data-table-pagination="off">
            <caption className="sr-only">Metric SLA status on the data collected so far</caption>
            <thead>
              <tr>
                <th scope="col">Status so far</th>
                <th scope="col">Metric SLA</th>
                <th scope="col">Observed so far</th>
                <th scope="col">Limit</th>
                <th scope="col">Series</th>
                <th scope="col">Origin</th>
              </tr>
            </thead>
            <tbody>
              {judged.map(({ result, key }) => {
                const seriesId = `${idPrefix}-series-${key}`
                const status = normalizeMetricSlaStatus(result.status)
                const sentence = metricSlaSentence(result.sla)
                const scope = metricSlaScopeText(result.sla)
                const seriesSummary = metricSlaSeriesSummary(result)
                const canExpand = (result.series?.length ?? 0) > 0 || Boolean(metricSlaSeriesNote(result))
                const isExpanded = expanded.has(key)
                return (
                  <Fragment key={key}>
                    <tr>
                      <td>
                        <MetricSlaStatus status={status} live />
                      </td>
                      <td>
                        {sentence}
                        {result.sla.name && <span className="metric-sla-secondary">{result.sla.name}</span>}
                        {scope && <span className="metric-sla-secondary">{scope}</span>}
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
                            aria-label={`${seriesSummary}. ${isExpanded ? 'Hide' : 'Show'} series for ${sentence}`}
                            onClick={() => toggle(key)}
                          >
                            {seriesSummary}
                          </button>
                        ) : seriesSummary}
                      </td>
                      <td>{metricSlaOriginLabel(result)}</td>
                    </tr>
                    {canExpand && (
                      <tr hidden={!isExpanded}>
                        <td className="metric-sla-series-cell" colSpan={6}>
                          <MetricSlaSeriesTable result={result} id={seriesId} live />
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
          <summary>{metricSlaNotApplicableText(rows)}</summary>
          <ul>
            {notApplicable.map(({ result, key }) => (
              <li key={key}>
                {metricSlaSentence(result.sla)} · {metricSlaOriginLabel(result)}
                {result.message && <span className="metric-sla-secondary">{result.message}</span>}
              </li>
            ))}
          </ul>
        </details>
      )}
      <p className="metric-sla-secondary">
        {METRIC_SLA_LIVE_FOOTNOTE}
        {since && ` Judged on data since ${since}.`}
        {provisional && provisional.complete === false && ' Some collected data has not been judged yet.'}
      </p>
    </section>
  )
}
