import { useState, type ReactNode } from 'react'
import { formatTimeCompact, parseDurationToSeconds } from '../utils/timeUtils'
import type { LoadStageDraft } from '../types'
import { deviceCountText } from './deviceGroupModel'
import './ScenarioCompositionTimeline.css'

export type CompositionTimelineGroup = {
  name: string
  script_id: string
  scriptName?: string
  start_offset?: string
  ramp_up?: string
  ramp_down?: string
  vusers: number
  /** How many devices the group's device list names. */
  device_count?: number
  stages?: LoadStageDraft[]
  role?: 'load' | 'observer'
  /** What sets the group's load when its VUsers do not, e.g. "peak 12 TPS" from a traffic profile. */
  loadLabel?: string
}

const FILTER_GROUP_THRESHOLD = 10

type Props = {
  duration: string
  groups: CompositionTimelineGroup[]
  onOffsetChange: (index: number, value: string) => void
  selectedGroupIndex?: number
  onGroupSelect?: (index: number) => void
  children?: ReactNode
}

function secondsText(seconds: number) {
  if (seconds === 0) return ''
  if (seconds % 3600 === 0) return `${seconds / 3600}h`
  if (seconds % 60 === 0) return `${seconds / 60}m`
  return `${seconds}s`
}

function stageWindowSeconds(group: CompositionTimelineGroup, remaining: number) {
  if (!group.stages?.length) return remaining
  const total = group.stages.reduce((sum, stage) => sum + (parseDurationToSeconds(stage.duration) || 0), 0)
  return total > 0 ? Math.min(total, remaining) : remaining
}

export function ScenarioCompositionTimeline({ duration, groups, onOffsetChange, selectedGroupIndex = 0, onGroupSelect, children }: Props) {
  const durationSeconds = Math.max(1, parseDurationToSeconds(duration) || 1)
  const [groupFilter, setGroupFilter] = useState('')
  const filterEnabled = groups.length > FILTER_GROUP_THRESHOLD
  const trimmedFilter = filterEnabled ? groupFilter.trim().toLowerCase() : ''
  const indexedGroups = groups.map((group, index) => ({ group, index }))
  const visibleGroups = trimmedFilter
    ? indexedGroups.filter(({ group, index }) => {
      const displayName = (group.name || `Group ${index + 1}`).toLowerCase()
      const scriptName = (group.scriptName || '').toLowerCase()
      return displayName.includes(trimmedFilter) || scriptName.includes(trimmedFilter)
    })
    : indexedGroups
  const pageStepSeconds = Math.max(1, Math.round(durationSeconds / 60))

  return (
    <section className="composition-timeline" aria-label="Scenario composition timeline" data-scenario-field="run.composition_track">
      <div className="composition-timeline-heading">
        <div>
          <strong>Group load &amp; timeline</strong>
          <span>Select a group to edit its load. Drag its clip to change when it starts.</span>
        </div>
        <span>0 → {duration}</span>
      </div>
      {children && <div className="composition-group-editor" id="scenario-active-group-panel">{children}</div>}
      {filterEnabled && (
        <div className="composition-filter-bar">
          <input
            type="search"
            autoComplete="off"
            className="composition-filter-input"
            value={groupFilter}
            onChange={event => setGroupFilter(event.target.value)}
            placeholder="Filter groups by name or script..."
            aria-label="Filter groups"
          />
          <span className="composition-filter-meta">
            <span>Showing {visibleGroups.length} of {groups.length} groups</span>
            {groupFilter && (
              <button
                type="button"
                className="link-button composition-filter-clear"
                onClick={() => setGroupFilter('')}
              >
                Clear
              </button>
            )}
          </span>
        </div>
      )}
      {visibleGroups.length === 0 ? (
        <div className="composition-filter-empty" role="status">
          <span>No groups match &ldquo;{groupFilter.trim()}&rdquo;.</span>
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => setGroupFilter('')}>
            Clear filter
          </button>
        </div>
      ) : (
        <>
          <div className="composition-timeline-ruler" aria-hidden="true">
            <span>0</span><span>25%</span><span>50%</span><span>75%</span><span>{duration}</span>
          </div>
          <div className="composition-tracks">
            {visibleGroups.map(({ group, index }) => {
              const rawOffset = parseDurationToSeconds(group.start_offset || '') || 0
              const offset = Math.min(Math.max(0, rawOffset), durationSeconds)
              const remaining = Math.max(0, durationSeconds - offset)
              const windowSeconds = stageWindowSeconds(group, remaining)
              const left = (offset / durationSeconds) * 100
              const width = Math.max(1.5, (windowSeconds / durationSeconds) * 100)
              const displayName = group.name || `Group ${index + 1}`
              return (
                <div className={`composition-track ${selectedGroupIndex === index ? 'selected' : ''}`} key={`${group.script_id || 'group'}-${index}`}>
                  <button type="button" className="composition-track-label" aria-pressed={selectedGroupIndex === index} aria-controls={children ? 'scenario-active-group-panel' : undefined} onClick={() => onGroupSelect?.(index)}>
                    <strong>{displayName}</strong>
                    <span>{group.loadLabel || (group.device_count ? deviceCountText(group.device_count) : `${group.vusers} VUsers`)} · {group.role || 'load'}</span>
                  </button>
                  <div className="composition-track-lane">
                    <div className="composition-clip" aria-hidden="true" style={{ left: `${left}%`, width: `${Math.min(width, 100 - left)}%` }}>
                      <span>{displayName}</span>
                      <small>{group.start_offset || '0s'} start{group.ramp_up ? ` · ${group.ramp_up} ramp` : ''}</small>
                    </div>
                    <input
                      className="composition-track-slider"
                      type="range"
                      min={0}
                      max={durationSeconds}
                      step={1}
                      value={offset}
                      aria-label={`Start offset for ${displayName}`}
                      aria-valuetext={formatTimeCompact(offset)}
                      onChange={event => { onGroupSelect?.(index); onOffsetChange(index, secondsText(Number(event.target.value))) }}
                      onKeyDown={event => {
                        if (event.key !== 'PageUp' && event.key !== 'PageDown') return
                        event.preventDefault()
                        const delta = event.key === 'PageUp' ? pageStepSeconds : -pageStepSeconds
                        const next = Math.min(durationSeconds, Math.max(0, offset + delta))
                        onGroupSelect?.(index)
                        onOffsetChange(index, secondsText(next))
                      }}
                    />
                  </div>
                </div>
              )
            })}
          </div>
        </>
      )}
    </section>
  )
}
