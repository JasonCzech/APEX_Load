import TelemetryPolicy from './TelemetryPolicy'
import RuntimeResourceReservations from './RuntimeResourceReservations'
import RunInputsSummary from './RunInputsSummary'
import { isValidElement, useMemo, useState, type ReactNode } from 'react'

import {
  GeneratorShardSummary,
  JavaVMShardOutcome,
  TestRunManifest,
  TestRunManifestConfiguration,
  TestRunManifestRuntimeChange,
  TestRunManifestScript,
} from '../types'
import { copyTextToClipboard } from '../utils/clipboardUtils'
import { downloadBlob } from '../utils/fileUtils'
import { formatDateTime } from '../utils/dateTime'
import { EffectiveRuntimeSettingsView } from './runtime-settings/EffectiveRuntimeSettingsView'
import { RUN_DEFAULT_LABEL } from './runtime-settings/runtimeValueProvenance'
import { effectiveRuntimeSourcesFromManifest } from './runtime-settings/effectiveRuntimeSources'
import { formatGroupInitialization } from './testExecutionScenarioModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../appRouting'
import './parityPanels.css'
import './RunReportDisclosures.css'

interface Props {
  /** Keeps high-value diffs visible; raw source remains available on demand. */
  compact?: boolean
  manifest: TestRunManifest | null
  error: string
  loading: boolean
  onReload: () => Promise<void>
  currentHash?: string
  onEditScript?: (scriptId: string, projectId?: string, returnTo?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string, returnTo?: string) => void
}

type DefinitionValue = string | number | boolean | null | undefined
type DefinitionEntry = [string, DefinitionValue | ReactNode]

const COPY_TIMEOUT_MS = 1500

function formatDate(value?: string | null): string {
  if (!value) return 'Not set'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return formatDateTime(date, { seconds: true })
}

function formatBoolean(value?: boolean): string {
  if (value === undefined) return 'Not set'
  return value ? 'Enabled' : 'Disabled'
}

function formatValue(value: string | number | boolean | null | undefined): string {
  if (value === null || value === undefined || value === '') return 'Not set'
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  return String(value)
}

function safeFilename(value?: string | null): string {
  return value?.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'test-run'
}

function stringifyJSON(value: unknown): string {
  return JSON.stringify(value, null, 2)
}

function copyWithTimeout(value: string): Promise<boolean> {
  return Promise.race([
    copyTextToClipboard(value),
    new Promise<boolean>(resolve => {
      setTimeout(() => resolve(false), COPY_TIMEOUT_MS)
    }),
  ])
}

function hasObjectValue(value: unknown): boolean {
  if (!value || typeof value !== 'object') return false
  if (Array.isArray(value)) return value.length > 0
  return Object.keys(value as Record<string, unknown>).length > 0
}

function renderDefinitions(entries: DefinitionEntry[]) {
  return (
    <dl className="manifest-definition-grid">
      {entries.map(([label, value]) => (
        <div className="manifest-definition" key={label}>
          <dt>{label}</dt>
          <dd>{isValidElement(value) ? value : formatValue(value as string | number | boolean | null | undefined)}</dd>
        </div>
      ))}
    </dl>
  )
}

function jsonCountLabel(value: unknown): string {
  if (Array.isArray(value)) return `${value.length} ${value.length === 1 ? 'item' : 'items'}`
  if (value && typeof value === 'object') {
    const count = Object.keys(value as Record<string, unknown>).length
    return `${count} ${count === 1 ? 'key' : 'keys'}`
  }
  return ''
}

function renderJSONDetails(label: string, value: unknown) {
  if (!hasObjectValue(value)) return null
  const countLabel = jsonCountLabel(value)
  return (
    <details className="manifest-json-details">
      <summary>
        <span className="rr-disclosure-title">{label}</span>
        {countLabel && <span className="rr-disclosure-meta"><span className="rr-disclosure-pill muted">{countLabel}</span></span>}
      </summary>
      <pre>{stringifyJSON(value)}</pre>
    </details>
  )
}

function configurationEntries(config: TestRunManifestConfiguration): Array<[string, DefinitionValue]> {
  return [
    ['Status', config.status],
    ['Duration', config.duration],
    ['Total VUsers', config.total_vusers],
    ['Active VUsers', config.active_vusers],
    ['Start delay', config.start_delay],
    ['Scenario mode', config.scenario_mode],
    ['Script shakeout', formatBoolean(config.script_shakeout)],
    ['Resource baseline', formatBoolean(config.resource_baseline)],
    ['Baseline pinned', formatBoolean(config.baseline_pinned)],
  ]
}

function renderEffectiveRuntime(manifest: TestRunManifest) {
  const sources = effectiveRuntimeSourcesFromManifest(manifest)
  // With the script layer the run recorded, the view lists effective values, not only overrides.
  const scriptKnown = sources.groups.length > 0 && sources.groups.every(group => Boolean(group.scriptConfig))
  return (
    <div className="manifest-section" aria-label={scriptKnown ? 'Effective runtime settings' : 'Runtime overrides'}>
      <p className="empty-hint">{sources.immutable ? 'Resolved from the configuration the run started with, which cannot change.' : 'Resolved from the current configuration; the configuration the run started with could not be verified as unchanged.'}</p>
      <EffectiveRuntimeSettingsView groups={sources.groups} scenarioRow={sources.scenarioRow} scenarioRowLabel={RUN_DEFAULT_LABEL} showAllToggle />
    </div>
  )
}

function scriptRamp(script: TestRunManifestScript): string {
  const values = [script.ramp_up || '', script.ramp_down || ''].filter(Boolean)
  return values.length > 0 ? values.join(' / ') : 'Not set'
}

function formatRuntimeDetails(change: TestRunManifestRuntimeChange): string {
  const details = change.details || {}
  const entries = Object.entries(details)
  if (entries.length === 0) return 'No details'
  return entries
    .map(([key, value]) => `${key.replace(/_/g, ' ')}: ${Array.isArray(value) ? value.join(', ') : String(value)}`)
    .join(' | ')
}

function shardSummary(shards?: GeneratorShardSummary[]): string {
  if (!shards || shards.length === 0) return 'No shards assigned'
  const vusers = shards.reduce((sum, shard) => sum + (shard.vusers || 0), 0)
  return `${shards.length} shard${shards.length === 1 ? '' : 's'} / ${vusers} VUsers`
}

// Plain-language labels for the runner's stable shared-JVM codes. Unknown
// codes are shown as received so a newer generator is never silently hidden.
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

function renderJavaVMOutcome(shard: GeneratorShardSummary) {
  if (!shard.java_vm) return null
  return renderDefinitions([
    ['Java VMs', describeJavaVMOutcome(shard.java_vm)],
    ...(shard.java_vm.warnings?.includes('shared_jvm_script_heap_ignored')
      ? [['Heap', 'Script heap settings replaced by the runner\'s shared-JVM heap'] as DefinitionEntry]
      : []),
  ])
}

function renderJavaHostPlacement(shard: GeneratorShardSummary) {
  const host = shard.java_host
  if (!host) return null
  return renderDefinitions([
    ['Java execution', `${host.mode} · ${host.containment} · ${host.profile.profile_id}`],
    ['Host / VUser ceilings', `${host.max_hosts} / ${host.max_vusers}`],
    ['Reservation', host.reservation_id || 'Pending'],
    ...(host.prepared_vusers ? [['Prepared / admitted sessions', `${host.prepared_vusers} / ${host.admitted_vusers || 0}`] as DefinitionEntry] : []),
  ])
}

export default function TestExecutionManifestCard({ manifest, error, loading, onReload, compact = false, currentHash, onEditScript, onOpenScenario }: Props) {
  const [copyStatus, setCopyStatus] = useState('')
  const [downloadError, setDownloadError] = useState('')
  const routeHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '') || '#/results'
  const workspaceScope = workspaceScopeForAppView(parseAppViewFromHash(routeHash))
  const scopeForProject = (projectId?: string | null) => {
    const resolvedProjectId = projectId || workspaceScope.projectId
    const crossProject = Boolean(projectId && workspaceScope.projectId && projectId !== workspaceScope.projectId)
    return {
      projectId: resolvedProjectId,
      applicationId: crossProject ? undefined : workspaceScope.applicationId,
      releaseId: crossProject ? undefined : workspaceScope.releaseId,
    }
  }
  const renderScenarioLink = (scenarioId?: string | null, projectId?: string | null) => {
    if (!scenarioId) return scenarioId
    const resolvedScope = scopeForProject(projectId)
    const href = viewToLocationHash(scopeAppViewToWorkspace({ page: 'tests', scenarioView: 'inspect', scenarioId, projectId: resolvedScope.projectId, returnTo: routeHash }, resolvedScope))
    return (
      <a
        href={href}
        onClick={event => {
          if (!onOpenScenario || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
          event.preventDefault()
          if (currentHash) onOpenScenario(scenarioId, projectId || undefined, routeHash)
          else onOpenScenario(scenarioId, projectId || undefined)
        }}
      >
        {scenarioId}
      </a>
    )
  }
  const renderScriptLink = (script: TestRunManifestScript, projectId?: string | null, strong = false) => {
    const label = script.script_name || script.script_id || 'Unnamed script'
    if (!script.script_id) return strong ? <strong>{label}</strong> : label
    const resolvedScope = scopeForProject(projectId)
    const href = viewToLocationHash(scopeAppViewToWorkspace({ page: 'scripts', mode: 'edit', scriptId: script.script_id, projectId: resolvedScope.projectId, returnTo: routeHash }, resolvedScope))
    return (
      <a
        href={href}
        onClick={event => {
          if (!onEditScript || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
          event.preventDefault()
          if (currentHash) onEditScript(script.script_id!, projectId || undefined, routeHash)
          else onEditScript(script.script_id!, projectId || undefined)
        }}
      >
        {strong ? <strong>{label}</strong> : label}
      </a>
    )
  }

  const jsonText = useMemo(() => (manifest ? stringifyJSON(manifest) : ''), [manifest])
  const fileBaseName = manifest ? safeFilename(manifest.ref_key || manifest.test_id || manifest.test_name) : 'test-run'
  const configurationChanges = manifest
    ? configurationEntries(manifest.initial_configuration)
      .map(([label, initial], index) => [label, initial, configurationEntries(manifest.current_configuration)[index]?.[1]] as const)
      .filter(([, initial, current]) => formatValue(initial) !== formatValue(current))
    : []

  const copyManifest = async () => {
    setCopyStatus('Copying…')
    const copied = await copyWithTimeout(jsonText)
    setCopyStatus(copied ? 'Copied' : 'Copy unavailable')
  }

  const downloadManifest = async () => {
    if (!manifest) return
    setDownloadError('')
    try {
      await downloadBlob(new Blob([jsonText], { type: 'application/json' }), `apexload-test-manifest-${fileBaseName}.json`)
    } catch (cause: unknown) {
      const detail = cause instanceof Error && cause.message ? `: ${cause.message}` : ''
      setDownloadError(`Could not save the test manifest${detail}`)
    }
  }

  if (loading && !manifest) {
    return (
      <section className="manifest-card" aria-label="Test manifest">
        <LoadingState what="test manifest" className="loading" inline />
      </section>
    )
  }

  if (error && !manifest) {
    return (
      <section className="manifest-card" aria-label="Test manifest">
        <div className="manifest-header">
          <div>
            <h3>Test manifest</h3>
            <p>{error}</p>
          </div>
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => void onReload()}>Retry</button>
        </div>
      </section>
    )
  }

  if (!manifest) {
    return (
      <section className="manifest-card" aria-label="Test manifest">
        <EmptyState
          compact
          title="No manifest available."
          hint="The run has no stored manifest to show."
          action={<button type="button" className="btn btn-secondary btn-sm" onClick={() => void onReload()}>Refresh</button>}
        />
      </section>
    )
  }

  return (
    <section className="manifest-card" aria-label="Test manifest">
      <div className="manifest-header">
        <div>
          <h3>Test manifest</h3>
          <p>{manifest.test_name} · {manifest.status} · {manifest.source}</p>
        </div>
        <div className="manifest-actions">
          {copyStatus && <span className="manifest-action-status">{copyStatus}</span>}
          {downloadError && <span className="manifest-warning" role="alert">{downloadError}</span>}
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => void copyManifest()}>Copy JSON</button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => void downloadManifest()}>Download JSON</button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => void onReload()}>Refresh</button>
        </div>
      </div>

      {error && <p className="manifest-warning">{error}</p>}

      <div className="manifest-summary-grid">
        <div>
          <span>Generated</span>
          <strong>{formatDate(manifest.generated_at)}</strong>
        </div>
        <div>
          <span>Run ID</span>
          <strong>{manifest.ref_key || manifest.test_id}</strong>
        </div>
        <div>
          <span>Initial load</span>
          <strong>{manifest.initial_configuration.total_vusers || 0} VUsers / {manifest.initial_configuration.duration || 'Not set'}</strong>
        </div>
        <div>
          <span>Current load</span>
          <strong>{manifest.current_configuration.total_vusers || 0} VUsers / {manifest.current_configuration.duration || 'Not set'}</strong>
        </div>
        {manifest.identity.stop_at && (
          <div>
            <span>Stop time</span>
            <strong>{formatDate(manifest.identity.stop_at)}</strong>
          </div>
        )}
        <div>
          <span>Scripts</span>
          <strong>{manifest.scripts?.length || 0}</strong>
        </div>
        <div>
          <span>Load generators</span>
          <strong>{shardSummary(manifest.load_generators.generator_shards)}</strong>
        </div>
      </div>

      <TelemetryPolicy evidence={manifest.telemetry_policy} compact={compact} embedded />

      {compact ? <>
        <RuntimeResourceReservations shards={manifest.load_generators.generator_shards} />
        {(manifest.load_generators.generator_shards || []).some(shard => shard.java_vm) && <section className="manifest-section" aria-label="Java VMs">
          <h4>Java VMs</h4>
          {(manifest.load_generators.generator_shards || []).filter(shard => shard.java_vm).map((shard, index) => <div key={`${shard.group}-${shard.target}-${index}`}>
            <strong>{shard.group} · {shard.target}</strong>
            {renderJavaVMOutcome(shard)}
          </div>)}
        </section>}
        {(manifest.load_generators.generator_shards || []).some(shard => shard.java_host) && <section className="manifest-section" aria-label="Java host reservations">
          <h4>Java host reservations</h4>
          {(manifest.load_generators.generator_shards || []).filter(shard => shard.java_host).map(shard => <div key={`${shard.group}-${shard.target}`}>
            <strong>{shard.group} · {shard.target}</strong>
            {renderJavaHostPlacement(shard)}
          </div>)}
        </section>}
        <div className="manifest-section">
          <h4>Initial versus current configuration</h4>
          {configurationChanges.length > 0 ? renderDefinitions(configurationChanges.map(([label, initial, current]) => [label, `${formatValue(initial)} → ${formatValue(current)}`])) : <EmptyState compact title="No runtime configuration changes have been recorded." />}
        </div>
        <RunInputsSummary inputs={manifest.inputs} headingLevel={4} className="manifest-section" currentHash={currentHash} />
        <div className="manifest-section">
          <h4>Runtime changes</h4>
          <div className="manifest-timeline">
            {(manifest.runtime_changes || []).map(change => (
              <div className="manifest-timeline-entry" key={change.id || `${change.action}-${change.created_at}`}>
                <div><strong>{change.label}</strong><span>{formatDate(change.created_at)} · {change.status || 'recorded'} · {change.actor_display_name || change.actor_subject || change.actor_type || 'system'}</span></div>
                <p>{formatRuntimeDetails(change)}</p>
              </div>
            ))}
            {(!manifest.runtime_changes || manifest.runtime_changes.length === 0) && <EmptyState compact title="No runtime changes recorded." />}
          </div>
        </div>
        <details className="manifest-json-details">
          <summary>View technical record</summary>
          <div className="manifest-details-body">
            <div className="manifest-two-column">
              <div className="manifest-section"><h4>Run identity</h4>{renderDefinitions([
                ['Application', manifest.identity.application_id],
                ['Release', manifest.identity.release_id],
                ['Scenario', renderScenarioLink(manifest.identity.scenario_id, manifest.identity.project_id)],
                ['Created', formatDate(manifest.identity.created_at)],
                ...(manifest.identity.stop_at ? [['Stop time', formatDate(manifest.identity.stop_at)] as DefinitionEntry] : []),
              ])}</div>
              <div className="manifest-section"><h4>Scripts & groups</h4>{renderDefinitions((manifest.scripts || []).map(script => [
                script.group_name,
                <span>
                  {renderScriptLink(script, manifest.identity.project_id)}
                  {script.script_version ? ` · version ${script.script_version}` : ''} · {script.protocol || 'Not recorded'} · {script.vusers ?? 0} VUsers
                </span>,
              ]))}</div>
            </div>
            {renderEffectiveRuntime(manifest)}
          </div>
          <pre className="manifest-raw">{jsonText}</pre>
        </details>
      </> : <>
      <div className="manifest-section">
        <h4>Run identity</h4>
        {renderDefinitions([
          ['Application', manifest.identity.application_id],
          ['Release', manifest.identity.release_id],
          ['Scenario', renderScenarioLink(manifest.identity.scenario_id, manifest.identity.project_id)],
          ['Project', manifest.identity.project_id],
          ['Folder', manifest.identity.folder_id],
          ['Created', formatDate(manifest.identity.created_at)],
          ...(manifest.identity.stop_at ? [['Stop time', formatDate(manifest.identity.stop_at)] as DefinitionEntry] : []),
          ['Started', formatDate(manifest.identity.started_at)],
          ['Ended', formatDate(manifest.identity.ended_at)],
          ['Created by', manifest.identity.created_by_display_name || manifest.identity.created_by_subject],
          ['Started by', manifest.identity.started_by_display_name || manifest.identity.started_by_subject],
        ])}
      </div>

      <div className="manifest-two-column">
        <div className="manifest-section">
          <h4>Initial configuration</h4>
          {renderDefinitions(configurationEntries(manifest.initial_configuration))}
          {renderJSONDetails('Initial runtime settings', manifest.initial_configuration.runtime_settings)}
          {renderJSONDetails('Initial goal config', manifest.initial_configuration.goal_config)}
        </div>
        <div className="manifest-section">
          <h4>Current configuration</h4>
          {renderDefinitions(configurationEntries(manifest.current_configuration))}
          {renderJSONDetails('Active VUser ramps', manifest.current_configuration.vuser_ramps)}
          {renderJSONDetails('Current runtime settings', manifest.current_configuration.runtime_settings)}
        </div>
      </div>

      <div className="manifest-section">
        <h4>Scripts & groups</h4>
        <div className="manifest-table-wrap">
          <table className="manifest-table" data-table-pagination="off">
            <thead>
              <tr>
                <th scope="col">Group</th>
                <th scope="col">Script</th>
                <th scope="col">Protocol</th>
                <th scope="col">VUsers</th>
                <th scope="col">Ramp</th>
                <th scope="col">Iterations</th>
                <th scope="col">Initialization</th>
              </tr>
            </thead>
            <tbody>
              {(manifest.scripts || []).map(script => (
                <tr key={`${script.group_name}-${script.script_id}`}>
                  <td>{script.group_name}</td>
                  <td>
                    {renderScriptLink(script, manifest.identity.project_id, true)}
                    {script.script_id && <span>{script.script_id}</span>}
                    {script.script_version && <span>{`Version ${script.script_version}${script.script_saved_at ? `, saved ${formatDate(script.script_saved_at)}` : ''}`}</span>}
                  </td>
                  <td>{script.protocol || 'Not set'}</td>
                  <td>{script.vusers ?? 0}</td>
                  <td>{scriptRamp(script)}</td>
                  <td>{script.iterations ?? 'Run logic'}</td>
                  <td>{formatGroupInitialization(script.initialization) ?? 'Not set'}</td>
                </tr>
              ))}
              {(!manifest.scripts || manifest.scripts.length === 0) && (
                <tr>
                  <td colSpan={7}>No scripts recorded.</td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      <RunInputsSummary inputs={manifest.inputs} headingLevel={4} className="manifest-section" currentHash={currentHash} />

      {renderEffectiveRuntime(manifest)}

      <div className="manifest-section">
        <h4>Load generators</h4>
        {renderDefinitions([
          ['Assignment mode', manifest.load_generators.assignment?.mode],
          ['Selected targets', manifest.load_generators.assignment?.selected_targets?.join(', ')],
          ['Shard strategy', manifest.load_generators.assignment?.shard_strategy],
          ['Generator inventory', manifest.load_generators.generator_inventory?.length],
        ])}
        <div className="manifest-table-wrap">
          <table className="manifest-table" data-table-pagination="off">
            <thead>
              <tr>
                <th scope="col">Group</th>
                <th scope="col">Target</th>
                <th scope="col">VUsers</th>
                <th scope="col">Strategy</th>
              </tr>
            </thead>
            <tbody>
              {(manifest.load_generators.generator_shards || []).map((shard, index) => (
                <tr key={`${shard.group}-${shard.target}-${index}`}>
                  <td>{shard.group}</td>
                  <td>{shard.target}{renderJavaHostPlacement(shard)}{renderJavaVMOutcome(shard)}<RuntimeResourceReservations shards={[shard]} /></td>
                  <td>{shard.vusers}</td>
                  <td>{shard.shard_strategy || 'Not set'}</td>
                </tr>
              ))}
              {(!manifest.load_generators.generator_shards || manifest.load_generators.generator_shards.length === 0) && (
                <tr>
                  <td colSpan={4}>No generator shards recorded.</td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        {renderJSONDetails('Generator inventory', manifest.load_generators.generator_inventory)}
        {renderJSONDetails('Execution settings', manifest.load_generators.execution_settings)}
        {renderJSONDetails('Controller environment', manifest.load_generators.controller_env)}
      </div>

      <div className="manifest-section">
        <h4>Runtime changes</h4>
        <div className="manifest-timeline">
          {(manifest.runtime_changes || []).map(change => (
            <div className="manifest-timeline-entry" key={change.id || `${change.action}-${change.created_at}`}>
              <div>
                <strong>{change.label}</strong>
                <span>{formatDate(change.created_at)} · {change.status || 'recorded'} · {change.actor_display_name || change.actor_subject || change.actor_type || 'system'}</span>
              </div>
              <p>{formatRuntimeDetails(change)}</p>
            </div>
          ))}
          {(!manifest.runtime_changes || manifest.runtime_changes.length === 0) && (
            <EmptyState compact title="No runtime changes recorded." />
          )}
        </div>
      </div>

      {manifest.continue_on_error && (
        <div className="manifest-section">
          <h4>Continue on error</h4>
          <p>
            Scenario policy: <strong>{manifest.continue_on_error.scenario_value ? 'Enabled' : 'Disabled'}</strong>
            {' '}({manifest.continue_on_error.scenario_explicit ? 'set in the scenario settings' : 'scenario default'})
          </p>
          {manifest.continue_on_error.conflicts && manifest.continue_on_error.conflicts.length > 0 ? (
            <div className="manifest-table-wrap">
              <table className="manifest-table" data-table-pagination="off">
                <thead>
                  <tr>
                    <th scope="col">Group</th>
                    <th scope="col">Script</th>
                    <th scope="col">Runs with</th>
                    <th scope="col">Set by</th>
                  </tr>
                </thead>
                <tbody>
                  {manifest.continue_on_error.conflicts.map(conflict => (
                    <tr key={`${conflict.group_name}-${conflict.script_id || ''}`}>
                      <td>{conflict.group_name}</td>
                      <td>{conflict.script_name || conflict.script_id || 'Not set'}</td>
                      <td>{conflict.effective ? 'Enabled' : 'Disabled'}</td>
                      <td>{conflict.source === 'script' ? 'Script runtime settings' : 'Group runtime settings'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="empty-hint">Every group matches the scenario policy.</p>
          )}
        </div>
      )}

      {manifest.warnings && manifest.warnings.length > 0 && (
        <div className="manifest-section">
          <h4>Data quality</h4>
          <ul className="manifest-warning-list">
            {manifest.warnings.map(warning => <li key={warning}>{warning}</li>)}
          </ul>
        </div>
      )}

      <div className="manifest-section">
        <h4>Raw manifest</h4>
        <pre className="manifest-raw">{jsonText}</pre>
      </div>
      </>}
    </section>
  )
}
