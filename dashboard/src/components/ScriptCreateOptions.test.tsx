// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AuthoringComponent, AuthoringTemplate } from '../types'
import ScriptCreateOptions, { type StartNewCategory } from './ScriptCreateOptions'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  listAuthoringTemplates: vi.fn(),
  listAuthoringComponents: vi.fn(),
  listAuthoringCapabilities: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

vi.mock('../hooks/TopbarContributionProvider', () => ({
  useHasTopbarContributionProvider: () => false,
}))

describe('ScriptCreateOptions concise row actions', () => {
  let container: HTMLDivElement
  let root: Root

  const sampleTemplate: AuthoringTemplate = {
    id: 'tpl-http-smoke',
    name: 'HTTP API Smoke & Latency Baseline',
    description: 'Baseline health and latency probe.',
    protocol: 'http',
    use_case: 'API smoke',
    tags: ['rest', 'smoke'],
    script: {
      name: 'HTTP API Smoke & Latency Baseline',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ type: 'http', name: 'Health check', method: 'GET', target: '/health' }],
    },
  }

  const whitespaceNameTemplate: AuthoringTemplate = {
    ...sampleTemplate,
    id: 'tpl-unnamed',
    name: '   ',
  }

  const sampleComponent: AuthoringComponent = {
    id: 'cmp-oauth-login',
    name: 'Enterprise OAuth2 Token Exchange Block',
    kind: 'auth_flow',
    summary: 'Exchanges client credentials for a bearer token.',
    protocols: ['http'],
    tags: ['oauth2'],
    actions: [{ type: 'http', name: 'Token exchange', method: 'POST', target: '/oauth/token' }],
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    vi.clearAllMocks()
    apiMock.listAuthoringTemplates.mockResolvedValue({ templates: [sampleTemplate, whitespaceNameTemplate] })
    apiMock.listAuthoringComponents.mockResolvedValue({ components: [sampleComponent] })
    apiMock.listAuthoringCapabilities.mockResolvedValue({ import_surfaces: [] })
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  async function renderCreateOptions(category: StartNewCategory, overrides: Partial<Parameters<typeof ScriptCreateOptions>[0]> = {}) {
    const callbacks = {
      onBack: vi.fn(),
      onStartApiScript: vi.fn(),
      onStartSoapScript: vi.fn(),
      onStartJavaHttpScript: vi.fn(),
      onStartWebSocketScript: vi.fn(),
      onStartGrpcScript: vi.fn(),
      onStartDatabaseScript: vi.fn(),
      onStartNetworkScript: vi.fn(),
      onStartWebScript: vi.fn(),
      onOpenRecorder: vi.fn(),
      onStartJmsScript: vi.fn(),
      onStartKafkaScript: vi.fn(),
      onStartTemplateScript: vi.fn(),
      onComposeComponent: vi.fn(),
      onOpenImportSurface: vi.fn(),
      ...overrides,
    }
    await act(async () => {
      root.render(
        <ScriptCreateOptions
          workflow="start-new"
          category={category}
          {...callbacks}
        />,
      )
    })
    await act(async () => {
      await Promise.resolve()
      await Promise.resolve()
    })
    return callbacks
  }

  it('renders concise nowrap Use buttons for starter templates with WCAG 2.5.3 aria-labels', async () => {
    const callbacks = await renderCreateOptions('templates')

    const workflowTabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Script creation workflows"] [role="tab"]'))
    for (const tab of workflowTabs) {
      if (tab.getAttribute('aria-selected') === 'true') {
        const controlledId = tab.getAttribute('aria-controls')
        expect(controlledId).toBeTruthy()
        expect(document.getElementById(controlledId!)?.getAttribute('role')).toBe('tabpanel')
      } else {
        expect(tab.hasAttribute('aria-controls')).toBe(false)
      }
    }

    const panel = container.querySelector('[role="tabpanel"][aria-labelledby$="-start-cat-tab-templates-label"]')!
    expect(document.getElementById(panel.getAttribute('aria-labelledby') || '')?.textContent).toBe('Starter templates')
    expect(container.querySelector('[role="tab"][aria-controls="' + panel.id + '"]')).toBeTruthy()
    const buttons = Array.from(panel.querySelectorAll<HTMLButtonElement>('tbody button'))
    expect(buttons).toHaveLength(2)

    expect(buttons[0].textContent).toBe('Use')
    expect(buttons[0].style.whiteSpace).toBe('nowrap')
    expect(buttons[0].getAttribute('aria-label')).toBe('Use HTTP API Smoke & Latency Baseline')
    expect(buttons[0].getAttribute('aria-label')!.startsWith(buttons[0].textContent!)).toBe(true)

    expect(buttons[1].textContent).toBe('Use')
    expect(buttons[1].getAttribute('aria-label')).toBe('Use template')

    await act(async () => {
      buttons[0].click()
    })
    expect(callbacks.onStartTemplateScript).toHaveBeenCalledWith(sampleTemplate.script)
  })

  it('renders concise nowrap Open buttons for blank editors with WCAG 2.5.3 aria-labels', async () => {
    const callbacks = await renderCreateOptions('editors')

    const panel = container.querySelector('[role="tabpanel"][aria-labelledby$="-start-cat-tab-editors-label"]')!
    expect(document.getElementById(panel.getAttribute('aria-labelledby') || '')?.textContent).toBe('Blank & assisted editors')
    const buttons = Array.from(panel.querySelectorAll<HTMLButtonElement>('tbody button'))
    expect(buttons.length).toBeGreaterThanOrEqual(2)

    for (const button of buttons) {
      expect(button.textContent).toBe('Open')
      expect(button.style.whiteSpace).toBe('nowrap')
      const ariaLabel = button.getAttribute('aria-label') || ''
      expect(ariaLabel.startsWith('Open ')).toBe(true)
    }

    const apiEditorButton = buttons.find(button => button.getAttribute('aria-label') === 'Open API Visual Editor')!
    expect(apiEditorButton).toBeDefined()
    await act(async () => {
      apiEditorButton.click()
    })
    expect(callbacks.onStartApiScript).toHaveBeenCalledTimes(1)
  })

  it('renders concise nowrap Compose buttons for reusable blocks with WCAG 2.5.3 aria-labels', async () => {
    const callbacks = await renderCreateOptions('blocks')

    const panel = container.querySelector('[role="tabpanel"][aria-labelledby$="-start-cat-tab-blocks-label"]')!
    expect(document.getElementById(panel.getAttribute('aria-labelledby') || '')?.textContent).toBe('Reusable blocks')
    const buttons = Array.from(panel.querySelectorAll<HTMLButtonElement>('tbody button'))
    expect(buttons).toHaveLength(1)

    expect(buttons[0].textContent).toBe('Compose')
    expect(buttons[0].style.whiteSpace).toBe('nowrap')
    expect(buttons[0].getAttribute('aria-label')).toBe('Compose Enterprise OAuth2 Token Exchange Block')
    expect(buttons[0].getAttribute('aria-label')!.startsWith(buttons[0].textContent!)).toBe(true)

    await act(async () => {
      buttons[0].click()
    })
    expect(callbacks.onComposeComponent).toHaveBeenCalledWith(sampleComponent)
  })

  it('adds right-rail-collapsed on .workspace-companion-layout when the companion rail collapses', async () => {
    await renderCreateOptions('templates')
    const layout = container.querySelector('.workspace-companion-layout')!
    expect(layout.classList.contains('right-rail-collapsed')).toBe(false)

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Collapse script builder help panel"]')!.click()
    })
    expect(layout.classList.contains('right-rail-collapsed')).toBe(true)

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Expand script builder help panel"]')!.click()
    })
    expect(layout.classList.contains('right-rail-collapsed')).toBe(false)
  })

  it('renders a compact tabbed Import table whose rows summarize details in the Help rail', async () => {
    const callbacks = {
      onBack: vi.fn(),
      onStartApiScript: vi.fn(),
      onStartSoapScript: vi.fn(),
      onStartJavaHttpScript: vi.fn(),
      onStartWebSocketScript: vi.fn(),
      onStartGrpcScript: vi.fn(),
      onStartDatabaseScript: vi.fn(),
      onStartNetworkScript: vi.fn(),
      onStartWebScript: vi.fn(),
      onOpenRecorder: vi.fn(),
      onStartJmsScript: vi.fn(),
      onStartKafkaScript: vi.fn(),
      onStartTemplateScript: vi.fn(),
      onComposeComponent: vi.fn(),
      onOpenImportSurface: vi.fn(),
    }
    apiMock.listAuthoringCapabilities.mockResolvedValue({
      import_surfaces: [
        {
          id: 'openapi',
          title: 'OpenAPI / Swagger',
          description: 'Generate grouped REST request flows with detected auth schemes.',
          badge: 'OAS',
          category: 'Contracts & collections',
          order: 10,
          launcher: 'openapi',
          visible: true,
        },
        {
          id: 'oracle_ebusiness_review',
          title: 'Oracle E-Business / Siebel Review',
          description: 'Review Oracle E-Business and Siebel assets without creating a script.',
          badge: 'EBS',
          category: 'Reviews',
          order: 400,
          launcher: 'oracle_ebusiness_review',
          visible: true,
        },
      ],
    })
    await act(async () => {
      root.render(<ScriptCreateOptions workflow="source" {...callbacks} />)
    })
    await act(async () => {
      await Promise.resolve()
      await Promise.resolve()
    })

    const rows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.script-create-import-table tbody tr'))
    expect(rows).toHaveLength(2)
    expect(container.querySelectorAll('.script-create-category-tabs [role="tab"]')).toHaveLength(3)
    expect(container.textContent).toContain('2 of 2 sources')

    // Focusing/hovering a row summarizes it in the right-rail Help tab.
    await act(async () => {
      rows[0].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    const rail = container.querySelector('[data-testid="script-create-right-rail"]')!
    expect(rail.textContent).toContain('OpenAPI / Swagger')
    expect(rail.textContent).toContain('Generate grouped REST request flows with detected auth schemes.')

    // Action button launches the importer cleanly.
    const openBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open OpenAPI / Swagger"]')!
    expect(openBtn.textContent).toBe('Open')
    await act(async () => { openBtn.click() })
    expect(callbacks.onOpenImportSurface).toHaveBeenCalledWith('openapi', null)

    // Filtering by Reviews shows only the Review entry and the no-script note.
    const reviewsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-create-category-tabs [role="tab"]'))
      .find(tab => tab.textContent?.includes('Reviews'))!
    await act(async () => { reviewsTab.click() })
    const importPanel = container.querySelector<HTMLElement>('.script-create-import-panel')!
    expect(importPanel.getAttribute('role')).toBe('tabpanel')
    expect(importPanel.getAttribute('aria-labelledby')).toBe(reviewsTab.id)
    expect(container.querySelectorAll('.script-create-import-table tbody tr')).toHaveLength(1)
    expect(container.querySelector('.script-create-group-note')?.textContent).toContain('do not create a script')

    // Searching across categories keeps one category tab keyboard-focusable (tabIndex=0) and labels the panel.
    const searchInput = container.querySelector<HTMLInputElement>('.script-create-import-toolbar input[type="search"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(searchInput, 'OpenAPI')
      searchInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const focusableTabs = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-create-category-tabs [role="tab"]'))
      .filter(tab => tab.tabIndex === 0)
    expect(focusableTabs).toHaveLength(1)
    expect(importPanel.getAttribute('aria-label')).toBe('Matching import sources')

    // ArrowRight on the focusable category tab during search navigates to the neighbor category and clears search.
    await act(async () => {
      focusableTabs[0].focus()
      focusableTabs[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(searchInput.value).toBe('')
    expect(importPanel.getAttribute('aria-labelledby')).toBeTruthy()
  })
})
