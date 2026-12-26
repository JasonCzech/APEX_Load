import { useMemo, useState } from 'react'

import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../appRouting'
import type { TestRunManifest, TestSummary } from '../types'
import { copyTextToClipboard } from '../utils/clipboardUtils'
import { downloadBlob } from '../utils/fileUtils'
import { formatTimeCompact } from '../utils/timeUtils'
import LoadPlanChart from './LoadPlanChart'
import { plannedGoalVUsers } from './goalPlannedVUsersModel'
import PreparationControls from './PreparationControls'
import type { QueuedScenarioPreview } from './testExecutionScenarioModel'
import { buildScenarioSnapshot, type ScenarioSnapshotSource } from './useExecutionScenarioPreviewModel'
import {
  formatMetricSlaComparatorSymbol,
  formatMetricSlaFamilyLabel,
  formatMetricSlaRuleSummary,
  formatMetricSlaStatisticLabel,
  formatRuntimeChangeDetails,
  formatScenarioBrowserSummary,
  formatScenarioContinueOnErrorSummary,
  formatScenarioPacingSummary,
  formatScenarioRuntimeValue,
  formatScenarioSnapshotOnErrorSummary,
  formatScenarioThinkTimeSummary,
  formatSetupBoolean,
  formatSetupDateTime,
  formatSetupValue,
  hasNonEmptyJson,
  manifestConfigDiffEntries,
  renderDefinitionValue,
  safeManifestFilename,
  type DefinitionEntry,
} from './runSetupDetailsModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import './RunSetupDetails.css'

interface Props {
  test: TestSummary
  scenarioSnapshot?: TestSummary | null
  manifest: TestRunManifest | null
  manifestError: string
  manifestLoading: boolean
  onReloadManifest: () => Promise<void>
  canManageTests: boolean
  queuedScenarioPreview: QueuedScenarioPreview
  snapshotSource: ScenarioSnapshotSource
  groupColors: readonly string[]
  currentHash?: string
  onOpenScenario?: (scenarioId: string, projectId?: string, returnTo?: string) => void
}

const COPY_TIMEOUT_MS = 1500

function copyWithTimeout(value: string): Promise<boolean> {
  return Promise.race([
    copyTextToClipboard(value),
    new Promise<boolean>(resolve => {
      setTimeout(() => resolve(false), COPY_TIMEOUT_MS)
    }),
  ])
}

function provenanceSummary(manifest: TestRunManifest | null, snapshotSource: ScenarioSnapshotSource): string {
  if (!manifest) return 'Run summary (manifest unavailable)'
  if (manifest.initial_configuration_provenance?.immutable || snapshotSource === 'immutable_manifest') {
    return 'Immutable queued snapshot'
  }
  if (manifest.initial_configuration_provenance?.source === 'stored_test_record' || snapshotSource === 'stored_manifest') {
    return 'Stored test record'
  }
  return 'Retained run configuration'
}

const BUILTIN_TRANSITION_SLA_SCOPE = 'Built-in (Appium)'

export default function RunSetupScenarioTab({
  test,
  scenarioSnapshot,
  manifest,
  manifestError,
  manifestLoading,
  onReloadManifest,
  canManageTests,
  queuedScenarioPreview,
  snapshotSource,
  groupColors,
  currentHash,
  onOpenScenario,
}: Props) {
  const [copyStatus, setCopyStatus] = useState('')
  const [downloadError, setDownloadError] = useState('')
  const routeHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '') || '#/results'
  const workspaceScope = workspaceScopeForAppView(parseAppViewFromHash(routeHash))
  const projectId = manifest?.identity?.project_id || test.project_id

  const scenarioHref = useMemo(() => {
    const scenarioId = manifest?.identity?.scenario_id || test.scenario_id
    if (!scenarioId) return ''
    const resolvedProjectId = projectId || workspaceScope.projectId
    const crossProject = Boolean(projectId && workspaceScope.projectId && projectId !== workspaceScope.projectId)
    return viewToLocationHash(scopeAppViewToWorkspace({
      page: 'tests',
      scenarioView: 'inspect',
      scenarioId,
      projectId: resolvedProjectId,
      returnTo: routeHash,
    }, {
      projectId: resolvedProjectId,
      applicationId: crossProject ? undefined : workspaceScope.applicationId,
      releaseId: crossProject ? undefined : workspaceScope.releaseId,
    }))
  }, [manifest?.identity?.scenario_id, projectId, routeHash, test.scenario_id, workspaceScope.applicationId, workspaceScope.projectId, workspaceScope.releaseId])

  const jsonText = useMemo(() => (manifest ? JSON.stringify(manifest, null, 2) : ''), [manifest])
  const fileBaseName = safeManifestFilename(manifest?.ref_key || manifest?.test_id || test.ref_key || test.id || test.name)

  const copyManifest = async () => {
    if (!jsonText) return
    setCopyStatus('Copying…')
    const copied = await copyWithTimeout(jsonText)
    setCopyStatus(copied ? 'Copied' : 'Copy unavailable')
  }

  const downloadManifest = async () => {
    if (!manifest || !jsonText) return
    setDownloadError('')
    try {
      await downloadBlob(new Blob([jsonText], { type: 'application/json' }), `apexload-test-manifest-${fileBaseName}.json`)
    } catch (cause: unknown) {
      const detail = cause instanceof Error && cause.message ? `: ${cause.message}` : ''
      setDownloadError(`Could not save the test manifest${detail}`)
    }
  }

  const configurationChanges = useMemo(() => {
    if (!manifest) return []
    const initialEntries = manifestConfigDiffEntries(manifest.initial_configuration)
    const currentEntries = manifestConfigDiffEntries(manifest.current_configuration)
    return initialEntries
      .map(([label, initial], index) => [label, initial, currentEntries[index]?.[1]] as const)
      .filter(([, initial, current]) => formatSetupValue(initial) !== formatSetupValue(current))
  }, [manifest])

  const scenarioId = manifest?.identity?.scenario_id || test.scenario_id
  const stopAt = manifest?.identity?.stop_at || test.stop_at
  const hasPopulatedManifest = Boolean(
    manifest && (
      manifest.initial_configuration_provenance?.immutable
      || Object.keys(manifest.initial_configuration ?? {}).length > 0
      || Object.keys(manifest.current_configuration ?? {}).length > 0
    ),
  )
  const plannedTest = scenarioSnapshot ?? (manifest ? buildScenarioSnapshot(test, manifest) ?? test : test)
  const goalConfig = hasPopulatedManifest
    ? plannedTest.goal_config
    : (manifest?.current_configuration?.goal_config || test.goal_config)
  const trafficProfile = plannedTest.traffic_profile
  const plannedStopAt = plannedTest.stop_at ?? stopAt
  const plannedGroups = useMemo(() => plannedTest.groups || [], [plannedTest.groups])
  const browserRuntimeSummary = formatScenarioBrowserSummary(plannedTest)
  // A goal run's saved groups hold only its starting VUsers: the chart draws
  // the VUsers each group's target needs through the run, and the targets.
  const goalOriented = plannedTest.scenario_mode === 'goal_oriented' || trafficProfile?.runtime_target === 'tps'
  const plannedLoad = useMemo(() => {
    if (!goalOriented) return undefined
    const groupTargets: Record<string, number | undefined> = {}
    // A run that has not started has no target status yet: its targets are
    // the worksheet's per-group ones, or the whole goal for a single group.
    const worksheet = goalConfig?.workload_shape_config?.goal_driven?.groups
    const loadGroups = plannedGroups.filter(group => group.role !== 'observer')
    plannedGroups.forEach((group, index) => {
      const authored = Number(worksheet?.[`group_${index}`]?.target_tps)
      if (authored > 0) groupTargets[group.name] = authored
      else if (!worksheet && loadGroups.length === 1 && group.role !== 'observer') groupTargets[group.name] = goalConfig?.target_average_tps
    })
    for (const [name, status] of Object.entries(plannedTest.goal_targets || {})) {
      if (Number(status?.target_tps) > 0) groupTargets[name] = status?.target_tps
    }
    return plannedGoalVUsers({
      points: queuedScenarioPreview.points,
      preBaselineSeconds: queuedScenarioPreview.preBaselineSeconds,
      steadySeconds: queuedScenarioPreview.steadySeconds,
      groups: plannedGroups,
      trafficProfile,
      goalConfig,
      groupTargets,
    })
  }, [goalConfig, goalOriented, plannedGroups, plannedTest.goal_targets, queuedScenarioPreview, trafficProfile])
  const plannedLoadSized = Boolean(plannedLoad?.sizedGroups.length)
  const plannedTpsSeries = queuedScenarioPreview.peakTps === undefined ? [] : [
    ...((queuedScenarioPreview.tpsGroupIndexes || []).length > 1
      ? (queuedScenarioPreview.tpsGroupIndexes || []).map(index => ({
        key: `group${index}Tps`,
        label: `${plannedGroups[index]?.name || `Group ${index + 1}`} target TPS`,
        color: groupColors[index % groupColors.length],
      }))
      : []),
    { key: 'totalTps', label: 'Target TPS', color: 'var(--warning)' },
  ]

  const { authoredTransactionSlas, builtinWithoutTransitionGroups } = useMemo(() => {
    const rows: Array<{ group: string; transaction: string; thresholdMs: number; requiredPct: number; scope: string }> = []
    // Groups judged by the Appium built-in whose script emits no per-step
    // transaction: the built-in has nothing to judge there.
    const withoutTransitions: string[] = []
    for (const group of plannedGroups) {
      const resolved = group.resolved_transaction_sla
      const builtinScope = (source?: string) => (source === 'builtin' && resolved?.transitions_only ? BUILTIN_TRANSITION_SLA_SCOPE : source)
      const hasEntries = Boolean(resolved?.transactions && Object.keys(resolved.transactions).length > 0)
      if (resolved?.transactions && hasEntries) {
        for (const [txName, rule] of Object.entries(resolved.transactions)) {
          if (rule.disabled) continue
          // An entry without its own target inherits the built-in (resolved
          // with source builtin), which judges nothing in a group with no
          // per-step transactions.
          const inheritsBuiltin = resolved.transitions_only &&
            (rule.threshold_ms === undefined || rule.threshold_ms === null || rule.threshold_source === 'builtin')
          if (inheritsBuiltin && group.no_device_transition_transactions) continue
          const thresholdMs = rule.threshold_ms ?? resolved.default_threshold_ms
          if (thresholdMs === undefined || thresholdMs === null) continue
          rows.push({
            group: group.name,
            transaction: txName,
            thresholdMs,
            requiredPct: rule.required_met_pct ?? resolved.default_required_met_pct ?? 95,
            scope: builtinScope(rule.threshold_source || resolved.default_threshold_source) || 'Script SLA',
          })
        }
      }
      if (resolved?.transitions_only && resolved.default_threshold_ms !== undefined && resolved.default_threshold_ms !== null) {
        if (group.no_device_transition_transactions) {
          withoutTransitions.push(group.name)
          continue
        }
        // The Appium built-in judges every other single transition too.
        rows.push({
          group: group.name,
          transaction: 'Each device transition',
          thresholdMs: resolved.default_threshold_ms,
          requiredPct: resolved.default_required_met_pct ?? 95,
          scope: BUILTIN_TRANSITION_SLA_SCOPE,
        })
      } else if (!hasEntries && resolved?.default_threshold_ms !== undefined && resolved.default_threshold_ms !== null) {
        rows.push({
          group: group.name,
          transaction: 'All named transactions',
          thresholdMs: resolved.default_threshold_ms,
          requiredPct: resolved.default_required_met_pct ?? 95,
          scope: resolved.default_threshold_source || 'Resolved SLA',
        })
      } else if (!hasEntries && group.transaction_response_time_sla_ms !== undefined) {
        rows.push({
          group: group.name,
          transaction: 'All named transactions',
          thresholdMs: group.transaction_response_time_sla_ms,
          requiredPct: 95,
          scope: 'Group override',
        })
      }
    }
    if (goalConfig?.transaction_response_time_sla_ms !== undefined && rows.length === 0) {
      rows.push({
        group: 'All groups',
        transaction: 'All named transactions',
        thresholdMs: goalConfig.transaction_response_time_sla_ms,
        requiredPct: 95,
        scope: 'Scenario default',
      })
    }
    return { authoredTransactionSlas: rows, builtinWithoutTransitionGroups: withoutTransitions }
  }, [goalConfig?.transaction_response_time_sla_ms, plannedGroups])

  const authoredMetricSlas = useMemo(() => {
    const additional = goalConfig?.metric_slas?.additional || []
    const overrides = goalConfig?.metric_slas?.overrides ? Object.entries(goalConfig.metric_slas.overrides) : []
    return { additional, overrides }
  }, [goalConfig?.metric_slas])

  const identityEntries: DefinitionEntry[] = [
    ['Run ID', <code>{manifest?.ref_key || test.ref_key || test.id}</code>],
    ['Internal ID', <code>{test.id}</code>],
    ['Project', manifest?.identity?.project_id || test.project_id || 'Not set'],
    ['Application', manifest?.identity?.application_id || test.application_id || 'Not set'],
    ['Release', manifest?.identity?.release_id || test.release_id || 'Not set'],
    ['Folder', manifest?.identity?.folder_id || test.folder_id || 'Not set'],
    [
      'Scenario',
      scenarioId ? (
        <a
          href={scenarioHref}
          onClick={event => {
            if (!onOpenScenario || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
            event.preventDefault()
            onOpenScenario(scenarioId, projectId || undefined)
          }}
        >
          {scenarioId}
        </a>
      ) : 'Not set',
    ],
    ['Snapshot source', provenanceSummary(manifest, snapshotSource)],
    ['Created', formatSetupDateTime(manifest?.identity?.created_at || test.created_at)],
    ['Scheduled start', formatSetupDateTime(manifest?.identity?.scheduled_start_at || test.scheduled_start_at)],
    ['Started', formatSetupDateTime(manifest?.identity?.started_at || test.started_at)],
    ...(stopAt ? [['Stop time', formatSetupDateTime(stopAt)] as DefinitionEntry] : []),
    ['Created by', manifest?.identity?.created_by_display_name || manifest?.identity?.created_by_subject || test.created_by_display_name || test.created_by_subject || 'Not set'],
    ['Started by', manifest?.identity?.started_by_display_name || manifest?.identity?.started_by_subject || test.started_by_display_name || test.started_by_subject || 'Not set'],
    ['Baseline pinned', test.baseline_pinned ? `Yes (${formatSetupDateTime(test.baseline_pinned_at)})` : 'No'],
    ...(test.comparison_baseline ? [['Comparison baseline', `${test.comparison_baseline.source_test_name || test.comparison_baseline.source_test_id}${test.comparison_baseline.policy ? ` (${test.comparison_baseline.policy})` : ''}`] as DefinitionEntry] : []),
    ...(test.imported_from ? [['Imported from', `${test.imported_from.source_test_id || 'External'} (${test.imported_from.format || 'archive'})`] as DefinitionEntry] : []),
  ]

  return (
    <div className="run-setup-stack">
      <section className="run-setup-card" aria-label="Run identity and lineage">
        <header className="run-setup-card-header">
          <div>
            <h3>Run identity &amp; lineage</h3>
            <p>Static identifiers, workspace scope, ownership, and configuration provenance captured for this run.</p>
          </div>
          {manifest?.generated_at && (
            <span className="run-setup-badge">Manifest generated {formatSetupDateTime(manifest.generated_at)}</span>
          )}
        </header>
        <dl className="run-setup-kv-grid">
          {identityEntries.map(([label, value]) => (
            <div className="run-setup-kv-item" key={label}>
              <dt>{label}</dt>
              <dd>{renderDefinitionValue(value)}</dd>
            </div>
          ))}
        </dl>
      </section>

      <PreparationControls canEdit={canManageTests} key={`preparation-${test.id}`} testId={test.id} projectId={test.project_id} status={test.status} />

      <section className="run-setup-card" aria-label="Planned load schedule and execution gates">
        <header className="run-setup-card-header">
          <div>
            <h3>Planned load schedule &amp; execution gates</h3>
            <p>Configured stages, ramp model, termination rules, and scenario-level runtime defaults.</p>
          </div>
          <div className="run-setup-card-actions">
            {goalOriented ? (
              <>
                <span className="run-setup-badge">
                  {plannedLoadSized && !plannedLoad?.unsizedGroups.length
                    ? `${plannedLoad?.peakVUsers} planned VUsers at peak`
                    : `${queuedScenarioPreview.totalVUsers} starting VUsers`}
                </span>
                {queuedScenarioPreview.peakTps !== undefined && (
                  <span className="run-setup-badge">Peak target {Number(queuedScenarioPreview.peakTps.toFixed(2))} TPS</span>
                )}
              </>
            ) : (
              <span className="run-setup-badge">{queuedScenarioPreview.totalVUsers} planned VUsers</span>
            )}
            <span className="run-setup-badge">
              {plannedTest.termination_mode === 'iterations' ? 'Iteration completion' : `Duration ${plannedTest.duration || 'Not set'}`}
            </span>
          </div>
        </header>

        {queuedScenarioPreview.points.length > 0 && (
          <div className="run-setup-chart-wrap">
            <LoadPlanChart
              label="Planned load model"
              points={plannedLoad?.points ?? queuedScenarioPreview.points}
              tps={plannedTpsSeries}
              totalSeconds={queuedScenarioPreview.totalSeconds}
              groups={plannedGroups.map((group, index) => ({
                key: `group${index}`,
                label: group.name,
                color: groupColors[index % groupColors.length],
              }))}
              phases={queuedScenarioPreview}
              height={240}
            />
            <p className="run-setup-muted">
              Steady state {formatTimeCompact(queuedScenarioPreview.steadySeconds)} · Total planned timeline {formatTimeCompact(queuedScenarioPreview.totalSeconds)} · Derived solely from saved group stages, ramps, start delay, and baseline windows.
            </p>
            {goalOriented && (
              <p className="run-setup-muted" id="run-setup-planned-vusers-note">
                {plannedLoadSized
                  ? 'VUsers are an estimate: what each target needs at the calibrated rate, with a 12% reserve, and never fewer than the group starts with until a target falls. They are added a few seconds before a target rises and kept for about a minute after it falls (longer for a group paced at a long cycle), so short dips do not stop and restart them. The controller adds more if the run falls short.'
                  : 'VUsers shown are the starting VUsers. No group of this run has a usable calibration result, so the controller sizes each group from what it measures once load starts. A calibrated run shows its planned VUsers here.'}
                {plannedLoadSized && plannedLoad && plannedLoad.unsizedGroups.length > 0
                  ? ` Not calibrated, shown at starting VUsers: ${plannedLoad.unsizedGroups.join(', ')}.`
                  : ''}
              </p>
            )}
          </div>
        )}

        <dl className="run-setup-kv-grid">
          <div className="run-setup-kv-item"><dt>Scenario mode</dt><dd>{plannedTest.scenario_mode || 'standard'}</dd></div>
          <div className="run-setup-kv-item"><dt>Termination mode</dt><dd>{plannedTest.termination_mode === 'iterations' ? 'Iterations' : 'Duration'}</dd></div>
          <div className="run-setup-kv-item"><dt>Configured duration</dt><dd>{plannedTest.duration || 'Not set'}</dd></div>
          <div className="run-setup-kv-item"><dt>Start delay</dt><dd>{plannedTest.start_delay || 'Disabled'}</dd></div>
          {plannedStopAt && <div className="run-setup-kv-item"><dt>Stop time cap</dt><dd>{formatSetupDateTime(plannedStopAt)}</dd></div>}
          <div className="run-setup-kv-item"><dt>Script shakeout</dt><dd>{formatSetupBoolean(plannedTest.script_shakeout)}</dd></div>
          <div className="run-setup-kv-item"><dt>Resource baseline</dt><dd>{plannedTest.resource_baseline ? '5m before and after' : 'Disabled'}</dd></div>
          <div className="run-setup-kv-item"><dt>Iterations default</dt><dd>{formatScenarioRuntimeValue(plannedTest, 'run_logic.iterations')}</dd></div>
          <div className="run-setup-kv-item"><dt>Auto transactions</dt><dd>{formatScenarioRuntimeValue(plannedTest, 'run_logic.auto_transactions')}</dd></div>
          <div className="run-setup-kv-item"><dt>Pacing default</dt><dd>{formatScenarioPacingSummary(plannedTest)}</dd></div>
          <div className="run-setup-kv-item"><dt>Think time default</dt><dd>{formatScenarioThinkTimeSummary(plannedTest)}</dd></div>
          <div className="run-setup-kv-item"><dt>Log level default</dt><dd>{formatScenarioRuntimeValue(plannedTest, 'log.level')}</dd></div>
          <div className="run-setup-kv-item"><dt>Continue on error</dt><dd>{formatScenarioContinueOnErrorSummary(plannedTest)}</dd></div>
          <div className="run-setup-kv-item"><dt>Snapshot on error</dt><dd>{formatScenarioSnapshotOnErrorSummary(plannedTest)}</dd></div>
          <div className="run-setup-kv-item"><dt>Browser runtime default</dt><dd>{browserRuntimeSummary}</dd></div>
        </dl>

        {manifest?.continue_on_error && (
          <div className="run-setup-subsection">
            <h4>Continue on error policy</h4>
            <p className="run-setup-muted">
              Scenario policy: <strong>{manifest.continue_on_error.scenario_value ? 'Enabled' : 'Disabled'}</strong>{' '}
              ({manifest.continue_on_error.scenario_explicit ? 'set in scenario settings' : 'scenario default'}).
            </p>
            {manifest.continue_on_error.conflicts && manifest.continue_on_error.conflicts.length > 0 ? (
              <div className="run-setup-table-wrap" role="region" aria-label="Continue on error overrides" tabIndex={0}>
                <table className="run-setup-table">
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
                        <th scope="row">{conflict.group_name}</th>
                        <td>{conflict.script_name || conflict.script_id || 'Not set'}</td>
                        <td>{conflict.effective ? 'Enabled' : 'Disabled'}</td>
                        <td>{conflict.source === 'script' ? 'Script runtime settings' : 'Group runtime settings'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="run-setup-muted">Every group matches the scenario policy.</p>
            )}
          </div>
        )}
      </section>

      <section className="run-setup-card" aria-label="Configured goals and SLA rules">
        <header className="run-setup-card-header">
          <div>
            <h3>Configured goals &amp; SLA rules</h3>
            <p>Authored goal targets, traffic profiles, and pass/fail SLA thresholds configured prior to or during execution setup.</p>
          </div>
        </header>

        {plannedTest.scenario_mode === 'goal_oriented' && goalConfig && (
          <div className="run-setup-subsection">
            <h4>Goal-oriented controller settings</h4>
            <dl className="run-setup-kv-grid">
              {goalConfig.target_average_tps !== undefined && <div className="run-setup-kv-item"><dt>Target average TPS</dt><dd>{goalConfig.target_average_tps}</dd></div>}
              {goalConfig.p95_latency_ms !== undefined && <div className="run-setup-kv-item"><dt>P95 latency limit</dt><dd>{goalConfig.p95_latency_ms} ms</dd></div>}
              {goalConfig.max_error_pct !== undefined && <div className="run-setup-kv-item"><dt>Max error percentage</dt><dd>{goalConfig.max_error_pct}%</dd></div>}
              {goalConfig.max_error_count !== undefined && <div className="run-setup-kv-item"><dt>Max error limit</dt><dd>{goalConfig.max_error_count}</dd></div>}
              {(goalConfig.min_vusers !== undefined || goalConfig.max_vusers !== undefined) && (
                <div className="run-setup-kv-item"><dt>Configured VUser range</dt><dd>{goalConfig.min_vusers ?? 0} – {goalConfig.max_vusers ?? 'unbounded'}</dd></div>
              )}
              <div className="run-setup-kv-item"><dt>SLA evaluation window</dt><dd>{goalConfig.sla_breach_window || '30s'}</dd></div>
              <div className="run-setup-kv-item"><dt>Halt on SLA breach</dt><dd>{formatSetupBoolean(goalConfig.stop_on_sla_breach)}</dd></div>
              <div className="run-setup-kv-item"><dt>Halt on max errors</dt><dd>{formatSetupBoolean(goalConfig.stop_on_max_errors)}</dd></div>
            </dl>
          </div>
        )}

        {trafficProfile && (
          <div className="run-setup-subsection">
            <h4>Traffic profile configuration</h4>
            <dl className="run-setup-kv-grid">
              <div className="run-setup-kv-item"><dt>Profile source</dt><dd>{trafficProfile.source?.name || trafficProfile.source?.kind || 'Imported traffic profile'}</dd></div>
              <div className="run-setup-kv-item"><dt>Runtime target</dt><dd>{trafficProfile.runtime_target || 'tps'}</dd></div>
              <div className="run-setup-kv-item"><dt>Source → target duration</dt><dd>{trafficProfile.source_duration || '—'} → {trafficProfile.target_duration || '—'}</dd></div>
              <div className="run-setup-kv-item"><dt>Group mappings</dt><dd>{trafficProfile.mappings?.length ?? 0}</dd></div>
            </dl>
          </div>
        )}

        <div className="run-setup-subsection">
          <h4>Transaction SLA rules</h4>
          {authoredTransactionSlas.length > 0 ? (
            <div className="run-setup-table-wrap" role="region" aria-label="Transaction SLA rules" tabIndex={0}>
              <table className="run-setup-table">
                <thead>
                  <tr>
                    <th scope="col">Group</th>
                    <th scope="col">Transaction</th>
                    <th scope="col">Threshold</th>
                    <th scope="col">Required met %</th>
                    <th scope="col">Source</th>
                  </tr>
                </thead>
                <tbody>
                  {authoredTransactionSlas.map(row => (
                    <tr key={`${row.group}-${row.transaction}-${row.scope}`}>
                      <th scope="row">{row.group}</th>
                      <td>{row.transaction}</td>
                      <td>{row.thresholdMs.toLocaleString()} ms</td>
                      <td>{row.requiredPct}%</td>
                      <td>{row.scope}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <EmptyState compact title="No transaction SLA thresholds configured." />
          )}
          {builtinWithoutTransitionGroups.length > 0 && (
            <p className="run-setup-muted" data-testid="run-setup-builtin-transition-hint">
              {builtinWithoutTransitionGroups.join(', ')}: no per-step transactions, so the built-in 2-second
              device transition target has nothing to judge. Set Auto transactions to Per action to time each step.
            </p>
          )}
        </div>

        <div className="run-setup-subsection">
          <h4>Metric SLA rules</h4>
          {authoredMetricSlas.additional.length > 0 || authoredMetricSlas.overrides.length > 0 ? (
            <>
              {authoredMetricSlas.additional.length > 0 && (
                <div className="run-setup-table-wrap" role="region" aria-label="Metric SLA rules" tabIndex={0}>
                  <table className="run-setup-table">
                    <thead>
                      <tr>
                        <th scope="col">Rule</th>
                        <th scope="col">Family</th>
                        <th scope="col">Condition</th>
                        <th scope="col">Severity</th>
                      </tr>
                    </thead>
                    <tbody>
                      {authoredMetricSlas.additional.map(sla => (
                        <tr key={sla.id}>
                          <th scope="row">{formatMetricSlaRuleSummary(sla)}</th>
                          <td>{formatMetricSlaFamilyLabel(sla.family)}</td>
                          <td>{formatMetricSlaStatisticLabel(sla.statistic)} {formatMetricSlaComparatorSymbol(sla.comparator)} {sla.threshold} {sla.unit || ''}</td>
                          <td>{sla.severity}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {authoredMetricSlas.overrides.length > 0 && (
                <p className="run-setup-muted">
                  Metric SLA threshold overrides: {authoredMetricSlas.overrides.map(([id, ov]) => `${id} (${ov.threshold ?? 'default'}, ${ov.disabled ? 'disabled' : 'enabled'})`).join(' · ')}
                </p>
              )}
            </>
          ) : (
            <EmptyState compact title="Using default metric SLA profile with no custom scenario overrides." />
          )}
        </div>
      </section>

      <section className="run-setup-card" aria-label="Configuration change audit trail">
        <header className="run-setup-card-header">
          <div>
            <h3>Configuration change audit trail</h3>
            <p>Comparison of queued baseline settings against current effective run settings, plus immutable manifest export.</p>
          </div>
          <div className="run-setup-card-actions">
            {copyStatus && <span className="run-setup-muted">{copyStatus}</span>}
            {downloadError && <span className="advanced-inline-warning" role="alert">{downloadError}</span>}
            {manifest && (
              <>
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => void copyManifest()}>Copy JSON</button>
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => void downloadManifest()}>Download JSON</button>
              </>
            )}
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => void onReloadManifest()} disabled={manifestLoading}>
              {manifestLoading ? 'Refreshing…' : 'Refresh'}
            </button>
          </div>
        </header>

        {manifestLoading && !manifest && <LoadingState what="run manifest" inline />}
        {manifestError && <p className="advanced-inline-warning" role="alert">Unable to load manifest: {manifestError}</p>}

        {manifest && (
          <>
            <div className="run-setup-subsection">
              <h4>Initial versus current configuration</h4>
              {configurationChanges.length > 0 ? (
                <dl className="run-setup-kv-grid">
                  {configurationChanges.map(([label, initial, current]) => (
                    <div className="run-setup-kv-item" key={label}>
                      <dt>{label}</dt>
                      <dd>{formatSetupValue(initial)} → {formatSetupValue(current)}</dd>
                    </div>
                  ))}
                </dl>
              ) : (
                <EmptyState compact title="No runtime configuration changes have been recorded." />
              )}
            </div>

            <div className="run-setup-subsection">
              <h4>Runtime changes</h4>
              {manifest.runtime_changes && manifest.runtime_changes.length > 0 ? (
                <div className="manifest-timeline">
                  {manifest.runtime_changes.map(change => (
                    <div className="manifest-timeline-entry" key={change.id || `${change.action}-${change.created_at}`}>
                      <div>
                        <strong>{change.label}</strong>
                        <span>{formatSetupDateTime(change.created_at)} · {change.status || 'recorded'} · {change.actor_display_name || change.actor_subject || change.actor_type || 'system'}</span>
                      </div>
                      <p>{formatRuntimeChangeDetails(change)}</p>
                    </div>
                  ))}
                </div>
              ) : (
                <EmptyState compact title="No runtime changes recorded." />
              )}
            </div>

            {manifest.warnings && manifest.warnings.length > 0 && (
              <div className="run-setup-subsection">
                <h4>Manifest quality notices</h4>
                <ul className="run-setup-warning-list">
                  {manifest.warnings.map(warning => <li key={warning}>{warning}</li>)}
                </ul>
              </div>
            )}

            {hasNonEmptyJson(manifest) && (
              <details className="run-setup-disclosure">
                <summary>
                  <span>View raw manifest JSON</span>
                  <span className="run-setup-disclosure-meta">{manifest.schema_version}</span>
                </summary>
                <div className="run-setup-disclosure-body">
                  <pre className="run-setup-pre">{jsonText}</pre>
                </div>
              </details>
            )}
          </>
        )}
      </section>
    </div>
  )
}
