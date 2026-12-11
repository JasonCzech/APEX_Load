import { useCallback, useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'

import type { ReportAnnotations, ReportFinding } from '../../../types'
import { getErrorMessage } from '../../../utils/errorUtils'
import { appendReportFinding } from '../../rca/rcaActions'
import DialogLayer from '../../ux/DialogLayer'
import { describeCapturedView, type CapturedViewFilterContext } from './describeCapturedView'
import {
  MAX_BLOCK_NOTE_BYTES,
  MAX_BLOCK_TITLE_BYTES,
  MAX_DRAFT_BLOCKS,
  MAX_DRAFT_NAME_BYTES,
  validateDraftBlockPlacement,
  type DraftBaseProfile,
  type DraftBlock,
  type DraftBlockPlacement,
  type UseReportDraft,
} from './draftStore'
import { clipNote, clipText, utf8Bytes } from './snapshotText'
import './AddToReportDialog.css'

/** Matches pkg/api reportAnnotationsMaxFindingText (8 KiB). */
export const MAX_FINDING_TEXT_BYTES = 8192

type EditableDraftBase = Exclude<DraftBaseProfile, 'audit'>
type PlacementChoice = 'append' | 'prepend' | 'replace'

const BASE_LABELS: Readonly<Record<EditableDraftBase, string>> = {
  executive: 'Executive',
  engineer: 'Engineer',
}

const FINDING_SEVERITIES: ReadonlyArray<{ value: ReportFinding['severity']; label: string }> = [
  { value: 'major', label: 'Major' },
  { value: 'minor', label: 'Minor' },
  { value: 'info', label: 'Info' },
]

export interface AddToReportOutcome {
  count: number
  position: number
  replaced: boolean
  draftName: string
  baseProfile: EditableDraftBase
  findingSaved: boolean
  openBuilder: boolean
}

export interface AddToReportDialogProps {
  testId: string
  testName?: string
  block: string
  label: string
  /** Frozen copy of the card's view at the moment "Add to report" was clicked. */
  capturedView: object | undefined
  draft: UseReportDraft
  defaultBase: EditableDraftBase
  canSave?: boolean
  population?: string
  filterContext?: CapturedViewFilterContext
  hasOpenBuilder?: boolean
  onAnnotationsSaved?: (annotations: ReportAnnotations, profile: DraftBaseProfile) => void
  onSaved: (outcome: AddToReportOutcome) => void
  onCancel: () => void
}

interface MatchingBlockEntry {
  block: DraftBlock
  position: number
  displayTitle: string
}

export default function AddToReportDialog({
  testId,
  testName,
  block,
  label,
  capturedView,
  draft,
  defaultBase,
  canSave = false,
  population,
  filterContext,
  hasOpenBuilder = false,
  onAnnotationsSaved,
  onSaved,
  onCancel,
}: AddToReportDialogProps) {
  const headingId = useId()
  const draftNameId = useId()
  const draftNameErrorId = useId()
  const blockTitleId = useId()
  const blockTitleHelpId = useId()
  const blockTitleErrorId = useId()
  const blockNoteId = useId()
  const blockNoteHelpId = useId()
  const blockNoteErrorId = useId()
  const replaceSelectId = useId()
  const promoteFindingId = useId()
  const viewerFindingHintId = useId()
  const discardMessageId = useId()

  const dialogRef = useRef<HTMLDialogElement>(null)
  const formRef = useRef<HTMLFormElement>(null)
  const draftNameInputRef = useRef<HTMLInputElement>(null)
  const titleInputRef = useRef<HTMLInputElement>(null)
  const noteTextareaRef = useRef<HTMLTextAreaElement>(null)
  const keepEditingRef = useRef<HTMLButtonElement>(null)
  const submitIntentRef = useRef<'save' | 'open-builder'>('save')
  const findingCommittedRef = useRef(false)
  /** A finding save got no answer: the retry looks for the finding before adding it. */
  const ambiguousFindingRef = useRef(false)
  const submittingRef = useRef(false)
  const closedIntentionallyRef = useRef(false)
  const unmountedRef = useRef(false)
  const initialTestIdRef = useRef(testId)

  useEffect(() => {
    unmountedRef.current = false
    return () => {
      unmountedRef.current = true
    }
  }, [])

  const resolvedDraftBase: EditableDraftBase = draft.definition.base_profile === 'audit'
    ? defaultBase
    : draft.definition.base_profile

  const currentBlocks = draft.definition.blocks
  const matchingBlocks = useMemo<MatchingBlockEntry[]>(
    () => currentBlocks.flatMap((entry, index) => (
      entry.block === block
        ? [{ block: entry, position: index + 1, displayTitle: entry.title?.trim() || label }]
        : []
    )),
    [block, currentBlocks, label],
  )
  const full = currentBlocks.length >= MAX_DRAFT_BLOCKS

  const [draftName, setDraftName] = useState(draft.definition.name)
  const [draftNameEdited, setDraftNameEdited] = useState(false)
  const [draftNameError, setDraftNameError] = useState('')
  const [baseProfile, setBaseProfile] = useState<EditableDraftBase>(resolvedDraftBase)
  const [baseProfileEdited, setBaseProfileEdited] = useState(false)
  const [blockTitle, setBlockTitle] = useState('')
  const [titleError, setTitleError] = useState('')
  const [blockNote, setBlockNote] = useState('')
  const [noteError, setNoteError] = useState('')
  const [placementChoice, setPlacementChoice] = useState<PlacementChoice>(() => (
    full && matchingBlocks.length > 0 ? 'replace' : 'append'
  ))
  const [replaceTargetId, setReplaceTargetId] = useState<string>(() => (
    matchingBlocks[matchingBlocks.length - 1]?.block.id ?? ''
  ))
  const [promoteFinding, setPromoteFinding] = useState(false)
  const [findingSeverity, setFindingSeverity] = useState<ReportFinding['severity']>('minor')
  const [findingCommitted, setFindingCommitted] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [submitError, setSubmitError] = useState('')
  const [confirmingDiscard, setConfirmingDiscard] = useState(false)

  // Sync untouched draft metadata if the server draft finishes loading while the dialog is open.
  useEffect(() => {
    if (!draftNameEdited && !submitting && !submittingRef.current) {
      setDraftName(draft.definition.name)
    }
  }, [draft.definition.name, draftNameEdited, submitting])

  useEffect(() => {
    if (
      !baseProfileEdited
      && !submitting
      && !submittingRef.current
      && !findingCommitted
      && !findingCommittedRef.current
      && draft.definition.base_profile !== 'audit'
    ) {
      setBaseProfile(draft.definition.base_profile)
    }
  }, [baseProfileEdited, draft.definition.base_profile, findingCommitted, submitting])

  // Keep replaceTargetId pointed at a valid matching block if the draft updates while open.
  useEffect(() => {
    if (matchingBlocks.length === 0) {
      if (placementChoice === 'replace') setPlacementChoice('append')
      setReplaceTargetId('')
      return
    }
    if (full && placementChoice !== 'replace') {
      setPlacementChoice('replace')
    }
    if (!matchingBlocks.some(entry => entry.block.id === replaceTargetId)) {
      setReplaceTargetId(matchingBlocks[matchingBlocks.length - 1].block.id)
    }
  }, [full, matchingBlocks, placementChoice, replaceTargetId])

  const viewSummary = useMemo(
    () => describeCapturedView(block, capturedView, filterContext),
    [block, capturedView, filterContext],
  )

  const isDirty = (
    blockTitle.trim() !== ''
    || blockNote.trim() !== ''
    || (draftNameEdited && draftName.trim() !== draft.definition.name.trim())
    || (baseProfileEdited && baseProfile !== resolvedDraftBase)
    || promoteFinding
  )

  const isDirtyRef = useRef(isDirty)
  isDirtyRef.current = isDirty
  const confirmingDiscardRef = useRef(confirmingDiscard)
  confirmingDiscardRef.current = confirmingDiscard
  const onCancelRef = useRef(onCancel)
  onCancelRef.current = onCancel

  const finalizeCancel = useCallback(() => {
    if (closedIntentionallyRef.current) return
    closedIntentionallyRef.current = true
    const el = dialogRef.current
    if (el?.open) {
      el.returnValue = ''
      el.close()
    }
    onCancelRef.current()
  }, [])

  const requestClose = useCallback(() => {
    if (submittingRef.current) return
    if (isDirtyRef.current && !confirmingDiscardRef.current) {
      setConfirmingDiscard(true)
      window.setTimeout(() => keepEditingRef.current?.focus(), 0)
      return
    }
    finalizeCancel()
  }, [finalizeCancel])

  // Open natively with showModal() and wire close/cancel + light-dismiss fallback.
  useEffect(() => {
    const el = dialogRef.current
    if (!el) return undefined
    closedIntentionallyRef.current = false
    if (!el.open) {
      if (typeof el.showModal === 'function') {
        el.showModal()
      } else {
        el.setAttribute('open', '')
      }
    }
    titleInputRef.current?.focus()

    const handleNativeClose = () => {
      el.returnValue = ''
      if (!closedIntentionallyRef.current) {
        closedIntentionallyRef.current = true
        onCancelRef.current()
      }
    }

    const handleNativeCancel = (event: Event) => {
      if (submittingRef.current) {
        event.preventDefault()
        return
      }
      if (isDirtyRef.current && !confirmingDiscardRef.current) {
        event.preventDefault()
        setConfirmingDiscard(true)
        window.setTimeout(() => keepEditingRef.current?.focus(), 0)
      }
    }

    el.addEventListener('close', handleNativeClose)
    el.addEventListener('cancel', handleNativeCancel)

    let detachLightDismiss: (() => void) | undefined
    if (typeof HTMLDialogElement !== 'undefined' && !('closedBy' in HTMLDialogElement.prototype)) {
      const isOutside = (event: PointerEvent) => {
        const rect = el.getBoundingClientRect()
        if (rect.width === 0 && rect.height === 0) return event.target === el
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
        const wasOutside = pressedOutside
        pressedOutside = false
        if (!wasOutside || !isOutside(event)) return
        if (submittingRef.current || isDirtyRef.current || confirmingDiscardRef.current) return
        finalizeCancel()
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
  }, [finalizeCancel])

  const selectedReplaceEntry = matchingBlocks.find(entry => entry.block.id === replaceTargetId) ?? matchingBlocks[matchingBlocks.length - 1]
  const canCopyExistingText = placementChoice === 'replace'
    && Boolean(selectedReplaceEntry && (selectedReplaceEntry.block.title?.trim() || selectedReplaceEntry.block.note?.trim()))

  const copyExistingText = () => {
    if (!selectedReplaceEntry) return
    setConfirmingDiscard(false)
    if (selectedReplaceEntry.block.title) {
      const nextTitle = selectedReplaceEntry.block.title
      setBlockTitle(nextTitle)
      setTitleError(validateTitleBytes(nextTitle))
    }
    if (selectedReplaceEntry.block.note) {
      const nextNote = selectedReplaceEntry.block.note
      setBlockNote(nextNote)
      setNoteError(validateNoteField(nextNote, promoteFinding && canSave && !findingCommittedRef.current))
    }
  }

  const validateDraftNameBytes = (value: string): string => (
    utf8Bytes(value.trim()) > MAX_DRAFT_NAME_BYTES
      ? `Report draft name must be at most ${MAX_DRAFT_NAME_BYTES} UTF-8 bytes.`
      : ''
  )

  const validateTitleBytes = (value: string): string => (
    utf8Bytes(value.trim()) > MAX_BLOCK_TITLE_BYTES
      ? `Block title must be at most ${MAX_BLOCK_TITLE_BYTES} UTF-8 bytes.`
      : ''
  )

  const validateNoteField = (value: string, requireForFinding: boolean): string => {
    if (utf8Bytes(value.trim()) > MAX_BLOCK_NOTE_BYTES) {
      return `Analyst note must be at most ${MAX_BLOCK_NOTE_BYTES.toLocaleString('en-US')} UTF-8 bytes.`
    }
    if (requireForFinding && !value.trim()) {
      return 'Enter an analyst note to record as the curated finding observation.'
    }
    return ''
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (submittingRef.current || closedIntentionallyRef.current || unmountedRef.current) return
    submittingRef.current = true
    try {
      await runSubmit()
    } catch (reason) {
      // Anything unexpected must not leave the dialog locked.
      submittingRef.current = false
      if (unmountedRef.current) return
      if (closedIntentionallyRef.current) {
        // Closed already (the save went through): tell the parent it is gone.
        onCancelRef.current()
        return
      }
      setSubmitting(false)
      setSubmitError(getErrorMessage(reason, 'The block could not be added.'))
    }
  }

  const runSubmit = async () => {

    const openBuilder = submitIntentRef.current === 'open-builder'
    submitIntentRef.current = 'save'

    setConfirmingDiscard(false)
    setSubmitError('')

    const nextDraftNameErr = validateDraftNameBytes(draftName)
    const nextTitleErr = validateTitleBytes(blockTitle)
    const nextNoteErr = validateNoteField(blockNote, promoteFinding && canSave && !findingCommittedRef.current)
    setDraftNameError(nextDraftNameErr)
    setTitleError(nextTitleErr)
    setNoteError(nextNoteErr)

    if (nextDraftNameErr) {
      submittingRef.current = false
      draftNameInputRef.current?.focus()
      return
    }
    if (nextTitleErr) {
      submittingRef.current = false
      titleInputRef.current?.focus()
      return
    }
    if (nextNoteErr) {
      submittingRef.current = false
      noteTextareaRef.current?.focus()
      return
    }

    const placement: DraftBlockPlacement = placementChoice === 'replace' && selectedReplaceEntry
      ? { mode: 'replace', targetId: selectedReplaceEntry.block.id }
      : placementChoice === 'replace'
        ? { mode: 'replace', targetId: replaceTargetId }
        : placementChoice === 'prepend'
          ? { mode: 'prepend' }
          : { mode: 'append' }

    const precheck = validateDraftBlockPlacement(testId, placement)
    if (!precheck.ok) {
      submittingRef.current = false
      setSubmitError(precheck.reason)
      return
    }

    let findingSaved = findingCommittedRef.current
    if (promoteFinding && canSave && !findingCommittedRef.current) {
      setSubmitting(true)
      let savedAnnotations: ReportAnnotations
      try {
        const rawEvidence = viewSummary.summaryText
          ? `Captured from ${label} (${viewSummary.summaryText}).`
          : `Captured from ${label}.`
        const finding: ReportFinding = {
          id: '',
          title: clipText(blockTitle.trim(), MAX_BLOCK_TITLE_BYTES) || clipText(label, MAX_BLOCK_TITLE_BYTES) || label,
          severity: findingSeverity,
          observed: clipNote(blockNote.trim(), MAX_BLOCK_NOTE_BYTES),
          evidence: clipText(rawEvidence, MAX_FINDING_TEXT_BYTES),
        }
        if (!finding.observed) {
          submittingRef.current = false
          setSubmitting(false)
          setNoteError('Enter an analyst note to record as the curated finding observation.')
          noteTextareaRef.current?.focus()
          return
        }
        savedAnnotations = await appendReportFinding(testId, baseProfile, finding, population, { checkExisting: ambiguousFindingRef.current })
      } catch (reason) {
        submittingRef.current = false
        if (unmountedRef.current || initialTestIdRef.current !== testId) return
        // No answer (offline, a timeout, a 5xx other than 503): the server may
        // have kept the finding, so a retry checks for it first.
        const status = (reason as { status?: number } | null)?.status
        ambiguousFindingRef.current = typeof status !== 'number' || (status >= 500 && status !== 503)
        setSubmitting(false)
        setSubmitError(getErrorMessage(reason, 'The curated finding could not be saved.'))
        return
      }
      ambiguousFindingRef.current = false
      findingCommittedRef.current = true
      findingSaved = true
      // The finding is on the server whether or not this dialog is still open,
      // so the page learns of it either way (the frame ignores another run's).
      try {
        onAnnotationsSaved?.(savedAnnotations, baseProfile)
      } catch {
        // The finding is saved; a failing callback must not report otherwise.
      }
      if (unmountedRef.current || initialTestIdRef.current !== testId) {
        submittingRef.current = false
        return
      }
      setFindingCommitted(true)
      setSubmitting(false)
    }

    if (unmountedRef.current || initialTestIdRef.current !== testId) {
      submittingRef.current = false
      return
    }

    const result = draft.saveBlock({
      block,
      view: capturedView,
      title: blockTitle,
      note: blockNote,
      placement,
      draftName: draftNameEdited || draft.loaded ? draftName : undefined,
      baseProfile: baseProfileEdited || draft.loaded || findingSaved ? baseProfile : undefined,
    })

    if (!result.ok) {
      submittingRef.current = false
      setSubmitError(result.reason)
      return
    }

    closedIntentionallyRef.current = true
    submittingRef.current = false
    const el = dialogRef.current
    if (el?.open) {
      el.returnValue = 'saved'
      el.close()
    }
    onSaved({
      count: result.count,
      position: result.position,
      replaced: result.replaced,
      draftName: clipText(draftName.trim(), MAX_DRAFT_NAME_BYTES),
      baseProfile,
      findingSaved,
      openBuilder,
    })
  }

  const draftNameBytes = utf8Bytes(draftName.trim())
  const noteBytes = utf8Bytes(blockNote.trim())
  const titleBytes = utf8Bytes(blockTitle.trim())
  const draftPlaceholder = `${BASE_LABELS[baseProfile]} report${testName ? ` — ${testName}` : ''}`
  const titleDescribedBy = [blockTitleHelpId, titleError ? blockTitleErrorId : ''].filter(Boolean).join(' ')
  const noteDescribedBy = [blockNoteHelpId, noteError ? blockNoteErrorId : ''].filter(Boolean).join(' ')

  return (
    <DialogLayer>
      <dialog
        ref={dialogRef}
        className="add-to-report-dialog"
        aria-labelledby={headingId}
        data-testid="add-to-report-dialog"
        {...({ closedby: (isDirty || submitting) ? 'closerequest' : 'any' } as Record<string, string>)}
      >
        <form ref={formRef} className="add-to-report-form" method="post" onSubmit={event => void handleSubmit(event)} noValidate aria-labelledby={headingId}>
          <header className="add-to-report-header">
            <div>
              <h1 id={headingId} className="add-to-report-title">Add to report</h1>
              <p className="add-to-report-subtitle">
                Save <strong>{label}</strong> with its captured view and annotations to this run’s report draft.
              </p>
            </div>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              disabled={submitting}
              onClick={requestClose}
            >
              Close
            </button>
          </header>

          <div className="add-to-report-body">
            <section className="add-to-report-destination" aria-label="Destination report">
              <div className="add-to-report-destination-head">
                <span className="add-to-report-destination-label">
                  Destination: This run’s working report draft{testName ? ` · ${testName}` : ''}
                </span>
                <span className="add-to-report-destination-meta">
                  {currentBlocks.length} of {MAX_DRAFT_BLOCKS} {currentBlocks.length === 1 ? 'block' : 'blocks'} in draft
                </span>
              </div>
              <p className="add-to-report-destination-hint">
                {canSave
                  ? 'Shared by project editors on this run and autosaved. Arrange, preview and export it anytime from Report draft on the toolbar.'
                  : 'Kept in this browser session so you can arrange, preview and download it in Report builder (only project editors save the run’s shared draft).'}
              </p>
              {draft.sync.kind === 'conflict' && (
                <p className="add-to-report-conflict" role="status">
                  This run’s shared draft was updated elsewhere. Your changes stay in this browser until you reload or overwrite in Report builder.
                </p>
              )}
              {draft.loaded && draft.definition.base_profile === 'audit' && (
                <p className="add-to-report-conflict" role="status">
                  The saved draft is currently on the Audit base (archive-only). Saving this card switches the draft to the selected {BASE_LABELS[baseProfile]} base.
                </p>
              )}

              <div className="add-to-report-field">
                <label htmlFor={draftNameId}>Report draft name</label>
                <input
                  ref={draftNameInputRef}
                  id={draftNameId}
                  name="draftName"
                  type="text"
                  value={draftName}
                  maxLength={MAX_DRAFT_NAME_BYTES}
                  placeholder={draftPlaceholder}
                  aria-invalid={draftNameError ? 'true' : undefined}
                  aria-describedby={draftNameError ? draftNameErrorId : undefined}
                  disabled={submitting}
                  onChange={event => {
                    const next = event.currentTarget.value
                    setConfirmingDiscard(false)
                    setDraftNameEdited(true)
                    setDraftName(next)
                    if (draftNameError && !validateDraftNameBytes(next)) setDraftNameError('')
                  }}
                  onBlur={() => setDraftNameError(validateDraftNameBytes(draftName))}
                />
                {draftNameBytes > MAX_DRAFT_NAME_BYTES - 80 && (
                  <span className="add-to-report-counter">{draftNameBytes} / {MAX_DRAFT_NAME_BYTES} B</span>
                )}
                {draftNameError && (
                  <p id={draftNameErrorId} className="add-to-report-error" role="alert">
                    {draftNameError}
                  </p>
                )}
              </div>

              <fieldset className="add-to-report-fieldset" disabled={submitting || findingCommitted}>
                <legend>Audience base</legend>
                <div className="add-to-report-radio-row">
                  {(['executive', 'engineer'] as const).map(option => (
                    <label key={option} className="add-to-report-choice">
                      <input
                        type="radio"
                        name="baseProfile"
                        value={option}
                        checked={baseProfile === option}
                        onChange={() => {
                          setConfirmingDiscard(false)
                          setBaseProfileEdited(true)
                          setBaseProfile(option)
                        }}
                      />
                      <span>{BASE_LABELS[option]}</span>
                    </label>
                  ))}
                </div>
                <p className="add-to-report-hint">
                  Chooses which audience commentary and server section fallbacks this report draft uses (Audit reports render from the archive only).
                </p>
              </fieldset>
            </section>

            <section className="add-to-report-view-box" aria-label="Captured artifact view">
              <h2 className="add-to-report-section-heading">Captured view for {label}</h2>
              <dl className="add-to-report-view-list">
                {viewSummary.items.map(item => (
                  <div key={item.label} className="add-to-report-view-item">
                    <dt>{item.label}</dt>
                    <dd>{item.value}</dd>
                  </div>
                ))}
              </dl>
              {viewSummary.hasZoomedWindow && (
                <p className="add-to-report-hint">
                  Zoomed time windows are preserved on this run’s report draft (saving as a reusable project template widens zoomed windows to the full run).
                </p>
              )}
            </section>

            <div className="add-to-report-field">
              <label htmlFor={blockTitleId}>Block title</label>
              <input
                ref={titleInputRef}
                id={blockTitleId}
                name="blockTitle"
                type="text"
                value={blockTitle}
                maxLength={MAX_BLOCK_TITLE_BYTES}
                placeholder={label}
                aria-invalid={titleError ? 'true' : undefined}
                aria-describedby={titleDescribedBy}
                disabled={submitting}
                onChange={event => {
                  const next = event.currentTarget.value
                  setConfirmingDiscard(false)
                  setBlockTitle(next)
                  if (titleError && !validateTitleBytes(next)) setTitleError('')
                }}
                onBlur={() => setTitleError(validateTitleBytes(blockTitle))}
              />
              <div className="add-to-report-hint-row">
                <p id={blockTitleHelpId} className="add-to-report-hint">
                  Optional heading override for this artifact in the report.
                </p>
                {titleBytes > MAX_BLOCK_TITLE_BYTES - 80 && (
                  <span className="add-to-report-counter">{titleBytes} / {MAX_BLOCK_TITLE_BYTES} B</span>
                )}
              </div>
              {titleError && (
                <p id={blockTitleErrorId} className="add-to-report-error" role="alert">
                  {titleError}
                </p>
              )}
            </div>

            <div className="add-to-report-field">
              <label htmlFor={blockNoteId}>
                Analyst note{promoteFinding && canSave && !findingCommitted ? ' (required for finding)' : ''}
              </label>
              <textarea
                ref={noteTextareaRef}
                id={blockNoteId}
                name="blockNote"
                rows={4}
                value={blockNote}
                maxLength={MAX_BLOCK_NOTE_BYTES}
                required={promoteFinding && canSave && !findingCommitted}
                aria-invalid={noteError ? 'true' : undefined}
                aria-describedby={noteDescribedBy}
                placeholder="Explain what this view shows, why it matters, or any caveats for readers…"
                disabled={submitting}
                onChange={event => {
                  const next = event.currentTarget.value
                  setConfirmingDiscard(false)
                  setBlockNote(next)
                  if (noteError && !validateNoteField(next, promoteFinding && canSave && !findingCommitted)) {
                    setNoteError('')
                  }
                }}
                onBlur={() => {
                  setNoteError(validateNoteField(blockNote, promoteFinding && canSave && !findingCommitted))
                }}
              />
              <div className="add-to-report-hint-row">
                <p id={blockNoteHelpId} className="add-to-report-hint">
                  Printed under this block in HTML, PDF and Word exports, and in the block’s speaker notes in PowerPoint.
                </p>
                <span className="add-to-report-counter">{noteBytes.toLocaleString('en-US')} / {MAX_BLOCK_NOTE_BYTES.toLocaleString('en-US')} B</span>
              </div>
              {noteError && (
                <p id={blockNoteErrorId} className="add-to-report-error" role="alert">
                  {noteError}
                </p>
              )}
            </div>

            {currentBlocks.length === 0 ? (
              <p className="add-to-report-hint">
                This will be added as block 1 of the report draft.
              </p>
            ) : (
              <fieldset className="add-to-report-fieldset" disabled={submitting}>
                <legend>Placement in report</legend>
                <div className="add-to-report-radio-stack">
                  <label className={`add-to-report-choice${full ? ' add-to-report-choice--disabled' : ''}`}>
                    <input
                      type="radio"
                      name="placement"
                      value="append"
                      checked={placementChoice === 'append'}
                      disabled={full}
                      onChange={() => { setConfirmingDiscard(false); setPlacementChoice('append') }}
                    />
                    <span>Append to end (block {currentBlocks.length + 1})</span>
                  </label>
                  <label className={`add-to-report-choice${full ? ' add-to-report-choice--disabled' : ''}`}>
                    <input
                      type="radio"
                      name="placement"
                      value="prepend"
                      checked={placementChoice === 'prepend'}
                      disabled={full}
                      onChange={() => { setConfirmingDiscard(false); setPlacementChoice('prepend') }}
                    />
                    <span>Insert at top (block 1)</span>
                  </label>
                  {matchingBlocks.length > 0 && (
                    <>
                      <label className="add-to-report-choice">
                        <input
                          type="radio"
                          name="placement"
                          value="replace"
                          checked={placementChoice === 'replace'}
                          onChange={() => { setConfirmingDiscard(false); setPlacementChoice('replace') }}
                        />
                        <span>
                          {matchingBlocks.length === 1
                            ? `Replace existing “${matchingBlocks[0].displayTitle}” (block ${matchingBlocks[0].position})`
                            : `Replace an existing ${label} block (${matchingBlocks.length} in draft)`}
                        </span>
                      </label>
                      {placementChoice === 'replace' && (matchingBlocks.length > 1 || canCopyExistingText) && (
                        <div className="add-to-report-replace-controls">
                          {matchingBlocks.length > 1 && (
                            <div className="add-to-report-field">
                              <label htmlFor={replaceSelectId}>Block to replace</label>
                              <select
                                id={replaceSelectId}
                                name="replaceTargetId"
                                value={selectedReplaceEntry?.block.id ?? ''}
                                onChange={event => { setConfirmingDiscard(false); setReplaceTargetId(event.currentTarget.value) }}
                              >
                                {matchingBlocks.map(entry => (
                                  <option key={entry.block.id} value={entry.block.id}>
                                    Block {entry.position}: {entry.displayTitle}
                                  </option>
                                ))}
                              </select>
                            </div>
                          )}
                          {canCopyExistingText && (
                            <button type="button" className="btn btn-secondary btn-sm" onClick={copyExistingText}>
                              Load existing title &amp; note
                            </button>
                          )}
                        </div>
                      )}
                    </>
                  )}
                </div>
              </fieldset>
            )}

            <div className="add-to-report-finding-box">
              <label className={`add-to-report-choice${(!canSave || findingCommitted) ? ' add-to-report-choice--disabled' : ''}`}>
                <input
                  id={promoteFindingId}
                  name="promoteFinding"
                  type="checkbox"
                  checked={promoteFinding}
                  disabled={!canSave || submitting || findingCommitted}
                  aria-describedby={!canSave ? viewerFindingHintId : undefined}
                  onChange={event => {
                    const checked = event.currentTarget.checked
                    setConfirmingDiscard(false)
                    setPromoteFinding(checked)
                    if (!checked) setNoteError(validateNoteField(blockNote, false))
                  }}
                />
                <span>Also record as a curated report finding ({BASE_LABELS[baseProfile]} commentary)</span>
              </label>
              {!canSave && (
                <p id={viewerFindingHintId} className="add-to-report-hint">
                  Only editors of this project save curated findings to the run’s commentary.
                </p>
              )}
              {findingCommitted && (
                <p className="add-to-report-hint" role="status">
                  Curated finding saved to {BASE_LABELS[baseProfile]} commentary. Choose a valid placement to finish saving the block.
                </p>
              )}
              {promoteFinding && canSave && !findingCommitted && (
                <p className="add-to-report-hint" data-testid="add-to-report-finding-replaces-hint">
                  Curated findings replace the generated findings list for this audience once saved.
                </p>
              )}
              {promoteFinding && canSave && (
                <fieldset className="add-to-report-fieldset" disabled={submitting || findingCommitted}>
                  <legend>Finding severity</legend>
                  <div className="add-to-report-radio-row">
                    {FINDING_SEVERITIES.map(option => (
                      <label key={option.value} className="add-to-report-choice">
                        <input
                          type="radio"
                          name="findingSeverity"
                          value={option.value}
                          checked={findingSeverity === option.value}
                          onChange={() => { setConfirmingDiscard(false); setFindingSeverity(option.value) }}
                        />
                        <span>{option.label}</span>
                      </label>
                    ))}
                  </div>
                </fieldset>
              )}
            </div>

            {submitError && (
              <p className="add-to-report-error" role="alert">
                {submitError}
              </p>
            )}
          </div>

          <footer className="add-to-report-footer">
            {confirmingDiscard && (
              <div className="add-to-report-discard-bar">
                <span id={discardMessageId}>Discard your unsaved annotations and close?</span>
                <div className="add-to-report-discard-actions">
                  <button
                    ref={keepEditingRef}
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => {
                      setConfirmingDiscard(false)
                      titleInputRef.current?.focus()
                    }}
                  >
                    Keep editing
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    aria-describedby={discardMessageId}
                    onClick={finalizeCancel}
                  >
                    Discard
                  </button>
                </div>
              </div>
            )}
            <div className="add-to-report-footer-actions">
              <button
                type="button"
                className="btn btn-ghost"
                disabled={submitting}
                onClick={requestClose}
              >
                Cancel
              </button>
              {hasOpenBuilder && (
                <button
                  type="button"
                  className="btn btn-secondary"
                  data-submit-intent="open-builder"
                  disabled={submitting}
                  onClick={() => {
                    submitIntentRef.current = 'open-builder'
                    formRef.current?.requestSubmit()
                  }}
                >
                  {submitting ? 'Saving…' : placementChoice === 'replace' ? 'Replace & open builder' : 'Add & open builder'}
                </button>
              )}
              <button
                type="submit"
                className="btn btn-primary"
                data-submit-intent="save"
                disabled={submitting}
                onClick={() => { submitIntentRef.current = 'save' }}
              >
                {submitting ? 'Saving…' : placementChoice === 'replace' ? 'Replace in report' : 'Add to report'}
              </button>
            </div>
          </footer>
        </form>
      </dialog>
    </DialogLayer>
  )
}
