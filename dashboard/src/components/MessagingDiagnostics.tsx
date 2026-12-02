import type { MessagingSummary, MessagingMoments } from '../types'
import FieldHelpTip from './ux/FieldHelpTip'
import './RunReportDisclosures.css'
function observation(m: MessagingMoments, unit: string): string { return m.count > 0 ? `${(m.sum / m.count).toFixed(3)}${unit} (max ${m.max.toFixed(3)}${unit}; ${m.count} observed)` : 'Unavailable' }
export default function MessagingDiagnostics({ series }: { series: Array<{ name: string; messaging?: MessagingSummary }> }) {
  const measured = series.filter(s => s.messaging)
  if (!measured.length) return null
  const incompleteCount = measured.filter(s => s.messaging?.incomplete).length
  return <details className="run-report-disclosure messaging-diagnostics-panel">
    <summary>
      <span className="rr-disclosure-title">Messaging partition and subscription diagnostics</span>
      <span className="rr-disclosure-meta">
        <span className="rr-disclosure-pill muted">{measured.length} {measured.length === 1 ? 'series' : 'series'}</span>
        {incompleteCount > 0 && <span className="rr-disclosure-pill warning">Coverage incomplete</span>}
      </span>
    </summary>
    <div className="rr-disclosure-body">
      <div className="run-report-toolbar-actions">
        <span className="run-report-muted">Client observations across observed partitions and subscriptions.</span>
        <FieldHelpTip label="Messaging diagnostics methodology">Message age and offset backlog have independent sample counts. Acknowledgement duration includes client wait; it is not server processing time. Observed partitions do not establish broker-wide coverage.</FieldHelpTip>
      </div>
      {measured.length > 20 && <p className="run-report-muted">Showing 20 messaging series; remaining series are available in the structured response.</p>}
      {measured.slice(0, 20).map(s => <section key={s.name} className="messaging-diagnostics-series" aria-label={`Messaging evidence ${s.name}`}>
        <h3>{s.name}</h3>
        {s.messaging?.incomplete && <p className="run-report-muted">Coverage incomplete; partition skew is unscored.</p>}
        <div className="run-report-table-wrap"><table className="run-report-table"><thead><tr>{['Protocol', 'Execution group', 'Source', 'Partition', 'Subscription', 'Operations', 'Sent', 'Received', 'Throttled', 'Redelivered', 'Message age', 'Offset backlog', 'Client acknowledgement'].map(label => <th key={label}>{label}</th>)}</tr></thead><tbody>{(s.messaging?.dimensions || []).map(d => <tr key={JSON.stringify([d.protocol, d.group, d.source, d.partition, d.subscription])}><td>{d.protocol || 'Unavailable'}</td><td>{d.group || 'Unavailable'}</td><td>{d.source || 'Unattributed'}</td><td>{d.partition || 'Unavailable'}</td><td>{d.subscription || 'Unavailable'}</td><td>{d.operations}</td><td>{d.sent}</td><td>{d.received}</td><td>{d.throttled}</td><td>{d.redelivered}</td><td>{observation(d.age_ms, ' ms')}</td><td>{observation(d.offset_lag, '')}</td><td>{observation(d.ack_ms, ' ms')}</td></tr>)}</tbody></table></div>
      </section>)}
    </div>
  </details>
}
