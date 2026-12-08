import { describe, expect, it } from 'vitest'

import { connectionBlock, snapshotConnection } from './connection'
import { anatomy, context, transaction } from './timeErrorsTestFixtures'

const versionMix = { actions: 100, by_version: { '1.1': 30, '2': 70 }, fallback_ratio: { numerator: 0, denominator: 0 }, quic_failure_ratio: { numerator: 0, denominator: 0 } }

describe('connection block', () => {
  it('captures reuse, the cost of a new connection and the version mix as the card words them', async () => {
    const report = { time_anatomy: anatomy([transaction('Login', 200), transaction('Checkout', 400)]), network_phases: { version_mix: versionMix } }
    const snapshot = await snapshotConnection(context(report as never))
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([
      ['Connection reuse', '90% of requests with a known connection reused one'],
      ['Each new connection cost', '200 ms in connect and TLS time'],
      ['Share of all request time', '7%'],
      ['HTTP versions', 'HTTP/1.1 30% · HTTP/2 70%'],
    ])
    expect(snapshot.tables?.[0].columns.map(column => column.label)).toEqual(['Connection', 'Requests', 'Share'])
    expect(snapshot.tables?.[0].rows).toEqual([['New', '20', '10%'], ['Reused', '180', '90%']])
    expect(snapshot.scope).toBe('Whole run · every request the time anatomy matched')
    expect(snapshot.figures).toEqual([])
  })

  it('says when reuse was not recorded, and is unavailable without connections or versions', async () => {
    const unknown = transaction('Login', 200)
    unknown.requests[0].connections = { new: 0, reused: 0, unknown: 50, inconsistent: 0 }
    const snapshot = await snapshotConnection(context({ time_anatomy: anatomy([unknown]) }))
    expect(snapshot.notes).toEqual(['Connection reuse was not recorded for this run.'])
    expect(connectionBlock.available(context({}))).toBe(false)
    expect(connectionBlock.available(context(null))).toBe(false)
  })
})
