// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'

import type { RunArchiveReport, RunArchiveSLARow } from '../../../types'
import { collapseTransactions } from '../transactionCollapseModel'
import { csiReport } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import SlaMarginChart from './SlaMarginChart'

afterEach(unmountAll)

function row(name: string, p95: number): RunArchiveSLARow {
  return { name, volume: 10, p95_ms: p95, sla_ms: 100, has_sla: true, error_pct: 0, result: '', result_kind: p95 > 100 ? 'fail' : 'pass' }
}

describe('SlaMarginChart', () => {
  it('draws the worst criterion first, coloured by kind, with its margin', async () => {
    const container = await mount(<SlaMarginChart report={csiReport} collapsed={collapseTransactions(csiReport)} />)
    const items = [...container.querySelectorAll('.rr-sla-margin-row')]
    expect(items.map(item => item.getAttribute('data-kind'))).toEqual(['fail', 'fail', 'pass', 'pass'])
    expect(items[0].textContent).toContain('CSI_Inquiry')
    expect(items[0].textContent).toContain('1,149 ms')
    expect(items[0].textContent).toContain('44% over')
    expect(items[0].querySelector('rect.rr-chart-kind-fail')).not.toBeNull()
    // The limit marker sits at 100% of a 200% scale.
    expect(items[0].querySelector('line.rr-chart-limit')?.getAttribute('x1')).toBe('100')
    expect(container.querySelector('figure')?.getAttribute('aria-label')).toContain('percentage of its limit')
  })

  it('shows the worst 12 and the rest on "Show all", with a break mark past 200%', async () => {
    const sla_rows = Object.fromEntries(Array.from({ length: 15 }, (_, index) => [`T${index}`, row(`T${index}`, 50 + index * 20)]))
    const report = { manifest: { provenance: {} }, sla_rows } as unknown as RunArchiveReport
    const container = await mount(<SlaMarginChart report={report} />)
    const names = () => [...container.querySelectorAll('.rr-sla-margin-label strong')].map(node => node.textContent)
    expect(names()).toHaveLength(12)
    expect(names()[0]).toBe('T14')
    expect(container.querySelectorAll('.rr-sla-margin-break')).toHaveLength(7)
    await click(buttonByText(container, 'Show all 15'))
    expect(names()).toHaveLength(15)
    expect(names()[14]).toBe('T0')
  })

  it('lists transactions without a rule under "No SLA"', async () => {
    const report = { manifest: { provenance: {} }, sla_rows: { A: row('A', 120), B: { ...row('B', 50), has_sla: false, result_kind: 'no_sla' } } } as unknown as RunArchiveReport
    const container = await mount(<SlaMarginChart report={report} />)
    expect(container.querySelector('.rr-sla-margin-nosla')?.textContent).toBe('No SLA: B')
  })

  it('states that no criteria were configured and draws nothing', async () => {
    const report = { manifest: { provenance: {} }, sla_rows: { A: { ...row('A', 50), has_sla: false, result_kind: 'no_sla' } } } as unknown as RunArchiveReport
    const container = await mount(<SlaMarginChart report={report} />)
    expect(container.textContent).toContain('No acceptance criteria were configured.')
    expect(container.querySelector('svg')).toBeNull()
  })

  it('switches to a data table', async () => {
    const container = await mount(<SlaMarginChart report={csiReport} collapsed={collapseTransactions(csiReport)} />)
    await click(buttonByText(container, 'View as table'))
    const cells = [...container.querySelectorAll('tbody tr')].map(tr => [...tr.children].map(cell => cell.textContent))
    expect(cells[0]).toEqual(['CSI_Inquiry', 'P95 response time', '1,149 ms', '800 ms', '44% over', 'Fail'])
  })
})
