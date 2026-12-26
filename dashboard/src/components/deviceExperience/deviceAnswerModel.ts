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

// Why a session did not open, for a report without the server's own plain
// reason. The lists, their order and their words are those of
// pkg/api/device_session_reason.go, so that a card and an export of one report
// agree; __fixtures__/deviceReasons.json holds both to the same answers. What
// the driver itself says may name the device, so none of the error is repeated.
type Reason = { match: RegExp; text: string }

/** How APEX itself opens an error: before what the driver's words name. */
const OWN_REASONS: readonly Reason[] = [
  { match: /^no session after .*raise session start timeout/, text: 'no session opened in time: check the device is not locked, or raise Session start timeout' },
  { match: /^no session after /, text: 'no session opened in time: check the iPad is not locked and trusts the Mac, and see the Appium log' },
  { match: /^webdriveragent \(the helper app\) was not ready in time\..*the script sets appium:wdalaunchtimeout itself/, text: "WebDriverAgent (the helper app) was not ready in time: raise appium:wdaLaunchTimeout in the script's Capabilities, or remove it, and check the iPad is unlocked" },
  { match: /^webdriveragent \(the helper app\) was not ready in time/, text: 'WebDriverAgent (the helper app) was not ready in time: raise Session start timeout, and check the iPad is unlocked' },
  { match: /^webdriveragent \(the helper app\) did not start/, text: 'WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up' },
  { match: /^webdriveragent \(the helper app\) runs but could not open a session[^]*(?:invalid code signature|not been explicitly trusted)/, text: 'the app could not be installed or opened because of its signature: check that it is signed for this iPad, that its provisioning profile is valid and that the iPad trusts its developer' },
  { match: /^webdriveragent \(the helper app\) runs but could not open a session/, text: 'WebDriverAgent (the helper app) runs but could not open a session, often because the app under test did not start' },
  { match: /^appium opened a simulator that the script does not name/, text: "Appium opened a simulator that the script does not name: write the iPad's udid in the script" },
  { match: /^the server opened the device that device \d+ of the device list already runs on/, text: 'the Appium server opened a device that another entry of the device list already uses: give each entry the udid of its own device' },
  { match: /^appium did not return a session id/, text: 'the Appium server gave no usable answer' },
]

/** Why no answer of the server came. */
const TRANSPORT_REASONS: readonly Reason[] = [
  { match: /is not allowed by the ci runtime policy/, text: "the run's runtime policy does not allow the Appium server's host" },
  { match: /http 40[13] with a response that is not json/, text: 'the Appium server refused the credentials' },
  { match: /with a response that is not json|response exceeds \d+ bytes/, text: "the server at the script's Appium address did not answer as an Appium server does" },
  { match: /connection refused|connection reset|no such host|no route to host|network is unreachable|dial |tls|x509/, text: 'the Appium server could not be reached' },
  { match: /context canceled/, text: 'the run ended before the session opened' },
  { match: /deadline exceeded|\btimeout\b/, text: 'no session opened in time: check the device is not locked, or raise Session start timeout' },
]

/** What a driver, or a device cloud, says of a session it refused. */
const DRIVER_REASONS: readonly Reason[] = [
  { match: /http 40[13]/, text: 'the Appium server refused the credentials' },
  { match: /device (?:\S+ )?(?:is )?unauthorized|adb_vendor_keys|device still authorizing/, text: 'the device has not accepted USB debugging from this computer: unlock it and accept the question on its screen' },
  { match: /unauthorized|invalid credentials/, text: 'the Appium server refused the credentials' },
  { match: /unable to launch webdriveragent|webdriveragentrunner|xcodebuild/, text: 'WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up' },
  { match: /failed to verify code signature|valid provisioning profile for this executable|applicationverificationfailed|invalid code signature|not been explicitly trusted/, text: 'the app could not be installed or opened because of its signature: check that it is signed for this iPad, that its provisioning profile is valid and that the iPad trusts its developer' },
  { match: /(?:failed|unable|could not|cannot|can't) (?:to )?install|install_failed|installation failed/, text: 'the app could not be installed or opened' },
  { match: /code ?sign|provisioning profile|development team/, text: 'WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up' },
  { match: /unknown device|device not found|not in the list of connected devices|could not find a connected/, text: 'the Appium server did not find the device' },
  { match: /no (?:real )?(?:matching|suitable) (?:real )?devices?\b|no (?:real )?devices? (?:(?:is|are|was|were) )?(?:currently )?(?:free|available) (?:with|for|matching|that)\b/, text: 'no device that fits the script was available: check the device and the system version it asks for' },
  { match: /no (?:real )?devices? (?:(?:is|are|was|were) )?(?:currently )?(?:free|available)\b|all (?:matching )?devices (?:are |were )?(?:currently )?(?:busy|in use)\b/, text: 'no device was free' },
  { match: /no devices? |device offline|not connected/, text: 'the Appium server did not find the device' },
  { match: /not installed|does not exist or is not accessible/, text: 'the app could not be installed or opened' },
  { match: /deadline exceeded|timed out|\btimeout\b/, text: 'no session opened in time: check the device is not locked, or raise Session start timeout' },
]

/** Why APEX asked no server for a session. */
const NOT_REQUESTED_REASONS: readonly Reason[] = [
  { match: /is not allowed by the ci runtime policy/, text: "the run's runtime policy does not allow the Appium server's host" },
  { match: /holds a reference (?:the run could not resolve|that is not resolved here)/, text: "a secret or parameter in the script's device settings could not be read" },
  { match: / is masked: enter the /, text: 'a device setting of the script is masked and must be entered again' },
  { match: /has no udid|name no udid|capability udid /, text: 'the script does not say which device to open' },
  { match: /the vuser was given no device of it/, text: "the script's device list has no device for this virtual user" },
  { match: /was not uploaded to the device provider/, text: 'the app file was not uploaded to the device provider' },
]

/** What the engine itself says of a session. */
const END_REASONS: readonly string[] = [
  'the session was still opening when the run ended',
  'the shared init was still running when the run ended',
  'no session opened in time for the shared teardown: raise APEXLOAD_TEARDOWN_TIMEOUT',
]
const NO_ERROR_RECORDED = 'the session did not open; no error was recorded'
const SESSION_REQUEST = 'start the appium session'

function reasonOfError(error: string): string {
  const said = error.trim().toLowerCase()
  if (said === '' || said === NO_ERROR_RECORDED) return ''
  const ended = END_REASONS.find(reason => said.includes(reason.toLowerCase()))
  if (ended) return ended
  const reasonIn = (reasons: readonly Reason[], text: string) => reasons.find(item => item.match.test(text))?.text
  const request = said.indexOf(SESSION_REQUEST)
  // A renewal that is refused without asking again repeats the last session's own error, without the opening.
  if (request < 0) return reasonIn(OWN_REASONS, said) ?? reasonIn(NOT_REQUESTED_REASONS, said) ?? "the session could not be requested: check the script's Appium settings"
  // Past "start the appium session: ", or past "... with app <the app's reference>: ".
  const asked = said.slice(request + SESSION_REQUEST.length)
  const answerAt = asked.indexOf(': ')
  const answer = answerAt < 0 ? '' : asked.slice(answerAt + 2)
  const own = reasonIn(OWN_REASONS, answer)
  if (own) return own
  if (answer.startsWith('appium post /session: ')) return reasonIn(TRANSPORT_REASONS, answer) ?? 'the Appium server could not be reached'
  return reasonIn(DRIVER_REASONS, answer) ?? 'the Appium server refused the session'
}

/** Why a device's session never opened, in APEX's words only; '' when no error was recorded. */
export function plainUnopenedReason(device: Pick<DeviceExperienceDevice, 'failure_reason' | 'failure_reason_plain'>): string {
  return device.failure_reason_plain?.trim() || reasonOfError(device.failure_reason ?? '')
}

function unopenedReason(device: DeviceExperienceDevice): string {
  return plainUnopenedReason(device).replace(/\.$/, '') || 'no error was recorded'
}

/** The VUser id on the rows of a group's shared init and teardown, which none of its VUsers runs. */
export const SHARED_LIFECYCLE_VUSER = -1

/** The session of a group's shared init that never opened: it is none of the group's devices. */
export const isUnopenedSharedInit = (device: Pick<DeviceExperienceDevice, 'started' | 'vuser_id'>) => !device.started && device.vuser_id === SHARED_LIFECYCLE_VUSER

/** The steps that ran on a device. The one row of a session that never opened is its failed opening, not a step. */
export function deviceStepTotals(devices: readonly DeviceExperienceDevice[]): { steps: number; failed: number } {
  const started = devices.filter(device => device.started)
  return {
    steps: started.reduce((sum, device) => sum + device.steps, 0),
    failed: started.reduce((sum, device) => sum + device.failed_steps, 0),
  }
}

/** The sessions that never opened, said first, a group's shared init before its devices; '' when every one opened. */
function unopenedText(experience: RunArchiveDeviceExperience): { text: string; all: boolean } {
  const shared = experience.devices.filter(isUnopenedSharedInit)
  const devices = unopenedDevicesText(experience, experience.devices.filter(device => !isUnopenedSharedInit(device)))
  if (shared.length === 0) return devices
  const text = shared.map(device => `The shared init${device.group ? ` of ${device.group}` : ''} opened no device session: ${unopenedReason(device)}.`).join(' ')
  if (shared.length === experience.devices.length && !experience.devices_omitted) return { text: `${text} Nothing was measured on a device.`, all: true }
  return { text: [text, devices.text].filter(Boolean).join(' '), all: devices.all }
}

function unopenedDevicesText(experience: RunArchiveDeviceExperience, devices: readonly DeviceExperienceDevice[]): { text: string; all: boolean } {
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
  const devices = experience.devices.filter(device => !isUnopenedSharedInit(device))
  const sum = (values: Array<number | undefined>) => values.reduce<number>((total, value) => total + (value ?? 0), 0)
  const remainders = experience.unattributed_crashes ?? []
  const crashes = sum([...devices.map(device => device.crashes), ...remainders.map(item => item.crashes)])
  const notResponding = sum([...devices.map(device => device.not_responding), ...remainders.map(item => item.not_responding)])
  const unknown = devices.filter(device => device.crashes === undefined).length
  const closed = sum(devices.map(device => device.crashes_closed_from_outside))
  const ran = deviceStepTotals(devices)
  const parts = [counted(ran.steps, 'step run'), `${count(ran.failed)} failed`]
  if (unknown < devices.length) parts.push(`${count(crashes)} ${crashes === 1 ? 'crash' : 'crashes'}${closed > 0 ? ` (${count(closed)} of them the app closed from outside)` : ''}`)
  if (notResponding > 0) parts.push(`${count(notResponding)} not responding`)
  if (unknown) parts.push(`crashes not known on ${counted(unknown, 'device VUser')}`)
  return `${unopened.text && `${unopened.text} `}${parts.join(', ')}. ${stepText(rows[0])}`
}
