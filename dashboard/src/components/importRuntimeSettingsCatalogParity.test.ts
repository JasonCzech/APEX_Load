import { describe, expect, it } from 'vitest'
import catalogSource from '../../../pkg/dsl/config_catalog.go?raw'
import javaHTTPValidationSource from '../../../pkg/dsl/catalog_java_http_validation.go?raw'
import contractFields from '../../../pkg/api/import_settings_fields.json'
import {
 CANONICAL_RUNTIME_GROUP_IDS,
 IMPORT_CLEAR_ONLY_PATHS,
 IMPORT_NARROWED_SELECT_PATHS,
 importRuntimeFields,
 mergeImportRuntimeFields,
 resolveCanonicalRuntimeGroup,
 type RemoteImportRuntimeField,
} from './importRuntimeSettingsModel'

// The offline import catalog stands in for GET /scripts/import/settings/fields
// when the server list has not arrived. These tests read the server's own
// sources (pkg/dsl/config_catalog.go and pkg/api/import_settings_fields.json)
// so the fallback cannot drift from what the import POST accepts.

type CatalogEntry = { path: string; group: string; type: string; options?: string[]; protocols: string[]; scopes: string[]; secret: boolean; triState: boolean; defaultTrue: boolean }

function parseCatalog(source: string): CatalogEntry[] {
 const constants: Record<string, string> = {}
 for (const match of source.matchAll(/^\s*(ConfigGroup\w+|ConfigFieldType\w+|ConfigScope\w+)\s*=\s*"([^"]*)"/gm)) constants[match[1]] = match[2]
 const lists: Record<string, string[]> = {}
 const parseList = (body: string) => body.split(',').map(item => item.trim()).filter(Boolean).map(item => item.startsWith('"') ? JSON.parse(item) as string : constants[item])
 for (const match of source.matchAll(/^\s*(\w+)\s*=\s*\[\]string\{([^}]*)\}/gm)) lists[match[1]] = parseList(match[2])
 const body = source.slice(source.indexOf('var canonicalConfigCatalog'))
 const entries: CatalogEntry[] = []
 for (const block of body.split(/\n\t\{\n/).slice(1)) {
  const end = block.indexOf('\n\t},')
  const text = `${end >= 0 ? block.slice(0, end) : block}\n`
  const get = (key: string) => text.match(new RegExp(`\\t\\t${key}:\\s*(.+?),\\n`))?.[1]
  const list = (value?: string) => value == null ? undefined : value.startsWith('[]string{') ? parseList(value.slice('[]string{'.length, -1)) : lists[value]
  const path = get('Path')
  if (!path) continue // not a field entry: a constant or helper block
  entries.push({
   path: JSON.parse(path) as string,
   group: constants[get('Group') || ''],
   type: constants[get('Type') || ''],
   options: list(get('Options')),
   protocols: list(get('Protocols')) || [],
   scopes: list(get('Scopes')) ?? ['<unparsed>'],
   secret: get('Secret') === 'true',
   triState: get('TriState') === 'true',
   defaultTrue: get('Default') === 'true',
  })
 }
 return entries
}

const catalog = parseCatalog(catalogSource)
const byPath = new Map(catalog.map(entry => [entry.path, entry]))
// WebSocket rows are tagged http too (HTTP scripts run ws_* steps on them) but
// are filed under their own WebSocket category; the protocol family test below
// covers their groups.
const httpOrSoapImport = catalog.filter(entry => entry.scopes.includes('import') && !entry.path.startsWith('config.websocket.') && entry.protocols.some(protocol => ['*', 'http', 'soap'].includes(protocol)))
const editableScalar = (entry: CatalogEntry) => !entry.secret && !['key_value_map', 'object_list', 'object'].includes(entry.type)
// The remaining protocol families the import editor covers. A catalog secret
// field is offered too, as a Credentials reference.
const PROTOCOL_FAMILIES = ['kafka', 'jms', 'eventhubs', 'grpc', 'websocket', 'database', 'network', 'appium', 'java_http', 'java_vuser', 'browser']
const protocolImport = catalog.filter(entry => entry.scopes.includes('import') && entry.protocols.some(protocol => PROTOCOL_FAMILIES.some(family => protocol === family || (family === 'jms' && protocol.startsWith('jms')))))
const editableField = (entry: CatalogEntry) => !['key_value_map', 'object_list', 'object'].includes(entry.type)
const contractByPath = new Map((contractFields as Array<{ path: string; options?: string[] }>).map(field => [field.path, field]))
// Settings DSL validation rejects whenever they hold a value: the editor offers
// them clear-only (a stored value can be removed), never as typed entry.
const validationRejectedPaths = Array.from(javaHTTPValidationSource.matchAll(/"(config\.java_http\.[a-z_]+) is not supported by embedded java_http"/g), match => match[1]).sort()
const resolvedGroupId = (path: string) => CANONICAL_RUNTIME_GROUP_IDS[resolveCanonicalRuntimeGroup('HTTP', path)]

// Fixed values DSL validation accepts (pkg/dsl/validate.go validateWebRuntime*)
// for selects the import editor offers. The Go catalog declares the web runtime
// ones as selects too, guarded by TestConfigCatalogOptionsMatchValidators.
const DSL_ENUMS_FOR_CATALOG_STRINGS: Record<string, string[]> = {
 'config.web_runtime.network_simulation.preset': ['56k', 'dsl', 't1', '10mbps'],
 'config.web_runtime.streaming.mode': ['adaptive', 'fixed'],
 'config.web_runtime.streaming.bandwidth_estimation': ['rolling', 'instant'],
 // Browser identity selects come from the emulation catalog; the import contract lists them as text.
 'config.browser_emulation.browser_type': ['chrome', 'edge', 'firefox', 'safari', 'ie'],
 'config.browser_emulation.platform': ['windows', 'macos', 'linux', 'android', 'ios'],
}

describe('offline import runtime catalog parity with pkg/dsl/config_catalog.go', () => {
 it('parses the catalog', () => {
  expect(catalog.length).toBeGreaterThan(300)
  // Retired fields have an empty scope list; an unparsed one would read as <unparsed>.
  expect(catalog.filter(entry => !entry.group || !entry.type || entry.scopes.includes('<unparsed>') || !entry.protocols.length).map(entry => entry.path)).toEqual([])
 })

 it('offers every editable import-scope HTTP and SOAP catalog field', () => {
  const offered = new Set(importRuntimeFields.map(field => field.path))
  expect(httpOrSoapImport.filter(editableScalar).map(entry => entry.path).filter(path => !offered.has(path))).toEqual([])
 })

 it('offers every editable import-scope field of the remaining protocol families, secrets as Credentials references', () => {
  const offered = new Map(importRuntimeFields.map(field => [field.path, field]))
  expect(protocolImport.filter(editableField).map(entry => entry.path).filter(path => !offered.has(path))).toEqual([])
  const secretFields = [...httpOrSoapImport, ...protocolImport].filter(entry => entry.secret && editableField(entry))
  expect(secretFields.length).toBeGreaterThan(10)
  expect(secretFields.filter(entry => !offered.get(entry.path)?.credentialReference).map(entry => entry.path)).toEqual([])
  // Only a catalog secret (or the proxy username, which the import refuses as
  // a typed literal) takes a reference; every other field accepts typed values.
  expect(importRuntimeFields.filter(field => field.credentialReference && !byPath.get(field.path)?.secret).map(field => field.path)).toEqual(['config.http.proxy.username'])
 })

 it('offers settings that validation always rejects only as clear-only, offline and after the served list merges', () => {
  expect(validationRejectedPaths).toContain('config.java_http.object_schema')
  const editableRejected = validationRejectedPaths.filter(path => protocolImport.some(entry => entry.path === path && editableField(entry)))
  expect(editableRejected).toEqual(['config.java_http.object_schema'])
  expect([...IMPORT_CLEAR_ONLY_PATHS].sort()).toEqual(editableRejected)
  const served = protocolImport.filter(editableField).map(entry => ({ path: entry.path, type: entry.type, group: entry.group, options: entry.options, protocols: entry.protocols, secret: entry.secret }))
  for (const fields of [importRuntimeFields, mergeImportRuntimeFields(served), mergeImportRuntimeFields(served, [])]) {
   const offered = new Map(fields.map(field => [field.path, field]))
   expect(editableRejected.filter(path => offered.get(path)?.clearOnly !== true)).toEqual([])
   expect(fields.filter(field => field.clearOnly).map(field => field.path).sort()).toEqual(editableRejected)
  }
 })

 it('files each protocol family setting under its catalog group', () => {
  const mismatches = importRuntimeFields
   .filter(field => protocolImport.includes(byPath.get(field.path)!))
   .filter(field => field.groupId !== byPath.get(field.path)!.group)
   .map(field => `${field.path}: ${field.groupId} != ${byPath.get(field.path)!.group}`)
  expect(mismatches).toEqual([])
 })

 it('files each HTTP and SOAP setting under the catalog group, offline and for rows without a field', () => {
  const offlineMismatches = importRuntimeFields
   .filter(field => byPath.has(field.path) && httpOrSoapImport.includes(byPath.get(field.path)!))
   .filter(field => field.groupId !== byPath.get(field.path)!.group)
   .map(field => `${field.path}: ${field.groupId} != ${byPath.get(field.path)!.group}`)
  expect(offlineMismatches).toEqual([])
  const resolverMismatches = httpOrSoapImport
   .filter(entry => resolvedGroupId(entry.path) !== entry.group)
   .map(entry => `${entry.path}: ${resolvedGroupId(entry.path)} != ${entry.group}`)
  expect(resolverMismatches).toEqual([])
 })

 it('offers only select values the import POST accepts', () => {
  const problems: string[] = []
  for (const field of importRuntimeFields.filter(candidate => candidate.type === 'select')) {
   const entry = byPath.get(field.path)
   const contract = contractByPath.get(field.path)?.options
   // The POST validates against the contract list when it has one, else the catalog list.
   const accepted = contract?.length ? contract : entry?.options?.filter(option => option !== '') ?? DSL_ENUMS_FOR_CATALOG_STRINGS[field.path]
   if (!accepted) { // reported through problems, so the expect below fails
    problems.push(`${field.path}: no server-side option list`)
    continue
   }
   if (field.options?.some(option => option === '')) problems.push(`${field.path}: lists a blank option`)
   const rejected = (field.options || []).filter(option => !accepted.includes(option))
   if (rejected.length) problems.push(`${field.path}: rejected ${rejected.join(', ')}`)
   const missing = accepted.filter(option => !(field.options || []).includes(option))
   if (missing.length && !IMPORT_NARROWED_SELECT_PATHS.has(field.path)) problems.push(`${field.path}: missing ${missing.join(', ')}`)
  }
  expect(problems).toEqual([])
 })

 it('offers browser capture settings with the values the browser runtime implements', () => {
  const offered = new Map(importRuntimeFields.map(field => [field.path, field]))
  // har_capture_policy is a legacy alias that overrides har_capture: only har_capture is edited.
  expect(byPath.get('config.browser.har_capture_policy')?.scopes).toEqual([])
  expect(offered.has('config.browser.har_capture_policy')).toBe(false)
  expect(offered.get('config.browser.har_capture')?.options).toEqual(['off', 'on_error', 'on_sla_breach', 'manual', 'always'])
  expect(offered.get('config.browser.capture_screenshots')?.options).toEqual(['off', 'on_error', 'per_action'])
  expect(offered.get('config.browser.device_profile')).toMatchObject({ type: 'select', options: byPath.get('config.browser.device_profile')?.options?.filter(option => option !== '') })
 })

 it('keeps catalog-string selects in step with DSL validation', () => {
  for (const [path, values] of Object.entries(DSL_ENUMS_FOR_CATALOG_STRINGS)) {
   expect(importRuntimeFields.find(field => field.path === path)?.options, path).toEqual(values)
  }
 })

 it('uses an editor type the catalog type can hold', () => {
  const compatible: Record<string, string[]> = {
   string: ['text', 'select'],
   int: ['number', 'signed'],
   float: ['number', 'signed'],
   boolean: ['boolean'],
   select: ['select'],
   string_list: ['lines'],
  }
  const mismatches = importRuntimeFields
   .filter(field => byPath.has(field.path))
   .filter(field => !(compatible[byPath.get(field.path)!.type] || []).includes(field.type))
   .map(field => `${field.path}: ${field.type} for ${byPath.get(field.path)!.type}`)
  expect(mismatches).toEqual([])
 })

 // A TriState boolean that defaults on (the adapter runs it when no layer sets
 // it) must not read an absent value as off.
 it('marks a catalog TriState boolean that defaults on as three-state offline', () => {
  const missing = importRuntimeFields
   .filter(field => field.type === 'boolean' && byPath.get(field.path)?.triState && byPath.get(field.path)?.defaultTrue && !field.triState)
   .map(field => field.path)
  expect(missing).toEqual([])
  expect(importRuntimeFields.find(field => field.path === 'config.websocket.reconnect')?.triState).toBe(true)
 })

 it('takes the served options and group over the offline ones once the field list arrives', () => {
  const served: RemoteImportRuntimeField[] = [
   { path: 'config.think_time.type', category: 'Think time', group: 'think_time', type: 'select', options: ['none', 'fixed'] },
   { path: 'config.http.user_agent', category: 'HTTP', group: 'target_identity', type: 'text' },
   { path: 'config.run_logic.termination_mode', category: 'Run logic', group: 'run_logic_pacing', type: 'select', options: ['', 'duration', 'iterations'] },
   { path: 'config.web_runtime.streaming.mode', category: 'HTTP', group: 'protocol_behavior_session', type: 'text' },
   { path: 'config.kafka.oauth.mode', category: 'Kafka', group: 'security_proxy_auth', type: 'text' },
   { path: 'config.soap.namespaces', category: 'SOAP', group: 'protocol_behavior_session', type: 'object' },
  ]
  const merged = mergeImportRuntimeFields(served)
  expect(merged.find(field => field.path === 'config.think_time.type')?.options).toEqual(['none', 'fixed'])
  expect(merged.find(field => field.path === 'config.http.user_agent')?.group).toBe('Target & identity')
  expect(merged.find(field => field.path === 'config.run_logic.termination_mode')?.options).toEqual(['duration', 'iterations'])
  // A served string keeps the offline select of DSL-validated values.
  expect(merged.find(field => field.path === 'config.web_runtime.streaming.mode')).toMatchObject({ type: 'select', options: ['adaptive', 'fixed'] })
  expect(merged.find(field => field.path === 'config.kafka.oauth.mode')).toMatchObject({ type: 'select', options: ['client_credentials'] })
  expect(merged.find(field => field.path === 'config.soap.namespaces')).toBeUndefined()
 })
})
