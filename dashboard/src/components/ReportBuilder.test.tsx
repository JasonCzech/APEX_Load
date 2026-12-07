// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport, RunArchiveSLARow } from '../types'
import ReportBuilder from './ReportBuilder'
import { clearReportDraftsForTest, readReportDraft } from './runReport/blocks/draftStore'
import { kpiScorecardBlock } from './runReport/blocks/kpiScorecard'
import { timelineBlock } from './runReport/blocks/timeline'
import type { BlockContext, ComposeRequest, ReportDefinition } from './runReport/blocks/types'
import type { ReportKpi } from './runReport/runReportModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const api = vi.hoisted(() => ({
  apiFetch: vi.fn(),
  request: vi.fn(),
  confirm: vi.fn(async () => true),
}))

vi.mock('../hooks/apiClient', async importOriginal => ({
  ...await importOriginal<typeof import('../hooks/apiClient')>(),
  apiFetch: api.apiFetch,
  request: api.request,
}))

vi.mock('./ux/confirmAction', () => ({ confirmAction: api.confirm }))

const files = vi.hoisted(() => ({ saved: [] as string[] }))
vi.mock('../utils/fileUtils', async importOriginal => ({
  ...await importOriginal<typeof import('../utils/fileUtils')>(),
  downloadBlob: vi.fn(async (_blob: Blob, filename: string) => { files.saved.push(filename); return 'saved' as const }),
}))

const executive: ReportDefinition = {
  schema_version: 1,
  id: 'builtin:executive',
  name: 'Executive',
  base_profile: 'executive',
  population: '',
  blocks: [{ id: 'b1', block: 'section.executive_overview' }, { id: 'b2', block: 'section.verdict' }],
}

const kpis: ReportKpi[] = [{ id: 'p95', label: 'P95 response time', value: '987 ms', tone: 'danger', sparkline: [] }]
const rows: RunArchiveSLARow[] = [{ name: 'Checkout', volume: 100, p95_ms: 750, sla_ms: 700, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail' }]

const context = (): BlockContext => ({
  testId: 'run-1',
  report: {} as RunArchiveReport,
  history: [],
  kpis,
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'Europe/Berlin',
  comparisonId: 'cmp-1',
  scoreboard: { rows },
})

const liveBlocks = [{ block: 'card.kpi_scorecard' }, { block: 'card.sla_scoreboard', view: { sort: { key: 'p95', dir: 'asc' }, result: 'fail', graphs: ['vusers'] } }]

/** The last request body posted to the compose route. */
function lastCompose(): { url: string; body: ComposeRequest } {
  const calls = api.apiFetch.mock.calls
  const [url, init] = calls[calls.length - 1] as [string, RequestInit]
  return { url, body: JSON.parse(String(init.body)) as ComposeRequest }
}

function setValue(element: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement, value: string) {
  const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
  element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
}

describe('ReportBuilder', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    api.request.mockResolvedValue({ definitions: [executive], catalog_version: 'abc' })
    api.apiFetch.mockResolvedValue(new Response('<html><body>composed</body></html>', { status: 200, headers: { 'Content-Type': 'text/html' } }))
    api.confirm.mockResolvedValue(true)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    clearReportDraftsForTest()
    files.saved = []
    vi.restoreAllMocks()
    api.apiFetch.mockReset()
    api.request.mockReset()
  })

  const open = async () => {
    await act(async () => root.render(
      <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" sectionLabel="Performance" liveBlocks={liveBlocks} getContext={context} onClose={() => undefined} />,
    ))
  }
  const dialog = () => document.querySelector<HTMLElement>('[data-testid="report-builder"]')!
  const buttonNamed = (name: string) => [...dialog().querySelectorAll('button')].find(button => button.getAttribute('aria-label') === name || button.textContent === name)!
  const trayNames = () => [...dialog().querySelectorAll('.rb-tray-name strong')].map(node => node.textContent)
  const preview = async () => {
    await act(async () => buttonNamed('Preview').click())
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
  }

  it('starts from what the section shows, and reorder, hide and note change the posted definition', async () => {
    await open()
    expect(trayNames()).toEqual(['KPI scorecard', 'SLA scoreboard'])
    expect(api.request).toHaveBeenCalledWith('/reports/definitions?project_id=proj-1', expect.anything())
    await act(async () => buttonNamed('Move SLA scoreboard up').click())
    expect(trayNames()).toEqual(['SLA scoreboard', 'KPI scorecard'])
    const items = [...dialog().querySelectorAll<HTMLLIElement>('.rb-tray-item')]
    await act(async () => items[1].querySelector<HTMLInputElement>('input[type="checkbox"]')!.click())
    await act(async () => setValue(items[0].querySelector('textarea')!, 'Checkout breached under peak load.'))
    await preview()
    const { url, body } = lastCompose()
    expect(url).toBe('/tests/run-1/report/compose?format=html&comparison_id=cmp-1')
    expect(body.time_zone).toBe('Europe/Berlin')
    expect(body.definition).toMatchObject({ id: '', base_profile: 'engineer', population: 'transaction', name: 'Engineer' })
    expect(body.definition.blocks).toEqual([
      { id: 'b2', block: 'card.sla_scoreboard', note: 'Checkout breached under peak load.', view: { sort: { key: 'p95', dir: 'asc' }, filter: 'fail' } },
      { id: 'b1', block: 'card.kpi_scorecard', hidden: true },
    ])
    // A hidden block is not captured.
    expect(body.snapshots?.map(snapshot => snapshot.ref)).toEqual(['b2'])
    expect(body.snapshots?.[0].scope).toMatch(/^Fail only/)
    expect(dialog().querySelector('iframe')?.getAttribute('srcdoc')).toContain('composed')
    expect(dialog().querySelector('iframe')?.getAttribute('sandbox')).toBe('allow-same-origin')
  })

  it('replaces the blocks with a template only after confirmation', async () => {
    await open()
    const select = dialog().querySelector<HTMLSelectElement>('select')!
    api.confirm.mockResolvedValueOnce(false)
    await act(async () => setValue(select, 'builtin:executive'))
    expect(api.confirm).toHaveBeenCalledTimes(1)
    expect(trayNames()).toEqual(['KPI scorecard', 'SLA scoreboard'])
    await act(async () => setValue(select, 'builtin:executive'))
    expect(trayNames()).toEqual(['Executive summary', 'Acceptance assessment'])
    expect(readReportDraft('run-1')?.base_profile).toBe('executive')
    // A server-only block takes no title or note.
    expect(dialog().querySelectorAll('.rb-tray-item')[1].querySelector('textarea')).toBeNull()
  })

  it('flags a block that fails to capture and composes it from its server section', async () => {
    vi.spyOn(kpiScorecardBlock, 'snapshot').mockRejectedValueOnce(new Error('The KPI tiles were not ready.'))
    await open()
    await preview()
    const { body } = lastCompose()
    expect(body.snapshots?.map(snapshot => snapshot.ref)).toEqual(['b2'])
    expect(dialog().querySelector('.rb-tray-flag')?.textContent).toBe('Not captured: The KPI tiles were not ready. The report uses its server section.')
    expect(dialog().querySelector('.rb-status')?.textContent).toMatch(/1 block uses the server section/)
  })

  it('explains a compose already in flight and offers it again after the wait', async () => {
    api.apiFetch.mockResolvedValueOnce(new Response(JSON.stringify({ error: 'you already have a report being composed; retry when it finishes' }), { status: 429, headers: { 'Retry-After': '1' } }))
    await open()
    await preview()
    expect(dialog().querySelector('[role="alert"]')?.textContent).toMatch(/Another report is being composed for you right now\. Try again in about 1 seconds/)
    expect(buttonNamed('Try again (waiting…)').disabled).toBe(true)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 1100)) })
    await act(async () => buttonNamed('Try again').click())
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(api.apiFetch).toHaveBeenCalledTimes(2)
    expect(dialog().querySelector('iframe')?.getAttribute('srcdoc')).toContain('composed')
  })

  it('downloads under the server\'s file name', async () => {
    api.apiFetch.mockResolvedValueOnce(new Response('%PDF', { status: 200, headers: { 'Content-Disposition': 'attachment; filename="apexload-archive-report-run-1-engineer.pdf"' } }))
    await open()
    await act(async () => buttonNamed('Download PDF').click())
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(files.saved).toEqual(['apexload-archive-report-run-1-engineer.pdf'])
  })

  it.each([
    ['fails to load', async () => { throw new Error('chunk failed to load') }, /Not captured: the card could not be loaded \(chunk failed to load\)/],
    ['throws while it draws', async () => ({ default: () => { throw new Error('render broke') } }), /Not captured: the card could not be drawn \(render broke\)/],
  ])('flags a card whose stage %s, and still composes', async (_case, loadStage, flag) => {
    const original = timelineBlock.loadStage
    timelineBlock.loadStage = loadStage as typeof timelineBlock.loadStage
    try {
      await act(async () => root.render(
        <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" sectionLabel="Performance" liveBlocks={[{ block: 'card.timeline' }, { block: 'card.kpi_scorecard' }]} getContext={() => ({ ...context(), history: [{ time: '00:00', timestampMs: 1, vusers: 1 } as never] })} onClose={() => undefined} />,
      ))
      await act(async () => buttonNamed('Preview').click())
      for (let attempt = 0; attempt < 50 && api.apiFetch.mock.calls.length === 0; attempt++) {
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)) })
      }
      expect(lastCompose().body.snapshots?.map(snapshot => snapshot.ref)).toEqual(['b2'])
      expect(dialog().querySelector('.rb-tray-flag')?.textContent).toMatch(flag)
      expect(document.querySelector('[data-testid="report-block-stage"]')).toBeNull()
    } finally {
      timelineBlock.loadStage = original
    }
  })

  it('stops a capture that outlives its stage timeout', async () => {
    const globals = globalThis as { __APEXLOAD_STAGE_TIMEOUT_MS__?: number }
    globals.__APEXLOAD_STAGE_TIMEOUT_MS__ = 150
    const original = timelineBlock.loadStage
    // A Stage that loads at once and draws nothing, so the snapshot (which never settles) is what times out.
    timelineBlock.loadStage = (async () => ({ default: () => null })) as typeof timelineBlock.loadStage
    let seen: AbortSignal | undefined
    vi.spyOn(timelineBlock, 'snapshot').mockImplementation((_ctx, _view, _host, options) => {
      seen = options?.signal
      return new Promise(() => undefined)
    })
    try {
      await act(async () => root.render(
        <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" sectionLabel="Performance" liveBlocks={[{ block: 'card.timeline' }, { block: 'card.kpi_scorecard' }]} getContext={() => ({ ...context(), history: [{ time: '00:00', timestampMs: 1, vusers: 1 } as never] })} onClose={() => undefined} />,
      ))
      await act(async () => buttonNamed('Preview').click())
      for (let attempt = 0; attempt < 50 && api.apiFetch.mock.calls.length === 0; attempt++) {
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)) })
      }
      expect(seen?.aborted).toBe(true)
      expect(dialog().querySelector('.rb-tray-flag')?.textContent).toMatch(/did not finish drawing in time/)
      expect(lastCompose().body.snapshots?.map(snapshot => snapshot.ref)).toEqual(['b2'])
    } finally {
      delete globals.__APEXLOAD_STAGE_TIMEOUT_MS__
      timelineBlock.loadStage = original
    }
  })

  it('keeps focus in the block it moved and announces the move', async () => {
    await open()
    await act(async () => buttonNamed('Move SLA scoreboard up').click())
    // At the top, "up" is disabled: focus stays on the block's "down".
    expect(document.activeElement?.getAttribute('aria-label')).toBe('Move SLA scoreboard down')
    expect(dialog().querySelector('.rb-side [role="status"]')?.textContent).toBe('SLA scoreboard moved to position 1 of 2.')
    await act(async () => buttonNamed('Remove SLA scoreboard').click())
    expect(document.activeElement?.getAttribute('aria-label')).toBe('Remove KPI scorecard')
    expect(dialog().querySelector('.rb-side [role="status"]')?.textContent).toBe('SLA scoreboard removed. 1 block left.')
  })
})
