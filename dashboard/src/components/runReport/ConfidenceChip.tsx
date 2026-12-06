import { useEffect, useRef, useState } from 'react'

import type { RunArchiveReport } from '../../types'
import { formatFixed } from '../../utils/numberFormat'
import { confidenceChipText, confidenceSummary } from './confidenceModel'
import './ConfidenceChip.css'

interface Props {
  report: RunArchiveReport | null
  /** False when the run kept no archive: the chip reads "No evidence". */
  hasArchive: boolean
  /** Opens Setup & evidence on its telemetry and archive integrity view. */
  onOpenEvidence: () => void
}

export default function ConfidenceChip({ report, hasArchive, onOpenEvidence }: Props) {
  if (!hasArchive) {
    return (
      <span className="run-report-confidence run-report-confidence-none" data-level="none">
        <span className="run-report-confidence-chip">Confidence: No evidence</span>
      </span>
    )
  }
  if (!report) return null
  return <ConfidencePopover report={report} onOpenEvidence={onOpenEvidence} />
}

// The chip is a disclosure whose body floats over the page, so it closes like
// a popover: on Escape and on a pointer down outside it, with focus kept on
// the chip rather than dropped to the page.
function ConfidencePopover({ report, onOpenEvidence }: { report: RunArchiveReport; onOpenEvidence: () => void }) {
  const detailsRef = useRef<HTMLDetailsElement>(null)
  const summaryRef = useRef<HTMLElement>(null)
  const [open, setOpen] = useState(false)

  useEffect(() => {
    const details = detailsRef.current
    if (!open || !details) return
    const onPointerDown = (event: Event) => {
      if (event.target instanceof Node && details.contains(event.target)) return
      // Focus inside the closing body would otherwise fall to the page.
      const active = details.ownerDocument.activeElement
      if (active && active !== summaryRef.current && details.contains(active)) summaryRef.current?.focus()
      details.open = false
    }
    // Escape belongs to the chip only while focus is in it; elsewhere (another
    // input, a dialog) it is left alone.
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || !details.open) return
      event.preventDefault()
      summaryRef.current?.focus()
      details.open = false
    }
    // Focus moving elsewhere on the page closes the chip; focus is not pulled back.
    const onFocusOut = (event: FocusEvent) => {
      const next = event.relatedTarget
      if (details.open && next instanceof Node && !details.contains(next)) details.open = false
    }
    const doc = details.ownerDocument
    doc.addEventListener('pointerdown', onPointerDown)
    doc.addEventListener('mousedown', onPointerDown)
    details.addEventListener('keydown', onKeyDown)
    details.addEventListener('focusout', onFocusOut)
    return () => {
      doc.removeEventListener('pointerdown', onPointerDown)
      doc.removeEventListener('mousedown', onPointerDown)
      details.removeEventListener('keydown', onKeyDown)
      details.removeEventListener('focusout', onFocusOut)
    }
  }, [open])

  const summary = confidenceSummary(report)
  return (
    <details ref={detailsRef} className="run-report-confidence" data-level={summary.level} onToggle={event => setOpen(event.currentTarget.open)}>
      <summary ref={summaryRef} className="run-report-confidence-chip" tabIndex={0}>{confidenceChipText(summary)}</summary>
      <div className="run-report-confidence-body" aria-label="What qualifies these results" role="group">
        {summary.items.length === 0 ? (
          <p>All expected evidence was captured, telemetry passed its checks, and no run validity concern was recorded.</p>
        ) : (
          <ul className="run-report-confidence-items">
            {summary.items.map((item, index) => (
              <li key={`${item.label}-${index}`} data-target={item.target}>
                <strong>{item.label}</strong>
                {item.penaltyPct !== undefined && <span className="run-report-confidence-penalty"> −{formatFixed(item.penaltyPct, 0)}</span>}
                <span className="run-report-confidence-detail">{item.detail}</span>
              </li>
            ))}
          </ul>
        )}
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={() => {
            // Focus moves to the chip before its body closes, so it never drops to the page.
            summaryRef.current?.focus()
            if (detailsRef.current) detailsRef.current.open = false
            onOpenEvidence()
          }}
        >
          Open Setup &amp; evidence
        </button>
      </div>
    </details>
  )
}
