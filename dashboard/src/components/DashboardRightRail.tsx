import type { MouseEvent } from 'react'
import type { Release, TestSummary } from '../types'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { MISSING_VALUE } from './runReport/reportPresentation'
import WorkspaceCompanionRail, { type WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export type DashboardSnapshotAudience = 'admin' | 'user'

export interface HealthData {
  status: string
  version: string
  ws_clients: number
  test_count: number
  capacity_availability?: {
    effective_available_generators?: number
    configured_available_generators?: number
    source?: string
    warnings?: string[] | null
  }
}

export interface ReleaseTrendStats {
  slaBreaches: number
  avgCompleteness: number
  peakVUsers: number
  maxCPU: number
  maxMemoryMB: number
  telemetryBreached: number
  invalidRuns: number
  suspectRuns: number
}

interface SnapshotStatProps {
  label: string
  value: string | number
  tone?: 'neutral' | 'accent' | 'success' | 'warning' | 'danger'
  helpTopic?: string
  featured?: boolean
  fullWidth?: boolean
  onClick?: () => void
}

export interface DashboardRightRailProps {
  open: boolean
  activeTab?: 'details' | 'help'
  onSelectTab?: (tab: 'details' | 'help') => void
  onToggleOpen: () => void
  helpFocusTrigger: number
  defaultHelpTopic: WorkspaceHelpTopic
  activeHelpTopic?: WorkspaceHelpTopic | null
  onClearHelpTopic?: () => void
  currentHash: string
  audience: DashboardSnapshotAudience
  activeRelease: Release | null | undefined
  releaseOptions: Release[]
  releaseStats: {
    completed: number
    failed: number
    aborted: number
    archived: number
    totalTx: number
  }
  dashboardStats: {
    completed: number
    aborted: number
    active: number
    activeThroughput: string | undefined
    avgError: number | undefined
  }
  latestReleaseRun: TestSummary | undefined
  releaseTrendStats: ReleaseTrendStats
  health: HealthData | null
  statusLabel: string
  healthUpdatedAt: number | null
  statusColor: string
  activeTests: TestSummary[]
  pendingTests: TestSummary[]
  testDataReady: boolean
  onReleaseChange: (release: Release) => void
  onLatestResult: () => void
  onPrimaryActiveRun: () => void
  onPendingRun: (id?: string) => void
  onResults: () => void
  onMonitoring: () => void
  onNewTest: () => void
}

function primaryLinkClick(callback: (() => void) | undefined) {
  return (event: MouseEvent<HTMLAnchorElement>) => {
    if (!callback || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
    event.preventDefault()
    callback()
  }
}

function scopedDashboardHref(target: string, currentHash: string): string {
  return preserveWorkspaceScopeHref(target, currentHash)
}

function formatNumber(value: number, digits = 0) {
  return Number.isFinite(value) ? value.toFixed(digits) : digits > 0 ? '0.0' : '0'
}

function formatOptionalPercent(value?: number, digits = 2) {
  return typeof value === 'number' && Number.isFinite(value) ? `${value.toFixed(digits)}%` : '—'
}

function SnapshotStat({ label, value, tone = 'neutral', helpTopic, featured = false, fullWidth = false, onClick }: SnapshotStatProps) {
  const className = `dash-snapshot-stat tone-${tone}${featured ? ' is-featured' : ''}${fullWidth || featured ? ' is-full' : ''}${onClick ? ' is-actionable' : ''}`
  const content = (
    <>
      <span
        className="dash-snapshot-stat-value"
        title={typeof value === 'string' || typeof value === 'number' ? String(value) : undefined}
      >
        {value}
      </span>
      <span className="dash-snapshot-stat-label">{label}</span>
    </>
  )

  if (onClick) {
    return (
      <button type="button" className={className} data-help-topic={helpTopic} onClick={onClick}>
        {content}
      </button>
    )
  }

  return <div className={className} data-help-topic={helpTopic}>{content}</div>
}

export default function DashboardRightRail({
  open,
  activeTab,
  onSelectTab,
  onToggleOpen,
  helpFocusTrigger,
  defaultHelpTopic,
  activeHelpTopic,
  onClearHelpTopic,
  currentHash,
  audience,
  activeRelease,
  releaseOptions,
  releaseStats,
  dashboardStats,
  latestReleaseRun,
  releaseTrendStats,
  health,
  statusLabel,
  healthUpdatedAt,
  statusColor,
  activeTests,
  pendingTests,
  testDataReady,
  onReleaseChange,
  onLatestResult,
  onPrimaryActiveRun,
  onPendingRun,
  onResults,
  onMonitoring,
  onNewTest,
}: DashboardRightRailProps) {
  const completedRunCount = releaseStats.completed + releaseStats.failed + releaseStats.aborted
  const archivesReady = `${releaseStats.archived}/${completedRunCount}`
  const generatorCapacity = health?.capacity_availability
  const effectiveGenerators = generatorCapacity?.effective_available_generators
  const configuredGenerators = generatorCapacity?.configured_available_generators ?? effectiveGenerators
  const generatorAvailability = typeof effectiveGenerators === 'number'
    ? `${effectiveGenerators}/${configuredGenerators ?? effectiveGenerators}`
    : '—'
  const releaseName = activeRelease?.name || 'All releases'
  const panelModeLabel = audience === 'admin' ? 'Operations snapshot' : 'Release quality'
  const latestStatus = latestReleaseRun ? `${latestReleaseRun.name} · ${latestReleaseRun.status}` : 'No completed runs'
  const qualityTone = releaseStats.failed > 0 || releaseTrendStats.slaBreaches > 0 ? 'warning' : 'success'
  const activeOrPendingCount = activeTests.length + pendingTests.length

  const snapshotSlot = (
    <div id="dashboard-release-snapshot-panel" className="dash-snapshot-body">
      <div className="settings-companion-card" data-help-topic="snapshot-release-selector">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">{panelModeLabel}</h3>
            <strong>Release snapshot</strong>
          </div>
          <span className="settings-companion-chip">{releaseName}</span>
        </div>

        <label className="dash-snapshot-release-field">
          <span>Active release</span>
          <select
            aria-label="Dashboard release selector"
            value={activeRelease?.id || ''}
            disabled={releaseOptions.length === 0}
            onChange={event => {
              const chosen = releaseOptions.find(item => item.id === event.target.value)
              if (chosen) onReleaseChange(chosen)
            }}
          >
            {releaseOptions.length === 0 && (
              <option value="">No releases</option>
            )}
            {releaseOptions.map(release => (
              <option key={release.id} value={release.id}>
                {release.name}
              </option>
            ))}
          </select>
        </label>
      </div>

      {testDataReady && (
        <div className="settings-companion-card">
          <SnapshotStat
            label="Latest result"
            value={latestReleaseRun ? latestReleaseRun.name : 'No runs'}
            tone="accent"
            featured
            helpTopic="snapshot-latest-result"
            onClick={onLatestResult}
          />
          <div className="dash-snapshot-kpi-grid">
            <SnapshotStat
              label="Failed runs"
              value={releaseStats.failed}
              tone={releaseStats.failed > 0 ? 'danger' : 'success'}
              helpTopic="snapshot-failed-runs"
              onClick={onResults}
            />
            <SnapshotStat
              label="Archives ready"
              value={archivesReady}
              helpTopic="snapshot-archives"
              onClick={onResults}
            />
            <SnapshotStat
              label="Archive records"
              value={releaseStats.totalTx.toLocaleString()}
              helpTopic="snapshot-archives"
              onClick={onResults}
            />
            <SnapshotStat
              label="Current throughput"
              value={dashboardStats.active ? dashboardStats.activeThroughput ?? MISSING_VALUE : 'Idle'}
              helpTopic="snapshot-throughput"
              onClick={onPrimaryActiveRun}
            />
            <SnapshotStat
              label="Live error rate (active runs)"
              value={dashboardStats.active ? formatOptionalPercent(dashboardStats.avgError, 2) : MISSING_VALUE}
              tone={(dashboardStats.avgError ?? 0) > 0 ? 'danger' : 'neutral'}
              helpTopic="snapshot-live-error"
              onClick={onPrimaryActiveRun}
              fullWidth
            />
          </div>
          <div className="dash-snapshot-status-strip" aria-label="Run status summary">
            <SnapshotStat label="Completed" value={dashboardStats.completed} tone="success" onClick={onResults} />
            <SnapshotStat label="Aborted" value={dashboardStats.aborted} tone="warning" onClick={onResults} />
            <SnapshotStat label="Active now" value={dashboardStats.active} tone="accent" onClick={onPrimaryActiveRun} />
          </div>
        </div>
      )}

      {testDataReady && (
        audience === 'admin' ? (
          <div className="settings-companion-card" aria-label="Operations activity">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h4>Operations activity</h4>
              </div>
              <span className="settings-companion-chip">{activeTests.length} live · {pendingTests.length} queued</span>
            </div>
            <p className="settings-help-copy">
              System-wide health · last check: {healthUpdatedAt ? new Date(healthUpdatedAt).toLocaleTimeString() : 'Not available'}
            </p>
            <div className="dash-snapshot-kpi-grid">
              <SnapshotStat
                label="API health"
                value={statusLabel}
                tone={statusColor === 'healthy' ? 'success' : statusColor === 'offline' ? 'danger' : 'warning'}
                helpTopic="snapshot-api-health"
                onClick={onMonitoring}
              />
              <SnapshotStat
                label="Load generators ready"
                value={generatorAvailability}
                helpTopic="snapshot-generators"
                onClick={onMonitoring}
              />
              <SnapshotStat
                label="WebSocket clients"
                value={health?.ws_clients ?? '—'}
                helpTopic="snapshot-pending"
              />
              <SnapshotStat
                label="Pending runs"
                value={pendingTests.length}
                tone={pendingTests.length > 0 ? 'warning' : 'neutral'}
                helpTopic="snapshot-pending"
                onClick={() => onPendingRun(pendingTests[0]?.id)}
              />
            </div>
            <div className="dash-snapshot-actions" aria-label="Release operations links">
              <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/monitoring', currentHash)} onClick={primaryLinkClick(onMonitoring)}>Monitoring</a>
              <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/new-test', currentHash)} onClick={primaryLinkClick(onNewTest)}>New run</a>
              <a className="btn btn-secondary btn-sm" href={scopedDashboardHref('#/results', currentHash)} onClick={primaryLinkClick(onResults)}>Results</a>
            </div>
          </div>
        ) : (
          <div className="settings-companion-card" aria-label="Release quality" data-help-topic="snapshot-quality-metrics">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h4>Release quality</h4>
              </div>
              <span className="settings-companion-chip">{latestReleaseRun ? latestReleaseRun.status : 'No result'}</span>
            </div>
            <div className="dash-snapshot-kpi-grid">
              <SnapshotStat label="SLA breaches" value={releaseTrendStats.slaBreaches} tone={releaseTrendStats.slaBreaches > 0 ? 'danger' : 'success'} onClick={onResults} />
              <SnapshotStat label="Avg completeness" value={`${formatNumber(releaseTrendStats.avgCompleteness, 0)}%`} tone={qualityTone} onClick={onResults} />
              <SnapshotStat label="Peak VUsers" value={releaseTrendStats.peakVUsers.toLocaleString()} />
              <SnapshotStat label="Telemetry breaches" value={releaseTrendStats.telemetryBreached} tone={releaseTrendStats.telemetryBreached > 0 ? 'warning' : 'success'} onClick={onResults} />
              <SnapshotStat
                label="Invalid / suspect runs"
                value={`${releaseTrendStats.invalidRuns} / ${releaseTrendStats.suspectRuns}`}
                tone={releaseTrendStats.invalidRuns > 0 ? 'danger' : releaseTrendStats.suspectRuns > 0 ? 'warning' : 'success'}
                onClick={onResults}
              />
              <SnapshotStat label="Max CPU / memory" value={`${formatNumber(releaseTrendStats.maxCPU, 1)}% · ${formatNumber(releaseTrendStats.maxMemoryMB, 0)} MB`} />
            </div>
            <button type="button" className="dash-snapshot-quality-callout dash-card-button" onClick={onLatestResult}>
              <span>Latest outcome</span>
              <strong>{latestStatus}</strong>
            </button>
            <div className="settings-companion-links" aria-label="Release quality links">
              <a className="related-link" href={scopedDashboardHref('#/results', currentHash)} onClick={primaryLinkClick(onResults)}>View results</a>
            </div>
          </div>
        )
      )}
    </div>
  )

  return (
    <WorkspaceCompanionRail
      storagePrefix="apexload.dashboard"
      ariaLabel="Dashboard snapshot and contextual help"
      testId="dashboard-right-rail"
      panelName="Release snapshot"
      collapsedLabel="Release snapshot"
      tabs={[
        { id: 'details', label: 'Snapshot', badge: activeOrPendingCount || undefined },
        { id: 'help', label: 'Contextual help' },
      ]}
      activeTab={activeTab}
      onTabChange={onSelectTab ? tabId => onSelectTab(tabId === 'help' ? 'help' : 'details') : undefined}
      collapsed={!open}
      onToggleCollapsed={onToggleOpen}
      helpFocusTrigger={helpFocusTrigger}
      defaultHelpTopic={defaultHelpTopic}
      activeHelpTopic={activeHelpTopic}
      onClearHelpTopic={onClearHelpTopic}
      currentHash={currentHash}
      detailsSlot={snapshotSlot}
    />
  )
}
