import { useCallback, useEffect, useState } from 'react'

import { useConfluenceApi, type ConfluenceConnection, type ConfluencePublication } from '../../../hooks/api/useConfluenceApi'
import { getErrorMessage } from '../../../utils/errorUtils'
import { settingsHref } from '../../settingsNavigation'

interface Props {
  testId: string
  disabled?: boolean
  onPublish: (connectionId: string, options: { includeCharts: boolean; includeLightHtml: boolean }) => Promise<ConfluencePublication | null>
  onClose: () => void
}

export default function ReportBuilderConfluencePublish({ testId, disabled = false, onPublish, onClose }: Props) {
  const api = useConfluenceApi()
  const [connections, setConnections] = useState<ConfluenceConnection[]>([])
  const [publications, setPublications] = useState<ConfluencePublication[]>([])
  const [selected, setSelected] = useState('')
  const [includeCharts, setIncludeCharts] = useState(true)
  const [includeLightHtml, setIncludeLightHtml] = useState(false)
  const [allowHtmlAttachments, setAllowHtmlAttachments] = useState(true)
  const [loading, setLoading] = useState(true)
  const [publishing, setPublishing] = useState(false)
  const [error, setError] = useState('')

  const load = useCallback(async (isCancelled?: () => boolean) => {
    setLoading(true)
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
      setError(getErrorMessage(cause, 'Failed to load Confluence destinations'))
    } finally {
      if (!isCancelled?.()) setLoading(false)
    }
  }, [api, testId])

  useEffect(() => {
    let cancelled = false
    void load(() => cancelled)
    return () => {
      cancelled = true
    }
  }, [load])

  const submit = async () => {
    if (!selected || publishing || disabled) return
    setPublishing(true)
    setError('')
    try {
      const saved = await onPublish(selected, { includeCharts, includeLightHtml: allowHtmlAttachments && includeLightHtml })
      if (saved) {
        setPublications(current => {
          const next = current.filter(item => item.connection_id !== saved.connection_id)
          return [saved, ...next]
        })
      }
    } catch (cause) {
      const message = getErrorMessage(cause, 'Confluence publish failed')
      try {
        const result = await api.getConfluencePublishStatus(testId)
        const list = result.connections || []
        setConnections(list)
        setPublications(result.publications || [])
        const allowed = result.allow_html_attachments ?? true
        setAllowHtmlAttachments(allowed)
        if (!allowed) setIncludeLightHtml(false)
        setSelected(current => (list.some(c => c.id === current) ? current : list[0]?.id || ''))
      } catch {
        // Keep the publish failure message below if status refresh also fails.
      }
      setError(message)
    } finally {
      setPublishing(false)
    }
  }

  return (
    <section className="rb-confluence-panel" aria-label="Publish built report to Confluence">
      <div className="rb-confluence-header">
        <strong>Publish built report to Confluence</strong>
        <button type="button" className="btn btn-ghost btn-sm" disabled={publishing} onClick={onClose}>
          Close
        </button>
      </div>
      {loading && <p className="rb-muted" role="status">Loading Confluence destinations…</p>}
      {!loading && connections.length === 0 && !error && (
        <p className="rb-muted">
          No enabled Confluence connection is configured for this project. Configure one in{' '}
          <a href={settingsHref('confluence')}>Settings › Confluence</a>.
        </p>
      )}
      {!loading && connections.length > 0 && (
        <div className="rb-confluence-controls">
          <label>
            Destination{' '}
            <select
              aria-label="Confluence destination"
              value={selected}
              disabled={publishing || disabled}
              onChange={event => setSelected(event.target.value)}
            >
              {connections.map(connection => (
                <option key={connection.id} value={connection.id}>
                  {connection.name}
                  {connection.deployment_type === 'data_center' ? ' (Data Center)' : connection.deployment_type === 'cloud' ? ' (Cloud)' : ''}
                </option>
              ))}
            </select>
          </label>
          <label className="rb-confluence-checkbox">
            <input
              type="checkbox"
              checked={includeCharts}
              disabled={publishing || disabled}
              onChange={event => setIncludeCharts(event.target.checked)}
            />{' '}
            Include inline chart PNGs
          </label>
          <label className="rb-confluence-checkbox">
            <input
              type="checkbox"
              checked={includeLightHtml}
              disabled={publishing || disabled || !allowHtmlAttachments}
              onChange={event => setIncludeLightHtml(event.target.checked)}
            />{' '}
            Attach interactive Light HTML dashboard{!allowHtmlAttachments ? ' (disabled by admin)' : ''}
          </label>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={!selected || publishing || disabled}
            onClick={() => void submit()}
          >
            {publishing
              ? 'Publishing to Confluence…'
              : publications.some(p => p.connection_id === selected && p.status === 'complete')
                ? 'Update Confluence page'
                : 'Publish page'}
          </button>
        </div>
      )}
      {publications.map(publication => (
        <p key={publication.connection_id} className="rb-muted">
          {connections.find(c => c.id === publication.connection_id)?.name || 'Confluence'}: {publication.status}
          {publication.error ? ` — ${publication.error}` : ''}
          {publication.page_url && (
            <>
              {' '}· <a href={publication.page_url} target="_blank" rel="noreferrer">Open page</a>
            </>
          )}
        </p>
      ))}
      {error && <p className="rb-error" role="alert">{error}</p>}
    </section>
  )
}
