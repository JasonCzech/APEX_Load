// @vitest-environment jsdom
import { act, type ComponentProps } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { helpArticles } from '../helpContent'
import { buildArticleOutline } from './helpArticleOutline'
import HelpRightRail from './HelpRightRail'
import {
  getRelatedAppLinks,
  HELP_RIGHT_RAIL_COLLAPSED_KEY,
  HELP_RIGHT_RAIL_TAB_KEY,
  useHelpRightRailState,
} from './helpRightRailModel'
import { formatHelpBuildTime } from './helpRouteKey'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('HelpRightRail', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.removeItem(HELP_RIGHT_RAIL_COLLAPSED_KEY)
    window.localStorage.removeItem(HELP_RIGHT_RAIL_TAB_KEY)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.restoreAllMocks()
  })

  async function renderRail(props: ComponentProps<typeof HelpRightRail>) {
    await act(async () => {
      root.render(<HelpRightRail {...props} />)
    })
  }

  function makeArticleProps(count: number, overrides: Partial<Extract<ComponentProps<typeof HelpRightRail>['mode'], { kind: 'article' }>> = {}) {
    const headings = Array.from({ length: count }, (_, idx) => ({
      kind: 'heading' as const,
      level: idx % 4 === 0 ? 2 : 3,
      text: idx === 0 ? 'Overview' : idx === 10 ? 'Kafka producer' : `Section ${idx + 1}`,
      id: `section-${idx + 1}`,
    }))
    const built = buildArticleOutline(headings)
    return {
      kind: 'article' as const,
      article: helpArticles.find(a => a.id === 'dsl')!,
      headings: built.headings,
      outline: built.outline,
      sectioned: built.sectioned,
      activeSection: undefined,
      sectionHref: (id: string) => `#/docs?guide=user-guide&article=dsl&section=${id}`,
      onCopyLink: vi.fn(),
      copyStatus: '',
      isAdmin: false,
      currentHash: '#/docs?guide=user-guide&article=dsl&projectId=p1',
      ...overrides,
    }
  }

  it('renders On this page with filter, scroll-spy, and Back to top on wide desktop', async () => {
    let observerCallback: IntersectionObserverCallback | undefined
    let observerConstructions = 0
    let observerDisconnects = 0
    class MockObserver implements IntersectionObserver {
      readonly root = null
      readonly rootMargin = ''
      readonly thresholds = []
      observe = vi.fn()
      unobserve = vi.fn()
      disconnect = vi.fn(() => { observerDisconnects += 1 })
      takeRecords = vi.fn(() => [])
      constructor(cb: IntersectionObserverCallback) {
        observerConstructions += 1
        observerCallback = cb
      }
    }
    vi.stubGlobal('IntersectionObserver', MockObserver)

    const headingTargets = Array.from({ length: 18 }, (_, i) => {
      const el = document.createElement('h2')
      el.id = `section-${i + 1}`
      document.body.appendChild(el)
      return el
    })
    const mainContent = document.createElement('div')
    mainContent.className = 'main-content'
    const scrollToSpy = vi.fn()
    Object.assign(mainContent, { scrollTo: scrollToSpy })
    document.body.appendChild(mainContent)

    try {
      const articleMode = makeArticleProps(18)
      await renderRail({
        collapsed: false,
        onToggleCollapsed: vi.fn(),
        isDesktopWide: true,
        mode: articleMode,
      })

      expect(observerConstructions).toBe(1)
      expect(container.querySelectorAll('nav[aria-label="On this page"]')).toHaveLength(1)
      expect(container.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toContain('On this page')

      // Trigger IntersectionObserver scroll-spy
      await act(async () => {
        observerCallback?.([{ target: headingTargets[4], isIntersecting: true } as unknown as IntersectionObserverEntry], {} as IntersectionObserver)
      })
      expect(container.querySelector('a[aria-current="location"]')?.getAttribute('href')).toContain('section=section-5')

      // Scrolling into a child h3 keeps aria-current="location" on its parent h2 in sectioned mode
      await act(async () => {
        observerCallback?.([
          { target: headingTargets[4], isIntersecting: false } as unknown as IntersectionObserverEntry,
          { target: headingTargets[5], isIntersecting: true } as unknown as IntersectionObserverEntry,
        ], {} as IntersectionObserver)
      })
      expect(container.querySelector('a[aria-current="location"]')?.getAttribute('href')).toContain('section=section-5')

      // Unrelated parent rerenders (such as copyStatus updates) must not recreate the observer
      await renderRail({
        collapsed: false,
        onToggleCollapsed: vi.fn(),
        isDesktopWide: true,
        mode: { ...articleMode, copyStatus: 'Link copied' },
      })
      expect(observerConstructions).toBe(1)
      expect(observerDisconnects).toBe(0)

      // Long outlines (>15 headings) show section filter and match child h3 IDs directly when filtered
      const filterInput = container.querySelector<HTMLInputElement>('input[type="search"]')!
      expect(filterInput).not.toBeNull()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(filterInput, 'section 6')
        filterInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(container.querySelector('a[aria-current="location"]')?.getAttribute('href')).toContain('section=section-6')
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(filterInput, 'kafka')
        filterInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      const filteredLinks = Array.from(container.querySelectorAll('.help-rail-toc a'))
      expect(filteredLinks).toHaveLength(1)
      expect(filteredLinks[0].textContent).toBe('Kafka producer')

      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(filterInput, 'nonexistent-xyz')
        filterInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(container.textContent).toContain('No matching sections')
      const clearBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Clear filter')!
      await act(async () => { clearBtn.click() })
      expect(filterInput.value).toBe('')

      const topBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Back to top')!
      await act(async () => { topBtn.click() })
      expect(scrollToSpy).toHaveBeenCalledWith(expect.objectContaining({ top: 0 }))
    } finally {
      for (const el of headingTargets) el.remove()
      mainContent.remove()
      vi.unstubAllGlobals()
    }
  })

  it('omits On this page nav on narrow viewports so GuideMarkdownArticle keeps sole TOC ownership', async () => {
    await renderRail({
      collapsed: false,
      onToggleCollapsed: vi.fn(),
      isDesktopWide: false,
      mode: makeArticleProps(8),
    })
    expect(container.querySelector('nav[aria-label="On this page"]')).toBeNull()
    expect(container.textContent).toContain('Context & tools')
    expect(container.textContent).toContain('DSL action reference')
  })

  it('role-gates Related in APEX Load links, carries workspace scope, and persists tab choices', async () => {
    const onCopyLink = vi.fn()
    expect(getRelatedAppLinks('orientation', false, '#/docs?projectId=p1').map(l => l.href)).toContain('#/repository?projectId=p1')
    expect(getRelatedAppLinks('imports', false, '#/docs?projectId=p1&applicationId=app1').map(l => l.href)).toEqual([
      '#/scripts?mode=import&projectId=p1&applicationId=app1',
    ])
    expect(getRelatedAppLinks('imports', true, '#/docs?projectId=p1').map(l => l.href)).toEqual([
      '#/scripts?mode=import&projectId=p1',
      '#/access?setting=imports&projectId=p1',
    ])
    expect(getRelatedAppLinks('imports', true, '#/docs?projectId=p1', { canAccessSecurityPolicies: false }).map(l => l.href)).toEqual([
      '#/scripts?mode=import&projectId=p1',
    ])
    expect(getRelatedAppLinks('imports', false, '#/docs?projectId=p1', { canAccessSecurityPolicies: true }).map(l => l.href)).toEqual([
      '#/scripts?mode=import&projectId=p1',
      '#/access?setting=imports&projectId=p1',
    ])
    expect(getRelatedAppLinks('identity', true, '#/docs?projectId=p1', { canAccessSecurityPolicies: false, canUseAccessWorkspace: true }).map(l => l.href)).toEqual([
      '#/access?projectId=p1',
    ])
    expect(getRelatedAppLinks('administration', true, '#/docs?projectId=p1', { canOpenSettings: true, canManageSystem: true, canUseAccessWorkspace: false }).map(l => l.href)).toEqual([
      '#/settings?projectId=p1',
    ])
    expect(getRelatedAppLinks('toString', true, '#/docs?projectId=p1')).toEqual([])
    expect(getRelatedAppLinks('prometheus-monitoring', false, '#/docs?projectId=p1', { canOpenSettings: false, canManageSystem: false }).map(l => l.href)).toEqual([
      '#/monitoring?category=telemetry&projectId=p1',
    ])
    expect(getRelatedAppLinks('prometheus-monitoring', false, '#/docs?projectId=p1', { canOpenSettings: true, canManageSystem: false }).map(l => l.href)).toEqual([
      '#/settings?setting=prometheus-capture&projectId=p1',
      '#/monitoring?category=telemetry&projectId=p1',
    ])
    expect(getRelatedAppLinks('github', false, '#/docs?projectId=p1', { canOpenSettings: true, canManageSystem: false }).map(l => l.href)).toEqual([
      '#/settings?setting=github-policy&projectId=p1',
    ])
    expect(getRelatedAppLinks('administration', true, '#/docs?projectId=p1', { canOpenSettings: false, canManageSystem: false }).map(l => l.href)).toEqual([
      '#/access?projectId=p1',
    ])
    expect(getRelatedAppLinks('clusters', true, '#/docs?projectId=p1', { canOpenSettings: false, canManageSystem: false })).toEqual([])
    expect(getRelatedAppLinks('clusters', true, '#/docs?projectId=p1', { canOpenSettings: true, canManageSystem: true }).map(l => l.href)).toEqual([
      '#/settings?setting=clusters&projectId=p1',
    ])
    expect(getRelatedAppLinks('capabilities', false, '#/docs?projectId=p1')).toEqual([])
    expect(getRelatedAppLinks('capabilities', true, '#/docs?projectId=p1').map(l => l.href)).toEqual([
      '#/docs?guide=admin-guide&article=administration&projectId=p1',
    ])

    expect(formatHelpBuildTime('')).toBe('Local development build')
    expect(formatHelpBuildTime('dev')).toBe('Local development build')
    expect(formatHelpBuildTime('0')).toBe('Local development build')
    expect(formatHelpBuildTime('1970-01-01T00:00:00.000Z')).toBe('Local development build')
    expect(formatHelpBuildTime('1969-12-31T19:00:00-05:00')).toBe('Local development build')
    expect(formatHelpBuildTime('1970-01-01T00:00:00+05:00')).toBe('Local development build')
    expect(formatHelpBuildTime('1234')).toBe('1234')
    expect(formatHelpBuildTime('2026-11-21T08:45:00Z')).toBe('Built 2026-11-21 08:45 UTC')
    expect(formatHelpBuildTime('abc1234')).toBe('abc1234')

    await renderRail({
      collapsed: false,
      onToggleCollapsed: vi.fn(),
      isDesktopWide: true,
      mode: makeArticleProps(6, {
        article: helpArticles.find(a => a.id === 'lr-web')!,
        onCopyLink,
        isAdmin: false,
        canOpenSettings: false,
        canManageSystem: false,
        currentHash: '#/docs?guide=user-guide&article=lr-web&projectId=p1',
      }),
    })

    const contextTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent === 'Context & tools')!
    await act(async () => { contextTab.click() })
    expect(window.localStorage.getItem(HELP_RIGHT_RAIL_TAB_KEY)).toBe('context')
    expect(container.querySelector('a[href*="#/access"]')).toBeNull()
    expect(container.querySelector('a[href="#/scripts?mode=import&projectId=p1"]')).not.toBeNull()
    expect(container.textContent).toContain('Import fidelity and repairs')

    await renderRail({
      collapsed: false,
      onToggleCollapsed: vi.fn(),
      isDesktopWide: true,
      mode: makeArticleProps(6, {
        article: helpArticles.find(a => a.id === 'ai-workflows')!,
        onCopyLink,
        isAdmin: false,
        canOpenSettings: false,
        canManageSystem: false,
        currentHash: '#/docs?guide=user-guide&article=ai-workflows&projectId=p1',
      }),
    })
    expect(container.querySelector('a[href*="#/settings"]')).toBeNull()

    const copyBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Copy article link')!
    await act(async () => { copyBtn.click() })
    expect(onCopyLink).toHaveBeenCalledTimes(1)
  })

  it('supports collapsed restore toggle and Swagger mode Categories & API guide tabs', async () => {
    const onToggleCollapsed = vi.fn()
    await renderRail({
      collapsed: true,
      onToggleCollapsed,
      isDesktopWide: true,
      mode: makeArticleProps(6),
    })
    const restoreBtn = container.querySelector<HTMLButtonElement>('button.settings-right-rail-restore')!
    expect(restoreBtn.textContent).toContain('Help tools')
    await act(async () => { restoreBtn.click() })
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)

    const onSelectCategory = vi.fn()
    const onDownloadOpenApi = vi.fn()
    await renderRail({
      collapsed: false,
      onToggleCollapsed,
      isDesktopWide: true,
      mode: {
        kind: 'swagger',
        title: 'APEX Load API',
        version: '2.0.0',
        serverUrl: 'https://load.example.test',
        totalOperations: 42,
        filteredCount: 12,
        categories: [
          { name: 'Test Execution', count: 5, totalCount: 15 },
          { name: 'Script Authoring', count: 7, totalCount: 27 },
        ],
        selectedCategory: 'Test Execution',
        onSelectCategory,
        onDownloadOpenApi,
        downloadStatus: '',
        accessSummary: { accessible: 30, total: 42, loaded: true, error: false },
      },
    })

    const testExecBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.help-rail-category-btn'))
      .find(btn => btn.textContent?.includes('Script Authoring'))!
    await act(async () => { testExecBtn.click() })
    expect(onSelectCategory).toHaveBeenCalledWith('Script Authoring')

    const guideTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent === 'API guide')!
    await act(async () => { guideTab.click() })
    expect(container.textContent).toContain('30 of 42 endpoints in my access')
    expect(container.querySelector('a[href="#/docs?guide=general&article=authentication"]')?.textContent).toBe('API authentication')
    const downloadBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Download OpenAPI spec')!
    await act(async () => { downloadBtn.click() })
    expect(onDownloadOpenApi).toHaveBeenCalledTimes(1)
  })

  it('tracks (width > 1320px) via matchMedia with innerWidth > 1320 fallback and removes listeners on unmount', async () => {
    function HookProbe() {
      const { isDesktopWide } = useHelpRightRailState()
      return <div data-testid="help-wide-probe">{String(isDesktopWide)}</div>
    }

    const originalMatchMediaDesc = Object.getOwnPropertyDescriptor(window, 'matchMedia')
    const originalWidth = window.innerWidth
    const queries: string[] = []
    let wideMatches = false
    const listeners = new Set<() => void>()
    const addSpy = vi.fn()
    const removeSpy = vi.fn()

    try {
      Object.defineProperty(window, 'matchMedia', {
        configurable: true,
        writable: true,
        value: (query: string) => {
          queries.push(query)
          return {
            media: query,
            get matches() { return wideMatches },
            onchange: null,
            addEventListener: (_type: string, cb: () => void) => {
              addSpy(query)
              listeners.add(cb)
            },
            removeEventListener: (_type: string, cb: () => void) => {
              removeSpy(query)
              listeners.delete(cb)
            },
            dispatchEvent: () => true,
          }
        },
      })

      await act(async () => {
        root.render(<HookProbe />)
      })
      expect(queries).toContain('(width > 1320px)')
      expect(container.querySelector('[data-testid="help-wide-probe"]')?.textContent).toBe('false')

      wideMatches = true
      await act(async () => {
        listeners.forEach(cb => cb())
      })
      expect(container.querySelector('[data-testid="help-wide-probe"]')?.textContent).toBe('true')

      await act(async () => {
        root.unmount()
      })
      expect(addSpy).toHaveBeenCalledWith('(width > 1320px)')
      expect(removeSpy).toHaveBeenCalledWith('(width > 1320px)')

      // Fallback when matchMedia is unavailable uses window.innerWidth > 1320.
      delete (window as { matchMedia?: unknown }).matchMedia
      root = createRoot(container)
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1320 })
      await act(async () => {
        root.render(<HookProbe />)
      })
      expect(container.querySelector('[data-testid="help-wide-probe"]')?.textContent).toBe('false')

      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1321 })
      await act(async () => {
        window.dispatchEvent(new Event('resize'))
      })
      expect(container.querySelector('[data-testid="help-wide-probe"]')?.textContent).toBe('true')
    } finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
      if (originalMatchMediaDesc) Object.defineProperty(window, 'matchMedia', originalMatchMediaDesc)
      else delete (window as { matchMedia?: unknown }).matchMedia
    }
  })
})
