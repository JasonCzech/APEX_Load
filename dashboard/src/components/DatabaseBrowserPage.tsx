import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'

import { formatDateTime } from '../utils/dateTime'
import JsonViewer from './JsonViewer'
import DataRowGrid from './ux/DataRowGrid'
import {
  cellText,
  columnLabels,
  databaseBrowserApi,
  formatBytes,
  groupTablesByDomain,
  orderDrift,
  parseJsonValue,
  referenceTarget,
  schemaStatusListLimit,
  toGridRows,
  type DatabaseBrowserCapabilities,
  type DatabaseCatalog,
  type DatabaseRow,
  type DatabaseRowDetail,
} from './databaseBrowserModel'
import './DatabaseBrowserPage.css'

const PAGE_SIZE = 50

interface DatabaseBrowserPageProps {
  /** System administrators only; the controller enforces this as well. */
  canManage: boolean
  /** Table to show, from the settings address. */
  initialTable?: string
  /** Called when the person opens another table, so the address can follow. */
  onTableChange?: (table: string) => void
  /** Optional host slot callback (used by SettingsPage to display Row details in SettingsRightRail). */
  onDetailSlotChange?: (slot: ReactNode | null) => void
  /** Fired once when a row detail opens so SettingsPage can reveal the Details rail tab without re-hijacking on slot updates. */
  onDetailOpen?: () => void
}

interface LoadedPage {
  view: AppliedView
  columns: string[]
  rows: DatabaseRow[]
  nextCursor?: string
}

interface AppliedView {
  table: string
  filterColumn: string
  filterValue: string
  descending: boolean
}

const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error))

export default function DatabaseBrowserPage({ canManage, initialTable, onTableChange, onDetailSlotChange, onDetailOpen }: DatabaseBrowserPageProps) {
  const [caps, setCaps] = useState<DatabaseBrowserCapabilities | null>(null)
  const [catalog, setCatalog] = useState<DatabaseCatalog | null>(null)
  const [loadError, setLoadError] = useState('')
  const [search, setSearch] = useState('')
  const [pickerOpen, setPickerOpen] = useState(() => !initialTable)
  const [view, setView] = useState<AppliedView | null>(null)
  const [filterColumnDraft, setFilterColumnDraft] = useState('')
  const [filterValueDraft, setFilterValueDraft] = useState('')
  // Rows and the open row are kept with the view they were read for and shown
  // only while that view is current, so a table switch never shows (or opens
  // rows of) the table it left, and a late answer cannot land under another.
  const [page, setPage] = useState<LoadedPage | null>(null)
  const [rowsLoading, setRowsLoading] = useState(false)
  const [rowsError, setRowsError] = useState('')
  const [detail, setDetail] = useState<{ view: AppliedView; detail: DatabaseRowDetail } | null>(null)
  const [detailError, setDetailError] = useState('')
  const [exporting, setExporting] = useState(false)
  // Row-detail reads in flight; an export waits for them, as they share the slot.
  const [detailLoading, setDetailLoading] = useState(false)
  const detailsPending = useRef(0)
  // Kept per table, so a result is still shown after the filter changes.
  const [exportNote, setExportNote] = useState<{ table: string; text: string; error: boolean } | null>(null)
  const requestToken = useRef(0)
  const detailToken = useRef(0)
  const detailHeading = useRef<HTMLHeadingElement>(null)
  const tableHeading = useRef<HTMLHeadingElement>(null)

  useEffect(() => {
    if (!canManage) return
    let cancelled = false
    setLoadError('')
    void (async () => {
      try {
        const nextCaps = await databaseBrowserApi.capabilities()
        if (cancelled) return
        setCaps(nextCaps)
        if (!nextCaps.enabled) return
        const nextCatalog = await databaseBrowserApi.tables()
        if (!cancelled) setCatalog(nextCatalog)
      } catch (error) {
        if (!cancelled) setLoadError(errorText(error))
      }
    })()
    return () => { cancelled = true }
  }, [canManage])

  const tables = useMemo(() => catalog?.tables ?? [], [catalog])
  const selected = useMemo(() => tables.find(table => table.name === view?.table), [tables, view?.table])
  const groups = useMemo(() => groupTablesByDomain(tables, search), [tables, search])

  const showView = useCallback((next: AppliedView) => {
    setFilterColumnDraft(next.filterColumn)
    setFilterValueDraft(next.filterValue)
    setView(next)
  }, [])

  // The address names the table to show; follow it when it changes. Each
  // address is followed once, and while an export holds the browse slot the
  // change waits for it to end.
  const viewTable = useRef<string | undefined>(undefined)
  viewTable.current = view?.table
  const followedAddress = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (exporting || !initialTable || followedAddress.current === initialTable || !tables.some(table => table.name === initialTable)) return
    followedAddress.current = initialTable
    setPickerOpen(false)
    if (viewTable.current !== initialTable) showView({ table: initialTable, filterColumn: '', filterValue: '', descending: false })
  }, [initialTable, tables, showView, exporting])

  const loadRows = useCallback(async (applied: AppliedView, cursor?: string) => {
    const token = ++requestToken.current
    setRowsLoading(true)
    setRowsError('')
    try {
      const result = await databaseBrowserApi.rows(applied.table, {
        cursor, limit: PAGE_SIZE, filterColumn: applied.filterColumn || undefined,
        filterValue: applied.filterValue, descending: applied.descending,
      })
      if (token !== requestToken.current) return
      setPage(current => ({
        view: applied,
        columns: result.columns,
        rows: cursor && current?.view === applied ? [...current.rows, ...result.rows] : result.rows,
        nextCursor: result.has_more ? result.next_cursor : undefined,
      }))
    } catch (error) {
      if (token !== requestToken.current) return
      if (!cursor) setPage(null)
      setRowsError(errorText(error))
    } finally {
      if (token === requestToken.current) setRowsLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!view) return
    detailToken.current++
    setDetail(null)
    setDetailError('')
    void loadRows(view)
  }, [view, loadRows])

  const onDetailOpenRef = useRef(onDetailOpen)
  onDetailOpenRef.current = onDetailOpen

  useEffect(() => {
    if (!detail) return undefined
    onDetailOpenRef.current?.()
    if (!onDetailSlotChange) {
      detailHeading.current?.focus()
      return undefined
    }
    const focusWhenVisible = () => {
      const heading = detailHeading.current
      if (!heading || heading.closest('[hidden]')) return false
      heading.focus()
      return document.activeElement === heading
    }
    if (focusWhenVisible()) return undefined
    const frame = requestAnimationFrame(() => {
      focusWhenVisible()
    })
    return () => cancelAnimationFrame(frame)
  }, [detail, onDetailSlotChange])

  const openTable = (table: string, filterColumn = '', filterValue = '') => {
    setPickerOpen(false)
    showView({ table, filterColumn, filterValue, descending: false })
    if (table !== view?.table) onTableChange?.(table)
  }

  const applyFilter = (event: FormEvent) => {
    event.preventDefault()
    if (!view) return
    setView({ ...view, filterColumn: filterColumnDraft, filterValue: filterColumnDraft ? filterValueDraft : '' })
  }

  const openDetail = async (pageView: AppliedView, row: DatabaseRow) => {
    const token = ++detailToken.current
    setDetailError('')
    detailsPending.current++
    setDetailLoading(true)
    try {
      const loaded = await databaseBrowserApi.row(pageView.table, row.key)
      if (token === detailToken.current) setDetail({ view: pageView, detail: loaded })
    } catch (error) {
      if (token !== detailToken.current) return
      setDetail(null)
      setDetailError(errorText(error))
    } finally {
      detailsPending.current--
      setDetailLoading(detailsPending.current > 0)
    }
  }

  // An export holds the controller's one browse slot until the file is built,
  // so the controls that read rows wait for it, and it waits for them.
  const exportView = async () => {
    if (!view || exporting || rowsLoading || detailLoading) return
    const exported = view
    setExporting(true)
    setExportNote(null)
    try {
      const outcome = await databaseBrowserApi.exportCsv(exported.table, {
        filterColumn: exported.filterColumn || undefined, filterValue: exported.filterValue, descending: exported.descending,
      })
      if (outcome !== 'cancelled') {
        setExportNote({ table: exported.table, error: false, text: outcome === 'saved' ? 'Export saved.' : 'Export downloaded.' })
      }
    } catch (error) {
      setExportNote({ table: exported.table, error: true, text: errorText(error) })
    } finally {
      setExporting(false)
    }
  }

  const closeDetail = () => {
    detailToken.current++
    setDetail(null)
    tableHeading.current?.focus()
  }

  const openRow = canManage && !loadError && caps?.enabled && detail && detail.view === view ? detail.detail : null
  const openDetailNode = useMemo(() => {
    if (!selected || !openRow) return null
    return (
      <section className="database-browser-detail" aria-label="Row details">
        <div className="database-browser-detail-header">
          <h4 ref={detailHeading} tabIndex={-1}>Row details</h4>
          <button className="btn btn-sm btn-ghost" type="button" onClick={closeDetail}>Close</button>
        </div>
        <dl>
          {openRow.columns.map((column, index) => {
            const cell = openRow.row.cells[index]
            const meta = selected.columns.find(item => item.name === column)
            const json = cell?.redacted || cell?.binary || cell?.truncated ? undefined : parseJsonValue(cell?.value)
            const target = referenceTarget(selected, column, cell, tables)
            return (
              <div key={column} className="database-browser-detail-row">
                <dt>{column}<small>{meta?.type}</small></dt>
                <dd>
                  {cell?.null ? <span className="database-browser-null">NULL</span>
                    : json !== undefined ? <JsonViewer data={json} defaultExpandedDepth={1} />
                      : <pre>{cellText(cell)}</pre>}
                  {cell?.truncated && <small>Cut short at {(cell.value ?? '').length.toLocaleString()} of {formatBytes(cell.bytes ?? 0)}.</small>}
                  {target && (
                    <button className="btn btn-sm btn-secondary" type="button" disabled={exporting} onClick={() => openTable(target.table, target.filterColumn, target.filterValue)}>
                      Open in {target.table}
                    </button>
                  )}
                </dd>
              </div>
            )
          })}
        </dl>
      </section>
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [exporting, openRow, selected, tables])

  useEffect(() => {
    if (!onDetailSlotChange) return
    onDetailSlotChange(openDetailNode)
    return () => {
      onDetailSlotChange(null)
    }
  }, [onDetailSlotChange, openDetailNode])

  if (!canManage) {
    return <p className="settings-notice" role="status">Only system administrators can browse the database.</p>
  }
  if (loadError) {
    return <p className="settings-error-inline" role="alert">The database browser could not load: {loadError}</p>
  }
  if (!caps) {
    return <p className="settings-notice" role="status" aria-live="polite">Loading the database browser…</p>
  }
  if (!caps.enabled) {
    return (
      <section className="database-browser" aria-label="Database browser">
        <p className="settings-notice" role="status">{caps.disabled_reason || 'The database browser is off.'}</p>
        <SchemaDriftStatus caps={caps} />
      </section>
    )
  }

  const filterable = selected?.columns.filter(column => column.filterable) ?? []
  const current = page && page.view === view ? page : null
  const rows = current?.rows ?? []
  const gridRows = toGridRows({ columns: current?.columns ?? [], rows })
  const rowByKey = new Map(rows.map(row => [row.key, row]))
  const nextCursor = current?.nextCursor

  return (
    <section className="database-browser" aria-label="Database browser">
      <header className="database-browser-header">
        <div>
          <h3>Database browser</h3>
          <p>
            Read-only view of this controller's {catalog?.backend === 'postgres' ? 'PostgreSQL' : 'SQLite'} tables
            {caps.schema_version ? ` at schema version ${caps.schema_version}` : ''}.
            Secrets, keys and token hashes are never sent to the browser; those cells show only their size.
            Views are recorded in the audit trail.
          </p>
          {(caps.pending_migrations ?? 0) > 0 && (
            <p className="settings-error-inline" role="alert">{caps.pending_migrations} schema migration{caps.pending_migrations === 1 ? ' is' : 's are'} pending.</p>
          )}
          <SchemaDriftStatus caps={caps} />
        </div>
      </header>
      <div className="database-browser-layout">
        <details
          className="database-browser-picker"
          open={pickerOpen}
          onToggle={event => setPickerOpen(event.currentTarget.open)}
        >
          <summary>Tables ({tables.length}){selected ? ` · ${selected.name}` : ''}</summary>
          <nav className="database-browser-tables" aria-label="Tables">
            <label>
              Find a table
              <input className="settings-input" type="search" autoComplete="off" value={search} onChange={event => setSearch(event.target.value)} placeholder="Table or domain" />
            </label>
            {groups.map(group => (
              <div key={group.domain} className="database-browser-domain">
                <h4>{group.domain}</h4>
                <ul>
                  {group.tables.map(table => (
                    <li key={table.name}>
                      <button
                        type="button"
                        aria-current={view?.table === table.name ? 'page' : undefined}
                        disabled={exporting}
                        onClick={() => openTable(table.name)}
                      >
                        {table.name}
                        {table.estimated_rows !== undefined && <small> ~{table.estimated_rows.toLocaleString()}</small>}
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
            {groups.length === 0 && <p role="status">No tables match.</p>}
          </nav>
        </details>
        <div className="database-browser-main">
          {!selected ? (
            <p className="settings-notice" role="status">Choose a table to see its rows.</p>
          ) : (
            <>
              <div className="database-browser-table-summary">
                <h4 ref={tableHeading} tabIndex={-1}>{selected.name}</h4>
                <p>
                  {selected.domain} · {selected.columns.length} columns
                  {selected.primary_key.length > 0 ? ` · key ${selected.primary_key.join(', ')}` : ' · no primary key'}
                  {selected.paging === 'offset' ? ' · paged by position' : ''}
                </p>
              </div>
              <form className="database-browser-filter" onSubmit={applyFilter} aria-label={`Filter ${selected.name}`}>
                <label>
                  Column
                  <select className="settings-input" value={filterColumnDraft} onChange={event => setFilterColumnDraft(event.target.value)}>
                    <option value="">All rows</option>
                    {filterable.map(column => <option key={column.name} value={column.name}>{column.name}</option>)}
                  </select>
                </label>
                <label>
                  Equals
                  <input className="settings-input" value={filterValueDraft} disabled={!filterColumnDraft} onChange={event => setFilterValueDraft(event.target.value)} />
                </label>
                <button className="btn btn-secondary" type="submit" disabled={rowsLoading || exporting}>Apply</button>
                <label className="database-browser-order">
                  <input
                    type="checkbox"
                    checked={view?.descending ?? false}
                    disabled={exporting}
                    onChange={event => view && setView({ ...view, descending: event.target.checked })}
                  />
                  Reverse order
                </label>
                {/* aria-disabled, not disabled, so a keyboard user keeps focus on it while it runs. */}
                <button className="btn btn-secondary" type="button" aria-disabled={exporting || rowsLoading || detailLoading} aria-busy={exporting} onClick={() => void exportView()}>
                  {exporting ? 'Exporting…' : 'Export CSV'}
                </button>
                {/* Always mounted, so screen readers announce the text when it appears. */}
                <span className="database-browser-hint" role="status" aria-live="polite">
                  {exportNote && !exportNote.error && exportNote.table === view?.table ? exportNote.text : ''}
                </span>
              </form>
              {exportNote?.error && exportNote.table === view?.table && <p className="settings-error-inline" role="alert">{exportNote.text}</p>}
              {filterable.length === 0 && <p className="database-browser-hint">This table has no indexed text or number column to filter on.</p>}
              {rowsError && <p className="settings-error-inline" role="alert">{rowsError}</p>}
              <DataRowGrid
                label={`Rows of ${selected.name}`}
                columns={current?.columns ?? []}
                rows={gridRows}
                columnLabels={columnLabels(selected)}
                virtualizeAbove={200}
                noRowsMessage={rowsLoading ? 'Loading rows…' : 'No rows.'}
                onScrollNearBottom={() => {
                  if (current && nextCursor && !rowsLoading && !exporting) {
                    void loadRows(current.view, nextCursor)
                  }
                }}
                rowActions={(gridRow, rowNumber) => {
                  const row = rowByKey.get(gridRow.id)
                  return row && current ? (
                    <button className="btn btn-sm btn-ghost" type="button" aria-label={`Show row ${rowNumber}`} disabled={exporting} onClick={() => void openDetail(current.view, row)}>
                      Show
                    </button>
                  ) : null
                }}
              />
              <div className="database-browser-paging">
                <span role="status" aria-live="polite">
                  {rows.length.toLocaleString()} row{rows.length === 1 ? '' : 's'} loaded
                  {nextCursor && current ? (rowsLoading ? ' · Loading more…' : ' · scroll for more') : ''}
                </span>
              </div>
              {detailError && <p className="settings-error-inline" role="alert">{detailError}</p>}
              {!onDetailSlotChange && openDetailNode}
            </>
          )}
        </div>
      </div>
    </section>
  )
}

/**
 * Where the live schema differed from this build's when the controller
 * started (schema drift). Drift never stops the controller; a start with
 * APEXLOAD_SCHEMA_REPAIR=1 re-creates what is marked repairable.
 */
function SchemaDriftStatus({ caps }: { caps: DatabaseBrowserCapabilities }) {
  const [showAll, setShowAll] = useState(false)
  const drift = useMemo(() => orderDrift(caps.drift ?? []), [caps.drift])
  if (drift.length === 0) return null
  const checked = caps.drift_checked_at ? new Date(caps.drift_checked_at) : undefined
  const asOf = checked && !Number.isNaN(checked.getTime())
    ? ` Checked when this controller started (${formatDateTime(caps.drift_checked_at)}); other replicas check for themselves.`
    : ''
  // A comparison that could not run is not a difference to fix: it is said
  // on its own, whenever there is one, so the list below is not read as
  // complete.
  const unverified = drift.filter(item => item.problem === 'unverified')
  const notCompared = unverified.length > 0 && (
    <p className="settings-notice">
      {unverified.length === drift.length ? 'The schema could not be compared with this build\'s: ' : 'Part of the schema could not be checked, so the list below may be incomplete: '}
      {unverified.map(item => item.detail).filter(Boolean).join('; ')}.{unverified.length === drift.length ? asOf : ''}
    </p>
  )
  if (unverified.length === drift.length) {
    return (
      <div className="database-browser-schema-status" aria-label="Schema status">
        {notCompared}
      </div>
    )
  }
  const listed = drift.filter(item => item.problem !== 'unverified')
  const differences = listed.length
  const shown = showAll ? listed : listed.slice(0, schemaStatusListLimit)
  const repairable = listed.filter(item => item.repairable).length
  return (
    <div className="database-browser-schema-status" aria-label="Schema status">
      {notCompared}
      <details>
        <summary>
          {differences} difference{differences === 1 ? '' : 's'} from this build's schema
          {repairable > 0 ? ` (${repairable} repairable)` : ''}
        </summary>
        <p className="settings-notice">
          The controller started anyway.{' '}
          {repairable > 0
            ? 'Start it once with APEXLOAD_SCHEMA_REPAIR=1 to re-create the repairable ones; the rest need a fix by hand.'
            : 'These need a fix by hand.'}
          {asOf}
        </p>
        <ul>
          {shown.map((item, index) => (
            <li key={`${item.kind}:${item.table ?? ''}:${item.name ?? ''}:${index}`}>
              {item.problem} {item.kind.replace('_', ' ')}{' '}
              {item.table || item.name ? <code>{[item.table, item.name].filter(Boolean).join('.')}</code> : null}
              {item.repairable ? ' (repairable)' : ''}
              {item.detail ? <small> {item.detail}</small> : null}
            </li>
          ))}
        </ul>
        {listed.length > shown.length && (
          <button type="button" className="btn btn-sm btn-secondary" onClick={() => setShowAll(true)}>
            {listed.length - shown.length} more
          </button>
        )}
      </details>
    </div>
  )
}
