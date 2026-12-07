import { useEffect, useMemo, useState } from 'react'

import { useTestApi } from '../hooks/api/useTestApi'
import { IntervalSummaryRecord, MetricsHistoryPoint, TestSummary } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { ARCHIVE_CHART_MAX_SAMPLES } from './archiveHistorySampling'
import { routeLatencyTargetNamesByKey } from './latencySeries'
import { mapArchiveSummarySamples } from './testExecutionMetricsModel'

function isTerminalStatus(status?: string): boolean {
  return status === 'COMPLETE' || status === 'FAILED' || status === 'ABORTED'
}

interface ArchiveSummaryState {
  testID: string
  summaries: IntervalSummaryRecord[]
  /** The server returned a downsampled selection of the intervals. */
  sampled: boolean
  error: string
  loading: boolean
}

export function useExecutionArchiveSummaryHistory(test: TestSummary | null): {
  archiveSummaryHistory: MetricsHistoryPoint[]
  /** Route latency series key → probed target name, for the series whose key is not the name. */
  archiveRouteLatencyTargetNames: ReadonlyMap<string, string>
  /** The history is a downsampled selection of the run's intervals: its spacing says nothing about lost intervals. */
  archiveSummarySampled: boolean
  archiveSummaryError: string
  archiveSummariesLoading: boolean
} {
  const { getTestArchiveSummaries } = useTestApi()
  const [summaryState, setSummaryState] = useState<ArchiveSummaryState>({
    testID: '',
    summaries: [],
    sampled: false,
    error: '',
    loading: false,
  })

  const testID = test?.id || ''
  const testStatus = test?.status
  const archiveCompletedAt = test?.archive?.completed_at || ''
  const intervalSummaryCount = test?.archive?.interval_summary_count || 0
  const shouldLoadSummaries = Boolean(testID && test?.archive && isTerminalStatus(testStatus) && intervalSummaryCount > 0)

  useEffect(() => {
    if (!shouldLoadSummaries) {
      setSummaryState({ testID: '', summaries: [], sampled: false, error: '', loading: false })
      return
    }

    let cancelled = false

    const loadArchiveSummaries = async () => {
      setSummaryState(current => ({
        testID,
        summaries: current.testID === testID ? current.summaries : [],
        sampled: current.testID === testID ? current.sampled : false,
        error: '',
        loading: true,
      }))
      try {
        const response = await getTestArchiveSummaries(testID, { sample_limit: ARCHIVE_CHART_MAX_SAMPLES })
        const loaded = response.summaries || []

        if (!cancelled) {
          // An older server that does not say treats a full page as sampled.
          const sampled = typeof response.sampled === 'boolean' ? response.sampled : (response.total ?? loaded.length) > loaded.length
          setSummaryState({ testID, summaries: loaded, sampled, error: '', loading: false })
        }
      } catch (error: unknown) {
        if (!cancelled) {
          setSummaryState({
            testID,
            summaries: [],
            sampled: false,
            error: getErrorMessage(error, 'Unable to load archive interval summaries'),
            loading: false,
          })
        }
      }
    }

    loadArchiveSummaries()

    return () => {
      cancelled = true
    }
  }, [archiveCompletedAt, getTestArchiveSummaries, intervalSummaryCount, shouldLoadSummaries, testID])

  const stateMatchesTest = shouldLoadSummaries && summaryState.testID === testID
  const archiveSummaryHistory = useMemo(
    () => mapArchiveSummarySamples(stateMatchesTest ? summaryState.summaries : []),
    [stateMatchesTest, summaryState.summaries],
  )

  const archiveRouteLatencyTargetNames = useMemo(
    () => routeLatencyTargetNamesByKey((stateMatchesTest ? summaryState.summaries : []).map(summary => summary.latency?.targets)),
    [stateMatchesTest, summaryState.summaries],
  )

  return {
    archiveSummaryHistory,
    archiveRouteLatencyTargetNames,
    archiveSummarySampled: stateMatchesTest && summaryState.sampled,
    archiveSummaryError: stateMatchesTest ? summaryState.error : '',
    archiveSummariesLoading: shouldLoadSummaries && (!stateMatchesTest || summaryState.loading),
  }
}
