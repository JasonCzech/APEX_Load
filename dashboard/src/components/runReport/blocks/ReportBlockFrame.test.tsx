// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { addDraftBlock, clearReportDraftsForTest, MAX_DRAFT_BLOCKS, readReportDraft, resetReportDraft } from './draftStore'
import ReportBlockFrame from './ReportBlockFrame'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ReportBlockFrame', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    clearReportDraftsForTest()
  })

  const button = () => container.querySelector<HTMLButtonElement>('button[aria-label="Add Synchronized timeline to report"]')

  it('adds the card with the view it shows at that moment and confirms in place', async () => {
    let view: object = { graphs: ['vusers'], from: 0, to: 1000 }
    await act(async () => root.render(
      <ReportBlockFrame testId="run-1" block="card.timeline" label="Synchronized timeline" base="engineer" getView={() => view}>
        <p>timeline</p>
      </ReportBlockFrame>,
    ))
    expect(container.textContent).toContain('timeline')
    view = { graphs: ['p95'], from: 2000, to: 3000 }
    await act(async () => button()!.click())
    expect(readReportDraft('run-1')?.blocks).toEqual([{ id: 'b1', block: 'card.timeline', view: { graphs: ['p95'], from: 2000, to: 3000 } }])
    expect(container.querySelector('[role="status"]')?.textContent).toBe('Added — 1 block in report')
    await act(async () => button()!.click())
    expect(container.querySelector('[role="status"]')?.textContent).toBe('Added — 2 blocks in report')
  })

  it('disables the control at the 40-block cap and says why', async () => {
    for (let index = 0; index < MAX_DRAFT_BLOCKS; index += 1) addDraftBlock('run-1', 'card.kpi_scorecard', undefined)
    await act(async () => root.render(
      <ReportBlockFrame testId="run-1" block="card.timeline" label="Synchronized timeline" base="engineer"><p>timeline</p></ReportBlockFrame>,
    ))
    expect(button()?.disabled).toBe(true)
    const reason = document.getElementById(button()!.getAttribute('aria-describedby')!)
    expect(reason?.textContent).toContain('40 blocks')
  })

  it('offers no control for a card with no data or a draft on the Audit base', async () => {
    await act(async () => root.render(
      <ReportBlockFrame testId="run-1" block="card.timeline" label="Synchronized timeline" base="engineer" unavailable><p>timeline</p></ReportBlockFrame>,
    ))
    expect(button()).toBeNull()
    resetReportDraft('run-2', { base_profile: 'audit' })
    await act(async () => root.render(
      <ReportBlockFrame testId="run-2" block="card.timeline" label="Synchronized timeline" base="engineer"><p>timeline</p></ReportBlockFrame>,
    ))
    expect(button()).toBeNull()
    expect(container.textContent).toContain('timeline')
  })
})
