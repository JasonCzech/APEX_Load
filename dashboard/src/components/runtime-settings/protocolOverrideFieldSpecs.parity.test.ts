import { describe, expect, it } from 'vitest'

import { RUNTIME_CONFIG_FIELDS, runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import { normalizeRuntimeOverrideFieldPath, RUNTIME_PROTOCOL_OVERRIDE_SECTIONS } from '../runtimeSettingsModel'
import { SCENARIO_BROWSER_CONTROL_PATHS } from '../runtimeTabs/scenarioBrowserControls'
import { JMS_MESSAGE_VPN_HELP, KAFKA_EVENTHUBS_PROFILE_DEFAULTS, SCENARIO_BROWSER_SCRIPT_ONLY, PROTOCOL_OVERRIDE_NUMBER_BOUNDS, protocolOverrideNumberIssue, protocolOverrideProfileDefault, PROTOCOL_OVERRIDE_FIELD_SPECS, PROTOCOL_OVERRIDE_CREDENTIAL_SOURCE_PAIRS, type ProtocolOverrideSpecSection } from './protocolOverrideFieldSpecs'

interface CatalogEntry {
  path: string
  label: string
  /** The generated catalog type (boolean, int, select, string, ...). */
  type: string
  options?: readonly string[]
  /** The catalog Default, or undefined when the entry states none. */
  defaultValue?: unknown
  description: string
}

// The catalog generated from pkg/dsl/config_catalog.go, keyed by override path
// (the catalog path without config.). The catalog's "" choice is kept: it is
// an explicit none, distinct from Inherit.
async function loadCatalog(): Promise<CatalogEntry[]> {
  return RUNTIME_CONFIG_FIELDS.map(field => ({
    path: field.path.replace(/^config\./, ''),
    label: field.label,
    type: field.type,
    options: field.options,
    defaultValue: field.default,
    description: field.description ?? '',
  }))
}

// Java Env fields its own editor (JavaEnvSettingsFields) already renders, and
// the operator runner fields a scenario can never steer.
const JAVA_ENV_EDITOR_FIELDS = new Set([
  'enabled', 'runner_command', 'harness_jar', 'classpath', 'classpath_assets', 'work_dir', 'max_processes',
  'jdk_selection', 'jdk_home', 'additional_vm_parameters', 'use_xbootclasspath', 'dedicated_class_loader',
  'skip_parameter_evaluation', 'jvm_sharing', 'vusers_per_jvm',
])

// Catalog fields the override editor deliberately leaves out. jms.provider: the
// script protocol (jms-solace, jms-servicebus, jms-ibmmq) fixes the provider, and
// run creation refuses any other value, so an override could only restate it.
// appium.evidence.keep_pixels_after_sensitive_input: only the script's author
// may keep pixels after a secret (D-K8); runtime overrides never change it.
// appium.app.file.*: a file is picked in the script editor; a run overrides the
// app by reference.
const NOT_OFFERED_AS_OVERRIDE = new Set([
  'jms.provider', 'appium.evidence.keep_pixels_after_sensitive_input',
  'appium.app.file.file_name', 'appium.app.file.storage_ref', 'appium.app.file.sha256', 'appium.app.file.size_bytes',
])

// The standing database-driver rule: the editor offers SQLite and PostgreSQL (pgx) only.
const RESTRICTED_OPTIONS: Record<string, string[]> = { 'database.driver': ['sqlite', 'postgres'] }

function readRepoFile(relative: string, readFileSync: (url: URL, encoding: string) => string): string {
  return readFileSync(new URL(`../../../../${relative}`, import.meta.url), 'utf8')
}

describe('protocol override field specs parity with pkg/dsl/config_catalog.go', () => {
  it('covers every catalog field of each section, with its label and options', async () => {
    const catalog = await loadCatalog()
    const sections: ProtocolOverrideSpecSection[] = [...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS, 'websocket', 'java_vuser']
    for (const section of sections) {
      const expected = catalog.filter(entry => entry.path.startsWith(`${section}.`) && !NOT_OFFERED_AS_OVERRIDE.has(entry.path))
        .filter(entry => section !== 'java_vuser' || !JAVA_ENV_EDITOR_FIELDS.has(entry.path.slice('java_vuser.'.length)))
      const specs = PROTOCOL_OVERRIDE_FIELD_SPECS[section]
      expect(specs.map(spec => spec.path).sort()).toEqual(expected.map(entry => entry.path).sort())
      for (const entry of expected) {
        const spec = specs.find(candidate => candidate.path === entry.path)!
        expect([entry.path, spec.label]).toEqual([entry.path, entry.label])
        if (spec.unsupported) {
          // The validator refuses every value: only the explicit none (or removal) is offered.
          if (spec.kind === 'map') expect([entry.path, spec.removeOnly]).toEqual([entry.path, true])
          else expect([entry.path, spec.kind, spec.options]).toEqual([entry.path, 'select', ['']])
        } else if (RESTRICTED_OPTIONS[entry.path]) {
          expect(spec.options).toEqual(RESTRICTED_OPTIONS[entry.path])
          for (const option of spec.options ?? []) expect(entry.options).toContain(option)
        } else if (entry.options) {
          expect([entry.path, spec.options]).toEqual([entry.path, entry.options])
        }
      }
    }
  })

  // The editor control follows the catalog type: a boolean becomes a
  // three-state toggle, a number a numeric field, and so on. A string has
  // several controls (credential kinds, URL, multi-line text), and a string
  // with catalog options is a select of them.
  it('renders each field with a control its catalog type allows', async () => {
    const allowed: Record<string, string[]> = {
      boolean: ['bool'],
      int: ['number'],
      float: ['number'],
      select: ['select'],
      string: ['text', 'textarea', 'secret', 'identity', 'url', 'secret_name'],
      string_list: ['list', 'brokers'],
      key_value_map: ['map', 'capabilities'],
      object: ['capabilities'],
      object_list: ['devices'],
    }
    const catalog = new Map((await loadCatalog()).map(entry => [entry.path, entry]))
    const mismatches: string[] = []
    for (const specs of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS)) {
      for (const spec of specs) {
        const entry = catalog.get(spec.path)
        if (!entry || spec.unsupported) continue
        const kinds = [...(allowed[entry.type] ?? []), ...(entry.type === 'string' && entry.options ? ['select'] : [])]
        if (!kinds.includes(spec.kind)) mismatches.push(`${spec.path}: ${entry.type} as ${spec.kind}`)
      }
    }
    expect(mismatches).toEqual([])
  })

  it('uses only paths the API accepts in override_fields', () => {
    for (const specs of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS)) {
      for (const spec of specs) expect([spec.path, normalizeRuntimeOverrideFieldPath(spec.path)]).toEqual([spec.path, spec.path])
    }
  })

  it('marks the catalog Secret leaves as secret controls', () => {
    const secretPaths = RUNTIME_CONFIG_FIELDS.filter(field => field.secret).map(field => field.path.replace(/^config\./, ''))
    const specs = Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()
    for (const spec of specs) {
      if (secretPaths.includes(spec.path)) expect([spec.path, spec.kind]).toEqual([spec.path, 'secret'])
    }
    expect(specs.filter(spec => spec.kind === 'secret').map(spec => spec.path).sort())
      .toEqual(specs.filter(spec => secretPaths.includes(spec.path)).map(spec => spec.path).sort())
  })

  it('bounds every number field by its DSL jsonschema maximum', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const defs = JSON.parse(readRepoFile('docs/dsl.schema.json', readFileSync)).$defs as Record<string, { properties?: Record<string, { $ref?: string; maximum?: number }> }>
    const property = (path: string) => {
      let current = 'ScriptConfig'
      let found: { $ref?: string; maximum?: number } | undefined
      for (const segment of path.split('.')) {
        found = defs[current]?.properties?.[segment]
        if (!found) return undefined
        if (found.$ref) current = found.$ref.split('/').pop() as string
      }
      return found
    }
    const numberPaths = Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat().filter(spec => spec.kind === 'number').map(spec => spec.path)
    for (const path of numberPaths) {
      expect([path, PROTOCOL_OVERRIDE_NUMBER_BOUNDS[path]?.max]).toEqual([path, property(path)?.maximum])
    }
    for (const path of Object.keys(PROTOCOL_OVERRIDE_NUMBER_BOUNDS)) expect(numberPaths).toContain(path)
    // The bounds are the generated catalog's, not a hand-kept table.
    for (const path of numberPaths) expect([path, PROTOCOL_OVERRIDE_NUMBER_BOUNDS[path]?.max]).toEqual([path, runtimeConfigField(path)?.max])
    // The validator-only range of a set tail poll interval (catalog_eventhubs_validation.go).
    const validation = readRepoFile('pkg/dsl/catalog_eventhubs_validation.go', readFileSync)
    expect(validation).toContain('eh.TailPollIntervalMs < 10000 || eh.TailPollIntervalMs > 300000')
    expect(protocolOverrideNumberIssue('eventhubs.tail_poll_interval_ms', 9999)).toBeDefined()
    expect(protocolOverrideNumberIssue('eventhubs.tail_poll_interval_ms', 0)).toBeUndefined()
    expect(protocolOverrideNumberIssue('grpc.max_recv_msg_size', 8388609)).toBeDefined()
  })

  it('takes closed validator vocabularies from the catalog select', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const validation = readRepoFile('pkg/dsl/catalog_kafka_validation.go', readFileSync)
    expect(validation).toContain('o.Mode != "client_credentials"')
    const catalog = await loadCatalog()
    expect(catalog.find(entry => entry.path === 'kafka.oauth.mode')?.options).toEqual(['client_credentials'])
    const spec = Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat().find(candidate => candidate.path === 'kafka.oauth.mode')
    expect([spec?.kind, spec?.options]).toEqual(['select', ['client_credentials']])
  })

  it('never offers a java_http value the embedded validator rejects', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const validation = readRepoFile('pkg/dsl/catalog_java_http_validation.go', readFileSync)
    const rejected = Array.from(validation.matchAll(/"config\.(java_http\.[a-z_]+) is not supported by embedded java_http"/g), match => match[1]).sort()
    expect(rejected).toEqual(['java_http.extractor_type', 'java_http.object_schema', 'java_http.request_mapping'])
    const unsupported = PROTOCOL_OVERRIDE_FIELD_SPECS.java_http.filter(spec => spec.unsupported).map(spec => spec.path).sort()
    expect(unsupported).toEqual(rejected)
    for (const spec of PROTOCOL_OVERRIDE_FIELD_SPECS.java_http.filter(candidate => candidate.unsupported)) {
      if (spec.kind === 'map') expect(spec.removeOnly).toBe(true)
      else expect([spec.path, spec.kind, spec.options]).toEqual([spec.path, 'select', ['']])
    }
    // helper_mode accepts only embedded (sidecar is refused for embedded java_http).
    expect(validation).toMatch(/helper_mode/)
    expect(PROTOCOL_OVERRIDE_FIELD_SPECS.java_http.find(spec => spec.path === 'java_http.helper_mode')?.options).not.toContain('sidecar')
  })

  it('takes clear-only and remove-only from the catalog clear_only marker', () => {
    const problems: string[] = []
    for (const spec of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()) {
      const clearOnly = Boolean(runtimeConfigField(spec.path)?.clear_only)
      if (Boolean(spec.unsupported) !== clearOnly) problems.push(`${spec.path}: unsupported ${String(spec.unsupported)}, catalog clear_only ${String(clearOnly)}`)
      if (Boolean(spec.removeOnly) !== (clearOnly && spec.kind === 'map')) problems.push(`${spec.path}: removeOnly ${String(spec.removeOnly)}, catalog clear_only ${String(clearOnly)}`)
    }
    expect(problems).toEqual([])
    expect(PROTOCOL_OVERRIDE_FIELD_SPECS.kafka.find(spec => spec.path === 'kafka.properties')?.removeOnly).toBe(true)
  })

  it('keeps the validator-only Event Hubs tail poll minimum the catalog does not carry', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const validation = readRepoFile('pkg/dsl/catalog_eventhubs_validation.go', readFileSync)
    const match = validation.match(/TailPollIntervalMs < (\d+) \|\| eh\.TailPollIntervalMs > (\d+)/)
    expect(match).toBeTruthy()
    const field = runtimeConfigField('eventhubs.tail_poll_interval_ms')
    // 0 stays the explicit engine default, so the catalog minimum stays 0 and the validator states the real one.
    expect(field?.min).toBe(0)
    expect(PROTOCOL_OVERRIDE_NUMBER_BOUNDS['eventhubs.tail_poll_interval_ms']).toEqual({ min: Number(match?.[1]), max: Number(match?.[2]) })
    expect(field?.max).toBe(Number(match?.[2]))
  })

  it('shows exactly the catalog Default as the inherited value of every field', async () => {
    // pkg/engine TestConfigCatalogNativeProtocolDefaultsMatchAdapters pins each
    // catalog Default to the adapter constant, so matching the catalog shows
    // what a run uses when no layer sets the field.
    const catalog = await loadCatalog()
    for (const spec of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()) {
      const entry = catalog.find(candidate => candidate.path === spec.path)!
      const expected = entry.defaultValue
      // A plain Go bool reads as false when absent, so an unstated bool default is false.
      if (spec.kind === 'bool') expect([spec.path, spec.defaultValue ?? false]).toEqual([spec.path, expected ?? false])
      // A numeric 0 Default is the unset sentinel (no static value), shown as Inherit.
      else if (spec.kind === 'number' && expected === 0) expect([spec.path, spec.defaultValue ?? 0]).toEqual([spec.path, 0])
      else expect([spec.path, spec.defaultValue]).toEqual([spec.path, expected])
    }
    // The values the earlier hand-kept table corrected, now read from the catalog.
    const specs = Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()
    const defaultOf = (path: string) => specs.find(candidate => candidate.path === path)?.defaultValue
    expect(defaultOf('grpc.use_reflection')).toBe(false)
    expect(defaultOf('grpc.max_recv_msg_size')).toBe(8 << 20)
    expect(defaultOf('java_vuser.action_timeout_ms')).toBe(30000)
    expect(defaultOf('java_vuser.startup_timeout_ms')).toBeUndefined()
    expect(defaultOf('kafka.max_message_bytes')).toBeUndefined()
    expect(defaultOf('eventhubs.auth_type')).toBeUndefined()
    expect(defaultOf('websocket.callback_interval_ms')).toBe(500)
    // Read from the reconnect entry itself (loadCatalog splits entries), not the next Default in the file.
    expect(defaultOf('websocket.reconnect')).toBe(true)
  })

  it('shows the catalog help for the Solace message VPN', async () => {
    const catalog = await loadCatalog()
    const description = catalog.find(entry => entry.path === 'jms.message_vpn')!.description
    expect(description).toContain(JMS_MESSAGE_VPN_HELP)
    expect(PROTOCOL_OVERRIDE_FIELD_SPECS.jms.find(spec => spec.path === 'jms.message_vpn')?.help).toBe(JMS_MESSAGE_VPN_HELP)
  })

  it('shows the eventhubs Kafka profile defaults the engine fills in (pkg/protocol/kafka/kafka.go)', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const kafka = readRepoFile('pkg/protocol/kafka/kafka.go', readFileSync)
    const profileBlock = /if k\.cfg\.Profile == "eventhubs" \{([\s\S]*?)\n\t\}\n/.exec(kafka)?.[1] ?? ''
    expect(profileBlock).toMatch(new RegExp(`if k\\.cfg\\.SecurityProtocol == "" \\{\\s*k\\.cfg\\.SecurityProtocol = "${KAFKA_EVENTHUBS_PROFILE_DEFAULTS.security_protocol}"`))
    expect(profileBlock).toMatch(new RegExp(`if k\\.cfg\\.SASLMechanism == "" \\{\\s*k\\.cfg\\.SASLMechanism = "${KAFKA_EVENTHUBS_PROFILE_DEFAULTS.sasl_mechanism}"`))
    expect(profileBlock).toContain(`if k.cfg.SASLMechanism == "${KAFKA_EVENTHUBS_PROFILE_DEFAULTS.sasl_mechanism}" && k.cfg.SASLUsername == "" {\n\t\t\tk.cfg.SASLUsername = "${KAFKA_EVENTHUBS_PROFILE_DEFAULTS.sasl_username}"`)
    const eventhubs = (values: Record<string, unknown>) => (path: string) => values[path]
    expect(protocolOverrideProfileDefault('kafka.security_protocol', eventhubs({ 'kafka.profile': 'eventhubs' }))).toBe('sasl_ssl')
    expect(protocolOverrideProfileDefault('kafka.sasl_mechanism', eventhubs({ 'kafka.profile': 'eventhubs' }))).toBe('plain')
    expect(protocolOverrideProfileDefault('kafka.sasl_username', eventhubs({ 'kafka.profile': 'eventhubs' }))).toBe('$ConnectionString')
    expect(protocolOverrideProfileDefault('kafka.sasl_username', eventhubs({ 'kafka.profile': 'eventhubs', 'kafka.sasl_mechanism': 'oauthbearer' }))).toBeUndefined()
    expect(protocolOverrideProfileDefault('kafka.security_protocol', eventhubs({}))).toBeUndefined()
    expect(kafka).toContain('k.cfg.MaxMessageBytes = EventHubsProfileMaxMessageBytes')
    expect(kafka).toMatch(new RegExp(`const EventHubsProfileMaxMessageBytes = 1 << 20\\b`))
    expect(KAFKA_EVENTHUBS_PROFILE_DEFAULTS.max_message_bytes).toBe(1 << 20)
    expect(protocolOverrideProfileDefault('kafka.max_message_bytes', eventhubs({ 'kafka.profile': 'eventhubs' }))).toBe(1048576)
    expect(protocolOverrideProfileDefault('kafka.max_message_bytes', eventhubs({}))).toBeUndefined()
    // catalog_kafka_validation.go and kafka.go trim and lowercase the profile before comparing.
    expect(kafka).toMatch(/Profile:\s+strings\.ToLower\(strings\.TrimSpace\(stringValue\(cfg, "kafka_profile"\)\)\)/)
    expect(protocolOverrideProfileDefault('kafka.security_protocol', eventhubs({ 'kafka.profile': ' EventHubs ' }))).toBe('sasl_ssl')
  })
})

describe('protocol credential source pairs parity with pkg/api', () => {
  it('pairs the same credential halves as runtimeCredentialSourcePairs, in both directions', async () => {
    // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const source = readFileSync(new URL('../../../../pkg/api/runtime_credential_sources.go', import.meta.url), 'utf8') as string
    const table = /var runtimeCredentialSourcePairs = \[\]\[2\]string\{([\s\S]*?)\n\}/.exec(source)?.[1] ?? ''
    const goPairs: Record<string, string> = {}
    for (const match of table.matchAll(/\{"([a-z_.]+)", "([a-z_.]+)"\}/g)) {
      goPairs[match[1]] = match[2]
      goPairs[match[2]] = match[1]
    }
    expect(Object.keys(goPairs).length).toBeGreaterThanOrEqual(8)
    expect(Object.fromEntries(Object.entries(PROTOCOL_OVERRIDE_CREDENTIAL_SOURCE_PAIRS).sort())).toEqual(Object.fromEntries(Object.entries(goPairs).sort()))
    // Every half is an override field the editor offers.
    const specPaths = new Set(Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat().map(spec => spec.path))
    for (const path of Object.keys(goPairs)) expect(specPaths.has(path), path).toBe(true)
  })
})

describe('scenario browser override fields parity with pkg/dsl/config_catalog.go', () => {
  const scenarioBrowserFields = RUNTIME_CONFIG_FIELDS.filter(field => field.path.startsWith('config.browser.') && field.scopes.includes('scenario'))
  const scriptOnly = (path: string) => SCENARIO_BROWSER_SCRIPT_ONLY.some(entry => path === entry.prefix || path.startsWith(`${entry.prefix}.`))

  it('gives every scenario-scoped browser setting a control, or names it as edited on the script', () => {
    const missing = scenarioBrowserFields
      .map(field => field.path.replace(/^config\./, ''))
      .filter(path => !SCENARIO_BROWSER_CONTROL_PATHS.includes(path) && !scriptOnly(path))
    expect(missing).toEqual([])
    expect(scenarioBrowserFields.length).toBeGreaterThan(40)
  })

  it('offers only scenario-scoped catalog browser settings, with the catalog label and options', () => {
    const byPath = new Map(scenarioBrowserFields.map(field => [field.path.replace(/^config\./, ''), field]))
    for (const path of SCENARIO_BROWSER_CONTROL_PATHS) {
      expect([path, byPath.has(path), scriptOnly(path)]).toEqual([path, true, false])
    }
    for (const spec of PROTOCOL_OVERRIDE_FIELD_SPECS.browser) {
      const field = byPath.get(spec.path)!
      expect([spec.path, spec.label]).toEqual([spec.path, field.label])
      if (field.options) expect([spec.path, spec.options]).toEqual([spec.path, field.options])
    }
  })
})

