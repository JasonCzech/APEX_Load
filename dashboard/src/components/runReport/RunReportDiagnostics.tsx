import { useEffect, useRef, useState, type ReactNode } from 'react'
import JavaHTTPDiagnostics from '../JavaHTTPDiagnostics'
import FieldHelpTip from '../ux/FieldHelpTip'
import { javaHTTPActionsFromArchive } from '../../utils/javaHttpDiagnostics'
import type { HTTP3PreflightResult, RunArchiveAnalysisResponse, RunArchiveReport } from '../../types'
import { formatMs, formatNumber, formatPct } from './runReportModel'
import { versionMixView, versionPhaseRows } from './httpVersionMixModel'

interface Props {
  report: RunArchiveReport | null
  /** Network phases and HTTP versions (Where time goes), or the load generators' own facts (Infrastructure). */
  part: 'network' | 'generators'
  /**
   * The network part's four average-phase tiles. Off when the page draws the
   * phases over time (PT2.10), whose legend carries the same averages; on for
   * runs without per-interval phase history.
   */
  phaseTiles?: boolean
  analysis?: RunArchiveAnalysisResponse | null
  loading?: boolean
  error?: string
}

function EmptyNote({ children }: { children: string }) {
  return <p className="run-report-muted">{children}</p>
}

function DiagnosticSubDisclosure({ title, meta, autoOpen, children }: { title: string; meta: ReactNode; autoOpen: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(autoOpen)
  const autoOpenedRef = useRef(autoOpen)
  useEffect(() => {
    if (autoOpen && !autoOpenedRef.current) {
      autoOpenedRef.current = true
      setOpen(true)
    }
  }, [autoOpen])
  return (
    <details className="run-report-subdisclosure" open={open} onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>
        <span className="rr-disclosure-title">{title}</span>
        <span className="rr-disclosure-meta">{meta}</span>
      </summary>
      {children}
    </details>
  )
}

export default function RunReportDiagnostics({ report, part, loading, error, phaseTiles = true }: Props) {
  const network = report?.network_phases?.overall
  const versions = versionMixView(report?.network_phases)
  const versionPhases = versionPhaseRows(report?.network_phases)
  const hostNetwork = report?.host_network ?? []
  const preflight = report?.http3_preflight
  const preflightResults = preflight?.results ?? []
  const preflightUnchecked = preflight?.unchecked ?? []
  const peaks = report?.resource_peaks
  const topVersion = versions ? [...versions.rows].sort((a, b) => b.count - a.count)[0] : undefined
  const udpHasDropsData = hostNetwork.some(item => Boolean(item.udp_drops_delta))
  const udpHasWarning = hostNetwork.some(item => Boolean(item.warning))
  const preflightPassed = preflightResults.filter(result => result.ok && !result.skipped).length
  const preflightFailed = preflightResults.filter(result => !result.ok && !result.skipped).length
  const preflightSkipped = preflightResults.filter(result => Boolean(result.skipped)).length
  const networkPart = part === 'network'
  return (
    <section className="run-report-panel run-report-diagnostics" data-report-focus={networkPart ? 'network-diagnostics' : 'load-generators'}>
      <div className="run-report-section-heading">
        <div>
          <h2>{networkPart ? 'Network phases' : 'Load generators'}</h2>
          <p>{networkPart ? 'Where requests spent their network time: DNS, connect, TLS and time to first byte.' : "The load generators' resource peaks and network facts."}</p>
        </div>
      </div>
      {networkPart && <JavaHTTPDiagnostics evidence={javaHTTPActionsFromArchive(report?.by_action)} archived />}
      {loading && <p role="status">Loading diagnostics…</p>}
      {error && <p className="run-report-error">{error}</p>}
      {(!networkPart || phaseTiles) && <div className="run-report-diagnostics-overview">
        {networkPart ? <div className="run-report-diagnostics-block">
          <h3>Network phases</h3>
          {network ? (
            <div className="run-report-diagnostic-grid">
              <div><span>DNS</span><strong>{formatMs(network.avg_dns_ms)}</strong></div>
              <div><span>Connect</span><strong>{formatMs(network.avg_connect_ms)}</strong></div>
              <div><span>TLS</span><strong>{formatMs(network.avg_tls_ms)}</strong></div>
              <div><span>TTFB</span><strong>{formatMs(network.avg_ttfb_ms)}</strong></div>
            </div>
          ) : <EmptyNote>No network phase evidence was archived.</EmptyNote>}
        </div> : <div className="run-report-diagnostics-block">
          <h3>Resource peaks</h3>
          {peaks ? (
            <div className="run-report-diagnostic-grid">
              <div><span>CPU</span><strong>{formatPct(peaks.cpu_process_pct, 1)}</strong></div>
              <div><span>Memory</span><strong>{formatNumber(peaks.mem_process_mb, 1)} MB</strong></div>
              <div><span>Net egress</span><strong>{formatNumber(peaks.net_sent_kbps, 1)} KB/s</strong></div>
              <div><span>Disk write</span><strong>{formatNumber(peaks.disk_write_kbps, 1)} KB/s</strong></div>
            </div>
          ) : <EmptyNote>No resource peak summary was archived.</EmptyNote>}
        </div>}
      </div>}
      {networkPart && versions && (
        <DiagnosticSubDisclosure
          title="HTTP versions"
          autoOpen={Boolean(versions.mix.finding)}
          meta={(
            <>
              {topVersion && <span className="rr-disclosure-pill">{formatPct(topVersion.sharePct, 1)} {topVersion.short}</span>}
              {versions.mix.finding && <span className="rr-disclosure-pill warning">Finding</span>}
            </>
          )}
        >
          <p className="run-report-muted">Every HTTP action, by the version its response used. Cache hits and requests that got no response are counted separately.</p>
        <div className="run-report-diagnostics-versions">
          <div className="run-archive-coverage-table"><table className="tx-table" data-table-pagination="off" aria-label="HTTP version mix">
            <thead><tr><th scope="col">Version</th><th scope="col">Actions</th><th scope="col">Share</th></tr></thead>
            <tbody>{versions.rows.map(row => <tr key={row.key}><th scope="row">{row.label}</th><td>{formatNumber(row.count)}</td><td>{formatPct(row.sharePct, 1)}</td></tr>)}</tbody>
          </table></div>
          {versionPhases.length > 0 && <div className="run-archive-coverage-table"><table className="tx-table" data-table-pagination="off" aria-label="Network phases by HTTP version">
            <thead><tr><th scope="col">Version</th><th scope="col">Samples</th><th scope="col">DNS</th><th scope="col">Connect</th><th scope="col">TLS</th><th scope="col">TTFB</th></tr></thead>
            <tbody>{versionPhases.map(row => <tr key={row.key}><th scope="row">{row.label}</th><td>{formatNumber(row.phases.count)}</td><td>{formatMs(row.phases.avg_dns_ms)}</td><td>{formatMs(row.phases.avg_connect_ms)}</td><td>{formatMs(row.phases.avg_tls_ms)}</td><td>{formatMs(row.phases.avg_ttfb_ms)}</td></tr>)}</tbody>
          </table></div>}
        </div>
        {versions.usedHTTP3 && <div className="run-report-diagnostic-grid">
          <div><span>Fell back to TCP</span><strong>{versions.fallback}</strong></div>
          <div><span>QUIC failures</span><strong>{versions.quicFailure}</strong></div>
          {(versions.mix.attempts ?? 0) > 0 && <div><span>HTTP attempts (HTTP/3 actions)</span><strong>{formatNumber(versions.mix.attempts)}</strong></div>}
        </div>}
        {versions.routing && <p>Routing: {versions.routing}</p>}
        {versions.mix.finding && <p role="note" className="run-report-error">Protocol mix: {versions.mix.finding.summary}</p>}
        {versionPhases.some(row => row.key === '3') && <p className="run-report-muted">HTTP/3 connect time includes the QUIC handshake, which carries TLS, so HTTP/3 has no separate TLS time.</p>}
        </DiagnosticSubDisclosure>
      )}
      {!networkPart && hostNetwork.length > 0 && (
        <DiagnosticSubDisclosure
          title="Load generator UDP"
          autoOpen={udpHasWarning}
          meta={(
            <>
              <span className="rr-disclosure-pill">{hostNetwork.length} {hostNetwork.length === 1 ? 'source' : 'sources'}</span>
              {udpHasWarning && <span className="rr-disclosure-pill warning">Drops warning</span>}
              {!udpHasDropsData && <span className="rr-disclosure-pill muted">Unavailable</span>}
            </>
          )}
        >
          <p className="run-report-muted">
          Open-file limits, UDP buffer maxima, and UDP error deltas per execution process.{' '}
          <FieldHelpTip label="About UDP namespace counters">
            Each execution process's open-file limit and UDP buffer maxima, and how much its network namespace's UDP error counters grew during the run. Counters of a shared namespace are shown but not attributed to the run.
          </FieldHelpTip>
        </p>
        <div className="run-archive-coverage-table"><table className="tx-table" data-table-pagination="off" aria-label="Load generator UDP">
          <thead><tr><th scope="col">Process</th><th scope="col">Open files</th><th scope="col">UDP buffer max (receive / send)</th><th scope="col">UDP drops during the run</th></tr></thead>
          <tbody>{hostNetwork.map((item, index) => <tr key={`${item.source ?? 'process'}-${index}`}>
            <th scope="row">{item.source || 'Load generator'}</th>
            <td>{item.open_files?.available ? formatNumber(item.open_files.soft) : 'Unavailable'}</td>
            <td>{item.udp_buffers?.available ? `${formatNumber(item.udp_buffers.receive_max_bytes)} / ${formatNumber(item.udp_buffers.send_max_bytes)} bytes` : 'Unavailable'}</td>
            <td>{item.udp_drops_delta ? `${formatNumber(udpDropTotal(item.udp_drops_delta))}${item.udp_drops_at_end?.scope === 'pod' ? '' : ' (shared namespace)'}` : 'Unavailable'}</td>
          </tr>)}</tbody>
        </table></div>
        {hostNetwork.filter(item => item.warning).map((item, index) => <p key={index} role="note" className="run-report-error">{item.warning}</p>)}
        </DiagnosticSubDisclosure>
      )}
      {!networkPart && preflight && (preflightResults.length > 0 || preflightUnchecked.length > 0) && (
        <DiagnosticSubDisclosure
          title="HTTP/3 preflight"
          autoOpen={preflightFailed > 0}
          meta={(
            <span className={`rr-disclosure-pill${preflightFailed > 0 ? ' danger' : preflightPassed > 0 ? ' success' : ' muted'}`}>
              {preflightPassed} passed · {preflightFailed} failed{preflightSkipped > 0 ? ` · ${preflightSkipped} skipped` : ''}
            </span>
          )}
        >
          <p className="run-report-muted">
          Policy: {preflight.policy}.{preflight.blocked ? ' An exact HTTP/3 origin failed, so the run was not started.' : ''}{' '}
          <FieldHelpTip label="About HTTP/3 preflight checks">
            One QUIC handshake, without a request, to each https origin an HTTP/3 policy reaches, from each load source that runs the group, before the run started.
          </FieldHelpTip>
        </p>
        <div className="run-archive-coverage-table"><table className="tx-table" data-table-pagination="off" aria-label="HTTP/3 preflight">
          <thead><tr><th scope="col">Load source</th><th scope="col">Group</th><th scope="col">Origin</th><th scope="col">Policy</th><th scope="col">Result</th></tr></thead>
          <tbody>
            {preflightResults.map((result, index) => <tr key={`${result.source}-${result.group}-${result.origin}-${index}`}>
              <th scope="row">{preflightSource(result.source, result.region)}</th>
              <td>{result.group}</td>
              <td>{result.origin}</td>
              <td>{result.policy}</td>
              <td>{preflightResultText(result)}</td>
            </tr>)}
            {preflightUnchecked.map((source, index) => <tr key={`unchecked-${source.source}-${index}`}>
              <th scope="row">{preflightSource(source.source, source.region)}</th>
              <td colSpan={3}>All origins</td>
              <td>Not checked: {source.reason}</td>
            </tr>)}
          </tbody>
        </table></div>
        {(preflight.omitted ?? 0) > 0 && <p className="run-report-muted">{formatNumber(preflight.omitted)} more checks are not listed; failures are listed first.</p>}
        </DiagnosticSubDisclosure>
      )}
    </section>
  )
}

// in_errors already counts each receive-buffer drop (Linux), so the total is
// input errors plus send-buffer drops.
function udpDropTotal(delta: { receive_buffer_errors: number; send_buffer_errors: number; in_errors: number }): number {
  return Math.max(delta.in_errors, delta.receive_buffer_errors) + delta.send_buffer_errors
}

function preflightSource(source: string, region?: string): string {
  return region ? `${source} (${region})` : source
}

function preflightResultText(result: HTTP3PreflightResult): string {
  if (result.skipped) return `Not checked: ${result.skipped}`
  if (result.ok) return `Handshake completed in ${formatMs(result.handshake_ms)}${result.address ? ` to ${result.address}` : ''}`
  const message = result.error ?? ''
  const reason = !result.error_class || message.includes(result.error_class) ? message || 'unknown error' : message ? `${result.error_class}: ${message}` : result.error_class
  return `Failed (${reason})`
}
