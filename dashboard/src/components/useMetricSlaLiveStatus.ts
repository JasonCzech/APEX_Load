import { useEffect, useMemo, useRef, useState } from 'react'
import { fetchMetricSlaStatus } from '../hooks/api/useMetricSlaApi'
import type { MetricSLAProvisional, MetricSLAResult, ResolvedMetricSLA } from '../types/metricSla'
import { getErrorMessage } from '../utils/errorUtils'

export const METRIC_SLA_LIVE_POLL_MS = 15_000
/** First wait for a final verdict that is still being prepared (the controller's Retry-After). */
export const METRIC_SLA_PENDING_RETRY_MS = 5_000
export const METRIC_SLA_MAX_BACKOFF_MS = 120_000
/** How often a finished run is asked again for final results it answered without (or answered as still running). */
export const METRIC_SLA_EMPTY_FINAL_RETRIES = 5
/** How many failed refreshes in a row a finished run is given before giving up (no answer, or asked to wait). */
export const METRIC_SLA_TERMINAL_FAILURE_RETRIES = 10
/** How many tries a finished run is given when the server itself fails it (HTTP 500). */
export const METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES = 4
/** How long a finished run's "being prepared" answers are waited out before its final results are called unavailable. */
export const METRIC_SLA_PENDING_LIMIT_MS = 40 * 60_000
/** How many answers in a row without a frozen metric SLA set an active run is polled for at the normal rate. */
export const METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS = 8
/** How often an active run whose set has not frozen is asked once its normal-rate answers are used up. */
export const METRIC_SLA_UNFROZEN_SLOW_POLL_MS = 120_000
const PENDING_CODE = 'sla_status_pending'
const TERMINAL_STATUSES = new Set(['COMPLETE', 'FAILED', 'ABORTED'])

export interface MetricSlaLiveStatus {
  /** The run's metric SLA set: frozen once the run has started, a preview before. */
  slas: ResolvedMetricSLA[]
  frozen: boolean
  /** Provisional while the run is active, final once it has ended. */
  results: MetricSLAResult[]
  provisional?: MetricSLAProvisional
  /** The run has ended and its results are the archived, final ones. */
  final: boolean
  /** The run has ended and the server says its final verdict is still being prepared. */
  preparing: boolean
  /** The run has ended and no final results can be had for its metric SLAs. */
  unavailable: boolean
  /** The run has ended, whether or not its final results have arrived. */
  ended: boolean
  loaded: boolean
  /** Why the last refresh failed; empty after a refresh that worked. */
  error: string
}

type Phase = 'idle' | 'active' | 'terminal'
/** `answeredEnded`: the state is an answer for a run that has ended (by the page's status or the server's). */
type HookState = { testId?: string; answeredEnded?: boolean } & MetricSlaLiveStatus

const EMPTY: MetricSlaLiveStatus = { slas: [], frozen: false, results: [], final: false, preparing: false, unavailable: false, ended: false, loaded: false, error: '' }

function phaseOf(status: string | undefined): Phase {
  switch (status) {
    case 'COMPLETE':
    case 'FAILED':
    case 'ABORTED':
      return 'terminal'
    case 'INITIALIZING':
    case 'STARTING':
    case 'RUNNING':
    case 'PAUSED':
    case 'STOPPING':
      return 'active'
    default:
      return 'idle'
  }
}

/** The run has metric SLAs to show: a frozen set while it runs, or results once judged. */
export function hasMetricSlaStatus(status: Pick<MetricSlaLiveStatus, 'slas' | 'frozen' | 'results'> | undefined): boolean {
  return Boolean(status && ((status.frozen && status.slas.length > 0) || status.results.length > 0))
}

/** The SLAs that judge the run: its frozen set (or, once judged, its results' SLAs), less any default that did not apply. */
export function judgedMetricSlas(status: Pick<MetricSlaLiveStatus, 'slas' | 'frozen' | 'results' | 'final'>): ResolvedMetricSLA[] {
  if (!status.frozen && !status.final) return []
  const notApplicable = new Set(status.results.filter(result => result.status === 'not_applicable').map(result => result.sla.id))
  const set = status.slas.length > 0 ? status.slas : status.results.map(result => result.sla)
  return set.filter(sla => !notApplicable.has(sla.id))
}

function backoff(base: number, attempt: number): number {
  return Math.min(base * 2 ** Math.max(0, attempt - 1), METRIC_SLA_MAX_BACKOFF_MS)
}

/** A refusal that asking again cannot change: the run is gone or the viewer may not read it. */
function isPermanentFailure(error: unknown): boolean {
  const status = (error as { status?: number } | null)?.status
  return typeof status === 'number' && status >= 400 && status < 500 && status !== 408 && status !== 429
}

/**
 * The server itself failed the request: a finished run whose archive could not be finalized answers
 * this way for good. A 502, 504 or a 503 without the "being prepared" code comes from a proxy while
 * the controller restarts or fails over, so those are retried like a lost connection.
 */
function isServerError(error: unknown): boolean {
  return (error as { status?: number } | null)?.status === 500
}

function isPendingVerdict(error: unknown): boolean {
  const failure = error as { status?: number; code?: string } | null
  return failure?.status === 503 && failure.code === PENDING_CODE
}

/**
 * A run's metric SLA set and results from tests/{id}/sla-status. While the run
 * is in progress (its set is frozen and it has not ended) it asks every 15
 * seconds, not while the tab is hidden. Once the run ends it asks again until
 * the final results arrive, waiting out the "being prepared" answer for up to
 * 40 minutes, and gives up after a bounded number of empty or failed answers
 * (sooner when the server itself fails). An answer for a finished run that
 * still reads as running (a lagging replica) is not taken as final. A run that
 * has not started is read once per status change, and polled like a running
 * one once its set is frozen. An active run whose set has not frozen is asked
 * every 15 seconds a bounded number of times, then every 2 minutes until its
 * status changes. A refusal (4xx) stops the asking.
 */
export function useMetricSlaLiveStatus(testId: string | undefined, status: string | undefined): MetricSlaLiveStatus {
  const phase = phaseOf(status)
  // Before the run starts, each status change (queued, shakeout, review) may change the preview.
  // While it runs, each status change restarts the normal polling rate of a set that has not frozen.
  const fetchKey = phase === 'terminal' ? phase : `${phase}:${status ?? ''}`
  const [state, setState] = useState<HookState>(EMPTY)
  // Whether the run's last answer was a frozen, non-empty set: such a run is in progress whatever its
  // status is called, so a failed refresh is retried even before the page's status says it started.
  const liveSetRef = useRef<{ testId?: string; live: boolean }>({ live: false })
  // Whether the server has said the run ended, though the page's status may still call it active.
  // `final`: its final results have been shown, which no later answer that reads as running replaces.
  const serverEndedRef = useRef<{ testId?: string; ended: boolean; final?: boolean }>({ ended: false })

  useEffect(() => {
    if (!testId || !status) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let controller: AbortController | undefined
    let waitingForVisible = false
    let failures = 0
    let pendingAnswers = 0
    let pendingWaitedMs = 0
    let emptyFinalAnswers = 0
    let unfrozenAnswers = 0
    const knownEnded = () => phase === 'terminal' || (serverEndedRef.current.testId === testId && serverEndedRef.current.ended)

    const schedule = (delay: number) => {
      if (stopped) return
      timer = setTimeout(() => { timer = undefined; void load() }, delay)
    }
    const keep = (patch: Partial<HookState>) => {
      setState(current => ({ ...(current.testId === testId ? current : EMPTY), testId, ...patch }))
    }
    const load = async () => {
      if (stopped) return
      if (typeof document !== 'undefined' && document.hidden) {
        waitingForVisible = true
        return
      }
      controller = new AbortController()
      const { signal } = controller
      try {
        const body = await fetchMetricSlaStatus(testId, signal)
        if (stopped || signal.aborted) return
        failures = 0
        pendingAnswers = 0
        const slas = body.metric_slas ?? []
        const results = body.metric_sla_results ?? []
        const frozen = Boolean(body.metric_slas_frozen)
        // The page's status can lag the server's: an answer for a run that has ended (or one with
        // results and no provisional extent, which only a finished run gives) is final, not "so far".
        // The archive keeps a status as it was stored; the server compares statuses without regard to case.
        const bodyStatus = (body.status ?? '').trim().toUpperCase()
        const stillRunning = Boolean(body.metric_sla_provisional) || (bodyStatus !== '' && !TERMINAL_STATUSES.has(bodyStatus))
        const serverEnded = TERMINAL_STATUSES.has(bodyStatus)
          || (frozen && results.length > 0 && !stillRunning)
        const ended = knownEnded()
        if (ended || serverEnded) {
          liveSetRef.current = { testId, live: false }
          const sameRun = serverEndedRef.current.testId === testId
          const shownFinal = sameRun && Boolean(serverEndedRef.current.final)
          // Only the server's own word is remembered: a page status that reads terminal can still be withdrawn.
          serverEndedRef.current = { testId, ended: serverEnded || (sameRun && Boolean(serverEndedRef.current.ended)), final: shownFinal }
          // A run known to have ended that is answered as still running (a replica that lags): its
          // results are provisional, never the final verdict. Ask again, a bounded number of times.
          if (ended && stillRunning) {
            if (shownFinal) return
            emptyFinalAnswers += 1
            const givenUp = emptyFinalAnswers > METRIC_SLA_EMPTY_FINAL_RETRIES
            // Its SLA set names what will be judged; its provisional rows are not kept as the run's results.
            keep({ ...(frozen && slas.length > 0 ? { slas, frozen } : {}), provisional: undefined, final: false, preparing: false, unavailable: givenUp, ended: true, answeredEnded: true, loaded: true, error: '' })
            if (!givenUp) schedule(backoff(METRIC_SLA_PENDING_RETRY_MS, emptyFinalAnswers))
            return
          }
          // A finished run answered with its SLA set but no results: the archive was not ready to say, or never will be.
          if (frozen && slas.length > 0 && results.length === 0) {
            // Final results already shown are not withdrawn by a replica that cannot read the archive.
            if (shownFinal) return
            emptyFinalAnswers += 1
            const givenUp = emptyFinalAnswers > METRIC_SLA_EMPTY_FINAL_RETRIES
            keep({ slas, frozen, provisional: undefined, final: false, preparing: !givenUp, unavailable: givenUp, ended: true, answeredEnded: true, loaded: true, error: '' })
            if (!givenUp) schedule(backoff(METRIC_SLA_PENDING_RETRY_MS, emptyFinalAnswers))
            return
          }
          serverEndedRef.current = { testId, ended: true, final: true }
          setState({ testId, slas, frozen, results, provisional: undefined, final: true, preparing: false, unavailable: false, ended: true, answeredEnded: true, loaded: true, error: '' })
          return
        }
        // A frozen set means the run is in progress whatever its status is called; an empty one never gains an SLA to watch.
        const live = frozen && slas.length > 0
        liveSetRef.current = { testId, live }
        unfrozenAnswers = frozen ? 0 : unfrozenAnswers + 1
        setState({ testId, slas, frozen, results, provisional: body.metric_sla_provisional ?? undefined, final: false, preparing: false, unavailable: false, ended: false, loaded: true, error: '' })
        if (live) schedule(METRIC_SLA_LIVE_POLL_MS)
        else if (phase === 'active' && !frozen) {
          // A set that has not frozen yet may still freeze: ask less often, but never stop while the run is active.
          schedule(unfrozenAnswers < METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS ? METRIC_SLA_LIVE_POLL_MS : METRIC_SLA_UNFROZEN_SLOW_POLL_MS)
        }
      } catch (error) {
        if (stopped || signal.aborted) return
        // Final results already shown stay shown: a later failed refresh says nothing new about them.
        if (serverEndedRef.current.testId === testId && serverEndedRef.current.final) return
        const ended = knownEnded()
        if (ended && isPendingVerdict(error)) {
          // The server answered: only the verdict is not ready, so earlier failures no longer count.
          failures = 0
          pendingAnswers += 1
          if (pendingWaitedMs >= METRIC_SLA_PENDING_LIMIT_MS) {
            keep({ final: false, preparing: false, unavailable: true, answeredEnded: true, error: '' })
            return
          }
          const delay = backoff(METRIC_SLA_PENDING_RETRY_MS, pendingAnswers)
          pendingWaitedMs += delay
          keep({ final: false, preparing: true, unavailable: false, answeredEnded: true, error: '' })
          schedule(delay)
          return
        }
        failures += 1
        const message = getErrorMessage(error, 'Metric SLA status could not be loaded.')
        const terminalGivenUp = ended && (isServerError(error)
          ? failures >= METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES
          : failures > METRIC_SLA_TERMINAL_FAILURE_RETRIES)
        const givenUp = isPermanentFailure(error) || terminalGivenUp
        // Once the run is known to have ended, giving up means its final results are not available.
        keep({ preparing: false, error: message, ...(ended ? { answeredEnded: true } : {}), ...(givenUp && ended ? { final: false, unavailable: true } : {}) })
        const polling = ended || phase !== 'idle' || (liveSetRef.current.testId === testId && liveSetRef.current.live)
        if (polling && !givenUp) schedule(backoff(METRIC_SLA_LIVE_POLL_MS, failures))
      }
    }
    const onVisible = () => {
      if (stopped || document.hidden || !waitingForVisible) return
      waitingForVisible = false
      void load()
    }
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisible)
    void load()
    return () => {
      stopped = true
      if (timer !== undefined) clearTimeout(timer)
      controller?.abort()
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisible)
    }
    // `status` only matters through the phase and, before the run starts, the fetch key.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [testId, fetchKey])

  // One object per answer and phase, so callers can memoise on it.
  return useMemo(() => {
    if (!testId || state.testId !== testId) return EMPTY
    const { testId: _owner, answeredEnded, ...current } = state
    void _owner
    if (phase !== 'terminal' && !answeredEnded) {
      return { ...current, ended: false, final: false, preparing: false, unavailable: false }
    }
    // The run has ended but nothing has answered since: keep the last rows, but never call them
    // final early, and do not carry a failure from while it ran over to the final results.
    if (!answeredEnded) return { ...current, ended: true, provisional: undefined, final: false, preparing: false, unavailable: false, error: '' }
    return { ...current, ended: true, provisional: undefined }
  }, [phase, state, testId])
}
