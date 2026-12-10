// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveTailAttribution, RunArchiveTimeAnatomy } from '../../../types/timeAnatomy'
import { collapseTransactions } from '../transactionCollapseModel'
import { csiAnatomy, csiReport } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import { anatomyStackBar, anatomyStackRows, anatomyTruncationCaption, networkPhasesFallbackBar } from './anatomyStackModel'
import TimeAnatomyStack from './TimeAnatomyStack'

afterEach(unmountAll)

const sum = (values: number[]) => values.reduce((total, value) => total + value, 0)

describe('anatomyStackRows', () => {
  it('splits each script transaction into segments that sum to its total, longest first', () => {
    const rows = anatomyStackRows(csiAnatomy, collapseTransactions(csiReport))
    expect(rows.map(row => row.name)).toEqual(['CSI_Inquiry', 'CSI_Update'])
    for (const row of rows) {
      expect(sum(row.segments.map(segment => segment.ms))).toBeCloseTo(row.totalMs, 6)
      expect(sum(row.segments.map(segment => segment.pct))).toBeCloseTo(100, 6)
    }
    expect(rows[0].segments.map(segment => [segment.phase, segment.ms])).toEqual([
      ['dns', 2], ['connect', 78], ['tls', 83], ['server', 465], ['download', 12], ['outside', 180],
    ])
    expect(rows[0].slaStatus).toBe('fail')
  })

  it('never stacks overlap: parallel request time scales the phases to the wall-clock total and is reported beside', () => {
    // Two 300 ms requests in parallel inside a 400 ms transaction: 600 ms of phases, 200 ms overlap.
    const bar = anatomyStackBar({ avg_duration_ms: 400, phases: { dns_ms: 0, connect_ms: 0, tls_ms: 0, server_ms: 500, download_ms: 100, unsplit_ms: 0 }, non_request_ms: 0, overlap_ms: 200 })
    expect(bar.overlapMs).toBe(200)
    expect(sum(bar.segments.map(segment => segment.ms))).toBeCloseTo(400, 6)
    expect(bar.segments.map(segment => segment.phase)).toEqual(['server', 'download'])
    expect(bar.segments.find(segment => segment.phase === 'server')?.ms).toBeCloseTo(333.333, 2)
  })

  it('gives request time with no phase split its own "not split" segment', () => {
    const bar = anatomyStackBar({ avg_duration_ms: 250, phases: { dns_ms: 0, connect_ms: 0, tls_ms: 0, server_ms: 0, download_ms: 0, unsplit_ms: 200 }, non_request_ms: 50, overlap_ms: 0 })
    expect(bar.segments.map(segment => [segment.phase, segment.ms])).toEqual([['outside', 50], ['unsplit', 200]])
  })

  it('leaves out automatic rows once transactions are collapsed', () => {
    const anatomy: RunArchiveTimeAnatomy = { ...csiAnatomy, transactions: [...csiAnatomy.transactions, { ...csiAnatomy.transactions[1], name: 'UpdateCollectionData_POST' }] }
    expect(anatomyStackRows(anatomy, collapseTransactions(csiReport)).map(row => row.name)).toEqual(['CSI_Inquiry', 'CSI_Update'])
    expect(anatomyStackRows(anatomy, null)).toHaveLength(3)
  })

  it('captions a truncated anatomy with the omitted count', () => {
    expect(anatomyTruncationCaption({ ...csiAnatomy, truncation: { truncated: true, transactions_tracked: 2, transactions_not_emitted: 5 } }))
      .toBe('5 more transactions were not split: the anatomy keeps a bounded number (SLA-failed first).')
    expect(anatomyTruncationCaption(csiAnatomy)).toBeNull()
  })

  it('falls back to network_phases.overall as one bar to the first byte', () => {
    const bar = networkPhasesFallbackBar({ avg_dns_ms: 2, avg_connect_ms: 78, avg_tls_ms: 83, avg_ttfb_ms: 520 })
    expect(bar?.totalMs).toBe(520)
    expect(bar?.segments.map(segment => [segment.phase, segment.ms])).toEqual([['dns', 2], ['connect', 78], ['tls', 83], ['server', 357]])
    expect(networkPhasesFallbackBar(undefined)).toBeNull()
  })
})

describe('TimeAnatomyStack', () => {
  it('draws one bar per transaction whose segment widths sum to 100% and emits the selected name', async () => {
    const onSelect = vi.fn()
    const container = await mount(<TimeAnatomyStack timeAnatomy={csiAnatomy} collapsed={collapseTransactions(csiReport)} selected="CSI_Update" onSelect={onSelect} />)
    const buttons = [...container.querySelectorAll<HTMLButtonElement>('.rr-stack-row-button')]
    expect(buttons.map(button => button.getAttribute('aria-pressed'))).toEqual(['false', 'true'])
    const widths = [...buttons[0].querySelectorAll('rect')].map(rect => Number(rect.getAttribute('width')))
    expect(sum(widths)).toBeCloseTo(100, 6)
    await click(buttons[0])
    expect(onSelect).toHaveBeenCalledWith('CSI_Inquiry')
  })

  it('draws bars to scale: one at 0.8 of the longest is 0.8 as wide', async () => {
    const withTotal = (index: number, total: number) => {
      const entry = csiAnatomy.transactions[index]
      return { ...entry, decomposition: { ...entry.decomposition, avg_duration_ms: total, non_request_ms: total - 640 } }
    }
    const anatomy: RunArchiveTimeAnatomy = { ...csiAnatomy, transactions: [withTotal(0, 1000), withTotal(1, 800)] }
    const container = await mount(<TimeAnatomyStack timeAnatomy={anatomy} />)
    expect([...container.querySelectorAll<SVGElement>('svg.rr-stack-bar')].map(bar => bar.style.width)).toEqual(['70%', '56%'])
  })

  it('notes overlap beside the bar instead of stacking it', async () => {
    const anatomy: RunArchiveTimeAnatomy = { ...csiAnatomy, transactions: [{ ...csiAnatomy.transactions[0], decomposition: { ...csiAnatomy.transactions[0].decomposition, overlap_ms: 120 } }] }
    const container = await mount(<TimeAnatomyStack timeAnatomy={anatomy} />)
    expect(container.querySelector('.rr-stack-overlap')?.textContent).toContain('120 ms in parallel, not stacked')
    expect(container.querySelector('rect[data-phase="overlap"]')).toBeNull()
  })

  it('switches to tail vs median when the tail was split', async () => {
    const band = (scale: number) => ({ count: 50, joined: 50, failed: 0, avg_duration_ms: 820 * scale, phases: { dns_ms: 2, connect_ms: 78, tls_ms: 83, server_ms: 465 * scale, download_ms: 12, unsplit_ms: 0 }, non_request_ms: 180, overlap_ms: 0 })
    const tail = { status: 'ok', tail: band(2), median: band(1) } as unknown as RunArchiveTailAttribution
    const anatomy: RunArchiveTimeAnatomy = { ...csiAnatomy, transactions: [{ ...csiAnatomy.transactions[0], tail }, csiAnatomy.transactions[1]] }
    const container = await mount(<TimeAnatomyStack timeAnatomy={anatomy} />)
    await click(buttonByText(container, 'Tail vs median'))
    expect([...container.querySelectorAll('.rr-stack-band')].map(node => node.textContent)).toEqual(['Median', 'Tail'])
    expect(container.textContent).toContain('No tail split for this transaction.')
  })

  it('falls back to a single network-phases bar without an anatomy, and is omitted without either', async () => {
    const container = await mount(<TimeAnatomyStack timeAnatomy={undefined} networkPhases={csiReport.network_phases} />)
    expect(container.querySelector('.rr-stack-name')?.textContent).toBe('All requests, to the first byte')
    expect(container.querySelectorAll('rect[data-phase]')).toHaveLength(4)
    const empty = await mount(<TimeAnatomyStack timeAnatomy={undefined} />)
    expect(empty.innerHTML).toBe('')
  })
})
