import { useCallback, useEffect, useRef, useState } from 'react'

export interface AutoSwitchRule<T extends string> {
  readonly token: number
  readonly ready: boolean
  readonly targetTab: T
}

/**
 * Shared tab-selection hook for recording review workspaces: starts on
 * `initialTab`, auto-switches ONCE whenever a fresh conversion/draft arrival
 * increments its monotonic token while `ready` is true, and never overrides
 * subsequent manual tab selections.
 */
export function useReviewTabAutoSwitch<T extends string>(
  initialTab: T,
  rules: readonly AutoSwitchRule<T>[],
) {
  const [activeTab, setActiveTab] = useState<T>(initialTab)
  const rulesRef = useRef(rules)
  rulesRef.current = rules
  const lastHandledRef = useRef<number[]>(rules.map(() => 0))

  useEffect(() => {
    for (let index = 0; index < rules.length; index += 1) {
      const rule = rules[index]
      const last = lastHandledRef.current[index] ?? 0
      if (rule.ready && rule.token > last) {
        lastHandledRef.current[index] = rule.token
        setActiveTab(rule.targetTab)
      }
    }
  }, [rules])

  const resetToInitial = useCallback((nextTab: T = initialTab) => {
    lastHandledRef.current = rulesRef.current.map(rule => rule.token)
    setActiveTab(nextTab)
  }, [initialTab])

  return {
    activeTab,
    setActiveTab,
    resetToInitial,
  }
}
