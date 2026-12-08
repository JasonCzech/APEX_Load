import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { errorsStateBlock, snapshotErrorsState } from './errorsState'
import { context } from './timeErrorsTestFixtures'
import type { BlockContext } from './types'

const populations = (requestErrors: number, transactionErrors: number) => ({
  action: { transactions: 31972, errors: requestErrors },
  transaction: { transactions: 31963, errors: transactionErrors },
}) as unknown as RunArchiveReport['metric_populations']

describe('errors state block', () => {
  it('states the page\'s one line when nothing broke, as a single good fact', async () => {
    const snapshot = await snapshotErrorsState(context({ metric_populations: populations(0, 0) }))
    expect(snapshot.scope).toBe('Whole run · every population')
    expect(snapshot.facts).toEqual([{ label: 'Errors', value: 'No errors in 31,972 requests and 31,963 transactions.', tone: 'good' }])
    // The catalog accepts facts only.
    expect(snapshot.tables).toEqual([])
    expect(snapshot.figures).toEqual([])
  })

  it('counts each population that had errors, the patterns and the SOAP faults', async () => {
    const snapshot = await snapshotErrorsState(context({
      metric_populations: populations(12, 0),
      error_patterns: [{ sample: 'HTTP 500', count: 12 }] as RunArchiveReport['error_patterns'],
      by_soap_fault_code: { 'soap:Server': 3 },
    }))
    expect(snapshot.facts).toEqual([
      { label: 'Request errors', value: '12 of 31,972 requests', tone: 'bad' },
      { label: 'Error patterns', value: '1', tone: 'bad' },
      { label: 'SOAP faults', value: '3', tone: 'bad' },
    ])
  })

  it('says that a selection narrows only the current population\'s counts', async () => {
    const filters: BlockContext['filters'] = { selected: ['Login'], all: ['Login', 'Search'], groups: [], allGroups: [], groupsOf: () => [], displayName: name => name }
    const snapshot = await snapshotErrorsState(context({ metric_populations: populations(12, 3) }, { filters }))
    expect(snapshot.scope).toBe('Selected transactions: Login · every population')
    expect(snapshot.notes).toEqual(['The selection narrows only the Transactions population\'s counts and the error patterns; the other populations\' counts and the SOAP faults cover every item.'])
    // Without a selection there is nothing to qualify.
    expect((await snapshotErrorsState(context({ metric_populations: populations(12, 3) }))).notes).toEqual([])
  })

  it('is available once the report is in, and has no view', () => {
    expect(errorsStateBlock.available(context(null))).toBe(false)
    expect(errorsStateBlock.available(context({}))).toBe(true)
    expect(errorsStateBlock.toDefinitionView(errorsStateBlock.pickView({ from: 1, to: 2 }))).toBeUndefined()
  })
})
