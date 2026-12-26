// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { SLA_MS } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import ScalabilityCurve from './ScalabilityCurve'
import { reportScalability, scalabilityMarks, scalabilityPoints, type RunArchiveScalability } from './scalabilityCurveModel'

afterEach(unmountAll)

// Ten stages of 2..20 VUsers: throughput flattens from 14 VUsers and P95 passes 800 ms at 16.
const scalability: RunArchiveScalability = {
  points: [2, 4, 6, 8, 10, 12, 14, 16, 18, 20].map((vusers, index) => ({
    stage_index: index,
    vusers,
    throughput: Math.min(vusers, 14) * 1.5,
    p95_ms: vusers < 16 ? 400 + vusers * 20 : 900 + vusers * 10,
    p95_group: 'csi',
    partial: vusers === 20,
  })),
  throughput_basis: 'script_transactions',
  sla_ms: SLA_MS,
  knee_at_vusers: 14,
  knee_marginal_throughput: 0.2,
  median_marginal_throughput: 1.5,
  sla_crossed_at_vusers: 16,
}

describe('scalabilityCurveModel', () => {
  it('reads the marks as the server sent them, with the knee\'s marginal throughput', () => {
    expect(scalabilityMarks(scalability)).toEqual([
      { kind: 'knee', vusers: 14, label: 'Knee at 14 VUsers', detail: 'Throughput gained 0.2/s per added VUser there, against 1.5/s per added VUser before it.' },
      { kind: 'sla', vusers: 16, label: 'SLA crossed at 16 VUsers', detail: undefined },
    ])
    expect(scalabilityMarks({ points: [], throughput_basis: 'script_transactions', knee_at_vusers: null })).toEqual([])
    expect(scalabilityMarks({ points: [], throughput_basis: 'script_transactions', knee_at_vusers: 14, knee_last_good_vusers: 12, knee_marginal_throughput: 0.2, median_marginal_throughput: 1.5 }))
      .toEqual([{ kind: 'knee', vusers: 14, label: 'Knee between 12 and 14 VUsers', detail: 'Throughput gained 0.2/s per added VUser past it, against 1.5/s per added VUser before it.' }])
  })

  it('reads report.scalability, and a stage with no percentile as a missing P95', () => {
    expect(reportScalability({ scalability } as unknown as RunArchiveReport)).toBe(scalability)
    expect(reportScalability({} as RunArchiveReport)).toBeUndefined()
    const points = scalabilityPoints({ points: [{ stage_index: 0, vusers: 2, throughput: Number.NaN, p95_ms: 1 }, { stage_index: 1, vusers: 4, throughput: 3, p95_ms: 0 }], throughput_basis: 'script_transactions' })
    expect(points).toEqual([{ stageIndex: 1, vusers: 4, throughput: 3, p95: null, p95Group: undefined, partial: false, rampDown: false }])
  })
})

describe('ScalabilityCurve', () => {
  it('draws a point per stage on two axes, hollow for partial stages, with the server limit and both marks', async () => {
    const container = await mount(<ScalabilityCurve scalability={scalability} />)
    expect(container.querySelectorAll('.rr-scalability-throughput-marker')).toHaveLength(10)
    expect(container.querySelectorAll('.rr-scalability-p95-marker')).toHaveLength(10)
    expect(container.querySelectorAll('[data-partial="true"]')).toHaveLength(1)
    expect(container.querySelector('line.rr-chart-limit')?.getAttribute('stroke-dasharray')).toBe('4 3')
    const marks = [...container.querySelectorAll('.rr-scalability-mark')]
    expect(marks.map(mark => [mark.getAttribute('data-vusers'), mark.textContent])).toEqual([['14', 'Knee at 14 VUsers'], ['16', 'SLA crossed at 16 VUsers']])
    expect(container.querySelector('svg')?.getAttribute('aria-label')).toContain('Knee at 14 VUsers: Throughput gained 0.2/s')
    expect(container.textContent).toContain('Hollow markers are partial stages')
    expect(container.textContent).not.toContain('all recorded rows')
  })

  it('breaks the P95 line at a stage with no percentile and keeps its throughput point', async () => {
    const points = scalability.points.map(point => point.vusers === 10 ? { ...point, p95_ms: 0, p95_group: '' } : point)
    const container = await mount(<ScalabilityCurve scalability={{ ...scalability, points }} />)
    expect(container.querySelectorAll('.rr-scalability-throughput-marker')).toHaveLength(10)
    expect(container.querySelectorAll('.rr-scalability-p95-marker')).toHaveLength(9)
    expect(container.querySelector('path.rr-scalability-p95')?.getAttribute('d')?.match(/M/g)).toHaveLength(2)
  })

  it('draws ramp-down stages as their own series, so the ramp-up curve does not fold back', async () => {
    const rampDown = [{ stage_index: 10, vusers: 10, throughput: 14, p95_ms: 600, p95_group: 'csi', ramp_down: true }, { stage_index: 11, vusers: 2, throughput: 3, p95_ms: 450, p95_group: 'csi', ramp_down: true }]
    const container = await mount(<ScalabilityCurve scalability={{ ...scalability, points: [...scalability.points, ...rampDown] }} />)
    expect(container.querySelectorAll('[data-ramp-down="true"]')).toHaveLength(2)
    const rampUpLine = container.querySelector('path.rr-scalability-throughput:not(.rr-scalability-ramp-down-line)')?.getAttribute('d') ?? ''
    // Ten ramp-up points: one move and nine lines, never back to 10 VUsers after 20.
    expect(rampUpLine.match(/[ML]/g)).toHaveLength(10)
    expect(container.querySelector('path.rr-scalability-throughput.rr-scalability-ramp-down-line')?.getAttribute('stroke-dasharray')).toBe('1 3')
    expect(container.textContent).toContain('Ramp-down stages are drawn as a separate dotted series')
  })

  it('discloses a throughput that counts all recorded rows', async () => {
    const container = await mount(<ScalabilityCurve scalability={{ ...scalability, throughput_basis: 'transactions' }} />)
    expect(container.textContent).toContain('Throughput counts all recorded rows')
  })

  it('draws the curve without marks or limit when the server sent none', async () => {
    const container = await mount(<ScalabilityCurve scalability={{ points: scalability.points.slice(0, 3), throughput_basis: 'script_transactions' }} />)
    expect(container.querySelectorAll('.rr-scalability-throughput-marker')).toHaveLength(3)
    expect(container.querySelector('.rr-scalability-mark')).toBeNull()
    expect(container.querySelector('line.rr-chart-limit')).toBeNull()
  })

  it('opens the page table from "View as table" and keeps a data table for screen readers', async () => {
    const onViewTable = vi.fn()
    const container = await mount(<ScalabilityCurve scalability={scalability} onViewTable={onViewTable} />)
    expect(container.querySelector('.sr-only table')?.querySelectorAll('tbody tr')).toHaveLength(10)
    await click(buttonByText(container, 'View as table'))
    expect(onViewTable).toHaveBeenCalledTimes(1)
  })

  it('renders nothing without points', async () => {
    const container = await mount(<ScalabilityCurve scalability={{ points: [], throughput_basis: 'script_transactions' }} />)
    expect(container.innerHTML).toBe('')
  })
})
