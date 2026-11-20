import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import {
  useAIAgentApi,
  type AIAgentChatHistoryMessage,
  type AIAgentPageContext,
  type AIAgentSettingProposal,
  type AIAgentStatusResponse,
  type AIAgentTokenUsage,
} from '../hooks/api/useAIAgentApi'
import type { DashboardAuthEffectiveAccessResource } from '../types/auth'
import type { ScriptDefinition } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { readConfigValueAtPath } from './scriptFieldPath'
import type { RuntimeAgentPromptSeed } from './useRuntimeSettingsCompanionState'

export interface AgentTurnProposal extends AIAgentSettingProposal {
  localBaselineValue?: unknown
}

export interface AgentChatTurn {
  id: string
  role: 'user' | 'assistant'
  content: string
  model?: string
  usage?: AIAgentTokenUsage
  proposals?: AgentTurnProposal[]
}

export const AGENT_MAX_MESSAGE_CHARS = 4000
// The server's limits count UTF-8 bytes: 4000 per message (history turns
// included) and 32 KiB of history, which this stays under.
export const AGENT_MAX_MESSAGE_BYTES = 4000
const MAX_HISTORY_TURNS = 20
const MAX_HISTORY_BYTES = 30_000

const utf8Encoder = typeof TextEncoder !== 'undefined' ? new TextEncoder() : null

/** The UTF-8 length of a message, as the server measures it. */
export function agentMessageByteLength(text: string): number {
  if (utf8Encoder) return utf8Encoder.encode(text).length
  let bytes = 0
  for (const char of text) {
    const code = char.codePointAt(0) || 0
    bytes += code < 0x80 ? 1 : code < 0x800 ? 2 : code < 0x10000 ? 3 : 4
  }
  return bytes
}

// The longest prefix of `text` within `maxBytes` UTF-8 bytes, never cutting a
// character (or a surrogate pair) in two.
function utf8Prefix(text: string, maxBytes: number): string {
  let bytes = 0
  let end = 0
  for (const char of text) {
    const size = agentMessageByteLength(char)
    if (bytes + size > maxBytes) break
    bytes += size
    end += char.length
  }
  return text.slice(0, end)
}

function boundAgentHistory(turns: AgentChatTurn[]): AIAgentChatHistoryMessage[] {
  const kept: AIAgentChatHistoryMessage[] = []
  let totalBytes = 0

  for (let i = turns.length - 1; i >= 0 && kept.length < MAX_HISTORY_TURNS; i -= 1) {
    let content = turns[i].content.trim()
    if (!content) continue
    let size = agentMessageByteLength(content)
    // A long turn (a model reply over the limit is common) is sent as its
    // opening, so it never costs the turns before it.
    if (size > AGENT_MAX_MESSAGE_BYTES) {
      content = utf8Prefix(content, AGENT_MAX_MESSAGE_BYTES).trim()
      if (!content) continue
      size = agentMessageByteLength(content)
    }
    if (totalBytes + size > MAX_HISTORY_BYTES) {
      break
    }
    totalBytes += size
    kept.push({ role: turns[i].role, content })
  }
  kept.reverse()
  return kept
}

export interface SendScriptCompanionMessageArgs {
  script: ScriptDefinition
  scriptId?: string | null
  composerReady: boolean
  pageContext?: AIAgentPageContext
}

/**
 * Shared in-memory companion agent session scoped to a single script (`scriptId || 'draft'`).
 * Preserves conversation turns, status checks, effective access, and in-flight requests
 * across Author center tabs and between Author and Debug workspaces until cleared or
 * switched to another script.
 */
export function useScriptCompanionAgentSession(resetKey: string, projectId?: string | null) {
  const agentApi = useAIAgentApi()
  const [hasActivated, setHasActivated] = useState(false)
  const [statusLoading, setStatusLoading] = useState(false)
  const [statusError, setStatusError] = useState('')
  const [status, setStatus] = useState<AIAgentStatusResponse | null>(null)
  const [accessLoaded, setAccessLoaded] = useState(false)
  const [accessResources, setAccessResources] = useState<DashboardAuthEffectiveAccessResource[]>([])
  const [statusRefreshNonce, setStatusRefreshNonce] = useState(0)

  const [turns, setTurns] = useState<AgentChatTurn[]>([])
  const composerTextRef = useRef('')
  const composerListenersRef = useRef(new Set<() => void>())
  const getComposerText = useCallback(() => composerTextRef.current, [])
  const subscribeComposer = useCallback((listener: () => void) => {
    composerListenersRef.current.add(listener)
    return () => {
      composerListenersRef.current.delete(listener)
    }
  }, [])
  const setComposerText = useCallback((next: string) => {
    if (composerTextRef.current === next) return
    composerTextRef.current = next
    composerListenersRef.current.forEach(listener => listener())
  }, [])
  const [sending, setSending] = useState(false)
  const [chatError, setChatError] = useState('')
  const [confirmCautionKey, setConfirmCautionKey] = useState<string | null>(null)

  const inFlightControllerRef = useRef<AbortController | null>(null)
  const lastAppliedSeedNonceRef = useRef<number | null>(null)
  const scopeGenerationRef = useRef(0)
  const turnCounterRef = useRef(0)
  const previousResetKeyRef = useRef(resetKey)

  useEffect(() => {
    if (previousResetKeyRef.current !== resetKey) {
      previousResetKeyRef.current = resetKey
      scopeGenerationRef.current += 1
      inFlightControllerRef.current?.abort()
      inFlightControllerRef.current = null
      setTurns([])
      setComposerText('')
      setChatError('')
      setSending(false)
      setConfirmCautionKey(null)
      lastAppliedSeedNonceRef.current = null
    }
  }, [resetKey, setComposerText])

  useEffect(() => () => {
    scopeGenerationRef.current += 1
    inFlightControllerRef.current?.abort()
    inFlightControllerRef.current = null
  }, [])

  useEffect(() => {
    if (!hasActivated) return
    const controller = new AbortController()
    setStatusLoading(true)
    setStatusError('')
    setAccessLoaded(false)

    const statusPromise = agentApi.getAIAgentStatus(projectId, controller.signal)
      .then(next => {
        if (!controller.signal.aborted) {
          setStatus(next)
        }
      })
      .catch(error => {
        if (!controller.signal.aborted) {
          setStatus(null)
          setStatusError(getErrorMessage(error, 'Unable to check AI agent availability'))
        }
      })

    const accessPromise = agentApi.getEffectiveAccess(projectId, controller.signal)
      .then(response => {
        if (!controller.signal.aborted) {
          setAccessResources(response.resources || [])
          setAccessLoaded(true)
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setAccessResources([])
          setAccessLoaded(true)
        }
      })

    void Promise.all([statusPromise, accessPromise]).finally(() => {
      if (!controller.signal.aborted) {
        setStatusLoading(false)
      }
    })

    return () => {
      controller.abort()
    }
  }, [agentApi, hasActivated, projectId, statusRefreshNonce])

  const activate = useCallback(() => {
    setHasActivated(true)
  }, [])

  const retryStatus = useCallback(() => {
    setStatusRefreshNonce(n => n + 1)
  }, [])

  const consumePromptSeed = useCallback((seed?: RuntimeAgentPromptSeed | null) => {
    if (!seed) return false
    if (lastAppliedSeedNonceRef.current === seed.nonce) return false
    lastAppliedSeedNonceRef.current = seed.nonce
    setComposerText(seed.text)
    return true
  }, [setComposerText])

  const clear = useCallback(() => {
    scopeGenerationRef.current += 1
    inFlightControllerRef.current?.abort()
    inFlightControllerRef.current = null
    setTurns([])
    setChatError('')
    setSending(false)
    setConfirmCautionKey(null)
  }, [])

  const cancelInFlight = useCallback(() => {
    scopeGenerationRef.current += 1
    inFlightControllerRef.current?.abort()
    inFlightControllerRef.current = null
    setSending(false)
  }, [])

  const sendMessage = useCallback(async ({
    script,
    scriptId,
    composerReady,
    pageContext,
  }: SendScriptCompanionMessageArgs) => {
    const trimmed = composerTextRef.current.trim()
    if (!trimmed || inFlightControllerRef.current || sending || !composerReady) return
    // The server refuses a message over 4000 bytes; a non-ASCII message can
    // be that long well under 4000 characters. It stays in the composer to
    // be shortened, and never joins the conversation.
    if (agentMessageByteLength(trimmed) > AGENT_MAX_MESSAGE_BYTES) {
      setChatError(`The message is too long: at most ${AGENT_MAX_MESSAGE_BYTES} bytes (${agentMessageByteLength(trimmed)} now). Shorten it and send again.`)
      return
    }

    const requestGeneration = scopeGenerationRef.current
    const history = boundAgentHistory(turns)
    const sentConfig = script.config
    const controller = new AbortController()
    inFlightControllerRef.current = controller

    turnCounterRef.current += 1
    const userTurn: AgentChatTurn = {
      id: `user-${turnCounterRef.current}`,
      role: 'user',
      content: trimmed,
    }
    setTurns(prev => [...prev, userTurn])
    setComposerText('')
    setChatError('')
    setSending(true)

    try {
      const response = await agentApi.sendAIAgentChat({
        project_id: projectId || undefined,
        script_id: scriptId || undefined,
        script,
        message: trimmed,
        history,
        page_context: pageContext,
      }, controller.signal)
      if (controller.signal.aborted || scopeGenerationRef.current !== requestGeneration) {
        return
      }
      turnCounterRef.current += 1
      const proposals: AgentTurnProposal[] | undefined = response.proposals?.length
        ? response.proposals.map(proposal => ({
          ...proposal,
          localBaselineValue: readConfigValueAtPath(sentConfig, proposal.path),
        }))
        : undefined
      setTurns(prev => [...prev, {
        id: `assistant-${turnCounterRef.current}`,
        role: 'assistant',
        content: response.reply,
        model: response.model,
        usage: response.usage,
        proposals,
      }])
    } catch (error) {
      if (controller.signal.aborted || scopeGenerationRef.current !== requestGeneration) {
        return
      }
      setChatError(getErrorMessage(error, 'AI agent request failed'))
    } finally {
      if (inFlightControllerRef.current === controller) {
        inFlightControllerRef.current = null
        if (scopeGenerationRef.current === requestGeneration) {
          setSending(false)
        }
      }
    }
  }, [agentApi, projectId, sending, setComposerText, turns])

  return useMemo(() => ({
    statusLoading,
    statusError,
    status,
    accessLoaded,
    accessResources,
    turns,
    get composerText() {
      return composerTextRef.current
    },
    getComposerText,
    subscribeComposer,
    setComposerText,
    sending,
    chatError,
    confirmCautionKey,
    setConfirmCautionKey,
    activate,
    retryStatus,
    consumePromptSeed,
    clear,
    cancelInFlight,
    sendMessage,
  }), [
    accessLoaded,
    accessResources,
    activate,
    cancelInFlight,
    chatError,
    clear,
    confirmCautionKey,
    consumePromptSeed,
    getComposerText,
    retryStatus,
    sendMessage,
    sending,
    setComposerText,
    status,
    statusError,
    statusLoading,
    subscribeComposer,
    turns,
  ])
}

export type ScriptCompanionAgentSession = ReturnType<typeof useScriptCompanionAgentSession>
