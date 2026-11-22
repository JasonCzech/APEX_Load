import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from 'react'
import DialogLayer from './ux/DialogLayer'
import { getDesktopBridge, isDesktopSurface } from '../desktop/desktopBridge'
import { useAdminSupport } from '../hooks/AdminSupportContext'
import { useSupportApi } from '../hooks/api/useSupportApi'
import { getRecentApiFailures } from '../hooks/apiClient'
import type { DashboardAuthStatus } from '../types'
import type {
  AdminSupportCategory,
  AdminSupportSeverity,
  AdminSupportSource,
  CreateSupportRequestPayload,
  CreateSupportRequestResponse,
} from '../types/support'
import { getRecentClientErrors } from '../utils/clientErrorReporting'
import { getErrorMessage } from '../utils/errorUtils'
import { settingsHref } from './settingsNavigation'
import './AdminSupport.css'

export interface AdminSupportDialogProps {
  authStatus?: DashboardAuthStatus
  canManageSystem?: boolean
  currentHash?: string
  activeProjectId?: string
  activeProjectName?: string
  activeTestId?: string
  activeScriptId?: string
  activeReplaySessionId?: string
}

function generateIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `sup-ui-${crypto.randomUUID()}`
  }
  return `sup-ui-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

function stripRouteQueryAndRedact(rawHash: string): string {
  const trimmed = (rawHash || '').trim()
  if (!trimmed) return '#/dashboard'
  const qIndex = trimmed.indexOf('?')
  if (qIndex < 0) return trimmed
  const basePath = trimmed.slice(0, qIndex)
  const params = new URLSearchParams(trimmed.slice(qIndex + 1))
  const safeParams = new URLSearchParams()
  for (const allowedKey of ['page', 'setting', 'section', 'tab', 'mode', 'view', 'category']) {
    const val = params.get(allowedKey)
    if (val) safeParams.set(allowedKey, val)
  }
  const qs = safeParams.toString()
  return qs ? `${basePath}?${qs}` : basePath
}

export default function AdminSupportDialog({
  authStatus,
  canManageSystem = false,
  currentHash = '',
  activeProjectId,
  activeProjectName,
  activeTestId,
  activeScriptId,
  activeReplaySessionId,
}: AdminSupportDialogProps) {
  const {
    supportStatus,
    suspended,
    dialogOpen,
    dialogPrefill,
    activeReplaySessionId: contextReplaySessionId,
    closeSupportDialog,
  } = useAdminSupport()
  const { createSupportRequest } = useSupportApi()
  const idPrefix = useId()

  const dialogRef = useRef<HTMLDialogElement | null>(null)
  const titleInputRef = useRef<HTMLInputElement | null>(null)
  const detailsInputRef = useRef<HTMLTextAreaElement | null>(null)
  const keepEditingBtnRef = useRef<HTMLButtonElement | null>(null)
  const cancelBtnRef = useRef<HTMLButtonElement | null>(null)
  const confirmationCloseBtnRef = useRef<HTMLButtonElement | null>(null)
  const submittingRef = useRef(false)
  const hasSubmittedCurrentKeyRef = useRef(false)
  const deferredDesktopDiagnosticsRef = useRef<Record<string, unknown> | undefined>(undefined)
  const frozenPayloadRef = useRef<{ key: string; payload: CreateSupportRequestPayload } | null>(null)
  const announceTimerRef = useRef<number | undefined>(undefined)

  const [category, setCategory] = useState<AdminSupportCategory>('assistance')
  const [severity, setSeverity] = useState<AdminSupportSeverity>('normal')
  const [source, setSource] = useState<AdminSupportSource>('operator_ui')
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [contactNote, setContactNote] = useState('')
  const [attachDiagnostics, setAttachDiagnostics] = useState(true)

  const [titleEdited, setTitleEdited] = useState(false)
  const [titleBlurred, setTitleBlurred] = useState(false)
  const [descEdited, setDescEdited] = useState(false)
  const [descBlurred, setDescBlurred] = useState(false)
  const [submitAttempted, setSubmitAttempted] = useState(false)
  const [liveAnnouncement, setLiveAnnouncement] = useState('')

  const [confirmingDiscard, setConfirmingDiscard] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [submitError, setSubmitError] = useState('')
  const [submittedResponse, setSubmittedResponse] = useState<CreateSupportRequestResponse | null>(null)
  const [idempotencyKey, setIdempotencyKey] = useState(generateIdempotencyKey)
  const [desktopDiagnostics, setDesktopDiagnostics] = useState<Record<string, unknown> | undefined>(undefined)

  // Reset form state each time the dialog opens.
  useEffect(() => {
    if (!dialogOpen) return
    setCategory(dialogPrefill?.category ?? 'assistance')
    setSeverity(dialogPrefill?.severity ?? 'normal')
    setSource(dialogPrefill?.source ?? 'operator_ui')
    setTitle(dialogPrefill?.title ?? '')
    setDescription(dialogPrefill?.description ?? '')
    setContactNote('')
    setAttachDiagnostics(true)
    setTitleEdited(false)
    setTitleBlurred(false)
    setDescEdited(false)
    setDescBlurred(false)
    setSubmitAttempted(false)
    setLiveAnnouncement('')
    setConfirmingDiscard(false)
    submittingRef.current = false
    setSubmitting(false)
    setSubmitError('')
    setSubmittedResponse(null)
    hasSubmittedCurrentKeyRef.current = false
    deferredDesktopDiagnosticsRef.current = undefined
    frozenPayloadRef.current = null
    setIdempotencyKey(generateIdempotencyKey())
    setDesktopDiagnostics(undefined)

    const bridge = getDesktopBridge()
    if (bridge?.ExportDiagnostics) {
      let cancelled = false
      void bridge.ExportDiagnostics()
        .then((raw) => {
          if (cancelled || !raw) return
          const parsed = JSON.parse(raw) as unknown
          if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
            const normalized = parsed as Record<string, unknown>
            if (hasSubmittedCurrentKeyRef.current) {
              deferredDesktopDiagnosticsRef.current = normalized
            } else {
              setDesktopDiagnostics(normalized)
            }
          }
        })
        .catch(() => {
          // Optional desktop diagnostics unavailable; ignore safely.
        })
      return () => {
        cancelled = true
      }
    }
    return undefined
  }, [dialogOpen, dialogPrefill])

  useEffect(() => () => {
    if (announceTimerRef.current !== undefined) {
      window.clearTimeout(announceTimerRef.current)
    }
  }, [])

  const initialTitle = dialogPrefill?.title ?? ''
  const initialDescription = dialogPrefill?.description ?? ''
  const isDirty = !submittedResponse && (
    title.trim() !== initialTitle.trim()
    || description.trim() !== initialDescription.trim()
    || contactNote.trim() !== ''
  )
  const isDirtyRef = useRef(isDirty)
  isDirtyRef.current = isDirty

  const rotateKeyAfterAttemptIfEdited = useCallback(() => {
    if (submittingRef.current) return
    if (hasSubmittedCurrentKeyRef.current) {
      hasSubmittedCurrentKeyRef.current = false
      frozenPayloadRef.current = null
      if (deferredDesktopDiagnosticsRef.current !== undefined) {
        setDesktopDiagnostics(deferredDesktopDiagnosticsRef.current)
        deferredDesktopDiagnosticsRef.current = undefined
      }
      setIdempotencyKey(generateIdempotencyKey())
    }
  }, [])

  const finalizeClose = useCallback(() => {
    const el = dialogRef.current
    if (el) {
      el.returnValue = ''
      if (el.open && typeof el.close === 'function') {
        el.close()
      }
    }
    setConfirmingDiscard(false)
    closeSupportDialog()
  }, [closeSupportDialog])

  const requestCloseDialog = useCallback(() => {
    if (submittingRef.current) return
    if (isDirtyRef.current) {
      setConfirmingDiscard(true)
      window.setTimeout(() => keepEditingBtnRef.current?.focus(), 0)
      return
    }
    finalizeClose()
  }, [finalizeClose])

  // Open natively with showModal() and wire close/cancel + Safari/WKWebView light-dismiss fallback.
  useEffect(() => {
    if (!dialogOpen || suspended) return undefined
    const el = dialogRef.current
    if (!el) return undefined

    if (!el.open) {
      if (typeof el.showModal === 'function') {
        el.showModal()
      } else {
        el.setAttribute('open', '')
      }
    }
    ;(confirmationCloseBtnRef.current ?? titleInputRef.current)?.focus()

    const handleNativeClose = () => {
      el.returnValue = ''
      setConfirmingDiscard(false)
      closeSupportDialog()
    }

    const handleNativeCancel = (event: Event) => {
      if (submittingRef.current) {
        event.preventDefault()
        return
      }
      if (isDirtyRef.current) {
        event.preventDefault()
        setConfirmingDiscard(true)
        window.setTimeout(() => keepEditingBtnRef.current?.focus(), 0)
      }
    }

    el.addEventListener('close', handleNativeClose)
    el.addEventListener('cancel', handleNativeCancel)

    let detachLightDismiss: (() => void) | undefined
    if (typeof HTMLDialogElement !== 'undefined' && !('closedBy' in HTMLDialogElement.prototype)) {
      const isOutside = (event: PointerEvent) => {
        const rect = el.getBoundingClientRect()
        if (rect.width === 0 && rect.height === 0) {
          return event.target === el
        }
        return (
          event.clientX < rect.left
          || event.clientX > rect.right
          || event.clientY < rect.top
          || event.clientY > rect.bottom
        )
      }
      let pressedOutside = false
      const onPointerDown = (event: PointerEvent) => {
        pressedOutside = isOutside(event)
      }
      const onPointerCancel = () => {
        pressedOutside = false
      }
      const onPointerUp = (event: PointerEvent) => {
        const wasPressedOutside = pressedOutside
        pressedOutside = false
        if (!wasPressedOutside || !isOutside(event)) return
        if (submittingRef.current) return
        if (isDirtyRef.current) {
          setConfirmingDiscard(true)
          window.setTimeout(() => keepEditingBtnRef.current?.focus(), 0)
          return
        }
        if (typeof el.close === 'function') {
          el.close()
        } else {
          handleNativeClose()
        }
      }
      el.addEventListener('pointerdown', onPointerDown)
      el.addEventListener('pointercancel', onPointerCancel)
      el.addEventListener('pointerup', onPointerUp)
      detachLightDismiss = () => {
        el.removeEventListener('pointerdown', onPointerDown)
        el.removeEventListener('pointercancel', onPointerCancel)
        el.removeEventListener('pointerup', onPointerUp)
      }
    }

    return () => {
      el.removeEventListener('close', handleNativeClose)
      el.removeEventListener('cancel', handleNativeCancel)
      detachLightDismiss?.()
    }
  }, [closeSupportDialog, dialogOpen, suspended])

  useEffect(() => {
    if (!submittedResponse) return
    window.setTimeout(() => {
      confirmationCloseBtnRef.current?.focus()
    }, 0)
  }, [submittedResponse])

  const effectiveProjectId = dialogPrefill?.projectId ?? activeProjectId ?? ''
  const effectiveTestId = dialogPrefill?.testId ?? activeTestId ?? ''
  const effectiveScriptId = dialogPrefill?.scriptId ?? activeScriptId ?? ''
  const effectiveReplayId = dialogPrefill?.replaySessionId ?? activeReplaySessionId ?? contextReplaySessionId ?? ''
  const sanitizedRoute = useMemo(() => stripRouteQueryAndRedact(currentHash), [currentHash])

  const clientErrors = useMemo(
    () => (dialogOpen && attachDiagnostics ? getRecentClientErrors() : []),
    [attachDiagnostics, dialogOpen],
  )
  const apiFailures = useMemo(
    () => (dialogOpen && attachDiagnostics ? getRecentApiFailures() : []),
    [attachDiagnostics, dialogOpen],
  )
  const aiCompanionTurns = dialogPrefill?.aiCompanionTurns ?? []

  const titleMissing = title.trim().length === 0
  const descMissing = description.trim().length === 0
  const titleErrorShown = titleMissing && ((titleEdited && titleBlurred) || submitAttempted)
  const descErrorShown = descMissing && ((descEdited && descBlurred) || submitAttempted)

  const queuePoliteErrorAnnouncement = (label: string, message: string) => {
    if (announceTimerRef.current !== undefined) {
      window.clearTimeout(announceTimerRef.current)
    }
    setLiveAnnouncement('')
    announceTimerRef.current = window.setTimeout(() => {
      setLiveAnnouncement(`${label}: Error: ${message}`)
    }, 500)
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (submittingRef.current) return
    setSubmitAttempted(true)
    setSubmitError('')

    if (titleMissing) {
      titleInputRef.current?.focus()
      return
    }
    if (descMissing) {
      detailsInputRef.current?.focus()
      return
    }

    submittingRef.current = true
    setSubmitting(true)
    hasSubmittedCurrentKeyRef.current = true
    const payloadToSubmit: CreateSupportRequestPayload = frozenPayloadRef.current?.key === idempotencyKey
      ? frozenPayloadRef.current.payload
      : {
          category,
          severity,
          source,
          surface: isDesktopSurface() ? 'desktop' : 'web',
          title: title.trim(),
          description: description.trim(),
          contact_note: contactNote.trim() || undefined,
          page_route: sanitizedRoute,
          project_id: effectiveProjectId || undefined,
          test_id: effectiveTestId || undefined,
          script_id: effectiveScriptId || undefined,
          replay_session_id: effectiveReplayId || undefined,
          attach_diagnostics: attachDiagnostics,
          client_errors: attachDiagnostics ? clientErrors : undefined,
          api_failures: attachDiagnostics ? apiFailures : undefined,
          ai_companion_turns: attachDiagnostics && aiCompanionTurns.length > 0 ? aiCompanionTurns : undefined,
          desktop_diagnostics: attachDiagnostics ? desktopDiagnostics : undefined,
        }
    frozenPayloadRef.current = { key: idempotencyKey, payload: payloadToSubmit }
    try {
      const response = await createSupportRequest(payloadToSubmit, idempotencyKey)
      setSubmittedResponse(response)
      setConfirmingDiscard(false)
    } catch (error) {
      setSubmitError(getErrorMessage(error, 'Unable to submit administrator support request.'))
    } finally {
      submittingRef.current = false
      setSubmitting(false)
    }
  }

  if (!dialogOpen || suspended) {
    return null
  }

  const headingId = `${idPrefix}-heading`
  const titleId = `${idPrefix}-title`
  const titleHintId = `${idPrefix}-title-hint`
  const titleErrorId = `${idPrefix}-title-error`
  const descId = `${idPrefix}-details`
  const descHintId = `${idPrefix}-details-hint`
  const descErrorId = `${idPrefix}-details-error`
  const contactId = `${idPrefix}-contact`
  const contactHintId = `${idPrefix}-contact-hint`
  const attachId = `${idPrefix}-attach`
  const attachHintId = `${idPrefix}-attach-hint`
  const discardNoteId = `${idPrefix}-discard-note`

  const reporterDisplay = authStatus?.user?.display_name
    || authStatus?.user?.subject
    || (authStatus?.mode === 'dev' ? 'Development session' : 'Authenticated operator')
  const reporterEmail = authStatus?.user?.email || ''
  const channelLabel = supportStatus?.channel_label?.trim() || 'administrator Microsoft Teams channel'

  return (
    <DialogLayer>
      <dialog
        ref={dialogRef}
        className="admin-support-dialog"
        aria-labelledby={headingId}
        {...({ closedby: (isDirty || submitting) ? 'closerequest' : 'any' } as Record<string, string>)}
      >
        <div className="visually-hidden" aria-live="polite">
          {liveAnnouncement}
        </div>

        <div className="admin-support-dialog-header">
          <div>
            <h2 id={headingId}>Ask administrator</h2>
            <p className="admin-support-dialog-subtitle">
              Send an assistance request or bug report to {channelLabel}.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={requestCloseDialog}
            disabled={submitting}
          >
            Close
          </button>
        </div>

        {submittedResponse ? (
          <div className="admin-support-dialog-body" data-testid="admin-support-confirmation">
            {submittedResponse.delivery_status === 'accepted' ? (
              <div className="ux-notice ux-notice-success" role="status">
                <div className="ux-notice-body">
                  <span className="ux-notice-title">Request handed off to Microsoft Teams</span>
                  <span>
                    Request saved (<code>{submittedResponse.id}</code>) and handed off to Microsoft Teams
                    {submittedResponse.channel_label ? ` (${submittedResponse.channel_label})` : ''}. An administrator will follow up using your contact details.
                  </span>
                </div>
              </div>
            ) : (
              <div className="ux-notice ux-notice-warning" role="status">
                <div className="ux-notice-body">
                  <span className="ux-notice-title">Saved in APEX Load (Teams handoff {submittedResponse.delivery_status})</span>
                  <span>
                    Request and diagnostic bundle saved (<code>{submittedResponse.id}</code>) for administrators in APEX Load,
                    but the Microsoft Teams webhook handoff did not complete immediately
                    {submittedResponse.delivery_error ? ` (${submittedResponse.delivery_error})` : ''}.
                  </span>
                </div>
              </div>
            )}

            <div className="admin-support-dialog-actions">
              {canManageSystem && (
                <a
                  className="btn btn-secondary btn-sm"
                  href={settingsHref('admin-support', currentHash, submittedResponse.id)}
                  onClick={() => finalizeClose()}
                >
                  Open in admin inbox
                </a>
              )}
              <button
                ref={confirmationCloseBtnRef}
                type="button"
                className="btn btn-primary btn-sm"
                onClick={finalizeClose}
              >
                Close
              </button>
            </div>
          </div>
        ) : (
          <form onSubmit={event => void handleSubmit(event)} noValidate>
            <div className="admin-support-dialog-body">
              {supportStatus?.guidance && (
                <p className="admin-support-guidance">{supportStatus.guidance}</p>
              )}

              {submitError && (
                <div className="ux-notice ux-notice-error" role="alert">
                  <div className="ux-notice-body">{submitError}</div>
                </div>
              )}

              <fieldset className="admin-support-fieldset" disabled={submitting}>
                <legend>Request type</legend>
                <div className="admin-support-radio-row">
                  <div className="admin-support-radio-option">
                    <input
                      type="radio"
                      id={`${idPrefix}-cat-assistance`}
                      name="category"
                      value="assistance"
                      checked={category === 'assistance'}
                      disabled={submitting}
                      onChange={() => {
                        if (submittingRef.current) return
                        rotateKeyAfterAttemptIfEdited()
                        setCategory('assistance')
                      }}
                    />
                    <label htmlFor={`${idPrefix}-cat-assistance`}>Ask for assistance</label>
                  </div>
                  <div className="admin-support-radio-option">
                    <input
                      type="radio"
                      id={`${idPrefix}-cat-bug`}
                      name="category"
                      value="bug"
                      checked={category === 'bug'}
                      disabled={submitting}
                      onChange={() => {
                        if (submittingRef.current) return
                        rotateKeyAfterAttemptIfEdited()
                        setCategory('bug')
                      }}
                    />
                    <label htmlFor={`${idPrefix}-cat-bug`}>Report a bug</label>
                  </div>
                </div>
              </fieldset>

              <fieldset className="admin-support-fieldset" disabled={submitting}>
                <legend>Urgency</legend>
                <div className="admin-support-radio-row">
                  <div className="admin-support-radio-option">
                    <input
                      type="radio"
                      id={`${idPrefix}-sev-normal`}
                      name="severity"
                      value="normal"
                      checked={severity === 'normal'}
                      disabled={submitting}
                      onChange={() => {
                        if (submittingRef.current) return
                        rotateKeyAfterAttemptIfEdited()
                        setSeverity('normal')
                      }}
                    />
                    <label htmlFor={`${idPrefix}-sev-normal`}>Normal</label>
                  </div>
                  <div className="admin-support-radio-option">
                    <input
                      type="radio"
                      id={`${idPrefix}-sev-high`}
                      name="severity"
                      value="high"
                      checked={severity === 'high'}
                      disabled={submitting}
                      onChange={() => {
                        if (submittingRef.current) return
                        rotateKeyAfterAttemptIfEdited()
                        setSeverity('high')
                      }}
                    />
                    <label htmlFor={`${idPrefix}-sev-high`}>High</label>
                  </div>
                  <div className="admin-support-radio-option">
                    <input
                      type="radio"
                      id={`${idPrefix}-sev-blocking`}
                      name="severity"
                      value="blocking"
                      checked={severity === 'blocking'}
                      disabled={submitting}
                      onChange={() => {
                        if (submittingRef.current) return
                        rotateKeyAfterAttemptIfEdited()
                        setSeverity('blocking')
                      }}
                    />
                    <label htmlFor={`${idPrefix}-sev-blocking`}>Blocking</label>
                  </div>
                </div>
              </fieldset>

              <div className="admin-support-field">
                <label htmlFor={titleId}>Summary *</label>
                <span id={titleHintId} className="admin-support-hint">
                  Short headline sent to Microsoft Teams (up to 160 characters).
                </span>
                <input
                  ref={titleInputRef}
                  id={titleId}
                  name="title"
                  type="text"
                  required
                  maxLength={160}
                  value={title}
                  disabled={submitting}
                  aria-invalid={titleErrorShown ? 'true' : 'false'}
                  aria-describedby={titleErrorShown ? `${titleHintId} ${titleErrorId}` : titleHintId}
                  onChange={(event) => {
                    if (submittingRef.current) return
                    rotateKeyAfterAttemptIfEdited()
                    setTitle(event.target.value)
                    setTitleEdited(true)
                    if (event.target.value.trim()) setLiveAnnouncement('')
                  }}
                  onBlur={() => {
                    setTitleBlurred(true)
                    if (titleEdited && !title.trim()) {
                      queuePoliteErrorAnnouncement('Summary', 'Enter a short summary of your request.')
                    }
                  }}
                  placeholder="Example: Generator pool scaled to 0 during shakeout"
                />
                {titleErrorShown && (
                  <p id={titleErrorId} className="admin-support-field-error">
                    <span role="img" aria-label="Error">!</span> Enter a short summary of your request.
                  </p>
                )}
              </div>

              <div className="admin-support-field">
                <label htmlFor={descId}>Details *</label>
                <span id={descHintId} className="admin-support-hint">
                  Describe what you expected and what happened (up to 4,000 characters). Do not paste passwords or API keys.
                </span>
                <textarea
                  ref={detailsInputRef}
                  id={descId}
                  name="description"
                  required
                  maxLength={4000}
                  rows={4}
                  value={description}
                  disabled={submitting}
                  aria-invalid={descErrorShown ? 'true' : 'false'}
                  aria-describedby={descErrorShown ? `${descHintId} ${descErrorId}` : descHintId}
                  onChange={(event) => {
                    if (submittingRef.current) return
                    rotateKeyAfterAttemptIfEdited()
                    setDescription(event.target.value)
                    setDescEdited(true)
                    if (event.target.value.trim()) setLiveAnnouncement('')
                  }}
                  onBlur={() => {
                    setDescBlurred(true)
                    if (descEdited && !description.trim()) {
                      queuePoliteErrorAnnouncement('Details', 'Describe what happened or what help you need.')
                    }
                  }}
                  placeholder="Steps taken, expected outcome, and observed behavior"
                />
                {descErrorShown && (
                  <p id={descErrorId} className="admin-support-field-error">
                    <span role="img" aria-label="Error">!</span> Describe what happened or what help you need.
                  </p>
                )}
              </div>

              <div className="admin-support-identity-box">
                <p className="admin-support-identity-summary">
                  <strong>Reporter:</strong> {reporterDisplay}
                  {reporterEmail ? ` (${reporterEmail})` : ''}
                </p>
                <div className="admin-support-field">
                  <label htmlFor={contactId}>Additional contact handle (optional)</label>
                  <span id={contactHintId} className="admin-support-hint">
                    Optional Microsoft Teams handle, phone, or alternate email so administrators can reach you.
                  </span>
                  <input
                    id={contactId}
                    name="contact_note"
                    type="text"
                    maxLength={200}
                    autoCorrect="off"
                    autoCapitalize="none"
                    spellCheck={false}
                    value={contactNote}
                    disabled={submitting}
                    aria-describedby={contactHintId}
                    onChange={(event) => {
                      if (submittingRef.current) return
                      rotateKeyAfterAttemptIfEdited()
                      setContactNote(event.target.value)
                    }}
                    placeholder="Teams handle, phone, or alternate email"
                  />
                </div>
              </div>

              <div>
                <div className="admin-support-checkbox-row">
                  <input
                    id={attachId}
                    name="attach_diagnostics"
                    type="checkbox"
                    checked={attachDiagnostics}
                    disabled={submitting}
                    aria-describedby={attachHintId}
                    onChange={(event) => {
                      if (submittingRef.current) return
                      rotateKeyAfterAttemptIfEdited()
                      setAttachDiagnostics(event.target.checked)
                    }}
                  />
                  <label htmlFor={attachId}>Attach relevant logs and page context</label>
                </div>
                <p id={attachHintId} className="admin-support-hint">
                  Stored in APEX Load for system administrators only—log text is never posted to the Teams channel.
                </p>

                {attachDiagnostics && (
                  <details className="admin-support-diagnostics-preview">
                    <summary>Preview attached diagnostics</summary>
                    <div className="admin-support-diagnostics-preview-body">
                      <div>
                        <strong>Context:</strong> Route <code>{sanitizedRoute}</code>
                        {activeProjectName || effectiveProjectId ? ` · Project ${activeProjectName || effectiveProjectId}` : ''}
                        {effectiveTestId ? ` · Run ${effectiveTestId}` : ''}
                        {effectiveScriptId ? ` · Script ${effectiveScriptId}` : ''}
                        {effectiveReplayId ? ` · Replay ${effectiveReplayId}` : ''}
                      </div>
                      <div>
                        <strong>Browser &amp; session evidence:</strong> {clientErrors.length} client error{clientErrors.length === 1 ? '' : 's'},{' '}
                        {apiFailures.length} recent API failure{apiFailures.length === 1 ? '' : 's'}
                        {aiCompanionTurns.length > 0 ? `, ${aiCompanionTurns.length} AI companion turn${aiCompanionTurns.length === 1 ? '' : 's'}` : ''}
                        {desktopDiagnostics ? ', desktop runtime summary attached' : ''}
                      </div>
                      {(clientErrors.length > 0 || apiFailures.length > 0) && (
                        <pre>
                          {JSON.stringify(
                            {
                              client_errors: clientErrors.slice(0, 5).map(item => ({ kind: item.kind, message: item.message, path: item.path })),
                              api_failures: apiFailures.slice(0, 5).map(item => ({ method: item.method, path: item.path, status: item.status })),
                            },
                            null,
                            2,
                          )}
                        </pre>
                      )}
                    </div>
                  </details>
                )}
              </div>
            </div>

            <div className="admin-support-dialog-footer">
              <p
                id={discardNoteId}
                className={`admin-support-discard-warning${confirmingDiscard ? ' visible' : ''}`}
              >
                You have unsaved details in this request. Discard your draft or keep editing.
              </p>

              <div className="admin-support-dialog-actions">
                {confirmingDiscard ? (
                  <>
                    <button
                      key="discard-draft"
                      type="button"
                      className="btn btn-danger-outline btn-sm"
                      aria-describedby={discardNoteId}
                      onClick={(event) => {
                        event.preventDefault()
                        finalizeClose()
                      }}
                    >
                      Discard draft
                    </button>
                    <button
                      key="keep-editing"
                      ref={keepEditingBtnRef}
                      type="button"
                      className="btn btn-secondary btn-sm"
                      aria-describedby={discardNoteId}
                      onClick={(event) => {
                        event.preventDefault()
                        setConfirmingDiscard(false)
                        window.setTimeout(() => {
                          ;(cancelBtnRef.current ?? titleInputRef.current)?.focus()
                        }, 0)
                      }}
                    >
                      Keep editing
                    </button>
                  </>
                ) : (
                  <>
                    <button
                      key="cancel-request"
                      ref={cancelBtnRef}
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={(event) => {
                        event.preventDefault()
                        requestCloseDialog()
                      }}
                      disabled={submitting}
                    >
                      Cancel
                    </button>
                    <button
                      key="submit-request"
                      type="submit"
                      className="btn btn-primary btn-sm"
                      disabled={submitting}
                    >
                      {submitting ? 'Sending…' : 'Send request'}
                    </button>
                  </>
                )}
              </div>
            </div>
          </form>
        )}
      </dialog>
    </DialogLayer>
  )
}
