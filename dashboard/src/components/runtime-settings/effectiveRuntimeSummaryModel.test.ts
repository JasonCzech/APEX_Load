import { describe, expect, it, vi } from 'vitest'

import type { PartialRuntimeSettingsOverride } from '../../types/runtimeSettings'
import type { ScriptConfig } from '../../types/scripts'
import { effectiveRuntimeGroupSources, effectiveRuntimeSourcesFromManifest } from './effectiveRuntimeSources'
import { buildEffectiveRuntimeSummary, describeEffectiveRuntimeSection, effectiveRuntimeCategoryFor, effectiveRuntimeFieldLabel, effectiveRuntimeSummaryFor, formatEffectiveRuntimeValue, hasCuratedRuntimeFieldLabel, PROTOCOL_SCRIPT_KEY_PATHS, SCRIPT_KEY_PATHS, type EffectiveRuntimeSummary } from './effectiveRuntimeSummaryModel'
import { PROTOCOL_OVERRIDE_FIELD_SPECS, protocolOverrideFieldLabel } from './protocolOverrideFieldSpecs'
import { RUNTIME_CATALOG_FIELDS } from './runtimeCatalogFieldMirror'
import { runtimeSelectOptionLabel } from './scenarioOverrideOptions'

function entry(summary: EffectiveRuntimeSummary, path: string) {
  for (const category of summary.categories) {
    const found = category.entries.find(item => item.path === path)
    if (found) return { ...found, category: category.id, categoryLabel: category.label }
  }
  return undefined
}

/** Entries an override layer (group or scenario) supplies. */
function overrideEntryCount(summary: EffectiveRuntimeSummary): number {
  return summary.categories.flatMap(category => category.entries).filter(item => item.provenance === 'group_override' || item.provenance === 'scenario_default').length
}

function allText(summary: EffectiveRuntimeSummary): string {
  return summary.categories.flatMap(category => category.entries.map(item => `${item.label} ${item.text} ${item.secretName ?? ''}`)).join('\n')
}

describe('buildEffectiveRuntimeSummary', () => {
  it('lays a partial group row over a v1 scenario section path by path', () => {
    const group: PartialRuntimeSettingsOverride = {
      http: { tls: { max_version: '1.2' } },
      override_fields: ['http.tls.max_version'],
    }
    const scenario: PartialRuntimeSettingsOverride = { http: { request_timeout_ms: 45000, tls: { min_version: '1.1' } } }
    const summary = buildEffectiveRuntimeSummary({ name: 'Checkout', protocol: 'http', row: group }, scenario)

    expect(entry(summary, 'http.tls.max_version')).toMatchObject({ provenance: 'group_override', text: '1.2', label: 'Maximum TLS version', category: 'security_proxy_auth', categoryLabel: 'Security, proxy & auth' })
    expect(entry(summary, 'http.tls.min_version')).toMatchObject({ provenance: 'scenario_default', text: '1.1' })
    expect(entry(summary, 'http.request_timeout_ms')).toMatchObject({ provenance: 'scenario_default', text: '45000 ms (45 s)', category: 'transport_connections' })
    // The v1 scenario section replaces the script's http section whole.
    expect(entry(summary, 'http')).toMatchObject({ kind: 'section', provenance: 'scenario_default' })
    expect(overrideEntryCount(summary)).toBe(4)
  })

  it('lists for a browser group only the HTTP rows the browser reads, from partial and whole v1 rows', () => {
    const scenario: PartialRuntimeSettingsOverride = {
      http: { request_timeout_ms: 45000, proxy_mode: 'custom', proxy: { url: 'http://proxy:3128' }, tls: { min_version: '1.2' }, http_errors_as_warnings: true },
      log: { level: 'debug' },
      override_fields: ['http.request_timeout_ms', 'http.proxy_mode', 'http.proxy.url', 'http.tls.min_version', 'http.http_errors_as_warnings', 'log.level'],
    }
    const browser = buildEffectiveRuntimeSummary({ name: 'Shop', protocol: 'browser', scriptConfig: { http: { version: '2' } } as ScriptConfig }, scenario)
    for (const path of ['http.request_timeout_ms', 'http.proxy_mode', 'http.proxy.url', 'http.tls.min_version', 'http.version']) {
      expect(entry(browser, path), path).toBeUndefined()
    }
    expect(entry(browser, 'http.http_errors_as_warnings')).toMatchObject({ provenance: 'scenario_default', text: 'Enabled' })
    expect(entry(browser, 'log.level')).toMatchObject({ provenance: 'scenario_default' })

    const wholeSection = buildEffectiveRuntimeSummary({ name: 'Shop', protocol: 'Browser', row: { http: { proxy: { url: 'http://proxy:3128' }, request_timeout_ms: 10000, http_errors_as_warnings: true } } })
    expect(entry(wholeSection, 'http.proxy')).toBeUndefined()
    expect(entry(wholeSection, 'http.proxy.url')).toBeUndefined()
    expect(entry(wholeSection, 'http.request_timeout_ms')).toBeUndefined()
    expect(entry(wholeSection, 'http.http_errors_as_warnings')).toMatchObject({ provenance: 'group_override' })

    // The same rows still list in full for an HTTP group.
    const http = buildEffectiveRuntimeSummary({ name: 'Api', protocol: 'http' }, scenario)
    expect(entry(http, 'http.proxy_mode')).toMatchObject({ provenance: 'scenario_default' })
    expect(entry(http, 'http.request_timeout_ms')).toMatchObject({ provenance: 'scenario_default' })
  })

  it('lists for a Kafka group only the settings Kafka reads, and every row for a group of unknown protocol', () => {
    const scenario: PartialRuntimeSettingsOverride = {
      base_url: 'https://shop.example.test',
      http: { request_timeout_ms: 45000, proxy_mode: 'custom', tls: { min_version: '1.2' } },
      kafka: { client_id: 'orders' },
      log: { level: 'debug' },
      override_fields: ['base_url', 'http.request_timeout_ms', 'http.proxy_mode', 'http.tls.min_version', 'kafka.client_id', 'log.level'],
    } as PartialRuntimeSettingsOverride
    const kafka = buildEffectiveRuntimeSummary({ name: 'Orders', protocol: 'kafka', scriptConfig: { base_url: '', http: { version: '2' } } as ScriptConfig, row: { http: { request_timeout_ms: 1000 } } }, scenario)
    for (const path of ['base_url', 'http', 'http.request_timeout_ms', 'http.proxy_mode', 'http.tls.min_version', 'http.version']) {
      expect(entry(kafka, path), path).toBeUndefined()
    }
    expect(entry(kafka, 'kafka.client_id')).toMatchObject({ provenance: 'scenario_default' })
    expect(entry(kafka, 'log.level')).toMatchObject({ provenance: 'scenario_default' })

    // No protocol, or one the catalog does not name, keeps every row.
    for (const protocol of [undefined, '', 'mystery']) {
      const unknown = buildEffectiveRuntimeSummary({ name: 'Orders', protocol }, scenario)
      for (const path of ['base_url', 'http.request_timeout_ms', 'http.proxy_mode', 'http.tls.min_version', 'kafka.client_id', 'log.level']) {
        expect(entry(unknown, path), `${protocol}: ${path}`).toMatchObject({ provenance: 'scenario_default' })
      }
    }
  })

  it('keeps v1 whole-section semantics: a v1 group section hides the scenario leaves it omits', () => {
    const group: PartialRuntimeSettingsOverride = { http: { request_timeout_ms: 10000 } }
    const scenario: PartialRuntimeSettingsOverride = { http: { tls: { max_version: '1.3' } }, override_fields: ['http.tls.max_version'] }
    const summary = buildEffectiveRuntimeSummary({ name: 'Checkout', row: group }, scenario)

    expect(entry(summary, 'http')).toMatchObject({ kind: 'section', provenance: 'group_override' })
    expect(entry(summary, 'http.request_timeout_ms')).toMatchObject({ provenance: 'group_override', text: '10000 ms (10 s)' })
    expect(entry(summary, 'http.tls.max_version')).toMatchObject({ provenance: 'group_override', kind: 'cleared' })
  })

  it('shows an explicit partial clear as the engine default, and an empty v1 section as a section', () => {
    const summary = buildEffectiveRuntimeSummary(
      { name: 'Checkout', row: { override_fields: ['http.connect_timeout_ms'] } },
      { think_time: {} } as PartialRuntimeSettingsOverride,
    )
    expect(entry(summary, 'http.connect_timeout_ms')).toMatchObject({ kind: 'cleared', provenance: 'group_override', text: 'Not set (engine default applies)' })
    expect(entry(summary, 'think_time')).toMatchObject({ kind: 'section', provenance: 'scenario_default', category: 'think_time' })
  })

  it('shows SOAP version, fault handling and WS-Security with the masked credentials hidden', () => {
    const group: PartialRuntimeSettingsOverride = {
      soap: {
        version: '1.2',
        fault_handling: { fail_on_fault: false },
        ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]', password_type: 'PasswordDigest', nonce: true } },
      },
      override_fields: ['soap.version', 'soap.fault_handling.fail_on_fault', 'soap.ws_security'],
    }
    const summary = buildEffectiveRuntimeSummary({ name: 'Orders', protocol: 'soap', row: group })

    expect(entry(summary, 'soap.version')).toMatchObject({ text: 'SOAP 1.2', label: 'SOAP protocol version', category: 'protocol_behavior_session' })
    expect(entry(summary, 'soap.fault_handling.fail_on_fault')).toMatchObject({ text: 'Disabled', label: 'Fail action on SOAP fault' })
    expect(entry(summary, 'soap.ws_security.username_token.username')).toMatchObject({ kind: 'stored_secret', category: 'security_proxy_auth' })
    expect(entry(summary, 'soap.ws_security.username_token.password')).toMatchObject({ kind: 'stored_secret', text: 'Stored secret (hidden)' })
    expect(entry(summary, 'soap.ws_security.username_token.password_type')).toMatchObject({ text: 'PasswordDigest' })
    expect(entry(summary, 'soap.ws_security.username_token.nonce')).toMatchObject({ text: 'Enabled' })
    expect(entry(summary, 'soap.ws_security')).toMatchObject({ kind: 'section' })
    expect(allText(summary)).not.toContain('[REDACTED]')
  })

  it('never reads the mask as a value: masked URLs keep their shape and credential leaves stay hidden', () => {
    const scenario: PartialRuntimeSettingsOverride = {
      base_url: 'https://[REDACTED]:[REDACTED]@api.example.test/v1?token=[REDACTED]',
      http: { auth: { type: 'bearer', token: 'typed-token-value' }, default_headers: { Authorization: '[REDACTED]', 'X-Trace': 'on' } },
      override_fields: ['base_url', 'http.auth', 'http.default_headers'],
    }
    const summary = buildEffectiveRuntimeSummary({ name: 'Api' }, scenario)

    expect(entry(summary, 'base_url')).toMatchObject({ kind: 'value', label: 'Base URL', category: 'target_identity', provenance: 'scenario_default' })
    expect(entry(summary, 'base_url')?.text).toBe('https://***@api.example.test/v1?token=***')
    expect(entry(summary, 'http.auth.token')).toMatchObject({ kind: 'hidden', text: 'Set (hidden)' })
    expect(entry(summary, 'http.auth.type')).toMatchObject({ text: 'Bearer token' })
    expect(entry(summary, 'http.default_headers.Authorization')).toMatchObject({ kind: 'stored_secret' })
    expect(entry(summary, 'http.default_headers.X-Trace')).toMatchObject({ text: 'on', label: 'Default request headers X-Trace' })
    const text = allText(summary)
    expect(text).not.toContain('[REDACTED]')
    expect(text).not.toContain('typed-token-value')
  })

  it('shows project-secret references as references and controller-owned ones as stored secrets', () => {
    const scenario: PartialRuntimeSettingsOverride = {
      env: { API_HOST: '{{secret.CHECKOUT_HOST}}', RUN_ID: '{{ secret.APEX_RUNTIME_OVERRIDE_ENV_RUN_ID }}', REGION: 'east' },
    }
    const summary = buildEffectiveRuntimeSummary({ name: 'Api' }, scenario)

    expect(entry(summary, 'env.API_HOST')).toMatchObject({ kind: 'secret_reference', secretName: 'CHECKOUT_HOST', label: 'Environment variable API_HOST', category: 'other' })
    expect(entry(summary, 'env.RUN_ID')).toMatchObject({ kind: 'stored_secret' })
    expect(entry(summary, 'env.REGION')).toMatchObject({ kind: 'value', text: 'east' })
    expect(formatEffectiveRuntimeValue('env.API_HOST', '{{secret.CHECKOUT_HOST}}')).toBe('Secret reference {{secret.CHECKOUT_HOST}}')
  })

  it('falls back to the script for key fields no override covers, and stamps the group iteration count', () => {
    const script = { base_url: 'https://shop.example.test', http: { tls: { max_version: '1.3' }, version: 'h2' }, run_logic: { iterations: 1 } } as ScriptConfig
    const summary = buildEffectiveRuntimeSummary(
      { name: 'Checkout', protocol: 'http', iterations: 9, iterationOverride: 9, iterationOverrideKnown: true, scriptConfig: script, row: { base_url: 'https://override.example.test' } },
    )

    expect(entry(summary, 'base_url')).toMatchObject({ provenance: 'group_override', text: 'https://override.example.test' })
    expect(entry(summary, 'http.tls.max_version')).toMatchObject({ provenance: 'script', text: '1.3' })
    expect(entry(summary, 'http.version')).toMatchObject({ provenance: 'script', text: 'h2' })
    expect(entry(summary, 'run_logic.iterations')).toMatchObject({ provenance: 'group_override', text: '9' })
    expect(entry(summary, 'soap.version')).toBeUndefined()
    expect(summary.scriptKnown).toBe(true)
  })

  it('does not treat a listed java_vuser block as a whole-section replacement', () => {
    const summary = buildEffectiveRuntimeSummary({ name: 'Java', row: { java_vuser: { jdk_selection: 'specified' }, override_fields: ['java_vuser'] } })
    expect(entry(summary, 'java_vuser')).toBeUndefined()
    expect(entry(summary, 'java_vuser.jdk_selection')).toMatchObject({ provenance: 'group_override', text: 'specified' })
  })

  it('orders categories by the canonical taxonomy and returns none without overrides', () => {
    const summary = buildEffectiveRuntimeSummary({ name: 'Mixed' }, { log_level: 'debug', base_url: 'https://a.example.test', think_time: { type: 'fixed', mean_ms: 100 } })
    expect(summary.categories.map(category => category.id)).toEqual(['target_identity', 'think_time', 'errors_logging_diagnostics'])
    expect(entry(summary, 'log.level')).toMatchObject({ text: 'debug', label: 'VUser log level' })
    expect(buildEffectiveRuntimeSummary({ name: 'Plain' }).categories).toEqual([])
  })

  it('attributes iterations to the layer that supplies them, not to the group, when the group sets none', () => {
    const scenario: PartialRuntimeSettingsOverride = { run_logic: { iterations: 5 }, override_fields: ['run_logic.iterations'] }
    const summary = buildEffectiveRuntimeSummary({ name: 'Checkout', iterations: 5, iterationOverrideKnown: true }, scenario)
    expect(entry(summary, 'run_logic.iterations')).toMatchObject({ provenance: 'scenario_default', text: '5' })

    // A legacy row (no iteration_override_known): the effective count without a layer claim,
    // unless a row supplies that same count.
    expect(entry(buildEffectiveRuntimeSummary({ name: 'Legacy', iterations: 7 }), 'run_logic.iterations')).toMatchObject({ text: '7', provenance: undefined })
    expect(entry(buildEffectiveRuntimeSummary({ name: 'Legacy', iterations: 5 }, scenario), 'run_logic.iterations')).toMatchObject({ text: '5', provenance: 'scenario_default' })
    // A count no layer sets is the script cap an iteration-terminated run kept.
    expect(entry(buildEffectiveRuntimeSummary({ name: 'Kept', iterations: 3, iterationOverrideKnown: true }), 'run_logic.iterations')).toMatchObject({ text: '3', provenance: 'script' })
  })

  it('shows continue on error as the API resolved it', () => {
    const resolution = (source: string, effective: boolean) => ({ effective, source, scenario_value: true, scenario_explicit: false })
    const v1Group: PartialRuntimeSettingsOverride = { error_handling: { max_retries: 2 } }
    // The policy default (source scenario_default) is no layer's value: it reads as Default, not as the scenario row.
    const cases: Array<[string, boolean, string, string | undefined]> = [['group', false, 'group_override', undefined], ['scenario', false, 'scenario_default', undefined], ['script', false, 'script', undefined], ['scenario_default', true, 'engine_default', 'Default']]
    for (const [source, effective, provenance, provenanceLabel] of cases) {
      const summary = buildEffectiveRuntimeSummary({ name: 'Checkout', row: v1Group, continueOnError: resolution(source, effective) })
      expect(entry(summary, 'error_handling.continue_on_error')).toMatchObject({ provenance, text: effective ? 'Enabled' : 'Disabled' })
      expect(entry(summary, 'error_handling.continue_on_error')?.provenanceLabel).toBe(provenanceLabel)
    }
  })

  it('resolves continue on error without the API resolution: a section that omits it states nothing', () => {
    // A v1 scenario section without the field: the scenario's enabled-by-default policy applies.
    const v1Scenario: PartialRuntimeSettingsOverride = { error_handling: { max_retries: 2 } }
    const plain = buildEffectiveRuntimeSummary({ name: 'Checkout', scriptConfig: { run_logic: {} } as ScriptConfig }, v1Scenario)
    expect(entry(plain, 'error_handling.continue_on_error')).toMatchObject({ provenance: 'engine_default', provenanceLabel: 'Default', text: 'Enabled' })
    expect(entry(plain, 'error_handling')?.text).toContain('except continue on error')
    // The script's own value applies when no layer states one.
    const scripted = buildEffectiveRuntimeSummary({ name: 'Checkout', scriptConfig: { error_handling: { continue_on_error: false } } as ScriptConfig }, v1Scenario)
    expect(entry(scripted, 'error_handling.continue_on_error')).toMatchObject({ provenance: 'script', text: 'Disabled' })
    // A v1 group section that omits it does not hide the scenario's explicit false.
    const layered = buildEffectiveRuntimeSummary(
      { name: 'Checkout', row: { error_handling: { max_retries: 1 } } },
      { error_handling: { continue_on_error: false }, override_fields: ['error_handling.continue_on_error'] },
    )
    expect(entry(layered, 'error_handling.continue_on_error')).toMatchObject({ provenance: 'scenario_default', text: 'Disabled' })
  })

  it('shows a closed-model script iteration cap as overridden by a duration schedule', () => {
    const script = { run_logic: { iterations: 1 } } as ScriptConfig
    const duration = buildEffectiveRuntimeSummary({ name: 'Checkout', iterationOverrideKnown: true, scriptConfig: script, scheduleTerminationMode: 'duration' })
    expect(entry(duration, 'run_logic.iterations')).toMatchObject({ provenance: 'script', text: 'Script cap 1 (overridden by the schedule)' })
    const iterationSchedule = buildEffectiveRuntimeSummary({ name: 'Checkout', scriptConfig: script, scheduleTerminationMode: 'iterations' })
    expect(entry(iterationSchedule, 'run_logic.iterations')).toMatchObject({ provenance: 'script', text: '1' })
    const open = buildEffectiveRuntimeSummary({ name: 'Checkout', scriptConfig: { run_logic: { iterations: 1, workload_model: 'open' } } as ScriptConfig })
    expect(entry(open, 'run_logic.iterations')).toMatchObject({ text: '1' })
    const iterationScript = buildEffectiveRuntimeSummary({ name: 'Checkout', scriptConfig: { run_logic: { iterations: 1, termination_mode: 'iterations' } } as ScriptConfig })
    expect(entry(iterationScript, 'run_logic.iterations')).toMatchObject({ text: '1' })
  })

  it('shows no script cap for a script that sets none (0) under a duration schedule', () => {
    const summary = buildEffectiveRuntimeSummary({ name: 'Checkout', iterationOverrideKnown: true, scriptConfig: { run_logic: { iterations: 0 } } as ScriptConfig, scheduleTerminationMode: 'duration' })
    expect(entry(summary, 'run_logic.iterations')).toBeUndefined()
    expect(allText(summary)).not.toContain('Script cap 0')
  })

  it('shows a native protocol group its own script settings', () => {
    const scriptConfig = { kafka: { brokers: ['broker-1:9092'], topic: 'orders' }, http: { request_timeout_ms: 45000 } } as ScriptConfig
    const kafka = buildEffectiveRuntimeSummary({ name: 'Producer', protocol: 'kafka', scriptConfig })
    expect(entry(kafka, 'kafka.topic')).toMatchObject({ provenance: 'script', text: 'orders' })
    expect(entry(kafka, 'kafka.brokers')).toMatchObject({ provenance: 'script' })
    const http = buildEffectiveRuntimeSummary({ name: 'Browse', protocol: 'http', scriptConfig })
    expect(entry(http, 'kafka.topic')).toBeUndefined()
    expect(entry(http, 'http.request_timeout_ms')).toMatchObject({ provenance: 'script' })
  })

  it('carries the API iteration override and continue-on-error resolution from stored groups and manifest scripts', () => {
    const resolution = { effective: false, source: 'scenario', scenario_value: false, scenario_explicit: true }
    const [group] = effectiveRuntimeGroupSources([{ name: 'Checkout', script_id: 's', script_name: 'S', protocol: 'http', vusers: 1, iterations: 5, iteration_override_known: true, continue_on_error: resolution }])
    const summary = buildEffectiveRuntimeSummary(group, { run_logic: { iterations: 5 }, override_fields: ['run_logic.iterations'] })
    expect(entry(summary, 'run_logic.iterations')).toMatchObject({ provenance: 'scenario_default', text: '5' })
    expect(entry(summary, 'error_handling.continue_on_error')).toMatchObject({ provenance: 'scenario_default', text: 'Disabled' })
    const manifest = { scripts: [{ group_name: 'Checkout', iterations: 5, continue_on_error: resolution }] } as unknown as Parameters<typeof effectiveRuntimeSourcesFromManifest>[0]
    expect(effectiveRuntimeSourcesFromManifest(manifest).groups[0].continueOnError).toEqual(resolution)
  })

  it('reads a listed plain boolean with no stored value as Disabled, and a listed pointer boolean as not set', () => {
    const scriptConfig = { base_url: '', kafka: { mock: true }, grpc: { use_reflection: true }, error_handling: { continue_on_error: true }, http: { connect_timeout_ms: 900, keep_alive: false } } as ScriptConfig
    const row: PartialRuntimeSettingsOverride = { override_fields: ['kafka.mock', 'grpc.use_reflection', 'http.connect_timeout_ms', 'http.keep_alive'] }
    const summary = buildEffectiveRuntimeSummary({ name: 'Checkout', row, scriptConfig })
    expect(entry(summary, 'kafka.mock')).toMatchObject({ kind: 'value', text: 'Disabled', provenance: 'group_override' })
    expect(entry(summary, 'grpc.use_reflection')).toMatchObject({ kind: 'value', text: 'Disabled', provenance: 'group_override' })
    expect(entry(summary, 'http.connect_timeout_ms')).toMatchObject({ kind: 'cleared', text: 'Not set (engine default applies)' })
    expect(entry(summary, 'http.keep_alive')).toMatchObject({ kind: 'cleared', provenance: 'group_override' })
  })

  it('reads a listed boolean under a pointer block as Disabled when a lower layer carries the block, and as not set when none does', () => {
    const row: PartialRuntimeSettingsOverride = { override_fields: ['jms.tls.insecure_skip_verify'] }
    const withBlock = { base_url: '', jms: { tls: { insecure_skip_verify: true } } } as ScriptConfig
    expect(entry(buildEffectiveRuntimeSummary({ name: 'Checkout', row, scriptConfig: withBlock }), 'jms.tls.insecure_skip_verify'))
      .toMatchObject({ kind: 'value', text: 'Disabled', provenance: 'group_override' })
    const scenarioBlock: PartialRuntimeSettingsOverride = { override_fields: ['jms.tls'], jms: { tls: { ca_file: '/ca.pem' } } } as PartialRuntimeSettingsOverride
    expect(entry(buildEffectiveRuntimeSummary({ name: 'Checkout', row }, scenarioBlock), 'jms.tls.insecure_skip_verify'))
      .toMatchObject({ kind: 'value', text: 'Disabled', provenance: 'group_override' })
    const noBlock = { base_url: '', jms: { broker_url: 'tcp://broker' } } as ScriptConfig
    expect(entry(buildEffectiveRuntimeSummary({ name: 'Checkout', row, scriptConfig: noBlock }), 'jms.tls.insecure_skip_verify'))
      .toMatchObject({ kind: 'cleared', provenance: 'group_override' })
  })

  it('reads a stored row with an empty override_fields list beside a section as the v1 row the backend applies', () => {
    const http = { http: { request_timeout_ms: 5000 } }
    const withEmptyList = buildEffectiveRuntimeSummary({ name: 'Checkout', row: { ...http, override_fields: [] } })
    const v1 = buildEffectiveRuntimeSummary({ name: 'Checkout', row: http })
    expect(withEmptyList).toEqual(v1)
    expect(entry(withEmptyList, 'http.request_timeout_ms')).toMatchObject({ provenance: 'group_override', text: '5000 ms (5 s)' })
  })

  it('never lays an immutable initial run row under the current group rows', () => {
    const manifest = {
      initial_configuration_provenance: { immutable: true },
      initial_configuration: { runtime_settings: { log: { level: 'debug' } } },
      current_configuration: { runtime_settings: { log: { level: 'warn' } } },
      scripts: [{ group_name: 'Checkout', protocol: 'http', runtime_settings: { http: { version: '2' } } }],
    } as unknown as Parameters<typeof effectiveRuntimeSourcesFromManifest>[0]
    const sources = effectiveRuntimeSourcesFromManifest(manifest)
    expect(sources.groups.map(group => group.name)).toEqual(['Checkout'])
    expect(sources.scenarioRow).toEqual({ log: { level: 'warn' } })
    expect(sources.immutable).toBe(false)
    const withGroups = {
      ...manifest,
      initial_configuration: { runtime_settings: { log: { level: 'debug' } }, groups: [{ name: 'Initial', script_id: 's', script_name: 'S', vusers: 1 }] },
    } as unknown as Parameters<typeof effectiveRuntimeSourcesFromManifest>[0]
    expect(effectiveRuntimeSourcesFromManifest(withGroups)).toMatchObject({ scenarioRow: { log: { level: 'debug' } }, immutable: true, groups: [{ name: 'Initial' }] })
  })
})

describe('effective runtime values', () => {
  it('writes millisecond and byte values with the readable hint every editor shows', () => {
    expect(formatEffectiveRuntimeValue('pacing.delay_ms', 45000)).toBe('45000 ms (45 s)')
    expect(formatEffectiveRuntimeValue('http.request_timeout_ms', 500)).toBe('500 ms')
    expect(formatEffectiveRuntimeValue('log.error_buffer_bytes', 102400)).toBe('102400 bytes (100 KiB)')
    expect(formatEffectiveRuntimeValue('run_logic.iterations', 5000)).toBe('5000')
    expect(describeEffectiveRuntimeSection('pacing', { delay_ms: 5000 })).toBe('Post-iteration delay (ms): 5000 ms (5 s)')
  })
})

describe('effective runtime field labels', () => {
  it('names every always-shown script key path with a curated label', () => {
    for (const path of SCRIPT_KEY_PATHS) expect(hasCuratedRuntimeFieldLabel(path), path).toBe(true)
    for (const path of Object.values(PROTOCOL_SCRIPT_KEY_PATHS).flat()) expect(hasCuratedRuntimeFieldLabel(path), path).toBe(true)
  })

  it('uses the config catalog names, with the unit, for the paths every read-only view shows', () => {
    expect(effectiveRuntimeFieldLabel('error_handling.continue_on_error')).toBe('Continue iteration on action error')
    expect(effectiveRuntimeFieldLabel('pacing.type')).toBe('Pacing mode')
    expect(effectiveRuntimeFieldLabel('run_logic.auto_transactions')).toBe('Automatic transaction wrapping')
    expect(effectiveRuntimeFieldLabel('http.request_timeout_ms')).toBe('Request timeout (ms)')
    expect(effectiveRuntimeFieldLabel('error_handling.honor_retry_after')).toBe('Honor HTTP Retry-After header')
    // Whole-section rows the catalog does not list keep their own names.
    expect(effectiveRuntimeFieldLabel('soap.ws_security')).toBe('WS-Security')
  })

  it('shows continue on error under its catalog name in a summary', () => {
    const resolution = { effective: false, source: 'scenario', scenario_value: false, scenario_explicit: true }
    const [group] = effectiveRuntimeGroupSources([{ name: 'Checkout', script_id: 's', script_name: 'S', protocol: 'http', vusers: 1, continue_on_error: resolution }])
    const summary = buildEffectiveRuntimeSummary(group)
    expect(entry(summary, 'error_handling.continue_on_error')).toMatchObject({ label: 'Continue iteration on action error' })
  })
})

describe('effective runtime labels and groups match the editors', () => {
  const specs = Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()

  it('names every native protocol override as its protocol tab does, under its catalog group', () => {
    for (const spec of specs) {
      expect([spec.path, effectiveRuntimeFieldLabel(spec.path)]).toEqual([spec.path, protocolOverrideFieldLabel(spec)])
      expect([spec.path, effectiveRuntimeCategoryFor(spec.path)]).toEqual([spec.path, RUNTIME_CATALOG_FIELDS[spec.path][1]])
    }
  })

  it('never builds a catalog field name from its path segments', () => {
    for (const [path, [label]] of Object.entries(RUNTIME_CATALOG_FIELDS)) {
      const shown = effectiveRuntimeFieldLabel(path)
      expect([path, hasCuratedRuntimeFieldLabel(path) || shown.startsWith(label)]).toEqual([path, true])
      expect([path, effectiveRuntimeCategoryFor(path) === 'other']).toEqual([path, false])
    }
    expect(effectiveRuntimeFieldLabel('kafka.sasl_mechanism')).toBe('SASL authentication mechanism')
    expect(effectiveRuntimeFieldLabel('websocket.read_timeout_ms')).toBe('WebSocket read timeout (ms)')
    expect(effectiveRuntimeFieldLabel('web_runtime.network_simulation.packet_loss_pct')).toBe('Simulated packet loss (%)')
  })

  it('uses the catalog names for the group editor fields outside the protocol tabs', () => {
    expect(effectiveRuntimeFieldLabel('think_time.ignore')).toBe('Ignore think time')
    expect(effectiveRuntimeFieldLabel('log.redact_run_evidence')).toBe('Redact script credentials in run evidence')
    expect(effectiveRuntimeFieldLabel('log.error_buffer_bytes')).toBe('Error history buffer size (bytes)')
    expect(effectiveRuntimeFieldLabel('log.extended_options')).toBe('Extended log detail options')
    expect(effectiveRuntimeFieldLabel('pacing.quota.tpm')).toBe('Tokens per minute budget')
    expect(effectiveRuntimeFieldLabel('http.ip_version')).toBe('IP address family')
  })

  it('keeps a map key verbatim, dots included', () => {
    expect(effectiveRuntimeFieldLabel('kafka.properties.max.request.size')).toBe('Additional Kafka client properties max.request.size')
    expect(effectiveRuntimeFieldLabel('grpc.metadata.x-api.key_id')).toMatch(/ x-api\.key_id$/)
    expect(effectiveRuntimeCategoryFor('kafka.properties.max.request.size')).toBe(RUNTIME_CATALOG_FIELDS['kafka.properties'][1])
  })

  it('reads select values as the editor option names', () => {
    expect(formatEffectiveRuntimeValue('pacing.type', 'fixed_delay')).toBe('Fixed delay')
    expect(formatEffectiveRuntimeValue('think_time.type', 'gaussian')).toBe('Gaussian')
    expect(formatEffectiveRuntimeValue('http.version', '2')).toBe('HTTP/2 required (no fallback)')
    expect(formatEffectiveRuntimeValue('http.proxy_mode', 'pac')).toBe('PAC script')
    expect(formatEffectiveRuntimeValue('http.ip_version', 'ipv4')).toBe('IPv4')
    expect(formatEffectiveRuntimeValue('eventhubs.auth_type', 'aad')).toBe('Azure AD (managed identity)')
    expect(formatEffectiveRuntimeValue('error_handling.retry_on', ['429', 'timeout'])).toBe('429 Too Many Requests, Timeouts')
    // The protocol tab names a value by the Author label; one no surface names shows as stored.
    expect(formatEffectiveRuntimeValue('kafka.security_protocol', 'sasl_ssl')).toBe(runtimeSelectOptionLabel('kafka.security_protocol', 'sasl_ssl'))
    expect(formatEffectiveRuntimeValue('kafka.security_protocol', 'custom_protocol')).toBe('custom_protocol')
    const summary = buildEffectiveRuntimeSummary({ name: 'Api', row: { pacing: { type: 'fixed_delay' }, override_fields: ['pacing.type'] } })
    expect(entry(summary, 'pacing.type')).toMatchObject({ text: 'Fixed delay', label: 'Pacing mode' })
  })
})

describe('effective runtime credential display', () => {
  it('classifies native protocol leaves as Apply to groups does: secret names and URLs show, credentials hide', () => {
    const row: PartialRuntimeSettingsOverride = {
      kafka: {
        sasl_password: 'typed-kafka-password',
        sasl_password_secret: 'KAFKA_PW',
        oauth: { client_secret: 'typed-oauth-secret', token_url: 'https://idp.example.test/token' },
      },
      eventhubs: { connection_string: 'Endpoint=sb://hub.example.test/;SharedAccessKey=abc' },
      database: { dsn: 'postgres://app@db.example.test/orders' },
      env: { TOKEN_URL: 'https://idp.example.test/token' },
      override_fields: ['kafka.sasl_password', 'kafka.sasl_password_secret', 'kafka.oauth.client_secret', 'kafka.oauth.token_url', 'eventhubs.connection_string', 'database.dsn', 'env'],
    } as PartialRuntimeSettingsOverride
    const summary = buildEffectiveRuntimeSummary({ name: 'Stream', row })

    expect(entry(summary, 'kafka.sasl_password_secret')).toMatchObject({ kind: 'value', text: 'KAFKA_PW' })
    expect(entry(summary, 'kafka.oauth.token_url')).toMatchObject({ kind: 'value', text: 'https://idp.example.test/token' })
    expect(entry(summary, 'kafka.sasl_password')).toMatchObject({ kind: 'hidden' })
    expect(entry(summary, 'kafka.oauth.client_secret')).toMatchObject({ kind: 'hidden' })
    expect(entry(summary, 'eventhubs.connection_string')).toMatchObject({ kind: 'hidden' })
    expect(entry(summary, 'database.dsn')).toMatchObject({ kind: 'hidden' })
    // Env keys keep the conservative name rule.
    expect(entry(summary, 'env.TOKEN_URL')).toMatchObject({ kind: 'hidden' })
    const text = allText(summary)
    for (const secret of ['typed-kafka-password', 'typed-oauth-secret', 'SharedAccessKey', 'db.example.test']) expect(text).not.toContain(secret)
  })

  it('hides gRPC metadata and protocol property values whose key names a credential', () => {
    const row = {
      grpc: { metadata: { 'x-password': 'hunter2', 'x-passphrase': 'open sesame', 'x-session-cookie': 'zzz', 'x-trace': 'on' } },
      kafka: { properties: { 'ssl.key.password': 'kpw' } },
      override_fields: ['grpc.metadata', 'kafka.properties'],
    } as unknown as PartialRuntimeSettingsOverride
    const summary = buildEffectiveRuntimeSummary({ name: 'Rpc', row })

    for (const key of ['x-password', 'x-passphrase', 'x-session-cookie']) {
      expect(entry(summary, `grpc.metadata.${key}`)).toMatchObject({ kind: 'hidden' })
    }
    expect(entry(summary, 'grpc.metadata.x-trace')).toMatchObject({ kind: 'value', text: 'on' })
    const text = allText(summary)
    for (const secret of ['hunter2', 'open sesame', 'zzz', 'kpw']) expect(text).not.toContain(secret)
  })

  it('expands list and object values item by item, keeping credentials hidden', () => {
    const row: PartialRuntimeSettingsOverride = {
      pacing: { rate_stages: [{ duration_seconds: 60, target_tps: 5 }, { duration_seconds: 30, target_tps: 10, end_tps: 2 }] },
      http: { default_header_list: [{ name: 'Authorization', value: 'Bearer typed-token' }, { name: 'X-Trace', value: 'on' }] },
      override_fields: ['pacing.rate_stages', 'http.default_header_list'],
    } as unknown as PartialRuntimeSettingsOverride
    const summary = buildEffectiveRuntimeSummary({ name: 'Api', row })

    expect(entry(summary, 'pacing.rate_stages')?.text).toBe('duration_seconds: 60, target_tps: 5; duration_seconds: 30, target_tps: 10, end_tps: 2')
    expect(entry(summary, 'http.default_header_list')?.text).toBe('name: Authorization, value: ***; name: X-Trace, value: on')
    expect(allText(summary)).not.toContain('typed-token')
  })
})

describe('effective runtime summary cost', () => {
  it('builds each row once per summary, not once per listed path', () => {
    const env: Record<string, string> = {}
    for (let index = 0; index < 2000; index++) env[`VAR_${index}`] = `value-${index}`
    const row = { env, override_fields: Object.keys(env).map(key => `env.${key}`) } as PartialRuntimeSettingsOverride
    const clone = vi.spyOn(globalThis, 'structuredClone')
    const started = performance.now()
    const summary = buildEffectiveRuntimeSummary({ name: 'Wide', row })
    const elapsed = performance.now() - started
    const envClones = clone.mock.calls.filter(([value]) => value !== null && typeof value === 'object' && Object.keys(value as object).length >= 2000).length
    clone.mockRestore()

    expect(overrideEntryCount(summary)).toBe(2000)
    expect(envClones).toBeLessThanOrEqual(4)
    expect(elapsed).toBeLessThan(1000)
  })

  it('reuses one summary while the rows are the same objects', () => {
    const row = { log: { level: 'debug' }, override_fields: ['log.level'] } as PartialRuntimeSettingsOverride
    const scenario = { base_url: 'https://shop.example.test' }
    const first = effectiveRuntimeSummaryFor({ name: 'A', row, iterations: 3 }, scenario)
    expect(effectiveRuntimeSummaryFor({ name: 'A', row, iterations: 3 }, scenario)).toBe(first)
    expect(effectiveRuntimeSummaryFor({ name: 'A', row, iterations: 4 }, scenario)).not.toBe(first)
    expect(effectiveRuntimeSummaryFor({ name: 'A', row: { ...row }, iterations: 3 }, scenario)).not.toBe(first)
  })

  it('merges partial transaction_sla overrides and inherits cleared paths in effective summary', () => {
    const summary = buildEffectiveRuntimeSummary({
      name: 'Buyers',
      scriptConfig: {
        base_url: 'https://shop.example.test',
        transaction_sla: {
          transactions: {
            Login: { threshold_ms: 500, required_met_pct: 99 },
            Checkout: { threshold_ms: 1200, required_met_pct: 95 },
          },
        },
      },
      row: {
        override_fields: ['transaction_sla.transactions.login', 'transaction_sla.transactions.Checkout'],
        transaction_sla: {
          transactions: {
            Login: { threshold_ms: 400 },
            // Checkout omitted -> cleared override path inherits script Checkout
          },
        },
      },
    })
    const entries = summary.categories.flatMap(c => c.entries)
    const login = entries.find(e => e.path === 'transaction_sla.transactions.login') ?? entries.find(e => e.path === 'transaction_sla.transactions.Login')
    expect(login?.provenance).toBe('group_override')
    expect(login?.text).toBe('≤ 400 ms · must meet 99%')
    const checkout = entries.find(e => e.path === 'transaction_sla.transactions.Checkout')
    expect(checkout).toBeUndefined()
  })
})
