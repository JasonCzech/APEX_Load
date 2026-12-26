// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RcaHistory from './RcaHistory'
import { rcaTestHistory, rcaTestRevisionDiff } from './rcaTestFixture'

const mocks = vi.hoisted(() => ({ api: { getRootCauseHistory: vi.fn(), getRootCauseRevisionDiff: vi.fn() } }))
vi.mock('../../hooks/useApi', () => ({ useApi: () => mocks.api }))

describe('RcaHistory', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    mocks.api.getRootCauseHistory.mockReset().mockResolvedValue(rcaTestHistory())
    mocks.api.getRootCauseRevisionDiff.mockReset().mockResolvedValue(rcaTestRevisionDiff())
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const render = async (analysisId = 'rca-1', scenarioId: string | undefined = 'nightly') => {
    await act(async () => root.render(<RcaHistory testId="run-1" analysisId={analysisId} projectId="shop" scenarioId={scenarioId} />))
  }
  const open = async () => {
    const section = container.querySelector('details')!
    await act(async () => {
      section.open = true
      section.dispatchEvent(new Event('toggle'))
    })
  }
  const list = (label: string) => Array.from(container.querySelector(`ul[aria-label="${label}"]`)?.children || []).map(li => li.textContent)

  it('says what became of each cause, in the words the server gave, once it is opened', async () => {
    await render()
    expect(mocks.api.getRootCauseHistory).not.toHaveBeenCalled()
    expect(mocks.api.getRootCauseRevisionDiff).not.toHaveBeenCalled()
    await open()
    expect(mocks.api.getRootCauseHistory).toHaveBeenCalledWith('shop', 'nightly', { run: 'run-1' }, expect.anything())
    expect(list('Causes in Checkout soak')).toEqual([
      'Recurring Resource pressure: shop/cart. It was also found in the previous comparable run.',
      'New Device memory: Pixel 8 · Android 15. It was looked for in the previous comparable run and not found.',
    ])
    expect(list('No longer found in Checkout soak')).toEqual([
      'Resolved Pool exhaustion: orders. It was found in the previous comparable run, and looked for and not found in this one.',
      'Not known Retries: payments. Whether it is resolved is not known: this run did not measure what would show it.',
    ])
    expect(container.textContent).toContain('Compared with Checkout soak, Monday.')
    expect(container.textContent).toContain('The last valid run that met its acceptance criteria. Checkout soak, Friday')
    expect(container.querySelector('table')?.textContent).toContain('Found in 2 of 2 analyzed runs')
    expect(container.textContent).not.toContain('not the one shown')
  })

  it('says what changed since the run’s earlier analysis', async () => {
    await render()
    await open()
    expect(mocks.api.getRootCauseRevisionDiff).toHaveBeenCalledWith('run-1', 'rca-1', expect.anything())
    expect(container.textContent).toContain('Revision 2 against revision 1: 1 hypothesis added')
    expect(list('Changed hypotheses')).toEqual(['Device memory: Pixel 8 · Android 15. Added at #2 with high confidence'])
    expect(list('Changed inputs')).toEqual(['Evidence revision 2 was read, not 1.'])
  })

  it('reads again for another analysis, and says when the history tells another one than shown', async () => {
    await render()
    await open()
    await render('rca-older')
    expect(mocks.api.getRootCauseRevisionDiff).toHaveBeenLastCalledWith('run-1', 'rca-older', expect.anything())
    expect(container.textContent).toContain('by its latest analysis, revision 2, not the one shown')
  })

  it('says the scenario has older runs than those told of, and looks further back', async () => {
    mocks.api.getRootCauseHistory.mockResolvedValue({ ...rcaTestHistory(), truncated: true })
    await render()
    await open()
    expect(Array.from(container.querySelectorAll('th[scope="col"]')).map(th => th.textContent)).toContain('First in these runs')
    expect(container.textContent).toContain('The scenario has analyzed runs older than these')
    mocks.api.getRootCauseHistory.mockResolvedValue(rcaTestHistory())
    await act(async () => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Look at up to 50 runs')!.click())
    expect(mocks.api.getRootCauseHistory).toHaveBeenLastCalledWith('shop', 'nightly', { run: 'run-1', limit: 50 }, expect.anything())
    expect(Array.from(container.querySelectorAll('th[scope="col"]')).map(th => th.textContent)).toContain('First')
  })

  it('compares with any other revision of the run, always from the older to the newer', async () => {
    const shown = { ...rcaTestRevisionDiff(), revisions: [{ analysis_id: 'rca-third', revision: 3 }, { analysis_id: 'rca-first', revision: 1 }] }
    const third = { ...rcaTestRevisionDiff(), analysis: { ...shown.analysis, analysis_id: 'rca-third', revision: 3 }, against: shown.analysis, revisions: [{ analysis_id: 'rca-1', revision: 2 }, { analysis_id: 'rca-first', revision: 1 }] }
    mocks.api.getRootCauseRevisionDiff.mockImplementation(async (_run: string, analysis: string) => analysis === 'rca-third' ? third : shown)
    await render()
    await open()
    const select = () => container.querySelector('select')!
    const choose = (id: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(select(), id)
      select().dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(select().value).toBe('rca-first')
    await choose('rca-third')
    // The newer one is asked about against the one shown.
    expect(mocks.api.getRootCauseRevisionDiff).toHaveBeenLastCalledWith('run-1', 'rca-third', expect.anything(), 'rca-1')
    expect(container.textContent).toContain('Revision 3 against revision 2: ')
    expect(select().value).toBe('rca-third')
    expect(Array.from(select().options).map(o => o.value)).toEqual(['rca-third', 'rca-first'])
    await choose('rca-first')
    expect(mocks.api.getRootCauseRevisionDiff).toHaveBeenLastCalledWith('run-1', 'rca-1', expect.anything(), 'rca-first')
    expect(container.textContent).toContain('Revision 2 against revision 1: ')
  })

  it('offers the only other revision when nothing was compared with it', async () => {
    mocks.api.getRootCauseRevisionDiff.mockResolvedValue({ ...rcaTestRevisionDiff(), against: undefined, revisions: [{ analysis_id: 'rca-third', revision: 3 }] })
    await render()
    await open()
    expect(Array.from(container.querySelectorAll('select option')).map(option => option.textContent)).toEqual(['Choose a revision', 'Revision 3'])
  })

  it('keeps one part when the other fails, and a run of no scenario its revisions', async () => {
    mocks.api.getRootCauseHistory.mockRejectedValue(new Error('scenario not found'))
    await render()
    await open()
    expect(container.querySelector('[role="alert"]')?.textContent).toBe("The scenario's history could not be read: scenario not found")
    expect(list('Changed inputs')).toHaveLength(1)

    mocks.api.getRootCauseHistory.mockClear()
    await render('rca-1', '')
    expect(container.textContent).toContain('This run belongs to no scenario')
    expect(mocks.api.getRootCauseHistory).not.toHaveBeenCalled()
    expect(list('Changed inputs')).toHaveLength(1)
  })
})
