// @vitest-environment jsdom

import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { request } from '../hooks/apiClient'
import {
  canonicalParameterType,
  getCachedDslParameterCatalog,
  inapplicableParameterFields,
  parameterFieldApplies,
  parameterFieldOptions,
  parameterFieldsForType,
  parameterTypeMeta,
  pruneParameterForType,
  setCachedDslParameterCatalog,
  useDslParameterCatalog,
} from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

vi.mock('../hooks/apiClient', () => ({
  request: vi.fn(),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mockedRequest = vi.mocked(request)

describe('dslParameterCatalog helpers', () => {
  afterEach(() => {
    setCachedDslParameterCatalog(null)
    vi.clearAllMocks()
  })

  it('normalizes parameter types and aliases via canonicalParameterType', () => {
    expect(canonicalParameterType('Random Number', FALLBACK_DSL_PARAMETER_CATALOG)).toBe('random_number')
    expect(canonicalParameterType('vuser', FALLBACK_DSL_PARAMETER_CATALOG)).toBe('vuser_id')
    expect(canonicalParameterType('nope', FALLBACK_DSL_PARAMETER_CATALOG)).toBe('nope')
    expect(canonicalParameterType('   ', FALLBACK_DSL_PARAMETER_CATALOG)).toBe('')
    expect(canonicalParameterType(undefined, FALLBACK_DSL_PARAMETER_CATALOG)).toBe('')
    expect(parameterTypeMeta('vuser', FALLBACK_DSL_PARAMETER_CATALOG)?.type).toBe('vuser_id')
    expect(parameterTypeMeta('nope', FALLBACK_DSL_PARAMETER_CATALOG)).toBeNull()
  })

  it('returns the expected fields for uuid, vuser_id, and counter', () => {
    expect(parameterFieldsForType('uuid', FALLBACK_DSL_PARAMETER_CATALOG).map(field => field.name)).toEqual([
      'name',
      'type',
      'update',
      'format',
    ])

    const vuserFields = parameterFieldsForType('vuser_id', FALLBACK_DSL_PARAMETER_CATALOG).map(field => field.name)
    expect(vuserFields).toContain('pad_width')
    expect(vuserFields).toContain('pad_char')
    expect(parameterFieldApplies('vuser', 'pad_width', FALLBACK_DSL_PARAMETER_CATALOG)).toBe(true)

    const counterFields = parameterFieldsForType('counter', FALLBACK_DSL_PARAMETER_CATALOG).map(field => field.name)
    expect(counterFields).toContain('selection')
    expect(counterFields).toContain('block_size')
    expect(counterFields).not.toContain('seed')
    expect(parameterFieldApplies('counter', 'seed', FALLBACK_DSL_PARAMETER_CATALOG)).toBe(false)
  })

  it('resolves per-type field options via parameterFieldOptions', () => {
    const fieldByName = new Map(FALLBACK_DSL_PARAMETER_CATALOG.fields.map(field => [field.name, field]))
    const selectionField = fieldByName.get('selection')!
    const formatField = fieldByName.get('format')!

    expect(parameterFieldOptions(selectionField, 'counter', FALLBACK_DSL_PARAMETER_CATALOG)).toEqual([
      'sequential',
      'unique',
    ])
    expect(parameterFieldOptions(selectionField, 'file', FALLBACK_DSL_PARAMETER_CATALOG)).toEqual([
      'sequential',
      'random',
      'unique',
    ])
    expect(parameterFieldOptions(formatField, 'timestamp', FALLBACK_DSL_PARAMETER_CATALOG)).toHaveLength(5)
    expect(parameterFieldOptions(formatField, 'date_time', FALLBACK_DSL_PARAMETER_CATALOG)).toEqual([])
  })

  it('flags only non-inert inapplicable fields in inapplicableParameterFields', () => {
    const issues = inapplicableParameterFields(
      {
        name: 'n',
        type: 'list',
        values: ['a'],
        step: 1,
        length: 12,
        format: 'iso8601',
        pad_char: '0',
        selection: 'sequential',
        on_exhaustion: 'wrap',
      },
      FALLBACK_DSL_PARAMETER_CATALOG,
    )
    expect(issues.map(field => field.name)).toEqual(['step', 'length', 'format'])
    expect(inapplicableParameterFields({ name: 'n', type: 'counter', seed: 0 }, FALLBACK_DSL_PARAMETER_CATALOG).map(field => field.name)).toEqual(['seed'])
    expect(inapplicableParameterFields({ name: 'x', type: 'unknown', step: 1 }, FALLBACK_DSL_PARAMETER_CATALOG)).toEqual([])
  })

  it('strips empty values and inapplicable catalog fields while preserving name, type, and unknown keys', () => {
    const pruned = pruneParameterForType(
      {
        name: 'n',
        type: 'list',
        values: ['a'],
        step: 1,
        length: 12,
        format: 'iso8601',
        pad_char: '0',
        selection: 'sequential',
        on_exhaustion: 'wrap',
        charset: '',
        data_source: undefined,
      },
      FALLBACK_DSL_PARAMETER_CATALOG,
    )
    expect(pruned).toEqual({
      name: 'n',
      type: 'list',
      values: ['a'],
      selection: 'sequential',
      on_exhaustion: 'wrap',
    })

    const randomPruned = pruneParameterForType(
      {
        name: 'r',
        type: 'random_number',
        min: 0,
        max: 100,
        custom_note: 'keep',
      },
      FALLBACK_DSL_PARAMETER_CATALOG,
    )
    expect(randomPruned).toEqual({
      name: 'r',
      type: 'random_number',
      min: 0,
      max: 100,
      custom_note: 'keep',
    })
  })
})

describe('useDslParameterCatalog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    setCachedDslParameterCatalog(null)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    setCachedDslParameterCatalog(null)
    vi.clearAllMocks()
  })

  function Probe() {
    const { catalog, status, retry } = useDslParameterCatalog()
    return createElement(
      'div',
      null,
      createElement('span', { 'data-testid': 'status' }, status),
      createElement('span', { 'data-testid': 'fields' }, String(catalog.fields.length)),
      createElement('button', { type: 'button', onClick: retry }, 'Retry'),
    )
  }

  it('falls back cleanly and marks status failed when request rejects', async () => {
    mockedRequest.mockRejectedValue(new Error('offline'))

    await act(async () => {
      root.render(createElement(Probe))
    })

    expect(container.querySelector('[data-testid="status"]')?.textContent).toBe('failed')
    expect(container.querySelector('[data-testid="fields"]')?.textContent).toBe('30')
    expect(getCachedDslParameterCatalog()).toBeNull()

    mockedRequest.mockResolvedValue(FALLBACK_DSL_PARAMETER_CATALOG)
    await act(async () => {
      container.querySelector('button')?.click()
    })

    expect(container.querySelector('[data-testid="status"]')?.textContent).toBe('ready')
    expect(container.querySelector('[data-testid="fields"]')?.textContent).toBe('30')
    expect(getCachedDslParameterCatalog()).toEqual(FALLBACK_DSL_PARAMETER_CATALOG)
  })

  it('rejects malformed catalog payloads without caching and falls back cleanly', async () => {
    mockedRequest.mockResolvedValue({})

    await act(async () => {
      root.render(createElement(Probe))
    })

    expect(container.querySelector('[data-testid="status"]')?.textContent).toBe('failed')
    expect(container.querySelector('[data-testid="fields"]')?.textContent).toBe('30')
    expect(getCachedDslParameterCatalog()).toBeNull()
  })
})
