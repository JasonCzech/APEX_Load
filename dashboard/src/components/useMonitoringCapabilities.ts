import { useCallback, useEffect, useState } from 'react'
import { request } from '../hooks/apiClient'
import type { JsonSuccessResponseBody } from '../types/generated/openapi'
import { getErrorMessage } from '../utils/errorUtils'

export type MonitoringCapabilities = JsonSuccessResponseBody<'handleAnalysisCapabilities', '200'>

export type MonitoringCapabilitiesQueryState = {
  capabilities: MonitoringCapabilities | undefined
  error: string
  retry: () => void
}

/** A project's analysis and run-monitoring capabilities, plus error and retry state. */
export function useMonitoringCapabilitiesQuery(projectId?: string): MonitoringCapabilitiesQueryState {
  const [capabilities, setCapabilities] = useState<MonitoringCapabilities>()
  const [error, setError] = useState('')
  const [nonce, setNonce] = useState(0)
  const retry = useCallback(() => setNonce(n => n + 1), [])
  useEffect(() => {
    const c = new AbortController()
    setCapabilities(undefined)
    setError('')
    if (projectId) {
      void request<MonitoringCapabilities>(`/analysis/capabilities?project_id=${encodeURIComponent(projectId)}`, { signal: c.signal })
        .then(caps => {
          if (!c.signal.aborted) {
            setCapabilities(caps)
            setError('')
          }
        })
        .catch(err => {
          if (!c.signal.aborted) {
            setError(getErrorMessage(err, 'Failed to load monitoring capabilities.'))
          }
        })
    }
    return () => c.abort()
  }, [projectId, nonce])
  return { capabilities, error, retry }
}

/** A project's analysis and run-monitoring capabilities; undefined until they load. */
export function useMonitoringCapabilities(projectId?: string) {
  return useMonitoringCapabilitiesQuery(projectId).capabilities
}

/** Whether run-bound monitoring is on for a project (false until known). */
export function useMonitoringEnabled(projectId?: string) { return useMonitoringCapabilities(projectId)?.monitoring_enabled === true }
