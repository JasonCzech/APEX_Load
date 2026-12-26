import type { DeviceSession } from '../types'
import { appBuildText } from './deviceAppText'
import { SHARED_LIFECYCLE_VUSER } from './deviceExperience/deviceAnswerModel'
import { deviceVUserName } from './deviceExperience/deviceLaneModel'
import { deviceHeatText, deviceModelText, deviceWindowText } from './deviceConditions'

interface DeviceSessionsTableProps {
  rows: DeviceSession[]
  omitted?: number
  // Of omitted, the session records flushed at a VUser's end that were
  // dropped: those VUsers may show an older record.
  stale?: number
}

function providerLabel(provider: string): string {
  if (provider === 'local') return 'Local'
  if (provider === 'generic') return 'Generic'
  return provider
}

/**
 * The devices a run's device observers drove: each group's VUser, the
 * provider that ran its session and the device the Appium server reported.
 */
export default function DeviceSessionsTable({ rows, omitted = 0, stale = 0 }: DeviceSessionsTableProps) {
  if (rows.length === 0) return null
  const staleRecords = Math.max(0, Math.min(stale, omitted))
  const omittedVUsers = omitted - staleRecords
  // Columns that few runs can fill show only when one of the devices does.
  const hasWindow = rows.some(row => deviceWindowText(row))
  const hasApp = rows.some(row => appBuildText(row.app_version, row.app_build))
  return (
    <div className="archive-device-sessions" data-testid="archive-device-sessions">
      <h4>Devices</h4>
      <p className="scenario-script-status">
        As each device VUser&apos;s Appium server reported them, from its latest session.
        {omittedVUsers > 0 && ` ${omittedVUsers} more ${omittedVUsers === 1 ? 'VUser is' : 'VUsers are'} not listed.`}
        {staleRecords > 0 && ` ${staleRecords} newer session ${staleRecords === 1 ? 'record' : 'records'} flushed when a VUser ended ${staleRecords === 1 ? 'was' : 'were'} dropped, so some rows may show an older record.`}
      </p>
      <div className="table-viewport-wrap">
        <table className="data-table" data-table-pagination="off">
          <thead>
            <tr><th>Group</th><th className="num">VUser</th><th>Provider</th><th>Model</th><th>OS</th>{hasApp && <th>App version</th>}<th>Screen</th>{hasWindow && <th>Window (points)</th>}<th title="A short hash of the device's udid; the udid itself is never kept">Device tag</th></tr>
          </thead>
          <tbody>
            {rows.map(row => (
              <tr key={`${row.group}\u0000${row.vuser_id}`}>
                <td>{row.group}</td>
                <td className="num">{row.vuser_id === SHARED_LIFECYCLE_VUSER ? deviceVUserName(row.vuser_id, true) : row.vuser_id}</td>
                <td>{providerLabel(row.provider)}</td>
                <td>
                  {deviceModelText([row.manufacturer, row.model].filter(Boolean).join(' '), row.device_kind) || '—'}
                  {deviceHeatText(row) && <div className="field-hint" role="note">{deviceHeatText(row)}</div>}
                </td>
                <td>{[row.platform, row.platform_version].filter(Boolean).join(' ') || '—'}</td>
                {hasApp && <td>{appBuildText(row.app_version, row.app_build) || '—'}</td>}
                <td className="cell-mono">{row.screen || '—'}</td>
                {hasWindow && <td className="cell-mono">{deviceWindowText(row) || '—'}</td>}
                <td className="cell-mono">{row.device_tag || '—'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
