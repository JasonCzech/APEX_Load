import LiveTableReportSummary from './LiveTableReportSummary'
import DialogLayer from './ux/DialogLayer'
import RunOutcomeSummary from './RunOutcomeSummary'
import { reportAcceptance, formatReportPercent, defaultReportPopulation, exportPopulationFor, populationLabels, reportPopulationOverview, type MetricPopulation } from './runReport/reportPresentation'
import { COLLAPSED_POPULATION_LABELS, scriptOnlyHeadlineReport } from './runReport/transactionCollapseModel'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import Logo from './Logo'
import MarkdownRenderer from './MarkdownRenderer'
import PercentileQualityMark from './PercentileQualityMark'
import ReportCharts from './ReportCharts'
import { formatMs, formatNumber } from './runReport/runReportModel'
import ReportRootCauseView from './rca/ReportRootCauseView'
import {
  formatMetricSlaCoverage,
  formatMetricSlaValue,
  metricSlaLimitText,
  metricSlaNotApplicableText,
  metricSlaOriginLabel,
  metricSlaResultsForReport,
  metricSlaScopeText,
  metricSlaSentence,
  metricSlaSeriesSummary,
  metricSlaSeverityLabel,
  metricSlaStatusLabel,
  normalizeMetricSlaStatus,
  sortMetricSlaResults,
} from './metricSlaModel'
import { useApi } from '../hooks/useApi'
import { useModalDialog } from '../hooks/useModalDialog'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { downloadBlob } from '../utils/fileUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { ReportAnnotations, ReportCommentarySection, ReportFinding, RunArchiveIntegrityReport, RunArchiveReleaseTrendSummary, RunArchiveReport, RunArchiveReportProfile, TestNote } from '../types'
import type { ReportProfileId } from './reportTypeOptions'
import { REPORT_LENS_LABELS } from './runReport/reportLensLabels'
import './ReportComposer.css'
import { formatDateTime } from '../utils/dateTime'

// The audience names the run report's lens switcher shows.
const PROFILE_LABEL: Record<string, string> = REPORT_LENS_LABELS

interface Props {
  comparisonId?: string
  population?: MetricPopulation
  /** The population the export routes are asked for: "script" for the page's collapsed Transactions (EX5). Defaults to `population`. */
  requestPopulation?: MetricPopulation | 'script'
  testId: string
  testName: string
  profile: ReportProfileId
  onAnnotationsSaved?: (annotations: ReportAnnotations) => void
  onClose: () => void
}

type EditableReportAnnotations = Pick<
  ReportAnnotations,
  'title' | 'prepared_by' | 'executive_narrative' | 'section_comments' | 'verdict_override' | 'verdict_explanation' | 'findings'
>

function reportDraftSnapshot(annotations: EditableReportAnnotations): string {
  return JSON.stringify({
    title: annotations.title || '',
    prepared_by: annotations.prepared_by || '',
    executive_narrative: annotations.executive_narrative || '',
    section_comments: Object.fromEntries(Object.entries(annotations.section_comments || {}).sort(([left], [right]) => left.localeCompare(right))),
    verdict_override: annotations.verdict_override || '',
    verdict_explanation: annotations.verdict_explanation || '',
    findings: annotations.findings || [],
  })
}

export default function ReportComposer({ testId, testName, profile, onClose, comparisonId, population, requestPopulation, onAnnotationsSaved }: Props) {
  const api = useApi()
  const { runGuarded } = useNavigationGuardRunner()
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const closeButtonRef = useRef<HTMLButtonElement | null>(null)

  const [editing, setEditing] = useState(false)
  const [report, setReport] = useState<RunArchiveReport | null>(null)
  const [integrity, setIntegrity] = useState<RunArchiveIntegrityReport | null>(null)
  const [sections, setSections] = useState<ReportCommentarySection[]>([])
  const [title, setTitle] = useState('')
  const [preparedBy, setPreparedBy] = useState('')
  const [narrative, setNarrative] = useState('')
  const [comments, setComments] = useState<Record<string, string>>({})
  const [verdictOverride, setVerdictOverride] = useState('')
  const [verdictExplanation, setVerdictExplanation] = useState('')
  const [findings, setFindings] = useState<ReportFinding[]>([])
  const [annotationsUpdatedAt, setAnnotationsUpdatedAt] = useState('')
  // The verdict is shared by every report audience; its own revision guards
  // against reverting a verdict changed from another audience after load.
  const [verdictUpdatedAt, setVerdictUpdatedAt] = useState<string | undefined>(undefined)
  const [updatedBy, setUpdatedBy] = useState('')
  const [testNotes, setTestNotes] = useState<TestNote[]>([])
  const [testNotesError, setTestNotesError] = useState('')
  const [selectedNoteId, setSelectedNoteId] = useState('')
  const [noteSectionId, setNoteSectionId] = useState('')

  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [status, setStatus] = useState('')
  const [savedDraftSnapshot, setSavedDraftSnapshot] = useState<string | null>(null)
  // Preview shows the exact HTML the server exports, so it can never drift from
  // what "Download HTML" produces. It always reflects the last saved commentary.
  const [previewHtml, setPreviewHtml] = useState('')
  const [previewError, setPreviewError] = useState('')
  const [previewLoading, setPreviewLoading] = useState(false)
  const previewFrameRef = useRef<HTMLIFrameElement | null>(null)

  const applyAnnotations = useCallback((annotations: ReportAnnotations) => {
    setTitle(annotations.title || '')
    setPreparedBy(annotations.prepared_by || '')
    setNarrative(annotations.executive_narrative || '')
    setComments(annotations.section_comments || {})
    setVerdictOverride(annotations.verdict_override || '')
    setVerdictExplanation(annotations.verdict_explanation || '')
    setFindings(annotations.findings || [])
    setAnnotationsUpdatedAt(annotations.updated_at || '')
    setVerdictUpdatedAt(annotations.verdict_updated_at)
    setUpdatedBy(annotations.updated_by || '')
    setSavedDraftSnapshot(reportDraftSnapshot(annotations))
  }, [])

  const addFinding = useCallback(() => {
    setFindings((current) => [...current, { id: '', title: '', severity: 'minor' }])
  }, [])

  const updateFinding = useCallback((index: number, patch: Partial<ReportFinding>) => {
    setFindings((current) => current.map((finding, i) => (i === index ? { ...finding, ...patch } : finding)))
  }, [])

  const removeFinding = useCallback((index: number) => {
    setFindings((current) => current.filter((_, i) => i !== index))
  }, [])

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')

    Promise.all([
      (comparisonId ? api.getTestArchiveReport(testId, { comparisonId }) : api.getTestArchiveReport(testId)),
      api.getTestReportAnnotations(testId, profile),
      api.listTestNotes(testId)
        .then((response) => ({ response, error: '' }))
        .catch((err: unknown) => ({
          response: { test_id: testId, notes: [] as TestNote[] },
          error: getErrorMessage(err, 'Unable to load test notes'),
        })),
      // Re-verify artifact integrity for the audit profile only — it re-hashes the
      // archived files server-side, so other profiles skip it. A failure degrades to
      // no banner rather than blocking the whole report.
      profile === 'audit'
        ? api.verifyTestArchive(testId).catch(() => null)
        : Promise.resolve(null),
    ])
      .then(([reportResult, annotationsResult, notesResult, integrityResult]) => {
        if (cancelled) return
        setReport(reportResult)
        setIntegrity(integrityResult)
        setSections(annotationsResult.sections || [])
        setNoteSectionId(annotationsResult.sections?.[0]?.id || '')
        applyAnnotations(annotationsResult.annotations)
        setTestNotesError(notesResult.error)
        const loadedNotes = notesResult.response.notes || []
        setTestNotes(loadedNotes)
        setSelectedNoteId(loadedNotes[0]?.id || '')
      })
      .catch((err: unknown) => {
        if (!cancelled) setError(getErrorMessage(err, 'Unable to load report data'))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })

    return () => {
      cancelled = true
    }
  }, [api, testId, profile, comparisonId, applyAnnotations])

  const persist = useCallback(async (): Promise<boolean> => {
    setSaving(true)
    setStatus('')
    try {
      // Drop findings with no title so a stray empty row never replaces the
      // auto-derived list; the backend backfills any missing F-0n ids.
      const cleanedFindings = findings
        .map((finding) => ({ ...finding, title: finding.title.trim() }))
        .filter((finding) => finding.title !== '')
      const response = await api.saveTestReportAnnotations(testId, profile, {
        expected_updated_at: annotationsUpdatedAt,
        title: title.trim(),
        prepared_by: preparedBy.trim(),
        executive_narrative: narrative.trim(),
        section_comments: comments,
        verdict_override: verdictOverride,
        verdict_explanation: verdictExplanation.trim(),
        expected_verdict_updated_at: verdictUpdatedAt,
        findings: cleanedFindings,
      })
      applyAnnotations(response.annotations)
      onAnnotationsSaved?.(response.annotations)
      setStatus('Saved')
      return true
    } catch (err: unknown) {
      setStatus(getErrorMessage(err, 'Save failed'))
      return false
    } finally {
      setSaving(false)
    }
  }, [annotationsUpdatedAt, api, testId, profile, title, preparedBy, narrative, comments, verdictOverride, verdictExplanation, verdictUpdatedAt, findings, applyAnnotations, onAnnotationsSaved])

  const currentDraftSnapshot = useMemo(() => reportDraftSnapshot({
    title,
    prepared_by: preparedBy,
    executive_narrative: narrative,
    section_comments: comments,
    verdict_override: verdictOverride,
    verdict_explanation: verdictExplanation,
    findings,
  }), [comments, findings, narrative, preparedBy, title, verdictExplanation, verdictOverride])
  const isDirty = savedDraftSnapshot !== null && currentDraftSnapshot !== savedDraftSnapshot
  const isDirtyRef = useRef(isDirty)
  const persistRef = useRef(persist)
  isDirtyRef.current = isDirty
  persistRef.current = persist
  const navigationGuard = useMemo<NavigationGuard>(() => ({
    id: `report-composer-${testId}-${profile}`,
    label: `${PROFILE_LABEL[profile] || profile} report`,
    isDirty: () => isDirtyRef.current,
    save: () => persistRef.current(),
    discard: () => undefined,
  }), [profile, testId])
  useNavigationGuard(navigationGuard, isDirty)
  const handleClose = useCallback(() => runGuarded(onClose), [onClose, runGuarded])
  useModalDialog({ dialogRef, initialFocusRef: closeButtonRef, onClose: handleClose })

  const effectivePopulation = population ?? (report?.metric_populations ? defaultReportPopulation(report) : undefined)
  // Headline numbers use the selected metric population (or the run report's
  // default population) so the preview and export match the on-screen KPIs.
  const headlinePopulation = effectivePopulation ?? defaultReportPopulation(report)
  // A transaction view of a run that tells script rows apart is script
  // transactions, as the Run Results page shows it (EX5): the server reads
  // "transaction" as every row as recorded.
  const queryPopulation = requestPopulation ?? (effectivePopulation ? exportPopulationFor(report, effectivePopulation) : undefined)
  const scriptView = queryPopulation === 'script'

  const handleDownloadHtml = useCallback(async () => {
    if (isDirty && !(await persist())) return
    try {
      const options = (comparisonId || queryPopulation)
        ? { ...(comparisonId ? { comparisonId } : {}), ...(queryPopulation ? { population: queryPopulation } : {}) }
        : undefined
      const blob = await (options ? api.downloadTestReport(testId, profile, options) : api.downloadTestReport(testId, profile))
      const slug = (testName || testId).toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '')
      await downloadBlob(blob, `${slug || 'apexload'}-${profile}-report.html`)
    } catch (err: unknown) {
      setStatus(getErrorMessage(err, 'Download failed'))
    }
  }, [api, isDirty, persist, testId, testName, profile, comparisonId, queryPopulation])

  const handlePrint = useCallback(() => {
    previewFrameRef.current?.contentWindow?.print()
  }, [])

  const handleToggleEditing = useCallback(async () => {
    // Leaving the editor saves first so the preview renders the edited commentary.
    if (editing && isDirty && !(await persist())) return
    setEditing(current => !current)
  }, [editing, isDirty, persist])

  useEffect(() => {
    if (editing || loading || !report) return
    let cancelled = false
    setPreviewLoading(true)
    setPreviewError('')
    const options = (comparisonId || queryPopulation)
      ? { ...(comparisonId ? { comparisonId } : {}), ...(queryPopulation ? { population: queryPopulation } : {}) }
      : undefined
    const previewDownload = options ? api.downloadTestReport(testId, profile, options) : api.downloadTestReport(testId, profile)
    previewDownload.then(blob => blob.text())
      .then(html => { if (!cancelled) setPreviewHtml(html) })
      .catch((err: unknown) => { if (!cancelled) setPreviewError(getErrorMessage(err, 'Unable to render report preview')) })
      .finally(() => { if (!cancelled) setPreviewLoading(false) })
    return () => { cancelled = true }
  }, [api, editing, loading, report, testId, profile, annotationsUpdatedAt, comparisonId, queryPopulation])

  const overview = report?.overview
  const headline = reportPopulationOverview(scriptView ? scriptOnlyHeadlineReport(report) : report, headlinePopulation)
  const manifest = report?.manifest
  const slaBreached = manifest?.sla_breached ?? false
  const profileLabel = PROFILE_LABEL[profile] || profile
  const isExecutive = profile === 'executive'
  const isEngineer = profile === 'engineer'
  const isAudit = profile === 'audit'

  // Per-artifact verification verdicts keyed by artifact name, so the inventory
  // table can show each row's match/mismatch/missing status alongside its hash.
  const integrityByName = useMemo(
    () => new Map((integrity?.artifacts || []).map((artifact) => [artifact.name, artifact])),
    [integrity],
  )

  // Gate preview sections off the matching profile's included_sections — the same
  // single source of truth the backend renderers use — not hardcoded profile ids,
  // so a 4th/custom backend profile no longer renders a hybrid-executive preview.
  // When the report does not carry a matching profile with declared sections
  // (older payloads, tests), fall back to the id-based isExecutive/isEngineer/
  // isAudit booleans so behavior is unchanged.
  const sectionSet = useMemo(
    () => buildSectionSet(report?.report_profiles, profile),
    [report?.report_profiles, profile],
  )
  const has = useCallback(
    (id: string, fallback: boolean): boolean => (sectionSet ? sectionSet.has(id) : fallback),
    [sectionSet],
  )
  // Narrative/summary heading derived from declared sections (falling back to the
  // profile id) so it stays correct for profiles beyond the built-in three.
  const summaryLabel = has('audit_identity', isAudit) || has('official_outcome', isAudit)
    ? 'Audit summary'
    : 'Executive summary'
  const executionPlanApproval = manifest?.provenance?.governance?.execution_plan_approval
  const executionPlanApprovalSummary = executionPlanApproval
    ? [
        executionPlanApproval.status || '—',
        executionPlanApproval.resolved_by || executionPlanApproval.requested_by || '—',
        executionPlanApproval.decision_reason || 'no reason captured',
      ].join(' · ')
    : 'not captured'
  const metricSlaResults = useMemo(() => metricSlaResultsForReport(report), [report])
  const metricSlaRows = useMemo(
    () => sortMetricSlaResults(metricSlaResults.filter(result => normalizeMetricSlaStatus(result.status) !== 'not_applicable')),
    [metricSlaResults],
  )
  const metricSlaNotApplicable = metricSlaNotApplicableText(metricSlaResults)
  // The compliance section (a superset of the scorecard) wins when a profile declares both. Without declared
  // sections the built-in profiles decide, as the export does: engineer is compliance, executive the scorecard.
  const metricSlaCompliance = has('sla_detail', isEngineer)
  const metricSlaScorecard = !metricSlaCompliance && has('sla_rollup', isExecutive)
  const selectedNote = useMemo(
    () => testNotes.find((note) => note.id === selectedNoteId) || null,
    [selectedNoteId, testNotes],
  )

  const topActions = useMemo(() => {
    const source = !report?.metric_populations
      ? report?.by_action
      : headlinePopulation === 'transaction'
        // Script transactions leave the automatic per-request rows out, as the page does.
        ? scriptView ? Object.fromEntries(Object.entries(report.by_transaction ?? {}).filter(([, stats]) => stats.origin !== 'auto_request')) : report.by_transaction
        : headlinePopulation === 'unknown'
          ? report.by_unknown
          : report.by_request
    const entries = Object.entries(source || {})
    entries.sort((a, b) => b[1].transactions - a[1].transactions)
    return entries.slice(0, profile === 'executive' ? 5 : 20)
  }, [headlinePopulation, scriptView, profile, report?.by_action, report?.by_request, report?.by_transaction, report?.by_unknown, report?.metric_populations])

  const appendSelectedNoteToSummary = useCallback(() => {
    if (!selectedNote) return
    setNarrative((current) => appendReportText(current, selectedNote.body))
    setStatus('Inserted note')
  }, [selectedNote])

  const appendSelectedNoteToSection = useCallback(() => {
    if (!selectedNote) return
    const sectionId = noteSectionId || sections[0]?.id
    if (!sectionId) return
    setComments((current) => ({
      ...current,
      [sectionId]: appendReportText(current[sectionId] || '', selectedNote.body),
    }))
    setNoteSectionId(sectionId)
    setStatus('Inserted note')
  }, [noteSectionId, sections, selectedNote])

  const convertSelectedNoteToFinding = useCallback(() => {
    if (!selectedNote) return
    setFindings((current) => [
      ...current,
      {
        id: '',
        title: firstNoteLine(selectedNote.body),
        severity: 'info',
        observed: selectedNote.body,
      },
    ])
    setStatus('Inserted finding')
  }, [selectedNote])

  return (
    <DialogLayer className="report-composer-dialog-layer">
      <div ref={dialogRef} className="report-composer-overlay" role="dialog" aria-modal="true" aria-label="Report composer">
      <div className="report-toolbar">
        <div className="report-toolbar-left">
          <button ref={closeButtonRef} type="button" className="btn btn-secondary" onClick={handleClose}>Close</button>
          <span className="report-toolbar-title">{profileLabel} · {testName}</span>
        </div>
        <div className="report-toolbar-right">
          {status && <span className="report-save-status">{status}</span>}
          <button type="button" className="btn btn-secondary" onClick={handleToggleEditing} disabled={saving || loading}>{editing ? 'Preview' : 'Edit commentary'}</button>
          <button type="button" className="btn btn-secondary" onClick={persist} disabled={!editing || saving || loading}>
            {saving ? 'Saving…' : 'Save'}
          </button>
          <button type="button" className="btn btn-secondary" onClick={handleDownloadHtml} disabled={loading || !report}>
            Download HTML
          </button>
          <button type="button" className="btn btn-primary" onClick={handlePrint} disabled={editing || loading || !report || !previewHtml} title="Print the HTML report or save it with your browser. Use Print-ready PDF in the report export section for the paged PDF file.">
            Print HTML report
          </button>
        </div>
      </div>

      <div className="report-scroll">
        {loading && <p className="report-status" role="status" aria-live="polite">Loading report…</p>}
        {error && <p className="report-status report-error" role="alert">{error}</p>}

        {!loading && !error && report && !editing && (
          <div className="report-preview-frame-wrap">
            {previewError && <p className="report-status report-error" role="alert">{previewError}</p>}
            {previewLoading && !previewHtml && <p className="report-status" role="status" aria-live="polite">Rendering report…</p>}
            {previewHtml && (
              <iframe
                ref={previewFrameRef}
                className="report-preview-frame"
                title="Report preview"
                sandbox="allow-same-origin allow-modals"
                srcDoc={previewHtml}
              />
            )}
          </div>
        )}

        {!loading && !error && report && editing && (
          <article className="report-paper">
            <fieldset className="report-edit-fields" disabled={!editing}>
            <header className="report-cover">
              <div className="report-brand">
                <Logo size={40} />
                <span className="report-brand-name">APEX Load</span>
              </div>
              <p className="report-eyebrow">{profileLabel} report</p>
              <textarea
                rows={2}
                className="report-title-input"
                value={title}
                onChange={(event) => setTitle(event.target.value)}
                placeholder="Report title"
                aria-label="Report title"
              />
              <div className="report-cover-meta">
                <span><strong>Test:</strong> {manifest?.test_name || testName}</span>
                <span><strong>Test ID:</strong> {manifest?.test_id || testId}</span>
                <span><strong>Status:</strong> {manifest?.status || 'COMPLETE'}</span>
                <span><strong>Completed:</strong> {formatTime(manifest?.completed_at)}</span>
              </div>
              <label className="report-prepared-by">
                <span>Prepared by</span>
                <input
                  value={preparedBy}
                  onChange={(event) => setPreparedBy(event.target.value)}
                  placeholder="Analyst name"
                />
              </label>
            </header>

            <RunOutcomeSummary report={report} showRootCause={false} />
            <section className="report-metrics">
              <Metric label="Acceptance" value={reportAcceptance(report).status} tone={reportAcceptance(report).failed ? 'danger' : reportAcceptance(report).conditional ? 'warn' : 'ok'} />
              <Metric label="Archive records" value={formatInt(overview?.transactions)} />
              <Metric label="Avg latency" value={formatMs(headline?.avg_response_ms)} />
              <Metric label="Error rate" value={formatReportPercent(headline?.error_pct)} tone={(headline?.error_pct ?? 0) > 0 ? 'warn' : 'ok'} />
              <Metric label={headlinePopulation === 'transaction' ? 'Peak TPS (transactions/s)' : 'Peak TPS (attempts/s)'} value={formatNumber(headline?.peak_tps, 1)} />
              <Metric label="Peak VUsers" value={formatInt(overview?.peak_active_vusers)} />
            </section>
            <p className="report-hint">Headline metrics: {scriptView ? COLLAPSED_POPULATION_LABELS.transaction : populationLabels[headlinePopulation]} · whole run</p>

            <section className="report-section">
              <h2>Analyst assessment</h2>
              <p>Computed acceptance: {reportAcceptance(report).status}. {reportAcceptance(report).explanation}</p>
              <p className="report-hint no-print">
                Optional analyst signoff is recorded separately. It does not change the computed acceptance assessment.
              </p>
              <label className="report-comment">
                <span>Analyst signoff</span>
                <select
                  className="report-select"
                  value={verdictOverride}
                  onChange={(event) => setVerdictOverride(event.target.value)}
                >
                  <option value="">No analyst assessment</option>
                  <option value="Pass">Pass</option>
                  <option value="Conditional Pass">Conditional pass</option>
                  <option value="Fail">Fail</option>
                </select>
              </label>
              <label className="report-comment">
                <span>Verdict explanation</span>
                <textarea
                  value={verdictExplanation}
                  onChange={(event) => setVerdictExplanation(event.target.value)}
                  placeholder="Explain the analyst assessment."
                  rows={2}
                />
              </label>
            </section>

            <section className="report-section">
              <h2>{summaryLabel}</h2>
              <textarea
                className="report-narrative"
                value={narrative}
                onChange={(event) => setNarrative(event.target.value)}
                placeholder={isAudit ? 'Summarize the audit scope, evidence posture, and exceptions…' : isEngineer ? 'Summarize the technical outcome, bottlenecks, and follow-up…' : 'Summarize the outcome of this run for stakeholders…'}
                rows={4}
              />
            </section>

            {has('graphs', !isAudit) && (
              <section className="report-section report-graphs">
                <h2>Performance analysis</h2>
                <ReportCharts report={report} population={headlinePopulation} />
              </section>
            )}

            {has('release_trend', isExecutive) && report.release_trend && (
              <section className="report-section">
                <h2>Release trend</h2>
                <ReleaseTrendSummaryView trend={report.release_trend} />
              </section>
            )}

            {slaBreached && (manifest?.sla_details?.length ?? 0) > 0 && (
              <section className="report-section">
                <h2>SLA findings</h2>
                <ul className="report-list">
                  {manifest?.sla_details?.map((detail, index) => (
                    <li key={index}>{detail}</li>
                  ))}
                </ul>
              </section>
            )}

			{(manifest?.transaction_rule_results?.length ?? 0) > 0 && (
			  <section className="report-section">
				<h2>Transaction SLA rules</h2>
				<div className="report-table-viewport">
				<table className="report-table" data-table-pagination="off">
				  <thead><tr><th>Transaction</th><th>Metric</th><th>Expectation</th><th>Observed</th><th>Severity</th><th>Result</th></tr></thead>
				  <tbody>
					{manifest?.transaction_rule_results?.map((result, index) => (
					  <tr key={`${result.rule.transaction}-${result.rule.phase ?? ''}-${result.rule.metric}-${index}`}>
						<td>{result.rule.transaction}{(result.rule.population || result.rule.protocol || result.rule.group) && <small> · {result.rule.population || 'transaction'} · {result.rule.protocol || 'all protocols'} · {result.rule.group || 'all groups'}</small>}</td>
						<td>{result.rule.phase ? `${result.rule.phase} ${result.rule.metric}` : result.rule.metric}</td>
						<td>{result.rule.comparator} {result.rule.threshold}</td>
						<td>{result.observed !== undefined && <PercentileQualityMark quality={result.percentile_quality} />}{result.observed ?? 'Not evaluated'}</td>
						<td>{result.rule.severity || 'fail'}</td>
						<td>{result.status}</td>
					  </tr>
					))}
				  </tbody>
				</table>
				</div>
			  </section>
			)}

            {/* Gated on the profile's section set, as the export is: the scorecard section (sla_rollup) lists
                result, SLA, observed and limit; the compliance section (sla_detail) adds origin, severity,
                coverage and series, and the not-applicable line. */}
            {((metricSlaCompliance || metricSlaScorecard) && metricSlaRows.length > 0 || (metricSlaCompliance && Boolean(metricSlaNotApplicable))) && (
              <section className="report-section">
                <h2>Metric SLAs</h2>
                {metricSlaRows.length > 0 && <div className="report-table-viewport">
                <table className="report-table" data-table-pagination="off">
                  <thead>{metricSlaCompliance
                    ? <tr><th>Metric SLA</th><th>Origin</th><th>Severity</th><th>Observed</th><th>Limit</th><th>Coverage</th><th>Series</th><th>Result</th></tr>
                    : <tr><th>Result</th><th>Metric SLA</th><th>Observed</th><th>Limit</th></tr>}</thead>
                  <tbody>
                    {metricSlaRows.map((result, index) => {
                      const scope = metricSlaScopeText(result.sla)
                      // The compliance export prints each result's message (why it was not evaluated, how many series breached).
                      const sentence = <td>{metricSlaSentence(result.sla)}{scope && <small> · {scope}</small>}{metricSlaCompliance && result.message && <small className="report-hint"> {result.message}</small>}</td>
                      const observed = <td>{formatMetricSlaValue(result.observed, result.unit || result.sla.unit)}</td>
                      const limit = <td>{metricSlaLimitText(result.sla)}</td>
                      const status = <td>{metricSlaStatusLabel(result.status)}</td>
                      return metricSlaCompliance ? (
                        <tr key={`${result.sla.id}-${index}`}>
                          {sentence}
                          <td>{metricSlaOriginLabel(result)}</td>
                          <td>{metricSlaSeverityLabel(result.sla.severity)}</td>
                          {observed}
                          {limit}
                          <td>{formatMetricSlaCoverage(result.coverage_pct)}</td>
                          <td>{metricSlaSeriesSummary(result)}</td>
                          {status}
                        </tr>
                      ) : (
                        <tr key={`${result.sla.id}-${index}`}>
                          {status}
                          {sentence}
                          {observed}
                          {limit}
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
                </div>}
                {metricSlaNotApplicable && metricSlaCompliance && <p className="report-hint">{metricSlaNotApplicable}.</p>}
              </section>
            )}

            {has('actions', isEngineer) && topActions.length > 0 && (
              <section className="report-section">
                <h2>Action summary</h2>
                <div className="report-table-viewport">
                <table className="report-table" data-table-pagination="off">
                  <thead>
                    <tr>
                      <th>Action</th>
                      <th>Transactions</th>
                      <th>Errors</th>
                      <th>Error rate</th>
                      <th>Avg (ms)</th>
                      <th>Max (ms)</th>
                    </tr>
                  </thead>
                  <tbody>
                    {topActions.map(([name, stats]) => (
                      <tr key={name}>
                        <td>{name}</td>
                        <td>{formatInt(stats.transactions)}</td>
                        <td>{formatInt(stats.errors)}</td>
                        <td>{formatNum(stats.error_pct)}%</td>
                        <td>{formatNum(stats.avg_response_ms)}</td>
                        <td>{formatNum(stats.max_response_ms)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                </div>
              </section>
            )}

            {has('network_phases', isEngineer) && report.network_phases?.overall && (
              <section className="report-section">
                <h2>Network phase breakdown</h2>
                <div className="report-metrics">
                  <Metric label="DNS avg" value={`${formatNum(report.network_phases.overall.avg_dns_ms)} ms`} />
                  <Metric label="Connect avg" value={`${formatNum(report.network_phases.overall.avg_connect_ms)} ms`} />
                  <Metric label="TLS avg" value={`${formatNum(report.network_phases.overall.avg_tls_ms)} ms`} />
                  <Metric label="TTFB avg" value={`${formatNum(report.network_phases.overall.avg_ttfb_ms)} ms`} />
                </div>
              </section>
            )}

            {has('errors', isEngineer) && (report.error_patterns?.length ?? 0) > 0 && (
              <section className="report-section">
                <h2>Error patterns</h2>
                <div className="report-table-viewport">
                <table className="report-table" data-table-pagination="off">
                  <thead>
                    <tr>
                      <th>Pattern</th>
                      <th>Occurrences</th>
                      <th>First seen</th>
                      <th>Latest seen</th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.error_patterns?.map((pattern) => (
                      <tr key={pattern.signature}>
                        <td>{pattern.sample}</td>
                        <td>{formatInt(pattern.count)}</td>
                        <td>{formatTime(pattern.first_seen)}</td>
                        <td>{formatTime(pattern.latest_seen)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                </div>
              </section>
            )}

            {has('resources', isEngineer) && report.resource_peaks && (
              <section className="report-section">
                <h2>Resource peaks</h2>
                <div className="report-metrics">
                  <Metric label="CPU peak" value={`${formatNum(report.resource_peaks.cpu_process_pct)}%`} />
                  <Metric label="Memory peak" value={`${formatNum(report.resource_peaks.mem_process_mb)} MB`} />
                  <Metric label="Net sent" value={`${formatNum(report.resource_peaks.net_sent_kbps)} KB/s`} />
                  <Metric label="Net recv" value={`${formatNum(report.resource_peaks.net_recv_kbps)} KB/s`} />
                </div>
              </section>
            )}

            {(has('provenance', isAudit) || has('test_setup', isEngineer)) && <LiveTableReportSummary tables={report.manifest.provenance?.live_tables} projectTables={report.manifest.provenance?.project_live_tables} projectId={report.manifest.provenance?.project_id} />}
            {has('evidence_tiers', isAudit) && (
              <section className="report-section">
                <h2>Audit evidence</h2>
                <div className="report-table-viewport">
                <table className="report-table" data-table-pagination="off">
                  <tbody>
                    <tr><th>Manifest schema</th><td>{report.manifest.schema_version}</td></tr>
                    <tr><th>Report schema</th><td>{report.schema_version || '—'}</td></tr>
                    <tr><th>Compatibility</th><td>{report.compatibility?.status || '—'}</td></tr>
                    <tr><th>Completeness</th><td>{formatNum(report.completeness?.score_pct)}% · {report.completeness?.status || '—'}</td></tr>
                    <tr><th>Created by</th><td>{formatActor(report.manifest.provenance?.created_by_display_name, report.manifest.provenance?.created_by_subject)}</td></tr>
                    <tr><th>Started by</th><td>{formatActor(report.manifest.provenance?.started_by_display_name, report.manifest.provenance?.started_by_subject)}</td></tr>
                    <tr><th>Stopped by</th><td>{formatActor(report.manifest.provenance?.stopped_by_display_name, report.manifest.provenance?.stopped_by_subject)}</td></tr>
                    <tr><th>Execution-plan approval</th><td>{executionPlanApprovalSummary}</td></tr>
                    <tr><th>Runtime overrides</th><td>{report.change_attribution?.runtime_overrides ? (report.change_attribution.runtime_override_fields || []).join(', ') || 'Yes' : 'No'}</td></tr>
                  </tbody>
                </table>
                </div>
                <h3>Artifact integrity</h3>
                {integrity && (
                  <div
                    className={`report-integrity-banner ${integrity.status === 'verified' ? 'pass' : integrity.status === 'verified_partial' ? 'caution' : 'fail'}`}
                    role="status"
                  >
                    <span className="report-integrity-label">
                      {integrity.status === 'verified'
                        ? '✓ Integrity verified'
                        : integrity.status === 'verified_partial'
                          ? '⚠ Integrity partially verified'
                          : `✗ Integrity ${integrity.status}`}
                    </span>
                    <span className="report-integrity-summary">{integrity.summary}</span>
                  </div>
                )}
                <div className="report-table-viewport">
                <table className="report-table" data-table-pagination="off">
                  <thead>
                    <tr><th>Artifact</th><th>Status</th><th>Records</th><th>Bytes</th><th>SHA-256</th></tr>
                  </thead>
                  <tbody>
                    {(report.artifact_inventory || report.manifest.artifacts || []).map((artifact) => {
                      const verdict = integrityByName.get(artifact.name)
                      return (
                        <tr key={artifact.name}>
                          <td>{artifact.name}</td>
                          <td>{verdict ? verdict.status : integrity ? 'unverifiable' : '—'}</td>
                          <td>{formatInt(artifact.count)}</td>
                          <td>{formatInt(artifact.size_bytes)}</td>
                          <td>{artifact.sha256 || 'not captured'}</td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
                </div>
              </section>
            )}

            {has('rca', isExecutive || isEngineer) && report.root_cause_view && (
              <section className="report-section" aria-label="Root-cause analysis (generated)">
                <h2>Root-cause analysis</h2>
                <ReportRootCauseView view={report.root_cause_view} limit={report.report_profiles?.find(entry => entry.id === profile)?.root_cause_hypothesis_limit} />
              </section>
            )}

            <section className="report-section">
              <h2>Findings</h2>
              <p className="report-hint no-print">
                Leave empty to use the findings auto-derived from the run. Add entries to curate the
                F-0n list shown in the report; ids are filled in automatically.
              </p>
              {findings.map((finding, index) => (
                <div key={index} className="report-finding-edit">
                  <div className="report-finding-edit-head">
                    <span className="report-finding-id">
                      {finding.id || `F-${String(index + 1).padStart(2, '0')}`}
                    </span>
                    <input
                      className="report-finding-title"
                      value={finding.title}
                      onChange={(event) => updateFinding(index, { title: event.target.value })}
                      placeholder="Finding title"
                      aria-label={`Finding ${index + 1} title`}
                    />
                    <select
                      className="report-select"
                      value={finding.severity}
                      onChange={(event) =>
                        updateFinding(index, { severity: event.target.value as ReportFinding['severity'] })
                      }
                      aria-label={`Finding ${index + 1} severity`}
                    >
                      <option value="major">Major</option>
                      <option value="minor">Minor</option>
                      <option value="info">Info</option>
                    </select>
                    <button
                      type="button"
                      className="btn btn-secondary no-print"
                      onClick={() => removeFinding(index)}
                    >
                      Remove
                    </button>
                  </div>
                  <div className="report-finding-edit-grid">
                    <label className="report-comment">
                      <span>Observed</span>
                      <textarea
                        rows={2}
                        value={finding.observed || ''}
                        onChange={(event) => updateFinding(index, { observed: event.target.value })}
                      />
                    </label>
                    <label className="report-comment">
                      <span>Evidence</span>
                      <textarea
                        rows={2}
                        value={finding.evidence || ''}
                        onChange={(event) => updateFinding(index, { evidence: event.target.value })}
                      />
                    </label>
                    <label className="report-comment">
                      <span>Root cause</span>
                      <textarea
                        rows={2}
                        value={finding.root_cause || ''}
                        onChange={(event) => updateFinding(index, { root_cause: event.target.value })}
                      />
                    </label>
                    <label className="report-comment">
                      <span>Impact</span>
                      <textarea
                        rows={2}
                        value={finding.impact || ''}
                        onChange={(event) => updateFinding(index, { impact: event.target.value })}
                      />
                    </label>
                  </div>
                </div>
              ))}
              <button type="button" className="btn btn-secondary no-print report-add-finding" onClick={addFinding}>
                Add finding
              </button>
            </section>

            <section className="report-section">
              <h2>Analyst commentary</h2>
              <p className="report-hint no-print">Edit the commentary below — it is saved with the report and appears in the downloaded HTML.</p>
              <div className="report-notes-source no-print">
                {testNotesError ? (
                  <p className="report-note-source-empty report-error" role="alert">{testNotesError}</p>
                ) : testNotes.length === 0 ? (
                  <p className="report-note-source-empty">No test notes are available for this run.</p>
                ) : (
                  <>
                    <div className="report-notes-source-list">
                      {testNotes.map((note) => (
                        <button
                          key={note.id}
                          type="button"
                          className={`report-note-source-item${note.id === selectedNoteId ? ' selected' : ''}`}
                          onClick={() => setSelectedNoteId(note.id)}
                        >
                          <strong>{firstNoteLine(note.body)}</strong>
                          <span>Updated {formatTime(note.updated_at)}</span>
                        </button>
                      ))}
                    </div>
                    <div className="report-note-source-preview">
                      {selectedNote && (
                        <>
                          <div className="report-note-source-markdown markdown-body">
                            <MarkdownRenderer source={selectedNote.body} blockKeyPrefix={`report-note-${selectedNote.id}`} />
                          </div>
                          <div className="report-note-source-actions">
                            <button type="button" className="btn btn-secondary" onClick={appendSelectedNoteToSummary}>
                              Append to {summaryLabel}
                            </button>
                            <select
                              className="report-select"
                              value={noteSectionId || sections[0]?.id || ''}
                              onChange={(event) => setNoteSectionId(event.target.value)}
                              aria-label="Commentary section"
                            >
                              {sections.map((section) => (
                                <option key={section.id} value={section.id}>{section.label}</option>
                              ))}
                            </select>
                            <button type="button" className="btn btn-secondary" onClick={appendSelectedNoteToSection} disabled={sections.length === 0}>
                              Append to section
                            </button>
                            <button type="button" className="btn btn-secondary" onClick={convertSelectedNoteToFinding}>
                              Convert to info finding
                            </button>
                          </div>
                        </>
                      )}
                    </div>
                  </>
                )}
              </div>
              {sections.map((section) => (
                <label key={section.id} className="report-comment">
                  <span>{section.label}</span>
                  <textarea
                    value={comments[section.id] || ''}
                    onChange={(event) =>
                      setComments((current) => ({ ...current, [section.id]: event.target.value }))
                    }
                    rows={3}
                  />
                </label>
              ))}
            </section>

            <footer className="report-footer">
              Generated by APEX Load.{updatedBy ? ` Commentary last edited by ${updatedBy}.` : ''}
            </footer>
          </fieldset>
          </article>
        )}
      </div>
    </div>
    </DialogLayer>
  )
}

function Metric({ label, value, tone }: { label: string; value: string; tone?: 'ok' | 'warn' | 'danger' }) {
  return (
    <div className={`report-metric${tone ? ` tone-${tone}` : ''}`}>
      <span className="report-metric-label">{label}</span>
      <span className="report-metric-value">{value}</span>
    </div>
  )
}

// ReleaseTrendSummaryView renders this run measured against the immediately prior
// run in the same release. With no baseline (first archived run, or no release
// association) it degrades to the explanatory note instead of an empty table.
function ReleaseTrendSummaryView({ trend }: { trend: RunArchiveReleaseTrendSummary }) {
  if (!trend.has_baseline || !trend.baseline || !trend.deltas || trend.current.transactions === 0 || trend.baseline.transactions === 0) {
    return <p className="report-hint">{trend.note || 'Comparable samples are unavailable; no regression assessment can be made.'}</p>
  }
  const { baseline, current, deltas } = trend
  const baselineLabel = baseline.run_name || baseline.run_id
  return (
    <>
      <p className="report-hint">
        {current.metric_population === 'transaction' ? 'Named transaction' : 'Legacy archive record'} trend: this run vs the prior run in release <strong>{trend.release_id}</strong> (baseline {baselineLabel}
        {baseline.completed_at ? `, completed ${formatTime(baseline.completed_at)}` : ''}; {trend.run_count} archived run
        {trend.run_count === 1 ? '' : 's'}).
      </p>
      <div className="report-table-viewport">
      <table className="report-table" data-table-pagination="off">
        <thead>
          <tr><th>Metric</th><th>Prior run</th><th>This run</th><th>Change</th></tr>
        </thead>
        <tbody>
          <tr><td>Error rate</td><td>{formatReportPercent(baseline.error_pct)}</td><td>{formatReportPercent(current.error_pct)}</td><td>{signedDelta(deltas.error_pct_delta)} pp</td></tr>
          <tr><td>Avg response</td><td>{formatNum(baseline.avg_response_ms)} ms</td><td>{formatNum(current.avg_response_ms)} ms</td><td>{signedDelta(deltas.avg_response_ms_delta)} ms ({signedDelta(deltas.avg_response_pct_delta)}%)</td></tr>
          <tr><td>Peak TPS</td><td>{formatNum(baseline.peak_tps)}</td><td>{formatNum(current.peak_tps)}</td><td>{signedDelta(deltas.peak_tps_delta)}</td></tr>
          <tr><td>Completeness</td><td>{formatNum(baseline.completeness_pct)}%</td><td>{formatNum(current.completeness_pct)}%</td><td>{signedDelta(deltas.completeness_delta)} pts</td></tr>
        </tbody>
      </table>
      </div>
      {trend.regressed ? (
        <p className="report-hint report-error">Regressions vs prior run: {(trend.regressions || []).join(', ')}</p>
      ) : (
        <p className="report-hint">No regressions detected versus the prior run.</p>
      )}
    </>
  )
}

function signedDelta(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return `${value >= 0 ? '+' : ''}${value.toFixed(1)}`
}

function formatNum(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return value.toFixed(1)
}

function formatInt(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return Math.round(value).toLocaleString()
}

function formatTime(value: string | undefined): string {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return formatDateTime(date, { seconds: true })
}

function formatActor(displayName?: string, subject?: string): string {
  const display = displayName?.trim()
  const id = subject?.trim()
  if (display && id) return `${display} (${id})`
  return display || id || '—'
}

function appendReportText(current: string, addition: string): string {
  const body = addition.trim()
  if (!body) return current
  return current.trim() ? `${current.trimEnd()}\n\n${body}` : body
}

function firstNoteLine(body: string): string {
  const line = body.split(/\r?\n/).find((entry) => entry.trim())?.trim() || 'Test note'
  const normalized = line.replace(/^#{1,6}\s+/, '')
  return normalized.length > 90 ? `${normalized.slice(0, 87)}...` : normalized
}

// buildSectionSet returns the membership set for the report profile matching the
// given id, mirroring the backend's stringSet aliasing for the section ids the
// composer gates on (notably `graphs`, derived from the *_overview KPI sections).
// Returns null when no matching profile carries declared sections so callers can
// fall back to the id-based booleans, preserving behavior for older payloads.
function buildSectionSet(
  profiles: RunArchiveReportProfile[] | undefined,
  profileId: string,
): Set<string> | null {
  const profile = profiles?.find((entry) => entry.id === profileId)
  const included = profile?.included_sections
  if (!included || included.length === 0) return null
  const set = new Set(included)
  // The performance-graphs block has no dedicated section id; the backend renders
  // it whenever an overview KPI section is declared, so alias it here too.
  if (set.has('executive_overview') || set.has('technical_overview')) {
    set.add('graphs')
  }
  return set
}
