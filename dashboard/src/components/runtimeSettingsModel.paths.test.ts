import { describe, expect, it, vi } from 'vitest'

import {
  applyRuntimeOverrideEdit,
  effectiveRuntimeValue,
  overrideFieldValue,
  resetOverrideField,
  runtimeOverrideFieldPaths,
  runtimeDraftFromOverride,
  runtimeOverrideRowFromDraft,
  setOverrideField,
  unrecognizedRuntimeOverrideFields,
} from './runtimeSettingsModel'
import { type ScenarioRuntimeSettingsDraft } from '../types'
import { type PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import { type ScriptConfig } from '../types/scripts'

function setAll(entries: Array<[string, unknown]>): ScenarioRuntimeSettingsDraft {
  let draft: ScenarioRuntimeSettingsDraft | undefined
  for (const [path, value] of entries) draft = setOverrideField(draft, path, value)
  return draft as ScenarioRuntimeSettingsDraft
}

describe('override paths match map and env keys by whole key', () => {
  const pairs: Array<[string, string]> = [
    ['env.app', 'env.app.url'],
    ['kafka.properties.ssl', 'kafka.properties.ssl.endpoint'],
    ['jms.properties.a', 'jms.properties.a.b'],
  ]

  for (const [shorter, longer] of pairs) {
    for (const order of [[shorter, longer], [longer, shorter]]) {
      it(`keeps both ${order[0]} and ${order[1]} when set in that order`, () => {
        const draft = setAll(order.map(path => [path, `value of ${path}`]))
        expect(runtimeOverrideFieldPaths(draft)).toEqual(expect.arrayContaining([shorter, longer]))
        expect(overrideFieldValue(draft, shorter)).toBe(`value of ${shorter}`)
        expect(overrideFieldValue(draft, longer)).toBe(`value of ${longer}`)
        const row = runtimeOverrideRowFromDraft(draft)
        expect(row?.override_fields).toEqual(expect.arrayContaining([shorter, longer]))
      })
    }

    it(`resetting ${shorter} keeps ${longer} and the reverse`, () => {
      const draft = setAll([[shorter, 'short'], [longer, 'long']])
      const withoutShorter = resetOverrideField(draft, shorter)
      expect(runtimeOverrideFieldPaths(withoutShorter)).toEqual([longer])
      expect(overrideFieldValue(withoutShorter, longer)).toBe('long')
      const withoutLonger = resetOverrideField(draft, longer)
      expect(runtimeOverrideFieldPaths(withoutLonger)).toEqual([shorter])
      expect(overrideFieldValue(withoutLonger, shorter)).toBe('short')
    })
  }

  it('resetting a dotted key out of a whole listed map keeps the shorter key', () => {
    const draft = setOverrideField(undefined, 'kafka.properties', { a: 'short', 'a.b': 'long' })
    const reset = resetOverrideField(draft, 'kafka.properties.a.b')
    expect(runtimeOverrideFieldPaths(reset)).toEqual(['kafka.properties.a'])
    expect(overrideFieldValue(reset, 'kafka.properties.a')).toBe('short')
  })

  it('a group key does not shadow a longer scenario key', () => {
    const scenario = setOverrideField(undefined, 'kafka.properties.a.b', 'scenario')
    const group = setOverrideField(undefined, 'kafka.properties.a', 'group')
    expect(effectiveRuntimeValue('kafka.properties.a.b', { group, scenario })).toEqual({ value: 'scenario', provenance: 'scenario_default' })
    expect(effectiveRuntimeValue('kafka.properties.a', { group, scenario })).toEqual({ value: 'group', provenance: 'group_override' })
  })
})

describe('effective fields of hand-written partial rows', () => {
  it('lists the compact browser leaves for a browser path sent with only the compact block', () => {
    const row: PartialRuntimeSettingsOverride = { browser: { headless: false }, override_fields: ['browser'] }
    expect(runtimeOverrideFieldPaths(row)).toEqual(['browser.headless'])
    const script = { browser: { engine: 'firefox', locale: 'de-DE', headless: true } } as unknown as ScriptConfig
    expect(effectiveRuntimeValue('browser.engine', { group: row, script })).toEqual({ value: 'firefox', provenance: 'script' })
    expect(effectiveRuntimeValue('browser.headless', { group: row, script })).toEqual({ value: false, provenance: 'group_override' })
  })

  it('keeps the whole browser path when browser_config is sent', () => {
    const row: PartialRuntimeSettingsOverride = { browser_config: { engine: 'chromium' }, override_fields: ['browser'] }
    expect(runtimeOverrideFieldPaths(row)).toEqual(['browser'])
  })

  it('does not apply an unlisted run_logic.iterations', () => {
    const row: PartialRuntimeSettingsOverride = {
      run_logic: { iterations: 10, workload_model: 'closed' },
      override_fields: ['run_logic.workload_model'],
    }
    expect(runtimeOverrideFieldPaths(row)).toEqual(['run_logic.workload_model'])
    const script = { run_logic: { iterations: 3 } } as unknown as ScriptConfig
    expect(effectiveRuntimeValue('run_logic.iterations', { group: row, script })).toEqual({ value: 3, provenance: 'script' })
  })

  it('still lists the compact iterations alias', () => {
    const row: PartialRuntimeSettingsOverride = { iterations: 5, override_fields: ['http.request_timeout_ms'] }
    expect(runtimeOverrideFieldPaths(row)).toContain('run_logic.iterations')
  })
})

describe('environment variables edited name by name', () => {
  // The API refuses a row that lists env.KEY with no value; a row stored
  // before that rule still loads, and saving it sends the empty value the run
  // already used.
  it('saves a stored row that lists an env name with no value as an explicit empty value', () => {
    const stored: PartialRuntimeSettingsOverride = { override_fields: ['env.Region', 'log.level'], log: { level: 'debug' } }
    expect(runtimeOverrideRowFromDraft(runtimeDraftFromOverride(stored))).toEqual({
      override_fields: ['env.Region', 'log.level'],
      env: { Region: '' },
      log: { level: 'debug' },
    })
  })

  it('resolves the env map from the names each layer lists, a name listed with no value running empty', () => {
    const scenario: PartialRuntimeSettingsOverride = { env: { Region: 'west', Tier: 'gold' }, override_fields: ['env.Region', 'env.Tier'] }
    const group: PartialRuntimeSettingsOverride = { env: { Region: 'east' }, override_fields: ['env.Region', 'env.Tier'] }
    expect(effectiveRuntimeValue('env', { scenario })).toEqual({ value: { Region: 'west', Tier: 'gold' }, provenance: 'scenario_default' })
    expect(effectiveRuntimeValue('env', { group, scenario })).toEqual({ value: { Region: 'east', Tier: '' }, provenance: 'group_override' })
  })
})

describe('override paths this version cannot parse', () => {
  const stored = {
    http: { request_timeout_ms: 5000, gone_field: 7 },
    override_fields: ['http.gone_field', 'http.request_timeout_ms'],
  } as unknown as ScenarioRuntimeSettingsDraft

  it('lists the unparseable entries as stored', () => {
    expect(unrecognizedRuntimeOverrideFields(stored)).toEqual(['http.gone_field'])
  })

  it('removes an unparseable entry and its value by its raw text', () => {
    const next = resetOverrideField(stored, 'http.gone_field')
    expect(next.override_fields).toEqual(['http.request_timeout_ms'])
    expect((next.http as Record<string, unknown> | undefined)?.gone_field).toBeUndefined()
    expect(next.http?.request_timeout_ms).toBe(5000)
    expect(unrecognizedRuntimeOverrideFields(next)).toEqual([])
  })
})

describe('rejected override paths', () => {
  it('leaves the draft unchanged and warns in dev mode when a path is invalid', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const fromEmpty = setOverrideField(undefined, 'unknown.section.field', 'x')
      expect(runtimeOverrideFieldPaths(fromEmpty)).toEqual([])

      const seeded = setOverrideField(undefined, 'http.request_timeout_ms', 5000)
      const afterBlankSet = setOverrideField(seeded, '', 'x')
      expect(runtimeOverrideFieldPaths(afterBlankSet)).toEqual(['http.request_timeout_ms'])
      expect(overrideFieldValue(afterBlankSet, 'http.request_timeout_ms')).toBe(5000)

      const afterBadReset = resetOverrideField(seeded, 'override_fields')
      expect(runtimeOverrideFieldPaths(afterBadReset)).toEqual(['http.request_timeout_ms'])

      const afterBadEdit = applyRuntimeOverrideEdit(seeded, 'unknown.section', { timeout: 1 })
      expect(runtimeOverrideFieldPaths(afterBadEdit)).toEqual(['http.request_timeout_ms'])

      expect(warn).toHaveBeenCalledTimes(4)
    } finally {
      warn.mockRestore()
    }
  })
})
