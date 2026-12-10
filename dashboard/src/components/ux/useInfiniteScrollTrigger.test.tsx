// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { isScrolledNearBottom, useInfiniteScrollTrigger } from './useInfiniteScrollTrigger'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function Harness({
  hasMore,
  loading,
  onLoadMore,
  contentCount = 10,
}: {
  hasMore: boolean
  loading: boolean
  onLoadMore: () => void
  contentCount?: number
}) {
  const { scrollRef, handleScroll } = useInfiniteScrollTrigger({
    hasMore,
    loading,
    onLoadMore,
    contentCount,
  })
  return (
    <div ref={scrollRef} data-testid="scroll-box" onScroll={handleScroll}>
      <div style={{ height: contentCount * 40 }} />
    </div>
  )
}

function setScrollMetrics(el: HTMLElement, metrics: { scrollHeight: number; clientHeight: number; scrollTop: number }) {
  Object.defineProperty(el, 'scrollHeight', { configurable: true, value: metrics.scrollHeight })
  Object.defineProperty(el, 'clientHeight', { configurable: true, value: metrics.clientHeight })
  Object.defineProperty(el, 'scrollTop', { configurable: true, writable: true, value: metrics.scrollTop })
}

describe('useInfiniteScrollTrigger', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
  })

  it('triggers onLoadMore only when scrolled near bottom and not loading', () => {
    const onLoadMore = vi.fn()
    act(() => {
      root.render(<Harness hasMore loading={false} onLoadMore={onLoadMore} />)
    })

    // Zero-height JSDOM container does not auto-trigger on mount.
    expect(onLoadMore).not.toHaveBeenCalled()

    const box = host.querySelector('[data-testid="scroll-box"]') as HTMLDivElement
    setScrollMetrics(box, { scrollHeight: 1000, clientHeight: 400, scrollTop: 100 })
    act(() => {
      box.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onLoadMore).not.toHaveBeenCalled()

    setScrollMetrics(box, { scrollHeight: 1000, clientHeight: 400, scrollTop: 520 })
    act(() => {
      box.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onLoadMore).toHaveBeenCalledTimes(1)
  })

  it('suppresses calls when loading is true or hasMore is false', () => {
    const onLoadMore = vi.fn()
    act(() => {
      root.render(<Harness hasMore={false} loading={false} onLoadMore={onLoadMore} />)
    })
    const box = host.querySelector('[data-testid="scroll-box"]') as HTMLDivElement
    setScrollMetrics(box, { scrollHeight: 1000, clientHeight: 400, scrollTop: 580 })
    act(() => {
      box.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onLoadMore).not.toHaveBeenCalled()

    act(() => {
      root.render(<Harness hasMore loading onLoadMore={onLoadMore} />)
    })
    act(() => {
      box.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onLoadMore).not.toHaveBeenCalled()
  })

  it('auto-loads when an underfilled real viewport has more rows', () => {
    const onLoadMore = vi.fn()
    act(() => {
      root.render(<Harness hasMore loading={false} onLoadMore={onLoadMore} contentCount={4} />)
    })
    const box = host.querySelector('[data-testid="scroll-box"]') as HTMLDivElement
    setScrollMetrics(box, { scrollHeight: 240, clientHeight: 760, scrollTop: 0 })
    act(() => {
      root.render(<Harness hasMore loading={false} onLoadMore={onLoadMore} contentCount={5} />)
    })
    expect(onLoadMore).toHaveBeenCalledTimes(1)
  })

  it('checks scroll proximity accurately in isScrolledNearBottom', () => {
    const div = document.createElement('div')
    setScrollMetrics(div, { scrollHeight: 0, clientHeight: 0, scrollTop: 0 })
    expect(isScrolledNearBottom(div)).toBe(false)
    setScrollMetrics(div, { scrollHeight: 800, clientHeight: 440, scrollTop: 240 })
    expect(isScrolledNearBottom(div, 120)).toBe(true)
    setScrollMetrics(div, { scrollHeight: 800, clientHeight: 440, scrollTop: 200 })
    expect(isScrolledNearBottom(div, 120)).toBe(false)
  })
})
