import { formatElapsed, timelineOrigin } from './timelineView'
import type { BlockContext, BlockFilters } from './types'

// The scope line's filter phrases (§1.2: a captured block says what scope it
// is for). The page's Filters rail narrows what the cards read: the report
// (a server slice for the window, VUsers range and groups, then the selected
// items) and the history (the selected items, groups and VUsers range). Each
// block states the parts that really narrowed its data, and nothing else.

/** How many names a scope line lists before it counts the rest. */
const LISTED_NAMES = 8

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

/** "transactions" or "requests": what the population's rows are. */
export function selectionNoun(ctx: Pick<BlockContext, 'population'>): string {
  return ctx.population === 'action' ? 'requests' : 'transactions'
}

/** Names as the rail shows them, the first few listed and the rest counted. */
export function listNames(names: readonly string[], filters?: Pick<BlockFilters, 'displayName'>): string {
  const shown = names.slice(0, LISTED_NAMES).map(name => filters?.displayName(name) || name)
  return names.length > LISTED_NAMES ? `${shown.join(', ')} and ${(names.length - LISTED_NAMES).toLocaleString('en-US')} more` : shown.join(', ')
}

/** "Selected transactions: Login, Checkout". */
export function selectionPhrase(ctx: Pick<BlockContext, 'population' | 'filters'>, names: readonly string[]): string {
  return `Selected ${selectionNoun(ctx)}: ${listNames(names, ctx.filters)}`
}

/** "VUsers 10–50", "VUsers ≥ 10", "VUsers ≤ 50"; '' when open on both sides. */
export function vusersPhrase(min?: number | null, max?: number | null): string {
  const low = finite(min) ? min : undefined
  const high = finite(max) ? max : undefined
  if (low !== undefined && high !== undefined) return `VUsers ${low.toLocaleString('en-US')}–${high.toLocaleString('en-US')}`
  if (low !== undefined) return `VUsers ≥ ${low.toLocaleString('en-US')}`
  if (high !== undefined) return `VUsers ≤ ${high.toLocaleString('en-US')}`
  return ''
}

/** "VUser groups: Browse, Buy"; '' for none. */
export function groupsPhrase(groups?: readonly string[] | null): string {
  return groups?.length ? `VUser groups: ${listNames(groups)}` : ''
}

/**
 * The run's zero of elapsed time, as the page's windows count it: the run
 * start, else the page's scope origin (the unfiltered archive's first
 * sample), and only then the first sample of the block's own history.
 */
export function scopeOrigin(ctx: Pick<BlockContext, 'runStartMs' | 'scopeOriginMs' | 'history' | 'startedAt'>): number | undefined {
  if (finite(ctx.runStartMs)) return ctx.runStartMs
  if (finite(ctx.scopeOriginMs)) return ctx.scopeOriginMs
  return timelineOrigin(ctx.history, ctx.startedAt)
}

/** "Window 0:01:00–0:05:00 from run start" for RFC 3339 bounds; '' when open on both sides. */
export function isoWindowPhrase(ctx: Pick<BlockContext, 'runStartMs' | 'scopeOriginMs' | 'history' | 'startedAt'>, from?: string, to?: string): string {
  if (!from && !to) return ''
  const origin = scopeOrigin(ctx)
  const fromMs = from ? Date.parse(from) : Number.NaN
  const toMs = to ? Date.parse(to) : Number.NaN
  if (origin === undefined) return `Window ${from ?? 'run start'} to ${to ?? 'run end'}`
  const start = Number.isFinite(fromMs) ? formatElapsed(fromMs - origin) : formatElapsed(0)
  const end = Number.isFinite(toMs) ? formatElapsed(toMs - origin) : 'end'
  return `Window ${start}–${end} from run start`
}

export interface ReportScopeOptions {
  /** The block reads the report's server slice (window, VUsers range, groups). */
  slice?: boolean
  /** The block reads rows narrowed to the rail's selected items. */
  items?: boolean
}

/**
 * The filter phrases for a block that reads `ctx.report`: the slice the
 * report really is (its interval_scope), and the selected items when the
 * block's rows are narrowed to them. A slice the page asked for but does not
 * have yet (loading, or failed) is a note: the figures are the whole run's.
 */
export function reportScope(ctx: BlockContext, options: ReportScopeOptions = { slice: true, items: true }): { parts: string[]; notes: string[] } {
  const parts: string[] = []
  const notes: string[] = []
  if (options.slice) {
    const slice = ctx.report?.interval_scope
    if (slice) {
      parts.push(...[isoWindowPhrase(ctx, slice.from, slice.to), vusersPhrase(slice.vusers_min, slice.vusers_max), groupsPhrase(slice.vuser_groups)].filter(Boolean))
    } else if (ctx.intervalScope) {
      notes.push('The Filters rail\'s time window or VUsers range was not applied: the filtered slice had not loaded when this was captured, so these figures cover the whole run.')
    }
  }
  const selected = ctx.filters?.selected ?? []
  if (options.items && selected.length) parts.push(selectionPhrase(ctx, selected))
  return { parts, notes }
}

/**
 * The filter phrases for a block that reads `ctx.history` (or the recorded
 * history): the VUsers range always narrows it; the selected items only the
 * page's projected history (`items`, on by default); `groups` names the groups
 * whose VUsers the VUsers lane counts.
 */
export function historyScope(ctx: Pick<BlockContext, 'filters' | 'population'>, options: { items?: boolean; groups?: boolean } = {}): string[] {
  const filters = ctx.filters
  if (!filters) return []
  return [
    vusersPhrase(filters.vusersMin, filters.vusersMax),
    options.groups ? groupsPhrase(filters.groups) : '',
    options.items !== false && filters.selected.length ? selectionPhrase(ctx, filters.selected) : '',
  ].filter(Boolean)
}

/** A window label, without its "Whole run" when another filter narrows the data (the line then says the filters instead). */
export function windowLead(label: string, narrowed: boolean): string {
  return narrowed && label === 'Whole run' ? '' : label
}

/** "Whole run" unless a filter narrowed the data, then the filters themselves. */
export function scopeLead(parts: readonly string[], whole = 'Whole run'): string {
  return parts.length ? parts.join(' · ') : whole
}

/** The note for a card whose data the rail's filters do not narrow, when any filter is set. */
export function unfilteredNote(ctx: BlockContext, what: string): string | undefined {
  const filters = ctx.filters
  const active = Boolean(ctx.intervalScope) || Boolean(filters && (filters.selected.length || filters.groups.length || finite(filters.vusersMin) || finite(filters.vusersMax)))
  return active ? `The Filters rail does not narrow ${what}: it covers the whole run.` : undefined
}

/** The scenario groups the page sends for these names: the rail's own for its selection. */
export function groupsFor(filters: BlockFilters | undefined, names: readonly string[]): readonly string[] {
  if (!filters) return []
  const same = names.length === filters.selected.length && names.every(name => filters.selected.includes(name))
  return same ? filters.groups : filters.groupsOf(names)
}

/** What SynchronizedTimeline's filter props are for a view, as the page passes them. */
export interface TimelineFilterProps {
  filterTransactions: readonly string[]
  filterGroups: readonly string[]
  filterIsSubset: boolean
}

/**
 * The page's Run Results and Errors timelines draw a line per item (or per
 * group) in the Filters rail: the selection, or every item when nothing is
 * selected. Undefined outside the page: the timeline draws its own lines.
 */
export function timelineFilterProps(filters: BlockFilters | undefined, tx: readonly string[] | undefined): TimelineFilterProps | undefined {
  if (!filters) return undefined
  const selected = tx ?? []
  if (selected.length) return { filterTransactions: selected, filterGroups: groupsFor(filters, selected), filterIsSubset: true }
  return { filterTransactions: filters.all, filterGroups: filters.allGroups, filterIsSubset: false }
}
