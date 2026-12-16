import { useMemo } from 'react'

import type {
  GeneratorShardSummary,
  JavaVMShardOutcome,
  SystemInventoryGenerator,
  TestRunManifest,
  TestSummary,
} from '../types'
import { formatSetupDateTime, hasNonEmptyJson, continuityPolicyLabel } from './runSetupDetailsModel'
import type { RunSetupConnectivityData } from './useRunSetupConnectivity'
import RuntimeResourceReservations from './RuntimeResourceReservations'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import './RunSetupDetails.css'

interface Props {
  test: TestSummary
  manifest: TestRunManifest | null
  manifestError: string
  manifestLoading: boolean
  connectivity: RunSetupConnectivityData
  connectivityLoading: boolean
  connectivityError?: string
  onReloadConnectivity: () => void
}

const JAVA_VM_REASONS: Record<string, string> = {
  shared_jvm_runner_disabled: 'Java runner is not enabled',
  shared_jvm_requires_sidecar_runner: 'runner is not a sidecar',
  shared_jvm_unavailable: 'runner does not offer shared JVMs',
  shared_jvm_runtime_unsupported: 'needs Java 17 or 21',
  shared_jvm_classpath_unsupported: 'classpath has a directory or lacks the target class',
  shared_jvm_native_code_detected: 'native code found in the script jars',
  shared_jvm_inspection_incomplete: 'native-code scan could not finish',
  shared_jvm_inputs_unsupported: 'runtime or jars cannot be verified',
  shared_jvm_lifecycle_unsupported: 'script needs exactly one init, action and end call',
  shared_jvm_run_logic_unsupported: 'run logic is not sequential',
  shared_jvm_parameters_unsupported: 'parameters are not plain text',
  shared_jvm_open_workload_unsupported: 'open workloads are not supported',
  shared_jvm_init_at_once_unsupported: 'all-at-once initialization is not supported',
  shared_jvm_no_staged_vusers: 'group started with no VUsers',
  shared_jvm_disabled: 'runner does not allow shared JVMs',
  shared_jvm_runtime_rejected: 'runner could not prepare the Java runtime',
  shared_jvm_vm_parameter_invalid: 'a VM parameter is not allowed in shared JVMs',
  shared_jvm_qualification_failed: 'script could not be qualified for shared JVMs',
  shared_jvm_capacity_invalid: 'runner shared-JVM sizing is invalid',
  shared_jvm_loadrunner_threads_disabled: 'runner does not allow LoadRunner thread mode',
}

function describeJavaVMOutcome(vm: JavaVMShardOutcome): string {
  if (vm.mode === 'shared') {
    const jvms = vm.jvms ?? 0
    return `Shared JVMs · ${jvms} JVM${jvms === 1 ? '' : 's'}${vm.vusers_per_jvm ? `, up to ${vm.vusers_per_jvm} VUsers each` : ''}`
  }
  const reason = vm.reason ? JAVA_VM_REASONS[vm.reason] ?? vm.reason : ''
  return `One JVM per VUser${reason ? ` (shared JVMs not used: ${reason})` : ''}`
}

function formatMemoryLimit(bytes?: number): string {
  if (!bytes || bytes <= 0) return 'Not capped'
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GiB`
  return `${Math.round(bytes / (1024 * 1024))} MiB`
}

function formatWeightMap(weights?: Record<string, number>): string {
  if (!weights || Object.keys(weights).length === 0) return 'Not set'
  return Object.entries(weights).map(([key, value]) => `${key}: ${value}`).join(' · ')
}

function formatLabelMap(labels?: Record<string, string>): string {
  if (!labels || Object.keys(labels).length === 0) return 'None'
  return Object.entries(labels).map(([key, value]) => `${key}=${value}`).join(', ')
}

function readinessTone(status?: string): string {
  const normalized = (status || '').toLowerCase()
  if (normalized === 'ready' || normalized === 'healthy' || normalized === 'connected' || normalized === 'active') return 'tone-ready'
  if (normalized === 'degraded' || normalized === 'draining' || normalized === 'cordoned') return 'tone-warning'
  if (normalized === 'unreachable' || normalized === 'failed' || normalized === 'error') return 'tone-danger'
  return ''
}

export default function RunSetupControllersTab({
  test,
  manifest,
  manifestError,
  manifestLoading,
  connectivity,
  connectivityLoading,
  connectivityError,
  onReloadConnectivity,
}: Props) {
  const loadGenerators = manifest?.load_generators
  const assignment = loadGenerators?.assignment || test.assignment
  const shards: GeneratorShardSummary[] = loadGenerators?.generator_shards?.length
    ? loadGenerators.generator_shards
    : test.generator_shards || []
  const javaVmShards = shards.filter(shard => shard.java_vm)
  const javaHostShards = shards.filter(shard => shard.java_host)

  const controller = connectivity.systemInventory?.controller
  const dataPlatform = connectivity.systemInventory?.data_platform
  const fleetPoolsById = useMemo(
    () => new Map(connectivity.fleetPools.map(pool => [pool.id, pool])),
    [connectivity.fleetPools],
  )
  const clustersById = useMemo(
    () => new Map(connectivity.clusters.map(cluster => [cluster.id, cluster])),
    [connectivity.clusters],
  )
  const liveInventoryByTarget = useMemo(() => {
    const map = new Map<string, SystemInventoryGenerator>()
    for (const gen of connectivity.systemInventory?.generators || []) {
      map.set(gen.target, gen)
      if (gen.generator_id) map.set(gen.generator_id, gen)
    }
    return map
  }, [connectivity.systemInventory?.generators])

  const generatorRows = useMemo(() => {
    const seen = new Set<string>()
    const rows: Array<{
      key: string
      generatorId: string
      target: string
      region: string
      pool: string
      podName: string
      version: string
      protocols: string
      maxVusers: string
      limits: string
      status: string
    }> = []

    for (const inv of loadGenerators?.generator_inventory || []) {
      const targetKey = inv.target || inv.generator_id || ''
      if (targetKey) seen.add(targetKey)
      const sysGen = liveInventoryByTarget.get(inv.target || '') || liveInventoryByTarget.get(inv.generator_id || '')
      rows.push({
        key: `manifest-${targetKey || rows.length}`,
        generatorId: inv.generator_id || sysGen?.generator_id || 'Recorded generator',
        target: inv.target || sysGen?.target || 'Not recorded',
        region: inv.region || sysGen?.region || 'Unassigned',
        pool: sysGen?.pool_name || sysGen?.fleet_pool_id || 'Default',
        podName: sysGen?.pod_name || '—',
        version: sysGen?.version || '—',
        protocols: sysGen?.supported_protocols?.join(', ') || 'Recorded at queue time',
        maxVusers: sysGen?.max_vusers ? sysGen.max_vusers.toLocaleString() : '—',
        limits: sysGen ? `${sysGen.cpu_limit_cores || '—'} CPU / ${formatMemoryLimit(sysGen.memory_limit_bytes)}` : '—',
        status: sysGen ? `${sysGen.status}${sysGen.cordoned ? ' · cordoned' : sysGen.drain_state && sysGen.drain_state !== 'active' ? ` · ${sysGen.drain_state}` : ''}` : 'Snapshot entry',
      })
    }

    for (const sysGen of connectivity.systemInventory?.generators || []) {
      if (seen.has(sysGen.target) || (sysGen.generator_id && seen.has(sysGen.generator_id))) continue
      rows.push({
        key: `inventory-${sysGen.generator_id || sysGen.target}`,
        generatorId: sysGen.generator_id,
        target: sysGen.target,
        region: sysGen.region || 'Unassigned',
        pool: sysGen.pool_name || sysGen.fleet_pool_id || 'Default',
        podName: sysGen.pod_name || '—',
        version: sysGen.version || '—',
        protocols: sysGen.supported_protocols?.join(', ') || 'Standard bundle',
        maxVusers: sysGen.max_vusers ? sysGen.max_vusers.toLocaleString() : '—',
        limits: `${sysGen.cpu_limit_cores || '—'} CPU / ${formatMemoryLimit(sysGen.memory_limit_bytes)}`,
        status: `${sysGen.status}${sysGen.cordoned ? ' · cordoned' : sysGen.drain_state && sysGen.drain_state !== 'active' ? ` · ${sysGen.drain_state}` : ''}`,
      })
    }

    return rows
  }, [connectivity.systemInventory?.generators, liveInventoryByTarget, loadGenerators?.generator_inventory])

  const selectedPool = assignment?.pool_id ? fleetPoolsById.get(assignment.pool_id) : undefined
  const selectedCluster = selectedPool?.cluster_id ? clustersById.get(selectedPool.cluster_id) : undefined

  return (
    <div className="run-setup-stack">
      <section className="run-setup-card" aria-label="Controller topology and execution ownership">
        <header className="run-setup-card-header">
          <div>
            <h3>Controller topology &amp; execution ownership</h3>
            <p>Controller process mode, HA failover continuity policy, slot ownership, and backing storage topology.</p>
          </div>
          <div className="run-setup-card-actions">
            {connectivity.systemInventory?.execution_mode && (
              <span className="run-setup-badge">{connectivity.systemInventory.execution_mode} mode</span>
            )}
            <button type="button" className="btn btn-ghost btn-sm" onClick={onReloadConnectivity} disabled={connectivityLoading}>
              {connectivityLoading ? 'Refreshing…' : 'Refresh connectivity'}
            </button>
          </div>
        </header>

        {connectivityError && <p className="advanced-inline-warning" role="status">Controller inventory notice: {connectivityError}</p>}
        {manifestError && <p className="advanced-inline-warning" role="status">Manifest infrastructure record unavailable: {manifestError}</p>}

        <dl className="run-setup-kv-grid">
          <div className="run-setup-kv-item"><dt>Execution mode</dt><dd>{connectivity.systemInventory?.execution_mode || controller?.execution_mode || 'Not reported'}</dd></div>
          <div className="run-setup-kv-item"><dt>Controller ID</dt><dd><code>{controller?.id || 'Local controller'}</code></dd></div>
          <div className="run-setup-kv-item"><dt>Controller address</dt><dd><code>{controller?.address || 'Loopback / in-process'}</code></dd></div>
          <div className="run-setup-kv-item"><dt>Controller version</dt><dd>{controller?.version || '—'}</dd></div>
          <div className="run-setup-kv-item"><dt>Run owner controller</dt><dd><code>{test.owner_controller_id || controller?.id || 'Primary'}</code></dd></div>
          <div className="run-setup-kv-item"><dt>Execution slot</dt><dd>{typeof test.execution_slot === 'number' ? `Slot ${test.execution_slot}` : 'Slot 0 (default)'}</dd></div>
          <div className="run-setup-kv-item"><dt>Controller failover policy</dt><dd>{continuityPolicyLabel(test.continuity, assignment?.failover_policy)}</dd></div>
          <div className="run-setup-kv-item"><dt>Execution generation</dt><dd>{test.continuity?.execution_generation ?? 'Single leader'}</dd></div>
        </dl>

        {test.continuity?.failovers && test.continuity.failovers.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Recorded controller failovers</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Controller failovers" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Adopted</th>
                    <th scope="col">Generation</th>
                    <th scope="col">Unobserved gap</th>
                    <th scope="col">Generators</th>
                  </tr>
                </thead>
                <tbody>
                  {test.continuity.failovers.map(failover => (
                    <tr key={`${failover.prior_generation}-${failover.generation}`}>
                      <td>{formatSetupDateTime(failover.adopted_at)}</td>
                      <td>{failover.prior_generation} → {failover.generation}</td>
                      <td>{failover.gap_seconds !== undefined || failover.last_observed_at ? `${(failover.gap_seconds ?? 0).toFixed(1)} s` : 'Not recorded'}</td>
                      <td>{failover.adopted_generators} adopted{failover.completed_generators ? ` · ${failover.completed_generators} finished during gap` : ''}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}

        {dataPlatform && (
          <div className="run-setup-subsection">
            <h4>Controller data platform</h4>
            <dl className="run-setup-kv-grid">
              <div className="run-setup-kv-item"><dt>Metadata repository</dt><dd>{dataPlatform.metadata_store}</dd></div>
              <div className="run-setup-kv-item"><dt>Archive backend</dt><dd>{dataPlatform.archive_backend}{dataPlatform.archive_uri_prefix ? ` (${dataPlatform.archive_uri_prefix})` : ''}</dd></div>
              <div className="run-setup-kv-item"><dt>Live state cache</dt><dd>{dataPlatform.cache_backend}{dataPlatform.cache_fanout ? ` · ${dataPlatform.cache_fanout}` : ''}</dd></div>
              <div className="run-setup-kv-item"><dt>Metrics retention</dt><dd>{dataPlatform.metrics_retention}</dd></div>
            </dl>
          </div>
        )}

        {connectivity.controllers && connectivity.controllers.controllers.length > 0 && (
          <div className="run-setup-subsection">
            <h4>Scale-out controller instances</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Controller instances" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Slot</th>
                    <th scope="col">Controller ID</th>
                    <th scope="col">Internal address</th>
                    <th scope="col">State</th>
                    <th scope="col">Version</th>
                  </tr>
                </thead>
                <tbody>
                  {connectivity.controllers.controllers.map(item => (
                    <tr key={item.id}>
                      <th scope="row">{item.execution_slot ?? 'Standby'}</th>
                      <td><code>{item.id}</code></td>
                      <td><code>{item.internal_addr}</code></td>
                      <td>{item.state}</td>
                      <td>{item.build_version}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}

        {hasNonEmptyJson(loadGenerators?.execution_settings) && (
          <details className="run-setup-disclosure">
            <summary>Execution engine defaults &amp; environment</summary>
            <div className="run-setup-disclosure-body">
              <pre className="run-setup-pre">{JSON.stringify({ execution_settings: loadGenerators?.execution_settings, controller_env: loadGenerators?.controller_env }, null, 2)}</pre>
            </div>
          </details>
        )}
      </section>

      <section className="run-setup-card" aria-label="Load generator assignment and shard allocations">
        <header className="run-setup-card-header">
          <div>
            <h3>Load generator assignment &amp; shard distribution</h3>
            <p>Placement rules, managed pool / Kubernetes cluster targeting, and per-group generator VUser shards.</p>
          </div>
          <span className="run-setup-badge">{manifestLoading ? 'Loading…' : `${shards.length} ${shards.length === 1 ? 'shard' : 'shards'}`}</span>
        </header>

        <dl className="run-setup-kv-grid">
          <div className="run-setup-kv-item"><dt>Assignment mode</dt><dd>{assignment?.mode || 'auto'}</dd></div>
          <div className="run-setup-kv-item"><dt>Shard strategy</dt><dd>{assignment?.shard_strategy || 'capacity_weighted'}</dd></div>
          <div className="run-setup-kv-item"><dt>Sharing mode</dt><dd>{assignment?.sharing_mode || 'shared'}</dd></div>
          <div className="run-setup-kv-item"><dt>Selected targets</dt><dd>{assignment?.selected_targets?.join(', ') || 'Automatic discovery'}</dd></div>
          <div className="run-setup-kv-item"><dt>Fleet pool</dt><dd>{selectedPool ? `${selectedPool.name} (${selectedPool.cloud_provider})` : assignment?.pool_id || 'Unpinned default'}</dd></div>
          <div className="run-setup-kv-item"><dt>Required labels</dt><dd>{formatLabelMap(assignment?.required_labels)}</dd></div>
          <div className="run-setup-kv-item"><dt>Region weights</dt><dd>{formatWeightMap(assignment?.region_weights)}</dd></div>
          <div className="run-setup-kv-item"><dt>Load zone weights</dt><dd>{formatWeightMap(assignment?.load_zone_weights)}</dd></div>
          <div className="run-setup-kv-item"><dt>Tolerate generator loss</dt><dd>{assignment?.tolerate_generator_loss ? 'Enabled' : 'Disabled'}</dd></div>
          {assignment?.recovery_spare_vusers !== undefined && (
            <div className="run-setup-kv-item"><dt>Recovery spare VUsers</dt><dd>{assignment.recovery_spare_vusers}</dd></div>
          )}
        </dl>

        {selectedCluster && (
          <div className="run-setup-subsection">
            <h4>Registered Kubernetes cluster target</h4>
            <dl className="run-setup-kv-grid">
              <div className="run-setup-kv-item"><dt>Cluster</dt><dd>{selectedCluster.name} ({selectedCluster.kind.toUpperCase()})</dd></div>
              <div className="run-setup-kv-item"><dt>Namespace</dt><dd><code>{selectedCluster.namespace}</code></dd></div>
              <div className="run-setup-kv-item"><dt>API server</dt><dd><code>{selectedCluster.api_server_url || 'In-cluster'}</code></dd></div>
              <div className="run-setup-kv-item"><dt>Auth / TLS mode</dt><dd>{selectedCluster.auth_mode} · {selectedCluster.tls_mode}</dd></div>
            </dl>
          </div>
        )}

        {shards.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Generator shard allocations" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Group</th>
                  <th scope="col">Generator target</th>
                  <th scope="col">Planned VUsers</th>
                  <th scope="col">Shard strategy</th>
                </tr>
              </thead>
              <tbody>
                {shards.map((shard, index) => (
                  <tr key={`${shard.group}-${shard.target}-${index}`}>
                    <th scope="row">{shard.group}</th>
                    <td><code>{shard.target}</code></td>
                    <td>{shard.vusers}</td>
                    <td>{shard.shard_strategy || 'Default'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <EmptyState compact title="No generator shards assigned yet." />
        )}

        <RuntimeResourceReservations shards={shards} />

        {javaVmShards.length > 0 && (
          <section className="run-setup-subsection" aria-label="Java VMs">
            <h4>Java VMs</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Java VM staging" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Group</th>
                    <th scope="col">Target</th>
                    <th scope="col">JVM staging outcome</th>
                  </tr>
                </thead>
                <tbody>
                  {javaVmShards.map((shard, index) => (
                    <tr key={`javavm-${shard.group}-${shard.target}-${index}`}>
                      <th scope="row">{shard.group}</th>
                      <td><code>{shard.target}</code></td>
                      <td>
                        {describeJavaVMOutcome(shard.java_vm!)}
                        {shard.java_vm?.warnings?.includes('shared_jvm_script_heap_ignored') && (
                          <span className="run-setup-cell-sub">Script heap settings replaced by runner shared-JVM heap.</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}

        {javaHostShards.length > 0 && (
          <section className="run-setup-subsection" aria-label="Java host reservations">
            <h4>Java host reservations</h4>
            <div className="run-setup-table-wrap" role="region" aria-label="Prepared Java host allocation" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Group &amp; target</th>
                    <th scope="col">Execution mode &amp; profile</th>
                    <th scope="col">Reservation ID</th>
                    <th scope="col">Prepared / admitted</th>
                    <th scope="col">Host / VUser ceiling</th>
                  </tr>
                </thead>
                <tbody>
                  {javaHostShards.map((shard, index) => {
                    const host = shard.java_host!
                    return (
                      <tr key={`javahost-${shard.group}-${shard.target}-${index}`}>
                        <th scope="row">{shard.group} · <code>{shard.target}</code></th>
                        <td>{host.mode} · {host.containment} · <code>{host.profile.profile_id}</code></td>
                        <td><code>{host.reservation_id || 'Pending'}</code></td>
                        <td>{host.prepared_vusers ?? 0} / {host.admitted_vusers ?? 0}</td>
                        <td>{host.max_hosts} / {host.max_vusers}</td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          </section>
        )}
      </section>

      <section className="run-setup-card" aria-label="Generator target capabilities and capacity sizing">
        <header className="run-setup-card-header">
          <div>
            <h3>Connected load generator capabilities &amp; sizing</h3>
            <p>Static gRPC target inventory, supported protocol capabilities, resource ceilings, and pre-run sizing estimate.</p>
          </div>
          {connectivityLoading && !connectivity.systemInventory && <LoadingState what="generator inventory" inline />}
        </header>

        {generatorRows.length > 0 ? (
          <div className="run-setup-table-wrap" role="region" aria-label="Generator capability inventory" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Generator ID</th>
                  <th scope="col">Target endpoint</th>
                  <th scope="col">Region &amp; pool</th>
                  <th scope="col">Status</th>
                  <th scope="col">Supported protocols</th>
                  <th scope="col">Configured limits</th>
                </tr>
              </thead>
              <tbody>
                {generatorRows.map(row => (
                  <tr key={row.key}>
                    <th scope="row">
                      <code>{row.generatorId}</code>
                      {row.podName !== '—' && <span className="run-setup-cell-sub">{row.podName}</span>}
                    </th>
                    <td><code>{row.target}</code>{row.version !== '—' && <span className="run-setup-cell-sub">{row.version}</span>}</td>
                    <td>{row.region}<span className="run-setup-cell-sub">{row.pool}</span></td>
                    <td><span className={`run-setup-badge ${readinessTone(row.status)}`}>{row.status}</span></td>
                    <td>{row.protocols}</td>
                    <td>{row.maxVusers !== '—' ? `${row.maxVusers} max VUsers · ` : ''}{row.limits}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <EmptyState compact title="No generator target records available." />
        )}

        {test.capacity_advisory && (
          <div className="run-setup-subsection">
            <h4>Pre-run capacity sizing model</h4>
            <dl className="run-setup-kv-grid">
              <div className="run-setup-kv-item"><dt>Recommended generators</dt><dd>{test.capacity_advisory.recommended_generators}</dd></div>
              <div className="run-setup-kv-item"><dt>Available at planning</dt><dd>{test.capacity_advisory.available_generators}</dd></div>
              <div className="run-setup-kv-item"><dt>Primary bottleneck</dt><dd>{test.capacity_advisory.bottleneck || 'cpu'}</dd></div>
              <div className="run-setup-kv-item"><dt>Estimated footprint</dt><dd>{test.capacity_advisory.estimated_total.cpu_cores.toFixed(2)} CPU · {Math.round(test.capacity_advisory.estimated_total.memory_mb)} MB · {Math.round(test.capacity_advisory.estimated_total.network_mbps)} Mbps</dd></div>
              <div className="run-setup-kv-item"><dt>Reserved headroom</dt><dd>{test.capacity_advisory.headroom_pct}%</dd></div>
              <div className="run-setup-kv-item"><dt>Complexity score</dt><dd>{test.capacity_advisory.complexity_score.toFixed(2)}</dd></div>
            </dl>
          </div>
        )}
      </section>
    </div>
  )
}
