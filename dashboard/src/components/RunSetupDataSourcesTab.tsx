import { useMemo } from 'react'

import type { TestRunManifest, TestSummary } from '../types'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import TelemetryPolicy from './TelemetryPolicy'
import { formatSetupDateTime } from './runSetupDetailsModel'
import type { RunSetupConnectivityData } from './useRunSetupConnectivity'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import './RunSetupDetails.css'

interface Props {
  test: TestSummary
  manifest: TestRunManifest | null
  connectivity: RunSetupConnectivityData
  connectivityLoading: boolean
  connectivityErrors: Partial<Record<keyof RunSetupConnectivityData, string>>
  onReloadConnectivity: () => void
  clientRenderEvidenceOptIn?: boolean
  currentHash?: string
}

function connectionTone(status?: string, enabled?: boolean): string {
  if (enabled === false || status === 'disabled') return 'tone-warning'
  const normalized = (status || '').toLowerCase()
  if (normalized === 'ready' || normalized === 'ok' || normalized === 'healthy' || normalized === 'connected' || normalized === 'collecting') return 'tone-ready'
  if (normalized === 'unverified' || normalized === 'partial' || normalized === 'reconciling') return 'tone-warning'
  if (normalized === 'failed' || normalized === 'error' || normalized === 'unhealthy' || normalized === 'unconfigured') return 'tone-danger'
  return ''
}

function summarizeSourceSelection(source: RunSetupConnectivityData['projectMonitorSources'][number]): string {
  if (source.prometheus) return `${source.prometheus.queries?.length || 0} PromQL queries · step ${source.prometheus.step_seconds}s`
  if (source.elastic) {
    const signalCount = (source.elastic.metrics?.length || 0) + (source.elastic.queries?.length || 0)
    return `${source.elastic.indices?.length || 0} indices · ${signalCount} signals${source.elastic.logs ? ' · logs' : ''}`
  }
  if (source.dynatrace) return `${source.dynatrace.metrics?.length || 0} metrics · settle ${source.dynatrace.settle_seconds}s`
  return source.destination || source.service || 'Collector metric pack'
}

export default function RunSetupDataSourcesTab({
  test,
  manifest,
  connectivity,
  connectivityLoading,
  connectivityErrors,
  onReloadConnectivity,
  clientRenderEvidenceOptIn,
  currentHash,
}: Props) {
  const projectId = manifest?.identity?.project_id || test.project_id
  const boundSourceIds = useMemo(() => {
    const ids = new Set<string>()
    for (const job of connectivity.runMonitors) {
      if (job.source?.id) ids.add(job.source.id)
    }
    for (const binding of test.monitor_bindings?.sources || []) {
      ids.add(binding.source_id)
    }
    return ids
  }, [connectivity.runMonitors, test.monitor_bindings?.sources])

  const bindingBySourceId = useMemo(
    () => new Map((test.monitor_bindings?.sources || []).map(item => [item.source_id, item])),
    [test.monitor_bindings?.sources],
  )

  const boundMonitorSources = useMemo(() => {
    const byId = new Map<string, RunSetupConnectivityData['projectMonitorSources'][number]>()
    for (const job of connectivity.runMonitors) {
      if (job.source) byId.set(job.source.id, job.source)
    }
    for (const src of connectivity.projectMonitorSources) {
      if (boundSourceIds.has(src.id) && !byId.has(src.id)) byId.set(src.id, src)
    }
    return Array.from(byId.values())
  }, [boundSourceIds, connectivity.projectMonitorSources, connectivity.runMonitors])

  const promQueries = useMemo(
    () => boundMonitorSources.flatMap(source => (source.prometheus?.queries || []).map(query => ({
      sourceName: source.name,
      sourceId: source.id,
      stepSeconds: source.prometheus?.step_seconds,
      settleSeconds: source.prometheus?.settle_seconds,
      targets: source.prometheus?.targets,
      alerts: source.prometheus?.alerts,
      evidenceSelector: source.prometheus?.evidence_selector,
      query,
    }))),
    [boundMonitorSources],
  )

  const elkCapture = test.elk_capture
  const dynatraceCapture = test.dynatrace_capture
  const infraAndMessagingSources = useMemo(
    () => boundMonitorSources.filter(source => !['prometheus-query', 'elastic', 'dynatrace'].includes(source.pack)),
    [boundMonitorSources],
  )

  return (
    <div className="run-setup-stack">
      {Boolean(test.monitor_warnings?.length) && (
        <section className="run-setup-card" aria-label="Run monitoring warnings">
          <header className="run-setup-card-header">
            <div>
              <h3>Run monitoring warnings</h3>
              <p>Configuration and monitor readiness notices captured for this run.</p>
            </div>
          </header>
          <ul className="run-setup-warning-list">
            {test.monitor_warnings?.map((warning, index) => <li key={index}>{warning}</li>)}
          </ul>
        </section>
      )}

      <section className="run-setup-card" aria-label="Bound monitor sources">
        <header className="run-setup-card-header">
          <div>
            <h3>Run-bound monitor sources</h3>
            <p>External observability connections, telemetry jobs, and collection modes attached to this run.</p>
          </div>
          <div className="run-setup-card-actions">
            {projectId && (
              <a
                className="btn btn-secondary btn-sm"
                href={preserveWorkspaceScopeHref('#/monitoring', currentHash || '')}
              >
                Open Monitoring settings
              </a>
            )}
            <button type="button" className="btn btn-ghost btn-sm" onClick={onReloadConnectivity} disabled={connectivityLoading}>
              {connectivityLoading ? 'Refreshing…' : 'Refresh connectivity'}
            </button>
          </div>
        </header>

        {connectivityLoading && boundMonitorSources.length === 0 && <LoadingState what="external monitor sources" inline />}
        {connectivityErrors.runMonitors && <p className="advanced-inline-warning" role="status">Run monitor inventory notice: {connectivityErrors.runMonitors}</p>}
        {connectivityErrors.projectMonitorSources && <p className="advanced-inline-warning" role="status">Project monitor sources unavailable: {connectivityErrors.projectMonitorSources}</p>}

        {boundMonitorSources.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Bound monitor sources table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Source</th>
                  <th scope="col">Pack</th>
                  <th scope="col">Execution routing</th>
                  <th scope="col">Interval</th>
                  <th scope="col">Requirement</th>
                  <th scope="col">Configured selection</th>
                </tr>
              </thead>
              <tbody>
                {boundMonitorSources.map(source => {
                  const binding = bindingBySourceId.get(source.id)
                  return (
                    <tr key={source.id}>
                      <th scope="row">
                        {source.name}
                        <span className="run-setup-cell-sub"><code>{source.id}</code> (rev {source.revision})</span>
                      </th>
                      <td><code>{source.pack}</code></td>
                      <td>
                        {source.executor_mode || (source.collector_id ? 'collector' : 'direct')}
                        {source.collector_id && <span className="run-setup-cell-sub">Collector: <code>{source.collector_id}</code></span>}
                        {source.connection_id && <span className="run-setup-cell-sub">Connection: <code>{source.connection_id}</code></span>}
                      </td>
                      <td>{source.interval_seconds}s</td>
                      <td>{binding ? (binding.required ? 'Required' : 'Optional') : 'Project binding'}</td>
                      <td>{summarizeSourceSelection(source)}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        ) : (
          !connectivityErrors.runMonitors && !connectivityErrors.projectMonitorSources && (
            <EmptyState compact title="No external monitor sources bound to this run." />
          )
        )}
      </section>

      <section className="run-setup-card" aria-label="Prometheus connections and imported dashboards">
        <header className="run-setup-card-header">
          <div>
            <h3>Prometheus &amp; Azure Managed Prometheus</h3>
            <p>Configured PromQL endpoints, authentication profiles, query limits, and imported Grafana/Prometheus dashboards.</p>
          </div>
        </header>
        {connectivityErrors.prometheusConnections && <p className="advanced-inline-warning" role="status">{connectivityErrors.prometheusConnections}</p>}

        {connectivity.prometheusConnections.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Prometheus connections table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Connection</th>
                  <th scope="col">Profile &amp; endpoint</th>
                  <th scope="col">Auth &amp; TLS</th>
                  <th scope="col">Collection mode</th>
                  <th scope="col">Limits &amp; capabilities</th>
                  <th scope="col">Health check</th>
                </tr>
              </thead>
              <tbody>
                {connectivity.prometheusConnections.map(conn => (
                  <tr key={conn.id}>
                    <th scope="row">
                      {conn.name}
                      <span className="run-setup-cell-sub"><code>{conn.id}</code> · rev {conn.revision}</span>
                    </th>
                    <td>
                      {conn.config.backend_profile === 'azure_managed' ? 'Azure Managed Prometheus' : 'Prometheus'}
                      <span className="run-setup-cell-sub"><code>{conn.config.endpoint}</code></span>
                    </td>
                    <td>
                      {conn.config.auth_type}
                      {conn.config.azure_credential_mode ? ` (${conn.config.azure_credential_mode})` : ''}
                      <span className="run-setup-cell-sub">
                        {conn.config.mtls ? 'mTLS · ' : ''}{conn.has_custom_ca ? 'Custom CA' : 'System roots'}
                      </span>
                    </td>
                    <td>
                      {conn.collection_mode}
                      {conn.collector_agent_id && <span className="run-setup-cell-sub"><code>{conn.collector_agent_id}</code></span>}
                    </td>
                    <td>
                      {[
                        conn.capabilities?.metrics ? 'metrics' : null,
                        conn.capabilities?.targets ? 'targets' : null,
                        conn.capabilities?.alerts ? 'alerts' : null,
                        conn.capabilities?.exemplars ? 'exemplars' : null,
                      ].filter(Boolean).join(', ') || 'Configured'}
                      <span className="run-setup-cell-sub">
                        {conn.config.requests_per_minute ? `${conn.config.requests_per_minute} rpm · ` : ''}
                        {conn.config.max_series ? `max ${conn.config.max_series} series` : 'default limits'}
                      </span>
                    </td>
                    <td>
                      <span className={`run-setup-badge ${connectionTone(conn.last_check_status || conn.status, conn.enabled)}`}>
                        {conn.enabled ? (conn.last_check_status || conn.status || 'configured') : 'disabled'}
                      </span>
                      {conn.last_checked_at && <span className="run-setup-cell-sub">{formatSetupDateTime(conn.last_checked_at)}</span>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          !connectivityErrors.prometheusConnections && (
            <EmptyState compact title="No Prometheus connections configured for this project." />
          )
        )}

        {promQueries.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Bound PromQL queries</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Bound PromQL queries" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Source &amp; metric</th>
                    <th scope="col">PromQL expression</th>
                    <th scope="col">Semantics &amp; unit</th>
                    <th scope="col">Grid &amp; labels</th>
                  </tr>
                </thead>
                <tbody>
                  {promQueries.map((entry, idx) => (
                    <tr key={`${entry.sourceId}-${entry.query.id}-${idx}`}>
                      <th scope="row">{entry.query.name}<span className="run-setup-cell-sub">{entry.sourceName}</span></th>
                      <td><code>{entry.query.expression}</code></td>
                      <td>{entry.query.semantics} ({entry.query.unit || 'scalar'})</td>
                      <td>
                        step {entry.stepSeconds ?? 15}s · settle {entry.settleSeconds ?? 0}s
                        {entry.query.allowed_labels?.length ? <span className="run-setup-cell-sub">Labels: {entry.query.allowed_labels.join(', ')}</span> : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}

        {connectivityErrors.importedDashboards && <p className="advanced-inline-warning" role="status">Imported dashboards unavailable: {connectivityErrors.importedDashboards}</p>}
        {connectivity.importedDashboards.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Imported monitoring dashboards</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Imported monitoring dashboards" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Dashboard</th>
                    <th scope="col">Source UID</th>
                    <th scope="col">Panels</th>
                    <th scope="col">Status</th>
                  </tr>
                </thead>
                <tbody>
                  {connectivity.importedDashboards.map(dash => (
                    <tr key={dash.id}>
                      <th scope="row">{dash.name}{dash.source_title ? <span className="run-setup-cell-sub">{dash.source_title}</span> : null}</th>
                      <td><code>{dash.source_uid || dash.id}</code></td>
                      <td>{dash.panels.length} {dash.panels.length === 1 ? 'panel' : 'panels'}</td>
                      <td><span className={`run-setup-badge ${connectionTone(dash.enabled ? 'ready' : 'disabled', dash.enabled)}`}>{dash.enabled ? 'Enabled' : 'Disabled'}</span></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </section>

      <section className="run-setup-card" aria-label="Elasticsearch and OpenSearch connections">
        <header className="run-setup-card-header">
          <div>
            <h3>Elasticsearch &amp; OpenSearch</h3>
            <p>Index patterns, field mappings, authentication modes, and collector routing.</p>
          </div>
          {elkCapture && (
            <span className="run-setup-badge">Run capture: {elkCapture.connection_name || elkCapture.connection_id}</span>
          )}
        </header>

        {connectivity.elkAccessRestricted && (
          <p className="run-setup-muted">
            Full Elasticsearch/OpenSearch connection definitions require Editor or Admin permissions; showing run-bound capture settings.
          </p>
        )}
        {connectivityErrors.elkConnections && <p className="advanced-inline-warning" role="status">{connectivityErrors.elkConnections}</p>}

        {connectivity.elkConnections.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Elasticsearch connections table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Connection</th>
                  <th scope="col">Product &amp; endpoint</th>
                  <th scope="col">Auth &amp; collection</th>
                  <th scope="col">Index pattern &amp; fields</th>
                  <th scope="col">Status</th>
                </tr>
              </thead>
              <tbody>
                {connectivity.elkConnections.map(conn => (
                  <tr key={conn.id}>
                    <th scope="row">{conn.name}<span className="run-setup-cell-sub"><code>{conn.id}</code></span></th>
                    <td>{conn.product || 'elasticsearch'}<span className="run-setup-cell-sub"><code>{conn.endpoint || conn.config?.endpoint || 'Not set'}</code></span></td>
                    <td>
                      {conn.auth_type || 'none'} · {conn.collection_mode || 'direct'}
                      {conn.collector_agent_id && <span className="run-setup-cell-sub"><code>{conn.collector_agent_id}</code></span>}
                    </td>
                    <td>
                      <code>{conn.index_pattern || '*'}</code>
                      <span className="run-setup-cell-sub">
                        ts: {conn.timestamp_field || '@timestamp'} · test_id: {conn.test_id_field || '—'} · trace: {conn.trace_id_field || '—'}
                      </span>
                    </td>
                    <td>
                      <span className={`run-setup-badge ${connectionTone(conn.last_check_status || conn.status, conn.enabled)}`}>
                        {conn.enabled ? (conn.last_check_status || conn.status) : 'disabled'}
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          !connectivity.elkAccessRestricted && !connectivityErrors.elkConnections && <EmptyState compact title="No Elasticsearch or OpenSearch connections configured." />
        )}
      </section>

      <section className="run-setup-card" aria-label="Dynatrace connections">
        <header className="run-setup-card-header">
          <div>
            <h3>Dynatrace (Classic &amp; Grail)</h3>
            <p>Environment/platform endpoints, OAuth/token modes, enabled signals, selectors, and scan budgets.</p>
          </div>
          {dynatraceCapture && (
            <span className="run-setup-badge">Run capture: {dynatraceCapture.connection_name || dynatraceCapture.connection_id}</span>
          )}
        </header>
        {connectivityErrors.dynatraceConnections && <p className="advanced-inline-warning" role="status">{connectivityErrors.dynatraceConnections}</p>}

        {connectivity.dynatraceConnections.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Dynatrace connections table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Connection</th>
                  <th scope="col">Endpoints</th>
                  <th scope="col">Auth &amp; collection</th>
                  <th scope="col">Enabled signals</th>
                  <th scope="col">Selectors &amp; health</th>
                </tr>
              </thead>
              <tbody>
                {connectivity.dynatraceConnections.map(conn => (
                  <tr key={conn.id}>
                    <th scope="row">{conn.name}<span className="run-setup-cell-sub"><code>{conn.id}</code></span></th>
                    <td>
                      {conn.environment_url && <code>{conn.environment_url}</code>}
                      {conn.platform_url && <span className="run-setup-cell-sub">Grail: <code>{conn.platform_url}</code></span>}
                    </td>
                    <td>
                      {conn.platform_auth_type || (conn.has_environment_token ? 'environment_token' : 'unconfigured')} · {conn.collection_mode || 'direct'}
                      <span className="run-setup-cell-sub">Poll every {conn.poll_interval_seconds}s</span>
                    </td>
                    <td>
                      {[
                        conn.metrics_enabled ? 'metrics' : null,
                        conn.problems_enabled ? 'problems' : null,
                        conn.logs_enabled ? 'logs' : null,
                        conn.events_enabled ? 'events' : null,
                        conn.spans_enabled ? 'spans' : null,
                        conn.grail_metrics_enabled ? 'grail metrics' : null,
                        conn.grail_events_enabled ? 'grail events' : null,
                      ].filter(Boolean).join(', ') || 'None'}
                      {conn.topology_mode ? <span className="run-setup-cell-sub">Topology: {conn.topology_mode}</span> : null}
                    </td>
                    <td>
                      <span className={`run-setup-badge ${connectionTone(conn.last_check_status || conn.status, conn.enabled)}`}>
                        {conn.enabled ? (conn.last_check_status || conn.status) : 'disabled'}
                      </span>
                      <span className="run-setup-cell-sub">{conn.metric_queries?.length || 0} metric queries</span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          !connectivityErrors.dynatraceConnections && (
            <EmptyState compact title="No Dynatrace connections configured for this project." />
          )
        )}
      </section>

      <section className="run-setup-card" aria-label="Monitoring collector agents and metric packs">
        <header className="run-setup-card-header">
          <div>
            <h3>Monitoring collector agents &amp; host/broker packs</h3>
            <p>Project collector agents and configured Linux, SSH, OTLP, JVM, cloud, or message-broker packs.</p>
          </div>
        </header>
        {connectivityErrors.collectors && <p className="advanced-inline-warning" role="status">{connectivityErrors.collectors}</p>}

        {connectivity.collectors.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Monitoring collector agents table" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Collector agent</th>
                  <th scope="col">Health status</th>
                  <th scope="col">Allowed metric packs</th>
                  <th scope="col">Last seen</th>
                </tr>
              </thead>
              <tbody>
                {connectivity.collectors.map(collector => (
                  <tr key={collector.id}>
                    <th scope="row">{collector.name}<span className="run-setup-cell-sub"><code>{collector.id}</code></span></th>
                    <td><span className={`run-setup-badge ${connectionTone(collector.health)}`}>{collector.health}</span></td>
                    <td>{collector.allowed_metric_packs?.join(', ') || 'Default packs'}</td>
                    <td>{formatSetupDateTime(collector.last_seen_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          !connectivityErrors.collectors && (
            <EmptyState compact title="No monitoring collector agents registered in this project." />
          )
        )}

        {infraAndMessagingSources.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Bound infrastructure &amp; messaging monitor sources</h4>
            <div className="run-setup-pill-list">
              {infraAndMessagingSources.map(source => (
                <span className="run-setup-badge" key={source.id}>
                  {source.name} ({source.pack} · {source.interval_seconds}s)
                </span>
              ))}
            </div>
          </div>
        )}
      </section>

      <section className="run-setup-card" aria-label="Telemetry pipeline, tracing and report outputs">
        <header className="run-setup-card-header">
          <div>
            <h3>Telemetry pipeline, tracing &amp; report outputs</h3>
            <p>Immutable telemetry admission budget policy, service endpoints, and configured run-end exports.</p>
          </div>
        </header>

        <TelemetryPolicy evidence={manifest?.telemetry_policy} embedded />

        {connectivityErrors.reportAutoOutputs && <p className="advanced-inline-warning" role="status">Report auto-outputs unavailable: {connectivityErrors.reportAutoOutputs}</p>}
        {connectivityErrors.systemServices && <p className="advanced-inline-warning" role="status">Platform service endpoints unavailable: {connectivityErrors.systemServices}</p>}

        <dl className="run-setup-kv-grid">
          <div className="run-setup-kv-item">
            <dt>Accepted telemetry policy ID</dt>
            <dd>{test.telemetry_acceptance_policy_id || 'System default'}</dd>
          </div>
          <div className="run-setup-kv-item">
            <dt>Budget policy ID</dt>
            <dd>{test.telemetry_budget_policy_id || manifest?.telemetry_policy?.policy?.policy_id || 'System thresholds'}</dd>
          </div>
          <div className="run-setup-kv-item">
            <dt>Client render evidence</dt>
            <dd>{clientRenderEvidenceOptIn ? 'Opted in for project' : 'Disabled'}</dd>
          </div>
          <div className="run-setup-kv-item">
            <dt>Configured report auto-outputs</dt>
            <dd>{connectivityErrors.reportAutoOutputs ? 'Unavailable' : connectivity.reportAutoOutputs.length > 0 ? `${connectivity.reportAutoOutputs.length} output${connectivity.reportAutoOutputs.length === 1 ? '' : 's'}` : 'None configured'}</dd>
          </div>
        </dl>

        {connectivity.systemServices?.services && connectivity.systemServices.services.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Platform service endpoints</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Platform service endpoints" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Service</th>
                    <th scope="col">Kind</th>
                    <th scope="col">Address / URL</th>
                    <th scope="col">Status</th>
                  </tr>
                </thead>
                <tbody>
                  {connectivity.systemServices.services.map(service => (
                    <tr key={service.id}>
                      <th scope="row">{service.name}<span className="run-setup-cell-sub">{service.source}</span></th>
                      <td>{service.kind}</td>
                      <td><code>{service.url || service.address || 'In-process'}</code></td>
                      <td><span className={`run-setup-badge ${connectionTone(service.status)}`}>{service.status}</span></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </section>
    </div>
  )
}
