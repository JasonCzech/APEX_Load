// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ControllersPage from './ControllersPage'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const getControllerInstancesMock = vi.fn()
const apiMock = {
  getControllerInstances: getControllerInstancesMock,
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

async function flushEffects() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

describe('ControllersPage', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    getControllerInstancesMock.mockReset()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => {
      root.unmount()
    })
    container.remove()
  })

  it('makes zero API requests when the signed-in user is not a system administrator', () => {
    act(() => {
      root.render(<ControllersPage canManage={false} />)
    })
    expect(container.textContent).toMatch(/Only system administrators can view live controller instances/i)
    expect(getControllerInstancesMock).not.toHaveBeenCalled()
  })

  it('renders live primary, worker, and standby controller rows and refreshes on demand', async () => {
    getControllerInstancesMock
      .mockResolvedValueOnce({
        generated_at: '2026-12-03T18:00:00Z',
        controllers: [
          {
            id: 'ctrl-primary',
            internal_addr: '10.0.0.10:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: 0,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.24,
            load_components: { sessions: 0.25, metric_streams: 0.5, websocket_clients: 0.1 },
            started_at: '2026-12-03T17:00:00Z',
            heartbeat_at: '2026-12-03T17:59:58Z',
            expires_at: '2026-12-03T18:00:18Z',
          },
          {
            id: 'ctrl-worker-1',
            internal_addr: '10.0.0.11:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: 1,
            state: 'saturated',
            wrapping_key_status: 'healthy',
            load_score: 0.87,
            load_components: { sessions: 0.9 },
            started_at: '2026-12-03T17:01:00Z',
            heartbeat_at: '2026-12-03T17:59:59Z',
            expires_at: '2026-12-03T18:00:19Z',
          },
          {
            id: 'ctrl-standby',
            internal_addr: '10.0.0.12:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: null,
            state: 'standby',
            wrapping_key_status: 'unconfigured',
            load_score: 0.05,
            started_at: '2026-12-03T17:02:00Z',
            heartbeat_at: '2026-12-03T17:59:57Z',
            expires_at: '2026-12-03T18:00:17Z',
          },
        ],
      })
      .mockResolvedValueOnce({
        generated_at: '2026-12-03T18:01:00Z',
        controllers: [
          {
            id: 'ctrl-primary',
            internal_addr: '10.0.0.10:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef123456',
            execution_slot: 0,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.12,
            started_at: '2026-12-03T17:00:00Z',
            heartbeat_at: '2026-12-03T18:00:59Z',
            expires_at: '2026-12-03T18:01:19Z',
          },
        ],
      })

    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    const text = container.textContent ?? ''
    expect(text).toContain('ctrl-primary')
    expect(text).toContain('ctrl-worker-1')
    expect(text).toContain('ctrl-standby')
    expect(text).toContain('Primary')
    expect(text).toContain('Worker')
    expect(text).toContain('Standby')
    expect(text).toContain('24%')
    expect(text).toContain('87%')
    expect(text).toContain('sessions: 25% · streams: 50% · ws: 10%')
    expect(text).toContain('sessions: 90%')
    expect(text).toContain('—')
    expect(text).toMatch(/3 live controllers \(1 primary, 1 worker, 1 standby, 1 saturated\)/i)

    const refreshButton = Array.from(container.querySelectorAll('button')).find(btn => /Refresh controllers/i.test(btn.textContent ?? ''))
    expect(refreshButton).toBeTruthy()
    act(() => {
      refreshButton?.click()
    })
    await flushEffects()

    expect(container.textContent).toMatch(/1 live controller \(1 primary, 0 worker, 0 standby\)/i)
    expect(getControllerInstancesMock).toHaveBeenCalledTimes(2)
  })

  it('surfaces load errors cleanly without crashing', async () => {
    getControllerInstancesMock.mockRejectedValueOnce(new Error('permission denied'))
    act(() => {
      root.render(<ControllersPage canManage />)
    })
    await flushEffects()

    const alert = container.querySelector('[role="alert"]')
    expect(alert?.textContent).toMatch(/Could not load controller instances: permission denied/i)
  })
})
