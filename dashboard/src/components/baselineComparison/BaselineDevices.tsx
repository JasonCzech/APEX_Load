import { deviceComparisonRows, deviceMeasurementText, deviceRowElementId, runAppSuffix, type ComparisonSnapshot, type RunIdentity } from './model'

// A label that ends in a list position (" · #2") names no particular phone: its server reported no udid.
const pairedByPosition = (row: ReturnType<typeof deviceComparisonRows>[number]) =>
  / · #\d+$/.test(row.device ?? '') && Boolean(row.current) && Object.values(row.baselines).some(cell => cell?.measurement)

// BaselineDevices lists the compared runs' device observers (MP7.2): each device's steps (UI time, or launch time on a
// launch step) and its whole run (memory maximum, crashes), paired by device label (an iPad or iPhone by its tag) and step name. A device or step only
// one run has is listed but not judged, and so is a row whose VUser drove several devices or whose launches mix modes.
// A step row names its failed and untimed runs beside its P90 and median, as the times leave them out.
// device_ui_p90 and device_launch_p90 judge the step rows and need 100 UI times on each side; the figures cover each
// whole run, not the selected load windows.
export default function BaselineDevices({ snapshot }: { snapshot: Pick<ComparisonSnapshot, 'devices' | 'baselines' | 'device_notes'> & Partial<Pick<ComparisonSnapshot, 'current'>> }) {
  const rows = deviceComparisonRows(snapshot)
  if (!rows.length) return null
  const columnName = (run: RunIdentity) => `${run.release_name ? `${run.release_name} · ` : ''}${run.name || run.id}${runAppSuffix(run)}`
  return <section className="run-report-panel" aria-label="Device comparison">
    <h2>Devices</h2>
    <p className="run-report-muted">Each device observer's steps and whole run, over each whole run. Rows pair by device label and step (by label, group and VUser when a label is shared), an iPad or iPhone by its tag; a device or step only one run has, and a row whose VUser drove several devices, that mixes cold and warm launches, or whose iPad was not in the same conditions, is listed but not judged. A step's times cover only the runs that succeeded, and a step with clearly more failed runs than in the baseline does not pass. Acceptance metrics device UI P90 and device launch P90 need 100 UI times on each side.</p>
    {snapshot.device_notes?.length ? <ul aria-label="Device conditions">{snapshot.device_notes.map((note, i) => <li key={i}>{note}</li>)}</ul> : null}
    <div className="bc-table-scroll"><table data-table-pagination="off"><thead><tr><th scope="col">Device</th><th scope="col">Step</th><th scope="col">Current{runAppSuffix(snapshot.current)}</th>{snapshot.baselines.map(run => <th scope="col" key={run.id}>{columnName(run)}</th>)}</tr></thead><tbody>
      {rows.map(row => <tr key={row.id} id={deviceRowElementId(row.id)} tabIndex={-1}>
        <th scope="row">{row.device ?? row.group}{row.device && row.group ? <small className="bc-document-tuple">{row.group}</small> : null}
          {pairedByPosition(row) && <small className="bc-document-tuple">Paired by the device's place in the list: after a reorder this compares two different phones.</small>}</th>
        <td>{row.name}</td>
        <td>{deviceMeasurementText(row.current, snapshot.current)}</td>
        {snapshot.baselines.map(run => {
          const cell = row.baselines[run.id]
          return <td key={run.id}>
            {deviceMeasurementText(cell?.measurement, run)}
            {cell?.delta !== undefined && <> · {cell.delta >= 0 ? '+' : ''}{Math.round(cell.delta)} ms</>}
            {cell?.qualification?.length ? <small className="bc-document-tuple">{cell.qualification.join('; ')}</small> : null}
          </td>
        })}
      </tr>)}
    </tbody></table></div>
  </section>
}
