// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../hooks/apiClient'
import type { RunArchiveReport, RunArchiveSLARow } from '../types'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import ReportBuilder from './ReportBuilder'
import { clearReportDraftsForTest, DRAFT_SAVE_DELAY_MS, readReportDraft, type ReportDraft } from './runReport/blocks/draftStore'
import { kpiScorecardBlock } from './runReport/blocks/kpiScorecard'
import { timelineBlock } from './runReport/blocks/timeline'
import type { BlockContext, ComposeRequest, ReportDefinition, ReportTemplate } from './runReport/blocks/types'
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

/** The annotations routes behind useApi (the commentary, EX6.2). */
const annotationsApi = vi.hoisted(() => ({
  getTestReportAnnotations: vi.fn(),
  saveTestReportAnnotations: vi.fn(),
  saveTestReportVerdict: vi.fn(),
  listTestNotes: vi.fn(),
}))
vi.mock('../hooks/useApi', () => ({ useApi: () => annotationsApi }))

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

/** What the fake controller holds: the run's draft and the project's templates. */
const server = {
  draft: { definition: null as ReportDraft | null, revision: 0 },
  templates: [] as ReportTemplate[],
  /** The next draft save answers 409. */
  draftConflict: false,
  /** The next template update answers 409. */
  templateConflict: false,
}

const savedTemplate = (definition: ReportDefinition, revision = 1): ReportTemplate => ({
  definition, project_id: 'proj-1', revision, created_at: '2026-12-06T10:00:00Z', updated_at: '2026-12-06T10:00:00Z',
})

/** The fake routes behind `request`. */
async function fakeRequest(url: string, init?: RequestInit): Promise<unknown> {
  const method = init?.method ?? 'GET'
  const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined
  if (url.startsWith('/reports/definitions/') && method === 'PUT') {
    if (server.templateConflict) {
      server.templateConflict = false
      throw new ApiError('the report template was changed since it was loaded; reload it and try again', 409)
    }
    const id = decodeURIComponent(url.split('/')[3].split('?')[0])
    const current = server.templates.find(item => item.definition.id === id)!
    const next = savedTemplate({ ...(body!.definition as ReportDefinition), id }, current.revision + 1)
    server.templates = server.templates.map(item => item.definition.id === id ? next : item)
    return next
  }
  if (url.startsWith('/reports/definitions/') && method === 'DELETE') {
    const id = decodeURIComponent(url.split('/')[3].split('?')[0])
    const current = server.templates.find(item => item.definition.id === id)
    if (!current) throw new ApiError('report template not found', 404)
    if (!url.endsWith(`revision=${current.revision}`)) throw new ApiError('the report template was changed since it was loaded', 409)
    server.templates = server.templates.filter(item => item.definition.id !== id)
    return { deleted: id }
  }
  if (url.startsWith('/reports/definitions') && method === 'POST') {
    const created = savedTemplate({ ...(body as unknown as ReportDefinition), id: `tmpl-${server.templates.length + 1}` })
    server.templates.push(created)
    return created
  }
  if (url.startsWith('/reports/definitions')) return { definitions: [executive], templates: server.templates, template_limit: 50, catalog_version: 'abc' }
  if (url.endsWith('/report/draft') && method === 'PUT') {
    if (server.draftConflict) {
      server.draftConflict = false
      throw new ApiError('the report draft was changed elsewhere since it was loaded', 409)
    }
    if (body!.expected_revision !== server.draft.revision) throw new ApiError('the report draft was changed elsewhere since it was loaded', 409)
    server.draft = { definition: body!.definition as ReportDraft, revision: server.draft.revision + 1 }
    return { ...server.draft, updated_by: 'analyst' }
  }
  if (url.endsWith('/report/draft')) return server.draft
  if (url === '/tests/run-1/publish/confluence' && method === 'GET') {
    return {
      connections: [{ id: 'dc-1', project_id: 'proj-1', name: 'Azure DC 8.5', enabled: true, deployment_type: 'data_center', site_url: '', auth_mode: 'bearer_pat', email: '', space_id: '', parent_page_id: '', has_token: false, auto_publish: false, status: 'connected', created_at: '', updated_at: '' }],
      publications: [],
    }
  }
  if (url.startsWith('/tests/run-1/report/publish/confluence') && method === 'POST') {
    return {
      publication: {
        test_id: 'run-1',
        project_id: 'proj-1',
        connection_id: String(body?.connection_id || 'dc-1'),
        page_id: '200',
        page_url: 'https://wiki.azure.contoso.com/confluence/pages/viewpage.action?pageId=200',
        status: 'complete',
        attempts: 1,
        created_at: '',
        updated_at: '',
      },
    }
  }
  throw new Error(`unexpected request ${method} ${url}`)
}

const tick = (ms = 0) => act(async () => { await new Promise(resolve => setTimeout(resolve, ms)) })

/** The last request body posted to the compose route. */
/** The apiFetch calls to the compose route (draft saves go through apiFetch too). */
const composeCalls = () => api.apiFetch.mock.calls.filter(([url]) => String(url).includes('/report/compose'))

/** The apiFetch draft saves. */
const draftPuts = () => api.apiFetch.mock.calls.filter(([url, init]) => String(url).endsWith('/report/draft') && (init as RequestInit | undefined)?.method === 'PUT')

/** Draft saves through apiFetch reach the fake routes; anything else is the compose default. */
async function fakeApiFetch(url: string, init?: RequestInit): Promise<Response> {
  if (String(url).endsWith('/report/draft')) {
    try {
      return new Response(JSON.stringify(await fakeRequest(url, init)), { status: 200, headers: { 'Content-Type': 'application/json' } })
    } catch (error) {
      const status = error instanceof ApiError ? error.status : 500
      return new Response(JSON.stringify({ error: (error as Error).message }), { status, headers: { 'Content-Type': 'application/json' } })
    }
  }
  return new Response('<html><body>composed</body></html>', { status: 200, headers: { 'Content-Type': 'text/html' } })
}

function lastCompose(): { url: string; body: ComposeRequest } {
  const calls = composeCalls()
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
    server.draft = { definition: null, revision: 0 }
    server.templates = []
    server.draftConflict = false
    server.templateConflict = false
    api.request.mockImplementation(fakeRequest)
    api.apiFetch.mockImplementation(fakeApiFetch)
    api.confirm.mockResolvedValue(true)
    annotationsApi.getTestReportAnnotations.mockImplementation(async (_id: string, profile: string) => ({ sections: [], annotations: { test_id: 'run-1', profile, title: '', prepared_by: '', executive_narrative: '', section_comments: {}, findings: [], updated_at: '', updated_by: '' } }))
    annotationsApi.listTestNotes.mockResolvedValue({ test_id: 'run-1', notes: [] })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    clearReportDraftsForTest()
    files.saved = []
    vi.restoreAllMocks()
    api.apiFetch.mockReset()
    api.request.mockReset()
    annotationsApi.getTestReportAnnotations.mockReset()
    annotationsApi.saveTestReportAnnotations.mockReset()
    annotationsApi.saveTestReportVerdict.mockReset()
    annotationsApi.listTestNotes.mockReset()
  })

  const open = async (options: { canSave?: boolean; live?: typeof liveBlocks; getContext?: () => BlockContext } = {}) => {
    await act(async () => root.render(
      <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" sectionLabel="Performance" liveBlocks={options.live ?? liveBlocks} getContext={options.getContext ?? context} canSave={options.canSave ?? true} onClose={() => undefined} />,
    ))
    await tick()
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
    expect(api.request).toHaveBeenCalledWith('/tests/run-1/report/draft', expect.anything())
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
    // Print needs modals; the composed document never runs scripts.
    expect(dialog().querySelector('iframe')?.getAttribute('sandbox')).toBe('allow-same-origin allow-modals')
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
    // A server-only block takes no title or note (its commentary is edited beside it, EX6.2).
    expect(dialog().querySelectorAll('.rb-tray-item')[1].querySelector('.rb-tray-text')).toBeNull()
    expect(dialog().querySelectorAll('.rb-tray-item')[1].querySelector('.rb-tray-fixed')).not.toBeNull()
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

  it('reuses one capture per block across composes, and captures again when a memoized input is replaced', async () => {
    const capture = vi.spyOn(kpiScorecardBlock, 'snapshot')
    // The page's context: the same memoized report and histories on every render.
    const stable = context()
    let ctx = stable
    await open({ getContext: () => ({ ...ctx }) })
    await preview()
    await preview()
    expect(composeCalls()).toHaveLength(2)
    expect(capture).toHaveBeenCalledTimes(1)
    expect(lastCompose().body.snapshots?.map(snapshot => snapshot.ref)).toEqual(['b1', 'b2'])
    // Resource history arrives: a new history array of the same length.
    ctx = { ...stable, history: [] }
    await preview()
    expect(capture).toHaveBeenCalledTimes(2)
    // One entry per block id: the replaced capture is gone, so going back captures again.
    ctx = stable
    await preview()
    expect(capture).toHaveBeenCalledTimes(3)
    expect(lastCompose().body.snapshots?.map(snapshot => snapshot.ref)).toEqual(['b1', 'b2'])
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
    expect(composeCalls()).toHaveLength(2)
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
        <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" sectionLabel="Performance" liveBlocks={[{ block: 'card.timeline' }, { block: 'card.kpi_scorecard' }]} getContext={() => ({ ...context(), history: [{ time: '00:00', timestampMs: 1, vusers: 1 } as never] })} canSave onClose={() => undefined} />,
      ))
      await act(async () => buttonNamed('Preview').click())
      for (let attempt = 0; attempt < 50 && composeCalls().length === 0; attempt++) {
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
        <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" sectionLabel="Performance" liveBlocks={[{ block: 'card.timeline' }, { block: 'card.kpi_scorecard' }]} getContext={() => ({ ...context(), history: [{ time: '00:00', timestampMs: 1, vusers: 1 } as never] })} canSave onClose={() => undefined} />,
      ))
      await act(async () => buttonNamed('Preview').click())
      for (let attempt = 0; attempt < 50 && composeCalls().length === 0; attempt++) {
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
    expect(dialog().querySelector('.rb-side .sr-only[role="status"]')?.textContent).toBe('SLA scoreboard moved to position 1 of 2.')
    await act(async () => buttonNamed('Remove SLA scoreboard').click())
    expect(document.activeElement?.getAttribute('aria-label')).toBe('Remove KPI scorecard')
    expect(dialog().querySelector('.rb-side .sr-only[role="status"]')?.textContent).toBe('SLA scoreboard removed. 1 block left.')
  })
  it('saves the draft after a pause, with the revision it holds', async () => {
    await open()
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toBe('Saving…')
    await tick(DRAFT_SAVE_DELAY_MS + 50)
    expect(server.draft.revision).toBe(1)
    expect(server.draft.definition?.blocks.map(block => block.block)).toEqual(['card.kpi_scorecard', 'card.sla_scoreboard'])
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toBe('Saved · last saved by analyst')
    await act(async () => buttonNamed('Move SLA scoreboard up').click())
    await tick(DRAFT_SAVE_DELAY_MS + 50)
    const puts = draftPuts()
    expect(puts).toHaveLength(2)
    expect(JSON.parse(String((puts[1][1] as RequestInit).body)).expected_revision).toBe(1)
    expect(server.draft.definition?.blocks.map(block => block.block)).toEqual(['card.sla_scoreboard', 'card.kpi_scorecard'])
  })

  it('opens on the stored draft instead of the section', async () => {
    server.draft = { definition: { name: 'Shared', base_profile: 'executive', blocks: [{ id: 'b1', block: 'section.verdict' }] }, revision: 4 }
    await open()
    expect(trayNames()).toEqual(['Acceptance assessment'])
    expect(readReportDraft('run-1')?.base_profile).toBe('executive')
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toBe('Saved')
  })

  it('offers reload or overwrite when the draft changed elsewhere', async () => {
    server.draftConflict = true
    await open()
    await tick(DRAFT_SAVE_DELAY_MS + 50)
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toMatch(/^Changed elsewhere — reload/)
    // Someone else's draft is stored; reloading replaces this one with it.
    server.draft = { definition: { name: 'Theirs', base_profile: 'engineer', blocks: [{ id: 'b1', block: 'section.errors', note: 'Theirs.' }] }, revision: 3 }
    await act(async () => buttonNamed('Reload draft').click())
    await tick()
    expect(api.confirm).toHaveBeenCalled()
    expect(trayNames()).toEqual(['Error patterns'])
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toBe('Saved')
    // A conflict again: overwrite saves this draft at the stored revision.
    server.draftConflict = true
    await act(async () => buttonNamed('Remove Error patterns').click())
    await tick(DRAFT_SAVE_DELAY_MS + 50)
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toMatch(/^Changed elsewhere/)
    await act(async () => buttonNamed('Overwrite with mine').click())
    await tick()
    expect(server.draft.revision).toBe(4)
    expect(server.draft.definition?.blocks).toEqual([])
  })

  it('saves the report as a template with relative windows, and updates it at its revision', async () => {
    const history = [{ time: '00:00', timestampMs: 1, vusers: 1 } as never]
    await open({ live: [{ block: 'card.timeline', view: { from: 1000, to: 5000 } }] as never, getContext: () => ({ ...context(), history }) })
    await act(async () => buttonNamed('Save as template').click())
    const name = dialog().querySelector<HTMLInputElement>('.rb-template-form input')!
    await act(async () => setValue(name, 'Release review'))
    await act(async () => buttonNamed('Save template').click())
    await tick()
    expect(server.templates).toHaveLength(1)
    const saved = server.templates[0].definition
    expect(saved).toMatchObject({ name: 'Release review', base_profile: 'engineer', population: 'transaction' })
    expect(saved.blocks[0]).toMatchObject({ block: 'card.timeline', view: { window: { mode: 'full' } } })
    expect(dialog().textContent).toContain('1 zoomed window was saved as the full run')
    const select = dialog().querySelector<HTMLSelectElement>('select')!
    expect(select.value).toBe('tmpl-1')
    expect([...select.querySelectorAll('optgroup')].map(group => group.label)).toEqual(['Built-in', 'This project’s templates'])
    await act(async () => buttonNamed('Update template “Release review”').click())
    await tick()
    expect(server.templates[0].revision).toBe(2)
    const updates = api.request.mock.calls.filter(([url, init]) => String(url).startsWith('/reports/definitions/') && (init as RequestInit | undefined)?.method === 'PUT')
    expect(JSON.parse(String((updates[0][1] as RequestInit).body)).expected_revision).toBe(1)
    server.templateConflict = true
    await act(async () => buttonNamed('Update template “Release review”').click())
    await tick()
    expect(dialog().querySelector('[role="alert"]')?.textContent).toMatch(/changed by someone else since it was loaded/)
    // Delete, at the revision it holds (2), after confirmation.
    await tick()
    await act(async () => setValue(dialog().querySelector<HTMLSelectElement>('select')!, 'tmpl-1'))
    await act(async () => buttonNamed('Delete template').click())
    await tick()
    expect(server.templates).toHaveLength(0)
    expect(dialog().textContent).toContain('Deleted the “Release review” template.')
    expect(dialog().querySelector<HTMLSelectElement>('select')!.value).toBe('')
  })

  it('marks a template\'s cards this run has no data for', async () => {
    server.templates = [savedTemplate({ schema_version: 1, id: 'tmpl-9', name: 'Timeline review', base_profile: 'engineer', population: '', blocks: [{ id: 'b1', block: 'card.timeline' }, { id: 'b2', block: 'section.errors' }] })]
    await open()
    await act(async () => setValue(dialog().querySelector<HTMLSelectElement>('select')!, 'tmpl-9'))
    expect(trayNames()).toEqual(['Synchronized timeline', 'Error patterns'])
    const flags = [...dialog().querySelectorAll('.rb-tray-flag')].map(node => node.textContent)
    expect(flags).toHaveLength(1)
    expect(flags[0]).toMatch(/^No data in this run/)
  })

  it('lets a viewer build and export, with saving disabled and the reason given', async () => {
    await open({ canSave: false })
    const save = buttonNamed('Save as template')
    expect(save.disabled).toBe(true)
    const reason = document.getElementById(save.getAttribute('aria-describedby')!)
    expect(reason?.textContent).toMatch(/Only editors of this project can save templates/)
    expect(dialog().querySelector('[data-testid="report-draft-status"]')?.textContent).toMatch(/^Draft not saved: only editors/)
    await tick(DRAFT_SAVE_DELAY_MS + 50)
    expect(draftPuts()).toHaveLength(0)
    expect(api.request.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === 'PUT')).toBe(false)
    await preview()
    expect(annotationsApi.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(lastCompose().url).toBe('/tests/run-1/report/compose?format=html&comparison_id=cmp-1')
  })

  it('offers every export the composer did, and PowerPoint, from one request shape', async () => {
    await open()
    await act(async () => buttonNamed('Download PowerPoint').click())
    await tick()
    expect(lastCompose().url).toBe('/tests/run-1/report/compose?format=pptx&comparison_id=cmp-1')
    await act(async () => buttonNamed('Download HTML').click())
    await tick()
    expect(lastCompose().url).toBe('/tests/run-1/report/compose?format=html&comparison_id=cmp-1')
    expect(files.saved).toHaveLength(2)
    // The HTML file downloads; it does not replace the preview.
    expect(dialog().querySelector('iframe')).toBeNull()
    expect(buttonNamed('Print').disabled).toBe(true)
    await preview()
    const frame = dialog().querySelector<HTMLIFrameElement>('iframe')!
    const print = vi.fn()
    Object.defineProperty(frame, 'contentWindow', { configurable: true, value: { print } })
    await act(async () => buttonNamed('Print').click())
    expect(print).toHaveBeenCalledOnce()
  })

  it('customizes the report header label, updates the live preview, and sends header_unit in draft and compose', async () => {
    await open()
    expect(dialog().querySelector('[data-testid="report-header-preview"]')?.textContent).toBe('Header: APEX LOAD · PERFORMANCE ENGINEERING')

    const input = [...dialog().querySelectorAll('label')].find(item => item.textContent?.includes('Report header label'))!.querySelector('input')!
    await act(async () => setValue(input, 'Platform Reliability'))
    expect(dialog().querySelector('[data-testid="report-header-preview"]')?.textContent).toBe('Header: APEX LOAD · PLATFORM RELIABILITY')

    await tick(DRAFT_SAVE_DELAY_MS + 50)
    expect(server.draft.definition?.header_unit).toBe('Platform Reliability')

    await preview()
    expect(lastCompose().body.definition.header_unit).toBe('Platform Reliability')
  })

  it('adds non-default and removed blocks from the catalog picker and sets KPI breakdown mode', async () => {
    await open()
    expect(trayNames()).toEqual(['KPI scorecard', 'SLA scoreboard'])

    // Switch KPI scorecard breakdown mode in tray to "group".
    const kpiSelect = dialog().querySelector<HTMLSelectElement>('li[data-block-id="b1"] select')!
    await act(async () => setValue(kpiSelect, 'group'))

    // Open "+ Add block" catalog, filter to server sections, search, and add a non-default block.
    await act(async () => dialog().querySelector<HTMLButtonElement>('[data-testid="report-add-block-toggle"]')!.click())
    const picker = dialog().querySelector<HTMLElement>('[data-testid="report-block-picker"]')!
    expect(picker).toBeTruthy()
    const pickerTab = (label: string) => [...picker.querySelectorAll<HTMLButtonElement>('[aria-pressed]')].find(btn => btn.textContent === label)!
    await act(async () => pickerTab('Sections').click())
    const search = picker.querySelector<HTMLInputElement>('input[type="search"]')!
    await act(async () => setValue(search, 'Acceptance'))
    await act(async () => picker.querySelector<HTMLButtonElement>('button[aria-label="Add Acceptance assessment to report"]')!.click())
    expect(trayNames()).toEqual(['KPI scorecard', 'SLA scoreboard', 'Acceptance assessment'])
    // Server sections are single-instance in a report: once added, duplicate add is blocked.
    expect(picker.querySelector<HTMLButtonElement>('button[aria-label="Acceptance assessment is already in report"]')?.disabled).toBe(true)

    // Remove SLA scoreboard and re-add it via the Cards filter in the picker.
    await act(async () => buttonNamed('Remove SLA scoreboard').click())
    expect(trayNames()).toEqual(['KPI scorecard', 'Acceptance assessment'])
    await act(async () => pickerTab('Cards').click())
    await act(async () => setValue(search, 'SLA'))
    await act(async () => picker.querySelector<HTMLButtonElement>('button[aria-label="Add SLA scoreboard to report"]')!.click())
    expect(trayNames()).toEqual(['KPI scorecard', 'Acceptance assessment', 'SLA scoreboard'])

    await preview()
    expect(lastCompose().body.definition.blocks.map(item => ({ block: item.block, view: item.view }))).toEqual([
      { block: 'card.kpi_scorecard', view: { mode: 'group' } },
      { block: 'section.official_outcome', view: undefined },
      { block: 'card.sla_scoreboard', view: { filter: 'fail', sort: { dir: 'asc', key: 'p95' } } },
    ])
  })
})

/** The stored annotations of an audience, as the annotations route answers. */
function storedAnnotations(profile: string, overrides: Record<string, unknown> = {}) {
  return {
    sections: profile === 'executive'
      ? [{ id: 'decision', label: 'Decision Context' }, { id: 'business_impact', label: 'Business Impact' }, { id: 'sla', label: 'SLA / Release Gate' }, { id: 'risks', label: 'Top Risks' }, { id: 'recommendations', label: 'Recommendation & Sign-Off' }]
      : [{ id: 'overview', label: 'Technical Overview' }, { id: 'errors', label: 'Errors & Stability' }],
    annotations: {
      test_id: 'run-1',
      profile,
      title: 'Initial report',
      prepared_by: '',
      executive_narrative: 'Generated summary',
      narrative_population: 'action',
      section_comments: { decision: 'Existing decision' },
      verdict_override: '',
      verdict_explanation: '',
      findings: [],
      updated_at: '2026-12-06T12:00:00Z',
      updated_by: 'Ava',
      verdict_updated_at: '2026-12-06T11:00:00Z',
      ...overrides,
    },
  }
}

// EX6.2: the commentary the composer edited is edited in the builder, beside
// the block that prints it, and saved through the same annotations route.
describe('ReportBuilder commentary', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    // A stored Executive draft whose server sections print the commentary.
    server.draft = {
      definition: { name: 'Release review', base_profile: 'executive', blocks: [
        { id: 'b1', block: 'section.executive_overview' },
        { id: 'b2', block: 'section.verdict' },
        { id: 'b3', block: 'section.risk_summary' },
        { id: 'b4', block: 'section.recommendations' },
      ] },
      revision: 2,
    }
    server.templates = []
    server.draftConflict = false
    server.templateConflict = false
    api.request.mockImplementation(fakeRequest)
    api.apiFetch.mockImplementation(fakeApiFetch)
    api.confirm.mockResolvedValue(true)
    annotationsApi.getTestReportAnnotations.mockImplementation(async (_id: string, profile: string) => storedAnnotations(profile))
    annotationsApi.saveTestReportAnnotations.mockImplementation(async (_id: string, profile: string, input: Record<string, unknown>) => ({
      sections: storedAnnotations(profile).sections,
      annotations: { ...storedAnnotations(profile).annotations, ...input, updated_at: '2026-12-06T12:10:00Z', updated_by: 'Ava' },
    }))
    // A verdict-only save answers with the commentary as stored: here, its empty fields.
    annotationsApi.saveTestReportVerdict.mockImplementation(async (_id: string, profile: string, input: Record<string, unknown>) => ({
      sections: storedAnnotations(profile).sections,
      annotations: {
        ...storedAnnotations(profile).annotations, title: '', executive_narrative: '', section_comments: {},
        verdict_override: input.verdict_override, verdict_explanation: input.verdict_explanation,
        verdict_profile: profile, verdict_updated_at: '2026-12-06T12:20:00Z', verdict_updated_by: 'Ava',
      },
    }))
    annotationsApi.listTestNotes.mockResolvedValue({
      test_id: 'run-1',
      notes: [{ id: 'note-1', test_id: 'run-1', body: '# Analyst note\n\nObserved a spike during checkout.', created_at: '2026-12-06T12:00:00Z', updated_at: '2026-12-06T12:05:00Z' }],
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    clearReportDraftsForTest()
    files.saved = []
    vi.restoreAllMocks()
    api.apiFetch.mockReset()
    api.request.mockReset()
    annotationsApi.getTestReportAnnotations.mockReset()
    annotationsApi.saveTestReportAnnotations.mockReset()
    annotationsApi.listTestNotes.mockReset()
  })

  const onSaved = vi.fn()
  const onClose = vi.fn()
  const open = async (options: { canSave?: boolean; canEditAssessment?: boolean; commentaryLens?: 'executive' | 'engineer' | 'audit'; getContext?: () => BlockContext } = {}) => {
    await act(async () => root.render(
      <NavigationGuardProvider>
        <ReportBuilder testId="run-1" testName="Checkout load" projectId="proj-1" lens="engineer" commentaryLens={options.commentaryLens} sectionLabel="Performance" liveBlocks={liveBlocks} getContext={options.getContext ?? context} canSave={options.canSave ?? true} canEditAssessment={options.canEditAssessment ?? true} onAnnotationsSaved={onSaved} onClose={onClose} />
      </NavigationGuardProvider>,
    ))
    await tick()
    await tick()
  }
  const dialog = () => document.querySelector<HTMLElement>('[data-testid="report-builder"]')!
  const buttonNamed = (name: string) => [...document.querySelectorAll('button')].find(button => button.getAttribute('aria-label') === name || button.textContent === name)
  const header = () => dialog().querySelector<HTMLElement>('[data-testid="report-commentary"]')!
  const block = (id: string) => dialog().querySelector<HTMLElement>(`li[data-block-id="${id}"]`)!
  /** A field by its visible label within a part of the builder. */
  const field = <T extends HTMLElement>(scope: HTMLElement, label: string): T => {
    const match = [...scope.querySelectorAll('label')].find(item => item.firstChild?.textContent?.trim() === label)
    const control = match?.querySelector('input, textarea, select') ?? scope.querySelector(`[aria-label="${label}"]`)
    if (!control) throw new Error(`field not found: ${label}`)
    return control as T
  }
  const click = async (name: string) => {
    const button = buttonNamed(name)
    if (!button) throw new Error(`button not found: ${name}`)
    await act(async () => button.click())
    await tick()
  }

  it('edits each field beside the block that prints it and saves through the annotations route', async () => {
    onSaved.mockClear()
    await open()
    expect(annotationsApi.getTestReportAnnotations).toHaveBeenCalledWith('run-1', 'executive', { population: 'transaction' })
    expect(header().querySelector('h3')?.textContent).toBe('Executive commentary')
    // Title and author belong to the report; the rest sits beside its block.
    await act(async () => setValue(field(header(), 'Report title'), '  Checkout release review  '))
    await act(async () => setValue(field(header(), 'Prepared by'), 'Jordan'))
    expect(field<HTMLTextAreaElement>(block('b1'), 'Executive summary').value).toBe('Generated summary')
    await act(async () => setValue(field(block('b1'), 'Executive summary'), 'Checkout held its target under peak load.'))
    await act(async () => setValue(field(block('b1'), 'Decision Context'), 'Ship on Friday.'))
    await act(async () => setValue(field(block('b2'), 'Analyst assessment'), 'Conditional Pass'))
    await act(async () => setValue(field(block('b2'), 'Verdict explanation'), 'One retry storm to watch.'))
    await click('Add finding')
    await act(async () => setValue(field(block('b3'), 'Finding 1 title'), 'Retry storm'))
    await act(async () => setValue(field(block('b3'), 'Finding 1 severity'), 'major'))
    await act(async () => setValue(field(block('b3'), 'Top Risks'), 'Retries amplify load.'))
    await act(async () => setValue(field(block('b4'), 'Recommendation & Sign-Off'), 'Cap retries at two.'))
    // A commentary section no shown block prints stays with the report's own commentary.
    await act(async () => setValue(field(header(), 'SLA / Release Gate'), 'Gate met.'))
    // An empty finding row never replaces the derived list.
    await click('Add finding')
    expect(header().textContent).toContain('Unsaved commentary')

    await click('Save commentary')
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    const [id, profile, input] = annotationsApi.saveTestReportAnnotations.mock.calls[0]
    expect([id, profile]).toEqual(['run-1', 'executive'])
    expect(input).toEqual({
      expected_updated_at: '2026-12-06T12:00:00Z',
      expected_verdict_updated_at: '2026-12-06T11:00:00Z',
      title: 'Checkout release review',
      prepared_by: 'Jordan',
      executive_narrative: 'Checkout held its target under peak load.',
      // An edited narrative was written for the population the page shows.
      narrative_population: 'transaction',
      section_comments: { decision: 'Ship on Friday.', risks: 'Retries amplify load.', recommendations: 'Cap retries at two.', sla: 'Gate met.' },
      verdict_override: 'Conditional Pass',
      verdict_explanation: 'One retry storm to watch.',
      findings: [{ id: '', title: 'Retry storm', severity: 'major' }],
    })
    expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ title: 'Checkout release review' }), 'executive')
    expect(header().textContent).toContain('Commentary saved.')
    // Nothing left to save: the button says so but keeps focus (aria-disabled, not disabled).
    const save = buttonNamed('Save commentary') as HTMLButtonElement
    expect(save.getAttribute('aria-disabled')).toBe('true')
    expect(save.disabled).toBe(false)
  })

  it('keeps an unchanged narrative\'s population when saving', async () => {
    await open()
    await act(async () => setValue(field(header(), 'Prepared by'), 'Jordan'))
    await click('Save commentary')
    expect(annotationsApi.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({ executive_narrative: 'Generated summary', narrative_population: 'action' })
  })

  it('expects the zero verdict revision when the run had no verdict at load, so a verdict set since conflicts', async () => {
    annotationsApi.getTestReportAnnotations.mockResolvedValue(storedAnnotations('executive', { verdict_updated_at: undefined }))
    // An editor without sign-off: the assessment is read-only, yet the save still carries the loaded (empty) verdict.
    await open({ canEditAssessment: false })
    await act(async () => setValue(field(header(), 'Prepared by'), 'Jordan'))
    await click('Save commentary')
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(annotationsApi.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({
      verdict_override: '',
      expected_verdict_updated_at: '0001-01-01T00:00:00Z',
    })
  })

  it('saves edited commentary before composing, and composes nothing when the save fails', async () => {
    await open()
    await act(async () => setValue(field(header(), 'Report title'), 'Release review'))
    await act(async () => buttonNamed('Preview')!.click())
    await tick()
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(composeCalls()).toHaveLength(1)
    expect(annotationsApi.saveTestReportAnnotations.mock.invocationCallOrder[0]).toBeLessThan(api.apiFetch.mock.invocationCallOrder[api.apiFetch.mock.calls.findIndex(([url]) => String(url).includes('/report/compose'))])

    annotationsApi.saveTestReportAnnotations.mockRejectedValueOnce(new ApiError('report commentary is too large', 413))
    await act(async () => setValue(field(header(), 'Report title'), 'Release review, final'))
    await act(async () => buttonNamed('Download PDF')!.click())
    await tick()
    expect(composeCalls()).toHaveLength(1)
    const alerts = [...dialog().querySelectorAll('[role="alert"]')].map(node => node.textContent)
    expect(alerts).toContain('The commentary was not saved: report commentary is too large.')
    expect(alerts).toContain('The commentary could not be saved, so nothing was composed. See the commentary above the outline.')
  })

  it('shows the analyst assessment read-only to an editor who cannot sign off', async () => {
    annotationsApi.getTestReportAnnotations.mockResolvedValue(storedAnnotations('executive', { verdict_override: 'Conditional Pass', verdict_explanation: 'One retry storm to watch.' }))
    await open({ canEditAssessment: false })
    const assessment = block('b2').querySelector<HTMLElement>('[data-testid="report-commentary-assessment"]')
    expect(assessment?.textContent).toContain('Conditional pass')
    expect(assessment?.textContent).toContain('One retry storm to watch.')
    expect(assessment?.textContent).toContain('Review & sign-off')
    expect(block('b2').querySelector('select')).toBeNull()
    expect([...block('b2').querySelectorAll('label')].some(label => label.textContent?.startsWith('Verdict explanation'))).toBe(false)
  })

  it('saves an assessment changed alone as a verdict-only save, keeping the commentary shown', async () => {
    await open()
    await act(async () => setValue(field(block('b2'), 'Analyst assessment'), 'Fail'))
    await act(async () => setValue(field(block('b2'), 'Verdict explanation'), '  Checkout broke under peak.  '))
    await click('Save commentary')
    expect(annotationsApi.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(annotationsApi.saveTestReportVerdict).toHaveBeenCalledTimes(1)
    expect(annotationsApi.saveTestReportVerdict.mock.calls[0]).toEqual(['run-1', 'executive', {
      verdict_override: 'Fail',
      verdict_explanation: 'Checkout broke under peak.',
      expected_verdict_updated_at: '2026-12-06T11:00:00Z',
    }])
    expect(header().textContent).toContain('Analyst assessment saved.')
    // The commentary shown stays as loaded, not the response's stored (empty) fields.
    expect(field<HTMLInputElement>(header(), 'Report title').value).toBe('Initial report')
    expect(field<HTMLTextAreaElement>(block('b1'), 'Executive summary').value).toBe('Generated summary')
    expect(field<HTMLTextAreaElement>(block('b1'), 'Decision Context').value).toBe('Existing decision')
    expect(onSaved).toHaveBeenLastCalledWith(expect.objectContaining({ title: 'Initial report', verdict_override: 'Fail', verdict_updated_at: '2026-12-06T12:20:00Z', updated_at: '2026-12-06T12:00:00Z' }), 'executive')
    expect((buttonNamed('Save commentary') as HTMLButtonElement).getAttribute('aria-disabled')).toBe('true')

    // The assessment and the commentary changed together: one combined save, against the verdict revision just saved.
    await act(async () => setValue(field(block('b2'), 'Analyst assessment'), 'Pass'))
    await act(async () => setValue(field(header(), 'Prepared by'), 'Jordan'))
    await click('Save commentary')
    expect(annotationsApi.saveTestReportVerdict).toHaveBeenCalledTimes(1)
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(annotationsApi.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({
      prepared_by: 'Jordan',
      verdict_override: 'Pass',
      expected_updated_at: '2026-12-06T12:00:00Z',
      expected_verdict_updated_at: '2026-12-06T12:20:00Z',
    })
  })

  it('reports a commentary changed elsewhere and reloads it on request', async () => {
    await open()
    annotationsApi.saveTestReportVerdict.mockRejectedValueOnce(new ApiError('the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving', 409))
    await act(async () => setValue(field(block('b2'), 'Analyst assessment'), 'Fail'))
    await click('Save commentary')
    expect(header().querySelector('[role="alert"]')?.textContent).toMatch(/^The analyst assessment was changed elsewhere since it was loaded \(the analyst verdict was changed/)
    annotationsApi.getTestReportAnnotations.mockResolvedValueOnce(storedAnnotations('executive', { verdict_override: 'Pass', verdict_explanation: 'Signed off by QA.', updated_at: '2026-12-06T12:30:00Z' }))
    await click('Reload commentary')
    expect(field<HTMLSelectElement>(block('b2'), 'Analyst assessment').value).toBe('Pass')
    expect(field<HTMLTextAreaElement>(block('b2'), 'Verdict explanation').value).toBe('Signed off by QA.')
    expect(header().querySelector('[role="alert"]')).toBeNull()
    expect(buttonNamed('Reload commentary')).toBeUndefined()
  })

  it('inserts test notes into the summary, a commentary section and an info finding', async () => {
    await open()
    expect(annotationsApi.listTestNotes).toHaveBeenCalledWith('run-1')
    await click('Append to Executive summary')
    expect(field<HTMLTextAreaElement>(block('b1'), 'Executive summary').value).toBe('Generated summary\n\n# Analyst note\n\nObserved a spike during checkout.')
    await click('Append to section')
    expect(field<HTMLTextAreaElement>(block('b1'), 'Decision Context').value).toBe('Existing decision\n\n# Analyst note\n\nObserved a spike during checkout.')
    await click('Convert to info finding')
    expect(field<HTMLInputElement>(block('b3'), 'Finding 1 title').value).toBe('Analyst note')
    await click('Save commentary')
    const input = annotationsApi.saveTestReportAnnotations.mock.calls[0][2]
    expect(input.findings).toEqual([{ id: '', title: 'Analyst note', severity: 'info', observed: '# Analyst note\n\nObserved a spike during checkout.' }])
    expect(input.section_comments.decision).toContain('Observed a spike')
  })

  it('lets a viewer read the commentary without changing or saving it', async () => {
    await open({ canSave: false })
    const fieldsets = [...dialog().querySelectorAll<HTMLFieldSetElement>('fieldset.rb-commentary')]
    expect(fieldsets.length).toBeGreaterThan(1)
    expect(fieldsets.every(item => item.disabled)).toBe(true)
    expect(header().textContent).toContain('Only editors of this project change the commentary.')
    expect(buttonNamed('Save commentary')).toBeUndefined()
    expect(annotationsApi.listTestNotes).not.toHaveBeenCalled()
    await act(async () => buttonNamed('Preview')!.click())
    await tick()
    expect(annotationsApi.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(composeCalls()).toHaveLength(1)
  })

  it('asks before closing with unsaved commentary', async () => {
    onClose.mockClear()
    await open()
    await act(async () => setValue(field(header(), 'Report title'), 'Changed title'))
    await click('Close')
    expect(onClose).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Unsaved changes')
    await click('Discard changes')
    expect(onClose).toHaveBeenCalledOnce()
    expect(annotationsApi.saveTestReportAnnotations).not.toHaveBeenCalled()
  })

  const audienceSelect = () => field<HTMLSelectElement>(header(), 'Commentary for')

  it('keeps the commentary\'s audience when the report starts from another base, and builds on it without losing blocks', async () => {
    server.templates = [savedTemplate({ schema_version: 1, id: 'tmpl-eng', name: 'Engineering', base_profile: 'engineer', population: '', blocks: [{ id: 'b1', block: 'section.technical_overview' }] })]
    await open()
    await act(async () => setValue(field(header(), 'Prepared by'), 'Jordan'))
    await act(async () => setValue(dialog().querySelector<HTMLSelectElement>('select')!, 'tmpl-eng'))
    await tick()
    expect(readReportDraft('run-1')?.base_profile).toBe('engineer')
    // The commentary is not the draft's: it stays on its audience, unsaved edits and all.
    expect(annotationsApi.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(annotationsApi.getTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(header().querySelector('h3')?.textContent).toBe('Executive commentary')
    expect(field<HTMLInputElement>(header(), 'Prepared by').value).toBe('Jordan')
    // This report prints the Engineer commentary: the Executive one is edited whole in the header.
    expect(header().textContent).toContain('This report is built on the Engineer base and prints the Engineer commentary.')
    expect(block('b1').querySelector('[data-testid="report-block-commentary"]')).toBeNull()
    expect(field<HTMLTextAreaElement>(header(), 'Executive summary').value).toBe('Generated summary')

    await click('Build this report for Executive')
    expect(readReportDraft('run-1')).toMatchObject({ base_profile: 'executive', blocks: [{ id: 'b1', block: 'section.technical_overview' }] })
    expect(header().textContent).not.toContain('This report is built on')
    expect(field<HTMLTextAreaElement>(block('b1'), 'Executive summary').value).toBe('Generated summary')
  })

  it('switches the commentary\'s audience after saving edits to this one, without touching the draft', async () => {
    await open()
    expect(audienceSelect().value).toBe('executive')
    await act(async () => setValue(field(header(), 'Prepared by'), 'Jordan'))
    await act(async () => setValue(audienceSelect(), 'engineer'))
    await tick()
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledWith('run-1', 'executive', expect.objectContaining({ prepared_by: 'Jordan' }))
    expect(annotationsApi.getTestReportAnnotations).toHaveBeenLastCalledWith('run-1', 'engineer', { population: 'transaction' })
    expect(header().querySelector('h3')?.textContent).toBe('Engineer commentary')
    expect(readReportDraft('run-1')).toMatchObject({ base_profile: 'executive', blocks: [{ id: 'b1' }, { id: 'b2' }, { id: 'b3' }, { id: 'b4' }] })

    // A failed save keeps the audience and its edits.
    annotationsApi.saveTestReportAnnotations.mockRejectedValueOnce(new ApiError('report commentary is too large', 413))
    await act(async () => setValue(field(header(), 'Prepared by'), 'Sam'))
    await act(async () => setValue(audienceSelect(), 'audit'))
    await tick()
    expect(header().querySelector('h3')?.textContent).toBe('Engineer commentary')
    expect(audienceSelect().value).toBe('engineer')
    expect(field<HTMLInputElement>(header(), 'Prepared by').value).toBe('Sam')
    expect(annotationsApi.getTestReportAnnotations).not.toHaveBeenCalledWith('run-1', 'audit', expect.anything())
  })

  it('opens on the commentary audience it is given, whatever the draft\'s base', async () => {
    await open({ commentaryLens: 'engineer' })
    expect(annotationsApi.getTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(annotationsApi.getTestReportAnnotations).toHaveBeenCalledWith('run-1', 'engineer', { population: 'transaction' })
    expect(header().querySelector('h3')?.textContent).toBe('Engineer commentary')
    expect(readReportDraft('run-1')?.base_profile).toBe('executive')
    expect(header().textContent).toContain('This report is built on the Executive base')
  })

  it('never sends a second save beside one in flight: compose waits for it, and Preview is off meanwhile', async () => {
    let finish: () => void = () => undefined
    const respond = annotationsApi.saveTestReportAnnotations.getMockImplementation()!
    annotationsApi.saveTestReportAnnotations.mockImplementationOnce((...args: Parameters<typeof respond>) => new Promise(resolve => { finish = () => resolve(respond(...args)) }))
    await open()
    await act(async () => setValue(field(header(), 'Report title'), 'Release review'))
    const saveButton = buttonNamed('Save commentary') as HTMLButtonElement
    saveButton.focus()
    await click('Save commentary')
    expect(buttonNamed('Saving…')).toBeTruthy()
    // The button keeps focus while it saves, and the audience select stays focusable.
    expect(document.activeElement).toBe(saveButton)
    expect(audienceSelect().disabled).toBe(false)
    expect(audienceSelect().getAttribute('aria-disabled')).toBe('true')
    expect((buttonNamed('Preview') as HTMLButtonElement).disabled).toBe(true)
    expect((buttonNamed('Download PDF') as HTMLButtonElement).disabled).toBe(true)
    // Closing meanwhile and choosing to save joins the save in flight.
    onClose.mockClear()
    await click('Close')
    await click('Save changes')
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(onClose).not.toHaveBeenCalled()
    await act(async () => finish())
    await tick()
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledOnce()
    expect(header().querySelector('[role="alert"]')).toBeNull()
    expect((buttonNamed('Preview') as HTMLButtonElement).disabled).toBe(false)
    await act(async () => buttonNamed('Preview')!.click())
    await tick()
    // Nothing unsaved is left: the compose goes out without another save.
    expect(annotationsApi.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(composeCalls()).toHaveLength(1)
  })

  it('names why a viewer cannot edit each block\'s commentary, and why Save is off', async () => {
    await open({ canSave: false })
    const reason = [...header().querySelectorAll<HTMLElement>('[role="note"]')].find(node => node.textContent?.startsWith('Only editors'))!
    expect(reason.id).toBeTruthy()
    for (const fieldset of dialog().querySelectorAll<HTMLFieldSetElement>('fieldset.rb-commentary')) {
      expect(fieldset.getAttribute('aria-describedby')).toBe(reason.id)
    }
  })

  it('describes the disabled Save, and keeps focus on a finding when one is removed', async () => {
    await open()
    const save = buttonNamed('Save commentary') as HTMLButtonElement
    expect(save.getAttribute('aria-disabled')).toBe('true')
    // Pressing it with nothing to save does nothing.
    await act(async () => save.click())
    expect(annotationsApi.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(document.getElementById(save.getAttribute('aria-describedby')!)?.textContent).toBe('Nothing to save: the commentary is as saved.')
    await click('Add finding')
    await click('Add finding')
    await act(async () => setValue(field(block('b3'), 'Finding 2 title'), 'Second'))
    await click('Remove finding 1')
    // The finding now in its place takes focus.
    expect(document.activeElement).toBe(field(block('b3'), 'Finding 1 title'))
    expect((document.activeElement as HTMLInputElement).value).toBe('Second')
    await click('Remove finding 1')
    expect(document.activeElement).toBe(buttonNamed('Add finding'))
  })

  it('publishes the composed report and captured snapshots to Confluence from Report Builder', async () => {
    await open({ getContext: () => ({ ...context(), intervalScope: { from: '10s', to: '40s', vuserGroups: ['checkout'] } }) })
    await click('Publish to Confluence')
    await tick()
    expect(dialog().textContent).toContain('Azure DC 8.5 (Data Center)')
    const lightBox = Array.from(dialog().querySelectorAll<HTMLLabelElement>('.rb-confluence-checkbox'))
      .find(label => label.textContent?.includes('Attach interactive Light HTML dashboard'))
      ?.querySelector('input[type="checkbox"]') as HTMLInputElement | undefined
    expect(lightBox?.checked).toBe(false)
    await act(async () => lightBox?.click())
    await click('Publish page')
    await tick()
    const pubCall = api.request.mock.calls.find(([url, init]) => String(url).startsWith('/tests/run-1/report/publish/confluence') && (init as RequestInit | undefined)?.method === 'POST')
    expect(pubCall).toBeTruthy()
    expect(String(pubCall![0])).toContain('population=transaction')
    expect(String(pubCall![0])).toContain('from=10s')
    expect(String(pubCall![0])).toContain('to=40s')
    expect(String(pubCall![0])).toContain('vuser_group=checkout')
    const payload = JSON.parse(String((pubCall![1] as RequestInit).body)) as { connection_id: string; include_charts: boolean; include_light_html?: boolean }
    expect(payload.connection_id).toBe('dc-1')
    expect(payload.include_charts).toBe(true)
    expect(payload.include_light_html).toBe(true)
    const link = dialog().querySelector('.rb-confluence-panel a') as HTMLAnchorElement | null
    expect(link?.getAttribute('href')).toBe('https://wiki.azure.contoso.com/confluence/pages/viewpage.action?pageId=200')
  })

  it('switches to Interactive Light HTML preview with null-origin sandbox and removes sections from preview', async () => {
    await open()
    await click('Interactive dashboard (light HTML)')
    await click('Preview')
    await tick()
    const firstCall = composeCalls().find(([url]) => String(url).includes('format=light_html&preview=1'))
    expect(firstCall).toBeTruthy()
    const frame = dialog().querySelector('iframe[title="Report preview"]') as HTMLIFrameElement | null
    expect(frame?.getAttribute('sandbox')).toBe('allow-scripts allow-modals allow-popups allow-popups-to-escape-sandbox')

    // Toolbar Print posts apexload:print to Light HTML iframe without invoking cross-origin print().
    const posted: unknown[] = []
    const contentWin = { postMessage: (msg: unknown) => posted.push(msg) } as unknown as Window
    Object.defineProperty(frame, 'contentWindow', { value: contentWin, configurable: true })
    await click('Print')
    expect(posted).toEqual([{ type: 'apexload:print' }])

    // Ignore spoofed postMessage from another source.
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', { data: { type: 'apexload:remove-block', blockId: 'b1' }, source: window }))
    })
    await tick()
    expect(composeCalls().filter(([url]) => String(url).includes('format=light_html'))).toHaveLength(1)

    // Remove via Sections in preview chip button triggers draft removal and automatic refresh.
    const removeChipBtn = dialog().querySelector('.rb-preview-sections button.rb-preview-chip-remove') as HTMLButtonElement | null
    expect(removeChipBtn).toBeTruthy()
    await act(async () => removeChipBtn!.click())
    await tick()
    const afterChipCalls = composeCalls().filter(([url]) => String(url).includes('format=light_html&preview=1'))
    expect(afterChipCalls).toHaveLength(2)
    expect(JSON.parse(String((afterChipCalls[1][1] as RequestInit).body)).definition.blocks).toHaveLength(3)

    // Remove second block via validated iframe postMessage triggers another preview refresh.
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', { data: { type: 'apexload:remove-block', blockId: 'b2' }, source: contentWin }))
    })
    await tick()
    const afterMsgCalls = composeCalls().filter(([url]) => String(url).includes('format=light_html&preview=1'))
    expect(afterMsgCalls).toHaveLength(3)
    expect(JSON.parse(String((afterMsgCalls[2][1] as RequestInit).body)).definition.blocks).toHaveLength(2)

    await click('Download Interactive HTML')
    await tick()
    expect(composeCalls().some(([url]) => String(url).includes('format=light_html') && !String(url).includes('preview=1'))).toBe(true)
  })

  it('forwards interval scope and reports clean cancellation when Confluence publish is aborted', async () => {
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ReportBuilder
            testId="run-1"
            testName="Checkout Peak"
            projectId="proj-1"
            lens="executive"
            sectionLabel="Executive"
            liveBlocks={liveBlocks}
            getContext={() => ({ ...context(), intervalScope: { from: '10s', to: '40s' } })}
            canSave
            onClose={vi.fn()}
          />
        </NavigationGuardProvider>,
      )
    })
    await tick()
    await click('Publish to Confluence')
    await tick()

    api.request.mockImplementation(async (url: string, init?: RequestInit) => {
      if (String(url).startsWith('/tests/run-1/report/publish/confluence') && init?.method === 'POST') {
        expect(String(url)).toContain('from=10s')
        expect(String(url)).toContain('to=40s')
        expect(init.signal).toBeInstanceOf(AbortSignal)
        throw new DOMException('Aborted', 'AbortError')
      }
      return fakeRequest(url, init)
    })

    await click('Publish page')
    await tick()
    expect(dialog().querySelector('[role="alert"]')).toBeNull()
    expect(dialog().textContent).toContain('Cancelled. The report had already been sent to Confluence.')
  })

  it('queues preview section removal when busy and resets iframe remove buttons when preview refresh fails', async () => {
    await open()
    await click('Interactive dashboard (light HTML)')
    await click('Preview')
    await tick()
    const frame = dialog().querySelector('iframe[title="Report preview"]') as HTMLIFrameElement
    const posted: unknown[] = []
    const contentWin = { postMessage: (msg: unknown) => posted.push(msg) } as unknown as Window
    Object.defineProperty(frame, 'contentWindow', { value: contentWin, configurable: true })

    let resolveInFlight!: (res: Response) => void
    api.apiFetch.mockImplementation((url: string, init?: RequestInit) => {
      if (String(url).includes('format=pdf')) {
        return new Promise<Response>(resolve => { resolveInFlight = resolve })
      }
      if (String(url).includes('format=light_html&preview=1')) {
        return Promise.resolve(new Response(JSON.stringify({ error: 'busy' }), { status: 429, headers: { 'Content-Type': 'application/json', 'Retry-After': '2' } }))
      }
      return fakeApiFetch(url, init)
    })

    // Start a PDF download; while busy, remove block b1 from preview.
    await act(async () => { buttonNamed('Download PDF')!.click() })
    await tick()
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', { data: { type: 'apexload:remove-block', blockId: 'b1' }, source: contentWin }))
    })
    expect(dialog().querySelectorAll('.rb-preview-chip')).toHaveLength(3)

    // Finish PDF download -> queued refresh fires, rejects with 429, and resets iframe buttons.
    await act(async () => {
      resolveInFlight(new Response('%PDF', { status: 200, headers: { 'Content-Type': 'application/pdf' } }))
    })
    await tick()
    expect(posted).toContainEqual({ type: 'apexload:reset-remove-buttons' })
  })

  it('clears queued preview refresh when Cancel is clicked while busy', async () => {
    await open()
    await click('Interactive dashboard (light HTML)')
    await click('Preview')
    await tick()
    const frame = dialog().querySelector('iframe[title="Report preview"]') as HTMLIFrameElement
    const posted: unknown[] = []
    const contentWin = { postMessage: (msg: unknown) => posted.push(msg) } as unknown as Window
    Object.defineProperty(frame, 'contentWindow', { value: contentWin, configurable: true })

    let rejectInFlight!: (reason?: unknown) => void
    api.apiFetch.mockImplementation((url: string, init?: RequestInit) => {
      if (String(url).includes('format=pdf')) {
        return new Promise<Response>((_resolve, reject) => {
          rejectInFlight = reject
          init?.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')), { once: true })
        })
      }
      return fakeApiFetch(url, init)
    })

    await act(async () => { buttonNamed('Download PDF')!.click() })
    await tick()
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', { data: { type: 'apexload:remove-block', blockId: 'b1' }, source: contentWin }))
    })
    const callsBeforeCancel = composeCalls().length
    await click('Cancel')
    rejectInFlight?.(new DOMException('Aborted', 'AbortError'))
    await tick()
    expect(composeCalls()).toHaveLength(callsBeforeCancel)
    expect(posted).toContainEqual({ type: 'apexload:reset-remove-buttons' })
  })

  it('resets Light HTML remove buttons when preview refresh exits early on commentary save failure', async () => {
    await open()
    await click('Interactive dashboard (light HTML)')
    await click('Preview')
    await tick()
    const frame = dialog().querySelector('iframe[title="Report preview"]') as HTMLIFrameElement
    const posted: unknown[] = []
    const contentWin = { postMessage: (msg: unknown) => posted.push(msg) } as unknown as Window
    Object.defineProperty(frame, 'contentWindow', { value: contentWin, configurable: true })

    await act(async () => setValue(field(header(), 'Report title'), 'Conflict title'))
    annotationsApi.saveTestReportAnnotations.mockRejectedValueOnce(new ApiError('conflict', 409))
    await act(async () => {
      window.dispatchEvent(new MessageEvent('message', { data: { type: 'apexload:remove-block', blockId: 'b1' }, source: contentWin }))
    })
    await tick()
    expect(posted).toContainEqual({ type: 'apexload:reset-remove-buttons' })
  })

  it('does not post compose or download after closing during an in-flight commentary save', async () => {
    await open()
    await act(async () => setValue(field(header(), 'Report title'), 'Unsaved title'))
    let resolveSave!: (value: unknown) => void
    annotationsApi.saveTestReportAnnotations.mockImplementation(() => new Promise(resolve => { resolveSave = resolve }))

    await act(async () => { buttonNamed('Download PDF')!.click() })
    await tick()
    const callsBeforeClose = composeCalls().length

    // Unmount (simulating Discard & leave close during commentarySettled) before save resolves.
    await act(async () => root.unmount())
    await act(async () => {
      resolveSave({
        test_id: 'run-1',
        profile: 'executive',
        title: 'Unsaved title',
        prepared_by: '',
        executive_narrative: 'Generated summary',
        section_comments: {},
        findings: [],
        updated_at: '2026-12-16T00:00:00Z',
        updated_by: 'analyst',
      })
    })
    await tick()
    expect(composeCalls()).toHaveLength(callsBeforeClose)
    expect(files.saved).toHaveLength(0)
  })

  it('forwards AbortSignal during Confluence publish and clears stale status on failure', async () => {
    await open()
    await click('Publish to Confluence')
    await tick()
    let seenSignal: AbortSignal | undefined
    api.request.mockImplementation(async (url: string, init?: RequestInit) => {
      if (String(url).startsWith('/tests/run-1/report/publish/confluence') && init?.method === 'POST') {
        seenSignal = init.signal ?? undefined
        return await new Promise((_resolve, reject) => {
          init.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
        })
      }
      return fakeRequest(url, init)
    })
    await click('Publish page')
    await tick()
    expect(seenSignal).toBeTruthy()
    expect(dialog().querySelector('.rb-status')?.textContent).toContain('Publishing report to Confluence')
    await click('Cancel')
    await tick()
    expect(dialog().querySelector('.rb-status')?.textContent).toBe('Cancelled. The report had already been sent to Confluence.')
    expect(dialog().querySelector('.rb-confluence-panel [role="alert"]')).toBeNull()

    // Non-cancel failure clears stale status instead of leaving "Publishing report to Confluence..." on screen.
    api.request.mockImplementation(async (url: string, init?: RequestInit) => {
      if (String(url).startsWith('/tests/run-1/report/publish/confluence') && init?.method === 'POST') {
        throw new ApiError('confluence 502', 502)
      }
      return fakeRequest(url, init)
    })
    await click('Publish page')
    await tick()
    expect(dialog().querySelector('.rb-status')?.textContent).toBe('')
    expect(dialog().querySelector('.rb-confluence-panel [role="alert"]')?.textContent).toContain('confluence 502')
  })

  it('does not flag Preview out of date on saved-normalized commentary or audience view switches, and clears preview when all blocks are hidden/removed', async () => {
    await open()
    await act(async () => setValue(field(header(), 'Prepared by'), '  Alex  '))
    await click('Preview')
    await tick()
    expect(dialog().querySelector('iframe[title="Report preview"]')).not.toBeNull()
    expect(dialog().textContent).not.toContain('Preview out of date')

    // Switching commentary audience does not alter the report base, so preview remains current.
    await act(async () => setValue(audienceSelect(), 'audit'))
    await tick()
    expect(dialog().textContent).not.toContain('Preview out of date')

    // Hiding every visible block via the left outline clears the stale preview and disables Print.
    const checkboxes = [...dialog().querySelectorAll<HTMLInputElement>('.rb-tray-item input[type="checkbox"]')]
    for (const cb of checkboxes) {
      if (cb.checked) {
        await act(async () => { cb.click() })
      }
    }
    await tick()
    expect(dialog().querySelector('iframe[title="Report preview"]')).toBeNull()
    expect((buttonNamed('Print') as HTMLButtonElement).disabled).toBe(true)
  })

  it('refreshes publication status after a partial Step-2 Confluence publish failure', async () => {
    await open()
    await click('Publish to Confluence')
    await tick()
    const failedPub = {
      test_id: 'run-1',
      connection_id: 'dc-1',
      status: 'failed',
      page_id: '201',
      page_url: 'https://wiki.azure.contoso.com/confluence/pages/viewpage.action?pageId=201',
      error: 'attachment rejected by proxy',
    }
    let publishStatusCalls = 0
    api.request.mockImplementation(async (url: string, init?: RequestInit) => {
      if (String(url).startsWith('/tests/run-1/report/publish/confluence') && init?.method === 'POST') {
        throw new ApiError('attachment rejected by proxy', 502)
      }
      if (String(url) === '/tests/run-1/publish/confluence') {
        publishStatusCalls += 1
        return {
          connections: [{ id: 'dc-1', name: 'Azure DC 8.5', deployment_type: 'data_center', auth_mode: 'pat_bearer', base_url: 'https://wiki.azure.contoso.com/confluence', space_key: 'PERF', enabled: true }],
          publications: [failedPub],
        }
      }
      return fakeRequest(url, init)
    })
    await click('Publish page')
    await tick()
    expect(publishStatusCalls).toBe(1)
    expect(dialog().querySelector('.rb-confluence-panel [role="alert"]')?.textContent).toContain('attachment rejected by proxy')
    const link = dialog().querySelector('.rb-confluence-panel a') as HTMLAnchorElement | null
    expect(link?.getAttribute('href')).toBe(failedPub.page_url)
    expect(dialog().querySelector('.rb-confluence-panel')?.textContent).toContain('Azure DC 8.5: failed')
  })

  it('marks Preview out of date when editing the Report draft name', async () => {
    await open()
    await click('Preview')
    await tick()
    expect(dialog().textContent).not.toContain('Preview out of date')
    await act(async () => setValue(field(dialog(), 'Report draft name'), 'Updated Executive Readout'))
    await tick()
    expect(dialog().textContent).toContain('Preview out of date — choose Preview to refresh.')
  })
})
