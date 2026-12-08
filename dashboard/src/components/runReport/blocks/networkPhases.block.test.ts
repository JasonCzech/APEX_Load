import { describe, expect, it } from 'vitest'

import { networkPhasesBlock, snapshotNetworkPhases } from './networkPhases'
import { anatomy, context, transaction } from './timeErrorsTestFixtures'

const versionMix = { actions: 100, by_version: { '1.1': 30, '3': 70 }, by_selection: { upgraded: 70 }, attempts: 140, fallback_ratio: { numerator: 2, denominator: 72 }, quic_failure_ratio: { numerator: 1, denominator: 71 } }

describe('network phases block', () => {
  it('captures the phase tiles, the run averages line and the version tables in the page\'s units', async () => {
    const report = {
      time_anatomy: anatomy([transaction('Login', 200)]),
      network_phases: {
        overall: { count: 100, avg_dns_ms: 2.5, avg_connect_ms: 12, avg_tls_ms: 30, avg_ttfb_ms: 180 },
        version_mix: versionMix,
        by_http_version: { '1.1': { count: 30, avg_dns_ms: 3, avg_connect_ms: 15, avg_tls_ms: 30, avg_ttfb_ms: 200 }, '3': { count: 70, avg_dns_ms: 2, avg_connect_ms: 40, avg_ttfb_ms: 170 } },
      },
    }
    const snapshot = await snapshotNetworkPhases(context(report as never))
    expect(snapshot.facts?.map(fact => [fact.label, fact.value]).slice(0, 5)).toEqual([['DNS', '2.5 ms'], ['Connect', '12.0 ms'], ['TLS', '30.0 ms'], ['TTFB', '180 ms'], ['Download', '20.0 ms']])
    expect(snapshot.facts?.map(fact => fact.label)).toEqual(['DNS', 'Connect', 'TLS', 'TTFB', 'Download', 'Fell back to TCP', 'QUIC failures', 'HTTP attempts (HTTP/3 actions)'])
    const [mix, byVersion] = snapshot.tables ?? []
    expect(mix.caption).toBe('HTTP version mix')
    expect(mix.rows.map(row => row[0])).toEqual(['HTTP/1.1', 'HTTP/3'])
    expect(byVersion.columns.map(column => column.label)).toEqual(['Version', 'Samples', 'DNS', 'Connect', 'TLS', 'TTFB'])
    expect(byVersion.rows[1]).toEqual(['HTTP/3', '70', '2.0 ms', '40.0 ms', '—', '170 ms'])
    expect(snapshot.notes).toContain('HTTP/3 connect time includes the QUIC handshake, which carries TLS, so HTTP/3 has no separate TLS time.')
    expect(snapshot.scope).toBe('Whole run · average per request')
  })

  it('has no view (the network summary is whole-run) and is unavailable without network evidence', () => {
    expect(networkPhasesBlock.pickView({ from: 1000, to: 5000 })).toEqual({})
    expect(networkPhasesBlock.toDefinitionView({})).toBeUndefined()
    expect(networkPhasesBlock.available(context({}))).toBe(false)
    expect(networkPhasesBlock.available(context(null))).toBe(false)
    expect(networkPhasesBlock.available(context({ network_phases: { overall: { avg_ttfb_ms: 10 } } }))).toBe(true)
  })
})
