import { useState } from 'react'
import { request } from '../hooks/apiClient'
import { formatDateTime } from '../utils/dateTime'

export default function NotificationDiagnostics({ format, index, revision, saved, eventType = 'test_complete' }: { format: string; index: number; revision?: string; saved: boolean; eventType?: string }) {
  const [preview, setPreview] = useState<{ key: string; payload: unknown } | null>(null)
  const previewKey = JSON.stringify({ format, eventType })
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [busyAction, setBusyAction] = useState<'preview' | 'test' | 'deliveries' | null>(null)
  const [deliveries, setDeliveries] = useState<{ name: string; status: string; finished_at: string }[] | null>(null)
  const busy = busyAction !== null
  async function perform(action: 'preview' | 'test' | 'deliveries') {
    if (busy) return
    setBusyAction(action); setMessage(''); setError('')
    try {
      const result = await request<{ payload?: unknown; message?: string; deliveries?: { name: string; status: string; finished_at: string }[] }>(`/system/settings/notifications/${action}`, action === 'deliveries' ? undefined : { method: 'POST', body: JSON.stringify(action === 'test' ? { index, expected_revision: revision } : { format, event_type: eventType }) })
      if (action === 'preview') setPreview({ key: previewKey, payload: result.payload })
      if (action === 'deliveries') setDeliveries(result.deliveries || [])
      setMessage(result.message || (action === 'preview' ? 'Preview only; nothing was sent.' : 'Delivery history refreshed.'))
    } catch (cause) { setError(cause instanceof Error ? cause.message : 'Request failed') }
    finally { setBusyAction(null) }
  }
  return <div className="settings-subsection">
    <div className="settings-inline-actions"><button className="btn btn-secondary" type="button" disabled={busy} onClick={() => void perform('preview')}>{busyAction === 'preview' ? 'Loading preview…' : 'Preview sample payload'}</button><button className="btn btn-secondary" type="button" disabled={busy || !saved || !revision} onClick={() => void perform('test')}>{busyAction === 'test' ? 'Sending…' : 'Send test to saved destination'}</button><button className="btn btn-secondary" type="button" disabled={busy} onClick={() => void perform('deliveries')}>{busyAction === 'deliveries' ? 'Refreshing…' : 'Refresh recent deliveries'}</button></div>
    <p>Testing sends an explicitly marked sample to the enabled, saved route. Save or discard changes first. History covers this controller’s latest 50 completed attempts and clears on restart.</p>
    {error && <p className="settings-error-inline" role="alert">{error}</p>}
    {message && <p className="settings-notice" role="status">{message}</p>}
    {preview?.key === previewKey && <details open><summary>Sample payload</summary><pre className="settings-json-preview">{JSON.stringify(preview?.payload, null, 2)}</pre></details>}
    {deliveries && <ul>{deliveries.length ? deliveries.map((row, position) => <li key={`${row.name}-${row.finished_at}-${position}`}>{row.name || 'Unnamed route'}: {row.status} · {formatDateTime(row.finished_at, { seconds: true })}</li>) : <li>No completed deliveries on this controller.</li>}</ul>}
  </div>
}
