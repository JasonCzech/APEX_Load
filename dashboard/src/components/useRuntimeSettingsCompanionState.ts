import { useCallback, useEffect, useRef, useState } from 'react'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'

export type RuntimeSettingsCompanionTab = 'help' | 'agent'
export type AuthorCompanionMode = 'primary' | 'help' | 'agent'

export interface RuntimeAgentPromptSeed {
  nonce: number
  text: string
}

export interface CompanionPromptTarget {
  authorTabId?: string
  onSelectTab?: (tab: 'agent') => void
}

/**
 * Tracks the currently inspected runtime setting field, active companion tab
 * across Author center tabs, and pending Agent prompt seed, clearing stale state
 * when switching scripts.
 */
export function useRuntimeSettingsCompanionState(resetKey: string, isActive: boolean) {
  const [selectedFieldPath, setSelectedFieldPath] = useState<string | null>(null)
  const [activeGroupId, setActiveGroupId] = useState<CanonicalRuntimeGroupId | undefined>(undefined)
  const [activeTab, setActiveTab] = useState<RuntimeSettingsCompanionTab>('help')
  const [authorModes, setAuthorModes] = useState<Partial<Record<string, AuthorCompanionMode>>>({})
  const [pendingPromptSeed, setPendingPromptSeed] = useState<RuntimeAgentPromptSeed | null>(null)
  const previousResetKeyRef = useRef(resetKey)
  const seedNonceRef = useRef(0)

  useEffect(() => {
    if (previousResetKeyRef.current !== resetKey) {
      previousResetKeyRef.current = resetKey
      setSelectedFieldPath(null)
      setActiveGroupId(undefined)
      setActiveTab('help')
      setAuthorModes({})
      setPendingPromptSeed(null)
    }
  }, [resetKey])

  useEffect(() => {
    if (!isActive) {
      setSelectedFieldPath(null)
    }
  }, [isActive])

  const clearSelectedField = useCallback(() => setSelectedFieldPath(null), [])

  const getAuthorMode = useCallback(
    (tabId: string): AuthorCompanionMode => authorModes[tabId] ?? 'primary',
    [authorModes],
  )

  const setAuthorMode = useCallback((tabId: string, mode: AuthorCompanionMode) => {
    setAuthorModes(previous => (previous[tabId] === mode ? previous : { ...previous, [tabId]: mode }))
  }, [])

  const askAgentAboutItem = useCallback((promptText: string, target?: CompanionPromptTarget) => {
    if (target?.onSelectTab) {
      target.onSelectTab('agent')
    } else if (target?.authorTabId && target.authorTabId !== 'runtime-settings') {
      setAuthorModes(previous => (
        previous[target.authorTabId!] === 'agent'
          ? previous
          : { ...previous, [target.authorTabId!]: 'agent' }
      ))
    } else {
      setActiveTab('agent')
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
    activeGroupId,
    setActiveGroupId,
    activeTab,
    setActiveTab,
    getAuthorMode,
    setAuthorMode,
    pendingPromptSeed,
    askAgentAboutSetting,
    askAgentAboutItem,
  }
}
