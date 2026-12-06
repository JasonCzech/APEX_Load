import type { RunArchiveNetworkPhaseSummary } from '../../../types'
import type { RunArchiveTimeAnatomy } from '../../../types/timeAnatomy'
import { formatAnatomyMs } from '../timeAnatomyModel'
import { connectionSummary } from './connectionPayloadModel'
import './charts.css'

interface Props {
  timeAnatomy: RunArchiveTimeAnatomy | null | undefined
  networkPhases: RunArchiveNetworkPhaseSummary | null | undefined
}

const TITLE = 'Connections'

function pct(value: number): string {
  const rounded = Math.round(value)
  return rounded === 0 && value > 0 ? '<1%' : rounded === 100 && value < 100 ? '>99%' : `${rounded}%`
}

/**
 * PT2.11: how many requests paid for a new connection, what each new one
 * cost and what share of request time that was, and the HTTP version mix.
 */
export default function ConnectionCard({ timeAnatomy, networkPhases }: Props) {
  const summary = connectionSummary(timeAnatomy, networkPhases)
  const { newCount, reusedCount, unknownCount, reusePct, setupMs, setupSharePct, versions } = summary
  const total = newCount + reusedCount + unknownCount
  if (total === 0 && versions.length === 0) return null

  const parts = [
    { key: 'new', label: 'New', count: newCount },
    { key: 'reused', label: 'Reused', count: reusedCount },
    { key: 'unknown', label: 'Unknown', count: unknownCount },
  ].filter(part => part.count > 0)
  let offset = 0
  return (
    <section className="rr-chart-card rr-connection-card" aria-label={TITLE}>
      <h3 className="rr-chart-title">{TITLE}</h3>
      {total > 0 && (reusePct === undefined
        ? <p className="rr-connection-not-recorded">Connection reuse was not recorded for this run.</p>
        : <>
          <p className="rr-chart-headline"><strong className="rr-chart-big">{pct(reusePct)}</strong> of requests with a known connection reused one
            {reusePct === 0 ? ': every one opened a new connection.' : reusePct === 100 ? ': none opened a new one.' : '.'}</p>
          <svg className="rr-connection-split" viewBox="0 0 100 10" preserveAspectRatio="none" aria-hidden="true" focusable="false">
            {parts.map(part => {
              const width = (part.count / total) * 100
              const x = offset
              offset += width
              return <rect key={part.key} className={`rr-connection-${part.key}`} data-part={part.key} x={x} width={width} height="10" />
            })}
          </svg>
          <ul className="rr-chart-legend" aria-label="Requests by connection">
            {parts.map(part => <li key={part.key}><span className={`rr-chart-swatch rr-connection-${part.key}`} aria-hidden="true" />{part.label} {part.count.toLocaleString()} ({pct((part.count / total) * 100)})</li>)}
          </ul>
        </>)}
      {setupMs !== undefined && <p className="rr-connection-setup">
        Each new connection cost <strong>{formatAnatomyMs(setupMs)}</strong> in connect and TLS time
        {setupSharePct !== undefined ? <>, <strong>{pct(setupSharePct)}</strong> of all request time.</> : '.'}
      </p>}
      {summary.truncated && total > 0 && <p className="rr-chart-muted rr-connection-truncated">Counts cover the transactions the time anatomy kept; it left some out.</p>}
      {versions.length > 0 && <p className="rr-connection-versions">
        {versions.map(row => `${row.short} ${pct(row.sharePct)}`).join(' · ')}
      </p>}
    </section>
  )
}
