// @vitest-environment jsdom
import { act, useLayoutEffect, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { ReportLens } from '../../appRouting'
import RunReportLensSwitcher from './RunReportLensSwitcher'
import RunReportVerdictBanner from './RunReportVerdictBanner'
import { lensCardState, lensLandingSection, useReportLensExpansion, type LensArea } from './reportLensExpansion'
import type { ReportAnnotations } from '../../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const annotations: ReportAnnotations = {
  test_id: 'run-1', profile: 'engineer', title: '', prepared_by: '', executive_narrative: '', section_comments: {},
  verdict_override: 'Pass', verdict_explanation: 'Signed off', updated_at: '2026-10-07T10:00:00Z', updated_by: 'Engineer author',
  verdict_profile: 'executive', verdict_updated_at: '2026-10-07T09:00:00Z', verdict_updated_by: 'Release manager',
}

describe('report audience', () => {
  it('labels the audience switcher and marks the active audience as pressed', () => {
    const html = renderToStaticMarkup(<RunReportLensSwitcher activeLens="engineer" onLensChange={() => undefined} />)
    expect(html).toContain('Report audience')
    expect(html).toContain('Affects exports and report commentary')
    expect(html).toMatch(/aria-pressed="true"[^>]*>Engineer</)
    expect(html).not.toContain('role="tab"')
  })

  it('gives each switcher its own label ids, so the header and the export dialog can both show one', () => {
    const html = renderToStaticMarkup(<>
      <RunReportLensSwitcher activeLens="executive" onLensChange={() => undefined} hint="Sets which sections open first" />
      <RunReportLensSwitcher activeLens="executive" onLensChange={() => undefined} />
    </>)
    const ids = Array.from(html.matchAll(/ id="([^"]+)"/g), match => match[1])
    expect(ids).toHaveLength(4)
    expect(new Set(ids).size).toBe(4)
    expect(html).toContain('Sets which sections open first')
  })

  it('names who set the shared analyst verdict and from which audience', () => {
    const html = renderToStaticMarkup(
      <RunReportVerdictBanner report={null} annotations={annotations} status="Pass" explanation="Signed off" saving={false}
        onStatusChange={() => undefined} onExplanationChange={() => undefined} onSaveOverride={async () => true} />,
    )
    expect(html).toContain('Set by Release manager from the Executive report')
    expect(html).toContain('it appears in every report audience and export')
  })

  it('weights the sections per audience: Executive keeps Verdict and Performance open, Engineer expands everything, Audit lands on Setup & evidence', () => {
    const areas: LensArea[] = ['Verdict', 'Performance', 'Time', 'Errors', 'Infrastructure', 'Comparison', 'Browser', 'Setup']
    const states = (lens: ReportLens) => Object.fromEntries(areas.map(area => [area, lensCardState(lens, area)]))
    expect(states('executive')).toEqual({ Verdict: 'as-authored', Performance: 'as-authored', Time: 'collapsed', Errors: 'collapsed', Infrastructure: 'collapsed', Comparison: 'collapsed', Browser: 'collapsed', Setup: 'collapsed' })
    expect(states('engineer')).toEqual(Object.fromEntries(areas.map(area => [area, 'expanded'])))
    expect(states('audit')).toEqual({ Verdict: 'as-authored', Performance: 'collapsed', Time: 'collapsed', Errors: 'collapsed', Infrastructure: 'collapsed', Comparison: 'collapsed', Browser: 'collapsed', Setup: 'expanded' })
    expect(lensLandingSection('audit')).toBe('setup')
    expect(lensLandingSection('executive')).toBeUndefined()
    expect(lensLandingSection('engineer')).toBeUndefined()
  })
})

// A section panel with two cards now and one that loads later, as the page's are.
function Section({ lens, area, late }: { lens: ReportLens; area: LensArea; late: boolean }) {
  const [panel, setPanel] = useState<HTMLElement | null>(null)
  useReportLensExpansion(panel, lensCardState(lens, area), `${lens}:${area}`)
  return (
    <section ref={setPanel}>
      <details className="run-report-disclosure"><summary>Execution path analysis</summary><p>12 nodes</p></details>
      <details className="run-report-disclosure" open data-authored-open=""><summary>Browser evidence</summary><p>Captured</p></details>
      {late && <details className="run-report-disclosure"><summary>Archived intervals</summary><p>40 intervals</p></details>}
      <details className="other-disclosure"><summary>Inner help</summary><p>Not a card</p></details>
      <details className="run-report-disclosure run-annotations-panel"><summary>Run timeline annotations</summary><p>Authoring form</p></details>
    </section>
  )
}

describe('report audience expansion', () => {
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
  })

  const cardStates = () => Array.from(container.querySelectorAll<HTMLDetailsElement>('details.run-report-disclosure:not(.run-annotations-panel)'), card => card.open)
  const settle = () => act(async () => { await Promise.resolve() })

  it('lens changes expansion, not content', async () => {
    await act(async () => root.render(<Section lens="executive" area="Time" late={false} />))
    await settle()
    expect(cardStates()).toEqual([false, false])

    // A card that loads later takes the lens default too.
    await act(async () => root.render(<Section lens="executive" area="Time" late />))
    await settle()
    expect(cardStates()).toEqual([false, false, false])

    await act(async () => root.render(<Section lens="engineer" area="Time" late />))
    await settle()
    expect(cardStates()).toEqual([true, true, true])
    // Only the section's result cards follow the lens; an authoring form keeps its own state.
    expect(container.querySelector<HTMLDetailsElement>('details.other-disclosure')?.open).toBe(false)
    expect(container.querySelector<HTMLDetailsElement>('details.run-annotations-panel')?.open).toBe(false)

    // The same cards and words, whichever audience reads them.
    await act(async () => root.render(<Section lens="executive" area="Time" late />))
    await settle()
    expect(cardStates()).toEqual([false, false, false])
    const collapsedText = container.textContent
    await act(async () => root.render(<Section lens="engineer" area="Time" late />))
    await settle()
    expect(container.textContent).toBe(collapsedText)

    // Executive shows Verdict and Performance as authored: their main
    // panels open, detail cards as each is written. Returning there from
    // Engineer on the same mounted page restores that, card by card.
    expect(cardStates()).toEqual([true, true, true])
    await act(async () => root.render(<Section lens="executive" area="Performance" late />))
    await settle()
    expect(cardStates()).toEqual([false, true, false])
    await act(async () => root.render(<Section lens="engineer" area="Performance" late />))
    await settle()
    expect(cardStates()).toEqual([true, true, true])
    await act(async () => root.render(<Section lens="audit" area="Verdict" late />))
    await settle()
    expect(cardStates()).toEqual([false, true, false])
  })

  it('never counts a card the page opened itself (a deep link) as authored open', async () => {
    // The page's focus effect opens and focuses its target before the hook first sees the panel.
    function Linked({ lens }: { lens: ReportLens }) {
      const [panel, setPanel] = useState<HTMLElement | null>(null)
      useLayoutEffect(() => {
        const card = document.getElementById('linked-card') as HTMLDetailsElement | null
        if (card && !card.dataset.jumped) {
          card.dataset.jumped = 'yes'
          card.open = true
          card.querySelector('summary')?.focus()
        }
      }, [])
      useReportLensExpansion(panel, lensCardState(lens, 'Performance'), lens)
      return <section ref={setPanel}><details id="linked-card" className="run-report-disclosure"><summary tabIndex={0}>Iteration replay</summary><p>iterations</p></details></section>
    }
    const card = () => container.querySelector<HTMLDetailsElement>('#linked-card')!
    await act(async () => root.render(<Linked lens="executive" />))
    await settle()
    // The focused jump target stays open.
    expect(card().open).toBe(true)
    ;(document.activeElement as HTMLElement | null)?.blur()
    await act(async () => root.render(<Linked lens="engineer" />))
    await settle()
    expect(card().open).toBe(true)
    // Back to as authored: closed, as its markup says.
    await act(async () => root.render(<Linked lens="executive" />))
    await settle()
    expect(card().open).toBe(false)
  })

  it('leaves an unconfigured Journey risk policy form alone', async () => {
    function Journey({ lens }: { lens: ReportLens }) {
      const [panel, setPanel] = useState<HTMLElement | null>(null)
      useReportLensExpansion(panel, lensCardState(lens, 'Performance'), lens)
      return <section ref={setPanel}><details className="run-report-disclosure journey-risk"><summary>Journey risk</summary><form aria-label="Journey policy" /></details></section>
    }
    await act(async () => root.render(<Journey lens="engineer" />))
    await settle()
    expect(container.querySelector<HTMLDetailsElement>('details.journey-risk')?.open).toBe(false)
  })

  it('keeps a reader toggle until the lens or section changes, and leaves a focused card open', async () => {
    await act(async () => root.render(<Section lens="executive" area="Time" late={false} />))
    await settle()
    const [first] = Array.from(container.querySelectorAll<HTMLDetailsElement>('details.run-report-disclosure'))
    first.open = true
    await act(async () => root.render(<Section lens="executive" area="Time" late />))
    await settle()
    expect(cardStates()).toEqual([true, false, false])

    await act(async () => root.render(<Section lens="engineer" area="Time" late />))
    await settle()
    const summary = container.querySelector<HTMLElement>('details.run-report-disclosure summary')!
    summary.tabIndex = 0
    summary.focus()
    await act(async () => root.render(<Section lens="executive" area="Time" late />))
    await settle()
    expect(cardStates()).toEqual([true, false, false])
  })
})
