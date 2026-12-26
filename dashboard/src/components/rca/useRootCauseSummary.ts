import { useEffect, useMemo, useRef, useState } from 'react'

import { useApi } from '../../hooks/useApi'
import type { RcaAnalysisResponse, ReportAcceptedCause, ReportRootCauseSummary } from '../../types/rca'
import { rcaChangeCount, rcaHypothesesInOrder, rcaSignatureLabel, rcaUnexplainedTargetCount } from './rcaModel'

// A queued or running analysis is polled from every 3 s, backing off to
// every 15 s.
const POLL_MS = 3000
const POLL_MAX_MS = 15000

const pendingState = (state?: string) => state === 'queued' || state === 'running'

// attention is what of a response's hypotheses the project accepts: whether the
// top one is, and then the one the server says leads those that are not.
function attention(response: RcaAnalysisResponse, topID?: string): Pick<ReportRootCauseSummary, 'attention_hypothesis'> & { accepted?: ReportAcceptedCause } {
  const told = response.view?.hypotheses || []
  const accepted = told.find(h => h.id === topID)?.accepted
  return { accepted, attention_hypothesis: told.find(h => h.id === response.view?.attention_hypothesis_id) }
}

// rcaSummaryWithResponse is a report's root-cause summary updated with a
// newer response for the analysis it named as its newest: a completed one
// becomes the verdict, a failed or cancelled one the newest state beside the
// verdict it already had.
export function rcaSummaryWithResponse(summary: ReportRootCauseSummary, response: RcaAnalysisResponse): ReportRootCauseSummary {
  if (response.state === 'completed' && response.assessment) {
    const a = response.assessment
    const [top] = rcaHypothesesInOrder(response)
    const { accepted, attention_hypothesis } = attention(response, top?.id)
    return {
      ...summary,
      state: 'completed',
      analysis_id: response.analysis_id,
      revision: response.revision,
      origin: response.origin,
      outcome: a.outcome,
      validity: a.validity.verdict,
      headline: response.view?.summary,
      top_hypothesis: top ? { id: top.id, rank: top.rank, title: rcaSignatureLabel(top.signature), confidence: top.confidence, ...(accepted ? { accepted } : {}) } : undefined,
      attention_hypothesis,
      hypothesis_count: a.hypotheses.length,
      anomaly_count: rcaChangeCount(a),
      unexplained_target_count: rcaUnexplainedTargetCount(a) || undefined,
      completed_at: response.completed_at,
      archive_changed: response.archive_changed,
      latest: undefined,
    }
  }
  const latest = summary.latest && summary.latest.analysis_id === response.analysis_id ? { ...summary.latest, state: response.state } : summary.latest
  return { ...summary, state: response.state, latest }
}

// rcaSummaryWithLatest is a report's root-cause summary updated with the
// Root cause panel's analysis when that one is newer, as after an editor
// re-analyzes in Diagnostics: a queued or running one becomes the newest
// state (and is then polled), a completed one the verdict, a failed or
// cancelled one the newest state. An older analysis the panel was pinned to
// by a link changes nothing.
export function rcaSummaryWithLatest(summary: ReportRootCauseSummary | undefined, response: RcaAnalysisResponse | null | undefined): ReportRootCauseSummary | undefined {
  if (!summary || summary.state === 'not_enabled' || !response?.analysis_id || !response.revision) return summary
  if (response.analysis_id === summary.analysis_id) {
    // Its cause may have been accepted, or raised again, in the panel.
    const top = summary.top_hypothesis
    if (!top || !response.view) return summary
    const now = attention(response, top.id)
    return now.accepted?.text === top.accepted?.text ? summary : { ...summary, top_hypothesis: { ...top, accepted: now.accepted }, attention_hypothesis: now.attention_hypothesis }
  }
  const newest = summary.latest?.revision ?? summary.revision ?? 0
  if (response.revision < newest) return summary
  if (response.state === 'completed' && response.assessment) return rcaSummaryWithResponse(summary, response)
  if (response.state === 'none' || response.state === 'completed') return summary
  return { ...summary, state: response.state, latest: { analysis_id: response.analysis_id, revision: response.revision, state: response.state, origin: response.origin, created_at: response.created_at || '' } }
}

// useRootCauseSummary keeps a report's root-cause summary current while the
// run's newest analysis is queued or running: it polls that analysis until
// it ends, then returns the summary updated with it and calls onSettled, so
// the page can reload what depends on the newest analysis. A summary read before
// the analysis ended goes on calling it pending, whatever else in it changes, so
// what the polls said of an analysis is kept and it is never polled again.
export function useRootCauseSummary(testId: string, summary: ReportRootCauseSummary | undefined, onSettled?: () => void): ReportRootCauseSummary | undefined {
  const api = useApi()
  const [polled, setPolled] = useState<{ testId: string; id: string; response: RcaAnalysisResponse } | null>(null)
  const settled = useRef(onSettled)
  settled.current = onSettled
  const latestID = summary && pendingState(summary.state) ? summary.latest?.analysis_id : undefined
  const known = polled && polled.testId === testId && polled.id === latestID ? polled.response : undefined
  const pendingID = known && !pendingState(known.state) ? undefined : latestID

  useEffect(() => {
    if (!pendingID) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    let delay = POLL_MS
    const poll = () => {
      timer = setTimeout(() => void load(), delay)
      delay = Math.min(POLL_MAX_MS, Math.round(delay * 1.5))
    }
    const load = async () => {
      try {
        const next = await api.getRootCauseAnalysis(testId, pendingID, { signal: controller.signal })
        if (controller.signal.aborted) return
        setPolled({ testId, id: pendingID, response: next })
        if (pendingState(next.state)) poll()
        else settled.current?.()
      } catch {
        // A failed poll keeps polling, so a brief outage does not leave the
        // analysis shown as pending for good.
        if (!controller.signal.aborted) poll()
      }
    }
    poll()
    return () => {
      controller.abort()
      if (timer) clearTimeout(timer)
    }
  }, [api, pendingID, testId])

  return useMemo(() => (summary && known ? rcaSummaryWithResponse(summary, known) : summary), [known, summary])
}
