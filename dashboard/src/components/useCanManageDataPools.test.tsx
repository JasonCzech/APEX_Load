// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useDataPoolManageAccessState, type DataPoolManageAccess } from './useCanManageDataPools'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = vi.hoisted(() => ({ getAuthEffectiveAccess: vi.fn() }))
vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))

let latest: { access: DataPoolManageAccess; retry: () => void }
function Probe({ projectId }: { projectId?: string }) {
  latest = useDataPoolManageAccessState(projectId)
  return null
}

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  vi.resetAllMocks()
  container = document.createElement('div')
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
})
const settle = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }
const allowed = { resources: [{ resource: 'project', operations: [{ operation: 'manage_data_pools', allowed: true }] }] }

describe('useDataPoolManageAccessState', () => {
  it('says a failed check failed, not that access is denied, and checks again on retry', async () => {
    let fail: (cause: unknown) => void = () => {}
    apiMock.getAuthEffectiveAccess.mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    await act(async () => root.render(<Probe projectId="p1" />))
    expect(latest.access).toBe('unknown')
    await act(async () => { fail(new Error('offline')) })
    await settle()
    expect(latest.access).toBe('failed')

    let answer: (value: unknown) => void = () => {}
    apiMock.getAuthEffectiveAccess.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    await act(async () => { latest.retry() })
    // Checking again, not still failed.
    expect(latest.access).toBe('unknown')
    await act(async () => { answer({ resources: [] }) })
    await settle()
    expect(latest.access).toBe('denied')
    expect(apiMock.getAuthEffectiveAccess).toHaveBeenCalledTimes(2)
  })

  it('reads denied without a project', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue(allowed)
    await act(async () => root.render(<Probe />))
    expect(latest.access).toBe('denied')
    expect(apiMock.getAuthEffectiveAccess).not.toHaveBeenCalled()
  })
})
