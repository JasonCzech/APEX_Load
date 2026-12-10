import type { BrowserEvidenceWithheld } from '../types'
import { browserEvidenceWarningText } from './browserEvidenceWarnings'

interface BrowserEvidenceWithheldTableProps {
  rows: BrowserEvidenceWithheld[]
}

/**
 * Browser evidence (HAR or screenshots) the run's sessions withheld because
 * the run uses secrets: pixels and raw HAR cannot be scrubbed, so they fail
 * closed. Each code is shown with readable text so missing evidence is
 * explained.
 */
export default function BrowserEvidenceWithheldTable({ rows }: BrowserEvidenceWithheldTableProps) {
  if (rows.length === 0) return null
  return (
    <div className="archive-browser-evidence-withheld" data-testid="archive-browser-evidence-withheld">
      <h4>Browser evidence withheld</h4>
      <p className="scenario-script-status">
        Screenshots and raw HAR cannot be scrubbed, so a run that uses secrets keeps neither for its browser sessions.
      </p>
      <div className="table-viewport-wrap">
        <table className="data-table" data-table-pagination="off">
          <thead>
            <tr><th>Evidence</th><th>Code</th><th className="num">Sessions</th></tr>
          </thead>
          <tbody>
            {rows.map(row => (
              <tr key={row.code}>
                <td>{browserEvidenceWarningText(row.code) || row.message || row.code}</td>
                <td className="cell-mono">{row.code}</td>
                <td className="num">{row.sessions}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
