import { useEffect, useRef, useState } from 'react'

import { fetchProvisionalReadings } from '../hooks/api/useProvisionalReadingApi'
import type { ProvisionalReading } from '../types/provisionalReading'
import { isCompletedTestStatus, isPendingTestStatus } from '../utils/testStatusUtils'
import { parseProvisionalReading, withProvisionalReading } from './provisionalReadingModel'

/** First wait before asking an ended run again whether its own analysis is complete, or after a failure. */
export const PROVISIONAL_RETRY_MS = 15_000
export const PROVISIONAL_MAX_RETRY_MS = 60_000
/** A controller keeps an ended run's readings this long. */
export const PROVISIONAL_KEPT_MS = 30 * 60_000
/** Focus and visibility events this close to the last request ask nothing. */
const REFOCUS_MS = 5_000

export interface ProvisionalReadings {
  /** Newest first; empty when there is nothing to show. */
  readings: ProvisionalReading[]
  ended: boolean
  /** Readings were shown here, and the analysis of the run's archive has since replaced them. */
  replaced: boolean
  /** Why there is none to show: the controller has read no level yet, or another one drives the run. */
  waiting?: 'none_yet' | 'not_held_here'
}

type Held = { run: string; readings: ProvisionalReading[]; replaced: boolean; waiting?: ProvisionalReadings['waiting'] }
const NOTHING: Held = { run: '', readings: [], replaced: false }

function isRefusal(error: unknown): boolean {
  const status = (error as { status?: number } | null)?.status
  return typeof status === 'number' && status >= 400 && status < 500 && status !== 408 && status !== 429
}

/**
 * A run's provisional readings: those its controller holds, and each new one as
 * the metrics stream delivers it (`streamed`). They are read again when the
 * stream opens or loses events (`streamEpoch`), when the page gets focus, and,
 * once the run has ended, until the analysis of its archive replaces them or
 * the controller lets them go. A controller that did not drive the run cannot
 * say whether they are gone, so it is asked again for as long as they are kept.
 * `heard` is the last message or answer about the run, a new object each time.
 */
export function useProvisionalReadings({ testId, status, startedAt, endedAt, streamed, streamEpoch = 0, heard }: {
  testId?: string
  status?: string
  startedAt?: string
  endedAt?: string
  streamed?: ProvisionalReading
  streamEpoch?: number
  heard?: object
}): ProvisionalReadings {
  const ended = isCompletedTestStatus(status)
  // One execution of the run: starting it again starts with nothing.
  const run = testId && status && !isPendingTestStatus(status) ? `${testId}\n${startedAt ?? ''}` : ''
  const [held, setHeld] = useState<Held>(NOTHING)
  const streamedRef = useRef(streamed)
  streamedRef.current = streamed
  // When this page last heard of the run under way and first saw it ended: a stream that
  // reconnects reads again, and does not start the time over. The run ended between the
  // two, whatever the controller's clock says beside this one. Rendering again is no
  // news: a page that wakes renders with the status from before it slept.
  const seen = useRef<{ run: string; running: number; ended: number; heard?: object; streamed?: object }>({ run: '', running: -Infinity, ended: Infinity })
  if (seen.current.run !== run) seen.current = { run, running: -Infinity, ended: Infinity }
  if (!ended) {
    const last = seen.current
    if (last.running === -Infinity || last.heard !== heard || last.streamed !== streamed) seen.current = { ...last, running: Date.now(), heard, streamed }
  } else seen.current.ended = Math.min(seen.current.ended, Date.now())
  const reportedEnd = useRef(NaN)
  reportedEnd.current = Date.parse(endedAt ?? '')
  const shownRef = useRef(false)
  shownRef.current = held.run === run && held.readings.length > 0

  useEffect(() => {
    if (!run || !testId) return
    // The stream keeps its last reading, which may be of an earlier execution.
    if (!streamed || streamed.test_id !== testId || (startedAt && Date.parse(streamed.level.start) < Date.parse(startedAt))) return
    setHeld(before => {
      const same = before.run === run
      if (same && before.replaced) return before
      return { run, replaced: false, readings: withProvisionalReading(same ? before.readings : [], streamed) }
    })
  }, [run, startedAt, streamed, testId])

  useEffect(() => {
    if (!run || !testId) return
    let settled = false
    let tries = 0
    let askedAt = 0
    let hadSome = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let controller: AbortController | undefined

    const again = () => {
      const delay = Math.min(PROVISIONAL_RETRY_MS * 2 ** tries++, PROVISIONAL_MAX_RETRY_MS)
      // A hidden page asks when it is shown again.
      timer = setTimeout(() => { if (document.visibilityState !== 'hidden') void load() }, delay)
    }
    const load = async () => {
      clearTimeout(timer)
      controller?.abort()
      controller = new AbortController()
      const { signal } = controller
      const streamedBefore = streamedRef.current
      askedAt = Date.now()
      try {
        const answer = await fetchProvisionalReadings(testId, signal)
        if (signal.aborted) return
        const elsewhere = answer.reason === 'not_held_here'
        // Nobody can still have an ended run's readings after that.
        const end = Math.max(seen.current.running, Math.min(seen.current.ended, Number.isFinite(reportedEnd.current) ? reportedEnd.current : Infinity))
        const expired = ended && Date.now() - end >= PROVISIONAL_KEPT_MS
        const gone = answer.reason === 'disabled' || answer.reason === 'replaced' || (elsewhere && expired)
        const readings = gone ? [] : (answer.readings ?? []).flatMap(value => parseProvisionalReading(value, testId) ?? [])
        const none = ended && !elsewhere && !gone && readings.length === 0
        // The controller let them go, unless it took the run over after they were read.
        const letGo = none && (hadSome || expired)
        hadSome ||= readings.length > 0
        settled = ended && (gone || letGo || ((none || elsewhere) && !shownRef.current))
        setHeld(before => {
          const shown = before.run === run ? before : { ...NOTHING, run }
          // Another controller drives the run: only the stream brings its readings.
          if (elsewhere && !expired) return { ...shown, waiting: 'not_held_here' }
          if (letGo) return { ...NOTHING, run }
          if (gone) return { run, readings: [], replaced: answer.reason === 'replaced' && (shown.replaced || shown.readings.length > 0) }
          // One that arrived while this was being answered may not be in the answer.
          const arrived = streamedRef.current
          const held = arrived && arrived !== streamedBefore && arrived.test_id === testId ? withProvisionalReading(readings, arrived) : readings
          // A controller that restarted or took the run over has lost what was
          // read before. It is still true of the run, so the page keeps it.
          return { run, replaced: false, waiting: answer.reason === 'none_yet' ? 'none_yet' : undefined, readings: [...shown.readings].reverse().reduce(withProvisionalReading, held) }
        })
        if (!ended) tries = 0
        else if (!settled) again()
      } catch (error) {
        if (signal.aborted) return
        if (!isRefusal(error)) {
          again()
          return
        }
        settled = true
        setHeld({ ...NOTHING, run })
      }
    }
    const refocus = () => {
      if (!settled && document.visibilityState !== 'hidden' && Date.now() - askedAt >= REFOCUS_MS) void load()
    }

    void load()
    window.addEventListener('focus', refocus)
    document.addEventListener('visibilitychange', refocus)
    return () => {
      controller?.abort()
      clearTimeout(timer)
      window.removeEventListener('focus', refocus)
      document.removeEventListener('visibilitychange', refocus)
    }
  }, [ended, run, streamEpoch, testId])

  const waiting = held.readings.length === 0 && !ended ? held.waiting : undefined
  return held.run === run && run ? { readings: held.readings, ended, replaced: held.replaced, ...(waiting && { waiting }) } : { readings: [], ended, replaced: false }
}
