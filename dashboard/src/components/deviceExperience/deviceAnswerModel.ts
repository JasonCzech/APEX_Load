import type { DeviceExperienceDevice, DeviceExperienceTiming, RunArchiveDeviceExperience } from '../../types'

// The Device area's first line and the order of its Step timings.

export const count = (value: number | undefined) => (value ?? 0).toLocaleString('en-US')
export const counted = (value: number, one: string) => `${count(value)} ${one}${value === 1 ? '' : 's'}`

/** Milliseconds as the exports print them: one decimal under 100. */
export function ms(value: number): string {
  return value < 100 ? value.toFixed(1) : count(Math.round(value))
}

export const overTarget = (timing: DeviceExperienceTiming) => timing.ui_p95_ms !== undefined && timing.target_ms !== undefined && timing.ui_p95_ms > timing.target_ms

const lostRuns = (timing: DeviceExperienceTiming) => Math.min(timing.count, Math.max(timing.failed, timing.timed_out ?? 0))
const lostShare = (timing: DeviceExperienceTiming) => timing.count > 0 ? lostRuns(timing) / timing.count : 0

/**
 * The percentiles cover the good runs only. Once more than one run in twenty
 * failed, the 95th percentile of every run is itself a failed one, so the
 * step is worse than any time its good runs show.
 */
const FAILS_OFTEN = 0.05
/** One lost run among good ones says too little to outrank a step far over its target. */
const failsOften = (timing: DeviceExperienceTiming) => lostShare(timing) > FAILS_OFTEN && (lostRuns(timing) > 1 || lostRuns(timing) >= timing.count)

/**
 * The step rows, the worst first: the steps that failed or timed out often, by
 * the share of their runs that did (one that never succeeded leads), then
 * those whose P95 is over their target (the furthest over first), then the
 * rest by P95. A step with no UI time comes last; equal rows keep the
 * report's order.
 */
export function worstFirst(timings: readonly DeviceExperienceTiming[]): DeviceExperienceTiming[] {
  const rank = (timing: DeviceExperienceTiming) => failsOften(timing) ? 0 : overTarget(timing) ? 1 : timing.ui_p95_ms !== undefined ? 2 : 3
  const often = (timing: DeviceExperienceTiming) => failsOften(timing) ? lostShare(timing) : 0
  const lost = (timing: DeviceExperienceTiming) => failsOften(timing) ? lostRuns(timing) : 0
  const weight = (timing: DeviceExperienceTiming) => overTarget(timing) ? timing.ui_p95_ms! / timing.target_ms! : timing.ui_p95_ms ?? 0
  return [...timings].sort((a, b) => rank(a) - rank(b) || often(b) - often(a) || lost(b) - lost(a) || weight(b) - weight(a))
}

// Why a session did not open, for an archive without the server's own plain
// reason: by the words of APEX's errors (pkg/protocol/appium,
// pkg/deviceprovider), the most specific first. What the driver itself says
// may name the device, so none of the error is repeated.
const UNOPENED: ReadonlyArray<{ match: RegExp; text: string }> = [
  { match: /is masked: enter the/i, text: 'the script holds a masked device setting that must be entered again' },
  { match: /holds a reference (the run could not resolve|that is not resolved here)/i, text: 'a secret or parameter in its settings could not be read' },
  { match: /names? no udid|has no udid|capability udid "auto"|udid auto names no device/i, text: 'the script does not say which device to open' },
  { match: /the VUser was given no device of it/i, text: 'the script’s device list has no device for this virtual user' },
  { match: /the session was still opening when the run ended/i, text: 'the session was still opening when the run ended' },
  { match: /WebDriverAgent \(the helper app\) did not start/i, text: 'WebDriverAgent (the helper app) did not start' },
  { match: /WebDriverAgent \(the helper app\) was not ready in time/i, text: 'WebDriverAgent (the helper app) was not ready in time' },
  { match: /WebDriverAgent \(the helper app\) runs but could not open a session/i, text: 'WebDriverAgent (the helper app) ran, but could not open a session, often because the app under test did not start' },
  { match: /opened a simulator that the script does not name/i, text: 'Appium opened a simulator instead, which was closed' },
  { match: /of the device list already runs on/i, text: 'the server opened a device that another virtual user already had' },
  { match: /is not allowed by the CI runtime policy/i, text: 'the run’s runtime policy does not allow the Appium server’s host' },
  { match: /\bHTTP 40[13]\b|\bunauthorized\b|invalid credentials/i, text: 'the Appium server refused the credentials' },
  // Only a failed request to the server itself: a driver's answer can hold the same words about the device.
  { match: /appium server \S+ (cannot be|answered HTTP)|appium POST \/session: .*(dial tcp|connection refused|connection reset|no such host|no route to host|network is unreachable|tls:|x509:)/is, text: 'the Appium server could not be reached' },
  { match: /no devices? (is |are )?(free|available)/i, text: 'no device was free' },
  { match: /unknown device|device not found|not in the list of connected devices|could not find a connected|device offline/i, text: 'the Appium server did not find the device' },
  // Whole words: a refusal can quote a capability such as newCommandTimeout.
  { match: /no session after|deadline exceeded|\btimed[ -]?out\b|\btime-?out\b/i, text: 'the session did not open in time' },
  { match: /not installed|failed to install|does not exist or is not accessible/i, text: 'the app could not be installed or opened' },
  { match: /appium POST \/session: .*context canceled/is, text: 'the run ended before the session opened' },
  { match: /appium POST \/session: |appium did not return a session id/i, text: 'the Appium server gave no usable answer' },
  { match: /appium [a-z][a-z ]*(: | \(HTTP \d+\))/, text: 'the Appium server refused the session' },
]

function unopenedReason(device: DeviceExperienceDevice): string {
  const plain = device.failure_reason_plain?.trim().replace(/\.$/, '')
  return plain || UNOPENED.find(item => item.match.test(device.failure_reason ?? ''))?.text || 'see the error in the lane below'
}

/** The device sessions that never opened, said first; '' when every one opened. */
function unopenedText(experience: RunArchiveDeviceExperience): { text: string; all: boolean } {
  const { devices } = experience
  const unopened = devices.filter(device => !device.started)
  if (unopened.length === 0) return { text: '', all: false }
  const why = [...new Set(unopened.map(unopenedReason))].join('; ')
  const listedAll = !experience.devices_omitted
  const all = unopened.length === devices.length
  if (devices.length === 1 && listedAll) return { text: `The ${/WebDriverAgent|iPad|simulator/i.test(why) ? 'iPad' : 'device'}’s session never opened: ${why}. Nothing was measured on it.`, all }
  if (all && listedAll) return { text: `No device session opened (${count(devices.length)} tried): ${why}. Nothing was measured on a device.`, all }
  return { text: `${count(unopened.length)} of the ${counted(devices.length, 'device session')} listed never opened: ${why}.`, all: false }
}

function stepText(worst: DeviceExperienceTiming | undefined): string {
  if (!worst) return 'No step has a UI time.'
  const where = `“${worst.step}” on ${worst.device}`
  const times = worst.ui_p95_ms === undefined ? '' : `P50 ${ms(worst.ui_p50_ms ?? 0)} ms, P95 ${ms(worst.ui_p95_ms)} ms`
  if (failsOften(worst)) {
    const lost = lostRuns(worst)
    if (lost >= worst.count) return `${where} never succeeded.`
    const timedOut = worst.timed_out ?? 0
    const what = timedOut >= lost ? 'timed out' : `failed${timedOut > 0 ? ` (${count(timedOut)} timed out)` : ''}`
    return `Worst step: ${where}, ${count(lost)} of ${counted(worst.count, 'run')} ${what}.${times && ` Its good runs: ${times}.`}`
  }
  if (!times) return 'No step has a UI time.'
  const target = worst.within_target_pct === undefined ? '' : `, ${worst.within_target_pct.toFixed(1)}% within ${worst.target_ms === undefined ? 'target' : `the ${ms(worst.target_ms)} ms target`}`
  return `${overTarget(worst) ? 'Furthest over its target' : 'Slowest step'}: ${where}, ${times}${target}.`
}

/**
 * The run in one line: a device that never opened, then what ran, what went
 * wrong, and the worst step (rows are worstFirst's).
 */
export function deviceAnswer(experience: RunArchiveDeviceExperience, rows: readonly DeviceExperienceTiming[]): string {
  const unopened = unopenedText(experience)
  if (unopened.all) return unopened.text
  const devices = experience.devices
  const sum = (values: Array<number | undefined>) => values.reduce<number>((total, value) => total + (value ?? 0), 0)
  const remainders = experience.unattributed_crashes ?? []
  const crashes = sum([...devices.map(device => device.crashes), ...remainders.map(item => item.crashes)])
  const notResponding = sum([...devices.map(device => device.not_responding), ...remainders.map(item => item.not_responding)])
  const unknown = devices.filter(device => device.crashes === undefined).length
  const closed = sum(devices.map(device => device.crashes_closed_from_outside))
  // The one row of a device that never opened is its failed opening, not a step.
  const started = devices.filter(device => device.started)
  const parts = [`${counted(sum(started.map(device => device.steps)), 'step run')}`, `${count(sum(started.map(device => device.failed_steps)))} failed`]
  if (unknown < devices.length) parts.push(`${count(crashes)} ${crashes === 1 ? 'crash' : 'crashes'}${closed > 0 ? ` (${count(closed)} of them the app closed from outside)` : ''}`)
  if (notResponding > 0) parts.push(`${count(notResponding)} not responding`)
  if (unknown) parts.push(`crashes not known on ${counted(unknown, 'device VUser')}`)
  return `${unopened.text && `${unopened.text} `}${parts.join(', ')}. ${stepText(rows[0])}`
}
