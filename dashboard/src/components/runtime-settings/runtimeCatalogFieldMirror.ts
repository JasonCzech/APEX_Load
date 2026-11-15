import { RUNTIME_CONFIG_FIELDS } from '../../types/generated/runtimeConfigCatalog'
import { getCanonicalGroupForPath, type CanonicalRuntimeGroupId } from './canonicalRuntimeTaxonomy'

// The read-only runtime views' index of pkg/dsl/config_catalog.go: each catalog
// field's label and, for the fields the offline taxonomy (canonicalRuntimeTaxonomy
// configPaths) does not place, its canonical group. It is derived from the
// generated catalog (types/generated/runtimeConfigCatalog.ts, kept fresh by
// cmd/dslschema), so no label or group is written down twice;
// runtimeCatalogFieldMirror.parity.test.ts still reads the Go catalog itself.

/** Catalog path (without `config.`) -> [label, canonical group when the offline taxonomy has none]. */
export const RUNTIME_CATALOG_FIELDS: Readonly<Record<string, readonly [label: string, group?: CanonicalRuntimeGroupId]>> = Object.fromEntries(
  RUNTIME_CONFIG_FIELDS.map(field => {
    const path = field.path.replace(/^config\./, '')
    return [path, getCanonicalGroupForPath(path) ? [field.label] : [field.label, field.group]] as const
  }),
)
