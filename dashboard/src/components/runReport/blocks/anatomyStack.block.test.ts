import { describe, expect, it } from 'vitest'

import type { RunArchiveTailAttribution } from '../../../types/timeAnatomy'
import { anatomyStackBlock, snapshotAnatomyStack } from './anatomyStack'
import { anatomy, context, transaction } from './timeErrorsTestFixtures'

const band = (avg: number) => ({ count: 20, joined: 20, failed: 0, avg_duration_ms: avg, phases: { dns_ms: 0, connect_ms: 0, tls_ms: 0, server_ms: avg, download_ms: 0, unsplit_ms: 0 }, non_request_ms: 0, overlap_ms: 0 })
const tail: RunArchiveTailAttribution = {
  status: 'ok', threshold_p50_ms: 300, threshold_p95_ms: 800, band_estimate: 'exact', instances: 200, sampled_instances: 0,
  tail: band(900), median: band(300), delta: { total_ms: 600, components: [] },
}

const report = {
  time_anatomy: anatomy(
    [transaction('Login', 200), transaction('Checkout', 400, { sla_status: 'failed', tail })],
    { truncation: { truncated: true, transactions_tracked: 2, transactions_not_emitted: 3 } },
  ),
}

describe('anatomy stack block', () => {
  it('captures the card\'s table: one row per transaction, longest first, phases in the card\'s labels', async () => {
    const snapshot = await snapshotAnatomyStack(context(report), { selected: 'Login' })
    const [average, banded] = snapshot.tables ?? []
    expect(average.columns.map(column => column.label)).toEqual(['Transaction', 'Total', 'Connect', 'TLS', 'Server', 'Download', 'Outside requests', 'In parallel'])
    expect(average.rows).toEqual([
      ['Checkout · SLA failed', '400 ms', '10 ms', '10 ms', '340 ms', '20 ms', '20 ms', '—'],
      ['Login (selected)', '200 ms', '10 ms', '10 ms', '140 ms', '20 ms', '20 ms', '—'],
    ])
    // The card's "Tail vs median" mode is a second table.
    expect(banded.columns.map(column => column.label)).toEqual(['Transaction', 'Band', 'Total', 'Server', 'In parallel'])
    expect(banded.rows.map(row => row.slice(0, 3))).toEqual([['Checkout · SLA failed', 'Median', '300 ms'], ['Checkout · SLA failed', 'Tail', '900 ms']])
    expect(snapshot.scope).toBe('Whole run · 2 transactions · selected: Login')
    expect(snapshot.notes?.[0]).toBe('3 more transactions were not split: the anatomy keeps a bounded number (SLA-failed first).')
    expect(snapshot.figures).toEqual([])
  })

  it('falls back to the network phases bar without an anatomy, and is unavailable with neither', async () => {
    const fallback = context({ network_phases: { overall: { avg_dns_ms: 5, avg_connect_ms: 10, avg_tls_ms: 15, avg_ttfb_ms: 100 } } })
    expect(anatomyStackBlock.available(fallback)).toBe(true)
    const snapshot = await snapshotAnatomyStack(fallback, {})
    expect(snapshot.tables?.[0].rows).toEqual([['All requests, to the first byte', '100 ms', '5 ms', '10 ms', '15 ms', '70 ms', '—']])
    expect(anatomyStackBlock.available(context({}))).toBe(false)
    expect(anatomyStackBlock.available(context(null))).toBe(false)
  })

  it('holds the selected transaction as the definition\'s one transaction', () => {
    expect(anatomyStackBlock.pickView({ selected: 'Login', tx: ['Other'], from: 1 })).toEqual({ selected: 'Login' })
    expect(anatomyStackBlock.toDefinitionView({ selected: 'Login' })).toEqual({ transactions: ['Login'] })
    expect(anatomyStackBlock.fromDefinitionView({ transactions: ['Login'] })).toEqual({ selected: 'Login' })
    expect(anatomyStackBlock.fromDefinitionView({ transactions: ['A', 'B'] })).toEqual({})
    expect(anatomyStackBlock.toDefinitionView({})).toBeUndefined()
  })
})
