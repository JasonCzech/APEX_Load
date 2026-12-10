// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DebugRuntimeSettingsWorkspace from './DebugRuntimeSettingsWorkspace'
import { DEFAULT_REPLAY_OPTIONS, type ReplayOptionsState } from './scriptEditorState'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const sampleScript = (): ScriptDefinition => ({
  name: 'Order flow',
  version: '1.0',
  protocol: 'http',
  config: {
    base_url: 'https://orders.example.test',
    think_time: { type: 'fixed', mean_ms: 1000 },
    error_handling: { continue_on_error: false },
    log: { level: 'info' },
  },
  actions: [{ name: 'Get cart', type: 'request', method: 'GET', target: '/cart' }],
})

describe('DebugRuntimeSettingsWorkspace', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('switches between Session overrides & effective and Script defaults (read-only) with segmented controls', async () => {
    let currentOptions: ReplayOptionsState = {
      ...DEFAULT_REPLAY_OPTIONS,
      runtimeOverrides: { log_level: '', auto_transactions: '', http: { connect_timeout_ms: 4500 } },
    }
    const onChangeReplayOptions = vi.fn((updater: ReplayOptionsState | ((prev: ReplayOptionsState) => ReplayOptionsState)) => {
      currentOptions = typeof updater === 'function' ? updater(currentOptions) : updater
    })
    const onEditInAuthor = vi.fn()
    const onPromote: (update: (config: ScriptConfig) => ScriptConfig) => void = vi.fn()

    await act(async () => {
      root.render(
        <DebugRuntimeSettingsWorkspace
          script={sampleScript()}
          replayOptions={currentOptions}
          onChangeReplayOptions={onChangeReplayOptions}
          disabled={false}
          storedUnmodified
          activeSection="script_config"
          activeHTTPTransportTab="timeouts"
          onSelectSection={vi.fn()}
          onSelectHTTPTransportTab={vi.fn()}
          onEditInAuthor={onEditInAuthor}
          onPromoteSessionOverrides={onPromote}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const workspace = host.querySelector('[data-testid="debug-runtime-workspace"]')!
    expect(workspace.querySelector('.ux-segmented-control[role="group"]')).toBeTruthy()
    expect(workspace.textContent).toContain('1 VUser · sequential step replay')

    const effectiveBtn = host.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-view-effective"]')!
    const defaultsBtn = host.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-view-defaults"]')!
    expect(effectiveBtn.getAttribute('aria-pressed')).toBe('true')
    expect(defaultsBtn.getAttribute('aria-pressed')).toBe('false')

    await act(async () => {
      defaultsBtn.click()
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(defaultsBtn.getAttribute('aria-pressed')).toBe('true')
    expect(host.querySelector('.page-loading')).toBeNull()
    expect(workspace.querySelector('div.center-document-runtime')).toBeTruthy()
    expect(workspace.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Script runtime settings')
    expect(workspace.querySelectorAll('section[aria-label="Runtime settings"]')).toHaveLength(0)
    expect(workspace.textContent).toContain('Script configuration')
    // Author-scoped search finds script-only fields such as run_logic.iterations.
    const searchInput = workspace.querySelector<HTMLInputElement>('input[type="search"].runtime-canonical-group-search')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(searchInput, 'Iterations')
      searchInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(workspace.querySelector('[data-testid="runtime-settings-canonical-group-run_logic_pacing"]')).toBeTruthy()

    await act(async () => {
      host.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-edit-author"]')?.click()
    })
    expect(onEditInAuthor).toHaveBeenCalledTimes(1)

    await act(async () => {
      effectiveBtn.click()
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    const resetBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === 'Reset session overrides',
    )!
    expect(Array.from(host.querySelectorAll<HTMLButtonElement>('button')).some(button => button.textContent?.trim() === 'Clear session overrides')).toBe(false)
    await act(async () => {
      resetBtn.click()
    })
    expect(onChangeReplayOptions).toHaveBeenCalled()
    expect(currentOptions.runtimeOverrides).toBeUndefined()
  })

  it('tracks catalog fields, header add controls, Change debug options trigger, and clears selection on non-catalog inputs', async () => {
    const onSelectField = vi.fn()
    const onActiveGroupChange = vi.fn()
    const onOpenDebugOptions = vi.fn()
    const script = sampleScript()

    await act(async () => {
      root.render(
        <DebugRuntimeSettingsWorkspace
          script={script}
          replayOptions={DEFAULT_REPLAY_OPTIONS}
          onChangeReplayOptions={vi.fn()}
          disabled={false}
          storedUnmodified={true}
          activeSection="script_config"
          activeHTTPTransportTab="request_defaults"
          onSelectSection={vi.fn()}
          onSelectHTTPTransportTab={vi.fn()}
          onOpenDebugOptions={onOpenDebugOptions}
          onEditInAuthor={vi.fn()}
          onSelectField={onSelectField}
          onActiveGroupChange={onActiveGroupChange}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const baseUrlInput = host.querySelector<HTMLInputElement>('[data-override-path="base_url"] input')!
    await act(async () => {
      baseUrlInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenLastCalledWith('config.base_url')

    // Change debug options trigger opens the Debug options popover and clears stale catalog selection.
    const changeOptionsBtn = host.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-change-options"]')!
    await act(async () => {
      changeOptionsBtn.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      changeOptionsBtn.click()
    })
    expect(onOpenDebugOptions).toHaveBeenCalledTimes(1)
    expect(onSelectField).toHaveBeenLastCalledWith(null)

    // Switch to Protocol behavior & session group to exercise the Header name input.
    const protocolTab = host.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-protocol_behavior_session"]')!
    await act(async () => { protocolTab.click() })
    await act(async () => { await Promise.resolve() })
    expect(onActiveGroupChange).toHaveBeenLastCalledWith('protocol_behavior_session')

    const headerNameInput = host.querySelector<HTMLInputElement>('input[aria-label="Header name"]')!
    await act(async () => {
      headerNameInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenLastCalledWith('config.http.default_headers')

    // Switch to Script defaults (read-only) and verify root-level protocol/version do not get a 'config.' prefix.
    const defaultsBtn = host.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-view-defaults"]')!
    await act(async () => { defaultsBtn.click() })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    const versionControl = host.querySelector<HTMLElement>('[data-catalog-path="version"] input, [data-catalog-path="version"] select')!
    expect(versionControl).toBeTruthy()
    await act(async () => {
      versionControl.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenLastCalledWith('version')

    // Switch back to Session overrides & effective on a real SOAP script and verify focusing WS-Security timestamp clears selection to null.
    const effectiveBtn = host.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-view-effective"]')!
    await act(async () => { effectiveBtn.click() })
    await act(async () => {
      root.render(
        <DebugRuntimeSettingsWorkspace
          script={{ ...sampleScript(), protocol: 'soap' }}
          replayOptions={DEFAULT_REPLAY_OPTIONS}
          onChangeReplayOptions={vi.fn()}
          disabled={false}
          storedUnmodified
          activeHTTPTransportTab="request_defaults"
          activeSection="script_config"
          onSelectHTTPTransportTab={vi.fn()}
          onSelectSection={vi.fn()}
          onEditInAuthor={vi.fn()}
          onOpenDebugOptions={onOpenDebugOptions}
          onSelectField={onSelectField}
          onActiveGroupChange={onActiveGroupChange}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    const securityTab = host.querySelector<HTMLButtonElement>('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]')!
    await act(async () => { securityTab.click() })
    const wsTimestampControl = host.querySelector<HTMLElement>('[data-override-path="soap.ws_security.timestamp"] select, [data-override-path="soap.ws_security.timestamp"] input')!
    expect(wsTimestampControl).toBeTruthy()
    onSelectField.mockClear()
    await act(async () => {
      wsTimestampControl.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenLastCalledWith(null)
  })

  it('includes opted-in multi-VUser pacing overrides in effective counts with a Multi-VUser only chip while in single-VUser view', async () => {
    const { setSessionOverride } = await import('./debugSessionOverrides')
    const options: ReplayOptionsState = {
      ...DEFAULT_REPLAY_OPTIONS,
      ignoreThinkTime: false,
      runtimeOverrides: setSessionOverride(undefined, 'pacing.delay_ms', 500, true),
    }

    await act(async () => {
      root.render(
        <DebugRuntimeSettingsWorkspace
          script={sampleScript()}
          replayOptions={options}
          onChangeReplayOptions={vi.fn()}
          disabled={false}
          storedUnmodified
          activeSection="script_config"
          activeHTTPTransportTab="timeouts"
          onSelectSection={vi.fn()}
          onSelectHTTPTransportTab={vi.fn()}
          onEditInAuthor={vi.fn()}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const workspace = host.querySelector('[data-testid="debug-runtime-workspace"]')!
    expect(workspace.querySelector('[data-testid="debug-single-vuser-contract"]')?.textContent).toBe('1 VUser · sequential step replay')
    expect(workspace.querySelector('[data-testid="debug-runtime-view-effective"]')?.textContent).toContain('Session overrides & effective (1)')
    const row = workspace.querySelector('[data-testid="effective-override-row-pacing.delay_ms"]')!
    expect(row.textContent).toContain('Session override')
    expect(row.textContent).toContain('Multi-VUser only')
    const resetBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === 'Reset session overrides',
    )!
    expect(resetBtn.disabled).toBe(false)

    // Switching to a protocol without multi-VUser debug support ignores pacing overrides consistently.
    await act(async () => {
      root.render(
        <DebugRuntimeSettingsWorkspace
          script={{ ...sampleScript(), protocol: 'browser' }}
          replayOptions={options}
          onChangeReplayOptions={vi.fn()}
          disabled={false}
          storedUnmodified
          activeSection="script_config"
          activeHTTPTransportTab="timeouts"
          onSelectSection={vi.fn()}
          onSelectHTTPTransportTab={vi.fn()}
          onEditInAuthor={vi.fn()}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(workspace.querySelector('[data-testid="debug-runtime-view-effective"]')?.textContent?.trim()).toBe('Session overrides & effective')
    expect(workspace.textContent).toContain('0 active session overrides')
  })
})
