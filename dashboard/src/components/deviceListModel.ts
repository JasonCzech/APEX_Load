import type { AppiumDevice } from '../types/scripts'

// config.appium.devices: one device per VUser. Keep in step with
// pkg/deviceprovider/devices.go.

/** The most entries config.appium.devices may hold (deviceprovider.MaxDevices). */
export const MAX_GROUP_DEVICES = 20

export type AppiumDeviceField = keyof AppiumDevice

const ALL_DEVICE_FIELDS: readonly AppiumDeviceField[] = ['name', 'platform_version', 'udid', 'group']

/** The entry fields each provider can act on (deviceSelectorFields). */
const PROVIDER_DEVICE_FIELDS: Readonly<Record<string, readonly AppiumDeviceField[]>> = {
  generic: ['name', 'platform_version', 'udid'],
  local: ['name', 'platform_version', 'udid'],
  browserstack: ['name', 'platform_version'],
  kobiton: ALL_DEVICE_FIELDS,
}

export const KOBITON_DEVICE_GROUPS = ['ANY', 'ORGANIZATION', 'KOBITON'] as const

function providerKey(provider: string | undefined): string {
  return (provider ?? '').trim().toLowerCase() || 'generic'
}

/** The fields a provider's entries may set; all of them for a provider this page does not know. */
export function deviceFieldsForProvider(provider: string | undefined): readonly AppiumDeviceField[] {
  return PROVIDER_DEVICE_FIELDS[providerKey(provider)] ?? ALL_DEVICE_FIELDS
}

/** The tag in a masked udid or name ("[REDACTED:a1b2c3]", deviceprovider.MaskDeviceText), or undefined. */
export function maskedDeviceTag(text: string | undefined): string | undefined {
  return /^\s*\[REDACTED:([0-9a-f]{6})\]\s*$/.exec(text ?? '')?.[1]
}

/** How a list editor names a stored udid it cannot show; sent back unchanged, the server keeps it. */
export function keptDeviceText(tag: string): string {
  return `device ${tag} (kept)`
}

const SECRET_REFERENCE = /\{\{\s*secret\.[^{}]*\}\}/g

/** One entry in words. A udid never shows as written: its tag, its reference, or that one is set. */
export function describeDevice(device: AppiumDevice | undefined): string {
  const nameTag = maskedDeviceTag(device?.name)
  const name = nameTag ? keptDeviceText(nameTag) : (device?.name ?? '').trim()
  const version = (device?.platform_version ?? '').trim()
  const udid = (device?.udid ?? '').trim()
  const udidTag = maskedDeviceTag(udid)
  const udidText = !udid ? '' : udidTag ? keptDeviceText(udidTag) : udid.replace(SECRET_REFERENCE, '').trim() === '' ? udid : 'udid set'
  const group = (device?.group ?? '').trim()
  return [name, version && `OS ${version}`, udidText, group && `group ${group}`].filter(Boolean).join(', ') || 'not set'
}

/** The list in words, or "No device list" for an explicit empty one. */
export function describeDeviceList(value: unknown): string {
  if (!Array.isArray(value) || value.length === 0) return 'No device list'
  return value.map((device, index) => `${index + 1}. ${describeDevice(device as AppiumDevice)}`).join('; ')
}

function asRecord(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

/** Capabilities that name one device for every session (singleDeviceCapabilities). */
const SINGLE_DEVICE_CAPABILITIES = ['udid', 'deviceName', 'device', 'avd'] as const

function written(value: unknown): boolean {
  return value !== undefined && value !== null && (typeof value !== 'string' || value.trim() !== '')
}

/** The ones that name a model on BrowserStack: there they name the entries that have no name (modelCapabilities). */
const MODEL_CAPABILITIES: readonly string[] = ['deviceName', 'device']

/** The capabilities and the provider option that name a device in the script's own settings. */
function namedDevices(capabilities: Record<string, unknown> | undefined, options: Record<string, unknown> | undefined): { capabilities: string[]; option: boolean } {
  const places = [asRecord(capabilities), asRecord(capabilities?.['appium:options']), asRecord(capabilities?.['bstack:options'])]
  return {
    capabilities: SINGLE_DEVICE_CAPABILITIES.filter(name => places.some(place => written(place[name]) || written(place[`appium:${name}`]))),
    option: typeof options?.device === 'string' && options.device.trim() !== '',
  }
}

/** sharedName: entries without a name take the model the settings hold. */
function singleDeviceProblems(named: ReturnType<typeof namedDevices>, sharedName: boolean): string[] {
  const problems = named.capabilities
    .filter(name => !sharedName || !MODEL_CAPABILITIES.includes(name))
    .map(name => `Capability ${name} names one device for every VUser: remove it, the list names each VUser's.`)
  if (named.option && !sharedName) {
    problems.push("Device cloud option device names one device for every VUser: remove it, the list names each VUser's.")
  }
  return problems
}

const DEVICE_FIELD_LABELS: Readonly<Record<AppiumDeviceField, string>> = {
  name: 'Name',
  platform_version: 'OS version',
  udid: 'UDID',
  group: 'Device group',
}

export function deviceFieldLabel(field: AppiumDeviceField): string {
  return DEVICE_FIELD_LABELS[field]
}

function sentenceLabel(field: AppiumDeviceField): string {
  const label = DEVICE_FIELD_LABELS[field]
  return /^[A-Z]{2}/.test(label) ? label : label.toLowerCase()
}

export interface DeviceListProblem {
  text: string
  /** The 0-based entry it is about, and that entry's field; absent for the list or the entry as a whole. */
  device?: number
  field?: AppiumDeviceField
}

/** The most characters of a selector field (deviceprovider maxOptionRunes). */
export const MAX_DEVICE_FIELD_LENGTH = 255

/** Why the server would refuse a field's text (validateSelectorField), or ''. */
function deviceFieldProblem(field: AppiumDeviceField, text: string): string {
  const label = sentenceLabel(field)
  if ([...text].length > MAX_DEVICE_FIELD_LENGTH || /\p{Cc}/u.test(text)) return `${label} must be one line of at most ${MAX_DEVICE_FIELD_LENGTH} characters.`
  if (text.includes('{{')) {
    return text.replace(SECRET_REFERENCE, '').includes('{{') ? `${label} may hold a {{secret.NAME}} reference and no other.` : ''
  }
  if (field === 'group') {
    return KOBITON_DEVICE_GROUPS.some(name => name === text.trim().toUpperCase()) ? '' : `${label} must be one of ${KOBITON_DEVICE_GROUPS.join(', ')}.`
  }
  if (field === 'platform_version') return ''
  if (text.includes('[REDACTED') && !maskedDeviceTag(text)) return `${label} is masked. Enter it again.`
  if (field === 'udid' && text.trim().toLowerCase() === 'auto') return "auto names no device. Enter the device's UDID, or leave it out."
  return ''
}

/**
 * What the server would refuse in a device list (deviceprovider.ValidateDevices),
 * an entry named by its position and never by what it holds.
 */
export function deviceListProblems(
  devices: readonly AppiumDevice[],
  { provider, capabilities, options }: { provider?: string; capabilities?: Record<string, unknown>; options?: Record<string, unknown> },
): DeviceListProblem[] {
  if (devices.length === 0) return []
  const accepted = deviceFieldsForProvider(provider)
  const problems: DeviceListProblem[] = []
  if (devices.length > MAX_GROUP_DEVICES) problems.push({ text: `A group may have ${MAX_GROUP_DEVICES} devices; the list has ${devices.length}.` })
  const udids = new Map<string, number>()
  const named = namedDevices(capabilities, options)
  const settingsNameModel = named.option || named.capabilities.some(name => MODEL_CAPABILITIES.includes(name))
  let sharedName = false
  devices.forEach((device, index) => {
    const position = index + 1
    const add = (text: string, field?: AppiumDeviceField) => problems.push({ text: `Device ${position}${text}`, device: index, ...(field ? { field } : {}) })
    const set = ALL_DEVICE_FIELDS.filter(field => (device[field] ?? '').trim() !== '')
    if (set.length === 0) {
      add(` names no device: set one of ${accepted.map(sentenceLabel).join(', ')}.`)
      return
    }
    let valid = true
    for (const field of set) {
      const problem = accepted.includes(field)
        ? deviceFieldProblem(field, device[field] ?? '')
        : `the ${providerKey(provider)} provider cannot choose a device by ${sentenceLabel(field)}. Clear it.`
      if (problem) {
        valid = false
        add(`: ${problem}`, field)
      }
    }
    if (valid && providerKey(provider) === 'browserstack' && !set.includes('name')) {
      sharedName = true
      if (!settingsNameModel) add(': BrowserStack opens a device by its name. Enter one, or write the name such devices share as deviceName in the bstack:options capability.', 'name')
    }
    // {{secret.X}} and {{ secret.X }} are one udid.
    const udid = (device.udid ?? '').replace(/\s+/g, '')
    if (!udid) return
    const first = udids.get(udid)
    if (first && udid.toLowerCase() !== 'auto') add(` has the same UDID as device ${first}.`, 'udid')
    else udids.set(udid, first ?? position)
  })
  return [...problems, ...singleDeviceProblems(named, sharedName).map(text => ({ text }))]
}
