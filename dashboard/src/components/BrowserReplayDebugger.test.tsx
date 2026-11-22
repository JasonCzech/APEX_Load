// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { BrowserReplayReport } from '../types'
import BrowserReplayDebugger from './BrowserReplayDebugger'
import { formatConsoleEntries } from './scriptEditorUtils'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('BrowserReplayDebugger', () => {
  let container: HTMLDivElement
  let root: Root
  const writeText = vi.fn()

  const report: BrowserReplayReport = {
    group: 'browser-replay',
    protocol: 'web_http_html',
    started_at: '2026-05-14T20:00:00Z',
    completed_at: '2026-05-14T20:00:02Z',
    success: false,
    events: [
      {
        phase: 'action',
        action_name: 'OpenCatalog',
        action_type: 'navigate',
        target: 'https://shop.example.com/catalog',
        success: true,
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        duration_ms: 85,
        page_url: 'https://shop.example.com/catalog',
        page_title: 'Catalog',
        dom_summary: {
          title: 'Catalog',
          ready_state: 'complete',
          visible_text: ['Featured products', 'Search'],
        },
        screenshot_base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO7Z0nQAAAAASUVORK5CYII=',
        console_entries: [{ level: 'info', text: 'Catalog loaded' }],
        network_entries: [{ method: 'GET', url: 'https://shop.example.com/api/catalog', status_code: 200, duration_ms: 23 }],
        client_metrics: { ttfb_ms: 42, lcp_ms: 240, inp_ms: 55, cls_score: 0.03, browser_engine: 'chromium', device_profile: 'desktop_1080p' },
        html: '<html><body>Catalog</body></html>',
      },
      {
        phase: 'action',
        action_name: 'SubmitSearch',
        action_type: 'click',
        target: '#search-submit',
        success: false,
        error_message: 'button not found',
        started_at: '2026-05-14T20:00:01Z',
        completed_at: '2026-05-14T20:00:02Z',
        duration_ms: 42,
        page_url: 'https://shop.example.com/catalog?q=boots',
        page_title: 'Catalog Search',
        dom_summary: {
          title: 'Catalog Search',
          ready_state: 'interactive',
          visible_text: ['No results'],
        },
        screenshot_base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO7Z0nQAAAAASUVORK5CYII=',
        console_entries: [{ level: 'error', text: 'Search button missing' }, { level: 'warn', text: 'Retry scheduled' }],
        network_entries: [],
      },
    ],
  }

  it('renders stopped replay neutrally and exposes assertion expected and actual values', async () => {
    const stopped = { ...report, stopped: true, events: [] }
    await act(async () => root.render(<BrowserReplayDebugger report={stopped} running={false} />))
    expect(container.querySelector('.browser-debugger-status')?.textContent).toBe('stopped')
    const failure = { ...report, events: [{ ...report.events[1], protocol_evidence: { assertion_failure: { type: 'element_text_contains', expected: 'Welcome operator', actual: 'Hello operator' } } }] }
    await act(async () => root.render(<BrowserReplayDebugger report={failure} running={false} />))
    const evidence = container.querySelector('[aria-label="Assertion result"]')
    expect(evidence?.textContent).toContain('Welcome operator')
    expect(evidence?.textContent).toContain('Hello operator')
  })

  it('does not attribute another action screenshot to the selected event', async () => {
    const historical = { ...report, events: [{ ...report.events[1], screenshot_base64: undefined, snapshot: undefined }, { ...report.events[0] }] }
    await act(async () => root.render(<BrowserReplayDebugger report={historical} running={false} selectedEventIndex={0} />))
    expect(container.textContent).toContain('SubmitSearch')
    expect(container.querySelector('.browser-viewport-stage img')).toBeNull()
    expect(container.textContent).toContain('No screenshot yet')
    await act(async () => root.render(<BrowserReplayDebugger report={historical} running={false} selectedEventIndex={1} />))
    expect(container.querySelector('.browser-viewport-stage img')).not.toBeNull()
  })

  it('explains when a selected snapshot screenshot was omitted', async () => {
    const retained = { ...report, events: [{ ...report.events[1], screenshot_base64: undefined, snapshot: { screenshot_omitted: true } }] }
    await act(async () => root.render(<BrowserReplayDebugger report={retained} running={false} selectedEventIndex={0} />))
    expect(container.textContent).toContain('A screenshot was omitted because it exceeded the retained evidence limit.')
    expect(container.querySelector('.browser-viewport-stage img')).toBeNull()
  })
  it('shows a selected screenshot capture error', async () => {
    const retained = { ...report, events: [{ ...report.events[1], screenshot_base64: undefined, protocol_evidence: { screenshot_capture_error: 'image exceeds acquisition limit' } }] }
    await act(async () => root.render(<BrowserReplayDebugger report={retained} running={false} selectedEventIndex={0} />))
    expect(container.textContent).toContain('Screenshot capture failed: image exceeds acquisition limit')
    expect(container.textContent).not.toContain('No screenshot yet')
  })
  it('shows a selected HTML capture error', async () => {
    const retained = { ...report, events: [{ ...report.events[1], protocol_evidence: { html_capture_error: 'document unavailable' } }] }
    await act(async () => root.render(<BrowserReplayDebugger report={retained} running={false} selectedEventIndex={0} />))
    expect(container.textContent).toContain('HTML capture failed: document unavailable')
  })
  it('says why screenshots and HAR were withheld for run secrets', async () => {
    const withheld = { ...report, events: [{ ...report.events[1], protocol_evidence: { warnings: ['browser_har_unavailable_har_runtime_secrets', 'browser_screenshot_unavailable_runtime_secrets'] } }] }
    await act(async () => root.render(<BrowserReplayDebugger report={withheld} running={false} selectedEventIndex={0} />))
    expect(container.textContent).toContain('Screenshots were not kept: this run uses secrets')
    expect(container.textContent).toContain('No HAR was recorded: this run uses secrets')
  })

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    writeText.mockReset()
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  it('shows selected browser event details and falls back to the viewport event when none is selected', async () => {
    await act(async () => {
      root.render(<BrowserReplayDebugger report={report} running={false} />)
    })

    expect(container.textContent).toContain('Selected event')
    expect(container.textContent).toContain('Action Timeline')
    expect(container.textContent).toContain('Network waterfall, console, screenshots, Core Web Vitals, and DOM snapshots')
    expect(container.textContent).toContain('Network 1 / 23.0ms')
    expect(container.textContent).toContain('TTFB 42ms / LCP 240ms / INP 55ms / CLS 0.030')
    expect(container.textContent).toContain('Screenshot + DOM')
    expect(container.textContent).toContain('DOM complete / 2 lines')
    expect(container.textContent).toContain('SubmitSearch')
    expect(container.textContent).toContain('DOM Ready State')
    expect(container.textContent).toContain('interactive')
    expect(container.textContent).toContain('Core Web Vitals n/a')
    expect(container.textContent).toContain('Console Entries')
    expect(container.textContent).toContain('2')
    expect(container.textContent).toContain('Network Entries')
    expect(container.textContent).toContain('button not found')
    expect(container.textContent).not.toContain('Search button missing')
    expect(container.textContent).not.toContain('Retry scheduled')

    const copyURLButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy URL'))
    const copyErrorButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy error'))
    expect(copyURLButton).toBeTruthy()
    expect(copyErrorButton).toBeTruthy()
    if (!copyURLButton || !copyErrorButton) {
      return
    }

    await act(async () => {
      copyURLButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith('https://shop.example.com/catalog?q=boots')
    expect(copyURLButton.textContent).toContain('URL copied')

    await act(async () => {
      copyErrorButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenLastCalledWith('button not found')
    expect(copyErrorButton.textContent).toContain('Error copied')

    const copyConsoleButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy console'))
    const copyNetworkButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy network'))
    expect(copyConsoleButton).toBeTruthy()
    expect(copyNetworkButton).toBeUndefined()
    if (!copyConsoleButton) {
      return
    }

    await act(async () => {
      copyConsoleButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenLastCalledWith(formatConsoleEntries(report.events[1].console_entries))
    expect(copyConsoleButton.textContent).toContain('Console copied')

    const showConsolePreviewButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Show preview'))
    expect(showConsolePreviewButton).toBeTruthy()
    if (!showConsolePreviewButton) {
      return
    }

    await act(async () => {
      showConsolePreviewButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Search button missing')
    expect(container.textContent).toContain('Retry scheduled')
    expect(showConsolePreviewButton.textContent).toContain('Hide preview')

    await act(async () => {
      root.render(<BrowserReplayDebugger report={report} running={false} selectedEventIndex={0} />)
    })

    expect(container.textContent).toContain('OpenCatalog')
    expect(container.textContent).toContain('complete')
    expect(container.textContent).toContain('HTML Capture')
    expect(container.textContent).toContain('Core Web Vitals')
    expect(container.textContent).toContain('TTFB 42ms / LCP 240ms / INP 55ms / CLS 0.030')
    expect(container.textContent).toContain('View full size')
    expect(container.textContent).not.toContain('<html><body>Catalog</body></html>')
    expect(container.textContent).not.toContain('GET 200 https://shop.example.com/api/catalog 23.0 ms')
    expect(container.querySelector('.browser-debugger-detail-status.success')).not.toBeNull()

    const viewScreenshotButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('View full size'))
    expect(viewScreenshotButton).toBeTruthy()
    if (!viewScreenshotButton) {
      return
    }

    viewScreenshotButton.focus()
    await act(async () => {
      viewScreenshotButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const screenshotDialog = container.querySelector<HTMLElement>('[aria-label="Browser Replay Screenshot"]')
    expect(screenshotDialog).not.toBeNull()
    expect(screenshotDialog?.textContent).toContain('Inspect the current browser debugger viewport at full size.')

    const closeDialogButton = screenshotDialog?.querySelector<HTMLButtonElement>('button')
    expect(closeDialogButton).toBeDefined()
    expect(document.activeElement).toBe(closeDialogButton)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }))
    })
    expect(document.activeElement).toBe(closeDialogButton)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('[aria-label="Browser Replay Screenshot"]')).toBeNull()
    expect(document.activeElement).toBe(viewScreenshotButton)

    const expandAllButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Expand all'))
    expect(expandAllButton).toBeTruthy()
    if (!expandAllButton) {
      return
    }

    await act(async () => {
      expandAllButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('GET 200 https://shop.example.com/api/catalog 23.0 ms')
    expect(container.textContent).toContain('<html><body>Catalog</body></html>')
    expect(expandAllButton.textContent).toContain('Collapse all')

    const showNetworkPreviewButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Show preview') && button.parentElement?.parentElement?.textContent?.includes('Network Entries'),
    )
    expect(showNetworkPreviewButton).toBeUndefined()

    await act(async () => {
      root.render(<BrowserReplayDebugger report={report} running={false} selectedEventIndex={1} />)
    })

    expect(container.textContent).toContain('SubmitSearch')
    expect(container.textContent).not.toContain('GET 200 https://shop.example.com/api/catalog 23.0 ms')

    await act(async () => {
      root.render(<BrowserReplayDebugger report={report} running={false} selectedEventIndex={0} />)
    })

    expect(container.textContent).toContain('OpenCatalog')
    expect(container.textContent).toContain('GET 200 https://shop.example.com/api/catalog 23.0 ms')
    expect(container.textContent).toContain('<html><body>Catalog</body></html>')
    const collapseAllButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Collapse all'))
    expect(collapseAllButton).toBeDefined()

    const copyHTMLButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy HTML'))
    expect(copyHTMLButton).toBeTruthy()
    if (!copyHTMLButton) {
      return
    }

    await act(async () => {
      copyHTMLButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenLastCalledWith('<html><body>Catalog</body></html>')
    expect(copyHTMLButton.textContent).toContain('HTML copied')

    const copyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy details'))
    expect(copyButton).toBeTruthy()
    if (!copyButton) {
      return
    }

    await act(async () => {
      copyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith([
      'Event: OpenCatalog',
      'Status: success',
      'Action: navigate https://shop.example.com/catalog',
      'Duration: 85.0ms',
      'Page Title: Catalog',
      'Page URL: https://shop.example.com/catalog',
      'DOM Ready State: complete',
      'Visible Text Lines: 2',
      'Console Entries: 1',
      'Network Entries: 1',
      'Core Web Vitals: TTFB 42ms / LCP 240ms / INP 55ms / CLS 0.030',
      'HTML Capture: Captured',
      'Error: None',
    ].join('\n'))
    expect(copyButton.textContent).toContain('Copied')
  })

  it('surfaces Web 2.0 browser-profile source step and transaction labels in replay evidence', async () => {
    const sourceReport: BrowserReplayReport = {
      ...report,
      events: [
        {
          ...report.events[0],
          source_profile: 'web2_browser_profile',
          source_step_id: 'step-checkout',
          source_step_index: 3,
          source_action: 'Click',
          source_action_name: 'Click Checkout',
          source_transaction: 'Checkout',
        },
      ],
    }

    await act(async () => {
      root.render(<BrowserReplayDebugger report={sourceReport} running={false} selectedEventIndex={0} />)
    })

    expect(container.textContent).toContain('Source Syntax')
    expect(container.textContent).toContain('Txn Checkout · Step 4 · Click Checkout')
    expect(container.textContent).toContain('web2_browser_profile')

    const copyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy details'))
    expect(copyButton).toBeTruthy()
    if (!copyButton) {
      return
    }

    await act(async () => {
      copyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('Source Step: Txn Checkout · Step 4 · Click Checkout'))
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('Source Profile: web2_browser_profile'))
  })

  it('renders the main replay cockpit with runtime context and selector repair', async () => {
    const onApplySuggestedLocator = vi.fn()
    const mainReport: BrowserReplayReport = {
      ...report,
      runtime_profile: {
        browser_engine: 'chromium',
        device_profile: 'desktop_1080p',
        capture_mode: 'per_action',
        headless: true,
        log_level: 'debug',
      },
      events: [
        { ...report.events[0], action_index: 0 },
        {
          ...report.events[1],
          action_index: 1,
          diagnosis: {
            category: 'selector',
            severity: 'error',
            cause: 'Selector did not match an element.',
            evidence: 'The DOM contains a stable data-testid locator.',
            action: 'Use the suggested locator.',
            suggested_locator: '[data-testid="search-submit"]',
          },
        },
      ],
    }

    await act(async () => {
      root.render(
        <BrowserReplayDebugger
          report={mainReport}
          session={{
            id: 'debug-session-1',
            group: 'browser-replay',
            protocol: 'browser',
            status: 'paused',
            started_at: '2026-05-14T20:00:00Z',
            current_event_index: 1,
            runtime_profile: mainReport.runtime_profile,
            current_action: {
              phase: 'action',
              action_index: 1,
              event_index: 1,
              action_name: 'SubmitSearch',
              action_type: 'click',
              target: '#search-submit',
            },
            events: mainReport.events,
          }}
          running={false}
          variant="main"
          selectedEventIndex={1}
          onApplySuggestedLocator={onApplySuggestedLocator}
        />,
      )
    })

    expect(container.querySelector('.browser-debugger-main')).not.toBeNull()
    expect(container.textContent).toContain('Browser Replay Cockpit')
    expect(container.textContent).toContain('Engine chromium')
    expect(container.textContent).toContain('Device desktop_1080p')
    expect(container.textContent).toContain('Capture per_action')
    expect(container.textContent).toContain('Headless')
    expect(container.textContent).toContain('Selected action')
    expect(container.textContent).toContain('Failure')
    expect(container.textContent).toContain('[data-testid="search-submit"]')

    const applyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Use suggested selector'))
    expect(applyButton).toBeTruthy()
    if (!applyButton) {
      return
    }

    await act(async () => {
      applyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onApplySuggestedLocator).toHaveBeenCalledWith(mainReport.events[1], '[data-testid="search-submit"]')
  })

  it('renders a single event timeline without duplicate event buttons and virtualizes > 50 rows when viewport has height', async () => {
    const manyEvents = Array.from({ length: 80 }, (_, index) => ({
      ...report.events[0],
      action_name: `Step_${index + 1}`,
      target: `/step/${index + 1}`,
    }))
    const largeReport: BrowserReplayReport = { ...report, events: manyEvents }
    const heightDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
    const clientHeightDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains('browser-debugger-timeline-list')) return 240
        return heightDescriptor?.get ? heightDescriptor.get.call(this) : 0
      },
    })
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains('browser-debugger-timeline-list')) return 240
        return clientHeightDescriptor?.get ? clientHeightDescriptor.get.call(this) : 0
      },
    })
    try {
      await act(async () => {
        root.render(<BrowserReplayDebugger report={largeReport} running={false} selectedEventIndex={0} />)
      })
      // No duplicate .browser-debugger-event list alongside the timeline.
      expect(container.querySelectorAll('.browser-debugger-event')).toHaveLength(0)
      expect(container.querySelector('.browser-debugger-timeline-virtual')).not.toBeNull()
      const renderedRows = container.querySelectorAll('.browser-debugger-timeline-row')
      expect(renderedRows.length).toBeGreaterThan(0)
      expect(renderedRows.length).toBeLessThan(manyEvents.length)
    } finally {
      if (heightDescriptor) Object.defineProperty(HTMLElement.prototype, 'offsetHeight', heightDescriptor)
      else Reflect.deleteProperty(HTMLElement.prototype, 'offsetHeight')
      if (clientHeightDescriptor) Object.defineProperty(HTMLElement.prototype, 'clientHeight', clientHeightDescriptor)
      else Reflect.deleteProperty(HTMLElement.prototype, 'clientHeight')
    }
  })

  it('activates timeline virtualization when a collapsed details ancestor or ResizeObserver reveals height without changing events.length', async () => {
    const manyEvents = Array.from({ length: 80 }, (_, index) => ({
      ...report.events[0],
      action_name: `Step_${index + 1}`,
      target: `/step/${index + 1}`,
    }))
    const largeReport: BrowserReplayReport = { ...report, events: manyEvents }
    const heightDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
    const clientHeightDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
    let dynamicHeight = 240
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains('browser-debugger-timeline-list')) {
          const details = this.closest('details')
          if (details) return details.open ? 240 : 0
          return dynamicHeight
        }
        return heightDescriptor?.get ? heightDescriptor.get.call(this) : 0
      },
    })
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains('browser-debugger-timeline-list')) {
          const details = this.closest('details')
          if (details) return details.open ? 240 : 0
          return dynamicHeight
        }
        return clientHeightDescriptor?.get ? clientHeightDescriptor.get.call(this) : 0
      },
    })
    const originalResizeObserver = globalThis.ResizeObserver
    let resizeCallback: ResizeObserverCallback | null = null
    let observedTarget: Element | null = null
    class MockResizeObserver {
      constructor(cb: ResizeObserverCallback) { resizeCallback = cb }
      observe(target: Element) { observedTarget = target }
      unobserve() {}
      disconnect() {}
    }
    try {
      await act(async () => {
        root.render(
          <details className="debug-run-history">
            <summary>Recent runs (1) · Compare evidence</summary>
            <BrowserReplayDebugger report={largeReport} running={false} selectedEventIndex={0} />
          </details>,
        )
      })
      const details = container.querySelector('details.debug-run-history') as HTMLDetailsElement
      expect(details.open).toBe(false)
      expect(container.querySelector('.browser-debugger-timeline-virtual')).toBeNull()

      await act(async () => {
        details.open = true
        details.dispatchEvent(new Event('toggle'))
      })
      expect(container.querySelector('.browser-debugger-timeline-virtual')).not.toBeNull()
      const revealedRows = container.querySelectorAll('.browser-debugger-timeline-row')
      expect(revealedRows.length).toBeGreaterThan(0)
      expect(revealedRows.length).toBeLessThan(manyEvents.length)

      // Also verify the ResizeObserver path outside <details>.
      dynamicHeight = 0
      globalThis.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver
      await act(async () => {
        root.render(<BrowserReplayDebugger report={largeReport} running={false} selectedEventIndex={0} />)
      })
      expect(container.querySelector('.browser-debugger-timeline-virtual')).toBeNull()
      expect(observedTarget).not.toBeNull()
      dynamicHeight = 240
      await act(async () => {
        resizeCallback?.([], {} as ResizeObserver)
      })
      expect(container.querySelector('.browser-debugger-timeline-virtual')).not.toBeNull()
    } finally {
      globalThis.ResizeObserver = originalResizeObserver
      if (heightDescriptor) Object.defineProperty(HTMLElement.prototype, 'offsetHeight', heightDescriptor)
      else Reflect.deleteProperty(HTMLElement.prototype, 'offsetHeight')
      if (clientHeightDescriptor) Object.defineProperty(HTMLElement.prototype, 'clientHeight', clientHeightDescriptor)
      else Reflect.deleteProperty(HTMLElement.prototype, 'clientHeight')
    }
  })

  it('prevents flex-shrinking on .browser-debugger-timeline-virtual inside its column flex scrollport', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const css = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string
    const rule = css.match(/\.browser-debugger-timeline-virtual\s*\{([^}]*)\}/)
    expect(rule).not.toBeNull()
    expect(rule![1]).toMatch(/flex\s*:\s*0\s+0\s+auto/)
  })
})
