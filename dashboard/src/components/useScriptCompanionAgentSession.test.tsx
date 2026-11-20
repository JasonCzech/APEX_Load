// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, expectTypeOf, it, vi } from 'vitest'
import type { AIAgentDebugContextInput, AIAgentPageContext } from '../hooks/api/useAIAgentApi'
import type { JsonRequestBody } from '../types/generated/openapi'
import type { ScriptDefinition } from '../types/scripts'
import { useScriptCompanionAgentSession, type ScriptCompanionAgentSession } from './useScriptCompanionAgentSession'

const mockAgentApi = vi.hoisted(() => ({
  getAIAgentStatus: vi.fn(),
  getEffectiveAccess: vi.fn(),
  sendAIAgentChat: vi.fn(),
}))

vi.mock('../hooks/api/useAIAgentApi', () => ({
  useAIAgentApi: () => mockAgentApi,
}))

type OpenAPIPageContext = NonNullable<JsonRequestBody<'handleAIAgentChat'>['page_context']>
type OpenAPIDebugContext = NonNullable<OpenAPIPageContext['debug_context']>

const sampleScript: ScriptDefinition = {
  name: 'Session Test Script',
  version: '1.0',
  protocol: 'http',
  config: { base_url: 'https://shop.internal' },
  actions: [],
}

describe('useScriptCompanionAgentSession', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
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
      project_id: 'p1',
      resources: [],
    })
    mockAgentApi.sendAIAgentChat.mockReset()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('keeps frontend AIAgentDebugContextInput and AIAgentPageContext aligned with OpenAPI schemas', () => {
    expectTypeOf<keyof AIAgentDebugContextInput>().toEqualTypeOf<keyof OpenAPIDebugContext>()
    expectTypeOf<keyof AIAgentPageContext>().toEqualTypeOf<keyof OpenAPIPageContext>()
  })

  it('ignores concurrent sendMessage calls before re-render and keeps sending true until active request finishes', async () => {
    let sessionRef: ScriptCompanionAgentSession | null = null
    let resolveChat!: (value: unknown) => void
    mockAgentApi.sendAIAgentChat.mockImplementationOnce(() => new Promise(resolve => {
      resolveChat = resolve
    }))

    function Harness() {
      const session = useScriptCompanionAgentSession('script-1', 'p1')
      sessionRef = session
      return null
    }

    act(() => {
      root.render(<Harness />)
    })

    act(() => {
      sessionRef!.setComposerText('First question')
    })

    let firstPromise: Promise<void>
    let secondPromise: Promise<void>
    act(() => {
      firstPromise = sessionRef!.sendMessage({ script: sampleScript, scriptId: 'script-1', composerReady: true })
      secondPromise = sessionRef!.sendMessage({ script: sampleScript, scriptId: 'script-1', composerReady: true })
    })

    expect(mockAgentApi.sendAIAgentChat).toHaveBeenCalledTimes(1)
    expect(sessionRef!.sending).toBe(true)
    expect(sessionRef!.turns).toHaveLength(1)

    await act(async () => {
      resolveChat({
        reply: 'Answer',
        provider: 'openai_compatible',
        model: 'gpt-4o-mini',
      })
      await Promise.all([firstPromise!, secondPromise!])
    })

    expect(sessionRef!.sending).toBe(false)
    expect(sessionRef!.turns).toHaveLength(2)
  })

  it('keeps earlier turns in history after an assistant reply over 4000 bytes, sending its UTF-8-safe opening', async () => {
    let sessionRef: ScriptCompanionAgentSession | null = null
    // A 5 KB model reply (the server does not cap replies), ending in
    // multi-byte characters straddling the 4000-byte limit.
    const longReply = 'A'.repeat(3998) + 'é'.repeat(600)
    mockAgentApi.sendAIAgentChat
      .mockResolvedValueOnce({ reply: longReply, provider: 'openai_compatible', model: 'm' })
      .mockResolvedValueOnce({ reply: 'second answer', provider: 'openai_compatible', model: 'm' })

    function Harness() {
      sessionRef = useScriptCompanionAgentSession('script-1', 'p1')
      return null
    }
    act(() => {
      root.render(<Harness />)
    })

    act(() => {
      sessionRef!.setComposerText('Explain the TLS settings and their trade-offs')
    })
    await act(async () => {
      await sessionRef!.sendMessage({ script: sampleScript, scriptId: 'script-1', composerReady: true })
    })
    expect(sessionRef!.turns).toHaveLength(2)

    act(() => {
      sessionRef!.setComposerText('Which of those should I change for staging?')
    })
    await act(async () => {
      await sessionRef!.sendMessage({ script: sampleScript, scriptId: 'script-1', composerReady: true })
    })

    expect(mockAgentApi.sendAIAgentChat).toHaveBeenCalledTimes(2)
    const secondRequest = mockAgentApi.sendAIAgentChat.mock.calls[1][0] as {
      history: Array<{ role: string; content: string }>
    }
    expect(secondRequest.history).toHaveLength(2)
    expect(secondRequest.history[0]).toEqual({ role: 'user', content: 'Explain the TLS settings and their trade-offs' })
    // 3998 one-byte characters and one two-byte character: 4000 bytes, no split character.
    expect(secondRequest.history[1]).toEqual({ role: 'assistant', content: 'A'.repeat(3998) + 'é' })
    expect(new TextEncoder().encode(secondRequest.history[1].content).length).toBe(4000)
  })

  it('refuses a message over 4000 bytes before sending, and keeps it out of the conversation', async () => {
    let sessionRef: ScriptCompanionAgentSession | null = null
    mockAgentApi.sendAIAgentChat.mockResolvedValue({ reply: 'ok', provider: 'openai_compatible', model: 'm' })
    function Harness() {
      sessionRef = useScriptCompanionAgentSession('script-1', 'p1')
      return null
    }
    act(() => {
      root.render(<Harness />)
    })

    // 2000 characters, 6000 bytes: within the composer's character limit.
    const wide = '日'.repeat(2000)
    act(() => {
      sessionRef!.setComposerText(wide)
    })
    await act(async () => {
      await sessionRef!.sendMessage({ script: sampleScript, scriptId: 'script-1', composerReady: true })
    })
    expect(mockAgentApi.sendAIAgentChat).not.toHaveBeenCalled()
    expect(sessionRef!.turns).toHaveLength(0)
    expect(sessionRef!.chatError).toContain('at most 4000 bytes')
    expect(sessionRef!.getComposerText()).toBe(wide)
  })

  it('notifies subscribeComposer listeners without re-rendering the parent hook host', () => {
    let sessionRef: ScriptCompanionAgentSession | null = null
    let renderCount = 0

    function Harness() {
      renderCount += 1
      const session = useScriptCompanionAgentSession('script-1', 'p1')
      sessionRef = session
      return null
    }

    act(() => {
      root.render(<Harness />)
    })

    const initialRenders = renderCount
    const listener = vi.fn()
    const unsubscribe = sessionRef!.subscribeComposer(listener)

    act(() => {
      sessionRef!.setComposerText('hello')
    })

    expect(listener).toHaveBeenCalledTimes(1)
    expect(sessionRef!.getComposerText()).toBe('hello')
    expect(sessionRef!.composerText).toBe('hello')
    expect(renderCount).toBe(initialRenders)

    unsubscribe()
  })
})
