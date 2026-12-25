import { deviceOmissionReasonText } from '../deviceOmissionText'
import { deviceExperienceNotes, noCommandTimeReason } from '../runReport/blocks/deviceExperience'
import type { DeviceExperienceDevice, DeviceExperienceEvidence, DeviceExperienceTiming, RunArchiveDeviceExperience } from '../../types'

// The report's Step timings and Device outcomes (the same rows, reasons and
// notes as its exports), above the lanes: one line for the run, then the answer
// for each step, the worst first, before the detail.

const count = (value: number | undefined) => (value ?? 0).toLocaleString('en-US')
const counted = (value: number, one: string) => `${count(value)} ${one}${value === 1 ? '' : 's'}`
const notAvailable = (reason?: string) => (reason?.trim() ? `not available: ${reason.trim()}` : 'not available')

/** Milliseconds as the exports print them: one decimal under 100. */
function ms(value: number): string {
  return value < 100 ? value.toFixed(1) : count(Math.round(value))
}

function launchText(timing: DeviceExperienceTiming): string {
  const parts = [timing.launch_cold ? `cold ${count(timing.launch_cold)}` : '', timing.launch_warm ? `warm ${count(timing.launch_warm)}` : ''].filter(Boolean)
  return parts.join(', ') || '—'
}

function evidenceText(evidence: DeviceExperienceEvidence | undefined): string {
  if (!evidence) return notAvailable()
  const omitted = evidence.omitted ?? []
  if (evidence.unavailable && !(evidence.videos + evidence.screenshots + evidence.logs) && !omitted.length) return notAvailable(evidence.unavailable)
  const kinds: Record<string, string> = { device_video: 'video', device_screenshot: 'screenshot', device_log: 'device log' }
  const kept = [counted(evidence.videos, 'video'), counted(evidence.screenshots, 'screenshot'), counted(evidence.logs, 'device log')].join(', ')
  if (!omitted.length) return kept
  return `${kept}; left out: ${omitted.map(item => `${counted(item.count, kinds[item.kind] ?? item.kind.replace(/_/g, ' '))} (${deviceOmissionReasonText(item.reason)})`).join(', ')}`
}

const NUMBER = 'device-table-number'

const neverSucceeded = (timing: DeviceExperienceTiming) => timing.count > 0 && timing.failed >= timing.count
const overTarget = (timing: DeviceExperienceTiming) => timing.ui_p95_ms !== undefined && timing.target_ms !== undefined && timing.ui_p95_ms > timing.target_ms

/**
 * The step rows, the worst first: a step that never succeeded, then those whose
 * P95 is over their target (the furthest over first), then the rest by P95.
 * A step with no UI time comes last; equal rows keep the report's order.
 */
function worstFirst(timings: readonly DeviceExperienceTiming[]): DeviceExperienceTiming[] {
  const rank = (timing: DeviceExperienceTiming) => neverSucceeded(timing) ? 0 : overTarget(timing) ? 1 : timing.ui_p95_ms !== undefined ? 2 : 3
  const weight = (timing: DeviceExperienceTiming) => overTarget(timing) ? timing.ui_p95_ms! / timing.target_ms! : timing.ui_p95_ms ?? 0
  return [...timings].sort((a, b) => rank(a) - rank(b) || weight(b) - weight(a))
}

/** The run in one line: what ran, what went wrong, and the worst step. */
function answer(experience: RunArchiveDeviceExperience, rows: readonly DeviceExperienceTiming[]): string {
  const devices = experience.devices
  const sum = (values: Array<number | undefined>) => values.reduce<number>((total, value) => total + (value ?? 0), 0)
  const remainders = experience.unattributed_crashes ?? []
  const crashes = sum([...devices.map(device => device.crashes), ...remainders.map(item => item.crashes)])
  const notResponding = sum([...devices.map(device => device.not_responding), ...remainders.map(item => item.not_responding)])
  const unknown = devices.filter(device => device.crashes === undefined).length
  const closed = sum(devices.map(device => device.crashes_closed_from_outside))
  const parts = [`${counted(sum(devices.map(device => device.steps)), 'step run')}`, `${count(sum(devices.map(device => device.failed_steps)))} failed`]
  if (unknown < devices.length) parts.push(`${count(crashes)} ${crashes === 1 ? 'crash' : 'crashes'}${closed > 0 ? ` (${count(closed)} of them the app closed from outside)` : ''}`)
  if (notResponding > 0) parts.push(`${count(notResponding)} not responding`)
  if (unknown) parts.push(`crashes not known on ${counted(unknown, 'device VUser')}`)
  const worst = rows[0]
  let step = 'No step has a UI time.'
  if (worst && neverSucceeded(worst)) step = `“${worst.step}” on ${worst.device} never succeeded.`
  else if (worst?.ui_p95_ms !== undefined) {
    const target = worst.within_target_pct === undefined ? '' : `, ${worst.within_target_pct.toFixed(1)}% within ${worst.target_ms === undefined ? 'target' : `the ${ms(worst.target_ms)} ms target`}`
    step = `${overTarget(worst) ? 'Furthest over its target' : 'Slowest step'}: “${worst.step}” on ${worst.device}, P50 ${ms(worst.ui_p50_ms ?? 0)} ms, P95 ${ms(worst.ui_p95_ms)} ms${target}.`
  }
  return `${parts.join(', ')}. ${step}`
}

function TimingRow({ timing, alreadyThere }: { timing: DeviceExperienceTiming; alreadyThere: boolean }) {
  const prefix = timing.percentile_quality ? '≈' : ''
  const percentiles = [timing.ui_p50_ms, timing.ui_p90_ms, timing.ui_p95_ms]
  const commands = [timing.command_p50_ms, timing.command_p90_ms]
  const noCommand = notAvailable(noCommandTimeReason(timing))
  const share = timing.within_target_pct === undefined ? undefined : `${timing.within_target_pct.toFixed(1)}%`
  return <tr>
    <td>{timing.device}</td>
    <th scope="row">{timing.step}</th>
    {share === undefined && timing.target_ms === undefined
      ? <td colSpan={2} className="device-table-reason">{notAvailable(timing.target_unavailable)}</td>
      : <>
        <td className={NUMBER}>{share ?? notAvailable(timing.target_unavailable)}</td>
        <td className={timing.target_ms === undefined ? 'device-table-reason' : NUMBER}>
          {timing.target_ms === undefined ? notAvailable(timing.target_unavailable) : ms(timing.target_ms)}
          {overTarget(timing) && <strong className="device-over-target">P95 over target</strong>}
        </td>
      </>}
    {percentiles.every(value => value === undefined)
      ? <td colSpan={3} className="device-table-reason">{notAvailable(timing.ui_unavailable)}</td>
      : percentiles.map((value, index) => <td key={index} className={NUMBER}>{value === undefined ? notAvailable(timing.ui_unavailable) : `${prefix}${ms(value)}`}</td>)}
    <td className={NUMBER}>{count(timing.count)}</td>
    <td className={NUMBER}>{count(timing.failed)}</td>
    <td className={NUMBER}>{count(timing.timed_out ?? 0)}</td>
    <td className={NUMBER}>{count(timing.no_ui_time ?? 0)}</td>
    {alreadyThere && <td className={NUMBER}>{count(timing.ready_before_tap ?? 0)}</td>}
    {commands.every(value => value === undefined)
      ? <td colSpan={2} className="device-table-reason">{noCommand}</td>
      : commands.map((value, index) => <td key={index} className={NUMBER}>{value === undefined ? noCommand : `${prefix}${ms(value)}`}</td>)}
    <td>{launchText(timing)}</td>
  </tr>
}

function OutcomeRow({ device }: { device: DeviceExperienceDevice }) {
  return <tr>
    <th scope="row">{device.name}</th>
    <td className={NUMBER}>{count(device.steps)}</td>
    <td className={NUMBER}>{count(device.failed_steps)}</td>
    <td className={device.crashes === undefined ? 'device-table-reason' : NUMBER}>{device.crashes === undefined ? notAvailable(device.crashes_unavailable) : count(device.crashes)}</td>
    <td className={device.not_responding === undefined ? 'device-table-reason' : NUMBER}>{device.not_responding === undefined ? notAvailable(device.not_responding_unavailable || device.crashes_unavailable) : count(device.not_responding)}</td>
    <td className="device-table-reason">{evidenceText(device.evidence)}</td>
  </tr>
}

export default function DeviceStepTables({ experience }: { experience: RunArchiveDeviceExperience | undefined }) {
  if (!experience?.devices?.length) return null
  const timings = worstFirst(experience.timings ?? [])
  const alreadyThere = timings.some(timing => (timing.ready_before_tap ?? 0) > 0)
  // The exports' notes, but for the one on their charts, which the area does not draw.
  const notes = deviceExperienceNotes(experience, { charts: false })
  return <div className="device-tables">
    <p className="device-answer" data-testid="device-answer">{answer(experience, timings)}</p>
    {notes.map(note => <p key={note} className="run-report-muted" role="note">{note}</p>)}
    {timings.length > 0 ? <div className="run-report-table-wrap" role="region" aria-label="Step timings table" tabIndex={0}>
      <table className="run-report-table" data-table-pagination="off">
        <caption>Step timings <span>Each whole run, the worst step first. UI time is from the command being sent to the screen settling; percentiles cover successful, timed runs only. Command time is how long the tap or launch command itself took in those runs.</span></caption>
        <thead><tr>
          <th scope="col">Device</th><th scope="col">Step</th><th scope="col">Within target</th><th scope="col">Target (ms)</th>
          <th scope="col">UI P50 (ms)</th><th scope="col">UI P90 (ms)</th><th scope="col">UI P95 (ms)</th><th scope="col">Times run</th><th scope="col">Failed</th><th scope="col">Timed out</th><th scope="col">Not timed</th>
          {alreadyThere && <th scope="col">Screen already there</th>}
          <th scope="col">Command P50 (ms)</th><th scope="col">Command P90 (ms)</th><th scope="col">Launch</th>
        </tr></thead>
        <tbody>{timings.map(timing => <TimingRow key={`${timing.session_key}\u0000${timing.step}`} timing={timing} alreadyThere={alreadyThere} />)}</tbody>
      </table>
    </div> : <p className="run-report-muted">No step timings were recorded.</p>}
    <div className="run-report-table-wrap" role="region" aria-label="Device outcomes table" tabIndex={0}>
      <table className="run-report-table" data-table-pagination="off">
        <caption>Device outcomes</caption>
        <thead><tr><th scope="col">Device</th><th scope="col">Steps</th><th scope="col">Failed</th><th scope="col">Crashes</th><th scope="col">Not responding</th><th scope="col">Evidence</th></tr></thead>
        <tbody>{experience.devices.map(device => <OutcomeRow key={`${device.group}\u0000${device.vuser_id}`} device={device} />)}</tbody>
      </table>
    </div>
  </div>
}
