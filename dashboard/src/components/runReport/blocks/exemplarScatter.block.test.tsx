// @vitest-environment jsdom

import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ExemplarPage, LinkedExemplar } from '../../../types/rca'
import { mount, unmountAll } from '../charts/__fixtures__/mount'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { exemplarScatterBlock, exemplarScatterQuery, snapshotExemplarScatter } from './exemplarScatter'
import ExemplarScatterStage from './ExemplarScatterStage'
import { context, RUN_START } from './timeErrorsTestFixtures'

const mocks = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => ({ getTestArchiveExemplars: mocks.get }) }))

function exemplar(index: number, overrides: Partial<LinkedExemplar> = {}): LinkedExemplar {
  const timestamp = new Date(RUN_START + 10_000 + index * 1000).toISOString()
  return {
    population: 'transaction', name: 'Checkout', interval_start: timestamp, interval_end: timestamp,
    reason: index === 0 ? 'error' : 'slowest_success', trace_id: `trace-${index}`, duration_ms: 500 + index, success: index !== 0, timestamp, links: [], ...overrides,
  }
}

const page = (exemplars: LinkedExemplar[], total = exemplars.length): ExemplarPage => ({ exemplars, total, sort: 'duration_desc' })

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '', png_b64: 'iVBORw0KGgo=', width: 640, height: 220, pngWidth: 1280, pngHeight: 440,
}))

const settle = async () => {
  await act(async () => { await Promise.resolve(); await Promise.resolve() })
}

beforeEach(() => {
  mocks.get.mockReset()
  fakeCapture.mockClear()
})
afterEach(unmountAll)

describe('exemplar scatter block', () => {
  it('draws the card on the stage with the view\'s window and transaction, and tables the first 50 samples', async () => {
    const samples = Array.from({ length: 60 }, (_, index) => exemplar(index))
    mocks.get.mockResolvedValue(page(samples))
    const ctx = context({}, { api: { getTestArchiveExemplars: mocks.get }, goalConfig: { p95_latency_ms: 800 } as never })
    const view = { from: 5_000, to: 120_000, name: 'Checkout' }
    const host = await mount(<ExemplarScatterStage ctx={ctx} view={view} />)
    await settle()
    const snapshot = await snapshotExemplarScatter(ctx, view, host, { capture: fakeCapture })
    // The stage and the snapshot ask for the same scope the page would.
    const query = { population: 'transaction', name: 'Checkout', from: new Date(RUN_START + 5_000).toISOString(), to: new Date(RUN_START + 120_000).toISOString(), sort: 'duration_desc', limit: 1000, offset: 0 }
    expect(mocks.get).toHaveBeenCalledTimes(2)
    for (const call of mocks.get.mock.calls) expect(call.slice(0, 2)).toEqual(['run-1', query])
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].alt).toMatch(/^Slow and failed samples: 60 samples over time.*Markers: Slowest, Error\.$/)
    const table = snapshot.tables?.[0]
    expect(table?.columns.map(column => column.label)).toEqual(['Time', 'Transaction', 'Kept because', 'Response time', 'Trace ID'])
    expect(table?.rows).toHaveLength(50)
    expect(table?.rows[0]).toEqual(['1:09', 'Checkout', 'Slowest', '559 ms', 'trace-59'])
    expect(snapshot.scope).toBe('Window 0:00:05–0:02:00 from run start · Transaction: Checkout · first 50 of 60 samples, slowest first')
  })

  it('asks for the Filters rail\'s selection, VUsers range and groups, as the page hands them to the card', async () => {
    mocks.get.mockResolvedValue(page([exemplar(1), exemplar(2, { name: 'Login' })]))
    const filters = {
      selected: ['Checkout', 'Login'],
      all: ['Checkout', 'Login', 'Search'],
      groups: ['Buyers'],
      allGroups: ['Buyers', 'Browsers'],
      groupsOf: () => ['Other'],
      displayName: (name: string) => name,
      vusersMin: 10,
      vusersMax: 40,
    }
    const ctx = context({}, { api: { getTestArchiveExemplars: mocks.get }, filters })
    // The page: no Events filter name, so the card gets the rail's selection.
    const view = exemplarScatterBlock.pickView({ tx: ['Checkout', 'Login'], names: ['Checkout', 'Login'] })
    expect(view).toEqual({ names: ['Checkout', 'Login'] })
    const host = await mount(<ExemplarScatterStage ctx={ctx} view={view} />)
    await settle()
    const snapshot = await snapshotExemplarScatter(ctx, view, host, { capture: fakeCapture })
    const query = { population: 'transaction', names: ['Checkout', 'Login'], vusers_min: 10, vusers_max: 40, vuser_group: ['Buyers'], sort: 'duration_desc', limit: 1000, offset: 0 }
    expect(mocks.get).toHaveBeenCalledTimes(2)
    for (const call of mocks.get.mock.calls) expect(call.slice(0, 2)).toEqual(['run-1', query])
    expect(snapshot.scope).toBe('Selected transactions: Checkout, Login · VUsers 10–40 · VUser groups: Buyers · 2 samples, slowest first')
    expect(exemplarScatterBlock.toDefinitionView(view)).toEqual({ transactions: ['Checkout', 'Login'] })
    expect(exemplarScatterBlock.fromDefinitionView({ transactions: ['Checkout', 'Login'] })).toEqual(view)
  })

  it('says when the run kept no exemplars, without failing the block', async () => {
    mocks.get.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    const ctx = context({}, { api: { getTestArchiveExemplars: mocks.get } })
    const snapshot = await snapshotExemplarScatter(ctx, {}, null)
    expect(snapshot.facts?.[0].value).toBe('Exemplars were not captured for this run.')
    expect(snapshot.scope).toBe('Whole run · All transactions')
  })

  it('maps the page window and name to the definition and back', () => {
    const page = { graphs: ['vusers'], tx: ['Other'], from: 1000, to: 5000, name: 'Checkout' }
    const view = exemplarScatterBlock.pickView(page)
    expect(view).toEqual({ from: 1000, to: 5000, name: 'Checkout' })
    const definition = exemplarScatterBlock.toDefinitionView(view)
    expect(definition).toEqual({ window: { mode: 'absolute', from_ms: 1000, to_ms: 5000 }, transactions: ['Checkout'] })
    expect(exemplarScatterBlock.fromDefinitionView(definition)).toEqual(view)
    expect(exemplarScatterBlock.toDefinitionView({})).toBeUndefined()
    // A population of 'unknown' leaves the route's population open, as the card does.
    expect(exemplarScatterQuery(context({}, { population: 'unknown' }), {}).population).toBeUndefined()
    expect(exemplarScatterBlock.available(context(null))).toBe(false)
  })
})
