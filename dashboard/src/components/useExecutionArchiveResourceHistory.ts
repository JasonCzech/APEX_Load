import { useEffect, useMemo, useState } from 'react'

import { useTestApi } from '../hooks/api/useTestApi'
import { MetricsHistoryPoint, ResourceSample, TestSummary } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { ARCHIVE_CHART_MAX_SAMPLES } from './archiveHistorySampling'
import { mapArchiveResourceSamples } from './testExecutionArchiveChartModel'

function isTerminalStatus(status?: string): boolean {
  return status === 'COMPLETE' || status === 'FAILED' || status === 'ABORTED'
}

interface ArchiveResourceState {
  testID: string
  samples: ResourceSample[]
  error: string
  loading: boolean
}

export function useExecutionArchiveResourceHistory(test: TestSummary | null): {
  archiveResourceHistory: MetricsHistoryPoint[]
  archiveResourceError: string
  archiveResourcesLoading: boolean
} {
  const { getTestArchiveResources } = useTestApi()
  const [resourceState, setResourceState] = useState<ArchiveResourceState>({
    testID: '',
    samples: [],
    error: '',
    loading: false,
  })

  const testID = test?.id || ''
  const testStatus = test?.status
  const archiveCompletedAt = test?.archive?.completed_at || ''
  const resourceSampleCount = test?.archive?.resource_sample_count || 0
  const shouldLoadResources = Boolean(testID && test?.archive && isTerminalStatus(testStatus) && resourceSampleCount > 0)

  useEffect(() => {
    if (!shouldLoadResources) {
      setResourceState({ testID: '', samples: [], error: '', loading: false })
      return
    }

    let cancelled = false

    const loadArchiveResources = async () => {
      setResourceState(current => ({
        testID,
        samples: current.testID === testID ? current.samples : [],
        error: '',
        loading: true,
      }))
      try {
        const response = await getTestArchiveResources(testID, { sample_limit: ARCHIVE_CHART_MAX_SAMPLES })
        const loaded = response.resources || []

        if (!cancelled) {
          setResourceState({ testID, samples: loaded, error: '', loading: false })
        }
      } catch (error: unknown) {
        if (!cancelled) {
          setResourceState({
            testID,
            samples: [],
            error: getErrorMessage(error, 'Unable to load archive resource samples'),
            loading: false,
          })
        }
      }
    }

    loadArchiveResources()

    return () => {
      cancelled = true
    }
  }, [archiveCompletedAt, getTestArchiveResources, resourceSampleCount, shouldLoadResources, testID])

  const stateMatchesTest = shouldLoadResources && resourceState.testID === testID
  const archiveResourceHistory = useMemo(
    () => mapArchiveResourceSamples(stateMatchesTest ? resourceState.samples : []),
    [stateMatchesTest, resourceState.samples],
  )

  return {
    archiveResourceHistory,
    archiveResourceError: stateMatchesTest ? resourceState.error : '',
    archiveResourcesLoading: shouldLoadResources && (!stateMatchesTest || resourceState.loading),
  }
}
