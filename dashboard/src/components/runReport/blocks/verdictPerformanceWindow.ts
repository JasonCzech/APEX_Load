import type { MetricsHistoryPoint } from '../../../types'
import { pickTimelineView, resolveTimelineView, timelineOrigin, timelineViewFromDefinition, timelineViewToDefinition, timelineWindowLabel } from './timelineView'
import type { ReportBlockView } from './types'

/**
 * A block's time window (the catalog's `window` key), as the page holds it:
 * PT1.13's `from` / `to` in milliseconds from the run start, or a definition's
 * steady-state window. Shared by the Verdict and Performance blocks that read
 * one window (run shape, latency distribution, load impact); it maps exactly as
 * the timeline's window does.
 */
export interface WindowView {
  from?: number
  to?: number
  steady?: boolean
}

/** The window keys of a page view; anything else is dropped. */
export function pickWindowView(raw: object | undefined): WindowView {
  const picked = pickTimelineView(raw)
  const view: WindowView = {}
  if (picked.steady) view.steady = true
  if (picked.from !== undefined) view.from = picked.from
  if (picked.to !== undefined) view.to = picked.to
  return view
}

/** The definition's `window` for a window view; undefined for the whole run. */
export function windowToDefinition(view: WindowView, history?: readonly MetricsHistoryPoint[], startedAt?: string): ReportBlockView['window'] {
  return timelineViewToDefinition({ from: view.from, to: view.to, steady: view.steady }, history ? [...history] : [], startedAt)?.window
}

/** The window view of a definition's view; unknown values are dropped. */
export function windowFromDefinition(view: ReportBlockView | undefined): WindowView {
  return pickWindowView(timelineViewFromDefinition(view?.window ? { window: view.window } : undefined))
}

export interface ResolvedWindow {
  /** Milliseconds from the origin; undefined is open. */
  from?: number
  to?: number
  /** The zero of elapsed time (the run start, else the first sample). */
  origin?: number
  /** "Whole run", "Window 0:01:00–0:02:00 from run start", "Steady state, …". */
  label: string
  notes: string[]
}

/** The window as drawn for this run: a steady state resolved against its load, an absolute window clamped to what it recorded. */
export function resolveWindow(view: WindowView, history: readonly MetricsHistoryPoint[], startedAt?: string): ResolvedWindow {
  const { view: resolved, notes } = resolveTimelineView({ from: view.from, to: view.to, steady: view.steady }, history, startedAt)
  return {
    from: resolved.from,
    to: resolved.to,
    origin: timelineOrigin(history, startedAt),
    label: timelineWindowLabel(resolved, Boolean(view.steady) && resolved.from !== undefined),
    notes,
  }
}

/** The history samples inside the window (every sample when the window is open on both sides). */
export function windowHistory(history: readonly MetricsHistoryPoint[], window: Pick<ResolvedWindow, 'from' | 'to' | 'origin'>): MetricsHistoryPoint[] {
  if (window.origin === undefined || (window.from === undefined && window.to === undefined)) return [...history]
  const from = window.origin + (window.from ?? Number.NEGATIVE_INFINITY)
  const to = window.origin + (window.to ?? Number.POSITIVE_INFINITY)
  return history.filter(point => typeof point.timestampMs === 'number' && point.timestampMs >= from && point.timestampMs <= to)
}
