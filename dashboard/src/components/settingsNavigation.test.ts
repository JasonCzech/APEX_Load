import { describe, expect, it } from 'vitest'
import { SETTINGS_DESTINATIONS, settingsDestination, settingsHref, settingsOwner, settingsPageDestination, workspaceHref } from './settingsNavigation'
import { returnToOriginLabel } from './returnToOriginLabel'
import { destinationForValidationIssue, destinationPersistenceMode } from './settingsPageNavigation'
import { parseAppViewFromHash, viewToLocationHash } from '../appRouting'

describe('settings task navigation', () => {
  it('sends test data, live tables and project secrets to Shared assets, still found by name', () => {
    expect(settingsOwner('live-tables')).toBe('shared-assets')
    expect(parseAppViewFromHash(settingsHref('live-tables', '#/repository?projectId=p'))).toEqual({ page: 'shared-assets', section: 'test-data', kind: 'live', projectId: 'p', returnTo: '#/repository?projectId=p' })
    expect(settingsHref('live-tables', '#/repository?projectId=p')).toBe('#/shared-assets?section=test-data&kind=live&returnTo=%23%2Frepository%3FprojectId%3Dp&projectId=p')
    expect(parseAppViewFromHash(settingsHref('test-data', '#/tests?projectId=p', 'pool-1'))).toEqual({ page: 'shared-assets', section: 'test-data', resourceId: 'pool-1', projectId: 'p', returnTo: '#/tests?projectId=p' })
    expect(parseAppViewFromHash(settingsHref('secrets', '#/access?projectId=p'))).toEqual({ page: 'shared-assets', section: 'secrets', projectId: 'p', returnTo: '#/access?projectId=p' })
    expect(settingsDestination('test-data')?.title).toBe('Shared data pools')
    expect(settingsPageDestination('secrets')).toBeUndefined()
    expect(settingsPageDestination('redaction')?.id).toBe('redaction')
  })
  it('gives every destination one address with preserved workspace context', () => {
    expect(new Set(SETTINGS_DESTINATIONS.map(item => item.id)).size).toBe(SETTINGS_DESTINATIONS.length)
    for (const destination of SETTINGS_DESTINATIONS.filter(item => !item.sharedAssets)) {
      const hash = settingsHref(destination.id, '#/fleet?projectId=p&applicationId=a&releaseId=r&category=telemetry')
      expect(parseAppViewFromHash(hash)).toEqual({ page: settingsOwner(destination.id), setting: destination.id, projectId: 'p', applicationId: 'a', releaseId: 'r', returnTo: '#/fleet?projectId=p&applicationId=a&releaseId=r&category=telemetry' })
      expect(viewToLocationHash(parseAppViewFromHash(hash))).toBe(hash)
      expect(new URLSearchParams(hash.split('?')[1]).has('category')).toBe(false)
    }
  })
  it('keeps standing allocations separate from schedule defaults and handles invalid destinations', () => {
    expect(settingsDestination('allocations')?.subsection).toBe('reservations')
    expect(settingsDestination('scheduling')?.governance).toBe('schedule-defaults')
    expect(settingsDestination('invalid')).toBeUndefined()
    expect(settingsHref('invalid', '')).toBe('#/settings?setting=platform')
  })
  it.each(['#/dashboard?projectId=p', '#/schedules?projectId=p', '#/test/run-1?tab=control', '#/command-center?testId=run-1'])('preserves workflow and exact resource from %s', origin => {
    const hash = settingsHref('pools', origin, 'pool/a & b')
    const view = parseAppViewFromHash(hash)
    expect(view).toMatchObject({ page: 'settings', setting: 'pools', resourceId: 'pool/a & b', returnTo: origin })
    expect(parseAppViewFromHash(viewToLocationHash(view))).toEqual(view)
  })
  it('rejects external return destinations and preserves cross-owner Settings/Access/Shared assets returns', () => {
    expect(parseAppViewFromHash('#/settings?setting=grafana&returnTo=https%3A%2F%2Fevil.test')).toEqual({ page: 'settings', setting: 'grafana' })
    expect(settingsHref('authentication', '#/settings?setting=platform&projectId=p')).toBe('#/access?setting=authentication&returnTo=%23%2Fsettings%3Fsetting%3Dplatform%26projectId%3Dp&projectId=p')
    expect(settingsHref('grafana', '#/access?setting=authentication&projectId=p')).toBe('#/settings?setting=grafana&returnTo=%23%2Faccess%3Fsetting%3Dauthentication%26projectId%3Dp&projectId=p')
    // Same-owner hops do not attach self-referential returnTo chains.
    expect(settingsHref('features', '#/access?setting=authentication&projectId=p')).toBe('#/access?setting=features&projectId=p')
  })
  it('round trips alert monitoring routes', () => {
    expect(parseAppViewFromHash(viewToLocationHash({ page: 'monitoring', category: 'alerts' }))).toEqual({ page: 'monitoring', category: 'alerts' })
  })
})

describe('operational workspace handoffs', () => {
  it('preserves hierarchy and drops settings-only state', () => {
    const hash = '#/settings?setting=allocations&projectId=p&applicationId=a&releaseId=r&resourceId=pool'
    expect(workspaceHref('schedules', hash, 'p')).toBe('#/schedules?projectId=p&applicationId=a&releaseId=r')
    expect(workspaceHref('fleet', hash)).toBe('#/fleet?projectId=p&applicationId=a&releaseId=r')
  })
  it('does not attach children from a different project or invent an empty scope', () => {
    expect(workspaceHref('schedules', '#/settings?projectId=old&applicationId=a&releaseId=r', 'new')).toBe('#/schedules?projectId=new')
    expect(workspaceHref('fleet', '#/settings')).toBe('#/fleet')
    expect(workspaceHref('tests', '#/new-test?projectId=p&applicationId=a&releaseId=r&scenarioId=s', undefined, { view: 'plans' })).toBe('#/tests?view=plans&projectId=p&applicationId=a&releaseId=r')
  })
})

 it('distinguishes project target-system connections from platform graph configuration', () => {
   expect(settingsDestination('prometheus-capture')).toMatchObject({ scope: 'project', title: 'Prometheus test monitoring' })
   expect(settingsDestination('prometheus')).toMatchObject({ scope: 'deployment', title: 'APEX platform graphs' })
 })

 describe('validation destination resolution and persistence modes', () => {
   it('exposes roles & access matrix under Access & Security governance', () => {
     expect(settingsDestination('roles')).toMatchObject({
       group: 'Access & Security',
       title: 'Roles & access matrix',
       section: 'general',
       subsection: 'governance',
       governance: 'service-account-apis',
     })
     expect(settingsOwner('roles')).toBe('access')
   })

   it('maps validation issues to their exact sub-destination', () => {
     expect(destinationForValidationIssue({ section: 'integrations', subsection: 'grafana', field: 'grafana.base_url' }).id).toBe('grafana')
     expect(destinationForValidationIssue({ section: 'integrations', field: 'confluence.allowed_hosts' }).id).toBe('confluence')
     expect(destinationForValidationIssue({ section: 'general', subsection: 'governance', field: 'schedule_defaults.blackout' }).id).toBe('scheduling')
     expect(destinationForValidationIssue({ section: 'general', subsection: 'governance', field: 'script_imports.allow_source_secret_migration' }).id).toBe('imports')
     expect(destinationForValidationIssue({ section: 'general', subsection: 'platform', field: 'general.usage_snapshot_interval_seconds' }).id).toBe('platform')
     expect(destinationForValidationIssue({ section: 'capacity', subsection: 'generator', field: 'capacity_planning.headroom_pct' }).id).toBe('planning')
     expect(destinationForValidationIssue({ section: 'thresholds', field: 'thresholds.max_p99_latency_ms' }).id).toBe('thresholds')
   })

   it('classifies destination persistence accurately', () => {
     expect(destinationPersistenceMode('preferences')).toBe('immediate')
     expect(destinationPersistenceMode('elk-capture')).toBe('panel')
     expect(destinationPersistenceMode('analysis')).toBe('panel')
     expect(destinationPersistenceMode('pools')).toBe('panel')
     expect(destinationPersistenceMode('audit')).toBe('readonly')
     expect(destinationPersistenceMode('roles')).toBe('readonly')
     expect(destinationPersistenceMode('platform')).toBe('shared-draft')
     expect(destinationPersistenceMode('grafana')).toBe('shared-draft')
   })

   it('organizes Settings-owned destinations into the seven task groups', () => {
     const groups = Array.from(new Set(
       SETTINGS_DESTINATIONS.filter(item => settingsOwner(item.id) === 'settings').map(item => item.group),
     ))
     expect(groups).toEqual([
       'Personal',
       'Workspaces',
       'Test Capture & Publishing',
       'Platform',
       'Alerts & Scheduling',
       'Infrastructure',
       'Connections',
     ])
     expect(destinationForValidationIssue({ section: 'general' }).id).toBe('platform')
   })

   it('formats shared returnTo origin labels consistently', () => {
     expect(returnToOriginLabel('#/repository?projectId=p')).toBe('Return to repository')
     expect(returnToOriginLabel('#/settings?setting=platform')).toBe('Return to Settings')
     expect(returnToOriginLabel('#/access?accessView=accounts')).toBe('Return to Access')
     expect(returnToOriginLabel('#/dashboard?projectId=p')).toBe('Return to Dashboard')
     expect(returnToOriginLabel('#/scripts?projectId=p')).toBe('Return to Scripts')
     expect(returnToOriginLabel('#/other')).toBe('Return to originating workflow')
   })
 })
