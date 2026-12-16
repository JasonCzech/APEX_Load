import { useMemo } from 'react'

import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../appRouting'
import type { TestRunManifest, TestRunManifestScript, TestSummary } from '../types'
import type { ScriptConfig } from '../types/scripts'
import { EffectiveRuntimeSettingsView } from './runtime-settings/EffectiveRuntimeSettingsView'
import { effectiveRuntimeGroupSources, effectiveRuntimeSourcesFromManifest } from './runtime-settings/effectiveRuntimeSources'
import type { EffectiveRuntimeGroupSource } from './runtime-settings/effectiveRuntimeSummaryModel'
import { effectiveRuntimePathAppliesToProtocol } from './runtime-settings/effectiveRuntimeSummaryModel'
import { RUN_DEFAULT_LABEL } from './runtime-settings/runtimeValueProvenance'
import { formatGroupInitialization, type QueuedScenarioRow } from './testExecutionScenarioModel'
import {
  describeEffectiveTargetUrl,
  extractTransactionNamesFromActions,
  formatSetupDateTime,
} from './runSetupDetailsModel'
import EmptyState from './ux/EmptyState'
import './RunSetupDetails.css'

interface Props {
  test: TestSummary
  manifest: TestRunManifest | null
  queuedScenarioRows: QueuedScenarioRow[]
  snapshotLoading: boolean
  snapshotError: string
  currentHash?: string
  onEditScript: (scriptId: string, projectId?: string, returnTo?: string) => void
}

function scheduleSummary(
  group: TestSummary['groups'][number],
  manifestScript?: TestRunManifestScript,
): string {
  const stages = group.stages?.length ? group.stages : manifestScript?.stages
  if (stages && stages.length > 0) {
    return `${stages.length} stage${stages.length === 1 ? '' : 's'}${group.start_offset ? ` · offset ${group.start_offset}` : ''}`
  }
  const parts: string[] = []
  if (group.start_offset || manifestScript?.start_offset) parts.push(`offset ${group.start_offset || manifestScript?.start_offset}`)
  parts.push(`up ${group.ramp_up || manifestScript?.ramp_up || '0s'}`)
  parts.push(`down ${group.ramp_down || manifestScript?.ramp_down || '0s'}`)
  return parts.join(' · ')
}

function continueOnErrorLabel(
  group: TestSummary['groups'][number],
  manifestScript?: TestRunManifestScript,
): string {
  const resolution = group.continue_on_error ?? manifestScript?.continue_on_error
  if (!resolution) return 'Scenario default'
  return `${resolution.effective ? 'Enabled' : 'Disabled'} (${resolution.source.replace(/_/g, ' ')})`
}

function scriptSettingsSourceText(
  detailSource: QueuedScenarioRow['detail'] | undefined,
  manifestScript?: TestRunManifestScript,
): string {
  if (manifestScript?.script_config) {
    const rev = manifestScript.script_content_revision ? ` (${manifestScript.script_content_revision})` : ''
    return `Compiled run snapshot${rev}. Group and scenario runtime overrides resolve over these frozen script values.`
  }
  if (detailSource?.source === 'run_snapshot') {
    return 'Compiled run snapshot from group runtime settings. Group and run overrides resolve over these values.'
  }
  if (detailSource?.source === 'library') {
    return 'Using current library script defaults because the run-time compiled script snapshot is unavailable.'
  }
  return 'Script-level defaults not exposed for this run; showing recorded overrides and engine defaults.'
}

export default function RunSetupScriptsTab({
  test,
  manifest,
  queuedScenarioRows,
  snapshotLoading,
  snapshotError,
  currentHash,
  onEditScript,
}: Props) {
  const routeHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '') || '#/results'
  const workspaceScope = workspaceScopeForAppView(parseAppViewFromHash(routeHash))
  const projectId = manifest?.identity?.project_id || test.project_id
  const manifestScriptsByGroup = useMemo(() => {
    const map = new Map<string, TestRunManifestScript>()
    for (const item of manifest?.scripts ?? []) map.set(item.group_name, item)
    return map
  }, [manifest?.scripts])
  const manifestRuntimeSources = useMemo(
    () => (manifest ? effectiveRuntimeSourcesFromManifest(manifest) : null),
    [manifest],
  )
  const scenarioRow = manifestRuntimeSources ? manifestRuntimeSources.scenarioRow : test.runtime_settings

  const scriptHrefFor = (scriptId: string) => {
    const resolvedProjectId = projectId || workspaceScope.projectId
    const crossProject = Boolean(projectId && workspaceScope.projectId && projectId !== workspaceScope.projectId)
    return viewToLocationHash(scopeAppViewToWorkspace({
      page: 'scripts',
      mode: 'edit',
      scriptId,
      projectId: resolvedProjectId,
      returnTo: routeHash,
    }, {
      projectId: resolvedProjectId,
      applicationId: crossProject ? undefined : workspaceScope.applicationId,
      releaseId: crossProject ? undefined : workspaceScope.releaseId,
    }))
  }

  const rows: QueuedScenarioRow[] = useMemo(() => {
    if (queuedScenarioRows.length > 0) return queuedScenarioRows
    return (test.groups || []).map(group => ({
      group,
      actionCount: null,
      initCount: null,
      teardownCount: null,
      dataSourceCount: null,
    }))
  }, [queuedScenarioRows, test.groups])

  const openScript = (scriptId: string) => {
    onEditScript(scriptId, projectId || undefined, routeHash)
  }

  return (
    <div className="run-setup-stack">
      <section className="run-setup-card" aria-label="Group workload matrix">
        <header className="run-setup-card-header">
          <div>
            <h3>Group workload matrix</h3>
            <p>Compiled script versions, protocol bindings, planned VUsers, ramp schedules, and error policies per group.</p>
          </div>
          <span className="run-setup-badge">{rows.length} {rows.length === 1 ? 'group' : 'groups'}</span>
        </header>

        {snapshotLoading && <p className="run-setup-muted" role="status">Loading script snapshot metadata…</p>}
        {snapshotError && <p className="advanced-inline-warning" role="status">Script snapshot metadata unavailable: {snapshotError}</p>}

        {rows.length === 0 ? (
          <EmptyState compact title="No script groups recorded for this run." />
        ) : (
          <div className="run-setup-table-wrap" role="region" aria-label="Group workload matrix" tabIndex={0}>
            <table className="run-setup-table">
              <thead>
                <tr>
                  <th scope="col">Group</th>
                  <th scope="col">Script &amp; revision</th>
                  <th scope="col">Protocol</th>
                  <th scope="col">Planned VUsers</th>
                  <th scope="col">Schedule</th>
                  <th scope="col">Iterations</th>
                  <th scope="col">Initialization</th>
                  <th scope="col">Continue on error</th>
                  <th scope="col">Library action</th>
                </tr>
              </thead>
              <tbody>
                {rows.map(({ group }) => {
                  const manifestScript = manifestScriptsByGroup.get(group.name)
                  const scriptId = group.script_id || manifestScript?.script_id || ''
                  const scriptName = group.script_name || manifestScript?.script_name || scriptId || 'Unnamed script'
                  const roleLabel = group.role === 'observer' ? 'Observer' : 'Load'
                  return (
                    <tr key={`${group.name}-${scriptId}`}>
                      <th scope="row">
                        {group.name}
                        <span className="run-setup-cell-sub">{roleLabel} group</span>
                      </th>
                      <td>
                        {scriptId ? (
                          <a
                            href={scriptHrefFor(scriptId)}
                            onClick={event => {
                              if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                              event.preventDefault()
                              openScript(scriptId)
                            }}
                          >
                            {scriptName}
                          </a>
                        ) : scriptName}
                        <span className="run-setup-cell-sub">
                          {scriptId && <code>{scriptId}</code>}
                          {manifestScript?.script_version ? ` · v${manifestScript.script_version}` : ''}
                          {manifestScript?.script_content_revision ? ` · ${manifestScript.script_content_revision}` : ''}
                          {manifestScript?.script_saved_at ? ` · saved ${formatSetupDateTime(manifestScript.script_saved_at)}` : ''}
                        </span>
                      </td>
                      <td>{(group.protocol || manifestScript?.protocol || 'Not set').toUpperCase()}</td>
                      <td>{group.vusers}</td>
                      <td>{scheduleSummary(group, manifestScript)}</td>
                      <td>{group.iterations ?? manifestScript?.iterations ?? 'Run logic'}</td>
                      <td>{formatGroupInitialization(group.initialization || manifestScript?.initialization) ?? 'At runtime'}</td>
                      <td>{continueOnErrorLabel(group, manifestScript)}</td>
                      <td>
                        {scriptId ? (
                          <button type="button" className="btn btn-secondary btn-sm" onClick={() => openScript(scriptId)}>
                            Open current library script
                          </button>
                        ) : '—'}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="run-setup-card" aria-label="Per-group script structure and effective runtime settings">
        <header className="run-setup-card-header">
          <div>
            <h3>Script details &amp; effective runtime settings</h3>
            <p>Target endpoints, compiled action counts, declared transactions, and layered runtime settings (Script → Run default → Group override).</p>
          </div>
        </header>

        {rows.map(({ group, detail, libraryDetail, actionCount, initCount, teardownCount, dataSourceCount }) => {
          const manifestScript = manifestScriptsByGroup.get(group.name)
          const manifestGroupSource = manifestRuntimeSources?.groups.find(item => item.name === group.name)
          const fallbackSource = manifestRuntimeSources ? undefined : effectiveRuntimeGroupSources([group])[0]
          const resolvedSource = manifestGroupSource ?? fallbackSource
          const runtimeGroupSource: EffectiveRuntimeGroupSource = resolvedSource
            ? {
                ...resolvedSource,
                protocol: detail?.protocol || resolvedSource.protocol || group.protocol || manifestScript?.protocol,
                scriptConfig: (manifestScript?.script_config ?? detail?.script?.config ?? resolvedSource.scriptConfig) as ScriptConfig | undefined,
                scheduleTerminationMode: test.termination_mode,
              }
            : {
                name: group.name,
                protocol: detail?.protocol || group.protocol || manifestScript?.protocol,
                scriptConfig: (manifestScript?.script_config ?? detail?.script?.config) as ScriptConfig | undefined,
                scheduleTerminationMode: test.termination_mode,
              }
          const transactions = extractTransactionNamesFromActions(detail?.script?.actions ?? libraryDetail?.script?.actions)
          const stages = group.stages?.length ? group.stages : manifestScript?.stages || []

          return (
            <details
              key={`details-${group.name}-${group.script_id}`}
              className="run-setup-disclosure"
              open={rows.length === 1}
            >
              <summary>
                <span>{group.name} · {group.script_name || group.script_id}</span>
                <span className="run-setup-disclosure-meta">
                  {(runtimeGroupSource.protocol || 'http').toUpperCase()} · {group.vusers} VUsers
                  {actionCount !== null ? ` · ${actionCount} actions` : ''}
                </span>
              </summary>
              <div className="run-setup-disclosure-body">
                <p className="run-setup-muted" data-testid="scenario-script-settings-source">
                  {scriptSettingsSourceText(detail, manifestScript)}
                </p>

                <dl className="run-setup-kv-grid">
                  {effectiveRuntimePathAppliesToProtocol('base_url', runtimeGroupSource.protocol) && (
                    <div className="run-setup-kv-item">
                      <dt>Target base URL</dt>
                      <dd>{describeEffectiveTargetUrl(group, manifest, test, detail)}</dd>
                    </div>
                  )}
                  <div className="run-setup-kv-item">
                    <dt>Init steps</dt>
                    <dd>{initCount ?? 'Not exposed'}</dd>
                  </div>
                  <div className="run-setup-kv-item">
                    <dt>Action steps</dt>
                    <dd>{actionCount ?? 'Not exposed'}</dd>
                  </div>
                  <div className="run-setup-kv-item">
                    <dt>Teardown steps</dt>
                    <dd>{teardownCount ?? 'Not exposed'}</dd>
                  </div>
                  <div className="run-setup-kv-item">
                    <dt>Data sources</dt>
                    <dd>{dataSourceCount ?? 'Not exposed'}</dd>
                  </div>
                  {group.browser_document_capture_requested !== undefined && (
                    <div className="run-setup-kv-item">
                      <dt>Browser document capture</dt>
                      <dd>{group.browser_document_capture_requested ? 'Requested' : 'Not requested'}</dd>
                    </div>
                  )}
                </dl>

                {transactions.length > 0 && (
                  <div className="run-setup-subsection">
                    <h4>Declared transactions</h4>
                    <div className="run-setup-pill-list">
                      {transactions.map(name => (
                        <span className="run-setup-badge" key={name}>{name}</span>
                      ))}
                    </div>
                  </div>
                )}

                {stages.length > 0 && (
                  <div className="run-setup-subsection">
                    <h4>Configured load stages</h4>
                    <div className="run-setup-table-wrap" role="region" aria-label={`${group.name} load stages`} tabIndex={0}>
                      <table className="run-setup-table">
                        <thead>
                          <tr>
                            <th scope="col">Stage</th>
                            <th scope="col">Type</th>
                            <th scope="col">Duration</th>
                            <th scope="col">Target VUsers</th>
                            <th scope="col">Target TPS</th>
                          </tr>
                        </thead>
                        <tbody>
                          {stages.map((stage, stageIndex) => (
                            <tr key={`${stage.name || stage.type}-${stageIndex}`}>
                              <th scope="row">{stage.name || `Stage ${stageIndex + 1}`}</th>
                              <td>{stage.type}</td>
                              <td>{stage.duration}</td>
                              <td>{stage.target_vusers ?? '—'}</td>
                              <td>{stage.target_tps ?? '—'}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </div>
                )}

                <EffectiveRuntimeSettingsView
                  groups={[runtimeGroupSource]}
                  scenarioRow={scenarioRow}
                  scenarioRowLabel={RUN_DEFAULT_LABEL}
                  showGroupNames={false}
                  showAllToggle
                />
              </div>
            </details>
          )
        })}
      </section>
    </div>
  )
}
