import { deviceComparisonRows, deviceMeasurementText, deviceRowElementId, runAppSuffix, type ComparisonSnapshot, type RunIdentity } from './model'

// The qualifications of a whole baseline run (pkg/api baselineIncompleteCoverage and baselineRunNotComplete).
const RUN_QUALIFICATIONS = ['Incomplete archive source coverage', 'Baseline run did not complete']

// A label that ends in a list position (" · #2") names no particular phone: its server reported no udid.
const pairedByPosition = (row: ReturnType<typeof deviceComparisonRows>[number]) =>
  / · #\d+$/.test(row.device ?? '') && Boolean(row.current) && Object.values(row.baselines).some(cell => cell?.measurement)

// BaselineDevices lists the compared runs' device observers (MP7.2): each device's steps (UI time, or launch time on a
// launch step) and its whole run (memory maximum, crashes), paired by device label (an iPad or iPhone by its tag) and step name. A device or step only
// one run has is listed but not judged, and so is a row whose VUser drove several devices or whose launches mix modes.
// A step row names its failed and untimed runs beside its P90 and median, as the times leave them out.
// device_ui_p90 and device_launch_p90 judge the step rows and need 100 UI times on each side; the figures cover each
// whole run, not the selected load windows.
export default function BaselineDevices({ snapshot }: { snapshot: Pick<ComparisonSnapshot, 'devices' | 'baselines' | 'device_notes'> & Partial<Pick<ComparisonSnapshot, 'current' | 'setup'>> }) {
  const rows = deviceComparisonRows(snapshot)
  if (!rows.length) return null
  const columnName = (run: RunIdentity) => `${run.release_name ? `${run.release_name} · ` : ''}${run.name || run.id}${runAppSuffix(run)}`
  // Setup differences and the state of the runs are the same for every device
  // and step: they are stated once, and a cell keeps only its own notes.
  const runWide = new Map(snapshot.baselines.map(run => [run.id, new Set([...RUN_QUALIFICATIONS, ...(snapshot.setup ?? []).filter(diff => diff.baseline_id === run.id && diff.status !== 'match').map(diff => `${diff.field} ${diff.status}`)])]))
  const wholeRun = snapshot.baselines.flatMap(run => {
    const found = [...new Set(rows.flatMap(row => row.baselines[run.id]?.qualification ?? []).filter(reason => runWide.get(run.id)!.has(reason)))]
    return found.length ? [{ id: run.id, text: `All rows against ${columnName(run)}: ${found.join('; ')}.` }] : []
  })
  return <section className="run-report-panel" aria-label="Device comparison">
    <h2>Devices</h2>
    <ul className="run-report-muted" aria-label="How device rows are compared">
      <li>Each row is one step on one device, or the device's whole run, over each whole run.</li>
      <li>Rows pair by device label and step (by label, group and VUser when a label is shared), an iPad or iPhone by its tag.</li>
      <li>Listed but not judged: a device or step only one run has, a VUser that drove several devices, a mix of cold and warm launches, and an iPad that was not in the same conditions.</li>
      <li>A step's times cover only the runs that succeeded. A step with clearly more failed runs than in the baseline does not pass.</li>
      <li>Device UI P90 and device launch P90 need 100 UI times on each side.</li>
    </ul>
    {wholeRun.length ? <ul aria-label="Differences between the runs">{wholeRun.map(item => <li key={item.id}>{item.text}</li>)}</ul> : null}
    {snapshot.device_notes?.length ? <ul aria-label="Device conditions">{snapshot.device_notes.map((note, i) => <li key={i}>{note}</li>)}</ul> : null}
    <div className="bc-table-scroll"><table data-table-pagination="off"><thead><tr><th scope="col">Device</th><th scope="col">Step</th><th scope="col">Current{runAppSuffix(snapshot.current)}</th>{snapshot.baselines.map(run => <th scope="col" key={run.id}>{columnName(run)}</th>)}</tr></thead><tbody>
      {rows.map(row => <tr key={row.id} id={deviceRowElementId(row.id)} tabIndex={-1}>
        <th scope="row">{row.device ?? row.group}{row.device && row.group ? <small className="bc-document-tuple">{row.group}</small> : null}
          {pairedByPosition(row) && <small className="bc-document-tuple">Paired by the device's place in the list: after a reorder this compares two different phones.</small>}</th>
        <td>{row.name}</td>
        <td>{deviceMeasurementText(row.current, snapshot.current)}</td>
        {snapshot.baselines.map(run => {
          const cell = row.baselines[run.id]
          const own = (cell?.qualification ?? []).filter(reason => !runWide.get(run.id)!.has(reason))
          return <td key={run.id}>
            {deviceMeasurementText(cell?.measurement, run)}
            {cell?.delta !== undefined && <> · {cell.delta >= 0 ? '+' : ''}{Math.round(cell.delta)} ms</>}
            {own.length ? <small className="bc-document-tuple">{own.join('; ')}</small> : null}
          </td>
        })}
      </tr>)}
    </tbody></table></div>
  </section>
}
