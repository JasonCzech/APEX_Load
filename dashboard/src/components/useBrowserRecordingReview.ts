import { useCallback, useMemo, useState } from 'react'
import { useReviewTabAutoSwitch } from './useReviewTabAutoSwitch'

export type BrowserReviewTab =
  | 'review'
  | 'steps'
  | 'credentials'
  | 'data'
  | 'diagnostics'
  | 'salesforce'

/**
 * Tab selection and one-shot arrival transitions for Browser recording review:
 * defaults to `steps` before a conversion preview exists, switches ONCE to
 * `review` when a fresh preview arrives, and switches ONCE to `salesforce`
 * when a Salesforce HTTP draft opens.
 */
export function useBrowserRecordingReview({
  hasPreview,
  hasSalesforceDraft,
}: {
  hasPreview: boolean
  hasSalesforceDraft: boolean
}) {
  const [previewArrivalToken, setPreviewArrivalToken] = useState(0)
  const [salesforceArrivalToken, setSalesforceArrivalToken] = useState(0)

  const rules = useMemo(
    () => [
      { token: previewArrivalToken, ready: hasPreview, targetTab: 'review' as const },
      { token: salesforceArrivalToken, ready: hasSalesforceDraft, targetTab: 'salesforce' as const },
    ],
    [hasPreview, hasSalesforceDraft, previewArrivalToken, salesforceArrivalToken],
  )

  const { activeTab, setActiveTab, resetToInitial } = useReviewTabAutoSwitch<BrowserReviewTab>(
    'steps',
    rules,
  )

  const notifyPreviewArrived = useCallback(() => {
    setPreviewArrivalToken(token => token + 1)
  }, [])

  const notifySalesforceArrived = useCallback(() => {
    setSalesforceArrivalToken(token => token + 1)
  }, [])

  return {
    activeTab,
    setActiveTab,
    notifyPreviewArrived,
    notifySalesforceArrived,
    resetReviewTabs: resetToInitial,
  }
}
