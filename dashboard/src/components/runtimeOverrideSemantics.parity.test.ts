import { describe, expect, it } from 'vitest'

import type { ScriptConfig, TransactionSLAConfig } from '../types/scripts'
import type { PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import { resolveTransactionSlaPolicy, type ResolvedTransactionSLAPolicy, type TransactionSLALayer } from './runtime-settings/transactionSlaPolicyResolver'
import {
  RUNTIME_OVERRIDE_ROW_KEYS,
  effectiveRuntimeValue,
  isPartialRuntimeDraft,
  isRuntimeDraftEmpty,
  legacyRuntimeOverridePayload,
  listedRuntimeOverrideZeroValue,
  overrideFieldValue,
  overrideFromRuntimeDraft,
  partialRuntimeOverrideFromDraft,
  resolveRuntimeOverrideFields,
  resolveRuntimeRowsValue,
  runtimeDraftFromOverride,
  runtimeRowCoversPath,
  withListedZeroValues,
} from './runtimeSettingsModel'
import { buildRuntimeSettingsDraft } from './scenarioDraftUtils'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import SEMANTICS from './runtimeOverrideSemantics.fixture.json'

interface SemanticsCase {
  name: string
  protocol: string
  script: ScriptConfig
  row: PartialRuntimeSettingsOverride
  fields: string[]
  values: Record<string, unknown>
}

const CASES = SEMANTICS as unknown as SemanticsCase[]

/** Go reports a nil list or map as null and every unset leaf as its zero; the dashboard reads both as absent. */
function emptyLike(value: unknown): boolean {
  if (value === undefined || value === null) return true
  if (Array.isArray(value)) return value.length === 0
  if (typeof value === 'object') return Object.keys(value as object).length === 0
  return false
}

function sameAsGo(dashboard: unknown, go: unknown, strict: boolean): boolean {
  if (emptyLike(dashboard) && emptyLike(go)) return true
  if (!strict && dashboard === undefined && (go === 0 || go === false || go === '')) return true
  return JSON.stringify(dashboard) === JSON.stringify(go)
}

describe('v1 and partial override semantics shared with pkg/api (runtimeOverrideSemantics.fixture.json)', () => {
  it('has cases to compare', () => {
    expect(CASES.length).toBeGreaterThan(5)
  })

  for (const testCase of CASES) {
    it(`${testCase.name}: reads the fields and values the backend applies`, () => {
      expect([...resolveRuntimeOverrideFields(testCase.row)].sort()).toEqual([...testCase.fields].sort())
      for (const [path, goValue] of Object.entries(testCase.values)) {
        const effective = effectiveRuntimeValue(path, { group: testCase.row, script: testCase.script })
        const covered = runtimeRowCoversPath(testCase.row, path)
        // A partial row's listed leaf must read exactly as applied (its explicit 0,
        // false or empty included); elsewhere an unset value reads as the zero.
        const strict = covered && isPartialRuntimeDraft(testCase.row) && testCase.fields.includes(path)
        expect([path, sameAsGo(effective.value, goValue, strict)], `${path}: ${JSON.stringify(effective.value)} vs Go ${JSON.stringify(goValue)}`).toEqual([path, true])
        if (strict) {
          expect([path, sameAsGo(overrideFieldValue(runtimeDraftFromOverride(testCase.row), path), goValue, true)]).toEqual([path, true])
        }
      }
    })
  }
})

describe('listed plain leaves with no stored value', () => {
  it('read back as the zero the backend applies, while a pointer leaf stays not set', () => {
    const row: PartialRuntimeSettingsOverride = {
      error_handling: {},
      web_runtime: { data_formatting: {} },
      override_fields: ['error_handling.max_retries', 'web_runtime.data_formatting.auto_detect', 'http.default_header_list', 'http.keep_alive', 'kafka.mock'],
    }
    const draft = runtimeDraftFromOverride(row)!
    expect(draft.max_retries).toBe(0)
    expect(draft.web_runtime?.data_formatting?.auto_detect).toBe(false)
    expect(draft.http?.default_header_list).toEqual([])
    expect(draft.http).not.toHaveProperty('keep_alive')
    expect(draft.kafka?.mock).toBe(false)
    expect(buildRuntimeSettingsDraft(row).max_retries).toBe(0)
    expect(listedRuntimeOverrideZeroValue('http.keep_alive')).toBeUndefined()
    expect(listedRuntimeOverrideZeroValue('error_handling.continue_on_error')).toBeUndefined()
    // Saving the reloaded draft lists the same paths (the zeros it sends are what they already applied).
    expect(partialRuntimeOverrideFromDraft(draft)?.override_fields).toEqual(row.override_fields)
    expect(overrideFieldValue(row, 'error_handling.max_retries')).toBe(0)
    expect(overrideFieldValue(row, 'http.keep_alive')).toBeUndefined()
  })

  it('leave a v1 row untouched', () => {
    const v1: PartialRuntimeSettingsOverride = { error_handling: { retry_delay_ms: 5 } }
    expect(withListedZeroValues(v1)).toBe(v1)
    expect(runtimeDraftFromOverride(v1)?.max_retries).toBeUndefined()
  })

  it('read a listed env key without a value as the empty string the backend applies', () => {
    const value = effectiveRuntimeValue('env.A', { group: { override_fields: ['env.A'] }, scenario: { env: { A: 'x' } } })
    expect(value).toEqual({ value: '', provenance: 'group_override' })
  })
})

describe('an empty override_fields list', () => {
  it('beside a section is a v1 row everywhere, as the backend reads it', () => {
    const row: PartialRuntimeSettingsOverride = { override_fields: [], http: { version: '2' } }
    expect(isPartialRuntimeDraft(row)).toBe(false)
    expect(resolveRuntimeOverrideFields(row)).toEqual(['http'])
    expect(resolveRuntimeRowsValue('http.version', [row])).toEqual({ index: 0, value: '2' })
    const draft = buildRuntimeSettingsDraft(row)
    expect(draft.http?.version).toBe('2')
    expect(buildRuntimeSettingsPayload(draft)).toMatchObject({ http: { version: '2' } })
    expect(runtimeDraftFromOverride(row)?.http?.version).toBe('2')
  })

  it('alone stays the in-memory "partial, nothing overridden" marker', () => {
    expect(isPartialRuntimeDraft({ override_fields: [] })).toBe(true)
    expect(isPartialRuntimeDraft({ override_fields: [], log_level: '', auto_transactions: '' })).toBe(true)
    expect(resolveRuntimeOverrideFields({ override_fields: [] })).toEqual([])
    expect(partialRuntimeOverrideFromDraft({ log_level: '', auto_transactions: '', override_fields: [] })).toBeUndefined()
  })
})

describe('v1 drafts that pin a whole section with nothing set', () => {
  // A stored v1 row may carry a section with no field set (the API applies any non-nil section whole).
  const rows = [
    { pacing: {} },
    { error_handling: {} },
    { think_time: {} },
    { pacing: {}, http: { version: '2' } },
    { iterations: 3, run_logic: { iterations: 2 }, log_level: 'debug', log: { level: 'warn' } },
  ] as PartialRuntimeSettingsOverride[]
  for (const row of rows) {
    it(`${JSON.stringify(row)} is not empty and serializes as the v1 row it applies`, () => {
      const draft = runtimeDraftFromOverride(row)!
      expect(isRuntimeDraftEmpty(draft)).toBe(false)
      expect(overrideFromRuntimeDraft(draft)).toEqual(legacyRuntimeOverridePayload(draft))
    })
  }
})

describe('every stored row key survives the wire-to-draft converters', () => {
  // One populated value per key; every key of PartialRuntimeSettingsOverride is listed
  // (RUNTIME_OVERRIDE_ROW_KEYS fails to compile when one is missing).
  const values: Record<string, unknown> = {
    results: { csv_exports: [] }, iterations: 3, pacing: { type: 'fixed', delay_ms: 5 }, think_time: { type: 'ignore' },
    browser: { device_profile: 'pixel' }, log_level: 'debug', auto_transactions: 'off', error_handling: { max_retries: 2 },
    log: { level: 'warn' }, run_logic: { workload_model: 'open' }, http: { version: '2' }, websocket: { compression: true },
    web_runtime: { source_ips: ['10.0.0.1'] }, browser_config: { device_profile: 'iphone' }, browser_emulation: { mode: 'chrome' },
    java_vuser: { jdk_home: '/jdk' }, base_url: 'https://example.test', env: { A: '1' }, redaction_rules: [{ pattern: 'x' }],
    soap: { version: '1.2' }, kafka: { topic: 't' }, jms: { destination: 'q' }, eventhubs: { event_hub: 'h' },
    grpc: { authority: 'a' }, database: { max_rows: 1 }, network: { host: 'h' }, appium: { element_timeout_ms: 1 },
    java_http: { codec: 'json' }, transaction_sla: { default_threshold_ms: 500 },
  }

  it('lists a value for every key', () => {
    expect(RUNTIME_OVERRIDE_ROW_KEYS.filter(key => key !== 'override_fields').sort()).toEqual(Object.keys(values).sort())
  })

  for (const key of RUNTIME_OVERRIDE_ROW_KEYS) {
    if (key === 'override_fields') continue
    it(`keeps ${key} through runtimeDraftFromOverride and buildRuntimeSettingsDraft`, () => {
      const row = { [key]: values[key] } as PartialRuntimeSettingsOverride
      const fromModel = legacyRuntimeOverridePayload(runtimeDraftFromOverride(row)!) ?? {}
      const fromDraftUtils = buildRuntimeSettingsPayload(buildRuntimeSettingsDraft(row)) ?? {}
      for (const serialized of [fromModel, fromDraftUtils] as Array<Record<string, unknown>>) {
        // A compact alias may be carried by its canonical section instead.
        const carried = serialized[key] ?? (key === 'iterations' ? (serialized.run_logic as { iterations?: number } | undefined)?.iterations
          : key === 'log_level' ? (serialized.log as { level?: string } | undefined)?.level
            : key === 'auto_transactions' ? (serialized.run_logic as { auto_transactions?: string } | undefined)?.auto_transactions
              : undefined)
        // buildRuntimeSettingsDraft may add a v1 default beside the value (snapshot_on_error: false).
        expect({ [key]: carried }).toMatchObject({ [key]: values[key] })
      }
    })
  }
})

describe('resolveTransactionSlaPolicy matches Go ResolveTransactionSLAPolicy vectors', () => {
  it('matches every Go vector byte-for-byte', async () => {
    // @ts-expect-error Parity tests read Go fixture JSON via Node fs.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const raw = readFileSync(`${cwd}/../pkg/dsl/testdata/transaction_sla_policy_vectors.json`, 'utf8') as string
    const vectors = JSON.parse(raw) as Array<{
      name: string
      script?: TransactionSLAConfig
      root: { config?: TransactionSLAConfig; override_fields?: string[] }
      group: { config?: TransactionSLAConfig; override_fields?: string[] }
      legacy_scenario_blanket_ms?: number
      legacy_group_blanket_ms?: number
      expected: ResolvedTransactionSLAPolicy
    }>
    expect(vectors.length).toBeGreaterThanOrEqual(4)
    for (const vec of vectors) {
      const rootLayer: TransactionSLALayer = { config: vec.root?.config, overrideFields: vec.root?.override_fields }
      const groupLayer: TransactionSLALayer = { config: vec.group?.config, overrideFields: vec.group?.override_fields }
      const got = resolveTransactionSlaPolicy(
        vec.script,
        rootLayer,
        groupLayer,
        vec.legacy_scenario_blanket_ms,
        vec.legacy_group_blanket_ms,
      )
      expect(got, vec.name).toEqual(vec.expected)
    }
  })
})
