import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'

import type { ReportAnnotations } from '../../../types'
import AddToReportDialog, { type AddToReportOutcome } from './AddToReportDialog'
import type { CapturedViewFilterContext } from './describeCapturedView'
import { copyDraftView, MAX_DRAFT_BLOCKS, useReportDraft, type DraftBaseProfile } from './draftStore'
import './ReportBlockFrame.css'

interface Props {
  testId: string
  testName?: string
  /** The catalog card id ("card.timeline"). */
  block: string
  /** The card's name as the control reads it: "Add Synchronized timeline to report". */
  label: string
  /** The card's view at the moment of adding (read then, not on render). */
  getView?: () => object | undefined
  /** The run has nothing for this card: no control. */
  unavailable?: boolean
  /** The base profile a new draft starts on (the page's audience). */
  base: DraftBaseProfile
  /** Whether the signed-in user saves the run's shared draft and commentary (defaults fail-closed to false). */
  canSave?: boolean
  /** Export metric population for curated findings saved from the dialog. */
  population?: string
  /** Active Filters rail context shown in the captured view summary. */
  filterContext?: CapturedViewFilterContext
  /** Opens the Report builder directly from the dialog or post-save confirmation. */
  onOpenBuilder?: () => void
  /** Updates the page's loaded commentary when a curated finding is saved. */
  onAnnotationsSaved?: (annotations: ReportAnnotations, profile: DraftBaseProfile) => void
  children: ReactNode
}

const BASE_LABELS: Readonly<Record<'executive' | 'engineer', string>> = {
  executive: 'Executive',
  engineer: 'Engineer',
}

function copyFilterContext(ctx: CapturedViewFilterContext | undefined): CapturedViewFilterContext | undefined {
  if (!ctx) return undefined
  return {
    populationLabel: ctx.populationLabel,
    selectedItems: ctx.selectedItems ? [...ctx.selectedItems] : undefined,
    selectedItemKeys: ctx.selectedItemKeys ? [...ctx.selectedItemKeys] : undefined,
    vusersMin: ctx.vusersMin,
    vusersMax: ctx.vusersMax,
    groups: ctx.groups ? [...ctx.groups] : undefined,
    windowFromMs: ctx.windowFromMs,
    windowToMs: ctx.windowToMs,
  }
}

function formatSavedMessage(outcome: AddToReportOutcome): string {
  const baseLabel = BASE_LABELS[outcome.baseProfile]
  const target = outcome.draftName
    ? `“${outcome.draftName}” (${baseLabel} report draft)`
    : `${baseLabel} report draft`
  const blockCount = `${outcome.count} ${outcome.count === 1 ? 'block' : 'blocks'} in report`
  const lead = outcome.replaced
    ? `Replaced block ${outcome.position} in ${target} — ${blockCount}`
    : `Added to ${target} — ${blockCount}`
  return outcome.findingSaved ? `${lead} · recorded in ${baseLabel} findings` : lead
}

/**
 * A dashboard card with an "Add to report" control beside it (EX3.5): clicking
 * freezes the card's current view and opens the Add to report modal so the
 * analyst sees which report draft receives the artifact, reviews the captured
 * view, and adds a title, annotation note, placement or curated finding. An
 * Audit report renders from the archive only, so a draft on the Audit base
 * offers no control.
 */
export default function ReportBlockFrame({
  testId,
  testName,
  block,
  label,
  getView,
  unavailable,
  base,
  canSave = false,
  population,
  filterContext,
  onOpenBuilder,
  onAnnotationsSaved,
  children,
}: Props) {
  const draft = useReportDraft(testId, base)
  const testIdRef = useRef(testId)
  testIdRef.current = testId
  const noticeSeqRef = useRef(0)
  const [statusNotice, setStatusNotice] = useState<{
    testId: string
    text: string
    showOpenBuilder: boolean
    seq: number
  } | null>(null)
  const [dialogState, setDialogState] = useState<{
    testId: string
    capturedView: object | undefined
    filterContext: CapturedViewFilterContext | undefined
  } | null>(null)
  const reasonId = useId()

  const activeDialog = dialogState !== null && dialogState.testId === testId ? dialogState : null
  const activeNotice = statusNotice !== null && statusNotice.testId === testId ? statusNotice : null

  const blocks = draft.definition.blocks
  const count = blocks.length
  const matchingCount = useMemo(
    () => blocks.reduce((sum, entry) => (entry.block === block ? sum + 1 : sum), 0),
    [block, blocks],
  )
  const full = count >= MAX_DRAFT_BLOCKS && matchingCount === 0

  useEffect(() => {
    setDialogState(null)
    setStatusNotice(null)
  }, [testId])

  useEffect(() => {
    if (!statusNotice) return undefined
    const timer = window.setTimeout(() => {
      setStatusNotice(null)
    }, 10_000)
    return () => window.clearTimeout(timer)
  }, [statusNotice])

  const hidden = unavailable || draft.definition.base_profile === 'audit'
  const openDialog = () => {
    setDialogState({
      testId,
      capturedView: copyDraftView(getView?.()),
      filterContext: copyFilterContext(filterContext),
    })
  }

  const handleSaved = (savedTestId: string, outcome: AddToReportOutcome) => {
    if (testIdRef.current !== savedTestId) return
    setDialogState(null)
    noticeSeqRef.current += 1
    setStatusNotice({
      testId: savedTestId,
      text: formatSavedMessage(outcome),
      showOpenBuilder: Boolean(onOpenBuilder) && !outcome.openBuilder,
      seq: noticeSeqRef.current,
    })
    if (outcome.openBuilder) {
      onOpenBuilder?.()
    }
  }

  return (
    <div className="report-block-frame" data-report-block={block}>
      {!hidden && (
        <div className="report-block-frame-actions" data-help-topic="add-to-report">
          {matchingCount > 0 && (
            <span className="report-block-frame-badge" data-testid="report-block-in-draft">
              {matchingCount === 1 ? 'In draft' : `In draft (${matchingCount})`}
            </span>
          )}
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={openDialog}
            disabled={full}
            aria-haspopup="dialog"
            aria-expanded={activeDialog !== null}
            aria-label={`Add ${label} to report`}
            aria-describedby={full ? reasonId : undefined}
          >
            Add to report
          </button>
          {full && <span id={reasonId} className="report-block-frame-status">Report is full ({MAX_DRAFT_BLOCKS} blocks)</span>}
          <span className="report-block-frame-status" role="status">{activeNotice?.text ?? ''}</span>
          {activeNotice?.showOpenBuilder && onOpenBuilder && (
            <button
              type="button"
              className="btn btn-ghost btn-sm report-block-frame-open-builder"
              onClick={onOpenBuilder}
            >
              Open report builder
            </button>
          )}
        </div>
      )}
      {activeDialog !== null && (
        <AddToReportDialog
          key={activeDialog.testId}
          testId={activeDialog.testId}
          testName={testName}
          block={block}
          label={label}
          capturedView={activeDialog.capturedView}
          draft={draft}
          defaultBase={base === 'audit' ? 'engineer' : base}
          canSave={canSave}
          population={population}
          filterContext={activeDialog.filterContext}
          hasOpenBuilder={Boolean(onOpenBuilder)}
          onAnnotationsSaved={onAnnotationsSaved
            ? (annotations, profile) => {
              if (testIdRef.current === activeDialog.testId) onAnnotationsSaved(annotations, profile)
            }
            : undefined}
          onSaved={outcome => handleSaved(activeDialog.testId, outcome)}
          onCancel={() => setDialogState(current => (current?.testId === activeDialog.testId ? null : current))}
        />
      )}
      {children}
    </div>
  )
}
