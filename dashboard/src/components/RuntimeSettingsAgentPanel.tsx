import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import {
  type AIAgentPageContext,
  type AIAgentTokenUsage,
} from '../hooks/api/useAIAgentApi'
import { runtimeConfigField, type RuntimeConfigFieldMeta } from '../types/generated/runtimeConfigCatalog'
import type { ScriptDefinition } from '../types/scripts'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'
import { isSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import { readConfigValueAtPath } from './scriptFieldPath'
import { settingsHref } from './settingsNavigation'
import type { RuntimeAgentPromptSeed } from './useRuntimeSettingsCompanionState'
import './ScriptRuntimeSettingsSidebar.css'
import {
  AGENT_MAX_MESSAGE_CHARS,
  useScriptCompanionAgentSession,
  type AgentChatTurn,
  type AgentTurnProposal,
  type ScriptCompanionAgentSession,
} from './useScriptCompanionAgentSession'

export type { AgentChatTurn, AgentTurnProposal }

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

interface AgentProposalCardProps {
  cardKey: string
  proposal: AgentTurnProposal
  config: ScriptDefinition['config']
  confirmCautionKey: string | null
  onSetConfirmCautionKey: (key: string | null) => void
  onApplyDraft?: (proposal: AgentTurnProposal) => void
  draftEditBlockedReason?: string
}

function AgentProposalCard({
  cardKey,
  proposal,
  config,
  confirmCautionKey,
  onSetConfirmCautionKey,
  onApplyDraft,
  draftEditBlockedReason,
}: AgentProposalCardProps) {
  const proposalLabelId = useId()
  const fieldMeta = runtimeConfigField(proposal.path)
  const sensitive = fieldMeta ? isSensitiveCatalogField(fieldMeta) : false
  const liveValue = readConfigValueAtPath(config, proposal.path)
  const targetValue = proposal.proposed_value === null ? undefined : proposal.proposed_value
  const canApply = Boolean(onApplyDraft && fieldMeta)
  const isApplied = canApply && configValuesEqual(liveValue, targetValue)
  const isStale = canApply && !isApplied && !configValuesEqual(liveValue, proposal.localBaselineValue)
  const isConfirmingCaution = confirmCautionKey === cardKey && Boolean(proposal.caution) && !isApplied && !isStale
  const baselineText = formatProposalDisplayValue(proposal.localBaselineValue, fieldMeta, sensitive, true)
  const proposedText = formatProposalDisplayValue(proposal.proposed_value, fieldMeta, sensitive, false)

  return (
    <div
      className="utility-suggestion-card"
      data-testid="runtime-agent-proposal-card"
      data-proposal-path={proposal.path}
    >
      <div className="utility-card-header">
        <strong id={proposalLabelId}>{proposal.label}</strong>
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
      {fieldMeta && !onApplyDraft && draftEditBlockedReason && (
        <p className="runtime-help-copy" data-testid="runtime-agent-proposal-blocked">
          {draftEditBlockedReason}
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
              aria-describedby={proposalLabelId}
              onClick={() => onApplyDraft?.(proposal)}
            >
              Confirm apply
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => onSetConfirmCautionKey(null)}
            >
              Cancel
            </button>
          </div>
        ) : (
          <div className="utility-inline-actions">
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              aria-describedby={proposalLabelId}
              onClick={() => {
                if (proposal.caution) {
                  onSetConfirmCautionKey(cardKey)
                } else {
                  onApplyDraft?.(proposal)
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
}

export interface RuntimeSettingsAgentPanelProps {
  active: boolean
  session?: ScriptCompanionAgentSession
  script: ScriptDefinition
  scriptId?: string | null
  projectId?: string | null
  activeGroupId?: string
  activeGroupLabel?: string
  activeSection?: string
  selectedFieldPath?: string | null
  selectedFieldTitle?: string
  focusSummaryLabel?: string
  pageContext?: AIAgentPageContext
  pendingPromptSeed?: RuntimeAgentPromptSeed | null
  onUpdateField?: (path: string, value: unknown) => void
  draftEditBlockedReason?: string
}

export function RuntimeSettingsAgentPanel({
  active,
  session,
  script,
  scriptId,
  projectId,
  activeGroupId,
  activeGroupLabel,
  activeSection,
  selectedFieldPath,
  selectedFieldTitle,
  focusSummaryLabel,
  pageContext,
  pendingPromptSeed,
  onUpdateField,
  draftEditBlockedReason,
}: RuntimeSettingsAgentPanelProps) {
  const fallbackSession = useScriptCompanionAgentSession(scriptId || 'draft', projectId)
  const activeSession = session ?? fallbackSession
  const {
    statusLoading,
    statusError,
    status,
    accessLoaded,
    accessResources,
    turns,
    composerText,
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
  } = activeSession

  const [hasActivated, setHasActivated] = useState(active)
  const composerRef = useRef<HTMLTextAreaElement | null>(null)
  const transcriptRef = useRef<HTMLDivElement | null>(null)
  const lastCompositionEndTimeStampRef = useRef(-Infinity)
  const pendingFocusRef = useRef(false)

  useEffect(() => {
    if (active && !hasActivated) {
      setHasActivated(true)
    }
  }, [active, hasActivated])

  useEffect(() => {
    if (active || hasActivated) {
      activate()
    }
  }, [active, activate, hasActivated])

  const canEditScript = isEffectiveOperationAllowed(accessResources, 'manage_scripts', false)
  const canManageSystem = isEffectiveOperationAllowed(accessResources, 'manage_system', false)
  const composerReady = Boolean(active && accessLoaded && canEditScript && status?.enabled && status.status_reason === 'ready')

  useEffect(() => {
    if (!pendingPromptSeed) return
    if (consumePromptSeed(pendingPromptSeed)) {
      pendingFocusRef.current = true
    }
  }, [consumePromptSeed, pendingPromptSeed])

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

  const mergedPageContext = useMemo<AIAgentPageContext>(() => ({
    active_group: activeGroupId || undefined,
    active_section: activeSection || undefined,
    selected_field_path: selectedFieldPath || undefined,
    ...pageContext,
  }), [activeGroupId, activeSection, pageContext, selectedFieldPath])

  const triggerSend = () => {
    void sendMessage({
      script,
      scriptId,
      composerReady,
      pageContext: mergedPageContext,
    })
  }

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    triggerSend()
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
    triggerSend()
  }

  const handleApplyProposal = (proposal: AgentTurnProposal) => {
    const fieldMeta = runtimeConfigField(proposal.path)
    if (!onUpdateField || !fieldMeta) return
    const targetValue = proposal.proposed_value === null ? undefined : proposal.proposed_value
    setConfirmCautionKey(null)
    onUpdateField(proposal.path, targetValue)
  }

  const isAuthorRuntimeSettingsSurface =
    (!pageContext?.workspace || pageContext.workspace === 'author')
    && (!pageContext?.active_tab || pageContext.active_tab === 'runtime-settings')
  const contextSummaryLine = isAuthorRuntimeSettingsSurface
    ? 'Runtime config & selected field · credentials and hostnames removed'
    : 'Script structure & selected item · credentials and hostnames removed'
  const composerAriaLabel = isAuthorRuntimeSettingsSurface
    ? 'Ask the AI agent about runtime settings'
    : 'Ask the AI agent'
  const focusLine = focusSummaryLabel
    || (selectedFieldPath
      ? `Focus: ${selectedFieldTitle || selectedFieldPath} (${selectedFieldPath})`
      : activeGroupLabel
        ? `Group: ${activeGroupLabel}`
        : `Protocol: ${script.protocol || 'http'}`)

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
        <p className="runtime-help-copy">{contextSummaryLine}</p>
        <details className="runtime-agent-disclosure">
          <summary>What is sent</summary>
          {isAuthorRuntimeSettingsSurface ? (
            <p className="runtime-help-copy">
              Sent: script protocol and group, host-masked <code>config</code> structure (<code>&lt;host&gt;</code> with ports kept and headers marked <code>[present]</code>), selected catalog field help, action/parameter/dataset counts, and scrubbed config warnings. Never sent: action URLs or bodies, header values, parameters, CSV datasets, credentials, or environment values.
            </p>
          ) : (
            <p className="runtime-help-copy">
              Sent: active tab ({pageContext?.active_tab || 'author'}), script protocol, host-masked <code>config</code> structure (<code>&lt;host&gt;</code>), selected step metadata (type, extractor variable names, assertion count), parameter/dataset schema names, and scrubbed warnings. Never sent: request/response bodies, header values, CSV rows, literal parameter values, credentials, or environment values.
            </p>
          )}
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
              onClick={retryStatus}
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
            Project editor permission is required to send {isAuthorRuntimeSettingsSurface ? 'Runtime settings questions' : 'script questions'} to the AI agent.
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
                <div className="runtime-help-path">{focusLine}</div>
              </div>
              {(turns.length > 0 || chatError) && (
                <button type="button" className="btn btn-sm btn-ghost" onClick={clear}>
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
                {isAuthorRuntimeSettingsSurface
                  ? 'Ask how runtime settings interact, what an engine default means for your protocol, or which trade-offs apply to the selected field.'
                  : 'Ask about the selected step, parameters, validation warnings, or runtime settings for this script.'}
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
                      turn.proposals.map(proposal => (
                        <AgentProposalCard
                          key={`${turn.id}:${proposal.path}`}
                          cardKey={`${turn.id}:${proposal.path}`}
                          proposal={proposal}
                          config={script.config}
                          confirmCautionKey={confirmCautionKey}
                          onSetConfirmCautionKey={setConfirmCautionKey}
                          onApplyDraft={onUpdateField ? handleApplyProposal : undefined}
                          draftEditBlockedReason={draftEditBlockedReason}
                        />
                      ))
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
              aria-label={composerAriaLabel}
              rows={3}
              maxLength={AGENT_MAX_MESSAGE_CHARS}
              value={composerText}
              disabled={sending}
              onChange={event => setComposerText(event.target.value)}
              onCompositionEnd={event => {
                lastCompositionEndTimeStampRef.current = event.timeStamp
              }}
              onKeyDown={handleComposerKeyDown}
              placeholder="Ask about this script or config…"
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
                  onClick={cancelInFlight}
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
