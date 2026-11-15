import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'

/** Mirrors isImportFilePlaceholder in pkg/convert/requestimport/file_readiness.go. */
export function isImportFilePlaceholder(value?: string | null): boolean {
  const trimmed = (value || '').trim()
  return trimmed.startsWith('[APEXLOAD_') && trimmed.endsWith('_FILE_PLACEHOLDER]')
}

export function fileAssetSources(script?: ScriptDefinition | null): ScriptDataSource[] {
  return (script?.data_sources || []).filter(source => source.type === 'file')
}

export function isFileAssetReady(source: ScriptDataSource): boolean {
  const inline = source.inline_data?.trim()
  return Boolean(source.storage_ref?.trim() || source.path?.trim() || (inline && !isImportFilePlaceholder(inline)))
}

// assetUploadKey is keyed primarily on the data source's index so that multiple
// nameless file data sources do not collide onto one key (which would make their
// upload status and merge target route to the wrong asset).
export function assetUploadKey(source: ScriptDataSource, index: number): string {
  return `${index}::${source.name || source.file_name || 'file'}`
}

export function importAssetID(script: ScriptDefinition): string {
  return script.id || script.ref_key || script.name || 'sample-import'
}

// mergeUploadedFileAsset merges the uploaded asset into the data source at
// targetIndex (the asset's stable position in data_sources), rather than matching
// by name — a nameless source would otherwise match the first empty-named entry
// and mis-target the merge.
export function mergeUploadedFileAsset(script: ScriptDefinition, targetIndex: number, uploaded: ScriptDataSource): ScriptDefinition {
  const nextSources = [...(script.data_sources || [])]
  const inRange = targetIndex >= 0 && targetIndex < nextSources.length
  const existing = inRange ? nextSources[targetIndex] : undefined
  const merged: ScriptDataSource = {
    ...(existing || {}),
    ...uploaded,
    name: existing?.name || uploaded.name,
    type: 'file',
    strategy: uploaded.strategy || existing?.strategy || 'sequential',
  }
  if (isImportFilePlaceholder(merged.inline_data)) {
    delete merged.inline_data
    delete merged.encoding
  }
  if (inRange) {
    nextSources[targetIndex] = merged
  } else {
    nextSources.push(merged)
  }
  return {
    ...script,
    data_sources: nextSources,
  }
}
