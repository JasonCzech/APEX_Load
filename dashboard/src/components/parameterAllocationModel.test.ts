import { describe, expect, it } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import {
  allocationPreviewBlocker,
  allocationPreviewSlice,
  allocationRowRange,
  allocationValueCount,
  allocatesUniqueRows,
  autoAllocatesUniqueRows,
} from './parameterAllocationModel'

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

    const jaggedScript: ScriptDefinition = {
      ...script,
      data_sources: [{
        name: 'merged_parameters',
        type: 'csv',
        strategy: 'unique',
        first_row_header: true,
        inline_data: 'username,region\nu1,US\nu2,CA\nu3,\nu4,',
        column_row_counts: { username: 4, region: 2 },
      }],
    }
    expect(allocationValueCount(jaggedScript, { name: 'u', type: 'file', data_source: 'merged_parameters', column: 'username' })).toBe(4)
    expect(allocationValueCount(jaggedScript, { name: 'r', type: 'file', data_source: 'merged_parameters', column: 'region' })).toBe(2)
    expect(allocationValueCount(jaggedScript, { name: 'blank_type', type: '   ', data_source: 'merged_parameters', column: 'region' })).toBe(2)
  })

  it('gives each VUser a row or counter range with counter defaulting to 0', () => {
    expect(allocationRowRange({ name: 'p', type: 'file', start_row: 4 }, 3, 1)).toEqual({ start: 4, end: 6 })
    expect(allocationRowRange({ name: 'p', type: 'file', start_row: 4 }, 3, 3)).toEqual({ start: 10, end: 12 })
    expect(allocationRowRange({ name: 'c', type: 'counter' }, 10, 2)).toEqual({ start: 10, end: 19 })
    expect(allocationRowRange({ name: 'p', type: 'file' }, 0, 1)).toBeNull()
  })

  it('extracts only the selected parameter, its same_line_as chain, and referenced data sources', () => {
    const script: ScriptDefinition = {
      name: 'slice-script',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'unique', first_row_header: true, inline_data: 'id,email\n1,a@example.test\n' },
        { name: 'ext', type: 'csv', strategy: 'unique', first_row_header: true, path: '/data/ext.csv' },
      ],
      parameters: [
        { name: 'user_id', type: 'file', data_source: 'users', column: 'id', selection: 'unique', block_size: 2 },
        { name: 'user_email', type: 'file', data_source: 'users', column: 'email', same_line_as: 'user_id' },
        { name: 'other_ext', type: 'file', data_source: 'ext', column: 'secret', selection: 'unique', block_size: 2 },
      ],
      actions: [],
    }
    const slice = allocationPreviewSlice(script, script.parameters![1])
    expect(slice.parameters.map(p => p.name)).toEqual(['user_email', 'user_id'])
    expect(slice.dataSources.map(s => s.name)).toEqual(['users'])
  })

  it('distinguishes missing/unmatched column from non-embedded external datasets', () => {
    const script: ScriptDefinition = {
      name: 'blocker-script',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'unique', first_row_header: true, inline_data: 'id,email\n1,a@example.test\n' },
        { name: 'ext', type: 'csv', strategy: 'unique', first_row_header: true, path: '/data/ext.csv' },
      ],
      parameters: [],
      actions: [],
    }
    expect(allocationPreviewBlocker(script, { name: 'a', type: 'file', data_source: 'users', column: '' }))
      .toBe('Choose a column on this dataset to check unique row allocation.')
    expect(allocationPreviewBlocker(script, { name: 'a', type: 'file', data_source: 'users', column: 'typo' }))
      .toBe('Column "typo" was not found in dataset "users".')
    expect(allocationPreviewBlocker(script, { name: 'b', type: 'file', data_source: 'ext', column: 'id' }))
      .toContain('not embedded locally')
    expect(allocationPreviewBlocker(script, { name: 'c', type: 'file', data_source: 'missing', column: 'id' }))
      .toBe('Dataset "missing" is missing from this script.')
    expect(allocationPreviewBlocker(script, { name: 'ok', type: 'file', data_source: 'users', column: 'id' }))
      .toBe('')
    expect(allocationPreviewBlocker(script, { name: 'blank_missing', type: '   ', data_source: 'missing', column: 'id' }))
      .toBe('Dataset "missing" is missing from this script.')
  })
})
