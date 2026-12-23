import { useEffect, useMemo, useState } from 'react'
import type { ScriptDefinition } from '../types/scripts'
import { SettingValue, formatSettingValue, useImportSettings } from './ImportSettingsContext'
import { importRuntimeFields, importSettingIsPreservedOnly, mergeImportRuntimeFields, readSetting, resolveCanonicalRuntimeGroup, runtimeSettingRows, useImportRuntimeFields, type RuntimeSettingRow } from './importRuntimeSettingsModel'
import { blockingUnusedSettingsText, getImportSummary } from './scriptEditorImportModel'

const TLS_RANGE_PATHS = ['config.http.tls.min_version', 'config.http.tls.max_version']
// The supported range the TLS migration recommends.
const tlsRangeFallback = (path: string) => path.endsWith('min_version') ? '1.2' : '1.3'
/** The canonical group a row is edited and applied under, as on the Runtime tab. */
const rowGroup = (row: Pick<RuntimeSettingRow, 'category' | 'path' | 'field'>) => row.field?.group || resolveCanonicalRuntimeGroup(row.category, row.path)

/** Shares pending changes and the settings endpoint with the Runtime tab. */
export default function ImportIssueRuntimeEditor({ script, migrationPending, tlsOnly = false }: { script: ScriptDefinition; migrationPending: boolean; tlsOnly?: boolean }) {
  const settings = useImportSettings()
  const [previewCategory, setPreviewCategory] = useState('')
  // The same served field list as the Runtime tab, so both editors offer the same options.
  const servedFields = useImportRuntimeFields(script.protocol)
  const fields = useMemo(() => mergeImportRuntimeFields(servedFields, importRuntimeFields), [servedFields])
  const groups = useMemo(() => runtimeSettingRows(script, servedFields), [script, servedFields])
  const rows = tlsOnly ? fields.filter(field => TLS_RANGE_PATHS.includes(field.path)).map(field => ({ id: field.path, path: field.path, category: field.category, label: field.label, field, imported: 'Source SSL/TLS selection', note: 'An explicit supported range records a migration and resolves the script’s TLS requirements.' })) : [...(groups['Requires decision'] || []), ...(groups['Preserved only'] || [])]
  const unusedRows = tlsOnly ? [] : (groups['Not applicable'] || [])
  const importMetadata = script.metadata?.import
  const blockingUnused = useMemo(() => tlsOnly ? '' : blockingUnusedSettingsText(getImportSummary(importMetadata).runtimeSettingReadiness), [importMetadata, tlsOnly])
  let hasUncountedRollup = false
  const unusedCount = unusedRows.reduce((total, row) => {
    if (row.id.startsWith('runtime_non_applicable:')) {
      const match = /^(\d+)\s+source\s+rows?\b/i.exec(row.note.trim())
      if (match) {
        const parsed = Number(match[1])
        if (Number.isSafeInteger(parsed) && parsed > 0 && Number.isSafeInteger(total + parsed)) return total + parsed
      }
      hasUncountedRollup = true
      return total + 1
    }
    return total + (row.sourceKeys?.length || 1)
  }, 0)
  const readOnly = (path: string) => (migrationPending && path.startsWith('config.http.tls.')) || importSettingIsPreservedOnly(script, path)
  // The TLS editor shows the recommended range for a bound the draft leaves
  // unset; editing here queues that range, so the range shown is the range applied.
  const begin = (category: string) => {
    if (!settings) return
    settings.begin(category)
    if (!tlsOnly) return
    for (const row of rows) {
      const path = row.path
      if (!path || rowGroup(row) !== category || readOnly(path) || readSetting(script, path) != null) continue
      settings.change(category, { path, value: tlsRangeFallback(path) })
    }
  }
  useEffect(() => setPreviewCategory(''), [settings?.editors, script])
  // One editor per canonical group, the navigation every runtime surface uses.
  const categories = [...new Set(rows.filter(row => row.field && row.path).map(rowGroup))]
  return <section className="lr-issue-runtime-editor" aria-label={tlsOnly ? "TLS settings" : "Runtime differences"}>
    <h5>{tlsOnly ? "Choose supported TLS settings" : "Settings that differ"}</h5>
    <div className="lr-issue-edit-controls">{settings && categories.map(category => {
      const editor = settings.editors[category]
      const changes = Object.values(editor?.changes || {})
      const previewing = previewCategory === category
      return <div className="lr-issue-setting-actions" key={category}>
        {editor ? <>
          {previewing && <section aria-label={`${category} change preview`}><h5>Review {category} changes</h5><ul>{changes.map(change => <li key={change.path}><strong>{change.path}</strong>: {formatSettingValue(readSetting(script, change.path))} → {formatSettingValue(change.value)}</li>)}</ul><p>The server validates these changes when applied.</p></section>}
          <div className="lr-issue-action-row"><button type="button" className="btn btn-primary btn-sm" disabled={settings.disabled || settings.busy || !changes.length} onClick={() => previewing ? void settings.apply(category) : setPreviewCategory(category)}>{settings.busy ? 'Applying…' : previewing ? `Apply ${category} changes` : `Preview ${category} changes`}</button><button type="button" className="btn btn-secondary btn-sm" disabled={settings.busy} onClick={() => settings.cancel(category)}>Cancel {category} edits</button></div>
          {editor.errors.category && <p role="alert">{editor.errors.category}</p>}
        </> : <button type="button" className="btn btn-secondary btn-sm" disabled={settings.disabled || settings.busy} onClick={() => begin(category)}>Edit {category} here</button>}
      </div>
    })}</div>
    <p>Compare the imported behavior with the current draft. Applying settings refreshes checks; it does not establish exact source compatibility.</p>
    {blockingUnused && <p className="import-settings-hint">{blockingUnused} They stay excluded from the readiness score. Inspect them in Runtime settings, or change the policy and refresh the review.</p>}
    {!blockingUnused && unusedCount > 0 && <p className="import-settings-hint">{hasUncountedRollup ? 'Unused or not-set source settings with no replay impact were excluded. Inspect them in Runtime settings if needed.' : `${unusedCount} source ${unusedCount === 1 ? 'entry' : 'entries'} not set or unused in the source files ${unusedCount === 1 ? 'was' : 'were'} excluded (no replay impact). Inspect them in Runtime settings if needed.`}</p>}
    {!rows.length ? <p>{blockingUnused ? 'No explicitly configured setting differs for this draft; the unused entries named above block this import.' : 'No individual runtime differences were supplied for this draft. Inspect the evidence below or open Runtime settings.'}</p> : <div className="lr-table-wrap" tabIndex={0} role="region" aria-label={tlsOnly ? "Supported TLS settings table" : "Runtime differences table"}><table className="import-settings-table" data-table-pagination="off"><thead><tr><th>Setting / source</th><th>Current draft</th><th>Replay consequence</th></tr></thead><tbody>{rows.map(row => <tr key={row.id}>
      <th scope="row">{row.label}<small>{row.imported}</small></th>
      <td>{row.path && row.field ? <SettingValue category={rowGroup(row)} path={row.path} label={`${row.category}: ${row.label}`} value={readSetting(script, row.path)} fallbackValue={tlsOnly ? tlsRangeFallback(row.path) : undefined} type={row.field.type} options={row.field.options} credentialReference={row.field.credentialReference} clearOnly={row.field.clearOnly} readOnly={readOnly(row.path)} /> : 'No editable equivalent'}</td>
      <td>{row.note}</td>
    </tr>)}</tbody></table></div>}
  </section>
}
