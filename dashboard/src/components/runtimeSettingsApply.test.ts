import { describe, expect, it, vi } from 'vitest'

import { type ScenarioRuntimeSettingsDraft, type StoredScript } from '../types'
import { applyEffectiveRuntimeSettingsToGroupsWithReport, copyRuntimeSettingsForProtocol, materializeRuntimeSettingsForApply } from './runtimeSettingsApply'
import { resetOverrideField, runtimeDraftFromOverride, setOverrideField } from './runtimeSettingsModel'

describe('materializeRuntimeSettingsForApply', () => {
  const sourceConfig = {
    base_url: '',
    web_runtime: {
      network_simulation: { mode: 'custom', latency_ms: 25 },
      streaming: { mode: 'adaptive', buffer_size_seconds: 8 },
    },
  }

  it('ignores zero-only network simulation and streaming overlays like Go zero structs', () => {
    const result = materializeRuntimeSettingsForApply(
      undefined,
      sourceConfig,
      {
        log_level: '',
        auto_transactions: '',
        web_runtime: {
          network_simulation: {
            mode: '',
            preset: '',
            bandwidth_kbps: 0,
            latency_ms: 0,
            jitter_ms: 0,
            packet_loss_pct: 0,
          },
          streaming: {
            mode: '',
            buffer_size_seconds: 0,
            fixed_bitrate_kbps: 0,
            bandwidth_estimation: '',
          },
        },
      },
    )

    expect(result?.web_runtime?.network_simulation).toEqual({ mode: 'custom', latency_ms: 25 })
    expect(result?.web_runtime?.streaming).toEqual({ mode: 'adaptive', buffer_size_seconds: 8 })
  })

  it('replaces each web-runtime unit when any corresponding field is non-zero', () => {
    const result = materializeRuntimeSettingsForApply(
      undefined,
      sourceConfig,
      {
        log_level: '',
        auto_transactions: '',
        web_runtime: {
          network_simulation: { latency_ms: 0, jitter_ms: 2 },
          streaming: { buffer_size_seconds: 0, bandwidth_estimation: 'instant' },
        },
      },
    )

    expect(result?.web_runtime?.network_simulation).toEqual({ latency_ms: 0, jitter_ms: 2 })
    expect(result?.web_runtime?.streaming).toEqual({ buffer_size_seconds: 0, bandwidth_estimation: 'instant' })
  })

  it('applies a compact source-group iteration override as the final runtime layer', () => {
    const result = materializeRuntimeSettingsForApply(
      undefined,
      undefined,
      {
        log_level: '',
        auto_transactions: '',
        run_logic: { iterations: 3, workload_model: 'closed' },
      },
      undefined,
      7,
    )

    expect(result?.run_logic).toEqual({ iterations: 7, workload_model: 'closed' })
    expect(result?.iterations).toBeUndefined()
  })

  it('drops the per-JVM count when an override switches a shared script to dedicated', () => {
    const script = { base_url: '', java_vuser: { jvm_sharing: 'shared' as const, vusers_per_jvm: 120, classpath: ['/app.jar'] } }
    const dedicated = materializeRuntimeSettingsForApply(undefined, script, { log_level: '', auto_transactions: '', java_vuser: { jvm_sharing: 'dedicated' } })
    expect(dedicated?.java_vuser).toEqual({ jvm_sharing: 'dedicated', classpath: ['/app.jar'] })
    const resized = materializeRuntimeSettingsForApply(undefined, script, { log_level: '', auto_transactions: '', java_vuser: { vusers_per_jvm: 40 } })
    expect(resized?.java_vuser).toEqual({ jvm_sharing: 'shared', vusers_per_jvm: 40, classpath: ['/app.jar'] })
    // Thread mode shares JVMs too, so the per-JVM count carries over.
    const threads = materializeRuntimeSettingsForApply(undefined, script, { log_level: '', auto_transactions: '', java_vuser: { jvm_sharing: 'threads' } })
    expect(threads?.java_vuser).toEqual({ jvm_sharing: 'threads', vusers_per_jvm: 120, classpath: ['/app.jar'] })
  })

  describe('partial (override_fields) layers', () => {
    // Mirrors applyRuntimeOverridesPartial / mergeRuntimeSettingsPartial: a
    // partial layer replaces only the paths it lists.
    const script = {
      base_url: '',
      http: {
        request_timeout_ms: 300,
        default_headers: { 'X-Script': 'yes' },
        tls: { client_cert_file: 'script.crt', min_version: '1.2' },
        proxy: { url: 'http://script-proxy', username: 'script-user' },
        auth: { type: 'bearer', token: '{{secret.script_token}}' },
      },
      error_handling: { max_retries: 4, retry_delay_ms: 50 },
      log: { level: 'extended', on_error_only: true },
    }

    it('keeps the script headers, TLS, proxy and auth under a one-leaf scenario HTTP edit', () => {
      const scenario = setOverrideField(undefined, 'http.request_timeout_ms', 5000)
      const result = materializeRuntimeSettingsForApply(undefined, script, scenario)
      expect(result?.http).toEqual({ ...script.http, request_timeout_ms: 5000 })
    })

    it('reproduces the data loss of a whole-section v1 scenario row it replaces', () => {
      // The v1 row the editor used to write for the same edit (the engine-default
      // section with one changed field) wipes the script's HTTP settings.
      const result = materializeRuntimeSettingsForApply(undefined, script, { log_level: '', auto_transactions: '', http: { request_timeout_ms: 5000 } })
      expect(result?.http).toEqual({ request_timeout_ms: 5000 })
    })

    it('layers a partial group over a partial scenario default, leaf by leaf', () => {
      const scenario = setOverrideField(setOverrideField(undefined, 'http.request_timeout_ms', 5000), 'error_handling.continue_on_error', false)
      const group = setOverrideField(setOverrideField(undefined, 'http.tls.min_version', '1.3'), 'log.level', 'debug')
      const result = materializeRuntimeSettingsForApply(undefined, script, scenario, group)
      expect(result?.http).toEqual({ ...script.http, request_timeout_ms: 5000, tls: { client_cert_file: 'script.crt', min_version: '1.3' } })
      expect(result?.error_handling ?? {
        continue_on_error: result?.continue_on_error,
        max_retries: result?.max_retries,
        retry_delay_ms: result?.retry_delay_ms,
      }).toEqual({ continue_on_error: false, max_retries: 4, retry_delay_ms: 50 })
      expect(result?.log).toEqual({ level: 'debug', on_error_only: true })
    })

    it('applies a listed path with no value as an explicit clear and a reset path as inherited', () => {
      const cleared = setOverrideField(undefined, 'http.default_headers', undefined)
      // A listed map with no value applies the empty (nil) map: the script's headers are gone.
      expect(materializeRuntimeSettingsForApply(undefined, script, cleared)?.http?.default_headers).toEqual({})
      const reset = resetOverrideField(cleared, 'http.default_headers')
      expect(materializeRuntimeSettingsForApply(undefined, script, reset)?.http?.default_headers).toEqual({ 'X-Script': 'yes' })
    })

    it('applies listed env keys and Java fields onto the lower layers', () => {
      const java = { base_url: '', java_vuser: { jvm_sharing: 'shared' as const, vusers_per_jvm: 120, classpath: ['/app.jar'] } }
      const group = setOverrideField(undefined, 'java_vuser.jvm_sharing', 'dedicated')
      expect(materializeRuntimeSettingsForApply(undefined, java, undefined, group)?.java_vuser).toEqual({ jvm_sharing: 'dedicated', classpath: ['/app.jar'] })
      const scenario = runtimeDraftFromOverride({ env: { A: '1', B: '2' } })
      const groupEnv = setOverrideField(undefined, 'env.B', '3')
      expect(materializeRuntimeSettingsForApply(undefined, undefined, scenario, groupEnv)?.env).toEqual({ A: '1', B: '3' })
    })

    it('drops the scenario env under a listed empty group env, as mergeRuntimeSettingsPartial does', () => {
      const scenario = runtimeDraftFromOverride({ env: { A: '1' } })
      const group = setOverrideField(undefined, 'env', undefined)
      expect(materializeRuntimeSettingsForApply(undefined, undefined, scenario, group)?.env ?? {}).toEqual({})
    })

    it('resets the script JVM settings under a listed java_vuser with no value, as applyJavaVuserOverrideField does', () => {
      const java = { base_url: '', java_vuser: { jvm_sharing: 'shared' as const, vusers_per_jvm: 120, classpath: ['/app.jar'] } }
      const group = setOverrideField(undefined, 'java_vuser', undefined)
      expect(materializeRuntimeSettingsForApply(undefined, java, undefined, group)?.java_vuser ?? {}).toEqual({})
    })

    it('folds a lower layer\'s compact alias into its section before a listed leaf lands', () => {
      const scenario = { log_level: 'standard', auto_transactions: '', iterations: 5 }
      const group = setOverrideField(undefined, 'run_logic.workload_model', 'open')
      const result = materializeRuntimeSettingsForApply(undefined, undefined, scenario, group)
      expect(result?.run_logic).toEqual({ iterations: 5, workload_model: 'open' })
    })
  })

  it('copies a SOAP override only to SOAP groups and never copies its WS-Security credentials', () => {
    const soap = { version: '1.2', ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]', password_type: 'PasswordText' } } }
    const source = { log_level: '', auto_transactions: '', soap }
    expect(copyRuntimeSettingsForProtocol(source, 'soap').soap).toEqual({ version: '1.2', ws_security: { username_token: { password_type: 'PasswordText' } } })
    expect(copyRuntimeSettingsForProtocol(source, 'http').soap).toBeUndefined()
    expect(source.soap).toBe(soap)
    // A v1 SOAP section replaces the lower layers' whole, as mergeRuntimeSettings does.
    expect(materializeRuntimeSettingsForApply(undefined, undefined, { log_level: '', auto_transactions: '', soap: { version: '1.1' } }, { log_level: '', auto_transactions: '', soap: { version: '1.2' } })?.soap).toEqual({ version: '1.2' })
  })

  it('copies only the new-user cache rows of browser emulation to a browser group', () => {
    const source: ScenarioRuntimeSettingsDraft = {
      log_level: '',
      auto_transactions: '',
      browser_emulation: { mode: 'specific', browser_type: 'firefox', cache: { new_user_each_iteration: true, clear_cache_for_new_user: false, simulate_cache: true } },
    }
    expect(copyRuntimeSettingsForProtocol(source, 'browser').browser_emulation).toEqual({ cache: { new_user_each_iteration: true, clear_cache_for_new_user: false } })
    expect(copyRuntimeSettingsForProtocol(source, 'http').browser_emulation).toEqual(source.browser_emulation)
    expect(copyRuntimeSettingsForProtocol(source, 'grpc').browser_emulation).toBeUndefined()
  })

  it('copies only HTTP errors as warnings of the HTTP section to a browser group', () => {
    const source: ScenarioRuntimeSettingsDraft = {
      log_level: '',
      auto_transactions: '',
      http: { http_errors_as_warnings: true, request_timeout_ms: 45000, proxy_mode: 'custom', proxy: { url: 'http://proxy.example.test:8080' } },
      override_fields: ['http.http_errors_as_warnings', 'http.request_timeout_ms', 'http.proxy_mode', 'http.proxy.url'],
    }
    const browser = copyRuntimeSettingsForProtocol(source, 'browser')
    expect(browser.http).toEqual({ http_errors_as_warnings: true })
    expect(browser.override_fields).toEqual(['http.http_errors_as_warnings'])
    expect(copyRuntimeSettingsForProtocol({ ...source, http: { request_timeout_ms: 45000 } }, 'browser').http).toBeUndefined()
    expect(copyRuntimeSettingsForProtocol(source, 'http').http).toEqual(source.http)
  })

  it('copies property analytics to a gRPC group and keeps that group\'s own exchange capture', () => {
    const analytics = [{ name: 'tier', extraction: 'tier', values: ['gold'] }]
    const source: ScenarioRuntimeSettingsDraft = { log_level: '', auto_transactions: '', results: { property_analytics: analytics, message_detail: { mode: 'sampled', sample_rate: 0.2 } } }
    expect(copyRuntimeSettingsForProtocol(source, 'grpc').results).toEqual({ property_analytics: analytics })
    expect(copyRuntimeSettingsForProtocol(source, 'soap').results?.message_detail).toEqual({ mode: 'sampled', sample_rate: 0.2 })
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: '' } } },
      { id: 'tgt', protocol: 'grpc', script: { config: { base_url: '' } } },
    ] as unknown as StoredScript[]
    const groups = [
      { script_id: 'src', runtimeSettings: source },
      { script_id: 'tgt', runtimeSettings: { log_level: '', auto_transactions: '', results: { message_detail: { mode: 'errors' } } } as ScenarioRuntimeSettingsDraft },
    ]
    const { groups: next, report } = applyEffectiveRuntimeSettingsToGroupsWithReport(groups, scripts, undefined, undefined, 0, [1])
    expect(next[1].runtimeSettings?.results?.property_analytics).toEqual(analytics)
    expect(next[1].runtimeSettings?.results?.message_detail).toEqual({ mode: 'errors' })
    // Like the server copy, the report names the group that kept its own capture.
    expect(report.exchangeCaptureNotCopiedTargets).toEqual([1])
    const httpTargets = [{ ...scripts[0] }, { ...scripts[1], protocol: 'soap' }] as StoredScript[]
    expect(applyEffectiveRuntimeSettingsToGroupsWithReport(groups, httpTargets, undefined, undefined, 0, [1]).report.exchangeCaptureNotCopiedTargets).toEqual([])
  })

  it('leaves run logic blocks, action sequence and block scheduling to each target script', () => {
    const blocks = [{ name: 'mix', mode: 'percentage', children: [{ action: 'Browse', weight: 70 }, { action: 'Buy', weight: 30 }] }]
    const scripts = [
      { id: 'plain', protocol: 'http', script: { config: { base_url: '', run_logic: { auto_transactions: 'per_action' } } } },
      { id: 'blocked', protocol: 'http', script: { config: { base_url: '', run_logic: { blocks, block_scheduling: 'percentage', action_sequence: ['init', 'action'] } } } },
    ] as unknown as StoredScript[]
    const groups = [{ script_id: 'plain' }, { script_id: 'blocked' }]
    const unlisted = (row?: ScenarioRuntimeSettingsDraft) => {
      expect(row?.override_fields?.length).toBeGreaterThan(0)
      for (const path of ['run_logic', 'run_logic.blocks', 'run_logic.action_sequence', 'run_logic.block_scheduling']) {
        expect(row?.override_fields).not.toContain(path)
      }
      expect(row?.run_logic?.blocks).toBeUndefined()
      expect(row?.run_logic?.block_scheduling).toBeUndefined()
      expect(row?.run_logic?.action_sequence).toBeUndefined()
    }
    // Plain -> Blocked: the copy lists the other run logic fields; the target's
    // script still supplies its blocks.
    const toBlocked = applyEffectiveRuntimeSettingsToGroupsWithReport(groups, scripts, undefined, undefined, 0, [1]).groups[1].runtimeSettings
    unlisted(toBlocked)
    expect(toBlocked?.override_fields).toContain('run_logic.auto_transactions')
    expect(toBlocked?.run_logic?.auto_transactions).toBe('per_action')
    expect(materializeRuntimeSettingsForApply(undefined, scripts[1].script?.config, undefined, toBlocked)?.run_logic)
      .toEqual(expect.objectContaining({ auto_transactions: 'per_action', blocks, block_scheduling: 'percentage' }))
    // Blocked -> Plain: no blocks naming the other script's actions arrive.
    unlisted(applyEffectiveRuntimeSettingsToGroupsWithReport(groups, scripts, undefined, undefined, 1, [0]).groups[0].runtimeSettings)
  })

  it('keeps run logic blocks the target row sets itself', () => {
    const own = [{ name: 'own', children: [{ action: 'B' }] }]
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: '', run_logic: { auto_transactions: 'per_action' } } } },
      { id: 'tgt', protocol: 'http', script: { config: { base_url: '' } } },
    ] as unknown as StoredScript[]
    const target = { log_level: '', auto_transactions: '', run_logic: { blocks: own } } as unknown as ScenarioRuntimeSettingsDraft
    const row = applyEffectiveRuntimeSettingsToGroupsWithReport([{ script_id: 'src' }, { script_id: 'tgt', runtimeSettings: target }], scripts, undefined, undefined, 0, [1]).groups[1].runtimeSettings
    expect(row?.override_fields).toContain('run_logic.blocks')
    expect(row?.run_logic?.blocks).toEqual(own)
  })

  it('keeps a partial target\'s env.KEY clear when Apply to groups copies the source profile', () => {
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: '', http: { request_timeout_ms: 9000 } } } },
      { id: 'tgt', protocol: 'http', script: { config: { base_url: '' } } },
    ] as unknown as StoredScript[]
    const scenario: ScenarioRuntimeSettingsDraft = { log_level: '', auto_transactions: '', env: { FOO: 'scenario', BAR: 'scenario' } }
    let target = setOverrideField(undefined, 'env.BAR', 'x')
    target = setOverrideField(target, 'env.FOO', undefined)
    expect(target.override_fields).toEqual(expect.arrayContaining(['env.FOO', 'env.BAR']))
    const row = applyEffectiveRuntimeSettingsToGroupsWithReport(
      [{ script_id: 'src' }, { script_id: 'tgt', runtimeSettings: target }],
      scripts, undefined, scenario, 0, [1],
    ).groups[1].runtimeSettings
    expect(row?.override_fields).toEqual(expect.arrayContaining(['env.FOO', 'env.BAR']))
    expect(row?.override_fields).not.toContain('env')
    expect(row?.env?.BAR).toBe('x')
    // A listed env key with no value is the empty string the backend applies
    // (mergeRuntimeSettingsPartial), sent as "" because the API requires the value.
    expect(row?.env?.FOO).toBe('')
    const effective = materializeRuntimeSettingsForApply(undefined, { base_url: '' }, scenario, row)
    expect(effective?.env).toEqual({ BAR: 'x', FOO: '' })
    expect(effective?.http?.request_timeout_ms).toBe(9000)
  })

  describe('Apply to groups with a SOAP UsernameToken (keepTargetSOAPCredentials)', () => {
    const sourceScript = {
      base_url: '',
      soap: { version: '1.2', ws_security: { username_token: { username: 'src-user', password: 'src-pass', password_type: 'PasswordDigest' } } },
    }
    const targetScript = {
      base_url: '',
      soap: { version: '1.1', ws_security: { username_token: { username: 'tgt-user', password: 'tgt-pass', password_type: 'PasswordText' } } },
    }
    const scripts = [
      { id: 'src', protocol: 'soap', script: { config: sourceScript } },
      { id: 'tgt', protocol: 'soap', script: { config: targetScript } },
    ] as unknown as StoredScript[]
    const apply = (target?: ScenarioRuntimeSettingsDraft, source?: ScenarioRuntimeSettingsDraft) =>
      applyEffectiveRuntimeSettingsToGroupsWithReport(
        [{ script_id: 'src', runtimeSettings: source }, { script_id: 'tgt', runtimeSettings: target }],
        scripts, undefined, undefined, 0, [1],
      ).groups[1].runtimeSettings
    const effectiveToken = (row?: ScenarioRuntimeSettingsDraft) =>
      materializeRuntimeSettingsForApply(undefined, targetScript, undefined, row)?.soap?.ws_security?.username_token

    it('keeps the target script credentials while copying the rest of the SOAP section', () => {
      const row = apply()
      expect(row?.override_fields).toBeDefined()
      expect(row?.override_fields).not.toContain('soap')
      expect(row?.override_fields).not.toContain('soap.ws_security.username_token.username')
      expect(row?.override_fields).not.toContain('soap.ws_security.username_token.password')
      expect(row?.override_fields).toEqual(expect.arrayContaining(['soap.version', 'soap.ws_security.username_token.password_type']))
      expect(row?.soap?.ws_security?.username_token?.username).toBeUndefined()
      expect(row?.soap?.ws_security?.username_token?.password).toBeUndefined()
      // The copied token lists the source's unset created and nonce flags: the false the backend applies.
      expect(effectiveToken(row)).toEqual({ username: 'tgt-user', password: 'tgt-pass', password_type: 'PasswordDigest', created: false, nonce: false })
      expect(materializeRuntimeSettingsForApply(undefined, targetScript, undefined, row)?.soap?.version).toBe('1.2')
    })

    it('keeps a credential the target group row already set, and inherits the other', () => {
      const prior = setOverrideField(undefined, 'soap.ws_security.username_token.username', 'own-user')
      const row = apply(prior)
      expect(row?.soap?.ws_security?.username_token?.username).toBe('own-user')
      expect(row?.override_fields).toContain('soap.ws_security.username_token.username')
      expect(row?.override_fields).not.toContain('soap.ws_security.username_token.password')
      expect(effectiveToken(row)).toEqual({ username: 'own-user', password: 'tgt-pass', password_type: 'PasswordDigest', created: false, nonce: false })
    })

    describe('a target with no SOAP credentials of its own', () => {
      const bareTargetScript = { base_url: '', soap: { version: '1.1' } }
      const bareScripts = [
        { id: 'src', protocol: 'soap', script: { config: sourceScript } },
        { id: 'bare', protocol: 'soap', script: { config: bareTargetScript } },
        { id: 'tgt', protocol: 'soap', script: { config: targetScript } },
      ] as unknown as StoredScript[]
      const targetRow: ScenarioRuntimeSettingsDraft = { log_level: 'debug', auto_transactions: '' }

      it('is left unchanged and reported instead of getting an empty UsernameToken', () => {
        const groups = [
          { script_id: 'src' },
          { script_id: 'bare', iterations: 3, runtimeSettings: targetRow },
          { script_id: 'tgt' },
        ]
        const { groups: next, report } = applyEffectiveRuntimeSettingsToGroupsWithReport(groups, bareScripts, undefined, undefined, 0, [1, 2])
        expect(report.missingSOAPCredentialTargets).toEqual([1])
        expect(next[1]).toBe(groups[1])
        // A target that has credentials of its own is still applied.
        expect(next[2].runtimeSettings?.soap?.version).toBe('1.2')
        expect(applyEffectiveRuntimeSettingsToGroupsWithReport(groups, bareScripts, undefined, undefined, 0, [1]).groups[1]).toBe(groups[1])
      })

      it('is applied when the scenario root supplies the credentials', () => {
        const scenario: ScenarioRuntimeSettingsDraft = {
          log_level: '',
          auto_transactions: '',
          soap: { version: '1.1', ws_security: { username_token: { username: 'root-user', password: '[REDACTED]' } } },
        }
        const groups = [{ script_id: 'src' }, { script_id: 'bare' }]
        const { groups: next, report } = applyEffectiveRuntimeSettingsToGroupsWithReport(groups, bareScripts, undefined, scenario, 0, [1])
        expect(report.missingSOAPCredentialTargets).toEqual([])
        // The scenario root is above the source script, so it also sets the copied version.
        expect(next[1]).not.toBe(groups[1])
        expect(next[1].runtimeSettings?.soap?.version).toBe('1.1')
      })

      it('is applied when the source runs without credentials', () => {
        const noCredScripts = [
          { id: 'src', protocol: 'soap', script: { config: { base_url: '', soap: { version: '1.2' } } } },
          { id: 'bare', protocol: 'soap', script: { config: bareTargetScript } },
        ] as unknown as StoredScript[]
        const { report } = applyEffectiveRuntimeSettingsToGroupsWithReport([{ script_id: 'src' }, { script_id: 'bare' }], noCredScripts, undefined, undefined, 0, [1])
        expect(report.missingSOAPCredentialTargets).toEqual([])
      })
    })

    it('stays a v1 row when the target row owns both credentials', () => {
      const prior: ScenarioRuntimeSettingsDraft = {
        log_level: '',
        auto_transactions: '',
        soap: { version: '1.1', ws_security: { username_token: { username: '[REDACTED]', password: '[REDACTED]' } } },
      }
      const row = apply(prior)
      expect(row?.override_fields).toBeUndefined()
      expect(row?.soap?.ws_security?.username_token).toEqual({ username: '[REDACTED]', password: '[REDACTED]', password_type: 'PasswordDigest' })
    })
  })
})

describe('v1 empty scenario sections in the inherited baseline', () => {
  const script = { base_url: '', pacing: { type: 'fixed_delay', delay_ms: 100 }, error_handling: { snapshot_on_error: true } }

  it('a v1 {pacing:{}} scenario row pins pacing to its zero value', () => {
    const scenario = runtimeDraftFromOverride({ pacing: {} } as never)
    const effective = materializeRuntimeSettingsForApply(undefined, script as never, scenario)
    expect(effective?.pacing).toEqual({})
    expect(effective?.snapshot_on_error).toBe(true)
  })

  it('a v1 {error_handling:{}} scenario row pins error handling to its zero value', () => {
    const scenario = runtimeDraftFromOverride({ error_handling: {} } as never)
    const effective = materializeRuntimeSettingsForApply(undefined, script as never, scenario)
    expect(effective?.pacing).toEqual({ type: 'fixed_delay', delay_ms: 100 })
    expect(effective?.snapshot_on_error).toBeUndefined()
  })

  it('a v1 {pacing:{}} source group row is copied as pinned', () => {
    const source = runtimeDraftFromOverride({ pacing: {} } as never)
    const effective = materializeRuntimeSettingsForApply(undefined, script as never, undefined, source)
    expect(effective?.pacing).toEqual({})
  })
})

describe('native protocol sections (Phase 4)', () => {
  const draft = (row: Record<string, unknown>) => runtimeDraftFromOverride(row as never) as ScenarioRuntimeSettingsDraft

  it('lets a v1 group section replace the script section whole (applyRuntimeProtocolSections)', () => {
    const script = { base_url: '', kafka: { topic: 'orders', acks: 'all', brokers: ['b1:9092'] } }
    const result = materializeRuntimeSettingsForApply(undefined, script, undefined, draft({ kafka: { topic: 'payments' } }))
    expect(result?.kafka).toEqual({ topic: 'payments' })
  })

  it('lays a listed leaf over the script section, and never allocates an absent nested block', () => {
    const script = { base_url: '', kafka: { topic: 'orders', acks: 'all' } }
    let group = setOverrideField(undefined, 'kafka.acks', 'leader')
    // A listed leaf with no value under a block no layer has (no OAuth).
    group = setOverrideField(group, 'kafka.oauth.client_id', undefined)
    const result = materializeRuntimeSettingsForApply(undefined, script, undefined, group)
    expect(result?.kafka).toEqual({ topic: 'orders', acks: 'leader' })
  })

  it('overlays the Java Env timeouts and delimiters field by field', () => {
    const script = { base_url: '', java_vuser: { startup_timeout_ms: 1000, action_timeout_ms: 2000, classpath: ['a.jar'] } }
    const result = materializeRuntimeSettingsForApply(undefined, script, draft({ java_vuser: { action_timeout_ms: 9000, param_left_brace: '<', param_right_brace: '>' } }))
    expect(result?.java_vuser).toEqual({ startup_timeout_ms: 1000, action_timeout_ms: 9000, classpath: ['a.jar'], param_left_brace: '<', param_right_brace: '>' })
  })

  it('drops a protocol section the target protocol does not run', () => {
    const source = draft({ kafka: { topic: 'orders' }, jms: { destination: 'q' } })
    const forJMS = copyRuntimeSettingsForProtocol(source, 'jms-solace')
    expect(forJMS.kafka).toBeUndefined()
    expect(forJMS.jms).toEqual({ destination: 'q' })
  })

  describe('apply to groups', () => {
    const scripts = [
      { id: 'src', protocol: 'kafka', script: { config: { base_url: '', kafka: { topic: 'orders', sasl_mechanism: 'plain', sasl_username: 'svc', sasl_password: '{{secret.SRC_PW}}' } } } },
      { id: 'tgt', protocol: 'kafka', script: { config: { base_url: '', kafka: { topic: 'old' } } } },
      { id: 'jms', protocol: 'jms-solace', script: { config: { base_url: '' } } },
    ] as unknown as StoredScript[]

    it('copies the section without the source credentials, keeping the target own ones', () => {
      const target = setOverrideField(undefined, 'kafka.sasl_password', '[REDACTED]')
      const groups = [{ script_id: 'src' }, { script_id: 'tgt', runtimeSettings: target }, { script_id: 'tgt' }]
      const next = applyEffectiveRuntimeSettingsToGroupsWithReport(groups, scripts, undefined, undefined, 0, [1, 2]).groups
      const own = next[1].runtimeSettings!
      expect(own.kafka?.topic).toBe('orders')
      expect(own.kafka?.sasl_mechanism).toBe('plain')
      // The target's own stored password is kept (masked, for the server to reconcile).
      expect(own.kafka?.sasl_password).toBe('[REDACTED]')
      // The source's identity beside an active credential is never copied.
      expect(own.kafka?.sasl_username).toBeUndefined()
      expect(own.override_fields).not.toContain('kafka.sasl_username')
      const bare = next[2].runtimeSettings!
      expect(bare.kafka?.sasl_password).toBeUndefined()
      expect(bare.override_fields).not.toContain('kafka.sasl_password')
      expect(bare.override_fields).not.toContain('kafka')
      expect(bare.override_fields).toContain('kafka.topic')
    })

    it('clears the target-only map keys when a credential key is left out of a copied map (overrideFieldPathsExcludingValue)', () => {
      const jaas = 'org.apache.kafka.common.security.plain.PlainLoginModule required username="u" password="x";'
      const mapScripts = [
        { id: 'src', protocol: 'kafka', script: { config: { base_url: '', kafka: { topic: 'orders', properties: { 'sasl.jaas.config': jaas, 'linger.extra': '5' } } } } },
        { id: 'tgt', protocol: 'kafka', script: { config: { base_url: '', kafka: { properties: { 'client.rack': 'r1' } } } } },
      ] as unknown as StoredScript[]
      const prior = setOverrideField(undefined, 'kafka.properties.prior.key', 'p')
      const next = applyEffectiveRuntimeSettingsToGroupsWithReport([{ script_id: 'src' }, { script_id: 'tgt', runtimeSettings: prior }], mapScripts, undefined, undefined, 0, [1]).groups
      const row = next[1].runtimeSettings!
      const fields = row.override_fields ?? []
      expect(fields).toEqual(expect.arrayContaining(['kafka.properties.linger.extra', 'kafka.properties.client.rack', 'kafka.properties.prior.key']))
      expect(fields).not.toContain('kafka.properties.sasl.jaas.config')
      expect(fields).not.toContain('kafka.properties')
      expect(row.kafka?.properties).toEqual({ 'linger.extra': '5' })
    })

    it('leaves out the section for a target that runs another protocol', () => {
      const next = applyEffectiveRuntimeSettingsToGroupsWithReport([{ script_id: 'src' }, { script_id: 'jms' }], scripts, undefined, undefined, 0, [1]).groups
      expect(next[1].runtimeSettings?.kafka).toBeUndefined()
    })

    it('reports and skips a target when a copied broker list carries credentials', () => {
      const source = draft({ kafka: { brokers: ['sasl://user:pw@b1:9093', 'b2:9092'] } })
      const groups = [{ script_id: 'src', runtimeSettings: source }, { script_id: 'tgt' }]
      const { groups: next, report } = applyEffectiveRuntimeSettingsToGroupsWithReport(groups, scripts, undefined, undefined, 0, [1])
      expect(report.uncopyableCredentialTargets).toEqual([{ target: 1, paths: ['kafka.brokers'] }])
      expect(next[1]).toBe(groups[1])
    })
  })
})

describe('Apply to groups never copies http, base URL, browser or JVM credentials', () => {
  const draft = (row: Record<string, unknown>) => runtimeDraftFromOverride(row as never) as ScenarioRuntimeSettingsDraft
  const apply = (scripts: StoredScript[], targetRow?: ScenarioRuntimeSettingsDraft, sourceRow?: ScenarioRuntimeSettingsDraft) =>
    applyEffectiveRuntimeSettingsToGroupsWithReport(
      [{ script_id: 'src', runtimeSettings: sourceRow }, { script_id: 'tgt', runtimeSettings: targetRow }],
      scripts, undefined, undefined, 0, [1],
    )
  const effective = (scripts: StoredScript[], row?: ScenarioRuntimeSettingsDraft) =>
    materializeRuntimeSettingsForApply(undefined, (scripts[1] as unknown as { script: { config: never } }).script.config, undefined, row)

  it('keeps the target own HTTP auth, proxy credentials and credential headers, copying the rest', () => {
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: 'https://svc:base-pw@src.example.test', http: {
        request_timeout_ms: 9000,
        auth: { type: 'basic', username: 'src-user', password: 'src-pw' },
        proxy: { url: 'http://proxy.example.test:8080', username: 'p-user', password: 'p-pw' },
        default_headers: { Authorization: 'Bearer src-token', 'X-Trace': 'on' },
      } } } },
      { id: 'tgt', protocol: 'http', script: { config: { base_url: 'https://tgt.example.test', http: { auth: { type: 'basic', username: 'tgt-user', password: '{{secret.TGT_PW}}' } } } } },
    ] as unknown as StoredScript[]
    const { groups, report } = apply(scripts)
    const row = groups[1].runtimeSettings!
    expect(JSON.stringify(row)).not.toMatch(/src-user|src-pw|src-token|p-user|p-pw|base-pw/)
    expect(row.override_fields).toEqual(expect.arrayContaining(['http.request_timeout_ms', 'http.default_headers.X-Trace', 'http.auth.type']))
    for (const path of ['http', 'http.auth', 'http.auth.password', 'http.auth.username', 'http.default_headers.Authorization', 'base_url']) {
      expect(row.override_fields).not.toContain(path)
    }
    const target = effective(scripts, row)
    // The copy lists the source's empty auth domain and hosts, which read back
    // as the zero the backend applies; the credential leaves stay the target's.
    expect(target?.http?.auth).toEqual({ type: 'basic', username: 'tgt-user', password: '{{secret.TGT_PW}}', domain: '', hosts: [] })
    expect(target?.http?.request_timeout_ms).toBe(9000)
    expect(target?.base_url).toBe('https://tgt.example.test')
    expect(report.appliedTargets).toEqual([1])
    // The source script's base URL is not part of the copy (only a source
    // group row's override is), so there is no base URL credential to withhold.
    expect(report.withheldCredentialTargets?.[0].paths).toEqual(expect.arrayContaining([
      'http.auth.username', 'http.auth.password', 'http.proxy.password', 'http.default_headers.Authorization',
    ]))
    expect(report.withheldCredentialTargets?.[0].paths).not.toContain('base_url')
  })

  it('withholds the credential of a base URL the source group row overrides', () => {
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: 'https://src.example.test' } } },
      { id: 'tgt', protocol: 'http', script: { config: { base_url: 'https://tgt.example.test' } } },
    ] as unknown as StoredScript[]
    const sourceRow = draft({ base_url: 'https://svc:base-pw@shared.example.test' })
    const { groups, report } = apply(scripts, undefined, sourceRow)
    expect(JSON.stringify(groups[1].runtimeSettings ?? {})).not.toContain('base-pw')
    expect(effective(scripts, groups[1].runtimeSettings)?.base_url).toBe('https://tgt.example.test')
    expect(report.withheldCredentialTargets?.[0].paths).toContain('base_url')
  })

  it('keeps a credential the target row already set', () => {
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: '', http: { auth: { type: 'basic', username: 'src-user', password: 'src-pw' } } } } },
      { id: 'tgt', protocol: 'http', script: { config: { base_url: '' } } },
    ] as unknown as StoredScript[]
    const own = draft({ http: { auth: { type: 'basic', username: 'own-user', password: '[REDACTED]' } } })
    const row = apply(scripts, own).groups[1].runtimeSettings!
    expect(row.http?.auth?.password).toBe('[REDACTED]')
    expect(row.http?.auth?.username).toBe('own-user')
  })

  it('keeps the target browser credentials and certificates while copying browser settings', () => {
    const scripts = [
      { id: 'src', protocol: 'browser', script: { config: { base_url: '', browser: {
        locale: 'fr-FR',
        http_credentials: { username: 'src-user', password: 'src-pw' },
        proxy: { server: 'http://proxy.example.test:3128', password: 'p-pw' },
        client_certificates: [{ origin: 'https://src.example.test', cert_path: '/src.pem', key_path: '/src.key', passphrase: 'cert-pw' }],
      } } } },
      { id: 'tgt', protocol: 'browser', script: { config: { base_url: '', browser: {
        http_credentials: { username: 'tgt-user', password: '{{secret.TGT}}' },
        client_certificates: [{ origin: 'https://tgt.example.test', cert_path: '/tgt.pem', key_path: '/tgt.key' }],
      } } } },
    ] as unknown as StoredScript[]
    const { groups, report } = apply(scripts)
    const row = groups[1].runtimeSettings!
    expect(JSON.stringify(row)).not.toMatch(/src-user|src-pw|p-pw|cert-pw|src\.pem/)
    const target = effective(scripts, row)?.browser_config
    expect(target?.locale).toBe('fr-FR')
    expect(target?.proxy?.server).toBe('http://proxy.example.test:3128')
    // The source's empty origin and send are copied (and read back as the zero
    // the backend applies); the credential leaves stay the target's.
    expect(target?.http_credentials).toEqual({ username: 'tgt-user', password: '{{secret.TGT}}', origin: '', send: '' })
    expect(target?.client_certificates).toEqual([{ origin: 'https://tgt.example.test', cert_path: '/tgt.pem', key_path: '/tgt.key' }])
    expect(report.withheldCredentialTargets?.[0].paths).toEqual(expect.arrayContaining(['browser.http_credentials.password', 'browser.proxy.password', 'browser.client_certificates']))
  })

  it('keeps JVM arguments that carry a credential with the target', () => {
    const scripts = [
      { id: 'src', protocol: 'java_vuser', script: { config: { base_url: '', java_vuser: { jdk_selection: 'bundled', additional_vm_parameters: ['-Xmx512m', '-Dapp.password=src-pw'] } } } },
      { id: 'tgt', protocol: 'java_vuser', script: { config: { base_url: '', java_vuser: { additional_vm_parameters: ['-Dapp.password={{secret.OWN}}'] } } } },
    ] as unknown as StoredScript[]
    const row = apply(scripts).groups[1].runtimeSettings!
    expect(JSON.stringify(row)).not.toContain('src-pw')
    const java = effective(scripts, row)?.java_vuser
    expect(java?.jdk_selection).toBe('bundled')
    expect(java?.additional_vm_parameters).toEqual(['-Dapp.password={{secret.OWN}}'])
  })

  it('withholds a credential pair as a unit so the target keeps its own field', () => {
    const scripts = [
      { id: 'src', protocol: 'kafka', script: { config: { base_url: '', kafka: { topic: 'copied', sasl_mechanism: 'plain', sasl_username: 'src-user', sasl_password: 'src-pw' } } } },
      { id: 'tgt', protocol: 'kafka', script: { config: { base_url: '', kafka: { sasl_mechanism: 'plain', sasl_username: 'own-user', sasl_password_secret: 'OWN_PW' } } } },
    ] as unknown as StoredScript[]
    const { groups, report } = apply(scripts)
    const row = groups[1].runtimeSettings!
    for (const path of ['kafka.sasl_username', 'kafka.sasl_password', 'kafka.sasl_password_secret']) {
      expect(row.override_fields).not.toContain(path)
      expect(report.withheldCredentialTargets?.[0].paths).toContain(path)
    }
    const kafka = effective(scripts, row)?.kafka
    expect(kafka).toMatchObject({ topic: 'copied', sasl_username: 'own-user', sasl_password_secret: 'OWN_PW' })
    expect(kafka?.sasl_password).toBeUndefined()
  })

  it('keeps a target credential the source leaves empty', () => {
    const targetAuth = { type: 'basic', username: 'tgt-user', password: '{{secret.TGT_PW}}' }
    for (const sourceHTTP of [
      { request_timeout_ms: 9000, proxy: { url: 'http://proxy.example.test:8080', username: 'p-user', password: 'p-pw' } },
      { request_timeout_ms: 9000 },
    ]) {
      const scripts = [
        { id: 'src', protocol: 'http', script: { config: { base_url: '', http: sourceHTTP } } },
        { id: 'tgt', protocol: 'http', script: { config: { base_url: '', http: { auth: targetAuth } } } },
      ] as unknown as StoredScript[]
      const { groups, report } = apply(scripts)
      const target = effective(scripts, groups[1].runtimeSettings)
      expect(target?.http?.auth).toEqual(targetAuth)
      expect(target?.http?.request_timeout_ms).toBe(9000)
      expect(report.withheldCredentialTargets?.[0]?.paths ?? []).not.toContain('http.auth')
      const own = draft({ http: { auth: { type: 'basic', username: 'own-user', password: '[REDACTED]' } } })
      const ownRow = apply(scripts, own).groups[1].runtimeSettings!
      expect(ownRow.http?.auth).toMatchObject({ type: 'basic', username: 'own-user', password: '[REDACTED]' })
    }
    const browserScripts = [
      { id: 'src', protocol: 'browser', script: { config: { base_url: '', browser: { locale: 'fr-FR', proxy: { server: 'http://proxy.example.test:3128', username: 'p-user', password: 'p-pw' } } } } },
      { id: 'tgt', protocol: 'browser', script: { config: { base_url: '', browser: { http_credentials: { username: 'tgt-user', password: '{{secret.TGT}}' } } } } },
    ] as unknown as StoredScript[]
    const browser = effective(browserScripts, apply(browserScripts).groups[1].runtimeSettings)?.browser_config
    expect(browser?.http_credentials).toEqual({ username: 'tgt-user', password: '{{secret.TGT}}' })
    expect(browser?.locale).toBe('fr-FR')
    const kafkaScripts = [
      { id: 'src', protocol: 'kafka', script: { config: { base_url: '', kafka: { topic: 'copied' } } } },
      { id: 'tgt', protocol: 'kafka', script: { config: { base_url: '', kafka: { sasl_mechanism: 'plain', sasl_username: 'own-user', sasl_password_secret: 'OWN_PW' } } } },
    ] as unknown as StoredScript[]
    const kafkaApply = apply(kafkaScripts)
    expect(effective(kafkaScripts, kafkaApply.groups[1].runtimeSettings)?.kafka).toMatchObject({ topic: 'copied', sasl_username: 'own-user', sasl_password_secret: 'OWN_PW' })
    expect(kafkaApply.report.withheldCredentialTargets ?? []).toEqual([])
    expect(effective(kafkaScripts, kafkaApply.groups[1].runtimeSettings)?.kafka?.sasl_mechanism).toBe('plain')
  })

  it('keeps the auth leaves a partial target row owns when the source has no auth', () => {
    for (const scriptAuth of [undefined, { type: 'basic', username: 'script-user' }]) {
      const scripts = [
        { id: 'src', protocol: 'http', script: { config: { base_url: '', http: { request_timeout_ms: 9000 } } } },
        { id: 'tgt', protocol: 'http', script: { config: { base_url: '', http: scriptAuth ? { auth: scriptAuth } : undefined } } },
      ] as unknown as StoredScript[]
      const own = setOverrideField(setOverrideField(undefined, 'http.auth.type', 'basic'), 'http.auth.password', '{{secret.OWN}}')
      const { groups, report } = apply(scripts, own)
      const target = effective(scripts, groups[1].runtimeSettings)
      expect(target?.http?.auth?.type).toBe('basic')
      expect(target?.http?.auth?.password).toBe('{{secret.OWN}}')
      expect(target?.http?.auth?.username).toBe(scriptAuth?.username)
      expect(target?.http?.request_timeout_ms).toBe(9000)
      expect(report.withheldCredentialTargets ?? []).toEqual([])
    }
  })

  it('keeps the target auth whole when the source sets only an auth type', () => {
    const targetAuth = { type: 'basic', username: 'script-user', password: '{{secret.TGT}}' }
    const scripts = [
      { id: 'src', protocol: 'http', script: { config: { base_url: '', http: { auth: { type: 'bearer' } } } } },
      { id: 'tgt', protocol: 'http', script: { config: { base_url: '', http: { auth: targetAuth } } } },
    ] as unknown as StoredScript[]
    expect(effective(scripts, apply(scripts).groups[1].runtimeSettings)?.http?.auth).toEqual(targetAuth)
  })
})

describe('Apply to groups base URL and source handling', () => {
  const scripts = [
    { id: 'a', protocol: 'http', script: { config: { base_url: 'https://a.example.test', http: { request_timeout_ms: 9000 } } } },
    { id: 'b', protocol: 'http', script: { config: { base_url: 'https://b.example.test' } } },
    { id: 'c', protocol: 'http', script: { config: { base_url: 'https://c.example.test' } } },
  ] as unknown as StoredScript[]

  it('does not write the source script base URL into a target group', () => {
    const groups = applyEffectiveRuntimeSettingsToGroupsWithReport([{ script_id: 'a' }, { script_id: 'b' }], scripts, undefined, undefined, 0, [1]).groups
    expect(groups[1].runtimeSettings?.http?.request_timeout_ms).toBe(9000)
    expect(groups[1].runtimeSettings?.base_url).toBeUndefined()
  })

  it('keeps a target group\'s own base URL override', () => {
    const groups = applyEffectiveRuntimeSettingsToGroupsWithReport(
      [{ script_id: 'a' }, { script_id: 'b', runtimeSettings: { log_level: '', auto_transactions: '', base_url: 'https://b-override.example.test' } }],
      scripts, undefined, undefined, 0, [1],
    ).groups
    expect(groups[1].runtimeSettings?.base_url).toBe('https://b-override.example.test')
  })

  it('keeps a partial target\'s own base URL override', () => {
    const target = setOverrideField(undefined, 'base_url', 'https://b-partial.example.test')
    const groups = applyEffectiveRuntimeSettingsToGroupsWithReport([{ script_id: 'a' }, { script_id: 'b', runtimeSettings: target }], scripts, undefined, undefined, 0, [1]).groups
    expect(groups[1].runtimeSettings?.base_url).toBe('https://b-partial.example.test')
  })

  it('copies a base URL the source group row overrides', () => {
    const groups = applyEffectiveRuntimeSettingsToGroupsWithReport(
      [{ script_id: 'a', runtimeSettings: { log_level: '', auto_transactions: '', base_url: 'https://shared.example.test' } }, { script_id: 'b' }],
      scripts, undefined, undefined, 0, [1],
    ).groups
    expect(groups[1].runtimeSettings?.base_url).toBe('https://shared.example.test')
  })

  it('never applies a group onto itself', () => {
    const input = [{ script_id: 'a' }, { script_id: 'b', iterations: 3 }, { script_id: 'c' }]
    const groups = applyEffectiveRuntimeSettingsToGroupsWithReport(input, scripts, undefined, undefined, 1, [1, 2]).groups
    expect(groups[1]).toBe(input[1])
    expect(groups[2].runtimeSettings?.iterations ?? groups[2].runtimeSettings?.run_logic?.iterations).toBe(3)
  })
})

describe('materializeRuntimeSettingsForApply render cost', () => {
  it('reads a large partial layer once, not once per path it lists', () => {
    const headers: Record<string, string> = {}
    const fields: string[] = []
    for (let index = 0; index < 400; index++) {
      headers[`X-Header-${index}`] = `value-${index}`
      fields.push(`http.default_headers.X-Header-${index}`)
    }
    const layer = { http: { default_headers: headers }, override_fields: fields } as unknown as ScenarioRuntimeSettingsDraft
    const original = globalThis.structuredClone
    let sectionClones = 0
    const spy = vi.spyOn(globalThis, 'structuredClone').mockImplementation(((value: unknown, options?: StructuredSerializeOptions) => {
      if (value && typeof value === 'object' && JSON.stringify(value).includes('X-Header-399')) sectionClones++
      return original(value, options)
    }) as typeof structuredClone)
    try {
      const result = materializeRuntimeSettingsForApply(undefined, { base_url: '', http: { default_headers: { Existing: 'kept' } } }, layer)
      expect(Object.keys(result?.http?.default_headers ?? {})).toHaveLength(401)
    } finally {
      spy.mockRestore()
    }
    // Rebuilding the layer's partial state clones its whole http section; a
    // fixed number of those per layer, however many paths it lists.
    expect(sectionClones).toBeLessThan(10)
  })
})
