import { useId } from 'react'

import { REPORT_LENSES, type ReportLens } from '../../appRouting'
import { REPORT_LENS_LABELS } from './reportLensLabels'

interface Props {
  activeLens: ReportLens
  onLensChange: (lens: ReportLens) => void
  /** What the audience changes where the switcher sits; the export dialog keeps the default. */
  hint?: string
}

// The audience picks which report profile exports and commentary use, and on
// the page which sections open first. It never filters the page, so it is a
// labelled toggle group, not a set of tabs.
export default function RunReportLensSwitcher({ activeLens, onLensChange, hint = 'Affects exports and report commentary' }: Props) {
  // The page header and the export dialog each render one.
  const id = useId()
  const labelId = `${id}-audience-label`
  const hintId = `${id}-audience-hint`
  return (
    <div className="run-report-audience">
      <span id={labelId} className="run-report-audience-label">Report audience</span>
      <div className="ux-segmented-control run-report-lens" role="group" aria-labelledby={labelId} aria-describedby={hintId}>
        {REPORT_LENSES.map(lens => (
          <button
            key={lens}
            type="button"
            aria-pressed={activeLens === lens}
            className={`ux-segmented-item run-report-lens-tab${activeLens === lens ? ' active' : ''}`}
            onClick={() => onLensChange(lens)}
          >
            {REPORT_LENS_LABELS[lens]}
          </button>
        ))}
      </div>
      <span id={hintId} className="run-report-audience-hint">{hint}</span>
    </div>
  )
}
