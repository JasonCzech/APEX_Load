import { describe, expect, it } from 'vitest'

import type { MetricsHistoryPoint } from '../../types'
import { timelineOverlayBands, type TimelineOverlay } from './timelineOverlays'

const at = (seconds: number) => Date.UTC(2026, 11, 21, 10, 0, seconds)
const points: MetricsHistoryPoint[] = [5, 10, 15, 20].map(seconds => ({ time: `00:${String(seconds).padStart(2, '0')}`, timestampMs: at(seconds) }) as MetricsHistoryPoint)

describe('device event overlays', () => {
  it('places a crash or launch marker on the interval that holds it, and drops events outside the run', () => {
    const overlays: TimelineOverlay[] = [
      { id: 'crash', kind: 'device_event', start: at(11), label: 'Pixel 8: App crash · Checkout', tone: 'danger', ref: 'device-step:lane\u0000e1' },
      { id: 'launch', kind: 'device_event', start: at(1), label: 'Pixel 8: Cold launch 812 ms', tone: 'accent' },
      { id: 'late', kind: 'device_event', start: at(90), label: 'After the run', tone: 'warning' },
    ]
    const bands = timelineOverlayBands(overlays, points)
    expect(bands.map(band => [band.overlay.id, band.x1, band.x2])).toEqual([
      ['crash', '00:15', undefined],
      ['launch', '00:05', undefined],
    ])
    expect(bands.every(band => band.overlay.kind === 'device_event')).toBe(true)
  })

  it('maps device events by timestamp on a numeric axis too', () => {
    const bands = timelineOverlayBands([{ id: 'anr', kind: 'device_event', start: at(19), label: 'App not responding', tone: 'warning' }], points, point => point.timestampMs!)
    expect(bands).toHaveLength(1)
    expect(bands[0].x1).toBe(at(20))
  })
})
