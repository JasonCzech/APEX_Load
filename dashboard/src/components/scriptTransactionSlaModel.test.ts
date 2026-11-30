import { describe, expect, it } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import {
  clearScriptTransactionSlaEntry,
  formatTransactionSlaBadge,
  getScriptTransactionSlaEntry,
  parseTransactionSlaRequiredMetPct,
  parseTransactionSlaThresholdSeconds,
  pruneTransactionSlaConfig,
  resolveEffectiveScriptTransactionSla,
  setScriptTransactionSlaDefaults,
  setScriptTransactionSlaEntry,
  summarizeScriptTransactionSlaCoverage,
} from './scriptTransactionSlaModel'

function makeScript(transactionSla?: ScriptDefinition['config']['transaction_sla']): ScriptDefinition {
  return {
    version: '1.0',
    name: 'Shop',
    protocol: 'http',
    config: {
      base_url: 'https://shop.example.test',
      ...(transactionSla ? { transaction_sla: transactionSla } : {}),
    },
    actions: [{ name: 'Home', type: 'GET', target: '/' }],
  }
}

describe('scriptTransactionSlaModel', () => {
  it('reads, updates, and clears entries case-insensitively without mutating input', () => {
    const initial = makeScript({
      default_threshold_ms: 2000,
      transactions: {
        Checkout: { threshold_ms: 800, required_met_pct: 99 },
      },
    })
    const snapshot = structuredClone(initial)

    expect(getScriptTransactionSlaEntry(initial, '  checkout  ')).toEqual({
      key: 'Checkout',
      target: { threshold_ms: 800, required_met_pct: 99 },
    })

    const updated = setScriptTransactionSlaEntry(initial, 'checkout', { threshold_ms: 500 })
    expect(updated.config.transaction_sla?.transactions).toEqual({
      checkout: { threshold_ms: 500 },
    })
    expect(initial).toEqual(snapshot)

    const cleared = clearScriptTransactionSlaEntry(updated, 'CHECKOUT')
    expect(cleared.config.transaction_sla).toEqual({ default_threshold_ms: 2000 })

    const noDefaults = setScriptTransactionSlaDefaults(cleared, { thresholdMs: undefined })
    expect(noDefaults.config.transaction_sla).toBeUndefined()
  })

  it('prunes empty targets and empty section containers', () => {
    expect(pruneTransactionSlaConfig(undefined)).toBeUndefined()
    expect(
      pruneTransactionSlaConfig({
        transactions: { Empty: {}, Disabled: { disabled: true } },
      }),
    ).toEqual({
      transactions: { Disabled: { disabled: true } },
    })
    expect(pruneTransactionSlaConfig({ transactions: { Empty: {} } })).toBeUndefined()
  })

  it('resolves explicit, inherited, excluded, and unset effective script SLAs', () => {
    const script = makeScript({
      default_threshold_ms: 2000,
      default_required_met_pct: 97,
      transactions: {
        Login: { threshold_ms: 500 },
        Search: { required_met_pct: 99 },
        Logout: { disabled: true },
      },
    })

    expect(resolveEffectiveScriptTransactionSla(script, 'login')).toMatchObject({
      status: 'explicit',
      thresholdMs: 500,
      requiredMetPct: 97,
    })
    expect(resolveEffectiveScriptTransactionSla(script, 'Search')).toMatchObject({
      status: 'explicit',
      thresholdMs: 2000,
      requiredMetPct: 99,
    })
    expect(resolveEffectiveScriptTransactionSla(script, 'Browse')).toMatchObject({
      status: 'inherits_default',
      thresholdMs: 2000,
      requiredMetPct: 97,
    })
    expect(resolveEffectiveScriptTransactionSla(script, 'logout')).toMatchObject({
      status: 'excluded',
      requiredMetPct: 97,
    })

    const noDefault = makeScript()
    expect(resolveEffectiveScriptTransactionSla(noDefault, 'Login')).toEqual({
      status: 'none',
      requiredMetPct: 95,
      explicitEntryKey: undefined,
      target: undefined,
    })
  })

  it('formats outline badges and summarizes script SLA coverage', () => {
    expect(formatTransactionSlaBadge({ status: 'explicit', thresholdMs: 500, requiredMetPct: 95 })).toBe('≤ 500 ms')
    expect(formatTransactionSlaBadge({ status: 'explicit', thresholdMs: 1500, requiredMetPct: 95 })).toBe('≤ 1.5 s')
    expect(formatTransactionSlaBadge({ status: 'inherits_default', thresholdMs: 2000, requiredMetPct: 99 })).toBe('≤ 2 s · 99%')
    expect(formatTransactionSlaBadge({ status: 'excluded', thresholdMs: undefined, requiredMetPct: 95 })).toBe('No SLA')
    expect(formatTransactionSlaBadge({ status: 'none', thresholdMs: undefined, requiredMetPct: 95 })).toBe('')

    expect(summarizeScriptTransactionSlaCoverage(makeScript(), ['Login', 'Pay'])).toBe('None')
    expect(
      summarizeScriptTransactionSlaCoverage(makeScript({ default_threshold_ms: 2000 }), ['Login', 'Pay']),
    ).toBe('Default ≤ 2 s')
    expect(
      summarizeScriptTransactionSlaCoverage(
        makeScript({
          default_threshold_ms: 2000,
          transactions: { Login: { threshold_ms: 500 }, Browse: { disabled: true } },
        }),
        ['Login', 'Browse', 'Pay'],
      ),
    ).toBe('2 of 3 transactions')
  })

  it('validates response-time seconds and must-meet percentages', () => {
    expect(parseTransactionSlaThresholdSeconds('')).toEqual({ valid: true, ms: undefined })
    expect(parseTransactionSlaThresholdSeconds('0.5')).toEqual({ valid: true, ms: 500 })
    expect(parseTransactionSlaThresholdSeconds('0').valid).toBe(false)
    expect(parseTransactionSlaThresholdSeconds('-1').valid).toBe(false)
    expect(parseTransactionSlaThresholdSeconds('3601').valid).toBe(false)

    expect(parseTransactionSlaRequiredMetPct('')).toEqual({ valid: true, pct: undefined })
    expect(parseTransactionSlaRequiredMetPct('99.5')).toEqual({ valid: true, pct: 99.5 })
    expect(parseTransactionSlaRequiredMetPct('0').valid).toBe(false)
    expect(parseTransactionSlaRequiredMetPct('101').valid).toBe(false)
  })
})
