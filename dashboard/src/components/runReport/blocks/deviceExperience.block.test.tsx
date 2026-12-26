// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveDeviceExperience } from '../../../types'
import { mount, unmountAll } from '../charts/__fixtures__/mount'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { deviceExperienceBlock, deviceExperienceNotes, deviceExperienceTables, deviceStatus, evenFixed, notAvailable, slowestTimingRows, snapshotDeviceExperience } from './deviceExperience'
import DeviceExperienceStage, { DeviceExperienceChartFigure } from './DeviceExperienceStage'
import { context } from './timeErrorsTestFixtures'

afterEach(unmountAll)

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '', png_b64: 'iVBORw0KGgo=', width: 640, height: 180, pngWidth: 1280, pngHeight: 360,
}))

const experience: RunArchiveDeviceExperience = {
  devices: [
    { name: 'Pixel 8', session_key: 'Mobile#0', group: 'Mobile', vuser_id: 0, started: true, provider: 'local', model: 'Pixel 8', os: 'Android 15', app_id: 'com.example.app', app_version: '4.2.0', app_build: '120', app_source: 'provider', network_unavailable: 'no network shaping was recorded for the device\'s steps', steps: 12, failed_steps: 1, first_step_at: '2026-12-22T10:00:00Z', last_step_at: '2026-12-22T10:05:30Z', crashes: 0, not_responding: 0, evidence: { videos: 1, screenshots: 2, logs: 1 } },
    { name: 'Mobile, VUser 1', session_key: 'Mobile#1', group: 'Mobile', vuser_id: 1, started: false, failure_reason: 'no device available', failure_reason_plain: 'no device was free', app_build_unavailable: 'app build not recorded', network_unavailable: 'the session never started', steps: 1, failed_steps: 1, crashes_unavailable: 'the session never started', evidence: { videos: 0, screenshots: 0, logs: 0, unavailable: 'the session never started' } },
  ],
  timings: [
    { device: 'Pixel 8', session_key: 'Mobile#0', step: 'Type user', count: 3, failed: 0, no_ui_time: 3, ui_unavailable: 'no run settled on a screen (a command-only step)', target_unavailable: 'no response-time target applies' },
    { device: 'Pixel 8', session_key: 'Mobile#0', step: 'Open', count: 8, failed: 1, ui_p50_ms: 1234.4, ui_p90_ms: 45.25, ui_p95_ms: 2100, within_target_pct: 87.5, judged: 8, target_ms: 2000 },
  ],
  resources: [
    { device: 'Pixel 8', device_label: 'Pixel 8', samples: 40, cpu_avg: { value: 12.34 }, cpu_max: { value: 50 }, memory_max: { value: 1210.5 }, memory_growth: { unavailable: 'the first sample is not in the archived steps' }, battery_drop: { value: 2 }, janky_pct: { unavailable: 'gfxinfo did not answer' }, sources: [{ metric: 'cpu_pct', source: 'top', scope: 'app' }, { metric: 'janky_frames_pct', unavailable: 'gfxinfo did not answer' }] },
  ],
  charts: [
    { device: 'Pixel 8', session_key: 'Mobile#0', points: [{ at: '2026-12-22T10:00:00Z', ui_max_ms: 400, active_vusers: 5 }, { at: '2026-12-22T10:01:00Z', active_vusers: 10 }, { at: '2026-12-22T10:02:00Z', ui_max_ms: 600, active_vusers: 10 }] },
  ],
}

describe('device experience block', () => {
  it('states every table as the section does, a value with no source as "not available" and why', () => {
    const tables = deviceExperienceTables(experience, 'UTC')
    expect(tables.devices.rows[0]).toEqual(['Pixel 8', 'Ran', 'local', 'Pixel 8', 'Android 15', 'com.example.app 4.2.0 (120), from the provider', 'not available: no network shaping was recorded for the device\'s steps', '10:00:00–10:05:30'])
    expect(tables.devices.rows[1][5]).toBe('not available: app build not recorded')
    // The never-started device: its failure, and in no timing, resource or chart.
    expect(tables.devices.rows[1].slice(0, 3)).toEqual(['Mobile, VUser 1', 'Never started: no device was free', '—'])
    // The driver's own words can name the device: a report says only APEX's reason, also for an older archive.
    const named = (failure_reason: string, failure_reason_plain?: string) => deviceExperienceTables({ ...experience, devices: [{ ...experience.devices[1], failure_reason, failure_reason_plain }] }, 'UTC').devices.rows[0][1]
    expect(named('start the appium session: appium session not created: Unknown device or simulator UDID: 00008112-000A1C2E3F4B501E (Jo’s iPad)')).toBe('Never started: the Appium server did not find the device')
    expect(named('driver said 00008112-000A1C2E3F4B501E', 'the app could not be installed or opened')).toBe('Never started: the app could not be installed or opened')
    expect(named('something about 00008112-000A1C2E3F4B501E')).toBe("Never started: the session could not be requested: check the script's Appium settings")
    expect(named('the session did not open; no error was recorded')).toBe('Never started: the session did not open; no error was recorded')
    expect(named('')).toBe('Never started: the session did not open; no error was recorded')
    expect(tables.outcomes.rows[1]).toEqual(['Mobile, VUser 1', '1', '1', 'not available: the session never started', 'not available: the session never started', 'not available: the session never started'])
    expect(tables.outcomes.rows[0][5]).toBe('1 video, 2 screenshots, 1 device log')
    expect(tables.timings.rows.map(row => row[0])).not.toContain('Mobile, VUser 1')
    expect(tables.timings.rows[0].slice(5, 10)).toEqual([
      'not available: no run settled on a screen (a command-only step)', 'not available: no run settled on a screen (a command-only step)', 'not available: no run settled on a screen (a command-only step)',
      'not available: no response-time target applies', 'not available: no response-time target applies',
    ])
    // Halves round to even, as the server's Go formatting rounds them (45.25 → 45.2).
    expect(tables.timings.rows[1].slice(2)).toEqual(['8', '1', '0', '1,234', '45.2', '2,100', '87.5%', '2,000', '—'])
    expect(tables.resources.rows[0]).toEqual(['Pixel 8', '40', '12.3', '50.0', '1,210.5', 'not available: the first sample is not in the archived steps', '2.0', 'not available: gfxinfo did not answer', 'CPU: top (app); Janky frames: not available: gfxinfo did not answer'])
    expect(notAvailable('')).toBe('not available')
  })

  it('names the viewer\'s zone in the time column', () => {
    const tables = deviceExperienceTables(experience, 'America/Chicago')
    expect(tables.devices.columns[tables.devices.columns.length - 1]?.label).toBe('Active (America/Chicago)')
    expect(tables.devices.rows[0][7]).toBe('04:00:00–04:05:30')
  })

  it('captures each device chart from the stage beside the four tables', async () => {
    const ctx = context({ device_experience: experience })
    const host = await mount(<DeviceExperienceStage ctx={ctx} view={{}} />)
    const snapshot = await snapshotDeviceExperience(ctx, host, { capture: fakeCapture })
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Devices', 'Device outcomes', 'Step timings', 'Device resources'])
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([['Devices', '2'], ['Steps run', '12'], ['Steps failed', '1']])
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].title).toBe('UI time against active VUsers: Pixel 8')
    expect(snapshot.figures?.[0].alt).toContain('highest 600 ms')
    expect(snapshot.scope).toBe('Device observers · whole run')
    // The figure carries the stage's legend: which line is which, and its axis.
    expect(fakeCapture.mock.calls[fakeCapture.mock.calls.length - 1]?.[1]?.legend?.map(item => [item.label, Boolean(item.dashed)])).toEqual([['Slowest UI time (ms, left axis)', false], ['Active VUsers (right axis)', true]])
  })

  it('counts no step for a session that never opened, a shared init or a device', async () => {
    const shared = { ...experience.devices[1], name: 'Mobile, shared init', vuser_id: -1 }
    const facts = async (devices: RunArchiveDeviceExperience['devices']) => (await snapshotDeviceExperience(context({ device_experience: { devices } }), null)).facts?.map(fact => [fact.label, fact.value, fact.tone])
    expect(await facts([shared])).toEqual([['Devices', '0', 'neutral'], ['Steps run', '0', 'neutral'], ['Steps failed', '0', 'neutral']])
    expect(await facts([shared, experience.devices[1]])).toEqual([['Devices', '1', 'neutral'], ['Steps run', '0', 'neutral'], ['Steps failed', '0', 'neutral']])
  })

  it('rounds an exact half to even, as Go does, and groups thousands', () => {
    expect(evenFixed(1250.5, 0)).toBe('1,250')
    expect(evenFixed(1251.5, 0)).toBe('1,252')
    expect(evenFixed(6.25, 1)).toBe('6.2')
    expect(evenFixed(6.75, 1)).toBe('6.8')
    expect(evenFixed(1234567.891, 1)).toBe('1,234,567.9')
    expect(evenFixed(-12.4, 1)).toBe('-12.4')
    // A figure that rounds to zero is an unsigned zero, as the server prints it.
    expect(evenFixed(-0.02, 1)).toBe('0.0')
    expect(evenFixed(-0.04, 0)).toBe('0')
  })

  it('starts its notes with the apps that ran in more than one build', () => {
    expect(deviceExperienceNotes({ ...experience, app_warnings: ['Two builds ran.'], devices_omitted: 1 })[0]).toBe('Two builds ran.')
  })

  it('states the device availability notes after the app warnings and before the bounds', () => {
    const notes = deviceExperienceNotes({ ...experience, app_warnings: ['Two builds ran.'], availability_notes: ['Phones: the availability of its devices was not checked (local provider).'], devices_omitted: 1 })
    expect(notes.slice(0, 2)).toEqual(['Two builds ran.', 'Phones: the availability of its devices was not checked (local provider).'])
    expect(notes[2]).toContain('left out')
  })

  it('labels a simulator in its model cell and first note, and gives the window a column only when the run has one', () => {
    const ipad = { ...experience.devices[0], name: 'iPad', model: 'iPad', os: 'iOS 26.1', device_kind: 'simulator', window_size: '820x1180', orientation: 'portrait' }
    const tables = deviceExperienceTables({ ...experience, devices: [ipad, ...experience.devices] }, 'UTC')
    expect(tables.devices.columns.map(column => column.label)).toEqual(['Device', 'Status', 'Provider', 'Model', 'OS', 'Window (points)', 'App', 'Network', 'Active (UTC)'])
    expect(tables.devices.rows.map(row => row.slice(3, 6))).toEqual([
      ['iPad (simulator, not iPad performance)', 'iPadOS 26.1', '820x1180 portrait'],
      ['Pixel 8', 'Android 15', 'not available: not reported'],
      ['—', '—', '—'],
    ])
    const real = deviceExperienceTables({ ...experience, devices: [{ ...ipad, device_kind: 'real', window_size: undefined, orientation: undefined }] }, 'UTC')
    expect(real.devices.rows[0].slice(3, 5)).toEqual(['iPad', 'iPadOS 26.1'])
    expect(real.devices.columns.map(column => column.label)).not.toContain('Window (points)')
    expect(deviceExperienceNotes({ ...experience, device_notes: ['Simulator, not iPad performance: iPad.'], app_warnings: ['Two builds ran.'] })[0]).toBe('Simulator, not iPad performance: iPad.')
  })

  it('says a not-responding count is not measured on iOS, never 0', () => {
    const ipad = { ...experience.devices[0], name: 'iPad Air', crashes: 1, not_responding: undefined, not_responding_unavailable: 'not measured on iOS' }
    expect(deviceExperienceTables({ ...experience, devices: [ipad] }, 'UTC').outcomes.rows[0].slice(3, 5)).toEqual(['1', 'not available: not measured on iOS'])
  })

  it('counts the runs whose screen was already there in a column of their own, only when the run has any', async () => {
    const timing = { ...experience.timings![0], no_ui_time: 3, ready_before_tap: 2 }
    const ctx = context({ device_experience: { ...experience, timings: [timing], timing_notes: ['2 step runs were not timed.'] } })
    const snapshot = await snapshotDeviceExperience(ctx, await mount(<DeviceExperienceStage ctx={ctx} view={{}} />), { capture: fakeCapture })
    const table = snapshot.tables!.find(item => item.caption === 'Step timings')!
    expect(table.columns[5]).toEqual({ label: 'Screen already there', numeric: true })
    expect(table.rows[0][5]).toBe('2')
    expect(table.rows[0]).toHaveLength(table.columns.length)
    const plain = context({ device_experience: experience })
    const without = await snapshotDeviceExperience(plain, await mount(<DeviceExperienceStage ctx={plain} view={{}} />), { capture: fakeCapture })
    expect(JSON.stringify(without.tables!.find(item => item.caption === 'Step timings')!.columns)).not.toContain('Screen already there')
    expect(deviceExperienceNotes({ ...experience, availability_notes: ['Not checked.'], timing_notes: ['2 step runs were not timed.'] }).slice(0, 2)).toEqual(['Not checked.', '2 step runs were not timed.'])
  })

  it('says why a device\'s pixels were withheld, between its sessions\' notes and its video notes', () => {
    const device = { ...experience.devices[0], parallel_labels: ['Pixel 7'], pixels_note: 'No screenshots or video were kept: a secret reached the device.', evidence: { videos: 0, screenshots: 0, logs: 0, video_notes: ['no video: not asked'] } }
    expect(deviceExperienceNotes({ ...experience, devices: [device] }).slice(1)).toEqual(['Pixel 8: No screenshots or video were kept: a secret reached the device.', 'Pixel 8: no video: not asked.'])
  })

  it('mirrors the section on a closed app, a normal temperature, deleted files, the iPadOS name and command times', () => {
    const ipad = { ...experience.devices[0], name: 'iPad', model: 'iPad15,3', os: 'iOS 27.3', device_kind: 'real', thermal_start: 'nominal', thermal_end: 'fair', crashes: 2, crashes_closed_from_outside: 1 }
    const notes = deviceExperienceNotes({ ...experience, devices: [ipad], evidence_deleted_at: '2026-12-30T08:00:00Z' })
    expect(notes).toEqual([
      'The device video, screenshots and logs were deleted on 2026-12-30, at the end of their retention. The counts and names below are what the run had kept.',
      'iPad: 1 of the crashes counted was the app being closed from outside, not by itself.',
      'iPad: temperature nominal at the start, fair at the end.',
    ])
    expect(deviceExperienceTables({ ...experience, devices: [ipad] }, 'UTC').devices.rows[0][4]).toBe('iPadOS 27.3')
    const commandOnly = { ...experience.timings![0], timed_out: 1 }
    expect(deviceExperienceTables({ ...experience, timings: [commandOnly] }, 'UTC').commands.rows[0][5]).toBe('not available: command times are summarised only over runs with a UI time: no run settled on a screen (a command-only step)')
  })

  it('keeps the rows with time-outs or no successful time ahead of the slowest ones', () => {
    const row = (more: object) => ({ ...experience.timings![1], failed: 0, ui_p95_ms: 100, ...more })
    expect(slowestTimingRows([row({ ui_p95_ms: 900 }), row({ timed_out: 2, failed: 2 }), row({ ui_p95_ms: undefined, failed: 8 })], 2)).toEqual([1, 2])
  })

  it('states the section\'s notes word for word, its bounds first, and lists the evidence files in a table', () => {
    const notes = deviceExperienceNotes({
      ...experience,
      timings_omitted_runs: 3,
      charts_omitted: 1,
      devices: [{ ...experience.devices[0], parallel_labels: ['Pixel 7'], crashes: 2, crashes_from_metrics: 1, evidence: { videos: 1, screenshots: 0, logs: 0, files: [{ name: 'device_video_a_00001.mp4', kind: 'device_video' }], files_omitted: 2, video_notes: ['no video: the tunnel is gone'] } }, { ...experience.devices[1], evidence: { videos: 0, screenshots: 0, logs: 0, video_notes: ['video lost, clean-up needed on the iPad: the recording was not found on it', '2 screen recordings were taken on it'] } }],
      unattributed_crashes: [{ device_label: 'Pixel 6', not_responding: 2 }],
    })
    expect(notes).toEqual([
      '3 runs of device and step rows past the report\'s 512 are not timed.',
      'Charts are drawn for the first 20 devices to report a UI time in the run; 1 more device has no chart.',
      'The device metrics count 2 not-responding events on Pixel 6 that no step named (found after a last step or between sessions); several devices used it, so no row includes them.',
      `${experience.devices[1].name}: video lost, clean-up needed on the iPad: the recording was not found on it.`,
      'Pixel 8: the VUser\'s parallel branches drove other devices at the same time (Pixel 7); the row\'s counts include their steps.',
      'Pixel 8: no video: the tunnel is gone.',
      'Pixel 8: 1 crash no step named (found after its last step or between sessions) is counted from the device metrics.',
      `${experience.devices[1].name}: 2 screen recordings were taken on it.`,
    ])
    const files = deviceExperienceTables({ ...experience, devices: [{ ...experience.devices[0], evidence: { videos: 1, screenshots: 0, logs: 1, files: [{ name: 'device_video_a_00001.mp4', kind: 'device_video' }, { name: 'device_log_a_00001.txt', kind: 'device_log' }], files_omitted: 2 } }, experience.devices[1]] }, 'UTC').files
    expect(files.caption).toBe('Evidence files')
    expect(files.rows).toEqual([['Pixel 8', 'device_video_a_00001.mp4; device_log_a_00001.txt and 2 more']])
    expect(deviceStatus({ ...experience.devices[0], other_labels: ['Pixel 6'], parallel_labels: ['Pixel 7'] })).toBe('Ran (renewed on another device; parallel branches on other devices)')
  })

  it('draws a stretch with no step as a gap, the VUsers as steps, and labels both ends in the viewer\'s zone', async () => {
    const at = (minute: number) => new Date(Date.UTC(2026, 11, 22, 10, minute)).toISOString()
    const chart = { device: 'Pixel 8', session_key: 'Mobile#0', points: [
      { at: at(0), ui_max_ms: 400, active_vusers: 5 }, { at: at(1), active_vusers: 10 }, { at: at(2), ui_max_ms: 600, active_vusers: 10 }, { at: at(3), ui_max_ms: 500, active_vusers: 2500 },
    ] }
    const host = await mount(<DeviceExperienceChartFigure chart={chart} timeZone="UTC" />)
    const [vusers, ui] = Array.from(host.querySelectorAll('path')).map(path => path.getAttribute('d') ?? '')
    // The UI line restarts after the gap; the point alone before it is a dot.
    expect(ui.split('M').filter(Boolean).map(part => part.includes('L'))).toEqual([false, true])
    expect(host.querySelectorAll('circle')).toHaveLength(1)
    expect(ui).not.toContain(' 162')
    // Each VUsers value holds to the next point, then moves.
    expect(vusers.match(/L/g)?.length).toBe(6)
    const ticks = Array.from(host.querySelectorAll('text')).map(text => [text.textContent, text.getAttribute('text-anchor')])
    expect(ticks).toContainEqual(['2,500 VUsers', 'end'])
    expect(ticks).toContainEqual(['10:00:00 UTC', null])
    expect(ticks).toContainEqual(['10:03:00 UTC', 'end'])
  })

  it('names the zone on the chart as the server\'s device charts and the Devices table do', async () => {
    const chart = { device: 'Pixel 8', session_key: 'Mobile#0', points: [{ at: '2026-12-22T10:00:00Z', ui_max_ms: 400 }, { at: '2026-12-22T10:05:00Z', ui_max_ms: 500 }] }
    const host = await mount(<DeviceExperienceChartFigure chart={chart} timeZone="Europe/Berlin" />)
    const ticks = Array.from(host.querySelectorAll('text')).map(text => text.textContent)
    expect(ticks).toContain('11:00:00 Europe/Berlin')
    expect(ticks).toContain('11:05:00 Europe/Berlin')
  })

  it('keeps the section\'s bound notes, six figures and the slowest timing rows with twenty devices', async () => {
    const at = '2026-12-22T10:00:00Z'
    const devices = Array.from({ length: 20 }, (_, index) => ({ ...experience.devices[0], name: `Device ${index}`, session_key: `Mobile#${index}`, vuser_id: index, other_labels: ['Old'], parallel_labels: ['Branch'], crashes: 1, crashes_from_metrics: 1, evidence: { videos: 1, screenshots: 0, logs: 0, files: [{ name: `device_video_${index}_00001.mp4`, kind: 'device_video' }] } }))
    // 12 steps a device: 240 rows, more than a block's 200.
    const timings = devices.flatMap((device, d) => Array.from({ length: 12 }, (_, s) => ({ device: device.name, session_key: device.session_key, step: `Step ${s}`, count: 1, failed: 0, ui_p50_ms: 100, ui_p90_ms: 100, ui_p95_ms: d * 12 + s, target_unavailable: 'no response-time target applies' })))
    const charts = devices.map(device => ({ device: device.name, session_key: device.session_key, points: [{ at, ui_max_ms: 400, active_vusers: 5 }, { at: '2026-12-22T10:01:00Z', ui_max_ms: 500, active_vusers: 5 }] }))
    const many: RunArchiveDeviceExperience = { devices, timings, charts, devices_omitted: 3, timings_omitted_runs: 7, unattributed_crashes: [{ device_label: 'Pixel 6', crashes: 1 }] }
    const ctx = context({ device_experience: many })
    const host = await mount(<DeviceExperienceStage ctx={ctx} view={{}} />)
    const snapshot = await snapshotDeviceExperience(ctx, host, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(6)
    expect(snapshot.notes).toContain('The card draws the first 6 device charts; 14 more are in the Device experience section.')
    expect(snapshot.notes).toEqual(expect.arrayContaining([expect.stringContaining('3 more are left out.')]))
    expect(snapshot.notes).toContain('7 runs of device and step rows past the report\'s 512 are not timed.')
    expect(snapshot.notes).toContain('Step timings: the 200 slowest by UI P95 are shown; the other 40 of the CSV export\'s 240 rows are left out.')
    expect(snapshot.notes?.some(note => note.includes('left out.') && note.includes('a block holds at most'))).toBe(false)
    // The slowest 200 by P95 (devices 3 to 19), in table order.
    const timingTable = snapshot.tables?.find(table => table.caption === 'Step timings')
    expect(timingTable?.rows).toHaveLength(200)
    expect(timingTable?.rows[0].slice(0, 2)).toEqual(['Device 3', 'Step 4'])
    expect(timingTable?.rows[199].slice(0, 2)).toEqual(['Device 19', 'Step 11'])
    // No resources table (none recorded); the evidence files are a table, not a note a device.
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Devices', 'Device outcomes', 'Step timings', 'Evidence files'])
    expect(snapshot.notes?.some(note => note.startsWith('Evidence files'))).toBe(false)
    expect(snapshot.tables?.find(table => table.caption === 'Evidence files')?.rows).toHaveLength(20)
  })

  it('names Etc/UTC as Etc/UTC, as the server does, in the table and on the chart', async () => {
    expect(deviceExperienceTables(experience, 'Etc/UTC').devices.columns[7]?.label).toBe('Active (Etc/UTC)')
    expect(deviceExperienceTables(experience, '').devices.columns[7]?.label).toBe('Active (UTC)')
    const chart = { device: 'Pixel 8', session_key: 'Mobile#0', points: [{ at: '2026-12-22T10:00:00Z', ui_max_ms: 400 }, { at: '2026-12-22T10:05:00Z', ui_max_ms: 500 }] }
    const host = await mount(<DeviceExperienceChartFigure chart={chart} timeZone="Etc/UTC" />)
    expect(Array.from(host.querySelectorAll('text')).map(text => text.textContent)).toContain('10:00:00 Etc/UTC')
  })

  it('keeps every bound note of the section past 256 devices, with one note for the cut tables', async () => {
    const devices = Array.from({ length: 256 }, (_, index) => ({ ...experience.devices[0], name: `Device ${index}`, session_key: `Mobile#${index}`, vuser_id: index, evidence: { videos: 1, screenshots: 0, logs: 0, files: [{ name: `device_video_${index}_00001.mp4`, kind: 'device_video' }] } }))
    const timings = devices.map(device => ({ device: device.name, session_key: device.session_key, step: 'Open', count: 1, failed: 0, ui_p95_ms: 100 }))
    const charts = devices.slice(0, 20).map(device => ({ device: device.name, session_key: device.session_key, points: [{ at: '2026-12-22T10:00:00Z', ui_max_ms: 400 }, { at: '2026-12-22T10:01:00Z', ui_max_ms: 500 }] }))
    const many: RunArchiveDeviceExperience = { devices, timings, charts, devices_omitted: 44, timings_omitted_runs: 9, charts_omitted: 236, resources_unavailable: 'device metrics were off' }
    const ctx = context({ device_experience: many })
    const host = await mount(<DeviceExperienceStage ctx={ctx} view={{}} />)
    const snapshot = await snapshotDeviceExperience(ctx, host, { capture: fakeCapture })
    expect(snapshot.notes).toEqual(expect.arrayContaining([
      'The first 200 rows are shown in Devices (56 more), Device outcomes (56 more) and Evidence files (56 more); the CSV export lists every row.',
      'Step timings: the 200 slowest by UI P95 are shown; the other 56 of the CSV export\'s 256 rows are left out.',
      'The card draws the first 6 device charts; 14 more are in the Device experience section.',
      expect.stringContaining('44 more are left out.'),
      '9 runs of device and step rows past the report\'s 512 are not timed.',
      'Device resources: not available: device metrics were off.',
      'Charts are drawn for the first 20 devices to report a UI time in the run; 236 more devices have no chart.',
    ]))
  })

  it('folds the charts the report has no room for into one note, keeping the section\'s bound notes', async () => {
    const devices = Array.from({ length: 256 }, (_, index) => ({ ...experience.devices[0], name: `Device ${index}`, session_key: `Mobile#${index}`, vuser_id: index }))
    const timings = devices.map(device => ({ device: device.name, session_key: device.session_key, step: 'Open', count: 1, failed: 0, ui_p95_ms: 100 }))
    const charts = devices.slice(0, 20).map(device => ({ device: device.name, session_key: device.session_key, points: [{ at: '2026-12-22T10:00:00Z', ui_max_ms: 400 }, { at: '2026-12-22T10:01:00Z', ui_max_ms: 500 }] }))
    const many: RunArchiveDeviceExperience = { devices, timings, charts, devices_omitted: 44, timings_omitted_runs: 9, charts_omitted: 236, resources_unavailable: 'device metrics were off' }
    const ctx = context({ device_experience: many })
    const host = await mount(<DeviceExperienceStage ctx={ctx} view={{}} />)
    const snapshot = await snapshotDeviceExperience(ctx, host, { capture: fakeCapture, pixelBudget: 1000 })
    expect(snapshot.figures ?? []).toHaveLength(0)
    expect(snapshot.notes).toEqual(expect.arrayContaining([
      '6 device charts: the report has no room for another figure; left out.',
      expect.stringContaining('44 more are left out.'),
      '9 runs of device and step rows past the report\'s 512 are not timed.',
      'Device resources: not available: device metrics were off.',
      'Charts are drawn for the first 20 devices to report a UI time in the run; 236 more devices have no chart.',
    ]))
    expect(snapshot.notes?.filter(note => note.includes('no room for another figure'))).toHaveLength(1)
  })

  it('says when device VUsers past the report\'s bound also used a device with a crash remainder, as the server', () => {
    expect(deviceExperienceNotes({ ...experience, unattributed_crashes: [{ device_label: 'P7', crashes: 2, with_unlisted: true }] })).toContain(
      'The device metrics count 2 crashes on P7 that no step named (found after a last step or between sessions); device VUsers the report leaves out used it too, so no row includes them.',
    )
  })

  it('draws no chart whose UI time never rose above 0, as the server', async () => {
    const zero = { ...experience, charts: [{ device: 'Pixel 8', session_key: 'Mobile#0', points: [{ at: '2026-12-22T10:00:00Z', ui_max_ms: 0 }, { at: '2026-12-22T10:01:00Z', ui_max_ms: 0 }] }] }
    const host = await mount(<DeviceExperienceStage ctx={context({ device_experience: zero })} view={{}} />)
    expect(host.querySelector('svg')).toBeNull()
    expect(host.querySelector('.rr-device-experience-empty')).not.toBeNull()
  })

  it('is unavailable for a run with no device session', () => {
    expect(deviceExperienceBlock.available(context({}))).toBe(false)
    expect(deviceExperienceBlock.available(context(null))).toBe(false)
    expect(deviceExperienceBlock.available(context({ device_experience: experience }))).toBe(true)
    expect(deviceExperienceBlock.toDefinitionView({})).toBeUndefined()
  })
})
