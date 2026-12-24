// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RunReportFindings from './RunReportFindings'
import type { RankedFinding } from './findingsModel'

const SAMPLE_FINDINGS: RankedFinding[] = [
  {
    id: 'minor-throughput',
    severity: 'minor',
    sentence: 'Throughput fell short of target in 2 stages.',
    jump: { section: 'performance', label: 'Inspect timeline' },
  },
  {
    id: 'major-sla',
    severity: 'major',
    sentence: 'Alpha transaction exceeded P95 SLA threshold.',
    jump: { section: 'performance', focus: 'action-summary', label: 'Review SLA scoreboard' },
  },
  {
    id: 'info-anatomy',
    severity: 'info',
    sentence: 'Checkout: P95 tail is elevated.',
    jump: { section: 'time', focus: 'time-anatomy', transaction: 'Checkout', label: 'Open time anatomy' },
  },
  {
    id: 'analyst-note',
    severity: 'minor',
    curated: true,
    sentence: 'Reviewed by SRE team during release sign-off.',
  },
]

describe('RunReportFindings', () => {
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

  it('renders loading and empty states cleanly without form controls', async () => {
    await act(async () => {
      root.render(<RunReportFindings findings={null} onJump={vi.fn()} />)
    })
    expect(container.textContent).toContain('Findings will appear when the report loads.')

    await act(async () => {
      root.render(<RunReportFindings findings={[]} onJump={vi.fn()} />)
    })
    expect(container.textContent).toContain('No findings')
    expect(container.querySelectorAll('input, select, textarea')).toHaveLength(0)
  })

  it('names the area of a device finding', async () => {
    await act(async () => {
      root.render(<RunReportFindings findings={[{ id: 'device-hot', severity: 'minor', sentence: 'Hot.', jump: { section: 'device', label: 'Review device results' } }]} onJump={vi.fn()} />)
    })
    const cells = Array.from(container.querySelectorAll('tbody tr[data-finding-id] td, tbody tr[data-finding-id] th'), cell => cell.textContent?.trim())
    expect(cells).toContain('Device')
  })

  it('renders a structured sortable table with area pills, severity summary, and action jumps', async () => {
    const onJump = vi.fn()
    await act(async () => {
      root.render(
        <RunReportFindings
          findings={SAMPLE_FINDINGS}
          onJump={onJump}
          notEvaluated={[{ id: 'server_share_high', reason: 'no request phases were recorded' }]}
        />,
      )
    })

    expect(container.querySelectorAll('input, select, textarea')).toHaveLength(0)
    expect(container.querySelector('.run-report-findings-badges')?.textContent).toContain('1 Major')
    expect(container.querySelector('.run-report-findings-badges')?.textContent).toContain('2 Minor')
    expect(container.querySelector('.run-report-findings-badges')?.textContent).toContain('1 Info')

    const rowIds = () =>
      Array.from(container.querySelectorAll<HTMLElement>('tbody tr[data-finding-id]')).map(row => row.getAttribute('data-finding-id'))
    expect(rowIds()).toEqual(['minor-throughput', 'major-sla', 'info-anatomy', 'analyst-note'])

    const sortButton = (label: string) =>
      Array.from(container.querySelectorAll<HTMLButtonElement>('thead th button')).find(btn => btn.textContent?.includes(label))!

    // Sort by Severity descending (Major -> Minor -> Info)
    await act(async () => { sortButton('Severity').click() })
    expect(sortButton('Severity').closest('th')?.getAttribute('aria-sort')).toBe('descending')
    expect(rowIds()).toEqual(['major-sla', 'minor-throughput', 'analyst-note', 'info-anatomy'])

    // Toggle Severity ascending (Info -> Minor -> Major)
    await act(async () => { sortButton('Severity').click() })
    expect(sortButton('Severity').closest('th')?.getAttribute('aria-sort')).toBe('ascending')
    expect(rowIds()[0]).toBe('info-anatomy')

    // Sort by Finding sentence alphabetically
    await act(async () => { sortButton('Finding').click() })
    expect(sortButton('Finding').closest('th')?.getAttribute('aria-sort')).toBe('ascending')
    expect(rowIds()).toEqual(['major-sla', 'info-anatomy', 'analyst-note', 'minor-throughput'])

    // Sort by Area
    await act(async () => { sortButton('Area').click() })
    expect(sortButton('Area').closest('th')?.getAttribute('aria-sort')).toBe('ascending')

    // Sort by Action
    await act(async () => { sortButton('Action').click() })
    expect(sortButton('Action').closest('th')?.getAttribute('aria-sort')).toBe('ascending')

    // Clicking the action jump button inside a finding row invokes onJump
    const checkoutRow = container.querySelector<HTMLElement>('tr[data-finding-id="info-anatomy"]')!
    expect(checkoutRow.querySelectorAll('button')).toHaveLength(1)
    await act(async () => { checkoutRow.querySelector('button')!.click() })
    expect(onJump).toHaveBeenCalledWith(SAMPLE_FINDINGS[2].jump)

    // Analyst chip and not-evaluated disclosure are preserved
    expect(container.querySelector('tr[data-finding-id="analyst-note"] .ux-type-chip')?.textContent).toBe('Analyst')
    expect(container.querySelector('.run-report-findings-not-evaluated')?.textContent).toContain('no request phases were recorded')
  })

  it('lazy-loads findings incrementally on scroll inside the fixed scroll container and resets on sort', async () => {
    const manyFindings: RankedFinding[] = Array.from({ length: 16 }, (_, index) => ({
      id: `finding-${index + 1}`,
      severity: index % 3 === 0 ? 'major' : index % 3 === 1 ? 'minor' : 'info',
      sentence: `Finding ${String(index + 1).padStart(2, '0')} observed bottleneck.`,
      jump: { section: 'performance', label: 'Inspect timeline' },
    }))

    await act(async () => {
      root.render(<RunReportFindings findings={manyFindings} onJump={vi.fn()} />)
    })

    const countRows = () => container.querySelectorAll('tbody tr[data-finding-id]').length
    expect(countRows()).toBe(7)
    expect(container.querySelector('.run-report-findings-count')?.textContent).toBe('Showing 7 of 16')
    expect(container.querySelector('[data-testid="findings-lazy-sentinel"]')?.textContent).toContain('9 remaining')

    const scrollBox = container.querySelector<HTMLElement>('[data-testid="run-report-findings-scroll"]')!
    Object.defineProperty(scrollBox, 'clientHeight', { value: 264, configurable: true })
    Object.defineProperty(scrollBox, 'scrollHeight', { value: 600, configurable: true })
    scrollBox.scrollTop = 340
    await act(async () => {
      scrollBox.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(countRows()).toBe(14)
    expect(container.querySelector('.run-report-findings-count')?.textContent).toBe('Showing 14 of 16')

    // Second scroll loads final 2 items and clears sentinel
    scrollBox.scrollTop = 400
    await act(async () => {
      scrollBox.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(countRows()).toBe(16)
    expect(container.querySelector('.run-report-findings-count')?.textContent).toBe('16 findings')
    expect(container.querySelector('[data-testid="findings-lazy-sentinel"]')).toBeNull()

    // Re-sorting resets visible batch back to 7
    const findingSortBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('thead th button'))
      .find(btn => btn.textContent?.includes('Finding'))!
    await act(async () => { findingSortBtn.click() })
    expect(countRows()).toBe(7)
  })
})
