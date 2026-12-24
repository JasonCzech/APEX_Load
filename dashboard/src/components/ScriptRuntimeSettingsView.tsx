import { useEffect, useMemo, useState, type ReactNode } from 'react'

import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { type HTTPRuntimeActionType } from './HttpRequestDefaultsEditor'
import { KafkaRuntimeSection } from './KafkaRuntimeSection'
import { RuntimeContextSummary, type DebugRuntimeContext } from './RuntimeContextSummary'
import { RuntimeFieldEvidence } from './RuntimeFieldEvidence'
import {
  RuntimeSettingsEditor,
  catalogFieldsForScript,
  getCanonicalGroupDestination,
  getCanonicalGroupForSection,
  getCanonicalGroupPanelPointers,
  getCanonicalGroupPanels,
  getCanonicalRuntimeGroup,
  getRuntimeFieldLocation,
  hasIgnoredSoapConfigOnHttpScript,
  runtimeSearchMatches,
  type CanonicalRuntimeGroupId,
  type RuntimeFieldLocation,
  type RuntimeSettingsSurfaceMode,
} from './runtime-settings'
import { CanonicalGroupFilterContext } from './runtime-settings/canonicalGroupFilter'
import TabList from './ux/TabList'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { RUNTIME_SEARCH_TERMS, RUNTIME_WORKSPACE_CATEGORIES, runtimeTimingIssueEntries } from './runtimeWorkspaceModel'
import {
  HTTP_TRANSPORT_PANEL_HEADINGS,
  HTTP_TRANSPORT_TAB_OPTIONS,
  buildScriptRuntimeSummary,
  formatScriptProtocolLabel,
  getRuntimeProtocolCapabilities,
  httpTransportTabIsAvailable,
  readImportedRuntimeFiles,
  readImportedRuntimeSettingDispositions,
  runtimeComparisonValue,
  summarizeImportedRuntimeDispositions,
  type HTTPTransportTabId,
  type RuntimeSettingsSectionId,
} from './scriptEditorRuntimeSettingsModel'
import type { AppiumAppUpload } from './useAppiumAppUpload'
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
import { TransactionSlaRuntimeSection } from './ScriptRuntimeSettingsTransactionSlaSection'

/*
 * The Author (and debugger) runtime settings view. The shell's canonical
 * group rail is the navigation: the selected group shows every section that
 * holds its settings as a sub-section. This view owns the Modified only
 * filter and the save header, and each section lives in its own file by
 * canonical group (target, think time, run logic & pacing, errors & logging,
 * HTTP transport, browser emulation, and the protocol sections).
 */

/** The sub-section heading of each Author section where a group shows several panels. */
const RUNTIME_SUBSECTION_HEADINGS: Readonly<Record<RuntimeSettingsSectionId, string>> = {
  script_config: 'Script configuration',
  imported_source: 'Imported source runtime settings',
  runlogic: 'Run logic',
  pacing: 'Iteration pacing',
  think: 'Think time',
  http: 'HTTP transport',
  browser_emulation: 'Browser emulation',
  errors: 'Error handling',
  transaction_sla: 'Transaction SLAs',
  log: 'Logging',
  soap: 'SOAP',
  java_http: 'Java over HTTP',
  java_vuser: 'Java VUser',
  jms: 'JMS',
  kafka: 'Kafka',
  eventhubs: 'Event Hubs',
  websocket: 'WebSocket',
  grpc: 'gRPC',
  database: 'Database',
  network: 'Network',
  appium: 'Appium device',
  web_runtime: 'Web HTTP/HTML compatibility',
}

export interface ScriptRuntimeSettingsViewProps {
  debugContext?: DebugRuntimeContext
  baselineConfig?: ScriptConfig
  /** The saved script's goal config, so its transaction rules read as modified only when they differ. */
  baselineGoalConfig?: ScriptDefinition['goal_config']
  hideSave?: boolean
  editorMode?: RuntimeSettingsSurfaceMode
  /** Renders the outer wrapper as a <div> when hosted inside a parent <section aria-label="Runtime settings">. */
  omitSectionLandmark?: boolean
  activeHTTPTransportTab: HTTPTransportTabId
  activeSection: RuntimeSettingsSectionId
  canEditProtocol?: boolean
  draftScope?: string
  onSave?: () => void
  onOpenDataAlias?: (alias: string) => void
  onAddHTTPRuntimeAction?: (type: HTTPRuntimeActionType) => void
  onSelectHTTPTransportTab: (tab: HTTPTransportTabId) => void
  onSelectSection: (section: RuntimeSettingsSectionId) => void
  onSelectField?: (fieldPath: string | null) => void
  onActiveGroupChange?: (groupId: CanonicalRuntimeGroupId) => void
  onUpdateField?: (path: string, value: unknown) => void
  onUpdateProtocol?: (protocol: string) => void
  onUpdateScript?: (updater: (prev: ScriptDefinition) => ScriptDefinition) => void
  onFocusStep?: (phase: 'init' | 'action' | 'teardown', actionIndex: number) => void
  onNavigateConfigField?: (fieldPath: string) => void
  onOpenSourceMapping?: () => void
  saveDisabled?: boolean
  saveTitle?: string
  saving?: boolean
  script: ScriptDefinition
  /** Show the script's settings without changing them (Debug). */
  readOnly?: boolean
  /** The editor's upload of a device script's app file. */
  appUpload?: AppiumAppUpload
}

function ActiveGroupSync({ groupId, onActiveGroupChange }: { groupId: CanonicalRuntimeGroupId; onActiveGroupChange?: (groupId: CanonicalRuntimeGroupId) => void }) {
  useEffect(() => {
    onActiveGroupChange?.(groupId)
  }, [groupId, onActiveGroupChange])
  return null
}

function ReadOnlyFieldset({ readOnly, children }: { readOnly: boolean; children: ReactNode }) {
  return readOnly ? <fieldset disabled className="runtime-readonly-fieldset">{children}</fieldset> : <>{children}</>
}

export function ScriptRuntimeSettingsView({
  debugContext,
  baselineConfig,
  baselineGoalConfig,
  hideSave = false,
  editorMode,
  omitSectionLandmark = false,
  activeHTTPTransportTab,
  activeSection,
  canEditProtocol = false,
  draftScope,
  onSave = () => {},
  onOpenDataAlias,
  onAddHTTPRuntimeAction,
  onSelectHTTPTransportTab,
  onSelectSection,
  onSelectField,
  onActiveGroupChange,
  onUpdateField,
  onUpdateProtocol,
  onUpdateScript,
  onFocusStep,
  onNavigateConfigField,
  onOpenSourceMapping,
  saveDisabled = false,
  saveTitle,
  saving = false,
  script,
  readOnly = false,
  appUpload,
}: ScriptRuntimeSettingsViewProps) {
  // One search box (the canonical rail's) filters both the group pills and the
  // section list below them.
  const [search, setSearch] = useState('')
  const [modifiedOnly, setModifiedOnly] = useState(false)
  const [subcategoryGroupLock, setSubcategoryGroupLock] = useState<{
    groupId: CanonicalRuntimeGroupId
    section: RuntimeSettingsSectionId
    httpTransportTab?: HTTPTransportTabId
  } | null>(null)
  // The Script Editor's settings edit the saved script, so the view is in
  // author mode unless a caller names another; debugContext only feeds the
  // Current Debug options preview.
  const mode: RuntimeSettingsSurfaceMode = editorMode ?? 'author'
  const timingIssues = runtimeTimingIssueEntries(script.config)
  const ignoredSoapOnHttpNotice = hasIgnoredSoapConfigOnHttpScript(script.protocol, script.config)
  // Settings edits keep the step lists, so the walk reruns only when the steps change.
  const { init: initSteps, actions: actionSteps, teardown: teardownSteps } = script
  const webSocketSteps = useMemo(() => scriptUsesWebSocketSteps({ init: initSteps, actions: actionSteps, teardown: teardownSteps }), [initSteps, actionSteps, teardownSteps])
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
  const selectRuntimeSettingsSection = onSelectSection
  const setActiveHTTPTransportTab = onSelectHTTPTransportTab
  const updateField = (path: string, value: unknown) => {
    if (readOnly) return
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
    if (readOnly) return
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
  // A browser script has only the Playwright tab, which spans the groups: an
  // HTTP tab it was left on (connection, proxy) still names the group to show.
  const visibleHTTPTransportTabs = HTTP_TRANSPORT_TAB_OPTIONS.filter(tab => httpTransportTabIsAvailable(tab.id, script.protocol))
  const effectiveHTTPTransportTab: HTTPTransportTabId = capabilities.browser || visibleHTTPTransportTabs.some(tab => tab.id === activeHTTPTransportTab)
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

  const config = script.config
  const goalTransactionRules = script.goal_config?.transaction_rules
  // Which sections differ from the saved script, compared once per edit
  // rather than per section on every render.
  const modifiedCategoryIds = useMemo(() => {
    const transactionRules = goalTransactionRules || []
    const modified = new Set<string>()
    for (const category of RUNTIME_WORKSPACE_CATEGORIES) {
      const differs = category.id === 'imported_source'
        ? ['block_scheduling', 'action_sequence', 'blocks'].some(field => JSON.stringify(config.run_logic?.[field as keyof NonNullable<ScriptConfig['run_logic']>]) !== JSON.stringify(baselineConfig?.run_logic?.[field as keyof NonNullable<ScriptConfig['run_logic']>]))
        : category.fields.some(field => runtimeComparisonValue(config[field]) !== runtimeComparisonValue(baselineConfig?.[field]))
          || (category.id === 'errors' && (baselineConfig
            ? JSON.stringify(transactionRules) !== JSON.stringify(baselineGoalConfig?.transaction_rules || [])
            : transactionRules.length > 0))
      if (differs) modified.add(category.id)
    }
    return modified
  }, [config, goalTransactionRules, baselineConfig, baselineGoalConfig])
  const categoryModified = (category: typeof RUNTIME_WORKSPACE_CATEGORIES[number]) => modifiedCategoryIds.has(category.id)
  // A section matches the search by its own name, group and keywords, or by
  // the on-screen (catalog) label of a setting it holds.
  // An HTTP script edits WebSocket settings only once it has WebSocket steps,
  // so search (the rail's and the section filter's) offers them only then.
  const searchCatalogFields = catalogFieldsForScript(script.protocol, mode, { webSocketSteps })
  const categoryMatchesSearch = (category: typeof RUNTIME_WORKSPACE_CATEGORIES[number]) => {
    if (runtimeSearchMatches(search, category.label, category.group, category.fields.join(' '), RUNTIME_SEARCH_TERMS[category.id] || '')) return true
    return searchCatalogFields.some(field => {
      const location = getRuntimeFieldLocation(field.path, script.protocol)
      return location?.section === category.id && runtimeSearchMatches(search, field.path, field.label ?? '')
    })
  }
  const sectionShown = (section: RuntimeSettingsSectionId) => {
    const category = RUNTIME_WORKSPACE_CATEGORIES.find(candidate => candidate.id === section)
    if (!category) return false
    if (section === 'imported_source' && !hasImportedRuntimeFiles && !hasPreservedRunOrder) return false
    return categoryMatchesSearch(category) && (!modifiedOnly || categoryModified(category))
  }

  // A sub-section's heading says when its settings differ from the saved script.
  const sectionStatus = (section: RuntimeSettingsSectionId): string | null => {
    const category = RUNTIME_WORKSPACE_CATEGORIES.find(candidate => candidate.id === section)
    if (!category) return null
    if (section === 'imported_source') return hasImportedRuntimeFiles ? `${importedDispositionSummary.total} settings dispositioned` : 'Preserved run order'
    if (!categoryModified(category)) return null
    return baselineConfig ? 'Modified' : 'Configured'
  }

  // The canonical groups are the navigation: a group shows every panel that
  // holds its settings, one sub-section each, and a panel shared by several
  // groups (a protocol's own section) only its sub-groups for this group.
  const renderGroupBody = (groupId: CanonicalRuntimeGroupId) => {
    const group = getCanonicalRuntimeGroup(groupId)
    const groupPanels = getCanonicalGroupPanels(groupId, script.protocol, { webSocketSteps })
    const applicable = groupPanels.filter(panel => panel.section !== 'imported_source' || hasImportedRuntimeFiles || hasPreservedRunOrder)
    const pointers = getCanonicalGroupPanelPointers(groupId, script.protocol, mode, { webSocketSteps })
    const panels = applicable.filter(panel => sectionShown(panel.section))
    const sections = [...new Set(panels.map(panel => panel.section))]
    const httpTabs = panels.filter(panel => panel.section === 'http' && panel.httpTransportTab).map(panel => panel.httpTransportTab!)
    const sectionIsActive = (section: RuntimeSettingsSectionId) => sections.includes(section)
    // One sub-section heading per panel; a group with one panel needs none.
    const headed = applicable.length > 1
    // Each timing issue shows in the sub-section whose fields it is about, and
    // the heading counts only this group's issues.
    const sectionTimingIssues = (section: RuntimeSettingsSectionId) => timingIssues.filter(issue => issue.section === section)
    const groupTimingIssueCount = sections.reduce((count, section) => count + sectionTimingIssues(section).length, 0)
    const samePanel = (left: RuntimeFieldLocation, right: RuntimeFieldLocation) =>
      left.section === right.section && (left.section !== 'http' || left.httpTransportTab === right.httpTransportTab)
    const panelKey = (panel: RuntimeFieldLocation) =>
      panel.httpTransportTab ? `${panel.section}-${panel.httpTransportTab}` : panel.section
    const panelLabel = (panel: RuntimeFieldLocation): string => {
      if (panel.section === 'http' && panel.httpTransportTab) return HTTP_TRANSPORT_PANEL_HEADINGS[panel.httpTransportTab]
      if (panel.section === 'jms') return formatScriptProtocolLabel(script.protocol)
      return RUNTIME_SUBSECTION_HEADINGS[panel.section]
    }
    const panelMatchesSearch = (panel: RuntimeFieldLocation): boolean => {
      const query = search.trim()
      if (!query) return true
      if (runtimeSearchMatches(query, panelLabel(panel))) return true
      const matchedCatalog = searchCatalogFields.some(field => {
        const location = getRuntimeFieldLocation(field.path, script.protocol, { webSocketSteps })
        return Boolean(location && samePanel(location, panel) && runtimeSearchMatches(query, field.path, field.label ?? ''))
      })
      if (matchedCatalog) return true
      if (panel.section === 'http') return false
      const category = RUNTIME_WORKSPACE_CATEGORIES.find(candidate => candidate.id === panel.section)
      return Boolean(category && categoryMatchesSearch(category))
    }
    const defaultDestination = getCanonicalGroupDestination(groupId, script.protocol)
    const currentLocation: RuntimeFieldLocation = activeSection === 'http'
      ? { section: 'http', httpTransportTab: effectiveHTTPTransportTab }
      : { section: activeSection }
    const baseSelectedPanel = panels.length > 0
      ? panels.find(panel => samePanel(panel, currentLocation))
        ?? panels.find(panel => panel.section === activeSection && !panel.httpTransportTab)
        ?? panels.find(panel => samePanel(panel, defaultDestination))
        ?? panels[0]
      : undefined
    const selectedPanel = baseSelectedPanel && search.trim() && !panelMatchesSearch(baseSelectedPanel)
      ? panels.find(panelMatchesSearch) ?? baseSelectedPanel
      : baseSelectedPanel
    const useVerticalSubcategories = panels.length > 1 && selectedPanel !== undefined
    const selectSubcategory = (panel: RuntimeFieldLocation) => {
      setSubcategoryGroupLock({
        groupId,
        section: panel.section,
        httpTransportTab: panel.httpTransportTab,
      })
      onSelectField?.(null)
      selectRuntimeSettingsSection(panel.section)
      if (panel.httpTransportTab) setActiveHTTPTransportTab(panel.httpTransportTab)
    }
    const handleDetailInteraction = (target: EventTarget | null) => {
      if (!onSelectField || !(target instanceof Element)) return
      if (target.closest('.runtime-subcategory-tablist, .runtime-group-pointer, .runtime-field-evidence')) {
        return
      }
      const tagged = target.closest('[data-catalog-path], [data-override-path]')
      if (tagged) {
        const rawPath = tagged.getAttribute('data-catalog-path') ?? tagged.getAttribute('data-override-path') ?? ''
        if (rawPath === 'protocol' || rawPath === 'version') {
          onSelectField(rawPath)
          return
        }
        const field = runtimeConfigField(rawPath)
        onSelectField(field ? field.path : null)
        return
      }
      if (target.closest('input, select, textarea, button, [role="radio"], [role="checkbox"], [role="switch"]')) {
        onSelectField(null)
      }
    }
    const subsection = (section: RuntimeSettingsSectionId, body: ReactNode, isHidden = false) => {
      const subsectionTitle = section === 'jms' ? formatScriptProtocolLabel(script.protocol) : RUNTIME_SUBSECTION_HEADINGS[section]
      const statusText = headed ? sectionStatus(section) : undefined
      return (
        <section
          key={section}
          className="runtime-group-subsection"
          data-runtime-section={section}
          aria-labelledby={section !== 'http' ? `runtime-subsection-${section}` : undefined}
          hidden={isHidden || undefined}
        >
          {section !== 'http' && (
            <h4
              id={`runtime-subsection-${section}`}
              className={headed ? `runtime-group-subsection-heading${useVerticalSubcategories && !statusText ? ' sr-only' : ''}` : 'sr-only'}
            >
              {useVerticalSubcategories && statusText ? <span className="sr-only">{subsectionTitle}</span> : subsectionTitle}
              {statusText && <span className="repository-status-pill runtime-subsection-status" data-testid={`runtime-subsection-status-${section}`}>{statusText}</span>}
            </h4>
          )}
          {sectionTimingIssues(section).length > 0 && (
            <ul className="runtime-timing-issues" role="alert" data-testid={`runtime-timing-issues-${section}`}>
              {sectionTimingIssues(section).map(issue => <li key={issue.message}>{issue.message}</li>)}
            </ul>
          )}
          {body}
        </section>
      )
    }
    const sectionProps = { script, sectionIsActive, onSelectSection: selectRuntimeSettingsSection, onUpdateField: updateField }
    const renderSection = (section: RuntimeSettingsSectionId): ReactNode => {
      switch (section) {
        case 'script_config':
          return <ScriptConfigRuntimeSection {...sectionProps} canEditProtocol={canEditProtocol} onUpdateProtocol={updateProtocol} onOpenDataAlias={onOpenDataAlias} />
        case 'imported_source':
          return (
            <ImportedSourceRuntimeSection
              key={script.id || script.name}
              sectionIsActive={sectionIsActive}
              onSelectSection={selectRuntimeSettingsSection}
              importedRuntimeFileNames={importedRuntimeFileNames}
              importedRuntimeFiles={importedRuntimeFiles}
              importedRuntimeDispositions={importedRuntimeDispositions}
              importedDispositionSummary={importedDispositionSummary}
              runLogic={script.config.run_logic}
              onNavigateConfigField={onNavigateConfigField}
              onOpenSourceMapping={onOpenSourceMapping}
            />
          )
        case 'think': return <ThinkTimeRuntimeSection {...sectionProps} draftScope={draftScope} readOnly={readOnly} onFocusStep={onFocusStep} />
        case 'pacing': return <PacingRuntimeSection {...sectionProps} />
        case 'runlogic': return <RunLogicRuntimeSection {...sectionProps} />
        case 'errors': return <ErrorHandlingRuntimeSection {...sectionProps} />
        case 'transaction_sla': return <TransactionSlaRuntimeSection {...sectionProps} />
        case 'log': return <LoggingRuntimeSection {...sectionProps} />
        case 'jms': return isJmsScript ? <JmsRuntimeSection {...sectionProps} /> : null
        case 'kafka': return isKafkaScript ? <KafkaRuntimeSection {...sectionProps} /> : null
        case 'eventhubs': return isEventHubsScript ? <EventHubsRuntimeSection {...sectionProps} /> : null
        case 'websocket': return hasWebSocketSettings ? <WebSocketRuntimeSection {...sectionProps} /> : null
        case 'grpc': return isGrpcScript ? <GrpcRuntimeSection {...sectionProps} /> : null
        case 'database': return isDatabaseScript ? <DatabaseRuntimeSection {...sectionProps} /> : null
        case 'network': return isNetworkScript ? <NetworkRuntimeSection {...sectionProps} /> : null
        case 'appium': return isAppiumScript ? <AppiumRuntimeSection {...sectionProps} appUpload={appUpload} /> : null
        case 'http':
          return isHttpTransportScript
            ? (
              <HttpTransportRuntimeSection
                {...sectionProps}
                httpTransportTabs={httpTabs}
                activeHttpTransportTab={useVerticalSubcategories && selectedPanel.section === 'http' ? selectedPanel.httpTransportTab : undefined}
                hidePersistentSummary={selectedPanel?.section === 'http' && selectedPanel.httpTransportTab === 'request_defaults'}
                onAddHTTPRuntimeAction={readOnly ? undefined : onAddHTTPRuntimeAction}
              />
            )
            : null
        case 'browser_emulation':
          return supportsBrowserEmulation
            ? <BrowserEmulationRuntimeSection {...sectionProps} onSelectHTTPTransportTab={setActiveHTTPTransportTab} />
            : null
        case 'soap': return isSoapScript ? <SoapRuntimeSection {...sectionProps} /> : null
        case 'java_http': return isJavaHttpScript ? <JavaHTTPRuntimeSection {...sectionProps} /> : null
        case 'java_vuser': return isJavaVuserScript ? <JavaVuserRuntimeSection {...sectionProps} /> : null
        case 'web_runtime':
          return isHttpTransportScript
            ? (
              <WebRuntimeCompatibilitySection
                {...sectionProps}
                httpProxyMode={httpProxyMode}
                httpProxySummary={httpProxySummary}
                onOpenCanonicalProxy={() => {
                  selectRuntimeSettingsSection('http')
                  setActiveHTTPTransportTab('proxy')
                }}
              />
            )
            : null
        default:
          return null
      }
    }
    const evidenceFields = [...new Set(sections.flatMap(section => RUNTIME_WORKSPACE_CATEGORIES.find(category => category.id === section)?.fields ?? []))]
    const groupContent = (
      <ReadOnlyFieldset readOnly={readOnly}>
        <CanonicalGroupFilterContext.Provider value={groupId}>
          {sections.map(section =>
            subsection(section, renderSection(section), useVerticalSubcategories && section !== selectedPanel.section),
          )}
        </CanonicalGroupFilterContext.Provider>
      </ReadOnlyFieldset>
    )
    return (
      <div
        className="runtime-settings-detail"
        role="group"
        aria-labelledby="runtime-settings-active-heading"
        data-active-canonical-group={groupId}
        onFocusCapture={event => handleDetailInteraction(event.target)}
        onClickCapture={event => handleDetailInteraction(event.target)}
      >
        <h3 id="runtime-settings-active-heading" className="runtime-active-heading">
          {group.label}
          {groupTimingIssueCount > 0 && <span className="runtime-settings-heading-issues">{` · ${groupTimingIssueCount} timing ${groupTimingIssueCount === 1 ? 'issue' : 'issues'}`}</span>}
        </h3>
        {applicable.length === 0 && pointers.length === 0 && (
          <p className="runtime-settings-empty" role="status" data-testid="runtime-settings-group-empty">
            No {group.label.toLowerCase()} settings apply to {formatScriptProtocolLabel(script.protocol)} scripts.
          </p>
        )}
        {applicable.length > 0 && panels.length === 0 && (
          <p className="runtime-settings-empty" role="status" data-testid="runtime-settings-group-filtered">
            No settings in this group match. Clear the search or turn off Modified only.
          </p>
        )}
        {useVerticalSubcategories ? (
          <div className="runtime-subcategory-layout" data-testid="runtime-subcategory-layout">
            <TabList
              aria-orientation="vertical"
              aria-label={`${group.label} subcategories`}
              className="runtime-subcategory-tablist"
            >
              {panels.map(panel => {
                const key = panelKey(panel)
                const isSelected = samePanel(panel, selectedPanel)
                return (
                  <button
                    key={key}
                    id={`runtime-subcategory-tab-${groupId}-${key}`}
                    type="button"
                    role="tab"
                    className="runtime-subcategory-tab"
                    aria-controls={`runtime-subcategory-panel-${groupId}`}
                    aria-selected={isSelected}
                    tabIndex={isSelected ? 0 : -1}
                    onClick={() => selectSubcategory(panel)}
                  >
                    {panelLabel(panel)}
                  </button>
                )
              })}
            </TabList>
            <div
              role="tabpanel"
              id={`runtime-subcategory-panel-${groupId}`}
              aria-labelledby={`runtime-subcategory-tab-${groupId}-${panelKey(selectedPanel)}`}
              className="runtime-subcategory-panel"
            >
              {groupContent}
            </div>
          </div>
        ) : groupContent}
        {pointers.map(pointer => {
          const label = pointer.section === 'http' && pointer.httpTransportTab ? HTTP_TRANSPORT_PANEL_HEADINGS[pointer.httpTransportTab] : RUNTIME_SUBSECTION_HEADINGS[pointer.section]
          const home = getCanonicalRuntimeGroup(getCanonicalGroupForSection(pointer.section, pointer.httpTransportTab))
          return (
            <p key={`${pointer.section}:${pointer.httpTransportTab ?? ''}`} className="runtime-group-pointer form-hint" data-testid={`runtime-group-pointer-${pointer.section}${pointer.httpTransportTab ? `-${pointer.httpTransportTab}` : ''}`}>
              {label} settings of this group are kept together under{' '}
              <button type="button" className="link-button" onClick={() => {
                selectRuntimeSettingsSection(pointer.section)
                if (pointer.httpTransportTab) setActiveHTTPTransportTab(pointer.httpTransportTab)
              }}>{home.label}</button>.
            </p>
          )
        })}
        {evidenceFields.length > 0 && (
          <RuntimeFieldEvidence script={script} baseline={baselineConfig} fields={evidenceFields} sectionId={sections[0] ?? activeSection} sectionLabel={group.label} readOnly={readOnly} />
        )}
      </div>
    )
  }

  const workspaceContent = (groupId: CanonicalRuntimeGroupId) => (
    <>
  <h2 className="sr-only">Runtime settings</h2>
  {!(hideSave || readOnly) && <div className="center-document-header runtime-settings-save-header">
    <div className="runtime-settings-header-actions">
      <button type="button" className="btn btn-primary" onClick={handleSave} disabled={saveScriptDisabled} title={saveScriptTitle}>
        {saving ? 'Saving…' : 'Save script'}
      </button>
    </div>
  </div>}
  <RuntimeContextSummary script={script} debug={debugContext} readOnly={readOnly}>
    {editorMode === 'debug' ? (
      <label className="checkbox-label runtime-settings-modified-toggle"><input type="checkbox" checked={modifiedOnly} onChange={event => setModifiedOnly(event.target.checked)} />Modified only</label>
    ) : null}
  </RuntimeContextSummary>
  {ignoredSoapOnHttpNotice && (
    <div className="parameter-empty-state" role="status" data-testid="http-ignored-soap-config-notice">
      Read-only diagnostic: config.soap is present on this HTTP script, but SOAP envelope, WS-Security, and fault settings are ignored when script.protocol is http.
    </div>
  )}
  <div className="runtime-settings-grid runtime-settings-grid-grouped">
    {renderGroupBody(groupId)}
  </div>
    </>
  )

  const workspaceBody = (groupId: CanonicalRuntimeGroupId) => (
    omitSectionLandmark || editorMode === 'debug' ? (
      <div className="center-document runtime-settings config-panel center-document-runtime" style={{ padding: 0 }}>
        <ActiveGroupSync groupId={groupId} onActiveGroupChange={onActiveGroupChange} />
        {workspaceContent(groupId)}
      </div>
    ) : (
      <section className="center-document runtime-settings config-panel center-document-runtime" style={{ padding: 0 }} aria-label="Runtime settings">
        <ActiveGroupSync groupId={groupId} onActiveGroupChange={onActiveGroupChange} />
        {workspaceContent(groupId)}
      </section>
    )
  )

  const lockedGroupId = subcategoryGroupLock
    && subcategoryGroupLock.section === activeSection
    && (activeSection !== 'http' || !subcategoryGroupLock.httpTransportTab || subcategoryGroupLock.httpTransportTab === effectiveHTTPTransportTab)
    ? subcategoryGroupLock.groupId
    : undefined

  return (
    <RuntimeSettingsEditor
      mode={editorMode ?? 'author'}
      catalogFields={searchCatalogFields}
      search={search}
      onSearchChange={setSearch}
      protocol={script.protocol}
      script={script}
      activeGroupId={lockedGroupId}
      trailingControl={editorMode !== 'debug' ? (
        <label className="checkbox-label runtime-settings-modified-toggle"><input type="checkbox" checked={modifiedOnly} onChange={event => setModifiedOnly(event.target.checked)} />Modified only</label>
      ) : undefined}
      onSelectGroup={() => {
        setSubcategoryGroupLock(null)
        onSelectField?.(null)
      }}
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
