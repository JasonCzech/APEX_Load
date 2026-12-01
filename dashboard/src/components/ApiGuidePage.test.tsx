// @vitest-environment jsdom
import { act, type ComponentProps } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { loadHelpCodeView } from './helpCodeViewLoader'
import { helpArticles, loadHelpSource } from '../helpContent'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import ApiGuidePage from './ApiGuidePage'

const browserApi = vi.hoisted(() => ({ capabilities: vi.fn(), tables: vi.fn() }))
vi.mock('./databaseBrowserModel', () => ({ databaseBrowserApi: browserApi }))

function Topbar() {
  const contribution = useActiveTopbarContribution()
  return <div data-testid="topbar" data-document-title={contribution?.documentTitle || ''}>{contribution?.title}{contribution?.controls}</div>
}
const access = (ids: string[]) => [{ id: 'test', name: 'Test', description: '', operations: ids.map(id => ({ id, label: id, allowed: true })) }]
describe('Help documentation', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    window.history.replaceState(null, '', '/')
    container = document.createElement('div'); document.body.append(container); root = createRoot(container)

  })
  afterEach(async () => { await act(async () => root.unmount()); container.remove(); vi.restoreAllMocks() })
  async function render(props: ComponentProps<typeof ApiGuidePage> = {}) {
    await act(async () => { root.render(<TopbarContributionProvider><Topbar /><ApiGuidePage {...props} /></TopbarContributionProvider>); await Promise.all(helpArticles.map(loadHelpSource)) })
  }
  async function navigate(hash: string) { await act(async () => { window.location.hash = hash; window.dispatchEvent(new HashChangeEvent('hashchange')); await Promise.all(helpArticles.map(loadHelpSource)) }) }
  it('canonicalizes repository heading fragments before selecting and focusing their help section', async () => {
    await navigate('#/docs?guide=user-guide&article=messaging&section=webapi-execution-support-matrix')
    await render()
    expect(window.location.hash).toContain('article=web-api-support')
    expect(window.location.hash).toContain('section=web-api-execution-support-matrix')
    expect(container.querySelector('#web-api-execution-support-matrix')).not.toBeNull()
    expect(container.textContent).not.toContain('That section is not available')
  })
  it('starts with a self-contained first test and five semantic areas for administrators', async () => {
    await render({ effectiveAccessResources: access(['manage_system']) })
    expect(container.querySelector('[data-testid="topbar"]')?.textContent).toContain('Help & documentation')
    expect(container.querySelector('[data-testid="topbar"] nav[aria-label="Help areas"]')?.classList.contains('topbar-page-section-toggle')).toBe(true)
    expect(Array.from(container.querySelectorAll('nav[aria-label="Help areas"] a')).map(a => a.textContent)).toEqual(['Getting Started', 'User Guide', 'Administration', 'API & Automation', 'Troubleshooting'])
    expect(container.textContent).toContain('Your first test')
    expect(container.textContent).toContain('First_HTTP_Test')
    expect(container.querySelector('[data-table-pagination="off"]')).not.toBeNull()
    expect(container.querySelector('h2')?.textContent).toBe('In this area')
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Your first test')
  })
  it('makes operator code examples keyboard-focusable with an accessible name', async () => {
    await navigate('#/docs?guide=user-guide&article=dsl-operator-guide')
    await render()
    const examples = Array.from(container.querySelectorAll<HTMLElement>('[role="region"][aria-label="json code example"]'))
    expect(examples).toHaveLength(7)
    // The highlighted views load lazily; the plain source shows until then.
    await act(async () => { await loadHelpCodeView() })
    expect(examples.every(example => example.querySelector('.cm-editor'))).toBe(true)
    for (const example of examples) {
      expect(example.tabIndex).toBe(0)
      example.focus()
      expect(document.activeElement).toBe(example)
      expect(example.querySelector('.cm-editor')).not.toBeNull()
      expect(() => JSON.parse(example.dataset.code!)).not.toThrow()
    }
  })
  it('preserves MCP and authentication aliases inside API & Automation', async () => {
    await render({ activePage: 'mcp' })
    expect(container.textContent).toContain('MCP setup')
    expect(container.textContent).toContain('.venv/bin/python')
    const shellExample = container.querySelector('.markdown-code-editor[data-language="bash"]')
    await act(async () => { await loadHelpCodeView() })
    expect(shellExample?.querySelector('.cm-content span')).not.toBeNull()
    expect(container.querySelector('nav[aria-label="Help areas"] a[aria-current="page"]')?.textContent).toBe('API & Automation')
    await navigate('#/docs?guide=authentication')
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('API authentication')
    expect(container.textContent).toContain('Service-account requests must satisfy both RBAC role checks and token scopes')
  })
  it('guards both area and article-level administrator deep links', async () => {
    await render({ activePage: 'admin-guide', effectiveAccessResources: access(['view_scripts']) })
    expect(container.querySelector('nav[aria-label="Help areas"]')?.textContent).not.toContain('Administration')
    expect(container.textContent).toContain('Your first test')
    await navigate('#/docs?guide=user-guide&article=identity')
    expect(container.textContent).toContain('Administration requires administrative access')
    // The address names the article actually shown, not the denied one.
    expect(window.location.hash).not.toContain('article=identity')
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Your first test')
  })
  it('does not expose administration while access is unresolved or failed', async () => {
    await render({ activePage: 'admin-guide', effectiveAccessResources: access(['manage_system']), effectiveAccessLoaded: false })
    expect(container.textContent).toContain('Loading help access…')
    expect(container.querySelector('.markdown-body')).toBeNull()
    await render({ activePage: 'admin-guide', effectiveAccessResources: access(['manage_system']), effectiveAccessError: true })
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Your first test')
  })
  it('keeps public help available while permissions load', async () => {
    await navigate('#/docs?guide=user-guide&article=scenarios')
    await render({ effectiveAccessLoaded: false })
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Model load')
    expect(container.querySelector('.markdown-body')?.textContent).toContain('250 VUsers')
    expect(container.textContent).not.toContain('Loading help access…')
  })
  it('preserves an administrator section link while access loads, then opens the permitted section', async () => {
    const target = '#/docs?guide=admin-guide&article=platform&section=resolving-an-unproven-generator-evacuation'
    await navigate(target)
    await render({ effectiveAccessLoaded: false, effectiveAccessResources: access(['manage_system']) })
    expect(window.location.hash).toBe(target)
    expect(container.textContent).toContain('Loading help access…')
    expect(container.textContent).not.toContain('Administration requires administrative access')
    expect(container.querySelector('.markdown-body')).toBeNull()
    await render({ effectiveAccessLoaded: true, effectiveAccessResources: access(['manage_system']) })
    expect(window.location.hash).toContain('section=resolving-an-unproven-generator-evacuation')
    expect(container.querySelector('#resolving-an-unproven-generator-evacuation')).not.toBeNull()
    expect(container.textContent).not.toContain('Loading help access…')
    expect(container.textContent).not.toContain('Administration requires administrative access')
  })
  it.each(['denied', 'failed'] as const)('does not keep an administrator link after access is %s', async outcome => {
    const target = '#/docs?guide=admin-guide&article=platform&section=resolving-an-unproven-generator-evacuation'
    await navigate(target)
    await render({ effectiveAccessLoaded: false })
    expect(window.location.hash).toBe(target)
    await render({ effectiveAccessLoaded: outcome === 'denied', effectiveAccessError: outcome === 'failed', effectiveAccessResources: access(['view_scripts']) })
    expect(window.location.hash).not.toContain('article=platform')
    expect(container.textContent).toContain('Administration requires administrative access')
    expect(container.querySelector('#resolving-an-unproven-generator-evacuation')).toBeNull()
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Your first test')
  })
  it('renders a bounded task article and safe in-app references', async () => {
    await navigate('#/docs?guide=user-guide&article=scenarios')
    await render()
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Model load')
    expect(container.querySelector('.markdown-body')?.textContent).toContain('250 VUsers')
    expect(container.querySelector('.markdown-body')?.textContent).not.toContain('The Access Console')
    await navigate('#/repository-guide?article=api-workflows')
    expect(container.querySelector('a[href="#/swagger"]')).not.toBeNull()
    expect(container.querySelector('.markdown-body')?.textContent).not.toContain('does not yet wait for run N')
  })
  it('removes indexed administrator results immediately when access changes', async () => {
    await render({ effectiveAccessResources: access(['manage_system']) })
    const input = container.querySelector<HTMLInputElement>('input[type="search"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'Controller startup compatibility')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 200)) })
    expect(container.querySelector('.help-search-results')?.textContent).toContain('Controller startup compatibility')
    await render({ effectiveAccessResources: access(['view_scripts']) })
    expect(Array.from(container.querySelectorAll('.help-search-results li a')).some(a => a.textContent === 'Controller startup compatibility')).toBe(false)
  })
  it('updates copyable API examples only for a safe controller URL', async () => {
    await navigate('#/docs?guide=general&article=api-overview'); await render()
    const input = container.querySelector<HTMLInputElement>('input[type="url"]')!
    const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
    const update = async (value: string) => act(async () => { setValue.call(input, value); input.dispatchEvent(new Event('input', { bubbles: true })) })
    await update('https://load.example.test:8443/api/v1')
    expect(container.querySelector('.markdown-body')?.textContent).toContain('export APEXLOAD_URL=https://load.example.test:8443/api/v1')
    for (const invalid of ['https://load.example.test/;whoami', 'https://user:password@load.example.test/api/v1', 'javascript:alert(1)', 'https://load.example.test/api/v1?token=secret']) {
      await update(invalid)
      expect(input.getAttribute('aria-invalid')).toBe('true')
      expect(container.querySelector('.markdown-body')?.textContent).not.toContain(invalid)
    }
  })
  it('canonicalizes source section links to the correct task article', async () => {
    await navigate('#/docs?guide=user-guide&article=orientation&section=validating-and-replaying'); await render()
    expect(window.location.hash).toContain('article=replay')
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Validate & replay')
    expect(container.querySelector('nav[aria-label="Help articles"] a[aria-current="page"]')?.textContent).toBe('Validate & replay')
  })
  it('reports an unknown article and falls back to a usable guide', async () => {
    await navigate('#/docs?article=unknown'); await render()
    expect(container.textContent).toContain('That article is not in this build')
    expect(container.querySelector('.help-article-header h2')?.textContent).toBe('Your first test')
  })
  it('copies the displayed example and its shareable article URL', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    await render()
    const buttons = Array.from(container.querySelectorAll('button'))
    await act(async () => buttons.find(b => b.textContent === 'Copy example')!.click())
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('HTTPServer'))
    expect(container.textContent).toContain('Copied')
    await act(async () => buttons.find(b => b.textContent === 'Copy article link')!.click())
    expect(writeText).toHaveBeenLastCalledWith(expect.stringContaining('article=first-test'))
  })
  it('keeps a useful recovery message if clipboard access fails', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) } })
    await render()
    await act(async () => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Copy example')!.click())
    expect(container.textContent).toContain('Copy unavailable. Select the example and copy manually.')
  })
  it('extends the left sidebar index down towards the bottom edge and updates dynamically', async () => {
    await navigate('#/docs?guide=user-guide&article=scenarios')
    await render()
    const sidebar = container.querySelector<HTMLElement>('.help-sidebar')
    expect(sidebar).not.toBeNull()

    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 800 })
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
    vi.spyOn(sidebar!, 'getBoundingClientRect').mockReturnValue({
      top: 200,
      bottom: 744,
      left: 100,
      right: 364,
      width: 264,
      height: 544,
      x: 100,
      y: 200,
      toJSON: () => {},
    })

    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })

    // Available height: 800 - 200 - 28 = 572px
    expect(sidebar?.style.getPropertyValue('--help-sidebar-max-height')).toBe('572px')

    // Factoring in dashboard zoom
    document.documentElement.style.setProperty('--dashboard-zoom', '1.25')
    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    // Available height: Math.floor((800 - 200) / 1.25 - 28) = 452px
    expect(sidebar?.style.getPropertyValue('--help-sidebar-max-height')).toBe('452px')
    document.documentElement.style.removeProperty('--dashboard-zoom')

    // On narrow screens (<= 1100px), custom max-height is removed
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 900 })
    await act(async () => {
      window.dispatchEvent(new Event('resize'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    expect(sidebar?.style.getPropertyValue('--help-sidebar-max-height')).toBe('')

    // Unmounting cleans up event listeners
    const removeListenerSpy = vi.spyOn(window, 'removeEventListener')
    await act(async () => root.unmount())
    expect(removeListenerSpy).toHaveBeenCalledWith('resize', expect.any(Function))
  })

  describe('data model links into the database browser', () => {
    const openDataModel = () => navigate('#/docs?guide=admin-guide&article=data-model')
    const settle = () => act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    const tableLinks = () => Array.from(container.querySelectorAll<HTMLAnchorElement>('a[href*="setting=database"][href*="resourceId="]'))
    beforeEach(() => {
      browserApi.capabilities.mockReset().mockResolvedValue({ enabled: true, read_only: true, max_page_size: 200, timeout_seconds: 3 })
      browserApi.tables.mockReset().mockResolvedValue({ backend: 'sqlite', tables: [{ name: 'tests' }, { name: 'projects' }] })
    })

    it('links known tables for system administrators while the browser is on', async () => {
      await openDataModel()
      await render({ effectiveAccessResources: access(['manage_system']) })
      await settle()
      const links = tableLinks()
      expect(links.length).toBeGreaterThan(0)
      expect(new Set(links.map(link => new URLSearchParams(link.getAttribute('href')!.split('?')[1]).get('resourceId')))).toEqual(new Set(['tests', 'projects']))
    })

    it('keeps names plain when the browser is off', async () => {
      browserApi.capabilities.mockResolvedValue({ enabled: false, read_only: true, max_page_size: 200, timeout_seconds: 3 })
      await openDataModel()
      await render({ effectiveAccessResources: access(['manage_system']) })
      await settle()
      expect(tableLinks()).toEqual([])
      expect(browserApi.tables).not.toHaveBeenCalled()
    })

    it('asks nothing of the browser for administrators without manage_system', async () => {
      await openDataModel()
      await render({ effectiveAccessResources: access(['manage_users']) })
      await settle()
      // The article itself is open to them; only the links are withheld.
      expect(container.textContent).toContain('test_notes')
      expect(tableLinks()).toEqual([])
      expect(browserApi.capabilities).not.toHaveBeenCalled()
    })

    it('does not link tables in other articles', async () => {
      await navigate('#/docs?guide=admin-guide&article=administration')
      await render({ effectiveAccessResources: access(['manage_system']) })
      await settle()
      expect(browserApi.capabilities).not.toHaveBeenCalled()
    })
  })

  it('provides article-specific documentTitle and syncs denied fallback without repeating replaceState', async () => {
    const replaceSpy = vi.spyOn(window.history, 'replaceState')
    await render({ activePage: 'admin-guide', effectiveAccessResources: access(['view_scripts']) })
    expect(container.querySelector('[data-testid="topbar"]')?.getAttribute('data-document-title')).toBe('Your first test — Help & documentation')
    expect(container.textContent).toContain('Administration requires administrative access')
    expect(window.location.hash).toBe('#/docs?article=first-test')
    expect(replaceSpy).toHaveBeenCalledTimes(1)

    await navigate('#/docs?guide=user-guide&article=scenarios')
    expect(container.querySelector('[data-testid="topbar"]')?.getAttribute('data-document-title')).toBe('Model load — Help & documentation')
    expect(container.textContent).not.toContain('Administration requires administrative access')

    await navigate('#/docs?guide=getting-started&article=first-test')
    expect(container.textContent).not.toContain('Administration requires administrative access')
  })

  it('keeps denied-admin banner across workspace scope canonicalization and drops denied section without stealing cold focus', async () => {
    await navigate('#/docs?guide=admin-guide&article=platform&section=resolving-an-unproven-generator-evacuation&projectId=p1')
    await render({ effectiveAccessResources: access(['view_scripts']) })
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(window.location.hash).toBe('#/docs?article=first-test&projectId=p1')
    expect(container.textContent).toContain('Administration requires administrative access')
    expect(container.textContent).not.toContain('That section is not available in this build')
    expect(document.activeElement).not.toBe(container.querySelector('.help-article-header h2'))

    await navigate('#/docs?article=first-test&projectId=p1&applicationId=app1&releaseId=rel1')
    expect(container.textContent).toContain('Administration requires administrative access')

    await navigate('#/docs?article=first-test&section=overview&projectId=p1&applicationId=app1&releaseId=rel1')
    expect(container.textContent).not.toContain('Administration requires administrative access')
  })

  it('keeps Search warm across navigation, restores focus on Show all, and recovers if cleared mid-load', async () => {
    await render({ effectiveAccessResources: access(['manage_system']) })
    const input = () => container.querySelector<HTMLInputElement>('input[type="search"]')!
    const setSearch = async (value: string) => {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input(), value)
        input().dispatchEvent(new Event('input', { bubbles: true }))
      })
    }

    // Cancelling before the 150ms timer or load completes must never trap loading = true.
    await setSearch('replay')
    await setSearch('')
    expect(container.querySelector('.help-search-results')).toBeNull()

    await setSearch('har_finalization_budget_exhausted')
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 200)) })
    expect(container.querySelector('.help-search-results [role="status"]')?.textContent).toBe('1 matching article')
    expect(container.querySelector('.help-search-area-badge')?.textContent).toBe('User Guide')
    expect(container.querySelector('.help-search-results mark')?.textContent?.toLowerCase()).toBe('har_finalization_budget_exhausted')

    await navigate('#/docs?guide=user-guide&article=scenarios')
    expect(input().value).toBe('')

    // Second search runs synchronously without waiting on the cold-load debounce timer or flashing Searching...
    await setSearch('test')
    expect(container.querySelector('.help-search-results [role="status"]')?.textContent).not.toBe('Searching documentation…')
    const initialLinks = Array.from(container.querySelectorAll<HTMLAnchorElement>('.help-search-results li a'))
    expect(initialLinks.length).toBeLessThanOrEqual(20)
    const showAllButton = container.querySelector<HTMLButtonElement>('.help-search-show-all')
    expect(showAllButton).not.toBeNull()
    await act(async () => { showAllButton!.click() })
    const expandedLinks = Array.from(container.querySelectorAll<HTMLAnchorElement>('.help-search-results li a'))
    expect(expandedLinks.length).toBeGreaterThan(20)
    expect(document.activeElement).toBe(expandedLinks[20])
  })

  it('restores focus to the article heading when an unmounting link navigates without a section, while keeping sidebar focus', async () => {
    await navigate('#/docs?guide=user-guide&article=dsl')
    await render()
    const inlineLink = container.querySelector<HTMLAnchorElement>('.help-reading-pane a[href="#/docs?guide=user-guide&article=dsl-operator-guide"]')!
    inlineLink.focus()
    expect(document.activeElement).toBe(inlineLink)
    await navigate('#/docs?guide=user-guide&article=dsl-operator-guide')
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement).toBe(container.querySelector('.help-article-header h2'))

    // Clearing #section within the same article via an unmounting search link also restores focus.
    await navigate('#/docs?guide=user-guide&article=scenarios&section=sizing-from-a-goal')
    const ephemeralButton = document.createElement('button')
    document.body.appendChild(ephemeralButton)
    ephemeralButton.focus()
    ephemeralButton.remove()
    await navigate('#/docs?guide=user-guide&article=scenarios')
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement).toBe(container.querySelector('.help-article-header h2'))

    const sidebarLink = container.querySelector<HTMLAnchorElement>('nav[aria-label="Help articles"] a[href="#/docs?guide=user-guide&article=dsl"]')!
    sidebarLink.focus()
    await navigate('#/docs?guide=user-guide&article=dsl')
    await act(async () => { await new Promise(resolve => requestAnimationFrame(resolve)) })
    expect(document.activeElement).toBe(sidebarLink)
  })

  it('preserves Controller API URL across in-article section navigation', async () => {
    await navigate('#/docs?guide=general&article=api-overview')
    await render()
    const input = container.querySelector<HTMLInputElement>('input[type="url"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'https://custom.apex.example/api/v1')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await navigate('#/docs?guide=general&article=api-overview&section=start-with-the-rest-api')
    expect(container.querySelector<HTMLInputElement>('input[type="url"]')?.value).toBe('https://custom.apex.example/api/v1')
  })

  it('preserves active HelpSearch query across workspace scope canonicalization but clears on article navigation', async () => {
    await navigate('#/docs?projectId=p1')
    await render()
    const input = () => container.querySelector<HTMLInputElement>('input[type="search"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input(), 'har_finalization_budget_exhausted')
      input().dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 200)) })
    expect(container.querySelector('.help-search-results [role="status"]')?.textContent).toBe('1 matching article')

    await navigate('#/docs?projectId=p1&applicationId=app1&releaseId=rel1')
    expect(input().value).toBe('har_finalization_budget_exhausted')
    expect(container.querySelector('.help-search-results [role="status"]')?.textContent).toBe('1 matching article')

    await navigate('#/docs?guide=user-guide&article=scenarios&projectId=p1&applicationId=app1&releaseId=rel1')
    expect(input().value).toBe('')
    expect(container.querySelector('.help-search-results')).toBeNull()
  })

  it('owns a single On this page landmark across wide and narrow viewports and renders balanced sidebar groups', async () => {
    const prevInnerWidth = window.innerWidth
    window.localStorage.removeItem('apexload.help.rightRailCollapsed')
    window.localStorage.removeItem('apexload.help.rightRailTab')
    await import('./HelpRightRail')
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
      await navigate('#/docs?guide=user-guide&article=scenarios')
      await render()

      expect(container.querySelectorAll('nav[aria-label="On this page"]')).toHaveLength(1)
      expect(container.querySelector('[data-testid="help-right-rail"] nav[aria-label="On this page"]')).not.toBeNull()
      expect(container.querySelector('.guide-markdown-article nav[aria-label="On this page"]')).toBeNull()

      const groupTitles = Array.from(container.querySelectorAll('nav[aria-label="Help articles"] .help-article-group h3')).map(h => h.textContent)
      expect(groupTitles).toEqual([
        'Core workflows',
        'Shared data & coordination',
        'Analysis and evidence',
        'Authoring & DSL reference',
        'Protocols & runtimes',
        'Monitoring & observability',
        'Import & migration coverage',
      ])

      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1000 })
      await act(async () => {
        window.dispatchEvent(new Event('resize'))
      })
      expect(container.querySelectorAll('nav[aria-label="On this page"]')).toHaveLength(1)
      expect(container.querySelector('[data-testid="help-right-rail"] nav[aria-label="On this page"]')).toBeNull()
      expect(container.querySelector('.guide-markdown-article nav[aria-label="On this page"]')).not.toBeNull()

      await navigate('#/docs?guide=general&article=api-overview')
      const apiRefLink = container.querySelector('nav[aria-label="Help articles"] ul a[href="#/swagger"]')
      expect(apiRefLink?.closest('.help-article-group')?.querySelector('h3')?.textContent).toBe('Interactive reference')
    } finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: prevInnerWidth })
      window.localStorage.removeItem('apexload.help.rightRailCollapsed')
      window.localStorage.removeItem('apexload.help.rightRailTab')
    }
  })

  it('passes fine-grained settings permissions into HelpRightRail related links', async () => {
    const prevInnerWidth = window.innerWidth
    window.localStorage.setItem('apexload.help.rightRailTab', 'context')
    await import('./HelpRightRail')
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1440 })
      await navigate('#/docs?guide=user-guide&article=github')
      await render({ effectiveAccessResources: access(['view_scripts']) })
      expect(container.querySelector('[data-testid="help-right-rail"] a[href*="#/settings"]')).toBeNull()

      await render({ effectiveAccessResources: access(['manage_projects']) })
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/settings?setting=github-policy"]')).not.toBeNull()
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/settings?setting=github"]')).toBeNull()

      await render({ effectiveAccessResources: access(['manage_system']) })
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/settings?setting=github"]')).not.toBeNull()

      await navigate('#/docs?guide=user-guide&article=imports')
      await render({ effectiveAccessResources: access(['manage_users']) })
      expect(container.querySelector('[data-testid="help-right-rail"] a[href*="#/access?setting=imports"]')).toBeNull()
      await render({ effectiveAccessResources: access(['manage_projects']) })
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/access?setting=imports"]')).not.toBeNull()

      await render({ effectiveAccessResources: access(['manage_users']) })
      await navigate('#/docs?guide=admin-guide&article=administration')
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/access"]')).not.toBeNull()
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/settings"]')).toBeNull()
      expect(container.querySelector('details.help-embedded-reference summary')?.textContent).toBe('CloudTest compatibility and delivery reference')
      expect(container.querySelector('.help-version')?.textContent).not.toContain('1970-01-01')

      await render({ effectiveAccessResources: access(['manage_system']) })
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/settings"]')).not.toBeNull()
      expect(container.querySelector('[data-testid="help-right-rail"] a[href="#/access"]')).toBeNull()

      await navigate('#/docs?guide=general&article=api-overview')
      await render({ effectiveAccessResources: access(['view_scripts']) })
      const urlInput = container.querySelector<HTMLInputElement>('.help-controller-url input[type="url"]')!
      expect(urlInput.id).toBeTruthy()
      const urlLabel = container.querySelector<HTMLLabelElement>(`label[for="${urlInput.id}"]`)!
      expect(urlLabel.textContent).toBe('Controller API URL')
      expect(urlLabel.contains(urlInput)).toBe(false)
      const hintId = urlInput.getAttribute('aria-describedby')!
      expect(hintId).toBeTruthy()
      expect(document.getElementById(hintId)?.textContent).toContain('Examples below use this URL.')
    } finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: prevInnerWidth })
      window.localStorage.removeItem('apexload.help.rightRailCollapsed')
      window.localStorage.removeItem('apexload.help.rightRailTab')
    }
  })

  it('resolves every internal #/docs article link in dashboard sources to a cataloged article', async () => {
    const modules = import.meta.glob<string>(
      ['../**/*.{ts,tsx}', '!../**/*.test.{ts,tsx}', '!../test/**'],
      { query: '?raw', import: 'default', eager: true },
    )
    const knownArticleIds = new Set(helpArticles.map(article => article.id))
    const broken: string[] = []
    for (const [file, source] of Object.entries(modules)) {
      for (const match of source.matchAll(/#\/docs\?[^'"`\s)]*/g)) {
        const query = match[0].slice('#/docs?'.length)
        const article = new URLSearchParams(query).get('article')
        if (article && !knownArticleIds.has(article)) {
          broken.push(`${file}: ${article}`)
        }
      }
    }
    expect(broken).toEqual([])
  })
})
