import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import {
  useAIAgentApi,
  type AIAgentChatHistoryMessage,
  type AIAgentSettingProposal,
  type AIAgentStatusResponse,
  type AIAgentTokenUsage,
} from '../hooks/api/useAIAgentApi'
import { runtimeConfigField, type RuntimeConfigFieldMeta } from '../types/generated/runtimeConfigCatalog'
import type { DashboardAuthEffectiveAccessResource } from '../types/auth'
import type { ScriptDefinition } from '../types/scripts'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { isSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import { readConfigValueAtPath } from './scriptFieldPath'
import { settingsHref } from './settingsNavigation'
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

const MAX_HISTORY_TURNS = 20
const MAX_HISTORY_BYTES = 30_000
const MAX_MESSAGE_CHARS = 4000
const IME_POST_COMPOSITION_GUARD_MS = 50
const BULLET_LINE_RE = /^[-*]\s+(.*)$/
const ORDERED_LINE_RE = /^\d+[.)]\s+(.*)$/

function renderInlineCode(text: string, keyPrefix: string): ReactNode[] {
  const parts = text.split(/(`[^`]+`)/g)
  return parts.map((part, idx) => {
    if (part.length >= 2 && part.startsWith('`') && part.endsWith('`')) {
      return <code key={`${keyPrefix}-code-${idx}`}>{part.slice(1, -1)}</code>
    }
    return part
  })
}

/**
 * Renders plain-text paragraphs, lists, and code blocks exclusively as React
 * elements — never raw HTML, images, or clickable links.
 */
function renderSafeAgentBlocks(text: string): ReactNode[] {
  const normalized = text.replace(/\r\n?/g, '\n')
  const lines = normalized.split('\n')
  const blocks: ReactNode[] = []
  let i = 0

  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed) {
      i += 1
      continue
    }
    if (trimmed.startsWith('```')) {
      const codeLines: string[] = []
      i += 1
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        codeLines.push(lines[i])
        i += 1
      }
      if (i < lines.length && lines[i].trim().startsWith('```')) {
        i += 1
      }
      blocks.push(
        <pre key={`block-${blocks.length}`} className="runtime-agent-code">
          <code>{codeLines.join('\n')}</code>
        </pre>,
      )
      continue
    }
    if (BULLET_LINE_RE.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length) {
        const match = lines[i].trim().match(BULLET_LINE_RE)
        if (!match) break
        items.push(match[1])
        i += 1
      }
      const key = `block-${blocks.length}`
      blocks.push(
        <ul key={key}>
          {items.map((item, idx) => (
            <li key={`${key}-li-${idx}`}>{renderInlineCode(item, `${key}-li-${idx}`)}</li>
          ))}
        </ul>,
      )
      continue
    }
    if (ORDERED_LINE_RE.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length) {
        const match = lines[i].trim().match(ORDERED_LINE_RE)
        if (!match) break
        items.push(match[1])
        i += 1
      }
      const key = `block-${blocks.length}`
      blocks.push(
        <ol key={key}>
          {items.map((item, idx) => (
            <li key={`${key}-li-${idx}`}>{renderInlineCode(item, `${key}-li-${idx}`)}</li>
          ))}
        </ol>,
      )
      continue
    }
    const paraLines: string[] = []
    while (i < lines.length) {
      const nextTrimmed = lines[i].trim()
      if (
        !nextTrimmed ||
        nextTrimmed.startsWith('```') ||
        BULLET_LINE_RE.test(nextTrimmed) ||
        ORDERED_LINE_RE.test(nextTrimmed)
      ) {
        break
      }
      paraLines.push(lines[i].trim())
      i += 1
    }
    const key = `block-${blocks.length}`
    blocks.push(<p key={key}>{renderInlineCode(paraLines.join(' '), key)}</p>)
  }

  return blocks
}

function boundAgentHistory(turns: AgentChatTurn[]): AIAgentChatHistoryMessage[] {
  const encoder = typeof TextEncoder !== 'undefined' ? new TextEncoder() : null
  const byteLen = (s: string) => (encoder ? encoder.encode(s).length : s.length * 3)
  const kept: AIAgentChatHistoryMessage[] = []
  let totalBytes = 0

  for (let i = turns.length - 1; i >= 0 && kept.length < MAX_HISTORY_TURNS; i -= 1) {
    const content = turns[i].content.trim()
    if (!content) continue
    const size = byteLen(content)
    if (size > MAX_MESSAGE_CHARS || totalBytes + size > MAX_HISTORY_BYTES) {
      break
    }
    totalBytes += size
    kept.push({ role: turns[i].role, content })
  }
  kept.reverse()
  return kept
}

function formatUsageLabel(usage?: AIAgentTokenUsage): string | null {
  if (!usage) return null
  if (typeof usage.total_tokens === 'number' && usage.total_tokens > 0) {
    return `${usage.total_tokens.toLocaleString()} tokens`
  }
  if (typeof usage.prompt_tokens === 'number' || typeof usage.completion_tokens === 'number') {
    const inTokens = usage.prompt_tokens ?? 0
    const outTokens = usage.completion_tokens ?? 0
    return `${inTokens.toLocaleString()} in · ${outTokens.toLocaleString()} out`
  }
  return null
}

function statusDescription(reason: string): string {
  switch (reason) {
    case 'disabled_by_policy':
      return 'AI assistance is disabled by controller policy (APEXLOAD_AI_ENABLED).'
    case 'disabled_for_project':
      return 'AI assistance is disabled for this project (APEXLOAD_AI_DISABLED_PROJECTS).'
    case 'provider_not_allowed':
      return 'The configured AI provider is not allowed by controller policy (APEXLOAD_AI_ALLOWED_PROVIDERS).'
    case 'missing_credential':
      return 'No usable API key is configured for the active AI agent endpoint. Configure a stored API key or APEXLOAD_* variable in Settings -> AI agent.'
    case 'not_configured':
    default:
      return 'An administrator has not configured the AI agent yet.'
  }
}

function configValuesEqual(a: unknown, b: unknown): boolean {
  const aNull = a === undefined || a === null
  const bNull = b === undefined || b === null
  if (aNull || bNull) return aNull && bNull
  return typeof a === typeof b && a === b
}

function formatProposalDisplayValue(
  value: unknown,
  fieldMeta: RuntimeConfigFieldMeta | undefined,
  sensitive: boolean,
  isBaseline: boolean,
): string {
  if (sensitive) {
    if (isBaseline) {
      return value === undefined || value === null || value === '' ? 'Not set' : 'Configured'
    }
    if (value === undefined || value === null || value === '') return 'Clear value'
    return String(value)
  }
  if (value === undefined || value === null) return isBaseline ? 'Not set' : 'Default (unset)'
  if (value === '') return isBaseline ? 'Not set' : 'Empty'
  if (typeof value === 'boolean') return value ? 'Enabled' : 'Disabled'
  const raw = String(value)
  if (fieldMeta?.unit) {
    return fieldMeta.unit === 'pct' ? `${raw}%` : `${raw} ${fieldMeta.unit}`
  }
  return raw
}

export interface RuntimeSettingsAgentPanelProps {
  active: boolean
  script: ScriptDefinition
  scriptId?: string | null
  projectId?: string | null
  activeGroupId?: string
  activeGroupLabel: string
  activeSection?: string
  selectedFieldPath?: string | null
  selectedFieldTitle?: string
  pendingPromptSeed?: RuntimeAgentPromptSeed | null
  onUpdateField?: (path: string, value: unknown) => void
}

export function RuntimeSettingsAgentPanel({
  active,
  script,
  scriptId,
  projectId,
  activeGroupId,
  activeGroupLabel,
  activeSection,
  selectedFieldPath,
  selectedFieldTitle,
  pendingPromptSeed,
  onUpdateField,
}: RuntimeSettingsAgentPanelProps) {
  const agentApi = useAIAgentApi()
  const [hasActivated, setHasActivated] = useState(active)
  const [statusLoading, setStatusLoading] = useState(false)
  const [statusError, setStatusError] = useState('')
  const [status, setStatus] = useState<AIAgentStatusResponse | null>(null)
  const [accessLoaded, setAccessLoaded] = useState(false)
  const [accessResources, setAccessResources] = useState<DashboardAuthEffectiveAccessResource[]>([])
  const [statusRefreshNonce, setStatusRefreshNonce] = useState(0)

  const [turns, setTurns] = useState<AgentChatTurn[]>([])
  const [composerText, setComposerText] = useState('')
  const [sending, setSending] = useState(false)
  const [chatError, setChatError] = useState('')
  const [confirmCautionKey, setConfirmCautionKey] = useState<string | null>(null)

  const composerRef = useRef<HTMLTextAreaElement | null>(null)
  const transcriptRef = useRef<HTMLDivElement | null>(null)
  const inFlightControllerRef = useRef<AbortController | null>(null)
  const lastCompositionEndTimeStampRef = useRef(-Infinity)
  const lastAppliedSeedNonceRef = useRef<number | null>(null)
  const pendingFocusRef = useRef(false)
  const scopeGenerationRef = useRef(0)
  const turnCounterRef = useRef(0)
  const scriptResetKey = scriptId || 'draft'
  const previousResetKeyRef = useRef(scriptResetKey)

  useEffect(() => {
    if (active && !hasActivated) {
      setHasActivated(true)
    }
  }, [active, hasActivated])

  useEffect(() => {
    if (previousResetKeyRef.current !== scriptResetKey) {
      previousResetKeyRef.current = scriptResetKey
      scopeGenerationRef.current += 1
      inFlightControllerRef.current?.abort()
      inFlightControllerRef.current = null
      setTurns([])
      setComposerText('')
      setChatError('')
      setSending(false)
      setConfirmCautionKey(null)
      lastAppliedSeedNonceRef.current = null
      pendingFocusRef.current = false
    }
  }, [scriptResetKey])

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

  const canEditScript = isEffectiveOperationAllowed(accessResources, 'manage_scripts', false)
  const canManageSystem = isEffectiveOperationAllowed(accessResources, 'manage_system', false)
  const composerReady = Boolean(active && accessLoaded && canEditScript && status?.enabled && status.status_reason === 'ready')

  useEffect(() => {
    if (!pendingPromptSeed) return
    if (lastAppliedSeedNonceRef.current === pendingPromptSeed.nonce) return
    lastAppliedSeedNonceRef.current = pendingPromptSeed.nonce
    setComposerText(pendingPromptSeed.text)
    pendingFocusRef.current = true
  }, [pendingPromptSeed])

  useEffect(() => {
    if (!pendingFocusRef.current || !composerReady || !composerRef.current) return
    composerRef.current.focus()
    pendingFocusRef.current = false
  }, [composerReady, pendingPromptSeed])

  useEffect(() => {
    if (transcriptRef.current && turns.length > 0) {
      transcriptRef.current.scrollTop = transcriptRef.current.scrollHeight
    }
  }, [turns.length])

  const submitMessage = useCallback(async () => {
    const trimmed = composerText.trim()
    if (!trimmed || sending || !composerReady) return

    const requestGeneration = scopeGenerationRef.current
    const history = boundAgentHistory(turns)
    const sentConfig = script.config
    inFlightControllerRef.current?.abort()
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
        page_context: {
          active_group: activeGroupId || undefined,
          active_section: activeSection || undefined,
          selected_field_path: selectedFieldPath || undefined,
        },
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
      }
      if (scopeGenerationRef.current === requestGeneration) {
        setSending(false)
      }
    }
  }, [activeGroupId, activeSection, agentApi, composerReady, composerText, projectId, script, scriptId, selectedFieldPath, sending, turns])

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    void submitMessage()
  }

  const handleComposerKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.shiftKey) return
    if (
      event.nativeEvent.isComposing ||
      event.nativeEvent.keyCode === 229 ||
      (event.timeStamp - lastCompositionEndTimeStampRef.current < IME_POST_COMPOSITION_GUARD_MS)
    ) {
      return
    }
    event.preventDefault()
    void submitMessage()
  }

  const handleClear = () => {
    scopeGenerationRef.current += 1
    inFlightControllerRef.current?.abort()
    inFlightControllerRef.current = null
    setTurns([])
    setChatError('')
    setSending(false)
    setConfirmCautionKey(null)
  }

  const handleApplyProposal = (proposal: AgentTurnProposal) => {
    const fieldMeta = runtimeConfigField(proposal.path)
    if (!onUpdateField || !fieldMeta) return
    const targetValue = proposal.proposed_value === null ? undefined : proposal.proposed_value
    setConfirmCautionKey(null)
    onUpdateField(proposal.path, targetValue)
  }

  const handleCancelRequest = () => {
    scopeGenerationRef.current += 1
    inFlightControllerRef.current?.abort()
    inFlightControllerRef.current = null
    setSending(false)
  }

  const settingsLink = useMemo(
    () => settingsHref('ai-agent', typeof window !== 'undefined' ? window.location.hash : ''),
    [],
  )
  const adminCanConfigureReason =
    status?.status_reason === 'not_configured' ||
    status?.status_reason === 'provider_not_allowed' ||
    status?.status_reason === 'missing_credential'

  return (
    <>
      <div className="utility-card runtime-help-card">
        <div className="utility-card-header">
          <strong>Context sent</strong>
          <span className="ux-type-chip" data-testid="runtime-agent-context-chip">Minimized</span>
        </div>
        <p className="runtime-help-copy">
          Runtime config &amp; selected field · credentials and hostnames removed
        </p>
        <details className="runtime-agent-disclosure">
          <summary>What is sent</summary>
          <p className="runtime-help-copy">
            Sent: script protocol and group, host-masked <code>config</code> structure (<code>&lt;host&gt;</code> with ports kept and headers marked <code>[present]</code>), selected catalog field help, action/parameter/dataset counts, and scrubbed config warnings. Never sent: action URLs or bodies, header values, parameters, CSV datasets, credentials, or environment values.
          </p>
        </details>
      </div>

      {statusLoading && !status && !statusError && (
        <div className="utility-card runtime-help-card" data-testid="runtime-agent-loading">
          <p className="runtime-help-copy">Checking AI agent availability…</p>
        </div>
      )}

      {statusError && (
        <div className="utility-card runtime-help-card" role="alert" data-testid="runtime-agent-status-error">
          <strong>AI agent unavailable</strong>
          <p className="runtime-help-copy">{statusError}</p>
          <div className="utility-inline-actions">
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              onClick={() => setStatusRefreshNonce(n => n + 1)}
            >
              Retry status check
            </button>
          </div>
        </div>
      )}

      {accessLoaded && !canEditScript && (
        <div className="utility-card runtime-help-card" data-testid="runtime-agent-readonly-notice">
          <strong>Editor access required</strong>
          <p className="runtime-help-copy">
            Project editor permission is required to send Runtime settings questions to the AI agent.
          </p>
        </div>
      )}

      {(!accessLoaded || canEditScript) && status && status.status_reason !== 'ready' && (
        <div className="utility-card runtime-help-card" data-testid="runtime-agent-status-banner">
          <div className="utility-card-header">
            <strong>AI agent not ready</strong>
            <span className="ux-type-chip">{status.status_reason}</span>
          </div>
          <p className="runtime-help-copy">{statusDescription(status.status_reason)}</p>
          {accessLoaded && canManageSystem && adminCanConfigureReason && (
            <div className="utility-inline-actions">
              <a href={settingsLink} className="btn btn-sm btn-secondary">
                Configure AI agent
              </a>
            </div>
          )}
        </div>
      )}

      {accessLoaded && canEditScript && status?.enabled && status.status_reason === 'ready' && (
        <>
          <div className="utility-card runtime-help-card">
            <div className="utility-card-header">
              <div>
                <strong>{status.model || 'AI agent'}</strong>
                <div className="runtime-help-path">
                  {selectedFieldPath
                    ? `Focus: ${selectedFieldTitle || selectedFieldPath} (${selectedFieldPath})`
                    : `Group: ${activeGroupLabel}`}
                </div>
              </div>
              {(turns.length > 0 || chatError) && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={handleClear}>
                  Clear
                </button>
              )}
            </div>
            <p className="runtime-help-copy">
              In-memory chat only — cleared when you close this script.
            </p>
          </div>

          <div
            ref={transcriptRef}
            className="runtime-agent-transcript"
            data-testid="runtime-agent-transcript"
            role="log"
            aria-live="polite"
            aria-label="AI agent conversation"
          >
            {turns.length === 0 ? (
              <p className="utility-empty-state">
                Ask how runtime settings interact, what an engine default means for your protocol, or which trade-offs apply to the selected field.
              </p>
            ) : (
              turns.map(turn => {
                const usageLabel = turn.role === 'assistant' ? formatUsageLabel(turn.usage) : null
                return (
                  <div
                    key={turn.id}
                    className={`runtime-agent-turn ${turn.role}`}
                    data-testid={`runtime-agent-turn-${turn.role}`}
                  >
                    <div className="utility-card-header">
                      <strong>{turn.role === 'user' ? 'You' : turn.model || 'Agent'}</strong>
                      {usageLabel && <span className="ux-type-chip">{usageLabel}</span>}
                    </div>
                    {renderSafeAgentBlocks(turn.content)}
                    {turn.role === 'assistant' && turn.proposals && turn.proposals.length > 0 && (
                      turn.proposals.map(proposal => {
                        const cardKey = `${turn.id}:${proposal.path}`
                        const fieldMeta = runtimeConfigField(proposal.path)
                        const sensitive = fieldMeta ? isSensitiveCatalogField(fieldMeta) : false
                        const liveValue = readConfigValueAtPath(script.config, proposal.path)
                        const targetValue = proposal.proposed_value === null ? undefined : proposal.proposed_value
                        const canApply = Boolean(onUpdateField && fieldMeta)
                        const isApplied = canApply && configValuesEqual(liveValue, targetValue)
                        const isStale = canApply && !isApplied && !configValuesEqual(liveValue, proposal.localBaselineValue)
                        const isConfirmingCaution = confirmCautionKey === cardKey && Boolean(proposal.caution) && !isApplied && !isStale
                        const baselineText = formatProposalDisplayValue(proposal.localBaselineValue, fieldMeta, sensitive, true)
                        const proposedText = formatProposalDisplayValue(proposal.proposed_value, fieldMeta, sensitive, false)
                        return (
                          <div
                            key={cardKey}
                            className="utility-suggestion-card"
                            data-testid="runtime-agent-proposal-card"
                            data-proposal-path={proposal.path}
                          >
                            <div className="utility-card-header">
                              <strong>{proposal.label}</strong>
                              {isApplied && (
                                <span className="ux-type-chip" data-testid="runtime-agent-proposal-applied">
                                  Applied
                                </span>
                              )}
                              {!isApplied && proposal.caution && (
                                <span className="ux-type-chip">Caution</span>
                              )}
                            </div>
                            <div className="runtime-help-path">
                              <code>{proposal.path}</code>
                            </div>
                            <p className="runtime-help-copy">
                              <strong>{baselineText} → {proposedText}</strong>
                            </p>
                            <p className="runtime-help-copy">{proposal.reason}</p>
                            {proposal.caution && proposal.caution_reason && (
                              <p className="runtime-help-copy" data-testid="runtime-agent-proposal-caution">
                                Warning: {proposal.caution_reason}
                              </p>
                            )}
                            {canApply && (
                              isApplied ? null : isStale ? (
                                <p className="runtime-help-copy" data-testid="runtime-agent-proposal-stale">
                                  Field changed since this reply — ask again to refresh.
                                </p>
                              ) : isConfirmingCaution ? (
                                <div className="utility-inline-actions">
                                  <button
                                    type="button"
                                    className="btn btn-primary btn-sm"
                                    onClick={() => handleApplyProposal(proposal)}
                                  >
                                    Confirm apply
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-secondary btn-sm"
                                    onClick={() => setConfirmCautionKey(null)}
                                  >
                                    Cancel
                                  </button>
                                </div>
                              ) : (
                                <div className="utility-inline-actions">
                                  <button
                                    type="button"
                                    className="btn btn-secondary btn-sm"
                                    onClick={() => {
                                      if (proposal.caution) {
                                        setConfirmCautionKey(cardKey)
                                      } else {
                                        handleApplyProposal(proposal)
                                      }
                                    }}
                                  >
                                    Apply to draft
                                  </button>
                                </div>
                              )
                            )}
                          </div>
                        )
                      })
                    )}
                  </div>
                )
              })
            )}
          </div>

          {chatError && (
            <div className="editor-toast error" role="alert" data-testid="runtime-agent-chat-error">
              <div className="editor-toast-body">
                <span>{chatError}</span>
              </div>
            </div>
          )}

          <form className="runtime-agent-composer" onSubmit={handleSubmit}>
            <textarea
              ref={composerRef}
              className="settings-input runtime-agent-composer-input"
              aria-label="Ask the AI agent about runtime settings"
              rows={3}
              maxLength={MAX_MESSAGE_CHARS}
              value={composerText}
              disabled={sending}
              onChange={event => setComposerText(event.target.value)}
              onCompositionEnd={event => {
                lastCompositionEndTimeStampRef.current = event.timeStamp
              }}
              onKeyDown={handleComposerKeyDown}
              placeholder="Ask about this setting or script config…"
            />
            <div className="utility-inline-actions">
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={sending || !composerText.trim()}
              >
                {sending ? 'Sending…' : 'Send'}
              </button>
              {sending && (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={handleCancelRequest}
                >
                  Cancel
                </button>
              )}
            </div>
          </form>
        </>
      )}
    </>
  )
}

export default RuntimeSettingsAgentPanel
