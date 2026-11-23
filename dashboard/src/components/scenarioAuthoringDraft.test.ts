// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ScenarioFormState } from '../types/scenarioAuthoring'
import { assertDraftHasNoInlineCredentials, clearScenarioAuthoringDraft, migrateScenarioDraftCheckpoint, parseScenarioDraftCheckpoint, readScenarioDraftCheckpoint, saveScenarioAuthoringDraft, scenarioAuthoringDraftFromScripts, scenarioDraftTargetForDraft, type ScenarioAuthoringDraft } from './scenarioAuthoringDraft'
import { nextAuthoringCreateIntent } from './authoringCreateIntent'
import { emptyScenarioForm } from './scenarioFormModel'
const draft = (): ScenarioAuthoringDraft => ({ version: 3, projectId: 'project-a', savedAt: '2026-09-12T12:00:00Z', editingId: null, editingUpdatedAt: '', form: { name: '', duration: '', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false, groups: [{ name: '', script_id: '', stages: [], vusers: 0, ramp_up: '', ramp_down: '', initialization: 'at_runtime' }] } as ScenarioFormState, source: 'existing', startChoice: 'existing', shapeId: '', templateId: '', cloneId: '', step: 'source', visited: 1 })
afterEach(() => { localStorage.clear(); vi.restoreAllMocks() })
const flatMirrors = () => ({ runtime_pacing_type: '', runtime_ignore_think_time: false, runtime_log_level: '', runtime_auto_transactions: '', assignment_mode: 'auto', assignment_targets: [] as string[] })
describe('explicit scenario authoring checkpoints', () => {
  it('round trips incomplete work only within its project and clears it explicitly', () => {
    const value = draft(); saveScenarioAuthoringDraft(value)
    expect(readScenarioDraftCheckpoint('project-a')).toEqual(value)
    expect(readScenarioDraftCheckpoint('project-b')).toBeNull()
    clearScenarioAuthoringDraft('project-a')
    expect(readScenarioDraftCheckpoint('project-a')).toBeNull()
  })
  it('isolates checkpoints across new, scenario:<id>, and draft:<id> targets in the same project', () => {
    const fresh = draft()
    const edited = { ...draft(), editingId: 'scn-1', savedAt: '2026-09-12T12:05:00Z' }
    const linked = { ...draft(), savedAt: '2026-09-12T12:10:00Z', projectDraft: { id: 'draft-7', revision: 3 } }
    saveScenarioAuthoringDraft(fresh, 'new')
    saveScenarioAuthoringDraft(edited, 'scenario:scn-1')
    saveScenarioAuthoringDraft(linked, 'draft:draft-7')
    expect(readScenarioDraftCheckpoint('project-a', 'new')).toEqual(fresh)
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-1')).toEqual(edited)
    expect(readScenarioDraftCheckpoint('project-a', 'draft:draft-7')).toEqual(linked)
    clearScenarioAuthoringDraft('project-a', 'scenario:scn-1')
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-1')).toBeNull()
    expect(readScenarioDraftCheckpoint('project-a', 'new')).toEqual(fresh)
    expect(readScenarioDraftCheckpoint('project-a', 'draft:draft-7')).toEqual(linked)
    expect(scenarioDraftTargetForDraft(fresh)).toBe('new')
    expect(scenarioDraftTargetForDraft(edited)).toBe('scenario:scn-1')
    expect(scenarioDraftTargetForDraft(linked)).toBe('draft:draft-7')
    expect(readScenarioDraftCheckpoint('project-a')).toEqual(linked)
  })
  it('does not collide across dot-prefixed project IDs when clearing or reading target checkpoints', () => {
    const parentDraft = { ...draft(), projectId: 'proj', editingId: 'scn-1', savedAt: '2026-09-12T12:00:00Z' }
    const childDraft = { ...draft(), projectId: 'proj.sub', editingId: 'scn-2', savedAt: '2026-09-12T12:15:00Z' }
    const dottedTargetProject = { ...draft(), projectId: 'proj.scenario:1', savedAt: '2026-09-12T12:20:00Z' }
    saveScenarioAuthoringDraft(parentDraft, 'scenario:scn-1')
    saveScenarioAuthoringDraft(childDraft, 'scenario:scn-2')
    saveScenarioAuthoringDraft(dottedTargetProject, 'new')
    expect(readScenarioDraftCheckpoint('proj')).toEqual(parentDraft)
    expect(readScenarioDraftCheckpoint('proj.sub')).toEqual(childDraft)
    expect(readScenarioDraftCheckpoint('proj.scenario:1')).toEqual(dottedTargetProject)
    clearScenarioAuthoringDraft('proj')
    expect(readScenarioDraftCheckpoint('proj')).toBeNull()
    expect(readScenarioDraftCheckpoint('proj.sub')).toEqual(childDraft)
    expect(readScenarioDraftCheckpoint('proj.scenario:1')).toEqual(dottedTargetProject)
  })
  it('resolves, migrates, and clears legacy un-suffixed scenario and draft checkpoints by target', () => {
    const legacyKey = 'apexload.scenario.authoring.v1.project-a'
    const legacyEdited = { ...draft(), editingId: 'scn-legacy', savedAt: '2026-09-12T12:00:00Z' }
    localStorage.setItem(legacyKey, JSON.stringify(legacyEdited))
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-legacy')).toEqual(legacyEdited)
    // Clearing target 'new' must not destroy an un-migrated scenario checkpoint in legacyKey.
    clearScenarioAuthoringDraft('project-a', 'new')
    expect(localStorage.getItem(legacyKey)).not.toBeNull()
    // Saving under the scoped key migrates and removes the stale legacy key.
    saveScenarioAuthoringDraft({ ...legacyEdited, savedAt: '2026-09-12T12:05:00Z' }, 'scenario:scn-legacy')
    expect(localStorage.getItem(legacyKey)).toBeNull()
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-legacy')?.savedAt).toBe('2026-09-12T12:05:00Z')
    // Clearing a matching legacy checkpoint directly removes legacyKey too.
    localStorage.setItem(legacyKey, JSON.stringify(legacyEdited))
    clearScenarioAuthoringDraft('project-a', 'scenario:scn-legacy')
    expect(localStorage.getItem(legacyKey)).toBeNull()
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-legacy')).toBeNull()
  })
  it('keeps a new scenario\'s create intent through a reload and drops one that does not belong to it (AUTH-1)', () => {
    const intent = nextAuthoringCreateIntent(null, 'scenario_create', 'project-a', 'digest')
    saveScenarioAuthoringDraft({ ...draft(), createIntent: intent })
    expect(readScenarioDraftCheckpoint('project-a')?.createIntent).toEqual(intent)
    for (const foreign of [
      { ...draft(), createIntent: { ...intent, projectId: 'project-b' } },
      { ...draft(), createIntent: { ...intent, purpose: 'script_create' } },
      { ...draft(), createIntent: { ...intent, key: 'short' } },
      { ...draft(), editingId: 'scenario-1', createIntent: intent },
    ]) {
      expect(parseScenarioDraftCheckpoint(JSON.parse(JSON.stringify(foreign)), 'project-a')?.createIntent).toBeUndefined()
    }
  })
  it('does not announce success when storage is unavailable', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('Quota exceeded') })
    expect(() => saveScenarioAuthoringDraft(draft())).toThrow('Quota exceeded')
  })
  it.each([{ env: { KEY: 'inline-value' } }, { http: { headers: { Authorization: 'secret-value' } } }, { base_url: 'https://user:password@example.test' }, { base_url: 'https://example.test?token=secret' }, { java_vuser: { additional_vm_parameters: '-Dpassword=x' } }])('rejects inline sensitive configuration without dropping fields: %j', value => {
    expect(() => assertDraftHasNoInlineCredentials(value)).toThrow()
    expect(readScenarioDraftCheckpoint('project-a')).toBeNull()
  })
  it('retains project-secret references', () => {
    expect(() => assertDraftHasNoInlineCredentials({ env: { KEY: '{{secret.api_key}}' } })).not.toThrow()
    expect(() => assertDraftHasNoInlineCredentials({ env: { KEY: '{{ secret.api_key }}', OTHER: ' {{secret.other}} ' }, token: '{{ secret.token }}' })).not.toThrow()
    expect(() => assertDraftHasNoInlineCredentials({ env: { KEY: 'Bearer {{secret.api_key}}' } })).toThrow()
  })
  it('retains bound value references ({{secret.NAME:field}}) in env and credential fields', () => {
    expect(() => assertDraftHasNoInlineCredentials({ env: { DB_USER: '{{secret.CRM_LOGIN:username}}' } })).not.toThrow()
    expect(() => assertDraftHasNoInlineCredentials({ env: { DB_USER: '{{ secret.CRM_LOGIN:username }}' }, token: '{{secret.CRM_LOGIN:region}}' })).not.toThrow()
    const form = { name: 'S', groups: [{ name: 'g', script_id: 's', runtimeSettings: { env: { DB_USER: '{{secret.CRM_LOGIN:username}}' }, override_fields: ['env'] } }] }
    expect(() => assertDraftHasNoInlineCredentials(form)).not.toThrow()
    expect(() => assertDraftHasNoInlineCredentials({ env: { DB_USER: '{{secret.CRM_LOGIN:user:name}}' } })).toThrow()
  })
  it('upgrades six-step checkpoints to the scripts-first step order', () => {
    // Version 1 and 2 forms carried the flat runtime mirrors.
    const legacy = (step: string, visited: number) => ({ ...draft(), form: { ...draft().form, ...flatMirrors() }, version: 1, step, visited })
    expect(migrateScenarioDraftCheckpoint(legacy('start', 0))).toMatchObject({ version: 3, step: 'scripts', visited: 0 })
    expect(migrateScenarioDraftCheckpoint(legacy('scripts', 1))).toMatchObject({ version: 3, step: 'scripts', visited: 0 })
    expect(migrateScenarioDraftCheckpoint(legacy('source', 2))).toMatchObject({ version: 3, step: 'source', visited: 1 })
    expect(migrateScenarioDraftCheckpoint(legacy('review', 5))).toMatchObject({ version: 3, step: 'review', visited: 4 })
    expect(migrateScenarioDraftCheckpoint(legacy('source', 6))).toBeNull()
    saveScenarioAuthoringDraft(draft())
    localStorage.setItem(localStorage.key(0)!, JSON.stringify(legacy('run', 3)))
    expect(readScenarioDraftCheckpoint('project-a')).toMatchObject({ version: 3, step: 'run', visited: 2 })
  })
  it('composes a version 2 form\'s flat mirrors into its runtime override, goal config and assignment (AUTH-3)', () => {
    const v2 = {
      ...draft(),
      version: 2,
      form: {
        ...draft().form,
        ...flatMirrors(),
        runtime_pacing_type: 'fixed_delay', runtime_pacing_delay_ms: 1500,
        runtime_think_time_type: 'gaussian', runtime_think_time_ms: 800, runtime_think_time_std_ms: 100,
        runtime_iterations: 12, runtime_log_level: 'debug', runtime_auto_transactions: 'per_action',
        continue_on_error: false,
        browser_device_profile: 'iphone_15', browser_headless: 'true',
        // Canonical sections the mirrors compose into, and an advanced one they never touched.
        runtime_settings: { run_logic: { iterations: 1 }, log: { level: 'info' }, http: { request_timeout_ms: 9000 } },
        // A flat bound replaced its goal value and an absent one removed it.
        goal_target_average_tps: 120, goal_p95_latency_ms: 800,
        goal_config: { target_average_tps: 50, max_error_pct: 3, early_stop: { enabled: true } },
        assignment_mode: 'specific_hosts', assignment_targets: ['gen-1'],
        assignment: { mode: 'auto', pool_id: 'pool-a' },
      },
    }
    const migrated = migrateScenarioDraftCheckpoint(v2) as unknown as ScenarioAuthoringDraft
    expect(migrated.version).toBe(3)
    expect(migrated.form.runtime_settings).toEqual({
      pacing: { type: 'fixed_delay', delay_ms: 1500 },
      think_time: { type: 'gaussian', mean_ms: 800, std_ms: 100, ignore: false },
      run_logic: { iterations: 12, auto_transactions: 'per_action' },
      log: { level: 'debug' },
      http: { request_timeout_ms: 9000 },
      error_handling: { continue_on_error: false },
      browser: { device_profile: 'iphone_15', headless: true },
    })
    expect(migrated.form.goal_config).toEqual({ target_average_tps: 120, p95_latency_ms: 800, early_stop: { enabled: true } })
    expect(migrated.form.assignment).toEqual({ mode: 'specific_hosts', pool_id: 'pool-a', selected_targets: ['gen-1'] })
    for (const mirror of ['runtime_pacing_type', 'runtime_iterations', 'runtime_log_level', 'continue_on_error', 'browser_device_profile', 'runtime_ignore_think_time', 'goal_target_average_tps', 'goal_p95_latency_ms', 'assignment_mode', 'assignment_targets']) {
      expect(migrated.form, mirror).not.toHaveProperty(mirror)
    }
    // A version 2 form whose mirrors are not the types its reader required is refused.
    expect(migrateScenarioDraftCheckpoint({ ...v2, form: { ...v2.form, runtime_log_level: 3 } })).toBeNull()
  })
  it('ignores corrupted, wrong-version and cross-project checkpoints', () => {
    saveScenarioAuthoringDraft(draft())
    const storageKey = localStorage.key(0)!
    for (const invalid of ['{', JSON.stringify({ ...draft(), version: 4 }), JSON.stringify({ ...draft(), step: 'start' }), JSON.stringify({ ...draft(), visited: 5 }), JSON.stringify({ ...draft(), projectId: 'project-b' }), JSON.stringify({ ...draft(), form: { groups: [null] } })]) {
      localStorage.setItem(storageKey, invalid)
      expect(readScenarioDraftCheckpoint('project-a')).toBeNull()
    }
  })
  it('keeps the project draft a checkpoint continues, and drops a malformed link', () => {
    saveScenarioAuthoringDraft({ ...draft(), projectDraft: { id: 'scenario-draft-1', revision: 2 } })
    expect(readScenarioDraftCheckpoint('project-a')?.projectDraft).toEqual({ id: 'scenario-draft-1', revision: 2 })
    const storageKey = localStorage.key(0)!
    for (const malformed of [{ id: '', revision: 1 }, { id: 'x', revision: 0 }, { id: 'x', revision: 1.5 }, { id: 7, revision: 1 }, 'scenario-draft-1']) {
      localStorage.setItem(storageKey, JSON.stringify({ ...draft(), projectDraft: malformed }))
      const read = readScenarioDraftCheckpoint('project-a')
      expect(read, JSON.stringify(malformed)).not.toBeNull()
      expect(read).not.toHaveProperty('projectDraft')
    }
  })
  it('keeps a well-formed recorded baseline and drops a malformed one', () => {
    const recorded = { ...draft(), editingId: 'scenario-1', baselineTag: '"tag-a"', baselineForm: draft().form, baselineShapeId: 'constant' }
    saveScenarioAuthoringDraft(recorded)
    expect(readScenarioDraftCheckpoint('project-a')).toMatchObject({ baselineTag: '"tag-a"', baselineShapeId: 'constant', baselineForm: { name: '' } })
    const storageKey = localStorage.key(0)!
    for (const malformed of [{ baselineTag: '' }, { baselineTag: 7 }, { baselineForm: { name: 1, groups: [] } }, { baselineForm: { name: '' } }, { baselineShapeId: undefined }]) {
      localStorage.setItem(storageKey, JSON.stringify({ ...recorded, ...malformed }))
      const read = readScenarioDraftCheckpoint('project-a')
      expect(read, JSON.stringify(malformed)).not.toBeNull()
      expect(read).not.toHaveProperty('baselineTag')
      expect(read).not.toHaveProperty('baselineForm')
      expect(read).not.toHaveProperty('baselineShapeId')
      expect(read!.editingId).toBe('scenario-1')
    }
  })
  it('drops the recorded baseline when it alone pushes the checkpoint over the browser limit', () => {
    const big = { ...draft().form, name: 'x'.repeat(1_200_000) }
    const recorded = { ...draft(), editingId: 'scenario-1', form: big, baselineTag: '"tag-a"', baselineForm: big, baselineShapeId: 'constant' }
    saveScenarioAuthoringDraft(recorded)
    const read = readScenarioDraftCheckpoint('project-a')
    expect(read?.form.name).toBe(big.name)
    expect(read?.editingId).toBe('scenario-1')
    expect(read).not.toHaveProperty('baselineTag')
    expect(read).not.toHaveProperty('baselineForm')
    expect(read).not.toHaveProperty('baselineShapeId')
    // A form over the limit on its own is still refused.
    const huge = { ...draft(), form: { ...draft().form, name: 'x'.repeat(2_100_000) } }
    expect(() => saveScenarioAuthoringDraft(huge)).toThrow('exceeds the browser draft limit')
  })
})

it('upgrades legacy first-binding overlays and preserves canonical-only arrays', () => {
 saveScenarioAuthoringDraft(draft())
 const storageKey=localStorage.key(0)!
 const legacy={...draft(),form:{...draft().form,data_pool_id:'pool',data_pool_alias:'customers',data_pool_selection_strategy:'unique'}}
 localStorage.setItem(storageKey,JSON.stringify(legacy))
 const restored=readScenarioDraftCheckpoint('project-a')!
 expect(restored.form.data_pools).toEqual([{pool_id:'pool',alias:'customers',access_mode:'read_only',selection_strategy:'unique'}])
 expect(restored.form).not.toHaveProperty('data_pool_id')
 const canonical=[{pool_id:'first',alias:'first',access_mode:'read_only',selection_strategy:'sequential'},{pool_id:'second',alias:'second',access_mode:'read_only',selection_strategy:'random'}]
 // The old in-draft create action changed only the first-slot scalar fields.
 localStorage.setItem(storageKey,JSON.stringify({...legacy,form:{...legacy.form,data_pools:canonical}}))
 expect(readScenarioDraftCheckpoint('project-a')!.form.data_pools).toEqual([restored.form.data_pools![0],canonical[1]])
 localStorage.setItem(storageKey,JSON.stringify({...legacy,form:{...legacy.form,data_pool_id:'',data_pools:canonical}}))
 expect(readScenarioDraftCheckpoint('project-a')!.form.data_pools).toEqual([canonical[1]])
 // Current checkpoints have no scalar overlay and retain every canonical slot.
 localStorage.setItem(storageKey,JSON.stringify({...draft(),form:{...draft().form,data_pools:canonical}}))
 expect(readScenarioDraftCheckpoint('project-a')!.form.data_pools).toEqual(canonical)
 const current=readScenarioDraftCheckpoint('project-a')!
 saveScenarioAuthoringDraft(current)
 expect(readScenarioDraftCheckpoint('project-a')!.form.data_pools).toEqual(canonical)
})

it('round trips explicit live-table draft settings without reducing them to a read-only snapshot', () => {
 const value = draft()
 value.form.data_pools = [{ pool_id: '', alias: 'work', access_mode: 'live', selection_strategy: 'manual', live_options: { profile: 'native_queue', seed_policy: 'empty', columns: ['id'], durability: 'memory', end_mode: 'discard' } }]
 saveScenarioAuthoringDraft(value)
 expect(readScenarioDraftCheckpoint('project-a')?.form.data_pools).toEqual(value.form.data_pools)
})

describe('a scenario draft built from imported scripts', () => {
  it('opens in the builder at Model & Shape with one single-user group per script', () => {
    const draft = scenarioAuthoringDraftFromScripts('project-a', 'Orders', [{ id: 's1', name: 'List orders' }, { id: 's2', name: 'Open cart' }])
    // The builder refuses a project draft its parser does not accept.
    const parsed = parseScenarioDraftCheckpoint(JSON.parse(JSON.stringify(draft)), 'project-a')
    expect(parsed).not.toBeNull()
    expect(parsed!.step).toBe('source')
    expect(parsed!.form.name).toBe('Orders')
    expect(parsed!.form.groups.map(group => [group.name, group.script_id, group.vusers])).toEqual([['List orders', 's1', 1], ['Open cart', 's2', 1]])
    expect(() => assertDraftHasNoInlineCredentials(draft.form)).not.toThrow()
  })

  it('starts from the load the import source declared instead of one virtual user', () => {
    const draft = scenarioAuthoringDraftFromScripts('project-a', 'Split', [{ id: 's1', name: 'Balance' }, { id: 's2', name: 'Other' }], {
      termination_mode: 'iterations',
      groups: [{ vusers: 50, ramp_up: '1s', iterations: 200, initialization: 'at_runtime' }, undefined],
    })
    const parsed = parseScenarioDraftCheckpoint(JSON.parse(JSON.stringify(draft)), 'project-a')
    expect(parsed).not.toBeNull()
    expect(parsed!.form.termination_mode).toBe('iterations')
    expect(parsed!.form.groups.map(group => [group.script_id, group.vusers, group.ramp_up, group.iterations])).toEqual([['s1', 50, '1s', 200], ['s2', 1, '', undefined]])
  })

  it('seeds VUsers, ramp-up and loops from a saved script\'s preserved source_population when no population is passed', () => {
    const preserved = (source_population: Record<string, unknown>) => ({ metadata: { import: { preserved: { source_population } } } })
    const draft = scenarioAuthoringDraftFromScripts('project-a', 'Plan', [
      { id: 's1', name: 'Balance', script: preserved({ num_threads: 25, ramp_time_seconds: 10, loops: 3 }) },
      // Unresolved expressions (the *_source twins) and loops -1 set nothing.
      { id: 's2', name: 'Pay', script: preserved({ num_threads_source: '${__P(users)}', ramp_time_seconds: 5, loops: -1 }) },
      { id: 's3', name: 'Other' },
    ] as never)
    const parsed = parseScenarioDraftCheckpoint(JSON.parse(JSON.stringify(draft)), 'project-a')
    expect(parsed).not.toBeNull()
    expect(parsed!.form.groups.map(group => [group.script_id, group.vusers, group.ramp_up, group.iterations])).toEqual([['s1', 25, '10s', 3], ['s2', 1, '5s', undefined], ['s3', 1, '', undefined]])
    // Not every group has a finite loop count, so the scenario keeps its duration.
    expect(parsed!.form.termination_mode).not.toBe('iterations')
    const finite = scenarioAuthoringDraftFromScripts('project-a', 'Plan', [{ id: 's1', name: 'Balance', script: preserved({ num_threads: 2, loops: 4 }) }] as never)
    expect(finite.form.termination_mode).toBe('iterations')
    const scheduled = scenarioAuthoringDraftFromScripts('project-a', 'Plan', [{ id: 's1', name: 'Balance', script: preserved({ num_threads: 2, loops: 4, scheduler: true, duration_seconds: 60 }) }] as never)
    expect(scheduled.form.termination_mode).not.toBe('iterations')
    // A scheduled thread group's duration is the scenario's, not the form default.
    const longRun = scenarioAuthoringDraftFromScripts('project-a', 'Plan', [
      { id: 's1', name: 'Balance', script: preserved({ num_threads: 2, loops: -1, scheduler: true, duration_seconds: 600, delay_seconds: 5 }) },
      { id: 's2', name: 'Pay', script: preserved({ num_threads: 3, loops: -1, scheduler: true, duration_seconds: 900 }) },
      { id: 's3', name: 'Other', script: preserved({ num_threads: 1, loops: 2 }) },
    ] as never)
    expect(longRun.form.duration).toBe('900s')
    // A scheduled group whose duration is an unresolved expression sets none.
    const unresolved = scenarioAuthoringDraftFromScripts('project-a', 'Plan', [
      { id: 's1', name: 'Balance', script: preserved({ num_threads: 2, scheduler: true, duration_seconds: 600 }) },
      { id: 's2', name: 'Pay', script: preserved({ num_threads: 3, scheduler: true, duration_seconds_source: '${__P(duration)}' }) },
    ] as never)
    expect(unresolved.form.duration).toBe(emptyScenarioForm().duration)
  })

  it('keeps a joint evidence projection through a checkpoint and refuses one it could not edit (NA-B)', () => {
    const value = draft()
    value.form.joint_evidence = { population: 'transaction', dimensions: ['group', 'property:operation'] }
    saveScenarioAuthoringDraft(value)
    expect(readScenarioDraftCheckpoint('project-a')?.form.joint_evidence).toEqual({ population: 'transaction', dimensions: ['group', 'property:operation'] })
    const malformed = JSON.parse(JSON.stringify(value))
    malformed.form.joint_evidence = { population: 'action' }
    expect(parseScenarioDraftCheckpoint(malformed, 'project-a')).toBeNull()
  })

  it('keeps a chosen telemetry acceptance policy through a checkpoint and refuses a malformed one (TEL-B)', () => {
    const value = draft()
    value.form.telemetry_acceptance_policy_id = 'strict-gate'
    saveScenarioAuthoringDraft(value)
    expect(readScenarioDraftCheckpoint('project-a')?.form.telemetry_acceptance_policy_id).toBe('strict-gate')
    const malformed = JSON.parse(JSON.stringify(value))
    malformed.form.telemetry_acceptance_policy_id = { id: 'strict-gate' }
    expect(parseScenarioDraftCheckpoint(malformed, 'project-a')).toBeNull()
  })

  it('keeps a chosen telemetry budget policy through a checkpoint and refuses a malformed one (TEL-B)', () => {
    const value = draft()
    value.form.telemetry_budget_policy_id = 'tight-budgets'
    saveScenarioAuthoringDraft(value)
    expect(readScenarioDraftCheckpoint('project-a')?.form.telemetry_budget_policy_id).toBe('tight-budgets')
    const malformed = JSON.parse(JSON.stringify(value))
    malformed.form.telemetry_budget_policy_id = 15
    expect(parseScenarioDraftCheckpoint(malformed, 'project-a')).toBeNull()
  })

  it('names the groups of scripts that share a name apart, as the builder does', () => {
    const draft = scenarioAuthoringDraftFromScripts('project-a', 'Users', [{ id: 's1', name: 'Get user' }, { id: 's2', name: 'Get user' }, { id: 's3', name: 'get user' }])
    expect(draft.form.groups.map(group => group.name)).toEqual(['Get user', 'Get user (#2)', 'get user (#3)'])
  })

  it('keeps a read-only binding that takes each row once through a checkpoint', () => {
    const value = draft()
    value.form.data_pools = [{ pool_id: 'pool', alias: 'vouchers', access_mode: 'read_only', selection_strategy: 'pop' }]
    saveScenarioAuthoringDraft(value)
    expect(readScenarioDraftCheckpoint('project-a')?.form.data_pools).toEqual([{ pool_id: 'pool', alias: 'vouchers', access_mode: 'read_only', selection_strategy: 'pop' }])
  })
})

interface DraftCredentialRow { name: string, row: Record<string, unknown>, path: string, reference?: Record<string, unknown> }

// The server's rows are read at run time (pkg/api reads the same file), so
// both guards refuse the same builder shapes.
async function loadDraftCredentialRows(): Promise<DraftCredentialRow[]> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  // @ts-expect-error As above. jsdom's URL is not Node's, so the path is resolved as text.
  const { fileURLToPath } = await import('node:url')
  const here = (fileURLToPath(import.meta.url) as string).replace(/[^/\\]+$/, '')
  const source = readFileSync(`${here}../../../pkg/api/testdata/scenario_draft_credential_rows.json`, 'utf8') as string
  const rows = (JSON.parse(source) as { rows: DraftCredentialRow[] }).rows
  expect(rows.length).toBeGreaterThan(0)
  return rows
}

describe('draft credential guard on builder runtime rows', () => {
  const withRow = (place: 'scenario' | 'group', row: Record<string, unknown>) => {
    const value = draft()
    if (place === 'scenario') value.form.runtime_settings = structuredClone(row) as unknown as ScenarioFormState['runtime_settings']
    else value.form.groups[0].runtimeSettings = structuredClone(row) as unknown as ScenarioFormState['groups'][number]['runtimeSettings']
    return value
  }

  it('refuses each typed credential the builder writes, naming it, and keeps references', async () => {
    for (const { name, row, path, reference } of await loadDraftCredentialRows()) {
      for (const place of ['scenario', 'group'] as const) {
        const value = withRow(place, row)
        expect(() => saveScenarioAuthoringDraft(value), `${name} (${place})`).toThrow(path)
        expect(localStorage.length, name).toBe(0)
        if (reference) expect(() => saveScenarioAuthoringDraft(withRow(place, reference)), `${name} reference (${place})`).not.toThrow()
        localStorage.clear()
      }
    }
  })

  it('keeps the masked credentials of the scenario a draft edits, never of a new one', () => {
    const masked = {
      http: { auth: { type: 'basic', username: 'u', password: '[REDACTED]' }, default_headers: { 'X-Api-Key': '[REDACTED]' }, proxy: { url: 'http://[REDACTED]@proxy:8080' } },
      kafka: { sasl_password: '[REDACTED]', brokers: ['[REDACTED]@b:9092'] },
      env: { API_KEY: '[REDACTED]' },
      override_fields: ['http', 'kafka', 'env'],
    }
    const edit = { ...withRow('scenario', masked), editingId: 'scenario-1' }
    expect(() => saveScenarioAuthoringDraft(edit)).not.toThrow()
    expect(readScenarioDraftCheckpoint('project-a')?.form.runtime_settings).toEqual(masked)
    localStorage.clear()
    expect(() => saveScenarioAuthoringDraft(withRow('scenario', masked))).toThrow()
    // A placeholder does not excuse a typed credential beside it.
    const mixed = { ...withRow('scenario', { ...masked, jms: { password: 'typed-2' } }), editingId: 'scenario-1' }
    expect(() => saveScenarioAuthoringDraft(mixed)).toThrow('jms.password')
  })

  it('refuses a credential typed into the same string as a masked one', () => {
    const masked = {
      base_url: 'https://api.example.test/v1?api_key=[REDACTED]',
      http: { proxy: { url: 'http://[REDACTED]@proxy.example.test:8080' }, default_headers: { Cookie: 'session=[REDACTED]; theme=[REDACTED]' } },
      kafka: { brokers: ['[REDACTED]'] },
    }
    const edit = (row: Record<string, unknown>) => ({ ...withRow('scenario', row), editingId: 'scenario-1' })
    expect(() => saveScenarioAuthoringDraft(edit(masked))).not.toThrow()
    localStorage.clear()
    const proxy = { ...masked, http: { ...masked.http, proxy: { url: `${masked.http.proxy.url}?token=typed-secret-1` } } }
    expect(() => saveScenarioAuthoringDraft(edit(proxy))).toThrow('http.proxy.url')
    const cookie = { ...masked, http: { ...masked.http, default_headers: { Cookie: `${masked.http.default_headers.Cookie}; auth_token=typed-secret-2` } } }
    expect(() => saveScenarioAuthoringDraft(edit(cookie))).toThrow('Cookie')
    const parsed = parseScenarioDraftCheckpoint(JSON.parse(JSON.stringify(edit(proxy))), 'project-a')
    expect(JSON.stringify(parsed?.form)).not.toContain('typed-secret-1')
  })

  it('keeps a masked Java VM parameter and env echo of the scenario a draft edits', () => {
    const masked = { java_vuser: { additional_vm_parameters: ['[REDACTED]'] }, env: { API_TOKEN: '[REDACTED]' } }
    const edit = (row: Record<string, unknown>) => ({ ...withRow('group', row), editingId: 'scenario-1' })
    expect(() => saveScenarioAuthoringDraft(edit(masked))).not.toThrow()
    localStorage.clear()
    const typed = { ...masked, java_vuser: { additional_vm_parameters: ['[REDACTED]', '-Dother.token=typed-secret-3'] } }
    expect(() => saveScenarioAuthoringDraft(edit(typed))).toThrow()
  })

  it('opens a draft saved before the guard with its typed credentials removed and named', () => {
    const stored = withRow('group', { kafka: { sasl_password: 'typed-3', brokers: ['b:9092'] }, http: { default_header_list: [{ name: 'X-Api-Key', value: 'typed-4' }] } })
    const parsed = parseScenarioDraftCheckpoint({ ...JSON.parse(JSON.stringify(stored)), withheldCredentials: ['form.runtime_settings.database.dsn'] }, 'project-a')
    expect(parsed).not.toBeNull()
    expect(JSON.stringify(parsed?.form)).not.toMatch(/typed-[34]/)
    expect(parsed?.form.groups[0].runtimeSettings).toMatchObject({ kafka: { sasl_password: '', brokers: ['b:9092'] }, http: { default_header_list: [{ name: 'X-Api-Key', value: '' }] } })
    // The server's list (a project draft) and the browser's own findings.
    expect(parsed?.withheldCredentials).toEqual(['form.runtime_settings.database.dsn', 'http.default_header_list.X-Api-Key (group 1)', 'kafka.sasl_password (group 1)'])
    // The notice is never written back into a checkpoint.
    saveScenarioAuthoringDraft(parsed!)
    expect(localStorage.getItem(localStorage.key(0)!)).not.toContain('withheldCredentials')
  })

  it('ignores non-new legacy checkpoints when reading new target and migrates them before overwriting legacy key', () => {
    const legacyKey = 'apexload.scenario.authoring.v1.project-a'
    const legacyEdited = { ...draft(), editingId: 'scn-legacy', savedAt: '2026-09-12T12:00:00Z' }
    localStorage.setItem(legacyKey, JSON.stringify(legacyEdited))

    expect(readScenarioDraftCheckpoint('project-a', 'new')).toBeNull()
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-legacy')?.editingId).toBe('scn-legacy')

    const freshNew = { ...draft(), editingId: null, savedAt: '2026-09-12T12:05:00Z' }
    saveScenarioAuthoringDraft(freshNew, 'new')
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-legacy')?.editingId).toBe('scn-legacy')
    expect(readScenarioDraftCheckpoint('project-a', 'new')?.editingId).toBeNull()
  })

  it('round-trips optional releaseId and strips non-string releaseId values', () => {
    const withRelease: ScenarioAuthoringDraft = { ...draft(), releaseId: 'rel-2' }
    saveScenarioAuthoringDraft(withRelease)
    expect(readScenarioDraftCheckpoint('project-a', 'new')?.releaseId).toBe('rel-2')

    localStorage.clear()
    const clearedRelease: ScenarioAuthoringDraft = { ...draft(), editingId: 'scn-1', releaseId: '' }
    saveScenarioAuthoringDraft(clearedRelease)
    expect(readScenarioDraftCheckpoint('project-a', 'scenario:scn-1')?.releaseId).toBe('')

    const badRelease = parseScenarioDraftCheckpoint({ ...JSON.parse(JSON.stringify(draft())), releaseId: 123 }, 'project-a')
    expect(badRelease).not.toBeNull()
    expect(badRelease?.releaseId).toBeUndefined()
  })
})
