// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../../types/scripts'
import { RuntimeSettingsEditor } from './RuntimeSettingsEditor'
import type { RuntimeSettingsSurfaceMode } from './canonicalRuntimeTaxonomy'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from '../scriptEditorRuntimeSettingsModel'

describe('RuntimeSettingsEditor', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => {
      root.unmount()
    })
    container.remove()
  })

  const baseScript: ScriptDefinition = {
    name: 'Checkout API',
    version: '1.0.0',
    protocol: 'http',
    config: {
      base_url: 'https://api.example.com',
      http: {
        version: 'auto+h3',
        tls: { min_version: '1.2' },
      },
    },
    actions: [],
  }

  it.each([
    ['author', 'Script runtime settings'],
    ['debug', 'Debug session overrides'],
    ['scenario', 'Runtime overrides'],
  ] as const)('renders canonical 7-group navigation in %s mode with VUsers terminology', (mode: RuntimeSettingsSurfaceMode, expectedBadge: string) => {
    act(() => {
      root.render(
        <RuntimeSettingsEditor
          mode={mode}
          script={baseScript}
        >
          <div />
        </RuntimeSettingsEditor>,
      )
    })

    const editor = container.querySelector('[data-testid="runtime-settings-editor"]')
    expect(editor?.getAttribute('data-runtime-editor-mode')).toBe(mode)
    expect(
      container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent,
    ).toBe(expectedBadge)

    const rail = container.querySelector('[data-testid="runtime-settings-canonical-groups"]')
    expect(rail).toBeTruthy()
    const pills = Array.from(rail?.querySelectorAll('button') || [])
    expect(pills).toHaveLength(7)
    expect(pills.map(pill => pill.getAttribute('data-canonical-group'))).toEqual([
      'target_identity',
      'run_logic_pacing',
      'think_time',
      'transport_connections',
      'security_proxy_auth',
      'protocol_behavior_session',
      'errors_logging_diagnostics',
    ])
  })

  function pill(groupId: string) {
    return container.querySelector<HTMLButtonElement>(
      `[data-testid="runtime-settings-canonical-group-${groupId}"]`,
    )
  }

  it('routes the Transport & connections pill to the JMS section for hyphenated JMS protocols', () => {
    const onSelectSection = vi.fn()
    act(() => {
      root.render(
        <RuntimeSettingsEditor
          mode="author"
          protocol="jms-solace"
          activeSection="script_config"
          onSelectSection={onSelectSection}
        >
          <div />
        </RuntimeSettingsEditor>,
      )
    })
    act(() => {
      pill('transport_connections')?.click()
    })
    expect(onSelectSection).toHaveBeenCalledWith('jms')
  })

  it('filters canonical group pills by search over labels, descriptions and field paths', () => {
    act(() => {
      root.render(
        <RuntimeSettingsEditor
          mode="author"
          script={baseScript}
          catalogFields={[{ path: 'config.http.auth.domain', group: 'security_proxy_auth', label: 'NTLM domain' }]}
        >
          <div />
        </RuntimeSettingsEditor>,
      )
    })
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')
    expect(search).toBeTruthy()
    const typeSearch = (value: string) => {
      act(() => {
        const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
        setter?.call(search!, value)
        search!.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    const visibleIds = () =>
      Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button')).map(button =>
        button.getAttribute('data-canonical-group'),
      )

    typeSearch('think')
    expect(visibleIds()).toEqual(['think_time'])
    typeSearch('tls_timeout')
    expect(visibleIds()).toEqual(['transport_connections'])
    typeSearch('ntlm domain')
    expect(visibleIds()).toEqual(['security_proxy_auth'])
    typeSearch('no such setting')
    expect(visibleIds()).toEqual([])
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-search-empty"]')).toBeTruthy()
    typeSearch('')
    expect(visibleIds()).toHaveLength(7)
  })

  it.each([
    ['author', ['errors_logging_diagnostics']],
    ['scenario', ['errors_logging_diagnostics']],
  ] as const)('offers a protocol mix search hit where the %s editor has a control for it', (mode, expected) => {
    act(() => {
      root.render(<RuntimeSettingsEditor mode={mode} script={baseScript}><div /></RuntimeSettingsEditor>)
    })
    const search = container.querySelector<HTMLInputElement>('[data-testid="runtime-settings-canonical-group-search"]')!
    const visibleIds = (value: string) => {
      act(() => {
        Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(search, value)
        search.dispatchEvent(new Event('input', { bubbles: true }))
      })
      return Array.from(container.querySelectorAll('[data-testid="runtime-settings-canonical-groups"] button'))
        .map(button => button.getAttribute('data-canonical-group'))
    }
    expect(visibleIds('protocol_mix')).toEqual(expected)
    expect(visibleIds('csv exports')).toEqual(expected)
    // Settings the editor does render still match by their on-screen label.
    expect(visibleIds('message detail')).toEqual(['errors_logging_diagnostics'])
  })

  it('shows the provenance legend and per-group override badges only in debug and scenario modes', () => {
    const provenance = {
      'config.http.tls.max_version': 'group_override',
      'config.http.tls_timeout_ms': 'scenario_default',
      'config.http.connect_timeout_ms': 'session_override',
      'config.think_time.type': 'script',
      'config.log.level': 'engine_default',
    } as const
    const renderMode = (mode: RuntimeSettingsSurfaceMode) => {
      act(() => {
        root.render(
          <RuntimeSettingsEditor mode={mode} script={baseScript} provenance={provenance}>
            <div />
          </RuntimeSettingsEditor>,
        )
      })
    }

    renderMode('scenario')
    const legend = container.querySelector('[data-testid="runtime-settings-provenance-legend"]')
    // A scenario surface has no debug session layer, so its legend omits it.
    expect(Array.from(legend?.querySelectorAll('li') || []).map(item => item.textContent)).toEqual([
      'Group override',
      'Scenario default',
      'Script value',
      'Engine default',
    ])
    expect(
      container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-transport_connections"]')?.textContent,
    ).toBe('2 overrides')
    expect(
      container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-security_proxy_auth"]')?.textContent,
    ).toBe('1 override')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-think_time"]')).toBeNull()

    renderMode('debug')
    expect(container.querySelector('[data-testid="runtime-editor-active-group-summary"]')).toBeNull()
    expect(container.querySelector('[data-testid="runtime-settings-provenance-legend"]')).toBeNull()
    expect(
      container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-transport_connections"]')?.textContent,
    ).toBe('2 overrides')

    renderMode('author')
    expect(container.querySelector('[data-testid="runtime-settings-provenance-legend"]')).toBeNull()
    expect(container.querySelector('[data-testid^="runtime-settings-canonical-group-overrides-"]')).toBeNull()
  })

  it('routes an override badge pill to the section and HTTP tab that render the overridden field', () => {
    const sections: string[] = []
    const tabs: string[] = []
    // A host that feeds the selected section and tab back, as every surface does.
    function Host({ provenance }: { provenance: Record<string, 'group_override' | 'scenario_default'> }) {
      const [section, setSection] = useState<RuntimeSettingsSectionId>('script_config')
      const [tab, setTab] = useState<HTTPTransportTabId>('request_defaults')
      return (
        <RuntimeSettingsEditor
          mode="scenario"
          script={baseScript}
          provenance={provenance}
          activeSection={section}
          onSelectSection={next => { sections.push(next); setSection(next) }}
          activeHTTPTransportTab={tab}
          onSelectHTTPTransportTab={next => { tabs.push(next); setTab(next) }}
        >
          <div />
        </RuntimeSettingsEditor>
      )
    }
    const renderWith = (provenance: Record<string, 'group_override' | 'scenario_default'>) => {
      act(() => {
        root.render(<Host provenance={provenance} />)
      })
    }

    renderWith({ 'config.http.challenge_delay_ms': 'group_override' })
    const badge = container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-transport_connections"]')
    expect(badge?.textContent).toBe('1 override')
    expect(badge?.getAttribute('title')).toBe('config.http.challenge_delay_ms')
    act(() => {
      pill('transport_connections')?.click()
    })
    expect(sections[sections.length - 1]).toBe('http')
    expect(tabs[tabs.length - 1]).toBe('timeouts')
    expect(pill('transport_connections')?.getAttribute('aria-pressed')).toBe('true')

    renderWith({ 'config.browser_emulation.mode': 'scenario_default' })
    expect(
      container.querySelector('[data-testid="runtime-settings-canonical-group-overrides-protocol_behavior_session"]')?.textContent,
    ).toBe('1 override')
    act(() => {
      pill('protocol_behavior_session')?.click()
    })
    expect(sections[sections.length - 1]).toBe('browser_emulation')
    expect(pill('protocol_behavior_session')?.getAttribute('aria-pressed')).toBe('true')
    expect(pill('transport_connections')?.getAttribute('aria-pressed')).toBe('false')
  })
})
