import { useCallback, useEffect, useRef, useState } from 'react'

import { useTestApi } from '../hooks/api/useTestApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { EffectiveInputsRequest, EffectiveInputsResponse } from '../types/inputs'
import { getErrorMessage } from '../utils/errorUtils'

export interface EffectiveInputsState {
  data?: EffectiveInputsResponse
  loading: boolean
  error?: string
  /** True when `data` answers the current request (not an earlier one kept while this one loads). */
  dataIsCurrent: boolean
  retry: () => void
}

/** Loads effective inputs for a request; null skips. The request is compared by JSON text and debounced. */
export function useEffectiveInputs(
  request: EffectiveInputsRequest | null,
  options?: { debounceMs?: number },
): EffectiveInputsState {
  const api = useMaybeApi()
  const { getScenarioEffectiveInputs: testGetScenarioEffectiveInputs } = useTestApi()
  const getScenarioEffectiveInputs = api?.getScenarioEffectiveInputs ?? testGetScenarioEffectiveInputs
  const getScenarioEffectiveInputsRef = useRef(getScenarioEffectiveInputs)
  getScenarioEffectiveInputsRef.current = getScenarioEffectiveInputs

  const key = request ? JSON.stringify(request) : ''
  const debounceMs = options?.debounceMs ?? 0
  const [attempt, setAttempt] = useState(0)
  const [state, setState] = useState<{ data?: EffectiveInputsResponse; dataKey?: string; loading: boolean; error?: string }>({
    loading: Boolean(key),
  })

  useEffect(() => {
    if (!key) {
      setState(current => (current.loading || current.data || current.dataKey || current.error ? { loading: false } : current))
      return undefined
    }
    let cancelled = false
    const controller = new AbortController()
    setState(current => ({ data: current.data, dataKey: current.dataKey, loading: true, error: undefined }))
    const run = () => {
      const parsed = JSON.parse(key) as EffectiveInputsRequest
      void getScenarioEffectiveInputsRef.current(parsed, { signal: controller.signal }).then(
        response => {
          if (cancelled) return
          setState({ data: response, dataKey: key, loading: false, error: undefined })
        },
        cause => {
          if (cancelled || controller.signal.aborted) return
          setState(current => ({
            data: current.dataKey === key ? current.data : undefined,
            dataKey: current.dataKey === key ? current.dataKey : undefined,
            loading: false,
            error: getErrorMessage(cause, 'Unable to load inputs.'),
          }))
        },
      )
    }
    const timer = debounceMs > 0 ? setTimeout(run, debounceMs) : undefined
    if (debounceMs <= 0) run()

    return () => {
      cancelled = true
      if (timer !== undefined) clearTimeout(timer)
      controller.abort()
    }
  }, [attempt, debounceMs, key])

  const retry = useCallback(() => {
    setAttempt(value => value + 1)
  }, [])

  return {
    data: state.data,
    loading: state.loading,
    error: state.error,
    dataIsCurrent: Boolean(key) && state.dataKey === key,
    retry,
  }
}
