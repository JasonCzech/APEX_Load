import { describe, expect, it } from 'vitest'

import type { DeviceExperienceDevice, DeviceExperienceTiming, RunArchiveDeviceExperience } from '../../types'
import { deviceAnswer, worstFirst } from './deviceAnswerModel'

const timing = (step: string, more: Partial<DeviceExperienceTiming>): DeviceExperienceTiming => ({ device: 'iPad', session_key: 's', step, count: 150, failed: 0, ...more })
const device = (more: Partial<DeviceExperienceDevice>): DeviceExperienceDevice => ({ name: 'iPad', session_key: 's', group: 'Mobile', vuser_id: 1, started: true, steps: 300, failed_steps: 140, crashes: 0, not_responding: 0, evidence: { videos: 0, screenshots: 0, logs: 0 }, ...more })
const experience = (devices: DeviceExperienceDevice[], more: object = {}) => ({ devices, ...more }) as unknown as RunArchiveDeviceExperience
const answer = (of: RunArchiveDeviceExperience, timings: DeviceExperienceTiming[] = []) => deviceAnswer(of, worstFirst(timings))
const unopened = (failure_reason?: string, more: Partial<DeviceExperienceDevice> = {}) => device({ name: 'Mobile, VUser 1', started: false, failure_reason, steps: 1, failed_steps: 1, crashes: undefined, not_responding: undefined, ...more })

describe('the worst step', () => {
  const login = timing('Login', { ui_p50_ms: 700, ui_p95_ms: 900, target_ms: 2000, within_target_pct: 100 })
  const slow = timing('Pay', { ui_p50_ms: 2500, ui_p95_ms: 9000, target_ms: 1000, within_target_pct: 2 })

  it('is one that mostly timed out, not a slower one whose runs passed', () => {
    const order = timing('Open order', { failed: 140, timed_out: 140, ui_p50_ms: 500, ui_p95_ms: 600, target_ms: 2000, within_target_pct: 6.7 })
    expect(worstFirst([login, slow, order]).map(row => row.step)).toEqual(['Open order', 'Pay', 'Login'])
    expect(answer(experience([device({})]), [login, order])).toBe('300 step runs, 140 failed, 0 crashes. Worst step: “Open order” on iPad, 140 of 150 runs timed out. Its good runs: P50 500 ms, P95 600 ms.')
  })

  it('orders failing steps by their share of failed runs, and leaves a rare failure to the times', () => {
    const never = timing('Search', { count: 10, failed: 10 })
    const most = timing('Cart', { failed: 100, timed_out: 60, ui_p50_ms: 1, ui_p95_ms: 2 })
    const some = timing('Home', { failed: 45, ui_p50_ms: 1, ui_p95_ms: 5000 })
    const rare = timing('Help', { failed: 7, ui_p50_ms: 1, ui_p95_ms: 20 })
    const untimed = timing('Type', {})
    expect(worstFirst([untimed, rare, some, login, most, never, slow]).map(row => row.step)).toEqual(['Search', 'Cart', 'Home', 'Pay', 'Login', 'Help', 'Type'])
    expect(answer(experience([device({})]), [login, most])).toContain('Worst step: “Cart” on iPad, 100 of 150 runs failed (60 timed out).')
    expect(answer(experience([device({})]), [login, rare])).toContain('Slowest step: “Login”')
  })
})

describe('one lost run', () => {
  it('leaves the line to a step far over its target, unless the step never succeeded', () => {
    const once = timing('Home', { count: 15, failed: 1, ui_p50_ms: 1, ui_p95_ms: 2 })
    const over = timing('Pay', { count: 15, ui_p50_ms: 8000, ui_p95_ms: 9000, target_ms: 1000, within_target_pct: 0 })
    expect(answer(experience([device({})]), [once, over])).toContain('Furthest over its target: “Pay”')
    expect(answer(experience([device({})]), [{ ...once, failed: 2 }, over])).toContain('Worst step: “Home” on iPad, 2 of 15 runs failed.')
    expect(answer(experience([device({})]), [over, timing('Open', { count: 1, failed: 1 })])).toContain('“Open” on iPad never succeeded.')
  })
})

describe('a device session that never opened', () => {
  it('is said first with a plain reason, and nothing of the driver’s own words', () => {
    const reason = "start the appium session: WebDriverAgent (the helper app) did not start. Unlock the iPad, check it trusts the Mac and Developer Mode is on. Else see the Appium log for the xcodebuild or signing error. Appium: appium POST /session: 'cmd' failed on Jane's iPad (F9FXK0AAAAAA) (after 61 s)"
    expect(answer(experience([unopened(reason)]))).toBe('The iPad’s session never opened: WebDriverAgent (the helper app) did not start. Nothing was measured on it.')
  })

  it('says when the helper app was not ready in time', () => {
    expect(answer(experience([unopened('start the appium session: WebDriverAgent (the helper app) was not ready in time. Appium: timed out')]))).toContain('The iPad’s session never opened: WebDriverAgent (the helper app) was not ready in time.')
  })

  // Errors as pkg/protocol/appium and pkg/deviceprovider word them.
  it.each([
    ['start the appium session: no session after 6m0s. Check the device. Appium: appium POST /session: context deadline exceeded', 'the session did not open in time'],
    ['the appium server mac.example:4723 cannot be reached: connection refused', 'the Appium server could not be reached'],
    ['start the appium session: appium POST /session: Post "http://10.0.0.1:4723/session": dial tcp 10.0.0.1:4723: connect: connection refused', 'the Appium server could not be reached'],
    ['start the appium session: appium POST /session: HTTP 502 with a response that is not JSON', 'the Appium server gave no usable answer'],
    ['start the appium session: appium POST /session: Post "http://10.0.0.1:4723/session": EOF', 'the Appium server gave no usable answer'],
    ['start the appium session: appium POST /session: Post "http://10.0.0.1:4723/session": context canceled', 'the run ended before the session opened'],
    ['start the appium session: appium POST /session: Post "http://10.0.0.1:4723/session": host "10.0.0.1" is not allowed by the CI runtime policy', 'the run’s runtime policy does not allow the Appium server’s host'],
    ['start the appium session: appium POST /session: HTTP 401 with a response that is not JSON', 'the Appium server refused the credentials'],
    ['the capabilities name no udid, and Appium would open a simulator: enter it in setup (appium:udid)', 'the script does not say which device to open'],
    ['capability udid "auto" can open a simulator: enter it in setup (appium:udid)', 'the script does not say which device to open'],
    ['capability udid holds a reference the run could not resolve', 'a secret or parameter in its settings could not be read'],
    ['capability udid holds a reference that is not resolved here: only {{secret.NAME}} is', 'a secret or parameter in its settings could not be read'],
    ['capability udid is masked: enter the udid again', 'the script holds a masked device setting that must be entered again'],
    ['the script has a device list, but the VUser was given no device of it', 'the script’s device list has no device for this virtual user'],
    ['the session was still opening when the run ended', 'the session was still opening when the run ended'],
    ['start the appium session: appium session not created: no device available', 'no device was free'],
    ["start the appium session: appium session not created: Unknown device or simulator UDID: 'F9FXK0AAAAAA'", 'the Appium server did not find the device'],
    ['start the appium session with app shop.apk: appium session not created: com.example.shop is not installed on Jane’s phone', 'the app could not be installed or opened'],
    ['start the appium session: appium session not created: Jane’s phone is busy (newCommandTimeout 300)', 'the Appium server refused the session'],
    ['start the appium session: appium session not created: connect ECONNREFUSED: connection refused by Jane’s phone', 'the Appium server refused the session'],
    ['start the appium session: appium unknown error (HTTP 500)', 'the Appium server refused the session'],
    ['Jane’s phone F9FXK0AAAAAA', 'see the error in the lane below'],
    [undefined, 'see the error in the lane below'],
  ])('words %s', (reason, text) => {
    expect(answer(experience([unopened(reason)]))).toBe(`The device’s session never opened: ${text}. Nothing was measured on it.`)
  })

  it('takes the server’s own plain reason over the error text', () => {
    const plain = { failure_reason_plain: 'the Appium server did not find the device' }
    expect(answer(experience([unopened('start the appium session: appium session not created: timed out on Jane’s iPad', plain)]))).toBe('The device’s session never opened: the Appium server did not find the device. Nothing was measured on it.')
    expect(answer(experience([unopened('x', { failure_reason_plain: 'WebDriverAgent (the helper app) did not start: unlock the iPad.' })]))).toBe('The iPad’s session never opened: WebDriverAgent (the helper app) did not start: unlock the iPad. Nothing was measured on it.')
  })

  it('says how many of several never opened, and still answers for the others', () => {
    const busy = unopened('no device available')
    expect(answer(experience([busy, busy]))).toBe('No device session opened (2 tried): no device was free. Nothing was measured on a device.')
    expect(answer(experience([device({ steps: 10, failed_steps: 0 }), busy]))).toBe('1 of the 2 device sessions listed never opened: no device was free. 10 step runs, 0 failed, 0 crashes, crashes not known on 1 device VUser. No step has a UI time.')
    // Devices the report leaves out may have opened.
    expect(answer(experience([busy, busy], { devices_omitted: 3 }))).toMatch(/^2 of the 2 device sessions listed never opened: no device was free\. 0 step runs/)
  })
})
