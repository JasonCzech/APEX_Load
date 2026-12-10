import type { RunArchiveReport } from '../types'
import './RunReportDisclosures.css'

export default function CaptureArchiveSummary({ report }: { report: RunArchiveReport }) {
  return <section aria-label="Archived monitoring capture">
    <h3>Monitoring capture evidence</h3>
    <p className="run-report-muted">Samples are bounded, deduplicated, and redacted—not a complete log export. Empty evidence does not prove that no errors occurred.</p>
    <dl className="manifest-definition-grid">
      {(['elk', 'dynatrace'] as const).map(provider => {
        const label = provider === 'elk' ? 'Elastic' : 'Dynatrace'
        const selected = report.manifest?.provenance?.[`${provider}_capture`]
        const samples = provider === 'elk' ? report.elk_samples : report.dynatrace_evidence
        const artifacts = report.manifest?.artifacts?.filter(a => a.name.includes(provider)) || []
        const unavailable = report.integrity?.artifacts?.some(a => a.name.includes(provider) && ['missing', 'mismatch', 'unverifiable'].includes(a.status))
        const state = unavailable ? 'Evidence unavailable or integrity check failed' : samples?.length ? `${samples.length} retained evidence records` : selected ? 'Capture selected; no evidence records returned in this report' : 'Capture not recorded for this run (disabled or older archive)'
        return (
          <div className="manifest-definition" key={provider}>
            <dt>{label}</dt>
            <dd>
              {state}.{artifacts.length > 0 && ` ${artifacts.length} capture artifact${artifacts.length === 1 ? '' : 's'} listed in the manifest.`}
            </dd>
          </div>
        )
      })}
    </dl>
  </section>
}
