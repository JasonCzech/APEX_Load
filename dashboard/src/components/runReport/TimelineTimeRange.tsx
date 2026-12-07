import { useId, useMemo, useState } from 'react'
import type { MetricsHistoryPoint } from '../../types'
import { reportTime, reportTimeZone } from './metricVocabulary'
import { clockTimeDoesNotExist, localTimestamp, parseTimelineTime, timelineTimeBounds, timelineTimeWindow } from './timelineSampling'

interface RangeDraft { selection: string; start: string; end: string; error: string }

export default function TimelineTimeRange({ data, startedAt, startIndex, endIndex, mode: controlledMode, onModeChange, onChange }: {
  data: readonly MetricsHistoryPoint[]
  startedAt?: string
  startIndex: number
  endIndex: number
  mode?: 'relative' | 'clock'
  onModeChange?: (mode: 'relative' | 'clock') => void
  onChange: (start: number, end: number) => void
}) {
  const helpId = useId()
  const [localMode, setLocalMode] = useState<'relative' | 'clock'>('relative')
  const mode = controlledMode ?? localMode
  const isControlledMode = controlledMode !== undefined
  const [draft, setDraft] = useState<RangeDraft | null>(null)
  const bounds = useMemo(() => timelineTimeBounds(data), [data])
  // A known run start alone cannot supply the timestamps missing from legacy
  // history. Keep that history usable through its existing index sliders.
  if (!bounds) return null
  const startedTimestamp = startedAt ? Date.parse(startedAt) : NaN
  const hasRunStart = Number.isFinite(startedTimestamp)
  const origin = hasRunStart ? startedTimestamp : bounds[0]
  const relativeOriginLabel = hasRunStart ? 'run start' : 'first sample'
  const startTime = data[startIndex].timestampMs!
  const endTime = data[endIndex].timestampMs!
  const selection = `${mode}:${origin}:${startTime}:${endTime}`
  // Clock time is the viewer's local time, written with its offset so the
  // value names one instant; the hint carries the same range in UTC.
  const format = (timestamp: number) => mode === 'clock' ? localTimestamp(timestamp) : `${(timestamp - origin) / 1000}s`
  // Reset drafts when the slider, reset button, or time format changes. Derive
  // this synchronously so stale form values never describe a different window.
  const current = draft?.selection === selection ? draft : { selection, start: format(startTime), end: format(endTime), error: '' }
  const edit = (changes: Partial<RangeDraft>) => setDraft({ ...current, error: '', ...changes })

  return (
    <form className="run-report-timeline-time-form" aria-label="Manual timeline window" onSubmit={event => {
      event.preventDefault()
      // A bare clock time is read inside the run: a window may start at the run start and ends by the last sample.
      const range = [Math.min(origin, bounds[0]), bounds[1]] as const
      const from = parseTimelineTime(current.start, mode, origin, { range })
      const to = parseTimelineTime(current.end, mode, origin, { range })
      const window = from === null || to === null ? null : timelineTimeWindow(data, from, to, origin)
      if (!window) {
        const skipped = mode === 'clock' ? [current.start, current.end].find(text => clockTimeDoesNotExist(text, origin, { range })) : undefined
        edit({
          error: skipped
            ? `${skipped.trim()} does not occur during this run in your time zone: the clocks move forward past it. Enter another time, or an ISO timestamp with a zone offset.`
            : 'Enter a valid start and end within the recorded range, with start at or before end.',
        })
        return
      }
      // Normalize to the actual snapped bounds, even if applying the current
      // window leaves the parent selection unchanged.
      setDraft(null)
      onChange(...window)
    }}>
      {!isControlledMode && (
        <label>
          Time format
          <select aria-label="Time format" value={mode} onChange={event => {
            const next = event.target.value as 'relative' | 'clock'
            setLocalMode(next)
            onModeChange?.(next)
            setDraft(null)
          }}>
            <option value="relative">Relative to {relativeOriginLabel}</option>
            <option value="clock">Clock time (local)</option>
          </select>
        </label>
      )}
      <label>
        Start time
        <input type="text" value={current.start} required aria-describedby={helpId} aria-invalid={Boolean(current.error)} onChange={event => edit({ start: event.target.value })} placeholder={mode === 'relative' ? '1m or 01:00' : '14:30:00'} />
      </label>
      <label>
        End time
        <input type="text" value={current.end} required aria-describedby={helpId} aria-invalid={Boolean(current.error)} onChange={event => edit({ end: event.target.value })} placeholder={mode === 'relative' ? '5m or 05:00' : '14:35:00'} />
      </label>
      <button type="submit" className="btn btn-sm btn-secondary">Apply time range</button>
      <p id={helpId} className="run-report-muted">
        {mode === 'relative'
          ? `Seconds, ms/s/m/h, MM:SS or HH:MM:SS from ${relativeOriginLabel}.`
          : `Your local time (${reportTimeZone(origin)}), the first time the clock reads it during the run (${relativeOriginLabel}: ${reportTime(origin, 'cell')}), or an ISO timestamp with a zone offset.`}{' '}
        Bounds snap outward to recorded samples. Recorded range in UTC: {new Date(bounds[0]).toISOString()} – {new Date(bounds[1]).toISOString()}.
      </p>
      {current.error && <p role="alert" className="run-report-error">{current.error}</p>}
    </form>
  )
}
