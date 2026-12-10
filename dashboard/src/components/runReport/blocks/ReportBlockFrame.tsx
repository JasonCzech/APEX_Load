import { useEffect, useId, useState, type ReactNode } from 'react'

import { MAX_DRAFT_BLOCKS, useReportDraft, type DraftBaseProfile } from './draftStore'
import './ReportBlockFrame.css'

interface Props {
  testId: string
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
  children: ReactNode
}

/**
 * A dashboard card with an "Add to report" control beside it (EX3.5): adding
 * appends the card, with its current view, to the run's working draft and
 * confirms in place. An Audit report renders from the archive only, so a
 * draft on the Audit base offers no control.
 */
export default function ReportBlockFrame({ testId, block, label, getView, unavailable, base, children }: Props) {
  const draft = useReportDraft(testId, base)
  const [message, setMessage] = useState('')
  const reasonId = useId()
  const count = draft.definition.blocks.length
  const full = count >= MAX_DRAFT_BLOCKS
  useEffect(() => {
    if (!message) return undefined
    const timer = window.setTimeout(() => setMessage(''), 6000)
    return () => window.clearTimeout(timer)
  }, [message])
  const hidden = unavailable || draft.definition.base_profile === 'audit'
  const add = () => {
    const result = draft.add(block, getView?.())
    setMessage(result.ok ? `Added — ${result.count} ${result.count === 1 ? 'block' : 'blocks'} in report` : result.reason)
  }
  return (
    <div className="report-block-frame" data-report-block={block}>
      {!hidden && (
        <div className="report-block-frame-actions" data-help-topic="add-to-report">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={add}
            disabled={full}
            aria-label={`Add ${label} to report`}
            aria-describedby={full ? reasonId : undefined}
          >
            Add to report
          </button>
          {full && <span id={reasonId} className="report-block-frame-status">Report is full ({MAX_DRAFT_BLOCKS} blocks)</span>}
          <span className="report-block-frame-status" role="status">{message}</span>
        </div>
      )}
      {children}
    </div>
  )
}
