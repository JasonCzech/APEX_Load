import { useState, type ReactNode } from 'react'

import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { type HTTPRuntimeActionType } from './HttpRequestDefaultsEditor'
import { formatScriptHTTPVersion } from './httpVersionModel'
import { KafkaRuntimeSection } from './KafkaRuntimeSection'
import { RuntimeContextSummary, type DebugRuntimeContext } from './RuntimeContextSummary'
import { RuntimeFieldEvidence } from './RuntimeFieldEvidence'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import {
  RuntimeSettingsEditor,
  catalogFieldsForProtocol,
  getRuntimeFieldLocation,
  hasIgnoredSoapConfigOnHttpScript,
  runtimeSearchMatches,
  type RuntimeSettingsSurfaceMode,
} from './runtime-settings'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { RUNTIME_SEARCH_TERMS, RUNTIME_WORKSPACE_CATEGORIES, runtimeTimingIssues } from './runtimeWorkspaceModel'
import {
  HTTP_TRANSPORT_TAB_OPTIONS,
  buildScriptRuntimeSummary,
  formatRuntimeSettingStatusLabel,
  getRuntimeProtocolCapabilities,
  httpTransportTabIsAvailable,
  readImportedRuntimeFiles,
  readImportedRuntimeSettingDispositions,
  runtimeSettingsSectionIsAvailable,
  summarizeImportedRuntimeDispositions,
  type HTTPTransportTabId,
  type RuntimeSettingsSectionId,
} from './scriptEditorRuntimeSettingsModel'
import { withScriptFieldValue } from './scriptFieldPath'
import { BrowserEmulationRuntimeSection } from './ScriptRuntimeSettingsBrowserEmulationSection'
import { ErrorHandlingRuntimeSection, LoggingRuntimeSection } from './ScriptRuntimeSettingsErrorsLoggingSections'
import { HttpTransportRuntimeSection } from './ScriptRuntimeSettingsHttpSection'
import {
  AppiumRuntimeSection,
  DatabaseRuntimeSection,
  EventHubsRuntimeSection,
  GrpcRuntimeSection,
  JavaVuserRuntimeSection,
  NetworkRuntimeSection,
  WebSocketRuntimeSection,
} from './ScriptRuntimeSettingsNativeSections'
import {
  ImportedSourceRuntimeSection,
  JavaHTTPRuntimeSection,
  JmsRuntimeSection,
  SoapRuntimeSection,
  WebRuntimeCompatibilitySection,
} from './ScriptRuntimeSettingsProtocolSections'
import { PacingRuntimeSection, RunLogicRuntimeSection } from './ScriptRuntimeSettingsRunLogicPacingSections'
import { ScriptConfigRuntimeSection } from './ScriptRuntimeSettingsTargetSection'
import { ThinkTimeRuntimeSection } from './ScriptRuntimeSettingsThinkTimeSection'
import { handleTabKey } from './tabKeyboard'
import TabList from './ux/TabList'

/*
 * The Author (and debugger) runtime settings view. The shell supplies the
 * canonical group rail; this view owns the section list, the Modified only
 * filter and the save header, and each section lives in its own file by
 * canonical group (target, think time, run logic & pacing, errors & logging,
 * HTTP transport, browser emulation, and the protocol sections).
 */

interface RuntimeParityEntry {
  area: string
  id: string
  status: string
}

interface ScriptRuntimeSettingsSidebarProps {
  parityEntries: RuntimeParityEntry[]
  paritySummary?: string
  readiness: ReactNode
  script: Pick<ScriptDefinition, 'config'> & Partial<Pick<ScriptDefinition, 'protocol'>>
  /** Opens the Imported Source Runtime Settings section for the full per-key list. */
  onOpenImportedSource?: () => void
}

export function ScriptRuntimeSettingsSidebar({
  parityEntries,
  paritySummary,
  readiness,
  script,
  onOpenImportedSource,
}: ScriptRuntimeSettingsSidebarProps) {
  const { httpProxySummary, logLevelLabel, runLogicLabel, thinkTimeLabel } = buildScriptRuntimeSummary(script)
  const httpVersionSummary = formatScriptHTTPVersion(script.protocol, script.config.http?.version)
  return (
    <>
      <div className="utility-card">
        <div className="utility-card-header">
          <strong>Runtime Summary</strong>
          <span>{runLogicLabel}</span>
        </div>
        <ul className="utility-list">
          <li className="utility-list-item">Think time: {thinkTimeLabel}</li>
          <li className="utility-list-item">Log level: {logLevelLabel}</li>
          <li className="utility-list-item">HTTP version: {httpVersionSummary}</li>
          <li className="utility-list-item">Proxy: {httpProxySummary}</li>
        </ul>
      </div>
      {readiness}
      {parityEntries.length > 0 && (
        <div className="utility-card">
          <div className="utility-card-header">
            <strong>Runtime Parity</strong>
            <span>{paritySummary || 'No parity issues'}</span>
          </div>
          <ul className="utility-list">
            {parityEntries.slice(0, 6).map(entry => (
              <li key={`${entry.id}:runtime-sidebar`} className="utility-list-item">
                {formatRuntimeSettingStatusLabel(entry.status)}: {entry.area}
              </li>
            ))}
          </ul>
          {onOpenImportedSource && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={onOpenImportedSource}>
              {parityEntries.length > 6 ? `View all ${parityEntries.length} in imported source settings` : 'View imported source settings'}
            </button>
          )}
        </div>
      )}
    </>
  )
}

export interface ScriptRuntimeSettingsViewProps {
  debugContext?: DebugRuntimeContext
  baselineConfig?: ScriptConfig
  /** The saved script's goal config, so its transaction rules read as modified only when they differ. */
  baselineGoalConfig?: ScriptDefinition['goal_config']
  hideSave?: boolean
  editorMode?: RuntimeSettingsSurfaceMode
  activeHTTPTransportTab: HTTPTransportTabId
  activeSection: RuntimeSettingsSectionId
  canEditProtocol?: boolean
  draftScope?: string
  onSave?: () => void
  onAddHTTPRuntimeAction?: (type: HTTPRuntimeActionType) => void
  onSelectHTTPTransportTab: (tab: HTTPTransportTabId) => void
  onSelectSection: (section: RuntimeSettingsSectionId) => void
  onUpdateField?: (path: string, value: unknown) => void
  onUpdateProtocol?: (protocol: string) => void
  onUpdateScript?: (updater: (prev: ScriptDefinition) => ScriptDefinition) => void
  saveDisabled?: boolean
  saveTitle?: string
  saving?: boolean
  script: ScriptDefinition
}

export function ScriptRuntimeSettingsView({
  debugContext,
  baselineConfig,
  baselineGoalConfig,
  hideSave = false,
  editorMode,
  activeHTTPTransportTab,
  activeSection,
  canEditProtocol = false,
  draftScope,
  onSave = () => {},
  onAddHTTPRuntimeAction,
  onSelectHTTPTransportTab,
  onSelectSection,
  onUpdateField,
  onUpdateProtocol,
  onUpdateScript,
  saveDisabled = false,
  saveTitle,
  saving = false,
  script,
}: ScriptRuntimeSettingsViewProps) {
  // One search box (the canonical rail's) filters both the group pills and the
  // section list below them.
  const [search, setSearch] = useState('')
  const [modifiedOnly, setModifiedOnly] = useState(false)
  const timingIssues = runtimeTimingIssues(script.config)
  const ignoredSoapOnHttpNotice = hasIgnoredSoapConfigOnHttpScript(script.protocol, script.config)
  const webSocketSteps = scriptUsesWebSocketSteps(script)
  const capabilities = getRuntimeProtocolCapabilities(script.protocol, { webSocketSteps })
  const {
    database: isDatabaseScript,
    eventHubs: isEventHubsScript,
    grpc: isGrpcScript,
    httpTransport: isHttpTransportScript,
    javaHttp: isJavaHttpScript,
    javaVuser: isJavaVuserScript,
    jms: isJmsScript,
    kafka: isKafkaScript,
    network: isNetworkScript,
    appium: isAppiumScript,
    soap: isSoapScript,
    webSocketSettings: hasWebSocketSettings,
  } = capabilities
  const supportsBrowserEmulation = capabilities.browserEmulation
  const { httpProxyMode, httpProxySummary } = buildScriptRuntimeSummary(script)
  const runtimeSectionIsActive = (section: RuntimeSettingsSectionId) => activeSection === section
  const selectRuntimeSettingsSection = onSelectSection
  const setActiveHTTPTransportTab = onSelectHTTPTransportTab
  const updateField = (path: string, value: unknown) => {
    if (onUpdateField) {
      onUpdateField(path, value)
      return
    }
    if (onUpdateScript) {
      // The Script Editor's own field writer: only the objects on the path are copied.
      onUpdateScript(prev => withScriptFieldValue(prev, path, value))
    }
  }
  const updateProtocol = (protocol: string) => {
    if (onUpdateProtocol) {
      onUpdateProtocol(protocol)
      return
    }
    if (onUpdateScript) {
      onUpdateScript(prev => ({ ...prev, protocol }))
    }
  }
  const handleSave = onSave
  const saveScriptDisabled = saveDisabled
  const saveScriptTitle = saveTitle

  // The 'browser' sub-tab edits config.browser.* (Playwright runtime) and is
  // shown only for browser-protocol scripts; HTTP scripts use the top-level
  // Browser Emulation section. Clamp a stale hidden tab to the first visible.
  const visibleHTTPTransportTabs = HTTP_TRANSPORT_TAB_OPTIONS.filter(tab => httpTransportTabIsAvailable(tab.id, script.protocol))
  const effectiveHTTPTransportTab: HTTPTransportTabId = visibleHTTPTransportTabs.some(tab => tab.id === activeHTTPTransportTab)
    ? activeHTTPTransportTab
    : (visibleHTTPTransportTabs[0]?.id ?? 'request_defaults')

  // Imported source runtime settings: the preserved raw cfg/usp sections plus
  // the per-key dispositions the importer recorded for the selected profile.
  const importedRuntimeFiles = readImportedRuntimeFiles(script.metadata?.import)
  const importedRuntimeDispositions = readImportedRuntimeSettingDispositions(script.metadata?.import)
  const importedRuntimeFileNames = Object.keys(importedRuntimeFiles).sort((left, right) => {
    const leftSelected = importedRuntimeDispositions[left] ? 0 : 1
    const rightSelected = importedRuntimeDispositions[right] ? 0 : 1
    if (leftSelected !== rightSelected) return leftSelected - rightSelected
    return left.localeCompare(right)
  })
  const hasPreservedRunOrder = script.config.run_logic?.block_scheduling !== undefined || Boolean(script.config.run_logic?.action_sequence?.length) || Boolean(script.config.run_logic?.blocks?.length)
  const hasImportedRuntimeFiles = importedRuntimeFileNames.length > 0
  const importedDispositionSummary = summarizeImportedRuntimeDispositions(importedRuntimeDispositions)

  const transactionRules = script.goal_config?.transaction_rules || []

  const categoryModified = (category: typeof RUNTIME_WORKSPACE_CATEGORIES[number]) => category.id === 'imported_source'
    ? ['block_scheduling', 'action_sequence', 'blocks'].some(field => JSON.stringify(script.config.run_logic?.[field as keyof NonNullable<ScriptConfig['run_logic']>]) !== JSON.stringify(baselineConfig?.run_logic?.[field as keyof NonNullable<ScriptConfig['run_logic']>]))
    : category.fields.some(field => JSON.stringify(script.config[field]) !== JSON.stringify(baselineConfig?.[field]))
      || (category.id === 'errors' && (baselineConfig
        ? JSON.stringify(transactionRules) !== JSON.stringify(baselineGoalConfig?.transaction_rules || [])
        : transactionRules.length > 0))
  // A section matches the search by its own name, group and keywords, or by
  // the on-screen (catalog) label of a setting it holds.
  const searchCatalogFields = catalogFieldsForProtocol(script.protocol, editorMode ?? (debugContext ? 'debug' : 'author'))
  const categoryMatchesSearch = (category: typeof RUNTIME_WORKSPACE_CATEGORIES[number]) => {
    if (runtimeSearchMatches(search, category.label, category.group, category.fields.join(' '), RUNTIME_SEARCH_TERMS[category.id] || '')) return true
    return searchCatalogFields.some(field => {
      const location = getRuntimeFieldLocation(field.path, script.protocol)
      return location?.section === category.id && runtimeSearchMatches(search, field.path, field.label ?? '')
    })
  }
  const visibleCategories = RUNTIME_WORKSPACE_CATEGORIES.filter(category => {
    return runtimeSettingsSectionIsAvailable(category.id, script.protocol, { webSocketSteps }) && (category.id !== 'imported_source' || hasImportedRuntimeFiles || hasPreservedRunOrder) && categoryMatchesSearch(category) && (!modifiedOnly || categoryModified(category))
  })
  const activeSectionIsVisible = visibleCategories.some(category => category.id === activeSection)

  const workspaceBody = (
<section className="center-document runtime-settings config-panel center-document-runtime" style={{ padding: 0 }} aria-label="Runtime Settings">
  {!hideSave && <div className="center-document-header runtime-settings-save-header">
    <div className="runtime-settings-header-actions">
      <button type="button" className="btn btn-primary" onClick={handleSave} disabled={saveScriptDisabled} title={saveScriptTitle}>
        {saving ? 'Saving…' : 'Save Script'}
      </button>
    </div>
  </div>}
  <RuntimeContextSummary script={script} debug={debugContext}>
    <label className="checkbox-label runtime-settings-modified-toggle"><input type="checkbox" checked={modifiedOnly} onChange={event => setModifiedOnly(event.target.checked)} />Modified only</label>
  </RuntimeContextSummary>
  {ignoredSoapOnHttpNotice && (
    <div className="parameter-empty-state" role="status" data-testid="http-ignored-soap-config-notice">
      Read-only diagnostic: config.soap is present on this HTTP script, but SOAP envelope, WS-Security, and fault settings are ignored when script.protocol is http.
    </div>
  )}
  {timingIssues.length > 0 && <ul className="runtime-timing-issues" role="alert">{timingIssues.map(issue => <li key={issue}>{issue}</li>)}</ul>}
  <div className="runtime-settings-grid">
  <nav className="runtime-settings-tabs" aria-label="Runtime setting categories">
    {visibleCategories.length === 0 && <p className="runtime-settings-empty" role="status">No sections match. Clear the search or turn off Modified only.</p>}
    {visibleCategories.length > 0 && <TabList className="scenario-run-settings-tabs runtime-settings-tab-list" aria-label="Runtime settings sections" aria-orientation="vertical" onKeyDown={handleTabKey}>
      {visibleCategories.map(category => {
        const changed = categoryModified(category)
        const summary = category.id === 'imported_source'
          ? hasImportedRuntimeFiles ? `${importedDispositionSummary.total} settings dispositioned` : 'Preserved run order'
          : changed ? (baselineConfig ? 'Modified' : 'Configured') : 'Saved / default'
        return <button type="button" role="tab" key={category.id} id={`runtime-settings-tab-${category.id}`} aria-controls="runtime-settings-tab-panel" aria-selected={runtimeSectionIsActive(category.id)} tabIndex={runtimeSectionIsActive(category.id) ? 0 : -1} className={`scenario-run-settings-tab runtime-settings-tab ${runtimeSectionIsActive(category.id) ? 'active' : ''}`} onClick={() => selectRuntimeSettingsSection(category.id)}>
          <RuntimeSectionIcon section={category.id} />
          <span className="runtime-settings-tab-label">{category.label}</span>
          <span className="runtime-settings-tab-summary">{summary}{['think', 'pacing', 'runlogic'].includes(category.id) && timingIssues.length ? ` · ${timingIssues.length} timing issues` : ''}</span>
        </button>
      })}
    </TabList>}
  </nav>
  <div className="runtime-settings-detail" role="tabpanel" id="runtime-settings-tab-panel" aria-labelledby={activeSectionIsVisible ? `runtime-settings-tab-${activeSection}` : 'runtime-settings-active-heading'}>
  <h3 id="runtime-settings-active-heading" className="runtime-active-heading">{RUNTIME_WORKSPACE_CATEGORIES.find(category => category.id === activeSection)?.label}</h3>
  <ScriptConfigRuntimeSection
    script={script}
    sectionIsActive={runtimeSectionIsActive}
    onSelectSection={selectRuntimeSettingsSection}
    onUpdateField={updateField}
    canEditProtocol={canEditProtocol}
    onUpdateProtocol={updateProtocol}
  />
  <ThinkTimeRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} draftScope={draftScope} />

  <PacingRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />

  <RunLogicRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />

  <ErrorHandlingRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />

  {isJmsScript && (
    <JmsRuntimeSection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
    />
  )}

  {isKafkaScript && (
    <KafkaRuntimeSection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
    />
  )}

  {isEventHubsScript && (
    <EventHubsRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {hasWebSocketSettings && (
    <WebSocketRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {isGrpcScript && (
    <GrpcRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {isDatabaseScript && (
    <DatabaseRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {isNetworkScript && (
    <NetworkRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {isAppiumScript && (
    <AppiumRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {isHttpTransportScript && (
    <HttpTransportRuntimeSection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
      activeHTTPTransportTab={effectiveHTTPTransportTab}
      onSelectHTTPTransportTab={setActiveHTTPTransportTab}
      onAddHTTPRuntimeAction={onAddHTTPRuntimeAction}
    />
  )}

  {supportsBrowserEmulation && (
    <BrowserEmulationRuntimeSection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
      onSelectHTTPTransportTab={setActiveHTTPTransportTab}
    />
  )}

  {isSoapScript && (
    <SoapRuntimeSection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
    />
  )}

  {isJavaHttpScript && (
    <JavaHTTPRuntimeSection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
    />
  )}

  {isJavaVuserScript && (
    <JavaVuserRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  )}

  {isHttpTransportScript && (
    <WebRuntimeCompatibilitySection
      script={script}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      onUpdateField={updateField}
      httpProxyMode={httpProxyMode}
      httpProxySummary={httpProxySummary}
      onOpenCanonicalProxy={() => {
        selectRuntimeSettingsSection('http')
        setActiveHTTPTransportTab('proxy')
      }}
    />
  )}

  <LoggingRuntimeSection script={script} sectionIsActive={runtimeSectionIsActive} onSelectSection={selectRuntimeSettingsSection} onUpdateField={updateField} />
  {/* Imported Source Runtime Settings (read-only) */}
  {(hasImportedRuntimeFiles || hasPreservedRunOrder) && (
    <ImportedSourceRuntimeSection
      key={script.id || script.name}
      sectionIsActive={runtimeSectionIsActive}
      onSelectSection={selectRuntimeSettingsSection}
      importedRuntimeFileNames={importedRuntimeFileNames}
      importedRuntimeFiles={importedRuntimeFiles}
      importedRuntimeDispositions={importedRuntimeDispositions}
      importedDispositionSummary={importedDispositionSummary}
      runLogic={script.config.run_logic}
    />
  )}
  <RuntimeFieldEvidence script={script} baseline={baselineConfig} fields={RUNTIME_WORKSPACE_CATEGORIES.find(category => category.id === activeSection)?.fields || []} sectionId={activeSection} sectionLabel={RUNTIME_WORKSPACE_CATEGORIES.find(category => category.id === activeSection)?.label} />
  </div>
</div>
</section>
  )

  return (
    <RuntimeSettingsEditor
      mode={editorMode ?? (debugContext ? 'debug' : 'author')}
      search={search}
      onSearchChange={setSearch}
      protocol={script.protocol}
      script={script}
      activeSection={activeSection}
      activeHTTPTransportTab={effectiveHTTPTransportTab}
      onSelectSection={selectRuntimeSettingsSection}
      onSelectHTTPTransportTab={setActiveHTTPTransportTab}
    >
      {workspaceBody}
    </RuntimeSettingsEditor>
  )
}

export default ScriptRuntimeSettingsView
