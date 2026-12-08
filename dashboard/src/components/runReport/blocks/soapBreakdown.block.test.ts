import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { snapshotSoapBreakdown, soapBreakdownBlock } from './soapBreakdown'
import type { BlockContext } from './types'

const context = (report: RunArchiveReport | null): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
})

const report = {
  by_soap_fault_code: { 'soap:Server': 12, 'soap:Client': 3 },
  by_soap_fault_category: { server: 12, client: 3 },
  soap_fault_timeline: [
    { timestamp: '2026-05-12T20:01:00Z', total: 5, by_code: { 'soap:Server': 5 }, by_category: { server: 5 } },
    { timestamp: '2026-05-12T20:00:00Z', total: 10, by_code: { 'soap:Server': 7, 'soap:Client': 3 }, by_category: { server: 7, client: 3 } },
  ],
  by_soap_operation: {
    GetQuote: { transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 120.44, max_response_ms: 900 },
    PlaceOrder: { transactions: 400, errors: 15, error_pct: 3.75, avg_response_ms: 250.06, max_response_ms: 2100 },
  },
} as unknown as RunArchiveReport

describe('SOAP breakdown block', () => {
  it('captures the fault summary, trend and operations in the archive card\'s columns', async () => {
    const snapshot = await snapshotSoapBreakdown(context(report))
    expect(snapshot.scope).toBe('SOAP · whole run')
    expect(snapshot.facts?.map(fact => [fact.label, fact.value, fact.tone])).toEqual([
      ['SOAP faults', '15', 'bad'],
      ['Fault codes', '2', 'neutral'],
      ['SOAP operations', '2', 'neutral'],
    ])
    const [codes, categories, trend, operations] = snapshot.tables ?? []
    expect(codes.rows).toEqual([['soap:Server', '12'], ['soap:Client', '3']])
    expect(categories.columns.map(column => column.label)).toEqual(['Category', 'Count'])
    expect(trend.columns.map(column => column.label)).toEqual(['Bucket', 'Total faults', 'Codes', 'Categories'])
    // Oldest bucket first; each bucket's mix busiest first.
    expect(trend.rows.map(row => row.slice(1))).toEqual([
      ['10', 'soap:Server (7), soap:Client (3)', 'server (7), client (3)'],
      ['5', 'soap:Server (5)', 'server (5)'],
    ])
    expect(trend.rows[0][0]).toContain('2026')
    expect(operations.columns.map(column => column.label)).toEqual(['Operation', 'Count', 'Errors', 'Error rate', 'Avg (ms)', 'Max (ms)'])
    expect(operations.rows[0]).toEqual(['PlaceOrder', '400', '15', '3.75%', '250.1', '2,100.0'])
    expect(operations.rows[1]).toEqual(['GetQuote', '100', '0', '0.00%', '120.4', '900.0'])
  })

  it('caps the fault trend at 50 buckets and says so in the scope', async () => {
    const buckets = Array.from({ length: 60 }, (_, minute) => ({ timestamp: new Date(Date.UTC(2026, 4, 12, 20, minute)).toISOString(), total: 1, by_code: { x: 1 }, by_category: { y: 1 } }))
    const snapshot = await snapshotSoapBreakdown(context({ soap_fault_timeline: buckets } as unknown as RunArchiveReport))
    expect(snapshot.tables?.[0].rows).toHaveLength(50)
    expect(snapshot.scope).toBe('SOAP · whole run · first 50 of 60 fault-trend buckets')
    expect(snapshot.notes?.[0]).toMatch(/^SOAP fault trend: The first 50 rows are shown; 10 more/)
  })

  it('is unavailable without SOAP data', () => {
    expect(soapBreakdownBlock.toDefinitionView({})).toBeUndefined()
    expect(soapBreakdownBlock.available(context(report))).toBe(true)
    expect(soapBreakdownBlock.available(context({} as RunArchiveReport))).toBe(false)
    expect(soapBreakdownBlock.available(context(null))).toBe(false)
  })
})
