import { describe, expect, it } from 'vitest'
import javaHTTPValidationSource from '../../../pkg/dsl/catalog_java_http_validation.go?raw'
import importSettingsHandlerSource from '../../../pkg/api/handlers_import_settings.go?raw'
import { RUNTIME_CONFIG_FIELDS } from '../types/generated/runtimeConfigCatalog'
import {
 IMPORT_RUNTIME_GROUP_ID_BY_LABEL,
 IMPORT_CLEAR_ONLY_PATHS,
 IMPORT_NARROWED_SELECT_PATHS,
 IMPORT_REVIEW_ONLY_PATHS,
 importRuntimeFields,
 mergeImportRuntimeFields,
 resolveCanonicalRuntimeGroup,
 type RemoteImportRuntimeField,
} from './importRuntimeSettingsModel'

// The offline import catalog stands in for GET /scripts/import/settings/fields
// when the server list has not arrived. These tests read the server's own
// sources (the catalog generated from pkg/dsl/config_catalog.go, and the
// import narrowing table in pkg/api/handlers_import_settings.go) so the
// fallback cannot drift from what the import POST accepts.

type CatalogEntry = { path: string; group: string; type: string; options?: string[]; protocols: string[]; scopes: string[]; secret: boolean; importReference: boolean; sealed?: string; clearOnly: boolean; triState: boolean; defaultTrue: boolean }

const catalog: CatalogEntry[] = RUNTIME_CONFIG_FIELDS.map(field => ({
 path: field.path,
 group: field.group,
 type: field.type,
 options: field.options ? [...field.options] : undefined,
 protocols: [...field.protocols],
 scopes: [...field.scopes],
 secret: Boolean(field.secret),
 importReference: Boolean(field.import_reference),
 sealed: field.sealed,
 clearOnly: Boolean(field.clear_only),
 triState: Boolean(field.tri_state),
 defaultTrue: field.default === true,
}))
const byPath = new Map(catalog.map(entry => [entry.path, entry]))
// WebSocket rows are tagged http too (HTTP scripts run ws_* steps on them) but
// are filed under their own WebSocket category; the protocol family test below
// covers their groups.
const httpOrSoapImport = catalog.filter(entry => entry.scopes.includes('import') && !entry.path.startsWith('config.websocket.') && entry.protocols.some(protocol => ['*', 'http', 'soap'].includes(protocol)))
const STRUCTURED_TYPES = ['key_value_map', 'object_list', 'object']
const nonSecret = (entry: CatalogEntry) => !entry.secret
// The remaining protocol families the import editor covers. A catalog secret
// field is offered too, as a Credentials reference.
const PROTOCOL_FAMILIES = ['kafka', 'jms', 'eventhubs', 'grpc', 'websocket', 'database', 'network', 'appium', 'java_http', 'java_vuser', 'sap_gui', 'browser']
const protocolImport = catalog.filter(entry => entry.scopes.includes('import') && entry.protocols.some(protocol => PROTOCOL_FAMILIES.some(family => protocol === family || (family === 'jms' && protocol.startsWith('jms')))))
const scalarField = (entry: CatalogEntry) => !STRUCTURED_TYPES.includes(entry.type)
const structuredImport = catalog.filter(entry => entry.scopes.includes('import') && STRUCTURED_TYPES.includes(entry.type))
const catalogClearOnly = catalog.filter(entry => entry.clearOnly && entry.scopes.includes('import')).map(entry => entry.path).sort()
// The selects the import POST narrows below the catalog (importNarrowedSelectOptions).
const narrowedTable = importSettingsHandlerSource.match(/var importNarrowedSelectOptions = map\[string\]\[\]string\{([\s\S]*?)\n\}/)?.[1] ?? ''
const serverNarrowedOptions = new Map(Array.from(narrowedTable.matchAll(/"(config\.[a-z_.]+)": \{([^}]*)\}/g), match => [match[1], Array.from(match[2].matchAll(/"([^"]*)"/g), option => option[1])]))
// Settings DSL validation rejects whenever they hold a value: the editor offers
// them clear-only (a stored value can be removed), never as typed entry.
const validationRejectedPaths = Array.from(javaHTTPValidationSource.matchAll(/"(config\.java_http\.[a-z_]+) is not supported by embedded java_http"/g), match => match[1]).sort()
const resolvedGroupId = (path: string) => IMPORT_RUNTIME_GROUP_ID_BY_LABEL[resolveCanonicalRuntimeGroup('HTTP', path)]

// Fixed values DSL validation accepts (pkg/dsl/validate.go validateWebRuntime*)
// for selects the import editor offers. The Go catalog declares the web runtime
// ones as selects too, guarded by TestConfigCatalogOptionsMatchValidators.
const DSL_ENUMS_FOR_CATALOG_STRINGS: Record<string, string[]> = {
 'config.web_runtime.network_simulation.preset': ['56k', 'dsl', 't1', '10mbps', '3g', '4g', 'lte', '5g_sub6', '5g_mmwave', 'fiber'],
 'config.web_runtime.streaming.mode': ['adaptive', 'fixed'],
 'config.web_runtime.streaming.bandwidth_estimation': ['rolling', 'instant'],
 // Browser identity selects come from the emulation catalog.
 'config.browser_emulation.browser_type': ['chrome', 'edge', 'firefox', 'safari', 'ie'],
 'config.browser_emulation.platform': ['windows', 'macos', 'linux', 'android', 'ios'],
}

describe('offline import runtime catalog parity with pkg/dsl/config_catalog.go', () => {
 it('reads the import narrowing table', () => {
  expect(Object.fromEntries(serverNarrowedOptions)).toEqual({
   'config.http.tls.min_version': ['1.2', '1.3'],
   'config.http.tls.max_version': ['1.2', '1.3'],
  })
 })

 it('offers no operator-owned Java runner setting', () => {
  const offered = new Set(importRuntimeFields.map(field => field.path))
  const operatorOwned = ['config.java_vuser.enabled', 'config.java_vuser.runner_command', 'config.java_vuser.harness_jar', 'config.java_vuser.work_dir', 'config.java_vuser.max_processes']
  expect(operatorOwned.filter(path => offered.has(path) || byPath.get(path)?.scopes.includes('import'))).toEqual([])
 })

 it('parses the catalog', () => {
  expect(catalog.length).toBeGreaterThan(300)
  // Retired fields have an empty scope list; an unparsed one would read as <unparsed>.
  expect(catalog.filter(entry => !entry.group || !entry.type || entry.scopes.includes('<unparsed>') || !entry.protocols.length).map(entry => entry.path)).toEqual([])
 })

 it('offers every editable import-scope HTTP and SOAP catalog field', () => {
  const offered = new Set(importRuntimeFields.map(field => field.path))
  expect(httpOrSoapImport.filter(nonSecret).map(entry => entry.path).filter(path => !offered.has(path))).toEqual([])
 })

 it('offers every editable import-scope field of the remaining protocol families, secrets as Credentials references', () => {
  const offered = new Map(importRuntimeFields.map(field => [field.path, field]))
  expect(protocolImport.map(entry => entry.path).filter(path => !offered.has(path))).toEqual([])
  const secretFields = [...httpOrSoapImport, ...protocolImport].filter(entry => entry.secret && scalarField(entry))
  expect(secretFields.length).toBeGreaterThan(10)
  expect(secretFields.filter(entry => !offered.get(entry.path)?.credentialReference).map(entry => entry.path)).toEqual([])
  // Exactly a catalog secret or an import_reference row (a value the import's
  // masking hides) takes a reference, with no path exceptions; every other
  // field accepts typed values, the browser HTTP credentials username included
  // although the override lifecycle always seals it.
  const catalogReference = (entry: CatalogEntry | undefined) => Boolean(entry && scalarField(entry) && (entry.secret || entry.importReference))
  expect(importRuntimeFields.filter(field => Boolean(field.credentialReference) !== catalogReference(byPath.get(field.path))).map(field => field.path)).toEqual([])
  expect(importRuntimeFields.filter(field => field.credentialReference && !byPath.get(field.path)?.secret).length).toBeGreaterThan(0)
  expect(byPath.get('config.browser.http_credentials.username')?.sealed).toBe('always')
  expect(importRuntimeFields.find(field => field.path === 'config.browser.http_credentials.username')?.credentialReference).toBeFalsy()
 })

 it('offers settings that validation always rejects only as clear-only, offline and after the served list merges', () => {
  expect(validationRejectedPaths).toEqual(['config.java_http.extractor_type', 'config.java_http.object_schema', 'config.java_http.request_mapping'])
  // Every setting java_http validation refuses is an import-scope clear-only catalog row.
  expect(validationRejectedPaths.filter(path => !catalogClearOnly.includes(path))).toEqual([])
  expect([...IMPORT_CLEAR_ONLY_PATHS].sort()).toEqual(catalogClearOnly)
  const served = protocolImport.map(entry => ({ path: entry.path, type: entry.type, group: entry.group, options: entry.options, protocols: entry.protocols, secret: entry.secret, clear_only: entry.clearOnly }))
  const servedWithoutFlag = served.map(field => ({ ...field, clear_only: undefined }))
  for (const fields of [importRuntimeFields, mergeImportRuntimeFields(served), mergeImportRuntimeFields(served, []), mergeImportRuntimeFields(servedWithoutFlag, [])]) {
   const offered = new Map(fields.map(field => [field.path, field]))
   expect(catalogClearOnly.filter(path => offered.get(path)?.clearOnly !== true)).toEqual([])
   expect(fields.filter(field => field.clearOnly).map(field => field.path).sort()).toEqual(catalogClearOnly)
  }
 })

 it('lists every import-scope map, list and object setting, editable unless named review-only', () => {
  expect(structuredImport.length).toBeGreaterThan(15)
  const reviewOnly = [...IMPORT_REVIEW_ONLY_PATHS].sort()
  // The review-only list names import-scope structured settings only, so a stale entry fails.
  expect(reviewOnly.filter(path => !structuredImport.some(entry => entry.path === path))).toEqual([])
  const served = structuredImport.map(entry => ({ path: entry.path, type: entry.type, group: entry.group, protocols: entry.protocols, clear_only: entry.clearOnly }))
  for (const fields of [importRuntimeFields, mergeImportRuntimeFields(served, [])]) {
   const offered = new Map(fields.map(field => [field.path, field]))
   const problems = structuredImport.flatMap(entry => {
    const field = offered.get(entry.path)
    if (!field) return [`${entry.path}: no row`]
    if (field.type !== entry.type) return [`${entry.path}: ${field.type} for ${entry.type}`]
    if (Boolean(field.readOnly) !== IMPORT_REVIEW_ONLY_PATHS.has(entry.path)) return [`${entry.path}: readOnly ${Boolean(field.readOnly)}`]
    return field.groupId === entry.group ? [] : [`${entry.path}: ${field.groupId} != ${entry.group}`]
   })
   expect(problems).toEqual([])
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
   const contract = serverNarrowedOptions.get(field.path)
   // The POST validates against its narrowed list when it has one, else the catalog list.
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
   key_value_map: ['key_value_map'],
   object_list: ['object_list'],
   object: ['object'],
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
  // A served map keeps its key/value editor whatever type spelling arrives.
  expect(merged.find(field => field.path === 'config.soap.namespaces')).toMatchObject({ type: 'key_value_map', category: 'SOAP' })
 })

 it('takes the served category and type of a known setting over the offline ones', () => {
  const offline = new Map(importRuntimeFields.map(field => [field.path, field]))
  expect(offline.get('config.http.max_redirects')).toMatchObject({ type: 'signed' })
  const served: RemoteImportRuntimeField[] = [
   { path: 'config.http.max_redirects', category: 'Transport', group: 'transport_connections', type: 'int', label: 'Redirect limit' },
   { path: 'config.http.request_timeout_ms', category: 'HTTP', group: 'transport_connections', type: 'int', label: 'Whole request timeout', unit: 'ms' },
   { path: 'config.http.proxy.url', category: 'Proxy', group: 'security_proxy_auth', type: 'text', label: 'Proxy address' },
   { path: 'config.http.user_agent', category: 'HTTP', group: 'target_identity', type: 'text' },
  ]
  const merged = new Map(mergeImportRuntimeFields(served).map(field => [field.path, field]))
  // A server that refuses a negative value serves number, and the editor follows.
  expect(merged.get('config.http.max_redirects')).toMatchObject({ type: 'number', category: 'Transport' })
  // The legacy Proxy category still folds into HTTP.
  expect(merged.get('config.http.proxy.url')).toMatchObject({ category: 'HTTP' })
  // Labels come from the generated catalog, the same Go source the server
  // reads, so every surface names a setting alike.
  for (const path of ['config.http.max_redirects', 'config.http.request_timeout_ms', 'config.http.proxy.url', 'config.http.user_agent']) {
   expect(merged.get(path)?.label).toBe(offline.get(path)!.label)
  }
  expect(merged.get('config.http.user_agent')?.type).toBe('text')
 })
})

describe('import setting effects', () => {
 it('describe the max in-flight cap in the catalog terms (iterations, not VUsers)', async () => {
  const { runtimeSettingEffects } = await import('./importRuntimeSettingNotes')
  const effect = runtimeSettingEffects['config.run_logic.max_in_flight']
  expect(effect).toMatch(/iterations/)
  expect(effect).not.toMatch(/virtual users|VUsers/i)
 })
})
