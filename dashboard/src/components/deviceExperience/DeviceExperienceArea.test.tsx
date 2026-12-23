// @vitest-environment jsdom


import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { DeviceEvidenceList, DeviceSessionSteps, MetricsHistoryPoint, RunArchiveReport, TestSummary } from '../../types'

const api = vi.hoisted(() => ({
  sessions: vi.fn(),
  steps: vi.fn(),
}))

vi.mock('./deviceExperienceApi', () => ({
  deviceExperienceApi: api,
  deviceArtifactNeedsFetch: () => false,
  deviceArtifactUrl: (testId: string, artifact: string) => `http://api.test/api/v1/tests/${testId}/archive/device/artifacts/${artifact}`,
  deviceArtifactCrossOrigin: () => undefined,
  fetchDeviceArtifactBlob: vi.fn(),
}))
vi.mock('../runReport/SectionTimeline', () => ({
  default: ({ overlays }: { overlays?: Array<{ label: string }> }) => <section data-testid="section-timeline">{(overlays ?? []).map(item => item.label).join('|')}</section>,
}))
vi.mock('recharts', async importOriginal => {
  const actual = await importOriginal<typeof import('recharts')>()
  return { ...actual, ResponsiveContainer: ({ children }: { children: unknown }) => <div data-testid="sparkline">{children as never}</div> }
})

import { deviceSeriesKey } from '../deviceHistorySeries'
import DeviceExperienceArea from './DeviceExperienceArea'

const T0 = Date.UTC(2026, 11, 21, 10, 0, 0)
const iso = (ms: number) => new Date(T0 + ms).toISOString()
const recording = 'd'.repeat(32)

const test = { id: 'run-1', started_at: iso(0), groups: [{ name: 'Mobile', protocol: 'appium' }, { name: 'Tablet', protocol: 'appium' }] } as unknown as TestSummary
const report = { device_sessions: [{ group: 'Mobile', vuser_id: 1, session_key: '1.TW9iaWxl', provider: 'local', device_label: 'Pixel 8 · Android 15 · a1b2c3', device_tag: 'a1b2c3' }] } as unknown as RunArchiveReport
const history = [5000, 10_000, 15_000].map(ms => ({ time: String(ms), timestampMs: T0 + ms })) as MetricsHistoryPoint[]

function evidence(canDownload: boolean): DeviceEvidenceList {
  return {
    version: 1,
    test_id: 'run-1',
    sessions: [{ recording, group: 'Mobile', vuser_id: 1, artifacts: [{ name: `${recording}-1.mp4`, kind: 'device_video', sequence: 1, bytes: 10, started_at: iso(0), ended_at: iso(60_000), index: [{ step: 2, offset_ms: 4200, failed: true }] }] }],
    incomplete: false,
    download_role: 'editor',
    can_download: canDownload,
  }
}

const steps: DeviceSessionSteps = {
  version: 1,
  test_id: 'run-1',
  session_key: '1.TW9iaWxl',
  group: 'Mobile',
  vuser_id: 1,
  clock: 'generator',
  total: 2,
  truncated: false,
  steps: [
    { event_id: 'e1', name: 'open', iteration: 1, started_at: iso(1000), duration_ms: 900, ui_ms: 820, command_ms: 140, hub_rtt_ms: 35, resolution_ms: 50, settle: 'ready', recording, step: 1, success: true, launch: { mode: 'cold', launch_ms: 812 } },
    { event_id: 'e2', name: 'tap', iteration: 1, started_at: iso(7000), duration_ms: 600, ui_ms: 450, recording, step: 2, success: false, error: 'element went stale', has_crash: true, crash: { kind: 'app_crash', app: 'com.example', exception: 'java.lang.IllegalStateException', frames: ['at com.example.Main.tap(Main.kt:12)'] } },
  ],
}

describe('DeviceExperienceArea', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    api.steps.mockResolvedValue(steps)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  async function renderArea(withReport: RunArchiveReport = report, withTest: TestSummary = test, withHistory: MetricsHistoryPoint[] = history) {
    await act(async () => {
      root.render(<DeviceExperienceArea testId="run-1" test={withTest} report={withReport} history={withHistory} viewState={{}} onViewStateChange={() => undefined} />)
    })
  }
  const button = (label: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === label || item.getAttribute('aria-label') === label)

  it('draws one lane per device with its steps, an empty lane for a group with no session, and device events on the timeline', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    await renderArea()
    expect(api.steps).toHaveBeenCalledWith('run-1', '1.TW9iaWxl', expect.any(AbortSignal))
    const lanes = container.querySelectorAll('[data-testid="device-lane"]')
    expect(lanes).toHaveLength(2)
    expect(lanes[0].textContent).toContain('Pixel 8 · Android 15 · a1b2c3')
    expect(lanes[0].querySelectorAll('[data-testid="device-step"]')).toHaveLength(2)
    expect(button('tap, 450 ms, crashed')).toBeTruthy()
    expect(lanes[1].textContent).toContain('No device session record in this group')
    expect(container.querySelector('[data-testid="section-timeline"]')?.textContent).toBe('Pixel 8 · Android 15 · a1b2c3: Cold launch 812 ms|Pixel 8 · Android 15 · a1b2c3: App crash · tap')
    expect(container.textContent).toContain('no device clock offset is recorded')
  })

  it('opens a step’s timings and crash excerpt, and plays the video from the step', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    await renderArea()
    await act(async () => button('tap, 450 ms, crashed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('UI time450 ms')
    expect(panel.textContent).toContain('java.lang.IllegalStateException')
    expect(panel.textContent).toContain('at com.example.Main.tap(Main.kt:12)')
    expect(panel.textContent).toContain('At 4.2 s in its video segment')
    const video = container.querySelector('video')!
    expect(video.getAttribute('src')).toBe(`http://api.test/api/v1/tests/run-1/archive/device/artifacts/${recording}-1.mp4`)
    Object.defineProperty(video, 'play', { value: vi.fn(() => Promise.resolve()) })
    await act(async () => button('Play from here')!.click())
    await act(async () => { video.dispatchEvent(new Event('loadedmetadata')) })
    expect(video.currentTime).toBe(4.2)
  })

  it('shows a viewer the lanes and timings and says the video needs editor access', async () => {
    api.sessions.mockResolvedValue(evidence(false))
    await renderArea()
    expect(container.querySelector('video')).toBeNull()
    expect(container.textContent).toContain('Screen video needs editor access to this project.')
    await act(async () => button('open, 820 ms, passed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('Command time140 ms')
    expect(panel.textContent).toContain('Hub round trip35 ms')
    expect(button('Play from here')!.disabled).toBe(true)
    expect(panel.textContent).toContain('Video needs editor access.')
  })

  it('shows a VUser with no session record by its first error, without reading its steps', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    await renderArea({
      ...report,
      device_sessions_unopened: [
        { group: 'Tablet', vuser_id: 2, session_key: '2.VGFibGV0', failure_reason: 'start the appium session: could not create the appium session (after 42 s)', steps: 1, failed_steps: 1 },
      ],
    } as RunArchiveReport)
    const lanes = Array.from(container.querySelectorAll('[data-testid="device-lane"]'))
    expect(lanes.map(lane => lane.querySelector('strong')?.textContent)).toEqual(['Pixel 8 · Android 15 · a1b2c3', 'Tablet · VUser 2'])
    expect(lanes[1].textContent).toContain('No device session record for this VUser. Its one step failed. First error: start the appium session: could not create the appium session (after 42 s)')
    // The lane with a reason needs no read; the generic group text is gone.
    expect(api.steps).not.toHaveBeenCalledWith('run-1', '2.VGFibGV0', expect.anything())
    expect(container.textContent).not.toContain('No device session record in this group')
  })

  it('draws a session’s steps when one passed, even if the steps route names a first error', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    api.steps.mockResolvedValue({
      ...steps,
      failure_reason: 'element not found',
      steps: [
        { event_id: 'w', name: 'wait', iteration: 1, started_at: iso(1000), duration_ms: 500, success: true },
        { event_id: 't', name: 'tap', iteration: 1, started_at: iso(2000), duration_ms: 300, success: false, error: 'element not found' },
      ],
    })
    await renderArea()
    const lane = container.querySelector('[data-testid="device-lane"]')!
    expect(lane.querySelectorAll('[data-testid="device-step"]')).toHaveLength(2)
    expect(lane.textContent).not.toContain('element not found')
  })

  it('reads a busy lane again once after the server’s wait, then offers Retry', async () => {
    vi.useFakeTimers()
    try {
      api.sessions.mockResolvedValue(evidence(true))
      const busy = () => Object.assign(new Error('too many archive drill-downs in flight; wait for one to finish'), { status: 429, retryAfterSeconds: 60 })
      api.steps.mockRejectedValueOnce(busy()).mockRejectedValueOnce(busy()).mockRejectedValueOnce(busy())
      await renderArea()
      const lane = () => container.querySelector('[data-testid="device-lane"]')!
      expect(api.steps).toHaveBeenCalledTimes(1)
      // Not in error while it waits; the wait is capped at 5 s, not 60.
      expect(lane().textContent).toContain('Loading steps…')
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      expect(api.steps).toHaveBeenCalledTimes(2)
      // The second busy answer leaves the lane in error with Retry.
      expect(lane().textContent).toContain('too many archive drill-downs in flight')
      expect(button('Retry')).toBeTruthy()
      await act(async () => { button('Retry')!.click() })
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      expect(api.steps).toHaveBeenCalledTimes(4)
      expect(lane().querySelectorAll('[data-testid="device-step"]')).toHaveLength(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('draws a lane sparkline from a single sample in the window', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const oneSample = history.map((point, index) => (index === 1 ? { ...point, [deviceSeriesKey('cpu_pct', 'Pixel 8 · Android 15 · a1b2c3')]: 31 } : point)) as MetricsHistoryPoint[]
    await renderArea(report, test, oneSample)
    const lane = container.querySelector('[data-testid="device-lane"]')!
    expect(lane.querySelector('[data-testid="sparkline"]')).not.toBeNull()
    expect(lane.textContent).not.toContain('No CPU and memory samples')
  })

  it('reads at most two lanes’ steps at once', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const pending: Array<(value: DeviceSessionSteps) => void> = []
    api.steps.mockImplementation(() => new Promise(resolve => { pending.push(resolve) }))
    const many = { device_sessions: [1, 2, 3, 4].map(vuser => ({ group: 'Mobile', vuser_id: vuser, provider: 'local', device_label: `Phone ${vuser}` })) } as unknown as RunArchiveReport
    await renderArea(many)
    expect(api.steps).toHaveBeenCalledTimes(2)
    await act(async () => { pending[0]({ ...steps, steps: [] }) })
    expect(api.steps).toHaveBeenCalledTimes(3)
    await act(async () => { pending[1]({ ...steps, steps: [] }); pending[2]({ ...steps, steps: [] }) })
    expect(api.steps).toHaveBeenCalledTimes(4)
  })

  it('lets a lane whose steps failed to load try again', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    api.steps.mockRejectedValueOnce(new Error('too many archive drill-downs in flight'))
    await renderArea()
    const lane = () => container.querySelector('[data-testid="device-lane"]')!
    expect(lane().textContent).toContain('too many archive drill-downs in flight')
    await act(async () => button('Retry')!.click())
    expect(api.steps).toHaveBeenCalledTimes(2)
    expect(lane().querySelectorAll('[data-testid="device-step"]')).toHaveLength(2)
  })

  it('says when a session was cut, rows could not be read, and what the report leaves out', async () => {
    api.sessions.mockResolvedValue({ ...evidence(true), incomplete: true, omitted: { size: 2 } })
    api.steps.mockResolvedValue({ ...steps, total: 25_000, truncated: true, unreadable_rows: 3 })
    // device_sessions_omitted counts the stale record too.
    await renderArea({ ...report, device_sessions_omitted: 5, device_sessions_stale: 1, device_sessions_unopened_omitted: 1 } as RunArchiveReport)
    const lane = container.querySelector('[data-testid="device-lane"]')!
    expect(lane.textContent).toContain('First 2 of 25,000 steps')
    expect(lane.textContent).toContain('3 rows of this device could not be read and are left out')
    expect(container.textContent).toContain('4 more device sessions are not listed in this report, so they have no lane.')
    expect(container.textContent).toContain('1 device session record sent when a VUser ended was not kept, so a lane may show an older device record.')
    expect(container.textContent).toContain('1 more VUser with no device session record is not listed.')
    expect(container.textContent).toContain('Some device video or screenshots were not kept in the archive (2 left out).')
  })

  it('places a step with no index entry in its segment by time, and says it is approximate', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    api.steps.mockResolvedValue({ ...steps, steps: [{ event_id: 'e3', name: 'scroll', iteration: 1, started_at: iso(9000), duration_ms: 300, success: true }] })
    await renderArea()
    await act(async () => button('scroll, 300 ms, passed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('Placed by the step’s start time (within about 1,000 ms)')
    const video = container.querySelector('video')!
    Object.defineProperty(video, 'play', { value: vi.fn(() => Promise.resolve()) })
    await act(async () => button('Play from here')!.click())
    await act(async () => { video.dispatchEvent(new Event('loadedmetadata')) })
    expect(video.currentTime).toBe(9)
  })

  it('says an approximate index with no error bound is approximate, not "within about 0 ms"', async () => {
    const list = evidence(true)
    list.sessions[0].artifacts![0].index_approximate = true
    api.sessions.mockResolvedValue(list)
    await renderArea()
    await act(async () => button('tap, 450 ms, crashed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('At 4.2 s in its video segment (approximate)')
    expect(panel.textContent).not.toContain('within about 0 ms')
  })

  it('says the video list could not be loaded rather than that video needs editor access', async () => {
    api.sessions.mockRejectedValue(new Error('archive busy, try again'))
    await renderArea()
    await act(async () => button('tap, 450 ms, crashed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('The device video list could not be loaded.')
    expect(container.textContent).not.toContain('needs editor access')
  })

  it('says the video list is loading rather than that no video was kept', async () => {
    api.sessions.mockImplementation(() => new Promise(() => undefined))
    await renderArea()
    await act(async () => button('tap, 450 ms, crashed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('Loading the video list…')
    expect(container.querySelector('.device-player-card')?.textContent).toContain('Loading the video list…')
    expect(container.textContent).not.toContain('No screen video covers this step.')
    expect(container.textContent).not.toContain('No screen video was kept')
    expect(container.textContent).not.toContain('needs editor access')
  })
})
