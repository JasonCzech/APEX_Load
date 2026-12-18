import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import GoalCalibrationReceipt from '../GoalCalibrationReceipt'
import TelemetryPolicy from '../TelemetryPolicy'
import RunInputsSummary from '../RunInputsSummary'
import TelemetryAcceptanceVerdict from '../TelemetryAcceptanceVerdict'
import { TelemetryPolicySegmentList } from '../TelemetryPolicySegments'
import SeriesChartExport from "../SeriesChartExport"
import LoadPlanChart from '../LoadPlanChart'
import { LOAD_PLAN_COLORS } from '../loadPlanSteps'
import type { MetricsHistoryPoint, RunArchiveReport, TestRunManifest, TestSummary } from '../../types'
import type { useExecutionTestManifest } from '../useExecutionTestManifest'
import { executionFacts, executionLoadPlan, executionLoadPoints, executionObservedLoad, executionPauses, recordedNumber, recordedTime } from './executionPresentation'
import { reportTimeZone } from './metricVocabulary'
import { runTime, scriptRevisionText } from './runSetupModel'
import type { CardFrame } from './blocks/cardFrame'
import { OTHER_TARGETS, reportTargets, targetLabel } from './reportTargetsModel'
import { formatNumber, formatPct } from './runReportModel'
import { plannedThroughput, type PlannedThroughput } from './plannedThroughputModel'
import { formatElapsed } from './blocks/timelineView'
import { formatTimeLong } from '../../utils/timeUtils'
import { copyTextToClipboard } from '../../utils/clipboardUtils'
import { EffectiveRuntimeSettingsView } from '../runtime-settings/EffectiveRuntimeSettingsView'
import { RUN_DEFAULT_LABEL } from '../runtime-settings/runtimeValueProvenance'
import { effectiveRuntimeGroupSources, withManifestScriptConfigs } from '../runtime-settings/effectiveRuntimeSources'
import { effectiveRuntimeSummaryFor } from '../runtime-settings/effectiveRuntimeSummaryModel'
import { formatGroupInitialization } from '../testExecutionScenarioModel'
import EmptyState from '../ux/EmptyState'
import LoadingState from '../ux/LoadingState'
import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../../appRouting'

const PLANNED_STAGE_ROWS = 12
const plannedTps = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : value >= 100 ? value.toFixed(0) : value.toFixed(1)

/** A goal or traffic-profile run's planned TPS: its average, peak and staircase. */
export function PlannedThroughputSummary({ plan }: { plan: PlannedThroughput }) {
  const source = plan.source === 'recorded'
    ? 'the targets the run recorded'
    : plan.source === 'traffic_profile'
      ? 'the traffic profile the run replayed'
      : 'the goal\u2019s target average'
  const shown = plan.stages.slice(0, PLANNED_STAGE_ROWS)
  return <div className="run-execution-planned-throughput" data-testid="planned-throughput">
    <h3>Planned throughput</h3>
    <p>
      This run was planned in transactions per second, from {source}: target average <strong>{plannedTps(plan.averageTps)} TPS</strong>
      {plan.peakTps !== undefined && plan.peakTps !== plan.averageTps ? <>, peak <strong>{plannedTps(plan.peakTps)} TPS</strong></> : null}. The VUsers above are what the run used to reach it.
    </p>
    {plan.stages.length > 1 && <div className="run-report-table-wrap"><table className="run-report-table" data-table-pagination="off">
      <caption className="sr-only">Planned throughput by stage</caption>
      <thead><tr><th scope="col">From (elapsed)</th><th scope="col">To (elapsed)</th><th scope="col">Target (TPS)</th></tr></thead>
      <tbody>{shown.map((stage, index) => <tr key={`${stage.fromSecond}-${index}`}>
        <th scope="row">{formatElapsed(Math.max(0, stage.fromSecond) * 1000)}</th>
        <td>{stage.toSecond === undefined ? 'Run end' : formatElapsed(Math.max(0, stage.toSecond) * 1000)}</td>
        <td>{plannedTps(stage.targetTps)}</td>
      </tr>)}</tbody>
    </table></div>}
    {plan.stages.length > shown.length && <p className="run-report-muted">And {(plan.stages.length - shown.length).toLocaleString('en-US')} more stages; the Performance tab's Target vs. achieved throughput card draws every one.</p>}
  </div>
}

/** Names the zone of a card's run times once, as of the first one recorded. */
function RunTimeZoneNote({ times, imported = false }: { times: (string | undefined)[]; imported?: boolean }) {
  const first = times.map(recordedTime).find(time => time !== undefined)
  if (first === undefined) return null
  return <p className="run-report-muted">Times are in {reportTimeZone(first)}, your time zone{imported ? ', not the source controller’s' : ''}.</p>
}

export function RunExecutionFacts({ test, report, manifest }: { test: TestSummary; report: RunArchiveReport | null; manifest?: TestRunManifest | null }) {
  const facts = executionFacts(test, report, manifest)
  return <dl className="run-execution-facts" aria-label="Execution facts">
    <div><dt>Configured duration</dt><dd>{facts.duration || 'Not recorded'}</dd></div>
    <div><dt>Lifecycle elapsed</dt><dd>{facts.lifecycleElapsed}</dd></div>
    {report && <div><dt>Archived evidence elapsed</dt><dd>{facts.elapsed}</dd></div>}
    <div><dt>Configured VUsers</dt><dd>{recordedNumber(facts.vusers)}</dd></div>
    <div><dt>Observed peak VUsers</dt><dd>{facts.peak}</dd></div>
  </dl>
}

export function RetainedRunMetrics({ test }: { test: TestSummary }) {
  const metrics = test.live_metrics
  return <section className="run-report-panel" aria-label="Retained controller sample">
    <h2>Retained controller sample</h2>
    <p>Captured at {runTime(metrics?.timestamp)}{recordedTime(metrics?.timestamp) === undefined ? '' : ` ${reportTimeZone(metrics?.timestamp)}`}. The metric population and aggregation window are not established for this retained record. These values are not whole-run result KPIs.</p>
    {metrics ? <>
      <p role="status">Historical sample. VUsers at capture do not indicate currently running VUsers.</p>
      <dl className="run-execution-facts">
        <div><dt>VUsers at capture</dt><dd>{recordedNumber(metrics.active_vusers)}</dd></div>
        <div><dt>Reported transaction count</dt><dd>{recordedNumber(metrics.total_transactions)}</dd></div>
        <div><dt>Reported error count</dt><dd>{recordedNumber(metrics.total_errors)}</dd></div>
      </dl>
      <p className="run-report-muted">Sampled transaction success does not establish successful execution or performance acceptance. Whole-run rates and latency percentiles are unavailable without qualified archive evidence.</p>
    </> : <p>No controller metric sample was retained. This does not mean that no work executed.</p>}
  </section>
}

export function RetainedRunDiagnostics({ test }: { test: TestSummary }) {
  const sample = test.live_metrics
  const telemetry = sample?.telemetry
  return <section className="run-report-panel" aria-label="Retained diagnostics">
    <h2>Retained diagnostics</h2>
    <p>These records describe the last retained sample, not current system health or a successful run outcome.</p>
    <RunTimeZoneNote times={[sample?.timestamp, telemetry?.generator_published_at, telemetry?.controller_received_at]} />
    <dl className="run-execution-facts">
      <div><dt>Metric capture</dt><dd>{runTime(sample?.timestamp)}</dd></div>
      <div><dt>Generator publish</dt><dd>{runTime(telemetry?.generator_published_at)}</dd></div>
      <div><dt>Controller receive</dt><dd>{runTime(telemetry?.controller_received_at)}</dd></div>
    </dl>
    <p>Archived transaction diagnostics are unavailable. Review the recorded execution reason and retained events for the available failure evidence.</p>
  </section>
}

/**
 * PT2.16: each host and port the run called, from the recorded request
 * targets: protocol, request count and share. Hosts come from the archive's
 * records, never from the secret store. Omitted for an archive without them.
 */
export function ReportTargetsCard({ report }: { report: RunArchiveReport | null }) {
  const targets = reportTargets(report)
  if (targets.length === 0) return null
  return <section className="run-report-panel" aria-label="Targets" data-help-topic="targets">
    <h2>Targets</h2>
    <p>The hosts and ports this run sent requests to, busiest first, from the recorded request targets.</p>
    <div className="table-viewport-wrap"><table className="tx-table" data-table-pagination="off" aria-label="Targets">
      <thead><tr><th scope="col">Target</th><th scope="col">Protocol</th><th scope="col">Requests</th><th scope="col">Share</th></tr></thead>
      <tbody>{targets.map(target => <tr key={`${target.host}:${target.port ?? ''}:${target.protocol ?? ''}`}>
        <th scope="row">{target.host === OTHER_TARGETS ? 'All other targets' : targetLabel(target)}</th>
        <td>{target.protocol || 'Not recorded'}</td>
        <td>{formatNumber(target.requests)}</td>
        <td>{formatPct(target.share_pct, 1)}</td>
      </tr>)}</tbody>
    </table></div>
  </section>
}

interface Props {
  test: TestSummary
  report: RunArchiveReport | null
  history?: MetricsHistoryPoint[]
  historyLoading?: boolean
  historyError?: string
  evidenceOnly?: boolean
  hideFacts?: boolean
  collapsibleGroups?: boolean
  omitTelemetryDuplicate?: boolean
  currentHash?: string
  onEditScript?: (scriptId: string, projectId?: string, returnTo?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string, returnTo?: string) => void
  manifestModel: ReturnType<typeof useExecutionTestManifest>
  /**
   * Wraps the report cards drawn here (planned and observed load, targets,
   * setup) in the page's "Add to report" frame. Omitted, they draw as before.
   */
  frame?: CardFrame
}

const COLLAPSED_EVENT_LIMIT = 12

export default function RunExecutionDetails({
  test,
  report,
  history = [],
  historyLoading,
  historyError,
  evidenceOnly = false,
  hideFacts = false,
  collapsibleGroups = false,
  omitTelemetryDuplicate = false,
  currentHash,
  onEditScript,
  onOpenScenario,
  manifestModel,
  frame,
}: Props) {
  const { manifest, manifestError, manifestLoading, reloadManifest } = manifestModel
  const [showAllEvents, setShowAllEvents] = useState(false)
  const [manifestCopyStatus, setManifestCopyStatus] = useState('')
  const mountedRef = useRef(true)
  const copyRequestIdRef = useRef(0)
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
  const manifestJson = useMemo(() => (manifest ? JSON.stringify(manifest, null, 2) : ''), [manifest])
  useEffect(() => {
    copyRequestIdRef.current += 1
    setManifestCopyStatus('')
  }, [test.id, manifestJson])
  const copyManifestJson = async () => {
    if (!manifestJson) return
    const reqId = ++copyRequestIdRef.current
    setManifestCopyStatus('Copying…')
    const copied = await copyTextToClipboard(manifestJson)
    if (mountedRef.current && copyRequestIdRef.current === reqId) {
      setManifestCopyStatus(copied ? 'Copied' : 'Copy unavailable')
    }
  }
  const routeHash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '') || '#/results'
  const routeScope = workspaceScopeForAppView(parseAppViewFromHash(routeHash))
  const crossProject = Boolean(test.project_id && routeScope.projectId && test.project_id !== routeScope.projectId)
  const workspaceScope = {
    projectId: test.project_id || routeScope.projectId,
    applicationId: test.application_id || (crossProject ? undefined : routeScope.applicationId),
    releaseId: test.release_id || (crossProject ? undefined : routeScope.releaseId),
  }
  const facts = executionFacts(test, report, manifest)
  const points = executionLoadPoints(history)
  const plan = executionLoadPlan(test, manifest)
  const observed = executionObservedLoad(points, facts.started)
  // A goal or traffic-profile run is planned in TPS: its VUsers follow the target.
  const startedMs = facts.started ? Date.parse(facts.started) : Number.NaN
  const throughputPlan = plannedThroughput(test, history, Number.isFinite(startedMs) ? startedMs : undefined)
  // The plan's steps and the observed samples, each at its own elapsed second.
  const exportRows = [
    ...plan.points.map(point => ({ second: point.second, planned: point.total })),
    ...observed.map(sample => ({ second: sample.second, timestampMs: sample.timestampMs, vusers: sample.vusers })),
  ].sort((left, right) => left.second - right.second)
  const events = manifest?.runtime_changes || []
  const visibleEvents = showAllEvents || events.length <= COLLAPSED_EVENT_LIMIT ? events : events.slice(0, COLLAPSED_EVENT_LIMIT)
  // Group rows and the run-level row from the same record the group table reads.
  // With the script layer the manifest recorded, each group's view lists every setting with its source.
  const runtimeGroups = withManifestScriptConfigs(effectiveRuntimeGroupSources(facts.groups), manifest)
    .map(group => ({ ...group, scheduleTerminationMode: test.termination_mode }))
  const scriptValuesRecorded = runtimeGroups.length > 0 && runtimeGroups.every(group => Boolean(group.scriptConfig))
  const runtimeScenarioRow = facts.immutable ? manifest?.initial_configuration?.runtime_settings : test.runtime_settings
  const useGroupDisclosure = collapsibleGroups && facts.groups.length > 1
  // Receipts of groups the run does not have (dropped from the scenario since
  // they were measured) are left out. Receipts are keyed by group name, so
  // without every group's name nothing can be left out safely.
  const calibrationGroupNames = facts.groups.length > 0 && facts.groups.every(group => Boolean(group.name)) ? facts.groups.map(group => group.name) : undefined
  // The run made each pause up; the plan moves on by the pauses its events place.
  const pausedSeconds = Math.max(0, Number(test.cumulative_pause_ns) || 0) / 1e9
  const placedPauseSeconds = test.termination_mode === 'iterations' ? 0 : executionPauses(test, manifest).reduce((total, pause) => total + pause.seconds, 0)
  const pauseNote = placedPauseSeconds > 0
    ? ` The run was paused for ${formatTimeLong(Math.round(placedPauseSeconds))} and made it up, so the plan moves on by its pauses.`
    : pausedSeconds >= 1 && test.termination_mode !== 'iterations'
      ? ` The run was paused for ${formatTimeLong(Math.round(pausedSeconds))} and made it up, but its retained events do not say when, so the plan is drawn without the pause.`
      : ''
  const framed = (block: Parameters<CardFrame>[0], node: ReactNode, unavailable: boolean) => frame ? frame(block, node, { unavailable }) : node
  const hasTargets = reportTargets(report).length > 0
  return <>
    {!evidenceOnly && <>
      <p className="run-report-muted">Read-only execution record. {facts.immutable ? 'Original configuration is preserved.' : 'Configured values come from a mutable retained record; the original plan is unverified.'} Execution completion and acceptance are assessed separately.</p>
      {!hideFacts && <RunExecutionFacts test={test} report={report} manifest={manifest} />}
      {framed('card.planned_observed_load', <section className="run-report-panel" aria-label="Execution load timeline">
        <h2>Planned and observed load</h2>
        <p>The plan is the engine's schedule for {facts.immutable ? 'the preserved configuration' : 'the retained configuration, which may reflect later changes'}: {recordedNumber(facts.vusers)} VUsers, started and stopped as each group ramps. Observed samples cover only the captured intervals.{pauseNote}</p>
        {historyLoading && <LoadingState what="captured load history" inline />}
        {historyError && <p role="alert">{historyError}</p>}
        {(plan.points.length > 0 || observed.length > 0) && <div className="run-execution-chart">
          <SeriesChartExport id="execution-load" title="Planned and observed load" rows={exportRows} axes={[{ key: "utc", label: "UTC timestamp", value: point => 'timestampMs' in point && point.timestampMs !== undefined ? new Date(point.timestampMs).toISOString() : undefined }, { key: "elapsed", label: "Elapsed seconds", value: point => point.second }]} series={[{ key: "vusers", label: "Observed VUsers", unit: "VUsers" }, { key: "planned", label: "Planned VUsers", unit: "VUsers" }]} context={{ run_id: test.id, configured_vusers: facts.vusers, configuration_immutable: facts.immutable }}>
            <LoadPlanChart
              label="Planned and observed load"
              points={plan.points}
              totalSeconds={plan.totalSeconds}
              groups={facts.groups.map((group, index) => ({ key: `group${index}`, label: group.name || `Group ${index + 1}`, color: LOAD_PLAN_COLORS[index % LOAD_PLAN_COLORS.length] }))}
              phases={plan}
              observed={observed}
              height={240}
            />
          </SeriesChartExport>
        </div>}
        {!historyLoading && !historyError && observed.length === 0 && <EmptyState compact title="No interval history was retained." hint="Planned workload completion cannot be inferred from the final controller sample." />}
        {throughputPlan && <PlannedThroughputSummary plan={throughputPlan} />}
      </section>, plan.points.length === 0 && observed.length === 0 && !throughputPlan)}
      {hasTargets && framed('card.targets', <ReportTargetsCard report={report} />, false)}
      {framed('card.setup', <section className="run-report-panel" aria-label="Execution groups">
        <h2>Groups and configuration</h2>
        <p>{facts.immutable ? 'Configuration preserved in the immutable run manifest.' : 'Configuration from the retained test record. It may reflect later changes; the original plan is unverified.'}</p>
        {test.scenario_id && (
          <p className="run-report-muted">
            Scenario:{' '}
            <a
              href={viewToLocationHash(scopeAppViewToWorkspace({ page: 'tests', scenarioView: 'inspect', scenarioId: test.scenario_id, projectId: test.project_id, returnTo: routeHash }, workspaceScope))}
              onClick={event => {
                if (!onOpenScenario || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                event.preventDefault()
                onOpenScenario(test.scenario_id!, test.project_id, routeHash)
              }}
            >
              {onOpenScenario ? `Open scenario (${test.scenario_id})` : test.scenario_id}
            </a>
          </p>
        )}
        {facts.groups.length > 0 ? <div className="run-report-table-wrap"><table className="run-report-table run-execution-groups" data-table-pagination="off">
          <thead><tr><th scope="col">Group</th><th scope="col">Script</th><th scope="col">Configured VUsers</th><th scope="col">Runtime settings</th></tr></thead>
          <tbody>{facts.groups.map((group, index) => <tr key={`${group.name}-${index}`}>
            <th scope="row">{group.name || 'Unnamed group'}</th>
            <td>
              {group.script_id ? (
                <a
                  href={viewToLocationHash(scopeAppViewToWorkspace({ page: 'scripts', mode: 'edit', scriptId: group.script_id, projectId: test.project_id, returnTo: routeHash }, workspaceScope))}
                  onClick={event => {
                    if (!onEditScript || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                    event.preventDefault()
                    onEditScript(group.script_id, test.project_id, routeHash)
                  }}
                >
                  {group.script_name || group.script_id}
                </a>
              ) : (
                group.script_name || 'Not recorded'
              )}
            </td>
            <td>{recordedNumber(group.vusers)}</td>
            <td>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => {
                  const target = document.getElementById(`run-execution-runtime-${index}`)
                  const groupDisclosure = target?.querySelector<HTMLDetailsElement>('details.run-execution-group-details')
                  if (groupDisclosure) groupDisclosure.open = true
                  target?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
                  target?.focus({ preventScroll: true })
                }}
              >
                Runtime settings
              </button>
            </td>
          </tr>)}</tbody>
        </table></div> : <EmptyState compact title="No group configuration was retained." />}
        <GoalCalibrationReceipt goalConfig={test.goal_config?.calibration ? test.goal_config : manifest?.current_configuration?.goal_config} groupNames={calibrationGroupNames} />
      </section>, false)}
      <RunInputsSummary inputs={manifest?.inputs} loading={manifestLoading} currentHash={currentHash} />
      {manifest?.continue_on_error && (
        <section className="run-report-panel" aria-label="Continue on error policy" data-help-topic="continue-on-error">
          <h2>Continue on error</h2>
          <p>
            Scenario policy: <strong>{manifest.continue_on_error.scenario_value ? 'Enabled' : 'Disabled'}</strong>
            {' '}({manifest.continue_on_error.scenario_explicit ? 'set in the scenario settings' : 'scenario default'}).
          </p>
          {manifest.continue_on_error.conflicts && manifest.continue_on_error.conflicts.length > 0 ? (
            <div className="run-report-table-wrap">
              <table className="run-report-table" data-table-pagination="off">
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
                      <td>{conflict.script_name || conflict.script_id || 'Not recorded'}</td>
                      <td>{conflict.effective ? 'Enabled' : 'Disabled'}</td>
                      <td>{conflict.source === 'script' ? 'Script runtime settings' : 'Group runtime settings'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="run-report-muted">Every group matches the scenario policy.</p>
          )}
        </section>
      )}
      {manifest?.warnings && manifest.warnings.length > 0 && (
        <section className="run-report-panel" aria-label="Configuration data quality">
          <h2>Data quality</h2>
          <ul className="manifest-warning-list">
            {manifest.warnings.map(warning => <li key={warning}>{warning}</li>)}
          </ul>
        </section>
      )}
      {/* Each group's run configuration and runtime settings have their own
          labelled section, by canonical group, rather than a disclosure in a table cell. */}
      {facts.groups.length > 0 && <section className="run-report-panel" aria-label="Group runtime settings" data-testid="run-execution-runtime-settings">
        <h2>Group runtime settings</h2>
        <RunTimeZoneNote times={(manifest?.scripts || []).map(script => script.script_saved_at)} />
        {scriptValuesRecorded
          ? <p>What each group ran with, by settings group: the run and group overrides, and the script&apos;s own key values. Choose Show all effective settings to list every setting with its value and source.</p>
          : <p>What each group ran with beyond its script: the run, scenario and group overrides, by settings group. Settings not listed run with the script&apos;s own values, or the engine default where the script sets none; choose Show every setting to list the rest.</p>}
        {facts.groups.map((group, index) => {
          const manifestScript = manifest?.scripts?.find(script => script.group_name === group.name)
          const protocol = manifestScript?.protocol || group.protocol
          const groupName = group.name || `Group ${index + 1}`
          const groupSource = { ...runtimeGroups[index], protocol }
          const groupSummary = useGroupDisclosure ? effectiveRuntimeSummaryFor(groupSource, runtimeScenarioRow) : undefined
          const groupOverrideCount = groupSummary
            ? groupSummary.categories.reduce((count, category) => count + category.entries.filter(entry => entry.provenance === 'group_override').length, 0)
            : 0
          const listedSettingCount = groupSummary
            ? groupSummary.categories.reduce((count, category) => count + category.entries.length, 0)
            : 0
          const overrideCountLabel = groupOverrideCount > 0
            ? `${groupOverrideCount} group ${groupOverrideCount === 1 ? 'override' : 'overrides'}`
            : listedSettingCount > 0
              ? `${listedSettingCount} ${listedSettingCount === 1 ? 'setting' : 'settings'}`
              : 'Script defaults'
          return <section key={`${group.name}-${index}`} id={`run-execution-runtime-${index}`} tabIndex={-1} className="run-execution-group-runtime" aria-label={`${groupName} runtime settings`}>
            <h3>{groupName}</h3>
            <dl className="manifest-definition-grid run-execution-group-config">
              <div className="manifest-definition"><dt>Protocol</dt><dd>{protocol || 'Not recorded'}</dd></div>
              <div className="manifest-definition"><dt>Ramp up</dt><dd>{group.ramp_up || 'Not recorded'}</dd></div>
              <div className="manifest-definition"><dt>Initialization</dt><dd>{formatGroupInitialization(group.initialization) ?? 'Not recorded'}</dd></div>
              <div className="manifest-definition"><dt>Script revision</dt><dd>{scriptRevisionText(manifestScript)}</dd></div>
            </dl>
            {useGroupDisclosure ? (
              <details className="run-execution-group-details">
                <summary className="run-execution-group-summary">
                  <span className="rr-disclosure-title">Effective runtime settings ({groupName})</span>
                  <span className="rr-disclosure-meta">
                    <span className="rr-disclosure-pill muted">{overrideCountLabel}</span>
                  </span>
                </summary>
                <EffectiveRuntimeSettingsView groups={[groupSource]} scenarioRow={runtimeScenarioRow} scenarioRowLabel={RUN_DEFAULT_LABEL} showGroupNames={false} headingLevel={3} showAllToggle hideTitle />
              </details>
            ) : (
              <EffectiveRuntimeSettingsView groups={[groupSource]} scenarioRow={runtimeScenarioRow} scenarioRowLabel={RUN_DEFAULT_LABEL} showGroupNames={false} headingLevel={4} showAllToggle />
            )}
          </section>
        })}
      </section>}
    </>}
    <section className="run-report-panel" aria-label="Execution events">
      <h2>Execution events</h2>
      <RunTimeZoneNote times={[facts.started, test.created_at, facts.ended, ...events.map(event => event.created_at)]} />
      <dl className="run-execution-facts">
        <div><dt>Created</dt><dd>{runTime(test.created_at)}</dd></div>
        <div><dt>Started</dt><dd>{runTime(facts.started)}</dd></div>
        <div><dt>Ended</dt><dd>{runTime(facts.ended)}</dd></div>
      </dl>
      {manifestLoading && <LoadingState what="retained events" inline />}
      {manifestError && <p role="alert">{manifestError} <button type="button" className="btn btn-secondary" onClick={() => void reloadManifest()}>Retry records</button></p>}
      {events.length > 0 ? <>
        <ol className="run-execution-events">{visibleEvents.map(event => <li key={event.id}>
          <strong>{event.label}</strong><span>{runTime(event.created_at)}{event.status ? ` · ${event.status}` : ''}</span>
        </li>)}</ol>
        {events.length > COLLAPSED_EVENT_LIMIT && (
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setShowAllEvents(prev => !prev)}>
            {showAllEvents ? 'Show fewer events' : `Show all ${events.length} events`}
          </button>
        )}
      </> : !manifestLoading && !manifestError && manifest && <EmptyState compact title="No lifecycle event history was retained." hint="Missing events do not establish that an action never occurred." />}
    </section>
    {test.imported_from && (
      <section className="run-report-panel" aria-label="Import provenance">
        <h2>Import provenance</h2>
        <RunTimeZoneNote times={[test.imported_from.exported_at, test.imported_from.imported_at]} imported />
        <dl className="run-execution-facts">
          {test.imported_from.source_domain_name && <div><dt>Source domain</dt><dd>{test.imported_from.source_domain_name}</dd></div>}
          {test.imported_from.source_project_name && <div><dt>Source project</dt><dd>{test.imported_from.source_project_name}</dd></div>}
          {test.imported_from.source_application_name && <div><dt>Source application</dt><dd>{test.imported_from.source_application_name}</dd></div>}
          {test.imported_from.source_release_name && <div><dt>Source release</dt><dd>{test.imported_from.source_release_name}</dd></div>}
          {(test.imported_from.source_ref_key || test.imported_from.source_test_id) && <div><dt>Source run</dt><dd><code className="run-execution-code">{test.imported_from.source_ref_key || test.imported_from.source_test_id}</code></dd></div>}
          {test.imported_from.source_instance_version && <div><dt>Source version</dt><dd><code className="run-execution-code">{test.imported_from.source_instance_version}</code></dd></div>}
          {test.imported_from.exported_at && <div><dt>Exported at</dt><dd>{runTime(test.imported_from.exported_at)}</dd></div>}
          {test.imported_from.imported_by && <div><dt>Imported by</dt><dd>{test.imported_from.imported_by}</dd></div>}
          <div><dt>Imported at</dt><dd>{runTime(test.imported_from.imported_at)}</dd></div>
          {test.imported_from.format && <div><dt>Dataset format</dt><dd><code className="run-execution-code">{test.imported_from.format}</code></dd></div>}
        </dl>
      </section>
    )}
    {/* On the evidence tabs the telemetry budget receipt is shown; on Execution it
        is evidence about the run, not its story, so it waits with the manifest. */}
    {!omitTelemetryDuplicate && manifest && evidenceOnly && <TelemetryPolicy evidence={manifest.telemetry_policy} compact />}
    {!omitTelemetryDuplicate && <TelemetryAcceptanceVerdict verdict={report?.telemetry_acceptance} />}
    {/* A run whose policy changed while it ran: its receipt is only its first segment. Before its archive is written, the run's own list. */}
    {!omitTelemetryDuplicate && <TelemetryPolicySegmentList segments={report?.telemetry_policy_segments ?? test.telemetry_policy_segments} />}
    <details className="run-report-disclosure run-execution-records">
      <summary>Configuration and infrastructure evidence</summary>
      <div className="rr-disclosure-body">
        {manifest && !evidenceOnly && <TelemetryPolicy evidence={manifest.telemetry_policy} compact embedded />}
        <RunTimeZoneNote times={[manifest?.generated_at]} />
        <dl className="manifest-definition-grid">
          <div className="manifest-definition">
            <dt>Record source</dt>
            <dd>{manifest?.source === 'archive' ? 'Archived run manifest' : manifest ? 'Retained controller record' : 'Unavailable'}</dd>
          </div>
          <div className="manifest-definition">
            <dt>Document generated</dt>
            <dd>{runTime(manifest?.generated_at)}</dd>
          </div>
          <div className="manifest-definition">
            <dt>Configuration provenance</dt>
            <dd>{facts.immutable ? 'Preserved (immutable)' : 'Mutable / unverified'}</dd>
          </div>
        </dl>
        <p className="run-report-muted">Generation time is not the time the run was captured.</p>
        {manifest ? (
          <details className="manifest-json-details">
            <summary>Raw manifest and captured infrastructure</summary>
            <div className="manifest-json-toolbar">
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => void copyManifestJson()}>Copy JSON</button>
              {manifestCopyStatus && <span className="manifest-action-status">{manifestCopyStatus}</span>}
            </div>
            <pre>{manifestJson}</pre>
          </details>
        ) : <p className="run-report-muted">Manifest evidence is unavailable.</p>}
      </div>
    </details>
  </>
}
