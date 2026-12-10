import ImportReviewSectionHeader from './ImportReviewSectionHeader'
import TabList from './ux/TabList'
import { Fragment, useId, useMemo, useState } from 'react'
import type { ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import { getImportSummary, findImportedParameterMappingDataSourceIndex, type ImportParameterFileSection } from './scriptEditorImportModel'
import { dataSourceColumns, hasHeaderRow, isDelimitedDataSource, lookupExplicitColumnRowCount, parseInlineRecords, resolveInlineDataDelimiter, trimGoSpace } from './inlineDataCodec'
import { autoAllocatesUniqueRows } from './uniqueRowAllocation'
import { CategoryActions, formatSettingValue, useImportSettings, type ImportDataView } from './ImportSettingsContext'
import ParameterForm, { type ParameterPatch } from './ParameterForm'
import ImportAllocationPreview from './ImportAllocationPreview'
import { ParameterValuePreview } from './ParameterValuePreview'
import { canonicalParameterType, parameterFieldApplies, parameterFieldsForType, useDslParameterCatalog, type DslParameterCatalog } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

function previewScriptFor(
  script: ScriptDefinition,
  parameters: ScriptParameterDefinition[],
  parameter: ScriptParameterDefinition,
  catalog: DslParameterCatalog = FALLBACK_DSL_PARAMETER_CATALOG,
): ScriptDefinition {
  const byName = new Map(parameters.map(candidate => [candidate.name.trim().toLowerCase(), candidate]))
  const needed: ScriptParameterDefinition[] = []
  const seen = new Set<string>()
  for (let current: ScriptParameterDefinition | undefined = parameter; current && !seen.has(current.name.trim().toLowerCase()); current = byName.get((current.same_line_as || '').trim().toLowerCase())) {
    seen.add(current.name.trim().toLowerCase())
    needed.push(current)
  }
  const sourceNames = new Set(needed.filter(candidate => isDataSourceBackedParameter(candidate, catalog)).map(candidate => (candidate.data_source || '').trim().toLowerCase()).filter(Boolean))
  return {
    ...script,
    parameters: needed,
    data_sources: (script.data_sources || []).filter(source => sourceNames.has(source.name.trim().toLowerCase())),
  }
}

function parameterSourceSections(sections: ImportParameterFileSection[], parameter: ScriptParameterDefinition) {
 return sections.filter(section => section.name.replace(/^parameter[:\s]+/i, '').replace(/["']/g, '').toLowerCase() === parameter.name.toLowerCase())
}
function parameterEvidence(section: ImportParameterFileSection): string {
 return Object.entries(section.values).map(([key, value]) => `${key}: ${value}`).join(' · ')
}
export default function ImportParameterInventory({ script, allocationPreview = true }: { script: ScriptDefinition; allocationPreview?: boolean }) {
 const context = useImportSettings()
 return <ParameterInventoryWorkspace key={context?.viewGeneration} script={script} allocationPreview={allocationPreview} />
}

function ParameterInventoryWorkspace({ script, allocationPreview }: { script: ScriptDefinition; allocationPreview: boolean }) {
 const { catalog } = useDslParameterCatalog()
 const viewId = useId()
 const context = useImportSettings()
 const [localView, setLocalView] = useState<ImportDataView>('parameters')
 const view = context?.dataView || localView
 const setView = context?.setDataView || setLocalView
 const [search, setSearch] = useState('')
 const [typeFilter, setTypeFilter] = useState('')
 const [sourceFilter, setSourceFilter] = useState('')
 const [attention, setAttention] = useState(false)
 const [editing, setEditing] = useState('')
 const sources = useMemo(() => script.data_sources || [], [script.data_sources])
 const summaries = useMemo(() => new Map(sources.map(source => [normalizeSourceName(source.name), sourceRowSummaryLabel(source)])), [sources])
 const effectiveType = (p: Pick<ScriptParameterDefinition, 'type'>) => canonicalParameterType(p.type, catalog) || 'list'
 const parameters = (script.parameters || []).map(parameter => {
  const changes = context?.editors[`parameters:${effectiveType(parameter)}`]?.changes || {}
  return Object.values(changes).filter(change => change.parameter === parameter.name).reduce((result, change) => ({ ...result, [change.path]: change.value ?? undefined }), parameter)
 })
 const summary = useMemo(() => getImportSummary(script.metadata?.import), [script.metadata?.import])
 const sections = summary.parameterFileSections
 const unmatched = sections.filter(section => !parameters.some(parameter => parameterSourceSections(sections, parameter).some(s => s.file === section.file && s.name === section.name)))
 const needsAttention = (p: ScriptParameterDefinition) => {
  const matchedSource = findDataSourceByName(sources, p.data_source)
  const matchedColumns = dataSourceColumns(matchedSource)
  return (p.auto_allocate && p.selection !== 'unique')
   || (isDataSourceBackedParameter(p, catalog) && (!trimGoSpace(p.column || '') || !matchedSource || (matchedColumns.length > 0 && resolveDeclaredColumnIndex(matchedColumns, p.column) < 0)))
   || Object.keys(context?.editors[`parameters:${effectiveType(p)}`]?.errors || {}).some(key => key.startsWith(`${p.name}.`))
 }
 const filtered = parameters.filter(p => {
  const pType = effectiveType(p)
  return (!typeFilter || pType === typeFilter) && (!sourceFilter || (isDataSourceBackedParameter(p, catalog) && normalizeSourceName(p.data_source) === normalizeSourceName(sourceFilter))) && (!attention || needsAttention(p)) && `${p.name} ${pType} ${p.type || ''} ${isDataSourceBackedParameter(p, catalog) ? `${p.data_source || ''} ${p.column || ''}` : ''}`.toLowerCase().includes(search.trim().toLowerCase())
 })
 const types = [...new Set(parameters.map(effectiveType))]
 const pendingTypes = types.filter(type => context?.editors[`parameters:${type}`])
 const sameValue = (left: unknown, right: unknown) => JSON.stringify(left ?? null) === JSON.stringify(right ?? null)
 function changeParameter(p: ScriptParameterDefinition, patch: ParameterPatch) {
  const imported = script.parameters?.find(candidate => candidate.name === p.name) as Record<string, unknown> | undefined
  for (const [path, value] of Object.entries(patch)) {
   const original = imported?.[path]
   // undefined drops the pending edit; null asks the import to clear the field.
   const next = value === undefined
    ? (original == null || original === '' ? undefined : null)
    : sameValue(value, original) ? undefined : value
   context?.change(`parameters:${effectiveType(p)}`, { path, parameter: p.name, value: next })
  }
 }
 function fieldErrors(p: ScriptParameterDefinition): Record<string, string> {
  const errors = context?.editors[`parameters:${effectiveType(p)}`]?.errors || {}
  return Object.fromEntries(Object.entries(errors).filter(([key]) => key.startsWith(`${p.name}.`)).map(([key]) => [key.slice(p.name.length + 1), errors[key]]))
 }
 function valueSummary(p: ScriptParameterDefinition) {
  const pType = canonicalParameterType(p.type, catalog) || 'list'
  if (isDataSourceBackedParameter(p, catalog)) return `Sample: ${sampleForParameter(script, p)}`
  if (pType === 'list' || (pType === 'file' && (p.values?.length || 0) > 0)) return `${(p.values || []).slice(0, 2).join(', ') || '(empty list)'}${(p.values?.length || 0) > 2 ? ` · +${p.values!.length - 2} values` : ''}`
  const shown = parameterFieldsForType(pType, catalog).filter(f => (f.group === 'generation' || f.group === 'format') && p[f.name as keyof ScriptParameterDefinition] != null && p[f.name as keyof ScriptParameterDefinition] !== '')
  return shown.map(f => `${f.label}: ${formatSettingValue(p[f.name as keyof ScriptParameterDefinition])}`).join(' · ') || `Generated at replay (${pType.replace(/_/g, ' ')})`
 }
 const allocation = (p: ScriptParameterDefinition) => {
  const pType = canonicalParameterType(p.type, catalog) || 'list'
  const rowPart = ['file', 'list'].includes(pType)
   ? `Row ${p.start_row ?? 1}${p.selection === 'unique' ? autoAllocatesUniqueRows(p) ? ' · Auto allocation' : p.block_size ? ` · Block ${p.block_size}` : ' · One value per VUser' : ''}${p.same_line_as ? ` · Same row as ${p.same_line_as}` : ''}`
   : ''
  const exhaustionPart = parameterFieldApplies(pType, 'on_exhaustion', catalog)
   ? `${p.on_exhaustion || 'wrap'} on exhaustion${p.on_exhaustion ? '' : ' (default)'}`
   : ''
  return [rowPart, exhaustionPart].filter(Boolean).join(' · ') || '—'
 }
 return <section className="import-settings-section lr-parameter-inventory" aria-label="Imported parameters and data">
  <ImportReviewSectionHeader title="Imported parameters & data" description="Edit imported definitions, inspect source files, or preview row allocation. Replay issues are tracked separately from definition checks." />
  <TabList className="import-data-nav" aria-label="Data views">{(['parameters', 'sources', 'allocation'] as const).map(name => <button type="button" key={name} id={`${viewId}-${name}`} role="tab" aria-selected={view === name} aria-controls={`${viewId}-panel`} tabIndex={view === name ? 0 : -1} onClick={() => setView(name)}>{name === 'parameters' ? `Parameters (${parameters.length})` : name === 'sources' ? `Data sources (${sources.length})` : 'Allocation preview'}</button>)}</TabList>
  <div role="tabpanel" id={`${viewId}-panel`} aria-labelledby={`${viewId}-${view}`}>
  {pendingTypes.length > 0 && <div className="import-category-editbar" aria-label="Pending parameter changes">{pendingTypes.map(type => <span key={type}><button className="btn btn-secondary btn-sm" type="button" onClick={() => { setView('parameters'); setTypeFilter(type); setSourceFilter(''); setSearch(''); setAttention(false); const errors = Object.keys(context?.editors[`parameters:${type}`]?.errors || {}); setEditing(parameters.find(p => effectiveType(p) === type && errors.some(key => key.startsWith(`${p.name}.`)))?.name || parameters.find(p => effectiveType(p) === type)?.name || '') }}>Review {type.replace(/_/g, ' ')} edits</button><CategoryActions category={`parameters:${type}`} /></span>)}</div>}
  {view === 'parameters' && <>
   <div className="import-review-toolbar" data-help-topic="import.parameter_inventory"><label>Find a parameter<input type="search" autoComplete="off" value={search} onChange={event => setSearch(event.target.value)} placeholder="Name or source column" /></label><label>Type<select value={typeFilter} onChange={event => setTypeFilter(event.target.value)}><option value="">All types</option>{types.map(type => <option key={type} value={type}>{type.replace(/_/g, ' ')}</option>)}</select></label><label>Source<select value={sourceFilter} onChange={event => setSourceFilter(event.target.value)}><option value="">All sources</option>{sources.map(source => <option key={source.name}>{source.name}</option>)}</select></label><label className="import-attention-filter"><input type="checkbox" checked={attention} onChange={event => setAttention(event.target.checked)} />Definition issues ({parameters.filter(needsAttention).length})</label></div>
   <p className="import-settings-hint">{filtered.length} of {parameters.length} parameters. Samples are examples, not the next replay value.</p>
   {!filtered.length ? <p>{parameters.length ? 'No parameters match these filters.' : 'No parameter definitions were imported.'}</p> : <div className="lr-table-wrap"><table className="import-settings-table import-parameters-table" data-table-pagination="off"><thead><tr><th>Parameter</th><th>Current value / rule</th><th>Source mapping</th><th>Selection / update</th><th>Allocation</th><th>Actions</th></tr></thead>{types.filter(type => filtered.some(p => effectiveType(p) === type)).map(type => <tbody key={type}>
    <tr className="import-category"><th colSpan={6} scope="rowgroup">{type.replace(/_/g, ' ')} parameters <small>({filtered.filter(p => effectiveType(p) === type).length})</small></th></tr>
    {filtered.filter(p => effectiveType(p) === type).map(p => {
     const editor = context?.editors[`parameters:${type}`]
     const open = !!editor && editing === p.name
     const changed = Object.values(editor?.changes || {}).some(change => change.parameter === p.name)
     const evidence = parameterSourceSections(sections, p)
     const pType = canonicalParameterType(p.type, catalog) || 'list'
     return <Fragment key={p.name}><tr><th scope="row">{p.name}{changed && <small>Unsaved changes</small>}{needsAttention(p) && <small>Needs attention</small>}</th><td><span className="import-compact-value" title={valueSummary(p)}>{valueSummary(p)}</span>{(pType === 'list' || pType === 'file') && (p.values?.length || 0) > 2 && <details className="import-row-details"><summary>All values</summary><p className="import-setting-value">{p.values?.join('\n')}</p></details>}</td><td>{isDataSourceBackedParameter(p, catalog) ? <>{p.data_source || 'Unmapped'} · {p.column || 'No column'}</> : '—'}{evidence.length > 0 && <details className="import-row-details"><summary>Source evidence</summary>{evidence.map(section => <p key={`${section.file}:${section.name}`}>{section.file} · {section.name}<br />{parameterEvidence(section)}</p>)}</details>}</td><td>{parameterFieldApplies(pType, 'selection', catalog) ? <>{p.selection || 'sequential'}{!p.selection && ' (default)'}</> : '—'}<small>{(p.update || 'each_iteration').replace(/_/g, ' ')}{!p.update && ' (default)'}</small></td><td>{allocation(p)}</td><td><button className="btn btn-secondary btn-sm" type="button" id={`${viewId}-edit-${p.name}`} aria-label={`Edit ${p.name}`} aria-expanded={open} disabled={!context || context.disabled || context.busy} onClick={() => { context?.begin(`parameters:${type}`); setEditing(open ? '' : p.name) }}>{open ? 'Close' : 'Edit'}</button></td></tr>
      {open && <tr className="import-parameter-editor"><td colSpan={6}><div className="import-parameter-editor-heading"><strong>Edit {p.name}</strong><span>Apply or cancel {type.replace(/_/g, ' ')} changes above.</span></div><div className="import-parameter-edit-fields">
       <ParameterForm
        mode="import"
        groups={['selection', 'allocation', 'generation', 'format', 'source_owned']}
        parameter={p}
        catalog={catalog}
        dataSources={sources}
        parameterNames={parameters.filter(other => other.name !== p.name && ['file', 'list'].includes(canonicalParameterType(other.type, catalog) || 'list')).map(other => other.name)}
        columnsForSource={dataSourceColumns}
        errors={fieldErrors(p)}
        disabled={!context || context.disabled || context.busy}
        onChange={patch => changeParameter(p, patch)}
       />
       {isDataSourceBackedParameter(p, catalog) && <p>{parameterAvailableRowCount(findDataSourceByName(sources, p.data_source), p.column) ?? 'Unknown'} available rows<br />Sample: {sampleForParameter(script, p)}</p>}
       <ParameterValuePreview key={p.name} script={previewScriptFor(script, parameters, p, catalog)} name={p.name} />
      </div></td></tr>}
     </Fragment>
    })}</tbody>)}</table></div>}
   {unmatched.length > 0 && <details className="import-settings-disclosure"><summary>Unmapped parameter source sections ({unmatched.length})</summary><section aria-label="Unmapped parameter source sections"><div className="lr-table-wrap"><table className="import-settings-table" data-table-pagination="off"><thead><tr><th>Source section</th><th>Source evidence</th><th>Data source</th></tr></thead><tbody>{unmatched.map(section => { const index = findImportedParameterMappingDataSourceIndex(sources, section.values); return <tr key={`${section.file}:${section.name}`}><th scope="row">{section.file} · {section.name}<small>Unmapped parameter definition</small></th><td>{parameterEvidence(section)}</td><td>{index == null ? 'No matching source' : sources[index]?.name}</td></tr> })}</tbody></table></div></section></details>}
   {summary.correlationSuggestions.length > 0 && <details className="import-settings-disclosure"><summary>Correlation suggestions ({summary.correlationSuggestions.length})</summary><div className="lr-table-wrap"><table className="import-settings-table" data-table-pagination="off"><thead><tr><th>Name</th><th>Expression</th><th>Source / use</th></tr></thead><tbody>{summary.correlationSuggestions.map((c, index) => <tr key={`${c.name}:${index}`}><th scope="row">{c.name}</th><td>{c.expression}</td><td>{c.source}<small>Found in {c.found_at}</small><small>Used in {c.used_at.join(', ')}</small></td></tr>)}</tbody></table></div></details>}
  </>}
  {view === 'sources' && <><h3>Data sources</h3><p className="import-settings-hint">Source files are read-only. Edit column mappings in Parameters.</p>{!sources.length ? <p>No data sources were imported.</p> : <div className="lr-table-wrap"><table className="import-settings-table" data-table-pagination="off"><thead><tr><th>Source</th><th>Format</th><th>Available rows</th><th>Columns</th><th>Mapped parameters</th></tr></thead><tbody>{sources.map(source => <tr key={source.name}><th scope="row">{source.name}<small>{source.file_name || source.path}</small></th><td>{source.type}</td><td>{source.inline_data != null && !hasExternalSourceReference(source) ? summaries.get(normalizeSourceName(source.name)) ?? 'Unavailable' : 'Unavailable until loaded'}</td><td>{dataSourceColumns(source).join(', ') || 'Not declared'}</td><td>{parameters.filter(p => isDataSourceBackedParameter(p, catalog) && normalizeSourceName(p.data_source) === normalizeSourceName(source.name)).map(p => p.name).join(', ') || 'None'}</td></tr>)}</tbody></table></div>}</>}
  {view === 'allocation' && <><details className="import-settings-disclosure"><summary>Allocation rules ({parameters.length})</summary><p className="import-settings-hint">Configured rules, including pending edits. Apply changes before previewing allocation.</p>{parameters.length ? <div className="lr-table-wrap"><table className="import-settings-table" data-table-pagination="off"><thead><tr><th>Parameter</th><th>Selection / update</th><th>Allocation / exhaustion</th><th>Actions</th></tr></thead><tbody>{parameters.map(p => <tr key={p.name}><th scope="row">{p.name}</th><td>{p.selection || 'sequential'} · {(p.update || 'each_iteration').replace(/_/g, ' ')}</td><td>{allocation(p)}</td><td><button type="button" className="btn btn-secondary btn-sm" disabled={!context || context.disabled || context.busy} onClick={() => {
     setView('parameters'); setTypeFilter(''); setSourceFilter(''); setSearch(''); setAttention(false)
     context?.begin(`parameters:${effectiveType(p)}`); setEditing(p.name)
     requestAnimationFrame(() => document.getElementById(`${viewId}-edit-${p.name}`)?.focus())
    }}>Edit {p.name} rules</button></td></tr>)}</tbody></table></div> : <p>No parameter allocation rules.</p>}</details>{allocationPreview && <ImportAllocationPreview script={script} disabled={!context || context.busy} />}</>}
  </div>
 </section>
}
// Bounded samples; never open external files from the browser.
function isDataSourceBackedParameter(p: ScriptParameterDefinition, catalog: DslParameterCatalog = FALLBACK_DSL_PARAMETER_CATALOG): boolean {
  if ((p.values?.length ?? 0) > 0) return false
  const pType = canonicalParameterType(p.type, catalog) || 'list'
  return pType === 'file' || (pType === 'list' && Boolean(trimGoSpace(p.data_source || '')))
}
function hasExternalSourceReference(source?: NonNullable<ScriptDefinition['data_sources']>[number]): boolean {
  return Boolean(
    source &&
    !trimGoSpace(source.inline_data || '') &&
    (trimGoSpace(source.path || '') || trimGoSpace(source.storage_ref || '') || trimGoSpace(source.staged_asset || '')),
  )
}
function sourceSampleRows(source?: NonNullable<ScriptDefinition['data_sources']>[number], limit = 4): string[][] {
  if (!source?.inline_data || hasExternalSourceReference(source) || !isDelimitedDataSource(source) || source.encoding === 'base64' || source.inline_data.length > 1024 * 1024) return []
  return parseInlineRecords(source.inline_data, resolveInlineDataDelimiter(source), limit)
}
function sourceRowCount(source: NonNullable<ScriptDefinition['data_sources']>[number]): number | undefined {
  if (source.inline_data == null || hasExternalSourceReference(source) || !isDelimitedDataSource(source) || source.encoding === 'base64' || source.inline_data.length > 1024 * 1024) return undefined
  const rows = sourceSampleRows(source, Infinity)
  return Math.max(0, rows.length - (hasHeaderRow(source) ? 1 : 0))
}
function sourceRowSummaryLabel(source: NonNullable<ScriptDefinition['data_sources']>[number]): string | number | undefined {
  const total = sourceRowCount(source)
  if (total === undefined) return undefined
  if (!source.column_row_counts) return total
  const columns = dataSourceColumns(source)
  if (columns.length === 0) return total
  const counts = columns.map(col => {
    const explicit = lookupExplicitColumnRowCount(source.column_row_counts, col)
    return explicit === undefined || !Number.isFinite(explicit) ? total : Math.max(0, Math.min(total, Math.trunc(explicit)))
  })
  const min = Math.min(...counts)
  const max = Math.max(...counts)
  return min !== max ? `${min}–${max}` : max
}
function normalizeSourceName(name: string | undefined): string {
  return trimGoSpace(name || '').toLowerCase()
}
function findDataSourceByName(
  sources: ReadonlyArray<NonNullable<ScriptDefinition['data_sources']>[number]>,
  name: string | undefined,
): NonNullable<ScriptDefinition['data_sources']>[number] | undefined {
  const key = normalizeSourceName(name)
  return key ? sources.find(source => normalizeSourceName(source.name) === key) : undefined
}
function resolveDeclaredColumnIndex(columns: readonly string[], column: string | undefined): number {
  const trimmed = trimGoSpace(column || '')
  if (!trimmed) return -1
  return columns.findIndex(col => trimGoSpace(col) === trimmed)
}
function parameterAvailableRowCount(
  source: NonNullable<ScriptDefinition['data_sources']>[number] | undefined,
  column: string | undefined,
): number | undefined {
  if (!source) return undefined
  const total = sourceRowCount(source)
  if (total === undefined) return undefined
  const columns = dataSourceColumns(source)
  const index = resolveDeclaredColumnIndex(columns, column)
  if (index < 0) return undefined
  if (!source.column_row_counts) return total
  const explicit = lookupExplicitColumnRowCount(source.column_row_counts, columns[index])
  return explicit === undefined || !Number.isFinite(explicit) ? total : Math.max(0, Math.min(total, Math.trunc(explicit)))
}
function sampleForParameter(script: ScriptDefinition, parameter: ScriptParameterDefinition): string {
  const source = findDataSourceByName(script.data_sources || [], parameter.data_source)
  if (!source) return 'Unavailable'
  const columns = dataSourceColumns(source)
  const total = sourceRowCount(source)
  if (!trimGoSpace(parameter.column || '')) return 'Select a declared column'
  if (columns.length === 0 && total === undefined) return 'Unavailable until loaded'
  const index = resolveDeclaredColumnIndex(columns, parameter.column)
  if (index < 0) return 'Select a declared column'
  if (total === undefined) return 'Unavailable until loaded'
  const explicit = lookupExplicitColumnRowCount(source.column_row_counts, columns[index])
  const effectiveCount = explicit === undefined || !Number.isFinite(explicit) ? total : Math.max(0, Math.min(total, Math.trunc(explicit)))
  if (effectiveCount === 0) return 'No rows'
  const limit = Math.min(2, effectiveCount)
  const rows = sourceSampleRows(source).slice(hasHeaderRow(source) ? 1 : 0)
  return rows.slice(0, limit).map(row => row[index]?.trim() || '(empty)').join(', ') || 'No rows'
}
