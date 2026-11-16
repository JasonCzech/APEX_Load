import { useCallback, useEffect, useRef, useState } from 'react'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'

export type RuntimeSettingsCompanionTab = 'help' | 'agent'

export interface RuntimeAgentPromptSeed {
  nonce: number
  text: string
}

/**
 * Tracks the currently inspected runtime setting field, active companion tab,
 * and pending Agent prompt seed for Author -> Runtime settings, clearing stale
 * state when switching scripts.
 */
export function useRuntimeSettingsCompanionState(resetKey: string, isActive: boolean) {
  const [selectedFieldPath, setSelectedFieldPath] = useState<string | null>(null)
  const [activeGroupId, setActiveGroupId] = useState<CanonicalRuntimeGroupId | undefined>(undefined)
  const [activeTab, setActiveTab] = useState<RuntimeSettingsCompanionTab>('help')
  const [pendingPromptSeed, setPendingPromptSeed] = useState<RuntimeAgentPromptSeed | null>(null)
  const previousResetKeyRef = useRef(resetKey)
  const seedNonceRef = useRef(0)

  useEffect(() => {
    if (previousResetKeyRef.current !== resetKey) {
      previousResetKeyRef.current = resetKey
      setSelectedFieldPath(null)
      setActiveGroupId(undefined)
      setActiveTab('help')
      setPendingPromptSeed(null)
    }
  }, [resetKey])

  useEffect(() => {
    if (!isActive) {
      setSelectedFieldPath(null)
    }
  }, [isActive])

  const clearSelectedField = useCallback(() => setSelectedFieldPath(null), [])

  const askAgentAboutSetting = useCallback((promptText: string) => {
    setActiveTab('agent')
    seedNonceRef.current += 1
    setPendingPromptSeed({ nonce: seedNonceRef.current, text: promptText })
  }, [])

  return {
    selectedFieldPath,
    setSelectedFieldPath,
    clearSelectedField,
    activeGroupId,
    setActiveGroupId,
    activeTab,
    setActiveTab,
    pendingPromptSeed,
    askAgentAboutSetting,
  }
}
