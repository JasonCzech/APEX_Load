import { useCallback, useEffect, useRef, useState } from 'react'

import { useTestApi } from '../hooks/api/useTestApi'
import { useResyncingWebSocket } from '../hooks/useResyncingWebSocket'
import { LiveMetrics, MetricsHistoryPoint, NetworkLatency, TelemetryHealth, TestStatus, WSMessage } from '../types'
import { isCompletedTestStatus } from '../utils/testStatusUtils'
import { recordClientTelemetryReceipt } from './clientTelemetryReceipt'
import { goalCalibrationProgressFromMessage } from './goalCalibrationModel'
import type { GoalCalibrationProgress } from '../types/goals'
import type { ProvisionalReading } from '../types/provisionalReading'
import { routeLatencySeriesValuesForTarget } from './latencySeries'
import { advanceLiveWindowRetention, emptyLiveWindowRetention, type LiveWindowRetention } from './liveWindowRetention'
import { provisionalReadingFromMessage } from './provisionalReadingModel'
import { mapExecutionHistory, mapExecutionMetricToHistoryPoint, mergeMetricsHistory } from './testExecutionMetricsModel'

// Upper bound on retained live points. The previous 300-point cap truncated
// visible history during long runs, but an UNBOUNDED array grows for the whole
// run and is exactly the shape of the two unbounded-growth leaks this codebase
// has already had to fix. 5000 points is ~83 minutes at one point per second.
export const EXECUTION_STREAM_HISTORY_LIMIT = 5000

function shouldStreamExecutionMetrics(status?: TestStatus): boolean {
  return status === 'SHAKEOUT' || status === 'RUNNING' || status === 'INITIALIZING' || status === 'PAUSED' || status === 'STOPPING'
}

function parseTimestamp(value?: string): number | undefined {
  if (!value) return undefined
  const timestamp = Date.parse(value)
  return Number.isNaN(timestamp) ? undefined : timestamp
}

function computeElapsedMs(start?: number, end?: number): number | undefined {
  if (start === undefined || end === undefined) return undefined
  return Math.max(0, end - start)
}

function buildClientTelemetry(telemetry: TelemetryHealth | undefined, receivedAt: Date): TelemetryHealth | undefined {
  if (!telemetry) return undefined

  const receivedAtMs = receivedAt.getTime()
  const publishedAtMs = parseTimestamp(telemetry.published_at)
  const collectedAtMs = parseTimestamp(telemetry.collected_at)

  return {
    ...telemetry,
    client_received_at: receivedAt.toISOString(),
    delivery_lag_ms: computeElapsedMs(publishedAtMs, receivedAtMs),
    end_to_end_age_ms: computeElapsedMs(collectedAtMs, receivedAtMs),
  }
}

function rounded(value: number | undefined, precision = 10) {
  return Math.round((value ?? 0) * precision) / precision
}

function applyLatencyTargets(point: MetricsHistoryPoint, latency?: NetworkLatency) {
  latency?.targets?.forEach((target) => {
    Object.entries(routeLatencySeriesValuesForTarget(target)).forEach(([key, value]) => {
      point[key] = rounded(value)
    })
  })
  return point
}

export function useExecutionMetricsStream(testId: string, status?: TestStatus) {
  const { getTest } = useTestApi()
  const [localMetricsHistory, setLocalMetricsHistory] = useState<MetricsHistoryPoint[]>([])
  const [latestMetrics, setLatestMetrics] = useState<LiveMetrics>()
  const [calibrationProgress, setCalibrationProgress] = useState<GoalCalibrationProgress>()
  // The last provisional reading of an ended load level, and how often the
  // stream opened or lost events, after which earlier readings are fetched.
  const [provisionalReading, setProvisionalReading] = useState<ProvisionalReading>()
  const [streamEpoch, setStreamEpoch] = useState(0)
  // Per-window exemplars and the first stable minute's phase averages, which
  // history points do not keep. Bounded; reset on run change.
  const [liveRetention, setLiveRetention] = useState<LiveWindowRetention>(emptyLiveWindowRetention)

  // Distinguish the first socket open (nothing has been missed yet) from a
  // reconnect (a window may have been missed while the socket was down, and
  // needs backfilling). Reset on test switch so run B's first open isn't treated
  // as a reconnect.
  const hasConnectedRef = useRef(false)
  // Guard a late-resolving backfill against a test switch or unmount.
  const activeTestIdRef = useRef(testId)
  activeTestIdRef.current = testId
  const lastSeenTimestampRef = useRef<string | undefined>(undefined)
  const mountedRef = useRef(true)
  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  // A completed run never opens the metrics stream, so the stream's own history
  // backfill (handleStreamOpen) never runs, and the normal test poll is
  // intentionally history-free — leaving the charts of a past run empty on a
  // fresh page load. Fetch a bounded history window once for a terminal run so
  // the recorded timeline renders. Guarded to fire once per test id.
  const completedBackfillTestIdRef = useRef<string | null>(null)
  useEffect(() => {
    if (!testId || !isCompletedTestStatus(status)) return
    if (completedBackfillTestIdRef.current === testId) return
    completedBackfillTestIdRef.current = testId
    let cancelled = false
    void getTest(testId, { includeHistory: true, limit: EXECUTION_STREAM_HISTORY_LIMIT })
      .then((test) => {
        if (cancelled || !mountedRef.current || activeTestIdRef.current !== testId) return
        const backfill = mapExecutionHistory(test?.history)
        if (backfill.length === 0) return
        setLocalMetricsHistory((prev) => mergeMetricsHistory(prev, backfill).slice(-EXECUTION_STREAM_HISTORY_LIMIT))
      })
      .catch(() => {
        // Best-effort backfill; other history sources still populate the charts.
      })
    return () => {
      cancelled = true
    }
  }, [getTest, status, testId])

  // Clear accumulated stream state when switching tests so run B never shows run
  // A's history/last-metrics snapshot (the parent reuses this hook instance
  // without a key, and the next run may not stream, so nothing else clears it).
  useEffect(() => {
    setLocalMetricsHistory([])
    setLatestMetrics(undefined)
    setCalibrationProgress(undefined)
    setProvisionalReading(undefined)
    setLiveRetention(emptyLiveWindowRetention())
    lastSeenTimestampRef.current = undefined
    hasConnectedRef.current = false
    // Reset the completed-run backfill guard too: this effect just wiped the
    // backfilled history, so revisiting a previously-backfilled completed run
    // (e.g. B -> A -> B) must be allowed to fetch it again — otherwise its charts
    // render empty until the component remounts.
    completedBackfillTestIdRef.current = null
  }, [testId])

  const handleTestWSMessage = useCallback((msg: WSMessage) => {
    const progress = goalCalibrationProgressFromMessage(msg)
    if (progress) {
      setCalibrationProgress(progress)
      return
    }
    const reading = provisionalReadingFromMessage(msg, activeTestIdRef.current)
    if (reading) {
      setProvisionalReading(reading)
      return
    }
    if (msg.type === 'latency_update' && msg.latency) {
      setLatestMetrics(prev => prev ? { ...prev, latency: msg.latency } : prev)
      setLocalMetricsHistory(prev => {
        if (prev.length === 0) return prev
        const next = [...prev]
        next[next.length - 1] = applyLatencyTargets({ ...next[next.length - 1] }, msg.latency)
        return next
      })
      return
    }

    if (msg.type !== 'metrics_update' || !msg.data || !msg.timestamp) {
      return
    }

    const receivedAt = new Date()
    const telemetry = buildClientTelemetry(msg.data.telemetry, receivedAt)
    if (telemetry) recordClientTelemetryReceipt(telemetry, activeTestIdRef.current)

    setLatestMetrics({
      ...msg.data,
      telemetry,
    })

    const point = mapExecutionMetricToHistoryPoint({ ...msg.data, timestamp: msg.timestamp })
    lastSeenTimestampRef.current = msg.timestamp
    const windowData = msg.data
    const windowTimestamp = msg.timestamp
    setLiveRetention(prev => advanceLiveWindowRetention(prev, windowData, windowTimestamp))

    setLocalMetricsHistory((prev) => [...prev, applyLatencyTargets(point, msg.data?.latency)].slice(-EXECUTION_STREAM_HISTORY_LIMIT))
  }, [])

  const backfillHistory = useCallback((since?: string) => {
    void getTest(testId, {
      includeHistory: true,
      limit: EXECUTION_STREAM_HISTORY_LIMIT,
      since,
    })
      .then((test) => {
        if (!mountedRef.current || activeTestIdRef.current !== testId) return
        const backfill = mapExecutionHistory(test?.history)
        if (backfill.length === 0) return
        setLocalMetricsHistory((prev) =>
          mergeMetricsHistory(prev, backfill).slice(-EXECUTION_STREAM_HISTORY_LIMIT),
        )
      })
      .catch(() => {
        // Best-effort backfill; the live stream resumes regardless.
      })
  }, [getTest, testId])

  // Pull a bounded history seed on first open, then only the missed window on
  // reconnect. The normal test poll intentionally stays history-free.
  const handleStreamOpen = useCallback(() => {
    if (!testId) return
    const isReconnect = hasConnectedRef.current
    hasConnectedRef.current = true
    setStreamEpoch(epoch => epoch + 1)
    backfillHistory(isReconnect ? lastSeenTimestampRef.current : undefined)
  }, [backfillHistory, testId])

  // A resync means live events were lost while the socket stayed open. Newer
  // events may already have moved the `since` cursor past the hole, so refetch
  // the bounded window without it; the merge drops points already held. Cost:
  // each resync refetches that whole window for every open metrics view (the
  // server keeps at most 3,600 points), and a hole older than the window
  // (about an hour at one point per second) is not refilled.
  const handleStreamResync = useCallback(() => {
    if (!testId) return
    setStreamEpoch(epoch => epoch + 1)
    backfillHistory()
  }, [backfillHistory, testId])

  useResyncingWebSocket({
    testId,
    enabled: shouldStreamExecutionMetrics(status),
    onMessage: handleTestWSMessage,
    onOpen: handleStreamOpen,
    onResync: handleStreamResync,
  })

  return { localMetricsHistory, latestMetrics, liveRetention, calibrationProgress, provisionalReading, streamEpoch }
}
