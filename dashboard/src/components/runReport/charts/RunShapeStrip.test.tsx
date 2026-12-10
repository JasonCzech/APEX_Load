// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import { buildBreachWindows } from '../runReportModel'
import { RUN_START_MS, SLA_MS, csiStages } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import RunShapeStrip from './RunShapeStrip'
import { listedBreachWindows, RUN_SHAPE_MAX_POINTS, runShapePoints, runShapeStagesFromHistory, runShapeWindowAt, steppedAreaPath, sustainedBreachWindows, sustainedWindowMs } from './runShapeModel'

afterEach(unmountAll)

/** Ten one-minute stages of 2..20 VUsers, a sample every second; P95 passes 800 ms from stage 7. */
function history(): MetricsHistoryPoint[] {
  return Array.from({ length: 600 }, (_, index) => {
    const stage = Math.floor(index / 60)
    const timestampMs = RUN_START_MS + index * 1000
    return {
      time: new Date(timestampMs).toISOString(), timestampMs, vusers: (stage + 1) * 2, tps: 1, avgMs: 300, errorPct: stage >= 8 ? 2 : 0,
      p50: 300, p90: 500, p95: stage >= 6 ? 900 + (index % 7) : 500 + stage * 30, p99: 1000,
    }
  })
}

const at = (ms: number) => ms - RUN_START_MS

/** A null value between two drawn values. */
function linePathBreaks(points: readonly { value: number | null }[]): boolean {
  return points.some((point, index) => point.value === null && points.slice(0, index).some(p => p.value !== null) && points.slice(index).some(p => p.value !== null))
}

describe('runShapePoints', () => {
  it('samples to at most 300 points and keeps both ends', () => {
    const points = runShapePoints(history(), 'p95')
    expect(points.length).toBeLessThanOrEqual(RUN_SHAPE_MAX_POINTS)
    expect(points[0].t).toBe(RUN_START_MS)
    expect(points[points.length - 1].t).toBe(RUN_START_MS + 599_000)
  })

  it('keeps a gap through sampling and never bridges a missing VUser count', () => {
    const data = history()
    for (let index = 200; index < 260; index += 1) data[index] = { ...data[index], p95: undefined, vusers: Number.NaN }
    const points = runShapePoints(data, 'p95')
    const gap = points.find(point => point.t === RUN_START_MS + 200_000)
    expect(gap).toEqual({ t: RUN_START_MS + 200_000, vusers: null, value: null })
    const area = steppedAreaPath(points, t => t - RUN_START_MS, value => -value, 0, points[points.length - 1].t)
    expect(area.match(/Z/g)).toHaveLength(2)
    expect(linePathBreaks(points)).toBe(true)
  })

  it('reads load level changes from the history', () => {
    const stages = runShapeStagesFromHistory(history(), RUN_START_MS)
    expect(stages).toHaveLength(9)
    expect(stages[0]).toEqual({ atMs: RUN_START_MS + 60_000, label: '4 VUsers from 1:00' })
  })

  it('folds a continuous ramp into one entry and ignores a one-sample blip', () => {
    const base = history()[0]
    const counts = [1, 1, 2, 3, 4, 5, 6, 6, 6, 5, 6, 6, 1]
    const data = counts.map((vusers, index) => ({ ...base, timestampMs: RUN_START_MS + index * 1000, vusers }))
    expect(runShapeStagesFromHistory(data, RUN_START_MS)).toEqual([
      { atMs: RUN_START_MS + 2000, label: 'ramp 1→6 VUsers, 0:02–0:06' },
      { atMs: RUN_START_MS + 12_000, label: '1 VUser from 0:12' },
    ])
  })

  it('folds a run that never holds a level for long into one ramp', () => {
    const base = history()[0]
    const data = Array.from({ length: 120 }, (_, index) => ({ ...base, timestampMs: RUN_START_MS + index * 1000, vusers: 10 + index }))
    const stairs = Array.from({ length: 60 }, (_, index) => [index, index]).flat().map((vusers, index) => ({ ...base, timestampMs: RUN_START_MS + index * 1000, vusers }))
    expect(runShapeStagesFromHistory(data, RUN_START_MS)).toHaveLength(1)
    // Sixty two-sample steps are a ramp, not sixty stages.
    expect(runShapeStagesFromHistory(stairs, RUN_START_MS)).toEqual([{ atMs: RUN_START_MS + 2000, label: 'ramp 0→59 VUsers, 0:02–1:58' }])
  })

  it('keeps the plateaus of a fine staircase', () => {
    const base = history()[0]
    // 1..30 VUsers, each held 3 s, then 30 held for 60 s.
    const counts = [...Array.from({ length: 30 }, (_, index) => [index + 1, index + 1, index + 1]).flat(), ...Array(60).fill(30)]
    const data = counts.map((vusers, index) => ({ ...base, timestampMs: RUN_START_MS + index * 1000, vusers }))
    expect(runShapeStagesFromHistory(data, RUN_START_MS)).toEqual([{ atMs: RUN_START_MS + 3000, label: 'ramp 1→30 VUsers, 0:03–1:27' }])
  })

  it('leaves out resource-only samples', () => {
    const data = history().slice(0, 3)
    data[1] = { ...data[1], resourceSampleOnly: 1 }
    expect(runShapePoints(data, 'p95').map(point => point.t)).toEqual([data[0].timestampMs, data[2].timestampMs])
  })
})

describe('runShapeWindowAt', () => {
  const points = [0, 1000, 2000, 3000].map(t => ({ t: RUN_START_MS + t, vusers: 1, value: 1 }))
  it('opens the breach band under the click', () => {
    expect(runShapeWindowAt(points, [{ start: RUN_START_MS + 1000, end: RUN_START_MS + 2000 }], RUN_START_MS + 1500, RUN_START_MS)).toEqual({ from: 1000, to: 2000 })
  })
  it('otherwise opens the interval around the nearest point', () => {
    expect(runShapeWindowAt(points, [], RUN_START_MS + 2900, RUN_START_MS)).toEqual({ from: 2000, to: 3000 })
    expect(runShapeWindowAt([], [], 0, 0)).toBeNull()
  })
})

/** CSI-like: per-second P95 that flickers around the 800 ms limit; over it most of the time from 4:00, with a 40 s dip at 7:00. */
function spiky(): MetricsHistoryPoint[] {
  return history().map((point, index) => {
    const flicker = [760, 850, 900, 790, 880, 830, 770][index % 7]
    const p95 = index < 240 ? 500 + (index % 5) * 80 : index >= 420 && index < 460 ? 600 + (index % 3) * 150 : flicker
    return { ...point, p95 }
  })
}

describe('sustainedBreachWindows', () => {
  it('turns a spiky per-second P95 into a handful of sustained periods', () => {
    const data = spiky()
    // Per sample, it is a band every few seconds.
    expect(buildBreachWindows(data, SLA_MS, undefined, point => point.timestampMs!).length).toBeGreaterThan(50)
    const windows = sustainedBreachWindows(data, 'p95', SLA_MS)
    expect(windows).toHaveLength(2)
    expect(windows[0].start - RUN_START_MS).toBeGreaterThanOrEqual(235_000)
    expect(windows[0].start - RUN_START_MS).toBeLessThanOrEqual(250_000)
    expect(windows[1].end).toBe(RUN_START_MS + 599_000)
  })

  it('smooths over 1% of a long run and merges periods closer than that', () => {
    const long = Array.from({ length: 3600 }, (_, index) => ({ time: String(index), timestampMs: RUN_START_MS + index * 1000, p95: 900 }) as MetricsHistoryPoint)
    expect(sustainedWindowMs(long)).toBeCloseTo(35_990, 0)
    expect(sustainedWindowMs(history())).toBe(15_000)
    // Two over-limit stretches 20 s apart are one period at a 36 s window.
    for (let index = 1000; index < 1020; index += 1) long[index] = { ...long[index], p95: 100 }
    expect(sustainedBreachWindows(long, 'p95', SLA_MS)).toHaveLength(1)
  })

  it('lists the longest first, then by time', () => {
    const windows = [{ start: 0, end: 10 }, { start: 20, end: 50 }, { start: 60, end: 70 }]
    expect(listedBreachWindows(windows, 2)).toEqual([{ start: 20, end: 50 }, { start: 0, end: 10 }])
  })
})

describe('RunShapeStrip', () => {
  it('draws a band per breach window, the limit rule and the stage ticks', async () => {
    const data = history()
    const windows = sustainedBreachWindows(data, 'p95', SLA_MS)
    expect(windows).toEqual([{ start: RUN_START_MS + 360_000, end: RUN_START_MS + 599_000 }])
    const container = await mount(<RunShapeStrip history={data} slaMs={SLA_MS} stages={csiStages} />)
    const bands = [...container.querySelectorAll('.rr-run-shape-band')]
    expect(bands.map(band => [Number(band.getAttribute('data-start')), Number(band.getAttribute('data-end'))])).toEqual(windows.map(window => [window.start, window.end]))
    expect(container.querySelector('line.rr-chart-limit')).not.toBeNull()
    // The first stage starts with the run, so it carries no tick.
    expect(container.querySelectorAll('.rr-run-shape-stage')).toHaveLength(9)
    expect(container.querySelector('svg')?.getAttribute('aria-label')).toBe('Run shape: VUsers and P95 response time')
  })

  it('emits the window under a click, in milliseconds from the run start', async () => {
    const data = history()
    const windows = sustainedBreachWindows(data, 'p95', SLA_MS)
    const onSelectWindow = vi.fn()
    const container = await mount(<RunShapeStrip history={data} slaMs={SLA_MS} stages={csiStages} onSelectWindow={onSelectWindow} />)
    const hit = container.querySelector<HTMLButtonElement>('.rr-run-shape-hit')
    expect(hit).not.toBeNull()
    hit!.getBoundingClientRect = () => ({ left: 0, top: 0, width: 600, height: 90, right: 600, bottom: 90, x: 0, y: 0, toJSON: () => ({}) })
    // 90% of the run is inside the breach band.
    await click(hit, { clientX: 540 })
    expect(onSelectWindow).toHaveBeenLastCalledWith({ from: at(windows[0].start), to: at(windows[0].end) })
    // 10% of the run is not: the interval around the nearest sample.
    await click(hit, { clientX: 60 })
    const window = onSelectWindow.mock.lastCall![0] as { from: number; to: number }
    expect(window.from).toBeLessThanOrEqual(59_900)
    expect(window.to).toBeGreaterThanOrEqual(59_900)
    expect(window.to - window.from).toBeLessThan(10_000)
    // A keyboard press opens the whole run.
    await click(hit, { detail: 0 })
    expect(onSelectWindow).toHaveBeenLastCalledWith({ from: 0, to: 599_000 })
    await click(buttonByText(container, 'Breach 6:00–9:59'))
    expect(onSelectWindow).toHaveBeenLastCalledWith({ from: 360_000, to: 599_000 })
  })

  it('derives the stage ticks from the history and lists their labels outside the click target', async () => {
    const container = await mount(<RunShapeStrip history={history()} slaMs={SLA_MS} runStartMs={RUN_START_MS} onSelectWindow={vi.fn()} />)
    expect(container.querySelectorAll('.rr-run-shape-stage')).toHaveLength(9)
    expect(container.querySelector('.rr-run-shape-stages')?.textContent).toContain('4 VUsers from 1:00 · 6 VUsers from 2:00')
    expect(container.querySelector('.rr-run-shape-hit .rr-run-shape-stages')).toBeNull()
  })

  it('with both limits, bands only the P95 breaches it draws', async () => {
    const data = history()
    // Error rate breaches from 1:00 here as well; the strip draws P95, so it bands P95 only.
    for (let index = 60; index < 120; index += 1) data[index] = { ...data[index], errorPct: 5 }
    const p95Only = sustainedBreachWindows(data, 'p95', SLA_MS)
    const container = await mount(<RunShapeStrip history={data} slaMs={SLA_MS} errorLimitPct={1} />)
    const bands = [...container.querySelectorAll('.rr-run-shape-band')].map(band => [Number(band.getAttribute('data-start')), Number(band.getAttribute('data-end'))])
    expect(bands).toEqual(p95Only.map(window => [window.start, window.end]))
  })

  it('draws the report\'s sustained periods when it has them (EX5.3)', async () => {
    const data = history()
    const server = [{ start: RUN_START_MS + 120_000, end: RUN_START_MS + 180_000 }, { start: RUN_START_MS + 400_000, end: RUN_START_MS + 420_000 }]
    const container = await mount(<RunShapeStrip history={data} slaMs={SLA_MS} stages={[]} sustainedWindows={server} />)
    const bands = [...container.querySelectorAll('.rr-run-shape-band')].map(band => [Number(band.getAttribute('data-start')), Number(band.getAttribute('data-end'))])
    expect(bands).toEqual(server.map(window => [window.start, window.end]))
    // Without a limit there is still nothing to band.
    const unlimited = await mount(<RunShapeStrip history={data} stages={[]} sustainedWindows={server} />)
    expect(unlimited.querySelector('.rr-run-shape-band')).toBeNull()
  })

  it('draws no rule and no bands without a limit', async () => {
    const data = history()
    const container = await mount(<RunShapeStrip history={data} stages={[]} />)
    expect(container.querySelector('line.rr-chart-limit')).toBeNull()
    expect(container.querySelector('.rr-run-shape-band')).toBeNull()
  })

  it('draws error rate, and says so, when the run is judged on error rate alone', async () => {
    const data = history()
    const container = await mount(<RunShapeStrip history={data} errorLimitPct={1} stages={[]} />)
    expect(container.querySelector('svg')?.getAttribute('aria-label')).toBe('Run shape: VUsers and error rate')
    expect(container.querySelector('figcaption')?.textContent).toBe('Run shape: VUsers and error rate')
    expect(container.querySelectorAll('.rr-run-shape-band')).toHaveLength(1)
  })

  it('is omitted without history', async () => {
    const container = await mount(<RunShapeStrip history={[]} slaMs={SLA_MS} />)
    expect(container.innerHTML).toBe('')
  })

  it('lists at most six sustained breaches, longest first, and counts the rest', async () => {
    // 40 s over, 40 s under, for ten minutes: eight periods.
    const data = history().map((point, index) => ({ ...point, p95: Math.floor(index / 40) % 2 === 0 ? 900 + (index % 2) * 10 : 500 }))
    const onSelectWindow = vi.fn()
    const container = await mount(<RunShapeStrip history={data} slaMs={SLA_MS} runStartMs={RUN_START_MS} onSelectWindow={onSelectWindow} />)
    expect(container.querySelectorAll('.rr-run-shape-band')).toHaveLength(8)
    const buttons = [...container.querySelectorAll('[aria-label="Breach windows"] button')]
    expect(buttons).toHaveLength(6)
    expect(container.querySelector('[data-more-bands]')?.textContent).toContain('and 2 shorter periods')
    // The hit target still opens any band, listed or not.
    const hit = container.querySelector<HTMLButtonElement>('.rr-run-shape-hit')!
    hit.getBoundingClientRect = () => ({ left: 0, top: 0, width: 599, height: 90, right: 599, bottom: 90, x: 0, y: 0, toJSON: () => ({}) })
    await click(hit, { clientX: 570 })
    const window = onSelectWindow.mock.lastCall![0] as { from: number; to: number }
    expect(window.from).toBeLessThanOrEqual(570_000)
    expect(window.to).toBeGreaterThanOrEqual(570_000)
  })

  it('says the bands are sustained breaches in its description', async () => {
    const container = await mount(<RunShapeStrip history={spiky()} slaMs={SLA_MS} />)
    expect(container.innerHTML).toContain('2 periods where P95 response time stayed over the 800 ms limit')
  })
})

describe('run shape across a lost interval', () => {
  const at = (second: number, p95: number | null, vusers = 4): MetricsHistoryPoint => ({ time: String(second), timestampMs: RUN_START_MS + second * 1000, vusers, tps: 1, avgMs: p95, errorPct: 0, p50: p95, p90: p95, p95, p99: p95 })
  const lost = (second: number): MetricsHistoryPoint => ({ time: 'lost', timestampMs: RUN_START_MS + second * 1000, vusers: Number.NaN, tps: null, avgMs: null, errorPct: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 })

  it('keeps the VUser level across the marker and breaks the metric line there', () => {
    const points = runShapePoints([at(1, 500), at(2, 500), lost(3), at(4, 600, 6)], 'p95')
    expect(points.map(point => point.vusers)).toEqual([4, 4, 4, 6])
    expect(points.map(point => point.value)).toEqual([500, 500, null, 600])
  })

  it('does not take a rolling median, or a sustained period, across a lost interval', () => {
    const before = Array.from({ length: 10 }, (_, index) => at(index, 900))
    const after = Array.from({ length: 10 }, (_, index) => at(12 + index, 900))
    const windows = sustainedBreachWindows([...before, lost(11), ...after], 'p95', 800, 15_000)
    expect(windows).toEqual([
      { start: RUN_START_MS, end: RUN_START_MS + 9_000 },
      { start: RUN_START_MS + 12_000, end: RUN_START_MS + 21_000 },
    ])
    // Without the marker it is one period.
    expect(sustainedBreachWindows([...before, ...after], 'p95', 800, 15_000)).toHaveLength(1)
  })
})

