// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { AuditEventTable, LoadOlderEvents } from './AuditEventTable'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('AuditEventTable', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('makes a scrolling event list reachable by keyboard and auto-loads near the bottom', async () => {
    const onScrollNearBottom = vi.fn()
    await act(async () =>
      root.render(
        <AuditEventTable
          paginated
          events={[]}
          hasMore
          olderLoading={false}
          onScrollNearBottom={onScrollNearBottom}
        />,
      ),
    )
    const region = container.querySelector('.access-table-wrap') as HTMLDivElement
    expect(region.getAttribute('tabindex')).toBe('0')
    expect(region.getAttribute('role')).toBe('region')
    expect(region.getAttribute('aria-label')).toBe('Audit events')

    Object.defineProperty(region, 'scrollHeight', { configurable: true, value: 900 })
    Object.defineProperty(region, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(region, 'scrollTop', { configurable: true, writable: true, value: 450 })
    await act(async () => {
      region.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onScrollNearBottom).toHaveBeenCalledTimes(1)
  })

  it('announces loading, scroll-for-more, and completion status without pager buttons', async () => {
    const render = (loading: boolean, hasMore: boolean, loaded = 20) =>
      act(async () =>
        root.render(<LoadOlderEvents loaded={loaded} hasMore={hasMore} loading={loading} />),
      )

    await render(false, true)
    expect(container.querySelector('button')).toBeNull()
    expect(container.querySelector('[role="status"]')?.textContent).toBe('Showing 20 matching events · scroll for older')

    await render(true, true)
    expect(container.querySelector('[role="status"]')?.textContent).toBe('Loading older events…')

    await render(false, false, 31)
    expect(container.querySelector('[role="status"]')?.textContent).toBe('All 31 matching events loaded')
  })
})
