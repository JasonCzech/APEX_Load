import { describe, expect, it } from 'vitest'

import type { ScenarioFormState } from '../types/scenarioAuthoring'
import {
  copiedMaskedCredentialNotice,
  emptyScenarioForm,
  mergeCloneWithScriptSelections,
  scenarioGroupWithoutMaskedCredentials,
  scenarioFormStateFromStoredScenario,
  runtimeSettingsFromForm,
  replaceScenarioRuntimeDefaults,
  reseedScenarioGroups,
  jsonArrayAfter,
  scenarioConstituentScriptsFingerprint,
  scenarioErrorHandlingSelectValue,
  scenarioGroupWithRuntimeSettings,
  scenarioRuntimeSectionsReplacedBySeed,
  seededScenarioRuntime,
  withScenarioErrorHandlingFlag,
} from './scenarioFormModel'
import { effectiveRuntimeSection, resolveRuntimeRowsValue, runtimeOverrideFieldPaths, setOverrideField } from './runtimeSettingsModel'
import { scenarioDraftFromForm, scenarioUpsertPayload } from './scenarioAssembly'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { scenarioSeedFromTemplate } from './scenarioTemplateSeed'

describe('reseedScenarioGroups', () => {
  it('preserves groups beyond the selected shape and does not invent script mappings', () => {
    const previous = [
      { name: 'Checkout', script_id: 'script-a', vusers: 10, ramp_up: '', ramp_down: '', stages: [], initialization: 'at_runtime' as const },
      { name: 'Search', script_id: 'script-b', vusers: 20, ramp_up: '', ramp_down: '', stages: [], initialization: 'at_runtime' as const },
      { name: 'Observe', script_id: 'script-c', vusers: 1, ramp_up: '', ramp_down: '', stages: [], initialization: 'at_runtime' as const, role: 'observer' as const },
    ]

    const reseeded = reseedScenarioGroups([
      { name: 'Primary', vusers: 50 },
      { name: 'Secondary', vusers: 25 },
      { name: 'New lane', vusers: 5 },
    ], previous.slice(0, 2))
    expect(reseeded.map(group => group.script_id)).toEqual(['script-a', 'script-b', ''])

    const narrowed = reseedScenarioGroups([{ name: 'Primary', vusers: 50 }], previous)
    expect(narrowed).toHaveLength(3)
    expect(narrowed[1]).toMatchObject({ name: 'Search', script_id: 'script-b' })
    expect(narrowed[2]).toMatchObject({ name: 'Observe', script_id: 'script-c', role: 'observer' })
  })
})

it('retains percentage bounds through scenario runtime replacement and form serialization', () => {
 const form = { runtime_settings: {}, groups: [] } as unknown as ScenarioFormState
 const next = replaceScenarioRuntimeDefaults(form, { log_level: '', auto_transactions: '', think_time: { type: 'random_percentage', min_percent: 0, max_percent: 125 } })
 expect(runtimeSettingsFromForm(next).think_time).toMatchObject({ type: 'random_percentage', min_percent: 0, max_percent: 125 })
})

it('preserves group SLA overrides when applying a new load shape', () => {
  const group = { name: 'Checkout', script_id: 'script-a', vusers: 10, ramp_up: '', ramp_down: '', stages: [], initialization: 'at_runtime' as const, transactionResponseTimeSlaMs: 1250 }
  const [next] = reseedScenarioGroups([{ name: 'Peak', vusers: 50 }], [group])
  expect(next.transactionResponseTimeSlaMs).toBe(1250)
  expect(next.vusers).toBe(50)
  expect(group.vusers).toBe(10)
})

it('reopens every pool binding without maintaining first-binding shadow fields', () => {
 const scenario={id:'scenario',created_at:'',updated_at:'',script_count:0,name:'Pools',duration:'1m',scripts:[],data_pools:[{pool_id:'first',alias:'customers',access_mode:'read_only',selection_strategy:'unique'},{pool_id:'second',alias:'orders',access_mode:'read_only',selection_strategy:'random'}]} as Parameters<typeof scenarioFormStateFromStoredScenario>[0]
 const form=scenarioFormStateFromStoredScenario(scenario,'script')
 expect(form.data_pools).toEqual(scenario.data_pools)
 expect(form).not.toHaveProperty('data_pool_id')
 form.data_pools![0].alias='changed'
 expect(scenario.data_pools![0].alias).toBe('customers')
})

describe('seededScenarioRuntime', () => {
  it('keeps the authored iterations, log level, auto transactions and error flags a seed\'s runtime settings leave unset', () => {
    const current = {
      run_logic: { iterations: 7, auto_transactions: true },
      log: { level: 'debug' },
      error_handling: { continue_on_error: false, snapshot_on_error: true },
      pacing: { type: 'fixed', delay_ms: 500 },
    } as const
    const seeded = seededScenarioRuntime(structuredClone(current) as never, { runtime_settings: { pacing: { type: 'none' }, think_time: { type: 'ignore' } } as never })
    // Carrying an error-handling flag into a seed that has no error_handling
    // section writes a partial row: each carried value is its own path, so the
    // scripts' retry settings are not replaced by a flags-only section.
    expect(seeded).toEqual({
      pacing: { type: 'none' },
      think_time: { type: 'ignore' },
      run_logic: { iterations: 7, auto_transactions: true },
      log: { level: 'debug' },
      error_handling: { continue_on_error: false, snapshot_on_error: true },
      override_fields: [
        'pacing',
        'think_time',
        'run_logic.iterations',
        'log.level',
        'run_logic.auto_transactions',
        'error_handling.continue_on_error',
        'error_handling.snapshot_on_error',
      ],
    })
  })

  it('keeps the scenario\'s browser settings when the seed\'s runtime sets none', () => {
    const current = { browser_config: { device_profile: 'iphone_15', orientation: 'portrait', headless: true } }
    expect(seededScenarioRuntime(current as never, { runtime_settings: { pacing: { type: 'none' } } as never })).toEqual({
      pacing: { type: 'none' }, browser_config: { device_profile: 'iphone_15', orientation: 'portrait', headless: true },
    })
    // A seed that brings its own browser settings replaces them.
    expect(seededScenarioRuntime(current as never, { runtime_settings: { browser_config: { device_profile: 'desktop' } } as never })).toEqual({ browser_config: { device_profile: 'desktop' } })
  })

  it('lets the seed\'s own values replace them', () => {
    const current = { iterations: 7, log_level: 'debug', error_handling: { continue_on_error: false } }
    const seeded = seededScenarioRuntime(current as never, {
      runtime_settings: { run_logic: { iterations: 1 }, error_handling: { continue_on_error: true } } as never,
      log_level: 'info',
    })
    // The seed's flags-only error_handling is listed per flag (a whole v1 section would replace
    // each script's retry policy); its run_logic section keeps applying whole.
    expect(seeded).toEqual({
      run_logic: { iterations: 1 },
      log: { level: 'info' },
      error_handling: { continue_on_error: true },
      override_fields: ['run_logic', 'error_handling.continue_on_error', 'log.level'],
    })
  })
})

describe('scenarioRuntimeSectionsReplacedBySeed', () => {
  it('names the authored sections a template runtime replaces, but not the carried ones', () => {
    const current = {
      base_url: 'https://shop.example.test',
      http: { request_timeout_ms: 45000 },
      env: { REGION: 'east' },
      log: { level: 'debug' },
      run_logic: { iterations: 7 },
    }
    const seed = { runtime_settings: { pacing: { type: 'none' } } as never }
    expect(scenarioRuntimeSectionsReplacedBySeed(current as never, seed)).toEqual(['Base URL', 'HTTP', 'Environment variables'])
  })

  it('names nothing when the seed carries no runtime settings or the form authors none', () => {
    expect(scenarioRuntimeSectionsReplacedBySeed({ http: { request_timeout_ms: 45000 } } as never, { pacing: { type: 'none' } as never })).toEqual([])
    expect(scenarioRuntimeSectionsReplacedBySeed(undefined, { runtime_settings: { pacing: { type: 'none' } } as never })).toEqual([])
    // A section the template sets to the same value is not replaced.
    expect(scenarioRuntimeSectionsReplacedBySeed({ http: { request_timeout_ms: 45000 } } as never, { runtime_settings: { http: { request_timeout_ms: 45000 } } as never })).toEqual([])
  })

  it('reads partial rows per path', () => {
    const current = { http: { request_timeout_ms: 45000 }, log: { level: 'debug' }, override_fields: ['http.request_timeout_ms', 'log.level'] }
    expect(scenarioRuntimeSectionsReplacedBySeed(current as never, { runtime_settings: { think_time: { type: 'ignore' } } as never })).toEqual(['HTTP'])
  })
})

describe('scenario builder fingerprints', () => {
  it('serializes an array after its already-serialized first entry exactly as JSON.stringify does', () => {
    const form = { name: 'Checkout', groups: [{ script_id: 'a' }] }
    for (const rest of [[], ['shape', 'source'], [undefined, null, 'x'], [3, { a: 1 }]] as unknown[][]) {
      expect(jsonArrayAfter(JSON.stringify(form), rest)).toBe(JSON.stringify([form, ...rest]))
    }
  })

  it('changes the constituent scripts fingerprint when a script body changes', () => {
    const script = { id: 'script-1', name: 'Checkout', protocol: 'http', version: '1.0.0', created_at: '', script: { actions: [{ type: 'http', url: '/a' }] } } as never
    const before = scenarioConstituentScriptsFingerprint(['script-1', 'missing', undefined], [script])
    expect(before).toBe(JSON.stringify([['script-1', '1.0.0', 'http', undefined, { actions: [{ type: 'http', url: '/a' }] }], null, null]))
    const replaced = { ...(script as object), script: { actions: [{ type: 'http', url: '/b' }] } } as never
    expect(scenarioConstituentScriptsFingerprint(['script-1', 'missing', undefined], [replaced])).not.toBe(before)
  })
})

it('preserves explicit live binding options through edit and clone without aliasing source columns', () => {
 const scenario = { id: 'scenario', created_at: '', updated_at: '', script_count: 0, name: 'Live', duration: '1m', scripts: [], data_pools: [{ id: 'binding', pool_id: 'pool', alias: 'work', access_mode: 'live', selection_strategy: 'lease', live_options: { profile: 'native_queue', columns: ['id'], end_mode: 'discard' } }, { id: 'project-binding', pool_id: '', scope: 'project', project_table_id: 'shared', alias: 'shared_work', access_mode: 'live', selection_strategy: 'manual' }] } as Parameters<typeof scenarioFormStateFromStoredScenario>[0]
 for (const clone of [false, true]) {
  const form = scenarioFormStateFromStoredScenario(scenario, 'script', clone)
  expect(form.data_pools![0]).toMatchObject({ access_mode: 'live', selection_strategy: 'lease', live_options: { profile: 'native_queue', columns: ['id'] } })
  expect(form.data_pools![1]).toMatchObject({ scope: 'project', project_table_id: 'shared', pool_id: '', access_mode: 'live' })
  form.data_pools![0].live_options!.columns!.push('changed')
  expect(scenario.data_pools![0].live_options!.columns).toEqual(['id'])
 }
})


// The authored flag as the form's select reads it: through the shared row resolver, undefined
// when the row leaves it to the default (continue-on-error is then on).
function authoredErrorFlag(form: ScenarioFormState, flag: 'continue_on_error' | 'snapshot_on_error') {
  return resolveRuntimeRowsValue(`error_handling.${flag}`, [form.runtime_settings]).value
}

describe('withScenarioErrorHandlingFlag', () => {
  it('leaves continue_on_error to the default when unset and preserves sibling error_handling fields when toggled', () => {
    const emptyForm = { runtime_settings: undefined, groups: [] } as unknown as ScenarioFormState
    expect(authoredErrorFlag(emptyForm, 'continue_on_error')).toBeUndefined()
    expect(authoredErrorFlag(emptyForm, 'snapshot_on_error')).toBeUndefined()

    const formWithRetries = {
      runtime_settings: {
        error_handling: {
          max_retries: 3,
          retry_delay_ms: 500,
          retry_backoff: 'exponential',
          retry_on: ['5xx', '429'],
          honor_retry_after: true,
          retry_after_max_ms: 10000,
          fail_transaction_on_error_message: true,
        },
      },
      groups: [],
    } as unknown as ScenarioFormState

    expect(authoredErrorFlag(formWithRetries, 'continue_on_error')).toBeUndefined()

    const optedOut = withScenarioErrorHandlingFlag(formWithRetries, 'continue_on_error', false)
    expect(authoredErrorFlag(optedOut, 'continue_on_error')).toBe(false)
    expect(optedOut.runtime_settings?.error_handling).toEqual({
      continue_on_error: false,
      max_retries: 3,
      retry_delay_ms: 500,
      retry_backoff: 'exponential',
      retry_on: ['5xx', '429'],
      honor_retry_after: true,
      retry_after_max_ms: 10000,
      fail_transaction_on_error_message: true,
    })

    const roundTripped = replaceScenarioRuntimeDefaults(optedOut, runtimeSettingsFromForm(optedOut))
    expect(roundTripped.runtime_settings?.error_handling).toEqual(optedOut.runtime_settings?.error_handling)
  })
  it('keeps showing snapshot on error disabled after a toggle upgrades a v1 section the whole section still applies', () => {
    const v1 = { runtime_settings: { error_handling: { max_retries: 2 } }, groups: [] } as unknown as ScenarioFormState
    expect(scenarioErrorHandlingSelectValue(v1.runtime_settings, 'snapshot_on_error')).toBe('false')
    const toggled = withScenarioErrorHandlingFlag(v1, 'continue_on_error', false)
    expect(scenarioErrorHandlingSelectValue(toggled.runtime_settings, 'continue_on_error')).toBe('false')
    // The upgraded row still lists the whole section, so the run applies snapshot false.
    expect(scenarioErrorHandlingSelectValue(toggled.runtime_settings, 'snapshot_on_error')).toBe('false')
  })

  it('shows snapshot on error as inherited when a partial row lists only continue on error', () => {
    const row = { error_handling: { continue_on_error: false }, override_fields: ['error_handling.continue_on_error'] } as unknown as ScenarioFormState['runtime_settings']
    expect(scenarioErrorHandlingSelectValue(row, 'snapshot_on_error')).toBe('')
    expect(scenarioErrorHandlingSelectValue(row, 'continue_on_error')).toBe('false')
    expect(scenarioErrorHandlingSelectValue(undefined, 'snapshot_on_error')).toBe('')
  })
})

describe('partial runtime overrides in the scenario form', () => {
  const form = (runtime?: object) => ({ name: '', duration: '1m', start_delay: '', groups: [], scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, runtime_settings: runtime }) as unknown as ScenarioFormState

  it('toggles an Advanced error-handling default as its own path, never a flags-only section', () => {
    const disabled = withScenarioErrorHandlingFlag(form(), 'continue_on_error', false)
    expect(disabled.runtime_settings).toEqual({ error_handling: { continue_on_error: false }, override_fields: ['error_handling.continue_on_error'] })
    expect(authoredErrorFlag(disabled, 'continue_on_error')).toBe(false)
    const snapshot = withScenarioErrorHandlingFlag(disabled, 'snapshot_on_error', true)
    expect(snapshot.runtime_settings).toEqual({
      error_handling: { continue_on_error: false, snapshot_on_error: true },
      override_fields: ['error_handling.continue_on_error', 'error_handling.snapshot_on_error'],
    })
    // Back to inherit removes the path; continue-on-error is then on by default.
    const inherited = withScenarioErrorHandlingFlag(snapshot, 'continue_on_error', undefined)
    expect(inherited.runtime_settings).toEqual({ error_handling: { snapshot_on_error: true }, override_fields: ['error_handling.snapshot_on_error'] })
    expect(authoredErrorFlag(inherited, 'continue_on_error')).toBeUndefined()
    // A stored v1 row is converted on the toggle without changing what it applies.
    const legacy = withScenarioErrorHandlingFlag(form({ http: { version: '2' } }), 'continue_on_error', false)
    expect(legacy.runtime_settings).toEqual({
      http: { version: '2' },
      error_handling: { continue_on_error: false },
      override_fields: ['http', 'error_handling.continue_on_error'],
    })
  })

  it('seeds a template\'s error-handling flags as their own paths when no section exists', () => {
    expect(seededScenarioRuntime(undefined, { continue_on_error: true, snapshot_on_error: true })).toEqual({
      error_handling: { continue_on_error: true, snapshot_on_error: true },
      override_fields: ['error_handling.continue_on_error', 'error_handling.snapshot_on_error'],
    })
    // A v1 base that already has an error_handling section keeps v1 semantics.
    expect(seededScenarioRuntime({ error_handling: { max_retries: 2 } }, { continue_on_error: true })).toEqual({
      error_handling: { max_retries: 2, continue_on_error: true },
    })
    // A partial base stays partial and lists what the seed writes.
    const partial = { http: { request_timeout_ms: 5 }, override_fields: ['http.request_timeout_ms'] }
    expect(seededScenarioRuntime(partial as never, { pacing: { type: 'fixed_delay', delay_ms: 100 } as never, iterations: 4 })).toEqual({
      http: { request_timeout_ms: 5 },
      pacing: { type: 'fixed_delay', delay_ms: 100 },
      run_logic: { iterations: 4 },
      override_fields: ['http.request_timeout_ms', 'pacing', 'run_logic.iterations'],
    })
  })

  it('keeps a leaf-level pacing.type override leaf-level when a same-type pacing fragment is seeded (Enable stages)', () => {
    // The scenario defaults pin only the pacing type; the script's interval_ms keeps applying.
    const scriptPacing = { type: 'fixed_interval', interval_ms: 10000 }
    const row = { pacing: { type: 'fixed_interval' }, override_fields: ['pacing.type'] } as never
    const after = seededScenarioRuntime(row, { pacing: { type: 'fixed_interval' } as never })
    expect(runtimeOverrideFieldPaths(after)).toEqual(['pacing.type'])
    expect(effectiveRuntimeSection('pacing', [after], scriptPacing)).toEqual(scriptPacing)
    // A same-type fragment with a value writes that leaf only.
    const tps = seededScenarioRuntime({ pacing: { type: 'tps' }, override_fields: ['pacing.type'] } as never, { pacing: { type: 'tps', tps: 25 } as never })
    expect(runtimeOverrideFieldPaths(tps)).toEqual(['pacing.type', 'pacing.tps'])
    expect(effectiveRuntimeSection('pacing', [tps], { type: 'tps', tps: 50, arrival_process: 'poisson' })).toEqual({ type: 'tps', tps: 25, arrival_process: 'poisson' })
    // A different type still replaces the whole section.
    const switched = seededScenarioRuntime(row, { pacing: { type: 'tps', tps: 25 } as never })
    expect(runtimeOverrideFieldPaths(switched)).toEqual(['pacing'])
    expect(switched?.pacing).toEqual({ type: 'tps', tps: 25 })
  })

  it('seeds a starter template whose v1 error_handling holds only the two flags as flag paths', () => {
    // The chaos starter template as an older API serves it: a v1 row with only the two flags.
    const seed = scenarioSeedFromTemplate({
      id: 'chaos-resilience-shakeout',
      name: 'Chaos Resilience With Shakeout Gate',
      scenario: {
        duration: '18m',
        scenario_mode: 'goal_oriented',
        runtime_settings: { error_handling: { continue_on_error: true, snapshot_on_error: true } },
        groups: [],
      },
    } as never)
    const expected = {
      error_handling: { continue_on_error: true, snapshot_on_error: true },
      override_fields: ['error_handling.continue_on_error', 'error_handling.snapshot_on_error'],
    }
    expect(seededScenarioRuntime(undefined, seed)).toEqual(expected)
    // Over a current v1 row the seed still lists the flags as paths (and carries the authored
    // iterations the seed leaves unset).
    const overV1 = seededScenarioRuntime({ iterations: 4 }, seed) as { override_fields?: string[] }
    expect([...(overV1.override_fields || [])].sort()).toEqual(['error_handling.continue_on_error', 'error_handling.snapshot_on_error', 'run_logic.iterations'])
    // The served partial row seeds the same thing.
    expect(seededScenarioRuntime(undefined, scenarioSeedFromTemplate({
      id: 'chaos-resilience-shakeout',
      name: 'Chaos Resilience With Shakeout Gate',
      scenario: { duration: '18m', runtime_settings: expected, groups: [] },
    } as never))).toEqual(expected)
    // A seed section carrying a retry policy keeps v1 semantics.
    expect(seededScenarioRuntime(undefined, { runtime_settings: { error_handling: { max_retries: 2, continue_on_error: true } } })).toEqual({
      error_handling: { max_retries: 2, continue_on_error: true },
    })
  })

  it('keeps a group\'s own iterations when a partial run-logic edit leaves them alone', () => {
    const group = { name: 'g', script_id: 's', vusers: 1, ramp_up: '', ramp_down: '', stages: [], initialization: 'at_runtime' as const, iterations: 3 }
    const next = scenarioGroupWithRuntimeSettings(group, setOverrideField(undefined, 'run_logic.workload_model', 'open'))
    expect(next.iterations).toBeUndefined()
    expect(next.runtimeSettings?.override_fields).toEqual(['run_logic.workload_model', 'run_logic.iterations'])
    expect(next.runtimeSettings?.run_logic).toEqual({ workload_model: 'open', iterations: 3 })
    // An edit outside run_logic leaves the compact field where it is.
    const http = scenarioGroupWithRuntimeSettings(group, setOverrideField(undefined, 'http.version', '2'))
    expect(http.iterations).toBe(3)
    expect(http.runtimeSettings?.override_fields).toEqual(['http.version'])
  })

  it('folds a stored group\'s compact iterations into a partial row as one listed path', () => {
    const stored = {
      id: 'scenario', created_at: '', updated_at: '', script_count: 1, name: 'S', duration: '1m',
      scripts: [{ script_id: 's', vusers: 1, iterations: 6, runtime_settings: { http: { version: '2' }, override_fields: ['http.version'] } }],
    } as unknown as Parameters<typeof scenarioFormStateFromStoredScenario>[0]
    const runtime = scenarioFormStateFromStoredScenario(stored, 's').groups[0].runtimeSettings
    expect(runtime?.override_fields).toEqual(['http.version', 'run_logic.iterations'])
    expect(runtime?.run_logic).toEqual({ iterations: 6 })
  })
})

describe('mergeCloneWithScriptSelections', () => {
  it('keeps the draft data bindings and scripts and takes the copy load model', () => {
    const current = {
      ...emptyScenarioForm('mine'),
      name: 'Mine',
      data_pools: [{ pool_id: 'pool-1', alias: 'users', access_mode: 'read_only' as const, selection_strategy: 'unique' as const }],
    }
    const cloned = {
      ...emptyScenarioForm('theirs'),
      name: 'Theirs',
      duration: '7m',
      data_pools: [{ pool_id: 'pool-2', alias: 'orders', access_mode: 'read_only' as const, selection_strategy: 'sequential' as const }],
    }
    const { form: result, droppedOverrideGroups } = mergeCloneWithScriptSelections(current, cloned)
    expect(result.name).toBe('Mine')
    expect(result.duration).toBe('7m')
    expect(result.groups[0].script_id).toBe('mine')
    expect(result.data_pools).toEqual(current.data_pools)
    expect(droppedOverrideGroups).toEqual([])
  })

  it('leaves a draft without bindings without any', () => {
    const current = { ...emptyScenarioForm('mine'), name: 'Mine', data_pools: undefined }
    const cloned = {
      ...emptyScenarioForm('theirs'),
      name: 'Theirs',
      duration: '7m',
      data_pools: [{ pool_id: 'pool-2', alias: 'orders', access_mode: 'read_only' as const, selection_strategy: 'sequential' as const }],
    }
    const { form: result } = mergeCloneWithScriptSelections(current, cloned)
    expect(result.data_pools).toBeUndefined()
  })

  it('drops cloned parameter overrides and reports affected groups when keeping a different script', () => {
    const current = {
      ...emptyScenarioForm('mine'),
      name: 'Mine',
      groups: [{ ...emptyScenarioForm('mine').groups[0], name: 'Payments', script_id: 'mine' }],
    }
    const cloned = {
      ...emptyScenarioForm('theirs'),
      name: 'Theirs',
      groups: [{
        ...emptyScenarioForm('theirs').groups[0],
        name: 'Checkout',
        script_id: 'theirs',
        parameterOverrides: { env: { values: ['staging'], selection: 'random' } },
        parameterOverridesScriptId: 'theirs',
      }],
    }
    const { form: result, droppedOverrideGroups } = mergeCloneWithScriptSelections(current, cloned)
    expect(result.groups[0].script_id).toBe('mine')
    expect(result.groups[0].parameterOverrides).toBeUndefined()
    expect(droppedOverrideGroups).toEqual(['Payments'])
  })

  it('takes cloned parameter overrides when keeping the same script', () => {
    const current = {
      ...emptyScenarioForm('shared'),
      name: 'Mine',
      groups: [{
        ...emptyScenarioForm('shared').groups[0],
        name: 'Checkout',
        script_id: 'shared',
        parameterOverrides: { env: { selection: 'random' as const } },
        parameterOverridesScriptId: 'shared',
      }],
    }
    const cloned = {
      ...emptyScenarioForm('shared'),
      name: 'Theirs',
      groups: [{
        ...emptyScenarioForm('shared').groups[0],
        name: 'Checkout',
        script_id: 'shared',
        parameterOverrides: { env: { values: ['staging'], selection: 'unique' as const } },
        parameterOverridesScriptId: 'shared',
      }],
    }
    const { form: result, droppedOverrideGroups } = mergeCloneWithScriptSelections(current, cloned)
    expect(droppedOverrideGroups).toEqual([])
    expect(result.groups[0].parameterOverrides).toEqual({ env: { values: ['staging'], selection: 'unique' } })
  })

  it('retains parameter overrides from a stored scenario and carries script attribution', () => {
    const stored = {
      id: 'scenario-po',
      created_at: '',
      updated_at: '',
      script_count: 1,
      name: 'Params',
      duration: '1m',
      scripts: [{
        order: 0,
        name: 'Checkout',
        script_id: 'script-a',
        vusers: 10,
        parameter_overrides: { env: { values: ['staging'], selection: 'random' } },
      }],
    } as unknown as Parameters<typeof scenarioFormStateFromStoredScenario>[0]
    const form = scenarioFormStateFromStoredScenario(stored, 'fallback')
    expect(form.groups[0].parameterOverrides).toEqual({ env: { values: ['staging'], selection: 'random' } })
    expect(form.groups[0].parameterOverridesScriptId).toBe('script-a')
    expect(form.groups[0].parameterOverrides).not.toBe(stored.scripts[0].parameter_overrides)
  })
})

describe('Copy from scenario with masked credentials', () => {
  const stored = {
    id: 'scenario', created_at: '', updated_at: '', script_count: 2, name: 'Source', duration: '1m',
    scripts: [
      {
        name: 'Partial', script_id: 's', vusers: 1, order: 0,
        runtime_settings: {
          http: { version: '2', auth: { type: 'basic', username: '[REDACTED]', password: '[REDACTED]' } },
          env: { API_TOKEN: '[REDACTED]', REGION: 'east' },
          override_fields: ['http.version', 'http.auth.type', 'http.auth.username', 'http.auth.password', 'env.API_TOKEN', 'env.REGION'],
        },
      },
      {
        name: 'Whole section', script_id: 's', vusers: 1, order: 1,
        runtime_settings: { http: { auth: { type: 'basic', username: 'svc', password: '[REDACTED]' } } },
      },
    ],
  } as unknown as Parameters<typeof scenarioFormStateFromStoredScenario>[0]

  it('keeps the copied masks and names the source so a save keeps its stored credentials', () => {
    const form = scenarioFormStateFromStoredScenario(stored, 's', true)
    expect(form.source_scenario_id).toBe('scenario')
    expect(form.groups[0].runtimeSettings?.override_fields).toContain('http.auth.password')
    expect(JSON.stringify(form.groups[0].runtimeSettings)).toContain('[REDACTED]')
    const payload = scenarioUpsertPayload(scenarioDraftFromForm(form))
    expect(payload.source_scenario_id).toBe('scenario')
    // Editing the original names no source.
    const editing = scenarioFormStateFromStoredScenario(stored, 's')
    expect(editing.source_scenario_id).toBeUndefined()
    expect(scenarioUpsertPayload(scenarioDraftFromForm(editing)).source_scenario_id).toBeUndefined()
  })

  it('tells the author which groups keep stored credentials and when to re-enter them', () => {
    const notice = copiedMaskedCredentialNotice(stored)
    expect(notice).toContain('Stored credentials of Partial, Whole section are kept from Source')
    expect(notice).toContain('re-enter its credentials')
    expect(copiedMaskedCredentialNotice({ ...stored, scripts: [] } as typeof stored)).toBe('')
  })
})

describe('Copy from scenario keeping my scripts', () => {
  const source = {
    id: 'source', created_at: '', updated_at: '', script_count: 2, name: 'Source', duration: '1m',
    scripts: [
      {
        name: 'Login', script_id: 'script-l', vusers: 5, order: 0,
        runtime_settings: { base_url: 'https://login.example.test', http: { auth: { type: 'basic', username: 'a', password: '[REDACTED]' } }, override_fields: ['base_url', 'http.auth.type', 'http.auth.username', 'http.auth.password'] },
      },
      {
        name: 'Search', script_id: 'script-r', vusers: 7, order: 1,
        runtime_settings: { base_url: 'https://search.example.test', http: { auth: { type: 'bearer', token: '[REDACTED]' } }, override_fields: ['base_url', 'http.auth.type', 'http.auth.token'] },
      },
    ],
  } as unknown as Parameters<typeof scenarioFormStateFromStoredScenario>[0]
  const cloned = () => scenarioFormStateFromStoredScenario(source, 'script-l', true)
  const authored = (groups: Array<{ name: string, script_id: string }>) => ({
    ...cloned(),
    name: 'Mine',
    groups: groups.map(group => ({ ...cloned().groups[0], ...group, runtimeSettings: undefined })),
  })
  const row = (form: ReturnType<typeof cloned>, index: number) => buildRuntimeSettingsPayload(form.groups[index].runtimeSettings!)

  it('gives each group the row of the source group with its script and name, wherever it sits', () => {
    const { form, credentialsCleared } = mergeCloneWithScriptSelections(authored([{ name: 'Search', script_id: 'script-r' }, { name: 'Login', script_id: 'script-l' }]), cloned())
    expect(form.groups.map(group => [group.name, group.script_id])).toEqual([['Search', 'script-r'], ['Login', 'script-l']])
    expect(row(form, 0)?.base_url).toBe('https://search.example.test')
    expect(row(form, 0)?.http?.auth).toEqual({ type: 'bearer', token: '[REDACTED]' })
    expect(row(form, 1)?.base_url).toBe('https://login.example.test')
    expect(row(form, 1)?.http?.auth?.password).toBe('[REDACTED]')
    expect(credentialsCleared).toEqual([])
    expect(form.source_scenario_id).toBe('source')
  })

  it('clears the masked credentials of a group no source group matches and names it', () => {
    const { form, credentialsCleared } = mergeCloneWithScriptSelections(authored([{ name: 'Checkout', script_id: 'script-c' }]), cloned())
    expect(form.groups[0].name).toBe('Checkout')
    expect(row(form, 0)?.base_url).toBe('https://login.example.test')
    expect(JSON.stringify(form.groups[0].runtimeSettings)).not.toContain('[REDACTED]')
    expect(row(form, 0)?.http?.auth?.password).toBeUndefined()
    expect(credentialsCleared).toEqual(['Checkout'])
  })

  it('gives each group the parameter overrides of the source group with its script and name, wherever it sits', () => {
    const withOverrides = () => {
      const form = cloned()
      form.groups[0] = { ...form.groups[0], parameterOverrides: { user: { values: ['login-user'] } }, parameterOverridesScriptId: 'script-l' }
      form.groups[1] = { ...form.groups[1], parameterOverrides: { term: { values: ['search-term'] } }, parameterOverridesScriptId: 'script-r' }
      return form
    }
    const { form, droppedOverrideGroups, credentialsCleared } = mergeCloneWithScriptSelections(authored([{ name: 'Search', script_id: 'script-r' }, { name: 'Login', script_id: 'script-l' }]), withOverrides())
    expect(form.groups[0].parameterOverrides).toEqual({ term: { values: ['search-term'] } })
    expect(form.groups[1].parameterOverrides).toEqual({ user: { values: ['login-user'] } })
    expect(row(form, 0)?.base_url).toBe('https://search.example.test')
    expect(row(form, 1)?.base_url).toBe('https://login.example.test')
    expect(droppedOverrideGroups).toEqual([])
    expect(credentialsCleared).toEqual([])

    // A renamed group falls back to the source group at its position only
    // when it kept that group's script; the Login overrides no group took
    // are reported under the group kept there.
    const renamed = mergeCloneWithScriptSelections(authored([{ name: 'Checkout', script_id: 'script-c' }, { name: 'Search 2', script_id: 'script-r' }]), withOverrides())
    expect(renamed.form.groups[0].parameterOverrides).toBeUndefined()
    expect(renamed.form.groups[1].parameterOverrides).toEqual({ term: { values: ['search-term'] } })
    expect(renamed.droppedOverrideGroups).toEqual(['Checkout'])
  })

  it('keeps the masked credentials of a renamed group on the only source group with its script, as the server restores them', () => {
    // Source {script-l, "Login"}, draft {script-l, "Checkout"}: the server's existingGroupRef
    // matches by script alone, so the masked password is kept, not cleared.
    const renamed = mergeCloneWithScriptSelections(authored([{ name: 'Checkout', script_id: 'script-l' }]), cloned())
    expect(renamed.form.groups[0].name).toBe('Checkout')
    expect(row(renamed.form, 0)?.base_url).toBe('https://login.example.test')
    expect(row(renamed.form, 0)?.http?.auth?.password).toBe('[REDACTED]')
    expect(renamed.credentialsCleared).toEqual([])
    // The name match trims, like the server's.
    const padded = mergeCloneWithScriptSelections(authored([{ name: ' Search ', script_id: 'script-r' }, { name: 'Login', script_id: 'script-l' }]), cloned())
    expect(row(padded.form, 0)?.http?.auth).toEqual({ type: 'bearer', token: '[REDACTED]' })
    expect(padded.credentialsCleared).toEqual([])
    // A name another source group still has is that group's identity: no fallback.
    const collides = mergeCloneWithScriptSelections(authored([{ name: 'Search', script_id: 'script-l' }]), cloned())
    expect(row(collides.form, 0)?.http?.auth?.password).toBeUndefined()
    expect(collides.credentialsCleared).toEqual(['Search'])
    // Two requested groups on the script: ambiguous, no fallback.
    const twice = mergeCloneWithScriptSelections(authored([{ name: 'Checkout', script_id: 'script-l' }, { name: 'Checkout 2', script_id: 'script-l' }]), cloned())
    expect(twice.credentialsCleared).toEqual(['Checkout', 'Checkout 2'])
  })

  it('keeps a source group the author left without a script as it was', () => {
    const { form, credentialsCleared } = mergeCloneWithScriptSelections(authored([{ name: 'Group 1', script_id: '' }]), cloned())
    expect(form.groups[0].name).toBe('Login')
    expect(row(form, 0)?.http?.auth?.password).toBe('[REDACTED]')
    expect(credentialsCleared).toEqual([])
  })
})

describe('Choose script on a group with masked credentials', () => {
  it('clears the masked credentials and keeps the other settings', () => {
    const form = scenarioFormStateFromStoredScenario({
      id: 'scenario', created_at: '', updated_at: '', script_count: 1, name: 'S', duration: '1m',
      scripts: [{ name: 'Login', script_id: 'script-l', vusers: 1, order: 0, runtime_settings: { base_url: 'https://a.example.test', env: { API_TOKEN: '[REDACTED]', REGION: 'east' }, override_fields: ['base_url', 'env.API_TOKEN', 'env.REGION'] } }],
    } as unknown as Parameters<typeof scenarioFormStateFromStoredScenario>[0], 'script-l')
    const { group, cleared } = scenarioGroupWithoutMaskedCredentials(form.groups[0])
    expect(cleared).toBe(true)
    const payload = buildRuntimeSettingsPayload(group.runtimeSettings!)
    expect(payload?.base_url).toBe('https://a.example.test')
    expect(payload?.env).toEqual({ API_TOKEN: '', REGION: 'east' })
    expect(scenarioGroupWithoutMaskedCredentials({ ...form.groups[0], runtimeSettings: undefined }).cleared).toBe(false)
  })
})
