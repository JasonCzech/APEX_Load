import type { ScriptDataSource } from '../types/scripts'

/** The DSL type of a dataset backed by a live table. */
export const LIVE_TABLE_DATASET_TYPE = 'live_table'

/** A dataset that declares a live table: a run table or a project live table. */
export function isLiveTableDataset(source: Pick<ScriptDataSource, 'type'> | null | undefined): boolean {
  return (source?.type || '').trim().toLowerCase() === LIVE_TABLE_DATASET_TYPE
}

/** Whether a live table dataset links a project live table (else a table for each run). */
export function isProjectLiveTableDataset(source: Pick<ScriptDataSource, 'type' | 'live_table'> | null | undefined): boolean {
  return isLiveTableDataset(source) && (source?.live_table?.scope || '').trim().toLowerCase() === 'project'
}

/** One line saying where a live table dataset's rows come from. */
export function liveTableDatasetSubtitle(source: ScriptDataSource): string {
  if (isProjectLiveTableDataset(source)) {
    // The id decides whether a table is chosen; a name alone is a hint to choose it again.
    const table = (source.live_table?.project_table_name || '').trim()
    if ((source.live_table?.project_table_id || '').trim()) return table ? `Project live table ${table}` : 'Project live table'
    return table ? `Project live table ${table}, to choose again` : 'Project live table, not chosen yet'
  }
  const link = source.live_table || {}
  const start = (link.seed_policy || '').trim() === 'empty'
    ? 'starts empty'
    : (source.pool_id || '').trim() ? `seeded from ${(source.pool_name || '').trim() || 'a data pool'}`
      : (source.pool_name || '').trim() ? `seed data pool ${source.pool_name!.trim()} to choose again` : 'seed data pool not chosen yet'
  const end = link.end_mode === 'write_back' ? ', writes back when the run ends'
    : link.end_mode === 'save_as_new' ? ', saved as a new data pool when the run ends' : ''
  return `Live table for each run, ${start}${end}`
}
