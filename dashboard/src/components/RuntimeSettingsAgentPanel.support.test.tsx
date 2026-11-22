// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { AdminSupportContext, type AdminSupportContextValue } from '../hooks/AdminSupportContext'
import type { ScriptDefinition } from '../types/scripts'
import RuntimeSettingsAgentPanel from './RuntimeSettingsAgentPanel'
import type { AgentChatTurn, ScriptCompanionAgentSession } from './useScriptCompanionAgentSession'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const sampleScript: ScriptDefinition = {
  id: 'scr-companion-1',
  project_id: 'proj-companion-1',
  name: 'Checkout Flow',
  version: '1.0.0',
  protocol: 'http',
  config: { base_url: 'https://api.example' },
  actions: [{ name: 'Fetch orders', type: 'GET', target: 'https://api.example/orders' }],
}

function makeSession(overrides: Partial<ScriptCompanionAgentSession> & { composerTextValue?: string } = {}): ScriptCompanionAgentSession {
  const { composerTextValue, ...restOverrides } = overrides
  const textValue = composerTextValue ?? ''
  return {
    statusLoading: false,
    statusError: '',
    status: { enabled: true, configured: true, status_reason: 'ready', model: 'gemini-2.5-pro' },
    accessLoaded: true,
    accessResources: [
      {
        id: 'scripts_and_imports',
        name: 'Scripts',
        description: '',
        operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: true }],
      },
    ],
    turns: [],
    composerText: textValue,
    getComposerText: () => textValue,
    subscribeComposer: () => () => undefined,
    setComposerText: vi.fn(),
    sending: false,
    chatError: '',
    confirmCautionKey: null,
    setConfirmCautionKey: vi.fn(),
    activate: vi.fn(),
    retryStatus: vi.fn(),
    consumePromptSeed: () => false,
    clear: vi.fn(),
    cancelInFlight: vi.fn(async () => undefined),
    sendMessage: vi.fn(async () => undefined),
    ...restOverrides,
  }
}

function makeSupportContext(overrides: Partial<AdminSupportContextValue> = {}): AdminSupportContextValue {
  return {
    supportStatus: {
      enabled: true,
      configured: true,
      allow_agent_requests: false,
      channel_label: '#apex-admin-triage',
    },
    loadingStatus: false,
    suspended: false,
    dialogOpen: false,
    dialogPrefill: null,
    activeReplaySessionId: undefined,
    setActiveReplaySessionId: vi.fn(),
    openSupportDialog: vi.fn(),
    closeSupportDialog: vi.fn(),
    refreshSupportStatus: vi.fn(async () => undefined),
    ...overrides,
  }
}

describe('RuntimeSettingsAgentPanel admin support handoff', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('hides Ask administrator when admin support is disabled or unconfigured', async () => {
    const unconfiguredCtx = makeSupportContext({
      supportStatus: { enabled: true, configured: false, allow_agent_requests: false },
    })

    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={unconfiguredCtx}>
          <RuntimeSettingsAgentPanel active script={sampleScript} session={makeSession()} />
        </AdminSupportContext.Provider>,
      )
    })

    expect(container.querySelector('[data-testid="runtime-agent-ask-admin"]')).toBeNull()
  })

  it('renders at most one Ask administrator button across status-error, readonly, status-banner, and ready composer states', async () => {
    const openSupportDialog = vi.fn()
    const ctx = makeSupportContext({ openSupportDialog })

    // 1. statusError only
    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={ctx}>
          <RuntimeSettingsAgentPanel
            active
            script={sampleScript}
            session={makeSession({ status: null, statusError: 'Controller unreachable' })}
          />
        </AdminSupportContext.Provider>,
      )
    })
    expect(container.querySelectorAll('[data-testid="runtime-agent-ask-admin"]')).toHaveLength(1)

    // 2. statusError + non-ready status banner together -> still only 1 button (inside status-banner)!
    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={ctx}>
          <RuntimeSettingsAgentPanel
            active
            script={sampleScript}
            session={makeSession({
              status: { enabled: false, configured: false, status_reason: 'disabled_by_policy' },
              statusError: 'Transient refresh error',
            })}
          />
        </AdminSupportContext.Provider>,
      )
    })
    expect(container.querySelectorAll('[data-testid="runtime-agent-ask-admin"]')).toHaveLength(1)
    expect(container.querySelector('[data-testid="runtime-agent-status-banner"] [data-testid="runtime-agent-ask-admin"]')).not.toBeNull()

    // 3. readonly viewer (!canEditScript) + non-ready status banner + statusError -> still 1 button inside readonly notice!
    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={ctx}>
          <RuntimeSettingsAgentPanel
            active
            script={sampleScript}
            session={makeSession({
              accessResources: [],
              status: { enabled: false, configured: false, status_reason: 'disabled_by_policy' },
              statusError: 'Refresh warning',
            })}
          />
        </AdminSupportContext.Provider>,
      )
    })
    expect(container.querySelectorAll('[data-testid="runtime-agent-ask-admin"]')).toHaveLength(1)
    expect(container.querySelector('[data-testid="runtime-agent-readonly-notice"] [data-testid="runtime-agent-ask-admin"]')).not.toBeNull()

    // 4. ready composer + statusError simultaneously -> 1 button inside composer!
    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={ctx}>
          <RuntimeSettingsAgentPanel
            active
            script={sampleScript}
            session={makeSession({ statusError: 'Stale status error' })}
          />
        </AdminSupportContext.Provider>,
      )
    })
    expect(container.querySelectorAll('[data-testid="runtime-agent-ask-admin"]')).toHaveLength(1)
    expect(container.querySelector('.runtime-agent-composer [data-testid="runtime-agent-ask-admin"]')).not.toBeNull()
  })

  it('hands off source=ai_companion, capped last 6 turns, replay context, and omits draft script IDs', async () => {
    const openSupportDialog = vi.fn()
    const ctx = makeSupportContext({
      openSupportDialog,
      activeReplaySessionId: 'dbg-sess-42',
    })

    const eightTurns: AgentChatTurn[] = Array.from({ length: 8 }, (_, idx) => ({
      id: `t-${idx + 1}`,
      role: idx % 2 === 0 ? 'user' : 'assistant',
      content: `Turn ${idx + 1} content ${'x'.repeat(idx === 7 ? 1600 : 10)}`,
    }))

    // Case A: Saved script with active composer text -> uses composerText and caps to last 6 turns (<=1500 chars each).
    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={ctx}>
          <RuntimeSettingsAgentPanel
            active
            script={sampleScript}
            scriptId="scr-saved-99"
            projectId="proj-override-1"
            selectedFieldPath="http.timeout"
            session={makeSession({
              turns: eightTurns,
              composerTextValue: '  Need help tuning\nhttp.timeout for keep-alive  ',
            })}
          />
        </AdminSupportContext.Provider>,
      )
    })

    const askBtn = container.querySelector('[data-testid="runtime-agent-ask-admin"]') as HTMLButtonElement
    expect(askBtn).not.toBeNull()
    await act(async () => {
      askBtn.click()
    })

    expect(openSupportDialog).toHaveBeenCalledTimes(1)
    const firstPrefill = openSupportDialog.mock.calls[0][0]
    expect(firstPrefill).toMatchObject({
      source: 'ai_companion',
      category: 'assistance',
      projectId: 'proj-override-1',
      scriptId: 'scr-saved-99',
      replaySessionId: 'dbg-sess-42',
      title: 'Need help tuning http.timeout for keep-alive',
      description: 'Need help tuning\nhttp.timeout for keep-alive',
    })
    expect(firstPrefill.aiCompanionTurns).toHaveLength(6)
    expect(firstPrefill.aiCompanionTurns[0].content).toContain('Turn 3 content')
    expect(firstPrefill.aiCompanionTurns[5].content).toHaveLength(1500)

    // Case B: Unsaved 'draft' script (even when script.id carries an imported id) with empty composerText -> falls back to selectedFieldPath title + last user turn description, omitting unsaved scriptId and never splitting surrogate pairs!
    openSupportDialog.mockClear()
    const emojiBoundaryTurn = `${'a'.repeat(1499)}😀tail`
    await act(async () => {
      root.render(
        <AdminSupportContext.Provider value={ctx}>
          <RuntimeSettingsAgentPanel
            active
            script={sampleScript}
            scriptId="draft"
            projectId={null}
            selectedFieldPath="http.timeout"
            selectedFieldTitle="Request timeout"
            session={makeSession({
              turns: [
                { id: 'u1', role: 'user', content: 'Why did my shakeout hit 504?' },
                { id: 'a1', role: 'assistant', content: emojiBoundaryTurn },
              ],
              composerTextValue: '',
            })}
          />
        </AdminSupportContext.Provider>,
      )
    })

    const draftAskBtn = container.querySelector('[data-testid="runtime-agent-ask-admin"]') as HTMLButtonElement
    await act(async () => {
      draftAskBtn.click()
    })
    const secondPrefill = openSupportDialog.mock.calls[0][0]
    expect(secondPrefill.scriptId).toBeUndefined()
    expect(secondPrefill.projectId).toBe('proj-companion-1')
    expect(secondPrefill.title).toBe('Help with Request timeout')
    expect(secondPrefill.description).toBe('Why did my shakeout hit 504?')
    expect(secondPrefill.aiCompanionTurns[1].content).toBe('a'.repeat(1499))
  })
})
