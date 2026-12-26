// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { RcaMappingDecision } from '../../types/rca'
import { rcaMappingsApi, rcaMetricKindsApi } from './rcaMappingsApi'

afterEach(() => { vi.unstubAllGlobals() })

function answer(...bodies: unknown[]) {
  const fetch = vi.fn(async () => new Response(JSON.stringify(bodies.shift() ?? {}), { status: 200, headers: { 'Content-Type': 'application/json' } }))
  vi.stubGlobal('fetch', fetch)
  return () => fetch.mock.calls.map(call => {
    const [address, init] = call as unknown as [string, RequestInit | undefined]
    const url = new URL(String(address), 'http://localhost')
    return { method: init?.method || 'GET', path: url.pathname, query: Object.fromEntries(url.searchParams), body: init?.body ? JSON.parse(String(init.body)) : undefined }
  })
}

const decision: RcaMappingDecision = { id: 'm1', name: 'cart', revision: 3, created_at: '', definition: { dependency: 'http:cart', node_id: 'service:cart', decision: 'rejected' } }

describe('root-cause mappings API', () => {
  it('reads every page of decisions', async () => {
    const calls = answer(Array.from({ length: 100 }, () => decision), [decision])
    expect(await rcaMappingsApi.list('p1')).toHaveLength(101)
    expect(calls().map(c => c.query.offset)).toEqual(['0', '100'])
  })

  it('leaves deleted decisions out, and still reads the page after them', async () => {
    const calls = answer([...Array.from({ length: 99 }, () => decision), { ...decision, id: 'gone', deleted: true }], [{ ...decision, deleted: true }, decision])
    const listed = await rcaMappingsApi.list('p1')
    expect(listed).toHaveLength(100)
    expect(listed.some(d => d.deleted)).toBe(false)
    expect(calls()).toHaveLength(2)
  })

  it('writes at the revision it read', async () => {
    const calls = answer()
    await rcaMappingsApi.update('p1', decision, { ...decision.definition, decision: 'approved' })
    await rcaMappingsApi.remove('p1', decision)
    const [update, remove] = calls()
    expect(update).toMatchObject({ method: 'PUT', query: { project_id: 'p1' }, body: { name: 'cart', revision: 3, definition: { decision: 'approved' } } })
    expect(update.path).toMatch(/\/analysis\/rca-mappings\/m1$/)
    expect(remove).toMatchObject({ method: 'DELETE', query: { project_id: 'p1', revision: '3' } })
  })

  it('asks a run again what its analysis answered', async () => {
    const calls = answer()
    const run = { test_id: 'run-1', analysis_id: 'a', gain: 1 }
    await rcaMappingsApi.analyzeAgain(run)
    await rcaMappingsApi.analyzeAgain({ ...run, baseline_test_id: 'run-0', browser_symptoms: true, enrich: true })
    expect(calls().map(c => c.body)).toEqual([{}, { baseline_test_id: 'run-0', browser_symptoms: true, enrich: true }])
  })

  it('keeps what metrics measure apart from the mappings', async () => {
    const calls = answer([])
    const definition = { source_id: 'prom', metric: 'busy', kind: 'pool', bound: 20 }
    await rcaMetricKindsApi.list('p1')
    await rcaMetricKindsApi.create('p1', 'busy of prom', definition)
    await rcaMetricKindsApi.update('p1', { id: 'k1', name: 'busy', revision: 2, created_at: '', definition }, { ...definition, kind: 'cpu' })
    expect(calls().map(c => `${c.method} ${c.path.replace(/^.*\/analysis\//, '')}`)).toEqual(['GET rca-metric-kinds', 'POST rca-metric-kinds', 'PUT rca-metric-kinds/k1'])
    expect(calls()[2].body).toEqual({ name: 'busy', revision: 2, definition: { ...definition, kind: 'cpu' } })
  })
})
