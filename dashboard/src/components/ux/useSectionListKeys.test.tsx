// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useSectionListKeys, useViewportMaxHeight } from './useSectionListKeys'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function SectionList({ current, hidden = false, maxHeightProperty }: { current: string; hidden?: boolean; maxHeightProperty?: string }) {
  const ref = useSectionListKeys(maxHeightProperty ? { maxHeightProperty } : undefined)
  return <nav ref={ref} hidden={hidden} aria-label="Sections">
    <input aria-label="Find" />
    {['General', 'Pools', 'Clusters'].map(name => <button key={name} type="button" aria-current={current === name ? 'page' : undefined}>{name}</button>)}
    <button type="button" disabled>Unavailable</button>
  </nav>
}

describe('useSectionListKeys', () => {
  let host: HTMLDivElement
  let root: Root
  const defaultInnerWidth = window.innerWidth
  const defaultInnerHeight = window.innerHeight
  beforeEach(() => { host = document.createElement('div'); document.body.append(host); root = createRoot(host) })
  afterEach(() => {
    act(() => root.unmount())
    host.remove()
    vi.restoreAllMocks()
    document.documentElement.style.removeProperty('--dashboard-zoom')
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: defaultInnerWidth })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: defaultInnerHeight })
  })
  const button = (name: string) => Array.from(host.querySelectorAll('button')).find(item => item.textContent === name)!
  const press = (key: string) => act(() => { document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })) })

  it('keeps one Tab stop on the current entry and moves with Arrow, Home and End', () => {
    act(() => root.render(<SectionList current="Pools" />))
    expect(['General', 'Pools', 'Clusters'].map(name => button(name).tabIndex)).toEqual([-1, 0, -1])
    act(() => button('Pools').focus())
    press('ArrowDown')
    expect(document.activeElement).toBe(button('Clusters'))
    expect(button('Clusters').tabIndex).toBe(0)
    press('ArrowDown')
    expect(document.activeElement).toBe(button('General'))
    press('End')
    expect(document.activeElement).toBe(button('Clusters'))
    press('Home')
    expect(document.activeElement).toBe(button('General'))
    press('ArrowLeft')
    expect(document.activeElement).toBe(button('Clusters'))
  })

  it('leaves typing in the list search box alone', () => {
    act(() => root.render(<SectionList current="General" />))
    const input = host.querySelector('input')!
    act(() => input.focus())
    press('ArrowDown')
    expect(document.activeElement).toBe(input)
  })

  it('skips buttons inside closed details disclosures and includes them once expanded', () => {
    function CollapsibleList() {
      const ref = useSectionListKeys()
      return <nav ref={ref} aria-label="Sections">
        <button type="button" aria-current="page">Projects</button>
        <details>
          <summary>Deployment defaults</summary>
          <button type="button">Platform</button>
        </details>
        <button type="button">Access &amp; Security</button>
      </nav>
    }
    act(() => root.render(<CollapsibleList />))
    const summary = host.querySelector('summary')!
    expect(summary.tabIndex).toBe(-1)
    expect(button('Platform').tabIndex).toBe(-1)
    act(() => button('Projects').focus())
    press('ArrowDown')
    expect(document.activeElement).toBe(summary)
    press('ArrowDown')
    expect(document.activeElement).toBe(button('Access & Security'))

    const details = host.querySelector('details')!
    act(() => {
      details.open = true
      details.dispatchEvent(new Event('toggle'))
    })
    act(() => button('Projects').focus())
    press('ArrowDown')
    expect(document.activeElement).toBe(summary)
    press('ArrowDown')
    expect(document.activeElement).toBe(button('Platform'))
    press('ArrowDown')
    expect(document.activeElement).toBe(button('Access & Security'))
  })

  it('tracks visible viewport bottom, scroll, zoom, hidden toggles, narrow collapse, and cleanup', async () => {
    const main = document.createElement('div')
    main.className = 'main-content'
    const page = document.createElement('div')
    page.className = 'page'
    main.append(page)
    host.append(main)
    const innerRoot = createRoot(page)
    let unmounted = false

    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 })
      let rectTop = 120
      const mockRect = (el: HTMLElement, rect: Partial<DOMRect>) => vi.spyOn(el, 'getBoundingClientRect').mockImplementation(() => ({
        top: rect.top ?? 0,
        bottom: rect.bottom ?? 0,
        left: rect.left ?? 0,
        right: rect.right ?? 0,
        width: rect.width ?? 0,
        height: rect.height ?? 0,
        x: rect.x ?? 0,
        y: rect.y ?? 0,
        toJSON: () => {},
      }))

    await act(async () => {
      innerRoot.render(<SectionList current="General" />)
    })
    const nav = page.querySelector('nav')!
    vi.spyOn(nav, 'getBoundingClientRect').mockImplementation(() => ({
      top: rectTop,
      bottom: rectTop + 400,
      left: 80,
      right: 344,
      width: 264,
      height: 400,
      x: 80,
      y: rectTop,
      toJSON: () => {},
    }))
    // With zero-layout .main-content in JSDOM, falls back to window.innerHeight.
    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('652px')

    // Non-zero .main-content bounds take precedence over window.innerHeight.
    mockRect(main, { top: 0, bottom: 720, height: 720, width: 1000 })
    await act(async () => {
      rectTop = 64
      main.dispatchEvent(new Event('scroll'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('628px')

    // --dashboard-zoom changes via documentElement style MutationObserver recompute immediately.
    await act(async () => {
      document.documentElement.style.setProperty('--dashboard-zoom', '1.25')
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    // Math.floor((720 - 64) / 1.25 - 28) = Math.floor(524.8 - 28) = 496px
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('496px')
    document.documentElement.style.removeProperty('--dashboard-zoom')

    // Ultra-short containers clamp at 160px.
    mockRect(main, { top: 0, bottom: 200, height: 200, width: 1000 })
    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('160px')

    // Hiding removes custom property; showing restores it.
    mockRect(main, { top: 0, bottom: 800, height: 800, width: 1000 })
    rectTop = 120
    await act(async () => {
      nav.hidden = true
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('')

    await act(async () => {
      nav.hidden = false
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('652px')

    // Exact 1100 vs 1101 breakpoint boundary: <= 1100 removes custom property, >= 1101 keeps it.
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1100 })
    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('')

    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1101 })
    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('652px')

    // effectiveTop clamps to scrollerRect.top when rect.top is above the scrollport top.
    mockRect(main, { top: 20, bottom: 720, height: 700, width: 1000 })
    rectTop = -10
    await act(async () => {
      main.dispatchEvent(new Event('scroll'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('672px')

    // Mounting a direct-child banner into .main-content triggers scrollerMo and recomputes height.
    mockRect(main, { top: 0, bottom: 800, height: 800, width: 1000 })
    rectTop = 170
    const banner = document.createElement('div')
    banner.className = 'main-topbar-feedback'
    await act(async () => {
      main.prepend(banner)
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('602px')
    rectTop = 120
    await act(async () => {
      banner.remove()
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('652px')

    // Custom property option swaps properties and clears the previous property from the element.
    await act(async () => {
      innerRoot.render(<SectionList current="General" maxHeightProperty="--help-sidebar-max-height" />)
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    const updatedNav = page.querySelector('nav')!
    expect(updatedNav.style.getPropertyValue('--section-nav-max-height')).toBe('')
    expect(updatedNav.style.getPropertyValue('--help-sidebar-max-height')).toBe('652px')

      const removeWindowSpy = vi.spyOn(window, 'removeEventListener')
      const removeScrollerSpy = vi.spyOn(main, 'removeEventListener')
      const cancelRafSpy = vi.spyOn(window, 'cancelAnimationFrame')
      // Queue a pending rAF before unmount so cancelAnimationFrame is exercised.
      main.dispatchEvent(new Event('scroll'))
      await act(async () => innerRoot.unmount())
      unmounted = true
      expect(removeWindowSpy).toHaveBeenCalledWith('resize', expect.any(Function))
      expect(removeScrollerSpy).toHaveBeenCalledWith('scroll', expect.any(Function))
      expect(cancelRafSpy).toHaveBeenCalled()
    } finally {
      if (!unmounted) await act(async () => innerRoot.unmount())
    }
  })

  it('observes dynamic scrollport siblings once, unobserves removed ones, and disconnects on unmount', async () => {
    const observeCalls: Element[] = []
    const unobserveCalls: Element[] = []
    let disconnected = 0
    let roCallback: ResizeObserverCallback | null = null
    class StubResizeObserver {
      constructor(cb: ResizeObserverCallback) { roCallback = cb }
      observe(target: Element) { observeCalls.push(target) }
      unobserve(target: Element) { unobserveCalls.push(target) }
      disconnect() { disconnected += 1 }
    }
    vi.stubGlobal('ResizeObserver', StubResizeObserver)

    let innerRoot: Root | null = null
    let unmounted = false
    try {
      const main = document.createElement('div')
      main.className = 'main-content'
      const topbar = document.createElement('div')
      topbar.className = 'main-topbar'
      const page = document.createElement('div')
      page.className = 'page'
      main.append(topbar, page)
      host.append(main)

      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 })
      innerRoot = createRoot(page)
      await act(async () => { innerRoot!.render(<SectionList current="General" />) })
      const nav = page.querySelector('nav')!
      let rectTop = 100
      vi.spyOn(nav, 'getBoundingClientRect').mockImplementation(() => ({
        top: rectTop, bottom: rectTop + 300, left: 80, right: 344, width: 264, height: 300, x: 80, y: rectTop, toJSON: () => {},
      }))
      vi.spyOn(main, 'getBoundingClientRect').mockImplementation(() => ({
        top: 0, bottom: 800, left: 64, right: 1280, width: 1216, height: 800, x: 64, y: 0, toJSON: () => {},
      }))

      expect(observeCalls.filter(el => el === main)).toHaveLength(1)
      expect(observeCalls.filter(el => el === page)).toHaveLength(1)
      expect(observeCalls.filter(el => el === topbar)).toHaveLength(1)
      expect(observeCalls).not.toContain(nav)

      // Mount a sibling banner: observed once, without re-observing topbar.
      const banner = document.createElement('div')
      banner.className = 'main-topbar-feedback'
      await act(async () => {
        main.insertBefore(banner, page)
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(observeCalls.filter(el => el === banner)).toHaveLength(1)
      expect(observeCalls.filter(el => el === topbar)).toHaveLength(1)

      await act(async () => {
        rectTop = 140
        roCallback?.([], {} as ResizeObserver)
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('632px')

      // Removing the sibling banner unobserves it instead of retaining a detached node.
      await act(async () => {
        banner.remove()
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(unobserveCalls.filter(el => el === banner)).toHaveLength(1)
      expect(observeCalls.filter(el => el === topbar)).toHaveLength(1)

      await act(async () => innerRoot!.unmount())
      unmounted = true
      expect(disconnected).toBeGreaterThanOrEqual(1)
    } finally {
      if (innerRoot && !unmounted) await act(async () => innerRoot!.unmount())
      vi.unstubAllGlobals()
    }
  })

  it('useViewportMaxHeight sets the custom CSS property above minWidthPx, removes it below, cleans up, and never mutates child tabIndex', async () => {
    function ViewportHeightRail() {
      const ref = useViewportMaxHeight({
        maxHeightProperty: '--settings-right-rail-max-height',
        minWidthPx: 1321,
      })
      return (
        <aside ref={ref} aria-label="Companion">
          <button type="button" tabIndex={0}>First</button>
          <button type="button" tabIndex={0}>Second</button>
        </aside>
      )
    }

    const innerRoot = createRoot(host)
    let unmounted = false
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      await act(async () => { innerRoot.render(<ViewportHeightRail />) })

      const rail = host.querySelector('aside')!
      vi.spyOn(rail, 'getBoundingClientRect').mockImplementation(() => ({
        top: 120, bottom: 520, left: 1000, right: 1320, width: 320, height: 400, x: 1000, y: 120, toJSON: () => {},
      }))

      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(rail.style.getPropertyValue('--settings-right-rail-max-height')).toBe('752px')
      const buttons = Array.from(rail.querySelectorAll('button'))
      expect(buttons.map(btn => btn.getAttribute('tabindex'))).toEqual(['0', '0'])

      await act(async () => {
        Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(rail.style.getPropertyValue('--settings-right-rail-max-height')).toBe('')

      await act(async () => innerRoot.unmount())
      unmounted = true
    } finally {
      if (!unmounted) await act(async () => innerRoot.unmount())
    }
  })

  it('useViewportMaxHeight supports minWidthPx: 0 with custom bottomGapPx and minHeightPx across narrow widths', async () => {
    function TableWrapper() {
      const ref = useViewportMaxHeight({
        maxHeightProperty: '--workspace-table-max-height',
        minWidthPx: 0,
        bottomGapPx: 36,
        minHeightPx: 220,
      })
      return <div ref={ref} className="workspace-table-wrap">Rows</div>
    }

    const tableHost = document.createElement('div')
    host.append(tableHost)
    const innerRoot = createRoot(tableHost)
    let unmounted = false
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 900 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 })
      await act(async () => { innerRoot.render(<TableWrapper />) })

      const wrap = tableHost.querySelector<HTMLDivElement>('.workspace-table-wrap')!
      vi.spyOn(wrap, 'getBoundingClientRect').mockImplementation(() => ({
        top: 240, bottom: 540, left: 0, right: 800, width: 800, height: 300, x: 0, y: 240, toJSON: () => {},
      }))

      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      // 800 - 240 - 36 = 524px
      expect(wrap.style.getPropertyValue('--workspace-table-max-height')).toBe('524px')

      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 360 })
      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      // 360 - 240 - 36 = 84px -> clamped at minHeightPx 220px
      expect(wrap.style.getPropertyValue('--workspace-table-max-height')).toBe('220px')

      await act(async () => innerRoot.unmount())
      unmounted = true
    } finally {
      if (!unmounted) await act(async () => innerRoot.unmount())
    }
  })

  it('prefers matchMedia range queries over integer innerWidth and removes change listeners on unmount', async () => {
    const originalMatchMediaDesc = Object.getOwnPropertyDescriptor(window, 'matchMedia')
    const queries: string[] = []
    const listenersByQuery = new Map<string, Set<() => void>>()
    const matchesByQuery = new Map<string, boolean>([
      ['(width <= 1100px)', false],
      ['(width <= 1320px)', false],
    ])
    const addSpy = vi.fn()
    const removeSpy = vi.fn()

    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: (query: string) => {
        queries.push(query)
        let listeners = listenersByQuery.get(query)
        if (!listeners) {
          listeners = new Set()
          listenersByQuery.set(query, listeners)
        }
        return {
          media: query,
          get matches() { return Boolean(matchesByQuery.get(query)) },
          onchange: null,
          addEventListener: (_type: string, cb: () => void) => {
            addSpy(query)
            listeners!.add(cb)
          },
          removeEventListener: (_type: string, cb: () => void) => {
            removeSpy(query)
            listeners!.delete(cb)
          },
          dispatchEvent: () => true,
        }
      },
    })

    function DualRails() {
      const navRef = useSectionListKeys()
      const railRef = useViewportMaxHeight({ maxHeightProperty: '--settings-right-rail-max-height', minWidthPx: 1321 })
      const tableRef = useViewportMaxHeight({ maxHeightProperty: '--workspace-table-max-height', minWidthPx: 0 })
      return (
        <div>
          <nav ref={navRef} aria-label="Sections"><button type="button">General</button></nav>
          <aside ref={railRef} aria-label="Companion"><button type="button">Help</button></aside>
          <div ref={tableRef} className="workspace-table-wrap">Rows</div>
        </div>
      )
    }

    const innerRoot = createRoot(host)
    let unmounted = false
    try {
      // Simulate fractional-zoom viewport slightly above CSS 1100/1320 integer edge while matchMedia reports narrow.
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1320.5 })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      await act(async () => { innerRoot.render(<DualRails />) })

      const nav = host.querySelector<HTMLElement>('nav')!
      const rail = host.querySelector<HTMLElement>('aside')!
      const tableWrap = host.querySelector<HTMLElement>('.workspace-table-wrap')!
      vi.spyOn(nav, 'getBoundingClientRect').mockImplementation(() => ({
        top: 100, bottom: 400, left: 0, right: 240, width: 240, height: 300, x: 0, y: 100, toJSON: () => {},
      }))
      vi.spyOn(rail, 'getBoundingClientRect').mockImplementation(() => ({
        top: 100, bottom: 400, left: 960, right: 1280, width: 320, height: 300, x: 960, y: 100, toJSON: () => {},
      }))
      vi.spyOn(tableWrap, 'getBoundingClientRect').mockImplementation(() => ({
        top: 100, bottom: 400, left: 0, right: 800, width: 800, height: 300, x: 0, y: 100, toJSON: () => {},
      }))

      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(queries).toContain('(width <= 1100px)')
      expect(queries).toContain('(width <= 1320px)')
      expect(queries).not.toContain('(width <= -1px)')
      expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('772px')
      expect(rail.style.getPropertyValue('--settings-right-rail-max-height')).toBe('772px')
      expect(tableWrap.style.getPropertyValue('--workspace-table-max-height')).toBe('772px')

      matchesByQuery.set('(width <= 1320px)', true)
      await act(async () => {
        listenersByQuery.get('(width <= 1320px)')?.forEach(cb => cb())
        await new Promise(resolve => requestAnimationFrame(resolve))
      })
      expect(rail.style.getPropertyValue('--settings-right-rail-max-height')).toBe('')
      expect(nav.style.getPropertyValue('--section-nav-max-height')).toBe('772px')
      expect(tableWrap.style.getPropertyValue('--workspace-table-max-height')).toBe('772px')

      await act(async () => innerRoot.unmount())
      unmounted = true
      expect(addSpy).toHaveBeenCalledTimes(2)
      expect(removeSpy).toHaveBeenCalledTimes(2)
    } finally {
      if (!unmounted) await act(async () => innerRoot.unmount())
      if (originalMatchMediaDesc) Object.defineProperty(window, 'matchMedia', originalMatchMediaDesc)
      else delete (window as { matchMedia?: unknown }).matchMedia
    }
  })
})
