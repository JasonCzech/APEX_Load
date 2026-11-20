import { describe, expect, it } from 'vitest'

import { reapplyRuntimeEdits } from './groupRuntimeSettingsModel'
import { overrideFieldValue, resetOverrideField, setOverrideField } from './runtimeSettingsModel'
import { buildRuntimeSettingsDraft } from './scenarioDraftUtils'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import type { RuntimeSettingsOverride } from '../types/runtimeSettings'

const draftOf = (row: object) => buildRuntimeSettingsDraft(row as RuntimeSettingsOverride)

// Reload settings after a revision conflict: the user's edits are written onto
// the newer row leaf by leaf, so a section either row lists whole is never
// written back whole over another session's sibling edit.
describe('reapplyRuntimeEdits', () => {
  it('keeps another session\'s sibling leaf of a v1 section listed whole', () => {
    const baseline = draftOf({ http: { connect_timeout_ms: 1000, request_timeout_ms: 5000 } })
    const edited = setOverrideField(baseline, 'http.connect_timeout_ms', 2000)
    const latest = draftOf({ http: { connect_timeout_ms: 1000, request_timeout_ms: 9000 }, override_fields: ['http'] })

    const { draft, paths } = reapplyRuntimeEdits(baseline, edited, latest)
    expect(paths).toEqual(['http.connect_timeout_ms'])
    expect(overrideFieldValue(draft, 'http.connect_timeout_ms')).toBe(2000)
    expect(overrideFieldValue(draft, 'http.request_timeout_ms')).toBe(9000)
  })

  it('keeps another session\'s key of a map listed whole', () => {
    const baseline = draftOf({ jms: { properties: { a: '1', b: '2' } } })
    const edited = setOverrideField(baseline, 'jms.properties.a', '10')
    const latest = draftOf({ jms: { properties: { a: '1', b: '20' } }, override_fields: ['jms.properties'] })

    const { draft, paths } = reapplyRuntimeEdits(baseline, edited, latest)
    expect(paths).toEqual(['jms.properties.a'])
    expect(overrideFieldValue(draft, 'jms.properties')).toEqual({ a: '10', b: '20' })
  })

  it('resets only the leaf the user reset', () => {
    const baseline = draftOf({ http: { connect_timeout_ms: 1000, request_timeout_ms: 5000 } })
    const edited = resetOverrideField(baseline, 'http.connect_timeout_ms')
    const latest = draftOf({ http: { connect_timeout_ms: 1000, request_timeout_ms: 9000 }, override_fields: ['http'] })

    const { draft, paths } = reapplyRuntimeEdits(baseline, edited, latest)
    expect(paths).toEqual(['http.connect_timeout_ms'])
    expect(overrideFieldValue(draft, 'http.connect_timeout_ms')).toBeUndefined()
    expect(overrideFieldValue(draft, 'http.request_timeout_ms')).toBe(9000)
  })

  it('carries a removed env name onto the newer row and keeps its other names', () => {
    const baseline = draftOf({ env: { A: 'x', C: 'w' } })
    const edited = setOverrideField(baseline, 'env.A', undefined)
    const latest = draftOf({ env: { A: 'x', C: 'w2' }, override_fields: ['env'] })

    const { draft, paths } = reapplyRuntimeEdits(baseline, edited, latest)
    expect(paths).toEqual(['env.A'])
    expect(buildRuntimeSettingsPayload(draft!)).toEqual({ env: { A: '', C: 'w2' }, override_fields: ['env.A', 'env.C'] })
  })

  it('writes a path the user added and leaves the newer row alone when nothing changed', () => {
    const baseline = draftOf({ http: { request_timeout_ms: 5000 }, override_fields: ['http.request_timeout_ms'] })
    const latest = draftOf({ http: { request_timeout_ms: 9000 }, override_fields: ['http.request_timeout_ms'] })
    expect(reapplyRuntimeEdits(baseline, baseline, latest)).toEqual({ draft: latest, paths: [] })

    const edited = setOverrideField(baseline, 'think_time.type', 'none')
    const { draft, paths } = reapplyRuntimeEdits(baseline, edited, latest)
    expect(paths).toEqual(['think_time.type'])
    expect(overrideFieldValue(draft, 'think_time.type')).toBe('none')
    expect(overrideFieldValue(draft, 'http.request_timeout_ms')).toBe(9000)
  })
})
