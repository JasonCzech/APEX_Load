import { appBuildText } from '../../deviceAppText'
import { plainUnopenedReason } from '../../deviceExperience/deviceAnswerModel'
import { deviceModelText, deviceOSText, deviceWindowText } from '../../deviceConditions'
import { deviceOmissionReasonText } from '../../deviceOmissionText'
import type { FigureLegendItem } from './captureFigure'
import type { DeviceExperienceDevice, DeviceExperienceEvidence, DeviceExperienceResource, DeviceExperienceTiming, DeviceExperienceValue, RunArchiveDeviceExperience, RunArchiveReport } from '../../../types'
import { deviceExperienceReportAvailable } from './availability'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotColumn, type SnapshotFigure, type SnapshotTable } from './types'

/**
 * The Device experience card (card.device_experience, MP7.1): each device
 * observer's session as the server's device_experience section states it,
 * table for table and cell for cell (its tables are the section's CSV rows),
 * with each device's UI time against the active VUsers drawn on the stage.
 * It has no view: the card covers the whole run.
 */
export type DeviceExperienceBlockView = Record<string, never>

const MISSING = '—'

/** The server's bounds, as its notes name them (report_device_experience.go). */
const MAX_TIMINGS = 512
const MAX_CHARTS = 20

/**
 * Timing rows the card keeps past REPORT_LIMITS.tableRows, as the section
 * prints them: those with time-outs, or failures and no time, first (their
 * slowest runs are in no percentile), then the slowest by UI P95.
 */
export function slowestTimingRows(timings: readonly DeviceExperienceTiming[], keep: number): number[] {
  const order = timings.map((_, index) => index)
  const p95 = (index: number) => typeof timings[index].ui_p95_ms === 'number' ? timings[index].ui_p95_ms! : Number.NEGATIVE_INFINITY
  // Array.prototype.sort is stable: equal P95s keep table order.
  const troubled = (index: number) => {
    const timing = timings[index]
    return (timing.timed_out ?? 0) > 0 || (timing.ui_p95_ms === undefined && timing.failed > 0) ? Math.max(timing.failed, timing.timed_out ?? 0) : 0
  }
  return order.sort((a, b) => troubled(b) - troubled(a) || p95(b) - p95(a) || 0).slice(0, keep).sort((a, b) => a - b)
}

export function deviceExperience(report: RunArchiveReport | null | undefined): RunArchiveDeviceExperience | undefined {
  return report?.device_experience ?? undefined
}

/** A value with no source and why, as every export states it. */
export function notAvailable(reason: string | undefined): string {
  const text = (reason ?? '').trim()
  return text ? `not available: ${text}` : 'not available'
}

function count(value: number): string {
  return value.toLocaleString('en-US')
}

function countNoun(n: number, singular: string, plural: string): string {
  return n === 1 ? `1 ${singular}` : `${count(n)} ${plural}`
}

/**
 * A number with fixed decimals, rounded as the server's Go formatting
 * rounds: to nearest, an exact half to even (toFixed rounds it up), with the
 * thousands grouped.
 */
export function evenFixed(value: number, decimals: number): string {
  if (!Number.isFinite(value)) return MISSING
  const magnitude = Math.abs(value)
  let text = magnitude.toFixed(decimals)
  // The exact binary value, far enough to see whether it is a tie.
  const exact = magnitude.toFixed(Math.min(100, decimals + 30))
  const point = exact.indexOf('.')
  const tail = exact.slice(point + 1 + decimals)
  if (/^50*$/.test(tail)) {
    const kept = exact.slice(0, point + 1 + decimals).replace(/\.$/, '')
    if (Number(kept[kept.length - 1]) % 2 === 0) text = kept
  }
  const [whole, fraction] = text.split('.')
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  const sign = value < 0 && Number(text) !== 0 ? '-' : ''
  return sign + (fraction === undefined ? grouped : `${grouped}.${fraction}`)
}

/** A latency as the server prints it in a "(ms)" column: one decimal below 100 ms, whole and grouped above. */
export function msValue(value: number): string {
  if (!Number.isFinite(value)) return MISSING
  return evenFixed(value, value < 100 ? 1 : 0)
}

function fixed(value: number, decimals: number): string {
  return evenFixed(value, decimals)
}

function kindText(kind: string, n: number): string {
  switch (kind) {
    case 'device_video': return countNoun(n, 'video', 'videos')
    case 'device_screenshot': return countNoun(n, 'screenshot', 'screenshots')
    case 'device_log': return countNoun(n, 'device log', 'device logs')
  }
  const words = kind.replace(/_/g, ' ')
  return countNoun(n, words, words)
}

export function evidenceText(evidence: DeviceExperienceEvidence): string {
  const omitted = evidence.omitted ?? []
  if (evidence.unavailable && evidence.videos + evidence.screenshots + evidence.logs === 0 && omitted.length === 0) return notAvailable(evidence.unavailable)
  let text = [kindText('device_video', evidence.videos), kindText('device_screenshot', evidence.screenshots), kindText('device_log', evidence.logs)].join(', ')
  if (omitted.length) text += `; left out: ${omitted.map(item => `${kindText(item.kind, item.count)} (${deviceOmissionReasonText(item.reason)})`).join(', ')}`
  return text
}

export function deviceStatus(device: DeviceExperienceDevice): string {
  if (!device.started) {
    // The report and its exports leave the page: only APEX's own words, never the driver's (it can name the device).
    return `Never started: ${plainUnopenedReason(device) || 'the session did not open; no error was recorded'}`
  }
  const also: string[] = []
  if (device.other_labels?.length) also.push('renewed on another device')
  if (device.parallel_labels?.length) also.push('parallel branches on other devices')
  return also.length ? `Ran (${also.join('; ')})` : 'Ran'
}

function crashText(crashes = 0, notResponding = 0): string {
  const parts: string[] = []
  if (crashes > 0) parts.push(countNoun(crashes, 'crash', 'crashes'))
  if (notResponding > 0) parts.push(countNoun(notResponding, 'not-responding event', 'not-responding events'))
  return parts.join(' and ')
}

function identity(device: DeviceExperienceDevice, value: string | undefined, reason: string): string {
  if (!device.started) return MISSING
  return (value ?? '').trim() ? value! : notAvailable(reason)
}

const APP_SOURCES: Record<string, string> = { provider: 'from the provider', device: 'read from the device', declared: 'declared in the script' }

/** The app build a device opened and where its version came from. */
function appText(device: DeviceExperienceDevice): string {
  const build = appBuildText(device.app_version, device.app_build)
  const source = APP_SOURCES[device.app_source ?? '']
  const text = build ? `${build}${source ? `, ${source}` : ''}` : notAvailable(device.app_build_unavailable)
  return `${device.app_id ?? ''} ${text}`.trim()
}

/**
 * The zone a time column names: the IANA zone as given (Etc/UTC stays
 * Etc/UTC, as the server names it), or UTC when there is none.
 */
export function zoneName(timeZone: string | undefined): string {
  return timeZone?.trim() || 'UTC'
}

function clock(value: string, timeZone: string): string {
  return new Intl.DateTimeFormat('en-GB', { timeZone: zoneName(timeZone), hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' }).format(new Date(value))
}

function launchText(timing: DeviceExperienceTiming): string {
  const parts: string[] = []
  if ((timing.launch_cold ?? 0) > 0) parts.push(`cold ${count(timing.launch_cold!)}`)
  if ((timing.launch_warm ?? 0) > 0) parts.push(`warm ${count(timing.launch_warm!)}`)
  return parts.length ? parts.join(', ') : MISSING
}

const SOURCE_LABELS: Record<string, string> = { cpu_pct: 'CPU', mem_pss_mb: 'Memory', battery_pct: 'Battery', janky_frames_pct: 'Janky frames' }

function sourcesText(resource: DeviceExperienceResource): string {
  if (!resource.sources?.length) return notAvailable('the sources were not recorded')
  return resource.sources.map(source => {
    const label = SOURCE_LABELS[source.metric] ?? source.metric
    if (source.unavailable) return `${label}: ${notAvailable(source.unavailable)}`
    if (source.scope) return `${label}: ${source.source ?? ''} (${source.scope})`
    return `${label}: ${source.source ?? ''}`
  }).join('; ')
}

function valueText(value: DeviceExperienceValue | undefined, decimals: number): string {
  return typeof value?.value === 'number' ? fixed(value.value, decimals) : notAvailable(value?.unavailable)
}

const columns = (labels: readonly string[], numeric: readonly boolean[]): SnapshotColumn[] => labels.map((label, index) => ({ label, ...(numeric[index] ? { numeric: true } : {}) }))

/**
 * Why a timing row has no command time: every run failed, or the step's runs
 * had no UI time (command times are summarised over those only), else none was
 * recorded.
 */
export function noCommandTimeReason(timing: DeviceExperienceTiming): string | undefined {
  if (typeof timing.ui_p50_ms === 'number') return 'no command time was recorded'
  if (timing.count === timing.failed) return timing.ui_unavailable
  return `command times are summarised only over runs with a UI time: ${timing.ui_unavailable ?? ''}`
}

/** The section's tables as text, in the viewer's zone. */
export function deviceExperienceTables(experience: RunArchiveDeviceExperience, timeZone: string) {
  const devices = experience.devices ?? []
  // An iOS session records its window: a column of its own when the run has any.
  const hasWindow = devices.some(device => deviceWindowText(device))
  const deviceRows = devices.map(device => [
    device.name,
    deviceStatus(device),
    identity(device, device.provider, 'not recorded'),
    deviceModelText(identity(device, device.model, 'not reported'), device.device_kind),
    identity(device, deviceOSText(device.os, device.model), 'not reported'),
    ...(hasWindow ? [identity(device, deviceWindowText(device), 'not reported')] : []),
    appText(device),
    device.networks?.length ? device.networks.join(', ') : notAvailable(device.network_unavailable),
    device.first_step_at ? `${clock(device.first_step_at, timeZone)}–${clock(device.last_step_at ?? device.first_step_at, timeZone)}` : notAvailable('no step ran'),
  ])
  const outcomeRows = devices.map(device => [
    device.name,
    count(device.steps),
    count(device.failed_steps),
    typeof device.crashes === 'number' ? count(device.crashes) : notAvailable(device.crashes_unavailable),
    typeof device.not_responding === 'number' ? count(device.not_responding) : notAvailable(device.not_responding_unavailable || device.crashes_unavailable),
    evidenceText(device.evidence),
  ])
  // The runs whose screen was already there before the command have a column of their own when the run has any.
  const alreadyThere = (experience.timings ?? []).some(timing => (timing.ready_before_tap ?? 0) > 0)
  const timingRows = (experience.timings ?? []).map(timing => {
    const percentile = (value: number | undefined) => typeof value === 'number' ? `${timing.percentile_quality ? '≈' : ''}${msValue(value)}` : notAvailable(timing.ui_unavailable)
    const judged = typeof timing.within_target_pct === 'number'
    return [
      timing.device,
      timing.step,
      count(timing.count),
      count(timing.failed),
      count(timing.no_ui_time ?? 0),
      ...(alreadyThere ? [count(timing.ready_before_tap ?? 0)] : []),
      percentile(timing.ui_p50_ms),
      percentile(timing.ui_p90_ms),
      percentile(timing.ui_p95_ms),
      judged ? `${fixed(timing.within_target_pct!, 1)}%` : notAvailable(timing.target_unavailable),
      typeof timing.target_ms === 'number' ? msValue(timing.target_ms) : notAvailable(timing.target_unavailable),
      launchText(timing),
    ]
  })
  // The command times and timeouts have a table of their own, row for row beside the UI times.
  const hasCommands = (experience.timings ?? []).some(timing => typeof timing.command_p50_ms === 'number' || (timing.timed_out ?? 0) > 0)
  const commandRows = hasCommands ? (experience.timings ?? []).map(timing => {
    const percentile = (value: number | undefined) => typeof value === 'number' ? `${timing.percentile_quality ? '≈' : ''}${msValue(value)}` : notAvailable(timing.ui_unavailable)
    const command = (value: number | undefined) => typeof value === 'number' ? percentile(value) : notAvailable(noCommandTimeReason(timing))
    return [timing.device, timing.step, count(timing.timed_out ?? 0), percentile(timing.ui_p50_ms), percentile(timing.ui_p90_ms), command(timing.command_p50_ms), command(timing.command_p90_ms)]
  }) : []
  const fileRows = devices.filter(device => device.evidence.files?.length).map(device => [
    device.name,
    `${device.evidence.files!.map(file => file.name).join('; ')}${device.evidence.files_omitted ? ` and ${device.evidence.files_omitted} more` : ''}`,
  ])
  const resourceRows = (experience.resources ?? []).map(resource => [
    resource.device,
    count(resource.samples),
    valueText(resource.cpu_avg, 1),
    valueText(resource.cpu_max, 1),
    valueText(resource.memory_max, 1),
    valueText(resource.memory_growth, 1),
    valueText(resource.battery_drop, 1),
    valueText(resource.janky_pct, 1),
    sourcesText(resource),
  ])
  return {
    devices: { caption: 'Devices', columns: columns(['Device', 'Status', 'Provider', 'Model', 'OS', ...(hasWindow ? ['Window (points)'] : []), 'App', 'Network', `Active (${zoneName(timeZone)})`], []), rows: deviceRows },
    outcomes: { caption: 'Device outcomes', columns: columns(['Device', 'Steps', 'Failed', 'Crashes', 'Not responding', 'Evidence'], [false, true, true, true, true, false]), rows: outcomeRows },
    timings: { caption: 'Step timings', columns: columns(['Device', 'Step', 'Times run', 'Failed', 'Not timed', ...(alreadyThere ? ['Screen already there'] : []), 'UI P50 (ms)', 'UI P90 (ms)', 'UI P95 (ms)', 'Within target', 'Target (ms)', 'Launch'], [false, false, true, true, true, ...(alreadyThere ? [true] : []), true, true, true, true, true, false]), rows: timingRows },
    commands: { caption: 'Step command times and timeouts', columns: columns(['Device', 'Step', 'Timed out', 'UI P50 (ms)', 'UI P90 (ms)', 'Command P50 (ms)', 'Command P90 (ms)'], [false, false, true, true, true, true, true]), rows: commandRows },
    resources: { caption: 'Device resources', columns: columns(['Device', 'Samples', 'CPU avg (%)', 'CPU max (%)', 'Memory max (MiB)', 'Memory growth (MiB)', 'Battery drop (points)', 'Janky frames (%)', 'Sources'], [false, true, true, true, true, true, true, true, false]), rows: resourceRows },
    // The kept videos and logs by name (the CSV's evidence_files); the card links none.
    files: { caption: 'Evidence files', columns: columns(['Device', 'Files'], []), rows: fileRows },
  }
}

/** How a video note about a recording left on an iPad begins (deviceprovider.VideoCleanUpPrefix). */
const VIDEO_CLEAN_UP = 'video lost, clean-up needed on the iPad: '

const isAre = (n: number) => n === 1 ? 'is' : 'are'

/**
 * The section's notes, word for word and in its order (the card's scope
 * already says it covers the whole run): what the section leaves out first,
 * then the crash remainders, the recordings left on an iPad and the other
 * per-device notes, which grow with the devices, so a block's note bound
 * cuts those.
 */
export function deviceExperienceNotes(experience: RunArchiveDeviceExperience, { charts = true }: { charts?: boolean } = {}): string[] {
  const notes: string[] = [...(experience.device_notes ?? []), ...(experience.app_warnings ?? []), ...(experience.availability_notes ?? []), ...(experience.timing_notes ?? [])]
  if (experience.evidence_deleted_at) notes.push(`The device video, screenshots and logs were deleted on ${new Date(experience.evidence_deleted_at).toISOString().slice(0, 10)}, at the end of their retention. The counts and names below are what the run had kept.`)
  if ((experience.devices_omitted ?? 0) > 0) notes.push(`The report lists ${experience.devices?.length ?? 0} device VUsers; ${countNoun(experience.devices_omitted!, 'more is', 'more are')} left out.`)
  const omittedRuns = experience.timings_omitted_runs ?? 0
  if (omittedRuns > 0) notes.push(`${countNoun(omittedRuns, 'run', 'runs')} of device and step rows past the report's ${MAX_TIMINGS} ${isAre(omittedRuns)} not timed.`)
  if (experience.resources_unavailable) notes.push(`Device resources: ${notAvailable(experience.resources_unavailable)}.`)
  if (charts && (experience.charts_omitted ?? 0) > 0) notes.push(`Charts are drawn for the first ${MAX_CHARTS} devices to report a UI time in the run; ${countNoun(experience.charts_omitted!, 'more device has', 'more devices have')} no chart.`)
  for (const remainder of experience.unattributed_crashes ?? []) {
    const who = remainder.with_unlisted ? 'device VUsers the report leaves out used it too' : 'several devices used it'
    notes.push(`The device metrics count ${crashText(remainder.crashes, remainder.not_responding)} on ${remainder.device_label} that no step named (found after a last step or between sessions); ${who}, so no row includes them.`)
  }
  for (const device of experience.devices ?? []) {
    for (const note of device.evidence?.video_notes ?? []) if (note.startsWith(VIDEO_CLEAN_UP)) notes.push(`${device.name}: ${note}.`)
  }
  for (const device of experience.devices ?? []) {
    if (device.other_labels?.length) notes.push(`${device.name}: the VUser's session was renewed on another device (${device.other_labels.join(', ')}); the row describes its latest session.`)
    if (device.parallel_labels?.length) notes.push(`${device.name}: the VUser's parallel branches drove other devices at the same time (${device.parallel_labels.join(', ')}); the row's counts include their steps.`)
    const closed = device.crashes_closed_from_outside ?? 0
    if (closed > 0) notes.push(`${device.name}: ${count(closed)} of the crashes counted ${closed === 1 ? 'was' : 'were'} the app being closed from outside, not by itself.`)
    // A temperature that was read and was not high is said too.
    const hot = [device.thermal_start, device.thermal_end].some(state => state === 'serious' || state === 'critical')
    if (device.device_kind !== 'simulator' && device.thermal_start && device.thermal_end && !hot) notes.push(`${device.name}: temperature ${device.thermal_start} at the start, ${device.thermal_end} at the end.`)
    if (device.pixels_note) notes.push(`${device.name}: ${device.pixels_note}`)
    for (const note of device.evidence?.video_notes ?? []) if (!note.startsWith(VIDEO_CLEAN_UP)) notes.push(`${device.name}: ${note}.`)
    const fromMetrics = (device.crashes_from_metrics ?? 0) + (device.not_responding_from_metrics ?? 0)
    if (fromMetrics > 0) notes.push(`${device.name}: ${crashText(device.crashes_from_metrics, device.not_responding_from_metrics)} no step named (found after its last step or between sessions) ${isAre(fromMetrics)} counted from the device metrics.`)
  }
  return notes
}

/** The chart's legend as the stage draws it (swatch colours from the light palette), for the captured figure. */
function stageLegend(svg: SVGSVGElement): FigureLegendItem[] {
  const figure = svg.closest('figure')
  return Array.from(figure?.querySelectorAll<HTMLElement>('.rr-chart-legend li') ?? []).map(item => {
    const swatch = item.querySelector<HTMLElement>('.rr-chart-swatch')
    const color = swatch ? window.getComputedStyle(swatch).backgroundColor : ''
    return { label: (item.textContent ?? '').trim(), color, dashed: Boolean(swatch?.classList.contains('rr-payload-response')) }
  })
}

export function deviceExperienceAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return deviceExperienceReportAvailable(ctx.report)
}

export async function snapshotDeviceExperience(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const experience = deviceExperience(ctx.report)
  if (!experience || !experience.devices?.length) throw new Error('the run recorded no device session')
  const built = deviceExperienceTables(experience, ctx.timeZone)
  const notes = deviceExperienceNotes(experience)
  // Past the table bound the card keeps the slowest timing rows by UI P95
  // (back in table order), as the section's PDF prints its slowest.
  const timingRows = built.timings.rows
  if (timingRows.length > REPORT_LIMITS.tableRows) {
    const kept = slowestTimingRows(experience.timings ?? [], REPORT_LIMITS.tableRows)
    built.timings.rows = kept.map(index => timingRows[index])
    if (built.commands.rows.length) {
      const commandRows = built.commands.rows
      built.commands.rows = kept.map(index => commandRows[index])
    }
    const troubled = (experience.timings ?? []).some(timing => (timing.timed_out ?? 0) > 0 || (timing.ui_p95_ms === undefined && timing.failed > 0))
    const which = troubled ? `${count(kept.length)} rows are shown, those with time-outs or no successful time first, then the slowest by UI P95` : `the ${count(kept.length)} slowest by UI P95 are shown`
    notes.push(`Step timings: ${which}; the other ${count(timingRows.length - kept.length)} of the CSV export's ${count(timingRows.length)} rows are left out.`)
  }
  const tables: (SnapshotTable | undefined)[] = []
  // One note for every table cut to the block's rows (past 200 devices
  // several are), so the section's own bound notes keep their places.
  const cut: string[] = []
  for (const part of [built.devices, built.outcomes, built.timings, ...(built.commands.rows.length ? [built.commands] : []), built.resources, built.files]) {
    const result = snapshotTable(part.columns, part.rows, { caption: part.caption })
    if (result.truncated) cut.push(`${part.caption} (${count(result.truncated)} more)`)
    tables.push(result.table)
  }
  if (cut.length) notes.push(`The first ${count(REPORT_LIMITS.tableRows)} rows are shown in ${cut.length === 1 ? cut[0] : `${cut.slice(0, -1).join(', ')} and ${cut[cut.length - 1]}`}; the CSV export lists every row.`)
  const devices = experience.devices
  const facts = [
    snapshotFact('Devices', count(devices.length)),
    snapshotFact('Steps run', count(devices.reduce((sum, device) => sum + device.steps, 0))),
    snapshotFact('Steps failed', count(devices.reduce((sum, device) => sum + device.failed_steps, 0)), devices.some(device => device.failed_steps > 0) ? 'warn' : 'neutral'),
  ]
  let figures: SnapshotFigure[] = []
  if (host && (experience.charts?.length ?? 0) > 0) {
    const charts = await waitForStageCharts(host, 'svg.rr-chart-svg', { ...options, empty: '.rr-device-experience-empty' })
    // A block holds REPORT_LIMITS.figuresPerBlock figures: the first devices'
    // charts, and one note for the rest (not one note a chart, which would
    // crowd the section's own notes out).
    const drawn = charts.slice(0, REPORT_LIMITS.figuresPerBlock)
    if (charts.length > drawn.length) notes.push(`The card draws the first ${drawn.length} device charts; ${count(charts.length - drawn.length)} more ${isAre(charts.length - drawn.length)} in the Device experience section.`)
    const requests = drawn.map((svg, index) => ({
      svg,
      id: `device-experience-${index + 1}`,
      title: svg.getAttribute('data-title') || 'UI time against active VUsers',
      alt: svg.getAttribute('aria-label') || 'A device\'s slowest UI time per stretch of the run against the active VUsers.',
      // The legend is HTML beside the chart: the figure carries it.
      legend: stageLegend(svg),
    }))
    const captured = await captureStageFigures(requests, options)
    figures = captured.figures
    notes.push(...foldCaptureNotes(captured.notes, requests.map(request => request.title)))
  }
  return finishSnapshot({ scope: 'Device observers · whole run', facts, tables, figures, notes })
}

/**
 * Charts the report could not take, as one note (one note a chart would
 * crowd the section's bound notes out of the card): how many, and why.
 */
export function foldCaptureNotes(captureNotes: readonly string[], titles: readonly string[]): string[] {
  if (captureNotes.length <= 1) return [...captureNotes]
  const reasons: string[] = []
  for (const note of captureNotes) {
    const title = titles.find(candidate => note.startsWith(`${candidate}: `))
    const reason = (title ? note.slice(title.length + 2) : note).replace(/;? left out\.$/, '')
    if (!reasons.includes(reason)) reasons.push(reason)
  }
  return [`${count(captureNotes.length)} device charts: ${reasons.join('; ')}; left out.`]
}

export const deviceExperienceBlock: ReportBlock<DeviceExperienceBlockView> = {
  id: 'card.device_experience',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: deviceExperienceAvailable,
  snapshot: (ctx, _view, host, options) => snapshotDeviceExperience(ctx, host, options),
  loadStage: () => import('./DeviceExperienceStage'),
}
