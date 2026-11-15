import { describe, expect, it } from 'vitest'
import type { ScriptDefinition, ScriptDataSource, ScriptParameterDefinition } from '../types/scripts'
import vectors from './parameterAllocationVectors.json'
import {
  allocationRowRange,
  allocationValueCount,
  allocatesUniqueRows,
  autoAllocatesUniqueRows,
  previewUniqueAllocation,
} from './parameterAllocationModel'

interface AllocationVector {
  name: string
  parameter: ScriptParameterDefinition
  data_sources: ScriptDataSource[]
  vusers: number
  iterations: number
  vuser_ordinal: number
  want_ok: boolean
  want_rows?: number
  want_block_size?: number
  want_range?: { start: number; end: number }
}

describe('parameterAllocationModel', () => {
  it('re-exports unique row allocation predicates', () => {
    expect(allocatesUniqueRows({ type: 'file', selection: 'unique' })).toBe(true)
    expect(allocatesUniqueRows({ type: 'file', selection: 'unique', value_for_each_vuser: true })).toBe(false)
    expect(allocatesUniqueRows({ type: 'uuid', selection: 'unique' })).toBe(false)
    expect(autoAllocatesUniqueRows({ type: 'list', selection: 'unique' })).toBe(true)
    expect(autoAllocatesUniqueRows({ type: 'list', selection: 'unique', block_size: 2 })).toBe(false)
  })

  it('counts values from inline values or the bound column', () => {
    const script: ScriptDefinition = {
      name: 'count-script',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'unique', first_row_header: true, inline_data: 'id,email\n1,a@example.test\n2,b@example.test\n' },
        { name: 'ext', type: 'csv', strategy: 'unique', first_row_header: true, path: '/data/ext.csv' },
      ],
      parameters: [],
      actions: [],
    }
    expect(allocationValueCount(script, { name: 'l', type: 'list', values: ['a', 'b', 'c'] })).toBe(3)
    expect(allocationValueCount(script, { name: 'u', type: 'file', data_source: 'users', column: 'email' })).toBe(2)
    expect(allocationValueCount(script, { name: 'missing_col', type: 'file', data_source: 'users', column: 'nope' })).toBeNull()
    expect(allocationValueCount(script, { name: 'missing_src', type: 'file', data_source: 'ext', column: 'email' })).toBeNull()
  })

  it('gives each VUser a row range', () => {
    expect(allocationRowRange({ name: 'p', type: 'file', start_row: 4 }, 3, 1)).toEqual({ start: 4, end: 6 })
    expect(allocationRowRange({ name: 'p', type: 'file', start_row: 4 }, 3, 3)).toEqual({ start: 10, end: 12 })
    expect(allocationRowRange({ name: 'c', type: 'counter', start: 0 }, 10, 2)).toEqual({ start: 10, end: 19 })
    expect(allocationRowRange({ name: 'p', type: 'file' }, 0, 1)).toBeNull()
  })

  it.each(vectors as AllocationVector[])('matches Go allocation semantics for vector: $name', (vec) => {
    const script: ScriptDefinition = {
      name: 'vector-script',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: vec.data_sources,
      parameters: [vec.parameter],
      actions: [],
    }
    const result = previewUniqueAllocation(script, vec.parameter, vec.vusers, vec.iterations)
    if (vec.want_ok) {
      expect(result.error).toBe('')
      expect(result.allocated).toBe(true)
      expect(result.blockSize).toBe(vec.want_block_size)
      if (vec.want_rows !== undefined) {
        expect(result.usableRows).toBe(vec.want_rows)
      }
      if (vec.want_range) {
        expect(allocationRowRange(vec.parameter, result.blockSize, vec.vuser_ordinal)).toEqual(vec.want_range)
      }
    } else {
      expect(result.error).not.toBe('')
    }
  })
})
