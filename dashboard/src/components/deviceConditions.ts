import type { DeviceSession } from '../types'

/**
 * What an iOS session ran on and in which state, in the server's words
 * (pkg/api/device_conditions.go). A session that did not record it (Android,
 * a device cloud, an older generator) has no words here.
 */
export type DeviceConditions = Pick<DeviceSession, 'device_kind' | 'model' | 'window_size' | 'orientation' | 'thermal_start' | 'thermal_end'>

/** The label of a session that is not known to have run on a real device; '' for one that is, or that nobody asked. */
export function deviceKindText(kind: string | undefined): string {
  if (kind === 'simulator') return 'simulator, not iPad performance'
  if (kind === 'not_confirmed') return 'device not confirmed'
  return ''
}

/** A device's model with that label. */
export function deviceModelText(model: string, kind: string | undefined): string {
  const label = deviceKindText(kind)
  if (!label) return model
  return model ? `${model} (${label})` : label
}

/** The window an iOS session opened and how it was held ("820x1180 portrait"), as far as known. */
export function deviceWindowText(device: Pick<DeviceConditions, 'window_size' | 'orientation'>): string {
  return [device.window_size, device.orientation].filter(Boolean).join(' ')
}

const isIPad = (model: string | undefined) => /^ipad/i.test(model ?? '')

/**
 * A device's name as a title: "iPad" is put before the name of an iPad whose
 * label does not say it. The label itself, which SLA filters and comparisons
 * key on, is not changed.
 */
export function deviceTitle(name: string, model: string | undefined): string {
  return isIPad(model) && !/ipad/i.test(name) ? `iPad · ${name}` : name
}

/** What an iOS session's system is called: iPadOS only on a model that is an iPad. */
export function deviceSystemName(model: string | undefined): string {
  return isIPad(model) ? 'iPadOS' : 'iOS'
}

/** A session's system as a report names it: an iPad's is iPadOS. */
export function deviceOSText(os: string | undefined, model: string | undefined): string {
  return isIPad(model) && /^iOS( |$)/.test(os ?? '') ? `iPadOS${os!.slice(3)}` : os ?? ''
}

const hot = (state: string | undefined) => state === 'serious' || state === 'critical'

/**
 * Which temperature readings of an iOS device are missing, so that a device
 * never read does not look like a cool one; '' for a simulator, for a session
 * that did not record what it ran on, and when both readings are there.
 */
export function deviceTemperatureUnknownText(device: DeviceConditions): string {
  if (device.device_kind !== 'real' && device.device_kind !== 'not_confirmed') return ''
  if (!device.thermal_start && !device.thermal_end) return 'temperature not known at the start or the end'
  if (!device.thermal_start) return 'temperature not known at the start'
  return device.thermal_end ? '' : 'temperature not known at the end'
}

/** Says that a device was hot, with both readings; '' when it was not, or for a simulator, whose thermal state is not a device's. */
export function deviceHeatText(device: DeviceConditions): string {
  if (device.device_kind === 'simulator' || (!hot(device.thermal_start) && !hot(device.thermal_end))) return ''
  const noun = isIPad(device.model) ? 'iPad' : /^iphone/i.test(device.model ?? '') ? 'iPhone' : 'device'
  return `the ${noun} was hot; it may have slowed itself down (thermal state: ${device.thermal_start || 'not known'} at the start, ${device.thermal_end || 'not known'} at the end)`
}
