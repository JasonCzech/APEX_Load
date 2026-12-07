import type { JMeterReviewSummary } from '../types/scriptImports'
import ImportCredentialPlacement from './ImportCredentialPlacement'
import CodeLineWrapToggle from './CodeLineWrapToggle'
import { useCodeLineWrapPreference } from './codeLineWrapPreference'
import './ImportReviewWorkspace.css'
import ImportRuntimeSettingsTable from './ImportRuntimeSettingsTable'
import ImportParameterInventory from './ImportParameterInventory'
import ImportSourceInventory from './ImportSourceInventory'
import { ImportSettingsProvider, type SettingsResult } from './ImportSettingsContext'
import {
  type ImportReviewRailTone,
  useImportReviewRailHost,
  usePublishImportReviewRail,
  usePublishReviewedImportScript,
} from './importRightRailState'
import { type MutableRefObject, type ReactNode, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'

import {
  type ImportReviewSection,
  type Parameterization,
  type ParameterizationDiff,
  type SecretBindingRequirement,
  type SecretBindingSelection,
  type SharedValueDiff,
  type SharedValues,
} from '../types/scriptImports'
import { type ScriptDefinition } from '../types/scripts'
import { importActionEntries } from './importReviewIssues'
import ParameterizationReview from './ParameterizationReview'
import { ImportTransportPanel } from './ImportTransportPanel'
import ImportExistingScripts from './ImportExistingScripts'
import { importMatchesIdentity, type ImportSaveChoices } from './importReimport'
import SharedImportValues from './SharedImportValues'
import { importDraftExpiryStatus, protectedImportExpiryLabel, type ReplacedImportSessions } from './protectedImportSession'
import SecretBindingReview, {
  type PreparedSecretBindings,
  type SecretBindingReviewHandle,
} from './SecretBindingReview'
import { requirementNeedsSecretBinding, requirementsPreserveDestinationValues } from './secretBindingUtils'
import type { IssueDetail } from './IssueDetailsDialog'
import ImportIssueWorkspace from './ImportIssueWorkspace'
import { groupImportWorkspaceIssues, importDiagnosticTitle, type GroupedImportWorkspaceIssue, type ImportIssueAction, type ImportWorkspaceIssue } from './importIssueWorkspaceModel'
import { ImportSourceIssueFocusContext, type ImportSourceIssueFocus } from './ImportSourceIssueFocus'
import LinkedCodePane from './LinkedCodePane'
import './ScriptImportReview.css'
import ImportReviewTabs, { type ImportReviewTab } from './ImportReviewTabs'
import { formatDateTime } from '../utils/dateTime'
import { useImportDestination } from './importDestinationContext'
import { countLabel } from '../utils/numberFormat'

const severityRank: Record<string, number> = {
  blocker: 0,
  warning: 1,
  info: 2,
}

const EMPTY_REQUIREMENTS: SecretBindingRequirement[] = []
const REVIEW_TABS_WITHOUT_CREDENTIALS: readonly ImportReviewTab[] = ['review', 'data', 'runtime', 'dsl', 'source']
const PREVIEW_MAX_CHARS = 120000
const PREVIEW_MAX_NODES = 5000
const PREVIEW_MAX_ARRAY_ITEMS = 1000
const PREVIEW_MAX_OBJECT_KEYS = 1000
const PREVIEW_MAX_DEPTH = 24
const PREVIEW_MAX_STRING_CHARS = 20000
const PROTECTED_SESSION_TOKEN_VALUE = '[protected session token]'

type CredentialAction = 'save' | 'edit'

interface CredentialActionRequest {
  id: number
  action: CredentialAction
  handler?: () => void
  sourceIdentity: string
  phase: 'committing' | 'applying' | 'awaiting-resolution'
}

function previewJSON(value: unknown, complete = false): { text: string; truncated: boolean } {
  const maxNodes = complete ? 2_000_000 : PREVIEW_MAX_NODES
  const maxDepth = complete ? 256 : PREVIEW_MAX_DEPTH
  const maxItems = complete ? 2_000_000 : PREVIEW_MAX_ARRAY_ITEMS
  const maxKeys = complete ? 2_000_000 : PREVIEW_MAX_OBJECT_KEYS
  const maxString = complete ? 64_000_000 : PREVIEW_MAX_STRING_CHARS
  const maxChars = complete ? 128_000_000 : PREVIEW_MAX_CHARS
  const state = {
    nodes: 0,
    truncated: false,
    seen: new WeakSet<object>(),
  }
  const visit = (candidate: unknown, depth: number): unknown => {
    if (state.nodes >= maxNodes || depth > maxDepth) {
      state.truncated = true
      return '… preview limit reached …'
    }
    state.nodes += 1
    if (typeof candidate === 'string') {
      if (candidate.length <= maxString) return candidate
      state.truncated = true
      return `${candidate.slice(0, maxString)}…`
    }
    if (candidate === null || typeof candidate !== 'object') return candidate
    if (state.seen.has(candidate)) {
      state.truncated = true
      return '[Circular]'
    }
    state.seen.add(candidate)
    try {
      const toJSON = (candidate as { toJSON?: unknown }).toJSON
      if (typeof toJSON === 'function') {
        const projected = toJSON.call(candidate)
        if (projected !== candidate) return visit(projected, depth + 1)
      }
      if (Array.isArray(candidate)) {
        const itemCount = Math.min(candidate.length, maxItems)
        if (itemCount < candidate.length) state.truncated = true
        const result: unknown[] = []
        for (let index = 0; index < itemCount && state.nodes < maxNodes; index += 1) {
          result.push(visit(candidate[index], depth + 1))
        }
        if (result.length < candidate.length) { state.truncated = true; result.push(`… ${countLabel(candidate.length - result.length, 'more item')} omitted …`) }
        return result
      }
      const keys = Object.keys(candidate)
      const keyCount = Math.min(keys.length, maxKeys)
      if (keyCount < keys.length) state.truncated = true
      const result: Record<string, unknown> = {}
      for (let index = 0; index < keyCount && state.nodes < maxNodes; index += 1) {
        const key = keys[index]
        if (['import_draft_token', 'source_secret_session_id', 'protected_import_session_id'].includes(key)) { result[key] = PROTECTED_SESSION_TOKEN_VALUE; continue }
        try {
          const child = (candidate as Record<string, unknown>)[key]
          result[key] = visit(child, depth + 1)
        } catch {
          result[key] = '[Unable to preview value]'
        }
      }
      if (Object.keys(result).length < keys.length) { state.truncated = true; result['…'] = `${countLabel(keys.length - Object.keys(result).length, 'more field')} omitted` }
      return result
    } finally {
      state.seen.delete(candidate)
    }
  }
  const text = JSON.stringify(visit(value, 0), null, 2) ?? String(value)
  if (text.length <= maxChars) {
    return { text, truncated: state.truncated }
  }
  return {
    text: `${text.slice(0, maxChars)}\n…`,
    truncated: true,
  }
}

/**
 * The Runtime tab's table for another generated script: when an import
 * generated several and another one is selected, settingsScript is the script
 * the table reviews and edits (`script` stays the review's own draft, and the
 * table's edits have their own baseline, identified by settingsIdentity). A
 * host that passes settingsScript must pass onSettingsScriptApplied with it,
 * which receives that table's applies; onSettingsApplied keeps receiving the
 * applies that edit `script` (Data tab parameters, guided repairs), so each
 * result replaces the script it was made from and never lands on `script`.
 */
type SelectedScriptSettingsProps =
  | { settingsScript?: undefined; onSettingsScriptApplied?: undefined }
  | { settingsScript: ScriptDefinition | undefined; onSettingsScriptApplied: (result: SettingsResult) => void }

type Props = ReviewProps & SelectedScriptSettingsProps

interface ReviewProps {
  title: string
  reviewGeneration?: string | number
  subtitle?: ReactNode
  subtitleInline?: boolean
  hideHeaderActions?: boolean
  readinessMessage?: string
  tabbed?: boolean
  onSettingsApplied?: (result: SettingsResult) => void
  /** Names the script under review so a switch between same-named scripts starts a new settings baseline. */
  settingsIdentity?: string
  /** The protected import session a settings, collection-values or transport apply replaces (see ImportSettingsProvider). */
  settingsImportSessionId?: string
  settingsDisabled?: boolean
  /** Why runtime settings cannot be edited, shown above the settings table while settingsDisabled. */
  settingsDisabledReason?: string
  /** Names the script the settings table shows, in its heading. */
  settingsScriptLabel?: string
  /** Shown above the settings table, such as a script selector. */
  settingsHeader?: ReactNode
  onSettingsBusyChange?: (busy: boolean) => void
  runtimeContent?: ReactNode
  dataContent?: ReactNode
  /** The host renders its own allocation preview for the Allocation subtab. */
  hostAllocationPreview?: boolean
  batchControls?: ReactNode
  /**
   * The scripts an earlier import already saved and what the save does to
   * each (update as a new version, or copy). Its choices also start each
   * unset input from how the updated scripts supplied it.
   */
  existingScripts?: { choices: ImportSaveChoices; labels: readonly string[] }
  compactReview?: boolean
  showOriginalDiagnostics?: boolean
  showCredentials?: boolean
  showDataReview?: boolean
  reviewNavigation?: ReactNode
  credentialTarget?: HTMLElement | null
  credentialIntroduction?: ReactNode
  script: ScriptDefinition
  previewData?: unknown
  warnings?: string[]
  warningsTitle?: string
  reviewSummary?: JMeterReviewSummary
  diagnostics?: {code?: string; source_ref?: string; element: string; detail: string; resolution?: string; severity: 'blocker' | 'warning' | 'info'; location?: string}[]
  /** A resolution the importer offers for an issue outside the review tabs. */
  issueAction?: (issue: GroupedImportWorkspaceIssue) => ImportIssueAction | undefined
  /**
   * Where credential setup happens when this review does not show its
   * Credentials tab (showCredentials false): the readiness links go there.
   */
  onCredentialSetup?: () => void
  unsupportedElements?: string[]
  reviewSections?: ImportReviewSection[]
  // Collection-wide values, applied across every script of the import at once.
  // sharedValueScripts carries the whole batch: the panel is import-wide even
  // though the rest of this review is scoped to one script.
  sharedValues?: SharedValues
  sharedValueScripts?: ScriptDefinition[]
  onSharedValuesApplied?: (
    scripts: ScriptDefinition[],
    diffs: SharedValueDiff[],
    refreshed?: SharedValues,
    importDraftExpiresAt?: (string | null)[],
    replacedSession?: ReplacedImportSessions,
  ) => void
  /** Per-script protected sessions of a multi-script draft that a collection-values apply replaces. */
  sharedValuesImportSessionIds?: string[]
  parameterization?: Parameterization
  /**
   * Applies Transport panel choices (HTTP version per origin). The panel shows
   * for HTTP-family drafts only when this is set; the callback receives the
   * server-edited draft and its rotated import-draft expiry.
   */
  onTransportApplied?: (script: ScriptDefinition, importDraftExpiresAt?: string, replacedSession?: { import_session_id: string; expires_at?: string }) => void
  /** Findings the Transport panel reads (origin_advertises_h3); defaults to diagnostics. */
  transportDiagnostics?: ReadonlyArray<{ code?: string; location?: string }>
  onParameterizationApplied?: (
    script: ScriptDefinition,
    diffs: ParameterizationDiff[],
    selectedIds: string[],
    importDraftExpiresAt?: string,
  ) => void
  secretBindingRequirements?: SecretBindingRequirement[]
  sourceMigrationRequirements?: SecretBindingRequirement[]
  preserveSourceSessionAfterApply?: boolean
  onSecretBindingsApply?: (bindings: SecretBindingSelection[]) => void | Promise<void>
  onSecretBindingsErrorChange?: (message: string) => void
  projectId?: string
  secretReloadGeneration?: number
  sourceSecretSessionId?: string
  sourceSecretSessionExpiresAt?: string
  sourceSecretMigrationAllowed?: boolean
  protectedImportSessionExpiresAt?: string
  importDraftExpiresAt?: string
  onSourceSecretSessionSettled?: (
    sourceSecretSessionId: string,
    migrationSelections: SecretBindingSelection[],
  ) => void
  credentialReviewRef?: MutableRefObject<SecretBindingReviewHandle | null>
  onCredentialsPreparedChange?: (prepared: PreparedSecretBindings | null) => void
  saving?: boolean
  saveDisabled?: boolean
  saveDisabledReason?: string
  reviewBusy?: boolean
  onReviewBusyChange?: (busy: boolean) => void
  onCredentialActionStart?: (action: CredentialAction) => void
  // The step a running save or save-and-open is on, shown in the header's
  // status line. action names the button that started it, once known.
  progress?: { label: string; action?: CredentialAction }
  saveLabel?: string
  editLabel?: string
  previewTitle?: string
  sourceFocusRequest?: ImportSourceIssueFocus | null
  previewAside?: ReactNode
  showPreview?: boolean
  previewInitiallyOpen?: boolean
  showPreviewAside?: boolean
  onSave?: () => void
  onEdit?: () => void
  // Disables the edit button, with this reason, while the page cannot open
  // the draft in the editor (a validation or save in progress).
  editDisabledReason?: string
  // Replaces the save button once the reviewed draft is already saved, so the
  // review offers the next step instead of explaining why saving is disabled.
  savedAction?: { label: string; onClick: () => void }
  /** Host-managed tab list rendered inline on the left of the unified sticky top bar. */
  externalTabs?: ReactNode
  /** Programmatic tab focus request from an external toolbar control. */
  requestedTab?: { tab: ImportReviewTab; revision: number } | null
  /** Importer-specific save target controls offloaded to the right rail when hosted. */
  extraSaveTargets?: ReactNode
  /** Optional primitive signature for extraSaveTargets so rail updates stay memo-friendly. */
  extraSaveTargetsKey?: string
  /** Importer-specific conversion reference details offloaded to the right rail when hosted. */
  extraReferenceContent?: ReactNode
  /** Optional primitive signature for extraReferenceContent so rail updates stay memo-friendly. */
  extraReferenceKey?: string
  children?: ReactNode
}

export default function ScriptImportReview({
  title,
  reviewGeneration = 0,
  subtitle,
  subtitleInline: _subtitleInline = false,
  hideHeaderActions = false,
  readinessMessage,
  showCredentials: requestedCredentials = true,
  showDataReview: requestedData = true,
  compactReview = false,
  showOriginalDiagnostics = true,
  tabbed = false,
  runtimeContent,
  onSettingsApplied,
  settingsIdentity,
  settingsImportSessionId,
  sharedValuesImportSessionIds,
  settingsDisabled = false,
  settingsDisabledReason,
  settingsScript,
  onSettingsScriptApplied,
  settingsScriptLabel,
  settingsHeader,
  onSettingsBusyChange,
  dataContent,
  hostAllocationPreview = false,
  batchControls,
  existingScripts,
  credentialIntroduction,
  reviewNavigation,
  script,
  previewData,
  warnings = [],
  warningsTitle = 'Warnings',
  unsupportedElements = [],
  diagnostics,
  issueAction,
  onCredentialSetup,
  reviewSummary,
  reviewSections = [],
  sharedValues,
  sharedValueScripts,
  onSharedValuesApplied,
  parameterization,
  onTransportApplied,
  transportDiagnostics,
  onParameterizationApplied,
  secretBindingRequirements = EMPTY_REQUIREMENTS,
  sourceMigrationRequirements,
  preserveSourceSessionAfterApply = false,
  onSecretBindingsApply,
  onSecretBindingsErrorChange,
  projectId,
  secretReloadGeneration = 0,
  sourceSecretSessionId,
  sourceSecretSessionExpiresAt,
  sourceSecretMigrationAllowed = false,
  protectedImportSessionExpiresAt,
  importDraftExpiresAt,
  onSourceSecretSessionSettled,
  credentialReviewRef,
  credentialTarget,
  onCredentialsPreparedChange,
  saving = false,
  saveDisabled = false,
  saveDisabledReason,
  reviewBusy = false,
  onReviewBusyChange,
  onCredentialActionStart,
  progress,
  saveLabel = 'Save to script library',
  editLabel = 'Open in Visual Editor',
  previewTitle = 'Generated Script Preview',
  previewAside,
  sourceFocusRequest,
  showPreview: requestedPreview = true,
  previewInitiallyOpen = false,
  showPreviewAside: requestedSource = true,
  onSave,
  onEdit,
  editDisabledReason,
  savedAction,
  externalTabs,
  requestedTab,
  extraSaveTargets,
  extraSaveTargetsKey,
  extraReferenceContent,
  extraReferenceKey,
  children,
}: Props) {
  void _subtitleInline
  const railHost = useImportReviewRailHost()
  const [settingsBusy, setSettingsBusy] = useState(false)
  const settingsBusyRef = useRef(false)
  // Where the importer saves, offered in the right rail when hosted (or inline when standalone).
  const importDestination = useImportDestination()
  const [activeReviewTab, setActiveReviewTab] = useState<ImportReviewTab>('review')
  usePublishReviewedImportScript(script, activeReviewTab === 'data' ? 'parameter-data' : 'imported-metadata')
  const lastRequestedTabRevRef = useRef(0)
  useEffect(() => {
    if (!requestedTab || requestedTab.revision === lastRequestedTabRevRef.current) return
    lastRequestedTabRevRef.current = requestedTab.revision
    setActiveReviewTab(requestedTab.tab)
  }, [requestedTab])
  const [sourceIssueFocus, setSourceIssueFocus] = useState<ImportSourceIssueFocus | null>(null)
  const sourceIssueFocusRevision = useRef(0)
  const focusIssueSource = (issue: GroupedImportWorkspaceIssue) => {
    const occurrence = issue.occurrences[0]
    sourceIssueFocusRevision.current += 1
    setSourceIssueFocus({
      revision: sourceIssueFocusRevision.current,
      title: issue.title,
      source: occurrence?.source || '',
      description: occurrence?.description || '',
    })
  }
  useEffect(() => {
    if (!sourceFocusRequest) return
    sourceIssueFocusRevision.current += 1
    setSourceIssueFocus({ ...sourceFocusRequest, revision: sourceIssueFocusRevision.current })
    setActiveReviewTab('source')
  }, [sourceFocusRequest])
  const showCredentials = requestedCredentials && (!tabbed || activeReviewTab === 'credentials')
  const showDataReview = requestedData && (!tabbed || activeReviewTab === 'data')
  const showPreview = requestedPreview && (!tabbed || activeReviewTab === 'dsl')
  const showPreviewAside = requestedSource && (!tabbed || activeReviewTab === 'source')
  const reviewSummaryRef = useRef<HTMLDivElement>(null)
  const hadScriptRef = useRef(false)
  useEffect(() => {
    const hasScript = Boolean(script)
    if (hasScript && !hadScriptRef.current) {
      reviewSummaryRef.current?.focus({ preventScroll: true })
    }
    hadScriptRef.current = hasScript
    setSourceIssueFocus(null)
  }, [reviewGeneration, script])
  const hasUnresolvedSecretBindings = secretBindingRequirements.length > 0
  const allRemainingRequirementsPreserveValues = requirementsPreserveDestinationValues(secretBindingRequirements)
  const internalBindingReviewRef = useRef<SecretBindingReviewHandle | null>(null)
  const bindingReviewRef = credentialReviewRef || internalBindingReviewRef
  const [preparedSecrets, setPreparedSecrets] = useState<PreparedSecretBindings | null>(null)
  const [credentialEditing, setCredentialEditing] = useState(false)
  const credentialEditingRef = useRef(false)
  const [credentialAction, setCredentialAction] = useState<CredentialAction | null>(null)
  const [parameterizationApplying, setParameterizationApplying] = useState(false)
  const [sharedValuesApplying, setSharedValuesApplying] = useState(false)
  const [transportApplying, setTransportApplying] = useState(false)
  const [importDraftExpiryGeneration, setImportDraftExpiryGeneration] = useState(0)
  const [previewExportError, setPreviewExportError] = useState('')
  const [configuredCredentialReviewIdentity, setConfiguredCredentialReviewIdentity] = useState('')
  const saveDisabledReasonId = useId()
  const parameterizationApplyingRef = useRef(false)
  const sharedValuesApplyingRef = useRef(false)
  const transportApplyingRef = useRef(false)
  const credentialActionRequestRef = useRef<CredentialActionRequest | null>(null)
  const credentialActionRequestIdRef = useRef(0)
  const reviewIdentity = String(reviewGeneration)
  const projectSecretsConfiguredForReview = configuredCredentialReviewIdentity === reviewIdentity
  const currentReviewIdentityRef = useRef(reviewIdentity)
  currentReviewIdentityRef.current = reviewIdentity
  const currentHasUnresolvedSecretBindingsRef = useRef(hasUnresolvedSecretBindings)
  currentHasUnresolvedSecretBindingsRef.current = hasUnresolvedSecretBindings
  const currentRemainingRequirementsPreserveValuesRef = useRef(allRemainingRequirementsPreserveValues)
  currentRemainingRequirementsPreserveValuesRef.current = allRemainingRequirementsPreserveValues
  const visibleSaveDisabledReason = saveDisabled && !savedAction
    ? saveDisabledReason?.trim() || 'Saving is unavailable for this reviewed import. Correct the required choices shown on this page and try again.'
    : ''
  const defaultConfigureLaterCount = useMemo(
    () => new Set(secretBindingRequirements.filter(requirement => (
      requirementNeedsSecretBinding(requirement)
    )).map(requirement => {
      const name = requirement.suggested_name?.trim()
      if (!name) return ''
      const scope = typeof requirement.script_index === 'number'
        ? `index:${requirement.script_index}`
        : requirement.script_id
          ? `id:${requirement.script_id}`
          : requirement.script_name
            ? `name:${requirement.script_name}`
            : 'unscoped'
      return `${scope}:${name}`
    }).filter(Boolean)).size,
    [secretBindingRequirements],
  )
  const credentialsValid = !hasUnresolvedSecretBindings || (preparedSecrets?.valid ?? true)
  const credentialHandlerUnavailable = hasUnresolvedSecretBindings && !onSecretBindingsApply
  const configureLaterCount = preparedSecrets?.configureLaterCount ?? defaultConfigureLaterCount
  const selectedBindingCount = preparedSecrets?.selectedBindingCount
    ?? secretBindingRequirements.filter(requirementNeedsSecretBinding).length
  const deferredSaveLabel = /^Save to script library$/i.test(saveLabel) ? 'Save' : saveLabel
  const resolvedSaveLabel = hasUnresolvedSecretBindings && configureLaterCount > 0
    ? `${deferredSaveLabel} with ${configureLaterCount} secret${configureLaterCount === 1 ? '' : 's'} to configure`
    : saveLabel
  const resolvedEditLabel = hasUnresolvedSecretBindings && configureLaterCount > 0
    ? `${editLabel} with ${configureLaterCount} secret${configureLaterCount === 1 ? '' : 's'} to configure`
    : editLabel

  const reportInternalReviewBusy = useCallback((options?: { parameterization?: boolean; credentials?: boolean; sharedValues?: boolean; transport?: boolean }) => {
    const parameterizationBusy = options?.parameterization ?? parameterizationApplyingRef.current
    const credentialsBusy = options?.credentials ?? credentialActionRequestRef.current !== null
    const sharedValuesBusy = options?.sharedValues ?? sharedValuesApplyingRef.current
    const transportBusy = options?.transport ?? transportApplyingRef.current
    onReviewBusyChange?.(parameterizationBusy || credentialsBusy || sharedValuesBusy || transportBusy || settingsBusyRef.current || credentialEditingRef.current)
  }, [onReviewBusyChange])

  const handleSettingsBusyChange = useCallback((busy: boolean) => { settingsBusyRef.current = busy; setSettingsBusy(busy); onSettingsBusyChange?.(busy || credentialEditingRef.current); reportInternalReviewBusy() }, [reportInternalReviewBusy, onSettingsBusyChange])
  // The review's own settings editor and a selected script's (settingsScript)
  // are busy together: either one holds saving.
  const reviewSettingsBusyRef = useRef(false)
  const selectedScriptSettingsBusyRef = useRef(false)
  const handleReviewSettingsBusyChange = useCallback((busy: boolean) => { reviewSettingsBusyRef.current = busy; handleSettingsBusyChange(busy || selectedScriptSettingsBusyRef.current) }, [handleSettingsBusyChange])
  const handleSelectedScriptSettingsBusyChange = useCallback((busy: boolean) => { selectedScriptSettingsBusyRef.current = busy; handleSettingsBusyChange(busy || reviewSettingsBusyRef.current) }, [handleSettingsBusyChange])

  const handleCredentialEditingChange = useCallback((editing: boolean) => {
    credentialEditingRef.current = editing
    setCredentialEditing(editing)
    onSettingsBusyChange?.(editing || settingsBusyRef.current)
    reportInternalReviewBusy()
  }, [onSettingsBusyChange, reportInternalReviewBusy])

  const clearCredentialAction = useCallback(() => {
    credentialActionRequestRef.current = null
    setCredentialAction(null)
    reportInternalReviewBusy({ credentials: false })
  }, [reportInternalReviewBusy])

  const handleParameterizationApplyingChange = useCallback((applying: boolean) => {
    parameterizationApplyingRef.current = applying
    setParameterizationApplying(applying)
    reportInternalReviewBusy({ parameterization: applying })
  }, [reportInternalReviewBusy])

  const handleTransportApplyingChange = useCallback((applying: boolean) => {
    transportApplyingRef.current = applying
    setTransportApplying(applying)
    reportInternalReviewBusy({ transport: applying })
  }, [reportInternalReviewBusy])

  const handleSharedValuesApplyingChange = useCallback((applying: boolean) => {
    sharedValuesApplyingRef.current = applying
    setSharedValuesApplying(applying)
    reportInternalReviewBusy({ sharedValues: applying })
  }, [reportInternalReviewBusy])

  const [configuredSecretsSeq, setConfiguredSecretsSeq] = useState(0)
  const handleProjectSecretsConfigured = useCallback((names: readonly string[]) => {
    if (names.length > 0) {
      setConfiguredCredentialReviewIdentity(reviewIdentity)
      setConfiguredSecretsSeq(current => current + 1)
    }
  }, [reviewIdentity])

  useEffect(() => {
    const request = credentialActionRequestRef.current
    if (!request) return

    if (request.sourceIdentity !== reviewIdentity) {
      clearCredentialAction()
      return
    }

    if (
      request.phase !== 'awaiting-resolution'
      || (hasUnresolvedSecretBindings && !allRemainingRequirementsPreserveValues)
    ) return
    clearCredentialAction()
    request.handler?.()
  }, [allRemainingRequirementsPreserveValues, clearCredentialAction, hasUnresolvedSecretBindings, reviewIdentity])

  useEffect(() => {
    if (hasUnresolvedSecretBindings) return
    setPreparedSecrets(null)
    // A binding commit can render the resolved draft before its awaited
    // callback advances the queued action from `applying` to
    // `awaiting-resolution`. Keep that exact request alive; runAction will
    // dispatch it as soon as the commit promise resumes. Clearing it here
    // would resolve the references but silently drop the user's Save/Edit.
    if (!credentialActionRequestRef.current) clearCredentialAction()
  }, [clearCredentialAction, hasUnresolvedSecretBindings])

  useEffect(() => {
    handleParameterizationApplyingChange(false)
  }, [handleParameterizationApplyingChange, parameterization, reviewIdentity])

  useEffect(() => {
    handleSharedValuesApplyingChange(false)
  }, [handleSharedValuesApplyingChange, sharedValues, reviewIdentity])

  useEffect(() => {
    const expiry = Date.parse(importDraftExpiresAt || '')
    if (!Number.isFinite(expiry) || expiry <= Date.now()) return
    const timeout = window.setTimeout(
      () => setImportDraftExpiryGeneration(current => current + 1),
      Math.min(expiry - Date.now() + 10, 2_147_483_647),
    )
    return () => window.clearTimeout(timeout)
  }, [importDraftExpiresAt, importDraftExpiryGeneration])

  useEffect(() => () => {
    credentialActionRequestIdRef.current += 1
    credentialActionRequestRef.current = null
    parameterizationApplyingRef.current = false
    sharedValuesApplyingRef.current = false
    transportApplyingRef.current = false
    onReviewBusyChange?.(false)
  }, [onReviewBusyChange])

  useEffect(() => {
    onCredentialsPreparedChange?.(preparedSecrets)
  }, [onCredentialsPreparedChange, preparedSecrets])

  const applySecretBindings = useCallback(async (bindings: SecretBindingSelection[]) => {
    if (reviewIdentity !== currentReviewIdentityRef.current) {
      throw new Error('The import result changed while credentials were being prepared. Review the current draft and try again.')
    }
    const request = credentialActionRequestRef.current
    if (request) {
      if (request.phase !== 'committing' || request.sourceIdentity !== currentReviewIdentityRef.current) {
        throw new Error('The import result changed while credentials were being prepared. Review the current draft and try again.')
      }
      request.phase = 'applying'
    }
    await onSecretBindingsApply?.(bindings)
    if (request && credentialActionRequestRef.current === request) {
      if (request.sourceIdentity !== currentReviewIdentityRef.current) {
        credentialActionRequestRef.current = null
        setCredentialAction(null)
        reportInternalReviewBusy({ credentials: false })
        throw new Error('The import result changed while credentials were being prepared. Review the current draft and try again.')
      }
      request.phase = 'awaiting-resolution'
    }
  }, [onSecretBindingsApply, reportInternalReviewBusy, reviewIdentity])

  const runAction = async (action: CredentialAction) => {
    if (credentialEditingRef.current || settingsBusyRef.current || importDraftExpired || parameterizationApplyingRef.current || sharedValuesApplyingRef.current || transportApplyingRef.current || reviewBusy) return
    if (!hasUnresolvedSecretBindings) {
      if (action === 'save') onSave?.()
      if (action === 'edit') onEdit?.()
      return
    }
    if (!onSecretBindingsApply || !bindingReviewRef.current || !credentialsValid || credentialActionRequestRef.current) return
    // Give importers a synchronous boundary to freeze replace targets and
    // operation identity before credential preparation performs any awaits.
    onCredentialActionStart?.(action)
    const request: CredentialActionRequest = {
      id: ++credentialActionRequestIdRef.current,
      action,
      handler: action === 'save' ? onSave : onEdit,
      sourceIdentity: reviewIdentity,
      phase: 'committing',
    }
    credentialActionRequestRef.current = request
    setCredentialAction(action)
    reportInternalReviewBusy({ credentials: true })
    const committed = await bindingReviewRef.current.commit()
    if (credentialActionRequestRef.current !== request) return
    if (!committed) {
      clearCredentialAction()
      return
    }
    if (selectedBindingCount === 0) {
      clearCredentialAction()
      request.handler?.()
      return
    }
    // onApply normally moves the review to a requirements-free render. If it
    // completed synchronously without doing so, keep the action queued for the
    // exact same review generation instead of firing against stale props.
    if (request.phase === 'applying') request.phase = 'awaiting-resolution'
    if (
      request.phase === 'awaiting-resolution'
      && (
        !currentHasUnresolvedSecretBindingsRef.current
        || currentRemainingRequirementsPreserveValuesRef.current
      )
    ) {
      clearCredentialAction()
      request.handler?.()
    }
  }
  const sourceVisited = useRef(false)
  if (showPreviewAside) sourceVisited.current = true
  const [previewSection, setPreviewSection] = useState('all')
  const [previewSearch, setPreviewSearch] = useState('')
  const [previewAction, setPreviewAction] = useState('')
  const [previewWrap, setPreviewWrap] = useCodeLineWrapPreference()
  const [previewFocus, setPreviewFocus] = useState(false)
  const previewEntries = useMemo(() => importActionEntries(script), [script])
  const selectedPreviewAction = previewEntries.find(entry => entry.path === previewAction)
  const filteredPreviewEntries = previewEntries.filter(entry => `${entry.path} ${entry.action.name} ${entry.action.type}`.toLowerCase().includes(previewSearch.toLowerCase()))
  const showPreviewToolbar = compactReview || tabbed
  const dedicatedPreviewTab = tabbed || previewInitiallyOpen
  const preview = useMemo(() => {
    if (!showPreview) return null
    if (showPreviewToolbar && selectedPreviewAction) {
      return previewJSON(selectedPreviewAction.action, false)
    }
    if (showPreviewToolbar && previewSection !== 'all') {
      return previewJSON({ [previewSection]: script[previewSection as keyof ScriptDefinition] }, false)
    }
    if (!compactReview && previewData !== undefined) {
      return previewJSON(previewData, false)
    }
    return previewJSON(showPreviewToolbar ? { ...script, metadata: undefined } : previewData ?? { script }, false)
  }, [compactReview, previewData, previewSection, script, selectedPreviewAction, showPreview, showPreviewToolbar])
  const previewInner = preview ? (
    <>
      {showPreviewToolbar && <div className="lr-preview-toolbar import-review-toolbar"><label>Section<select value={previewSection} onChange={e => { setPreviewSection(e.target.value); setPreviewAction('') }}>{['all', 'config', 'parameters', 'data_sources', 'init', 'actions', 'teardown'].map(section => <option key={section} value={section}>{section}</option>)}</select></label><label>Find action<input type="search" autoComplete="off" value={previewSearch} onChange={e => { setPreviewSearch(e.target.value); setPreviewAction('') }} /></label><label>Jump to action<select value={previewAction} onChange={e => { setPreviewAction(e.target.value); if (e.target.value) setPreviewSection(e.target.value.split('[')[0]) }}><option value="">Section overview</option>{filteredPreviewEntries.slice(0, 500).map(entry => <option key={entry.path} value={entry.path}>{entry.path} · {entry.action.name || entry.action.type}</option>)}</select></label><span>{filteredPreviewEntries.length} matching actions{filteredPreviewEntries.length > 500 ? ' · showing first 500, refine search to see more' : ''}</span><CodeLineWrapToggle wrapLines={previewWrap} onChange={setPreviewWrap} /><button type="button" className="btn btn-secondary btn-sm" onClick={() => setPreviewFocus(v => !v)}>{previewFocus ? 'Restore preview' : 'Expand preview'}</button></div>}
      {preview.truncated && (
        <div className="script-import-review-preview-note" role="status">
          Preview truncated for browser performance. The on-screen view is partial. Select an individual action or download the complete review JSON. You can save a blocked draft without reviewing every action.
        </div>
      )}
      <div className="script-import-review-preview-export-row">
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => {
          setPreviewExportError('')
          try {
            const full = previewJSON(compactReview ? { script } : previewData ?? { script }, true)
            if (full.truncated) throw new Error('The full review exceeds the export safety limit. No partial file was downloaded.')
            const url = URL.createObjectURL(new Blob([full.text], { type: 'application/json' }))
            const link = document.createElement('a')
            link.href = url
            link.download = `${(script.name || 'script').replace(/[^a-zA-Z0-9_.-]/g, '_')}.review.json`
            link.click()
            const revokeURL = URL.revokeObjectURL.bind(URL)
            setTimeout(() => revokeURL(url), 1000)
          } catch (error) {
            setPreviewExportError(error instanceof Error ? error.message : 'Unable to export the review.')
          }
        }}>Download complete review JSON</button>
        <span className="script-import-review-preview-caption">The downloaded review JSON includes every generated action as converted. The on-screen view shows the selected section or action.</span>
      </div>
      {previewExportError && <p role="alert">{previewExportError}</p>}
      <LinkedCodePane
        value={preview.text}
        language="json"
        semanticMode="apex-dsl"
        ariaLabel={`${previewTitle} JSON`}
        maxHeight={previewFocus ? '75vh' : '560px'}
        wrapLines={previewWrap}
        searchQuery={previewSearch}
      />
    </>
  ) : null
  const previewPane = preview ? (
    <details className="script-import-review-preview" open={dedicatedPreviewTab || undefined}>
      <summary>
        <h4>{previewTitle}{dedicatedPreviewTab && (compactReview || tabbed) ? ' — read-only' : ''}</h4>
      </summary>
      {previewInner}
    </details>
  ) : null
  const sortedReviewSections = [...reviewSections].sort((a, b) => {
    const left = severityRank[String(a.severity || '').toLowerCase()] ?? 3
    const right = severityRank[String(b.severity || '').toLowerCase()] ?? 3
    if (left !== right) return left - right
    return a.title.localeCompare(b.title)
  })
  const blockerDetails: IssueDetail[] = sortedReviewSections
    .filter(section => section.severity === 'blocker')
    .flatMap(section => section.items.length > 0
      ? section.items.map((item, index) => ({
          id: `${section.key}-blocker-${index}`,
          severity: 'blocker' as const,
          title: section.title,
          description: item,
          source: section.summary || 'Import review',
        }))
      : [{
          id: `${section.key}-blocker`,
          severity: 'blocker' as const,
          title: section.title,
          description: section.summary,
          source: 'Import review',
        }])
  const warningDetails: IssueDetail[] = [
    ...sortedReviewSections
      .filter(section => section.severity === 'warning')
      .flatMap(section => section.items.length > 0
        ? section.items.map((item, index) => ({
            id: `${section.key}-warning-${index}`,
            severity: 'warning' as const,
            title: section.title,
            description: item,
            source: section.summary || 'Import review',
          }))
        : [{
            id: `${section.key}-warning`,
            severity: 'warning' as const,
            title: section.title,
            description: section.summary,
            source: 'Import review',
          }]),
    ...warnings.map((warning, index) => ({
      id: `import-warning-${index}`,
      severity: 'warning' as const,
      title: warningsTitle.replace(/\s*\(\d+\)\s*$/, ''),
      description: warning,
      source: 'Import conversion',
    })),
  ]
  const infoDetails: IssueDetail[] = sortedReviewSections
    .filter(section => section.severity !== 'blocker' && section.severity !== 'warning')
    .flatMap(section => section.items.length > 0
      ? section.items.map((item, index) => ({
          id: `${section.key}-info-${index}`,
          severity: 'info' as const,
          title: section.title,
          description: item,
          source: section.summary || 'Import review',
        }))
      : [{
          id: `${section.key}-info`,
          severity: 'info' as const,
          title: section.title,
          description: section.summary,
          source: 'Import review',
        }])
  const diagnosticStrings = diagnostics?.length ? diagnostics.map(item => `${item.element}${item.location ? ` at ${item.location}` : ''} [${item.severity}]: ${item.detail}`) : unsupportedElements
  const conversionNotes: IssueDetail[] = (reviewSummary && diagnostics != null ? [] : diagnosticStrings).filter(item => /\[info\]/i.test(item)).map((item, index) => ({ id: `conversion-note-${index}`, severity: 'info', title: 'Conversion note', description: item, source: 'Import conversion' }))
  const unsupportedDetails: IssueDetail[] = diagnosticStrings.filter(item => !/\[(info|blocker)\]/i.test(item)).map((item, index) => ({
    id: `unsupported-${index}`,
    severity: 'warning' as const,
    title: 'Unsupported element',
    description: item,
    source: 'Import conversion',
  }))
  for (const [index, item] of diagnosticStrings.filter(item => /\[blocker\]/i.test(item)).entries()) {
    if (!blockerDetails.some(existing => existing.description === item)) blockerDetails.push({id: `conversion-blocker-${index}`, severity: 'blocker', title: 'Blocking conversion failure', description: item, source: 'Import conversion'})
  }
  const normalizedDiagnostics = reviewSummary && diagnostics != null
  const actionableReviewIssues: ImportWorkspaceIssue[] = normalizedDiagnostics
    ? diagnostics.map((item, index) => ({
        id: `jmeter-${item.source_ref || item.location || index}-${item.code || index}`,
        identity: `jmeter-${item.source_ref || item.location || index}-${item.code || index}`,
        onSelect: () => setActiveReviewTab('source'),
        severity: item.severity,
        title: importDiagnosticTitle(item),
        code: item.code,
        location: item.location,
        ...(item.resolution ? { resolution: item.resolution } : {}),
        description: item.detail,
        source: [item.source_ref, item.location].filter(Boolean).join(' · ') || 'Import conversion',
      }))
    : [...blockerDetails, ...warningDetails, ...infoDetails, ...unsupportedDetails]
  const groupedReviewIssues = normalizedDiagnostics ? [] : groupImportWorkspaceIssues(actionableReviewIssues)
  const groupedReviewIssueCount = normalizedDiagnostics
    ? reviewSummary.blocking_behaviors + reviewSummary.review_behaviors
    : groupedReviewIssues.length
  const warningIssueCount = groupedReviewIssues.filter(issue => issue.severity === 'warning').length
  const noteIssueCount = groupedReviewIssues.filter(issue => issue.severity === 'info').length
  const blockingIssueCount = groupedReviewIssues.filter(issue => issue.severity === 'blocker' || issue.severity === 'error').length
  const preservedCredentialCount = secretBindingRequirements.filter(requirement => requirement.destination_value_preserved === true).length
  const credentialSetupCount = secretBindingRequirements.filter(requirementNeedsSecretBinding).length
  // Neither kept as a usable value nor replaceable by a project secret.
  const keptAsRecordedCredentialCount = secretBindingRequirements.length - preservedCredentialCount - credentialSetupCount
  const sharedDataCandidates = onSharedValuesApplied ? sharedValues?.candidates || [] : []
  const requiredDataCount = sharedDataCandidates.filter(candidate => candidate.kind === 'source_variable').length
  const optionalDataCount = sharedDataCandidates.filter(candidate => candidate.kind !== 'source_variable').length
    + (onParameterizationApplied ? parameterization?.suggestions?.length || 0 : 0)
  const hasParameterizationReview = !!parameterization && (!!parameterization.aura_payload || (!!onParameterizationApplied && (parameterization.suggestions?.length ?? 0) > 0))
  const protectedSessionLabel = protectedImportExpiryLabel(protectedImportSessionExpiresAt)
  const importDraftExpiry = importDraftExpiryStatus(importDraftExpiresAt)
  const importDraftExpired = importDraftExpiry?.expired === true
  const importDraftUrgent = Boolean(
    importDraftExpiry
    && !importDraftExpired
    && importDraftExpiresAt
    && Number.isFinite(Date.parse(importDraftExpiresAt))
    && Date.parse(importDraftExpiresAt) - Date.now() <= 5 * 60_000,
  )
  const compactHeader = compactReview || tabbed
  // A review that does not show credentials has no Credentials tab to badge
  // or link to: its host names where credentials are set up instead.
  const credentialsTabHidden = tabbed && !requestedCredentials
  // Without a tab or a host destination, the count is shown as plain text.
  const credentialLink = (label: ReactNode) => credentialsTabHidden && !onCredentialSetup
    ? <span>{label}</span>
    : <button type="button" onClick={credentialsTabHidden ? onCredentialSetup : () => setActiveReviewTab('credentials')}>{label}</button>
  const hasReviewBlockers = normalizedDiagnostics
    ? reviewSummary.blocking_behaviors > 0
    : actionableReviewIssues.some(issue => issue.severity === 'blocker' || issue.severity === 'error')

  const settingsEditorDisabled = credentialEditing || settingsDisabled || saving || reviewBusy || importDraftExpired || parameterizationApplying || sharedValuesApplying || transportApplying || credentialAction !== null
  const statusHeadline = progress
    ? progress.label
    : readinessMessage || (hasReviewBlockers ? 'Import review has blockers. Resolve them before replay.' : 'Import review ready. Review blockers and warnings before saving.')
  const readinessSummaryString = normalizedDiagnostics
    ? `${reviewSummary.blocking_behaviors} blocking behaviors · ${reviewSummary.review_behaviors} behaviors requiring review · ${reviewSummary.unsupported_behaviors} unsupported behaviors · ${reviewSummary.warnings} warnings · ${reviewSummary.informational} informational findings`
    : `${groupedReviewIssueCount} finding${groupedReviewIssueCount === 1 ? '' : 's'} · ${blockingIssueCount} blocking · ${warningIssueCount} warning${warningIssueCount === 1 ? '' : 's'} · ${noteIssueCount} note${noteIssueCount === 1 ? '' : 's'}`
  const railTone: ImportReviewRailTone = savedAction
    ? 'saved'
    : hasReviewBlockers
      ? 'blocked'
      : warningIssueCount > 0 || (normalizedDiagnostics && reviewSummary.warnings > 0)
        ? 'warning'
        : 'ready'

  const reimportDisabled = saving || reviewBusy || sharedValuesApplying || credentialAction !== null
  const existingScriptsKey = existingScripts
    ? `${existingScripts.labels.join('\0')}::${importMatchesIdentity(existingScripts.choices.matches)}::${existingScripts.labels.map((_, index) => existingScripts.choices.choiceFor(index)).join(',')}`
    : ''
  const reimportControl = existingScripts?.choices.hasMatches
    ? <ImportExistingScripts choices={existingScripts.choices} labels={existingScripts.labels} disabled={reimportDisabled} />
    : null

  const offloadToRail = railHost.hosted
  const railReviewVisible = offloadToRail && railHost.reviewPanelVisible
  const showInlineWhenCollapsed = !railReviewVisible
  const credentialRecoveryMessage = 'Project-secret values configured during this review remain in Project Secrets independently of script saving. If script saving fails, retrying this save reuses those configured values. Any atomic-save promise on this page applies to scripts, not external secret-store writes.'
  const hasReferencePayload = Boolean(
    (showOriginalDiagnostics && conversionNotes.length > 0)
    || extraReferenceContent
    || onSettingsApplied,
  )

  const conversionNotesKey = showOriginalDiagnostics
    ? conversionNotes.map(note => `${note.id}:${note.title}:${note.description || ''}`).join('\0')
    : ''
  const latestOnCredentialSetupRef = useRef(onCredentialSetup)
  latestOnCredentialSetupRef.current = onCredentialSetup

  usePublishImportReviewRail('base', offloadToRail ? {
    active: true,
    activeReviewTab,
    readiness: {
      tone: railTone,
      headline: statusHeadline,
      summaryText: tabbed ? readinessSummaryString : undefined,
      blockers: blockingIssueCount,
      warnings: warningIssueCount,
      notes: noteIssueCount,
      credentialsToConfigure: credentialSetupCount,
      preservedCredentials: preservedCredentialCount,
      keptAsRecordedCredentials: keptAsRecordedCredentialCount,
      requiredDataCount,
      optionalDataCount,
      onSelectCredentials: credentialsTabHidden
        ? (onCredentialSetup ? () => latestOnCredentialSetupRef.current?.() : undefined)
        : () => setActiveReviewTab('credentials'),
      onSelectData: () => setActiveReviewTab('data'),
      onSelectReview: () => setActiveReviewTab('review'),
    },
    sessionExpiry: importDraftExpiry
      ? {
          label: compactReview && !importDraftExpiry.expired
            ? `Draft repair session expires ${formatDateTime(importDraftExpiresAt!, { seconds: true })}.`
            : importDraftExpiry.label,
          expired: importDraftExpiry.expired,
          urgent: importDraftUrgent,
        }
      : null,
    protectedSessionNote: protectedSessionLabel
      ? `${protectedSessionLabel} Review this draft before the session expires. If it expires, inspect the source again before saving.`
      : null,
    credentialRecoveryNote: projectSecretsConfiguredForReview ? credentialRecoveryMessage : null,
    destination: importDestination && onSave && !savedAction ? importDestination : null,
    extraTargets: (reimportControl || extraSaveTargets) ? <>{reimportControl}{extraSaveTargets}</> : null,
    saveDisabledReason: visibleSaveDisabledReason || null,
    referenceSection: hasReferencePayload
      ? {
          notes: showOriginalDiagnostics && conversionNotes.length > 0 ? conversionNotes : undefined,
          extraContent: (extraReferenceContent || onSettingsApplied)
            ? <>{extraReferenceContent}{onSettingsApplied && <ImportSourceInventory script={script} />}</>
            : undefined,
        }
      : null,
  } : null, [
    offloadToRail,
    activeReviewTab,
    railTone,
    statusHeadline,
    readinessSummaryString,
    normalizedDiagnostics,
    blockingIssueCount,
    warningIssueCount,
    noteIssueCount,
    credentialSetupCount,
    preservedCredentialCount,
    keptAsRecordedCredentialCount,
    requiredDataCount,
    optionalDataCount,
    credentialsTabHidden,
    Boolean(onCredentialSetup),
    compactReview,
    importDraftExpiresAt,
    importDraftExpiry?.label,
    importDraftExpiry?.expired,
    importDraftUrgent,
    protectedSessionLabel,
    projectSecretsConfiguredForReview,
    importDestination,
    Boolean(onSave),
    Boolean(savedAction),
    existingScriptsKey,
    reimportDisabled,
    extraSaveTargetsKey ?? Boolean(extraSaveTargets),
    visibleSaveDisabledReason,
    hasReferencePayload,
    showOriginalDiagnostics,
    conversionNotesKey,
    extraReferenceKey ?? Boolean(extraReferenceContent),
    Boolean(onSettingsApplied),
    script,
  ])

  const actionsInStickyBar = offloadToRail && (tabbed || Boolean(externalTabs))
  const reviewActionsNode = !hideHeaderActions ? (
    <div className="script-import-review-actions">
      {offloadToRail && !railReviewVisible && importDestination && onSave && !savedAction && (
        <button
          type="button"
          className="btn btn-ghost btn-sm script-import-review-destination-pill"
          onClick={railHost.openRailReview}
          title="Open Review & save companion panel to change destination folder"
        >
          Folder: {railHost.destinationLabel || 'Project root'}
        </button>
      )}
      {onEdit && (
        <button
          // In the importer, opening the draft is the step's one primary.
          className={compactReview ? 'btn btn-primary' : 'btn btn-secondary'}
          onClick={() => { void runAction('edit') }}
          disabled={Boolean(editDisabledReason) || credentialEditing || settingsBusy || importDraftExpired || parameterizationApplying || sharedValuesApplying || transportApplying || reviewBusy || !credentialsValid || credentialHandlerUnavailable || credentialAction !== null}
          title={editDisabledReason ? editDisabledReason : importDraftExpired
            ? 'Re-run the import to obtain a fresh credential-preserving draft before editing.'
            : !credentialsValid
              ? 'Enter valid secret reference names before editing this draft.'
              : undefined}
        >
          {credentialAction === 'edit' ? 'Preparing editor…' : progress?.action === 'edit' ? 'Saving and opening…' : compactReview ? editLabel : resolvedEditLabel}
        </button>
      )}
      {savedAction ? (
        <button type="button" className="btn btn-primary" onClick={savedAction.onClick}>{savedAction.label}</button>
      ) : onSave && (
        <button
          className={compactReview && onEdit ? 'btn btn-secondary' : 'btn btn-primary'}
          onClick={() => { void runAction('save') }}
          disabled={credentialEditing || settingsBusy || importDraftExpired || saving || saveDisabled || parameterizationApplying || sharedValuesApplying || transportApplying || reviewBusy || !credentialsValid || credentialHandlerUnavailable || credentialAction !== null}
          aria-describedby={visibleSaveDisabledReason ? saveDisabledReasonId : undefined}
          title={importDraftExpired
            ? 'Re-run the import to obtain a fresh credential-preserving draft before saving.'
            : visibleSaveDisabledReason || undefined}
        >
          {saving && progress?.action !== 'edit' ? 'Saving…' : credentialAction === 'save' ? 'Preparing credentials…' : (compactReview || tabbed) ? saveLabel : resolvedSaveLabel}
        </button>
      )}
    </div>
  ) : null

  const SuggestionsWrapper = offloadToRail ? 'div' : 'details'
  const suggestionsProps = offloadToRail
    ? { className: 'import-review-suggestions import-review-suggestions-flat' }
    : { className: 'import-review-suggestions', open: tabbed || !compactReview }

  const content = (
    <div className={`script-import-review ${compactHeader ? 'script-import-review-compact' : ''}${offloadToRail ? ' script-import-review-hosted' : ''}`}>
      {externalTabs && (
        <div className={`import-review-topbar${reviewActionsNode ? ' has-actions' : ''}`}>
          {externalTabs}
          {actionsInStickyBar && reviewActionsNode && <div className="import-review-topbar-actions">{reviewActionsNode}</div>}
        </div>
      )}
      <div className="script-import-review-header" tabIndex={-1} ref={reviewSummaryRef}>
        <p role="status">{progress ? <><span className="spinner" aria-hidden="true" /> {progress.label}</> : statusHeadline} {' '}
          {!compactHeader && <>{(script.init?.length || 0) + (script.actions?.length || 0) + (script.teardown?.length || 0)} total actions
          {' '}({script.init?.length || 0} initialization, {script.actions?.length || 0} main, {script.teardown?.length || 0} teardown).</>}
        </p>
        <div className="script-import-review-title-line">
          <h3 className={compactHeader ? 'script-import-review-context' : undefined}>{title}</h3>
          {subtitle && <p className="script-import-review-subtitle">{subtitle}</p>}
        </div>
        {!actionsInStickyBar && reviewActionsNode}
      </div>

      {!offloadToRail && importDestination && onSave && !savedAction && (
        <div className="script-import-review-destination">{importDestination}</div>
      )}

      {visibleSaveDisabledReason && (
        <div
          id={saveDisabledReasonId}
          className={railReviewVisible ? 'sr-only' : 'script-import-review-save-disabled-reason'}
          role="status"
        >
          <strong>Why saving is unavailable:</strong> {visibleSaveDisabledReason}
        </div>
      )}

      {showInlineWhenCollapsed && protectedSessionLabel && (
        <div className="script-import-review-session" role="status">
          {protectedSessionLabel} Review this draft before the session expires. If it expires, inspect the source again before saving.
        </div>
      )}

      {importDraftExpiry && (showInlineWhenCollapsed || importDraftExpired || importDraftUrgent) && (
        <div className="script-import-review-session" role={importDraftExpiry.expired ? 'alert' : 'status'}>
          {compactReview && !importDraftExpiry.expired ? `Draft repair session expires ${formatDateTime(importDraftExpiresAt!, { seconds: true })}.` : importDraftExpiry.label}
        </div>
      )}

      {showInlineWhenCollapsed && projectSecretsConfiguredForReview && (
        <div className="script-import-review-session script-import-review-credential-recovery" role="status">
          {credentialRecoveryMessage}
        </div>
      )}

      {offloadToRail && tabbed && normalizedDiagnostics && readinessSummaryString && (
        <span className="sr-only" role="group" aria-label="JMeter review summary">{readinessSummaryString}</span>
      )}
      {!offloadToRail && tabbed && <div className="import-review-readiness" role="status">
        {normalizedDiagnostics
          ? <span role="group" aria-label="JMeter review summary">{readinessSummaryString}</span>
          : <span><strong>{groupedReviewIssueCount}</strong> finding{groupedReviewIssueCount === 1 ? '' : 's'} · {blockingIssueCount} blocking · {warningIssueCount} warning{warningIssueCount === 1 ? '' : 's'} · {noteIssueCount} note{noteIssueCount === 1 ? '' : 's'}</span>}
        {credentialSetupCount > 0 && credentialLink(<><strong>{credentialSetupCount}</strong> credential binding{credentialSetupCount === 1 ? '' : 's'} to configure</>)}
        {preservedCredentialCount > 0 && credentialLink(<><strong>{preservedCredentialCount}</strong> preserved credential{preservedCredentialCount === 1 ? '' : 's'} to review</>)}
        {keptAsRecordedCredentialCount > 0 && credentialLink(<><strong>{keptAsRecordedCredentialCount}</strong> credential{keptAsRecordedCredentialCount === 1 ? '' : 's'} kept as recorded, to edit before running</>)}
        {requiredDataCount > 0 && <button type="button" onClick={() => setActiveReviewTab('data')}><strong>{requiredDataCount}</strong> required data input{requiredDataCount === 1 ? '' : 's'}</button>}
        {optionalDataCount > 0 && <button type="button" onClick={() => setActiveReviewTab('data')}><strong>{optionalDataCount}</strong> optional data suggestion{optionalDataCount === 1 ? '' : 's'}</button>}
      </div>}
      {reviewNavigation}
      {!tabbed && onSettingsApplied && <div hidden={!showDataReview}><ImportParameterInventory script={script} allocationPreview={!hostAllocationPreview} /></div>}
      {showOriginalDiagnostics && actionableReviewIssues.length > 0 && <div hidden={tabbed && activeReviewTab !== 'review'}><ImportIssueWorkspace normalizedEvidence={Boolean(normalizedDiagnostics)} issues={actionableReviewIssues} issueAction={issueAction} onNavigate={(tab, issue) => { if (tab === 'source' && issue) focusIssueSource(issue); setActiveReviewTab(tab) }} navigableTabs={credentialsTabHidden ? REVIEW_TABS_WITHOUT_CREDENTIALS : undefined} onSourceSelect={focusIssueSource} /></div>}
      <div hidden={tabbed && activeReviewTab !== 'review'}>{children}</div>
      {tabbed && <div hidden={activeReviewTab !== 'runtime'}>{onTransportApplied && <ImportTransportPanel script={script} diagnostics={transportDiagnostics ?? diagnostics} disabled={credentialEditing || settingsBusy || importDraftExpired || saving || parameterizationApplying || sharedValuesApplying || reviewBusy || credentialAction !== null} onApplyingChange={handleTransportApplyingChange} importSessionId={settingsImportSessionId} onApplied={onTransportApplied} />}{runtimeContent}{onSettingsApplied && <>{settingsHeader}{settingsDisabled && settingsDisabledReason && <p className="import-settings-hint" role="note">{settingsDisabledReason}</p>}{settingsScript && onSettingsScriptApplied
        ? <ImportSettingsProvider script={settingsScript} identity={settingsIdentity} importSessionId={settingsImportSessionId} disabled={settingsEditorDisabled} onApplied={onSettingsScriptApplied} onBusyChange={handleSelectedScriptSettingsBusyChange}><ImportRuntimeSettingsTable script={settingsScript} scriptLabel={settingsScriptLabel} /></ImportSettingsProvider>
        : <ImportRuntimeSettingsTable script={script} scriptLabel={settingsScriptLabel} />}</>}{!runtimeContent && !onSettingsApplied && !onTransportApplied && <p className="import-review-empty">No editable runtime settings were supplied by this importer. Review effective settings in the saved script before debugging.</p>}</div>}
      {!tabbed && runtimeContent}
      {!tabbed && onTransportApplied && <ImportTransportPanel script={script} diagnostics={transportDiagnostics ?? diagnostics} disabled={credentialEditing || settingsBusy || importDraftExpired || saving || parameterizationApplying || sharedValuesApplying || reviewBusy || credentialAction !== null} onApplyingChange={handleTransportApplyingChange} importSessionId={settingsImportSessionId} onApplied={onTransportApplied} />}

      <ImportCredentialPlacement target={credentialTarget} visible={showCredentials}>
      {tabbed && !hasUnresolvedSecretBindings && <p className="import-review-empty">No unresolved credential bindings were reported for this draft. Runtime credentials are verified when debugging starts.</p>}
      {credentialIntroduction}
      {hasUnresolvedSecretBindings && onSecretBindingsApply && (
        <SecretBindingReview
          inlineEditing
          onEditingChange={handleCredentialEditingChange}
          ref={bindingReviewRef}
          requirements={secretBindingRequirements}
          sourceMigrationRequirements={sourceMigrationRequirements}
          preserveSourceSessionAfterApply={preserveSourceSessionAfterApply}
          reviewGeneration={reviewGeneration}
          projectId={projectId}
          sourceSecretSessionId={sourceSecretSessionId}
          sourceSecretSessionExpiresAt={sourceSecretSessionExpiresAt}
          sourceMigrationAllowed={sourceSecretMigrationAllowed}
          onSourceSessionSettled={onSourceSecretSessionSettled}
          onApply={applySecretBindings}
          onErrorChange={onSecretBindingsErrorChange}
          onPreparedChange={setPreparedSecrets}
          onProjectSecretsConfigured={handleProjectSecretsConfigured}
          disabled={settingsBusy || importDraftExpired || saving || parameterizationApplying || sharedValuesApplying || transportApplying || reviewBusy}
        />
      )}

      {hasUnresolvedSecretBindings && !onSecretBindingsApply && (
        <div className="secret-binding-review-unavailable" role="alert">
          This import contains redacted credentials, but this import source cannot prepare safe secret references.
        </div>
      )}

      </ImportCredentialPlacement>

      {showInlineWhenCollapsed && showOriginalDiagnostics && conversionNotes.length > 0 && <details className="script-import-review-original-diagnostics" hidden={tabbed && activeReviewTab !== 'review'}><summary>Conversion reference ({conversionNotes.length})</summary><p>Technical converter notes are retained here for traceability. Actionable findings are grouped in Resolve import issues above.</p><ul>{conversionNotes.map(note => <li key={note.id}><strong>{note.title}:</strong> {note.description}</li>)}</ul></details>}

      <div hidden={!showDataReview}>
      {tabbed && onSettingsApplied && <ImportParameterInventory script={script} allocationPreview={!hostAllocationPreview} />}
      {dataContent}
      {tabbed && !onSettingsApplied && !dataContent && !sharedValues?.candidates?.length && !hasParameterizationReview && <p className="import-review-empty">No editable data substitutions were reported. Review unresolved variables in Review and configure their producers in the Visual Editor.</p>}
      {((onSharedValuesApplied && !!sharedValues?.candidates?.length) || hasParameterizationReview) && <SuggestionsWrapper {...suggestionsProps}>{!offloadToRail && <summary>Suggested changes</summary>}
      {sharedValues && onSharedValuesApplied && (sharedValues.candidates?.length ?? 0) > 0 && (
        <SharedImportValues
          guided={compactReview}
          groupRequirements={tabbed}
          sharedValues={sharedValues}
          scripts={sharedValueScripts && sharedValueScripts.length > 0 ? sharedValueScripts : [script]}
          projectId={projectId}
          reviewGeneration={reviewGeneration}
          secretReloadGeneration={secretReloadGeneration + configuredSecretsSeq}
          disabled={credentialEditing || settingsBusy || importDraftExpired || saving || reviewBusy || credentialAction !== null}
          onApplyingChange={handleSharedValuesApplyingChange}
          previousInputs={existingScripts?.choices.previousInputs}
          importSessionId={settingsImportSessionId}
          importSessionIds={sharedValuesImportSessionIds}
          onApplied={onSharedValuesApplied}
        />
      )}

      {parameterization && hasParameterizationReview && (
        <ParameterizationReview
          guided={compactReview || !!parameterization.aura_payload}
          parameterization={parameterization}
          script={script}
          scriptName={script.name}
          reviewGeneration={reviewGeneration}
          disabled={!onParameterizationApplied || credentialEditing || settingsBusy || importDraftExpired || saving || reviewBusy || credentialAction !== null}
          onApplyingChange={handleParameterizationApplyingChange}
          onApplied={(parameterizedScript, diffs, selectedIds, nextImportDraftExpiresAt) => {
            onParameterizationApplied?.(parameterizedScript, diffs, selectedIds, nextImportDraftExpiresAt)
          }}
        />
      )}

      </SuggestionsWrapper>}
      </div>

      {showPreview && previewPane}
      {tabbed && activeReviewTab === 'source' && !previewAside && <p className="import-review-empty">This importer did not provide source mappings. Conversion does not establish source parity; retain the original source for manual comparison.</p>}
      {sourceVisited.current && previewAside && (
        <div className="script-import-review-preview-aside" hidden={!showPreviewAside}>
          {previewAside}
        </div>
      )}
      {showInlineWhenCollapsed && showPreviewAside && onSettingsApplied && <ImportSourceInventory script={script} />}
    </div>
  )
  const inlineReimport = !railReviewVisible ? reimportControl : null
  const reviewContent = tabbed
    ? <>{inlineReimport}{batchControls}<ImportReviewTabs active={activeReviewTab} onChange={setActiveReviewTab} visibleTabs={credentialsTabHidden ? REVIEW_TABS_WITHOUT_CREDENTIALS : undefined} counts={{ review: groupedReviewIssueCount, ...(credentialsTabHidden ? {} : { credentials: secretBindingRequirements.length }) }} actions={actionsInStickyBar ? reviewActionsNode : undefined}>{content}</ImportReviewTabs></>
    : <>{inlineReimport}{content}</>
  return <ImportSourceIssueFocusContext.Provider value={sourceIssueFocus}><ImportSettingsProvider script={script} identity={settingsScript ? undefined : settingsIdentity} importSessionId={settingsScript ? undefined : settingsImportSessionId} disabled={settingsEditorDisabled} onApplied={onSettingsApplied} onBusyChange={handleReviewSettingsBusyChange}>{reviewContent}</ImportSettingsProvider></ImportSourceIssueFocusContext.Provider>
}
