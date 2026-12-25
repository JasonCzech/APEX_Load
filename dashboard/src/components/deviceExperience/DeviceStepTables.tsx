import { deviceOmissionReasonText } from '../deviceOmissionText'
import type { DeviceExperienceDevice, DeviceExperienceEvidence, DeviceExperienceTiming, RunArchiveDeviceExperience } from '../../types'

// The report's Step timings and Device outcomes (the same rows, columns and
// reasons as its exports), above the lanes: the answer for each step before
// the detail.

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

function TimingRow({ timing, alreadyThere }: { timing: DeviceExperienceTiming; alreadyThere: boolean }) {
  const prefix = timing.percentile_quality ? '≈' : ''
  const percentiles = [timing.ui_p50_ms, timing.ui_p90_ms, timing.ui_p95_ms]
  const commands = [timing.command_p50_ms, timing.command_p90_ms]
  // The command's time covers the same runs as the UI time, so it is missing for the same reason.
  const noCommand = notAvailable(timing.ui_p50_ms === undefined ? timing.ui_unavailable : 'no command time was recorded')
  const share = timing.within_target_pct === undefined ? undefined : `${timing.within_target_pct.toFixed(1)}%`
  return <tr>
    <td>{timing.device}</td>
    <th scope="row">{timing.step}</th>
    <td className={NUMBER}>{count(timing.count)}</td>
    <td className={NUMBER}>{count(timing.failed)}</td>
    <td className={NUMBER}>{count(timing.timed_out ?? 0)}</td>
    <td className={NUMBER}>{count(timing.no_ui_time ?? 0)}</td>
    {alreadyThere && <td className={NUMBER}>{count(timing.ready_before_tap ?? 0)}</td>}
    {percentiles.every(value => value === undefined)
      ? <td colSpan={3} className="device-table-reason">{notAvailable(timing.ui_unavailable)}</td>
      : percentiles.map((value, index) => <td key={index} className={NUMBER}>{value === undefined ? notAvailable(timing.ui_unavailable) : `${prefix}${ms(value)}`}</td>)}
    {commands.every(value => value === undefined)
      ? <td colSpan={2} className="device-table-reason">{noCommand}</td>
      : commands.map((value, index) => <td key={index} className={NUMBER}>{value === undefined ? noCommand : `${prefix}${ms(value)}`}</td>)}
    {share === undefined && timing.target_ms === undefined
      ? <td colSpan={2} className="device-table-reason">{notAvailable(timing.target_unavailable)}</td>
      : <>
        <td className={NUMBER}>{share ?? notAvailable(timing.target_unavailable)}</td>
        <td className={timing.target_ms === undefined ? 'device-table-reason' : NUMBER}>{timing.target_ms === undefined ? notAvailable(timing.target_unavailable) : ms(timing.target_ms)}</td>
      </>}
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
  const timings = experience.timings ?? []
  const alreadyThere = timings.some(timing => (timing.ready_before_tap ?? 0) > 0)
  const notes = [...(experience.device_notes ?? []), ...(experience.timing_notes ?? [])]
  if (experience.devices_omitted) notes.push(`${counted(experience.devices_omitted, 'more device VUser')} not listed (past the report's device limit).`)
  if (experience.timings_omitted_runs) notes.push(`${counted(experience.timings_omitted_runs, 'run')} of device and step rows past the report's limit not timed.`)
  return <div className="device-tables">
    {notes.map(note => <p key={note} className="run-report-muted" role="note">{note}</p>)}
    {timings.length > 0 ? <div className="run-report-table-wrap" role="region" aria-label="Step timings table" tabIndex={0}>
      <table className="run-report-table" data-table-pagination="off">
        <caption>Step timings <span>Each whole run. UI time is from the command being sent to the screen settling; percentiles cover successful, timed runs only. Command time is how long the tap or launch command itself took in those runs.</span></caption>
        <thead><tr>
          <th scope="col">Device</th><th scope="col">Step</th><th scope="col">Runs</th><th scope="col">Failed</th><th scope="col">Timed out</th><th scope="col">No UI time</th>
          {alreadyThere && <th scope="col">Already there</th>}
          <th scope="col">UI P50 (ms)</th><th scope="col">UI P90 (ms)</th><th scope="col">UI P95 (ms)</th><th scope="col">Command P50 (ms)</th><th scope="col">Command P90 (ms)</th><th scope="col">Within target</th><th scope="col">Target (ms)</th><th scope="col">Launch</th>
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
