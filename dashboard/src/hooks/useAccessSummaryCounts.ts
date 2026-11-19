import { useCallback, useEffect, useRef, useState } from 'react'

import type { AccessNavigationCounts } from '../components/AccessNavigation'
import { useSystemApi } from './api/useSystemApi'

export interface UseAccessSummaryCountsOptions {
  enabled: boolean
  canUseUsers: boolean
  canManageUserLifecycle: boolean
  canManageServiceAccounts: boolean
  refreshSignal?: number
}

export interface AccessSummaryApi {
  listAuthUsers: (params?: { limit?: number; offset?: number }) => Promise<{ users?: unknown[]; total?: number }>
  listAuthServiceAccounts: () => Promise<{ service_accounts?: unknown[] }>
  getAccessReview: () => Promise<{ users?: unknown[]; service_accounts?: unknown[]; recent_denials?: number }>
}

export interface AccessSummaryCapabilities {
  canUseUsers: boolean
  canManageUserLifecycle: boolean
  canManageServiceAccounts: boolean
}

export async function fetchAccessSummaryCountUpdater(
  api: AccessSummaryApi,
  { canUseUsers, canManageUserLifecycle, canManageServiceAccounts }: AccessSummaryCapabilities,
): Promise<(previous: AccessNavigationCounts) => AccessNavigationCounts> {
  const [usersResult, accountsResult, reviewResult] = await Promise.allSettled([
    canUseUsers ? api.listAuthUsers({ limit: 1, offset: 0 }) : Promise.resolve(null),
    canManageServiceAccounts ? api.listAuthServiceAccounts() : Promise.resolve(null),
    canManageUserLifecycle ? api.getAccessReview() : Promise.resolve(null),
  ])

  return (previous: AccessNavigationCounts) => {
    const next: AccessNavigationCounts = {}
    if (canUseUsers) {
      if (usersResult.status === 'fulfilled' && usersResult.value) {
        const response = usersResult.value
        next.users = typeof response.total === 'number'
          ? response.total
          : (response.users || []).length
      } else if (previous.users !== undefined) {
        next.users = previous.users
      }
    }
    if (canManageServiceAccounts) {
      if (accountsResult.status === 'fulfilled' && accountsResult.value) {
        next.accounts = (accountsResult.value.service_accounts || []).length
      } else if (previous.accounts !== undefined) {
        next.accounts = previous.accounts
      }
    }
    if (canManageUserLifecycle) {
      if (reviewResult.status === 'fulfilled' && reviewResult.value) {
        const review = reviewResult.value
        const total = (review.users?.length || 0)
          + (review.service_accounts?.length || 0)
          + (review.recent_denials || 0)
        if (total > 0) next.reviewAttention = total
      } else if (previous.reviewAttention !== undefined) {
        next.reviewAttention = previous.reviewAttention
      }
    }
    return (
      previous.users === next.users
      && previous.accounts === next.accounts
      && previous.reviewAttention === next.reviewAttention
    ) ? previous : next
  }
}

/**
 * Loads lightweight total counts for the Access left rail (`Users`,
 * `Service accounts`, and `Access review` attention count) so badges remain
 * visible and accurate across both `People` and `Security policy` tabs without
 * firing unauthorized API calls.
 */
export function useAccessSummaryCounts({
  enabled,
  canUseUsers,
  canManageUserLifecycle,
  canManageServiceAccounts,
  refreshSignal = 0,
}: UseAccessSummaryCountsOptions) {
  const { listAuthUsers, listAuthServiceAccounts, getAccessReview } = useSystemApi()
  const [counts, setCounts] = useState<AccessNavigationCounts>({})
  const generationRef = useRef(0)

  const refreshCounts = useCallback(async () => {
    const generation = ++generationRef.current
    if (!enabled) return
    const updater = await fetchAccessSummaryCountUpdater(
      { listAuthUsers, listAuthServiceAccounts, getAccessReview },
      {
        canUseUsers,
        canManageUserLifecycle,
        canManageServiceAccounts,
      },
    )
    if (generationRef.current === generation) {
      setCounts(updater)
    }
  }, [
    canManageServiceAccounts,
    canManageUserLifecycle,
    canUseUsers,
    enabled,
    getAccessReview,
    listAuthServiceAccounts,
    listAuthUsers,
  ])

  useEffect(() => {
    if (!enabled) {
      generationRef.current += 1
      return
    }
    void refreshCounts()
    return () => {
      generationRef.current += 1
    }
  }, [enabled, refreshCounts, refreshSignal])

  return { counts, setCounts, refreshCounts }
}
