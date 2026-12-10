import { describe, expect, it } from 'vitest'
import groupEditorSource from '../RuntimeSettingsGroupEditor.tsx?raw'
import httpSoapSpecControlSource from '../runtimeTabs/HttpSoapSpecOverrideFields.tsx?raw'
import httpSoapSpecSource from './httpSoapOverrideFieldSpecs.ts?raw'
import debuggerSource from '../ScriptReplayDebuggerView.tsx?raw'
import { RUN_EVIDENCE_REDACTION_LABEL } from '../runEvidenceRedactionCopy'
import { RUNTIME_WORKSPACE_CATEGORIES } from '../runtimeWorkspaceModel'
import { getCanonicalGroupForSection } from './canonicalRuntimeTaxonomy'
import { AUTH_TYPE_OPTIONS, PROXY_MODE_OPTIONS, runtimeSelectOptionLabel } from './scenarioOverrideOptions'
import { PROTOCOL_RUNTIME_SELECT_OPTIONS } from '../protocolRuntimeOptions'
import {
  RUNTIME_CONFIG_FIELDS,
  RUNTIME_CONFIG_GROUPS,
  runtimeConfigField,
  runtimeConfigFieldDisplayLabel,
} from '../../types/generated/runtimeConfigCatalog'
import { DEBUG_OVERRIDE_FIELDS } from '../debugSessionOverrideFields'
import {
  IMPORT_RUNTIME_GROUP_LABELS as IMPORT_GROUP_LABELS,
  IMPORT_RUNTIME_GROUP_ID_BY_LABEL as IMPORT_GROUP_IDS,
  HTTP_FAMILY_PROTOCOLS,
  IMPORT_NARROWED_SELECT_PATHS,
  importRuntimeFields,
  mergeImportRuntimeFields,
} from '../importRuntimeSettingsModel'
import { CANONICAL_RUNTIME_GROUPS } from './canonicalRuntimeTaxonomy'
import { effectiveRuntimeFieldLabel, SCRIPT_KEY_PATHS } from './effectiveRuntimeSummaryModel'
import { PROTOCOL_OVERRIDE_FIELD_SPECS } from './protocolOverrideFieldSpecs'
import { HTTP_SOAP_OVERRIDE_FIELD_SPECS } from './httpSoapOverrideFieldSpecs'

// The group editor and the tabs split out of it (one file per canonical group).
const groupEditorTabSources = Object.values(import.meta.glob<string>([
  '../runtimeTabs/TargetIdentityOverrideTab.tsx',
  '../runtimeTabs/ThinkTimeOverrideTab.tsx',
  '../runtimeTabs/RunLogicPacingOverrideTabs.tsx',
  '../runtimeTabs/ErrorsLoggingOverrideTab.tsx',
  '../runtimeTabs/TransactionSlaOverrideTab.tsx',
  '../runtimeTabs/HttpTransportOverrideTab.tsx',
  '../runtimeTabs/BrowserEmulationOverrideTab.tsx',
], { query: '?raw', import: 'default', eager: true }))
const groupEditorSources = [groupEditorSource, ...groupEditorTabSources].join('\n')

// The Author view and the section files split out of it, one per canonical group.
const authorSources = Object.values(import.meta.glob<string>(['../ScriptRuntimeSettings*.tsx', '!../ScriptRuntimeSettings*.test.tsx'], { query: '?raw', import: 'default', eager: true }))
const authorSource = authorSources.join('\n')

// Every surface names a setting the way pkg/dsl/config_catalog.go does, read
// through the generated catalog: the catalog label, or the declared short label
// in the import review (whose rows sit under their subgroup), with the unit.

/** The catalog group of a block's leaves (every leaf of one block shares it). */
function presenceBlockGroup(path: string): string | undefined {
  const groups = new Set(RUNTIME_CONFIG_FIELDS.filter(field => field.path.startsWith(`config.${path}.`)).map(field => field.group))
  return groups.size === 1 ? [...groups][0] : undefined
}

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
    // Map, list and object settings keep their catalog type: a key/value table or JSON editor.
    const CATALOG_IMPORT_TYPES: Record<string, string> = { string: 'text', int: 'number', float: 'number', boolean: 'boolean', select: 'select', string_list: 'lines', key_value_map: 'key_value_map', object_list: 'object_list', object: 'object' }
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
      if (spec.kind === 'presence') {
        // A presence switch (the SOAP timestamp) edits a block the catalog
        // lists only by its leaves: it takes their group and the shared
        // read-only view's name for the block.
        expect([spec.path, spec.label, spec.group]).toEqual([spec.path, effectiveRuntimeFieldLabel(spec.path), presenceBlockGroup(spec.path)])
        continue
      }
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
    // The group editor's own fields and those of the tabs split out of it.
    expect(groupEditorTabSources).toHaveLength(7)
    const calls = Array.from(groupEditorSources.matchAll(/\b(?:field|renderField)\('([^']+)', ([^,]+?)(?:, '([a-z]+)')?\)?, /g))
    // The HTTP fields the shared spec control renders take the same catalog label.
    expect(httpSoapSpecControlSource).toContain('const label = editorRuntimeFieldLabel(spec.path)')
    expect(calls.length + HTTP_SOAP_OVERRIDE_FIELD_SPECS.filter(spec => !spec.editor).length).toBeGreaterThan(80)
    // base_url takes the protocol's name for it (WebSocket URL, gRPC target),
    // as Author does; the catalog row covers only the HTTP family.
    const handWritten = calls
      .filter(([, path, label]) => label !== `catalogLabel('${path}'` && !(path === 'base_url' && label === 'baseUrlLabel'))
      .map(([, path, label]) => `${path}: ${label}`)
    expect(handWritten).toEqual([])
  })

  it('names every Author field bound to a catalog path with the catalog label', () => {
    // The view and its section files (target, think time, run logic and pacing, errors and logging, HTTP, browser emulation, protocols).
    expect(authorSources.length).toBeGreaterThanOrEqual(9)
    const handWritten: string[] = []
    for (const source of authorSources) {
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

  it('names redact_run_evidence with the catalog label in the Author, scenario, import and debugger views', () => {
    expect(RUN_EVIDENCE_REDACTION_LABEL).toBe(runtimeConfigField('log.redact_run_evidence')?.label)
    expect(importRuntimeFields.find(field => field.path === 'config.log.redact_run_evidence')?.label).toBe(RUN_EVIDENCE_REDACTION_LABEL)
    expect(debuggerSource).toContain('<th scope="row">{RUN_EVIDENCE_REDACTION_LABEL}</th>')
    expect(debuggerSource).not.toContain('Redact run evidence<')
  })

  it('offers the debugger only catalog option values, in the catalog group of each field', () => {
    const drift: string[] = []
    for (const spec of DEBUG_OVERRIDE_FIELDS) {
      if (spec.kind === 'presence') {
        if (spec.group !== presenceBlockGroup(spec.path)) drift.push(`${spec.path}: group ${spec.group}`)
        continue
      }
      const field = runtimeConfigField(spec.path)!
      if (spec.group !== field.group) drift.push(`${spec.path}: group ${spec.group}`)
      if (spec.kind !== 'select') continue
      const accepted = field.options ?? []
      for (const option of spec.options ?? []) if (!accepted.includes(option.value)) drift.push(`${spec.path}: ${option.value}`)
      // "normal" is the accepted legacy spelling of gaussian, never offered.
      for (const value of accepted) if (value !== '' && !(spec.path === 'think_time.type' && value === 'normal') && !(spec.options ?? []).some(option => option.value === value)) drift.push(`${spec.path}: misses ${value}`)
    }
    expect(drift).toEqual([])
    expect(DEBUG_OVERRIDE_FIELDS.find(spec => spec.path === 'http.proxy_mode')?.options).toBe(PROXY_MODE_OPTIONS)
    expect(DEBUG_OVERRIDE_FIELDS.find(spec => spec.path === 'http.auth.type')?.options).toBe(AUTH_TYPE_OPTIONS)
  })

  it('takes the proxy mode and auth scheme options of the Author and scenario editors from the shared tables', () => {
    for (const source of [authorSource, httpSoapSpecSource]) {
      expect(source).toContain('PROXY_MODE_OPTIONS')
      expect(source).toContain('AUTH_TYPE_OPTIONS')
      expect(source).not.toMatch(/<option value="(basic|negotiate_any|system|pac)">/)
    }
  })

  it('gives each select value one label for the Author view and the override editor', () => {
    for (const [path, options] of Object.entries(PROTOCOL_RUNTIME_SELECT_OPTIONS)) {
      for (const option of options) expect(runtimeSelectOptionLabel(path.replace(/^config\./, ''), option.value)).toBe(option.label)
    }
    expect(runtimeSelectOptionLabel('eventhubs.auth_type', 'aad')).toBe('Azure AD (managed identity)')
    expect(runtimeSelectOptionLabel('config.http.proxy_mode', 'pac')).toBe('PAC script')
  })

  it('files each Author section under the group the taxonomy and catalog give it', () => {
    for (const category of RUNTIME_WORKSPACE_CATEGORIES) {
      const groupId = getCanonicalGroupForSection(category.id)
      expect([category.id, category.canonicalGroupId, category.group]).toEqual([category.id, groupId, RUNTIME_CONFIG_GROUPS.find(group => group.id === groupId)?.label])
    }
  })
})
