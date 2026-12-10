// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RUNTIME_CONFIG_GROUPS, runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { type CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import { resetSessionOverride, setSessionOverride, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import { RuntimeSettingsCompanionHeader } from './RuntimeSettingsCompanionHeader'
import { ScriptRuntimeSettingsSidebar } from './ScriptRuntimeSettingsSidebar'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'
import type { HTTPTransportTabId, RuntimeSettingsSectionId } from './scriptEditorRuntimeSettingsModel'
import { useRuntimeSettingsCompanionState } from './useRuntimeSettingsCompanionState'
import { resetCachedDslHelpCatalogForTests, setCachedDslHelpCatalogForTests } from './dslHelpCatalog'
import { GENERATED_DSL_HELP_CATALOG } from '../test/generated/dslHelpCatalogFixture'

const mockAgentApi = vi.hoisted(() => ({
  getAIAgentStatus: vi.fn(),
  getEffectiveAccess: vi.fn(),
  sendAIAgentChat: vi.fn(),
}))

vi.mock('../hooks/api/useAIAgentApi', () => ({
  useAIAgentApi: () => mockAgentApi,
}))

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
    setCachedDslHelpCatalogForTests(GENERATED_DSL_HELP_CATALOG)
    mockAgentApi.getAIAgentStatus.mockReset().mockResolvedValue({
      enabled: true,
      configured: true,
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      status_reason: 'ready',
    })
    mockAgentApi.getEffectiveAccess.mockReset().mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'proj-1',
      domain_id: 'dom-1',
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: true }] },
        { id: 'system_configuration', name: 'System', description: '', operations: [{ id: 'manage_system', label: 'Manage system', allowed: true }] },
      ],
    })
    mockAgentApi.sendAIAgentChat.mockReset().mockResolvedValue({
      reply: 'TLS 1.2 is the engine default.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      usage: { prompt_tokens: 80, completion_tokens: 40, total_tokens: 120 },
    })
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    resetCachedDslHelpCatalogForTests()
  })

  it('shows the active group overview by default without legacy checklists and preserves the imported parity link', async () => {
    const onOpenImportedSource = vi.fn()
    const targetGroup = RUNTIME_CONFIG_GROUPS.find(group => group.id === 'target_identity')!
    const expectedDescription = 'Base URL, protocol identity, native service bindings, script metadata, and imported source context.'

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
    expect(overview?.textContent).toContain(expectedDescription)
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

  it('shows a conditionally sealed field\'s script value with only its credential parts hidden', async () => {
    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={{ ...baseScript, config: { ...baseScript.config, base_url: 'https://api.example.test' } }}
          selectedFieldPath="config.base_url"
        />,
      )
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('https://api.example.test')
    expect(container.querySelector('[data-testid="runtime-help-engine-default"]')).not.toBeNull()

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={{
            ...baseScript,
            config: { ...baseScript.config, http: { proxy: { url: 'http://svc:proxy-pass-do-not-leak@proxy.example.test:8080' } } },
          }}
          selectedFieldPath="config.http.proxy.url"
        />,
      )
    })
    await flushLazyHelp()

    const shown = container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent ?? ''
    expect(shown).toContain('proxy.example.test:8080')
    expect(container.textContent).not.toContain('proxy-pass-do-not-leak')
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

  it('supports keyboard navigation across Help and Agent companion tabs', () => {
    function HeaderHarness() {
      const [tab, setTab] = useState<'help' | 'agent'>('help')
      return <RuntimeSettingsCompanionHeader activeTab={tab} title={tab === 'agent' ? 'Agent' : 'Help'} onChange={setTab} />
    }
    act(() => {
      root.render(<HeaderHarness />)
    })

    const helpTab = container.querySelector('#runtime-companion-tab-help') as HTMLButtonElement
    const agentTab = container.querySelector('#runtime-companion-tab-agent') as HTMLButtonElement
    expect(helpTab.getAttribute('aria-selected')).toBe('true')
    expect(helpTab.tabIndex).toBe(0)
    expect(agentTab.tabIndex).toBe(-1)

    act(() => {
      helpTab.focus()
      helpTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(agentTab.getAttribute('aria-selected')).toBe('true')
    expect(agentTab.tabIndex).toBe(0)
    expect(helpTab.tabIndex).toBe(-1)

    act(() => {
      agentTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(helpTab.getAttribute('aria-selected')).toBe('true')
  })

  it('lazily loads status only when Agent opens, seeds/focuses composer from Help, preserves state across tab switches, and clears cleanly', async () => {
    let resolveChat!: (value: { reply: string; provider: string; model: string; usage: { total_tokens: number } }) => void
    mockAgentApi.sendAIAgentChat.mockImplementationOnce(() => new Promise(resolve => {
      resolveChat = resolve
    }))

    function CompanionHarness() {
      const companion = useRuntimeSettingsCompanionState('script-1', true)
      return (
        <div>
          <RuntimeSettingsCompanionHeader
            activeTab={companion.activeTab}
            title={companion.activeTab === 'agent' ? 'Agent' : 'Help'}
            onChange={companion.setActiveTab}
          />
          <ScriptRuntimeSettingsSidebar
            activeGroupId="security_proxy_auth"
            activeTab={companion.activeTab}
            onAskAgentAboutSetting={companion.askAgentAboutSetting}
            onClearSelection={companion.clearSelectedField}
            onSelectTab={companion.setActiveTab}
            pendingPromptSeed={companion.pendingPromptSeed}
            projectId="proj-1"
            script={baseScript}
            scriptId="script-1"
            selectedFieldPath="config.http.tls.min_version"
          />
        </div>
      )
    }

    act(() => {
      root.render(<CompanionHarness />)
    })
    await flushLazyHelp()

    // Status is not fetched while only Help has been viewed.
    expect(mockAgentApi.getAIAgentStatus).not.toHaveBeenCalled()

    const askButton = container.querySelector('[data-testid="runtime-help-ask-agent"]') as HTMLButtonElement
    expect(askButton).toBeTruthy()
    act(() => {
      askButton.click()
    })
    await flushLazyHelp()

    expect(mockAgentApi.getAIAgentStatus).toHaveBeenCalledWith('proj-1', expect.any(AbortSignal))
    const agentPanel = container.querySelector('#runtime-companion-panel-agent') as HTMLDivElement
    const helpPanel = container.querySelector('#runtime-companion-panel-help') as HTMLDivElement
    expect(agentPanel.hidden).toBe(false)
    expect(helpPanel.hidden).toBe(true)

    const composer = agentPanel.querySelector('textarea') as HTMLTextAreaElement
    expect(composer.value).toContain('Minimum TLS version')
    expect(composer.value).toContain('config.http.tls.min_version')
    expect(document.activeElement).toBe(composer)

    const form = agentPanel.querySelector('form') as HTMLFormElement
    act(() => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(mockAgentApi.sendAIAgentChat).toHaveBeenCalledTimes(1)

    // Switch back to Help while request is in flight, resolve, then return to Agent.
    const helpTabBtn = container.querySelector('#runtime-companion-tab-help') as HTMLButtonElement
    const agentTabBtn = container.querySelector('#runtime-companion-tab-agent') as HTMLButtonElement
    act(() => {
      helpTabBtn.click()
    })
    expect(helpPanel.hidden).toBe(false)
    expect(agentPanel.hidden).toBe(true)

    await act(async () => {
      resolveChat({
        reply: 'Use `1.2` for baseline TLS compatibility.',
        provider: 'openai_compatible',
        model: 'gpt-4o-mini',
        usage: { total_tokens: 145 },
      })
      await Promise.resolve()
    })

    act(() => {
      agentTabBtn.click()
    })
    const transcript = container.querySelector('[data-testid="runtime-agent-transcript"]')
    expect(transcript?.textContent).toContain('Use 1.2 for baseline TLS compatibility.')
    expect(transcript?.textContent).toContain('145 tokens')

    const clearBtn = Array.from(agentPanel.querySelectorAll('button')).find(b => b.textContent === 'Clear') as HTMLButtonElement
    act(() => {
      clearBtn.click()
    })
    expect(container.querySelectorAll('[data-testid^="runtime-agent-turn-"]').length).toBe(0)
  })

  it.each([
    { reason: 'not_configured', canAdmin: true, expectAdminLink: true, expectedText: 'not configured' },
    { reason: 'not_configured', canAdmin: false, expectAdminLink: false, expectedText: 'not configured' },
    { reason: 'disabled_by_policy', canAdmin: true, expectAdminLink: false, expectedText: 'APEXLOAD_AI_ENABLED' },
    { reason: 'disabled_for_project', canAdmin: true, expectAdminLink: false, expectedText: 'APEXLOAD_AI_DISABLED_PROJECTS' },
    { reason: 'provider_not_allowed', canAdmin: true, expectAdminLink: true, expectedText: 'APEXLOAD_AI_ALLOWED_PROVIDERS' },
    { reason: 'missing_credential', canAdmin: true, expectAdminLink: true, expectedText: 'No usable API key' },
  ])('renders status-driven barrier state for $reason (admin=$canAdmin)', async ({ reason, canAdmin, expectAdminLink, expectedText }) => {
    mockAgentApi.getAIAgentStatus.mockResolvedValue({
      enabled: false,
      configured: reason !== 'not_configured',
      status_reason: reason,
    })
    mockAgentApi.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', allowed: true }] },
        { id: 'system_configuration', name: 'System', description: '', operations: [{ id: 'manage_system', allowed: canAdmin }] },
      ],
    })

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeTab="agent"
          projectId="proj-1"
          script={baseScript}
          scriptId="script-1"
        />,
      )
    })
    await flushLazyHelp()

    const banner = container.querySelector('[data-testid="runtime-agent-status-banner"]')
    expect(banner?.textContent).toContain(expectedText)
    expect(container.querySelector('#runtime-companion-panel-agent textarea')).toBeNull()
    const adminLink = banner?.querySelector('a')
    if (expectAdminLink) {
      expect(adminLink?.getAttribute('href')).toContain('#/settings?setting=ai-agent')
    } else {
      expect(adminLink).toBeNull()
    }
  })

  it('blocks composer for read-only viewers even when AI agent status is ready', async () => {
    mockAgentApi.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', allowed: false }] },
      ],
    })

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeTab="agent"
          projectId="proj-1"
          script={baseScript}
          scriptId="script-1"
        />,
      )
    })
    await flushLazyHelp()

    expect(container.querySelector('[data-testid="runtime-agent-readonly-notice"]')?.textContent).toContain('Editor access required')
    expect(container.querySelector('#runtime-companion-panel-agent textarea')).toBeNull()
  })

  it('renders assistant prose as safe plain-text nodes refusing raw HTML, images, and links', async () => {
    mockAgentApi.sendAIAgentChat.mockResolvedValue({
      reply: [
        'Use `1.2` as baseline <script>alert(1)</script> and avoid [click](https://evil.test).',
        '',
        '- Check `max_version`',
        '- Avoid <img src=x onerror=alert(1)> tags',
        '',
        '```json',
        '{"min_version": "1.2"}',
        '```',
      ].join('\n'),
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      usage: { total_tokens: 120 },
    })

    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeTab="agent"
          projectId="proj-1"
          script={baseScript}
          scriptId="script-1"
        />,
      )
    })
    await flushLazyHelp()

    const composer = container.querySelector('#runtime-companion-panel-agent textarea') as HTMLTextAreaElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
    act(() => {
      nativeSetter?.call(composer, 'Is 1.2 safe?')
      composer.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      container.querySelector('#runtime-companion-panel-agent form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })

    const transcript = container.querySelector('[data-testid="runtime-agent-transcript"]')!
    expect(transcript.querySelectorAll('script, img, a').length).toBe(0)
    expect(transcript.querySelectorAll('p').length).toBeGreaterThan(0)
    expect(transcript.querySelectorAll('ul li').length).toBe(2)
    expect(transcript.querySelectorAll('pre code').length).toBe(1)
    expect(transcript.textContent).toContain('<script>alert(1)</script>')
    expect(transcript.textContent).toContain('[click](https://evil.test)')
    expect(transcript.textContent).toContain('120 tokens')
  })

  it('guards composer Enter submission against Shift+Enter and IME composition', async () => {
    act(() => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          activeTab="agent"
          projectId="proj-1"
          script={baseScript}
          scriptId="script-1"
        />,
      )
    })
    await flushLazyHelp()

    const composer = container.querySelector('#runtime-companion-panel-agent textarea') as HTMLTextAreaElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
    act(() => {
      nativeSetter?.call(composer, 'Explain timeout')
      composer.dispatchEvent(new Event('input', { bubbles: true }))
    })

    // Shift+Enter does not submit.
    act(() => {
      composer.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true }))
    })
    expect(mockAgentApi.sendAIAgentChat).not.toHaveBeenCalled()

    // Active IME composition (isComposing / keyCode 229) does not submit.
    const composingEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })
    Object.defineProperty(composingEvent, 'isComposing', { value: true })
    act(() => {
      composer.dispatchEvent(composingEvent)
    })
    expect(mockAgentApi.sendAIAgentChat).not.toHaveBeenCalled()

    const key229 = new KeyboardEvent('keydown', { key: 'Enter', keyCode: 229, bubbles: true })
    act(() => {
      composer.dispatchEvent(key229)
    })
    expect(mockAgentApi.sendAIAgentChat).not.toHaveBeenCalled()

    // Enter immediately (<50ms) after compositionend does not submit.
    const compEnd = new Event('compositionend', { bubbles: true })
    Object.defineProperty(compEnd, 'timeStamp', { value: 1000 })
    const soonEnter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })
    Object.defineProperty(soonEnter, 'timeStamp', { value: 1020 })
    act(() => {
      composer.dispatchEvent(compEnd)
      composer.dispatchEvent(soonEnter)
    })
    expect(mockAgentApi.sendAIAgentChat).not.toHaveBeenCalled()

    // Enter >= 50ms after compositionend submits cleanly.
    const laterEnter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })
    Object.defineProperty(laterEnter, 'timeStamp', { value: 1100 })
    await act(async () => {
      composer.dispatchEvent(laterEnter)
      await Promise.resolve()
    })
    expect(mockAgentApi.sendAIAgentChat).toHaveBeenCalledTimes(1)
  })

  it('renders proposal cards, applies scalar changes to draft, requires 2-step confirm for caution, re-enables on Undo, and blocks stale baselines', async () => {
    const { withScriptFieldValue } = await import('./scriptFieldPath')
    let draftScript: ScriptDefinition = {
      name: 'Checkout HTTP',
      version: '1.0',
      protocol: 'http',
      config: {
        base_url: 'https://checkout.internal',
        http: {
          tls: { min_version: '1.2' },
          auth: { type: 'basic', password: 'SUPER_RAW_PASSWORD_MUST_NOT_SHOW' },
        },
      },
      actions: [{ name: 'Home', type: 'http_request', method: 'GET', target: '/' }],
    }

    mockAgentApi.sendAIAgentChat.mockResolvedValue({
      reply: 'Upgrade minimum TLS and swap credential to a secret ref.',
      provider: 'anthropic',
      model: 'claude-sonnet-4-5',
      proposals: [
        {
          path: 'config.http.tls.min_version',
          label: 'Minimum TLS version',
          baseline_value: '1.2',
          proposed_value: '1.3',
          reason: 'Require TLS 1.3.',
        },
        {
          path: 'config.http.tls.insecure_skip_verify',
          label: 'Skip server certificate verification',
          baseline_value: null,
          proposed_value: true,
          reason: 'Test self-signed target.',
          caution: true,
          caution_reason: 'Disables TLS certificate chain and hostname verification.',
        },
        {
          path: 'config.http.auth.password',
          label: 'Authentication password',
          baseline_value: null,
          proposed_value: '{{secret.API_PASS}}',
          reason: 'Avoid plaintext credential in script.',
        },
      ],
    })

    const onUpdateField = vi.fn((path: string, value: unknown) => {
      draftScript = withScriptFieldValue(draftScript, path, value)
    })

    const renderSidebar = async () => {
      await act(async () => {
        root.render(
          <ScriptRuntimeSettingsSidebar
            activeTab="agent"
            onSelectTab={vi.fn()}
            onUpdateField={onUpdateField}
            activeSection="http"
            activeGroupId="security_proxy_auth"
            script={draftScript}
            scriptId="script-proposals"
            projectId="proj-1"
            selectedFieldPath="config.http.tls.min_version"
          />,
        )
        await Promise.resolve()
        await Promise.resolve()
      })
    }

    await renderSidebar()

    const composer = container.querySelector('textarea[aria-label="Ask the AI agent about runtime settings"]') as HTMLTextAreaElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
    await act(async () => {
      nativeSetter?.call(composer, 'Harden TLS and secret handling')
      composer.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const form = container.querySelector('form.runtime-agent-composer') as HTMLFormElement
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })

    const cards = Array.from(container.querySelectorAll('[data-testid="runtime-agent-proposal-card"]'))
    expect(cards).toHaveLength(3)
    expect(container.textContent).not.toContain('SUPER_RAW_PASSWORD_MUST_NOT_SHOW')

    const passwordCard = container.querySelector('[data-proposal-path="config.http.auth.password"]') as HTMLElement
    expect(passwordCard.textContent).toContain('Configured → {{secret.API_PASS}}')

    // Normal proposal: 1-click Apply updates draft and marks card Applied.
    const tlsCard = container.querySelector('[data-proposal-path="config.http.tls.min_version"]') as HTMLElement
    expect(tlsCard.textContent).toContain('1.2 → 1.3')
    const tlsApply = tlsCard.querySelector('button') as HTMLButtonElement
    expect(tlsApply.textContent).toBe('Apply to draft')
    await act(async () => {
      tlsApply.click()
    })
    expect(onUpdateField).toHaveBeenCalledWith('config.http.tls.min_version', '1.3')
    await renderSidebar()
    expect(container.querySelector('[data-proposal-path="config.http.tls.min_version"] [data-testid="runtime-agent-proposal-applied"]')?.textContent).toBe('Applied')

    // Simulating Undo reverts live value back to 1.2 and re-enables Apply to draft.
    draftScript = withScriptFieldValue(draftScript, 'config.http.tls.min_version', '1.2')
    await renderSidebar()
    expect(container.querySelector('[data-proposal-path="config.http.tls.min_version"] button')?.textContent).toBe('Apply to draft')

    // Simulating a manual edit to 1.1 marks the proposal stale and blocks Apply.
    draftScript = withScriptFieldValue(draftScript, 'config.http.tls.min_version', '1.1')
    await renderSidebar()
    const staleCard = container.querySelector('[data-proposal-path="config.http.tls.min_version"]') as HTMLElement
    expect(staleCard.querySelector('[data-testid="runtime-agent-proposal-stale"]')?.textContent).toContain('Field changed since this reply')
    expect(staleCard.querySelector('button')).toBeNull()

    // Caution proposal requires 2-step Confirm apply (Cancel aborts cleanly).
    const cautionCard = container.querySelector('[data-proposal-path="config.http.tls.insecure_skip_verify"]') as HTMLElement
    expect(cautionCard.querySelector('[data-testid="runtime-agent-proposal-caution"]')?.textContent).toContain('Disables TLS certificate chain')
    const initialCalls = onUpdateField.mock.calls.length
    await act(async () => {
      (cautionCard.querySelector('button') as HTMLButtonElement).click()
    })
    expect(onUpdateField).toHaveBeenCalledTimes(initialCalls)
    const cautionButtons = Array.from(container.querySelectorAll('[data-proposal-path="config.http.tls.insecure_skip_verify"] button'))
    expect(cautionButtons.map(b => b.textContent)).toEqual(['Confirm apply', 'Cancel'])

    await act(async () => {
      (cautionButtons[1] as HTMLButtonElement).click()
    })
    expect(onUpdateField).toHaveBeenCalledTimes(initialCalls)

    await act(async () => {
      (container.querySelector('[data-proposal-path="config.http.tls.insecure_skip_verify"] button') as HTMLButtonElement).click()
    })
    const confirmBtn = Array.from(container.querySelectorAll('[data-proposal-path="config.http.tls.insecure_skip_verify"] button')).find(b => b.textContent === 'Confirm apply') as HTMLButtonElement
    await act(async () => {
      confirmBtn.click()
    })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.http.tls.insecure_skip_verify', true)
  })

  it('uses surface-specific read-only permission copy and explains blocked draft edits', async () => {
    const { RuntimeSettingsAgentPanel } = await import('./RuntimeSettingsAgentPanel')
    mockAgentApi.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'proj-1',
      domain_id: 'dom-1',
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: false }] },
      ],
    })

    await act(async () => {
      root.render(
        <RuntimeSettingsAgentPanel
          active
          script={baseScript}
          projectId="proj-1"
          pageContext={{ workspace: 'author', active_tab: 'action-list' }}
        />,
      )
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    expect(container.querySelector('[data-testid="runtime-agent-readonly-notice"]')?.textContent).toContain(
      'Project editor permission is required to send script questions to the AI agent.',
    )

    mockAgentApi.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'proj-1',
      domain_id: 'dom-1',
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: true }] },
      ],
    })
    mockAgentApi.sendAIAgentChat.mockResolvedValueOnce({
      reply: 'Suggested TLS setting.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      proposals: [
        {
          path: 'config.http.tls.min_version',
          label: 'Minimum TLS version',
          baseline_value: '1.2',
          proposed_value: '1.3',
          reason: 'Require TLS 1.3.',
        },
      ],
    })

    await act(async () => {
      root.render(
        <RuntimeSettingsAgentPanel
          active
          script={baseScript}
          scriptId="script-blocked"
          projectId="proj-2"
          pageContext={{ workspace: 'author', active_tab: 'source' }}
          draftEditBlockedReason="Apply or reset your DSL changes before applying agent proposals to the script draft."
        />,
      )
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Ask the AI agent"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
      setter.call(textarea, 'Check TLS')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      container.querySelector('form.runtime-agent-composer')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    expect(container.querySelector('[data-testid="runtime-agent-proposal-blocked"]')?.textContent).toContain(
      'Apply or reset your DSL changes',
    )
    expect(container.querySelector('[data-testid="runtime-agent-proposal-card"] button')).toBeNull()
  })

  it('renders DebugRuntimeConfigHelpPanel provenance chips and effective Debug values across layers', async () => {
    const { DebugRuntimeConfigHelpPanel } = await import('./ScriptRuntimeSettingsSidebar')
    const scriptWithConfig: ScriptDefinition = {
      ...baseScript,
      config: {
        ...baseScript.config,
        http: {
          connect_timeout_ms: 15000,
          tls: { min_version: '1.2' },
        },
        browser_emulation: {
          mode: 'specific',
          browser_type: 'Chrome',
          browser_version: '125',
        },
      },
    }

    const renderDebugHelp = async (
      selectedFieldPath: string,
      replayOptions: {
        ignoreThinkTime: boolean
        afterFailure: 'test-run' | 'continue' | 'stop'
        logLevel: 'info'
        runtimeOverrides: DebugSessionOverrideDraft | undefined
      } = {
        ignoreThinkTime: true,
        afterFailure: 'test-run',
        logLevel: 'info',
        runtimeOverrides: setSessionOverride(undefined, 'http.tls.min_version', '1.3'),
      },
    ) => {
      await act(async () => {
        root.render(
          <DebugRuntimeConfigHelpPanel
            script={scriptWithConfig}
            replayOptions={replayOptions}
            selectedFieldPath={selectedFieldPath}
            onAskAgent={vi.fn()}
          />,
        )
      })
      await flushLazyHelp()
    }

    await renderDebugHelp('config.http.tls.min_version')
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1.3')

    await renderDebugHelp('config.http.connect_timeout_ms')
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Script value')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('15000 ms')

    await renderDebugHelp('config.http.request_timeout_ms')
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Engine default')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('Unset (uses default)')

    await renderDebugHelp('config.think_time.ignore')
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Debug option')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('Enabled')

    await renderDebugHelp('config.pacing.delay_ms')
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Debug skipped')
    expect(container.querySelector('[data-testid="runtime-help-provenance-note"]')?.textContent).toContain('Skipped in single-VUser debug replay')

    await renderDebugHelp(
      'config.http.default_headers',
      {
        ignoreThinkTime: false,
        afterFailure: 'test-run',
        logLevel: 'info',
        runtimeOverrides: setSessionOverride(undefined, 'http.default_headers.X-Debug', 'trace'),
      },
    )
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1 key')

    await renderDebugHelp(
      'config.kafka.properties',
      {
        ignoreThinkTime: false,
        afterFailure: 'test-run',
        logLevel: 'info',
        runtimeOverrides: setSessionOverride(undefined, 'kafka.properties.request.timeout.ms', '5000'),
      },
    )
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1 key')

    await renderDebugHelp(
      'config.soap.namespaces',
      {
        ignoreThinkTime: false,
        afterFailure: 'test-run',
        logLevel: 'info',
        runtimeOverrides: setSessionOverride(undefined, 'soap.namespaces.ord', 'https://orders.example.test'),
      },
    )
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1 key')

    // Dotted flat map keys stay intact (2 distinct keys for soap.namespaces) and __proto__ does not pollute Object.prototype.
    await renderDebugHelp(
      'config.soap.namespaces',
      {
        ignoreThinkTime: false,
        afterFailure: 'test-run',
        logLevel: 'info',
        runtimeOverrides: setSessionOverride(
          setSessionOverride(undefined, 'soap.namespaces.ord', 'https://orders.example.test'),
          'soap.namespaces.ord.v1',
          'https://orders.example.test/v1',
        ),
      },
    )
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('2 keys')

    const appiumOverrides = setSessionOverride(
      setSessionOverride(undefined, 'appium.capabilities.appium:device.name', 'Pixel 8'),
      'appium.capabilities.__proto__',
      'ignored',
    )
    await renderDebugHelp('config.appium.capabilities', {
      ignoreThinkTime: false,
      afterFailure: 'test-run',
      logLevel: 'info',
      runtimeOverrides: appiumOverrides,
    })
    expect(({} as Record<string, unknown>).polluted).toBeUndefined()
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1 key')
  })

  it('supports Apply to session, caution 2-step confirm, replaying disable, and non-overridable explanations in Debug agent mode', async () => {
    const { RuntimeSettingsAgentPanel } = await import('./RuntimeSettingsAgentPanel')
    mockAgentApi.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'proj-1',
      domain_id: 'dom-1',
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: true }] },
      ],
    })
    mockAgentApi.sendAIAgentChat.mockResolvedValueOnce({
      reply: 'Tune TLS, retry safety, think time, pacing, User-Agent, and evidence redaction.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      proposals: [
        {
          path: 'config.http.tls.min_version',
          label: 'Minimum TLS version',
          baseline_value: '1.2',
          proposed_value: '1.3',
          reason: 'Prefer TLS 1.3.',
        },
        {
          path: 'config.http.tls.insecure_skip_verify',
          label: 'Allow insecure TLS certificates',
          baseline_value: false,
          proposed_value: true,
          reason: 'Lab cert bypass.',
          caution: true,
          caution_reason: 'Disables TLS certificate verification.',
        },
        {
          path: 'config.think_time.ignore',
          label: 'Ignore think time',
          baseline_value: false,
          proposed_value: true,
          reason: 'Speed up replay.',
        },
        {
          path: 'config.pacing.delay_ms',
          label: 'Pacing delay (ms)',
          baseline_value: 0,
          proposed_value: 250,
          reason: 'Steady pace.',
        },
        {
          path: 'config.http.user_agent',
          label: 'User-Agent header',
          baseline_value: '',
          proposed_value: 'CustomAgent/1.0',
          reason: 'Override UA.',
        },
        {
          path: 'config.think_time.force',
          label: 'Force exact think time',
          baseline_value: false,
          proposed_value: true,
          reason: 'Force think time for draft only.',
        },
      ],
    })

    const debugScript: ScriptDefinition = {
      ...baseScript,
      config: {
        ...baseScript.config,
        http: { tls: { min_version: '1.2' } },
        browser_emulation: { mode: 'specific', browser_type: 'Chrome' },
      },
    }
    const onApplySessionOverride = vi.fn()
    const onUpdateField = vi.fn()

    function DebugAgentHarness({ replaying = false }: { replaying?: boolean }) {
      const [overrides, setOverrides] = useState<DebugSessionOverrideDraft | undefined>(undefined)
      return (
        <RuntimeSettingsAgentPanel
          active
          workspaceMode="debug"
          replaying={replaying}
          sessionOverrides={overrides}
          onApplySessionOverride={(path, value) => {
            onApplySessionOverride(path, value)
            setOverrides(prev => setSessionOverride(prev, path, value))
          }}
          onUpdateField={onUpdateField}
          script={debugScript}
          scriptId="script-debug-agent"
          projectId="proj-1"
          pageContext={{ workspace: 'debug', active_tab: 'runtime-settings' }}
        />
      )
    }

    await act(async () => {
      root.render(<DebugAgentHarness />)
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Ask the AI agent about runtime settings"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
      setter.call(textarea, 'Review debug runtime settings')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      container.querySelector('form.runtime-agent-composer')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    expect(container.textContent).toContain('Debug runtime config & session overrides · credentials and hostnames removed')

    const tlsCard = container.querySelector('[data-proposal-path="config.http.tls.min_version"]')!
    const tlsButtons = Array.from(tlsCard.querySelectorAll('button'))
    expect(tlsButtons.map(b => b.textContent?.trim())).toEqual(['Apply to session', 'Apply to draft'])
    expect(tlsButtons[0].getAttribute('aria-describedby')).toBeTruthy()
    await act(async () => { tlsButtons[0].click() })
    expect(onApplySessionOverride).toHaveBeenCalledWith('http.tls.min_version', '1.3')
    expect(onUpdateField).not.toHaveBeenCalled()
    expect(tlsCard.querySelector('[data-testid="runtime-agent-proposal-applied"]')?.textContent).toBe('Applied to session')

    // Non-overridable proposals explain why Apply to session is unavailable and offer draft-only when applicable.
    expect(container.querySelector('[data-proposal-path="config.think_time.ignore"] [data-testid="runtime-agent-proposal-session-note"]')?.textContent).toContain('Ignore think time')
    expect(container.querySelector('[data-proposal-path="config.pacing.delay_ms"] [data-testid="runtime-agent-proposal-session-note"]')?.textContent).toContain('Skipped in single-VUser debug replay')
    expect(container.querySelector('[data-proposal-path="config.http.user_agent"] [data-testid="runtime-agent-proposal-session-note"]')?.textContent).toContain('Browser emulation')
    expect(container.querySelector('[data-proposal-path="config.think_time.force"] [data-testid="runtime-agent-proposal-session-note"]')?.textContent).toContain('Script-level setting')

    // While replaying, Apply to session is disabled while Apply to draft stays interactive.
    await act(async () => {
      root.render(<DebugAgentHarness replaying />)
      await Promise.resolve()
    })
    const cautionSessionBtnDuringReplay = Array.from(
      container.querySelector('[data-proposal-path="config.http.tls.insecure_skip_verify"]')!.querySelectorAll('button'),
    ).find(b => b.textContent === 'Apply to session') as HTMLButtonElement
    const cautionDraftBtnDuringReplay = Array.from(
      container.querySelector('[data-proposal-path="config.http.tls.insecure_skip_verify"]')!.querySelectorAll('button'),
    ).find(b => b.textContent === 'Apply to draft') as HTMLButtonElement
    expect(cautionSessionBtnDuringReplay.disabled).toBe(true)
    expect(cautionDraftBtnDuringReplay.disabled).toBe(false)

    // Once replay ends, caution proposal requires 2-step Confirm apply for Apply to session.
    await act(async () => {
      root.render(<DebugAgentHarness replaying={false} />)
      await Promise.resolve()
    })
    const cautionCard = container.querySelector('[data-proposal-path="config.http.tls.insecure_skip_verify"]')!
    await act(async () => {
      Array.from(cautionCard.querySelectorAll('button')).find(b => b.textContent === 'Apply to session')!.click()
    })
    expect(onApplySessionOverride).toHaveBeenCalledTimes(1)
    await act(async () => {
      Array.from(cautionCard.querySelectorAll('button')).find(b => b.textContent === 'Confirm apply')!.click()
    })
    expect(onApplySessionOverride).toHaveBeenCalledWith('http.tls.insecure_skip_verify', true)
  })

  it('handles proposed_value: null in Debug differently for explicit script values vs unset drafts', async () => {
    const { RuntimeSettingsAgentPanel } = await import('./RuntimeSettingsAgentPanel')
    mockAgentApi.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'proj-1',
      domain_id: 'dom-1',
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: true }] },
      ],
    })
    mockAgentApi.sendAIAgentChat.mockResolvedValueOnce({
      reply: 'Unset keep_alive and cookies_enabled back to engine defaults.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      proposals: [
        {
          path: 'config.http.keep_alive',
          label: 'Keep-Alive connections',
          baseline_value: false,
          proposed_value: null,
          reason: 'Reset to default connection pooling.',
        },
        {
          path: 'config.http.cookies_enabled',
          label: 'Enable cookie jar',
          baseline_value: false,
          proposed_value: null,
          reason: 'Clear session override to restore default.',
        },
      ],
    })

    const onApplySessionOverride = vi.fn()
    const onUpdateField = vi.fn()

    function NullableHarness() {
      const [overrides, setOverrides] = useState<DebugSessionOverrideDraft | undefined>(() => setSessionOverride(
        setSessionOverride(undefined, 'http.keep_alive', true),
        'http.cookies_enabled',
        false,
      ))
      const [draft, setDraft] = useState<ScriptDefinition>({
        ...baseScript,
        config: {
          ...baseScript.config,
          // Explicit draft value blocks Apply to session for null (resetting falls back to false);
          // http.cookies_enabled stays unset so Apply to session cleanly clears the session override.
          http: { keep_alive: false },
        },
      })
      return (
        <RuntimeSettingsAgentPanel
          active
          workspaceMode="debug"
          sessionOverrides={overrides}
          onApplySessionOverride={(path, value) => {
            onApplySessionOverride(path, value)
            setOverrides(prev => (value === undefined ? resetSessionOverride(prev, path) : setSessionOverride(prev, path, value)))
          }}
          onUpdateField={(path, value) => {
            onUpdateField(path, value)
            if (path === 'config.http.keep_alive') {
              setDraft(prev => ({
                ...prev,
                config: { ...prev.config, http: { ...prev.config.http, keep_alive: value as boolean | undefined } },
              }))
            }
          }}
          script={draft}
          scriptId="script-nullable"
          projectId="proj-1"
          pageContext={{ workspace: 'debug', active_tab: 'runtime-settings' }}
        />
      )
    }

    await act(async () => {
      root.render(<NullableHarness />)
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Ask the AI agent about runtime settings"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
      setter.call(textarea, 'Reset both settings')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      container.querySelector('form.runtime-agent-composer')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const keepAliveCard = container.querySelector('[data-proposal-path="config.http.keep_alive"]')!
    expect(Array.from(keepAliveCard.querySelectorAll('button')).map(b => b.textContent?.trim())).toEqual(['Apply to draft'])
    expect(keepAliveCard.querySelector('[data-testid="runtime-agent-proposal-session-note"]')?.textContent).toContain('falls back to the script value')

    const cookiesCard = container.querySelector('[data-proposal-path="config.http.cookies_enabled"]')!
    const cookiesSessionBtn = Array.from(cookiesCard.querySelectorAll('button')).find(b => b.textContent === 'Apply to session')!
    await act(async () => { cookiesSessionBtn.click() })
    expect(onApplySessionOverride).toHaveBeenCalledWith('http.cookies_enabled', undefined)
    expect(cookiesCard.querySelector('[data-testid="runtime-agent-proposal-applied"]')?.textContent).toBe('Applied to session')
    expect(onUpdateField).not.toHaveBeenCalled()
  })

  it('shows rich contextual help for script protocol, version, newly documented enum settings, and imported_source section', async () => {
    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={baseScript}
          selectedFieldPath="protocol"
          activeTab="help"
          onSelectTab={vi.fn()}
          onClearSelection={vi.fn()}
          onAskAgentAboutSetting={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-field-help"]')?.textContent).toContain('script.protocol')
    expect(container.querySelector('[data-testid="runtime-help-option-http"]')?.getAttribute('data-current')).toBe('true')

    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={{ ...baseScript, config: { ...baseScript.config, http: { ip_version: 'ipv4' } } }}
          selectedFieldPath="config.http.ip_version"
          activeTab="help"
          onSelectTab={vi.fn()}
          onClearSelection={vi.fn()}
          onAskAgentAboutSetting={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-help-option-ipv4"]')?.getAttribute('data-current')).toBe('true')
    expect(container.querySelector('[data-testid="runtime-help-option-ipv4"]')?.textContent).toContain('Forces IPv4')

    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={baseScript}
          activeSection="imported_source"
          activeTab="help"
          parityEntries={[{ area: 'http', id: 'legacy_header', status: 'preserved' }]}
          paritySummary="1 imported entry"
          onSelectTab={vi.fn()}
          onAskAgentAboutSetting={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="runtime-help-overview"]')?.textContent).toContain('Imported source settings')
  })

  it('focusing Protocol or Version inside ScriptRuntimeSettingsTargetSection selects protocol/version help', async () => {
    const onSelectField = vi.fn()
    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsView
          activeHTTPTransportTab="request_defaults"
          activeSection="script_config"
          canEditProtocol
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
    const protocolSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Protocol"]')!
    await act(async () => {
      protocolSelect.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    })
    expect(onSelectField).toHaveBeenCalledWith('protocol')
  })

  it('switches overview between Guide and Configured (N), masks sensitive values, filters, and inspects on click', async () => {
    const onSelectField = vi.fn()
    const configuredScript: ScriptDefinition = {
      ...baseScript,
      config: {
        base_url: 'https://checkout.example.test',
        http: {
          request_timeout_ms: 4200,
          proxy: { password: 'top-secret-password' },
        },
      },
    }
    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={{ ...configuredScript, config: { base_url: '' } }}
          activeTab="help"
          onSelectTab={vi.fn()}
          onSelectField={onSelectField}
          onAskAgentAboutSetting={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()

    const configuredBtnEmpty = container.querySelector<HTMLButtonElement>('[data-testid="runtime-help-view-configured"]')!
    expect(configuredBtnEmpty.textContent).toBe('Configured (0)')
    await act(async () => { configuredBtnEmpty.click() })
    expect(container.querySelector('[data-testid="runtime-configured-summary"]')?.textContent).toContain('No runtime settings override engine defaults yet.')

    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={configuredScript}
          activeTab="help"
          onSelectTab={vi.fn()}
          onSelectField={onSelectField}
          onAskAgentAboutSetting={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()
    const configuredBtn = container.querySelector<HTMLButtonElement>('[data-testid="runtime-help-view-configured"]')!
    expect(configuredBtn.textContent).toBe('Configured (3)')
    const summaryText = container.querySelector('[data-testid="runtime-configured-summary"]')?.textContent || ''
    expect(summaryText).toContain('4200 ms')
    expect(summaryText).toContain('Set')
    expect(summaryText).not.toContain('top-secret-password')

    const filterInput = container.querySelector<HTMLInputElement>('input[aria-label="Filter configured settings"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(filterInput, 'timeout')
      filterInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const visibleButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="runtime-configured-summary"] .runtime-configured-link'))
    expect(visibleButtons.map(b => b.textContent)).toEqual(['Request timeout (ms)'])
    await act(async () => { visibleButtons[0].click() })
    expect(onSelectField).toHaveBeenCalledWith('config.http.request_timeout_ms')

    const guideBtn = container.querySelector<HTMLButtonElement>('[data-testid="runtime-help-view-guide"]')!
    await act(async () => { guideBtn.click() })
    expect(container.querySelector('[data-testid="runtime-help-overview"]')).toBeTruthy()
  })

  it('includes active Debug replayOptions in DebugRuntimeConfigHelpPanel Configured (N) overview', async () => {
    const { DebugRuntimeConfigHelpPanel } = await import('./ScriptRuntimeSettingsSidebar')
    const onSelectField = vi.fn()
    await act(async () => {
      root.render(
        <DebugRuntimeConfigHelpPanel
          script={baseScript}
          replayOptions={{
            ignoreThinkTime: true,
            afterFailure: 'test-run',
            logLevel: 'info',
            runtimeOverrides: setSessionOverride(undefined, 'http.request_timeout_ms', 9100),
          }}
          onSelectField={onSelectField}
          onAskAgent={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()

    const configuredBtn = container.querySelector<HTMLButtonElement>('[data-testid="runtime-help-view-configured"]')!
    expect(configuredBtn.textContent).toBe('Configured (3)')
    await act(async () => { configuredBtn.click() })
    const summaryText = container.querySelector('[data-testid="runtime-configured-summary"]')?.textContent || ''
    expect(summaryText).toContain('9100 ms')
    expect(summaryText).toContain('Enabled')

    // Multi-VUser pacing overrides in DebugRuntimeConfigHelpPanel and RuntimeSettingsAgentPanel.
    const { setSessionOverride: setOverride } = await import('./debugSessionOverrides')
    const pacingOverrides = setOverride(setOverride(undefined, 'pacing.type', 'fixed_delay', true), 'pacing.delay_ms', 500, true)
    await act(async () => {
      root.render(
        <DebugRuntimeConfigHelpPanel
          script={baseScript}
          replayOptions={{
            ignoreThinkTime: false,
            afterFailure: 'test-run',
            logLevel: 'info',
            runtimeOverrides: pacingOverrides,
          }}
          multiVUser={true}
          selectedFieldPath="config.pacing.delay_ms"
          onAskAgent={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('500 ms')

    // In single-VUser mode, another un-overridden sibling pacing.* field still shows Debug skipped.
    await act(async () => {
      root.render(
        <DebugRuntimeConfigHelpPanel
          script={baseScript}
          replayOptions={{
            ignoreThinkTime: false,
            afterFailure: 'test-run',
            logLevel: 'info',
            runtimeOverrides: pacingOverrides,
          }}
          multiVUser={false}
          selectedFieldPath="config.pacing.interval_ms"
          onAskAgent={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Debug skipped')

    // Persisted pacing overrides do not unlock on protocols without multi-VUser debug support.
    await act(async () => {
      root.render(
        <DebugRuntimeConfigHelpPanel
          script={{ ...baseScript, protocol: 'browser' }}
          replayOptions={{
            ignoreThinkTime: false,
            afterFailure: 'test-run',
            logLevel: 'info',
            runtimeOverrides: pacingOverrides,
          }}
          selectedFieldPath="config.pacing.delay_ms"
          onAskAgent={vi.fn()}
        />,
      )
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Debug skipped')

    const { RuntimeSettingsAgentPanel } = await import('./RuntimeSettingsAgentPanel')
    mockAgentApi.sendAIAgentChat.mockResolvedValueOnce({
      reply: 'Add a pacing delay for concurrency trials.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      proposals: [{
        path: 'config.pacing.delay_ms',
        label: 'Pacing delay (ms)',
        baseline_value: null,
        proposed_value: 250,
        reason: 'Space iterations cleanly under multi-VUser load.',
      }],
    })
    const onApplySessionOverride = vi.fn()
    await act(async () => {
      root.render(
        <RuntimeSettingsAgentPanel
          active
          workspaceMode="debug"
          script={baseScript}
          scriptId="script-pacing"
          projectId="proj-1"
          multiVUserSessionOverrides={true}
          onApplySessionOverride={onApplySessionOverride}
        />,
      )
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    const composer = container.querySelector('textarea[aria-label="Ask the AI agent about runtime settings"]') as HTMLTextAreaElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
    await act(async () => {
      nativeSetter?.call(composer, 'How should we pace multi-VUser debug?')
      composer.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const form = container.querySelector('form.runtime-agent-composer') as HTMLFormElement
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })
    const applySessionBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Apply to session')
    expect(applySessionBtn).toBeTruthy()
    await act(async () => { applySessionBtn!.click() })
    expect(onApplySessionOverride).toHaveBeenCalledWith('pacing.delay_ms', 250)
  })

  it('formats enum labels in focused Help cards and Agent proposal value diffs', async () => {
    await act(async () => {
      root.render(
        <ScriptRuntimeSettingsSidebar
          script={{
            ...baseScript,
            config: {
              ...baseScript.config,
              error_handling: { retry_backoff: 'retry_after' },
            },
          }}
          selectedFieldPath="config.error_handling.retry_backoff"
        />,
      )
    })
    await flushLazyHelp()
    expect(container.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('Server Retry-After')
    expect(container.querySelector('[data-testid="runtime-help-option-retry_after"] strong')?.textContent).toBe('Server Retry-After')

    const { RuntimeSettingsAgentPanel } = await import('./RuntimeSettingsAgentPanel')
    mockAgentApi.sendAIAgentChat.mockResolvedValueOnce({
      reply: 'Use exponential backoff instead of Retry-After.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      proposals: [
        {
          path: 'config.error_handling.retry_backoff',
          label: 'Retry backoff',
          baseline_value: 'retry_after',
          proposed_value: 'exponential',
          reason: 'Avoid thundering herd retries.',
        },
      ],
      usage: { total_tokens: 45 },
    })
    await act(async () => {
      root.render(
        <RuntimeSettingsAgentPanel
          active
          workspaceMode="author"
          script={{
            ...baseScript,
            config: {
              ...baseScript.config,
              error_handling: { retry_backoff: 'retry_after' },
            },
          }}
          scriptId="script-1"
          projectId="proj-1"
          onUpdateField={vi.fn()}
        />,
      )
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    const composer = container.querySelector('textarea[aria-label="Ask the AI agent about runtime settings"]') as HTMLTextAreaElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
    await act(async () => {
      nativeSetter?.call(composer, 'Should I change retry backoff?')
      composer.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const form = container.querySelector('form.runtime-agent-composer') as HTMLFormElement
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      await Promise.resolve()
    })
    const cardText = container.querySelector('[data-testid="runtime-agent-proposal-card"]')?.textContent ?? ''
    expect(cardText).toContain('Server Retry-After → Exponential')
  })
})
