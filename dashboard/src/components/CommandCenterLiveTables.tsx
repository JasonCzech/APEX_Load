import { lazy, Suspense, useEffect, useRef, useState } from 'react'

import { liveTableStateLabel, useLiveTablesSnapshot } from '../hooks/useLiveTablesSnapshot'
import type { TestStatus } from '../types'
import LazyLoadBoundary from './LazyLoadBoundary'
import { sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import LoadingState from './ux/LoadingState'

const LiveTablesPanel = lazy(() => import('./LiveTablesPanel'))

function projectTableHref(testId: string, tableId: string, projectId?: string, returnTo?: string): string {
  const [rawBase = '', rawQuery = ''] = (returnTo || '').split('?')
  const base = !rawBase || rawBase === '#/command-center' ? `#/command-center/${encodeURIComponent(testId)}` : rawBase
  const params = new URLSearchParams(rawQuery)
  if (projectId && !params.get('projectId')) params.set('projectId', projectId)
  const query = params.toString()
  return sharedAssetsHrefWithReturn('test-data', query ? `${base}?${query}` : base, tableId, 'live')
}

/**
 * The run's live tables at a glance, with optional inline row inspection and
 * reconciliation inside Command Center.
 */
export default function CommandCenterLiveTables({
  testId,
  projectId,
  returnTo,
  runStatus,
  onOpen,
  allowInlineExpand = false,
  defaultExpanded = false,
}: {
  testId: string
  projectId?: string
  returnTo?: string
  runStatus?: TestStatus
  onOpen?: () => void
  allowInlineExpand?: boolean
  defaultExpanded?: boolean
}) {
  const { current, error } = useLiveTablesSnapshot(testId)
  const [expanded, setExpanded] = useState(Boolean(defaultExpanded))
  const prevTestIdRef = useRef(testId)
  useEffect(() => {
    if (prevTestIdRef.current !== testId) {
      prevTestIdRef.current = testId
      setExpanded(Boolean(defaultExpanded))
      return
    }
    if (defaultExpanded) setExpanded(true)
  }, [defaultExpanded, testId])

  const started = Boolean(runStatus && !['QUEUED', 'PENDING', 'RESERVED', 'SCHEDULED'].includes(runStatus))
  return (
    <section className="command-panel command-live-tables" aria-label="Live tables">
      <div className="command-panel-header">
        <h3>Live tables</h3>
        {onOpen && <button type="button" className="btn btn-ghost btn-sm" onClick={onOpen}>Open live tables</button>}
        {!onOpen && allowInlineExpand && (
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            aria-expanded={expanded}
            onClick={() => setExpanded(prev => !prev)}
          >
            {expanded ? 'Hide live table inspector' : 'Inspect live tables'}
          </button>
        )}
      </div>
      {error && <p role="alert">{error}</p>}
      {!current && !error && <LoadingState what="live tables" inline />}
      {current && current.tables.length === 0 && current.projectTables.length === 0 && (
        <p>{started ? 'No live tables yet; none have been opened by running groups so far.' : 'No live tables yet; they appear when the run starts.'}</p>
      )}
      {current && (current.tables.length > 0 || current.projectTables.length > 0) && (
        <ul className="command-live-table-list">
          {current.tables.map(table => (
            <li key={table.id}>
              <strong>{table.alias}</strong> {liveTableStateLabel(table)}
              {' · '}{table.counts?.available ?? 'Unknown'} available
              {' · '}{table.counts?.leased ?? 0} leased
              {table.observations?.wait_count ? <>{' · '}{table.observations.wait_count} waits so far</> : null}
              {table.op_unknown ? <>{' · '}<span className="danger">{table.op_unknown} unknown outcome{table.op_unknown === 1 ? '' : 's'}</span></> : null}
            </li>
          ))}
          {current.projectTables.map(table => (
            <li key={table.attachment_id || table.table_id}>
              {table.table_id
                ? <a href={projectTableHref(testId, table.table_id, projectId, returnTo)}><strong>{table.alias}</strong></a>
                : <strong>{table.alias}</strong>}{' '}
              Project live table
            </li>
          ))}
        </ul>
      )}
      {!onOpen && allowInlineExpand && expanded && (
        <LazyLoadBoundary title="Live tables could not be loaded.">
          <Suspense fallback={<LoadingState what="live tables" inline />}>
            <LiveTablesPanel key={`live-${testId}`} testId={testId} projectId={projectId} returnTo={returnTo} />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </section>
  )
}
