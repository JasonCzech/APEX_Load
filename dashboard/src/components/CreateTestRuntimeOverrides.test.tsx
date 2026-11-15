// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import CreateTestRuntimeOverrides from './CreateTestRuntimeOverrides'
import { allRuntimePanelLabels, runtimePanelButton } from './runtimeTabs/groupEditorTestNavigation'
import { ScenarioDraft } from '../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const EMPTY_SETTINGS: ScenarioDraft['runtimeSettings'] = {
  log_level: '',
  auto_transactions: '',
}

describe('CreateTestRuntimeOverrides', () => {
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
    vi.clearAllMocks()
  })

  /** The Summary entry or canonical group pill that shows a panel. */
  function tabButton(label: string): HTMLButtonElement {
    return runtimePanelButton(container, label)
  }

  it('mounts the shared runtime editor with the full tab set', async () => {
    const onReplace = vi.fn()
    await act(async () => {
      root.render(
        <CreateTestRuntimeOverrides
          runtimeSettings={EMPTY_SETTINGS}
          groupProtocols={['http']}
          onReplaceRuntimeSettings={onReplace}
        />,
      )
    })

    expect(container.textContent).toContain('Runtime settings overrides')
    expect(container.textContent).not.toMatch(/test-wide|Test-level/)
    expect(allRuntimePanelLabels(container)).toEqual(expect.arrayContaining(['Target & identity', 'Think time', 'Iteration pacing', 'Run logic', 'Error handling', 'HTTP transport', 'Browser emulation', 'Web/HTTP']))
    expect(tabButton('Summary')).toBeTruthy()
    // Single settings object: no cross-group copy panel and no focus dropdown.
    expect(container.textContent).not.toContain('Apply to groups')
    expect(container.querySelector('select[aria-label="Script group"]')).toBeNull()
  })

  it('shows every protocol-gated section when no group is selected yet', async () => {
    await act(async () => {
      root.render(
        <CreateTestRuntimeOverrides
          runtimeSettings={EMPTY_SETTINGS}
          groupProtocols={[]}
          onReplaceRuntimeSettings={vi.fn()}
        />,
      )
    })
    expect(allRuntimePanelLabels(container)).toEqual(expect.arrayContaining(['HTTP transport', 'Web/HTTP', 'Java VUser', 'SOAP', 'WebSocket', 'Kafka', 'JMS', 'Event Hubs', 'gRPC', 'Database', 'Network', 'Appium', 'Java over HTTP']))
  })

  it('replaces the whole runtime settings object when a field changes', async () => {
    const onReplace = vi.fn()

    function Harness() {
      const [runtimeSettings, setRuntimeSettings] = useState<ScenarioDraft['runtimeSettings']>(EMPTY_SETTINGS)
      return (
        <CreateTestRuntimeOverrides
          runtimeSettings={runtimeSettings}
          groupProtocols={['http']}
          onReplaceRuntimeSettings={next => {
            onReplace(next)
            setRuntimeSettings(next)
          }}
        />
      )
    }

    await act(async () => {
      root.render(<Harness />)
    })

    await act(async () => {
      tabButton('Iteration pacing').click()
    })
    const pacingSelect = Array.from(container.querySelectorAll('select')).find(
      select => select.parentElement?.textContent?.includes('Pacing'),
    ) as HTMLSelectElement | undefined
    expect(pacingSelect).toBeDefined()

    await act(async () => {
      pacingSelect!.value = 'fixed_delay'
      pacingSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(onReplace).toHaveBeenCalled()
    const latest = onReplace.mock.calls[onReplace.mock.calls.length - 1]?.[0] as ScenarioDraft['runtimeSettings']
    expect(latest?.pacing?.type).toBe('fixed_delay')
  })

  it('badges the test-wide values the user sets as Test override, in the fields, the Summary and the legend', async () => {
    function Harness() {
      const [runtimeSettings, setRuntimeSettings] = useState<ScenarioDraft['runtimeSettings']>(EMPTY_SETTINGS)
      return <CreateTestRuntimeOverrides runtimeSettings={runtimeSettings} engineDefaults={{ base_url: '' }} groupProtocols={['http']} onReplaceRuntimeSettings={setRuntimeSettings} />
    }
    await act(async () => { root.render(<Harness />) })
    await act(async () => { tabButton('Target & identity').click() })
    const field = () => container.querySelector<HTMLElement>('.runtime-override-field[data-override-path="base_url"]')!
    const input = field().querySelector('input')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(input, 'https://staging.example.com')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(field().querySelector('.runtime-field-provenance')?.textContent).toBe('Test override')
    const legend = Array.from(container.querySelectorAll('[data-testid="runtime-settings-provenance-legend"] li')).map(item => item.textContent)
    // The test-wide row is the lowest row this mount has: no scenario row lies below it.
    expect(legend).toEqual(['Test override', 'Script or engine default'])
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Test overrides')
    await act(async () => { tabButton('Summary').click() })
    const baseUrlRow = Array.from(container.querySelectorAll('.runtime-override-summary tr')).find(row => row.textContent?.startsWith('Base URL'))
    expect(baseUrlRow?.textContent).toContain('Test override')
    expect(container.textContent).not.toContain('Group override')
  })
})
