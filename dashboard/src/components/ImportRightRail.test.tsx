// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ImportRightRail from './ImportRightRail'
import {
  IMPORT_RAIL_COLLAPSED_KEY,
  IMPORT_RAIL_TAB_KEY,
  createImportReviewRailStore,
  useImportRightRailState,
} from './importRightRailState'
import { setCachedDslActionCatalog } from './dslActionCatalog'
import { setCachedDslHelpCatalogForTests } from './dslHelpCatalog'
import { setCachedDslParameterCatalog } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { GENERATED_DSL_HELP_CATALOG } from '../test/generated/dslHelpCatalogFixture'

setCachedDslActionCatalog({ protocols: [], common_fields: [], actions: [] })
setCachedDslHelpCatalogForTests(GENERATED_DSL_HELP_CATALOG)
setCachedDslParameterCatalog(FALLBACK_DSL_PARAMETER_CATALOG)

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function Harness({ sourceKey }: { sourceKey: string }) {
  const state = useImportRightRailState()
  return (
    <ImportRightRail
      sourceKey={sourceKey}
      collapsed={state.collapsed}
      onToggleCollapsed={state.toggleCollapsed}
      activeTab={state.activeTab}
      onSelectTab={state.selectTab}
    />
  )
}

describe('ImportRightRail', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    window.localStorage.clear()
  })

  it('renders source-specific Help and exact Import coverage metadata', async () => {
    await act(async () => root.render(<Harness sourceKey="enterprise_archive" />))
    const aside = container.querySelector('aside[aria-label="Import companion"]')
    expect(aside).not.toBeNull()
    expect(aside?.textContent).toContain('LoadRunner Script Archive')
    expect(aside?.textContent).toContain('.usr')
    const tabLabels = Array.from(container.querySelectorAll<HTMLButtonElement>('button.settings-right-rail-tab')).map(tab => tab.textContent?.trim())
    expect(tabLabels).toContain('Help')
    expect(tabLabels).not.toContain('Contextual help')

    const coverageTab = Array.from(container.querySelectorAll<HTMLButtonElement>('button.settings-right-rail-tab'))
      .find(tab => tab.textContent?.includes('Import coverage'))!
    expect(coverageTab).toBeTruthy()
    await act(async () => { coverageTab.click() })

    expect(coverageTab.getAttribute('role')).toBe('tab')
    expect(coverageTab.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('#import-right-rail-panel-coverage')?.getAttribute('role')).toBe('tabpanel')
    expect(window.localStorage.getItem(IMPORT_RAIL_TAB_KEY)).toBe('coverage')
    expect(aside?.textContent).toContain('100.0 MB')
    expect(aside?.textContent).toContain('.zip, .usz, or VuGen folder (.usr)')

    await act(async () => root.render(<Harness sourceKey="yaml" />))
    expect(container.textContent).toContain('YAML Contract or Collection')
  })

  it('persists collapse/expand state across mounts', async () => {
    await act(async () => root.render(<Harness sourceKey="raml" />))
    expect(container.textContent).toContain('RAML / Anypoint')

    const collapse = container.querySelector<HTMLButtonElement>('button[aria-label="Collapse Import companion"]')!
    await act(async () => { collapse.click() })
    expect(window.localStorage.getItem(IMPORT_RAIL_COLLAPSED_KEY)).toBe('true')
    expect(container.querySelector('aside#scripts-import-right-rail')).toBeNull()

    const expand = container.querySelector<HTMLButtonElement>('button[aria-label="Expand Import companion"]')!
    await act(async () => { expand.click() })
    expect(window.localStorage.getItem(IMPORT_RAIL_COLLAPSED_KEY)).toBe('false')
    expect(container.querySelector('aside#scripts-import-right-rail')).not.toBeNull()
  })

  it('shows exact limits for HAR (300 MB) and Postman (20 MB)', async () => {
    window.localStorage.setItem(IMPORT_RAIL_TAB_KEY, 'coverage')
    await act(async () => root.render(<Harness sourceKey="traffic_har" />))
    expect(container.textContent).toContain('300.0 MB')

    await act(async () => root.render(<Harness sourceKey="postman" />))
    expect(container.textContent).toContain('20.0 MB')
  })

  it('renders live ScriptContextualHelpPanel without a dead Ask agent CTA and responds to data-dsl-field focus', async () => {
    await import('./ScriptContextualHelpPanel')
    const reviewedScript = {
      name: 'Checkout',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://shop.example.com', http: { request_timeout_ms: 15000 } },
      actions: [{ name: 'Get Cart', type: 'request', target: '/cart' }],
    }
    const Wrapper = ({ showScript }: { showScript: boolean }) => {
      const state = useImportRightRailState()
      return (
        <div className="scripts-import-layout">
          <div>
            <div data-dsl-field="config.http.request_timeout_ms">
              <input aria-label="Request timeout focused" defaultValue="15000" />
            </div>
          </div>
          <ImportRightRail
            sourceKey="enterprise_archive"
            collapsed={state.collapsed}
            onToggleCollapsed={state.toggleCollapsed}
            activeTab={state.activeTab}
            onSelectTab={state.selectTab}
            reviewedScript={showScript ? reviewedScript : null}
          />
        </div>
      )
    }

    await act(async () => {
      root.render(<Wrapper showScript />)
      await Promise.resolve()
    })
    await vi.waitFor(() => {
      expect(container.querySelector('[data-testid="contextual-help-card"]')).not.toBeNull()
    })
    expect(container.querySelector('[data-testid="contextual-help-ask-agent"]')).toBeNull()

    const fieldInput = container.querySelector<HTMLInputElement>('input[aria-label="Request timeout focused"]')!
    await act(async () => {
      fieldInput.focus()
      fieldInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    await vi.waitFor(() => {
      expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('config.http.request_timeout_ms')
    })
    expect(container.querySelector('[data-testid="contextual-help-ask-agent"]')).toBeNull()

    const overviewBtn = container.querySelector<HTMLButtonElement>('[data-testid="contextual-help-clear-selection"]')!
    await act(async () => { overviewBtn.click() })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')).toBeNull()

    const nonConfigInput = document.createElement('input')
    nonConfigInput.setAttribute('data-dsl-field', 'target')
    container.appendChild(nonConfigInput)
    await act(async () => {
      nonConfigInput.focus()
      nonConfigInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')).toBeNull()

    const helpPanel = container.querySelector<HTMLElement>('#import-right-rail-panel-help')!
    const coveragePanel = container.querySelector<HTMLElement>('#import-right-rail-panel-coverage')!
    expect(helpPanel.classList.contains('settings-right-rail-panel-body')).toBe(false)
    expect(coveragePanel.classList.contains('settings-right-rail-panel-body')).toBe(false)
    expect(helpPanel.querySelector(':scope > .settings-right-rail-panel-body')).toBeTruthy()
    expect(coveragePanel.querySelector(':scope > .settings-right-rail-panel-body')).toBeTruthy()
    expect(helpPanel.hidden).toBe(false)
    expect(coveragePanel.hidden).toBe(true)

    const switcherButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail-tabs button'))
    expect(switcherButtons.length).toBeGreaterThanOrEqual(2)
    await act(async () => {
      switcherButtons[0].focus()
      switcherButtons[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(document.activeElement).toBe(switcherButtons[1])
    expect(switcherButtons[1].getAttribute('aria-selected')).toBe('true')
    expect(helpPanel.hidden).toBe(true)
    expect(coveragePanel.hidden).toBe(false)

    await act(async () => {
      switcherButtons[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(document.activeElement).toBe(switcherButtons[0])
    expect(switcherButtons[0].getAttribute('aria-selected')).toBe('true')
    expect(helpPanel.hidden).toBe(false)
    expect(coveragePanel.hidden).toBe(true)

    const aside = container.querySelector<HTMLElement>('#scripts-import-right-rail')!
    const origWidth = window.innerWidth
    const origHeight = window.innerHeight
    const origRect = aside.getBoundingClientRect
    try {
      aside.getBoundingClientRect = () => ({
        top: 100,
        bottom: 500,
        left: 0,
        right: 300,
        width: 300,
        height: 400,
        x: 0,
        y: 100,
        toJSON: () => ({}),
      })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1320 })
      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => setTimeout(resolve, 25))
      })
      expect(aside.style.getPropertyValue('--settings-right-rail-max-height')).toBe('')

      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1321 })
      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await new Promise(resolve => setTimeout(resolve, 25))
      })
      expect(aside.style.getPropertyValue('--settings-right-rail-max-height')).not.toBe('')

      const addResizeSpy = vi.spyOn(window, 'addEventListener')
      try {
        await act(async () => {
          switcherButtons[1].click()
          switcherButtons[0].click()
        })
        const resizeReattachments = addResizeSpy.mock.calls.filter(([eventName]) => eventName === 'resize')
        expect(resizeReattachments).toHaveLength(0)
      } finally {
        addResizeSpy.mockRestore()
      }
    } finally {
      aside.getBoundingClientRect = origRect
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: origWidth })
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: origHeight })
    }
  })

  it('renders live coverage summary tiles, details accordions, subgroups, and notes inside Import coverage', async () => {
    window.localStorage.setItem(IMPORT_RAIL_TAB_KEY, 'coverage')
    await act(async () => root.render(
      <ImportRightRail
        sourceKey="enterprise_archive"
        collapsed={false}
        onToggleCollapsed={vi.fn()}
        activeTab="coverage"
        onSelectTab={vi.fn()}
        coverage={{
          subtitle: 'Executable, review-only, external-runner, and unsupported protocols',
          supportedProtocols: ['HTTP / REST', 'Database'],
          sections: [
            {
              key: 'executable',
              tone: 'success',
              title: 'Executable',
              unitSingular: 'protocol',
              unitPlural: 'protocols',
              preview: 'Web HTTP/HTML',
              hint: 'Protocols that produce runnable scripts.',
              items: [{ id: 'web', label: 'Web HTTP/HTML', detail: 'Supported directly.' }],
            },
          ],
          subgroups: [
            {
              id: 'runtime_settings',
              title: 'Runtime settings coverage',
              ariaLabel: 'runtime settings coverage',
              description: 'Code-owned runtime compatibility matrix.',
              sections: [
                {
                  key: 'runtime_executed',
                  tone: 'success',
                  title: 'Executed',
                  unitSingular: 'setting',
                  unitPlural: 'settings',
                  items: [{ id: 'rt-http', label: 'HTTP: Timeouts and redirects' }],
                },
              ],
              notes: ['Streaming settings execute in the HTTP runtime.'],
            },
          ],
          notes: ['Importer-specific caveat.'],
        }}
      />,
    ))

    const panel = container.querySelector<HTMLElement>('#import-right-rail-panel-coverage')!
    expect(panel.hidden).toBe(false)
    expect(panel.querySelector('[data-testid="import-coverage-protocols"]')?.textContent).toContain('HTTP / REST')
    expect(panel.querySelector('[data-coverage-summary="executable"]')?.textContent).toContain('1 protocol')
    expect(panel.querySelector('details[data-coverage="executable"]')?.textContent).toContain('Web HTTP/HTML')
    expect(panel.querySelector('details[data-coverage-subgroup="runtime_settings"]')?.textContent).toContain('HTTP: Timeouts and redirects')
    expect(panel.querySelector('details[data-coverage="notes"]')?.textContent).toContain('Importer-specific caveat.')
  })

  it('auto-activates Review & save on validation, shows tab-specific Help guides, and resets to Help when cleared', async () => {
    await import('./ImportReviewRailPanel')
    const store = createImportReviewRailStore()

    await act(async () => {
      root.render(<ImportRightRailWithStore sourceKey="enterprise_archive" store={store} />)
      await Promise.resolve()
    })
    expect(container.querySelector('#import-right-rail-tab-review')).toBeNull()

    await act(async () => {
      store.setLayer('base', {
        active: true,
        activeReviewTab: 'review',
        readiness: {
          tone: 'warning',
          headline: '2 review items',
          summaryText: '2 findings · 1 blocking · 1 warning',
          blockers: 1,
          warnings: 1,
          credentialsToConfigure: 2,
          onSelectCredentials: vi.fn(),
        },
        scriptsSection: {
          title: 'Queued archives',
          countLabel: '2',
          listAriaLabel: 'Queued enterprise script archives',
          selectedId: '0',
          onSelectById: vi.fn(),
          items: [
            { id: '0', title: 'Archive_A.usz', statusLabel: 'Ready', selected: true, onSelect: vi.fn() },
            { id: '1', title: 'Archive_B.zip', statusLabel: '15 review items', selected: false, onSelect: vi.fn() },
          ],
        },
        destination: <div data-testid="rail-dest-control">Folder picker</div>,
        saveDisabledReason: 'Resolve blocking items first.',
        referenceSection: {
          notes: [{ id: 'n1', title: 'Converted correlation', description: 'Mapped web_reg_save_param.' }],
        },
      })
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      const reviewTab = container.querySelector<HTMLButtonElement>('#import-right-rail-tab-review')
      expect(reviewTab).not.toBeNull()
      expect(reviewTab?.getAttribute('aria-selected')).toBe('true')
    })

    const reviewPanel = container.querySelector<HTMLElement>('#import-right-rail-panel-review')!
    expect(reviewPanel.hidden).toBe(false)
    await vi.waitFor(() => {
      expect(reviewPanel.textContent).toContain('2 review items')
    })
    expect(reviewPanel.textContent).toContain('Archive_A.usz')
    expect(reviewPanel.querySelector('[data-testid="rail-dest-control"]')).not.toBeNull()
    expect(reviewPanel.textContent).toContain('Resolve blocking items first.')

    // Switch to Help and verify tab-specific guide replaces misleading "Source Mapping" label on Review tab
    const helpTab = container.querySelector<HTMLButtonElement>('#import-right-rail-tab-help')!
    await act(async () => { helpTab.click() })
    const tabGuide = container.querySelector('[data-testid="import-tab-help"]')!
    expect(tabGuide.textContent).toContain('Review')
    expect(tabGuide.textContent).not.toContain('Source Mapping · Review')
    expect(container.querySelector<HTMLDetailsElement>('.import-rail-overview-disclosure')?.open).toBe(false)

    // Collapse while review is active -> collapsed toggle button reads "Review"
    const collapseBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Collapse Import companion"]')!
    await act(async () => { collapseBtn.click() })
    expect(container.querySelector('button[aria-label="Expand Import companion"]')?.textContent).toContain('Review')

    // Expand back and clear review -> resets from Review & save to Help
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Expand Import companion"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('#import-right-rail-tab-review')!.click()
    })
    expect(container.querySelector('#import-right-rail-tab-review')?.getAttribute('aria-selected')).toBe('true')

    await act(async () => {
      store.setLayer('base', null)
      await Promise.resolve()
    })
    expect(container.querySelector('#import-right-rail-tab-review')).toBeNull()
    expect(container.querySelector('#import-right-rail-tab-help')?.getAttribute('aria-selected')).toBe('true')
  })

  it('renders both base and host extraTargets together when both layers publish save targets', async () => {
    await import('./ImportReviewRailPanel')
    const store = createImportReviewRailStore()
    await act(async () => {
      root.render(<ImportRightRailWithStore sourceKey="asyncapi" store={store} />)
      store.setLayer('base', {
        active: true,
        extraTargets: <div data-testid="base-reimport-choices">Imported before</div>,
      })
      store.setLayer('host', {
        active: true,
        extraTargets: <div data-testid="host-save-remaining">Save remaining</div>,
      })
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      const saveCard = container.querySelector('[data-testid="import-rail-save"]')
      expect(saveCard).not.toBeNull()
      expect(saveCard?.querySelector('[data-testid="base-reimport-choices"]')).not.toBeNull()
      expect(saveCard?.querySelector('[data-testid="host-save-remaining"]')).not.toBeNull()
    })
  })
})

function ImportRightRailWithStore({
  sourceKey,
  store,
}: {
  sourceKey: string
  store: ReturnType<typeof createImportReviewRailStore>
}) {
  const state = useImportRightRailState()
  return (
    <ImportRightRail
      sourceKey={sourceKey}
      collapsed={state.collapsed}
      onToggleCollapsed={state.toggleCollapsed}
      activeTab={state.activeTab}
      onSelectTab={state.selectTab}
      reviewRailStore={store}
    />
  )
}
