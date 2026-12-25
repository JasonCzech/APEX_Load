import type { AppiumAppConfig, AppiumConfig, AppiumEvidenceConfig, AppiumMetricsConfig, AppiumProviderConfig, AppiumTimingConfig } from '../types/scripts'

/**
 * The provider block for a chosen provider name: none for the default
 * (generic, so the script's digest does not change).
 */
export function appiumProviderFor(name: string): AppiumProviderConfig | undefined {
  return name ? { name } : undefined
}

/** The device clouds a script may name, with the options each takes. */
export const APPIUM_DEVICE_CLOUDS: Record<string, { label: string; hub: string; options: string[] }> = {
  browserstack: {
    label: 'BrowserStack App Automate',
    hub: 'hub-cloud.browserstack.com',
    options: ['device', 'os_version', 'project', 'build', 'name', 'video', 'device_logs', 'network_logs', 'idle_timeout_seconds'],
  },
  kobiton: {
    label: 'Kobiton',
    hub: 'api.kobiton.com',
    options: ['device', 'os_version', 'device_group', 'runtime', 'name', 'description'],
  },
}

/** The device cloud a (lower-case) provider name means, if it is one. */
export function appiumDeviceCloud(name: string) {
  return Object.entries(APPIUM_DEVICE_CLOUDS).find(([key]) => key === name)?.[1]
}

/**
 * The options to start a device cloud with: the ones it had before in this
 * editor, else those of the previous cloud it also takes.
 */
export function appiumOptionsForCloud(name: string, remembered: Record<string, unknown> | undefined, previous: Record<string, unknown> | undefined): Record<string, unknown> {
  const cloud = appiumDeviceCloud(name)
  if (!cloud) return {}
  return remembered || Object.fromEntries(Object.entries(previous || {}).filter(([key]) => cloud.options.includes(key)))
}

/** The provider block with other options; an empty map is left out. */
export function appiumProviderWithOptions(provider: AppiumProviderConfig | undefined, options: Record<string, unknown>): AppiumProviderConfig | undefined {
  const next: AppiumProviderConfig = { ...provider, options }
  if (Object.keys(options).length === 0) delete next.options
  if (!next.name) delete next.name
  return Object.keys(next).length > 0 ? next : undefined
}

/** The largest app file the controller stores (fileasset.MaxAppBytes). */
export const APPIUM_MAX_APP_BYTES = 256 * 1024 * 1024

/**
 * The app block after one change: a reference and a file replace each other,
 * and another file starts without a version and build, also when the reference
 * they were for is already cleared. Empty fields are left out, and a block
 * with nothing set is none at all.
 */
export function appiumAppWith(app: AppiumAppConfig | undefined, change: Partial<AppiumAppConfig>): AppiumAppConfig | undefined {
  const next: AppiumAppConfig = { ...app, ...change }
  if (change.file && change.file.sha256 !== app?.file?.sha256) {
    next.version = change.version
    next.build = change.build
  }
  if ('file' in change && !change.file && app?.file) {
    // They were the removed file's.
    delete next.version
    delete next.build
  }
  if (change.ref) delete next.file
  if (change.file) delete next.ref
  for (const key of Object.keys(next) as (keyof AppiumAppConfig)[]) {
    if (!next[key]) delete next[key]
  }
  return Object.keys(next).length > 0 ? next : undefined
}

/** Why a picked app file cannot be used, or nothing. */
export function appiumAppFileProblem(file: { name: string; size: number }): string {
  if (!/\.(apk|ipa)$/i.test(file.name)) return 'Choose an Android .apk or an iOS .ipa file.'
  if (file.size === 0) return 'The file is empty.'
  if (file.size > APPIUM_MAX_APP_BYTES) return `The file is larger than ${APPIUM_MAX_APP_BYTES / 1024 / 1024} MB.`
  return ''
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
 * (off for generic, on for any other), the default interval is left out, and a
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
  const option = config?.provider?.options?.device
  const listed = config?.devices?.length ?? 0
  const device = listed > 0 ? `${listed} device${listed === 1 ? '' : 's'}` : typeof capabilities['appium:deviceName'] === 'string' ? capabilities['appium:deviceName'] : typeof option === 'string' ? option : ''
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

/** Said where device evidence is switched on; the editor does not load the system settings, so the number is the default. */
export const APPIUM_EVIDENCE_RETENTION_NOTE = 'Device video, screenshots and logs are deleted some time after the run: 7 days, unless your administrator changed Device evidence retention days in Settings. Download what you want to keep.'

/** Device screen recording segment bounds (config.appium.evidence.video_segment_seconds). */
export const APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS = 120
export const APPIUM_DEFAULT_IOS_VIDEO_SEGMENT_SECONDS = 60

/** The segment length a script without one gets: shorter for an iPad on the script's own Appium server. */
export function appiumDefaultVideoSegmentSeconds(config: AppiumConfig): number {
  const ios = String(config.capabilities?.platformName ?? '').trim().toLowerCase() === 'ios'
  return ios && !appiumDeviceCloud(config.provider?.name ?? '') ? APPIUM_DEFAULT_IOS_VIDEO_SEGMENT_SECONDS : APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS
}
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
