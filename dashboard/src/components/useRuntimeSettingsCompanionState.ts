import { useCallback, useEffect, useRef, useState } from 'react'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'

export type RuntimeSettingsCompanionTab = 'help' | 'agent'
export type AuthorCompanionMode = 'primary' | 'help' | 'agent'
export type RuntimeCompanionWorkspaceMode = 'author' | 'debug'

export interface RuntimeAgentPromptSeed {
  nonce: number
  text: string
}

export interface CompanionPromptTarget {
  authorTabId?: string
  onSelectTab?: (tab: 'agent') => void
}

/**
 * Tracks the currently inspected runtime setting field, active group per
 * Author/Debug workbench, active companion tab across Author center tabs, and
 * pending Agent prompt seed, clearing stale state when switching scripts.
 */
export function useRuntimeSettingsCompanionState(
  resetKey: string,
  isActive: boolean,
  workspaceMode: RuntimeCompanionWorkspaceMode = 'author',
) {
  const [selectedFieldPaths, setSelectedFieldPaths] = useState<Partial<Record<RuntimeCompanionWorkspaceMode, string | null>>>({})
  const [activeGroupIds, setActiveGroupIds] = useState<Partial<Record<RuntimeCompanionWorkspaceMode, CanonicalRuntimeGroupId | undefined>>>({})
  const [activeTab, setActiveTabState] = useState<RuntimeSettingsCompanionTab>('help')
  const [authorMode, setAuthorModeState] = useState<AuthorCompanionMode>('primary')
  const [pendingPromptSeed, setPendingPromptSeed] = useState<RuntimeAgentPromptSeed | null>(null)
  const previousResetKeyRef = useRef(resetKey)
  const seedNonceRef = useRef(0)

  useEffect(() => {
    if (previousResetKeyRef.current !== resetKey) {
      previousResetKeyRef.current = resetKey
      setSelectedFieldPaths({})
      setActiveGroupIds({})
      setActiveTabState('help')
      setAuthorModeState('primary')
      setPendingPromptSeed(null)
    }
  }, [resetKey])

  useEffect(() => {
    if (!isActive) {
      setSelectedFieldPaths(previous => (previous[workspaceMode] == null ? previous : { ...previous, [workspaceMode]: null }))
    }
  }, [isActive, workspaceMode])

  const setAuthorSelectedFieldPath = useCallback((path: string | null) => {
    setSelectedFieldPaths(previous => (previous.author === path ? previous : { ...previous, author: path }))
  }, [])

  const setDebugSelectedFieldPath = useCallback((path: string | null) => {
    setSelectedFieldPaths(previous => (previous.debug === path ? previous : { ...previous, debug: path }))
  }, [])

  const clearAuthorSelectedField = useCallback(() => setAuthorSelectedFieldPath(null), [setAuthorSelectedFieldPath])
  const clearDebugSelectedField = useCallback(() => setDebugSelectedFieldPath(null), [setDebugSelectedFieldPath])

  const setAuthorActiveGroupId = useCallback((groupId: CanonicalRuntimeGroupId | undefined) => {
    setActiveGroupIds(previous => (previous.author === groupId ? previous : { ...previous, author: groupId }))
  }, [])

  const setDebugActiveGroupId = useCallback((groupId: CanonicalRuntimeGroupId | undefined) => {
    setActiveGroupIds(previous => (previous.debug === groupId ? previous : { ...previous, debug: groupId }))
  }, [])

  const authorSelectedFieldPath = selectedFieldPaths.author ?? null
  const debugSelectedFieldPath = selectedFieldPaths.debug ?? null
  const authorActiveGroupId = activeGroupIds.author
  const debugActiveGroupId = activeGroupIds.debug

  const selectedFieldPath = workspaceMode === 'debug' ? debugSelectedFieldPath : authorSelectedFieldPath
  const setSelectedFieldPath = workspaceMode === 'debug' ? setDebugSelectedFieldPath : setAuthorSelectedFieldPath
  const clearSelectedField = workspaceMode === 'debug' ? clearDebugSelectedField : clearAuthorSelectedField
  const activeGroupId = workspaceMode === 'debug' ? debugActiveGroupId : authorActiveGroupId
  const setActiveGroupId = workspaceMode === 'debug' ? setDebugActiveGroupId : setAuthorActiveGroupId

  const setActiveTab = useCallback((nextTab: RuntimeSettingsCompanionTab) => {
    setActiveTabState(nextTab)
    setAuthorModeState(previous => (previous === 'primary' ? previous : nextTab))
  }, [])

  const setAuthorMode = useCallback((mode: AuthorCompanionMode) => {
    setAuthorModeState(mode)
    if (mode === 'help' || mode === 'agent') {
      setActiveTabState(mode)
    }
  }, [])

  const askAgentAboutItem = useCallback((promptText: string, target?: CompanionPromptTarget) => {
    if (target?.onSelectTab) {
      target.onSelectTab('agent')
    } else if (target?.authorTabId === 'runtime-settings') {
      setActiveTabState('agent')
      setAuthorModeState(previous => (previous === 'help' ? 'agent' : previous))
    } else if (target?.authorTabId) {
      setAuthorModeState('agent')
      setActiveTabState('agent')
    } else {
      setActiveTabState('agent')
    }
    seedNonceRef.current += 1
    setPendingPromptSeed({ nonce: seedNonceRef.current, text: promptText })
  }, [])

  const askAgentAboutSetting = useCallback((promptText: string) => {
    askAgentAboutItem(promptText, { authorTabId: 'runtime-settings' })
  }, [askAgentAboutItem])

  return {
    selectedFieldPath,
    setSelectedFieldPath,
    clearSelectedField,
    authorSelectedFieldPath,
    setAuthorSelectedFieldPath,
    clearAuthorSelectedField,
    debugSelectedFieldPath,
    setDebugSelectedFieldPath,
    clearDebugSelectedField,
    activeGroupId,
    setActiveGroupId,
    authorActiveGroupId,
    setAuthorActiveGroupId,
    debugActiveGroupId,
    setDebugActiveGroupId,
    activeTab,
    setActiveTab,
    authorMode,
    setAuthorMode,
    pendingPromptSeed,
    askAgentAboutSetting,
    askAgentAboutItem,
  }
}
