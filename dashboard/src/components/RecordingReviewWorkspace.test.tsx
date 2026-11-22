// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RecordingReviewWorkspace from './RecordingReviewWorkspace'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('RecordingReviewWorkspace', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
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

  function StatefulChild({ label }: { label: string }) {
    const [value, setValue] = useState('')
    return (
      <label>
        <span>{label}</span>
        <input
          aria-label={label}
          value={value}
          onChange={e => setValue(e.target.value)}
        />
      </label>
    )
  }

  it('keeps all visible tab panels mounted with plain hidden, supports TabList keyboard navigation, and preserves input state across tab switches', async () => {
    function Harness() {
      const [activeTab, setActiveTab] = useState('review')
      return (
        <RecordingReviewWorkspace
          header={<div>Sticky review header</div>}
          optionsStrip={<div>Conversion options strip</div>}
          tabs={[
            {
              id: 'review',
              label: 'Review',
              count: 2,
              panel: <div>Review outputs</div>,
            },
            {
              id: 'credentials',
              label: 'Credentials',
              count: 1,
              panel: <StatefulChild label="Secret binding input" />,
            },
            {
              id: 'data',
              label: 'Data & parameters',
              panel: <StatefulChild label="Parameter input" />,
            },
            {
              id: 'salesforce',
              label: 'Salesforce HTTP draft',
              hidden: true,
              panel: <div>Hidden Salesforce panel</div>,
            },
          ]}
          activeTab={activeTab}
          onTabChange={setActiveTab}
          ariaLabel="Sample recording review"
          idPrefix="sample-review"
        />
      )
    }

    await act(async () => {
      root.render(<Harness />)
    })

    const workspace = container.querySelector('.rec-review-workspace')!
    expect(workspace).not.toBeNull()
    // Options strip renders above the tab bar.
    const children = Array.from(workspace.children)
    const optionsIdx = children.findIndex(el => el.classList.contains('rec-review-options-strip'))
    const tabListIdx = children.findIndex(el => el.getAttribute('role') === 'tablist')
    expect(optionsIdx).toBeGreaterThan(-1)
    expect(tabListIdx).toBeGreaterThan(optionsIdx)

    // Hidden tab is omitted from DOM; visible tabs all mount simultaneously via boolean hidden.
    const tabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabs.map(t => t.textContent)).toEqual([
      'Review 2',
      'Credentials 1',
      'Data & parameters',
    ])
    const panels = Array.from(container.querySelectorAll<HTMLElement>('[role="tabpanel"]'))
    expect(panels).toHaveLength(3)
    expect(panels[0]!.hidden).toBe(false)
    expect(panels[1]!.hidden).toBe(true)
    expect(panels[2]!.hidden).toBe(true)
    // Plain boolean hidden (not until-found).
    expect(panels[1]!.getAttribute('hidden')).toBe('')
    // Tab aria-controls targets exact mounted tabpanel id.
    expect(tabs[1]!.getAttribute('aria-controls')).toBe(panels[1]!.id)

    // Edit input inside Credentials, switch via ArrowRight/End/Home keyboard navigation, verify value stays alive.
    const secretInput = container.querySelector<HTMLInputElement>('input[aria-label="Secret binding input"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(secretInput, 'MY_API_TOKEN')
      secretInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    await act(async () => {
      tabs[0]!.focus()
      tabs[0]!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(tabs[1]!.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(tabs[1])
    expect(panels[1]!.hidden).toBe(false)

    await act(async () => {
      tabs[1]!.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(tabs[2]!.getAttribute('aria-selected')).toBe('true')
    expect(panels[2]!.hidden).toBe(false)
    expect(panels[1]!.hidden).toBe(true)

    await act(async () => {
      tabs[2]!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(tabs[0]!.getAttribute('aria-selected')).toBe('true')
    expect(
      container.querySelector<HTMLInputElement>('input[aria-label="Secret binding input"]')!.value,
    ).toBe('MY_API_TOKEN')
  })

  it('switches to blockingNotice targetTabId and focuses target tab on jump click, and falls back when active tab becomes hidden', async () => {
    const prevScrollIntoView = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollIntoView')
    const scrollIntoViewMock = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoViewMock
    try {
      function Harness({ hideSalesforce }: { hideSalesforce: boolean }) {
        const [activeTab, setActiveTab] = useState(hideSalesforce ? 'review' : 'salesforce')
        return (
          <RecordingReviewWorkspace
            header={<div>Header controls</div>}
            blockingNotice={{ count: 2, targetTabId: 'credentials' }}
            tabs={[
              { id: 'review', label: 'Review', panel: <div>Review</div> },
              { id: 'credentials', label: 'Credentials', count: 2, panel: <div>Creds</div> },
              { id: 'salesforce', label: 'Salesforce HTTP draft', hidden: hideSalesforce, panel: <div>SF</div> },
            ]}
            activeTab={activeTab}
            onTabChange={setActiveTab}
            ariaLabel="Jump test review"
            idPrefix="jump-test"
          />
        )
      }

      await act(async () => {
        root.render(<Harness hideSalesforce={false} />)
      })

      const jumpBtn = container.querySelector<HTMLButtonElement>('.rec-review-blocking-jump')!
      expect(container.querySelector('.rec-review-blocking-notice')?.textContent).toContain(
        '2 credentials need attention before saving.',
      )
      expect(jumpBtn.textContent).toBe('Review Credentials')

      await act(async () => {
        jumpBtn.click()
      })
      const credentialsTab = document.getElementById('jump-test-tab-credentials')!
      expect(credentialsTab.getAttribute('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(credentialsTab)
      expect(scrollIntoViewMock).toHaveBeenCalled()

      // Re-render hiding salesforce tab while salesforce was active -> falls back cleanly to first visible tab ('review').
      await act(async () => {
        document.getElementById('jump-test-tab-salesforce')?.click()
      })
      expect(document.getElementById('jump-test-tab-salesforce')?.getAttribute('aria-selected')).toBe('true')

      await act(async () => {
        root.render(<Harness hideSalesforce={true} />)
      })
      expect(document.getElementById('jump-test-tab-review')?.getAttribute('aria-selected')).toBe('true')
    } finally {
      if (prevScrollIntoView) {
        Object.defineProperty(Element.prototype, 'scrollIntoView', prevScrollIntoView)
      } else {
        delete (Element.prototype as Partial<Element>).scrollIntoView
      }
    }
  })

  it('offsets sticky review headers under the main topbar inside RecordingStudio and keeps standalone panels at 0px', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const css = readFileSync(`${cwd}/src/components/RecordingStudio.css`, 'utf8') as string

    expect(css).toMatch(/\.recording-studio\s*\{[^}]*--rec-review-sticky-top:\s*36px;/s)
    expect(css).toMatch(/@media\s*\(max-width:\s*768px\)\s*and\s*\(min-width:\s*721px\)\s*\{\s*\.recording-studio\s*\{[^}]*--rec-review-sticky-top:\s*40px;/s)
    expect(css).toMatch(/@media\s*\(max-width:\s*720px\)\s*\{\s*\.recording-studio\s*\{[^}]*--rec-review-sticky-top:\s*0px;/s)
    expect(css).toMatch(/\.brp-standalone\s*\{[^}]*--rec-review-sticky-top:\s*0px;/s)
    expect(css).toMatch(/\.rec-review-header\s*\{[^}]*background:\s*linear-gradient\(var\(--bg-card\),\s*var\(--bg-card\)\),\s*var\(--bg-primary\);/s)
    expect(css).toMatch(/\.rec-review-header\s*\{[^}]*position:\s*sticky;[^}]*top:\s*var\(--rec-review-sticky-top,\s*0px\);/s)
  })
})
