import { describe, expect, it } from 'vitest'

import type { DeviceEvidenceSession, DeviceSession, DeviceStepRow, MetricsHistoryPoint } from '../../types'
import { deviceSeriesKey } from '../deviceHistorySeries'
import {
  defaultLaneMetricView,
  deviceEventMarks,
  deviceEventOverlays,
  deviceLanes,
  deviceLaneWindow,
  deviceSessionKey,
  expandedIterationsShown,
  groupStepsByIteration,
  laneSamplesEmptyText,
  laneTrackItems,
  laneVideoSegments,
  MAX_DEVICE_EVENT_OVERLAYS,
  MAX_EXPANDED_ITERATION_STEPS,
  networkSegments,
  placeSteps,
  runHasDeviceArea,
  STEP_GROUP_THRESHOLD,
  trackPosition,
  videoSeekForStep,
  withDeviceUiTime,
} from './deviceLaneModel'

const T0 = Date.UTC(2026, 11, 21, 10, 0, 0)
const iso = (ms: number) => new Date(T0 + ms).toISOString()

function row(id: string, startMs: number, extra: Partial<DeviceStepRow> = {}): DeviceStepRow {
  return { event_id: id, name: `Step ${id}`, started_at: iso(startMs), duration_ms: 400, success: true, ...extra }
}

function session(group: string, vuser: number, label?: string, key?: string): DeviceSession {
  return { group, vuser_id: vuser, provider: 'local', device_label: label, session_key: key }
}

describe('runHasDeviceArea', () => {
  it('shows the area for a report with a device session or a run with an Appium group', () => {
    expect(runHasDeviceArea({ groups: [] }, { device_sessions: [session('Mobile', 1, 'Pixel 8')] })).toBe(true)
    expect(runHasDeviceArea({ groups: [{ name: 'Mobile', protocol: 'appium' } as never] }, { device_sessions: [] })).toBe(true)
    expect(runHasDeviceArea({ groups: [] }, { device_sessions_unopened: [{ group: 'Mobile', vuser_id: 0, session_key: '0.TW9iaWxl', steps: 1, failed_steps: 1 }] })).toBe(true)
  })

  it('hides it for a run with no device', () => {
    expect(runHasDeviceArea({ groups: [{ name: 'Load', protocol: 'http' } as never] }, { device_sessions: [] })).toBe(false)
    expect(runHasDeviceArea({ groups: [] }, {})).toBe(false)
    expect(runHasDeviceArea(null, null)).toBe(false)
  })
})

describe('deviceLanes', () => {
  it('orders lanes by device label, keys each session and pairs its recordings', () => {
    const evidence: DeviceEvidenceSession[] = [
      { recording: 'a'.repeat(32), group: 'Mobile', vuser_id: 2 },
      { recording: 'b'.repeat(32), group: 'Mobile', vuser_id: 1 },
    ]
    const lanes = deviceLanes({ groups: [] }, {
      device_sessions: [session('Mobile', 1, 'Pixel 8 · Android 15 · a1b2c3', '1.TW9iaWxl'), session('Mobile', 2, 'Galaxy S24 · Android 14 · d4e5f6')],
    }, evidence)
    expect(lanes.map(lane => lane.label)).toEqual(['Galaxy S24 · Android 14 · d4e5f6', 'Pixel 8 · Android 15 · a1b2c3'])
    expect(lanes[1].sessionKey).toBe('1.TW9iaWxl')
    // A report written before the key was listed gets the server's encoding.
    expect(lanes[0].sessionKey).toBe(deviceSessionKey('Mobile', 2))
    expect(lanes[0].recordings.map(item => item.recording)).toEqual(['a'.repeat(32)])
    expect(lanes[1].recordings.map(item => item.recording)).toEqual(['b'.repeat(32)])
  })

  it('tells two sessions on the same device apart by VUser', () => {
    const lanes = deviceLanes(null, { device_sessions: [session('Mobile', 2, 'Pixel 8'), session('Mobile', 1, 'Pixel 8')] })
    expect(lanes.map(lane => lane.label)).toEqual(['Pixel 8 · VUser 1', 'Pixel 8 · VUser 2'])
  })

  it('gives an Appium group with no session record an empty lane with a neutral reason', () => {
    const lanes = deviceLanes({ groups: [{ name: 'Mobile', protocol: 'appium' }, { name: 'Tablet', protocol: 'appium' }, { name: 'Load', protocol: 'http' }] as never }, {
      device_sessions: [session('Mobile', 1, 'Pixel 8')],
    })
    expect(lanes.map(lane => [lane.label, Boolean(lane.emptyReason), lane.sessionKey === undefined])).toEqual([
      ['Pixel 8', false, false],
      ['Tablet', true, true],
    ])
    expect(lanes[1].emptyReason).toBe('No device session record in this group. Its VUsers may not have started, or their sessions did not open. If a session failed to open, the generator log gives a short reason.')
  })

  it('says a group may be among the sessions the report leaves out, not that none started', () => {
    const report = { device_sessions: [session('Mobile', 1, 'Pixel 8')], device_sessions_omitted: 3, device_sessions_stale: 1 }
    const lanes = deviceLanes({ groups: [{ name: 'Mobile', protocol: 'appium' }, { name: 'Tablet', protocol: 'appium' }] as never }, report)
    expect(lanes[1].emptyReason).toMatch(/^No device session of this group is listed in this report/)
    // Stale records alone leave no session out.
    const staleOnly = deviceLanes({ groups: [{ name: 'Tablet', protocol: 'appium' }] as never }, { ...report, device_sessions_omitted: 1 })
    expect(staleOnly[1].emptyReason).toMatch(/^No device session record in this group/)
  })

  it('gives each VUser with no session record its own lane with its first error, in place of the group fallback', () => {
    const lanes = deviceLanes({ groups: [{ name: 'Mobile', protocol: 'appium' }, { name: 'Tablet', protocol: 'appium' }] as never }, {
      device_sessions: [session('Mobile', 1, 'Pixel 8')],
      device_sessions_unopened: [
        { group: 'Tablet', vuser_id: 4294967294, session_key: '4294967294.VGFibGV0', failure_reason: 'session lost: could not create the appium session', steps: 3, failed_steps: 3 },
        { group: 'Phone', vuser_id: 0, session_key: '0.UGhvbmU', failure_reason: 'start the appium session: no device available', steps: 1, failed_steps: 1 },
      ],
    })
    expect(lanes.map(lane => [lane.label, lane.sessionKey, Boolean(lane.emptyReason)])).toEqual([
      ['Pixel 8', deviceSessionKey('Mobile', 1), false],
      ['Phone · VUser 0', '0.UGhvbmU', true],
      ['Tablet · VUser 4294967294', '4294967294.VGFibGV0', true],
    ])
    expect(lanes[1].emptyReason).toBe('No device session record for this VUser. Its one step failed. First error: start the appium session: no device available')
    expect(lanes[2].emptyReason).toBe('No device session record for this VUser. 3 of 3 steps failed. First error: session lost: could not create the appium session')
    // Tablet has a lane per VUser: no group-wide fallback.
    expect(lanes.some(lane => lane.emptyReason?.startsWith('No device session record in this group'))).toBe(false)
  })

  it('names a listed device whose session never opened by its place in the list', () => {
    const unopened = (vuser: number, selector: object) => ({ group: 'Phones', vuser_id: vuser, session_key: `${vuser}.UGhvbmVz`, steps: 1, failed_steps: 1, device_selector: selector }) as never
    const lanes = deviceLanes({ groups: [{ name: 'Phones', protocol: 'appium' }] as never }, {
      device_sessions_unopened: [
        unopened(1, { index: 2, count: 4, name: 'Galaxy S24', platform: 'Android', platform_version: '14' }),
        unopened(2, { index: 3, count: 4, platform_version: '17' }),
        unopened(3, { index: 4, count: 4 }),
      ],
    })
    expect(lanes.map(lane => lane.label)).toEqual(['Phones, device 2 (Galaxy S24, Android 14)', 'Phones, device 3 (OS 17)', 'Phones, device 4'])
  })

  it('names the session of a shared init and teardown, which is no VUser', () => {
    const lanes = deviceLanes({ groups: [{ name: 'Mobile', protocol: 'appium' }] as never }, {
      device_sessions: [session('Mobile', 1, 'Pixel 8'), session('Mobile', -1, 'Pixel 8')],
      device_sessions_unopened: [{ group: 'Tablet', vuser_id: -1, session_key: '-1.VGFibGV0', failure_reason: 'no device available', steps: 1, failed_steps: 1 }],
    })
    // The unopened one is named as the server names it (TestSharedInitIsNamedInReports).
    expect(lanes.map(lane => lane.label)).toEqual(['Pixel 8 · shared init/teardown', 'Pixel 8 · VUser 1', 'Tablet, shared init'])
    expect(lanes[2].emptyReason).toBe('No device session record for the group’s shared init. Its one step failed. First error: no device available')
  })

  it('keeps lane labels unique: by VUser, then by group', () => {
    const lanes = deviceLanes(null, { device_sessions: [session('Mobile', 1, 'Pixel 8'), session('Tablet', 1, 'Pixel 8'), session('Mobile', 2, 'Pixel 8')] })
    const labels = lanes.map(lane => lane.label)
    expect(new Set(labels).size).toBe(3)
    expect(labels).toEqual(['Pixel 8 · VUser 1 · Mobile', 'Pixel 8 · VUser 2', 'Pixel 8 · VUser 1 · Tablet'])
  })
})

describe('deviceSessionKey', () => {
  it('matches the server encoding: VUser, a dot and the group in unpadded base64url', () => {
    expect(deviceSessionKey('Mobile', 1)).toBe('1.TW9iaWxl')
    expect(deviceSessionKey('Mobile/✓?', 12)).toBe('12.TW9iaWxlL-Kckz8')
  })
})

describe('step placement', () => {
  it('places each step at its start with its UI time as its length, and colours it by outcome', () => {
    const steps = placeSteps([
      row('b', 2000, { ui_ms: 820, success: false }),
      row('a', 0, { ui_ms: 1200 }),
      row('c', 4000, { success: false, has_crash: true }),
      row('bad', 0, { started_at: 'not a time' }),
    ])
    expect(steps.map(step => [step.row.event_id, step.start - T0, step.end - T0, step.outcome])).toEqual([
      ['a', 0, 1200, 'passed'],
      ['b', 2000, 2820, 'failed'],
      // No UI time: the step's recorded time.
      ['c', 4000, 4400, 'crashed'],
    ])
  })

  it('starts a bar timed from its command at the command: after the element lookup or launch preparation', () => {
    const steps = placeSteps([
      row('tap', 0, { ui_ms: 500, sent_offset_ms: 3000 }),
      row('launch', 10_000, { duration_ms: 900, sent_offset_ms: 2000, launch: { mode: 'cold' } }),
      // Not timed: its recorded time is its command's.
      row('already there', 15_000, { duration_ms: 400, sent_offset_ms: 900, settle: 'ready', ready_before_tap: true }),
      // Its recorded time is the whole step: it stays at the step's start.
      row('unsettled', 20_000, { duration_ms: 700, sent_offset_ms: 400, settle: 'none' }),
      // An older archive names no offset.
      row('old', 30_000, { ui_ms: 200 }),
      // A failed launch is timed from its start command: its duration
      // counts from the offset.
      row('failed-launch', 40_000, { success: false, duration_ms: 600, sent_offset_ms: 1500, launch: { mode: 'cold' } }),
      // A launch that crashed keeps its offset too.
      row('crashed-launch', 50_000, { success: false, duration_ms: 300, sent_offset_ms: 700, has_crash: true, crash: { kind: 'app_crash' }, launch: { mode: 'warm' } }),
    ])
    expect(steps.map(step => [step.row.event_id, step.start - T0, step.end - T0, step.outcome])).toEqual([
      ['tap', 3000, 3500, 'passed'],
      ['launch', 12_000, 12_900, 'passed'],
      ['already there', 15_900, 16_300, 'passed'],
      ['unsettled', 20_000, 20_700, 'passed'],
      ['old', 30_000, 30_200, 'passed'],
      ['failed-launch', 41_500, 42_100, 'failed'],
      ['crashed-launch', 50_700, 51_000, 'crashed'],
    ])
  })

  it('leaves out a step with no time, including the zero time', () => {
    const steps = placeSteps([row('zero', 0, { started_at: '0001-01-01T00:00:00Z' }), row('none', 0, { started_at: undefined }), row('ok', 100)])
    expect(steps.map(step => step.row.event_id)).toEqual(['ok'])
    expect(videoSeekForStep(row('zero', 0, { started_at: '0001-01-01T00:00:00Z' }), [{ recording: 'r', artifacts: [{ name: 'v.mp4', kind: 'device_video', sequence: 1, bytes: 1, started_at: '0001-01-01T00:00:00Z', ended_at: iso(0) }] }])).toBeUndefined()
  })

  it('puts a step where its time falls inside the window', () => {
    expect(trackPosition(T0 + 2500, T0 + 5000, T0, T0 + 10_000)).toEqual({ left: 25, width: 25 })
    expect(trackPosition(T0 - 1000, T0 + 1000, T0, T0 + 10_000)).toEqual({ left: 0, width: 10 })
  })
})

describe('iteration grouping', () => {
  const many = Array.from({ length: STEP_GROUP_THRESHOLD + 30 }, (_, index) => row(`s${index}`, index * 100, { iteration: Math.floor(index / 10) + 1, success: index !== 15 }))
  const placed = placeSteps(many)

  it('draws every step when there are few', () => {
    const items = laneTrackItems(placed.slice(0, 20), T0, T0 + 100_000)
    expect(items).toHaveLength(20)
    expect(items.every(item => item.kind === 'step')).toBe(true)
  })

  it('groups thousands of steps by iteration and expands one on demand', () => {
    const blocks = groupStepsByIteration(placed)
    expect(blocks).toHaveLength(Math.ceil(many.length / 10))
    expect(blocks[1]).toMatchObject({ iteration: 2, failed: 1 })
    expect(blocks[1].steps).toHaveLength(10)

    const grouped = laneTrackItems(placed, T0, T0 + 1_000_000)
    expect(grouped.every(item => item.kind === 'iteration')).toBe(true)
    const expanded = laneTrackItems(placed, T0, T0 + 1_000_000, new Set([2]))
    expect(expanded.filter(item => item.kind === 'step')).toHaveLength(10)
    expect(expanded).toHaveLength(grouped.length - 1 + 10)
  })

  it('keeps steps from the first sample\u2019s interval, which starts before the sample', () => {
    const early = placeSteps([row('a', 1000), row('b', 6000)])
    expect(laneTrackItems(early, T0 + 5000, T0 + 20_000).length).toBe(1)
    expect(laneTrackItems(early, T0 + 5000, T0 + 20_000, new Set(), 5000).length).toBe(2)
  })

  it('draws at most the first steps of a huge expanded iteration and says so', () => {
    const huge = placeSteps(Array.from({ length: MAX_EXPANDED_ITERATION_STEPS + 40 }, (_, index) => row(`h${index}`, index * 10, { iteration: 1 })))
    const items = laneTrackItems(huge, T0, T0 + 1_000_000, new Set([1]))
    expect(items.filter(item => item.kind === 'step')).toHaveLength(MAX_EXPANDED_ITERATION_STEPS)
    expect(items.filter(item => item.kind === 'capped')).toEqual([{ kind: 'capped', iteration: 1, shown: MAX_EXPANDED_ITERATION_STEPS, total: MAX_EXPANDED_ITERATION_STEPS + 40 }])
  })

  it('draws each step again once the window is zoomed to few', () => {
    expect(laneTrackItems(placed, T0, T0 + 2_000).every(item => item.kind === 'step')).toBe(true)
  })

  it('offers to group an expanded iteration again only while the track groups and the iteration is in view', () => {
    expect(expandedIterationsShown(placed, T0, T0 + 1_000_000, new Set([3, 2]))).toEqual([2, 3])
    // Zoomed to few steps: every step is drawn anyway.
    expect(expandedIterationsShown(placed, T0, T0 + 2_000, new Set([1]))).toEqual([])
    // An expanded iteration outside the window.
    expect(expandedIterationsShown(placed, T0, T0 + 1_000_000, new Set([999]))).toEqual([])
    expect(expandedIterationsShown(placed, T0, T0 + 1_000_000, new Set())).toEqual([])
  })
})

describe('device events', () => {
  const steps = placeSteps([
    row('launch', 0, { launch: { mode: 'cold', launch_ms: 812 } }),
    row('crash', 1000, { success: false, has_crash: true, crash: { kind: 'app_crash' }, ui_ms: 300 }),
    row('anr', 3000, { success: false, has_crash: true, crash: { kind: 'app_not_responding' } }),
    row('fine', 5000),
  ])

  it('marks launches at the step start and crashes at its end', () => {
    expect(deviceEventMarks(steps).map(mark => [mark.kind, mark.at - T0])).toEqual([
      ['launch', 0],
      ['crash', 1300],
      ['not_responding', 3400],
    ])
    expect(deviceEventMarks(steps)[0].label).toBe('Cold launch 812 ms')
  })

  it('tells a freeze from a crash by the error when the response left the excerpt out', () => {
    const bare = placeSteps([
      row('anr', 0, { success: false, has_crash: true, error: 'app_not_responding: com.example.shop stopped responding' }),
      row('crash', 1000, { success: false, has_crash: true, error: 'app_crash: com.example.shop crashed' }),
      row('behind', 2000, { background_crash: 'app_not_responding' }),
      // An imported run has APEX's short reasons in place of the full errors.
      row('anr2', 3000, { success: false, has_crash: true, error: 'the app stopped responding' }),
      row('crash2', 4000, { success: false, has_crash: true, error: 'the app crashed or stopped' }),
    ])
    expect(deviceEventMarks(bare).map(mark => [mark.kind, mark.label])).toEqual([
      ['not_responding', 'App not responding · Step anr'],
      ['crash', 'App crash · Step crash'],
      ['not_responding', 'App not responding (background app) · Step behind'],
      ['not_responding', 'App not responding · Step anr2'],
      ['crash', 'App crash · Step crash2'],
    ])
  })

  it('turns them into device_event overlays that point back at the step, crashes kept first under the cap', () => {
    const overlays = deviceEventOverlays([{ lane: { id: 'lane', label: 'Pixel 8' }, marks: deviceEventMarks(steps) }])
    expect(overlays.map(item => [item.kind, item.tone, item.ref])).toEqual([
      ['device_event', 'accent', 'device-step:lane\u0000launch'],
      ['device_event', 'danger', 'device-step:lane\u0000crash'],
      ['device_event', 'warning', 'device-step:lane\u0000anr'],
    ])
    const launches = placeSteps(Array.from({ length: MAX_DEVICE_EVENT_OVERLAYS + 5 }, (_, index) => row(`l${index}`, index * 10, { launch: { mode: 'warm' } })))
    const capped = deviceEventOverlays([{ lane: { id: 'lane', label: 'Pixel 8' }, marks: [...deviceEventMarks(launches), ...deviceEventMarks(steps)] }])
    expect(capped).toHaveLength(MAX_DEVICE_EVENT_OVERLAYS)
    expect(capped.some(item => item.tone === 'danger')).toBe(true)
  })
})

describe('network strip', () => {
  it('merges consecutive steps under one profile and is empty when none names one', () => {
    const steps = placeSteps([row('a', 0, { network_profile: '3g' }), row('b', 500, { network_profile: '3g' }), row('c', 1000), row('d', 1500, { network_profile: 'lte' })])
    expect(networkSegments(steps).map(segment => [segment.profile, segment.start - T0, segment.end - T0])).toEqual([
      ['3g', 0, 900],
      ['none', 1000, 1400],
      ['lte', 1500, 1900],
    ])
    expect(networkSegments(placeSteps([row('a', 0)]))).toEqual([])
  })
})

describe('video seek', () => {
  const recording = 'c'.repeat(32)
  const recordings: DeviceEvidenceSession[] = [{
    recording,
    group: 'Mobile',
    vuser_id: 1,
    artifacts: [
      { name: `${recording}-1.mp4`, kind: 'device_video', sequence: 1, bytes: 10, started_at: iso(0), ended_at: iso(60_000), index: [{ step: 1, offset_ms: 1500 }, { step: 2, offset_ms: 4200, failed: true }] },
      { name: `${recording}-2.mp4`, kind: 'device_video', sequence: 2, bytes: 10, started_at: iso(60_000), ended_at: iso(120_000), index_approximate: true, index_error_ms: 900, index: [{ step: 3, offset_ms: 2000 }] },
      { name: `${recording}-shot.png`, kind: 'device_screenshot', sequence: 3, bytes: 10 },
    ],
  }]

  it('seeks to the step’s own index entry when the step names its recording and order', () => {
    expect(videoSeekForStep(row('a', 1000, { recording, step: 2 }), recordings)).toEqual({ artifact: `${recording}-1.mp4`, offsetSeconds: 4.2, approximate: false, errorMs: undefined, byTime: false })
    expect(videoSeekForStep(row('b', 61_000, { recording, step: 3 }), recordings)).toMatchObject({ artifact: `${recording}-2.mp4`, offsetSeconds: 2, approximate: true, errorMs: 900 })
  })

  it('orders segments by when they were recorded, so a renewed session’s recording follows the one before it', () => {
    const first = 'a'.repeat(32)
    const renewed = 'b'.repeat(32)
    const segments = laneVideoSegments({ recordings: [
      { recording: renewed, artifacts: [{ name: 'renewed-1.mp4', kind: 'device_video', sequence: 1, bytes: 1, started_at: iso(120_000), ended_at: iso(180_000) }] },
      { recording: first, artifacts: [
        { name: 'first-2.mp4', kind: 'device_video', sequence: 2, bytes: 1, started_at: iso(60_000), ended_at: iso(120_000) },
        { name: 'first-1.mp4', kind: 'device_video', sequence: 1, bytes: 1, started_at: iso(0), ended_at: iso(60_000) },
      ] },
    ] })
    expect(segments.map(segment => segment.name)).toEqual(['first-1.mp4', 'first-2.mp4', 'renewed-1.mp4'])
  })

  it('falls back to the step’s start inside a segment, and says it is approximate', () => {
    expect(videoSeekForStep(row('c', 75_000), recordings)).toMatchObject({ artifact: `${recording}-2.mp4`, offsetSeconds: 15, approximate: true, byTime: true })
    expect(videoSeekForStep(row('d', 500_000), recordings)).toBeUndefined()
    expect(videoSeekForStep(row('e', 1000), [])).toBeUndefined()
  })
})

describe('device UI time on the timeline', () => {
  it('adds each device’s mean UI time per interval to the point that closes it', () => {
    const points = [5000, 10_000, 15_000].map(ms => ({ time: String(ms), timestampMs: T0 + ms }) as MetricsHistoryPoint)
    const steps = placeSteps([row('a', 1000, { ui_ms: 400 }), row('b', 2000, { ui_ms: 600 }), row('c', 12_000, { ui_ms: 900 }), row('d', 13_000)])
    const out = withDeviceUiTime(points, [{ label: 'Pixel 8', steps }])
    const key = deviceSeriesKey('ui_ms', 'Pixel 8')
    expect(out.map(point => point[key])).toEqual([500, undefined, 900])
    expect(withDeviceUiTime(points, [{ label: 'Pixel 8', steps: [] }])).toBe(points)
  })

  it('counts a step in the interval its command was sent in', () => {
    const points = [5000, 10_000].map(ms => ({ time: String(ms), timestampMs: T0 + ms }) as MetricsHistoryPoint)
    // Started at 4.5 s; its element showed and the tap went out at 6 s.
    const out = withDeviceUiTime(points, [{ label: 'Pixel 8', steps: placeSteps([row('a', 4500, { ui_ms: 300, sent_offset_ms: 1500 })]) }])
    expect(out.map(point => point[deviceSeriesKey('ui_ms', 'Pixel 8')])).toEqual([undefined, 300])
  })
})

describe('lane sample notes', () => {
  const points = [{ time: '1', timestampMs: T0, [deviceSeriesKey('skipped_ticks', 'Pixel 8')]: 2 }, { time: '2', timestampMs: T0 + 5000, [deviceSeriesKey('skipped_ticks', 'Pixel 8')]: 3 }] as unknown as MetricsHistoryPoint[]

  it('names each view’s samples in sentence case', () => {
    expect(laneSamplesEmptyText('cpu_memory', [], 'Pixel 8')).toBe('No CPU and memory samples for this device in this window.')
    expect(laneSamplesEmptyText('battery', [], 'Pixel 8')).toBe('No battery samples for this device in this window.')
    expect(laneSamplesEmptyText('frames', [], 'Pixel 8')).toBe('No frame samples for this device in this window.')
  })

  it('says the device was busy with steps when its sampling ticks were skipped', () => {
    expect(laneSamplesEmptyText('cpu_memory', points, 'Pixel 8')).toBe('No CPU and memory samples in this window: the device was busy with steps (5 sampling ticks skipped).')
    expect(laneSamplesEmptyText('cpu_memory', points, 'Galaxy S24')).toBe('No CPU and memory samples for this device in this window.')
  })

  it('does not blame busy steps for a missing battery or frame source when CPU or memory was sampled', () => {
    const sampled = [...points, { time: '3', timestampMs: T0 + 10_000, [deviceSeriesKey('cpu_pct', 'Pixel 8')]: 12 }] as unknown as MetricsHistoryPoint[]
    expect(laneSamplesEmptyText('battery', sampled, 'Pixel 8')).toBe('No battery samples for this device in this window.')
    expect(laneSamplesEmptyText('frames', sampled, 'Pixel 8')).toBe('No frame samples for this device in this window.')
    expect(laneSamplesEmptyText('battery', points, 'Pixel 8')).toBe('No battery samples in this window: the device was busy with steps (5 sampling ticks skipped).')
  })
})

describe('an iPad’s lane metrics', () => {
  const none = 'APEX has no source for it on iOS'
  const noLevel = 'mobile: batteryInfo: the device reports no battery level'
  const ipad = { platform: 'iOS', device_label: 'iPad', metric_sources: { cpu_pct: { unavailable: none }, mem_pss_mb: { unavailable: none }, battery_pct: { source: 'mobile: batteryInfo' }, battery_temp_c: { unavailable: none }, frame_p90_ms: { unavailable: none }, janky_frames_pct: { unavailable: none } } } as unknown as DeviceSession
  const phone = { platform: 'Android', device_label: 'Pixel 8' } as unknown as DeviceSession
  const lane = (session: DeviceSession) => ({ label: session.device_label!, session })
  const skipped = [{ time: '1', timestampMs: T0, [deviceSeriesKey('skipped_ticks', 'iPad')]: 12 }] as unknown as MetricsHistoryPoint[]

  it('gives the source’s own reason, not busy steps, for a metric an iPad has no source for', () => {
    expect(laneSamplesEmptyText('cpu_memory', skipped, 'iPad', ipad)).toBe(`No CPU and memory samples: ${none}.`)
    expect(laneSamplesEmptyText('battery', skipped, 'iPad', ipad)).toBe('No battery samples in this window: the device was busy with steps (12 sampling ticks skipped).')
    // A simulator: no level and no temperature, each with its own reason.
    expect(laneSamplesEmptyText('battery', [], 'iPad', { platform: 'iOS', metric_sources: { battery_pct: { unavailable: noLevel }, battery_temp_c: { unavailable: none } } })).toBe(`No battery samples. Battery: ${noLevel}. Battery temperature: ${none}.`)
    // An Android session keeps its text, and so does a session with no sources recorded.
    expect(laneSamplesEmptyText('cpu_memory', skipped, 'iPad', { ...ipad, platform: 'Android' })).toContain('the device was busy with steps')
    expect(laneSamplesEmptyText('cpu_memory', [], 'iPad', { platform: 'iOS' })).toBe('No CPU and memory samples for this device in this window.')
  })

  it('opens an iPad run on battery, or the first view with samples', () => {
    const sample = (metric: 'cpu_pct' | 'battery_pct', label: string) => [{ time: '1', timestampMs: T0, [deviceSeriesKey(metric, label)]: 50 }] as unknown as MetricsHistoryPoint[]
    expect(defaultLaneMetricView([lane(ipad)], [])).toBe('battery')
    expect(defaultLaneMetricView([lane(ipad)], sample('battery_pct', 'iPad'))).toBe('battery')
    expect(defaultLaneMetricView([lane(phone)], [])).toBe('cpu_memory')
    expect(defaultLaneMetricView([lane(phone)], sample('battery_pct', 'Pixel 8'))).toBe('cpu_memory')
    expect(defaultLaneMetricView([lane(phone), lane(ipad)], sample('cpu_pct', 'Pixel 8'))).toBe('cpu_memory')
    expect(defaultLaneMetricView([], [])).toBe('cpu_memory')
  })
})

describe('lane window', () => {
  const points = [0, 5000, 10_000, 15_000, 20_000].map(ms => ({ time: String(ms), timestampMs: T0 + ms }) as MetricsHistoryPoint)

  it('spans the whole history unless the timeline is zoomed', () => {
    expect(deviceLaneWindow(points, undefined, undefined, T0)).toEqual({ from: T0, to: T0 + 20_000, startIndex: 0, endIndex: 4, lead: 5000 })
    const zoomed = deviceLaneWindow(points, 5000, 15_000, T0)!
    expect([zoomed.from - T0, zoomed.to - T0]).toEqual([5000, 15_000])
    expect(deviceLaneWindow([], undefined, undefined, T0)).toBeNull()
  })
})

describe('steps left in doubt, the UI time graph and a retried step', () => {
  it('draws a step whose screen came at an unknown time from the command, unless it waited for no screen', () => {
    const [doubt, none] = placeSteps([
      row('doubt', 0, { transition: 'not_timed', settle: 'ready', sent_offset_ms: 3000 }),
      row('none', 10_000, { transition: 'not_timed', settle: 'none', sent_offset_ms: 3000 }),
    ])
    expect(doubt.start - T0).toBe(3000)
    expect(none.start - T0).toBe(10_000)
  })

  it('leaves failed steps and uncounted launches out of the UI time, as the tables do', () => {
    const points = [5000, 10_000].map(ms => ({ time: String(ms), timestampMs: T0 + ms })) as MetricsHistoryPoint[]
    const steps = placeSteps([
      row('a', 1000, { ui_ms: 400 }),
      row('crashed', 2000, { ui_ms: 9000, success: false, has_crash: true }),
      row('uncounted', 3000, { ui_ms: 9000, launch: { mode: 'warm' } }),
      row('launch', 4000, { ui_ms: 9000, launch: { mode: 'cold', launch_ms: 800 } }),
    ])
    expect(withDeviceUiTime(points, [{ label: 'iPad', steps }])[0][deviceSeriesKey('ui_ms', 'iPad')]).toBe(600)
  })

  it('plays a step that is in two clips from the later one', () => {
    const clip = (sequence: number, offset: number) => ({ name: `v${sequence}.mp4`, kind: 'device_video', sequence, bytes: 1, started_at: iso(sequence * 60_000), index: [{ step: 2, offset_ms: offset }] })
    expect(videoSeekForStep(row('a', 1000, { recording: 'r', step: 2 }), [{ recording: 'r', artifacts: [clip(1, 50_000), clip(2, 900)] }])).toMatchObject({ artifact: 'v2.mp4', offsetSeconds: 0.9 })
  })
})
