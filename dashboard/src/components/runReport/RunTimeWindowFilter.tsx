import { useId, useMemo } from 'react'

import type { MetricsHistoryPoint } from '../../types'
import SegmentedControl from '../ux/SegmentedControl'
import type { TimelineBreachWindow } from './runReportModel'
import { computeWindowTelemetrySummary } from './runReportScopeModel'
import TimelineTimeRange from './TimelineTimeRange'

export interface RunTimeWindowFilterProps {
  data: readonly MetricsHistoryPoint[]
  startedAt?: string
  startIndex: number
  endIndex: number
  onRangeChange: (startIndex: number, endIndex: number) => void
  breachWindows?: readonly TimelineBreachWindow<number>[]
  timeFormat?: 'elapsed' | 'clock'
  onTimeFormatChange?: (next: 'elapsed' | 'clock') => void
}

function finiteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0s'
  const totalSec = Math.round(ms / 1000)
  const hrs = Math.floor(totalSec / 3600)
  const mins = Math.floor((totalSec % 3600) / 60)
  const secs = totalSec % 60
  if (hrs > 0) return `${hrs}h ${mins}m`
  if (mins > 0) return `${mins}m ${secs}s`
  return `${secs}s`
}

function formatPointStamp(
  point: MetricsHistoryPoint | undefined,
  startedAt: string | undefined,
  timeFormat: 'elapsed' | 'clock',
): string {
  if (!point) return '—'
  if (timeFormat === 'elapsed') {
    const startMs = startedAt ? Date.parse(startedAt) : Number.NaN
    const relMs = finiteNumber(point.relativeMs)
      ? point.relativeMs
      : finiteNumber(point.timestampMs) && Number.isFinite(startMs)
        ? Math.max(0, point.timestampMs - startMs)
        : undefined
    if (relMs !== undefined) {
      const totalSec = Math.max(0, Math.round(relMs / 1000))
      const mins = Math.floor(totalSec / 60)
      const secs = totalSec % 60
      return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
    }
  }
  return point.time || '—'
}

export default function RunTimeWindowFilter({
  data,
  startedAt,
  startIndex,
  endIndex,
  onRangeChange,
  breachWindows = [],
  timeFormat = 'elapsed',
  onTimeFormatChange,
}: RunTimeWindowFilterProps) {
  const startSliderId = useId()
  const endSliderId = useId()
  const maxIndex = Math.max(0, data.length - 1)
  const clampedStart = Math.max(0, Math.min(startIndex, maxIndex))
  const clampedEnd = Math.max(clampedStart, Math.min(endIndex, maxIndex))
  const isFiltered = clampedStart > 0 || (maxIndex > 0 && clampedEnd < maxIndex)

  const windowSlice = useMemo(
    () => (data.length > 0 ? data.slice(clampedStart, clampedEnd + 1) : []),
    [data, clampedStart, clampedEnd],
  )

  const summary = useMemo(() => computeWindowTelemetrySummary(windowSlice), [windowSlice])

  const minimap = useMemo(() => {
    const width = 264
    const height = 56
    if (data.length === 0) {
      return { width, height, vusersPath: '', tpsPath: '', errorMarkers: [] as number[], breachBands: [] as Array<{ x: number; w: number }> }
    }
    const maxVUsers = Math.max(1, ...data.map(p => (finiteNumber(p.vusers) ? p.vusers : 0)))
    const maxTps = Math.max(0.01, ...data.map(p => (finiteNumber(p.tps) ? p.tps : 0)))
    const xFor = (idx: number) => (maxIndex > 0 ? (idx / maxIndex) * width : width / 2)

    const vuserTopCoords: string[] = []
    const tpsCoords: string[] = []
    const errorMarkers: number[] = []

    const stride = data.length > 180 ? Math.ceil(data.length / 180) : 1
    for (let i = 0; i < data.length; i += stride) {
      const point = data[i]
      const x = xFor(i).toFixed(1)
      const vRatio = finiteNumber(point.vusers) ? Math.max(0, Math.min(1, point.vusers / maxVUsers)) : 0
      const vY = (height - 4 - vRatio * (height - 14)).toFixed(1)
      vuserTopCoords.push(`${i === 0 ? 'M' : 'L'}${x},${vY}`)

      if (finiteNumber(point.tps)) {
        const tRatio = Math.max(0, Math.min(1, point.tps / maxTps))
        const tY = (height - 4 - tRatio * (height - 14)).toFixed(1)
        tpsCoords.push(`${tpsCoords.length === 0 ? 'M' : 'L'}${x},${tY}`)
      }
      if (finiteNumber(point.errorPct) && point.errorPct > 0) {
        errorMarkers.push(xFor(i))
      }
    }
    if ((data.length - 1) % stride !== 0) {
      const last = data[maxIndex]
      const x = xFor(maxIndex).toFixed(1)
      const vRatio = finiteNumber(last.vusers) ? Math.max(0, Math.min(1, last.vusers / maxVUsers)) : 0
      vuserTopCoords.push(`L${x},${(height - 4 - vRatio * (height - 14)).toFixed(1)}`)
      if (finiteNumber(last.tps)) {
        const tRatio = Math.max(0, Math.min(1, last.tps / maxTps))
        tpsCoords.push(`L${x},${(height - 4 - tRatio * (height - 14)).toFixed(1)}`)
      }
    }

    const vusersPath = vuserTopCoords.length > 0 ? `${vuserTopCoords.join(' ')} L${width},${height - 2} L0,${height - 2} Z` : ''
    const tpsPath = tpsCoords.join(' ')

    const breachBands: Array<{ x: number; w: number }> = []
    if (breachWindows.length > 0 && maxIndex > 0) {
      for (const win of breachWindows) {
        const firstIdx = data.findIndex(p => finiteNumber(p.timestampMs) && p.timestampMs >= win.start)
        let lastIdx = -1
        for (let i = data.length - 1; i >= 0; i--) {
          const ts = data[i].timestampMs
          if (finiteNumber(ts) && ts <= win.end) {
            lastIdx = i
            break
          }
        }
        if (firstIdx >= 0 && lastIdx >= firstIdx) {
          const x = xFor(firstIdx)
          const w = Math.max(3, xFor(lastIdx) - x)
          breachBands.push({ x, w })
        }
      }
    }

    return { width, height, vusersPath, tpsPath, errorMarkers, breachBands }
  }, [data, maxIndex, breachWindows])

  const firstBreachIndices = useMemo<[number, number] | null>(() => {
    if (breachWindows.length === 0 || data.length === 0) return null
    const win = breachWindows[0]
    const firstIdx = data.findIndex(p => finiteNumber(p.timestampMs) && p.timestampMs >= win.start)
    let lastIdx = -1
    for (let i = data.length - 1; i >= 0; i--) {
      const ts = data[i].timestampMs
      if (finiteNumber(ts) && ts <= win.end) {
        lastIdx = i
        break
      }
    }
    if (firstIdx < 0 || lastIdx < firstIdx) return null
    return [firstIdx, lastIdx]
  }, [breachWindows, data])

  const peakLoadIndices = useMemo<[number, number] | null>(() => {
    if (data.length < 3) return null
    let peak = -1
    for (const point of data) {
      if (finiteNumber(point.vusers) && point.vusers > peak) peak = point.vusers
    }
    if (peak <= 0) return null
    const threshold = peak * 0.9
    let first = -1
    let last = -1
    data.forEach((point, idx) => {
      if (finiteNumber(point.vusers) && point.vusers >= threshold) {
        if (first < 0) first = idx
        last = idx
      }
    })
    if (first < 0 || last <= first) return null
    if (first === 0 && last === maxIndex) return null
    return [first, last]
  }, [data, maxIndex])

  const startPct = maxIndex > 0 ? (clampedStart / maxIndex) * 100 : 0
  const endPct = maxIndex > 0 ? (clampedEnd / maxIndex) * 100 : 100
  const startLabel = formatPointStamp(data[clampedStart], startedAt, timeFormat)
  const endLabel = formatPointStamp(data[clampedEnd], startedAt, timeFormat)

  const spanText = summary.spanMs > 0 ? `${startLabel} - ${endLabel} (${formatDurationMs(summary.spanMs)})` : `${startLabel} - ${endLabel}`
  const vuserRangeText =
    summary.pointCount > 0
      ? summary.minVusers === summary.maxVusers
        ? `${summary.maxVusers}`
        : `${summary.minVusers} - ${summary.maxVusers}`
      : '—'
  const throughputText =
    summary.avgTps !== undefined
      ? `${summary.avgTps.toFixed(summary.avgTps >= 10 ? 1 : 2)} /s`
      : '—'
  const errorText =
    summary.errorPct !== undefined
      ? `${summary.errorPct.toFixed(2)}%`
      : '—'

  return (
    <section className="run-filter-section" aria-label="Time window">
      <div className="run-filter-section-head">
        <span className="run-filter-section-title">Time window</span>
        <div className="run-filter-head-actions">
          {onTimeFormatChange ? (
            <SegmentedControl
              ariaLabel="Time format"
              className="run-filter-time-format"
              value={timeFormat}
              onChange={onTimeFormatChange}
              options={[
                { value: 'elapsed', label: 'Elapsed' },
                { value: 'clock', label: 'Clock' },
              ]}
            />
          ) : null}
          {isFiltered ? (
            <button
              type="button"
              className="run-filter-reset-link"
              onClick={() => onRangeChange(0, maxIndex)}
            >
              Reset
            </button>
          ) : null}
        </div>
      </div>

      {data.length <= 1 ? (
        <p className="run-filter-empty-note">Time window controls activate when multiple intervals are recorded.</p>
      ) : (
        <>
          <div className="run-filter-minimap-shell">
            <svg
              className="run-filter-minimap-svg"
              viewBox={`0 0 ${minimap.width} ${minimap.height}`}
              preserveAspectRatio="none"
              aria-hidden="true"
            >
              {minimap.breachBands.map((band, idx) => (
                <rect
                  key={idx}
                  x={band.x}
                  y={0}
                  width={band.w}
                  height={minimap.height}
                  className="run-filter-minimap-breach"
                />
              ))}
              {minimap.vusersPath ? <path d={minimap.vusersPath} className="run-filter-minimap-vusers" /> : null}
              {minimap.tpsPath ? <path d={minimap.tpsPath} className="run-filter-minimap-tps" /> : null}
              {minimap.errorMarkers.slice(0, 64).map((x, idx) => (
                <line key={idx} x1={x} x2={x} y1={0} y2={6} className="run-filter-minimap-error-tick" />
              ))}
              {startPct > 0 ? (
                <rect
                  x={0}
                  y={0}
                  width={(startPct / 100) * minimap.width}
                  height={minimap.height}
                  className="run-filter-minimap-scrim"
                />
              ) : null}
              {endPct < 100 ? (
                <rect
                  x={(endPct / 100) * minimap.width}
                  y={0}
                  width={((100 - endPct) / 100) * minimap.width}
                  height={minimap.height}
                  className="run-filter-minimap-scrim"
                />
              ) : null}
              <line
                x1={(startPct / 100) * minimap.width}
                x2={(startPct / 100) * minimap.width}
                y1={0}
                y2={minimap.height}
                className="run-filter-minimap-handle-line"
              />
              <line
                x1={(endPct / 100) * minimap.width}
                x2={(endPct / 100) * minimap.width}
                y1={0}
                y2={minimap.height}
                className="run-filter-minimap-handle-line"
              />
            </svg>

            <div
              className="run-report-timeline-window-range run-filter-minimap-range"
              style={{ '--window-start': `${startPct}%`, '--window-end': `${endPct}%` } as React.CSSProperties}
            >
              <div className="run-report-timeline-window-track" aria-hidden="true" />
              <input
                id={startSliderId}
                type="range"
                aria-label="Window start"
                aria-valuetext={`${startLabel} (${data[clampedStart]?.vusers ?? 0} VUsers)`}
                min={0}
                max={maxIndex}
                step={1}
                value={clampedStart}
                data-raised={clampedStart >= maxIndex - 1 ? 'true' : undefined}
                onChange={event => onRangeChange(Math.min(Number(event.target.value), clampedEnd), clampedEnd)}
              />
              <input
                id={endSliderId}
                type="range"
                aria-label="Window end"
                aria-valuetext={`${endLabel} (${data[clampedEnd]?.vusers ?? 0} VUsers)`}
                min={0}
                max={maxIndex}
                step={1}
                value={clampedEnd}
                onChange={event => onRangeChange(clampedStart, Math.max(Number(event.target.value), clampedStart))}
              />
            </div>
          </div>

          <dl className="run-filter-mini-stats">
            <div>
              <dt>Window span</dt>
              <dd title={spanText}>{spanText}</dd>
            </div>
            <div>
              <dt>VUsers</dt>
              <dd>{vuserRangeText}</dd>
            </div>
            <div>
              <dt>Mean throughput</dt>
              <dd>{throughputText}</dd>
            </div>
            <div>
              <dt>Error rate</dt>
              <dd>{errorText}</dd>
            </div>
          </dl>

          <div className="run-filter-preset-row" role="group" aria-label="Time window presets">
            <button
              type="button"
              className={`run-filter-preset-chip ${!isFiltered ? 'active' : ''}`}
              onClick={() => onRangeChange(0, maxIndex)}
            >
              Full run
            </button>
            {maxIndex >= 4 ? (
              <button
                type="button"
                className="run-filter-preset-chip"
                onClick={() => {
                  const s = Math.floor(maxIndex * 0.1)
                  const e = Math.ceil(maxIndex * 0.9)
                  onRangeChange(s, Math.max(s, e))
                }}
              >
                Middle 80%
              </button>
            ) : null}
            {peakLoadIndices ? (
              <button
                type="button"
                className="run-filter-preset-chip"
                onClick={() => onRangeChange(peakLoadIndices[0], peakLoadIndices[1])}
              >
                Peak load
              </button>
            ) : null}
            {firstBreachIndices ? (
              <button
                type="button"
                className="run-filter-preset-chip breach"
                onClick={() => onRangeChange(firstBreachIndices[0], firstBreachIndices[1])}
              >
                First breach
              </button>
            ) : null}
          </div>

          <div className="run-filter-inline-range">
            <TimelineTimeRange
              data={data}
              startedAt={startedAt}
              startIndex={clampedStart}
              endIndex={clampedEnd}
              mode={timeFormat === 'clock' ? 'clock' : 'relative'}
              onModeChange={onTimeFormatChange ? next => onTimeFormatChange(next === 'clock' ? 'clock' : 'elapsed') : undefined}
              onChange={onRangeChange}
            />
          </div>
        </>
      )}
    </section>
  )
}
