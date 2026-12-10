import type { RunArchiveImportProvenance } from '../types'

export function formatImportProvenanceSummary(provenance?: RunArchiveImportProvenance | null): string {
  if (!provenance) return ''
  const originParts = [
    provenance.source_domain_name,
    provenance.source_project_name,
    provenance.source_application_name,
    provenance.source_release_name,
  ].filter((part): part is string => Boolean(part && part.trim()))
  const runLabel = provenance.source_ref_key || provenance.source_test_id || ''
  const parts = [
    originParts.length > 0 ? originParts.join(' / ') : '',
    runLabel ? `run ${runLabel}` : '',
  ].filter(Boolean)
  if (parts.length === 0) return 'Imported from portable run dataset'
  return `Imported from ${parts.join(' · ')}`
}
