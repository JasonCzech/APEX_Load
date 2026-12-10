import { useId, useMemo, useState } from 'react'

import type {
  CompactVUserHeatmapBucket,
  CompactVUserHeatmapModel,
  SelectionGroupResolution,
} from './runReportScopeModel'

export interface RunVUsersLoadFilterProps {
  heatmapModel: CompactVUserHeatmapModel
  vusersMin?: number
  vusersMax?: number
  selectionGroups: SelectionGroupResolution
  onChange: (nextMin: number | undefined, nextMax: number | undefined) => void
}

function formatMsShort(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return value >= 100 ? `${Math.round(value)} ms` : `${value.toFixed(1)} ms`
}

function formatTpsShort(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return `${value >= 10 ? value.toFixed(1) : value.toFixed(2)}/s`
}

function formatErrShort(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value)) return '—'
  return `${value.toFixed(value >= 10 ? 1 : 2)}%`
}

function formatDwellShort(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '0s'
  const rounded = Math.round(seconds)
  if (rounded >= 60) {
    const m = Math.floor(rounded / 60)
    const s = rounded % 60
    return s > 0 ? `${m}m ${s}s` : `${m}m`
  }
  return `${rounded}s`
}

function bucketAccessibleLabel(bucket: CompactVUserHeatmapBucket, latencyLabel: 'P95' | 'Avg'): string {
  return `${bucket.label} VUsers: ${latencyLabel} ${formatMsShort(bucket.latencyMs)}, throughput ${formatTpsShort(bucket.tps)}, errors ${formatErrShort(bucket.errorPct)}, dwell ${formatDwellShort(bucket.dwellSeconds)}`
}

export default function RunVUsersLoadFilter({
  heatmapModel,
  vusersMin,
  vusersMax,
  selectionGroups,
  onChange,
}: RunVUsersLoadFilterProps) {
  const minSliderId = useId()
  const maxSliderId = useId()
  const minInputId = useId()
  const maxInputId = useId()
  const [hoveredBucketId, setHoveredBucketId] = useState<string | null>(null)
  const [draft, setDraft] = useState<{ syncKey: string; minText: string; maxText: string } | null>(null)

  const { minObservedVusers, maxObservedVusers, buckets, latencyRowLabel } = heatmapModel
  const hasRange = maxObservedVusers > minObservedVusers
  const effectiveMin = vusersMin !== undefined ? Math.max(minObservedVusers, Math.min(vusersMin, maxObservedVusers)) : minObservedVusers
  const effectiveMax = vusersMax !== undefined ? Math.max(effectiveMin, Math.min(vusersMax, maxObservedVusers)) : maxObservedVusers
  const isFiltered =
    vusersMin !== undefined ||
    vusersMax !== undefined
  const draftSyncKey = `${minObservedVusers}:${maxObservedVusers}:${effectiveMin}:${effectiveMax}`
  const minText = draft?.syncKey === draftSyncKey ? draft.minText : String(effectiveMin)
  const maxText = draft?.syncKey === draftSyncKey ? draft.maxText : String(effectiveMax)

  const activeBucket = useMemo(
    () => buckets.find(bucket => bucket.id === hoveredBucketId) || null,
    [buckets, hoveredBucketId],
  )

  const selectedSummary = useMemo(() => {
    const selectedBuckets = buckets.filter(bucket => bucket.selected)
    if (selectedBuckets.length === 0) return null
    const totalDwell = selectedBuckets.reduce((sum, b) => sum + b.dwellSeconds, 0)
    const weightedLat = selectedBuckets.reduce((acc, b) => {
      if (b.latencyMs === undefined) return acc
      const w = Math.max(b.dwellSeconds, 1)
      return { sum: acc.sum + b.latencyMs * w, weight: acc.weight + w }
    }, { sum: 0, weight: 0 })
    const weightedTps = selectedBuckets.reduce((acc, b) => {
      if (b.tps === undefined) return acc
      const w = Math.max(b.dwellSeconds, 1)
      return { sum: acc.sum + b.tps * w, weight: acc.weight + w }
    }, { sum: 0, weight: 0 })
    const weightedErr = selectedBuckets.reduce((acc, b) => {
      if (b.errorPct === undefined) return acc
      const w = Math.max(b.dwellSeconds, 1)
      return { sum: acc.sum + b.errorPct * w, weight: acc.weight + w }
    }, { sum: 0, weight: 0 })
    return {
      dwellSeconds: totalDwell,
      latencyMs: weightedLat.weight > 0 ? weightedLat.sum / weightedLat.weight : undefined,
      tps: weightedTps.weight > 0 ? weightedTps.sum / weightedTps.weight : undefined,
      errorPct: weightedErr.weight > 0 ? weightedErr.sum / weightedErr.weight : undefined,
    }
  }, [buckets])

  const commitBounds = (nextMin: number, nextMax: number) => {
    const lo = Math.max(minObservedVusers, Math.min(nextMin, nextMax, maxObservedVusers))
    const hi = Math.max(lo, Math.min(Math.max(nextMin, nextMax), maxObservedVusers))
    if (lo <= minObservedVusers && hi >= maxObservedVusers) {
      onChange(undefined, undefined)
      return
    }
    onChange(lo, hi)
  }

  const handleBucketClick = (bucket: CompactVUserHeatmapBucket, shiftKey: boolean) => {
    if (shiftKey && isFiltered) {
      commitBounds(Math.min(effectiveMin, bucket.minVusers), Math.max(effectiveMax, bucket.maxVusers))
      return
    }
    if (
      isFiltered &&
      effectiveMin === bucket.minVusers &&
      effectiveMax === bucket.maxVusers
    ) {
      onChange(undefined, undefined)
      return
    }
    commitBounds(bucket.minVusers, bucket.maxVusers)
  }

  const span = Math.max(1, maxObservedVusers - minObservedVusers)
  const startPct = hasRange ? ((effectiveMin - minObservedVusers) / span) * 100 : 0
  const endPct = hasRange ? ((effectiveMax - minObservedVusers) / span) * 100 : 100

  const scopeBadge =
    selectionGroups.totalGroups > 0 && selectionGroups.groups.length > 0
      ? `${selectionGroups.groups.length} of ${selectionGroups.totalGroups} groups · deduplicated`
      : selectionGroups.totalGroups > 0
        ? `All ${selectionGroups.totalGroups} groups`
        : 'Whole run'

  return (
    <section className="run-filter-section" aria-label="VUsers">
      <div className="run-filter-section-head">
        <span className="run-filter-section-title">VUsers</span>
        <div className="run-filter-head-actions">
          <span
            className="run-filter-scope-pill"
            title="VUsers summed across unique scenario groups for the selected items (no double counting)."
          >
            {scopeBadge}
          </span>
          {isFiltered ? (
            <button
              type="button"
              className="run-filter-reset-link"
              onClick={() => onChange(undefined, undefined)}
            >
              Reset
            </button>
          ) : null}
        </div>
      </div>

      {buckets.length === 0 ? (
        <p className="run-filter-empty-note">No active VUser load telemetry recorded for this scope.</p>
      ) : (
        <>
          <div className="run-filter-heatmap-shell">
            <div className="run-filter-heatmap-row-labels" aria-hidden="true">
              <span>{latencyRowLabel}</span>
              <span>/s</span>
              <span>Err</span>
              <span>Dwell</span>
            </div>

            <div className="run-filter-heatmap-main">
              <div
                className="run-filter-heatmap-columns"
                style={{ gridTemplateColumns: `repeat(${buckets.length}, minmax(0, 1fr))` }}
                role="group"
                aria-label="VUsers thermal load buckets"
              >
                {buckets.map(bucket => {
                  const isHovered = hoveredBucketId === bucket.id
                  const dwellPct = Math.round(Math.max(12, Math.min(100, bucket.dwellShare * 100)))
                  return (
                    <button
                      key={bucket.id}
                      type="button"
                      className={`run-filter-heatmap-col ${bucket.selected ? 'selected' : 'muted'} ${isHovered ? 'hovered' : ''}`}
                      aria-label={bucketAccessibleLabel(bucket, latencyRowLabel)}
                      aria-pressed={bucket.selected}
                      onMouseEnter={() => setHoveredBucketId(bucket.id)}
                      onMouseLeave={() => setHoveredBucketId(prev => (prev === bucket.id ? null : prev))}
                      onFocus={() => setHoveredBucketId(bucket.id)}
                      onBlur={() => setHoveredBucketId(prev => (prev === bucket.id ? null : prev))}
                      onClick={event => handleBucketClick(bucket, event.shiftKey)}
                    >
                      <span
                        className="run-filter-heat-cell heat-latency"
                        style={{ '--heat': bucket.latencyIntensity.toFixed(3) } as React.CSSProperties}
                      />
                      <span
                        className="run-filter-heat-cell heat-tps"
                        style={{ '--heat': bucket.tpsIntensity.toFixed(3) } as React.CSSProperties}
                      />
                      <span
                        className="run-filter-heat-cell heat-error"
                        style={{ '--heat': bucket.errorIntensity.toFixed(3) } as React.CSSProperties}
                      />
                      <span className="run-filter-dwell-track">
                        <span className="run-filter-dwell-fill" style={{ width: `${dwellPct}%` }} />
                      </span>
                    </button>
                  )
                })}
              </div>

              {hasRange ? (
                <div
                  className="run-report-timeline-window-range run-filter-vuser-range"
                  style={{ '--window-start': `${startPct}%`, '--window-end': `${endPct}%` } as React.CSSProperties}
                >
                  <div className="run-report-timeline-window-track" aria-hidden="true" />
                  <input
                    id={minSliderId}
                    type="range"
                    aria-label="Minimum VUsers"
                    aria-valuetext={`${effectiveMin} VUsers`}
                    min={minObservedVusers}
                    max={maxObservedVusers}
                    step={1}
                    value={effectiveMin}
                    data-raised={effectiveMin >= maxObservedVusers - 1 ? 'true' : undefined}
                    onChange={event => {
                      const next = Number(event.target.value)
                      commitBounds(Math.min(next, effectiveMax), effectiveMax)
                    }}
                  />
                  <input
                    id={maxSliderId}
                    type="range"
                    aria-label="Maximum VUsers"
                    aria-valuetext={`${effectiveMax} VUsers`}
                    min={minObservedVusers}
                    max={maxObservedVusers}
                    step={1}
                    value={effectiveMax}
                    onChange={event => {
                      const next = Number(event.target.value)
                      commitBounds(effectiveMin, Math.max(next, effectiveMin))
                    }}
                  />
                </div>
              ) : (
                <div className="run-filter-vuser-single-badge">
                  Steady {minObservedVusers} VUsers
                </div>
              )}
            </div>
          </div>

          <div className="run-filter-heatmap-readout" aria-live="polite">
            {activeBucket ? (
              <>
                <span className="run-filter-readout-primary">
                  {activeBucket.label} VUsers · {formatDwellShort(activeBucket.dwellSeconds)}
                </span>
                <span className="run-filter-readout-metrics">
                  {latencyRowLabel} {formatMsShort(activeBucket.latencyMs)} · {formatTpsShort(activeBucket.tps)} · {formatErrShort(activeBucket.errorPct)} err
                </span>
              </>
            ) : (
              <>
                <span className="run-filter-readout-primary">
                  {effectiveMin === effectiveMax ? `${effectiveMin} VUsers` : `${effectiveMin} - ${effectiveMax} VUsers`}
                  {selectedSummary ? ` · ${formatDwellShort(selectedSummary.dwellSeconds)}` : ''}
                </span>
                <span className="run-filter-readout-metrics">
                  {selectedSummary
                    ? `${latencyRowLabel} ${formatMsShort(selectedSummary.latencyMs)} · ${formatTpsShort(selectedSummary.tps)} · ${formatErrShort(selectedSummary.errorPct)} err`
                    : 'Click a heat column to filter'}
                </span>
              </>
            )}
          </div>

          {hasRange ? (
            <div className="run-filter-vuser-inputs">
              <label htmlFor={minInputId}>
                Min VUsers
                <input
                  id={minInputId}
                  type="number"
                  inputMode="numeric"
                  min={minObservedVusers}
                  max={effectiveMax}
                  value={minText}
                  onChange={event => {
                    setDraft({ syncKey: draftSyncKey, minText: event.target.value, maxText })
                  }}
                  onBlur={() => {
                    const trimmed = minText.trim()
                    if (!trimmed) {
                      commitBounds(minObservedVusers, effectiveMax)
                    } else {
                      const parsed = Number(trimmed)
                      if (Number.isFinite(parsed)) {
                        const clamped = Math.max(minObservedVusers, Math.min(Math.round(parsed), effectiveMax))
                        commitBounds(clamped, effectiveMax)
                      }
                    }
                    setDraft(null)
                  }}
                  onKeyDown={event => {
                    if (event.key === 'Enter') {
                      event.currentTarget.blur()
                    } else if (event.key === 'Escape') {
                      setDraft(null)
                    }
                  }}
                />
              </label>
              <label htmlFor={maxInputId}>
                Max VUsers
                <input
                  id={maxInputId}
                  type="number"
                  inputMode="numeric"
                  min={effectiveMin}
                  max={maxObservedVusers}
                  value={maxText}
                  onChange={event => {
                    setDraft({ syncKey: draftSyncKey, minText, maxText: event.target.value })
                  }}
                  onBlur={() => {
                    const trimmed = maxText.trim()
                    if (!trimmed) {
                      commitBounds(effectiveMin, maxObservedVusers)
                    } else {
                      const parsed = Number(trimmed)
                      if (Number.isFinite(parsed)) {
                        const clamped = Math.min(maxObservedVusers, Math.max(Math.round(parsed), effectiveMin))
                        commitBounds(effectiveMin, clamped)
                      }
                    }
                    setDraft(null)
                  }}
                  onKeyDown={event => {
                    if (event.key === 'Enter') {
                      event.currentTarget.blur()
                    } else if (event.key === 'Escape') {
                      setDraft(null)
                    }
                  }}
                />
              </label>
            </div>
          ) : null}
        </>
      )}
    </section>
  )
}
