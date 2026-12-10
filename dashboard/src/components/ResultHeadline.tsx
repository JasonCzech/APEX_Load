import './ResultHeadline.css'
import { useEffect, useRef, useState } from 'react'
import { useApi } from '../hooks/useApi'
import type { RunArchiveReport } from '../types'
import { defaultReportPopulation, formatReportPercent, populationLabels, reportAcceptance, reportPopulationOverview } from './runReport/reportPresentation'
import { formatMs } from './runReport/runReportModel'
import { rcaSummaryLine, rcaTone, rcaValidityLabel } from './rca/rcaModel'
import './rca/RootCause.css'

// Limit concurrent archive headline fetches when several rows become visible together.
const MAX_CONCURRENT_HEADLINE_FETCHES = 4
let activeHeadlineFetches = 0
const headlineFetchQueue: Array<() => void> = []

async function withHeadlineFetchSlot<T>(task: () => Promise<T>): Promise<T> {
  if (activeHeadlineFetches >= MAX_CONCURRENT_HEADLINE_FETCHES) {
    await new Promise<void>(resolve => headlineFetchQueue.push(resolve))
  }
  activeHeadlineFetches += 1
  try {
    return await task()
  } finally {
    activeHeadlineFetches -= 1
    headlineFetchQueue.shift()?.()
  }
}

export default function ResultHeadline({ testId }: { testId: string }) {
  const api = useApi()
  const ref = useRef<HTMLDivElement>(null)
  const [report, setReport] = useState<RunArchiveReport | null>(null)
  const [failed, setFailed] = useState(false)
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    if (typeof IntersectionObserver === 'undefined') {
      setVisible(true)
      return
    }
    if (!ref.current) return
    const observer = new IntersectionObserver(entries => { if (entries.some(entry => entry.isIntersecting)) { setVisible(true); observer.disconnect() } })
    observer.observe(ref.current)
    return () => observer.disconnect()
  }, [])
  useEffect(() => {
    if (!visible) return
    let cancelled = false
    setReport(null)
    setFailed(false)
    void withHeadlineFetchSlot(async () => {
      if (cancelled) return
      try {
        const result = await api.getTestArchiveReport(testId, { includeReleaseTrend: false, timeoutMs: 30000 })
        if (!cancelled) setReport(result)
      } catch { if (!cancelled) setFailed(true) }
    })
    return () => { cancelled = true }
  }, [api, testId, visible])
  const population = defaultReportPopulation(report)
  const metrics = reportPopulationOverview(report, population)
  const serverSet = report?.kpi_default ? report.kpis?.[report.kpi_default] : undefined
  const serverKpi = (id: string) => serverSet?.kpis.find(kpi => kpi.id === id)?.value ?? undefined
  // Validity and the root cause sit beside acceptance; a project that does
  // not present root cause shows neither, and unknown validity says nothing.
  const rootCause = report?.root_cause_summary?.state === 'not_enabled' ? null : rcaSummaryLine(report?.root_cause_summary)
  const validity = report?.validity?.verdict && report.validity.verdict !== 'unknown' ? report.validity.verdict : undefined
  return <div ref={ref} className="result-headline">
    {report ? (
      <strong>{reportAcceptance(report).status}</strong>
    ) : failed ? (
      <strong>Assessment unavailable</strong>
    ) : (
      <strong role="status">Loading assessment…</strong>
    )}
    {validity && <span className={`rca-badge rca-badge-${rcaTone(validity)}`}>{rcaValidityLabel(validity)}</span>}
    {report && (serverSet
      // The server's KPI set the page opens on (EX5): script transactions when it tells them apart.
      ? <span>{serverSet.label} · {serverSet.count.toLocaleString()} samples · P95 {formatMs(serverKpi('p95'))} · error rate {formatReportPercent(serverKpi('errorRate'))}</span>
      : <span>{populationLabels[population]} · {(metrics?.transactions ?? 0).toLocaleString()} samples · P95 {formatMs(metrics?.p95_ms)} · error rate {formatReportPercent(metrics?.error_pct)}</span>)}
    {rootCause && <span className="result-headline-root-cause" data-tone={rootCause.tone}>Root cause: {rootCause.text}</span>}
  </div>
}
