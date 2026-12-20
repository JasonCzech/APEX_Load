import type { AppiumConfig, AppiumProviderConfig } from '../types/scripts'

/**
 * The provider block for a chosen provider name: none for the default
 * (generic, so the script's digest does not change).
 */
export function appiumProviderFor(name: string): AppiumProviderConfig | undefined {
  return name ? { name } : undefined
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
