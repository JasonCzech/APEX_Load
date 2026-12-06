import { useState } from 'react'
import { FINDINGS_VISIBLE, type FindingJump, type FindingSeverity, type RankedFinding } from './findingsModel'

const SEVERITY: Record<FindingSeverity, { label: string; tone: string }> = {
  major: { label: 'Major', tone: 'danger' },
  minor: { label: 'Minor', tone: 'warning' },
  info: { label: 'Info', tone: 'muted' },
}

interface Props {
  /** Null while the report loads. */
  findings: RankedFinding[] | null
  onJump: (jump: FindingJump) => void
}

/** The Summary's one ranked list of findings: each once, with a severity, a sentence and one link. */
export default function RunReportFindings({ findings, onJump }: Props) {
  const [showAll, setShowAll] = useState(false)
  const shown = findings && !showAll ? findings.slice(0, FINDINGS_VISIBLE) : findings
  return (
    <section className="run-report-panel run-report-findings" aria-label="Findings">
      <h2>Findings</h2>
      {!findings ? (
        <p className="run-report-muted">Findings will appear when the report loads.</p>
      ) : findings.length === 0 ? (
        <p>No findings</p>
      ) : (
        <ol className="run-report-findings-list">
          {shown!.map(finding => {
            const severity = SEVERITY[finding.severity] ?? SEVERITY.major
            return (
              <li key={finding.id} data-finding-id={finding.id}>
                <span className={`rr-disclosure-pill ${severity.tone}`}>{severity.label}</span>
                {finding.curated && <span className="ux-type-chip">Analyst</span>}
                <span className="run-report-finding-sentence">{finding.sentence}</span>
                {finding.jump && (
                  <button type="button" className="btn btn-secondary btn-sm" onClick={() => onJump(finding.jump!)}>
                    {finding.jump.label}
                  </button>
                )}
              </li>
            )
          })}
        </ol>
      )}
      {findings && findings.length > FINDINGS_VISIBLE && (
        <button type="button" className="btn btn-ghost btn-sm" aria-expanded={showAll} onClick={() => setShowAll(value => !value)}>
          {showAll ? 'Show fewer' : `Show all ${findings.length.toLocaleString()}`}
        </button>
      )}
    </section>
  )
}
