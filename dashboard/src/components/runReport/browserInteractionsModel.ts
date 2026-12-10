import { request } from '../../hooks/apiClient'

// Browser interaction patterns and heatmaps (E4): the archived analysis a
// run's Browser area shows (BrowserInteractionsPanel) and its report block
// reads.

export interface BrowserInteractionPattern {
  authored_step?: { version: number; script_sha256: string; step_path: string; step_id: string }
  id: string; kind: string; provenance: string; route?: string; layout_revision?: string; action_id?: string; action_name?: string
  outcome_kind?: string; outcome_index?: number; outcome_reason?: string
  count: number; start: string; end: string; declared?: string; deadline_ms?: number; detail: string; interactions: string[]; members_truncated?: boolean
}
export interface BrowserInteractionHeatmap {
  observation?: string
  key: string; route: string; layout_revision: string; viewport_width: number; viewport_height: number; orientation: string
  engine: string; device_profile: string; device_scale_factor?: number; coordinate_space?: string
  scroll?: { min_x: number; max_x: number; min_y: number; max_y: number }
  columns: number; rows: number; cells: [number, number, number][]; points: number
  targets?: { role: string; label_sha256?: string; count: number }[]; by_kind: Record<string, number>; by_provenance: Record<string, number>; notes?: string[]
}
export interface BrowserInteractionAnalysis {
  run_id: string; version: string; status: 'ready' | 'not_captured' | 'unavailable' | string
  provisional?: boolean; live_truncated?: boolean
  thresholds: { repeat_min_gestures: number; repeat_window_ms: number; repeat_radius_px: number; heatmap_grid: number }
  coverage: { interactions: number; streamed_interactions?: number; pattern_retained?: number; pattern_truncated?: number; pattern_eligible?: number; pattern_excluded?: Record<string, number>; records: number; dropped: number; incomplete: boolean; by_provenance: Record<string, number>; mapped: number; mapped_via_transform?: number; excluded?: Record<string, number> }
  patterns: BrowserInteractionPattern[]; heatmaps: BrowserInteractionHeatmap[]; notes: string[]; limitations?: string[]
}

export const browserInteractionsApi = {
  get: (runId: string, signal?: AbortSignal) =>
    request<BrowserInteractionAnalysis>(`/tests/${encodeURIComponent(runId)}/archive/browser-interactions`, { signal }),
}

export const BROWSER_INTERACTION_PATTERN_LABELS: Record<string, string> = {
  scripted_repetition: 'Scripted repetition',
  repeated_gesture: 'Repeated gesture (recorded)',
  retry: 'Retry',
  unexpected_navigation: 'Unexpected navigation',
  dead_interaction: 'Dead interaction',
}

/** A server key as words. */
export const interactionLabel = (value: string) => value.replace(/_/g, ' ')

// Preserve ranges in older analyses and show both exact offsets in v2 maps.
export function interactionScrollRange(scroll: NonNullable<BrowserInteractionHeatmap['scroll']>): string {
  const axis = (name: string, min: number, max: number) => `${name} ${min === max ? min : `${min}–${max}`} px`
  return `${axis('x', scroll.min_x, scroll.max_x)}, ${axis('y', scroll.min_y, scroll.max_y)}`
}
