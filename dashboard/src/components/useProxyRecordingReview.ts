import { useCallback, useMemo, useState } from 'react'
import { useReviewTabAutoSwitch } from './useReviewTabAutoSwitch'

export type ProxyReviewTab =
  | 'review'
  | 'requests'
  | 'credentials'
  | 'data'
  | 'diagnostics'
  | 'salesforce'

/**
 * Tab selection and one-shot arrival transitions for HTTP Proxy review:
 * defaults to `requests` before conversion, switches ONCE to `review` when a
 * fresh conversion completes, and switches ONCE to `salesforce` when a
 * Salesforce HTTP draft opens.
 */
export function useProxyRecordingReview({
  hasConvertResult,
  hasSalesforceResult,
}: {
  hasConvertResult: boolean
  hasSalesforceResult: boolean
}) {
  const [convertArrivalToken, setConvertArrivalToken] = useState(0)
  const [salesforceArrivalToken, setSalesforceArrivalToken] = useState(0)

  const rules = useMemo(
    () => [
      { token: convertArrivalToken, ready: hasConvertResult, targetTab: 'review' as const },
      { token: salesforceArrivalToken, ready: hasSalesforceResult, targetTab: 'salesforce' as const },
    ],
    [convertArrivalToken, hasConvertResult, hasSalesforceResult, salesforceArrivalToken],
  )

  const { activeTab, setActiveTab, resetToInitial } = useReviewTabAutoSwitch<ProxyReviewTab>(
    'requests',
    rules,
  )

  const notifyConvertArrived = useCallback(() => {
    setConvertArrivalToken(token => token + 1)
  }, [])

  const notifySalesforceArrived = useCallback(() => {
    setSalesforceArrivalToken(token => token + 1)
  }, [])

  return {
    activeTab,
    setActiveTab,
    notifyConvertArrived,
    notifySalesforceArrived,
    resetReviewTabs: resetToInitial,
  }
}
