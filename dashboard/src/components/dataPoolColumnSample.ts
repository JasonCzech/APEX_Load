import type { SharedDataPool, SharedDataPoolRow } from '../types/dataPools'
import { dataPoolColumns, isActiveDataPoolRow } from './linkedDatasetModel'

/** Rows read per page, the controller's page cap. */
const SAMPLE_PAGE_ROWS = 100
/** Pages read at most: enough to see the columns of a data pool's first 1,000 rows. */
const SAMPLE_MAX_PAGES = 10

type GetDataPool = (id: string, options: { limit: number; cursor?: string }) => Promise<{
  data_pool: SharedDataPool
  rows?: SharedDataPoolRow[]
  has_more?: boolean
  next_cursor?: string
}>

export interface DataPoolColumnSample {
  pool: SharedDataPool
  /** The declared columns, then the keys the active rows read carry: the columns runs read. */
  columns: string[]
  /** Every stored row was read, so a column not in `columns` is in no active row. */
  complete: boolean
  /** Stored rows read. */
  rowsRead: number
}

/**
 * Learns the columns runs read from a data pool: its declared list can lag
 * its rows, so it reads active rows page by page until every wanted column
 * (any spelling) is seen, the rows end, or 1,000 rows were read.
 */
export async function sampleDataPoolColumns(getDataPool: GetDataPool, poolId: string, wanted: string[] = []): Promise<DataPoolColumnSample> {
  const active: SharedDataPoolRow[] = []
  let pool: SharedDataPool | null = null
  let cursor = ''
  let rowsRead = 0
  for (let page = 0; page < SAMPLE_MAX_PAGES; page++) {
    const detail = await getDataPool(poolId, { limit: SAMPLE_PAGE_ROWS, cursor })
    pool = detail.data_pool
    const rows = detail.rows || []
    rowsRead += rows.length
    active.push(...rows.filter(isActiveDataPoolRow))
    const columns = dataPoolColumns(pool, active)
    const lower = new Set(columns.map(column => column.toLowerCase()))
    const done = !detail.has_more || !detail.next_cursor
    if (done) return { pool, columns, complete: true, rowsRead }
    if (wanted.length > 0 && wanted.every(column => lower.has(column.trim().toLowerCase()))) return { pool, columns, complete: false, rowsRead }
    cursor = detail.next_cursor!
  }
  return { pool: pool!, columns: dataPoolColumns(pool, active), complete: false, rowsRead }
}
