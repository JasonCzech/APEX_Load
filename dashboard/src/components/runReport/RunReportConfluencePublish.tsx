import { useCallback, useEffect, useState } from 'react'

import { useConfluenceApi, type ConfluenceConnection, type ConfluencePublication } from '../../hooks/api/useConfluenceApi'
import { getErrorMessage } from '../../utils/errorUtils'
import { settingsHref } from '../settingsNavigation'

export default function RunReportConfluencePublish({ testId, canPublish = false, embedded = false }: { testId: string; canPublish?: boolean; embedded?: boolean }) {
  const api = useConfluenceApi()
  const [connections, setConnections] = useState<ConfluenceConnection[]>([])
  const [publications, setPublications] = useState<ConfluencePublication[]>([])
  const [selected, setSelected] = useState('')
  const [includeCharts, setIncludeCharts] = useState(true)
  const [includeLightHtml, setIncludeLightHtml] = useState(false)
  const [allowHtmlAttachments, setAllowHtmlAttachments] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)

  const refresh = useCallback(async (isCancelled?: () => boolean) => {
    try {
      const result = await api.getConfluencePublishStatus(testId)
      if (isCancelled?.()) return
      const list = result.connections || []
      setConnections(list)
      setPublications(result.publications || [])
      const allowed = result.allow_html_attachments ?? true
      setAllowHtmlAttachments(allowed)
      if (!allowed) setIncludeLightHtml(false)
      setSelected(current => (list.some(c => c.id === current) ? current : list[0]?.id || ''))
      setError('')
    } catch (cause) {
      if (isCancelled?.()) return
      setError(getErrorMessage(cause, 'Failed to load Confluence publishing'))
    } finally {
      if (!isCancelled?.()) setLoading(false)
    }
  }, [api, testId])

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')
    void refresh(() => cancelled)
    return () => {
      cancelled = true
    }
  }, [refresh])

  if (loading) return <p role="status">Loading Confluence publishing…</p>

  return (
    <section className={embedded ? 'run-report-export' : 'run-report-panel run-report-export'} aria-label="Confluence publishing">
      {!embedded && <h2>Confluence</h2>}
      <p className={embedded ? 'run-report-muted' : undefined}>
        Publish this run’s outcome, key metrics, inline chart images, and transaction summary to a page beneath the configured parent page.
      </p>
      {connections.length === 0 && (
        <p>
          No enabled Confluence connection is available for this project. Configure one in <a href={settingsHref('confluence')}>Settings › Confluence</a>.
        </p>
      )}
      {connections.length > 0 && !canPublish && <p>Project editor access is required to publish.</p>}
      {connections.length > 0 && canPublish && (
        <div className="run-report-export-actions">
          <label>
            Connection{' '}
            <select aria-label="Confluence connection" value={selected} onChange={event => setSelected(event.target.value)}>
              {connections.map(connection => (
                <option key={connection.id} value={connection.id}>
                  {connection.name}
                  {connection.deployment_type === 'data_center' ? ' (Data Center)' : connection.deployment_type === 'cloud' ? ' (Cloud)' : ''}
                </option>
              ))}
            </select>
          </label>
          <label>
            <input type="checkbox" checked={includeCharts} onChange={event => setIncludeCharts(event.target.checked)} /> Include inline chart PNGs
          </label>
          <label>
            <input
              type="checkbox"
              checked={includeLightHtml}
              disabled={!allowHtmlAttachments}
              onChange={event => setIncludeLightHtml(event.target.checked)}
            />{' '}
            Attach interactive Light HTML dashboard{!allowHtmlAttachments ? ' (disabled by admin)' : ''}
          </label>
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            disabled={busy || !selected}
            onClick={async () => {
              setBusy(true)
              setError('')
              try {
                const wantLight = allowHtmlAttachments && includeLightHtml
                if (includeCharts && !wantLight) {
                  await api.publishRunToConfluence(testId, selected)
                } else {
                  await api.publishRunToConfluence(testId, selected, {
                    ...(includeCharts ? {} : { include_charts: false }),
                    ...(wantLight ? { include_light_html: true } : {}),
                  })
                }
                await refresh()
              } catch (cause) {
                const message = getErrorMessage(cause, 'Confluence publish failed')
                await refresh()
                setError(message)
              } finally {
                setBusy(false)
              }
            }}
          >
            {busy
              ? 'Publishing…'
              : publications.some(p => p.connection_id === selected && p.status === 'complete')
                ? 'Update Confluence page'
                : 'Publish to Confluence'}
          </button>
        </div>
      )}
      {publications.map(publication => (
        <p key={publication.connection_id} className="run-report-muted">
          {connections.find(connection => connection.id === publication.connection_id)?.name || 'Confluence connection'}: {publication.status}
          {publication.error ? ` — ${publication.error}` : ''}
          {publication.page_url && (
            <>
              {' '}· <a href={publication.page_url} target="_blank" rel="noreferrer">Open page</a>
            </>
          )}
        </p>
      ))}
      {error && (
        <p role="alert" className="run-report-error">
          {error}
        </p>
      )}
    </section>
  )
}
