import { describe, expect, it } from 'vitest'

import catalogSource from '../../../../pkg/dsl/config_catalog.go?raw'
import { RUNTIME_CONFIG_FIELDS } from '../../types/generated/runtimeConfigCatalog'
import { DEBUG_OVERRIDE_FIELDS } from '../debugSessionOverrideFields'
import { getRuntimeFieldLocation } from './canonicalRuntimeTaxonomy'
import { HTTP_SOAP_OVERRIDE_FIELD_SPECS, type HttpSoapOverrideFieldKind } from './httpSoapOverrideFieldSpecs'

// Every HTTP and SOAP override path in pkg/dsl/config_catalog.go has exactly
// one field spec, and the scenario editor and the debugger take the field's
// control kind, options and bounds from it.

const OVERRIDE_SCOPES = ['scenario', 'debug']

const catalogOverrideFields = RUNTIME_CONFIG_FIELDS
  .filter(field => /^config\.(http|soap)\./.test(field.path) && field.scopes.some(scope => OVERRIDE_SCOPES.includes(scope)))
  .map(field => ({ ...field, path: field.path.replace(/^config\./, '') }))

/** The control kinds a catalog type may take. */
const KINDS_FOR_TYPE: Record<string, readonly HttpSoapOverrideFieldKind[]> = {
  boolean: ['tri'],
  int: ['number'],
  float: ['number'],
  select: ['select'],
  string: ['text', 'url', 'username', 'secret'],
  string_list: ['list'],
  key_value_map: ['map'],
  object_list: ['object_list'],
}

// The empty choice of these selects is the editor's Inherit, not a value it offers.
const EMPTY_IS_INHERIT = new Set(['http.proxy_mode'])

describe('HTTP and SOAP override field specs parity with pkg/dsl/config_catalog.go', () => {
  it('lists every catalog HTTP and SOAP override path exactly once', () => {
    const paths = HTTP_SOAP_OVERRIDE_FIELD_SPECS.map(spec => spec.path)
    expect(new Set(paths).size).toBe(paths.length)
    expect([...paths].sort()).toEqual(catalogOverrideFields.map(field => field.path).sort())
    // The generated catalog is the Go catalog: each path is declared there.
    for (const path of paths) expect(catalogSource, path).toContain(`"config.${path}"`)
  })

  it('gives each field a control that fits its catalog type, credential flag and default', () => {
    const problems: string[] = []
    for (const spec of HTTP_SOAP_OVERRIDE_FIELD_SPECS) {
      const field = catalogOverrideFields.find(candidate => candidate.path === spec.path)!
      if (!(KINDS_FOR_TYPE[field.type] ?? []).includes(spec.kind)) problems.push(`${spec.path}: ${spec.kind} for a ${field.type}`)
      if (Boolean(field.secret) !== (spec.kind === 'secret')) problems.push(`${spec.path}: secret ${String(field.secret)} but kind ${spec.kind}`)
      // A tri-state's engine default is the catalog's (httpSoapSpecDefaultOn), so nothing here can drift from it.
      if (field.max !== undefined && spec.max !== undefined && spec.max !== field.max) problems.push(`${spec.path}: max ${spec.max}, catalog ${field.max}`)
      if (field.min !== undefined && spec.min !== undefined && spec.min < field.min) problems.push(`${spec.path}: min ${spec.min} below catalog ${field.min}`)
      // 0 reads as Inherit only where the catalog says unset and 0 are the same
      // setting; a nullable (pointer) leaf keeps 0 as a value of its own.
      if (spec.zeroInherits && field.nullable) problems.push(`${spec.path}: zeroInherits on a nullable catalog field`)
    }
    expect(problems).toEqual([])
  })

  it('offers exactly the catalog options for every select the shared control or the debugger renders', () => {
    const problems: string[] = []
    for (const spec of HTTP_SOAP_OVERRIDE_FIELD_SPECS.filter(candidate => candidate.kind === 'select' && (!candidate.editor || candidate.debug))) {
      const accepted = catalogOverrideFields.find(field => field.path === spec.path)?.options ?? []
      const offered = (spec.options ?? []).map(option => option.value)
      if (offered.length === 0) problems.push(`${spec.path}: no options`)
      if (offered.includes('')) problems.push(`${spec.path}: offers a blank option (Inherit is the control's own)`)
      const expected = accepted.filter(value => value !== '')
      if ([...offered].sort().join() !== [...expected].sort().join()) problems.push(`${spec.path}: offers ${offered.join(', ')}, catalog ${accepted.join(', ')}`)
      // The catalog's "" is an explicit none the control offers apart from Inherit.
      if (accepted.includes('') && !spec.explicitEmptyLabel && !EMPTY_IS_INHERIT.has(spec.path)) problems.push(`${spec.path}: the catalog "" choice has no explicitEmptyLabel`)
    }
    expect(problems).toEqual([])
  })

  it('places each field on the HTTP tab or SOAP section the Author view renders it in', () => {
    const problems: string[] = []
    for (const spec of HTTP_SOAP_OVERRIDE_FIELD_SPECS) {
      const location = getRuntimeFieldLocation(spec.path, spec.tab === 'soap' ? 'soap' : 'http')
      const where = spec.tab === 'soap' ? location?.section : location?.httpTransportTab
      if (where !== spec.tab) problems.push(`${spec.path}: tab ${spec.tab}, Author ${JSON.stringify(location)}`)
    }
    expect(problems).toEqual([])
  })

  it('builds the debugger HTTP and SOAP session fields from the debug specs', () => {
    const debugSpecs = HTTP_SOAP_OVERRIDE_FIELD_SPECS.filter(spec => spec.debug)
    const debugFields = DEBUG_OVERRIDE_FIELDS.filter(field => /^(http|soap)\./.test(field.path) && field.kind !== 'presence')
    expect(debugFields.map(field => field.path)).toEqual(debugSpecs.map(spec => spec.path))
    for (const spec of debugSpecs) {
      const field = debugFields.find(candidate => candidate.path === spec.path)!
      expect(field.kind, spec.path).toBe(spec.kind)
      // The same option list, not a copy that could drift.
      expect(field.options, spec.path).toBe(spec.options)
      expect([field.min, field.max, field.explicitEmptyLabel, field.requiresUsernameToken ?? false], spec.path)
        .toEqual([spec.min, spec.max, spec.explicitEmptyLabel, spec.requiresUsernameToken ?? false])
      expect(field.scope, spec.path).toBe(spec.path.startsWith('soap.') ? 'soap' : 'http')
    }
  })
})
