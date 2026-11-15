import LoadPlanChart from './LoadPlanChart'

import { CapacityAdvisory, RuntimeSettingsOverride, ScriptShakeoutReport, TestSummary } from '../types'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { effectiveRuntimeSection, isHTTPFamilyProtocol, resolveRuntimeRowsValue, runtimeBrowserSettings, runtimeSectionSource } from './runtimeSettingsModel'
import { QueuedScenarioPreview, QueuedScenarioRow, ScenarioScriptDetail, formatGroupInitialization } from './testExecutionScenarioModel'
import type { ScenarioSnapshotSource } from './useExecutionScenarioPreviewModel'
import { formatTimeCompact } from '../utils/timeUtils'
import { formatScriptHTTPVersion } from './httpVersionModel'
import { formatPacingTiming, formatThinkTimeMean } from './runtimeTiming'
import { formatDateTime } from '../utils/dateTime'
import type { ScriptConfig } from '../types/scripts'
import { EffectiveRuntimeSettingsView } from './runtime-settings/EffectiveRuntimeSettingsView'
import { CONTINUE_ON_ERROR_POLICY_LABEL, RUN_DEFAULT_LABEL } from './runtime-settings/runtimeValueProvenance'
import { formatEffectiveRuntimeValue } from './runtime-settings/effectiveRuntimeSummaryModel'
import { effectiveRuntimeGroupSources } from './runtime-settings/effectiveRuntimeSources'
import type { EffectiveRuntimeGroupSource } from './runtime-settings/effectiveRuntimeSummaryModel'
import { effectiveRuntimeEntry, formatEffectiveRuntimeEntryInline } from './runtime-settings/effectiveRuntimeEntryText'
import { RUNTIME_VALUE_PROVENANCE_LABELS } from './runtime-settings/canonicalRuntimeTaxonomy'

interface Props {
  test: TestSummary
  startCapacityConflict: CapacityAdvisory | null
  startShakeoutConflict: ScriptShakeoutReport | null
  startFeedback: string
  onDismissStartConflict: () => void
  onConfirmStartAnyway: () => void
  onContinueAfterShakeoutFailure: () => void
  onCancelShakeoutRun: () => void
  queuedScenarioPreview: QueuedScenarioPreview
  queuedScenarioRows: QueuedScenarioRow[]
  snapshotSource: ScenarioSnapshotSource
  snapshotLoading: boolean
  snapshotError: string
  expandedScenarioScript: string | null
  onExpandedScenarioScriptChange: (value: string | null) => void
  onEditScript: (scriptId: string) => void
  groupColors: string[]
}

function formatCapacityValue(value: number, decimals = 0): string {
  return new Intl.NumberFormat('en-US', {
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  }).format(value)
}

function formatCapacityBottleneck(advisory?: CapacityAdvisory): string {
  if (!advisory) return 'Unknown'
  switch (advisory.bottleneck) {
    case 'cpu':
      return 'CPU bound'
    case 'memory':
      return 'Memory bound'
    case 'network':
      return 'Network bound'
    case 'vusers':
      return 'VUser ceiling'
    default:
      return 'Unknown'
  }
}

function formatAvailabilitySource(advisory?: CapacityAdvisory): string {
  if (!advisory) return 'Configured inventory'
  if (advisory.availability_source === 'configured_plus_live') {
    return advisory.live_available_generators !== undefined ? 'Live snapshot + configured ceiling' : 'Configured ceiling'
  }
  return 'Configured inventory'
}

function formatAvailabilityDetail(advisory?: CapacityAdvisory): string {
  if (!advisory) return 'Configured inventory only'
  if (advisory.availability_source === 'configured_plus_live') {
    if (advisory.live_available_generators !== undefined) {
      return `${formatCapacityValue(advisory.live_available_generators)} live / ${formatCapacityValue(advisory.configured_available_generators || advisory.available_generators)} configured`
    }
    return `${formatCapacityValue(advisory.configured_available_generators || advisory.available_generators)} configured ceiling`
  }
  return `${formatCapacityValue(advisory.configured_available_generators || advisory.available_generators)} configured`
}

function scenarioSnapshotSummary(source: ScenarioSnapshotSource, loading: boolean): string {
  switch (source) {
    case 'immutable_manifest':
      return 'Load shape and runtime values come from this run’s immutable queued snapshot.'
    case 'stored_manifest':
      return 'An immutable queued snapshot is unavailable; this preview was reconstructed from the mutable stored run record and may include later changes.'
    case 'retained_manifest':
      return 'An immutable queued snapshot is unavailable; this preview was synthesized from retained controller state and may reflect later changes.'
    default:
      return loading
        ? 'Loading the immutable queued snapshot; the retained run summary is shown temporarily.'
        : 'The immutable queued snapshot is unavailable; this preview falls back to the retained run summary.'
  }
}

function formatThinkTimeLabel(scriptDetail?: ScenarioScriptDetail): string {
  if (!scriptDetail) return 'Not recorded for this run'
  const thinkTime = scriptDetail?.script?.config?.think_time
  if (!thinkTime) return 'Not set in the script'
  if (thinkTime.ignore) return 'Disabled'
  if (thinkTime.type === 'recorded') return 'Replay recorded think time'
  return formatThinkTimeMean(thinkTime.type, thinkTime.mean_ms)
}

function formatPacingLabel(scriptDetail?: ScenarioScriptDetail): string {
  if (!scriptDetail) return 'Not recorded for this run'
  const pacing = scriptDetail?.script?.config?.pacing
  return formatPacingTiming(pacing) || 'None'
}

type PreviewGroup = TestSummary['groups'][number] | undefined

// Each displayed path is resolved through the group row and then the run's row the way the
// backend applies them (resolveRuntimeRowsValue): a partial row (override_fields) supplies only
// the paths it lists, canonical sections and compact aliases alike, while a v1 row supplies every
// field of a section it carries, so an omitted field there executes its zero or engine default.
// error_handling.continue_on_error is the exception: an error_handling section that omits it states
// nothing (continue_on_error_policy.go), so the policy resolves it (formatContinueOnError).
// A listed empty value is a clear the backend applies (applyConfigOverrideField), not a fall-through.
function previewRuntimeValue(path: string, group: PreviewGroup, test: TestSummary | undefined): { value: unknown; origin: string } | null {
  const { index, value } = resolveRuntimeRowsValue(path, [group?.runtime_settings, test?.runtime_settings])
  if (index < 0) return null
  return { value, origin: previewLayerOrigin(index, group) }
}

/** The layer's name as the shared runtime view below the cards gives it ("group override", "run default"). */
function previewLayerOrigin(index: number, group: PreviewGroup): string {
  const label = index === 0 && group ? RUNTIME_VALUE_PROVENANCE_LABELS.group_override : RUN_DEFAULT_LABEL
  return ` (${label.toLowerCase()})`
}

/** A listed path as the shared view shows it: a cleared value reads as the engine default. */
function formatPreviewRuntimeSetting(path: string, group: PreviewGroup, test: TestSummary | undefined): string | null {
  const resolved = previewRuntimeValue(path, group, test)
  return resolved ? `${formatEffectiveRuntimeValue(path, resolved.value)}${resolved.origin}` : null
}

type TimingSection = 'pacing' | 'think_time'

/**
 * A pacing or think_time section resolved the same way: each row contributes only the paths it
 * lists, laid over the script's section when the snapshot carries it, and a row listing the whole
 * section (a v1 row, or a partial row listing it) replaces what is below. The origin is the
 * highest row that lists anything inside the section.
 */
function previewRuntimeSection<K extends TimingSection>(
  section: K,
  group: PreviewGroup,
  test: TestSummary | undefined,
  scriptDetail?: ScenarioScriptDetail,
): { value: RuntimeSettingsOverride[K] | undefined; origin: string; whole: boolean; scriptKnown: boolean } | null {
  const layers = [group?.runtime_settings, test?.runtime_settings]
  const source = runtimeSectionSource(section, layers)
  if (!source) return null
  const base = scriptDetail?.script?.config?.[section] as RuntimeSettingsOverride[K] | undefined
  const value = effectiveRuntimeSection<RuntimeSettingsOverride[K]>(section, layers, source.whole ? undefined : base) ?? undefined
  return { value, origin: previewLayerOrigin(source.layer, group), whole: source.whole, scriptKnown: Boolean(scriptDetail) }
}

/**
 * Think time as it executes. A partial row laid over a script the page has not read leaves
 * the leaves it does not list unknown, so only a value the listed leaves decide is printed:
 * ignore, recorded, or a type with its mean. Otherwise null (the caller says "with overridden fields").
 */
function formatPreviewThinkTime(thinkTime?: RuntimeSettingsOverride['think_time'] | null, complete = true): string | null {
  if (!thinkTime) return null
  if (thinkTime.ignore) return 'Disabled'
  if (thinkTime.type === 'recorded') return 'Replay recorded think time'
  if (!complete && (!thinkTime.type || thinkTime.mean_ms === undefined || thinkTime.ignore === undefined)) return null
  return formatThinkTimeMean(thinkTime.type, thinkTime.mean_ms)
}

/** Whether a resolved timing section is the complete value: a whole section, or leaves laid over the known script. */
function timingSectionComplete(resolved: { whole: boolean; scriptKnown: boolean }): boolean {
  return resolved.whole || resolved.scriptKnown
}

/** A partial row over a script section the snapshot does not expose has no complete value. */
const PARTIAL_TIMING_LABEL: Record<TimingSection, string> = {
  pacing: 'Script pacing with overridden fields',
  think_time: 'Script think time with overridden fields',
}

/** A whole section that names no type (an empty v1 section) leaves the script's timing. */
const UNTYPED_TIMING_LABEL: Record<TimingSection, string> = {
  pacing: 'Script timing',
  think_time: 'Script think time',
}

function timingFallbackLabel(section: TimingSection, whole: boolean): string {
  return whole ? UNTYPED_TIMING_LABEL[section] : PARTIAL_TIMING_LABEL[section]
}

function formatPreviewTiming(section: TimingSection, group: PreviewGroup, test: TestSummary | undefined, scriptDetail?: ScenarioScriptDetail): string | null {
  const resolved = previewRuntimeSection(section, group, test, scriptDetail)
  if (!resolved) return null
  const text = section === 'pacing'
    ? formatPacingTiming(resolved.value as RuntimeSettingsOverride['pacing'])
    : formatPreviewThinkTime(resolved.value as RuntimeSettingsOverride['think_time'], timingSectionComplete(resolved))
  return `${text || timingFallbackLabel(section, resolved.whole)}${resolved.origin}`
}

function formatOverridePacing(test: TestSummary): string {
  const resolved = previewRuntimeSection('pacing', undefined, test)
  if (!resolved) return 'Script-level value not exposed'
  return formatPacingTiming(resolved.value) || timingFallbackLabel('pacing', resolved.whole)
}

function formatOverrideThinkTime(test: TestSummary): string {
  const resolved = previewRuntimeSection('think_time', undefined, test)
  if (!resolved) return 'Script-level value not exposed'
  return formatPreviewThinkTime(resolved.value, resolved.whole) || timingFallbackLabel('think_time', resolved.whole)
}

function formatEffectivePacing(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  return formatPreviewTiming('pacing', group, test, scriptDetail) ?? formatPacingLabel(scriptDetail)
}

function formatEffectiveThinkTime(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  return formatPreviewTiming('think_time', group, test, scriptDetail) ?? formatThinkTimeLabel(scriptDetail)
}

/**
 * The scenario's continue-on-error policy (scenarioContinueOnErrorPolicy): the run row's value
 * only when it states a boolean. An omitted flag, even inside a v1 error_handling section, states
 * nothing, so the policy is enabled by default; a group or the script may still set its own.
 */
function formatContinueOnError(test: TestSummary): string {
  const resolved = previewRuntimeValue('error_handling.continue_on_error', undefined, test)
  if (resolved && typeof resolved.value === 'boolean') return resolved.value ? 'Enabled' : 'Disabled'
  return `Enabled (${CONTINUE_ON_ERROR_POLICY_LABEL.toLowerCase()})`
}

function formatRunSnapshotOnError(test: TestSummary): string {
  const resolved = previewRuntimeValue('error_handling.snapshot_on_error', undefined, test)
  if (!resolved) return 'Script-level value not exposed'
  return resolved.value ? 'Enabled' : 'Disabled'
}

function formatRunRuntimeValue(test: TestSummary, path: string): string {
  const resolved = previewRuntimeValue(path, undefined, test)
  return resolved ? formatEffectiveRuntimeValue(path, resolved.value) : 'Script-level value not exposed'
}

// The group source the shared runtime view resolves; the Iterations card reads the same one.
function previewRuntimeGroupSource(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): EffectiveRuntimeGroupSource {
  const [source] = effectiveRuntimeGroupSources([group])
  return { ...source, protocol: scriptDetail?.protocol || group.protocol, scriptConfig: scriptDetail?.script?.config as ScriptConfig | undefined, scheduleTerminationMode: test.termination_mode }
}

function formatEffectiveIterations(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  const entry = effectiveRuntimeEntry(previewRuntimeGroupSource(group, scriptDetail, test), test.runtime_settings, 'run_logic.iterations')
  // A script cap of 0 (from the script itself, not a kept effective count) means no cap.
  const uncappedScript = entry?.provenance === 'script' && group.iterations === undefined && !scriptDetail?.script?.config?.run_logic?.iterations
  if (entry && !uncappedScript) return formatEffectiveRuntimeEntryInline(entry, RUN_DEFAULT_LABEL)
  return scriptDetail ? 'Duration driven' : 'Not recorded for this run'
}

function formatEffectiveAutoTransactions(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  const layered = formatPreviewRuntimeSetting('run_logic.auto_transactions', group, test)
  if (layered) return layered
  if (!scriptDetail) return 'Not recorded for this run'
  return formatEffectiveRuntimeValue('run_logic.auto_transactions', scriptDetail.script?.config?.run_logic?.auto_transactions || 'none')
}

function formatEffectiveLogLevel(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  const layered = formatPreviewRuntimeSetting('log.level', group, test)
  if (layered) return layered
  if (!scriptDetail) return 'Not recorded for this run'
  return formatEffectiveRuntimeValue('log.level', scriptDetail.script?.config?.log?.level || 'standard')
}

function formatSnapshotOnError(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  const resolved = previewRuntimeValue('error_handling.snapshot_on_error', group, test)
  if (resolved) return `${resolved.value ? 'Enabled' : 'Disabled'}${resolved.origin}`
  if (!scriptDetail) return 'Not recorded for this run'
  return scriptDetail.script?.config?.error_handling?.snapshot_on_error ? 'Enabled' : 'Disabled'
}

function formatEffectiveHTTPRuntime(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  const versionLayer = previewRuntimeValue('http.version', group, test)
  const maxConnsLayer = previewRuntimeValue('http.max_conns_per_host', group, test)
  if (!scriptDetail && !versionLayer && !maxConnsLayer) return 'Not recorded for this run'
  const protocol = scriptDetail?.protocol || group.protocol
  // A layer that covers a path decides it, even with no value (a v1 http section omitting it, or a
  // listed clear): the engine default then applies, not the script's. A part no layer covers is the
  // script's, and without the script it is not printed as a value.
  const versionText = versionLayer
    ? formatScriptHTTPVersion(protocol, versionLayer.value as NonNullable<RuntimeSettingsOverride['http']>['version'])
    : scriptDetail ? formatScriptHTTPVersion(protocol, scriptDetail.script?.config?.http?.version) : 'Script HTTP version'
  const maxConns = maxConnsLayer
    ? maxConnsLayer.value as number | undefined
    : scriptDetail?.script?.config?.http?.max_conns_per_host
  const connsText = maxConnsLayer || scriptDetail ? `${maxConns || 100} conns/host` : 'script conns/host'
  // Name the layer that decides each part, once when both come from the same layer; a part the
  // script decides names none, as the other cards do.
  const versionOrigin = versionLayer?.origin ?? ''
  const connsOrigin = maxConnsLayer?.origin ?? ''
  if (versionOrigin === connsOrigin) return `${versionText} · ${connsText}${connsOrigin}`
  return `${versionText}${versionOrigin} · ${connsText}${connsOrigin}`
}

// A group or scenario base_url override wins over the script's own (the API masks any credentials in it).
function formatEffectiveBaseURL(group: TestSummary['groups'][number], scriptDetail: ScenarioScriptDetail | undefined, test: TestSummary): string {
  const layered = formatPreviewRuntimeSetting('base_url', group, test)
  if (layered) return layered
  if (!scriptDetail) return 'Not recorded for this run'
  return scriptDetail.script?.config?.base_url || 'Not configured'
}

const PACING_VALUE_KEYS: Readonly<Record<string, readonly string[]>> = {
  fixed_delay: ['delay_ms'],
  fixed_interval: ['interval_ms'],
  random_delay: ['min_delay_ms', 'max_delay_ms'],
  random_interval: ['min_interval_ms', 'max_interval_ms'],
  tps: ['tps'],
}

/**
 * The runtime paths a group's detail cards already show, so the effective settings list
 * below them leaves those entries out and each setting reads once. A timing card covers
 * its section's type and the values it prints; when it can only say "with overridden
 * fields", the list keeps the leaves that say which.
 */
function previewCardPaths(group: TestSummary['groups'][number], detail: ScenarioScriptDetail | undefined, test: TestSummary): string[] {
  const paths = ['base_url', 'run_logic.iterations', 'run_logic.auto_transactions', 'log.level', 'error_handling.snapshot_on_error', 'http.version', 'http.max_conns_per_host']
  const thinkTime = previewRuntimeSection('think_time', group, test, detail)
  if (thinkTime ? formatPreviewThinkTime(thinkTime.value, timingSectionComplete(thinkTime)) : detail) {
    paths.push('think_time.type', 'think_time.mean_ms', 'think_time.ignore')
  }
  const pacing = previewRuntimeSection('pacing', group, test, detail)
  if (pacing ? formatPacingTiming(pacing.value) : detail) {
    const type = pacing?.value?.type
    paths.push('pacing.type', ...(type ? PACING_VALUE_KEYS[type] ?? [] : []).map(key => `pacing.${key}`))
  }
  return paths
}

/**
 * Where a group's script values come from. The controller starts a queued run from the copy it
 * compiled at queue time, so later library edits are not part of the run.
 */
function scriptSettingsSourceNote(detail: ScenarioScriptDetail | undefined): string {
  if (detail?.source === 'run_snapshot') {
    return 'Script values come from the copy compiled when this run was queued, which is what the run executes. Step counts come from the current library script.'
  }
  if (detail) {
    return 'Script values come from the current library script. The run executes the copy compiled when it was queued, so later library edits are not part of it.'
  }
  return 'Script values are not available; only the run’s override values are shown.'
}

function formatGoalNumber(value: number, suffix = ''): string {
  return `${Number.isInteger(value) ? value.toString() : value.toFixed(1)}${suffix}`
}

export default function TestExecutionScenarioPreview({
  test,
  startCapacityConflict,
  startShakeoutConflict,
  startFeedback,
  onDismissStartConflict,
  onConfirmStartAnyway,
  onContinueAfterShakeoutFailure,
  onCancelShakeoutRun,
  queuedScenarioPreview,
  queuedScenarioRows,
  snapshotSource,
  snapshotLoading,
  snapshotError,
  expandedScenarioScript,
  onExpandedScenarioScriptChange,
  onEditScript,
  groupColors,
}: Props) {
  if (test.status !== 'QUEUED' && test.status !== 'PENDING' && test.status !== 'RESERVED' && test.status !== 'SHAKEOUT' && test.status !== 'SHAKEOUT_REVIEW') {
    return null
  }
  const browserRuntimeSummary = formatBrowserRuntimeSummary(runtimeBrowserSettings(test.runtime_settings))
  const snapshotSummary = scenarioSnapshotSummary(snapshotSource, snapshotLoading)
  const shakeoutReviewRequired = test.status === 'SHAKEOUT_REVIEW' || Boolean(startShakeoutConflict)
  const shakeoutEvidence = startShakeoutConflict?.results?.filter(result => result.status === 'failed') || []

  return (
    <>
      {test.status === 'SHAKEOUT' && (
        <div className="scenario-alert-banner scenario-alert-info" role="status">
          <div>
            <h3 className="scenario-alert-title">Running script shakeout</h3>
            <p className="scenario-alert-message">APEX Load is executing a one-pass canary for each script group before the full load starts.</p>
          </div>
        </div>
      )}

      {shakeoutReviewRequired && (
        <div className="scenario-alert-banner scenario-alert-warning" role="alert">
          <div>
            <h3 className="scenario-alert-title">Script shakeout needs review</h3>
            <p className="scenario-alert-message">{startShakeoutConflict?.summary || test.error || 'Script shakeout returned errors; the full load test has not started.'}</p>
            {shakeoutEvidence.length > 0 ? (
              <div className="scenario-alert-evidence">
                {shakeoutEvidence.map(result => (
                  <div key={`${result.group_name}-${result.script_id || result.script_name || result.error}`}>
                    <strong>{result.group_name}{result.script_name ? ` · ${result.script_name}` : ''}</strong>
                    <span>{result.error || 'Shakeout failed without an error message.'}</span>
                  </div>
                ))}
              </div>
            ) : test.error ? (
              <pre className="scenario-alert-evidence-text">{test.error}</pre>
            ) : null}
            {startFeedback && <p className="scenario-alert-message secondary">{startFeedback}</p>}
          </div>
          <div className="scenario-alert-actions">
            <button className="btn btn-secondary" onClick={onCancelShakeoutRun}>
              Cancel Run
            </button>
            <button className="btn btn-warning" onClick={onContinueAfterShakeoutFailure}>
              Continue Full Load
            </button>
          </div>
        </div>
      )}

      {test.status === 'PENDING' && (
        <div className="scenario-alert-banner scenario-alert-info" role="status">
          <div>
            <h3 className="scenario-alert-title">Queued for project capacity</h3>
            <p className="scenario-alert-message">
              {test.queue_position ? `Queue position #${test.queue_position}. ` : ''}
              {test.pending_reason || 'Waiting for an available project slot.'}
            </p>
            {test.pending_since && (
              <p className="scenario-alert-message secondary">Waiting since {formatDateTime(test.pending_since, { seconds: true })}.</p>
            )}
          </div>
        </div>
      )}

      {startCapacityConflict && (
        <div className="scenario-alert-banner scenario-alert-warning" role="alert">
          <div>
            <h3 className="scenario-alert-title">Additional load generators recommended before start</h3>
            <p className="scenario-alert-message">
              This scenario is estimated to need {startCapacityConflict.recommended_generators} load generators, but only {startCapacityConflict.available_generators} are currently available. Bottleneck: {formatCapacityBottleneck(startCapacityConflict)}.
            </p>
            <p className="scenario-alert-message secondary">
              Availability source: {formatAvailabilitySource(startCapacityConflict)}. Snapshot: {formatAvailabilityDetail(startCapacityConflict)}.
            </p>
            {startFeedback && <p className="scenario-alert-message secondary">{startFeedback}</p>}
          </div>
          <div className="scenario-alert-actions">
            <button className="btn btn-secondary" onClick={onDismissStartConflict}>
              Cancel
            </button>
            <button className="btn btn-warning" onClick={onConfirmStartAnyway}>
              Start Anyway
            </button>
          </div>
        </div>
      )}

      {(snapshotSource !== 'immutable_manifest' || snapshotLoading || snapshotError) && (
        <p className={`scenario-script-status ${snapshotError ? 'error' : ''}`} role="status">
          {snapshotSummary}{snapshotError ? ` ${snapshotError}` : ''}
        </p>
      )}

      {queuedScenarioPreview.points.length > 0 && (
        <div className="scenario-preview-card">
          <div className="scenario-preview-header">
            <div>
              <h3 className="scenario-preview-title">Scenario run model</h3>
              <p className="scenario-preview-subtitle">{snapshotSummary}</p>
            </div>
            <div className="scenario-preview-stats">
              <div className="scenario-preview-stat">
                <span className="scenario-preview-stat-label">Peak</span>
                <span className="scenario-preview-stat-value">{queuedScenarioPreview.totalVUsers} VUsers</span>
              </div>
              <div className="scenario-preview-stat">
                <span className="scenario-preview-stat-label">Steady state</span>
                <span className="scenario-preview-stat-value">{formatTimeCompact(queuedScenarioPreview.steadySeconds)}</span>
              </div>
              <div className="scenario-preview-stat">
                <span className="scenario-preview-stat-label">Total timeline</span>
                <span className="scenario-preview-stat-value">{formatTimeCompact(queuedScenarioPreview.totalSeconds)}</span>
              </div>
              <div className="scenario-preview-stat">
                <span className="scenario-preview-stat-label">Baseline</span>
                <span className="scenario-preview-stat-value">{test.resource_baseline ? '5m pre/post' : 'Disabled'}</span>
              </div>
              <div className="scenario-preview-stat">
                <span className="scenario-preview-stat-label">Start delay</span>
                <span className="scenario-preview-stat-value">{test.start_delay || 'Disabled'}</span>
              </div>
            </div>
          </div>

          {test.capacity_advisory && (
            <div className={`capacity-advisory-card ${test.capacity_advisory.requires_override ? 'warning' : 'ready'}`}>
              <div className="capacity-advisory-header">
                <div>
                  <h3 className="capacity-advisory-title">Load Generator Advisory</h3>
                  <p className="capacity-advisory-subtitle">
                    Estimated from script complexity, generator baseline resources, {formatCapacityValue(test.capacity_advisory.headroom_pct)}% reserved headroom, and {formatAvailabilitySource(test.capacity_advisory).toLowerCase()}.
                  </p>
                </div>
                <span className={`capacity-advisory-badge ${test.capacity_advisory.requires_override ? 'warning' : 'ready'}`}>
                  {test.capacity_advisory.requires_override ? 'Capacity Shortfall' : 'Capacity Ready'}
                </span>
              </div>

              <div className="capacity-advisory-grid">
                <div className="capacity-advisory-metric">
                  <span className="capacity-advisory-label">Recommended</span>
                  <span className="capacity-advisory-value">{formatCapacityValue(test.capacity_advisory.recommended_generators)}</span>
                  <span className="capacity-advisory-detail">load generators</span>
                </div>
                <div className="capacity-advisory-metric">
                  <span className="capacity-advisory-label">Available</span>
                  <span className="capacity-advisory-value">{formatCapacityValue(test.capacity_advisory.available_generators)}</span>
                  <span className="capacity-advisory-detail">{formatAvailabilityDetail(test.capacity_advisory)}</span>
                </div>
                <div className="capacity-advisory-metric">
                  <span className="capacity-advisory-label">Bottleneck</span>
                  <span className="capacity-advisory-value text">{formatCapacityBottleneck(test.capacity_advisory)}</span>
                  <span className="capacity-advisory-detail">primary sizing driver</span>
                </div>
                <div className="capacity-advisory-metric">
                  <span className="capacity-advisory-label">Usable Per Generator</span>
                  <span className="capacity-advisory-value text">{formatCapacityValue(test.capacity_advisory.usable_per_generator.cpu_cores, 1)} CPU / {formatCapacityValue(test.capacity_advisory.usable_per_generator.memory_mb)} MB</span>
                  <span className="capacity-advisory-detail">after reserved headroom</span>
                </div>
              </div>

              <div className="capacity-advisory-grid compact">
                <div className="capacity-advisory-metric compact">
                  <span className="capacity-advisory-label">Total CPU</span>
                  <span className="capacity-advisory-value">{formatCapacityValue(test.capacity_advisory.estimated_total.cpu_cores, 2)}</span>
                </div>
                <div className="capacity-advisory-metric compact">
                  <span className="capacity-advisory-label">Total Memory</span>
                  <span className="capacity-advisory-value">{formatCapacityValue(test.capacity_advisory.estimated_total.memory_mb)}</span>
                </div>
                <div className="capacity-advisory-metric compact">
                  <span className="capacity-advisory-label">Total Network</span>
                  <span className="capacity-advisory-value">{formatCapacityValue(test.capacity_advisory.estimated_total.network_mbps)}</span>
                </div>
                <div className="capacity-advisory-metric compact">
                  <span className="capacity-advisory-label">Availability Source</span>
                  <span className="capacity-advisory-value text">{formatAvailabilitySource(test.capacity_advisory)}</span>
                </div>
                <div className="capacity-advisory-metric compact">
                  <span className="capacity-advisory-label">Complexity</span>
                  <span className="capacity-advisory-value">{formatCapacityValue(test.capacity_advisory.complexity_score, 2)}</span>
                </div>
              </div>

              {test.capacity_advisory.warnings && test.capacity_advisory.warnings.length > 0 && (
                <div className="capacity-advisory-warnings">
                  {test.capacity_advisory.warnings.map((warning) => (
                    <p key={warning}>{warning}</p>
                  ))}
                </div>
              )}
            </div>
          )}

          <div className="scenario-preview-chart">
            <LoadPlanChart
              label="Queued scenario load"
              points={queuedScenarioPreview.points}
              totalSeconds={queuedScenarioPreview.totalSeconds}
              groups={test.groups.map((group, index) => ({ key: `group${index}`, label: group.name, color: groupColors[index % groupColors.length] }))}
              phases={queuedScenarioPreview}
              height={260}
            />
            <div className="scenario-preview-caption">
              Ramp-up and ramp-down are derived from each group's saved configuration. The blue span marks steady-state load, and the amber spans mark the zero-load start delay and optional resource baseline windows.
            </div>
          </div>

          <div className="scenario-settings-grid">
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Duration</span>
              <span className="scenario-setting-value">{test.duration}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Start delay</span>
              <span className="scenario-setting-value">{test.start_delay || 'Disabled'}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Iterations</span>
              <span className="scenario-setting-value">{formatRunRuntimeValue(test, 'run_logic.iterations')}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Log level</span>
              <span className="scenario-setting-value">{formatRunRuntimeValue(test, 'log.level')}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Auto transactions</span>
              <span className="scenario-setting-value">{formatRunRuntimeValue(test, 'run_logic.auto_transactions')}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Pacing</span>
              <span className="scenario-setting-value">{formatOverridePacing(test)}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Think time</span>
              <span className="scenario-setting-value">{formatOverrideThinkTime(test)}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Browser runtime</span>
              <span className="scenario-setting-value">{browserRuntimeSummary || 'Script-level value not exposed'}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Continue on error</span>
              <span className="scenario-setting-value">{formatContinueOnError(test)}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Snapshot on error</span>
              <span className="scenario-setting-value">{formatRunSnapshotOnError(test)}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Script shakeout</span>
              <span className="scenario-setting-value">{test.script_shakeout ? 'Enabled' : 'Disabled'}</span>
            </div>
            <div className="scenario-setting-card">
              <span className="scenario-setting-label">Resource baseline</span>
              <span className="scenario-setting-value">{test.resource_baseline ? '5m before and after' : 'Disabled'}</span>
            </div>
            {test.scenario_mode === 'goal_oriented' && test.goal_config?.target_average_tps !== undefined && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Target Avg TPS</span>
                <span className="scenario-setting-value">{formatGoalNumber(test.goal_config.target_average_tps)}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && test.goal_config?.p95_latency_ms !== undefined && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">P95 Latency Ceiling</span>
                <span className="scenario-setting-value">{formatGoalNumber(test.goal_config.p95_latency_ms, ' ms')}</span>
              </div>
            )}
            {test.goal_config?.transaction_response_time_sla_ms !== undefined && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Transaction SLA default</span>
                <span className="scenario-setting-value">{formatGoalNumber(test.goal_config.transaction_response_time_sla_ms, ' ms')} · 95% required</span>
              </div>
            )}
            {test.groups.some(group => group.transaction_response_time_sla_ms !== undefined) && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Transaction SLA overrides</span>
                <span className="scenario-setting-value">{test.groups.filter(group => group.transaction_response_time_sla_ms !== undefined).map(group => `${group.name}: ${formatGoalNumber(group.transaction_response_time_sla_ms!, ' ms')}`).join(' · ')}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && test.goal_config?.max_error_pct !== undefined && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Max Error %</span>
                <span className="scenario-setting-value">{formatGoalNumber(test.goal_config.max_error_pct, '%')}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && test.goal_config?.max_error_count !== undefined && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Max Error Count</span>
                <span className="scenario-setting-value">{formatGoalNumber(test.goal_config.max_error_count)}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && (test.goal_config?.min_vusers !== undefined || test.goal_config?.max_vusers !== undefined) && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">VUser Guardrails</span>
                <span className="scenario-setting-value">{test.goal_config?.min_vusers ?? 0} - {test.goal_config?.max_vusers ?? 'unbounded'}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && (test.goal_config?.sla_breach_window || test.goal_config?.stop_on_sla_breach) && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">SLA Breach Window</span>
                <span className="scenario-setting-value">{test.goal_config?.sla_breach_window || '30s'}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Stop On SLA Breach</span>
                <span className="scenario-setting-value">{test.goal_config?.stop_on_sla_breach ? 'Enabled' : 'Disabled'}</span>
              </div>
            )}
            {test.scenario_mode === 'goal_oriented' && (
              <div className="scenario-setting-card">
                <span className="scenario-setting-label">Stop On Max Errors</span>
                <span className="scenario-setting-value">{test.goal_config?.stop_on_max_errors ? 'Enabled' : 'Disabled'}</span>
              </div>
            )}
          </div>

          <div className="scenario-script-section">
            <div className="scenario-script-section-header">
              <div>
                <h4 className="scenario-script-section-title">Scenario scripts</h4>
                <p className="scenario-script-section-subtitle">Group and runtime override values are the ones recorded when this run was queued. Full script bodies are not included; open the current library script only as a separate reference.</p>
              </div>
            </div>

            {snapshotLoading && <p className="scenario-script-status">Loading run configuration provenance…</p>}
            {snapshotError && <p className="scenario-script-status error">The configuration recorded when this run was queued is unavailable: {snapshotError}</p>}

            <div className="scenario-script-rows">
              {queuedScenarioRows.map(({ group, detail, actionCount, initCount, teardownCount, dataSourceCount }, index) => {
                const isExpanded = expandedScenarioScript === group.name
                const toggleExpanded = () => onExpandedScenarioScriptChange(isExpanded ? null : group.name)
                return (
                  <div key={`${group.name}-${group.script_id}`} className={`scenario-script-row ${isExpanded ? 'expanded' : ''}`}>
                    <div
                      className="scenario-script-summary"
                      role="button"
                      tabIndex={0}
                      onClick={toggleExpanded}
                      onKeyDown={(event) => {
                        if (event.key === 'Enter' || event.key === ' ') {
                          event.preventDefault()
                          toggleExpanded()
                        }
                      }}
                    >
                      <span className="scenario-script-color" style={{ background: groupColors[index % groupColors.length] }}></span>
                      <span className="scenario-script-cell scenario-script-name-cell">
                        <span className="scenario-script-primary">{group.name}</span>
                        <span className="scenario-script-secondary">{group.script_name}</span>
                      </span>
                      <span className="scenario-script-cell">{group.protocol.toUpperCase()}</span>
                      <span className="scenario-script-cell">{group.vusers} VUsers</span>
                      <span className="scenario-script-cell">{group.ramp_up || 'No ramp-up'}</span>
                      <span className="scenario-script-cell">{group.ramp_down || 'No ramp-down'}</span>
                      <span className="scenario-script-cell">{formatGroupInitialization(group.initialization) ?? 'At runtime'}</span>
                      <span className="scenario-script-actions">
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost scenario-script-edit-btn"
                          onClick={(event) => {
                            event.stopPropagation()
                            onEditScript(group.script_id)
                          }}
                        >
                          Open Current Library Script
                        </button>
                        <span className="scenario-script-toggle">{isExpanded ? 'Hide' : 'Inspect'}</span>
                      </span>
                    </div>

                    {isExpanded && (
                      <div className="scenario-script-detail-panel">
                        <p className="scenario-script-status" data-testid="scenario-script-settings-source">{scriptSettingsSourceNote(detail)}</p>
                        <div className="scenario-script-detail-grid">
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Base URL</span>
                            <span className="scenario-script-detail-value">{formatEffectiveBaseURL(group, detail, test)}</span>
                          </div>
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Think time</span>
                            <span className="scenario-script-detail-value">{formatEffectiveThinkTime(group, detail, test)}</span>
                          </div>
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Pacing</span>
                            <span className="scenario-script-detail-value">{formatEffectivePacing(group, detail, test)}</span>
                          </div>
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Iterations</span>
                            <span className="scenario-script-detail-value">{formatEffectiveIterations(group, detail, test)}</span>
                          </div>
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Auto transactions</span>
                            <span className="scenario-script-detail-value">{formatEffectiveAutoTransactions(group, detail, test)}</span>
                          </div>
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Log level</span>
                            <span className="scenario-script-detail-value">{formatEffectiveLogLevel(group, detail, test)}</span>
                          </div>
                          <div className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">Snapshot on error</span>
                            <span className="scenario-script-detail-value">{formatSnapshotOnError(group, detail, test)}</span>
                          </div>
                          {/* HTTP version and connections per host are HTTP replay settings: a browser
                              group takes its transport from its browser settings, other protocols read neither. */}
                          {isHTTPFamilyProtocol(detail?.protocol || group.protocol || 'http') && (
                            <div className="scenario-script-detail-card">
                              <span className="scenario-script-detail-label">HTTP runtime</span>
                              <span className="scenario-script-detail-value">{formatEffectiveHTTPRuntime(group, detail, test)}</span>
                            </div>
                          )}
                        </div>

                        <EffectiveRuntimeSettingsView
                          groups={[previewRuntimeGroupSource(group, detail, test)]}
                          scenarioRow={test.runtime_settings}
                          scenarioRowLabel={RUN_DEFAULT_LABEL}
                          showGroupNames={false}
                          omitPaths={previewCardPaths(group, detail, test)}
                        />

                        <div className="scenario-script-asset-grid">
                          <div className="scenario-script-asset-card">
                            <span className="scenario-script-detail-label">Actions</span>
                            <span className="scenario-script-detail-value">{actionCount ?? 'Not exposed'}</span>
                          </div>
                          <div className="scenario-script-asset-card">
                            <span className="scenario-script-detail-label">Init</span>
                            <span className="scenario-script-detail-value">{initCount ?? 'Not exposed'}</span>
                          </div>
                          <div className="scenario-script-asset-card">
                            <span className="scenario-script-detail-label">Teardown</span>
                            <span className="scenario-script-detail-value">{teardownCount ?? 'Not exposed'}</span>
                          </div>
                          <div className="scenario-script-asset-card">
                            <span className="scenario-script-detail-label">Data sources</span>
                            <span className="scenario-script-detail-value">{dataSourceCount ?? 'Not exposed'}</span>
                          </div>
                        </div>
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          </div>
        </div>
      )}
    </>
  )
}
