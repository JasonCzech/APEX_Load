import { describe, expect, it } from 'vitest'

import type { RunArchiveTailAttribution } from '../../../types/timeAnatomy'
import { snapshotTimeAnatomy, timeAnatomyBlock } from './timeAnatomy'
import { anatomy, context, request, transaction } from './timeErrorsTestFixtures'

const band = (avg: number) => ({ count: 20, joined: 20, failed: 0, avg_duration_ms: avg, phases: { dns_ms: 0, connect_ms: 0, tls_ms: 0, server_ms: avg, download_ms: 0, unsplit_ms: 0 }, non_request_ms: 0, overlap_ms: 0 })
const tail: RunArchiveTailAttribution = {
  status: 'ok', threshold_p50_ms: 300, threshold_p95_ms: 800, band_estimate: 'exact', instances: 200, sampled_instances: 0,
  tail: band(900), median: band(300),
  delta: { total_ms: 600, components: [
    { component: 'server', delta_ms: 500, share_pct: 83.3 },
    { component: 'download', delta_ms: 60, share_pct: 10 },
    { component: 'connect', delta_ms: 30, share_pct: 5 },
    { component: 'dns', delta_ms: 10, share_pct: 1.7 },
  ] },
  requests: [{ key: 'Checkout_GET', action_name: 'Checkout_GET', delta_ms: 520, dominant_phase: 'server', dominant_ms: 500 }],
  headline: 'Slow checkouts spend +500 ms more in server time',
}

const checkout = transaction('Checkout', 400, {
  sla_status: 'failed',
  tail,
  requests: [
    request('Checkout_GET', 5, { connect: 10, tls: 10, server: 340, download: 20 }),
    request('Checkout_POST', 120, { server: 50 }, { failed: 3 }),
  ],
})
const report = { time_anatomy: anatomy([transaction('Login', 200), checkout]) }

describe('time anatomy block', () => {
  it('captures the selected transaction: duration facts, the tail table and the request breakdown in the card\'s words', async () => {
    const snapshot = await snapshotTimeAnatomy(context(report, { reportLens: 'executive' }), { selected: 'Checkout' })
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([
      ['Transaction', 'Checkout'],
      ['Duration P50', '400 ms'],
      ['Duration P95', '800 ms'],
      ['Instances', '200'],
      ['SLA', 'Failed'],
      ['Tail', 'Slow checkouts spend +500 ms more in server time'],
    ])
    const [breakdown, tailTable, contributors] = snapshot.tables ?? []
    expect(breakdown.caption).toBe('Requests inside Checkout')
    expect(breakdown.columns.map(column => column.label)).toEqual(['Request', 'Start (median offset)', 'Connect', 'TLS', 'Server wait', 'Download', 'P50 duration', 'Status'])
    expect(breakdown.rows).toEqual([
      ['Checkout_GET', '5 ms', '10 ms', '10 ms', '340 ms', '20 ms', '380 ms', 'Passed'],
      ['Checkout_POST', '120 ms', '0 ms', '0 ms', '50 ms', '0 ms', '50 ms', '3 failed'],
    ])
    // The executive lens lists the three largest components, as the card does.
    expect(tailTable.columns.map(column => column.label)).toEqual(['Component', 'Tail − median', 'Share of difference'])
    expect(tailTable.rows).toEqual([['server', '+500 ms', '83%'], ['download', '+60 ms', '10%'], ['connect', '+30 ms', '5%']])
    expect(contributors.rows).toEqual([['Checkout_GET', '+520 ms', 'server']])
    expect(snapshot.scope).toBe('Whole run · Checkout · 2 request rows at P50')
    expect(snapshot.notes?.some(note => note.startsWith('Average Checkout:'))).toBe(true)
    expect(snapshot.figures).toEqual([])
  })

  it('reads the page\'s selection when the view names none, and says when it is not a business transaction', async () => {
    const fromPage = await snapshotTimeAnatomy(context(report, { selectedTransaction: 'Checkout' }), {})
    expect(fromPage.facts?.[0].value).toBe('Checkout')
    // The engineer lens defaults to P95.
    expect(fromPage.tables?.[0].columns[(fromPage.tables?.[0].columns.length ?? 0) - 2]?.label).toBe('P95 duration')
    const missing = await snapshotTimeAnatomy(context(report), { selected: 'GET /health' })
    expect(missing.facts?.[0].value).toBe('Login')
    expect(missing.notes?.[0]).toBe('Showing Login; time anatomy covers business transactions')
  })

  it('caps the request breakdown at 50 rows and states the cap in scope', async () => {
    const many = transaction('Search', 300, { requests: Array.from({ length: 60 }, (_, index) => request(`req-${index}`, index, { server: 5 })) })
    const snapshot = await snapshotTimeAnatomy(context({ time_anatomy: anatomy([many]) }, { reportLens: 'executive' }), {})
    expect(snapshot.tables?.[0].rows).toHaveLength(50)
    expect(snapshot.scope).toBe('Whole run · Search · first 50 of 60 request rows at P50')
  })

  it('is unavailable without a time anatomy, and holds one transaction in a definition', () => {
    expect(timeAnatomyBlock.available(context({}))).toBe(false)
    expect(timeAnatomyBlock.available(context(null))).toBe(false)
    expect(timeAnatomyBlock.available(context(report))).toBe(true)
    expect(timeAnatomyBlock.toDefinitionView({ selected: 'Checkout' })).toEqual({ transactions: ['Checkout'] })
    expect(timeAnatomyBlock.fromDefinitionView({ transactions: ['Checkout'] })).toEqual({ selected: 'Checkout' })
  })
})
