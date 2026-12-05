// A dataset's rows, read-only and loaded only once opened: a script file's
// rows parse in the browser; a data pool's rows page, search and sort on the
// server. Live tables and names nothing supplies have no rows to show.
import { useMemo, useState } from 'react'
import DataRowGrid, { type DataGridRow, type GridSort } from '../ux/DataRowGrid'
import Notice from '../ux/Notice'
import LoadingState from '../ux/LoadingState'
import { isDelimitedDataSource, parseInlineData } from '../inlineDataCodec'
import { isActiveDataPoolRowStatus } from '../dataPoolRowStatus'
import type { ScenarioDatasetRow } from './scenarioDataModel'
import { DATA_POOL_ROW_SEARCH_LIMIT, useDataPoolRowPages } from './useDataPoolRowPages'

const formatCount = (count: number) => count.toLocaleString()

function FileRows({ row }: { row: ScenarioDatasetRow }) {
  const source = row.scriptSource
  const parsed = useMemo(() => {
    if (!source || !isDelimitedDataSource(source) || !source.inline_data) return null
    try {
      return parseInlineData(source)
    } catch {
      return null
    }
  }, [source])
  if (!parsed || parsed.rows.length === 0) {
    const note = parsed || (source && isDelimitedDataSource(source))
      ? 'This file has no rows stored in the script.'
      : 'Rows are not shown for this file type. Open it in the script editor.'
    return <p className="scenario-data-rows-note">{note}</p>
  }
  const gridRows: DataGridRow[] = parsed.rows.map((cells, index) => ({
    id: String(index),
    values: Object.fromEntries(parsed.columns.map((column, columnIndex) => [column, cells[columnIndex] ?? ''])),
  }))
  return (
    <DataRowGrid
      label={`Rows of ${row.name}`}
      columns={parsed.columns}
      rows={gridRows}
      searchable
      sortable
      virtualizeAbove={200}
      labels={{ search: `Search rows of ${row.name}` }}
    />
  )
}

function PoolRows({ row, refreshKey }: { row: ScenarioDatasetRow; refreshKey?: number | string }) {
  const pages = useDataPoolRowPages(row.poolId, { enabled: Boolean(row.poolId), refreshKey })
  const columns = useMemo(() => {
    const listed = row.pool?.columns?.filter(Boolean) ?? []
    const out = [...listed]
    for (const item of pages.rows) for (const key of Object.keys(item.data || {})) if (!out.includes(key)) out.push(key)
    return out
  }, [pages.rows, row.pool?.columns])
  const gridRows: DataGridRow[] = pages.rows.map(item => ({
    id: item.id,
    values: item.data || {},
    ...(isActiveDataPoolRowStatus(item.status) ? {} : { status: `${item.status}, skipped by runs` }),
  }))
  const sort: GridSort | null = pages.sort ? { column: pages.sort.column, direction: pages.sort.order } : null
  const searching = pages.search.trim() !== ''

  if (pages.forbidden) return <Notice tone="warning">You do not have permission to view this data pool's rows.</Notice>
  return (
    <div className="scenario-data-pool-rows">
      <label className="scenario-data-rows-search">
        <span>Search rows of {row.name}</span>
        <input
          type="search"
          autoComplete="off"
          value={pages.search}
          maxLength={DATA_POOL_ROW_SEARCH_LIMIT}
          onChange={event => pages.setSearch(event.target.value)}
        />
      </label>
      {pages.error && (
        <Notice tone="error" action={<button type="button" className="btn btn-sm btn-secondary" onClick={pages.retry}>Retry</button>}>
          {pages.error}
        </Notice>
      )}
      {pages.notice && <Notice tone="info">{pages.notice}</Notice>}
      {pages.loading && pages.rows.length === 0 ? <LoadingState what="rows" inline /> : (
        pages.total === 0 && !pages.error
          ? <p className="scenario-data-rows-note">{searching ? 'No rows match.' : 'This data pool has no rows.'}</p>
          : <>
              {pages.total !== null && (
                <p className="scenario-data-rows-caption" role="status">
                  {searching
                    ? `Showing ${formatCount(pages.rows.length)} of ${formatCount(pages.total)} matching rows (${formatCount(pages.unfilteredTotal ?? pages.total)} in the data pool).`
                    : `Showing ${formatCount(pages.rows.length)} of ${formatCount(pages.total)} rows.`}
                </p>
              )}
              <DataRowGrid
                label={`Rows of ${row.name}`}
                columns={columns}
                rows={gridRows}
                virtualizeAbove={200}
                sort={sort}
                onSortChange={next => pages.setSort(next ? { column: next.column, order: next.direction } : null)}
                onScrollNearBottom={pages.hasMore ? pages.loadMore : undefined}
              />
              {pages.loadingMore && <LoadingState what="more rows" inline />}
            </>
      )}
    </div>
  )
}

/** A native disclosure, closed by default; nothing loads until it first opens. */
export default function ScenarioDatasetRows({ row, refreshKey }: { row: ScenarioDatasetRow; refreshKey?: number | string }) {
  const [opened, setOpened] = useState(false)
  if (row.kind !== 'script_file' && row.kind !== 'data_pool') return null
  if (row.kind === 'data_pool' && (!row.poolId || row.poolUnavailable)) return null
  const summary = row.rowCount !== null
    ? `Rows (${formatCount(row.rowCount)}) — values may contain sensitive test data`
    : 'Rows — values may contain sensitive test data'
  return (
    <details className="scenario-data-rows" onToggle={event => { if (event.currentTarget.open) setOpened(true) }}>
      <summary>{summary}</summary>
      {opened && (row.kind === 'script_file' ? <FileRows row={row} /> : <PoolRows row={row} refreshKey={refreshKey} />)}
    </details>
  )
}
