import type { RcaAssessment, ReportRootCause } from '../../types/rca'
import RcaBadge from './RcaBadge'
import { rcaCauseStatusLabel, rcaSentence, rcaSeriesInWords, rcaSeriesLabel, rcaSignatureLabel, rcaStatusLabel, rcaVerdictLabel, type RcaTone } from './rcaModel'

const TONES: Record<string, RcaTone> = { supported: 'success', not_measured: 'warning' }

// RcaCauseTable says what became of every known cause over all the run's
// symptoms, in the server's words, so one that was ruled out reads differently
// from one that nothing measured. What would measure a cause links to the
// monitor sources for those who manage them. Each symptom's own verdicts are
// below it.
export default function RcaCauseTable({ assessment, view, monitorSourcesHref }: { assessment: RcaAssessment; view?: ReportRootCause; monitorSourcesHref?: string }) {
  const causes = view?.causes || []
  const verdicts = assessment.verdicts || []
  if (!view?.causes_summary && causes.length === 0 && verdicts.length === 0) return null
  const label = (series: string, id: string) => rcaSeriesLabel(assessment, assessment.anomalies.find(x => x.id === id)?.series || series)
  // The run measures some evidence itself: no monitor source would.
  const fromRun = new Set((assessment.coverage_guidance || []).flatMap(g => g.suggestions.filter(s => s.action === 'run_evidence').map(s => `${g.signature}\n${s.text}`)))
  return (
    <details data-report-focus="rca-causes">
      <summary>Causes considered{causes.length > 0 ? ` (${causes.length})` : ''}</summary>
      {view?.causes_summary && <p>{view.causes_summary}</p>}
      {causes.length > 0 && <div className="table-viewport-wrap">
        <table className="rca-table" data-table-pagination="off" aria-label="Causes considered">
          <thead><tr><th scope="col">Cause</th><th scope="col">Result</th><th scope="col">Why</th></tr></thead>
          <tbody>{causes.map(c => (
            <tr key={c.signature}>
              <th scope="row">{c.title}</th>
              <td><RcaBadge tone={TONES[c.status] || 'info'}>{rcaCauseStatusLabel(c.status)}</RcaBadge></td>
              <td>{c.reason}
                {(c.measure_with?.length || 0) > 0 && <ul className="rca-coverage-sources" aria-label={`What would measure ${c.title}`}>{c.measure_with!.map((text, i) => (
                  <li key={i}>{text}{monitorSourcesHref && !fromRun.has(`${c.signature}\n${text}`) && <> · <a href={monitorSourcesHref}>Monitor sources</a></>}</li>
                ))}</ul>}
              </td>
            </tr>
          ))}</tbody>
        </table>
      </div>}
      {verdicts.length > 0 && <details>
        <summary>By symptom ({verdicts.length})</summary>
        {verdicts.map(v => (
          <div key={v.symptom} className="table-viewport-wrap">
            <table className="rca-table" data-table-pagination="off">
              <caption>{label(v.series, v.symptom)}</caption>
              <thead><tr><th scope="col">Cause</th><th scope="col">Result</th><th scope="col">Why</th></tr></thead>
              <tbody>{v.signatures.map(s => (
                <tr key={s.signature}>
                  <th scope="row">{rcaSignatureLabel(s.signature)}</th>
                  <td>{rcaVerdictLabel(s)}</td>
                  <td>{[...(s.reasons || []).map(reason => rcaSeriesInWords(assessment, reason, rcaSentence)), ...(s.missing?.length ? [`Not measured: ${s.missing.map(rcaStatusLabel).join(', ').toLowerCase()}`] : [])].join('; ')}</td>
                </tr>
              ))}</tbody>
            </table>
            {(v.not_applicable?.length || 0) > 0 && <p className="run-report-muted">{v.not_applicable!.length} causes cannot explain this kind of change.</p>}
          </div>
        ))}
      </details>}
    </details>
  )
}
