// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAccessSummaryCounts, type UseAccessSummaryCountsOptions } from './useAccessSummaryCounts'
import type { AccessNavigationCounts } from '../components/AccessNavigation'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const listAuthUsersMock = vi.fn()
const listAuthServiceAccountsMock = vi.fn()
const getAccessReviewMock = vi.fn()

vi.mock('./api/useSystemApi', () => ({
  useSystemApi: () => ({
    listAuthUsers: listAuthUsersMock,
    listAuthServiceAccounts: listAuthServiceAccountsMock,
    getAccessReview: getAccessReviewMock,
  }),
}))

function flushPromises() {
  return act(async () => {
    await new Promise(resolve => setTimeout(resolve, 0))
  })
}

describe('useAccessSummaryCounts', () => {
  let container: HTMLDivElement
  let root: Root
  let latestCounts: AccessNavigationCounts = {}
  let latestRefresh: (() => Promise<void>) | undefined

  function Harness(options: UseAccessSummaryCountsOptions) {
    const { counts, refreshCounts } = useAccessSummaryCounts(options)
    latestCounts = counts
    latestRefresh = refreshCounts
    return <div data-users={counts.users ?? ''} data-accounts={counts.accounts ?? ''} data-review={counts.reviewAttention ?? ''} />
  }

  beforeEach(() => {
    vi.clearAllMocks()
    latestCounts = {}
    latestRefresh = undefined
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('fetches only endpoints allowed by the active role capabilities', async () => {
    listAuthUsersMock.mockResolvedValue({ users: [], total: 14, has_more: true })
    listAuthServiceAccountsMock.mockResolvedValue({ service_accounts: [{ id: 'sa-1' }, { id: 'sa-2' }] })
    getAccessReviewMock.mockResolvedValue({
      generated_at: '2026-11-19T00:00:00Z',
      users: [{ id: 'u1' }],
      service_accounts: [{ id: 'sa-1' }, { id: 'sa-2' }],
      recent_denials: 4,
    })

    // Project/binding admin without lifecycle or service account capabilities.
    await act(async () => {
      root.render(
        <Harness
          enabled
          canUseUsers
          canManageUserLifecycle={false}
          canManageServiceAccounts={false}
        />,
      )
    })
    await flushPromises()

    expect(listAuthUsersMock).toHaveBeenCalledWith({ limit: 1, offset: 0 })
    expect(listAuthServiceAccountsMock).not.toHaveBeenCalled()
    expect(getAccessReviewMock).not.toHaveBeenCalled()
    expect(latestCounts).toEqual({ users: 14 })
  })

  it('computes total users, accounts, and review attention across all capabilities', async () => {
    listAuthUsersMock.mockResolvedValue({ users: [{ id: 'u1' }], total: 22 })
    listAuthServiceAccountsMock.mockResolvedValue({ service_accounts: [{ id: 'sa-1' }, { id: 'sa-2' }, { id: 'sa-3' }] })
    getAccessReviewMock.mockResolvedValue({
      generated_at: '2026-11-19T00:00:00Z',
      users: [{ id: 'u1' }],
      service_accounts: [{ id: 'sa-1' }],
      recent_denials: 2,
    })

    await act(async () => {
      root.render(
        <Harness
          enabled
          canUseUsers
          canManageUserLifecycle
          canManageServiceAccounts
          refreshSignal={0}
        />,
      )
    })
    await flushPromises()

    expect(latestCounts).toEqual({ users: 22, accounts: 3, reviewAttention: 4 })

    // Re-fetches when refreshSignal increments; omits reviewAttention when 0.
    getAccessReviewMock.mockResolvedValue({
      generated_at: '2026-11-19T00:05:00Z',
      users: [],
      service_accounts: [],
      recent_denials: 0,
    })
    await act(async () => {
      root.render(
        <Harness
          enabled
          canUseUsers
          canManageUserLifecycle
          canManageServiceAccounts
          refreshSignal={1}
        />,
      )
    })
    await flushPromises()

    expect(listAuthUsersMock).toHaveBeenCalledTimes(2)
    expect(latestCounts).toEqual({ users: 22, accounts: 3 })
  })

  it('skips fetches when disabled and preserves previous counts on partial failures', async () => {
    await act(async () => {
      root.render(
        <Harness
          enabled={false}
          canUseUsers
          canManageUserLifecycle
          canManageServiceAccounts
        />,
      )
    })
    await flushPromises()
    expect(listAuthUsersMock).not.toHaveBeenCalled()
    expect(listAuthServiceAccountsMock).not.toHaveBeenCalled()
    expect(getAccessReviewMock).not.toHaveBeenCalled()

    listAuthUsersMock.mockResolvedValueOnce({ users: [], total: 8 })
    listAuthServiceAccountsMock.mockResolvedValueOnce({ service_accounts: [{ id: 'sa-1' }] })
    getAccessReviewMock.mockResolvedValueOnce({ generated_at: '', users: [], service_accounts: [], recent_denials: 1 })
    await act(async () => {
      root.render(<Harness enabled canUseUsers canManageUserLifecycle canManageServiceAccounts />)
    })
    await flushPromises()
    expect(latestCounts).toEqual({ users: 8, accounts: 1, reviewAttention: 1 })

    listAuthUsersMock.mockRejectedValueOnce(new Error('network glitch'))
    listAuthServiceAccountsMock.mockResolvedValueOnce({ service_accounts: [{ id: 'sa-1' }, { id: 'sa-2' }] })
    getAccessReviewMock.mockResolvedValueOnce({ generated_at: '', users: [], service_accounts: [], recent_denials: 0 })
    await act(async () => {
      await latestRefresh?.()
    })
    expect(latestCounts).toEqual({ users: 8, accounts: 2 })
  })
})
