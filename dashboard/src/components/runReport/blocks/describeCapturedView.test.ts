import { describe, expect, it } from 'vitest'

import { describeCapturedView, type CapturedViewFilterContext } from './describeCapturedView'

describe('describeCapturedView', () => {
  it.each([
    {
      name: 'zoomed timeline with selected lanes and transactions (omits VUser groups)',
      block: 'card.timeline',
      view: { graphs: ['vusers', 'p95'], tx: ['Checkout', 'Login'], from: 5_000, to: 65_000 },
      ctx: { populationLabel: 'Transactions', groups: ['Buyers'] } satisfies CapturedViewFilterContext,
      expectedZoomed: true,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', '0:00:05–0:01:05 elapsed'],
        ['Visible lanes', 'VUsers, P95 response time'],
        ['Selected items', 'Checkout, Login'],
      ],
    },
    {
      name: 'timeline with explicit empty graphs array (graphs=none) reports None instead of defaults',
      block: 'card.timeline',
      view: { graphs: [] },
      ctx: undefined,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
        ['Visible lanes', 'None'],
      ],
    },
    {
      name: 'zero-width window (from === to) is treated as Whole run and not zoomed',
      block: 'card.timeline',
      view: { graphs: ['vusers'], from: 5_000, to: 5_000 },
      ctx: undefined,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
        ['Visible lanes', 'VUsers'],
      ],
    },
    {
      name: 'steady-state phases timeline omits selected items and VUser groups',
      block: 'card.phases_timeline',
      view: { steady: true },
      ctx: { populationLabel: 'Requests / actions', selectedItems: ['Login'], groups: ['Buyers'] } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Requests / actions'],
        ['Time window', 'Steady state'],
      ],
    },
    {
      name: 'infrastructure timeline omits transaction population, selected items and groups',
      block: 'card.infrastructure_timeline',
      view: { graphs: ['cpu', 'memory'] },
      ctx: { populationLabel: 'Transactions', selectedItems: ['Checkout'], groups: ['Buyers'], vusersMin: 10 } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
        ['Visible lanes', 'CPU Usage, Memory'],
        ['Load filter', '≥ 10 VUsers'],
      ],
    },
    {
      name: 'group breakdown in load stage mode keeps slice filters but omits selected items',
      block: 'card.group_breakdown',
      view: { stage: true },
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout'],
        windowFromMs: 10_000,
        windowToMs: 40_000,
        vusersMin: 20,
        vusersMax: 100,
        groups: ['Buyers'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', '0:00:10–0:00:40 elapsed (page filter)'],
        ['Breakdown mode', 'By load stage'],
        ['Load filter', '20–100 VUsers'],
        ['VUser groups', 'Buyers'],
      ],
    },
    {
      name: 'SLA scoreboard sort and status filter',
      block: 'card.sla_scoreboard',
      view: { sort: { key: 'p95', dir: 'desc' }, result: 'fail' },
      ctx: { populationLabel: 'Transactions', selectedItems: ['SubmitOrder'] } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Selected items', 'SubmitOrder'],
        ['Sort order', 'P95 (descending)'],
        ['SLA filter', 'Failed SLAs only'],
      ],
    },
    {
      name: 'latency distribution heatmap mode',
      block: 'card.latency_distribution',
      view: { mode: 'heatmap', from: 0, to: 120_000, tx: ['Search'] },
      ctx: undefined,
      expectedZoomed: true,
      expectedPairs: [
        ['Time window', '0:00:00–0:02:00 elapsed'],
        ['Chart mode', 'Time-bucketed heatmap'],
        ['Selected items', 'Search'],
      ],
    },
    {
      name: 'trace exemplars from archived view with reason and chronological sort',
      block: 'card.exemplars',
      view: { source: 'archived', name: 'Checkout', reason: 'slowest_success', sort: 'time' },
      ctx: { populationLabel: 'Transactions' } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Event source', 'Trace exemplars (archived events view falls back to exemplars)'],
        ['Filtered item', 'Checkout'],
        ['Sample reason', 'Slowest successful'],
        ['Sort order', 'Chronological'],
      ],
    },
    {
      name: 'scalability table honours slice filters while omitting selected items',
      block: 'card.scalability',
      view: { mode: 'table' },
      ctx: {
        populationLabel: 'Transactions',
        windowFromMs: 1_000,
        windowToMs: 5_000,
        vusersMin: 10,
        groups: ['Buyers'],
        selectedItems: ['Checkout'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', '0:00:01–0:00:05 elapsed (page filter)'],
        ['Display mode', 'Table'],
        ['Load filter', '≥ 10 VUsers'],
        ['VUser groups', 'Buyers'],
      ],
    },
    {
      name: 'unfiltered whole-run setup card ignores all page filters',
      block: 'card.setup',
      view: undefined,
      ctx: {
        populationLabel: 'Transactions',
        windowFromMs: 1_000,
        windowToMs: 5_000,
        vusersMin: 10,
        groups: ['Buyers'],
        selectedItems: ['Checkout'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
      ],
    },
    {
      name: 'stacked time anatomy maps Focused item raw key to display name alongside Selected items',
      block: 'card.anatomy_stack',
      view: { selected: 'tx_checkout' },
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout', 'Login'],
        selectedItemKeys: ['tx_checkout', 'tx_login'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Focused item', 'Checkout'],
        ['Selected items', 'Checkout, Login'],
      ],
    },
    {
      name: 'trace exemplars maps included raw key to display name',
      block: 'card.exemplars',
      view: { name: 'tx_checkout', reason: 'error' },
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout', 'Login'],
        selectedItemKeys: ['tx_checkout', 'tx_login'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Event source', 'Trace exemplars'],
        ['Filtered item', 'Checkout'],
        ['Sample reason', 'Errors'],
        ['Sort order', 'Slowest first'],
      ],
    },
    {
      name: 'trace exemplars ignores excluded event filter outside selectedItemKeys and falls back to Selected items',
      block: 'card.exemplars',
      view: { name: 'tx_excluded', reason: 'error' },
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout'],
        selectedItemKeys: ['tx_checkout'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Event source', 'Trace exemplars'],
        ['Selected items', 'Checkout'],
        ['Sample reason', 'Errors'],
        ['Sort order', 'Slowest first'],
      ],
    },
    {
      name: 'exemplar scatter faithfully reports view.name mapped to display name',
      block: 'card.exemplar_scatter',
      view: { from: 2_000, to: 10_000, name: 'tx_checkout' },
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout', 'Login'],
        selectedItemKeys: ['tx_checkout', 'tx_login'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: true,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', '0:00:02–0:00:10 elapsed'],
        ['Filtered item', 'Checkout'],
      ],
    },
    {
      name: 'exemplar scatter maps view.names raw keys to display names',
      block: 'card.exemplar_scatter',
      view: { names: ['tx_checkout', 'tx_login'] },
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout', 'Login'],
        selectedItemKeys: ['tx_checkout', 'tx_login'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Selected items', 'Checkout, Login'],
      ],
    },
    {
      name: 'exemplar scatter reports All items when view has neither name nor names even if selectedItems is set',
      block: 'card.exemplar_scatter',
      view: {},
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout'],
        selectedItemKeys: ['tx_checkout'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Item scope', 'All items'],
      ],
    },
    {
      name: 'error patterns omits Population while still reporting Selected items',
      block: 'card.error_patterns',
      view: undefined,
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout'],
        vusersMin: 5,
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
        ['Selected items', 'Checkout'],
        ['Load filter', '≥ 5 VUsers'],
      ],
    },
    {
      name: 'network phases omits both Population and Selected items',
      block: 'card.network_phases',
      view: undefined,
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout'],
        groups: ['Buyers'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
        ['VUser groups', 'Buyers'],
      ],
    },
    {
      name: 'connection card omits Population while keeping Selected items from scoped time anatomy',
      block: 'card.connection',
      view: undefined,
      ctx: {
        populationLabel: 'Transactions',
        selectedItems: ['Checkout'],
      } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Time window', 'Whole run'],
        ['Selected items', 'Checkout'],
      ],
    },
    {
      name: 'KPI scorecard in group mode states Breakdown: By group',
      block: 'card.kpi_scorecard',
      view: { mode: 'group' },
      ctx: { populationLabel: 'Transactions' } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Transactions'],
        ['Time window', 'Whole run'],
        ['Breakdown', 'By group'],
      ],
    },
    {
      name: 'KPI scorecard in transaction mode reports Breakdown: By transaction',
      block: 'card.kpi_scorecard',
      view: { mode: 'transaction' },
      ctx: { populationLabel: 'Requests / actions' } satisfies CapturedViewFilterContext,
      expectedZoomed: false,
      expectedPairs: [
        ['Population', 'Requests / actions'],
        ['Time window', 'Whole run'],
        ['Breakdown', 'By transaction'],
      ],
    },
  ])('$name', ({ block, view, ctx, expectedZoomed, expectedPairs }) => {
    const summary = describeCapturedView(block, view, ctx)
    expect(summary.hasZoomedWindow).toBe(expectedZoomed)
    expect(summary.items.map(item => [item.label, item.value])).toEqual(expectedPairs)
    expect(summary.summaryText).toContain(expectedPairs[0][1])
  })
})
