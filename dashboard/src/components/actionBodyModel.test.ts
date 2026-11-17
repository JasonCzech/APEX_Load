import { describe, expect, it } from 'vitest'

import type { ScriptDataSource } from '../types/scripts'
import { dataColumnReferences } from './actionBodyModel'

describe('dataColumnReferences', () => {
  const sources: ScriptDataSource[] = [
    { name: 'Customers', type: 'data_pool', pool_id: 'pool-1', pool_name: 'Customer accounts', strategy: 'sequential', first_row_header: false, columns: ['id', 'removed'] },
    { name: 'cards', type: 'csv', strategy: 'sequential', first_row_header: false, columns: ['number'] },
  ]

  it('suggests a link\'s saved columns until its data pool is read, then the data pool\'s columns now', () => {
    expect(dataColumnReferences(sources)).toEqual(['data.Customers.id', 'data.Customers.removed', 'data.cards.number'])
    expect(dataColumnReferences(sources, { customers: { columns: ['id', 'newcol'], poolName: 'Customer accounts' } })).toEqual(['data.Customers.id', 'data.Customers.newcol', 'data.cards.number'])
    // Only a link takes a data pool's columns.
    expect(dataColumnReferences(sources, { cards: { columns: ['other'], poolName: 'Cards' } })).toEqual(['data.Customers.id', 'data.Customers.removed', 'data.cards.number'])
  })
})
