// Run monitor sources shares the analysis workspace's card layout.
import './AnalysisWorkspace.css'
import ElasticSourceFields from './ElasticSourceFields'
import { emptyElasticSelection } from './elasticMonitoringModel'
import SolaceManagementSourceFields from './SolaceManagementSourceFields'
import { newSolaceIdentity, newSolaceScope, solaceSourceAvailable, solaceSourceError } from './solaceManagementSource'
import ServiceBusManagementSourceFields from './ServiceBusManagementSourceFields'
import { newServiceBusIdentity, newServiceBusScope, serviceBusSourceAvailable, serviceBusSourceError } from './serviceBusManagementSource'
import KafkaManagementSourceFields from './KafkaManagementSourceFields'
import { kafkaSourceError, newKafkaIdentity, newKafkaScope } from './kafkaManagementSource'
import ManagementCollectionState from "./ManagementCollectionState"
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import LazyLoadBoundary from './LazyLoadBoundary'
import { emptyPrometheusSelection } from './prometheusConnectionModel'
import DynatraceSourceFields from './DynatraceSourceFields'
import { emptyDynatraceSelection } from '../types/dynatrace'
import { monitorSourceSelectionComplete } from './monitorProviderModel'
import type { ManagementSource, Source } from './RunMonitorTimeline'
import { request } from '../hooks/apiClient'
import { useMonitoringCapabilitiesQuery } from './useMonitoringCapabilities'
import type { MonitoringCollectorListResponse } from '../types'
import { settingsHref } from './settingsNavigation'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'

// The Prometheus source fields render only for a prometheus-query source, so
// they load on use.
const PrometheusSourceFields = lazy(() => import('./PrometheusSourceFields'))

// Provider forms retain their typed selections; management forms edit only their
// separate approval fields and receive no provider-specific execution settings.
const managementSource = (source: Source): ManagementSource => ({ ...source, project_id: source.project_id ?? '', appdynamics: undefined, prometheus: undefined, dynatrace: undefined, elastic: undefined, executor_mode: undefined })
const emptySource = (): Source => ({ project_id: '', id: '', name: '', revision: 0, collector_id: '', pack: 'linux-hosts', interval_seconds: 15, enabled: true })
const sourcePacks = ['linux-hosts', 'go-runtime', 'prometheus', 'ssh-linux', 'otel-metrics', 'jmx', 'jdbc', 'cloudwatch', 'azure-monitor', 'dynatrace', 'prometheus-query', 'elastic']
const sourcesPath = (project: string) => `/projects/${encodeURIComponent(project)}/monitor-sources`

function buildSourceDraftForPack(base: Source, nextPack: string, projectId?: string): Source {
  const interval_seconds = nextPack === 'elastic'
    ? 10
    : nextPack === 'prometheus-query'
      ? 30
      : nextPack === 'dynatrace'
        ? 60
        : ['cloudwatch', 'azure-monitor'].includes(nextPack)
          ? Math.max(60, base.interval_seconds)
          : ['servicebus-runtime', 'solace-semp'].includes(nextPack)
            ? Math.max(30, base.interval_seconds)
            : nextPack === 'kafka-offsets'
              ? Math.max(10, base.interval_seconds)
              : base.interval_seconds
  return {
    ...base,
    pack: nextPack,
    destination: '',
    credential_ref: '',
    collector_public_key: '',
    connection_id: undefined,
    executor_mode: ['dynatrace', 'prometheus-query', 'elastic'].includes(nextPack) ? 'direct' : undefined,
    appdynamics: undefined,
    elastic: nextPack === 'elastic' && projectId ? emptyElasticSelection(projectId) : undefined,
    dynatrace: nextPack === 'dynatrace' ? emptyDynatraceSelection() : undefined,
    prometheus: nextPack === 'prometheus-query' ? emptyPrometheusSelection() : undefined,
    management_scope: nextPack === 'solace-semp'
      ? newSolaceScope()
      : nextPack === 'servicebus-runtime'
        ? newServiceBusScope()
        : nextPack === 'kafka-offsets'
          ? newKafkaScope()
          : undefined,
    management_identity: nextPack === 'solace-semp'
      ? newSolaceIdentity()
      : nextPack === 'servicebus-runtime'
        ? newServiceBusIdentity()
        : nextPack === 'kafka-offsets'
          ? newKafkaIdentity()
          : undefined,
    interval_seconds,
  }
}

export function RunMonitorSources({
  projectId,
  canManage = false,
  showEnableHint = false,
  currentHash,
  requestedPack,
  onSummaryChange,
  onPackBindingsChange,
}: {
  projectId?: string
  canManage?: boolean
  /** Tell an administrator how the project gate is enabled. */
  showEnableHint?: boolean
  currentHash?: string
  requestedPack?: { pack: string; nonce: number } | null
  onSummaryChange?: (summary: {
    status: 'no-project' | 'checking' | 'disabled' | 'enabled' | 'error'
    sourceCount: number
    collectorCount: number
    error?: string
  }) => void
  onPackBindingsChange?: (bindings: { configuredPacks: string[]; enabledMessagingPacks: string[] }) => void
}) {
  const onSummaryChangeRef = useRef(onSummaryChange)
  onSummaryChangeRef.current = onSummaryChange
  const onPackBindingsChangeRef = useRef(onPackBindingsChange)
  onPackBindingsChangeRef.current = onPackBindingsChange
  const { capabilities, error: capabilitiesError, retry: retryCapabilities } = useMonitoringCapabilitiesQuery(projectId)
  const enabled = capabilities?.monitoring_enabled === true
  const kafkaManagementAvailable = capabilities?.messaging_management_enabled === true && capabilities.messaging_management_packs?.includes('kafka-offsets') === true
  const serviceBusManagementAvailable = serviceBusSourceAvailable(capabilities)
  const solaceManagementAvailable = solaceSourceAvailable(capabilities)
  const enabledMessagingPacks = [
    ...(kafkaManagementAvailable ? ['kafka-offsets'] : []),
    ...(serviceBusManagementAvailable ? ['servicebus-runtime'] : []),
    ...(solaceManagementAvailable ? ['solace-semp'] : []),
  ]
  const availablePacks = [...sourcePacks, ...enabledMessagingPacks]
  const [sources, setSources] = useState<Source[]>([])
  const [collectors, setCollectors] = useState<MonitoringCollectorListResponse['collectors']>([])
  const [sourcesSettled, setSourcesSettled] = useState(false)
  const [fetchError, setFetchError] = useState('')
  const [draft, setDraft] = useState<Source>(emptySource)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const [sourceValidation, setSourceValidation] = useState('')
  const operation = useRef<AbortController | undefined>(undefined)
  const nameInputRef = useRef<HTMLInputElement>(null)
  const handledPackNonceRef = useRef<number | null>(null)
  useEffect(() => {
    operation.current?.abort(); setDraft(emptySource()); setCollectors([]); setSourcesSettled(false); setFetchError(''); setError(''); setBusy(false)
  }, [projectId])
  useEffect(() => {
    if (!requestedPack || requestedPack.nonce === handledPackNonceRef.current) return
    if (!enabled || !projectId || !canManage) return
    handledPackNonceRef.current = requestedPack.nonce
    setDraft(buildSourceDraftForPack(emptySource(), requestedPack.pack, projectId))
    setError('')
    nameInputRef.current?.focus()
  }, [canManage, enabled, projectId, requestedPack])
  useEffect(() => {
    const c = new AbortController(); setSources([])
    if (enabled && projectId) {
      setSourcesSettled(false)
      setFetchError('')
      void Promise.all([request<Source[]>(sourcesPath(projectId), { signal: c.signal }), request<MonitoringCollectorListResponse>(`/monitoring/collectors?project_id=${encodeURIComponent(projectId)}`, { signal: c.signal })])
        .then(([s, collectors]) => { if (!c.signal.aborted) { setSources(s); setCollectors(collectors.collectors); setFetchError(''); setSourcesSettled(true) } })
        .catch(e => { if (!c.signal.aborted) { setFetchError(String(e)); setSourcesSettled(true) } })
    } else {
      setFetchError('')
    }
    return () => { c.abort(); operation.current?.abort() }
  }, [enabled, projectId, refresh])
  const sourceStatus: 'no-project' | 'checking' | 'disabled' | 'enabled' | 'error' = !projectId
    ? 'no-project'
    : capabilitiesError
      ? 'error'
      : capabilities === undefined
        ? 'checking'
        : !enabled
          ? 'disabled'
          : !sourcesSettled
            ? 'checking'
            : 'enabled'
  const sourceError = capabilitiesError || fetchError
  const sourceCount = sources.length
  const collectorCount = collectors.length
  const configuredPacksKey = sources.map(source => source.pack).sort().join('|')
  const messagingPacksKey = enabledMessagingPacks.join('|')
  useEffect(() => {
    onSummaryChangeRef.current?.({
      status: sourceStatus,
      sourceCount,
      collectorCount,
      ...(sourceError ? { error: sourceError } : {}),
    })
  }, [collectorCount, sourceCount, sourceError, sourceStatus])
  useEffect(() => {
    const configuredPacks = configuredPacksKey ? Array.from(new Set(configuredPacksKey.split('|'))) : []
    const enabledPacks = messagingPacksKey ? messagingPacksKey.split('|') : []
    onPackBindingsChangeRef.current?.({ configuredPacks, enabledMessagingPacks: enabledPacks })
  }, [configuredPacksKey, messagingPacksKey])
  if (projectId && capabilitiesError) {
    return (
      <div className="monitor-body">
        <p className="monitor-hint" role="alert">{capabilitiesError}</p>
        <button type="button" className="btn btn-secondary btn-sm" onClick={retryCapabilities}>Retry</button>
      </div>
    )
  }
  if (!enabled || !projectId) {
    return (
      <div className="monitor-body">
        <p className="monitor-hint">
          Run-bound monitoring is not enabled for this project.
          {showEnableHint && <> It is enabled per project in the controller configuration (<code>APEXLOAD_RUN_MONITOR_PROJECTS</code>).</>}
        </p>
        {projectId && (
          <div className="monitor-inline-link-row">
            {showEnableHint && (
              <a className="related-link" href={settingsHref('platform', currentHash ?? '')}>
                Controller settings
              </a>
            )}
            <a className="related-link" href={preserveWorkspaceScopeHref('#/docs?guide=user-guide&article=monitoring-governance', currentHash ?? '')}>
              Monitoring governance guide
            </a>
          </div>
        )}
      </div>
    )
  }
  const savedDraftSource = sources.find(source => source.id === draft.id && source.pack === draft.pack)
  const savedManagementSource = savedDraftSource ? managementSource(savedDraftSource) : undefined
  // Direct packs query their own connection; every other pack runs on a collector.
  const needsCollector = !['dynatrace', 'prometheus-query', 'elastic'].includes(draft.pack)
  const saveBlockedReason = !draft.name.trim()
    ? 'Enter a name for the source.'
    : needsCollector && !draft.collector_id
      ? collectors.length ? 'Choose the collector that will run this pack.' : 'Register a collector for this project first.'
      : ''
  const showCollectors = () => document.querySelector<HTMLElement>('[data-card-id="collectors"]')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  const changeManagementSource = (next: ManagementSource) => setDraft(current => ({ ...current, management_scope: next.management_scope, management_identity: next.management_identity, collector_public_key: next.collector_public_key }))
  const save = async (remove = false) => {
    const c = new AbortController(); operation.current = c; setBusy(true); setError('')
    try {
      if (!remove && draft.pack === 'kafka-offsets') {
        if (!kafkaManagementAvailable) throw new Error('Kafka management configuration is unavailable for this project.')
        const invalid = kafkaSourceError(managementSource(draft))
        if (invalid) throw new Error(invalid)
      }
      if (!remove && draft.pack === 'servicebus-runtime') {
        if (!serviceBusManagementAvailable) throw new Error('Service Bus management configuration is unavailable for this project.')
        const invalid = serviceBusSourceError(managementSource(draft))
        if (invalid) throw new Error(invalid)
      }
      if (!remove && draft.pack === 'solace-semp') {
        if (!solaceManagementAvailable) throw new Error('Solace management configuration is unavailable for this project.')
        const invalid = solaceSourceError(managementSource(draft))
        if (invalid) throw new Error(invalid)
      }
      const path = `${sourcesPath(projectId)}${draft.id ? `/${encodeURIComponent(draft.id)}` : ''}${remove ? `?revision=${draft.revision}` : ''}`
      await request(path, { method: remove ? 'DELETE' : draft.id ? 'PUT' : 'POST', signal: c.signal, ...(remove ? {} : { body: JSON.stringify({ ...draft, id: draft.id || undefined }) }) })
      if (!c.signal.aborted) { setDraft(emptySource()); setRefresh(x => x + 1) }
    } catch (e) { if (!c.signal.aborted) setError(String(e)) } finally { if (!c.signal.aborted) setBusy(false) }
  }
  return <section className="analysis-workspace run-monitor-sources monitor-body" aria-label="Run monitor sources">
    <p className="monitor-status-note">Sources are captured when a run starts. Edits apply to subsequent runs. Collection continues through pauses.</p>
    {(error || fetchError) && <p className="form-error" role="alert">{error || fetchError}</p>}
    {draft.id && draft.management_scope && <ManagementCollectionState key={`${projectId}:${draft.id}`} projectId={projectId} sourceId={draft.id} canManage={canManage} />}
    {sources.length > 0 && (
      <div className="run-monitor-source-scroll" tabIndex={0} role="region" aria-label="Saved run monitor sources">
        <ul className="run-monitor-source-list">{sources.map(source => <li key={source.id}>{source.name} · {source.pack} · revision {source.revision} · {source.enabled ? 'enabled' : 'disabled'} {canManage && <button type="button" className="btn btn-secondary btn-sm" disabled={busy || source.pack === 'appdynamics'} onClick={() => setDraft(source)}>Edit {source.name}</button>}</li>)}</ul>
      </div>
    )}
    {canManage && <fieldset disabled={busy}>
      <legend>{draft.id ? 'Edit source' : 'New source'}</legend>
      <label>Name (required)<input ref={nameInputRef} value={draft.name} maxLength={256} required aria-required="true" onChange={e => setDraft({ ...draft, name: e.target.value })} /></label>
      <label>Collector{needsCollector ? ' (required)' : ''}<select disabled={!needsCollector || collectors.length === 0} required={needsCollector} aria-required={needsCollector || undefined} value={draft.collector_id} onChange={e => setDraft({ ...draft, collector_id: e.target.value })}><option value="">{needsCollector && collectors.length === 0 ? 'No collector registered' : 'Select a collector'}</option>{collectors.map(c => <option key={c.id} value={c.id}>{c.name} · {c.health}</option>)}</select></label>
      {needsCollector && collectors.length === 0 && <p className="run-monitor-empty-collector" role="status">No collector is registered for this project, and this pack runs on one. <button type="button" className="btn btn-ghost btn-sm" onClick={showCollectors}>Go to Collectors</button></p>}
      <label>Pack<select value={draft.pack} onChange={e => setDraft(current => buildSourceDraftForPack(current, e.target.value, projectId))}>{!availablePacks.includes(draft.pack) && <option value={draft.pack} disabled>{draft.pack} (configured management pack)</option>}{availablePacks.map(p => <option key={p}>{p}</option>)}</select></label>
      {!['linux-hosts', 'go-runtime', 'dynatrace', 'prometheus-query', 'elastic'].includes(draft.pack) && <label>Approved destination<input type={['kafka-offsets', 'servicebus-runtime', 'solace-semp'].includes(draft.pack) ? 'text' : 'url'} value={draft.destination ?? ''} onChange={e => setDraft({ ...draft, destination: e.target.value })} /></label>}
      <label>Dependency identity<input value={draft.service ?? ''} maxLength={128} onChange={e => setDraft({ ...draft, service: e.target.value })} /><small>Exact dependency label used to link collected evidence.</small></label>
      {['ssh-linux', 'jmx', 'jdbc'].includes(draft.pack) && <>
        <label>Project credential secret name<input value={draft.credential_ref ?? ''} maxLength={128} onChange={e => setDraft({ ...draft, credential_ref: e.target.value })} /></label>
        <label>Collector X25519 public key<input value={draft.collector_public_key ?? ''} onChange={e => setDraft({ ...draft, collector_public_key: e.target.value })} /><small>Enroll the public key from the approved collector. Jobs seal credentials to this key.</small></label>
      </>}
      {draft.pack === 'kafka-offsets' && <KafkaManagementSourceFields source={managementSource(draft)} savedSource={savedManagementSource} available={kafkaManagementAvailable} onChange={changeManagementSource} />}
      {draft.pack === 'servicebus-runtime' && <ServiceBusManagementSourceFields source={managementSource(draft)} savedSource={savedManagementSource} available={serviceBusManagementAvailable} onChange={changeManagementSource} />}
      {draft.pack === 'solace-semp' && <SolaceManagementSourceFields source={managementSource(draft)} savedSource={savedManagementSource} available={solaceManagementAvailable} onChange={changeManagementSource} />}
      {draft.pack === 'prometheus-query' && <LazyLoadBoundary title="The Prometheus source fields could not be loaded.">
        <Suspense fallback={null}><PrometheusSourceFields projectId={projectId} source={draft} onChange={setDraft} /></Suspense>
      </LazyLoadBoundary>}
      {draft.pack === 'elastic' && <ElasticSourceFields key={draft.id || 'new'} projectId={projectId} source={draft} onChange={setDraft} onValidationChange={setSourceValidation} />}
      {draft.pack === 'dynatrace' && <DynatraceSourceFields projectId={projectId} source={draft} currentHash={currentHash} onChange={setDraft} />}
      <label>Collection interval (seconds)<input type="number" min={['dynatrace', 'cloudwatch', 'azure-monitor'].includes(draft.pack) ? 60 : ['servicebus-runtime', 'solace-semp'].includes(draft.pack) ? 30 : draft.pack === 'kafka-offsets' ? 10 : 1} max={3600} value={draft.interval_seconds} onChange={e => setDraft({ ...draft, interval_seconds: Number(e.target.value) })} /></label>
      <label><input type="checkbox" checked={draft.enabled} onChange={e => setDraft({ ...draft, enabled: e.target.checked })} />Enabled</label>
      {saveBlockedReason && <p id="run-monitor-save-reason" className="run-monitor-save-reason">{saveBlockedReason}</p>}
      <button type="button" className="btn btn-primary btn-sm" aria-describedby={saveBlockedReason ? 'run-monitor-save-reason' : undefined} disabled={Boolean(saveBlockedReason) || !draft.name || (draft.pack === 'elastic' && Boolean(sourceValidation)) || !monitorSourceSelectionComplete(draft) || (draft.pack === 'kafka-offsets' && (!kafkaManagementAvailable || !!kafkaSourceError(managementSource(draft)))) || (draft.pack === 'servicebus-runtime' && (!serviceBusManagementAvailable || !!serviceBusSourceError(managementSource(draft)))) || (draft.pack === 'solace-semp' && (!solaceManagementAvailable || !!solaceSourceError(managementSource(draft))))} onClick={() => void save()}>Save monitor source</button>
      {draft.id && <><button type="button" className="btn btn-danger btn-sm" onClick={() => void save(true)}>Delete source</button><button type="button" className="btn btn-secondary btn-sm" onClick={() => setDraft(emptySource())}>New source</button></>}
    </fieldset>}
  </section>
}

// Scenario monitor bindings live in their own lazy-loaded module so
// Scenario Builder does not statically pull monitoring timelines into its entry.
export { ScenarioMonitorBindings } from './ScenarioMonitorBindings'
