import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { ScriptDefinition } from '../../types/scripts'
import type {
  HTTPTransportTabId,
  RuntimeSettingsSectionId,
} from '../scriptEditorRuntimeSettingsModel'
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
  type RuntimeSettingsSurfaceMode,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'
import { CanonicalRuntimeGroupRail } from './CanonicalRuntimeGroupRail'
import { focusRuntimeSettingControl, scrollToCanonicalGroupBlock } from './focusRuntimeSettingControl'
import { useCanonicalGroupPin } from './useCanonicalGroupPin'

// The canonical runtime settings shell: the group rail above the body a
// surface renders as children (the Author view wraps itself in it and shows
// the selected group's settings; the debugger passes its session override
// fields). Selecting a pill moves the body to the group, and to the section,
// HTTP tab and field the pill's settings live in.

export interface RuntimeSettingsEditorProps {
  mode?: RuntimeSettingsSurfaceMode
  protocol?: string
  script?: ScriptDefinition
  activeGroupId?: CanonicalRuntimeGroupId
  onSelectGroup?: (groupId: CanonicalRuntimeGroupId) => void
  activeSection?: RuntimeSettingsSectionId
  onSelectSection?: (section: RuntimeSettingsSectionId) => void
  activeHTTPTransportTab?: HTTPTransportTabId
  onSelectHTTPTransportTab?: (tab: HTTPTransportTabId) => void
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
  /** Optional control placed at the trailing edge of the canonical rail search bar. */
  trailingControl?: ReactNode
  /**
   * The surface's own settings body, shown under the rail; a function receives
   * the canonical group on screen, so the body can show that group's settings.
   */
  children: ReactNode | ((groupId: CanonicalRuntimeGroupId) => ReactNode)
}

export function RuntimeSettingsEditor({
  mode = 'author',
  protocol,
  script,
  activeGroupId,
  onSelectGroup,
  activeSection,
  onSelectSection,
  activeHTTPTransportTab,
  onSelectHTTPTransportTab,
  catalogFields,
  search: searchProp,
  onSearchChange,
  provenance,
  searchFields,
  trailingControl,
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
  // shared by two groups, or a panel reached through a search hit or override
  // in another group's tab (Max redirects on the Connection tab), keeps the
  // clicked pill active until the user moves.
  const groupPin = useCanonicalGroupPin<RuntimeFieldLocation>()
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
  const pinnedGroupId = groupPin.pinnedGroup((pinned, groupId) =>
    isLocationInCanonicalGroup(groupId, currentSection, currentHttpTab) ||
    (pinned.section === currentSection &&
      (currentSection !== 'http' || pinned.httpTransportTab === currentHttpTab)))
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
    groupPin.pinGroup(groupId, destination)
    setPendingFocusPaths(focusPaths.length > 0 ? focusPaths : null)
    setPendingFocusGroup(focusPaths.length === 0 && isSharedRuntimePanel(destination) ? groupId : null)
    handleSelectSection(destination.section)
    if (destination.httpTransportTab) {
      handleSelectHttpTab(destination.httpTransportTab)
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
        compact={mode === 'author'}
        protocol={effectiveProtocol}
        currentGroupId={currentGroupId}
        search={search}
        onSearchChange={setSearch}
        onSelectGroup={handleSelectCanonicalGroup}
        catalogFields={railCatalogFields}
        provenance={provenance}
        searchFields={searchFields}
        trailingControl={trailingControl}
      />
      {typeof children === 'function' ? children(currentGroupId) : children}
    </div>
  )
}

export default RuntimeSettingsEditor
