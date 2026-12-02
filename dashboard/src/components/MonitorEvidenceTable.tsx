import { safeMonitorEvidenceLink } from './monitorArchiveModel'
import type { MonitorEvidence } from '../types/runMonitoring'
import { formatDateTime } from '../utils/dateTime'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'

export default function MonitorEvidenceTable({
  evidence,
  provider = 'AppDynamics',
  onScrollNearBottom,
  loadingMore = false,
}: {
  evidence: MonitorEvidence[]
  provider?: 'AppDynamics' | 'Dynatrace' | 'Monitoring'
  onScrollNearBottom?: () => void
  loadingMore?: boolean
}) {
  const { scrollRef, handleScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore: Boolean(onScrollNearBottom),
    loading: loadingMore,
    onLoadMore: () => onScrollNearBottom?.(),
    contentCount: evidence.length,
  })
  if (!evidence.length) return <p>No retained matching {provider} evidence.</p>
  return <div ref={scrollRef} onScroll={handleScroll} className="advanced-group-table-wrap" tabIndex={0} role="region" aria-label={`Retained ${provider} evidence`}><table className="advanced-group-table" data-table-pagination="off"><caption className="sr-only">{`Retained ${provider} evidence`}</caption><thead><tr><th scope="col">Time</th><th scope="col">Source / type</th><th scope="col">Severity / status</th><th scope="col">Summary</th><th scope="col">Entity</th><th scope="col">Correlation</th><th scope="col">Provider</th></tr></thead><tbody>{evidence.map((record, index) => {
    const link = safeMonitorEvidenceLink(record.deep_link)
    const requestGuid = record.properties?.requestguid || record.properties?.request_guid
    const correlation = record.properties?.correlation || record.correlation_strength || record.correlation || 'unmatched'
    return <tr key={`${record.source_id || ''}:${record.id || index}:${record.timestamp_utc}`}>
      <td>{record.timestamp_utc || record.timestamp ? formatDateTime(record.timestamp_utc || record.timestamp || '', { seconds: true }) : '—'}</td>
      <td>{record.source_id ? `${record.source_id} · ` : ''}{record.kind || record.type || '—'}</td>
      <td>{[record.severity, record.status].filter(Boolean).join(' · ') || '—'}</td>
      <td>{record.summary || record.title || record.message || '—'}{record.properties?.duration_ms && <span> · {record.properties.duration_ms} ms</span>}{record.properties?.experience && <span> · {record.properties.experience}</span>}{record.properties?.error === 'true' && <span> · error</span>}{record.properties?.evidence_scope === 'sampled_span' && <span> · Sampled span summary</span>}</td>
      <td>{record.entity_id || Object.entries(record.entity_ids || {}).map(([name, id]) => `${name}: ${id}`).join(', ') || record.application_id || '—'}</td>
      <td>{correlation}{requestGuid && <span> · Request GUID: {requestGuid}</span>}{record.properties?.trace_id && <span> · Trace ID: {record.properties.trace_id}</span>}{record.properties?.span_id && <span> · Span ID: {record.properties.span_id}</span>}</td>
      <td>{link ? <a href={link} target="_blank" rel="noopener noreferrer">Open in {record.provider === 'dynatrace' ? 'Dynatrace' : record.provider === 'appdynamics' ? 'AppDynamics' : provider}</a> : '—'}</td>
    </tr>
  })}</tbody></table></div>
}
