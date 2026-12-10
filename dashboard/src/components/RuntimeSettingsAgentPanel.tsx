import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import {
  type AIAgentPageContext,
  type AIAgentTokenUsage,
} from '../hooks/api/useAIAgentApi'
import { useAdminSupport } from '../hooks/AdminSupportContext'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel, type RuntimeConfigFieldMeta } from '../types/generated/runtimeConfigCatalog'
import type { ScriptDefinition } from '../types/scripts'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'
import {
  browserEmulationUserAgent,
  DEBUG_OPTION_OWNED_PATHS,
  DEBUG_PACING_SKIPPED_LABEL,
  effectiveDebugValue,
  isDebugSessionOverridablePath,
  isSessionOverridden,
  sessionOverrideValue,
  type DebugSessionOverrideDraft,
} from './debugSessionOverrides'
import { catalogFieldDisplayValue, isWholeValueSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import { normalizeRuntimeOverrideFieldPath } from './runtimeSettingsModel'
import { runtimeSelectOptionLabel } from './runtime-settings/scenarioOverrideOptions'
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

function truncateSafeText(text: string, maxUnits: number): string {
  if (text.length <= maxUnits) return text
  let end = 0
  for (const ch of text) {
    if (end + ch.length > maxUnits) break
    end += ch.length
  }
  return text.slice(0, end)
}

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

function formatStatusReasonLabel(reason: string): string {
  switch (reason) {
    case 'disabled_by_policy':
      return 'Disabled by policy'
    case 'disabled_for_project':
      return 'Disabled for project'
    case 'provider_not_allowed':
      return 'Provider not allowed'
    case 'missing_credential':
      return 'Missing credential'
    case 'not_configured':
      return 'Not configured'
    default:
      return reason.replace(/_/g, ' ')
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
  if (typeof value === 'string' && fieldMeta) {
    const optionLabel = runtimeSelectOptionLabel(fieldMeta.path, raw)
    if (optionLabel) return optionLabel
  }
  if (fieldMeta?.unit) {
    return fieldMeta.unit === 'pct' ? `${raw}%` : `${raw} ${fieldMeta.unit}`
  }
  return raw
}

interface DebugProposalSessionStatus {
  overridePath: string | null
  overridable: boolean
  reason?: string
}

function resolveDebugProposalSessionStatus(
  proposalPath: string,
  fieldMeta: RuntimeConfigFieldMeta | undefined,
  scriptConfig: ScriptDefinition['config'],
  sessionOverrides?: DebugSessionOverrideDraft,
  multiVUserSessionOverrides = false,
): DebugProposalSessionStatus {
  const overridePath = normalizeRuntimeOverrideFieldPath(proposalPath)
  if (!fieldMeta || !overridePath) {
    return { overridePath: null, overridable: false, reason: 'Script-level setting — applies to draft only.' }
  }
  if (Object.prototype.hasOwnProperty.call(DEBUG_OPTION_OWNED_PATHS, overridePath)) {
    const owner = DEBUG_OPTION_OWNED_PATHS[overridePath]
    return {
      overridePath,
      overridable: false,
      reason: `Controlled by Debug option "${owner}". Change it in Debug options or Apply to draft.`,
    }
  }
  if (!multiVUserSessionOverrides && (overridePath === 'pacing' || overridePath.startsWith('pacing.'))) {
    return {
      overridePath,
      overridable: false,
      reason: `${DEBUG_PACING_SKIPPED_LABEL}. Applies to draft only.`,
    }
  }
  if (!fieldMeta.scopes.includes('scenario') || !isDebugSessionOverridablePath(overridePath, multiVUserSessionOverrides)) {
    return {
      overridePath,
      overridable: false,
      reason: 'Script-level setting — applies to draft only.',
    }
  }
  if (overridePath === 'http.user_agent') {
    const emulated = browserEmulationUserAgent(scriptConfig)
    if (emulated) {
      return {
        overridePath,
        overridable: false,
        reason: emulated.note,
      }
    }
  }
  if (
    overridePath.startsWith('soap.ws_security.username_token.')
    && overridePath !== 'soap.ws_security.username_token.username'
  ) {
    const username = effectiveDebugValue('soap.ws_security.username_token.username', {
      session: sessionOverrides,
      script: scriptConfig,
    }, multiVUserSessionOverrides).value
    if (typeof username !== 'string' || username.trim() === '') {
      return {
        overridePath,
        overridable: false,
        reason: 'Applies to a WS-Security UsernameToken: set a WS-Security username first.',
      }
    }
  }
  return { overridePath, overridable: true }
}

interface AgentProposalCardProps {
  cardKey: string
  proposal: AgentTurnProposal
  config: ScriptDefinition['config']
  workspaceMode: 'author' | 'debug'
  replaying: boolean
  sessionOverrides?: DebugSessionOverrideDraft
  multiVUserSessionOverrides?: boolean
  confirmCautionKey: string | null
  onSetConfirmCautionKey: (key: string | null) => void
  onApplySessionOverride?: (overridePath: string, value: unknown) => void
  onApplyDraft?: (proposal: AgentTurnProposal) => void
  draftEditBlockedReason?: string
}

function AgentProposalCard({
  cardKey,
  proposal,
  config,
  workspaceMode,
  replaying,
  sessionOverrides,
  multiVUserSessionOverrides = false,
  confirmCautionKey,
  onSetConfirmCautionKey,
  onApplySessionOverride,
  onApplyDraft,
  draftEditBlockedReason,
}: AgentProposalCardProps) {
  const proposalLabelId = useId()
  const fieldMeta = runtimeConfigField(proposal.path)
  // Whole-value masking only for fields that are always credentials; a conditionally
  // sealed field shows its current value with only the credential-shaped parts hidden.
  const sensitive = fieldMeta ? isWholeValueSensitiveCatalogField(fieldMeta) : false
  const liveValue = readConfigValueAtPath(config, proposal.path)
  const targetValue = proposal.proposed_value === null ? undefined : proposal.proposed_value
  const canApplyDraft = Boolean(onApplyDraft && fieldMeta)
  const isDraftApplied = canApplyDraft && configValuesEqual(liveValue, targetValue)
  const isDraftStale = canApplyDraft && !isDraftApplied && !configValuesEqual(liveValue, proposal.localBaselineValue)

  const debugSessionStatus = workspaceMode === 'debug'
    ? resolveDebugProposalSessionStatus(proposal.path, fieldMeta, config, sessionOverrides, multiVUserSessionOverrides)
    : null
  const overridePath = debugSessionStatus?.overridePath ?? null
  const canApplySession = Boolean(
    workspaceMode === 'debug'
    && debugSessionStatus?.overridable
    && overridePath
    && onApplySessionOverride,
  )
  const draftAlreadyUnset = configValuesEqual(liveValue, undefined)
  const cannotResetExplicitScriptToUnset = Boolean(
    workspaceMode === 'debug'
    && debugSessionStatus?.overridable
    && targetValue === undefined
    && !draftAlreadyUnset,
  )
  const isSessionOverridePresent = Boolean(overridePath && isSessionOverridden(sessionOverrides, overridePath, multiVUserSessionOverrides))
  const isAppliedToSession = Boolean(
    canApplySession
    && overridePath
    && (targetValue === undefined
      ? !isSessionOverridePresent && draftAlreadyUnset
      : isSessionOverridePresent && configValuesEqual(sessionOverrideValue(sessionOverrides, overridePath, multiVUserSessionOverrides), targetValue)),
  )
  const canClickSession = Boolean(
    canApplySession
    && overridePath
    && (targetValue === undefined
      ? isSessionOverridePresent && draftAlreadyUnset
      : !isAppliedToSession),
  )
  const sessionNote = workspaceMode === 'debug'
    ? (debugSessionStatus && !debugSessionStatus.overridable
        ? debugSessionStatus.reason
        : cannotResetExplicitScriptToUnset
          ? 'The script draft sets a value here, so resetting the session override falls back to the script value. Use Apply to draft to clear it.'
          : undefined)
    : undefined

  const sessionConfirmKey = `${cardKey}:session`
  const draftConfirmKey = `${cardKey}:draft`
  const isConfirmingSession = Boolean(
    proposal.caution
    && canClickSession
    && confirmCautionKey === sessionConfirmKey,
  )
  const isConfirmingDraft = Boolean(
    proposal.caution
    && canApplyDraft
    && !isDraftApplied
    && !isDraftStale
    && (confirmCautionKey === draftConfirmKey || (workspaceMode !== 'debug' && confirmCautionKey === cardKey)),
  )

  const baselineDisplayValue = fieldMeta && !sensitive
    ? catalogFieldDisplayValue(fieldMeta, proposal.localBaselineValue)
    : proposal.localBaselineValue
  const baselineText = formatProposalDisplayValue(baselineDisplayValue, fieldMeta, sensitive, true)
  const proposedText = formatProposalDisplayValue(proposal.proposed_value, fieldMeta, sensitive, false)
  const primaryAppliedLabel = workspaceMode === 'debug'
    ? (isAppliedToSession ? 'Applied to session' : isDraftApplied ? 'Applied to draft' : null)
    : (isDraftApplied ? 'Applied' : null)
  const showSecondaryDraftChip = workspaceMode === 'debug' && isAppliedToSession && isDraftApplied

  return (
    <div
      className="utility-suggestion-card"
      data-testid="runtime-agent-proposal-card"
      data-proposal-path={proposal.path}
    >
      <div className="utility-card-header">
        <strong id={proposalLabelId}>{proposal.label}</strong>
        {primaryAppliedLabel && (
          <span className="ux-type-chip" data-testid="runtime-agent-proposal-applied">
            {primaryAppliedLabel}
          </span>
        )}
        {showSecondaryDraftChip && (
          <span className="ux-type-chip" data-testid="runtime-agent-proposal-applied-draft">
            Applied to draft
          </span>
        )}
        {!primaryAppliedLabel && proposal.caution && (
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
      {sessionNote && (
        <p className="runtime-help-copy" data-testid="runtime-agent-proposal-session-note">
          {sessionNote}
        </p>
      )}
      {fieldMeta && !onApplyDraft && draftEditBlockedReason && (
        <p className="runtime-help-copy" data-testid="runtime-agent-proposal-blocked">
          {draftEditBlockedReason}
        </p>
      )}
      {isConfirmingSession || isConfirmingDraft ? (
        <div className="utility-inline-actions">
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={isConfirmingSession && replaying}
            aria-describedby={proposalLabelId}
            onClick={() => {
              onSetConfirmCautionKey(null)
              if (isConfirmingSession && overridePath) {
                onApplySessionOverride?.(overridePath, targetValue)
              } else {
                onApplyDraft?.(proposal)
              }
            }}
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
        <>
          {(canClickSession || (canApplyDraft && !isDraftApplied && !isDraftStale)) && (
            <div className="utility-inline-actions">
              {canClickSession && (
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={replaying}
                  aria-describedby={proposalLabelId}
                  onClick={() => {
                    if (proposal.caution) {
                      onSetConfirmCautionKey(sessionConfirmKey)
                    } else if (overridePath) {
                      onApplySessionOverride?.(overridePath, targetValue)
                    }
                  }}
                >
                  Apply to session
                </button>
              )}
              {canApplyDraft && !isDraftApplied && !isDraftStale && (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  aria-describedby={proposalLabelId}
                  onClick={() => {
                    if (proposal.caution) {
                      onSetConfirmCautionKey(workspaceMode === 'debug' ? draftConfirmKey : cardKey)
                    } else {
                      onApplyDraft?.(proposal)
                    }
                  }}
                >
                  Apply to draft
                </button>
              )}
            </div>
          )}
          {canApplyDraft && !isDraftApplied && isDraftStale && (
            <p className="runtime-help-copy" data-testid="runtime-agent-proposal-stale">
              Field changed since this reply — ask again to refresh.
            </p>
          )}
        </>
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
  workspaceMode?: 'author' | 'debug'
  replaying?: boolean
  sessionOverrides?: DebugSessionOverrideDraft
  multiVUserSessionOverrides?: boolean
  onApplySessionOverride?: (overridePath: string, value: unknown) => void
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
  workspaceMode = 'author',
  replaying = false,
  sessionOverrides,
  multiVUserSessionOverrides = false,
  onApplySessionOverride,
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
  const composerText = useSyncExternalStore(
    activeSession.subscribeComposer,
    activeSession.getComposerText,
    activeSession.getComposerText,
  )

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

  const isDebugWorkspace = workspaceMode === 'debug' || pageContext?.workspace === 'debug'
  const isRuntimeTab = !pageContext?.active_tab || pageContext.active_tab === 'runtime-settings'
  const isAuthorRuntimeSettingsSurface = !isDebugWorkspace && isRuntimeTab
  const contextSummaryLine = isAuthorRuntimeSettingsSurface
    ? 'Runtime config & selected field · credentials and hostnames removed'
    : isDebugWorkspace
      ? (isRuntimeTab
          ? 'Debug runtime config & session overrides · credentials and hostnames removed'
          : 'Debug session, step & diagnosis · credentials and hostnames removed')
      : 'Script structure & selected item · credentials and hostnames removed'
  const composerAriaLabel = isAuthorRuntimeSettingsSurface || isRuntimeTab
    ? 'Ask the AI agent about runtime settings'
    : 'Ask the AI agent'
  const resolvedSelectedFieldTitle = selectedFieldTitle || (
    selectedFieldPath === 'protocol'
      ? 'Script protocol'
      : selectedFieldPath === 'version'
        ? 'Script version'
        : selectedFieldPath
          ? (runtimeConfigFieldDisplayLabel(selectedFieldPath) ?? runtimeConfigField(selectedFieldPath)?.label)
          : undefined
  )
  const focusLine = focusSummaryLabel
    || (selectedFieldPath
      ? `Focus: ${resolvedSelectedFieldTitle || selectedFieldPath} (${selectedFieldPath})`
      : activeGroupLabel
        ? `Group: ${activeGroupLabel}`
        : `Protocol: ${script.protocol || 'http'}`)

  const currentHash = typeof window !== 'undefined' ? window.location.hash : ''
  const settingsLink = useMemo(() => settingsHref('ai-agent', currentHash), [currentHash])
  const adminCanConfigureReason =
    status?.status_reason === 'not_configured' ||
    status?.status_reason === 'provider_not_allowed' ||
    status?.status_reason === 'missing_credential'

  const { supportStatus, activeReplaySessionId, openSupportDialog } = useAdminSupport()
  const canAskAdmin = Boolean(supportStatus?.enabled && supportStatus?.configured)
  const readySurfaceVisible = Boolean(accessLoaded && canEditScript && status?.enabled && status.status_reason === 'ready')
  const readonlyNoticeVisible = Boolean(accessLoaded && !canEditScript)
  const statusBannerVisible = Boolean((!accessLoaded || canEditScript) && status && status.status_reason !== 'ready')

  const showAskAdminInComposer = canAskAdmin && readySurfaceVisible
  const showAskAdminInReadonly = canAskAdmin && !showAskAdminInComposer && readonlyNoticeVisible
  const showAskAdminInBanner = canAskAdmin && !showAskAdminInComposer && !showAskAdminInReadonly && statusBannerVisible
  const showAskAdminInStatusError = canAskAdmin && !showAskAdminInComposer && !showAskAdminInReadonly && !showAskAdminInBanner && Boolean(statusError)

  const handleAskAdministrator = () => {
    const trimmedComposer = composerText.trim()
    const lastUserTurn = [...turns].reverse().find(turn => turn.role === 'user')?.content.trim() || ''
    const trimmedScriptId = (scriptId ?? '').trim()
    const normalizedScriptId = trimmedScriptId && trimmedScriptId !== 'draft'
      ? trimmedScriptId
      : undefined
    const normalizedProjectId = projectId?.trim() || script.project_id?.trim() || undefined
    const prefillTitle = trimmedComposer
      ? truncateSafeText(trimmedComposer.replace(/\s+/g, ' '), 160)
      : selectedFieldPath
        ? truncateSafeText(`Help with ${resolvedSelectedFieldTitle || selectedFieldPath}`, 160)
        : lastUserTurn
          ? truncateSafeText(lastUserTurn.replace(/\s+/g, ' '), 160)
          : ''
    const prefillDescription = trimmedComposer
      ? truncateSafeText(trimmedComposer, 4000)
      : lastUserTurn
        ? truncateSafeText(lastUserTurn, 4000)
        : ''

    openSupportDialog({
      source: 'ai_companion',
      category: 'assistance',
      projectId: normalizedProjectId,
      scriptId: normalizedScriptId,
      replaySessionId: activeReplaySessionId || undefined,
      title: prefillTitle,
      description: prefillDescription,
      aiCompanionTurns: turns.slice(-6).map(turn => ({
        role: turn.role,
        content: truncateSafeText(turn.content, 1500),
      })),
    })
  }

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
          <p className="runtime-help-copy">
            Sent:{' '}
            {isAuthorRuntimeSettingsSurface
              ? 'protocol, group, selected field help,'
              : isDebugWorkspace
                ? `debug tab (${pageContext?.active_tab || 'debug'}), step outcome/diagnosis, unresolved variable names, session override paths,`
                : `active tab (${pageContext?.active_tab || 'author'}), protocol, selected step metadata,`}
            {' '}host-masked <code>config</code> (<code>&lt;host&gt;</code>), schema counts/names, and scrubbed warnings. Never sent: URLs, payloads, headers, cookies, dataset rows, parameter values, or secrets.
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
              onClick={retryStatus}
            >
              Retry status check
            </button>
            {showAskAdminInStatusError && (
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                data-testid="runtime-agent-ask-admin"
                onClick={handleAskAdministrator}
              >
                Ask administrator
              </button>
            )}
          </div>
        </div>
      )}

      {accessLoaded && !canEditScript && (
        <div className="utility-card runtime-help-card" data-testid="runtime-agent-readonly-notice">
          <strong>Editor access required</strong>
          <p className="runtime-help-copy">
            Project editor permission is required to send {isAuthorRuntimeSettingsSurface ? 'Runtime settings questions' : 'script questions'} to the AI agent.
          </p>
          {showAskAdminInReadonly && (
            <div className="utility-inline-actions">
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                data-testid="runtime-agent-ask-admin"
                onClick={handleAskAdministrator}
              >
                Ask administrator
              </button>
            </div>
          )}
        </div>
      )}

      {(!accessLoaded || canEditScript) && status && status.status_reason !== 'ready' && (
        <div className="utility-card runtime-help-card" data-testid="runtime-agent-status-banner">
          <div className="utility-card-header">
            <strong>AI agent not ready</strong>
            <span className="ux-type-chip">{formatStatusReasonLabel(status.status_reason)}</span>
          </div>
          <p className="runtime-help-copy">{statusDescription(status.status_reason)}</p>
          {((accessLoaded && canManageSystem && adminCanConfigureReason) || showAskAdminInBanner) && (
            <div className="utility-inline-actions">
              {accessLoaded && canManageSystem && adminCanConfigureReason && (
                <a href={settingsLink} className="btn btn-sm btn-secondary">
                  Configure AI agent
                </a>
              )}
              {showAskAdminInBanner && (
                <button
                  type="button"
                  className="btn btn-sm btn-secondary"
                  data-testid="runtime-agent-ask-admin"
                  onClick={handleAskAdministrator}
                >
                  Ask administrator
                </button>
              )}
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
                          workspaceMode={isDebugWorkspace ? 'debug' : 'author'}
                          replaying={replaying}
                          sessionOverrides={sessionOverrides}
                          multiVUserSessionOverrides={multiVUserSessionOverrides}
                          confirmCautionKey={confirmCautionKey}
                          onSetConfirmCautionKey={setConfirmCautionKey}
                          onApplySessionOverride={onApplySessionOverride}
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
              {showAskAdminInComposer && (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  data-testid="runtime-agent-ask-admin"
                  onClick={handleAskAdministrator}
                >
                  Ask administrator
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
