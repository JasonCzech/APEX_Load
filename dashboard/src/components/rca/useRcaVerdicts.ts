import { useEffect, useState } from 'react'

import { rcaVerdictsApi } from '../../hooks/api/rcaVerdictsApi'
import type { RcaAnalystVerdict } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'

export interface RcaVerdictsModel {
  verdicts: RcaAnalystVerdict[]
  loading: boolean
  error: string
  reload: () => void
}

// useRcaVerdicts reads what analysts said of an analysis.
export function useRcaVerdicts(testId: string, analysisId?: string): RcaVerdictsModel {
  const [state, setState] = useState<{ key?: string; verdicts: RcaAnalystVerdict[]; error: string }>({ verdicts: [], error: '' })
  const [round, setRound] = useState(0)
  const key = analysisId ? `${testId}/${analysisId}` : ''
  useEffect(() => {
    if (!analysisId) return
    const controller = new AbortController()
    rcaVerdictsApi.list(testId, analysisId, controller.signal).then(
      verdicts => { if (!controller.signal.aborted) setState({ key, verdicts: verdicts || [], error: '' }) },
      err => { if (!controller.signal.aborted) setState(was => ({ key, verdicts: was.key === key ? was.verdicts : [], error: getErrorMessage(err, 'Unable to load the verdicts') })) },
    )
    return () => controller.abort()
  }, [testId, analysisId, key, round])
  const current = state.key === key
  return { verdicts: current ? state.verdicts : [], error: current ? state.error : '', loading: Boolean(key) && !current, reload: () => setRound(n => n + 1) }
}
