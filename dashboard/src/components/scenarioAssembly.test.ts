import { describe, expect, it } from 'vitest'

import type { ScenarioDraft, StoredScenario, TestSummary } from '../types'
import { buildEffectiveScenarioGroups, buildEmptyRunDefaultOverrides, buildGroupsForRunPayload, buildRunLoadProfilePreview, buildRuntimeSettingsForRun, groupOverrideKey } from './newTestRunModel'
import {
  draftAsRun, formGroupsAsRun, moveScenarioDraftGroup, scenarioCreatePayload, scenarioDraftFromForm, scenarioDraftFromStoredScenario, scenarioEstimateRequest,
  scenarioLoadPreview, scenarioTimelineGroups, scenarioUpsertPayload, storedScenarioAsRun, type ScriptLookup,
} from './scenarioAssembly'
import { assertDraftHasNoInlineCredentials } from './scenarioAuthoringDraft'
import { scenarioFormStateFromStoredScenario } from './scenarioFormModel'
import { buildInitialScenarioDraft, buildScenarioDraftFromTest, scenarioDraftReducer } from './scenarioDraftUtils'
import type { CreateTestPayload, ScenarioUpsertPayload } from './scenarioPayloadUtils'

function omit<T extends object>(value: T, keys: string[]): Partial<T> {
  return Object.fromEntries(Object.entries(value).filter(([key]) => !keys.includes(key))) as Partial<T>
}

// A saved scenario authoring every field, with explicit false, zero and
// clear values beside absent (inherited) ones.
function kitchenSinkScenario(): StoredScenario {
  return {
    id: 'scenario-1', name: 'Checkout', project_id: 'proj', workload_shape_id: 'custom', duration: '10m', start_delay: '30s',
    scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: true, created_at: '', updated_at: '', script_count: 2,
    assignment: { mode: 'specific_hosts', selected_targets: ['gen-a:9090', 'gen-b:9090'], required_labels: { zone: 'east' }, tolerate_generator_loss: true, failover_policy: 'continue', recovery_spare_vusers: 0 },
    goal_config: { p95_latency_ms: 800, max_error_pct: 0, stop_on_sla_breach: false, stop_on_max_errors: true, sla_breach_window: '45s', transaction_rules: [{ transaction: 'Checkout', metric: 'p95_duration_ms', comparator: 'lte', threshold: 900 }] },
    traffic_profile: { version: 1, source: 'csv', value_semantics: 'tps', runtime_target: 'tps', interpolation: 'step', source_duration: '10m', target_duration: '10m', mappings: [], refreshed_at: '2026-10-08T00:00:00Z' } as unknown as StoredScenario['traffic_profile'],
    runtime_settings: {
      pacing: { type: 'fixed_delay', delay_ms: 0 },
      think_time: { type: 'fixed', mean_ms: 0, ignore: false },
      error_handling: { continue_on_error: false, snapshot_on_error: true },
      run_logic: { iterations: 3, auto_transactions: 'per_action' },
      log: { level: 'debug' },
      env: { REGION: 'east' },
    },
    data_pools: [{ pool_id: 'pool-1', pool_name: 'Users', alias: 'users', access_mode: 'read_only', selection_strategy: 'sequential' }],
    scripts: [
      { order: 0, name: 'Browse', script_id: 'script-a', vusers: 20, ramp_up: '1m', ramp_down: '30s', start_offset: '0s', initialization: 'at_once', transaction_response_time_sla_ms: 0,
        runtime_settings: { run_logic: { iterations: 0 } }, assignment: { mode: 'auto', required_labels: { tier: 'gold' } } },
      { order: 1, name: 'Watch', script_id: 'script-b', role: 'observer', vusers: 1, initialization: 'at_runtime',
        stages: [{ name: 'Warm', type: 'ramp_up', duration: '1m', target_vusers: 2 }, { name: 'Hold', type: 'hold', duration: '5m', target_vusers: 2 }] },
    ],
  }
}

// What the API stores for a scenario save.
function storedFromUpsert(payload: ScenarioUpsertPayload, id: string): StoredScenario {
  return {
    id, name: payload.name, project_id: payload.project_id, workload_shape_id: payload.workload_shape_id, duration: payload.duration,
    termination_mode: payload.termination_mode, start_delay: payload.start_delay, scenario_mode: payload.scenario_mode,
    script_shakeout: payload.script_shakeout, resource_baseline: payload.resource_baseline, assignment: payload.assignment,
    goal_config: payload.goal_config, traffic_profile: payload.traffic_profile, runtime_settings: payload.runtime_settings as StoredScenario['runtime_settings'],
    data_pools: payload.data_pools, created_at: '', updated_at: '', script_count: payload.groups.length,
    scripts: payload.groups.map((group, order) => ({
      order, name: group.name, script_id: group.script_id, role: group.role, vusers: group.vusers, ramp_up: group.ramp_up, ramp_down: group.ramp_down,
      start_offset: group.start_offset, stages: group.stages, iterations: group.iterations, runtime_settings: group.runtime_settings as StoredScenario['runtime_settings'],
      initialization: group.initialization, assignment: group.assignment, transaction_response_time_sla_ms: group.transaction_response_time_sla_ms,
    })),
  }
}

// What the API returns for a created (queued) run.
function testFromCreate(payload: CreateTestPayload, id: string): TestSummary {
  return {
    id, name: payload.name, duration: payload.duration, termination_mode: payload.termination_mode, start_delay: payload.start_delay,
    scenario_mode: payload.scenario_mode, script_shakeout: payload.script_shakeout, resource_baseline: payload.resource_baseline,
    assignment: payload.assignment, goal_config: payload.goal_config, runtime_settings: payload.runtime_settings, project_id: payload.project_id,
    application_id: payload.application_id, release_id: payload.release_id, scenario_id: payload.scenario_id, data_pools: payload.data_pools,
    groups: (payload.groups || []).map(group => ({
      name: group.name || '', script_id: group.script_id, script_name: '', protocol: 'http', role: group.role, vusers: group.vusers,
      ramp_up: group.ramp_up, ramp_down: group.ramp_down, start_offset: group.start_offset, stages: group.stages,
      // A run created now records whether its iterations were authored; a
      // legacy run (unknown) is covered separately below.
      iteration_override: group.iterations, iteration_override_known: true, runtime_settings: group.runtime_settings,
      initialization: group.initialization, assignment: group.assignment, transaction_response_time_sla_ms: group.transaction_response_time_sla_ms,
    })),
  } as unknown as TestSummary
}

describe('scenario assembly', () => {
  it('the scenario save payload has no data_pools', () => {
    const stored = kitchenSinkScenario()
    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(form).not.toHaveProperty('data_pools')
    const saved = scenarioUpsertPayload(scenarioDraftFromForm(form))
    expect(saved).not.toHaveProperty('data_pools')
  })
  it('round-trips every field of a saved scenario through save and reload (TestHub)', () => {
    const stored = kitchenSinkScenario()
    const first = scenarioUpsertPayload(scenarioDraftFromStoredScenario(stored, ), { projectId: 'proj', workloadShapeId: 'custom' })
    const reloaded = storedFromUpsert(first, stored.id)
    const second = scenarioUpsertPayload(scenarioDraftFromStoredScenario(reloaded, ), { projectId: 'proj', workloadShapeId: 'custom' })
    expect(second).toEqual(first)
    // Authored values survive, including explicit false and zero.
    expect(first).toMatchObject({
      name: 'Checkout', duration: '10m', start_delay: '30s', script_shakeout: false, resource_baseline: true,
      assignment: { mode: 'specific_hosts', selected_targets: ['gen-a:9090', 'gen-b:9090'], required_labels: { zone: 'east' }, tolerate_generator_loss: true, failover_policy: 'continue', recovery_spare_vusers: 0 },
      goal_config: { p95_latency_ms: 800, max_error_pct: 0, stop_on_sla_breach: false, stop_on_max_errors: true, sla_breach_window: '45s', transaction_rules: [{ transaction: 'Checkout', metric: 'p95_duration_ms', comparator: 'lte', threshold: 900 }] },
      traffic_profile: stored.traffic_profile,
    })
    // Scenario data bindings are retired: a save sends none.
    expect(first).not.toHaveProperty('data_pools')
    expect(first.runtime_settings).toMatchObject({
      pacing: { type: 'fixed_delay', delay_ms: 0 }, error_handling: { continue_on_error: false, snapshot_on_error: true },
      run_logic: { iterations: 3, auto_transactions: 'per_action' }, log: { level: 'debug' }, env: { REGION: 'east' },
    })
    expect(first.groups[0]).toMatchObject({ name: 'Browse', vusers: 20, ramp_up: '1m', ramp_down: '30s', initialization: 'at_once', transaction_response_time_sla_ms: 0, runtime_settings: { run_logic: { iterations: 0 } } })
    expect(first.groups[0]).not.toHaveProperty('iterations')
    expect(first.groups[1]).toMatchObject({ name: 'Watch', role: 'observer', stages: [{ name: 'Warm', type: 'ramp_up', duration: '1m', target_vusers: 2 }, { name: 'Hold', type: 'hold', duration: '5m', target_vusers: 2 }] })
  })

  it("passes a reopened scenario's secret references, spaced or not, through the checkpoint's credential check into its save payload", () => {
    // The editor shows references as authored, spacing included (AUTH-C).
    const scenario = {
      created_at: '2026-10-01T00:00:00Z', updated_at: '2026-10-01T00:00:00Z',
      id: 'secret-refs', name: 'Secret references', duration: '5m',
      runtime_settings: { env: { API_TOKEN: '{{ secret.api_token }}' } },
      scripts: [{ order: 0, name: 'Checkout', script_id: 'script-a', vusers: 5, runtime_settings: { env: { GROUP_TOKEN: '{{secret.group_token}}' } } }],
    } as unknown as StoredScenario
    const form = scenarioFormStateFromStoredScenario(scenario, '')
    expect(() => assertDraftHasNoInlineCredentials(form)).not.toThrow()
    const payload = scenarioUpsertPayload(scenarioDraftFromForm(form))
    expect(payload.runtime_settings?.env).toEqual({ API_TOKEN: '{{ secret.api_token }}' })
    expect(payload.groups?.[0]?.runtime_settings?.env).toEqual({ GROUP_TOKEN: '{{secret.group_token}}' })
    // A literal value is still refused by the same check.
    expect(() => assertDraftHasNoInlineCredentials({ ...form, runtime_settings: { env: { API_TOKEN: 'literal-token' } } })).toThrow()
  })

  it("carries a scenario's joint evidence into its save and run payloads (NA-B)", () => {
    const projection = { population: 'action' as const, dimensions: ['name', 'property:operation'] }
    const stored = { ...kitchenSinkScenario(), joint_evidence: projection }
    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(form.joint_evidence).toEqual(projection)
    expect(form.joint_evidence).not.toBe(projection)
    const draft = scenarioDraftFromForm(form)
    expect(scenarioUpsertPayload(draft).joint_evidence).toEqual(projection)
    expect(scenarioCreatePayload(draft).joint_evidence).toEqual(projection)
    // Turned off, a save sends none, which clears it.
    expect(scenarioUpsertPayload(scenarioDraftFromForm({ ...form, joint_evidence: undefined }))).not.toHaveProperty('joint_evidence')
  })

  it("carries a scenario's chosen telemetry acceptance policy into its save and run payloads (TEL-B)", () => {
    const stored = { ...kitchenSinkScenario(), telemetry_acceptance_policy_id: 'strict-gate' }
    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(form.telemetry_acceptance_policy_id).toBe('strict-gate')
    const draft = scenarioDraftFromForm(form)
    expect(scenarioUpsertPayload(draft).telemetry_acceptance_policy_id).toBe('strict-gate')
    expect(scenarioCreatePayload(draft).telemetry_acceptance_policy_id).toBe('strict-gate')
    // A capacity estimate does not depend on the policy, so it never sends it.
    expect(scenarioEstimateRequest(draft)).not.toHaveProperty('telemetry_acceptance_policy_id')
    // Cleared, a save sends none, which returns the scenario to the project's default.
    expect(scenarioUpsertPayload(scenarioDraftFromForm({ ...form, telemetry_acceptance_policy_id: undefined }))).not.toHaveProperty('telemetry_acceptance_policy_id')
  })

  it("carries a scenario's chosen telemetry budget policy into its save and run payloads, never its estimate (TEL-B)", () => {
    const stored = { ...kitchenSinkScenario(), telemetry_budget_policy_id: 'tight-budgets' }
    const form = scenarioFormStateFromStoredScenario(stored, '')
    expect(form.telemetry_budget_policy_id).toBe('tight-budgets')
    const draft = scenarioDraftFromForm(form)
    expect(scenarioUpsertPayload(draft).telemetry_budget_policy_id).toBe('tight-budgets')
    expect(scenarioCreatePayload(draft).telemetry_budget_policy_id).toBe('tight-budgets')
    expect(scenarioEstimateRequest(draft)).not.toHaveProperty('telemetry_budget_policy_id')
    // Cleared, a save sends none, which returns the scenario's runs to the system threshold settings.
    expect(scenarioUpsertPayload(scenarioDraftFromForm({ ...form, telemetry_budget_policy_id: undefined }))).not.toHaveProperty('telemetry_budget_policy_id')
  })

  it('assembles TestHub edits the way the form shows them', () => {
    const form = scenarioFormStateFromStoredScenario(kitchenSinkScenario(), '')
    // The goal fields edit the form's goal config, its only goal store
    // (AUTH-3): an edited value is assembled, a cleared one is absent.
    const goal = { ...form.goal_config, p95_latency_ms: 600 }
    delete goal.max_error_pct
    const edited = scenarioDraftFromForm({ ...form, goal_config: goal })
    expect(edited.goalConfig.p95_latency_ms).toBe(600)
    expect(edited.goalConfig).not.toHaveProperty('max_error_pct')
    // A scenario that ends by iterations has no duration.
    const iterations = scenarioUpsertPayload(scenarioDraftFromForm({ ...form, termination_mode: 'iterations', duration: '10m' }))
    expect(iterations).toMatchObject({ termination_mode: 'iterations', duration: '' })
    // An unnamed draft saves under the caller's fallback name.
    expect(scenarioUpsertPayload(scenarioDraftFromForm({ ...form, name: '' }), { fallbackName: 'Draft scenario' }).name).toBe('Draft scenario')
  })

  it('keeps absent values absent so they inherit', () => {
    const stored: StoredScenario = { ...kitchenSinkScenario(), goal_config: undefined, runtime_settings: undefined, start_delay: undefined, traffic_profile: undefined, assignment: undefined,
      scripts: [{ order: 0, script_id: 'script-a', vusers: 5 }] }
    const payload = scenarioUpsertPayload(scenarioDraftFromStoredScenario(stored, ))
    expect(payload).not.toHaveProperty('goal_config')
    expect(payload).not.toHaveProperty('runtime_settings')
    expect(payload).not.toHaveProperty('start_delay')
    expect(payload).not.toHaveProperty('traffic_profile')
    expect(payload.groups[0]).not.toHaveProperty('runtime_settings')
    expect(payload.groups[0]).not.toHaveProperty('iterations')
    expect(payload.groups[0]).not.toHaveProperty('assignment')
  })

  it('round-trips a new run through create and its queued revision (CreateTestModal, revision editor)', () => {
    const draft = scenarioDraftFromStoredScenario(kitchenSinkScenario(), )
    const created = scenarioCreatePayload(buildInitialScenarioDraft(draft, []), { projectId: 'proj', folderId: null })
    expect(created).toMatchObject({ project_id: 'proj', folder_id: null, name: 'Checkout' })
    // A new run keeps the scenario's traffic profile: it has no source run to
    // inherit it from. A scenario's (retired) data bindings are not carried.
    expect(created.traffic_profile).toEqual(kitchenSinkScenario().traffic_profile)
    expect(created.data_pools).toBeUndefined()
    // The queued run reloads into the revision editor; saving it unchanged
    // creates the same run (a new queued copy of it).
    const revision = scenarioCreatePayload(buildScenarioDraftFromTest(testFromCreate(created, 'run-1')))
    // Ownership fields come from the source run; the authored scenario is the same.
    const authored = (payload: CreateTestPayload) => omit({ ...payload, groups: payload.groups?.map(group => omit(group, ['revision_source_group_index'])) },
      ['revision_source_test_id', 'folder_id', 'project_id', 'data_pools', 'traffic_profile'])
    expect(revision.revision_source_test_id).toBe('run-1')
    expect(authored(revision)).toEqual(authored(created))
    expect(revision.groups?.map(group => group.revision_source_group_index)).toEqual([0, 1])
    // A second revision of the revision is stable.
    const again = scenarioCreatePayload(buildScenarioDraftFromTest(testFromCreate(revision, 'run-2')))
    expect({ ...again, revision_source_test_id: 'run-1' }).toEqual({ ...revision, project_id: again.project_id, folder_id: again.folder_id })
  })

  it('sends a revision clear for a source value the draft emptied, and inherits an untouched one', () => {
    const test = testFromCreate(scenarioCreatePayload(scenarioDraftFromStoredScenario(kitchenSinkScenario(), )), 'run-1')
    const draft = buildScenarioDraftFromTest(test)
    const emptied: ScenarioDraft = { ...draft, goalConfig: {}, startDelay: '' }
    const payload = scenarioCreatePayload(emptied)
    expect(payload.goal_config).toEqual({})
    expect(payload.start_delay).toBe('0s')
    // A legacy run whose group iteration ownership is unknown never turns the
    // effective value into a group override.
    const legacy = { ...test, groups: test.groups?.map(group => ({ ...group, iteration_override: 7, iteration_override_known: false, runtime_settings: undefined })) } as TestSummary
    expect(scenarioCreatePayload(buildScenarioDraftFromTest(legacy)).groups?.every(group => group.iterations === undefined)).toBe(true)
  })

  it('keeps group identity across rename, reorder, add and remove (revision)', () => {
    const base = scenarioDraftFromStoredScenario(kitchenSinkScenario(), )
    const three = { ...base, groups: [...base.groups, { ...base.groups[0], name: 'Search', scriptId: 'script-c' }] }
    const test = testFromCreate(scenarioCreatePayload(three), 'run-1')
    let draft = buildScenarioDraftFromTest(test)
    draft = scenarioDraftReducer(draft, { type: 'updateGroup', index: 1, patch: { name: 'Watch renamed' } })
    draft = moveScenarioDraftGroup(draft, 2, 0)
    draft = scenarioDraftReducer(draft, { type: 'removeGroup', index: 1 })
    draft = scenarioDraftReducer(draft, { type: 'addGroup', group: { ...base.groups[0], name: 'Added', scriptId: 'script-d' } })
    const groups = scenarioCreatePayload(draft).groups || []
    expect(groups.map(group => [group.name, group.revision_source_group_index, group.revision_new_group])).toEqual([
      ['Search', 2, undefined],
      ['Watch renamed', 1, undefined],
      ['Added', undefined, true],
    ])
    expect(moveScenarioDraftGroup(draft, 0, 9)).toBe(draft)
  })

  it('estimates the run the draft would create', () => {
    const draft = scenarioDraftFromStoredScenario(kitchenSinkScenario(), )
    // A new run's pool bindings are left out: the estimate never reads pool
    // content, and binding them would load every pool on each edit.
    const estimate = scenarioEstimateRequest(draft, { projectId: 'proj' })
    expect(estimate).not.toHaveProperty('data_pools')
    expect(estimate).toEqual(omit(scenarioCreatePayload(draft, { projectId: 'proj' }), ['data_pools']))
    // A revision's bindings come from its source run and stay.
    const revisionDraft = buildScenarioDraftFromTest(testFromCreate(scenarioCreatePayload(draft), 'run-1'))
    expect(scenarioEstimateRequest(revisionDraft).data_pools).toEqual(scenarioCreatePayload(revisionDraft).data_pools)
    // A host selection still being authored is estimated as automatic, in
    // the same pool with the same labels and loss tolerance.
    const pending = { ...draft, assignment: { mode: 'specific_hosts' as const, selected_targets: [], pool_id: 'east-pool', required_labels: { zone: 'east' }, tolerate_generator_loss: true } }
    expect(scenarioEstimateRequest(pending).assignment).toMatchObject({ mode: 'auto', pool_id: 'east-pool', required_labels: { zone: 'east' }, tolerate_generator_loss: true })
    expect(scenarioCreatePayload(pending).assignment).toMatchObject({ mode: 'specific_hosts' })
  })

  it('launches a saved scenario with overrides only, and previews the effective run (NewTestPage)', () => {
    const stored = kitchenSinkScenario()
    const none = buildEmptyRunDefaultOverrides()
    // No override: nothing authored is sent, everything inherits.
    expect(buildRuntimeSettingsForRun(stored, none)).toBeUndefined()
    expect(buildGroupsForRunPayload(stored, {})).toBeUndefined()
    // The displayed preview is the stored scenario's own load profile.
    const preview = scenarioLoadPreview(scenarioDraftFromStoredScenario(stored, ))
    expect(preview).toEqual(buildRunLoadProfilePreview(stored.scripts, stored.duration, stored.start_delay, Boolean(stored.resource_baseline), stored.traffic_profile, stored.scenario_mode, stored.goal_config?.target_average_tps))
    // A scenario without groups previews nothing (no starter group).
    expect(scenarioLoadPreview(scenarioDraftFromStoredScenario({ ...stored, scripts: [] }, )).points).toEqual([])
  })

  it('preserves group parameter_overrides across stored scenario -> draft -> upsert payload', () => {
    const stored = {
      id: 'scenario-params',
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
        parameter_overrides: {
          env: { values: ['staging'], selection: 'random' },
        },
      }],
    } as Parameters<typeof scenarioDraftFromStoredScenario>[0]
    const payload = scenarioUpsertPayload(scenarioDraftFromStoredScenario(stored))
    expect(payload.groups[0].parameter_overrides).toEqual({
      env: { values: ['staging'], selection: 'random' },
    })
  })

  it('drops overrides written for another script', () => {
    const draft = scenarioDraftFromStoredScenario({
      id: 'scenario-params',
      created_at: '',
      updated_at: '',
      script_count: 1,
      name: 'Params',
      duration: '1m',
      scripts: [{ order: 0, name: 'Checkout', script_id: 'script-a', vusers: 10 }],
    } as Parameters<typeof scenarioDraftFromStoredScenario>[0])
    draft.groups[0].parameterOverrides = { env: { values: ['staging'] } }
    draft.groups[0].parameterOverridesScriptId = 'script-other'
    const payload = scenarioUpsertPayload(draft)
    expect(payload.groups[0].parameter_overrides).toBeUndefined()
  })

  it('times the composition timeline from the groups as they would be saved', () => {
    const draft = scenarioDraftFromStoredScenario(kitchenSinkScenario(), )
    expect(scenarioTimelineGroups(draft.groups)).toEqual([
      { name: 'Browse', script_id: 'script-a', start_offset: '0s', ramp_up: '1m', ramp_down: '30s', vusers: 20 },
      { name: 'Watch', script_id: 'script-b', vusers: 2, stages: draft.groups[1].stages, role: 'observer' },
    ])
  })
})

describe('device groups', () => {
  const script = (protocol: string, appium?: object) => ({ protocol, script: { config: { base_url: '', ...(appium ? { appium } : {}) } } }) as unknown as ReturnType<ScriptLookup>
  const library: Record<string, ReturnType<ScriptLookup>> = {
    http: script('http'),
    phones: script('appium', { devices: [{ name: 'Pixel 8' }, { name: 'Pixel 7' }, { name: 'Galaxy S24' }] }),
    phone: script('appium', {}),
  }
  const scriptOf: ScriptLookup = id => library[id]
  const stages = [{ type: 'hold', duration: '5m', target_vusers: 4 }]
  const stored = (scripts: Partial<StoredScenario['scripts'][number]>[], patch: Partial<StoredScenario> = {}) => ({
    id: 's', name: 'Mobile', duration: '5m', scenario_mode: 'vuser_driven', created_at: '', updated_at: '', script_count: scripts.length,
    scripts: scripts.map((item, order) => ({ order, name: `Group ${order + 1}`, ...item })), ...patch,
  }) as StoredScenario

  it('sizes the form by the list and saves a count of 0, without a load shape\'s stages', () => {
    const form = scenarioFormStateFromStoredScenario(stored([
      { script_id: 'http', vusers: 20, stages },
      { script_id: 'phones', role: 'observer', vusers: 4, stages },
    ]), '')
    const groups = formGroupsAsRun(form, scriptOf, 'stepped-ramp')
    expect(groups[0]).toBe(form.groups[0])
    expect(groups[1]).toMatchObject({ role: 'observer', deviceCount: 3, stages: [] })
    const saved = scenarioUpsertPayload(scenarioDraftFromForm({ ...form, groups }))
    expect(saved.groups[1]).toMatchObject({ role: 'observer', vusers: 0 })
    expect(saved.groups[1].stages ?? []).toEqual([])
    expect(saved.groups[0]).toEqual(scenarioUpsertPayload(scenarioDraftFromForm(form)).groups[0])
    // The page's own preview and estimate see the real count.
    const draft = scenarioDraftFromForm({ ...form, groups })
    expect(scenarioTimelineGroups(draft.groups)[1]).toMatchObject({ vusers: 3, device_count: 3 })
  })

  it('says load for a load-role device group, whose controller default is observer', () => {
    const form = scenarioFormStateFromStoredScenario(stored([{ script_id: 'phones', role: 'load', vusers: 4 }]), '')
    const saved = scenarioUpsertPayload(scenarioDraftFromForm({ ...form, groups: formGroupsAsRun(form, scriptOf) }))
    expect(saved.groups[0]).toMatchObject({ role: 'load', vusers: 0 })
  })

  it('leaves a scenario without a device list as it was, object and payload', () => {
    const scenario = stored([{ script_id: 'http', vusers: 20 }, { script_id: 'phone', role: 'observer', vusers: 2 }])
    const form = scenarioFormStateFromStoredScenario(scenario, '')
    expect(formGroupsAsRun(form, scriptOf, 'stepped-ramp')).toBe(form.groups)
    const draft = scenarioDraftFromForm(form)
    expect(draftAsRun(draft, scriptOf)).toBe(draft)
    expect(storedScenarioAsRun(scenario, scriptOf)).toBe(scenario)
    expect(JSON.stringify(scenarioUpsertPayload(draft))).not.toContain('device')
  })

  it('sizes a stored count of 0 by the script\'s list, and by the default once the list is gone', () => {
    const phones = { script_id: 'phones', role: 'observer' as const, vusers: 0 }
    expect(storedScenarioAsRun(stored([phones]), scriptOf).scripts[0]).toMatchObject({ vusers: 3, device_count: 3 })
    expect(storedScenarioAsRun(stored([{ ...phones, script_id: 'phone' }]), scriptOf).scripts[0]).toMatchObject({ vusers: 2 })
    // The script is not loaded: nothing is known.
    const unknown = stored([{ ...phones, script_id: 'elsewhere', protocol: 'appium' }])
    expect(storedScenarioAsRun(unknown, scriptOf)).toBe(unknown)
  })

  it('sends a load shape\'s stages of a one-device observer at its own size, and ignores a run\'s ramps for it', () => {
    const shaped = { ...stored([{ script_id: 'phone', role: 'observer', vusers: 1, stages: [{ type: 'hold', duration: '5m', target_vusers: 40 }] }]), workload_shape_id: 'stepped-ramp' } as StoredScenario
    const forRun = storedScenarioAsRun(shaped, scriptOf)
    const sent = buildGroupsForRunPayload(forRun, { [groupOverrideKey(forRun.scripts[0])]: { vusers: 3, ramp_up: '30s' } })?.[0]
    expect(sent).toMatchObject({ vusers: 1, stages: [{ target_vusers: 1 }] })
    expect(sent?.ramp_up).toBeUndefined()
  })

  it('sends a run a count of 0 for a device group, whatever this run typed, and its own device list decides the size', () => {
    const scenario = stored([{ script_id: 'phones', role: 'observer', vusers: 0 }, { script_id: 'http', vusers: 5 }])
    const two = { override_fields: ['appium.devices'], appium: { devices: [{ name: 'A' }, { name: 'B' }] } } as unknown as StoredScenario['runtime_settings']
    const forRun = storedScenarioAsRun(scenario, scriptOf, { group: ref => ref.script_id === 'phones' ? two : undefined })
    expect(forRun.scripts[0]).toMatchObject({ vusers: 2, device_count: 2 })
    const typed = { [groupOverrideKey(forRun.scripts[0])]: { vusers: 9 } }
    expect(buildEffectiveScenarioGroups(forRun, typed)[0].vusers).toBe(2)
    const payload = buildGroupsForRunPayload(forRun, typed)
    expect(payload?.map(group => group.vusers)).toEqual([0, 5])
  })

  it('sizes a queued run\'s copy by the count the run reported, not by the script as it is now', () => {
    const test = {
      id: 'run', name: 'Mobile', duration: '5m', status: 'QUEUED', created_at: '', total_vusers: 4,
      groups: [{ name: 'Phones', script_id: 'phones', script_name: '', protocol: 'appium', role: 'observer', vusers: 4, device_count: 4 }],
    } as unknown as TestSummary
    const draft = draftAsRun(buildScenarioDraftFromTest(test), scriptOf)
    expect(draft.groups[0]).toMatchObject({ vusers: 4, deviceCount: 4 })
    expect(scenarioCreatePayload(draft).groups?.[0]).toMatchObject({ role: 'observer', vusers: 0 })
    // Another script chosen for the group is sized by its own list.
    const changed = draftAsRun(scenarioDraftReducer(draft, { type: 'updateGroup', index: 0, patch: { scriptId: 'phone' } }), scriptOf)
    expect(changed.groups[0].deviceCount).toBeUndefined()
    // Also before that script's config is loaded: the old run's count is not the new script's.
    const elsewhere = draftAsRun(
      scenarioDraftReducer(draft, { type: 'updateGroup', index: 0, patch: { scriptId: 'elsewhere' } }),
      () => ({ id: 'elsewhere', name: 'Elsewhere', protocol: 'appium', created_at: '' }) as never,
    )
    expect(elsewhere.groups[0].deviceCount).toBeUndefined()
  })

  it.each(['group', 'scenario'] as const)('asks for the count of a queued run\'s copy once its %s device list is reset', layer => {
    const two = { override_fields: ['appium.devices'], appium: { devices: [{ name: 'A' }, { name: 'B' }] } }
    const test = {
      id: 'run', name: 'Mobile', duration: '5m', status: 'QUEUED', created_at: '', total_vusers: 2,
      ...(layer === 'scenario' ? { runtime_settings: two } : {}),
      groups: [{ name: 'Phones', script_id: 'phones', script_name: '', protocol: 'appium', role: 'observer', vusers: 2, device_count: 2, ...(layer === 'group' ? { runtime_settings: two } : {}) }],
    } as unknown as TestSummary
    const authored = buildScenarioDraftFromTest(test)
    expect(draftAsRun(authored, scriptOf).groups[0]).toMatchObject({ vusers: 2, deviceCount: 2 })
    const reset = layer === 'group'
      ? scenarioDraftReducer(authored, { type: 'updateGroup', index: 0, patch: { runtimeSettings: undefined } })
      : { ...authored, runtimeSettings: { ...authored.runtimeSettings, appium: undefined, override_fields: [] } }
    const draft = draftAsRun(reset, scriptOf)
    expect(draft.groups[0]).toMatchObject({ vusers: 2, deviceCountUnknown: true })
    expect(draft.groups[0].deviceCount).toBeUndefined()
    // A count the controller can compare with the run's script, not a silent default.
    expect(scenarioCreatePayload(draft).groups?.[0].vusers).toBe(2)
  })
})
