import { useState } from 'react'
import { request } from '../hooks/apiClient'
import { settingsHref } from './settingsNavigation'
import { formatDateTime } from '../utils/dateTime'

export default function ConnectionDiagnostics({ provider, revision, saved }: { provider: string; revision?: string; saved: boolean }) {
  const [result, setResult] = useState<{ revision?: string; message: string; isError?: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  async function test() {
    setBusy(true)
    try {
      const response = await request<{ message: string; checked_at: string }>('/system/settings/connections/test', { method: 'POST', body: JSON.stringify({ provider, expected_revision: revision }) })
      setResult({ revision, message: `${response.message} Checked ${formatDateTime(response.checked_at, { seconds: true })}`, isError: false })
    } catch (error) { setResult({ revision, message: `${error instanceof Error ? error.message : 'Connection test failed'}. Check the saved URL, controller credential environment, TLS and provider read permissions.`, isError: true }) }
    finally { setBusy(false) }
  }
  const activeResult = result?.revision === revision && saved ? result : null
  return <div className="settings-subsection"><p>Credentials come from the controller environment. Save configuration first; testing checks the saved connection’s API access. It does not establish that metrics are arriving.</p><div className="settings-inline-actions"><button type="button" className="btn btn-secondary" disabled={busy || !saved || !revision} onClick={() => void test()}>{busy ? 'Testing…' : 'Test saved connection'}</button>{provider !== 'opensearch' && <a className="btn btn-ghost btn-sm" href={settingsHref('dashboards')}>Import or view dashboards</a>}</div>{activeResult && (activeResult.isError ? <p className="settings-error-inline" role="alert">{activeResult.message}</p> : <p className="settings-notice" role="status">{activeResult.message}</p>)}</div>
}
