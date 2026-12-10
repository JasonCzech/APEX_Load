import type { MetricsHistoryPoint } from '../../../types'
import type { ReportViewState } from '../reportViewState'
import { TIMELINE_GRAPHS } from '../timelineGraphModel'
import type { ReportBlockView } from './types'

/**
 * The timeline block's view (EX3.3) is the page's own timeline view state
 * (PT1.13's ReportViewState keys: graphs, tx, txOnly, from, to), so a card
 * added to a report is restored exactly as the address restores it. `steady`
 * is the one addition: a definition's "steady state" window, which is
 * resolved against each run's own load when the block is drawn.
 *
 * Mapping to a definition's ReportBlockView:
 *
 * | Page view                  | Definition view                                   |
 * |----------------------------|---------------------------------------------------|
 * | graphs                     | graphs (omitted: the default graphs)              |
 * | tx                         | transactions (the Filters rail's selection; the   |
 * |                            | older txOnly picker is read but not needed)       |
 * | from, to (ms from start)   | window { mode: absolute, from_ms, to_ms }         |
 * | steady                     | window { mode: steady }                           |
 * | none of the window keys    | window omitted (the whole run)                    |
 */
export type TimelineBlockView = Pick<ReportViewState, 'graphs' | 'tx' | 'txOnly' | 'from' | 'to'> & { steady?: boolean }

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

/** The timeline keys of a page view; anything else it holds is dropped. */
export function pickTimelineView(raw: object | undefined): TimelineBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const view: TimelineBlockView = {}
  if (Array.isArray(source.graphs)) view.graphs = [...new Set(source.graphs.filter((id): id is string => typeof id === 'string' && id !== ''))]
  if (Array.isArray(source.tx)) {
    const tx = [...new Set(source.tx.filter((name): name is string => typeof name === 'string' && name !== ''))]
    if (tx.length) view.tx = tx
  }
  if (source.txOnly === true) view.txOnly = true
  if (source.steady === true) view.steady = true
  else {
    if (finite(source.from)) view.from = Math.round(source.from)
    if (finite(source.to)) view.to = Math.round(source.to)
  }
  return view
}

/** The zero of elapsed time: the run start, or the first sample when the start is unknown. */
export function timelineOrigin(history: readonly MetricsHistoryPoint[], startedAt?: string): number | undefined {
  const started = startedAt ? Date.parse(startedAt) : Number.NaN
  if (Number.isFinite(started)) return started
  return history.find(point => finite(point.timestampMs))?.timestampMs
}

/** The recorded range, in milliseconds from the origin. */
export function timelineRecordedRange(history: readonly MetricsHistoryPoint[], startedAt?: string): [number, number] | undefined {
  const origin = timelineOrigin(history, startedAt)
  const stamps = history.map(point => point.timestampMs).filter(finite)
  if (origin === undefined || stamps.length === 0) return undefined
  return [Math.min(...stamps) - origin, Math.max(...stamps) - origin]
}

/**
 * The run's steady state: the longest stretch of samples held at the run's
 * peak VUsers, in milliseconds from the origin. Undefined when the history
 * has no timed VUsers samples.
 */
export function steadyStateWindow(history: readonly MetricsHistoryPoint[], startedAt?: string): { from: number; to: number } | undefined {
  const origin = timelineOrigin(history, startedAt)
  const timed = history.filter(point => finite(point.timestampMs) && finite(point.vusers) && point.resourceSampleOnly !== 1)
  if (origin === undefined || timed.length === 0) return undefined
  const peak = Math.max(...timed.map(point => point.vusers))
  if (!(peak > 0)) return undefined
  let best: [number, number] | undefined
  let start: number | undefined
  timed.forEach((point, index) => {
    if (point.vusers >= peak) {
      if (start === undefined) start = index
      const span: [number, number] = [start, index]
      if (!best || timed[span[1]].timestampMs! - timed[span[0]].timestampMs! > timed[best[1]].timestampMs! - timed[best[0]].timestampMs!) best = span
    } else start = undefined
  })
  if (!best) return undefined
  return { from: Math.round(timed[best[0]].timestampMs! - origin), to: Math.round(timed[best[1]].timestampMs! - origin) }
}

/**
 * The view the timeline is drawn with for this run: a steady-state window
 * becomes this run's absolute window; an absolute window is clamped to the
 * recorded range (one that misses it altogether is the whole run). The notes
 * say what was changed.
 */
export function resolveTimelineView(view: TimelineBlockView, history: readonly MetricsHistoryPoint[], startedAt?: string): { view: ReportViewState; notes: string[] } {
  const resolved: ReportViewState = {}
  const notes: string[] = []
  if (view.graphs) {
    const known = view.graphs.filter(id => TIMELINE_GRAPHS.some(graph => graph.id === id))
    for (const id of view.graphs) if (!known.includes(id)) notes.push(`The graph "${id}" is not in this version's timeline and is left out.`)
    resolved.graphs = known
  }
  if (view.txOnly) {
    resolved.txOnly = true
    if (view.tx?.length) resolved.tx = [...view.tx]
  } else if (view.tx?.length) resolved.tx = [...view.tx]
  const range = timelineRecordedRange(history, startedAt)
  if (view.steady) {
    const steady = steadyStateWindow(history, startedAt)
    if (steady && steady.from < steady.to) {
      resolved.from = steady.from
      resolved.to = steady.to
    } else notes.push('This run has no steady-state stretch at peak VUsers; the whole run is shown.')
  } else if (view.from !== undefined || view.to !== undefined) {
    const from = view.from ?? range?.[0] ?? 0
    const to = view.to ?? range?.[1]
    if (range && to !== undefined && from <= range[1] && to >= range[0]) {
      // The window starts no earlier than the first sample, so its label says what is drawn.
      const clampedFrom = Math.max(from, range[0])
      const clampedTo = Math.min(to, range[1])
      // Interval samples start up to a second after the run: only a real difference is worth a note.
      if (clampedFrom - from >= 1000 || to - clampedTo >= 1000) notes.push(`The window reaches past what this run recorded; it is clamped to ${formatElapsed(clampedFrom)}–${formatElapsed(clampedTo)}.`)
      resolved.from = clampedFrom
      resolved.to = clampedTo
    } else if (range) {
      notes.push('The saved window is outside what this run recorded; the whole run is shown.')
    }
  }
  return { view: resolved, notes }
}

/** The definition's view for a page view (see the table above); undefined is the default view. */
export function timelineViewToDefinition(view: TimelineBlockView, history: readonly MetricsHistoryPoint[] = [], startedAt?: string): ReportBlockView | undefined {
  const out: ReportBlockView = {}
  if (view.graphs) out.graphs = [...view.graphs]
  if (view.tx?.length) out.transactions = [...view.tx]
  if (view.steady) out.window = { mode: 'steady' }
  else if (view.from !== undefined || view.to !== undefined) {
    const range = timelineRecordedRange(history, startedAt)
    const from = Math.max(0, Math.round(view.from ?? 0))
    const to = view.to !== undefined ? Math.round(view.to) : range ? Math.round(range[1]) : undefined
    if (to !== undefined && from < to) out.window = { mode: 'absolute', from_ms: from, to_ms: to }
  }
  return Object.keys(out).length ? out : undefined
}

/** The page view for a definition's view; unknown values are dropped. */
export function timelineViewFromDefinition(view: ReportBlockView | undefined): TimelineBlockView {
  const out: TimelineBlockView = {}
  if (!view) return out
  if (Array.isArray(view.graphs)) out.graphs = view.graphs.filter(id => typeof id === 'string' && id !== '')
  const tx = (view.transactions ?? []).filter(name => typeof name === 'string' && name !== '')
  // The selection is `tx` alone, as the Filters rail holds it (an older
  // definition's transactions read the same way).
  if (tx.length) out.tx = tx
  if (view.window?.mode === 'steady') out.steady = true
  else if (view.window?.mode === 'absolute' && finite(view.window.from_ms) && finite(view.window.to_ms) && view.window.from_ms < view.window.to_ms) {
    out.from = view.window.from_ms
    out.to = view.window.to_ms
  }
  return out
}

/** "0:05:00", "1:02:03": elapsed milliseconds as h:mm:ss. */
export function formatElapsed(ms: number): string {
  const total = Math.max(0, Math.round(ms / 1000))
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const seconds = total % 60
  return `${hours}:${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
}

/** The scope line's window phrase. */
export function timelineWindowLabel(view: ReportViewState, steady: boolean): string {
  if (view.from === undefined && view.to === undefined) return 'Whole run'
  const span = `${formatElapsed(view.from ?? 0)}–${view.to !== undefined ? formatElapsed(view.to) : 'end'} from run start`
  return steady ? `Steady state, ${span}` : `Window ${span}`
}
