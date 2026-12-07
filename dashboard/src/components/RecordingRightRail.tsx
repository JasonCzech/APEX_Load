import { useEffect, useId, useMemo, useState } from 'react'
import type { ScriptsRecordMethod } from '../appRouting'
import type { RecorderRequestRecord as RecordedRequest } from '../hooks/api/useRecorderApi'
import type { RecordingProfile } from '../types/recordingProfiles'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { preserveWorkspaceScopeHref } from './helpRouteKey'
import type { SelectedRecordingStepSummary } from './BrowserRecorderControlPanel'
import type { RecordingHelpFieldId } from './RecordingHelpPopover'
import {
  getRecordingStageHelp,
  resolveRecordingFieldHelp,
  type RecordingStage,
} from './recordingHelpCatalog'
import EmptyState from './ux/EmptyState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'

export type RecordingRightRailTab = 'details' | 'help' | 'configured'

export const RECORDING_RIGHT_RAIL_COLLAPSED_KEY = 'apexload.recording.rightRailCollapsed'
export const RECORDING_RIGHT_RAIL_TAB_KEY = 'apexload.recording.rightRailTab'

function readStoredRecordingRightRailTab(): RecordingRightRailTab {
  const stored = readStoredString(RECORDING_RIGHT_RAIL_TAB_KEY)
  if (stored === 'details' || stored === 'help' || stored === 'configured') {
    return stored
  }
  return 'help'
}

type HostFilterSource = 'profile' | 'form' | 'profile + form'

interface MergedHostEntry {
  host: string
  source: HostFilterSource
}

function mergeHostFilters(profileHosts: readonly string[], formHosts: readonly string[]): MergedHostEntry[] {
  const merged: MergedHostEntry[] = []
  const byLower = new Map<string, number>()

  for (const raw of profileHosts) {
    const host = raw.trim()
    if (!host) continue
    const key = host.toLowerCase()
    if (byLower.has(key)) continue
    byLower.set(key, merged.length)
    merged.push({ host, source: 'profile' })
  }

  for (const raw of formHosts) {
    const host = raw.trim()
    if (!host) continue
    const key = host.toLowerCase()
    const existingIndex = byLower.get(key)
    if (existingIndex !== undefined) {
      if (merged[existingIndex]!.source === 'profile') {
        merged[existingIndex] = { ...merged[existingIndex]!, source: 'profile + form' }
      }
      continue
    }
    byLower.set(key, merged.length)
    merged.push({ host, source: 'form' })
  }

  return merged
}

function methodLabel(mode: ScriptsRecordMethod): string {
  switch (mode) {
    case 'proxy':
      return 'HTTP proxy (advanced)'
    case 'device':
      return 'Phone or tablet'
    case 'browser':
    default:
      return 'Browser actions'
  }
}

function stageLabel(stage: RecordingStage): string {
  switch (stage) {
    case 'capture':
      return 'Capture'
    case 'review':
      return 'Review'
    case 'setup':
    default:
      return 'Setup'
  }
}

function sectionLabel(section?: string): string {
  if (section === 'init') return 'Init'
  if (section === 'teardown') return 'Teardown'
  return 'Main'
}

function resourceModeLabel(mode?: RecordingProfile['resource_mode']): string {
  switch (mode) {
    case 'in_step':
      return 'In the page step (EXTRARES)'
    case 'separate':
      return 'Separate steps'
    case 'runtime':
      return 'Downloaded at replay (not recorded)'
    default:
      return 'Downloaded at replay (default)'
  }
}

function httpLevelLabel(level?: '' | 'url' | 'html', suffix = ''): string {
  const base = level === 'html' ? 'HTML-based' : 'URL-based'
  return suffix ? `${base} (${suffix})` : base
}

function verificationBadgeTone(status?: SelectedRecordingStepSummary['verificationStatus']): string {
  if (status === 'failed' || status === 'blocked') return 'unsaved'
  if (status === 'warning') return 'changed'
  return ''
}

function verificationStatusLabel(status: NonNullable<SelectedRecordingStepSummary['verificationStatus']>): string {
  switch (status) {
    case 'passed':
      return 'Verification passed'
    case 'failed':
      return 'Verification failed'
    case 'blocked':
      return 'Verification blocked'
    case 'warning':
      return 'Repair suggested'
  }
}

export interface DeviceCaptureDetailsSummary {
  name: string
  status: 'setup' | 'capturing' | 'stopped'
  address?: string
  setupUrl?: string
  host?: string
  port?: number
  requestCount: number
  lastHost?: string
  filteredRequests?: number
  rejectedRequests?: number
}

export type RecordingDetailsItem =
  | { kind: 'step'; step: SelectedRecordingStepSummary }
  | { kind: 'request'; request: RecordedRequest }
  | { kind: 'device'; device: DeviceCaptureDetailsSummary }

export interface RecordingRightRailProps {
  recordingMode: ScriptsRecordMethod
  stage: RecordingStage
  detailsItem: RecordingDetailsItem | null
  selectedHelpField: RecordingHelpFieldId | string | null
  onClearHelpField: () => void
  detailsFocusTrigger?: number
  helpFocusTrigger?: number
  collapsed: boolean
  onToggleCollapsed: () => void
  recordingProfile?: RecordingProfile | null
  profileIncludeHosts: readonly string[]
  profileExcludeHosts: readonly string[]
  formIncludeHosts: readonly string[]
  formExcludeHosts: readonly string[]
  browserAlsoCreateHTTP?: boolean
  browserHTTPScriptLevel?: 'url' | 'html'
  scrubSensitive: boolean
  captureCookies: boolean
  browserDisableQUIC: boolean
  browserStorageStateName?: string
  targetFolderName: string
}

export default function RecordingRightRail({
  recordingMode,
  stage,
  detailsItem,
  selectedHelpField,
  onClearHelpField,
  detailsFocusTrigger = 0,
  helpFocusTrigger = 0,
  collapsed,
  onToggleCollapsed,
  recordingProfile,
  profileIncludeHosts,
  profileExcludeHosts,
  formIncludeHosts,
  formExcludeHosts,
  browserAlsoCreateHTTP = false,
  browserHTTPScriptLevel,
  scrubSensitive,
  captureCookies,
  browserDisableQUIC,
  browserStorageStateName,
  targetFolderName,
}: RecordingRightRailProps) {
  const [activeTab, setActiveTab] = useState<RecordingRightRailTab>(() => (
    detailsFocusTrigger > 0
      ? 'details'
      : helpFocusTrigger > 0
        ? 'help'
        : readStoredRecordingRightRailTab()
  ))
  const [lastDetailsTrigger, setLastDetailsTrigger] = useState(detailsFocusTrigger)
  const [lastHelpTrigger, setLastHelpTrigger] = useState(helpFocusTrigger)
  const syncedTabRef = useState(() => ({ value: activeTab }))[0]

  if (detailsFocusTrigger !== lastDetailsTrigger) {
    setLastDetailsTrigger(detailsFocusTrigger)
    if (detailsFocusTrigger > 0 && activeTab !== 'details') {
      setActiveTab('details')
    }
  } else if (helpFocusTrigger !== lastHelpTrigger) {
    setLastHelpTrigger(helpFocusTrigger)
    if (helpFocusTrigger > 0 && activeTab !== 'help') {
      setActiveTab('help')
    }
  }

  useEffect(() => {
    if (syncedTabRef.value === activeTab) return
    syncedTabRef.value = activeTab
    writeStoredString(RECORDING_RIGHT_RAIL_TAB_KEY, activeTab)
  }, [activeTab, syncedTabRef])

  const baseId = useId()
  const railId = `${baseId}-recording-right-rail`
  const detailsTabId = `${baseId}-tab-details`
  const helpTabId = `${baseId}-tab-help`
  const configuredTabId = `${baseId}-tab-configured`

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  const selectTab = (tab: RecordingRightRailTab) => {
    setActiveTab(tab)
    writeStoredString(RECORDING_RIGHT_RAIL_TAB_KEY, tab)
  }

  const stageHelp = useMemo(
    () => getRecordingStageHelp(stage, recordingMode),
    [recordingMode, stage],
  )
  const selectedFieldHelp = resolveRecordingFieldHelp(selectedHelpField)

  const mergedIncludeHosts = useMemo(
    () => mergeHostFilters(profileIncludeHosts, formIncludeHosts),
    [formIncludeHosts, profileIncludeHosts],
  )
  const mergedExcludeHosts = useMemo(
    () => mergeHostFilters(profileExcludeHosts, formExcludeHosts),
    [formExcludeHosts, profileExcludeHosts],
  )

  const profileWithExtras = recordingProfile as (RecordingProfile & { excluded_aura_descriptors?: string[] }) | null | undefined
  const userRuleCount = recordingProfile?.correlation?.user_rules?.length ?? 0
  const excludedAuraCount = profileWithExtras?.excluded_aura_descriptors?.length ?? 0
  const backgroundPathsLabel = recordingProfile
    ? (recordingProfile.background_requests === undefined
      ? 'Defaults (3)'
      : recordingProfile.background_requests.length === 0
        ? '0 (disabled)'
        : String(recordingProfile.background_requests.length))
    : 'Defaults (3)'

  const effectiveHttpLevelText = recordingMode === 'browser' && browserAlsoCreateHTTP && browserHTTPScriptLevel
    ? httpLevelLabel(browserHTTPScriptLevel, 'HTTP companion')
    : recordingProfile?.http_script_level
      ? httpLevelLabel(recordingProfile.http_script_level, 'from profile')
      : httpLevelLabel('url', 'default')

  const effectiveScrubSensitive = scrubSensitive
  const scrubText = scrubSensitive
    ? (recordingProfile?.scrub_sensitive ? 'On (from profile)' : 'On (placeholders)')
    : 'Off (literal values)'
  const cookieText = captureCookies
    ? (recordingProfile?.capture_cookies ? 'On (from profile)' : 'On')
    : 'Off (cookie jar)'

  const configuredActiveCount = useMemo(() => {
    let count = 0
    if (recordingProfile) count += 1
    count += mergedIncludeHosts.length + mergedExcludeHosts.length
    if (effectiveScrubSensitive) count += 1
    if (recordingMode !== 'browser' && captureCookies) count += 1
    if (recordingMode === 'browser' && browserDisableQUIC) count += 1
    if (recordingMode === 'browser' && browserStorageStateName) count += 1
    return count
  }, [
    browserDisableQUIC,
    browserStorageStateName,
    captureCookies,
    effectiveScrubSensitive,
    mergedExcludeHosts.length,
    mergedIncludeHosts.length,
    recordingMode,
    recordingProfile,
  ])

  if (collapsed) {
    return (
      <PanelToggle
        side="end"
        expanded={false}
        panelName="recording companion panel"
        controls={railId}
        collapsedLabel="Details, help & configured"
        className="settings-right-rail-restore ux-panel-rail"
        onToggle={onToggleCollapsed}
      />
    )
  }

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail"
      aria-label="Recording companion"
      data-testid="recording-right-rail"
    >
      <div className="settings-right-rail-header">
        <TabList
          className="settings-right-rail-tabs ux-underline-tabs"
          aria-label="Recording companion views"
        >
          <button
            id={detailsTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'details'}
            tabIndex={activeTab === 'details' ? 0 : -1}
            className="settings-right-rail-tab ux-underline-tab"
            onClick={() => selectTab('details')}
          >
            Details
          </button>
          <button
            id={helpTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'help'}
            tabIndex={activeTab === 'help' ? 0 : -1}
            className="settings-right-rail-tab ux-underline-tab"
            onClick={() => selectTab('help')}
          >
            Help
          </button>
          <button
            id={configuredTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'configured'}
            tabIndex={activeTab === 'configured' ? 0 : -1}
            className="settings-right-rail-tab ux-underline-tab"
            onClick={() => selectTab('configured')}
          >
            <span>Configured</span>
            <span className="settings-right-rail-count">{configuredActiveCount}</span>
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded={true}
          panelName="recording companion panel"
          controls={railId}
          onToggle={onToggleCollapsed}
        />
      </div>

      <section
        role="tabpanel"
        aria-labelledby={detailsTabId}
        hidden={activeTab !== 'details'}
      >
        {activeTab === 'details' && (
          <div className="settings-right-rail-panel-body" data-testid="recording-panel-details">
            {detailsItem?.kind === 'step' ? (
              <div className="settings-companion-card" data-testid="recording-details-step">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3 className="settings-companion-eyebrow">Recorded step</h3>
                    <strong>Step #{detailsItem.step.seq} · {detailsItem.step.actionType}</strong>
                  </div>
                  <div className="settings-companion-badges">
                    <span className="settings-companion-chip">{sectionLabel(detailsItem.step.section)}</span>
                    {detailsItem.step.excluded && (
                      <span className="settings-companion-chip unsaved">Excluded</span>
                    )}
                    {detailsItem.step.masked && (
                      <span className="settings-companion-chip unsaved">Masked</span>
                    )}
                  </div>
                </div>

                <dl className="settings-help-kv">
                  <div>
                    <dt>Action type</dt>
                    <dd>{detailsItem.step.actionType} ({detailsItem.step.kind})</dd>
                  </div>
                  <div>
                    <dt>Target</dt>
                    <dd>{detailsItem.step.labelOrTarget || '—'}</dd>
                  </div>
                  {detailsItem.step.value !== undefined && detailsItem.step.value !== '' && (
                    <div>
                      <dt>Value</dt>
                      <dd>{detailsItem.step.masked ? '•••••• (masked)' : detailsItem.step.value}</dd>
                    </div>
                  )}
                  {detailsItem.step.url && (
                    <div>
                      <dt>URL</dt>
                      <dd>{detailsItem.step.url}</dd>
                    </div>
                  )}
                  {detailsItem.step.title && (
                    <div>
                      <dt>Document title</dt>
                      <dd>{detailsItem.step.title}</dd>
                    </div>
                  )}
                  <div>
                    <dt>Section</dt>
                    <dd>{sectionLabel(detailsItem.step.section)}</dd>
                  </div>
                  {detailsItem.step.transaction && (
                    <div>
                      <dt>Transaction</dt>
                      <dd>{detailsItem.step.transaction}</dd>
                    </div>
                  )}
                  <div>
                    <dt>Frame</dt>
                    <dd>{detailsItem.step.frameSelector || 'Main page'}</dd>
                  </div>
                </dl>

                {detailsItem.step.candidates.length > 0 && (
                  <div className="settings-help-subsection">
                    <h4>Ranked selector candidates</h4>
                    <ol className="settings-help-options">
                      {detailsItem.step.candidates.map((candidate, index) => (
                        <li
                          key={`${candidate.kind}-${candidate.value}-${index}`}
                          className={`settings-help-option${index === 0 ? ' current' : ''}`}
                        >
                          <div className="settings-help-option-head">
                            <strong>{candidate.kind}</strong>
                            <span className="settings-companion-chip">{candidate.confidence}%</span>
                          </div>
                          <code>{candidate.value}</code>
                          {candidate.reason && (
                            <span className="settings-help-copy">{candidate.reason}</span>
                          )}
                        </li>
                      ))}
                    </ol>
                  </div>
                )}

                {(detailsItem.step.verificationStatus || detailsItem.step.verificationNote) && (
                  <div className="settings-help-subsection">
                    <h4>Replay verification</h4>
                    {detailsItem.step.verificationStatus && (
                      <div className="settings-companion-badges">
                        <span className={`settings-companion-chip ${verificationBadgeTone(detailsItem.step.verificationStatus)}`.trim()}>
                          {verificationStatusLabel(detailsItem.step.verificationStatus)}
                        </span>
                      </div>
                    )}
                    {detailsItem.step.verificationNote && (
                      <p className="settings-help-copy">{detailsItem.step.verificationNote}</p>
                    )}
                  </div>
                )}

                {detailsItem.step.annotations && detailsItem.step.annotations.length > 0 && (
                  <div className="settings-help-subsection">
                    <h4>Console & network notes</h4>
                    {detailsItem.step.annotations.map((annotation, index) => (
                      <p key={index} className="settings-help-copy">
                        [{annotation.kind}] {annotation.text}
                      </p>
                    ))}
                  </div>
                )}
              </div>
            ) : detailsItem?.kind === 'request' ? (
              <div className="settings-companion-card" data-testid="recording-details-request">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3 className="settings-companion-eyebrow">Proxy request</h3>
                    <strong>#{detailsItem.request.seq} · {detailsItem.request.method} {detailsItem.request.status_code}</strong>
                  </div>
                  <div className="settings-companion-badges">
                    <span className={`settings-companion-chip${detailsItem.request.excluded ? ' unsaved' : ''}`}>
                      {detailsItem.request.excluded ? 'Excluded' : 'Included'}
                    </span>
                    {detailsItem.request.is_static && (
                      <span className="settings-companion-chip">Static</span>
                    )}
                  </div>
                </div>

                <dl className="settings-help-kv">
                  <div>
                    <dt>URL</dt>
                    <dd>{detailsItem.request.url || `${detailsItem.request.path}${detailsItem.request.query_string ? `?${detailsItem.request.query_string}` : ''}`}</dd>
                  </div>
                  {detailsItem.request.step_name && (
                    <div>
                      <dt>Step name</dt>
                      <dd>{detailsItem.request.step_name}</dd>
                    </div>
                  )}
                  <div>
                    <dt>Transaction</dt>
                    <dd>{detailsItem.request.transaction_name || 'None (main)'}</dd>
                  </div>
                  <div>
                    <dt>Section</dt>
                    <dd>{detailsItem.request.transaction_name ? 'Transaction' : 'Main'}</dd>
                  </div>
                  <div>
                    <dt>Excluded</dt>
                    <dd>{detailsItem.request.excluded ? 'Yes (left out of script)' : 'No (used in script)'}</dd>
                  </div>
                  <div>
                    <dt>Think time</dt>
                    <dd>{Number.isFinite(detailsItem.request.think_time_ms) ? `${detailsItem.request.think_time_ms} ms` : '—'}</dd>
                  </div>
                  <div>
                    <dt>Response time</dt>
                    <dd>{Number.isFinite(detailsItem.request.response_time_ms) ? `${detailsItem.request.response_time_ms.toFixed(0)} ms` : '—'}</dd>
                  </div>
                  <div>
                    <dt>Content type</dt>
                    <dd>{detailsItem.request.resource_type || (detailsItem.request.content_type ? detailsItem.request.content_type.split(';')[0] : '—')}</dd>
                  </div>
                  <div>
                    <dt>Note</dt>
                    <dd>{detailsItem.request.note || 'None'}</dd>
                  </div>
                </dl>
              </div>
            ) : detailsItem?.kind === 'device' ? (
              <div className="settings-companion-card" data-testid="recording-details-device">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3 className="settings-companion-eyebrow">Device capture</h3>
                    <strong>{detailsItem.device.name || 'Phone or tablet capture'}</strong>
                  </div>
                  <div className="settings-companion-badges">
                    <span className={`settings-companion-chip${detailsItem.device.status === 'capturing' ? '' : ' unsaved'}`}>
                      {detailsItem.device.status === 'capturing' ? 'Capturing' : detailsItem.device.status === 'stopped' ? 'Stopped' : 'Ready'}
                    </span>
                  </div>
                </div>

                <dl className="settings-help-kv">
                  <div>
                    <dt>Listen address</dt>
                    <dd>{detailsItem.device.address || 'Select network address'}</dd>
                  </div>
                  {detailsItem.device.setupUrl && (
                    <div>
                      <dt>CA setup URL</dt>
                      <dd><code>{detailsItem.device.setupUrl}</code></dd>
                    </div>
                  )}
                  {detailsItem.device.host && (
                    <div>
                      <dt>Proxy endpoint</dt>
                      <dd><code>{detailsItem.device.host}{detailsItem.device.port ? `:${detailsItem.device.port}` : ''}</code></dd>
                    </div>
                  )}
                  <div>
                    <dt>Recorded requests</dt>
                    <dd>{detailsItem.device.requestCount}{detailsItem.device.lastHost ? ` · latest ${detailsItem.device.lastHost}` : ''}</dd>
                  </div>
                  {(detailsItem.device.filteredRequests ?? 0) > 0 && (
                    <div>
                      <dt>Filtered by host rules</dt>
                      <dd>{detailsItem.device.filteredRequests}</dd>
                    </div>
                  )}
                  {(detailsItem.device.rejectedRequests ?? 0) > 0 && (
                    <div>
                      <dt>Rejected private targets</dt>
                      <dd>{detailsItem.device.rejectedRequests}</dd>
                    </div>
                  )}
                </dl>
              </div>
            ) : (
              <EmptyState
                compact
                title="No step or request selected"
                hint="Select a captured browser step or proxy request to inspect its read-only details here."
              />
            )}
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={helpTabId}
        hidden={activeTab !== 'help'}
      >
        {activeTab === 'help' && (
          <div className="settings-right-rail-panel-body" data-testid="recording-panel-help">
            {selectedFieldHelp ? (
              <div className="settings-companion-card" data-testid="recording-field-help">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3>{selectedFieldHelp.title}</h3>
                    <div className="settings-companion-badges">
                      <span className="settings-companion-chip">{selectedFieldHelp.scope}</span>
                    </div>
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={onClearHelpField}
                  >
                    Show stage overview
                  </button>
                </div>

                <div className="settings-help-subsection">
                  <h4>What it controls</h4>
                  <p className="settings-help-copy">{selectedFieldHelp.summary}</p>
                </div>

                <div className="settings-help-subsection">
                  <h4>Practical guidance</h4>
                  <p className="settings-help-copy">{selectedFieldHelp.guidance}</p>
                </div>

                <dl className="settings-help-kv">
                  <div>
                    <dt>Default</dt>
                    <dd>{selectedFieldHelp.defaultValue}</dd>
                  </div>
                </dl>

                <div className="settings-help-subsection">
                  <h4>Trade-offs</h4>
                  <p className="settings-help-copy">{selectedFieldHelp.tradeOff}</p>
                </div>

                <div className="settings-help-subsection">
                  <h4>Documentation</h4>
                  <div className="settings-companion-links">
                    {selectedFieldHelp.docsLinks.map(link => (
                      <a key={link.href} className="related-link" href={preserveWorkspaceScopeHref(link.href, typeof window !== 'undefined' ? window.location.hash : '')}>
                        {link.label}
                      </a>
                    ))}
                  </div>
                </div>
              </div>
            ) : (
              <div className="settings-companion-card" data-testid="recording-stage-help">
                <div className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    <h3 className="settings-companion-eyebrow">Stage guide</h3>
                    <strong>{stageHelp.title}</strong>
                  </div>
                  <span className="settings-companion-chip">{stageHelp.scope}</span>
                </div>

                <div className="settings-help-subsection">
                  <h4>Overview</h4>
                  <p className="settings-help-copy">{stageHelp.summary}</p>
                </div>

                <div className="settings-help-subsection">
                  <h4>Workflow guidance</h4>
                  <p className="settings-help-copy">{stageHelp.guidance}</p>
                </div>

                <div className="settings-help-subsection">
                  <h4>Help center guides</h4>
                  <div className="settings-companion-links">
                    {stageHelp.docsLinks.map(link => (
                      <a key={link.href} className="related-link" href={preserveWorkspaceScopeHref(link.href, typeof window !== 'undefined' ? window.location.hash : '')}>
                        {link.label}
                      </a>
                    ))}
                  </div>
                </div>

                <p className="settings-companion-hint">
                  Focus or select any recording option to view detailed guidance, defaults, and trade-offs here.
                </p>
              </div>
            )}
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={configuredTabId}
        hidden={activeTab !== 'configured'}
      >
        {activeTab === 'configured' && (
          <div className="settings-right-rail-panel-body" data-testid="recording-configured-panel">
            <details open className="settings-configured-group">
              <summary>
                <span>Session &amp; destination</span>
                <span className="settings-right-rail-count">3</span>
              </summary>
              <dl className="settings-configured-list">
                <div className="settings-configured-entry">
                  <dt>Recording method</dt>
                  <dd><span className="settings-configured-value">{methodLabel(recordingMode)}</span></dd>
                </div>
                <div className="settings-configured-entry">
                  <dt>Current stage</dt>
                  <dd><span className="settings-configured-value">{stageLabel(stage)}</span></dd>
                </div>
                <div className="settings-configured-entry">
                  <dt>Target folder</dt>
                  <dd><span className="settings-configured-value">{targetFolderName}</span></dd>
                </div>
              </dl>
            </details>

            <details open className="settings-configured-group">
              <summary>
                <span>Active recording profile</span>
                <span className="settings-right-rail-count">{recordingProfile ? 4 : 1}</span>
              </summary>
              <dl className="settings-configured-list">
                <div className="settings-configured-entry">
                  <dt>Profile</dt>
                  <dd><span className="settings-configured-value">{recordingProfile?.name || 'None (recorder defaults)'}</span></dd>
                </div>
                {recordingProfile && (
                  <>
                    <div className="settings-configured-entry">
                      <dt>Correlation rules</dt>
                      <dd>
                        <span className="settings-configured-value">
                          {userRuleCount} project {userRuleCount === 1 ? 'rule' : 'rules'}
                          {recordingProfile.correlation?.disabled ? ' (automatic off)' : ''}
                        </span>
                      </dd>
                    </div>
                    <div className="settings-configured-entry">
                      <dt>Excluded Aura actions</dt>
                      <dd><span className="settings-configured-value">{excludedAuraCount}</span></dd>
                    </div>
                    <div className="settings-configured-entry">
                      <dt>Background request paths</dt>
                      <dd><span className="settings-configured-value">{backgroundPathsLabel}</span></dd>
                    </div>
                  </>
                )}
              </dl>
            </details>

            <details open className="settings-configured-group">
              <summary>
                <span>Effective host filters</span>
                <span className="settings-right-rail-count">{mergedIncludeHosts.length + mergedExcludeHosts.length}</span>
              </summary>
              <dl className="settings-configured-list">
                <div className="settings-configured-entry">
                  <dt>Include hosts</dt>
                  <dd>
                    {mergedIncludeHosts.length > 0 ? (
                      <div className="settings-companion-badges">
                        {mergedIncludeHosts.map(entry => (
                          <span key={entry.host} className="settings-companion-chip">
                            {entry.host} ({entry.source})
                          </span>
                        ))}
                      </div>
                    ) : (
                      <span className="settings-configured-value">All hosts (no filter)</span>
                    )}
                  </dd>
                </div>
                <div className="settings-configured-entry">
                  <dt>Exclude hosts</dt>
                  <dd>
                    {mergedExcludeHosts.length > 0 ? (
                      <div className="settings-companion-badges">
                        {mergedExcludeHosts.map(entry => (
                          <span key={entry.host} className="settings-companion-chip">
                            {entry.host} ({entry.source})
                          </span>
                        ))}
                      </div>
                    ) : (
                      <span className="settings-configured-value">None</span>
                    )}
                  </dd>
                </div>
              </dl>
            </details>

            <details open className="settings-configured-group">
              <summary>
                <span>Capture &amp; conversion options</span>
                <span className="settings-right-rail-count">{recordingMode === 'browser' ? 5 : 4}</span>
              </summary>
              <dl className="settings-configured-list">
                <div className="settings-configured-entry">
                  <dt>HTTP script level</dt>
                  <dd><span className="settings-configured-value">{effectiveHttpLevelText}</span></dd>
                </div>
                <div className="settings-configured-entry">
                  <dt>Non-HTML resources</dt>
                  <dd><span className="settings-configured-value">{resourceModeLabel(recordingProfile?.resource_mode)}</span></dd>
                </div>
                <div className="settings-configured-entry">
                  <dt>Scrub sensitive</dt>
                  <dd><span className="settings-configured-value">{scrubText}</span></dd>
                </div>
                {recordingMode !== 'browser' && (
                  <div className="settings-configured-entry">
                    <dt>Record Cookie headers</dt>
                    <dd><span className="settings-configured-value">{cookieText}</span></dd>
                  </div>
                )}
                {recordingMode === 'browser' && (
                  <>
                    <div className="settings-configured-entry">
                      <dt>Disable HTTP/3 (QUIC)</dt>
                      <dd><span className="settings-configured-value">{browserDisableQUIC ? 'On (HTTP/1.1 or HTTP/2)' : 'Off'}</span></dd>
                    </div>
                    <div className="settings-configured-entry">
                      <dt>Start signed in</dt>
                      <dd><span className="settings-configured-value">{browserStorageStateName || 'No (start signed out)'}</span></dd>
                    </div>
                  </>
                )}
              </dl>
            </details>
          </div>
        )}
      </section>
    </aside>
  )
}
