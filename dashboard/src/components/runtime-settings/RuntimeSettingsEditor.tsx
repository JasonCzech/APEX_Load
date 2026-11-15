import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { ScriptConfig, ScriptDefinition } from '../../types/scripts'
import type { DebugRuntimeContext } from '../RuntimeContextSummary'
import type {
  HTTPTransportTabId,
  RuntimeSettingsSectionId,
} from '../scriptEditorRuntimeSettingsModel'
import ScriptRuntimeSettingsView from '../ScriptRuntimeSettingsView'
import { scriptUsesWebSocketSteps } from '../runtimeSettingsModel'
import {
  catalogFieldsForProtocol,
  getCanonicalGroupDestinationForPaths,
  getCanonicalGroupForSection,
  isLocationInCanonicalGroup,
  isSharedRuntimePanel,
  normalizeRuntimeProtocol,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupId,
  type RuntimeFieldLocation,
  type RuntimeSettingsEditorMode,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'
import { CanonicalRuntimeGroupRail } from './CanonicalRuntimeGroupRail'
import { focusRuntimeSettingControl, scrollToCanonicalGroupBlock } from './focusRuntimeSettingControl'

export interface RuntimeSettingsEditorProps {
  mode?: RuntimeSettingsEditorMode
  protocol?: string
  script?: ScriptDefinition
  config?: ScriptConfig
  baselineConfig?: ScriptConfig
  debugContext?: DebugRuntimeContext
  activeGroupId?: CanonicalRuntimeGroupId
  onSelectGroup?: (groupId: CanonicalRuntimeGroupId) => void
  activeSection?: RuntimeSettingsSectionId
  onSelectSection?: (section: RuntimeSettingsSectionId) => void
  activeHTTPTransportTab?: HTTPTransportTabId
  onSelectHTTPTransportTab?: (tab: HTTPTransportTabId) => void
  onUpdateScript?: (updater: (prev: ScriptDefinition) => ScriptDefinition) => void
  onChangeConfig?: (updater: (prev: ScriptConfig) => ScriptConfig) => void
  hideSave?: boolean
  onSave?: () => void
  saveDisabled?: boolean
  saveTitle?: string
  saving?: boolean
  /**
   * Catalog fields that refine search and provenance grouping; defaults to the
   * generated catalog rows for the protocol and mode.
   */
  catalogFields?: readonly CanonicalCatalogFieldRef[]
  /**
   * The one settings search: it filters the group rail here and the Author
   * view's section list. Controlled when given; otherwise the editor keeps it.
   */
  search?: string
  onSearchChange?: (search: string) => void
  /** Effective-value provenance by config path, shown as legend and per-group badges in debug and scenario modes. */
  provenance?: Readonly<Record<string, RuntimeValueProvenance>>
  /** The only fields the rail search may hit, when the children render a subset (debug session overrides). */
  searchFields?: readonly CanonicalCatalogFieldRef[]
  children?: ReactNode
}

export function RuntimeSettingsEditor({
  mode = 'author',
  protocol,
  script,
  config,
  baselineConfig,
  debugContext,
  activeGroupId,
  onSelectGroup,
  activeSection,
  onSelectSection,
  activeHTTPTransportTab,
  onSelectHTTPTransportTab,
  onUpdateScript,
  onChangeConfig,
  hideSave = true,
  onSave,
  saveDisabled = false,
  saveTitle,
  saving = false,
  catalogFields,
  search: searchProp,
  onSearchChange,
  provenance,
  searchFields,
  children,
}: RuntimeSettingsEditorProps) {
  const effectiveProtocol = normalizeRuntimeProtocol(protocol || script?.protocol)
  const railCatalogFields = useMemo(
    () => catalogFields ?? catalogFieldsForProtocol(effectiveProtocol, mode),
    [catalogFields, effectiveProtocol, mode],
  )
  const [internalSection, setInternalSection] = useState<RuntimeSettingsSectionId>('script_config')
  const [internalHttpTab, setInternalHttpTab] = useState<HTTPTransportTabId>('request_defaults')

  const currentSection = activeSection ?? internalSection
  const currentHttpTab = activeHTTPTransportTab ?? internalHttpTab
  // The pill the user last clicked, with the panel it opened. A section
  // shared by two groups (soap: envelope and WS-Security), or a panel reached
  // through a search hit or override in another group's tab (Max redirects on
  // the Connection tab), keeps the clicked pill active until the user moves.
  const [pinnedGroup, setPinnedGroup] = useState<({ groupId: CanonicalRuntimeGroupId } & RuntimeFieldLocation) | null>(null)
  const [ownSearch, setOwnSearch] = useState('')
  const search = searchProp ?? ownSearch
  const setSearch = (next: string) => {
    if (searchProp === undefined) setOwnSearch(next)
    onSearchChange?.(next)
  }

  const derivedGroupId = useMemo(
    () => getCanonicalGroupForSection(currentSection, currentHttpTab),
    [currentSection, currentHttpTab],
  )
  const pinnedGroupId =
    pinnedGroup &&
    pinnedGroup.section === currentSection &&
    (isLocationInCanonicalGroup(pinnedGroup.groupId, currentSection, currentHttpTab) ||
      currentSection !== 'http' ||
      pinnedGroup.httpTransportTab === currentHttpTab)
      ? pinnedGroup.groupId
      : null
  // The pin lasts only until the user moves: once its panel has been shown,
  // moving to any other section or tab clears it, so coming back later shows
  // the derived group rather than the old pin.
  const pinReachedRef = useRef(false)
  useEffect(() => {
    if (!pinnedGroup) return
    if (pinnedGroupId !== null) {
      pinReachedRef.current = true
    } else if (pinReachedRef.current) {
      pinReachedRef.current = false
      setPinnedGroup(null)
    }
  }, [pinnedGroup, pinnedGroupId])
  const currentGroupId = activeGroupId ?? pinnedGroupId ?? derivedGroupId
  // The paths a clicked pill stood for; once their panel renders, the first
  // one's control takes focus.
  const [pendingFocusPaths, setPendingFocusPaths] = useState<string[] | null>(null)
  const editorRootRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!pendingFocusPaths) return
    focusRuntimeSettingControl(editorRootRef.current, pendingFocusPaths)
    setPendingFocusPaths(null)
  }, [pendingFocusPaths])
  // A pill that opens a section shared by several groups (a protocol's own
  // section) with no field to focus brings that group's sub-group into view.
  const [pendingFocusGroup, setPendingFocusGroup] = useState<CanonicalRuntimeGroupId | null>(null)
  useEffect(() => {
    if (!pendingFocusGroup) return
    scrollToCanonicalGroupBlock(editorRootRef.current, pendingFocusGroup)
    setPendingFocusGroup(null)
  }, [pendingFocusGroup])
  const handleSelectSection = (nextSection: RuntimeSettingsSectionId) => {
    if (onSelectSection) {
      onSelectSection(nextSection)
    } else {
      setInternalSection(nextSection)
    }
  }

  const handleSelectHttpTab = (nextTab: HTTPTransportTabId) => {
    if (onSelectHTTPTransportTab) {
      onSelectHTTPTransportTab(nextTab)
    } else {
      setInternalHttpTab(nextTab)
    }
  }

  const handleSelectCanonicalGroup = (groupId: CanonicalRuntimeGroupId, focusPaths: string[]) => {
    onSelectGroup?.(groupId)
    const destination = getCanonicalGroupDestinationForPaths(groupId, effectiveProtocol, focusPaths, { webSocketSteps: scriptUsesWebSocketSteps(script) })
    pinReachedRef.current = false
    setPinnedGroup({ groupId, ...destination })
    setPendingFocusPaths(focusPaths.length > 0 ? focusPaths : null)
    setPendingFocusGroup(focusPaths.length === 0 && isSharedRuntimePanel(destination) ? groupId : null)
    handleSelectSection(destination.section)
    if (destination.httpTransportTab) {
      handleSelectHttpTab(destination.httpTransportTab)
    }
  }

  const resolvedScript = useMemo<ScriptDefinition>(() => {
    if (script) {
      return script
    }
    return {
      name: 'Runtime configuration',
      version: '1.0.0',
      protocol: effectiveProtocol,
      config: config ?? { base_url: '' },
      actions: [],
    }
  }, [script, effectiveProtocol, config])

  const handleUpdateScript = (updater: (prev: ScriptDefinition) => ScriptDefinition) => {
    if (onUpdateScript) {
      onUpdateScript(updater)
      return
    }
    if (onChangeConfig) {
      onChangeConfig(prevConfig => {
        const nextScript = updater({
          ...resolvedScript,
          config: prevConfig,
        })
        return nextScript.config
      })
    }
  }

  return (
    <div
      ref={editorRootRef}
      className="runtime-settings-editor"
      data-testid="runtime-settings-editor"
      data-runtime-editor-mode={mode}
      data-runtime-protocol={effectiveProtocol}
    >
      <CanonicalRuntimeGroupRail
        mode={mode}
        protocol={effectiveProtocol}
        currentGroupId={currentGroupId}
        search={search}
        onSearchChange={setSearch}
        onSelectGroup={handleSelectCanonicalGroup}
        catalogFields={railCatalogFields}
        provenance={provenance}
        searchFields={searchFields}
      />
      {children ? (
        children
      ) : (
        <ScriptRuntimeSettingsView
          embeddedInCanonicalEditor
          editorMode={mode}
          search={search}
          activeSection={currentSection}
          activeHTTPTransportTab={currentHttpTab}
          baselineConfig={baselineConfig}
          debugContext={debugContext}
          hideSave={hideSave}
          onSave={onSave ?? (() => {})}
          onSelectHTTPTransportTab={handleSelectHttpTab}
          onSelectSection={handleSelectSection}
          onUpdateScript={handleUpdateScript}
          saveDisabled={saveDisabled}
          saveTitle={saveTitle}
          saving={saving}
          script={resolvedScript}
        />
      )}
    </div>
  )
}

export default RuntimeSettingsEditor
