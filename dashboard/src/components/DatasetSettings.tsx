import { useEffect, useState } from 'react'
import type { ScriptDataSource } from '../types/scripts'
import { useDslParameterCatalog } from './dslParameterCatalog'
import { hasHeaderRow, isDelimitedDataSource, resolveInlineDataDelimiter } from './inlineDataCodec'
import {
  customDelimiterError,
  getDataSourceDelimiterChoice,
  getDataSourceDelimiterValue,
  type DataSourceDelimiterChoice,
} from './scriptEditorParameterDataModel'

const DATA_ROW_STRATEGY_HELP: Record<string, string> = {
  sequential: 'Reads rows in order per virtual user and wraps around at the end for {{data.<name>.<column>}} references.',
  random: 'Picks a row at random on each {{data.<name>.<column>}} read.',
  unique: 'Each VUser keeps one row for the whole run for {{data.<name>.<column>}} references. Rows repeat when VUsers outnumber rows.',
  pop: 'Consumes each row once across all virtual users for {{data.<name>.<column>}} references and stops once rows are exhausted.',
}

const STRATEGY_OPTION_LABELS: Record<string, string> = {
  sequential: 'Sequential',
  random: 'Random',
  unique: 'Unique',
  pop: 'Take once',
}

function fileInlineByteSize(source: ScriptDataSource): number | null {
  if (!source.inline_data) return null
  if ((source.encoding || 'text').trim().toLowerCase() === 'base64') {
    const clean = source.inline_data.replace(/\s+/g, '')
    if (!clean) return 0
    const padding = clean.endsWith('==') ? 2 : clean.endsWith('=') ? 1 : 0
    return Math.max(0, Math.floor((clean.length * 3) / 4) - padding)
  }
  return new TextEncoder().encode(source.inline_data).length
}

function formatInlineByteSize(bytes: number | null): string {
  if (bytes === null) return 'Not embedded'
  if (bytes < 1024) return `${bytes} bytes`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`
}

export interface DatasetSettingsProps {
  index: number
  source: ScriptDataSource
  readOnly?: boolean
  onUpdateDataSource: (idx: number, field: keyof ScriptDataSource, value: unknown, trackHistory?: boolean) => void
}

export default function DatasetSettings({ index, source, readOnly = false, onUpdateDataSource }: DatasetSettingsProps) {
  const { catalog } = useDslParameterCatalog()
  const sourceLabel = source.name || `Dataset ${index + 1}`
  const sourceType = (source.type || 'csv').trim().toLowerCase() || 'csv'
  const delimited = isDelimitedDataSource(source)
  const storedChoice = getDataSourceDelimiterChoice(source)
  const [customSelected, setCustomSelected] = useState(storedChoice === 'custom')
  const [customDraft, setCustomDraft] = useState(storedChoice === 'custom' ? (source.delimiter || '') : '')
  const [columnsDraft, setColumnsDraft] = useState(() => (source.columns || []).join(', '))

  useEffect(() => {
    setCustomSelected(storedChoice === 'custom')
    setCustomDraft(storedChoice === 'custom' ? (source.delimiter || '') : '')
  }, [index, storedChoice, source.delimiter])

  useEffect(() => {
    setColumnsDraft((source.columns || []).join(', '))
  }, [index, source.columns])

  const fieldMeta = (name: string) => catalog.data_source_fields.find(field => field.name === name)
  const applies = (name: string) => {
    const entry = fieldMeta(name)
    return !entry?.types?.length || entry.types.includes(sourceType)
  }
  const fieldOptions = (name: string, fallback: string[]) => {
    const entry = fieldMeta(name)
    return entry?.options?.length ? entry.options : fallback
  }

  const effectiveChoice: DataSourceDelimiterChoice = customSelected ? 'custom' : storedChoice
  const customError = effectiveChoice === 'custom' ? customDelimiterError(customDraft) : ''
  const strategy = (source.strategy || 'sequential').trim().toLowerCase() || 'sequential'
  const strategyLabel = fieldMeta('strategy')?.label || 'Row strategy'
  const headerChecked = hasHeaderRow(source)
  const fileSizeText = sourceType === 'file' ? formatInlineByteSize(fileInlineByteSize(source)) : null

  return (
    <fieldset className="dataset-settings" aria-label="Dataset settings" disabled={readOnly}>
      <legend>Dataset settings</legend>
      <div className="parameter-data-file-controls">
        {applies('type') && (
          <label>
            <span>File type</span>
            {delimited ? (
              <select
                aria-label={`File type for ${sourceLabel}`}
                value={sourceType === 'dat' ? 'dat' : 'csv'}
                onChange={event => onUpdateDataSource(index, 'type', event.target.value)}
              >
                <option value="csv">csv</option>
                <option value="dat">dat</option>
              </select>
            ) : (
              <span className="parameter-info-readonly cell-mono" aria-label={`File type for ${sourceLabel}`}>
                {source.type}
              </span>
            )}
          </label>
        )}
        {sourceType !== 'file' && applies('strategy') && (
          <label>
            <span>{strategyLabel}</span>
            <select
              aria-label={`Row strategy for ${sourceLabel}`}
              value={strategy}
              onChange={event => onUpdateDataSource(index, 'strategy', event.target.value)}
            >
              {fieldOptions('strategy', ['sequential', 'random', 'unique', 'pop']).map(option => (
                <option key={option} value={option}>{STRATEGY_OPTION_LABELS[option] || option}</option>
              ))}
            </select>
          </label>
        )}
        {delimited && applies('delimiter') && (
          <>
            <label>
              <span>Delimiter</span>
              <select
                aria-label={`Delimiter for ${sourceLabel}`}
                value={effectiveChoice}
                onChange={event => {
                  const next = event.target.value as DataSourceDelimiterChoice
                  if (next === 'custom') {
                    setCustomSelected(true)
                    setCustomDraft(storedChoice === 'custom' ? (source.delimiter || '') : '')
                    return
                  }
                  setCustomSelected(false)
                  setCustomDraft('')
                  onUpdateDataSource(index, 'delimiter', getDataSourceDelimiterValue(next), true)
                }}
              >
                <option value="auto">Auto ({resolveInlineDataDelimiter(source) === '\t' ? 'Tab' : 'Comma'})</option>
                <option value="comma">Comma</option>
                <option value="tab">Tab</option>
                <option value="custom">Custom</option>
              </select>
            </label>
            {effectiveChoice === 'custom' && (
              <label>
                <span>Custom delimiter</span>
                <input
                  aria-label={`Custom delimiter for ${sourceLabel}`}
                  value={customDraft}
                  maxLength={4}
                  placeholder=";"
                  aria-invalid={Boolean(customError)}
                  onChange={event => {
                    const next = event.target.value
                    setCustomDraft(next)
                    if (!customDelimiterError(next)) {
                      onUpdateDataSource(index, 'delimiter', getDataSourceDelimiterValue('custom', next), true)
                    }
                  }}
                />
              </label>
            )}
          </>
        )}
        {delimited && applies('first_row_header') && (
          <label className="checkbox-label compact parameter-data-header-toggle">
            <input
              type="checkbox"
              aria-label={`First row is a header for ${sourceLabel}`}
              checked={headerChecked}
              onChange={event => onUpdateDataSource(index, 'first_row_header', event.target.checked)}
            />
            <span>{headerChecked ? 'First row is a header' : 'No header row'}</span>
          </label>
        )}
        {delimited && !headerChecked && applies('columns') && (
          <label>
            <span>Column names</span>
            <input
              aria-label={`Column names for ${sourceLabel}`}
              value={columnsDraft}
              placeholder="col_1, col_2"
              onChange={event => setColumnsDraft(event.target.value)}
              onBlur={() => {
                const parsed = columnsDraft.split(',').map(value => value.trim()).filter(Boolean)
                const existing = source.columns || []
                if (parsed.length !== existing.length || parsed.some((value, idx) => value !== existing[idx])) {
                  onUpdateDataSource(index, 'columns', parsed)
                }
              }}
            />
          </label>
        )}
      </div>
      {customError && <p className="dataset-settings-error" role="alert">{customError}</p>}
      {sourceType !== 'file' && applies('strategy') && DATA_ROW_STRATEGY_HELP[strategy] && (
        <p className="parameter-info-help">{DATA_ROW_STRATEGY_HELP[strategy]}</p>
      )}
      {sourceType === 'jsonl' && (
        <div className="parameter-info-fields" aria-label={`Fields of ${sourceLabel}`}>
          <h6>Fields</h6>
          {Object.keys(source.fields || {}).length > 0 ? (
            <ul>
              {Object.entries(source.fields || {})
                .sort(([a], [b]) => a.localeCompare(b))
                .map(([column, path]) => (
                  <li key={column}>
                    <code>{column}</code> ← <code>{path}</code>
                  </li>
                ))}
            </ul>
          ) : (
            <p className="parameter-info-help">
              No field mapping. Columns are the declared columns, or every top-level key of the JSON lines.
            </p>
          )}
          <p className="parameter-info-help">JSONL type and field mapping are read-only here. Edit them in the DSL tab.</p>
        </div>
      )}
      {sourceType === 'file' && (
        <dl className="dataset-file-details" aria-label={`File details for ${sourceLabel}`}>
          <dt>File name</dt>
          <dd>{source.file_name || source.name}</dd>
          <dt>Content type</dt>
          <dd>{source.content_type || 'Not set'}</dd>
          <dt>Encoding</dt>
          <dd>{source.encoding || 'text'}</dd>
          <dt>Size</dt>
          <dd>{fileSizeText}</dd>
        </dl>
      )}
      {!source.inline_data?.trim() && (source.path || source.storage_ref) && (
        <p className="parameter-info-help">Source <code>{source.path || source.storage_ref}</code></p>
      )}
    </fieldset>
  )
}
