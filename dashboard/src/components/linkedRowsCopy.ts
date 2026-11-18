import type { SharedDataPool, SharedDataPoolRow } from '../types/dataPools'
import type { ScriptDataSource } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { dataPoolColumns, isActiveDataPoolRow, sameDataset } from './linkedDatasetModel'
import { rowsToCSV } from './ux/dataRowGridModel'
import { groupThousands } from '../utils/numberFormat'

/** The most a dataset copied into a script may hold, as the editor's own file import allows. */
export const COPY_INTO_SCRIPT_MAX_BYTES = 8 * 1024 * 1024
const COPY_PAGE_ROWS = 100

type PageReader = (id: string, page: { limit: number; cursor: string }) => Promise<{ data_pool: SharedDataPool; rows?: SharedDataPoolRow[]; has_more?: boolean; next_cursor?: string }>

export type CopyRead =
  | { kind: 'rows'; text: string; rows: number }
  | { kind: 'too-large' }
  | { kind: 'empty' }
  /** keepGoing answered false: the editor moved on. */
  | { kind: 'stopped' }

/**
 * Reads every active row of a data pool page by page, as a test would copy
 * them, into a CSV the script can hold. Loaded only when a copy starts.
 */
export async function readLinkedRowsForCopy(getDataPool: PageReader, poolId: string, keepGoing: () => boolean, noCursor: string): Promise<CopyRead> {
  const encoder = new TextEncoder()
  const active: Array<Record<string, string>> = []
  let bytes = 0
  let pool: SharedDataPool | null = null
  let cursor = ''
  for (;;) {
    const page = await getDataPool(poolId, { limit: COPY_PAGE_ROWS, cursor })
    if (!keepGoing()) return { kind: 'stopped' }
    pool = page.data_pool
    for (const row of page.rows || []) {
      if (!isActiveDataPoolRow(row)) continue
      const data = row.data || {}
      // A running estimate stops early; the file itself is measured below.
      bytes += Object.values(data).reduce((size, value) => size + encoder.encode(value).length + 1, 1)
      if (bytes > COPY_INTO_SCRIPT_MAX_BYTES) return { kind: 'too-large' }
      active.push(data)
    }
    if (!page.has_more) break
    // More rows with no way to ask for them: stop rather than copy part of the data pool.
    if (!page.next_cursor) throw new Error(noCursor)
    cursor = page.next_cursor
  }
  if (active.length === 0) return { kind: 'empty' }
  const text = rowsToCSV(dataPoolColumns(pool, active.map(data => ({ data }))), active)
  if (encoder.encode(text).length > COPY_INTO_SCRIPT_MAX_BYTES) return { kind: 'too-large' }
  return { kind: 'rows', text, rows: active.length }
}

const namedPool = (source: Pick<ScriptDataSource, 'pool_name'>) => {
  const name = (source.pool_name || '').trim()
  return name ? `the data pool ${name}` : 'the data pool'
}
const NamedPool = (source: Pick<ScriptDataSource, 'pool_name'>) => `T${namedPool(source).slice(1)}`

/**
 * Copies a link's data pool rows into the script in place of the link, when
 * the copy still lands where the author is: the same script, editable, no
 * Source edits waiting. The dataset is found by identity, wherever it is now,
 * and keeps the link's strategy as it is now.
 */
export async function copyLinkedRowsIntoScript(ctx: {
  index: number
  source: ScriptDataSource
  startedIn: string
  getDataPool: PageReader
  blocked: (prefix?: string) => boolean
  replaceWithLink: (index: number, expected: ScriptDataSource, source: ScriptDataSource, message: string, changedMessage?: string, navigate?: boolean) => boolean
  onError: (message: string) => void
  scope: () => string
  mounted: () => boolean
  readOnly: () => boolean
  sources: () => ScriptDataSource[]
}): Promise<void> {
  const { source } = ctx
  // The editor moved on (another script, or this new script was saved under its id): say the copy stopped.
  const movedOn = () => {
    if (ctx.scope() === ctx.startedIn) return false
    if (ctx.mounted()) ctx.onError(`Copying the rows of ${namedPool(source)} into ${source.name} stopped: the editor now shows a different script, or this script was saved meanwhile. Copy the rows again.`)
    return true
  }
  try {
    const read = await readLinkedRowsForCopy(ctx.getDataPool, source.pool_id || '', () => ctx.mounted() && !movedOn(), `${NamedPool(source)} did not say how to read its next rows. Try again.`)
    if (read.kind === 'stopped') return
    if (read.kind === 'too-large') {
      ctx.onError(`${NamedPool(source)} is too large to copy into a script (limit 8 MB). Keep the link, or export it from Test data.`)
      return
    }
    if (read.kind === 'empty') {
      ctx.onError(`${NamedPool(source)} has no active rows to copy. Keep the link, or add rows in Test data.`)
      return
    }
    if (movedOn()) return
    if (ctx.readOnly()) {
      ctx.onError(`The rows of ${namedPool(source)} were not copied: this view is read-only now (a debug session). Copy them again in Author.`)
      return
    }
    if (ctx.blocked(`The rows of ${namedPool(source)} were not copied: `)) return
    const sources = ctx.sources()
    const at = sources.findIndex(existing => sameDataset(existing, source))
    const now = at >= 0 ? sources[at] : undefined
    // rowsToCSV writes commas; state it so the server never guesses tab from
    // values that contain tabs.
    const copy: ScriptDataSource = { name: source.name, type: 'csv', strategy: now?.strategy || source.strategy || 'sequential', first_row_header: true, delimiter: ',', inline_data: read.text }
    ctx.replaceWithLink(at >= 0 ? at : ctx.index, source, copy, `Copied ${groupThousands(read.rows)} row${read.rows === 1 ? '' : 's'} of ${namedPool(source)} into ${source.name}. Undo structural edit links it again.`, undefined, false)
  } catch (error) {
    // A copy from a script the editor no longer shows reports only that it stopped.
    if (!ctx.mounted() || movedOn()) return
    const conflict = typeof error === 'object' && error !== null && (error as { status?: unknown }).status === 409
    ctx.onError(conflict ? `${NamedPool(source)} changed while its rows were being read. Try again.` : getErrorMessage(error, 'Could not copy the data pool\'s rows.'))
  }
}
