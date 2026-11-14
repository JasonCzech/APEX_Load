import { describe, expect, it } from 'vitest'
import groupEditorSource from '../RuntimeSettingsGroupEditor.tsx?raw'
import authorSource from '../ScriptRuntimeSettingsView.tsx?raw'
import authorProtocolSectionsSource from '../ScriptRuntimeSettingsProtocolSections.tsx?raw'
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
  HTTP_FAMILY_PROTOCOLS,
  IMPORT_NARROWED_SELECT_PATHS,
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

  it('takes every offline import field type, option list, protocol list and tri-state from the catalog', () => {
    const CATALOG_IMPORT_TYPES: Record<string, string> = { string: 'text', int: 'number', float: 'number', boolean: 'boolean', select: 'select', string_list: 'lines' }
    // The rows that narrow the catalog for the import editor.
    const SIGNED = ['config.pacing.seed', 'config.http.max_redirects', 'config.browser.geolocation.latitude', 'config.browser.geolocation.longitude']
    const drift: string[] = []
    for (const field of importRuntimeFields) {
      const meta = runtimeConfigField(field.path)!
      const type = SIGNED.includes(field.path) ? 'signed' : field.path === 'config.kafka.oauth.mode' ? 'select' : CATALOG_IMPORT_TYPES[meta.type]
      if (field.type !== type) drift.push(`${field.path}: type ${field.type}`)
      const options = meta.options?.filter(option => option !== '')
      if (!IMPORT_NARROWED_SELECT_PATHS.has(field.path) && field.path !== 'config.kafka.oauth.mode' && JSON.stringify(field.options ?? []) !== JSON.stringify(options ?? [])) drift.push(`${field.path}: options`)
      if (Boolean(field.triState) !== Boolean(meta.tri_state)) drift.push(`${field.path}: tri_state`)
      const protocols = meta.protocols.includes('*') ? undefined : meta.protocols
      if (protocols && !protocols.every(protocol => field.protocols?.includes(protocol))) drift.push(`${field.path}: protocols`)
      if (!protocols && field.protocols) drift.push(`${field.path}: protocols`)
    }
    expect(drift).toEqual([])
  })

  it('treats the HTTP family as the catalog does: versioned HTTP spellings in, browser scripts out', () => {
    const timeout = importRuntimeFields.find(field => field.path === 'config.http.request_timeout_ms')!
    expect(timeout.protocols).toEqual(expect.arrayContaining(['http', 'http/2', 'soap', 'java_http']))
    expect(timeout.protocols).not.toContain('browser')
    expect(HTTP_FAMILY_PROTOCOLS).not.toContain('browser')
    for (const protocol of runtimeConfigField('http.request_timeout_ms')!.protocols) expect(HTTP_FAMILY_PROTOCOLS).toContain(protocol)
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
      const field = runtimeConfigField(spec.path)
      expect(field, spec.path).toBeDefined()
      expect([spec.path, spec.label, spec.group]).toEqual([spec.path, runtimeConfigFieldDisplayLabel(spec.path), field!.group])
    }
    for (const path of SCRIPT_KEY_PATHS) expect(runtimeConfigField(path), path).toBeDefined()
  })

  it('labels the scenario protocol override fields with the catalog label', () => {
    for (const spec of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()) {
      const field = runtimeConfigField(spec.path)
      if (field) expect([spec.path, spec.label]).toEqual([spec.path, field.label])
    }
  })

  it('adds the unit only when the label does not already name it', () => {
    expect(runtimeConfigFieldDisplayLabel('http.request_timeout_ms')).toBe('Request timeout (ms)')
    expect(runtimeConfigFieldDisplayLabel('log.max_response_bytes')).toBe('Maximum logged response bytes')
    expect(runtimeConfigFieldDisplayLabel('log.max_response_bytes', { short: true })).toBe('Response-log limit (bytes)')
    expect(runtimeConfigFieldDisplayLabel('results.message_detail.max_item_bytes')).toBe('Maximum bytes per captured exchange')
    expect(runtimeConfigFieldDisplayLabel('results.message_detail.max_item_bytes', { short: true })).toBe('Bytes per exchange')
    expect(runtimeConfigFieldDisplayLabel('results.message_detail.max_total_bytes', { short: true })).toBe('Total capture bytes')
    expect(runtimeConfigFieldDisplayLabel('pacing.delay_ms', { unit: 'seconds' })).toBe('Post-iteration delay (seconds)')
    const labels = RUNTIME_CONFIG_FIELDS.flatMap(field => [
      runtimeConfigFieldDisplayLabel(field.path),
      runtimeConfigFieldDisplayLabel(field.path, { short: true }),
    ])
    expect(labels.filter(label => /\bbytes?\b.*\(bytes\)|\bms\b.*\(ms\)/i.test(label ?? ''))).toEqual([])
  })

  it('names a setting the same way in the import review and in the scenario editor', () => {
    expect(importRuntimeFields.find(field => field.path === 'config.kafka.mock')?.label).toBe('Use in-memory mock Kafka broker')
    expect(PROTOCOL_OVERRIDE_FIELD_SPECS.kafka.find(spec => spec.path === 'kafka.mock')?.label).toBe('Use in-memory mock Kafka broker')
    expect(importRuntimeFields.find(field => field.path === 'config.soap.fault_handling.fail_on_fault')?.label).toBe('Fail action on SOAP fault')
    expect(effectiveRuntimeFieldLabel('soap.fault_handling.fail_on_fault')).toBe('Fail action on SOAP fault')
  })

  it('names every scenario group editor field with the catalog label of the path it edits', () => {
    const calls = Array.from(groupEditorSource.matchAll(/\bfield\('([^']+)', ([^,]+?)(?:, '([a-z]+)')?\)?, /g))
    expect(calls.length).toBeGreaterThan(80)
    const handWritten = calls.filter(([, path, label]) => label !== `catalogLabel('${path}'`).map(([, path, label]) => `${path}: ${label}`)
    expect(handWritten).toEqual([])
  })

  it('names every Author field bound to a catalog path with the catalog label', () => {
    const handWritten: string[] = []
    for (const source of [authorSource, authorProtocolSectionsSource]) {
      for (const match of source.matchAll(/<span>([A-Z][^<{}]*)<\/span>/g)) {
        const start = source.lastIndexOf('<label', match.index)
        const end = source.indexOf('</label>', match.index)
        if (start < 0 || end < 0 || source.lastIndexOf('</label>', match.index) > start) continue
        const refs = new Set(Array.from(source.slice(start, end).matchAll(/(?:value|checked)=\{(?:String\()?script\.config((?:\??\.[a-z_0-9]+)+)/g), ref => `config${ref[1].replace(/\?/g, '')}`))
        if (refs.size !== 1) continue
        const [path] = refs
        if (runtimeConfigField(path) && match[1] !== runtimeConfigFieldDisplayLabel(path)) handWritten.push(`${path}: ${match[1]}`)
      }
    }
    expect(handWritten).toEqual([])
  })
})
