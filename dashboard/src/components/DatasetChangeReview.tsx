import type { ScriptDataSource } from '../types/scripts'
import ModalDialog from './ux/ModalDialog'
import { effectiveColumnRowCounts, summarizeColumnRowRange } from './inlineDataCodec'
import { parseInlineData, validateInlineData } from './scriptEditorUtils'

export interface DatasetChange {
  index: number
  before: ScriptDataSource
  after: ScriptDataSource
  title: string
  validationError?: string
}

function formatRowSummary(source: ScriptDataSource, totalRows: number): string {
  const range = summarizeColumnRowRange(source)
  return range.jagged ? `${range.min}–${range.max}` : String(source.column_row_counts ? range.max : totalRows)
}

function formatColumnRowBreakdown(source: ScriptDataSource, parsed: { columns: string[]; rows: string[][] }): string {
  if (parsed.columns.length === 0) return '—'
  const counts = effectiveColumnRowCounts(source, parsed)
  return parsed.columns.map((col, idx) => `${col}: ${counts[idx] ?? parsed.rows.length}`).join(', ')
}

export function DatasetChangeReview({ change, affected, error, onApply, onCancel }: { change: DatasetChange; affected: string[]; error: string; onApply: () => void; onCancel: () => void }) {
  const before = parseInlineData(change.before)
  const after = parseInlineData(change.after)
  const warnings = validateInlineData(change.after)
  const shortened = before.rows.filter((row, index) => row.length > (after.rows[index]?.length ?? 0)).length
  const showColumnRowBreakdown = Boolean(change.before.column_row_counts || change.after.column_row_counts)
  const effectiveError = error || change.validationError || ''
  return (
    <ModalDialog
      open
      title={change.title}
      ariaLabel="Review dataset change"
      headerTag="h3"
      size="md"
      onClose={onCancel}
      footer={(
        <>
          <button type="button" className="btn btn-secondary" onClick={onCancel}>Cancel</button>
          <button type="button" className="btn btn-primary" disabled={Boolean(effectiveError)} onClick={onApply}>Apply dataset change</button>
        </>
      )}
    >
      <p>Dataset: <strong>{change.before.name}</strong>. Used by {affected.length} parameter{affected.length === 1 ? '' : 's'}: {affected.join(', ') || 'none'}.</p>
      <table data-table-pagination="off"><thead><tr><th>Property</th><th>Before</th><th>After</th></tr></thead><tbody>
        <tr><th>Rows</th><td>{formatRowSummary(change.before, before.rows.length)}</td><td>{formatRowSummary(change.after, after.rows.length)}</td></tr>
        {showColumnRowBreakdown && <tr><th>Column rows</th><td>{formatColumnRowBreakdown(change.before, before)}</td><td>{formatColumnRowBreakdown(change.after, after)}</td></tr>}
        <tr><th>Columns</th><td>{before.columns.join(', ')}</td><td>{after.columns.join(', ')}</td></tr>
      </tbody></table>
      {shortened > 0 && <p role="alert">{shortened} existing rows will lose cells or be replaced with shorter rows. Review the source before applying.</p>}
      {warnings.length > 0 && <ul>{warnings.map(warning => <li key={warning}>{warning}</li>)}</ul>}
      {effectiveError && <p role="alert">{effectiveError}</p>}
      <p>This changes the draft. Save script persists it; Undo structural edit restores the previous dataset.</p>
    </ModalDialog>
  )
}
