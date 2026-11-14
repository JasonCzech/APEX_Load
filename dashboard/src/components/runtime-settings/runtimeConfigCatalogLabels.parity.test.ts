import { describe, expect, it } from 'vitest'
import {
  RUNTIME_CONFIG_FIELDS,
  RUNTIME_CONFIG_GROUPS,
  runtimeConfigField,
  runtimeConfigFieldDisplayLabel,
} from '../../types/generated/runtimeConfigCatalog'
import { DEBUG_OVERRIDE_FIELDS } from '../debugSessionOverrideFields'
import {
  CANONICAL_RUNTIME_GROUPS as IMPORT_GROUP_LABELS,
  CANONICAL_RUNTIME_GROUP_IDS as IMPORT_GROUP_IDS,
  importRuntimeFields,
  mergeImportRuntimeFields,
} from '../importRuntimeSettingsModel'
import { CANONICAL_RUNTIME_GROUPS } from './canonicalRuntimeTaxonomy'
import { effectiveRuntimeFieldLabel, SCRIPT_KEY_PATHS } from './effectiveRuntimeSummaryModel'
import { PROTOCOL_OVERRIDE_FIELD_SPECS } from './protocolOverrideFieldSpecs'

// Every surface names a setting the way pkg/dsl/config_catalog.go does, read
// through the generated catalog: the catalog label, or the declared short label
// in the import review (whose rows sit under their subgroup), with the unit.

describe('runtime settings labels come from the generated config catalog', () => {
  it('uses one set of group labels on every surface', () => {
    const catalogLabels = RUNTIME_CONFIG_GROUPS.map(group => group.label)
    expect(CANONICAL_RUNTIME_GROUPS.map(group => group.label)).toEqual(catalogLabels)
    expect([...IMPORT_GROUP_LABELS]).toEqual(catalogLabels)
    for (const group of RUNTIME_CONFIG_GROUPS) expect(IMPORT_GROUP_IDS[group.label]).toBe(group.id)
  })

  it('labels every offline import field with the catalog short label and unit', () => {
    const mismatches = importRuntimeFields
      .filter(field => field.label !== runtimeConfigFieldDisplayLabel(field.path, { short: true }))
      .map(field => `${field.path}: ${field.label}`)
    expect(mismatches).toEqual([])
    expect(importRuntimeFields.every(field => runtimeConfigField(field.path))).toBe(true)
  })

  it('keeps the catalog label when the served import list arrives', () => {
    const merged = mergeImportRuntimeFields([
      { path: 'config.kafka.mock', label: 'Served label', type: 'boolean' },
      { path: 'config.future.timeout_ms', label: 'Future timeout', unit: 'ms', type: 'int' },
    ])
    expect(merged.find(field => field.path === 'config.kafka.mock')?.label).toBe('Use in-memory mock Kafka broker')
    expect(merged.find(field => field.path === 'config.future.timeout_ms')?.label).toBe('Future timeout (ms)')
  })

  it('labels every catalog path in the effective, debug and summary views with the catalog label and unit', () => {
    const mismatches = RUNTIME_CONFIG_FIELDS
      .map(field => field.path.replace(/^config\./, ''))
      .filter(path => effectiveRuntimeFieldLabel(path) !== runtimeConfigFieldDisplayLabel(path))
    expect(mismatches).toEqual([])
    for (const spec of DEBUG_OVERRIDE_FIELDS) {
      const catalogLabel = runtimeConfigFieldDisplayLabel(spec.path)
      if (catalogLabel) expect([spec.path, spec.label]).toEqual([spec.path, catalogLabel])
    }
    for (const path of SCRIPT_KEY_PATHS) expect(runtimeConfigField(path), path).toBeDefined()
  })

  it('labels the scenario protocol override fields with the catalog label', () => {
    for (const spec of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()) {
      const field = runtimeConfigField(spec.path)
      if (field) expect([spec.path, spec.label]).toEqual([spec.path, field.label])
    }
  })

  it('names a setting the same way in the import review and in the scenario editor', () => {
    expect(importRuntimeFields.find(field => field.path === 'config.kafka.mock')?.label).toBe('Use in-memory mock Kafka broker')
    expect(PROTOCOL_OVERRIDE_FIELD_SPECS.kafka.find(spec => spec.path === 'kafka.mock')?.label).toBe('Use in-memory mock Kafka broker')
    expect(importRuntimeFields.find(field => field.path === 'config.soap.fault_handling.fail_on_fault')?.label).toBe('Fail action on SOAP fault')
    expect(effectiveRuntimeFieldLabel('soap.fault_handling.fail_on_fault')).toBe('Fail action on SOAP fault')
  })
})
