import type { APIRequestContext, Page } from '@playwright/test'

import { expect, test } from './support/liveRun'

// MP4.2: the run report's Device area. A real device observer needs a phone
// or emulator and Appium, which the e2e stack does not have, so a real HTTP
// run is finished and its archived report is given one device session on the
// way to the browser; the device session list and the session's steps are
// served from fixtures shaped like the controller's
// GET .../archive/device/sessions and .../sessions/{session}/steps.

const READY_TIMEOUT_MS = 90_000
const TERMINAL = new Set(['COMPLETE', 'FAILED', 'ABORTED'])
const RECORDING = 'e'.repeat(32)
const SESSION_KEY = '1.TW9iaWxl'
const DEVICE_LABEL = 'Pixel 8 · Android 15 · a1b2c3'
const LAST_STEP_END_MS = 4_800

async function runRecord(request: APIRequestContext, testId: string): Promise<Record<string, unknown>> {
  const response = await request.get(`/api/v1/tests/${testId}`)
  if (!response.ok()) return {}
  const body = (await response.json()) as Record<string, unknown>
  return (body.test ?? body) as Record<string, unknown>
}

async function waitForReport(request: APIRequestContext, testId: string): Promise<void> {
  const deadline = Date.now() + 120_000
  while (Date.now() < deadline) {
    if (TERMINAL.has(String((await runRecord(request, testId)).status ?? '')) && (await request.get(`/api/v1/tests/${testId}/archive/report`)).ok()) return
    await new Promise(resolve => setTimeout(resolve, 1_000))
  }
  throw new Error('the run report never became available')
}

async function serveDeviceSession(page: Page, testId: string, startedAt: number): Promise<void> {
  const at = (ms: number) => new Date(startedAt + ms).toISOString()
  await page.route(`**/api/v1/tests/${testId}/archive/report*`, async route => {
    const response = await route.fetch()
    if (!(response.headers()['content-type'] || '').includes('application/json')) {
      await route.fulfill({ response })
      return
    }
    const report = (await response.json()) as Record<string, unknown>
    report.device_sessions = [{ group: 'Mobile', vuser_id: 1, session_key: SESSION_KEY, provider: 'local', device_label: DEVICE_LABEL, platform: 'android', device_tag: 'a1b2c3' }]
    await route.fulfill({ response, json: report })
  })
  await page.route(`**/api/v1/tests/${testId}/archive/device/sessions`, route => route.fulfill({
    json: {
      version: 1,
      test_id: testId,
      sessions: [{
        recording: RECORDING,
        group: 'Mobile',
        vuser_id: 1,
        artifacts: [{ name: `${RECORDING}-0001.mp4`, kind: 'device_video', sequence: 1, bytes: 1024, started_at: at(0), ended_at: at(30_000), index: [{ step: 1, offset_ms: 1000 }, { step: 2, offset_ms: 4200, failed: true }] }],
      }],
      incomplete: false,
      download_role: 'editor',
      can_download: true,
    },
  }))
  await page.route(`**/api/v1/tests/${testId}/archive/device/sessions/${SESSION_KEY}/steps`, route => route.fulfill({
    json: {
      version: 1,
      test_id: testId,
      session_key: SESSION_KEY,
      group: 'Mobile',
      vuser_id: 1,
      clock: 'generator',
      total: 2,
      truncated: false,
      steps: [
        { event_id: 'e1', name: 'open', iteration: 1, started_at: at(1_000), duration_ms: 900, ui_ms: 820, command_ms: 140, hub_rtt_ms: 35, settle: 'ready', recording: RECORDING, step: 1, success: true, launch: { mode: 'cold', launch_ms: 812 } },
        { event_id: 'e2', name: 'tap', iteration: 1, started_at: at(4_200), duration_ms: 600, ui_ms: 450, recording: RECORDING, step: 2, success: false, error: 'element went stale', has_crash: true, crash: { kind: 'app_crash', app: 'com.example', exception: 'java.lang.IllegalStateException', frames: ['at com.example.Main.tap(Main.kt:12)'] } },
      ],
    },
  }))
  // The video bytes are not under test: the element's source and seek are.
  await page.route(`**/api/v1/tests/${testId}/archive/device/artifacts/**`, route => route.fulfill({ status: 200, contentType: 'video/mp4', body: '' }))
}

test('a run with a device session shows its lane under the load, a step’s detail, and plays its video from the step', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(300_000)
  await page.addInitScript(() => window.localStorage.setItem('apexload.featureFlags.runReport', 'true'))
  // The fixture video has no frames, so the element's own position says
  // little: record each seek the player asks for, and each play.
  await page.addInitScript(() => {
    const seen = { seeks: [] as number[], plays: 0 }
    Object.assign(window, { __deviceVideo: seen })
    const position = Object.getOwnPropertyDescriptor(HTMLMediaElement.prototype, 'currentTime')!
    Object.defineProperty(HTMLMediaElement.prototype, 'currentTime', {
      configurable: true,
      get() { return position.get!.call(this) },
      set(value: number) { seen.seeks.push(value); position.set!.call(this, value) },
    })
    HTMLMediaElement.prototype.play = function play() { seen.plays += 1; return Promise.resolve() }
  })
  const run = await seedLiveRun({ label: 'workflow-device-experience', readyTimeoutMs: READY_TIMEOUT_MS })
  const startedAt = Date.parse(String((await runRecord(request, run.testId)).started_at ?? ''))
  expect(Number.isFinite(startedAt), 'the run records its start').toBe(true)
  // The lane draws what is on the run's time axis, so the run must outlast the
  // fixture's last step.
  await expect.poll(() => Date.now() - startedAt, { timeout: 30_000 }).toBeGreaterThan(LAST_STEP_END_MS + 3_000)
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  await waitForReport(request, run.testId)
  await serveDeviceSession(page, run.testId, startedAt)

  await page.goto(`/#/report/${run.testId}?section=device`)
  await expect(page.getByRole('tab', { name: 'Device', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 30_000 })
  const area = page.getByRole('region', { name: 'Device experience', exact: true })
  await expect(area).toBeVisible()
  await expect(area).toContainText("A crash excerpt's time is the device's own")

  // One lane for the device, its two steps coloured by outcome.
  const lane = area.getByTestId('device-lane')
  await expect(lane).toHaveCount(1)
  await expect(lane).toContainText(DEVICE_LABEL)
  await expect(lane.getByTestId('device-step')).toHaveCount(2)
  await expect(lane.getByRole('button', { name: 'tap, 450 ms, crashed' })).toHaveClass(/device-step-crashed/)

  // The step panel: timings, crash excerpt and "Play from here".
  await lane.getByRole('button', { name: 'tap, 450 ms, crashed' }).click()
  const panel = area.getByTestId('device-step-panel')
  await expect(panel).toContainText('UI time')
  await expect(panel).toContainText('450 ms')
  await expect(panel).toContainText('java.lang.IllegalStateException')
  await expect(panel).toContainText('At 4.2 s in its video segment')

  const video = area.locator('video')
  await expect(video).toHaveAttribute('src', new RegExp(`/archive/device/artifacts/${RECORDING}-0001\\.mp4$`))
  const seen = () => page.evaluate(() => (window as unknown as { __deviceVideo: { seeks: number[]; plays: number } }).__deviceVideo)
  expect((await seen()).seeks).toEqual([])
  await panel.getByRole('button', { name: 'Play from here' }).click()
  // The empty fixture never loads metadata; the player seeks, then plays,
  // once it does, and not before.
  expect((await seen()).seeks).toEqual([])
  await video.evaluate(element => element.dispatchEvent(new Event('loadedmetadata')))
  await expect.poll(async () => (await seen()).seeks).toEqual([4.2])
  await expect.poll(async () => (await seen()).plays).toBe(1)
})
