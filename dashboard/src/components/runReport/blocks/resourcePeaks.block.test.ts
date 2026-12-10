import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { resourcePeaksBlock, snapshotResourcePeaks } from './resourcePeaks'
import type { BlockContext } from './types'

const report = {
  resource_peaks: { cpu_process_pct: 72.345, mem_process_mb: 512.26, net_sent_kbps: 1200.5, disk_write_kbps: 3.2 },
  host_network: [
    {
      source: 'gen-a',
      open_files: { available: true, soft: 1048576 },
      udp_buffers: { available: true, receive_max_bytes: 212992, send_max_bytes: 212992 },
      udp_drops_delta: { receive_buffer_errors: 4, send_buffer_errors: 1, in_errors: 6 },
      udp_drops_at_end: { scope: 'pod' },
      warning: 'UDP receive buffer drops grew during the run.',
    },
    { source: '', open_files: { available: false }, udp_buffers: { available: false } },
  ],
  http3_preflight: {
    policy: 'prefer',
    results: [
      { source: 'gen-a', region: 'eastus', group: 'G1', origin: 'https://api.example.test', policy: 'prefer', ok: true, handshake_ms: 12.4, address: '10.0.0.1:443' },
      { source: 'gen-a', group: 'G1', origin: 'https://cdn.example.test', policy: 'require', ok: false, error_class: 'timeout', error: 'no response' },
    ],
    unchecked: [{ source: 'gen-b', reason: 'generator too old' }],
    omitted: 3,
  },
} as unknown as RunArchiveReport

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
  ...overrides,
})

describe('resource peaks block', () => {
  it('captures the peaks as facts and the UDP and preflight tables in the card\'s words', async () => {
    const snapshot = await snapshotResourcePeaks(context())
    expect(snapshot.scope).toBe('Load generators · whole run')
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([
      ['CPU', '72.3%'],
      ['Memory', '512.3 MB'],
      ['Net egress', '1,200.5 KB/s'],
      ['Disk write', '3.2 KB/s'],
    ])
    const [udp, preflight] = snapshot.tables ?? []
    expect(udp.caption).toBe('Load generator UDP')
    expect(udp.columns.map(column => column.label)).toEqual(['Process', 'Open files', 'UDP buffer max (receive / send)', 'UDP drops during the run'])
    expect(udp.rows[0]).toEqual(['gen-a', '1,048,576', '212,992 / 212,992 bytes', '7'])
    expect(udp.rows[1]).toEqual(['Load generator', 'Unavailable', 'Unavailable', 'Unavailable'])
    expect(preflight.columns.map(column => column.label)).toEqual(['Load source', 'Group', 'Origin', 'Policy', 'Result'])
    expect(preflight.rows[0]).toEqual(['gen-a (eastus)', 'G1', 'https://api.example.test', 'prefer', 'Handshake completed in 12.4 ms to 10.0.0.1:443'])
    expect(preflight.rows[1][4]).toBe('Failed (timeout: no response)')
    expect(preflight.rows[2]).toEqual(['gen-b', 'All origins', '', '', 'Not checked: generator too old'])
    expect(snapshot.notes).toEqual(expect.arrayContaining([
      'UDP receive buffer drops grew during the run.',
      'HTTP/3 preflight policy: prefer.',
      '3 more checks are not listed; failures are listed first.',
    ]))
    expect(snapshot.figures).toEqual([])
  })

  it('has no view and is unavailable when nothing about the generators was archived', () => {
    expect(resourcePeaksBlock.toDefinitionView({})).toBeUndefined()
    expect(resourcePeaksBlock.available(context())).toBe(true)
    expect(resourcePeaksBlock.available(context({ report: {} as RunArchiveReport }))).toBe(false)
    expect(resourcePeaksBlock.available(context({ report: null }))).toBe(false)
  })
})
