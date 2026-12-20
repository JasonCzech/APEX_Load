import type { AppiumConfig, AppiumProviderConfig, AppiumTimingConfig } from '../types/scripts'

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
