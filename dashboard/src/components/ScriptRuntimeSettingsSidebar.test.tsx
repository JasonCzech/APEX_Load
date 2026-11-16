// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RUNTIME_CONFIG_GROUPS, runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { type CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { ScriptRuntimeSettingsSidebar } from './ScriptRuntimeSettingsSidebar'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { useRuntimeSettingsCompanionState } from './useRuntimeSettingsCompanionState'

async function flushLazyHelp() {
  await act(async () => {
    await Promise.resolve()
    await new Promise(resolve => setTimeout(resolve, 0))
  })
}

const baseScript: ScriptDefinition = {
  name: 'Checkout flow',
  version: '1.0.0',
  protocol: 'http',
  config: {
    base_url: 'https://shop.example.com',
    http: {},
  },
  actions: [],
}

describe('ScriptRuntimeSettingsSidebar', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('shows the active group overview by default without legacy checklists and preserves the imported parity link', async () => {
    const onOpenImportedSource = vi.fn()
    const targetGroup = RUNTIME_CONFIG_GROUPS.find(group => group.id === 'target_identity')!

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeGroupId="target_identity"
          onOpenImportedSource={onOpenImportedSource}
          parityEntries={[{ area: 'http', id: 'timeout', status: 'mapped' }]}
          paritySummary="1 mapped imported setting"
          script={baseScript}
        />,
      )
    })
    await flushLazyHelp()

    const overview = container.querySelector('[data-testid="runtime-help-overview"]')
    expect(overview).toBeTruthy()
    expect(overview?.textContent).toContain(targetGroup.label)
    expect(overview?.textContent).toContain(targetGroup.description)
    expect(overview?.textContent).not.toContain('Ready for debug?')
    expect(container.querySelector('.utility-list-item')).toBeNull()

    const parityNotice = container.querySelector('[data-testid="runtime-help-parity-notice"]')
    expect(parityNotice?.textContent).toContain('1 mapped imported setting')
    const parityButton = Array.from(parityNotice?.querySelectorAll('button') ?? []).find(
      button => button.textContent === 'View imported source settings',
    )
    expect(parityButton).toBeTruthy()
    act(() => parityButton?.click())
    expect(onOpenImportedSource).toHaveBeenCalledTimes(1)
  })

  it('shows TLS version rich help, implications, and highlights the active choice', async () => {
    const onClearSelection = vi.fn()

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeGroupId="security_proxy_auth"
          onClearSelection={onClearSelection}
          script={{
            ...baseScript,
            config: {
              ...baseScript.config,
              http: {
                tls: {
                  min_version: '1.3',
                },
              },
            },
          }}
          selectedFieldPath="config.http.tls.min_version"
        />,
      )
    })
    await flushLazyHelp()

    const helpCard = container.querySelector('[data-testid="runtime-field-help"]')
    expect(helpCard).toBeTruthy()
    expect(helpCard?.textContent).toContain('Minimum TLS version')
    expect(helpCard?.textContent).toContain('config.http.tls.min_version')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1.3')
    expect(container.querySelector('[data-testid="runtime-help-engine-default"]')?.textContent).toBe('1.2')
    expect(helpCard?.textContent).toContain('Implications')

    for (const version of ['1.0', '1.1', '1.2', '1.3']) {
      expect(container.querySelector(`[data-testid="runtime-help-option-${version}"]`)).toBeTruthy()
    }
    const activeOption = container.querySelector('[data-testid="runtime-help-option-1.3"]')
    expect(activeOption?.getAttribute('data-current')).toBe('true')
    expect(activeOption?.textContent).toContain('Active')
    expect(container.querySelector('[data-testid="runtime-help-option-1.2"]')?.getAttribute('data-current')).toBeNull()

    const clearButton = Array.from(helpCard?.querySelectorAll('button') ?? []).find(
      button => button.textContent === 'Group overview',
    )
    act(() => clearButton?.click())
    expect(onClearSelection).toHaveBeenCalledTimes(1)
  })

  it('highlights the engine default option when a choice field is unset', async () => {
    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeGroupId="security_proxy_auth"
          script={baseScript}
          selectedFieldPath="config.http.tls.min_version"
        />,
      )
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('Unset (uses default)')
    expect(container.querySelector('[data-testid="runtime-help-option-1.2"]')?.getAttribute('data-current')).toBe('true')
  })

  it('masks sensitive fields to Set or Not set and hides Engine default', async () => {
    const literalSecret = 'top-secret-password-do-not-leak'

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={{
            ...baseScript,
            config: {
              ...baseScript.config,
              http: {
                auth: {
                  type: 'basic',
                  password: literalSecret,
                },
              },
            },
          }}
          selectedFieldPath="config.http.auth.password"
        />,
      )
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('Set')
    expect(container.querySelector('[data-testid="runtime-help-engine-default"]')).toBeNull()
    expect(container.textContent).not.toContain(literalSecret)

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={baseScript}
          selectedFieldPath="config.http.auth.password"
        />,
      )
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('Not set')
    expect(container.querySelector('[data-testid="runtime-help-engine-default"]')).toBeNull()
  })

  it('tracks focus and click selection from ScriptRuntimeSettingsView and resets on group switches or untagged controls', async () => {
    function Harness({ script = baseScript }: { script?: ScriptDefinition }) {
      const [activeSection, setActiveSection] = useState<RuntimeSettingsSectionId>('script_config')
      const [activeHTTPTransportTab, setActiveHTTPTransportTab] = useState<HTTPTransportTabId>('request_defaults')
      const companion = useRuntimeSettingsCompanionState('script-1', true)
      return (
        <div>
          <ScriptRuntimeSettingsView
            activeHTTPTransportTab={activeHTTPTransportTab}
            activeSection={activeSection}
            canEditProtocol={false}
            editorMode="author"
            hideSave
            onActiveGroupChange={companion.setActiveGroupId}
            onSave={() => {}}
            onSelectField={companion.setSelectedFieldPath}
            onSelectHTTPTransportTab={setActiveHTTPTransportTab}
            onSelectSection={setActiveSection}
            onUpdateField={() => {}}
            onUpdateProtocol={() => {}}
            saveDisabled
            saving={false}
            script={script}
          />
          <ScriptRuntimeSettingsSidebar
            activeGroupId={companion.activeGroupId}
            activeHTTPTransportTab={activeHTTPTransportTab}
            activeSection={activeSection}
            onClearSelection={companion.clearSelectedField}
            script={script}
            selectedFieldPath={companion.selectedFieldPath}
          />
        </div>
      )
    }

    act(() => {
      root.render(<Harness />)
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-help-overview"]')?.textContent).toContain('Target & identity')

    const pill = (id: CanonicalRuntimeGroupId) =>
      container.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)

    act(() => {
      pill('security_proxy_auth')?.click()
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-help-overview"]')?.textContent).toContain('Security, proxy & auth')

    const tlsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent === 'HTTP TLS',
    )
    expect(tlsTab).toBeTruthy()
    act(() => {
      tlsTab?.click()
    })
    await flushLazyHelp()

    const minTlsWrapper = container.querySelector('[data-catalog-path="config.http.tls.min_version"]')
    const minTlsControl = minTlsWrapper?.querySelector<HTMLElement>('select, button, input')
    expect(minTlsControl).toBeTruthy()
    act(() => {
      minTlsControl?.focus()
      minTlsControl?.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-field-help"]')?.textContent).toContain('Minimum TLS version')

    // Switching canonical group resets selection back to overview for the new group.
    act(() => {
      pill('run_logic_pacing')?.click()
    })
    await flushLazyHelp()
    const overview = container.querySelector('[data-testid="runtime-help-overview"]')
    expect(overview).toBeTruthy()
    expect(overview?.textContent).toContain('Run logic & pacing')
  })

  it('clears selection when clicking an untagged pseudo-control outside catalog attributes', async () => {
    const onSelectField = vi.fn()
    act(() => {
      root.render(
        <ScriptRuntimeSettingsView
          activeHTTPTransportTab="connection"
          activeSection="http"
          canEditProtocol={false}
          editorMode="author"
          hideSave
          onSelectField={onSelectField}
          onSave={() => {}}
          onSelectHTTPTransportTab={() => {}}
          onSelectSection={() => {}}
          onUpdateField={() => {}}
          onUpdateProtocol={() => {}}
          saveDisabled
          saving={false}
          script={baseScript}
        />,
      )
    })

    // The custom header key/value row inside .runtime-settings-detail can have controls without data-catalog-path.
    const detail = container.querySelector('.runtime-settings-detail')
    expect(detail).toBeTruthy()
    const untaggedButton = document.createElement('button')
    untaggedButton.type = 'button'
    untaggedButton.textContent = 'Untagged helper'
    detail!.appendChild(untaggedButton)
    act(() => {
      untaggedButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenCalledWith(null)
  })

  it.each([
    { protocol: 'http', config: { base_url: 'https://example.test', http: {} } as ScriptConfig, expectedPath: 'config.base_url' },
    { protocol: 'kafka', config: { base_url: '', kafka: { brokers: ['broker:9092'] } } as ScriptConfig, expectedPath: 'config.kafka.brokers' },
    { protocol: 'grpc', config: { base_url: '', grpc: { authority: 'api.example.test' } } as ScriptConfig, expectedPath: 'config.grpc.authority' },
    { protocol: 'browser', config: { base_url: 'https://example.test', browser: { engine: 'chromium' } } as ScriptConfig, expectedPath: 'config.base_url' },
  ])('tags selectable controls and selects rich help for $protocol scripts', ({ protocol, config, expectedPath }) => {
    const onSelectField = vi.fn()
    act(() => {
      root.render(
        <ScriptRuntimeSettingsView
          activeHTTPTransportTab="request_defaults"
          activeSection="script_config"
          canEditProtocol={false}
          editorMode="author"
          hideSave
          onSelectField={onSelectField}
          onSave={() => {}}
          onSelectHTTPTransportTab={() => {}}
          onSelectSection={() => {}}
          onUpdateField={() => {}}
          onUpdateProtocol={() => {}}
          saveDisabled
          saving={false}
          script={{ ...baseScript, protocol, config }}
        />,
      )
    })

    const tagged = Array.from(container.querySelectorAll('[data-catalog-path]'))
    expect(tagged.length).toBeGreaterThan(0)
    expect(runtimeConfigField(expectedPath)).toBeTruthy()
    const expectedElement = container.querySelector(`[data-catalog-path="${expectedPath}"] input, [data-catalog-path="${expectedPath}"] select, [data-catalog-path="${expectedPath}"]`)
    expect(expectedElement).toBeTruthy()
    act(() => {
      expectedElement?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenCalledWith(expectedPath)
  })
})
