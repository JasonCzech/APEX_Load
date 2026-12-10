import { createContext, useContext, useState } from 'react'
import { isSensitiveCredentialPreviewName } from './credentialPreviewPolicy'
import {
  effectiveColumnRowCounts,
  hasHeaderRow,
  parseDatasetPaste,
  resolveInlineDataDelimiter,
  summarizeColumnRowRange,
} from './inlineDataCodec'
import EmptyState from './ux/EmptyState'
import DataRowGrid, { type DataGridLabels, type DataGridPaste, type DataGridRow } from './ux/DataRowGrid'
import type { ScriptDataSource } from '../types/scripts'
import type { DataSourceHistory } from './scriptEditorState'
import {
  applyFocusedParameterDataEdit,
  focusedRawWidthWarning,
  formatDataSourceColumnLabel,
  formatDataSourceDelimiterLabel,
  mergeFocusedParameterData,
  stringifyFocusedParameterData,
} from './scriptEditorParameterDataModel'

type DataSourceConfig = ScriptDataSource

export interface ParameterDataCellDraftChange {
  sourceIndex: number
  rowIndex: number
  columnIndex: number
  value: string | null
}

export interface DatasetRawDraft {
  base: string
  value: string
  sourceBase?: string
}

interface ParameterDataCellDraftContextValue {
  onDraftChange: (change: ParameterDataCellDraftChange, ownerToken?: symbol) => void
  globalResetToken?: number
  resetTokens?: Record<number, number>
  getDatasetGeneration?: (sourceIndex: number) => number
  canCommitDatasetOnUnmount?: (sourceIndex: number, renderedSource: DataSourceConfig, renderedGeneration: number) => boolean
  getStagedDraftsForSource?: (sourceIndex: number, visibleColumnIndexes?: readonly number[], maxRowCount?: number) => Record<string, string>
}

const ParameterDataCellDraftContext = createContext<ParameterDataCellDraftContextValue | null>(null)

export function ParameterDataCellDraftProvider({
  onDraftChange,
  globalResetToken,
  resetTokens,
  getDatasetGeneration,
  canCommitDatasetOnUnmount,
  getStagedDraftsForSource,
  children,
}: {
  onDraftChange: (change: ParameterDataCellDraftChange, ownerToken?: symbol) => void
  globalResetToken?: number
  resetTokens?: Record<number, number>
  getDatasetGeneration?: (sourceIndex: number) => number
  canCommitDatasetOnUnmount?: (sourceIndex: number, renderedSource: DataSourceConfig, renderedGeneration: number) => boolean
  getStagedDraftsForSource?: (sourceIndex: number, visibleColumnIndexes?: readonly number[], maxRowCount?: number) => Record<string, string>
  children: React.ReactNode
}) {
  return (
    <ParameterDataCellDraftContext.Provider value={{ onDraftChange, globalResetToken, resetTokens, getDatasetGeneration, canCommitDatasetOnUnmount, getStagedDraftsForSource }}>
      {children}
    </ParameterDataCellDraftContext.Provider>
  )
}

export interface ParameterDataEditorProps {
  highlightedColumnIndexes?: number[]
  dataEditorMode: 'grid' | 'raw'
  focusedColumnIndexes?: number[]
  history?: DataSourceHistory
  index: number
  onAddDataColumn: (idx: number) => void
  onAddDataRow: (idx: number, focusedColumnIndexes?: number[]) => void
  onApplyDedupeHeaders: (idx: number) => void
  onApplyFillHeaders: (idx: number) => void
  onApplyNormalizeRows: (idx: number) => void
  onAutoFixDataSource: (idx: number) => void
  onExportDataSourceFile: (source: DataSourceConfig, idx: number) => void
  onImportDataSourceFile: (idx: number, file: File | null) => void
  onPasteDataCells?: (idx: number, paste: DataGridPaste, focusedColumnIndexes?: number[]) => Promise<boolean | string | void> | boolean | string | void
  onRedoDataSource: (idx: number) => boolean | void
  onRemoveDataColumn: (idx: number, colIdx: number) => void
  onRemoveDataRow: (idx: number, rowIdx: number, focusedColumnIndexes?: number[]) => boolean | void
  onToggleDataEditorMode: (idx: number) => void
  onUndoDataSource: (idx: number) => boolean | void
  onUpdateDataCell: (idx: number, rowIdx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataColumnName: (idx: number, colIdx: number, value: string) => Promise<boolean | string | void> | boolean | string | void
  onUpdateDataSource: (idx: number, field: keyof DataSourceConfig, value: unknown, trackHistory?: boolean) => void
  onReplaceDataSource?: (idx: number, next: DataSourceConfig, trackHistory?: boolean, validationError?: string) => void
  parsed: { columns: string[]; rows: string[][] }
  rawDraft?: DatasetRawDraft | null
  onRawDraftChange?: (draft: DatasetRawDraft | null) => void
  selectedParameterName?: string
  selectedParameterNames?: string[]
  showHeaderTitle?: boolean
  source: DataSourceConfig
  summary: { rows: number; columns: number }
  warnings: string[]
  /** Show the dataset without edit controls or grid edit callbacks (Debug). */
  readOnly?: boolean
}

export function ParameterDataEditor({
  highlightedColumnIndexes = [],
  dataEditorMode,
  focusedColumnIndexes,
  history,
  index,
  onAddDataColumn,
  onAddDataRow,
  onApplyDedupeHeaders,
  onApplyFillHeaders,
  onApplyNormalizeRows,
  onAutoFixDataSource,
  onExportDataSourceFile,
  onImportDataSourceFile,
  onPasteDataCells,
  onRedoDataSource,
  onRemoveDataColumn,
  onRemoveDataRow,
  onToggleDataEditorMode,
  onUndoDataSource,
  onUpdateDataCell,
  onUpdateDataColumnName,
  onUpdateDataSource,
  onReplaceDataSource,
  parsed,
  rawDraft,
  onRawDraftChange,
  selectedParameterName,
  selectedParameterNames,
  showHeaderTitle = true,
  source,
  summary,
  warnings,
  readOnly = false,
}: ParameterDataEditorProps) {
  const cellDraftContext = useContext(ParameterDataCellDraftContext)
  const onDataCellDraftChange = cellDraftContext?.onDraftChange ?? null
  const [jumpRow, setJumpRow] = useState('1')
  const [scrollRequest, setScrollRequest] = useState<{ row: number; token: number } | null>(null)
  const [gridResetToken, setGridResetToken] = useState(0)
  const [ownerToken] = useState(() => Symbol())
  const effectiveGridResetToken = (cellDraftContext?.globalResetToken ?? 0) + (cellDraftContext?.resetTokens?.[index] ?? 0) + gridResetToken
  const renderedDatasetGeneration = cellDraftContext?.getDatasetGeneration?.(index) ?? 0
  const [showSensitive, setShowSensitive] = useState(false)
  const [internalRawDraft, setInternalRawDraft] = useState<DatasetRawDraft | null>(null)
  const sourceLabel = source.name || `Source ${index + 1}`
  const isFocusedParameterView = Boolean(focusedColumnIndexes?.length)
  const focusedParameterLabel = selectedParameterNames?.length
    ? selectedParameterNames.join(', ')
    : selectedParameterName || 'Selected parameter'
  const focusedDataTitle = selectedParameterNames && selectedParameterNames.length > 1
    ? `${sourceLabel} parameter data`
    : `${focusedParameterLabel} data`
  const visibleColumnIndexes = isFocusedParameterView
    ? (focusedColumnIndexes || []).filter(colIdx => colIdx >= 0 && colIdx < parsed.columns.length)
    : parsed.columns.map((_, colIdx) => colIdx)
  const sensitiveColumns = visibleColumnIndexes
    .filter(colIdx => isSensitiveCredentialPreviewName(parsed.columns[colIdx]))
    .map(String)
  const hasSensitiveColumns = sensitiveColumns.length > 0
  const focusedRawData = isFocusedParameterView
    ? stringifyFocusedParameterData(source, parsed, visibleColumnIndexes)
    : source.inline_data || ''
  const sourceRawData = source.inline_data || ''
  const activeRawDraft = onRawDraftChange ? (rawDraft ?? null) : internalRawDraft
  const setRawDraft = (next: DatasetRawDraft | null) => {
    if (onRawDraftChange) onRawDraftChange(next)
    else setInternalRawDraft(next)
  }
  const rawValue = activeRawDraft?.base === focusedRawData ? activeRawDraft.value : focusedRawData
  const focusedWidthProblem = isFocusedParameterView && dataEditorMode === 'raw'
    ? focusedRawWidthWarning(source, visibleColumnIndexes.length, rawValue, parsed.columns, visibleColumnIndexes)
    : ''
  const effectiveWarnings = focusedWidthProblem ? [...warnings, focusedWidthProblem] : warnings
  const updateRawData = (value: string) => {
    if (isFocusedParameterView) {
      const widthProblem = focusedRawWidthWarning(source, visibleColumnIndexes.length, value, parsed.columns, visibleColumnIndexes)
      if (onReplaceDataSource) {
        const nextSource = applyFocusedParameterDataEdit(source, parsed, visibleColumnIndexes, value)
        if (widthProblem) onReplaceDataSource(index, nextSource, true, widthProblem)
        else onReplaceDataSource(index, nextSource, true)
        return
      }
      if (widthProblem) return
    }
    onUpdateDataSource(
      index,
      'inline_data',
      isFocusedParameterView ? mergeFocusedParameterData(source, parsed, visibleColumnIndexes, value) : value,
      true,
    )
  }

  const columnLimits = effectiveColumnRowCounts(source, parsed)
  const columnRange = summarizeColumnRowRange(source)
  const gridRowCount = isFocusedParameterView
    ? visibleColumnIndexes.reduce((max, colIdx) => Math.max(max, columnLimits[colIdx] ?? 0), 0)
    : source.column_row_counts
      ? columnRange.max
      : parsed.rows.length
  const gridColumns = visibleColumnIndexes.map(String)
  const gridColumnLabels = Object.fromEntries(
    visibleColumnIndexes.map(colIdx => [String(colIdx), parsed.columns[colIdx] ?? '']),
  )
  const gridRows: DataGridRow[] = parsed.rows.slice(0, gridRowCount).map((row, rowIdx) => {
    const values: Record<string, string> = {}
    for (const colIdx of visibleColumnIndexes) {
      if (rowIdx < (columnLimits[colIdx] ?? parsed.rows.length)) {
        values[String(colIdx)] = row[colIdx] ?? ''
      }
    }
    return { id: String(rowIdx), values }
  })
  const effectiveRowTotal = isFocusedParameterView ? gridRowCount : source.column_row_counts ? columnRange.max : summary.rows
  const rowsMetaLabel = !isFocusedParameterView && columnRange.jagged
    ? `${columnRange.min}–${columnRange.max} rows`
    : `${effectiveRowTotal} row${effectiveRowTotal === 1 ? '' : 's'}`
  const colTotal = visibleColumnIndexes.length || summary.columns
  const highlightedColumns = highlightedColumnIndexes
    .filter(colIdx => visibleColumnIndexes.includes(colIdx))
    .map(String)
  const maskedColumns = showSensitive ? [] : sensitiveColumns
  const gridLabels: DataGridLabels = {
    search: `Search rows for ${sourceLabel}`,
    filterColumn: `Filter column for ${sourceLabel}`,
    columnName: column => `Column ${Number(column) + 1} name for ${sourceLabel}`,
    cell: (columnLabel, rowNumber) => `Row ${rowNumber}, ${columnLabel} for ${sourceLabel}`,
  }

  return (
    <div className="parameter-editor">
      <div className="parameter-editor-header">
        {showHeaderTitle && <strong>{isFocusedParameterView ? focusedDataTitle : sourceLabel}</strong>}
        <div className="parameter-editor-meta">
          <span className="cell-mono">
            {rowsMetaLabel} · {colTotal} {isFocusedParameterView ? 'selected ' : ''}column{colTotal === 1 ? '' : 's'} · {formatDataSourceDelimiterLabel(source)}
          </span>
          <div className="parameter-editor-controls">
            {!readOnly && (
              <>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  disabled={!history?.past?.length}
                  onClick={() => {
                    if (onUndoDataSource(index) !== false) {
                      setGridResetToken(token => token + 1)
                    }
                  }}
                >
                  Undo
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  disabled={!history?.future?.length}
                  onClick={() => {
                    if (onRedoDataSource(index) !== false) {
                      setGridResetToken(token => token + 1)
                    }
                  }}
                >
                  Redo
                </button>
              </>
            )}
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => onToggleDataEditorMode(index)}>
              {dataEditorMode === 'grid' ? 'Raw mode' : 'Grid mode'}
            </button>
            {!readOnly && (
              <label className="btn btn-sm btn-ghost file-btn">
                Import
                <input
                  type="file"
                  accept=".csv,.dat,.txt"
                  onChange={e => {
                    const file = e.target.files?.[0] || null
                    onImportDataSourceFile(index, file)
                    e.currentTarget.value = ''
                  }}
                />
              </label>
            )}
            {!isFocusedParameterView && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => onExportDataSourceFile(source, index)}>Export</button>
            )}
          </div>
        </div>
      </div>
      {hasSensitiveColumns && <label className="checkbox-label"><input type="checkbox" aria-label="Reveal sensitive columns" checked={showSensitive} onChange={event => setShowSensitive(event.target.checked)} />Reveal sensitive columns (exports include source values)</label>}
      {effectiveWarnings.length > 0 && (
        <div className="parameter-validation">
          <div className="parameter-validation-header">
            <strong>Data warnings</strong>
            {!readOnly && !isFocusedParameterView && (
              <div className="parameter-validation-actions">
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onApplyFillHeaders(index)}>Fill headers</button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onApplyDedupeHeaders(index)}>Deduplicate</button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onApplyNormalizeRows(index)}>Normalize rows</button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => onAutoFixDataSource(index)}>Auto-fix all</button>
              </div>
            )}
          </div>
          {effectiveWarnings.map((warning, warningIdx) => (
            <div key={`${index}-warn-${warningIdx}`} className="parameter-validation-item">{warning}</div>
          ))}
        </div>
      )}
      {dataEditorMode === 'raw' && hasSensitiveColumns && !showSensitive ? <p>Reveal sensitive columns to edit the raw source.</p> : dataEditorMode === 'grid' ? (
        <div className="parameter-grid-wrap" data-table-pagination="off">
          <div className="parameter-grid-actions">
            <div className="parameter-grid-action-buttons">
              <label>Go to row <input aria-label={`Go to row for ${sourceLabel}`} type="number" min="1" max={gridRowCount} value={jumpRow} onChange={event => setJumpRow(event.target.value)} /></label>
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                disabled={!gridRowCount}
                onClick={() => {
                  const position = Math.max(0, Math.min(gridRowCount - 1, Math.trunc(Number(jumpRow) || 1) - 1))
                  setScrollRequest(current => ({ row: position, token: (current?.token ?? 0) + 1 }))
                }}
              >
                Go
              </button>
              {!readOnly && (
                <>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => (isFocusedParameterView ? onAddDataRow(index, visibleColumnIndexes) : onAddDataRow(index))}
                  >
                    + Row
                  </button>
                  {!isFocusedParameterView && (
                    <button type="button" className="btn btn-sm btn-ghost" onClick={() => onAddDataColumn(index)}>+ Column</button>
                  )}
                </>
              )}
            </div>
          </div>
          <DataRowGrid
            label={`${sourceLabel} dataset`}
            columns={gridColumns}
            columnLabels={gridColumnLabels}
            rows={gridRows}
            initialDrafts={cellDraftContext?.getStagedDraftsForSource?.(index, visibleColumnIndexes, gridRowCount)}
            searchable
            sortable
            virtualizeAbove={50}
            hideUnfilteredRowCount
            scrollRequest={scrollRequest}
            resetToken={effectiveGridResetToken}
            shouldCommitOnUnmount={cellDraftContext?.canCommitDatasetOnUnmount
              ? () => cellDraftContext.canCommitDatasetOnUnmount!(index, source, renderedDatasetGeneration)
              : undefined}
            fillPane
            maskedColumns={maskedColumns}
            highlightedColumns={highlightedColumns}
            labels={gridLabels}
            parsePaste={text => parseDatasetPaste(text, resolveInlineDataDelimiter(source))}
            onRenameColumn={readOnly || isFocusedParameterView ? undefined : (column, name) => {
              const colIdx = Number(column)
              return Number.isInteger(colIdx) ? onUpdateDataColumnName(index, colIdx, name) : false
            }}
            onCellCommit={readOnly ? undefined : (row, column, value) => {
              if (cellDraftContext?.canCommitDatasetOnUnmount && !cellDraftContext.canCommitDatasetOnUnmount(index, source, renderedDatasetGeneration)) {
                return false
              }
              const rowIdx = Number(row.id)
              const colIdx = Number(column)
              return Number.isInteger(rowIdx) && Number.isInteger(colIdx) ? onUpdateDataCell(index, rowIdx, colIdx, value) : false
            }}
            onCellDraftChange={readOnly || !onDataCellDraftChange ? undefined : (row, column, value) => {
              const rowIdx = Number(row.id)
              const colIdx = Number(column)
              if (Number.isInteger(rowIdx) && Number.isInteger(colIdx)) {
                onDataCellDraftChange({ sourceIndex: index, rowIndex: rowIdx, columnIndex: colIdx, value }, ownerToken)
              }
            }}
            onPasteCells={readOnly || !onPasteDataCells ? undefined : paste => (
              isFocusedParameterView ? onPasteDataCells(index, paste, visibleColumnIndexes) : onPasteDataCells(index, paste)
            )}
            rowActions={readOnly ? undefined : row => {
              const rowIdx = Number(row.id)
              return (
                <button
                  type="button"
                  className="btn-icon danger"
                  onClick={() => {
                    if ((isFocusedParameterView ? onRemoveDataRow(index, rowIdx, visibleColumnIndexes) : onRemoveDataRow(index, rowIdx)) !== false) {
                      setGridResetToken(token => token + 1)
                    }
                  }}
                  title="Remove row"
                  aria-label={`Remove row ${rowIdx + 1}`}
                >
                  ✕
                </button>
              )
            }}
            columnActions={readOnly || isFocusedParameterView ? undefined : column => {
              const colIdx = Number(column)
              const columnLabel = formatDataSourceColumnLabel(parsed.columns[colIdx], colIdx)
              return (
                <button
                  type="button"
                  className="btn-icon danger"
                  onClick={() => onRemoveDataColumn(index, colIdx)}
                  title="Remove column"
                  aria-label={`Remove column ${columnLabel}`}
                >
                  ✕
                </button>
              )
            }}
            noRowsMessage={<EmptyState compact title="No rows yet." hint="Use + Row to add the first record." />}
          />
          {!readOnly && (
            <p className="data-grid-hint">Paste a spreadsheet block into any cell to fill right and down.</p>
          )}
        </div>
      ) : (
        <div className="parameter-raw-editor">
          {readOnly ? (
            <p>Raw view of the dataset. Editing is off while debugging.</p>
          ) : (
            <p>
              Raw changes stay in this editor until reviewed.
              {onRawDraftChange ? ' Unreviewed edits stay available across dataset switches until this workspace closes.' : ''}
            </p>
          )}
          <textarea
            aria-label={`Raw data for ${sourceLabel}`}
            readOnly={readOnly}
            value={rawValue}
            onChange={e => {
              if (readOnly) return
              setRawDraft(e.target.value === focusedRawData ? null : { base: focusedRawData, value: e.target.value, sourceBase: sourceRawData })
            }}
            placeholder={hasHeaderRow(source) ? 'username,password\nalice,pass1\nbob,pass2' : 'alice,pass1\nbob,pass2'}
            spellCheck={false}
          />
          {!readOnly && (
            <>
              <button type="button" className="btn btn-secondary" disabled={rawValue === focusedRawData || (!onReplaceDataSource && Boolean(focusedWidthProblem))} onClick={() => updateRawData(rawValue)}>Review raw changes</button>
              <button type="button" className="btn btn-ghost" disabled={rawValue === focusedRawData} onClick={() => setRawDraft(null)}>Discard raw changes</button>
            </>
          )}
        </div>
      )}
    </div>
  )
}
