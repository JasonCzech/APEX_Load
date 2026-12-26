import { useCallback, useEffect, useRef, useState } from 'react'

import { useApi } from '../../hooks/useApi'
import type { RcaAnalysisRequest, RcaAnalysisResponse } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'
import { normalizeRcaResponse } from './rcaModel'

// A pending analysis is polled from every 2 s, backing off to every 15 s.
const POLL_MS = 2000
const POLL_MAX_MS = 15000

const NONE_ENDED: RcaAnalysisResponse[] = []

const pending = (state?: string) => state === 'queued' || state === 'running'

export interface RootCauseAnalysisModel {
  response: RcaAnalysisResponse | null
  loading: boolean
  error: string
  requesting: boolean
  requestError: string
  // cancelError says why an analysis could not be cancelled; it means nothing
  // once that analysis has ended.
  cancelError: string
  // request queues an analysis and resolves to it, or null when the
  // controller refused it (requestError says why).
  request: (body?: RcaAnalysisRequest) => Promise<RcaAnalysisResponse | null>
  // cancel stops a queued or running analysis, then reads the shown one
  // again. It resolves to the analysis as it ended (cancelled, or as it had
  // already ended when the controller refused for that), or null when it
  // could not be cancelled (cancelError says why).
  cancelling: boolean
  cancel: (analysisId: string) => Promise<RcaAnalysisResponse | null>
  // ended are the run's analyses cancel saw end, oldest first; a summary
  // read before then still calls them pending.
  ended: RcaAnalysisResponse[]
  reload: () => void
}

// useRootCauseAnalysis loads a run's root-cause analysis: the one the route
// names, or else the latest completed one. A queued or running analysis is
// polled until it ends.
export function useRootCauseAnalysis(testId: string, analysisId: string | undefined, enabled: boolean): RootCauseAnalysisModel {
  const api = useApi()
  const [response, setResponse] = useState<RcaAnalysisResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [requesting, setRequesting] = useState(false)
  const [requestError, setRequestError] = useState('')
  const [cancelling, setCancelling] = useState(false)
  const [cancelError, setCancelError] = useState('')
  const [ended, setEnded] = useState<{ testId: string; list: RcaAnalysisResponse[] }>({ testId, list: [] })
  const [reloadKey, setReloadKey] = useState(0)
  const shownKey = useRef('')
  const shownTestID = useRef(testId)
  shownTestID.current = testId

  useEffect(() => {
    // A reload of the same analysis keeps it shown until the new copy
    // arrives; another run or analysis starts empty.
    const key = JSON.stringify([testId, analysisId || '', enabled])
    if (shownKey.current !== key) {
      shownKey.current = key
      setResponse(null)
      setRequestError('')
      setCancelError('')
    }
    setError('')
    if (!enabled || !testId) {
      setLoading(false)
      return
    }
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    let delay = POLL_MS
    const poll = (id: string) => {
      timer = setTimeout(() => void load(id, false), delay)
      delay = Math.min(POLL_MAX_MS, Math.round(delay * 1.5))
    }
    const load = async (id: string | undefined, first: boolean): Promise<void> => {
      if (first) setLoading(true)
      try {
        const next = normalizeRcaResponse(id
          ? await api.getRootCauseAnalysis(testId, id, { signal: controller.signal })
          : await api.getRootCauseAssessment(testId, { signal: controller.signal }))
        if (controller.signal.aborted) return
        setResponse(next)
        setError('')
        if (pending(next.state) && next.analysis_id) poll(next.analysis_id)
      } catch (err) {
        if (controller.signal.aborted) return
        setError(getErrorMessage(err, 'Unable to load the root-cause analysis'))
        // A failed poll keeps polling, so a brief outage does not leave the
        // analysis shown as pending for good.
        if (!first && id) poll(id)
      } finally {
        if (first && !controller.signal.aborted) setLoading(false)
      }
    }
    void load(analysisId, true)
    return () => {
      controller.abort()
      if (timer) clearTimeout(timer)
    }
  }, [api, analysisId, enabled, reloadKey, testId])

  const request = useCallback(async (body: RcaAnalysisRequest = {}) => {
    setRequesting(true)
    setRequestError('')
    try {
      return normalizeRcaResponse(await api.requestRootCauseAnalysis(testId, body))
    } catch (err) {
      if (shownTestID.current === testId) setRequestError(getErrorMessage(err, 'Unable to start a root-cause analysis'))
      return null
    } finally {
      setRequesting(false)
    }
  }, [api, testId])

  const reload = useCallback(() => setReloadKey(key => key + 1), [])

  const cancel = useCallback(async (id: string) => {
    const key = shownKey.current
    setCancelling(true)
    setRequestError('')
    setCancelError('')
    try {
      const next = normalizeRcaResponse(await api.cancelRootCauseAnalysis(testId, id).catch((err: unknown) => {
        if ((err as { status?: number } | null)?.status !== 409) throw err
        return api.getRootCauseAnalysis(testId, id)
      }))
      if (shownTestID.current === testId) setEnded(prev => ({ testId, list: [...(prev.testId === testId ? prev.list : []), next] }))
      // Shown at once, so a failed reload does not leave it pending.
      if (shownKey.current === key) setResponse(prev => (prev?.analysis_id === id ? next : prev))
      reload()
      return next
    } catch (err) {
      // The error belongs to the analysis it was asked for, not one the
      // route moved on to meanwhile.
      if (shownKey.current === key) setCancelError(getErrorMessage(err, 'Unable to cancel the root-cause analysis'))
      // The analysis is still polled; a reload that failed too would end that.
      return null
    } finally {
      setCancelling(false)
    }
  }, [api, reload, testId])

  return { response, loading, error, requesting, requestError, cancelError, request, cancelling, cancel, ended: ended.testId === testId ? ended.list : NONE_ENDED, reload }
}
