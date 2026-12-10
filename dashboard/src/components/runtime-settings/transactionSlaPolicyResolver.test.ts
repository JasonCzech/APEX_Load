import { describe, expect, it } from 'vitest'

import { overlayRuntimeOverrideSection, partialRuntimeOverrideFromDraft } from '../runtimeSettingsModel'
import {
  buildEffectiveTransactionSlaRows,
  lookupResolvedTransactionSla,
  resolveTransactionSlaPolicy,
  transactionSlaLayerFromOverride,
} from './transactionSlaPolicyResolver'

describe('transactionSlaPolicyResolver', () => {
  it('mirrors Go ResolveTransactionSLAPolicy precedence, field merge, cleared leaves, and disabled re-enablement', () => {
    const scriptCfg = {
      default_threshold_ms: 2500,
      default_required_met_pct: 90,
      transactions: {
        Login: { threshold_ms: 500 },
        Checkout: { threshold_ms: 1200, required_met_pct: 99 },
        Profile: { disabled: true },
        PassOnly: { required_met_pct: 97 },
      },
    }
    const rootLayer = {
      config: {
        default_threshold_ms: 1800,
        transactions: {
          Checkout: { threshold_ms: 1000 },
          Profile: { threshold_ms: 800 }, // re-enables disabled Profile
          Ignored: { threshold_ms: 400 }, // not listed in overrideFields -> ignored
        },
      },
      overrideFields: [
        'transaction_sla.default_threshold_ms',
        'transaction_sla.transactions.Checkout',
        'transaction_sla.transactions.Profile',
        'transaction_sla.transactions.Login', // listed without entry -> cleared
      ],
    }
    const groupLayer = {
      config: {
        default_required_met_pct: 98,
        transactions: {
          login: { required_met_pct: 99.5 }, // pct-only keeps script 500ms and script casing "Login"
          OptOut: { disabled: true },
          PassPct: { threshold_ms: 300 },
        },
      },
      overrideFields: [
        'transaction_sla.default_required_met_pct',
        'transaction_sla.transactions.login',
        'transaction_sla.transactions.OptOut',
        'transaction_sla.transactions.PassPct',
      ],
    }

    const policy = resolveTransactionSlaPolicy(scriptCfg, rootLayer, groupLayer, 2200, 1500)
    expect(policy.default_threshold_ms).toBe(1500)
    expect(policy.default_threshold_source).toBe('group_default')
    expect(policy.default_required_met_pct).toBe(98)
    expect(policy.default_required_met_pct_source).toBe('group_default')

    const login = lookupResolvedTransactionSla(policy, 'LOGIN')
    expect(login).toEqual({
      thresholdMs: 500,
      requiredMetPct: 99.5,
      thresholdSource: 'script',
      requiredMetPctSource: 'group_override',
    })
    expect(Object.keys(policy.transactions ?? {})).toContain('Login')

    expect(lookupResolvedTransactionSla(policy, 'Checkout')).toEqual({
      thresholdMs: 1000,
      requiredMetPct: 99,
      thresholdSource: 'scenario_override',
      requiredMetPctSource: 'script',
    })

    expect(lookupResolvedTransactionSla(policy, 'Profile')).toEqual({
      thresholdMs: 800,
      requiredMetPct: 98,
      thresholdSource: 'scenario_override',
      requiredMetPctSource: 'group_default',
    })

    expect(lookupResolvedTransactionSla(policy, 'OptOut')).toEqual({
      disabled: true,
      disabledSource: 'group_override',
    })

    expect(lookupResolvedTransactionSla(policy, 'PassOnly')).toEqual({
      thresholdMs: 1500,
      requiredMetPct: 97,
      thresholdSource: 'group_default',
      requiredMetPctSource: 'script',
    })

    expect(lookupResolvedTransactionSla(policy, 'Ignored')).toEqual({
      thresholdMs: 1500,
      requiredMetPct: 98,
      thresholdSource: 'group_default',
      requiredMetPctSource: 'group_default',
    })
  })

  it('matches Go whole-section, whole-map, and cleared default leaf semantics', () => {
    const scriptCfg = {
      default_threshold_ms: 2000,
      default_required_met_pct: 98,
      transactions: {
        Login: { threshold_ms: 400 },
        Checkout: { threshold_ms: 900 },
      },
    }

    // v1 whole-section root replaces script section
    const v1Root = resolveTransactionSlaPolicy(
      scriptCfg,
      { config: { transactions: { Search: { threshold_ms: 300 } } } },
      {},
    )
    expect(v1Root.default_threshold_ms).toBeUndefined()
    expect(v1Root.default_required_met_pct).toBe(95)
    expect(v1Root.default_required_met_pct_source).toBe('builtin')
    expect(v1Root.transactions?.Login).toBeUndefined()
    expect(v1Root.transactions?.Search.threshold_ms).toBe(300)

    // partial transaction_sla.transactions replaces map only, keeping script default target
    const mapOnly = resolveTransactionSlaPolicy(
      scriptCfg,
      {},
      {
        overrideFields: ['transaction_sla.transactions'],
        config: { transactions: { Login: { threshold_ms: 250 } } },
      },
    )
    expect(mapOnly.default_threshold_ms).toBe(2000)
    expect(mapOnly.transactions?.Checkout).toBeUndefined()
    expect(mapOnly.transactions?.Login.threshold_ms).toBe(250)

    // cleared default leaves revert to none / builtin 95
    const clearedDefaults = resolveTransactionSlaPolicy(
      scriptCfg,
      {},
      { overrideFields: ['transaction_sla.default_threshold_ms', 'transaction_sla.default_required_met_pct'] },
    )
    expect(clearedDefaults.default_threshold_ms).toBeUndefined()
    expect(clearedDefaults.default_required_met_pct).toBe(95)
    expect(clearedDefaults.default_required_met_pct_source).toBe('builtin')
  })

  it('extracts partial and dotted/sub-transaction keys cleanly via prepareRuntimeOverrideReader', () => {
    const layer = transactionSlaLayerFromOverride({
      override_fields: ['transaction_sla.transactions.Checkout.Flow', 'transaction_sla.transactions.Checkout||Pay'],
      transaction_sla: {
        default_threshold_ms: 9999, // ignored because not listed in override_fields
        transactions: {
          'Checkout.Flow': { threshold_ms: 450 },
          'Checkout||Pay': { disabled: true },
        },
      },
    })
    expect(layer.config?.default_threshold_ms).toBeUndefined()
    expect(layer.config?.transactions?.['Checkout.Flow']?.threshold_ms).toBe(450)
    expect(layer.config?.transactions?.['Checkout||Pay']?.disabled).toBe(true)
  })

  it('builds effective table rows marking non-emitting overrides as not in script', () => {
    const { rows } = buildEffectiveTransactionSlaRows({
      emittingNames: ['Login', 'Browse'],
      scriptConfig: {
        transaction_sla: {
          default_threshold_ms: 2000,
          transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
        },
      },
      groupRow: {
        override_fields: ['transaction_sla.transactions.DynamicStep'],
        transaction_sla: {
          transactions: { DynamicStep: { threshold_ms: 350 } },
        },
      },
    })
    expect(rows.map(r => r.name)).toEqual(['Login', 'Browse', 'DynamicStep'])
    expect(rows[0].effectiveThresholdMs).toBe(500)
    expect(rows[0].effectiveSource).toBe('script')
    expect(rows[1].effectiveThresholdMs).toBe(2000)
    expect(rows[1].effectiveSource).toBe('script_default')
    expect(rows[2].emitsInScript).toBe(false)
    expect(rows[2].effectiveThresholdMs).toBe(350)
    expect(rows[2].effectiveSource).toBe('group_override')
  })

  it('matches override_fields and map keys case-insensitively across resolver, projection, and overlayRuntimeOverrideSection', () => {
    const crossCaseRow = {
      override_fields: ['transaction_sla.transactions.login', 'transaction_sla.transactions.Browse'],
      transaction_sla: {
        transactions: {
          Login: { threshold_ms: 400 },
          // Browse omitted -> cleared path (should inherit script Browse)
        },
      },
    }
    const extracted = transactionSlaLayerFromOverride(crossCaseRow)
    expect(extracted.config?.transactions?.login?.threshold_ms).toBe(400)

    const roundTripped = partialRuntimeOverrideFromDraft(crossCaseRow as never)
    expect(roundTripped?.transaction_sla?.transactions?.Login?.threshold_ms).toBe(400)

    const overlaid = overlayRuntimeOverrideSection(
      {
        default_threshold_ms: 2000,
        transactions: {
          Login: { threshold_ms: 500, required_met_pct: 99 },
          Browse: { threshold_ms: 800, required_met_pct: 96 },
        },
      },
      crossCaseRow,
      'transaction_sla',
    )
    expect(overlaid?.transactions?.Login).toEqual({ threshold_ms: 400, required_met_pct: 99 })
    expect(overlaid?.transactions?.Browse).toEqual({ threshold_ms: 800, required_met_pct: 96 })

    const { rows } = buildEffectiveTransactionSlaRows({
      emittingNames: undefined,
      extraNames: ['CustomDyn'],
      scriptConfig: {
        transaction_sla: {
          transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
        },
      },
      groupRow: crossCaseRow,
    })
    const loginRow = rows.find(r => r.name === 'Login')!
    expect(loginRow.focusOverridden).toBe(true)
    expect(loginRow.emitsInScript).toBeUndefined()
    expect(loginRow.effectiveThresholdMs).toBe(400)
    expect(loginRow.effectiveRequiredMetPct).toBe(99)
    expect(rows.find(r => r.name === 'CustomDyn')?.emitsInScript).toBeUndefined()
  })
})
