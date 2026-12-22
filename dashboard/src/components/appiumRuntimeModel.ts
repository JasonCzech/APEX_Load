import type { AppiumConfig, AppiumEvidenceConfig, AppiumMetricsConfig, AppiumProviderConfig, AppiumTimingConfig } from '../types/scripts'

/**
 * The provider block for a chosen provider name: none for the default
 * (generic, so the script's digest does not change).
 */
export function appiumProviderFor(name: string): AppiumProviderConfig | undefined {
  return name ? { name } : undefined
}

/** The stable screen window the generator uses when none is set. */
export const APPIUM_DEFAULT_STABLE_MS = 500
export const APPIUM_MAX_STABLE_MS = 60000

/**
 * The timing block after one change: a value equal to its default is left
 * out, and a block with nothing set is none at all, so a script that keeps
 * the defaults serializes as before and needs no new generator feature.
 */
export function appiumTimingWith(timing: AppiumTimingConfig | undefined, change: Partial<AppiumTimingConfig>): AppiumTimingConfig | undefined {
  const next: AppiumTimingConfig = { ...timing, ...change }
  if (!next.settle || next.settle === 'auto') delete next.settle
  if (!next.stable_ms || next.stable_ms === APPIUM_DEFAULT_STABLE_MS) delete next.stable_ms
  if (!next.probe || next.probe === 'source') delete next.probe
  if (next.hub_correction !== false) delete next.hub_correction
  return Object.keys(next).length > 0 ? next : undefined
}

/** The device metrics interval the generator uses when none is set, and its bounds. */
export const APPIUM_DEFAULT_METRICS_INTERVAL_MS = 5000
export const APPIUM_MIN_METRICS_INTERVAL_MS = 1000
export const APPIUM_MAX_METRICS_INTERVAL_MS = 600000

/**
 * The metrics block after one change: an unset switch follows the provider
 * (on for local, off for generic), the default interval is left out, and a
 * block with nothing set is none at all.
 */
export function appiumMetricsWith(metrics: AppiumMetricsConfig | undefined, change: Partial<AppiumMetricsConfig>): AppiumMetricsConfig | undefined {
  const next: AppiumMetricsConfig = { ...metrics, ...change }
  if (typeof next.enabled !== 'boolean') delete next.enabled
  if (!next.interval_ms || next.interval_ms === APPIUM_DEFAULT_METRICS_INTERVAL_MS) delete next.interval_ms
  return Object.keys(next).length > 0 ? next : undefined
}

/** Whether a script samples device metrics: its switch, else its provider's default. */
export function appiumMetricsOn(config?: AppiumConfig): boolean {
  if (typeof config?.metrics?.enabled === 'boolean') return config.metrics.enabled
  const provider = (config?.provider?.name || '').trim().toLowerCase()
  return provider !== '' && provider !== 'generic'
}

/** One line naming the device an Appium script drives. */
export function appiumDeviceSummary(config?: AppiumConfig): string {
  const capabilities = config?.capabilities || {}
  const platform = typeof capabilities.platformName === 'string' ? capabilities.platformName : ''
  const device = typeof capabilities['appium:deviceName'] === 'string' ? capabilities['appium:deviceName'] : ''
  const where = config?.server_url ? serverHost(config.server_url) : 'server pending'
  return [platform, device, where].filter(Boolean).join(' · ')
}

function serverHost(serverURL: string): string {
  try {
    return new URL(serverURL).host || serverURL
  } catch {
    return serverURL
  }
}

/** Device screen recording segment bounds (config.appium.evidence.video_segment_seconds). */
export const APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS = 120
export const APPIUM_MIN_VIDEO_SEGMENT_SECONDS = 10
export const APPIUM_MAX_VIDEO_SEGMENT_SECONDS = 170

/**
 * The evidence block after one change: relaunch_after_crash is kept only
 * when off (on is the default), video, keep_pixels_after_sensitive_input and
 * device_log only when on, the segment length only when set, and a block with nothing set
 * is none at all.
 */
export function appiumEvidenceWith(evidence: AppiumEvidenceConfig | undefined, change: Partial<AppiumEvidenceConfig>): AppiumEvidenceConfig | undefined {
  const next: AppiumEvidenceConfig = { ...evidence, ...change }
  if (next.relaunch_after_crash !== false) delete next.relaunch_after_crash
  if (next.video !== true) delete next.video
  if (next.keep_pixels_after_sensitive_input !== true) delete next.keep_pixels_after_sensitive_input
  if (next.device_log !== true) delete next.device_log
  if (!next.video_segment_seconds) delete next.video_segment_seconds
  return Object.keys(next).length > 0 ? next : undefined
}
