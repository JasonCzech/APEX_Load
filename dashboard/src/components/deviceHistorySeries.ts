import type { DeviceSummary, MetricsHistoryPoint } from '../types'

// Device observer samples on the timeline (MP4.2): an interval's device
// summary (live metrics and archived interval summaries carry `device`) is
// spread onto its history point as one number per device label and metric,
// so the run report's Device graphs and the live device charts read it like
// any other series. Keys are `device:<metric>:<label, URI-encoded>`; the
// prefix keeps them apart from the group (`<group>_<metric>`) and transaction
// (`transaction:...`) series.

const DEVICE_SERIES_PREFIX = 'device:'

/** The device metrics a history point carries: each label's window average. */
export const DEVICE_HISTORY_METRICS = ['cpu_pct', 'mem_pss_mb', 'battery_pct', 'battery_temp_c', 'janky_frames_pct', 'frame_p90_ms', 'net_rx_bytes', 'net_tx_bytes'] as const
export type DeviceHistoryMetric = typeof DEVICE_HISTORY_METRICS[number] | 'ui_ms' | 'app_crashes' | 'app_not_responding' | 'skipped_ticks'

/** The label a device summary uses for devices past its 64 labels. */
const OTHER_DEVICES = '__other__'

export function deviceSeriesKey(metric: DeviceHistoryMetric, label: string): string {
  return `${DEVICE_SERIES_PREFIX}${metric}:${encodeURIComponent(label)}`
}

/** The metric's series prefix: every device's key for it starts with this. */
export function deviceSeriesPrefix(metric: DeviceHistoryMetric): string {
  return `${DEVICE_SERIES_PREFIX}${metric}:`
}

/** The device label a device series key names, or undefined for another key. */
export function deviceSeriesLabel(key: string): string | undefined {
  if (!key.startsWith(DEVICE_SERIES_PREFIX)) return undefined
  const rest = key.slice(DEVICE_SERIES_PREFIX.length)
  const colon = rest.indexOf(':')
  if (colon <= 0) return undefined
  try {
    return decodeURIComponent(rest.slice(colon + 1))
  } catch {
    return undefined
  }
}

/** A device label as a reader sees it. */
export function deviceLabelText(label: string): string {
  return label === OTHER_DEVICES ? 'Other devices' : label
}

/**
 * An interval's device summary as history point values: each label's window
 * average per metric, its crash and not-responding counts when it was
 * watched for them (an unwatched label has no count, not 0, and neither has
 * a not-responding count that cannot be measured, as on iOS), and the
 * sampling ticks it skipped while the device was busy with a step.
 */
export function deviceHistoryValues(summary: DeviceSummary | undefined): Record<string, number> {
  const values: Record<string, number> = {}
  for (const device of Object.values(summary?.devices ?? {})) {
    if (!device?.device_label) continue
    for (const metric of DEVICE_HISTORY_METRICS) {
      const value = device.metrics?.[metric]
      if (value && value.count > 0 && Number.isFinite(value.avg)) values[deviceSeriesKey(metric, device.device_label)] = Math.round(value.avg * 10) / 10
    }
    if (device.skipped_ticks && device.skipped_ticks > 0) values[deviceSeriesKey('skipped_ticks', device.device_label)] = device.skipped_ticks
    if (device.crash_watch) {
      values[deviceSeriesKey('app_crashes', device.device_label)] = device.app_crashes ?? 0
      const unproven = device.no_hang_watch || (device.no_hang_pending && !device.no_hang_proved)
      if (!unproven || device.app_not_responding) values[deviceSeriesKey('app_not_responding', device.device_label)] = device.app_not_responding ?? 0
    }
  }
  return values
}

/** The device labels with a value for the metric anywhere in the points, sorted. */
export function deviceSeriesLabels(points: readonly MetricsHistoryPoint[], metric: DeviceHistoryMetric): string[] {
  const prefix = deviceSeriesPrefix(metric)
  const labels = new Set<string>()
  for (const point of points) {
    for (const [key, value] of Object.entries(point)) {
      if (typeof value !== 'number' || !Number.isFinite(value) || !key.startsWith(prefix)) continue
      const label = deviceSeriesLabel(key)
      if (label !== undefined) labels.add(label)
    }
  }
  return sortDeviceSeriesLabels(labels)
}

function sortDeviceSeriesLabels(labels: Iterable<string>): string[] {
  return [...labels].sort((a, b) => (a === OTHER_DEVICES ? 1 : b === OTHER_DEVICES ? -1 : a.localeCompare(b)))
}

/** The labels of both lists, once each, in deviceSeriesLabels order; `seen` itself when `current` adds none. */
export function mergeDeviceSeriesLabels(seen: readonly string[], current: readonly string[]): readonly string[] {
  const known = new Set(seen)
  if (current.every(label => known.has(label))) return seen
  return sortDeviceSeriesLabels(new Set([...seen, ...current]))
}
