import { describe, expect, it } from 'vitest'

import {
  buildEffectiveSlaPoliciesByGroup,
  resolveArchiveProvenanceConfig,
  resolveTransactionSlaAgreement,
} from '../../testExecutionChartModel'
import {
  hasMixedSlaTargets,
  resolveLatencyDistributionItemSlaMs,
  resolveLatencyDistributionScopeSlaMs,
  resolveScopedGroupsForItem,
  type LatencyDistributionSlaInput,
} from './latencyDistributionModel'

describe('latencyDistributionModel SLA resolution', () => {
  it('builds effective per-group policies from resolved SLA, legacy group blanket, and scenario blanket', () => {
    const policies = buildEffectiveSlaPoliciesByGroup(
      [
        {
          name: 'ResolvedGroup',
          transaction_response_time_sla_ms: 1200,
          resolved_transaction_sla: {
            default_threshold_ms: 2500,
            default_required_met_pct: 95,
          },
        },
        {
          name: 'GroupBlanket',
          transaction_response_time_sla_ms: 1500,
        },
        {
          name: 'ScenarioFallback',
        },
      ],
      { transaction_response_time_sla_ms: 900 },
    )

    expect(policies.ResolvedGroup?.default_threshold_ms).toBe(2500)
    expect(policies.GroupBlanket).toMatchObject({
      default_threshold_ms: 1500,
      default_threshold_source: 'group_default',
    })
    expect(policies.ScenarioFallback).toMatchObject({
      default_threshold_ms: 900,
      default_threshold_source: 'scenario_default',
    })
  })

  it('scopes agreement lookup by allowedGroups so multi-group defaults do not conflict across unrelated transactions', () => {
    const policiesByGroup = buildEffectiveSlaPoliciesByGroup([
      { name: 'BrowseGroup', transaction_response_time_sla_ms: 1000 },
      { name: 'CheckoutGroup', transaction_response_time_sla_ms: 3000 },
    ])

    expect(resolveTransactionSlaAgreement('Login', policiesByGroup, undefined, ['BrowseGroup'])).toMatchObject({
      status: 'agreed',
      thresholdMs: 1000,
    })
    expect(resolveTransactionSlaAgreement('Pay', policiesByGroup, undefined, ['CheckoutGroup'])).toMatchObject({
      status: 'agreed',
      thresholdMs: 3000,
    })
    expect(resolveTransactionSlaAgreement('Shared', policiesByGroup)).toEqual({ status: 'conflict' })
  })

  it('uses uniform script/scenario SLA over goalConfig.p95_latency_ms on All transactions and selected subsets', () => {
    const policiesByGroup = buildEffectiveSlaPoliciesByGroup([
      {
        name: 'Orders',
        resolved_transaction_sla: {
          default_required_met_pct: 95,
          transactions: {
            Login: { name: 'Login', threshold_ms: 2000, required_met_pct: 95, threshold_source: 'script' },
            Search: { name: 'Search', threshold_ms: 2000, required_met_pct: 95, threshold_source: 'script' },
          },
        },
      },
    ])
    const base: LatencyDistributionSlaInput = {
      allNames: ['Login', 'Search'],
      groupsOf: () => ['Orders'],
      slaPoliciesByGroup: policiesByGroup,
      slaResults: [
        {
          group: 'Orders',
          transaction: 'Login',
          threshold_ms: 2000,
          total_count: 10,
          eligible_success_count: 10,
          excluded_error_count: 0,
          missed_count: 0,
          missed_pct: 0,
          met_pct: 100,
          required_met_pct: 95,
          status: 'pass',
        },
        {
          group: 'Orders',
          transaction: 'Search',
          threshold_ms: 2000,
          total_count: 10,
          eligible_success_count: 10,
          excluded_error_count: 0,
          missed_count: 0,
          missed_pct: 0,
          met_pct: 100,
          required_met_pct: 95,
          status: 'pass',
        },
      ],
      slaRows: {
        Login: { name: 'Login', volume: 10, p95_ms: 500, sla_ms: 800, has_sla: true, response_time_sla_ms: 2000, error_pct: 0, result: 'Pass', result_kind: 'pass' },
        Search: { name: 'Search', volume: 10, p95_ms: 600, sla_ms: 800, has_sla: true, response_time_sla_ms: 2000, error_pct: 0, result: 'Pass', result_kind: 'pass' },
      },
      goalConfig: { p95_latency_ms: 800 },
      population: 'transaction',
    }

    expect(resolveLatencyDistributionScopeSlaMs(base)).toBe(2000)
    expect(resolveLatencyDistributionScopeSlaMs({ ...base, selectedNames: ['Login'] })).toBe(2000)
    expect(resolveLatencyDistributionScopeSlaMs({ ...base, selectedNames: ['Login', 'Search'] })).toBe(2000)
  })

  it('handles mixed-SLA scopes (e.g. script 3000 ms on one tx + 800 ms global p95 on others) without returning a misleading global limit', () => {
    const policiesByGroup = buildEffectiveSlaPoliciesByGroup([
      { name: '2611+IDWOL', resolved_transaction_sla: null },
      { name: '2611+ICD+T3', resolved_transaction_sla: null },
      {
        name: '2611+IAP-IDP',
        resolved_transaction_sla: {
          default_required_met_pct: 95,
          transactions: {
            InquireAccountProfile: {
              name: 'InquireAccountProfile',
              threshold_ms: 3000,
              required_met_pct: 95,
              threshold_source: 'script',
            },
          },
        },
      },
    ])
    const groupsByItem: Record<string, string[]> = {
      InquireDispatchWorkOrderList: ['2611+IDWOL'],
      InquireCollectionData: ['2611+ICD+T3'],
      InquireAccountProfile: ['2611+IAP-IDP'],
    }
    const input: LatencyDistributionSlaInput = {
      allNames: ['InquireDispatchWorkOrderList', 'InquireCollectionData', 'InquireAccountProfile'],
      groupsOf: name => groupsByItem[name] ?? [],
      slaPoliciesByGroup: policiesByGroup,
      slaResults: [
        {
          group: '2611+IAP-IDP',
          transaction: 'InquireAccountProfile',
          threshold_ms: 3000,
          threshold_source: 'script',
          total_count: 10,
          eligible_success_count: 0,
          excluded_error_count: 10,
          missed_count: 0,
          missed_pct: 0,
          met_pct: 0,
          required_met_pct: 95,
          status: 'not_evaluated',
        },
      ],
      slaRows: {
        InquireDispatchWorkOrderList: { name: 'InquireDispatchWorkOrderList', volume: 20, p95_ms: 350, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
        InquireCollectionData: { name: 'InquireCollectionData', volume: 20, p95_ms: 400, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
        InquireAccountProfile: { name: 'InquireAccountProfile', volume: 10, p95_ms: 1200, sla_ms: 800, has_sla: true, response_time_sla_ms: 3000, error_pct: 100, result: 'Fail', result_kind: 'fail' },
      },
      goalConfig: { p95_latency_ms: 800 },
      population: 'transaction',
    }

    expect(resolveLatencyDistributionItemSlaMs('InquireAccountProfile', input)).toBe(3000)
    expect(resolveLatencyDistributionItemSlaMs('InquireCollectionData', input)).toBe(800)
    expect(resolveLatencyDistributionScopeSlaMs(input)).toBeUndefined()
    expect(resolveLatencyDistributionScopeSlaMs({ ...input, selectedNames: ['InquireAccountProfile'] })).toBe(3000)
    expect(resolveLatencyDistributionScopeSlaMs({ ...input, selectedNames: ['InquireDispatchWorkOrderList', 'InquireCollectionData'] })).toBe(800)
    expect(resolveLatencyDistributionScopeSlaMs({ ...input, selectedNames: ['InquireCollectionData', 'InquireAccountProfile'] })).toBeUndefined()
    // Action population does not inherit transaction response-time SLAs.
    expect(resolveLatencyDistributionScopeSlaMs({ ...input, population: 'action', selectedNames: ['InquireAccountProfile'] })).toBe(800)
  })

  it('prefers observed slaRows when allNames is omitted and honors explicit disabled opt-out over legacy scenario blanket', () => {
    const policiesByGroup = buildEffectiveSlaPoliciesByGroup([
      {
        name: 'Main',
        resolved_transaction_sla: {
          default_required_met_pct: 95,
          transactions: {
            OptOut: { name: 'OptOut', disabled: true, required_met_pct: 95 },
          },
        },
      },
    ])
    const input: LatencyDistributionSlaInput = {
      slaPoliciesByGroup: policiesByGroup,
      slaRows: {
        Checkout: { name: 'Checkout', volume: 15, p95_ms: 700, sla_ms: 800, has_sla: true, response_time_sla_ms: 1800, error_pct: 0, result: 'Pass', result_kind: 'pass' },
        Unseen: { name: 'Unseen', volume: 0, p95_ms: 0, sla_ms: 800, has_sla: true, response_time_sla_ms: 4000, error_pct: 0, result: 'Not observed', result_kind: 'not_observed' },
      },
      goalConfig: { transaction_response_time_sla_ms: 900 },
      population: 'transaction',
    }

    expect(resolveLatencyDistributionScopeSlaMs(input)).toBe(1800)
    expect(resolveLatencyDistributionItemSlaMs('OptOut', {
      slaPoliciesByGroup: policiesByGroup,
      goalConfig: { transaction_response_time_sla_ms: 900 },
      population: 'transaction',
    })).toBeUndefined()
    // Empty-scope fallback must also respect disabled-only group policies and not invent scenario blanket.
    expect(resolveLatencyDistributionScopeSlaMs({
      slaPoliciesByGroup: policiesByGroup,
      goalConfig: { transaction_response_time_sla_ms: 900 },
      population: 'transaction',
    })).toBeUndefined()
  })

  it('handles resolved_transaction_sla: null, atomic initial_provenance fallback, auto-request origin, scoped hasMatchingGroupPolicy, and hasMixedSlaTargets', () => {
    const nullPolicies = buildEffectiveSlaPoliciesByGroup(
      [
        { name: 'GroupWithNull', resolved_transaction_sla: null, transaction_response_time_sla_ms: 1750 },
        { name: 'ScenarioBlanketWithNull', resolved_transaction_sla: null },
      ],
      { transaction_response_time_sla_ms: 1100 },
    )
    expect(nullPolicies.GroupWithNull?.default_threshold_ms).toBe(1750)
    expect(nullPolicies.ScenarioBlanketWithNull?.default_threshold_ms).toBe(1100)

    const initialOnly = resolveArchiveProvenanceConfig({
      initial_provenance: {
        goal_config: { p95_latency_ms: 1400 },
        groups: [{ name: 'G1', script_id: 's1', script_name: 's1', protocol: 'http', vusers: 1, transaction_response_time_sla_ms: 2100 }],
      },
    } as never)
    expect(initialOnly.goalConfig?.p95_latency_ms).toBe(1400)
    expect(initialOnly.groups?.[0].transaction_response_time_sla_ms).toBe(2100)

    // Auto-request items in "All recorded rows" (population: 'transaction') skip RT SLAs and keep goalConfig.p95_latency_ms.
    const autoPolicies = buildEffectiveSlaPoliciesByGroup([{ name: 'G1', transaction_response_time_sla_ms: 2500 }])
    const mixedOriginInput: LatencyDistributionSlaInput = {
      allNames: ['Checkout', 'GET /auto'],
      groupsOf: () => ['G1'],
      isAutoRequest: name => name === 'GET /auto',
      slaPoliciesByGroup: autoPolicies,
      goalConfig: { p95_latency_ms: 800 },
      population: 'transaction',
    }
    expect(resolveLatencyDistributionItemSlaMs('Checkout', mixedOriginInput)).toBe(2500)
    expect(resolveLatencyDistributionItemSlaMs('GET /auto', mixedOriginInput)).toBe(800)
    expect(resolveLatencyDistributionScopeSlaMs(mixedOriginInput)).toBeUndefined()

    // A policy on GroupA must not block GroupB (policy: null) from reading goalConfig.transaction_response_time_sla_ms.
    expect(resolveLatencyDistributionItemSlaMs('TxB', {
      groupsOf: () => ['GroupB'],
      slaPoliciesByGroup: { GroupA: { default_threshold_ms: 1500, default_required_met_pct: 95 }, GroupB: null },
      goalConfig: { transaction_response_time_sla_ms: 950 },
      population: 'transaction',
    })).toBe(950)

    expect(hasMixedSlaTargets([800, 800])).toBe(false)
    expect(hasMixedSlaTargets([undefined, undefined])).toBe(false)
    expect(hasMixedSlaTargets([800, 3000])).toBe(true)
    expect(hasMixedSlaTargets([800, undefined])).toBe(true)

    // Unknown itemGroups + activeGroups must NOT require all scenario groups to define that item.
    expect(resolveScopedGroupsForItem([], ['Orders', 'Accounts'])).toEqual({
      groups: ['Orders', 'Accounts'],
      requireAllGroupsCovered: false,
    })
    expect(resolveScopedGroupsForItem(['GroupA'], ['GroupB'])).toEqual({
      groups: ['GroupA'],
      requireAllGroupsCovered: true,
    })
    const perTxPolicies = {
      Orders: {
        default_required_met_pct: 95,
        transactions: { Checkout: { name: 'Checkout', threshold_ms: 2000, required_met_pct: 95, threshold_source: 'script' } },
      },
      Accounts: {
        default_required_met_pct: 95,
        transactions: { Login: { name: 'Login', threshold_ms: 2000, required_met_pct: 95, threshold_source: 'script' } },
      },
    }
    expect(resolveLatencyDistributionScopeSlaMs({
      allNames: ['Checkout', 'Login'],
      activeGroups: ['Orders', 'Accounts'],
      slaPoliciesByGroup: perTxPolicies,
      goalConfig: { p95_latency_ms: 800 },
    })).toBe(2000)
  })
})
