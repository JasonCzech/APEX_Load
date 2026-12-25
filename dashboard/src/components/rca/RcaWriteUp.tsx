import { useEffect, useRef, useState } from 'react'

import { rcaWriteUpApi } from '../../hooks/api/rcaWriteUpApi'
import type { RcaWriteUp as WriteUp } from '../../types/rca'
import { getErrorMessage } from '../../utils/errorUtils'

// RcaWriteUp has the configured AI model write the analysis up when an editor
// asks. The controller shows no text of the model's that its check rejects; then
// it sends the analysis's own, which the panel shows already.
export default function RcaWriteUp({ testId, analysisId }: { testId: string; analysisId: string }) {
  const [text, setText] = useState<WriteUp | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const asked = useRef<AbortController | null>(null)
  useEffect(() => () => asked.current?.abort(), [])
  const ask = async () => {
    const controller = new AbortController()
    asked.current = controller
    setBusy(true)
    setError('')
    try {
      const answer = await rcaWriteUpApi.create(testId, analysisId, controller.signal)
      if (!controller.signal.aborted) setText(answer)
    } catch (err) {
      if (!controller.signal.aborted) setError(getErrorMessage(err, 'Unable to have the analysis written up'))
    } finally {
      if (!controller.signal.aborted) setBusy(false)
    }
  }
  return (
    <section className="rca-write-up" aria-label="AI write-up">
      <button className="btn btn-secondary btn-sm" type="button" disabled={busy} onClick={() => void ask()}>{busy ? 'Writing…' : text ? 'Write it up again' : 'Write up with AI'}</button>
      <p className="run-report-muted">Sends the analysis's statements, with the names in them, to the AI provider your administrator configured.</p>
      {error && <p className="run-report-error" role="alert">{error}</p>}
      {text?.source === 'model' && <div role="status">
        <p className="rca-write-up-text">{text.narrative}</p>
        <p className="run-report-muted">Written by {text.model || 'the AI model'} and checked against the analysis: every sentence cites what it rests on. It is not saved.</p>
      </div>}
      {text && text.source !== 'model' && <p role="status">No AI text to show: {text.reason || 'none passed the check'}. The analysis above stands as it is.</p>}
    </section>
  )
}
