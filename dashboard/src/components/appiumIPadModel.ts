// The script editor's iPad setup: it reads and writes the same config.appium
// the other fields and the raw capabilities use. Where a capability may be
// written follows pkg/deviceprovider (capabilityPlaces).
import type { AppiumConfig } from '../types/scripts'
import { appiumAppWith, appiumDeviceCloud } from './appiumRuntimeModel'

/** The maps inside the capabilities that may hold a capability too, in the order they are read. */
const OPTION_MAPS = ['appium:options', 'bstack:options', 'sauce:options', 'lt:options', 'kobiton:options', 'tb:options', 'perfecto:options']

type Capabilities = Record<string, unknown>

interface Place {
  /** The option map's key; absent for a capability written beside the others. */
  map?: string
  key: string
}

function asMap(value: unknown): Capabilities | undefined {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Capabilities : undefined
}

/** Every place that holds the capability; the one Appium reads first leads (appium:options wins). */
function placesOf(capabilities: Capabilities | undefined, name: string): Place[] {
  const found: Place[] = []
  const keys = [`appium:${name}`, name]
  const inMap = (map: string) => {
    for (const mapKey of Object.keys(capabilities || {}).filter(key => key.toLowerCase() === map).sort()) {
      const nested = asMap(capabilities?.[mapKey])
      for (const key of keys) if (nested && key in nested) found.push({ map: mapKey, key })
    }
  }
  inMap(OPTION_MAPS[0])
  for (const key of keys) if (capabilities && key in capabilities) found.push({ key })
  OPTION_MAPS.slice(1).forEach(inMap)
  return found
}

function valueAt(capabilities: Capabilities, place: Place): unknown {
  return place.map ? asMap(capabilities[place.map])?.[place.key] : capabilities[place.key]
}

/** The first non-blank text of a capability, or ''. */
export function capabilityText(capabilities: Capabilities | undefined, name: string): string {
  for (const place of placesOf(capabilities, name)) {
    const value = valueAt(capabilities!, place)
    if ((typeof value === 'string' && value.trim() !== '') || typeof value === 'number') return String(value)
  }
  return ''
}

/** A switch capability that is written as true anywhere (true or "true"). */
export function capabilitySwitchedOn(capabilities: Capabilities | undefined, name: string): boolean {
  return placesOf(capabilities, name).some(place => {
    const value = valueAt(capabilities!, place)
    return value === true || (typeof value === 'string' && value.trim().toLowerCase() === 'true')
  })
}

/**
 * The capabilities with one capability changed: every place the author wrote
 * it in gets the value, else it is added as appium:name. undefined removes it
 * from all of them. Everything else stays as written.
 */
export function capabilitiesWith(capabilities: Capabilities | undefined, name: string, value: unknown): Capabilities {
  const next: Capabilities = { ...capabilities }
  const places = placesOf(capabilities, name)
  if (value !== undefined && places.length === 0) places.push({ key: `appium:${name}` })
  for (const place of places) {
    let target = next
    if (place.map) {
      target = { ...asMap(next[place.map]) }
      next[place.map] = target
    }
    if (value === undefined) delete target[place.key]
    else target[place.key] = value
  }
  return next
}

/** Whether the script opens an iPad or iPhone: its platformName, else its driver. */
export function appiumTargetsIOS(config: AppiumConfig | undefined): boolean {
  const platform = capabilityText(config?.capabilities, 'platformName').trim().toLowerCase()
  if (platform) return platform === 'ios'
  return capabilityText(config?.capabilities, 'automationName').trim().toLowerCase() === 'xcuitest'
}

export function ipadUDID(config: AppiumConfig): string {
  return capabilityText(config.capabilities, 'udid')
}

export function ipadBundleID(config: AppiumConfig): string {
  return capabilityText(config.capabilities, 'bundleId') || config.app?.id || ''
}

/** A udid that names one device: not blank and not "auto". */
function namesDevice(udid: string | undefined): boolean {
  const text = (udid || '').trim()
  return text !== '' && text.toLowerCase() !== 'auto'
}

/**
 * A script whose provider is still unset becomes Local once every device it
 * opens has a udid, which is what Local needs (deviceprovider.ValidateIOSDevice).
 * A provider the author wrote, "generic" too, stays.
 */
function withLocalProvider(config: AppiumConfig): AppiumConfig {
  if ((config.provider?.name || '').trim() !== '') return config
  const devices = config.devices || []
  const named = devices.length > 0 ? devices.every(device => namesDevice(device.udid)) : namesDevice(ipadUDID(config))
  return named ? { ...config, provider: { ...config.provider, name: 'local' } } : config
}

function withCapability(config: AppiumConfig, name: string, value: unknown): AppiumConfig {
  return { ...config, capabilities: capabilitiesWith(config.capabilities, name, value) }
}

const written = (text: string) => text.trim() === '' ? undefined : text

/** The config with the iPad's udid written; the first udid entered also picks the Local provider. */
export function withIPadUDID(config: AppiumConfig, text: string): AppiumConfig {
  const next = withCapability(config, 'udid', written(text))
  return ipadUDID(config) ? next : withLocalProvider(next)
}

/**
 * The config with the app's bundle id written as appium:bundleId. An App ID
 * that named the same app follows it.
 */
export function withIPadBundleID(config: AppiumConfig, text: string): AppiumConfig {
  const value = written(text)
  let next = withCapability(config, 'bundleId', value)
  const id = config.app?.id
  const before = capabilityText(config.capabilities, 'bundleId')
  if (id && (!before || before === id)) {
    next = { ...next, app: appiumAppWith(config.app, { id: value }) }
    if (!next.app) delete next.app
  }
  return ipadBundleID(config) ? next : withLocalProvider(next)
}

export function withIPadKeepSignedIn(config: AppiumConfig, on: boolean): AppiumConfig {
  return withCapability(config, 'noReset', on ? true : undefined)
}

/** What the session will do to the installed app and its data, or '' (deviceprovider.IOSAppDataWarning). */
export function ipadAppDataWarning(config: AppiumConfig): string {
  if (appiumDeviceCloud((config.provider?.name || '').trim().toLowerCase())) return ''
  if (capabilitySwitchedOn(config.capabilities, 'fullReset')) {
    return 'appium:fullReset removes the app and its data from the iPad, the sign-in too, at each session. Remove it to keep the app signed in.'
  }
  const installs = capabilityText(config.capabilities, 'app') !== '' || !!config.app?.ref
  if (!installs) return ''
  return capabilitySwitchedOn(config.capabilities, 'noReset')
    ? 'This script names an app file, but "Keep the app signed in" keeps the app already on the iPad: the new build is not installed. Put the build on the iPad yourself, or name only the bundle id.'
    : 'This script installs the app (appium:app or an app reference). On a real iPad that can remove the installed app and its sign-in. Put the build on the iPad yourself and name only the bundle id, or keep the app signed in, which also keeps the old build.'
}
