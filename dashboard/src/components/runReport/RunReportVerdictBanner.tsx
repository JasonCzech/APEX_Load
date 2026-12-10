import { useEffect, useState } from 'react'

import type { ReportAnnotations, RunArchiveReport } from '../../types'
import { effectiveReportVerdict } from './runReportModel'
import { REPORT_LENS_LABELS } from './reportLensLabels'
import type { ReportLens } from '../../appRouting'
import { formatDateTime } from '../../utils/dateTime'

interface EditProps {
  readOnly?: false
  status: string
  explanation: string
  saving: boolean
  disabled?: boolean
  onStatusChange: (status: string) => void
  onExplanationChange: (explanation: string) => void
  onSaveOverride: (status: string, explanation: string) => Promise<boolean>
}

/** The reading surface's form: the saved assessment beside the computed verdict, nothing to edit. */
interface ReadOnlyProps {
  readOnly: true
  /** The saved assessment is still loading: nothing is said about it yet. */
  loading?: boolean
  /** The saved assessment could not be loaded. */
  unavailable?: boolean
}

type Props = { report: RunArchiveReport | null; annotations: ReportAnnotations | null } & (EditProps | ReadOnlyProps)

function verdictProvenance(annotations: ReportAnnotations | null): string {
  const shared = 'One assessment per run: it appears in every report audience and export.'
  if (!annotations?.verdict_override) return shared
  const author = annotations.verdict_updated_by || annotations.updated_by
  const audience = annotations.verdict_profile ? REPORT_LENS_LABELS[annotations.verdict_profile as ReportLens] ?? annotations.verdict_profile : ''
  const when = annotations.verdict_updated_at ? formatDateTime(annotations.verdict_updated_at) : ''
  const setBy = [author && `by ${author}`, audience && `from the ${audience} report`, when && `on ${when}`].filter(Boolean).join(' ')
  return setBy ? `Set ${setBy}. ${shared}` : shared
}

function verdictTone(verdict: ReturnType<typeof effectiveReportVerdict>) {
  if (verdict.failed) return 'fail'
  if (!/^(pass|passed|complete|completed|finished)$/i.test((verdict.status || '').trim())) return 'conditional'
  return 'pass'
}

function formatVerdictBadgeLabel(status: string): string {
  return status === 'Conditional Pass' ? 'Conditional pass' : status
}

export default function RunReportVerdictBanner(props: Props) {
  const { report, annotations } = props
  const verdict = effectiveReportVerdict(report, annotations)
  if (props.readOnly) {
    const saved = annotations?.verdict_override
    const rationale = annotations?.verdict_explanation?.trim()
    return (
      <section
        className={`run-report-verdict run-report-verdict-${verdictTone(verdict)}`}
        aria-label="Analyst assessment"
        data-help-topic="verdict-override"
      >
        <p className="run-report-verdict-readonly">
          Computed <span className="run-report-verdict-badge">{formatVerdictBadgeLabel(verdict.status)}</span>
          {saved
            ? <>{' · '}Analyst: <strong>{formatVerdictBadgeLabel(saved)}</strong>{rationale ? ` — ${rationale}` : ''}</>
            : props.unavailable ? ' · Analyst assessment unavailable'
              : props.loading || !annotations ? null
                : ' · Analyst: no assessment recorded'}
        </p>
        {saved && <p className="run-report-muted run-report-override-provenance">{verdictProvenance(annotations)}</p>}
      </section>
    )
  }
  return <VerdictOverrideForm {...props} verdict={verdict} />
}

function VerdictOverrideForm({
  annotations,
  verdict,
  status,
  explanation,
  saving,
  disabled = false,
  onStatusChange,
  onExplanationChange,
  onSaveOverride,
}: EditProps & { annotations: ReportAnnotations | null; verdict: ReturnType<typeof effectiveReportVerdict> }) {
  const [message, setMessage] = useState('')
  const controlsDisabled = saving || disabled

  useEffect(() => {
    setMessage('')
  }, [explanation, status])

  const save = async () => {
    setMessage('')
    if (await onSaveOverride(status, explanation)) {
      setMessage('Saved')
    }
  }

  return (
    <section
      className={`run-report-verdict run-report-verdict-${verdictTone(verdict)}`}
      aria-label="Analyst assessment"
      data-help-topic="verdict-override"
    >
      <div className="run-report-verdict-header-compact">
        <h2>Analyst assessment</h2>
        <p className="run-report-muted">
          Shared across report audiences beside computed acceptance{' '}
          <span className="run-report-verdict-badge">{formatVerdictBadgeLabel(verdict.status)}</span>.
        </p>
      </div>
      <div className="run-report-override run-report-override-compact">
        <label className="run-report-override-status-field">
          <span>Status</span>
          <select value={status} onChange={event => onStatusChange(event.currentTarget.value)} disabled={controlsDisabled}>
            <option value="">No analyst assessment</option>
            <option value="Pass">Pass</option>
            <option value="Conditional Pass">Conditional pass</option>
            <option value="Fail">Fail</option>
          </select>
        </label>
        <label className="run-report-override-explanation-field">
          <span>Explanation</span>
          <textarea
            value={explanation}
            onChange={event => onExplanationChange(event.currentTarget.value)}
            rows={1}
            placeholder="Optional engineering sign-off rationale"
            disabled={controlsDisabled}
          />
        </label>
        <div className="run-report-override-actions">
          <button className="btn btn-sm btn-primary" type="button" onClick={() => void save()} disabled={controlsDisabled}>
            {saving ? 'Saving…' : 'Save'}
          </button>
          {disabled && !saving && <span role="status">Annotations unavailable</span>}
          {message && <span role="status">{message}</span>}
        </div>
      </div>
      <p className="run-report-muted run-report-override-provenance">{verdictProvenance(annotations)}</p>
    </section>
  )
}
