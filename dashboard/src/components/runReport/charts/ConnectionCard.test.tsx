// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'

import type { RunArchiveTimeAnatomy } from '../../../types/timeAnatomy'
import { csiAnatomy, csiReport } from './__fixtures__/csi2611'
import { mount, unmountAll } from './__fixtures__/mount'
import ConnectionCard from './ConnectionCard'
import { connectionSummary } from './connectionPayloadModel'

afterEach(unmountAll)

function withConnections(connections: { new: number; reused: number; unknown: number }): RunArchiveTimeAnatomy {
  return {
    ...csiAnatomy,
    transactions: csiAnatomy.transactions.map(transaction => ({
      ...transaction,
      requests: transaction.requests.map(request => ({ ...request, connections: { ...connections, inconsistent: 0 } })),
    })),
  }
}

describe('connectionSummary', () => {
  it('counts each request once and prices a new connection at connect + TLS', () => {
    const summary = connectionSummary(csiAnatomy, csiReport.network_phases)
    expect(summary).toMatchObject({ newCount: 1900, reusedCount: 0, unknownCount: 0, reusePct: 0 })
    expect(summary.setupMs).toBeCloseTo(161, 6)
    // 161 ms of setup in requests averaging 640 and 415 ms.
    expect(summary.setupSharePct).toBeCloseTo((161 * 1900) / (640 * 1000 + 415 * 900) * 100, 6)
    expect(summary.versions.map(row => [row.short, row.sharePct])).toEqual([['HTTP/1.1', 100]])
  })

  it('skips an automatic row anatomy that repeats a request already counted', () => {
    const repeat = { ...csiAnatomy.transactions[0], name: 'InquireCollectionData_POST', requests: csiAnatomy.transactions[0].requests }
    expect(connectionSummary({ ...csiAnatomy, transactions: [...csiAnatomy.transactions, repeat] }, undefined).newCount).toBe(1900)
  })

  it('counts folded "other requests" rows, and a request sent only there still counts as sent elsewhere', () => {
    const folded = { ...csiAnatomy.transactions[0].requests[0], key: 'other', action_name: 'GetToken_POST', samples: 100, connections: { new: 0, reused: 100, unknown: 0, inconsistent: 0 } }
    const owner = { ...csiAnatomy.transactions[0], other_requests: folded, requests_truncated: true }
    const repeat = { ...csiAnatomy.transactions[1], name: 'GetToken_POST', requests: [folded], other_requests: undefined }
    const summary = connectionSummary({ ...csiAnatomy, transactions: [owner, csiAnatomy.transactions[1], repeat] }, undefined)
    expect(summary).toMatchObject({ newCount: 1900, reusedCount: 100, truncated: false })
  })

  it('flags a truncated anatomy', async () => {
    const anatomy = { ...csiAnatomy, truncation: { truncated: true, transactions_tracked: 2, transactions_not_emitted: 3 } }
    expect(connectionSummary(anatomy, undefined).truncated).toBe(true)
    const container = await mount(<ConnectionCard timeAnatomy={anatomy} networkPhases={undefined} />)
    expect(container.querySelector('.rr-connection-truncated')?.textContent).toContain('the time anatomy kept')
  })

  it('has no reuse percentage or setup cost when no connection was recorded', () => {
    const summary = connectionSummary(withConnections({ new: 0, reused: 0, unknown: 10 }), undefined)
    expect(summary).toMatchObject({ newCount: 0, reusedCount: 0, unknownCount: 20, reusePct: undefined, setupMs: undefined })
  })
})

describe('ConnectionCard', () => {
  it('states zero reuse with the setup cost and its share', async () => {
    const container = await mount(<ConnectionCard timeAnatomy={csiAnatomy} networkPhases={csiReport.network_phases} />)
    expect(container.querySelector('.rr-chart-headline')?.textContent).toBe('0% of requests with a known connection reused one: every one opened a new connection.')
    expect(container.querySelector('.rr-connection-setup')?.textContent).toMatch(/^Each new connection cost 161 ms in connect and TLS time, \d+% of all request time\.$/)
    expect([...container.querySelectorAll('rect[data-part]')].map(rect => rect.getAttribute('data-part'))).toEqual(['new'])
    expect(container.querySelector('.rr-connection-versions')?.textContent).toBe('HTTP/1.1 100%')
  })

  it('states full reuse', async () => {
    const container = await mount(<ConnectionCard timeAnatomy={withConnections({ new: 0, reused: 50, unknown: 0 })} networkPhases={undefined} />)
    expect(container.querySelector('.rr-chart-headline')?.textContent).toBe('100% of requests with a known connection reused one: none opened a new one.')
    expect(container.querySelector('.rr-connection-setup')).toBeNull()
  })

  it('says reuse was not recorded when every connection is unknown', async () => {
    const container = await mount(<ConnectionCard timeAnatomy={withConnections({ new: 0, reused: 0, unknown: 10 })} networkPhases={undefined} />)
    expect(container.textContent).toContain('Connection reuse was not recorded for this run.')
    expect(container.querySelector('.rr-connection-split')).toBeNull()
  })

  it('is omitted with nothing to show', async () => {
    const container = await mount(<ConnectionCard timeAnatomy={undefined} networkPhases={undefined} />)
    expect(container.innerHTML).toBe('')
  })
})
