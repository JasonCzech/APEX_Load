import { describe, expect, it } from 'vitest'

import type { PartialRuntimeSettingsOverride, ScenarioRuntimeSettingsDraft } from '../types/runtimeSettings'
import { RUNTIME_CONFIG_FIELDS, type RuntimeConfigFieldMeta } from '../types/generated/runtimeConfigCatalog'
import { legacyRuntimeOverridePayload, normalizeRuntimeOverrideFieldPath, setOverrideField } from './runtimeSettingsModel'
import { buildRuntimeSettingsDraft } from './scenarioDraftUtils'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import KEYS from './runtimeSettingsKeys.fixture.json'
import SEMANTICS from './runtimeOverrideSemantics.fixture.json'

// Writes that take a runtime settings object refuse a key no runtime setting
// reads (pkg/api unknownRuntimeSettingsKeys). runtimeSettingsKeys.fixture.json
// is generated from the Go type; every row the dashboard builds must stay
// inside it.
const allowed = new Set(KEYS.paths)

function unknownKeys(value: unknown, path = '', out: string[] = []): string[] {
  if (allowed.has(`${path}.**`)) return out
  if (Array.isArray(value)) {
    value.forEach(item => unknownKeys(item, `${path}[]`, out))
    return out
  }
  if (value === null || typeof value !== 'object') return out
  for (const [key, child] of Object.entries(value)) {
    const field = path ? `${path}.${key}` : key
    if (allowed.has(field)) unknownKeys(child, field, out)
    else if (allowed.has(`${path}.*`)) unknownKeys(child, `${path}.*`, out)
    else out.push(field)
  }
  return out
}

function sampleValue(field: RuntimeConfigFieldMeta): unknown {
  switch (field.type) {
    case 'boolean': return true
    case 'int': case 'float': return Math.max(1, field.min ?? 1)
    case 'select': return field.options?.find(option => option !== '') ?? 'x'
    case 'string_list': return ['x']
    case 'key_value_map': return { 'X-Key': 'x' }
    case 'object_list': return [{}]
    case 'object': return {}
    default: return 'x'
  }
}

describe('runtime settings rows the dashboard sends', () => {
  it('reads a generated key list', () => {
    expect(allowed.has('kafka.brokers')).toBe(true)
    expect(allowed.has('kafka.sasl')).toBe(false)
    expect(unknownKeys({ kafka: { sasl: { password: 'x' } } })).toEqual(['kafka.sasl'])
  })

  it('a partial row with every editable field set uses only known keys', () => {
    let draft: ScenarioRuntimeSettingsDraft | undefined
    let set = 0
    for (const field of RUNTIME_CONFIG_FIELDS) {
      if (!normalizeRuntimeOverrideFieldPath(field.path)) continue
      draft = setOverrideField(draft, field.path, sampleValue(field))
      set++
    }
    expect(set).toBeGreaterThan(100)
    const payload = buildRuntimeSettingsPayload(draft!)
    expect(payload).toBeDefined()
    expect(unknownKeys(payload)).toEqual([])
  })

  it('the v1 and partial rows shared with pkg/api round-trip with only known keys', () => {
    for (const testCase of SEMANTICS as unknown as Array<{ name: string; row: PartialRuntimeSettingsOverride }>) {
      const draft = buildRuntimeSettingsDraft(testCase.row)
      const payload = buildRuntimeSettingsPayload(draft)
      expect({ name: testCase.name, unknown: unknownKeys(payload) }).toEqual({ name: testCase.name, unknown: [] })
      const legacy = legacyRuntimeOverridePayload(draft)
      expect({ name: testCase.name, unknown: unknownKeys(legacy) }).toEqual({ name: testCase.name, unknown: [] })
    }
  })
})
