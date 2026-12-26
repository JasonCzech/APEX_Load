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

/** The app the session opens, as it is sent (appium:bundleId). An App ID is never sent: ipadUnopenedAppID. */
export function ipadBundleID(config: AppiumConfig): string {
  return capabilityText(config.capabilities, 'bundleId')
}

/**
 * The App ID of a script whose session opens no app: it only names the app,
 * so without a step that opens it the session stays on the Home screen
 * (dsl.AppiumIOSWarnings knows the steps too). '' when the session opens one.
 */
export function ipadUnopenedAppID(config: AppiumConfig): string {
  const opens = ipadBundleID(config) || config.app?.ref || config.app?.file || ['app', 'browserName'].some(name => capabilityText(config.capabilities, name))
    // Kobiton's own spelling (deviceprovider.appCapability).
    || capabilityText(config.capabilities, 'kobiton:app')
  return opens ? '' : (config.app?.id || '').trim()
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

/** Whether the App ID names the app of the bundle id, so that it follows a change of it. */
export function ipadAppIDFollows(config: AppiumConfig): boolean {
  return !!config.app?.id && config.app.id === ipadBundleID(config)
}

/**
 * The config with the app's bundle id written as appium:bundleId. An App ID
 * that named the same app follows it, but a cleared field never removes the
 * App ID: it is then the one from before the field was edited, and follows
 * the next value typed if it followed the field before. One that did not
 * follow then stays, also when the text typed passes through it.
 */
export function withIPadBundleID(config: AppiumConfig, text: string, edited?: { appID?: string; follows: boolean }): AppiumConfig {
  const value = written(text)
  let next = withCapability(config, 'bundleId', value)
  const id = config.app?.id
  const before = capabilityText(config.capabilities, 'bundleId')
  if (id && (edited ? edited.follows && (before === id || before === '') : before === id)) {
    next = { ...next, app: appiumAppWith(config.app, { id: value ?? (edited?.appID || id) }) }
  }
  return ipadBundleID(config) ? next : withLocalProvider(next)
}

/** The config with one capability written where the author has it, or removed when the text is blank. */
export function withIPadSigning(config: AppiumConfig, name: string, text: string): AppiumConfig {
  return withCapability(config, name, written(text))
}

/** What Xcode calls the certificate a team signs a development build with. */
export const IPAD_SIGNING_IDENTITY = 'Apple Development'

/**
 * The config with the Apple team ID written. A team counts only together with
 * a signing identity, so an unset one is filled in, and removed again with the team.
 */
export function withIPadTeamID(config: AppiumConfig, text: string): AppiumConfig {
  const had = ipadCapability(config, 'xcodeOrgId')
  const next = withIPadSigning(config, 'xcodeOrgId', text)
  const identity = ipadCapability(next, 'xcodeSigningId')
  if (text.trim() !== '') return identity ? next : withCapability(next, 'xcodeSigningId', IPAD_SIGNING_IDENTITY)
  return had && identity === IPAD_SIGNING_IDENTITY ? withCapability(next, 'xcodeSigningId', undefined) : next
}

export function ipadCapability(config: AppiumConfig, name: string): string {
  return capabilityText(config.capabilities, name)
}

export function withIPadProvisioning(config: AppiumConfig, on: boolean): AppiumConfig {
  return withCapability(config, 'allowProvisioningDeviceRegistration', on ? true : undefined)
}

export function withIPadKeepSignedIn(config: AppiumConfig, on: boolean): AppiumConfig {
  return withCapability(config, 'noReset', on ? true : undefined)
}

// The freeze check is asked for by one of Appium's settings, which is written
// in a settings map or as settings[name], each also with the appium: prefix;
// the last of these counts (deviceprovider.TakeAppiumSetting).
const FREEZE_SETTING = 'accessibilityDeadline'
const SETTINGS_MAPS = ['appium:settings', 'settings']
const FREEZE_KEYS = [`appium:settings[${FREEZE_SETTING}]`, `settings[${FREEZE_SETTING}]`]
/** The shortest and longest limit the generator takes, and the one that also proves a zero (ios_freeze.go). */
const FREEZE_MIN_SECONDS = 5
const FREEZE_MAX_SECONDS = 600

function freezePlace(capabilities: Capabilities | undefined): Place | undefined {
  const written: Place[] = [
    ...SETTINGS_MAPS.filter(map => FREEZE_SETTING in (asMap(capabilities?.[map]) || {})).map(map => ({ map, key: FREEZE_SETTING })),
    ...FREEZE_KEYS.filter(key => capabilities && key in capabilities).map(key => ({ key })),
  ]
  return written[written.length - 1]
}

/**
 * What the script writes for the freeze check: whether it turns it on, the
 * limit in seconds, and whether something is written that leaves it off.
 */
export function ipadFreezeCheck(config: AppiumConfig): { on: boolean; seconds: number; ignored: boolean } {
  const place = freezePlace(config.capabilities)
  const written = place ? valueAt(config.capabilities!, place) : undefined
  const seconds = typeof written === 'number' || typeof written === 'string' ? Number(String(written).trim() || NaN) : NaN
  const on = seconds >= FREEZE_MIN_SECONDS && seconds <= FREEZE_MAX_SECONDS
  return { on, seconds, ignored: !!place && !on && written !== 0 }
}

/**
 * The config with the freeze check on (the author's own limit stays when it
 * works, else 5 seconds) or off (the setting removed wherever it is written).
 * Everything else stays as written.
 */
export function withIPadFreezeCheck(config: AppiumConfig, on: boolean): AppiumConfig {
  const capabilities: Capabilities = { ...config.capabilities }
  if (on) {
    if (ipadFreezeCheck(config).on) return config
    const place = freezePlace(capabilities) || { key: FREEZE_KEYS[0] }
    if (place.map) capabilities[place.map] = { ...asMap(capabilities[place.map]), [place.key]: FREEZE_MIN_SECONDS }
    else capabilities[place.key] = FREEZE_MIN_SECONDS
  } else {
    for (const map of SETTINGS_MAPS) {
      const settings = asMap(capabilities[map])
      if (!settings || !(FREEZE_SETTING in settings)) continue
      const rest = { ...settings }
      delete rest[FREEZE_SETTING]
      if (Object.keys(rest).length > 0) capabilities[map] = rest
      else delete capabilities[map]
    }
    for (const key of FREEZE_KEYS) delete capabilities[key]
  }
  return { ...config, capabilities }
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
