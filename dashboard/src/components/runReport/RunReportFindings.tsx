import { useState } from 'react'
import { FINDINGS_VISIBLE, INSIGHT_RULE_LABELS, type FindingJump, type FindingSeverity, type RankedFinding, type ReportInsightNotEvaluated } from './findingsModel'

const SEVERITY: Record<FindingSeverity, { label: string; tone: string }> = {
  major: { label: 'Major', tone: 'danger' },
  minor: { label: 'Minor', tone: 'warning' },
  info: { label: 'Info', tone: 'muted' },
}

interface Props {
  /** Null while the report loads. */
  findings: RankedFinding[] | null
  onJump: (jump: FindingJump) => void
  /** The insight checks the server could not run, each with its reason; kept out of the list. */
  notEvaluated?: readonly ReportInsightNotEvaluated[]
}

/** The Summary's one ranked list of findings: each once, with a severity, a sentence and one link. */
export default function RunReportFindings({ findings, onJump, notEvaluated = [] }: Props) {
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
      {findings && notEvaluated.length > 0 && (
        <details className="run-report-subdisclosure run-report-findings-not-evaluated">
          <summary>
            <span className="rr-disclosure-title">{notEvaluated.length === 1 ? '1 check was not evaluated' : `${notEvaluated.length.toLocaleString()} checks were not evaluated`}</span>
          </summary>
          <ul>
            {notEvaluated.map(rule => <li key={rule.id}><strong>{INSIGHT_RULE_LABELS[rule.id] ?? rule.id}</strong>: {rule.reason}</li>)}
          </ul>
        </details>
      )}
    </section>
  )
}
