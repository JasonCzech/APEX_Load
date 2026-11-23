import type { GeneratorAssignmentSettings } from '../types'

// Shared normalization for generator capability / required labels: trim keys and
// values, drop empty entries, and return undefined when nothing remains. Used by the
// group placement editor, the scenario/test payload builders, and the New Test launch
// flow so the inherit/auto/required_labels encoding never drifts between surfaces.
export function normalizeRequiredLabels(labels?: Record<string, string>): Record<string, string> | undefined {
  if (!labels) return undefined
  const next = Object.fromEntries(Object.entries(labels)
    .map(([key, value]) => [key.trim(), value.trim()])
    .filter(([key, value]) => key && value))
  return Object.keys(next).length > 0 ? next : undefined
}

export type PlacementMode = 'inherit' | 'auto' | 'specific_hosts' | 'required_labels' | 'region_weighted' | 'load_zone_weighted'

export function assignmentMode(assignment?: GeneratorAssignmentSettings): PlacementMode {
  if (assignment?.mode === 'specific_hosts') return 'specific_hosts'
  if (assignment?.mode === 'region_weighted') return 'region_weighted'
  if (assignment?.mode === 'load_zone_weighted') return 'load_zone_weighted'
  if (normalizeRequiredLabels(assignment?.required_labels)) return 'required_labels'
  if (assignment?.mode === 'auto') return 'auto'
  if (assignment?.java_host && !assignment.mode) return 'auto' // Legacy profile-only drafts used automatic placement.
  return 'inherit'
}

export function isGroupPlacementInherited(assignment?: GeneratorAssignmentSettings): boolean {
  return assignmentMode(assignment) === 'inherit' && !assignment?.java_host
}
