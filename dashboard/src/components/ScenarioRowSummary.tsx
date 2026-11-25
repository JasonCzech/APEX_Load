import type { ReactNode } from 'react'
import type { StoredScenario } from '../types'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { runtimeBrowserSettings } from './runtimeSettingsModel'
import { ObjectInfoBadge } from './LibraryRowBadges'
import { dataPoolList, hostTargets, peakVUsers, resultCount, scenarioScripts } from './scenarioRowModels'
import BadgeIcon from './ux/BadgeIcon'

/**
 * A scenario row's identity line: an info badge (reference key, history, host
 * placement, browser settings, data pools) plus short tokens for what changes
 * how it runs. compact omits metadata already shown in the Details rail.
 */
export function ScenarioNameMeta({ scenario, duplicateName = false, compact = false, children }: { scenario: StoredScenario; duplicateName?: boolean; compact?: boolean; children?: ReactNode }) {
  const repairIssues = scenario.runtime_settings_issues ?? []
  if (compact) {
    if (!scenario.archived_at && repairIssues.length === 0) return null
    return <>
      {scenario.archived_at && <span className="script-health-token">Archived</span>}
      {repairIssues.length > 0 && <span className="script-health-token warning" data-testid="scenario-runtime-settings-issues" title={`${repairIssues.join('\n')}\nOpen the scenario and choose Discard stored runtime settings for each row (or set new runtime settings for it), then save. A save that leaves a row untouched keeps it as stored.`}>Runtime settings need repair</span>}
    </>
  }
  const hosts = hostTargets(scenario)
  const browser = formatBrowserRuntimeSummary(runtimeBrowserSettings(scenario.runtime_settings))
  const pools = dataPoolList(scenario)
  return <div className="script-table-meta">
    <ObjectInfoBadge name={scenario.name} refKey={scenario.ref_key} createdAt={scenario.created_at} activity={scenario.activity}>
      {hosts && <div><dt>Hosts</dt><dd>{hosts}</dd></div>}
      {browser && <div><dt>Browser</dt><dd>{browser}</dd></div>}
      <div><dt>Data pools</dt><dd>{pools || 'None'}</dd></div>
      {children}
    </ObjectInfoBadge>
    {scenario.archived_at && <span className="script-health-token">Archived</span>}
    {/* Two rows with one name: say so, and show the reference that tells them apart. */}
    {duplicateName && <span className="script-health-token warning" title="Another scenario in this project has the same name.">Duplicate name</span>}
    {duplicateName && scenario.ref_key && <span className="script-health-token script-version-token" title="Reference">{scenario.ref_key}</span>}
    {hosts && <span className="script-health-token" title={`Specific hosts: ${hosts}`}>Specific Hosts</span>}
    {browser && <span className="script-health-token" title={`Browser: ${browser}`}>Browser</span>}
    {/* Rows a newer build wrote, or that cannot be decoded: runs are refused until the runtime settings are saved again. */}
    {repairIssues.length > 0 && <span className="script-health-token warning" data-testid="scenario-runtime-settings-issues" title={`${repairIssues.join('\n')}\nOpen the scenario and choose Discard stored runtime settings for each row (or set new runtime settings for it), then save. A save that leaves a row untouched keeps it as stored.`}>Runtime settings need repair</span>}
  </div>
}

/**
 * The workload at a glance: scripts and duration, peak VUsers and model, plus badges for data pools and scripts that need review.
 * shapeName is the load model's name, or its ID when the catalog has no name for it.
 */
export function ScenarioWorkloadSummary({ scenario, shapeName, scriptsNeedReview }: { scenario: StoredScenario; shapeName?: string; scriptsNeedReview: boolean }) {
  const poolCount = scenario.data_pools?.length || 0
  return <div className="scenario-table-workload">
    <strong>{scenarioScripts(scenario)} · {scenario.duration}</strong>
    {/* The load model by its name; an ID shows only if the catalog has none for it. */}
    <span title="Sum of each group's peak VUsers">{peakVUsers(scenario)} VUsers · {shapeName || 'Custom model'}</span>
    {(poolCount > 0 || scriptsNeedReview) && <span className="script-health-badges">
      {poolCount > 0 && <span className="script-health-token" title={`Data pools: ${dataPoolList(scenario)}`}>{poolCount} data {poolCount === 1 ? 'pool' : 'pools'}</span>}
      {scriptsNeedReview && <span className="script-health-token script-health-badge static danger" title="A script in this scenario has authoring blockers. Resolve them in script review before creating a run."><BadgeIcon kind="ban" />Script review required</span>}
    </span>}
  </div>
}

/** Results and the releases they ran under; the count alone says when there are none. */
export function ScenarioUsageSummary({ scenario }: { scenario: StoredScenario }) {
  const releases = Array.from(new Set((scenario.associated_releases || []).map(release => release.name))).join(', ')
  return <div className="script-table-usage">
    <strong>{resultCount(scenario)}</strong>
    {releases && <span>{releases}</span>}
  </div>
}
