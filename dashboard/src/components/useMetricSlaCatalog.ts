import { useCallback, useEffect, useState } from 'react'
import { fetchProjectMetricSlas, fetchScenarioMetricSlas, type ProjectMetricSlas, type ScenarioMetricSlas } from '../hooks/api/useMetricSlaApi'
import { getErrorMessage } from '../utils/errorUtils'

export interface MetricSlaQueryState<T> {
  data: T | undefined
  loading: boolean
  error: string
  retry: () => void
}

/**
 * One abortable GET keyed by an id: a response for an earlier id (a project or
 * scenario switch mid-flight) is discarded, and a failure is an error state,
 * never an empty result.
 */
function useKeyedQuery<T>(key: string | undefined, load: (key: string, signal: AbortSignal) => Promise<T>, failure: string): MetricSlaQueryState<T> {
  const [state, setState] = useState<{ key?: string; data?: T; error: string }>({ error: '' })
  const [nonce, setNonce] = useState(0)
  const retry = useCallback(() => setNonce(value => value + 1), [])
  useEffect(() => {
    if (!key) {
      setState({ error: '' })
      return
    }
    const controller = new AbortController()
    setState({ key, error: '' })
    void load(key, controller.signal)
      .then(data => { if (!controller.signal.aborted) setState({ key, data, error: '' }) })
      .catch(error => { if (!controller.signal.aborted) setState({ key, error: getErrorMessage(error, failure) }) })
    return () => controller.abort()
    // `load` and `failure` are module constants at every call site.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, nonce])
  const current = state.key === key
  return {
    data: current ? state.data : undefined,
    error: current ? state.error : '',
    loading: Boolean(key) && (!current || (state.data === undefined && state.error === '')),
    retry,
  }
}

/** The system defaults, the metric catalogue and a project's monitor sources. */
export function useMetricSlaCatalog(projectId?: string): MetricSlaQueryState<ProjectMetricSlas> {
  return useKeyedQuery(projectId || undefined, fetchProjectMetricSlas, 'Metric SLA defaults and metrics could not be loaded.')
}

/** The resolved metric SLAs of a saved scenario, with where each applies. */
export function useEffectiveMetricSlaDefaults(scenarioId?: string): MetricSlaQueryState<ScenarioMetricSlas> {
  return useKeyedQuery(scenarioId || undefined, fetchScenarioMetricSlas, 'The scenario\'s metric SLAs could not be loaded.')
}
