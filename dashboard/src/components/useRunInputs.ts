import { useCallback, useEffect, useRef, useState } from 'react'

import { ApiError } from '../hooks/apiClient'
import { useTestApi } from '../hooks/api/useTestApi'
import { useMaybeApi } from '../hooks/useMaybeApi'
import type { EffectiveInputsResponse } from '../types/inputs'
import { getErrorMessage } from '../utils/errorUtils'

export interface RunInputsState {
  data?: EffectiveInputsResponse
  loading: boolean
  error?: string
  unavailable: boolean
  reload: () => Promise<EffectiveInputsResponse | undefined>
}

interface InternalRunInputsState {
  testId?: string
  data?: EffectiveInputsResponse
  loading: boolean
  error?: string
  unavailable: boolean
}

/** Loads and reloads a created test run's effective inputs (`GET /tests/{id}/inputs`). */
export function useRunInputs(testId: string | undefined): RunInputsState {
  const maybeApi = useMaybeApi()
  const testApi = useTestApi()
  const getTestInputs = maybeApi?.getTestInputs ?? testApi.getTestInputs
  const [state, setState] = useState<InternalRunInputsState>(() => ({
    testId,
    loading: Boolean(testId),
    unavailable: false,
  }))
  const abortRef = useRef<AbortController | null>(null)
  const seqRef = useRef(0)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      abortRef.current?.abort()
    }
  }, [])

  const reload = useCallback(async (): Promise<EffectiveInputsResponse | undefined> => {
    abortRef.current?.abort()
    const seq = ++seqRef.current
    if (!testId) {
      abortRef.current = null
      if (mountedRef.current) {
        setState({ testId: undefined, loading: false, unavailable: false })
      }
      return undefined
    }

    const controller = new AbortController()
    abortRef.current = controller
    setState(current => ({
      testId,
      data: current.testId === testId ? current.data : undefined,
      loading: true,
      unavailable: false,
    }))

    try {
      const response = await getTestInputs(testId, { signal: controller.signal })
      if (!mountedRef.current || controller.signal.aborted || seq !== seqRef.current) {
        return undefined
      }
      setState({ testId, data: response, loading: false, unavailable: false })
      return response
    } catch (cause) {
      if (!mountedRef.current || controller.signal.aborted || seq !== seqRef.current) {
        return undefined
      }
      if (cause instanceof DOMException && cause.name === 'AbortError') {
        return undefined
      }
      if (cause instanceof ApiError && cause.status === 409) {
        setState({ testId, data: undefined, loading: false, unavailable: true })
        return undefined
      }
      setState(current => ({
        testId,
        data: current.testId === testId ? current.data : undefined,
        loading: false,
        unavailable: false,
        error: getErrorMessage(cause, 'Unable to load run inputs.'),
      }))
      return undefined
    }
  }, [getTestInputs, testId])

  useEffect(() => {
    void reload()
    return () => {
      abortRef.current?.abort()
    }
  }, [reload])

  if (!testId || state.testId !== testId) {
    return {
      loading: Boolean(testId),
      unavailable: false,
      reload,
    }
  }

  return {
    data: state.data,
    loading: state.loading,
    error: state.error,
    unavailable: state.unavailable,
    reload,
  }
}
