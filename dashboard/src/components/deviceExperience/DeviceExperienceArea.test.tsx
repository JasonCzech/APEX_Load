// @vitest-environment jsdom


import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { DeviceEvidenceList, DeviceSessionLog, DeviceSessionSteps, MetricsHistoryPoint, RunArchiveReport, TestSummary } from '../../types'

const api = vi.hoisted(() => ({
  sessions: vi.fn(),
  steps: vi.fn(),
  log: vi.fn(),
}))
const surface = vi.hoisted(() => ({ needsFetch: false, crossOrigin: false }))

vi.mock('./deviceExperienceApi', () => ({
  deviceExperienceApi: api,
  deviceArtifactNeedsFetch: () => surface.needsFetch,
  deviceArtifactPath: (testId: string, artifact: string) => `/api/v1/tests/${testId}/archive/device/artifacts/${artifact}`,
  deviceArtifactUrl: (testId: string, artifact: string) => `http://api.test/api/v1/tests/${testId}/archive/device/artifacts/${artifact}`,
  deviceArtifactCrossOrigin: () => (surface.crossOrigin ? 'use-credentials' : undefined),
  fetchDeviceArtifactBlob: vi.fn(),
}))
// The desktop app's resource link (it saves through the native bridge): a
// stub that shows what it was given and fails as a 403 would.
vi.mock('../DesktopApiResourceLink', () => ({
  default: ({ href, filename, onError, children }: { href: string; filename: string; onError?: (message: string) => void; children: unknown }) => (
    <button type="button" data-testid="desktop-resource-link" data-href={href} data-filename={filename} onClick={() => onError?.('desktop API download returned 403 Forbidden: {"error":"editor access required"}')}>{children as never}</button>
  ),
}))
vi.mock('../runReport/SectionTimeline', () => ({
  default: ({ overlays }: { overlays?: Array<{ label: string }> }) => <section data-testid="section-timeline">{(overlays ?? []).map(item => item.label).join('|')}</section>,
}))
vi.mock('recharts', async importOriginal => {
  const actual = await importOriginal<typeof import('recharts')>()
  return { ...actual, ResponsiveContainer: ({ children }: { children: unknown }) => <div data-testid="sparkline">{children as never}</div> }
})

import { formatDateTime } from '../../utils/dateTime'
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
    surface.needsFetch = false
    surface.crossOrigin = false
  })

  async function renderArea(withReport: RunArchiveReport = report, withTest: TestSummary = test, withHistory: MetricsHistoryPoint[] = history, view: { from?: number; to?: number } = {}, onViewStateChange: (change: { from?: number; to?: number }) => void = () => undefined) {
    await act(async () => {
      root.render(<DeviceExperienceArea testId="run-1" test={withTest} report={withReport} history={withHistory} viewState={view} onViewStateChange={onViewStateChange} />)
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
    expect(container.textContent).toContain('A crash excerpt\'s time is the device\'s own')
  })

  it('says in the lane what an iOS session ran on and that an iPad was hot, and nothing for a session that did not record it', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const session = { ...report.device_sessions![0], platform: 'iOS', platform_version: '26.1', model: 'iPad', app_version: '4.2.0', app_build: '120' }
    const lane = async (more: object) => {
      await renderArea({ device_sessions: [{ ...session, ...more }] } as unknown as RunArchiveReport)
      return container.querySelector('[data-testid="device-lane"] .run-report-lane-label')?.textContent ?? ''
    }
    expect(await lane({ device_kind: 'simulator', window_size: '820x1180', orientation: 'portrait' })).toContain('iPad (simulator, not iPad performance) · iPadOS 26.1 · app 4.2.0 (120) · 820x1180 portrait')
    expect(await lane({ device_kind: 'not_confirmed', model: '' })).toContain('device not confirmed · iOS 26.1')
    const hot = await lane({ device_kind: 'real', model: 'iPad15,3', thermal_start: 'serious', thermal_end: 'serious' })
    expect(hot).toContain('iPad15,3 · iPadOS 26.1')
    expect(hot).toContain('the iPad was hot; it may have slowed itself down')
    const old = await lane({})
    expect(old).not.toMatch(/simulator|not confirmed|iPadOS|hot/)
  })

  it('says in the lane why an iPad has no video, and that an earlier session left a recording on it', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const cleanUp = 'video lost, clean-up needed on the iPad: WebDriverAgent stopped while the iPad was recording'
    // The report's session is the VUser's latest; the clean-up is an earlier one's.
    const session = { ...report.device_sessions![0], platform: 'iOS', video_recordings: 1 }
    const device = { group: 'Mobile', vuser_id: 1, evidence: { videos: 0, screenshots: 0, logs: 0 } }
    const notes = async (...devices: object[]) => {
      await renderArea({ device_sessions: [session], device_experience: { devices } } as unknown as RunArchiveReport)
      return Array.from(container.querySelectorAll('[data-testid="device-lane"]')).map(lane => Array.from(lane.querySelectorAll('.run-report-lane-label [role="note"]')).map(note => note.textContent))
    }
    const missing = 'no video: video of a held iPad needs the root tunnel'
    expect(await notes({ ...device, evidence: { ...device.evidence, video_notes: [missing] } })).toEqual([[missing, '1 screen recording was taken on it'], []])
    expect(await notes(
      { ...device, vuser_id: 2, evidence: { ...device.evidence, video_notes: [missing] } },
      { ...device, evidence: { ...device.evidence, video_notes: [cleanUp, '3 screen recordings were taken on it'] } },
    )).toEqual([[cleanUp, '3 screen recordings were taken on it'], []])
    expect(await notes(device)).toEqual([['1 screen recording was taken on it'], []])
  })

  it('answers per step above the lanes: the timings and outcomes tables, with the reasons for missing figures', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const device = { name: 'iPad', session_key: '1.TW9iaWxl', group: 'Mobile', vuser_id: 1, started: true, steps: 160, failed_steps: 45, crashes: 0, not_responding_unavailable: 'not measured on iOS', evidence: { videos: 0, screenshots: 0, logs: 0, omitted: [{ kind: 'device_screenshot', reason: 'secret_withheld', count: 3 }] } }
    const timings = [
      { device: 'iPad', session_key: '1.TW9iaWxl', step: 'Open order', count: 150, failed: 45, timed_out: 40, command_p50_ms: 310, command_p90_ms: 420, ui_p50_ms: 500, ui_p90_ms: 800, ui_p95_ms: 1234, within_target_pct: 92.04, target_ms: 2000 },
      { device: 'iPad', session_key: '1.TW9iaWxl', step: 'Type user', count: 10, failed: 0, no_ui_time: 10, ui_unavailable: 'no run settled on a screen (a command-only step)', target_unavailable: 'no response-time target applies' },
    ]
    await renderArea({ ...report, device_experience: { devices: [device], timings, device_notes: ['iPad was a simulator.'] } } as unknown as RunArchiveReport)
    const [steps, outcomes] = Array.from(container.querySelectorAll('.device-tables table'))
    expect(steps.querySelector('caption')?.textContent).toContain('Step timings')
    expect(Array.from(steps.querySelectorAll('thead th')).map(cell => `${cell.getAttribute('scope')}:${cell.textContent}`)).toEqual(['Device', 'Step', 'Within target', 'Target (ms)', 'UI P50 (ms)', 'UI P90 (ms)', 'UI P95 (ms)', 'Times run', 'Failed', 'Timed out', 'Not timed', 'Command P50 (ms)', 'Command P90 (ms)', 'Launch'].map(name => `col:${name}`))
    const rows = Array.from(steps.querySelectorAll('tbody tr')).map(tr => Array.from(tr.children).map(cell => cell.textContent))
    expect(rows).toEqual([
      ['iPad', 'Open order', '92.0%', '2,000', '500', '800', '1,234', '150', '45', '40', '0', '310', '420', '—'],
      ['iPad', 'Type user', 'not available: no response-time target applies', 'not available: no run settled on a screen (a command-only step)', '10', '0', '0', '10', 'not available: command times are summarised only over runs with a UI time: no run settled on a screen (a command-only step)', '—'],
    ])
    expect(outcomes.querySelector('tbody tr')?.textContent).toBe('iPad160450not available: not measured on iOS0 videos, 0 screenshots, 0 device logs; left out: 3 screenshots (a secret reached the device)')
    expect(container.querySelector('.device-tables')?.textContent).toContain('iPad was a simulator.')
    const before = (selector: string) => Boolean(steps.compareDocumentPosition(container.querySelector(selector)!) & Node.DOCUMENT_POSITION_FOLLOWING)
    expect(before('[data-testid="section-timeline"]')).toBe(true)
    expect(before('.device-lanes')).toBe(true)
  })

  it('answers in one line, puts the worst step first and marks one over its target', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const device = { name: 'iPad', session_key: '1.TW9iaWxl', group: 'Mobile', vuser_id: 1, started: true, steps: 1200, failed_steps: 3, crashes: 1, not_responding: 0, evidence: { videos: 0, screenshots: 0, logs: 0 } }
    const step = (name: string, more: object) => ({ device: 'iPad', session_key: '1.TW9iaWxl', step: name, count: 100, failed: 0, ui_p50_ms: 600, ui_p95_ms: 900, target_ms: 2000, within_target_pct: 100, ...more })
    const timings = [step('Home', {}), step('Cart', { ui_p95_ms: 1800 }), step('Pay', { ui_p95_ms: 1500, target_ms: 1000, within_target_pct: 81 })]
    await renderArea({ ...report, device_experience: { devices: [device], timings, unattributed_crashes: [{ device_label: 'iPad', crashes: 2 }] } } as unknown as RunArchiveReport)
    expect(container.querySelector('[data-testid="device-answer"]')?.textContent).toBe('1,200 step runs, 3 failed, 3 crashes. Furthest over its target: “Pay” on iPad, P50 600 ms, P95 1,500 ms, 81.0% within the 1,000 ms target.')
    const names = Array.from(container.querySelectorAll('.device-tables table:first-of-type tbody th')).map(cell => cell.textContent)
    expect(names.slice(0, 3)).toEqual(['Pay', 'Cart', 'Home'])
    expect(Array.from(container.querySelectorAll('.device-over-target')).map(mark => mark.closest('tr')?.querySelector('th')?.textContent)).toEqual(['Pay'])
    await renderArea({ ...report, device_experience: { devices: [device], timings: [...timings, step('Search', { failed: 100, ui_p50_ms: undefined, ui_p95_ms: undefined })] } } as unknown as RunArchiveReport)
    expect(container.querySelector('[data-testid="device-answer"]')?.textContent).toContain('“Search” on iPad never succeeded.')
  })

  it('shows the same notes above the tables as the exports: crashes no step named, app warnings and availability', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const device = { name: 'iPad', session_key: '1.TW9iaWxl', group: 'Mobile', vuser_id: 1, started: true, steps: 2, failed_steps: 0, crashes: 1, crashes_from_metrics: 1, evidence: { videos: 0, screenshots: 0, logs: 0 } }
    await renderArea({ ...report, device_experience: { devices: [device], charts_omitted: 1, app_warnings: ['Two builds ran.'], availability_notes: ['Not checked.'], unattributed_crashes: [{ device_label: 'Pixel 6', crashes: 1 }] } } as unknown as RunArchiveReport)
    const notes = Array.from(container.querySelectorAll('.device-tables [role="note"]')).map(note => note.textContent)
    expect(notes).toEqual([
      'Two builds ran.',
      'Not checked.',
      'The device metrics count 1 crash on Pixel 6 that no step named (found after a last step or between sessions); several devices used it, so no row includes them.',
      'iPad: 1 crash no step named (found after its last step or between sessions) is counted from the device metrics.',
    ])
  })

  it('says on the lane that a real iPad kept a secret by opt-in, how many recordings it took and its normal temperature', async () => {
    const list = evidence(true)
    list.sessions[0].record = { pixels_opt_in: true, pixels_kept_despite: 'the typed text holds a secret' }
    api.sessions.mockResolvedValue(list)
    const session = { ...report.device_sessions![0], platform: 'iOS', model: 'iPad15,3', device_kind: 'real', thermal_start: 'nominal', thermal_end: 'fair', video_recordings: 3 }
    await renderArea({ device_sessions: [session] } as unknown as RunArchiveReport)
    const label = container.querySelector('[data-testid="device-lane"] .run-report-lane-label')!.textContent
    expect(label).toContain('They may show the secret.')
    expect(label).toContain('3 screen recordings were taken on it')
    expect(label).toContain('thermal state: nominal at the start, fair at the end')
  })

  it('says device metrics were off rather than that a window had no samples', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    await renderArea({ device_sessions: [{ ...report.device_sessions![0], platform: 'iOS', device_kind: 'real' }] } as unknown as RunArchiveReport)
    expect(container.querySelector('[data-testid="device-lane"]')?.textContent).toContain('No battery samples: device metrics were off for this session.')
  })

  it('calls an app closed from outside closed, not crashed', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    api.steps.mockResolvedValue({ ...steps, steps: [{ event_id: 'e5', name: 'open', started_at: iso(1000), duration_ms: 400, success: false, has_crash: true, crash: { kind: 'app_crash', closed_from_outside: true } }] })
    await renderArea()
    expect(button('open, 400 ms, app closed')).toBeTruthy()
  })

  it('opens an iPad’s lane on battery, gives the real reason for CPU, and says why no screenshots or video were kept', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const none = 'APEX has no source for it on iOS'
    const session = { ...report.device_sessions![0], platform: 'iOS', metric_sources: { cpu_pct: { unavailable: none }, mem_pss_mb: { unavailable: none }, battery_pct: { unavailable: 'the device reports no battery level' }, battery_temp_c: { unavailable: none } } }
    const note = 'No screenshots or video would be kept: a session capability holds a value from the secret store, and the device\'s screen could show it.'
    const device = { name: 'iPad', session_key: '1.TW9iaWxl', group: 'Mobile', vuser_id: 1, started: true, steps: 2, failed_steps: 0, pixels_note: note, evidence: { videos: 0, screenshots: 0, logs: 0 } }
    await renderArea({ device_sessions: [session], device_experience: { devices: [device] } } as unknown as RunArchiveReport)
    const select = container.querySelector<HTMLSelectElement>('.device-lanes-toolbar select')!
    const lane = () => container.querySelector('[data-testid="device-lane"]')!
    expect(select.value).toBe('battery')
    expect(lane().textContent).toContain(`No battery samples. Battery: the device reports no battery level. Battery temperature: ${none}.`)
    expect(lane().querySelector('.run-report-lane-label')?.textContent).toContain(note)
    // A chosen view stays, and says why it is empty.
    await act(async () => {
      select.value = 'cpu_memory'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(select.value).toBe('cpu_memory')
    expect(lane().textContent).toContain(`No CPU and memory samples: ${none}.`)
  })

  it('names a step whose screen was already there as not timed', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    api.steps.mockResolvedValue({ ...steps, steps: [{ event_id: 'e3', name: 'open list', started_at: iso(1000), duration_ms: 410, settle: 'ready', ready_before_tap: true, recording, step: 1, success: true }] })
    await renderArea()
    expect(button('open list, not timed (its screen was already there), passed')).toBeTruthy()
  })

  it('names a step whose screen came at an unknown time as not timed', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    api.steps.mockResolvedValue({ ...steps, steps: [{ event_id: 'e3', name: 'open list', started_at: iso(1000), duration_ms: 350, settle: 'ready', transition: 'not_timed', recording, step: 1, success: true }] })
    await renderArea()
    expect(button('open list, not timed, passed')).toBeTruthy()
  })

  it('calls a step that met a frozen app not responding, also in the legend and in an iteration’s block', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const frozen = { event_id: 'f', name: 'tap', iteration: 1, started_at: iso(7000), duration_ms: 600, recording, step: 2, success: false, has_crash: true, crash: { kind: 'app_not_responding', app: 'com.example' } }
    api.steps.mockResolvedValue({ ...steps, steps: [steps.steps[0], frozen] })
    await renderArea()
    expect(button('tap, 600 ms, not responding')).toBeTruthy()
    expect(container.querySelector('.device-lanes-legend')?.textContent).toContain('Crashed, closed or not responding')
    await act(async () => root.unmount())
    root = createRoot(container)
    const many = Array.from({ length: 301 }, (_, i) => ({ ...frozen, event_id: `f${i}`, success: i > 1, has_crash: i <= 1, crash: i <= 1 ? frozen.crash : undefined }))
    api.steps.mockResolvedValue({ ...steps, total: many.length, steps: many })
    await renderArea()
    expect(button('Iteration 1: 301 steps, 2 crashed, closed or not responding. Show its steps')?.title).toBe('Iteration 1: 301 steps, 2 crashed, closed or not responding')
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

  it('says until when the video and a screenshot are kept, and no date once the files were deleted', async () => {
    const at = iso(7 * 86_400_000)
    api.sessions.mockResolvedValue({ ...evidence(true), expires_at: at })
    api.steps.mockResolvedValue({ ...steps, steps: [{ ...steps.steps[0], screenshot: 'shot-1.png' }] })
    await renderArea()
    await act(async () => button('open, 820 ms, passed')!.click())
    expect(container.querySelector('.device-player-card')?.textContent).toContain(`The video is kept until ${formatDateTime(at)}, then deleted.`)
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain(`The screenshot is kept until ${formatDateTime(at)}, then deleted.`)
    expect(panel.querySelector('a[download="shot-1.png"]')?.textContent).toBe('Download screenshot')
    await renderArea({ ...report, device_experience: { devices: [], evidence_deleted_at: iso(0) } } as unknown as RunArchiveReport)
    expect(container.textContent).not.toContain('is kept until')
  })

  it('leads with a device session that never opened', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const device = { name: 'Mobile, VUser 1', session_key: '1.TW9iaWxl', group: 'Mobile', vuser_id: 1, started: false, failure_reason: 'start the appium session: WebDriverAgent (the helper app) did not start. Appium: Jane’s iPad', failure_reason_plain: 'WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up', steps: 1, failed_steps: 1, evidence: { videos: 0, screenshots: 0, logs: 0 } }
    await renderArea({ ...report, device_experience: { devices: [device] } } as unknown as RunArchiveReport)
    expect(container.querySelector('[data-testid="device-answer"]')?.textContent).toBe('The iPad’s session never opened: WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up. Nothing was measured on it.')
  })

  it('says when a step’s failures put it first, as the rows are ordered', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const device = { name: 'iPad', session_key: 's', group: 'Mobile', vuser_id: 1, started: true, steps: 45, failed_steps: 3, evidence: { videos: 0, screenshots: 0, logs: 0 } }
    const timing = (step: string, count: number, failed: number, ui_p95_ms: number) => ({ device: 'iPad', session_key: 's', step, count, failed, ui_p50_ms: 1, ui_p95_ms })
    await renderArea({ ...report, device_experience: { devices: [device], timings: [timing('Once', 15, 1, 100), timing('Slow', 15, 0, 9000), timing('Twice', 15, 2, 50)] } } as unknown as RunArchiveReport)
    const table = container.querySelector('[aria-label="Step timings table"]')!
    expect(Array.from(table.querySelectorAll('tbody th')).map(cell => cell.textContent)).toEqual(['Twice', 'Slow', 'Once'])
    expect(table.querySelector('caption')?.textContent).toContain('those that failed or timed out in more than 1 run in 20 (and more than once, unless every run failed), then those over their target, then the slowest.')
  })

  it('shows a viewer the lanes and timings and says the video needs editor access', async () => {
    api.sessions.mockResolvedValue(evidence(false))
    await renderArea()
    expect(container.querySelector('video')).toBeNull()
    expect(container.textContent).toContain('Screen video needs editor access to this project.')
    await act(async () => button('open, 820 ms, passed')!.click())
    const panel = container.querySelector('[data-testid="device-step-panel"]')!
    expect(panel.textContent).toContain('Command time140 ms')
    expect(panel.textContent).toContain('Network time to the Appium server35 ms')
    expect(button('Play from here')!.disabled).toBe(true)
    expect(panel.textContent).toContain('Video needs editor access.')
  })

  it('brings the panel of a selected step into view, and gives the focus back on Close', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = scrolled
    try {
      await renderArea()
      const bar = button('open, 820 ms, passed')!
      bar.focus()
      await act(async () => bar.click())
      const panel = container.querySelector('[data-testid="device-step-panel"]')!
      expect(document.activeElement).toBe(panel.querySelector('h3'))
      expect(scrolled.mock.contexts).toContain(panel)
      await act(async () => button('Close')!.click())
      expect(container.querySelector('[data-testid="device-step-panel"]')).toBeNull()
      expect(document.activeElement).toBe(bar)
      // A browser that does not focus a clicked button: Close still returns to the step's bar.
      ;(document.activeElement as HTMLElement).blur()
      await act(async () => bar.click())
      await act(async () => button('Close')!.click())
      expect(document.activeElement).toBe(bar)
    } finally {
      delete (Element.prototype as Partial<Element>).scrollIntoView
    }
  })

  it('titles an iPad’s lane as one, and says when its temperature was never read', async () => {
    api.sessions.mockResolvedValue(evidence(true))
    const session = { ...report.device_sessions![0], device_label: 'iOS 27.3 · a1b2c3', platform: 'iOS', model: 'iPad15,3', device_kind: 'real' as const, thermal_start: 'nominal' }
    await renderArea({ device_sessions: [session] } as unknown as RunArchiveReport)
    const lane = container.querySelector('[data-testid="device-lane"]')!
    expect(lane.querySelector('strong')?.textContent).toBe('iPad · iOS 27.3 · a1b2c3')
    expect(lane.querySelector('.run-report-lane-label [role="note"]')?.textContent).toBe('temperature not known at the end')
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
    api.sessions.mockResolvedValue({ ...evidence(true), incomplete: true, omitted: { session_byte_limit: 2 } })
    api.steps.mockResolvedValue({ ...steps, total: 25_000, truncated: true, unreadable_rows: 3 })
    // device_sessions_omitted counts the stale record too.
    await renderArea({ ...report, device_sessions_omitted: 5, device_sessions_stale: 1, device_sessions_unopened_omitted: 1 } as RunArchiveReport)
    const lane = container.querySelector('[data-testid="device-lane"]')!
    expect(lane.textContent).toContain('First 2 of 25,000 steps')
    expect(lane.textContent).toContain('3 rows of this device could not be read and are left out')
    expect(container.textContent).toContain('4 more device sessions are not listed in this report, so they have no lane.')
    expect(container.textContent).toContain('1 device session record sent when a VUser ended was not kept, so a lane may show an older device record.')
    expect(container.textContent).toContain('1 more VUser with no device session record is not listed.')
    expect(container.textContent).toContain('Some device video, screenshots or logs were not kept in the archive (2 left out). Why: the session reached its video limit (2).')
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

  describe('device log', () => {
    const logName = `device_log_${recording}_00001.txt`
    const crashLine = '12-21 10:00:08.000  4321  4321 E AndroidRuntime: FATAL EXCEPTION: main'
    function withLog(canDownload: boolean): DeviceEvidenceList {
      const list = evidence(canDownload)
      list.sessions[0].artifacts!.push({ name: logName, kind: 'device_log', sequence: 1, bytes: 2048, started_at: iso(0), log: { platform: 'android', lines: 3, clock_offset_ms: 1000, device_utc_offset_minutes: 0 } })
      return list
    }
    function logPage(rows: DeviceSessionLog['rows'], extra: Partial<DeviceSessionLog> = {}): DeviceSessionLog {
      return {
        version: 1, test_id: 'run-1', session_key: '1.TW9iaWxl', group: 'Mobile', vuser_id: 1,
        log: { index: 1, name: logName, recording, sequence: 1, bytes: 2048, info: { platform: 'android', lines: 3, clock_offset_ms: 1000, clock_offset_error_ms: 15, device_utc_offset_minutes: 0 } },
        logs: [], clock: 'generator', linkable: true, rows, total_lines: 3, scanned_lines: rows.length,
        crashes: [{ line: 3, kind: 'app_crash', process: 'com.example', app: true, text: crashLine, at: iso(7000), run_offset_ms: 7000 }],
        ...extra,
      }
    }
    const rows: DeviceSessionLog['rows'] = [
      { line: 1, text: '12-21 10:00:02.000  4321  4321 I App: opened', level: 'I', at: iso(1000), run_offset_ms: 1000, app: true },
      { line: 2, text: '… 9 lines (900 bytes) left out here: the device log reached its 16 MiB limit, so its start and its end are kept …', marker: true },
      { line: 3, text: crashLine, level: 'E', at: iso(7000), run_offset_ms: 7000, crash: true, app: true },
    ]
    const viewer = () => container.querySelector('[data-testid="device-log-viewer"]')!
    const toggle = () => viewer().querySelector('.device-log-toggle') as HTMLButtonElement
    const logButton = (label: string) => Array.from(viewer().querySelectorAll('button')).find(item => item.textContent === label || item.getAttribute('aria-label') === label) as HTMLButtonElement | undefined
    const lineRows = () => viewer().querySelectorAll('[data-line]')
    const first = `log=${logName}`
    const choose = async (select: HTMLSelectElement, value: string) => act(async () => {
      select.value = value
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const settle = () => act(async () => { await new Promise(resolve => setTimeout(resolve, 5)) })

    it('is collapsed until opened, then reads the log with its filters, marking crashes and markers', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      expect(viewer().textContent).toContain('Device log · Pixel 8 · Android 15 · a1b2c3')
      expect(api.log).not.toHaveBeenCalled()
      await act(async () => toggle().click())
      expect(api.log).toHaveBeenCalledWith('run-1', '1.TW9iaWxl', first, expect.any(AbortSignal))
      const lines = lineRows()
      expect(lines).toHaveLength(3)
      expect(lines[1].classList.contains('device-log-marker')).toBe(true)
      expect(lines[1].textContent).toContain('Lines left out:')
      expect(lines[2].classList.contains('device-log-crash')).toBe(true)
      expect(lines[2].textContent).toContain('Crash line:')
      expect(lines[2].getAttribute('aria-rowindex')).toBe('4')
      expect(viewer().querySelectorAll('[role="columnheader"]')).toHaveLength(4)
      expect(viewer().querySelector('[role="table"]')?.getAttribute('aria-rowcount')).toBe('4')
      expect(lines[0].textContent).toContain('0:01.000')
      expect(viewer().textContent).toContain('1 s ahead of the load generator')
      expect(viewer().textContent).toContain('Times are elapsed from the run’s start.')
      expect(viewer().textContent).toContain('Line 3: Crash in com.example')
      // The whole scrubbed log downloads from the editor-only artifact route.
      const download = Array.from(viewer().querySelectorAll('a')).find(item => item.textContent === 'Download log')!
      expect(download.getAttribute('href')).toBe(`http://api.test/api/v1/tests/run-1/archive/device/artifacts/${logName}`)
      expect(download.getAttribute('download')).toBe(logName)
      const level = viewer().querySelector('select') as HTMLSelectElement
      await choose(level, 'error')
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&level=error`, expect.any(AbortSignal))
      const appOnly = viewer().querySelector('input[type="checkbox"]') as HTMLInputElement
      await act(async () => appOnly.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&level=error&app_only=true`, expect.any(AbortSignal))
    })

    it('links both ways: a step shows the log from its start; a line or a crash jump selects its step and the log stays put', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => toggle().click())
      // A step chosen on its lane shows the log from just before it.
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&from_at=${T0 + 6000}`, expect.any(AbortSignal))
      expect(viewer().querySelector('[data-line="3"]')?.classList.contains('device-log-target')).toBe(true)
      expect(logButton('From the start')).toBeTruthy()
      const reads = api.log.mock.calls.length
      // Choosing a line's time selects the step it falls in, without reading the log again.
      await act(async () => button('Close')?.click())
      const link = Array.from(viewer().querySelectorAll('.device-log-time-link')).find(item => item.textContent === '0:01.000') as HTMLButtonElement
      await act(async () => link.click())
      expect(container.querySelector('[data-testid="device-step-panel"]')?.textContent).toContain('open')
      expect(api.log.mock.calls.length).toBe(reads)
      // A crash jump reads at the crash line (past the filters) and selects its step.
      const crashes = Array.from(viewer().querySelectorAll('select')).find(item => item.textContent?.includes('Choose a crash')) as HTMLSelectElement
      await choose(crashes, '3')
      expect(api.log.mock.calls.length).toBe(reads)
      await act(async () => logButton('Go to the crash')!.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&cursor=1&include_line=3`, expect.any(AbortSignal))
      expect(api.log.mock.calls.length).toBe(reads + 1)
      expect(container.querySelector('[data-testid="device-step-panel"]')?.textContent).toContain('tap')
      expect(viewer().querySelector('[data-line="3"]')?.classList.contains('device-log-target')).toBe(true)
      // From the start reads line 1 again.
      await act(async () => logButton('From the start')!.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', first, expect.any(AbortSignal))
    })

    it('applies a step chosen while the log is collapsed once it is opened', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(api.log).not.toHaveBeenCalled()
      await act(async () => toggle().click())
      expect(api.log).toHaveBeenCalledTimes(1)
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&from_at=${T0 + 6000}`, expect.any(AbortSignal))
    })

    it('marks a chosen step\'s crash lines in a log with no clock offset, where it is', async () => {
      const list = withLog(true)
      list.sessions[0].artifacts![1].log = { platform: 'android', lines: 3 }
      api.sessions.mockResolvedValue(list)
      const unlinked = { ...steps, steps: [steps.steps[0], { ...steps.steps[1], crash: { ...steps.steps[1].crash!, lines: [crashLine] } }] }
      api.steps.mockResolvedValue(unlinked)
      api.log.mockResolvedValue(logPage(rows.map(row => ({ ...row, at: undefined, run_offset_ms: undefined })), { linkable: false }))
      await renderArea()
      await act(async () => toggle().click())
      const reads = api.log.mock.calls.length
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(api.log.mock.calls.length).toBe(reads)
      expect(viewer().querySelector('[data-line="3"]')?.classList.contains('device-log-target')).toBe(true)
    })

    it('shows the log of the chosen step\'s own device session after a renewal', async () => {
      const renewed = 'e'.repeat(32)
      const renewedLog = `device_log_${renewed}_00001.txt`
      const list = withLog(true)
      // The first session's log (recording e) started first; the steps are in session d's.
      list.sessions[0].artifacts![1].started_at = iso(3000)
      list.sessions.push({ recording: renewed, group: 'Mobile', vuser_id: 1, artifacts: [{ name: renewedLog, kind: 'device_log', sequence: 1, bytes: 10, started_at: iso(0), log: { platform: 'android', lines: 1 } }] })
      api.sessions.mockResolvedValue(list)
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => toggle().click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `log=${renewedLog}`, expect.any(AbortSignal))
      expect(viewer().textContent).toContain('2 logs')
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&from_at=${T0 + 6000}`, expect.any(AbortSignal))
      expect((viewer().querySelector('select') as HTMLSelectElement).value).toBe(logName)
    })

    it('tells a viewer the log needs editor access, and anyone that an expired one is past retention, without reading it', async () => {
      api.sessions.mockResolvedValue(withLog(false))
      await renderArea()
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain('The device log needs editor access')
      act(() => root.unmount())
      root = createRoot(container)
      api.sessions.mockResolvedValue({ ...withLog(false), expired: true })
      await renderArea()
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain('This device log is past its retention.')
      expect(viewer().textContent).not.toContain('needs editor access')
      expect(api.log).not.toHaveBeenCalled()
    })

    it('says why a session\'s log was not kept', async () => {
      const list = evidence(true)
      list.sessions[0].record = { crash_log_unavailable: 'iOS device logs are not read yet' }
      list.sessions[0].omitted = { device_log: { log_unreadable: 1 } }
      api.sessions.mockResolvedValue(list)
      await renderArea()
      expect(toggle().textContent).toContain('(not kept)')
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain('This session\'s device log was not kept: the device log could not be read: iOS device logs are not read yet.')
      expect(viewer().querySelector('.device-log-toolbar')).toBeNull()
      expect(api.log).not.toHaveBeenCalled()
    })

    it('asks a busy read again after Retry-After, and Retry repeats the page that failed', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      const busy = () => Object.assign(new Error('busy'), { status: 429, retryAfterSeconds: 0 })
      api.log.mockRejectedValueOnce(busy()).mockResolvedValueOnce(logPage(rows.slice(0, 1), { next_cursor: '2' }))
      await renderArea()
      await act(async () => toggle().click())
      await settle()
      expect(api.log).toHaveBeenCalledTimes(2)
      expect(lineRows()).toHaveLength(1)
      // Load more answers busy twice: the rows loaded stay, and Retry asks for that page again.
      api.log.mockRejectedValueOnce(busy()).mockRejectedValueOnce(busy())
      await act(async () => logButton('Load more')!.click())
      await settle()
      expect(viewer().textContent).toContain('Too many archive reads are in flight')
      expect(lineRows()).toHaveLength(1)
      api.log.mockResolvedValueOnce(logPage(rows.slice(1)))
      await act(async () => logButton('Retry')!.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&cursor=2`, expect.any(AbortSignal))
      expect(lineRows()).toHaveLength(3)
    })

    it('says a filtered read that stopped at its bound has more to search', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage([], { partial: true, next_cursor: '4001', scanned_lines: 4000 }))
      await renderArea()
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain('No match in the 4,000 lines read so far; Load more keeps searching.')
      expect(viewer().textContent).not.toContain('No line matches.')
      expect(viewer().querySelector('[role="table"] p')).toBeNull()
    })

    it('shows a log with no clock offset unlinked, with each line\'s own device time, and expands a long line', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      const long = `12-21 10:00:03.000  1  1 I App: ${'x'.repeat(400)}`
      // As the server sends them: a parsed line has its own device time, a raw line none.
      api.log.mockResolvedValue(logPage([{ line: 1, text: '12-21 10:00:02.000  1  1 I App: parsed', level: 'I', local_time: '12-21 10:00:02.000' }, { line: 2, text: long, level: 'I', local_time: '12-21 10:00:03.000' }, { line: 3, text: 'raw line' }], { linkable: false, crashes: [], log: { index: 1, name: logName, recording, sequence: 1, bytes: 9, info: { lines: 3, clock_unavailable: 'the device time could not be read' } } }))
      await renderArea()
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain('No device clock offset was measured (the device time could not be read)')
      expect(viewer().querySelector('.device-log-time-link')).toBeNull()
      expect(viewer().querySelector('[data-line="1"] .device-log-time')?.textContent).toBe('12-21 10:00:02.000 (device)')
      expect(viewer().querySelector('[data-line="3"] .device-log-time')?.textContent).toBe('')
      const row = viewer().querySelector('[data-line="2"]')!
      expect(row.querySelector('.device-log-text')?.getAttribute('title')).toBe(long)
      await act(async () => logButton('Show the whole line')!.click())
      expect(row.classList.contains('device-log-expanded')).toBe(true)
      expect(logButton('Show this line on one row')?.getAttribute('aria-expanded')).toBe('true')
    })

    it('downloads through the desktop resource link on the desktop app, and in a new tab from another API origin', async () => {
      surface.needsFetch = true
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => toggle().click())
      const link = viewer().querySelector('[data-testid="desktop-resource-link"]') as HTMLButtonElement
      expect(link.dataset.href).toBe(`/api/v1/tests/run-1/archive/device/artifacts/${logName}`)
      expect(link.dataset.filename).toBe(logName)
      await act(async () => link.click())
      expect(viewer().textContent).toContain('The device log needs editor access.')
      act(() => root.unmount())
      root = createRoot(container)
      surface.needsFetch = false
      surface.crossOrigin = true
      await renderArea()
      await act(async () => toggle().click())
      const anchor = Array.from(viewer().querySelectorAll('a')).find(item => item.textContent === 'Download log')!
      expect(anchor.getAttribute('target')).toBe('_blank')
      expect(anchor.getAttribute('rel')).toBe('noopener noreferrer')
    })

    it('says until when the log is kept, and nothing without a date', async () => {
      const at = iso(7 * 86_400_000)
      api.sessions.mockResolvedValue({ ...withLog(true), expires_at: at })
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain(`The log is kept until ${formatDateTime(at)}, then deleted.`)
      await renderArea({ ...report, device_experience: { devices: [], evidence_deleted_at: iso(0) } } as unknown as RunArchiveReport)
      expect(viewer().querySelector('[data-testid="device-log-expiry"]')).toBeNull()
    })

    it('reads on, a few pages at most, when a step\'s page ends before the step starts', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => toggle().click())
      let cursor = 10
      api.log.mockImplementation(async () => {
        cursor += 1
        return logPage([{ line: cursor, text: 'busy', level: 'D', at: iso(5500), run_offset_ms: 5500 }], { next_cursor: String(cursor + 1) })
      })
      const before = api.log.mock.calls.length
      await act(async () => button('tap, 450 ms, crashed')!.click())
      await settle()
      expect(api.log.mock.calls.length - before).toBe(4)
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&cursor=14`, expect.any(AbortSignal))
      expect(lineRows()).toHaveLength(4)
      expect(viewer().textContent).toContain('The step starts after the lines shown; Load more reads on.')
    })

    it('keeps its place when a filter changes, keeps the mark on Load more, and hides a failed page\'s data', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows, { next_cursor: '4' }))
      await renderArea()
      await act(async () => toggle().click())
      const crashes = () => Array.from(viewer().querySelectorAll('select')).find(item => item.textContent?.includes('Choose a crash')) as HTMLSelectElement | undefined
      // The jump scrolls the list to the crash line; a Load more after it
      // keeps the mark and leaves the list where the reader is.
      const list = viewer().querySelector('.device-log-rows') as HTMLDivElement
      const scrolls: number[] = []
      Object.defineProperty(list, 'scrollTop', { configurable: true, get: () => 0, set: (value: number) => { scrolls.push(value) } })
      await choose(crashes()!, '3')
      await act(async () => logButton('Go to the crash')!.click())
      expect(scrolls).toHaveLength(1)
      // The crash list stays while a page loads (it is the log's).
      let finish: (page: DeviceSessionLog) => void = () => undefined
      api.log.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
      await act(async () => logButton('Load more')!.click())
      expect(crashes()).toBeTruthy()
      await act(async () => finish(logPage([{ line: 4, text: 'later', level: 'I' }])))
      expect(viewer().querySelector('[data-line="3"]')?.classList.contains('device-log-target')).toBe(true)
      expect(scrolls).toHaveLength(1)
      // A filter change reads the same place under the new filter.
      const level = viewer().querySelector('select') as HTMLSelectElement
      api.log.mockRejectedValueOnce(new Error('the archive could not be read'))
      await choose(level, 'error')
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&level=error&cursor=1&include_line=3`, expect.any(AbortSignal))
      // That read failed: the old page's cursor and counts are gone, Retry
      // stays, and the log's crash list stays.
      expect(crashes()).toBeTruthy()
      expect(logButton('Load more')).toBeUndefined()
      expect(viewer().textContent).not.toContain('lines shown of')
      expect(logButton('Retry')).toBeTruthy()
    })

    it('selects the crashed step of a lane whose steps were not loaded, by the crash line\'s text', async () => {
      const crashedSteps = { ...steps, steps: [steps.steps[0], { ...steps.steps[1], crash: { ...steps.steps[1].crash!, lines: [crashLine] } }] }
      api.steps.mockReset()
      api.steps.mockRejectedValueOnce(new Error('steps failed')).mockResolvedValue(crashedSteps)
      api.sessions.mockResolvedValue(withLog(true))
      // The crash line's time falls in the first step, but its excerpt is the second's.
      api.log.mockResolvedValue(logPage(rows, { crashes: [{ line: 3, kind: 'app_crash', process: 'com.example', app: true, text: crashLine, at: iso(1500), run_offset_ms: 1500 }] }))
      await renderArea()
      expect(container.querySelector('[data-testid="device-step-panel"]')).toBeNull()
      await act(async () => toggle().click())
      const crashes = Array.from(viewer().querySelectorAll('select')).find(item => item.textContent?.includes('Choose a crash')) as HTMLSelectElement
      await choose(crashes, '3')
      await act(async () => logButton('Go to the crash')!.click())
      await settle()
      expect(api.steps).toHaveBeenCalledTimes(2)
      expect(container.querySelector('[data-testid="device-step-panel"]')?.textContent).toContain('tap')
    })

    it('goes to a crashed step\'s crash line in a log with no clock offset', async () => {
      const list = withLog(true)
      list.sessions[0].artifacts![1].log = { platform: 'android', lines: 3 }
      api.sessions.mockResolvedValue(list)
      const crashedSteps = { ...steps, steps: [steps.steps[0], { ...steps.steps[1], crash: { ...steps.steps[1].crash!, lines: [crashLine] } }] }
      api.steps.mockResolvedValue(crashedSteps)
      api.log.mockResolvedValue(logPage(rows.slice(0, 2).map(row => ({ ...row, at: undefined, run_offset_ms: undefined })), { linkable: false, next_cursor: '3' }))
      await renderArea()
      await act(async () => toggle().click())
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&cursor=1&include_line=3`, expect.any(AbortSignal))
    })

    it('says a log whose lines could not be placed is not linked, and sends a step no window', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows.map(row => ({ ...row, at: undefined, run_offset_ms: undefined })), { linkable: false, crashes: [] }))
      await renderArea()
      await act(async () => toggle().click())
      expect(viewer().textContent).toContain('The device clock offset was measured, but no line of this log could be placed on the timeline')
      expect(viewer().textContent).not.toContain('line times are mapped')
      const reads = api.log.mock.calls.length
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(api.log.mock.calls.length).toBe(reads)
    })

    it('on a first focus of a log whose lines cannot be placed, reads once and goes to the crash line by its text', async () => {
      const crashedSteps = { ...steps, steps: [steps.steps[0], { ...steps.steps[1], crash: { ...steps.steps[1].crash!, lines: [crashLine] } }] }
      api.steps.mockResolvedValue(crashedSteps)
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows.slice(0, 2).map(row => ({ ...row, at: undefined, run_offset_ms: undefined })), { linkable: false, next_cursor: '3', notes: ['The time window was not applied.'] }))
      await renderArea()
      await act(async () => button('tap, 450 ms, crashed')!.click())
      await act(async () => toggle().click())
      await settle()
      expect(api.log).toHaveBeenCalledTimes(2)
      expect(api.log.mock.calls[0][2]).toBe(`${first}&from_at=${T0 + 6000}`)
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&cursor=1&include_line=3`, expect.any(AbortSignal))
      expect(viewer().textContent).not.toContain('The step starts after the lines shown')
    })

    it('says no line at or after a step matches when there is nothing more to read', async () => {
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      await renderArea()
      await act(async () => toggle().click())
      api.log.mockResolvedValue(logPage([{ line: 1, text: 'lead', level: 'E', at: iso(6500), run_offset_ms: 6500 }]))
      await act(async () => button('tap, 450 ms, crashed')!.click())
      expect(viewer().textContent).toContain('No line at or after the step’s start matches.')
      expect(viewer().textContent).not.toContain('Load more reads on')
    })

    it('shows a step from its own start, before its drawn start, and moves a zoom that does not reach it', async () => {
      const prepared = { ...steps, steps: [steps.steps[0], { ...steps.steps[1], ui_ms: 450, sent_offset_ms: 2000 }] }
      api.steps.mockResolvedValue(prepared)
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      const zoom = vi.fn()
      // A 12-30 s zoom on a run recorded to 15 s: the lane draws 10-15 s and the timeline shows 12-15 s.
      await renderArea(report, test, history, { from: 12_000, to: 30_000 }, zoom)
      await act(async () => toggle().click())
      await act(async () => button('tap, 450 ms, crashed')!.click())
      // Drawn at 9 s (sent 2 s in); the log reads from 1 s before 7 s.
      expect(api.log).toHaveBeenLastCalledWith('run-1', '1.TW9iaWxl', `${first}&from_at=${T0 + 6000}`, expect.any(AbortSignal))
      // Choosing a line's time selects the step drawn at 9 s, outside the window drawn: the zoom moves to hold
      // it, keeping the 3 s it shows (the zoom clamped to the run), not its stale 18 s.
      const link = Array.from(viewer().querySelectorAll('.device-log-time-link')).find(item => item.textContent === '0:07.000') as HTMLButtonElement
      await act(async () => link.click())
      expect(zoom).toHaveBeenLastCalledWith({ from: 7500, to: 10_500 })
    })

    it('does not move a zoom that misses the run, as the timeline shows the whole run', async () => {
      const prepared = { ...steps, steps: [steps.steps[0], { ...steps.steps[1], ui_ms: 450, sent_offset_ms: 2000 }] }
      api.steps.mockResolvedValue(prepared)
      api.sessions.mockResolvedValue(withLog(true))
      api.log.mockResolvedValue(logPage(rows))
      const zoom = vi.fn()
      await renderArea(report, test, history, { from: 20_000, to: 30_000 }, zoom)
      await act(async () => toggle().click())
      await act(async () => button('tap, 450 ms, crashed')!.click())
      const link = Array.from(viewer().querySelectorAll('.device-log-time-link')).find(item => item.textContent === '0:07.000') as HTMLButtonElement
      await act(async () => link.click())
      expect(zoom).not.toHaveBeenCalled()
    })
  })
})
