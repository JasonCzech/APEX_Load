import { useMemo } from 'react'

import type { ApiGuideContentPageID, ApiGuideToggleID } from '../apiGuideNavigation'
import { useTopbarContribution } from '../hooks/TopbarContributionProvider'
import { ApiGuideTopbarToggle } from './ApiGuideTopbarToggle'

export function useApiGuideTopbarContribution(
  active: ApiGuideToggleID,
  title: string,
  onContentPageChange?: (page: ApiGuideContentPageID) => void,
  includeAdminGuide = false,
  documentTitle?: string,
) {
  const controls = useMemo(() => (
    <ApiGuideTopbarToggle active={active} onContentPageChange={onContentPageChange} includeAdminGuide={includeAdminGuide} />
  ), [active, onContentPageChange, includeAdminGuide])

  const topbarContribution = useMemo(() => ({
    id: 'api-guide-navigation',
    title,
    ...(documentTitle ? { documentTitle } : {}),
    controls,
    priority: 10,
  }), [controls, documentTitle, title])

  useTopbarContribution(topbarContribution)
  return controls
}
