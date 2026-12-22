import { afterEach, describe, expect, it } from 'vitest'

import {
  actionContentTypeHeader,
  actionExecutionBlockers,
  actionRequiresReview,
  actionRowLabel,
  actionTypeSummary,
  headerListToCompatibilityMap,
  humanizeActionType,
  httpSequenceRequests,
  rawHttpSequenceRequest,
  setActionContentTypeHeader,
} from './scriptActionHelpers'
import { setCachedDslActionCatalog, type DslActionCatalog } from './dslActionCatalog'
import type { ScriptActionDefinition } from '../types/scripts'

function action(partial: Partial<ScriptActionDefinition>): ScriptActionDefinition {
  return { name: '', type: '', ...partial } as ScriptActionDefinition
}

const catalog: DslActionCatalog = {
  protocols: ['http'],
  common_fields: [],
  actions: [
    { type: 'source_transaction', protocols: ['*'], summary: 'Marks a transaction boundary.' },
    { type: 'GET', protocols: ['http'], summary: 'Sends an HTTP GET request.' },
  ],
}

afterEach(() => {
  setCachedDslActionCatalog(null)
})

describe('rawHttpSequenceRequest', () => {
  it('preserves unknown/vendor keys that the whitelisted view drops', () => {
    const seq = action({
      name: 'Seq',
      type: 'http_sequence',
      params: { requests: [{ name: 'r0', method: 'GET', target: '/0', lr_unmask: 'keep-me', vendor_extension: { a: 1 } }] },
    } as Partial<ScriptActionDefinition>)

    const raw = rawHttpSequenceRequest(seq, 0) as Record<string, unknown> | null
    expect(raw).not.toBeNull()
    expect(raw?.lr_unmask).toBe('keep-me')
    expect(raw?.vendor_extension).toEqual({ a: 1 })

    // The whitelisted view (used for display/counting) drops the unknown keys.
    const view = httpSequenceRequests(seq)[0] as unknown as Record<string, unknown>
    expect(view.lr_unmask).toBeUndefined()
    expect(view.vendor_extension).toBeUndefined()

    // Out-of-range and non-sequence inputs return null.
    expect(rawHttpSequenceRequest(seq, 5)).toBeNull()
    expect(rawHttpSequenceRequest(action({ type: 'GET' }), 0)).toBeNull()
  })
})

describe('HTTP request fidelity helpers', () => {
  it('retains ordered duplicate headers on sequence child requests', () => {
    const seq = action({
      name: 'Seq',
      type: 'http_sequence',
      params: {
        requests: [{
          name: 'r0',
          method: 'GET',
          target: '/0',
          header_list: [
            { name: 'X-Trace', value: 'first' },
            { name: 'x-trace', value: 'second' },
          ],
        }],
      },
    } as Partial<ScriptActionDefinition>)

    expect(httpSequenceRequests(seq)[0].header_list).toEqual([
      { name: 'X-Trace', value: 'first' },
      { name: 'x-trace', value: 'second' },
    ])
  })

  it('derives the compatibility map from the last case-insensitive occurrence', () => {
    expect(headerListToCompatibilityMap([
      { name: 'X-Trace', value: 'first' },
      { name: 'x-trace', value: 'second' },
      { name: 'X-Other', value: 'kept' },
      { name: ' ', value: 'ignored' },
    ], {
      'X-Trace': 'stale',
      'X-Map-Only': 'preserved',
    })).toEqual({
      'x-trace': 'second',
      'X-Other': 'kept',
      'X-Map-Only': 'preserved',
    })
  })

  it('uses disabled ordered rows to suppress stale compatibility-map values', () => {
    expect(headerListToCompatibilityMap([
      { name: 'x-trace', value: 'must-not-return', enabled: false },
      { name: 'X-Other', value: 'kept' },
    ], {
      'X-Trace': 'stale',
      'X-Map-Only': 'preserved',
    })).toEqual({
      'X-Other': 'kept',
      'X-Map-Only': 'preserved',
    })
  })

  it('preserves an earlier enabled header when followed by a disabled duplicate (Go ToMap parity)', () => {
    expect(headerListToCompatibilityMap([
      { name: 'Content-Type', value: 'application/json' },
      { name: 'content-type', value: 'text/plain', enabled: false },
      { name: 'X-Corr', value: 'abc' },
      { name: 'X-Corr', value: 'disabled-dup', enabled: false },
    ], {
      'Content-Type': 'stale',
      'X-Corr': 'stale',
    })).toEqual({
      'Content-Type': 'application/json',
      'X-Corr': 'abc',
    })
  })
})

describe('durable execution blockers', () => {
  it('normalizes singular and plural blocker metadata', () => {
    const blocked = action({
      metadata: {
        execution_blocker: ' import_missing_variables ',
        execution_blockers: ['import_review_required', 'import_missing_variables', 7],
      },
    })
    expect(actionExecutionBlockers(blocked)).toEqual([
      'import_missing_variables',
      'import_review_required',
    ])
    expect(actionRequiresReview(blocked)).toBe(true)
  })
})

describe('humanizeActionType', () => {
  it('title-cases and de-snakes the type', () => {
    expect(humanizeActionType('source_transaction')).toBe('Source transaction')
    expect(humanizeActionType('ws_send')).toBe('WS send')
  })

  it('leaves a single token as-is apart from capitalization', () => {
    expect(humanizeActionType('GET')).toBe('GET')
  })

  it('falls back to "Action" for an empty type', () => {
    expect(humanizeActionType('')).toBe('Action')
  })
})

describe('actionRowLabel', () => {
  it('uses the author-given name when present', () => {
    expect(actionRowLabel(action({ name: 'Login', type: 'POST' }))).toBe('Login')
  })

  it('humanizes the type instead of showing a blank/Unnamed label', () => {
    expect(actionRowLabel(action({ name: '', type: 'source_transaction' }))).toBe('Source transaction')
    expect(actionRowLabel(action({ name: '   ', type: 'ws_send' }))).toBe('WS send')
  })
})

describe('actionTypeSummary', () => {
  it('returns the catalog summary when the catalog is loaded', () => {
    expect(actionTypeSummary(action({ type: 'source_transaction' }), catalog)).toBe('Marks a transaction boundary.')
  })

  it('reads the module-cached catalog when none is passed explicitly', () => {
    setCachedDslActionCatalog(catalog)
    expect(actionTypeSummary(action({ type: 'GET' }))).toBe('Sends an HTTP GET request.')
  })

  it('falls back to a humanized type when the type is not in the catalog', () => {
    expect(actionTypeSummary(action({ type: 'mystery_step' }), catalog)).toBe('Mystery step')
  })

  it('falls back when the catalog has not loaded', () => {
    expect(actionTypeSummary(action({ type: 'source_transaction' }), null)).toBe('Source transaction')
  })
})

describe('Content-Type header helpers', () => {
  it('reads the last enabled header_list Content-Type entry', () => {
    expect(actionContentTypeHeader(action({
      header_list: [
        { name: 'Accept', value: 'application/json' },
        { name: 'content-type', value: ' text/plain ' },
        { name: 'Content-Type', value: 'application/json' },
      ],
      headers: { 'Content-Type': 'text/xml' },
    }))).toBe('application/json')
  })

  it('returns empty when a disabled header_list Content-Type shadows action.headers', () => {
    expect(actionContentTypeHeader(action({
      header_list: [
        { name: 'Content-Type', value: 'text/plain', enabled: false },
      ],
      headers: { 'Content-Type': 'application/json' },
    }))).toBe('')
  })

  it('falls back to case-insensitive action.headers when header_list omits Content-Type', () => {
    expect(actionContentTypeHeader(action({
      header_list: [{ name: 'Accept', value: '*/*' }],
      headers: { 'content-type': ' application/xml ' },
    }))).toBe('application/xml')
  })

  it('normalizes case-variant Content-Type keys in action.headers so reads match writes', () => {
    const updated = setActionContentTypeHeader(action({
      headers: { 'content-type': 'text/plain', 'Content-Type': 'text/xml', Accept: 'application/json' },
    }), 'application/json')
    expect(updated.headers).toEqual({
      Accept: 'application/json',
      'Content-Type': 'application/json',
    })
    expect(actionContentTypeHeader(updated)).toBe('application/json')
  })

  it('re-enables a disabled header_list Content-Type entry and syncs headers map', () => {
    const updated = setActionContentTypeHeader(action({
      header_list: [{ name: 'content-type', value: 'text/plain', enabled: false }],
      headers: { Accept: '*/*', 'CONTENT-TYPE': 'text/xml' },
    }), 'application/json')
    expect(updated.header_list).toEqual([{ name: 'content-type', value: 'application/json', enabled: true }])
    expect(updated.headers).toEqual({ Accept: '*/*', 'content-type': 'application/json' })
    expect(actionContentTypeHeader(updated)).toBe('application/json')
  })

  it('updates the active Content-Type instead of re-enabling a trailing disabled duplicate, and disables extra active duplicates', () => {
    const updatedAfterDisabled = setActionContentTypeHeader(action({
      header_list: [
        { name: 'Content-Type', value: 'text/plain' },
        { name: 'content-type', value: 'text/xml', enabled: false },
      ],
      headers: { 'Content-Type': 'text/plain' },
    }), 'application/json')
    expect(updatedAfterDisabled.header_list).toEqual([
      { name: 'Content-Type', value: 'application/json' },
      { name: 'content-type', value: 'text/xml', enabled: false },
    ])
    expect(updatedAfterDisabled.headers).toEqual({ 'Content-Type': 'application/json' })
    expect(actionContentTypeHeader(updatedAfterDisabled)).toBe('application/json')

    const updatedDuplicateEnabled = setActionContentTypeHeader(action({
      header_list: [
        { name: 'Content-Type', value: 'text/plain' },
        { name: 'content-type', value: 'text/xml' },
      ],
    }), 'application/json')
    expect(updatedDuplicateEnabled.header_list).toEqual([
      { name: 'Content-Type', value: 'text/plain', enabled: false },
      { name: 'content-type', value: 'application/json' },
    ])
    expect(updatedDuplicateEnabled.headers).toEqual({ 'content-type': 'application/json' })
    expect(actionContentTypeHeader(updatedDuplicateEnabled)).toBe('application/json')
  })
})
