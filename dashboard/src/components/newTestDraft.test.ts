// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { clearNewTestDraft, NewTestDraftCredentialError, readNewTestDraft, saveNewTestDraft, type NewTestDraft } from './newTestDraft'
import { scenarioIdentity, targetOrigin } from './newTestPresentation'

export function draftFixture(): NewTestDraft {
  return { version: 1, projectId: 'project', applicationId: 'app', scenarioId: 'scenario', scenarioUpdatedAt: 'v1', pageMode: 'launch', runName: 'Smoke', releaseId: 'release', runDefaultOverrides: { duration: '1m', runtime_settings: { continue_on_error: false, pacing: null } }, groupRunOverrides: { one: { vusers: 20 } }, scheduledStartLocal: '', selectedTimeslotId: '', newReleaseName: '', showNewRelease: false, editingScheduleId: null,
    scheduleDraft: { name: 'Nightly', cron_expr: '@daily', timezone: 'UTC', release_id: '', timeslot_id: '', run_name_template: '', enabled: false, approval_policy: 'manual_review', missed_run_policy: 'skip', blackout_windows: [], maintenance_windows: [], availability_windows: [], disabled_from: '', disabled_until: '' } }
}
describe('New Test draft storage and presentation', () => {
  beforeEach(() => { window.sessionStorage.clear(); vi.restoreAllMocks() })
  it('round-trips explicit false/null overrides and cannot restore a different scope', () => {
    const draft = draftFixture()
    saveNewTestDraft(draft)
    expect(readNewTestDraft('project', 'app')).toEqual(draft)
    expect(readNewTestDraft('other', 'app')).toBeNull()
    expect(readNewTestDraft('project', 'other')).toBeNull()
    clearNewTestDraft('project', 'app')
    expect(readNewTestDraft('project', 'app')).toBeNull()
  })
  it.each(['{broken', 'null', '{"version":1}', JSON.stringify({ ...draftFixture(), runDefaultOverrides: {} }), JSON.stringify({ ...draftFixture(), groupRunOverrides: { one: { vusers: [] } } })])('ignores malformed stored data %s', value => {
    window.sessionStorage.setItem('apexload.newTest.draft.v1.project.app', value)
    expect(readNewTestDraft('project', 'app')).toBeNull()
  })
  it('round-trips the run metric SLA layer, still reads monitor-rule-only drafts, and refuses malformed layers', () => {
    const rule = { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'avg' as const, comparator: 'lte' as const, threshold: 80, severity: 'fail' as const, min_coverage_pct: 95, start_offset_seconds: 0 }
    const metricSlaDraft: NewTestDraft['metricSlaDraft'] = {
      metric_slas: { overrides: { 'route-latency': { disabled: true } }, additional: [{ id: 'sla-1', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true }] },
      monitor_rules: [rule],
    }
    saveNewTestDraft({ ...draftFixture(), metricSlaDraft })
    expect(readNewTestDraft('project', 'app')?.metricSlaDraft).toEqual(metricSlaDraft)
    // Written before metric SLAs existed.
    saveNewTestDraft({ ...draftFixture(), monitorRules: [rule] })
    expect(readNewTestDraft('project', 'app')?.monitorRules).toEqual([rule])
    for (const bad of [[], { monitor_rules: {} }, { monitor_rules: [{ source_id: 'prom' }] }, { metric_slas: [] }, { metric_slas: { overrides: [] } }, { metric_slas: { overrides: { a: 1 } } }, { metric_slas: { additional: {} } }, { metric_slas: { additional: [{ id: 'x' }] } }]) {
      window.sessionStorage.setItem('apexload.newTest.draft.v1.project.app', JSON.stringify({ ...draftFixture(), metricSlaDraft: bad }))
      expect(readNewTestDraft('project', 'app'), JSON.stringify(bad)).toBeNull()
    }
  })
  it('round-trips the run data bindings and refuses malformed ones', () => {
    const draft: NewTestDraft = { ...draftFixture(), runDataPools: [{ alias: 'users', pool_id: 'pool-b', access_mode: 'read_only', selection_strategy: 'sequential' }] }
    saveNewTestDraft(draft)
    expect(readNewTestDraft('project', 'app')?.runDataPools).toEqual(draft.runDataPools)
    for (const runDataPools of [{}, [{ alias: 'users' }], [{ alias: 'users', pool_id: 7 }], [{ alias: 'users', pool_id: 'p', live_options: 'x' }]]) {
      window.sessionStorage.setItem('apexload.newTest.draft.v1.project.app', JSON.stringify({ ...draftFixture(), runDataPools }))
      expect(readNewTestDraft('project', 'app'), JSON.stringify(runDataPools)).toBeNull()
    }
  })
  it('refuses typed credentials in run overrides and keeps references and masked values', () => {
    const typed = { ...draftFixture(), groupRunOverrides: { one: { vusers: 20, runtime_settings: { kafka: { sasl_mechanism: 'plain', sasl_username: 'u', sasl_password: 'hunter2' } } } } } as NewTestDraft
    expect(() => saveNewTestDraft(typed)).toThrow(NewTestDraftCredentialError)
    expect(() => saveNewTestDraft(typed)).toThrow('kafka.sasl_password (group “one”)')
    const defaults = { ...draftFixture(), runDefaultOverrides: { runtime_settings: { http: { default_headers: { 'X-Api-Key': 'hunter2' } } } } } as NewTestDraft
    expect(() => saveNewTestDraft(defaults)).toThrow('http.default_headers.X-Api-Key (run defaults)')
    expect(JSON.stringify(Object.values(window.sessionStorage))).not.toContain('hunter2')
    for (const password of ['{{secret.KAFKA}}', '[REDACTED]']) {
      const kept = { ...draftFixture(), groupRunOverrides: { one: { runtime_settings: { kafka: { sasl_password: password } } } } } as NewTestDraft
      expect(() => saveNewTestDraft(kept), password).not.toThrow()
      expect(readNewTestDraft('project', 'app')).toEqual(kept)
    }
  })
  it('reports storage failures instead of claiming a draft was saved', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('Storage blocked') })
    expect(() => saveNewTestDraft(draftFixture())).toThrow('Storage blocked')
  })
  it('distinguishes duplicate scenario names and redacts credential-bearing endpoints', () => {
    expect(scenarioIdentity({ name: 'Smoke', id: 'one' })).not.toBe(scenarioIdentity({ name: 'Smoke', id: 'two' }))
    expect(targetOrigin('https://user:password@example.com:8443/private?token=secret#key')).toBe('https://example.com:8443')
    expect(targetOrigin('{{env.URL}}/orders')).toBe('Dynamic target — resolved at runtime')
    expect(targetOrigin('/orders')).toBeNull()
    expect(targetOrigin(undefined)).toBeNull()
  })
})


describe('run policy selection drafts', () => {
  it('preserves immutable revisions and explicit project-default clears', () => {
    for (const analysisPolicySelections of [{}, { browser: { id: 'browser', revision: 2 }, journey: { id: 'journey', revision: 1 } }]) {
      const draft = { ...draftFixture(), analysisPolicySelections, scheduleDraft: { ...draftFixture().scheduleDraft, analysis_policy_selections: analysisPolicySelections } }
      saveNewTestDraft(draft)
      const restored = readNewTestDraft('project', 'app')
      expect(restored?.analysisPolicySelections).toEqual(analysisPolicySelections)
      expect(restored?.scheduleDraft.analysis_policy_selections).toEqual(analysisPolicySelections)
    }
  })
  it('refuses a malformed stored selection without restoring a default draft', () => {
    window.sessionStorage.setItem('apexload.newTest.draft.v1.project.app', JSON.stringify({ ...draftFixture(), analysisPolicySelections: { browser: { id: 'browser', revision: 0 } } }))
    expect(readNewTestDraft('project', 'app')).toBeNull()
    window.sessionStorage.setItem('apexload.newTest.draft.v1.project.app', JSON.stringify({ ...draftFixture(), scheduleDraft: { ...draftFixture().scheduleDraft, analysis_policy_selections: { journey: { id: 'journey', revision: 0 } } } }))
    expect(readNewTestDraft('project', 'app')).toBeNull()
  })

  it('round-trips stopAtEnabled and stopAtLocal while accepting older drafts without them', () => {
    const withStopAt: NewTestDraft = { ...draftFixture(), stopAtEnabled: true, stopAtLocal: '2027-05-12T21:30' }
    saveNewTestDraft(withStopAt)
    expect(readNewTestDraft('project', 'app')).toEqual(withStopAt)

    for (const bad of [{ stopAtEnabled: 'yes' }, { stopAtLocal: 12345 }]) {
      window.sessionStorage.setItem('apexload.newTest.draft.v1.project.app', JSON.stringify({ ...draftFixture(), ...bad }))
      expect(readNewTestDraft('project', 'app')).toBeNull()
    }
  })
})
