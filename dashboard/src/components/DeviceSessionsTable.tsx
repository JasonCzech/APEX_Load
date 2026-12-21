import type { DeviceSession } from '../types'

interface DeviceSessionsTableProps {
  rows: DeviceSession[]
  omitted?: number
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
export default function DeviceSessionsTable({ rows, omitted = 0 }: DeviceSessionsTableProps) {
  if (rows.length === 0) return null
  return (
    <div className="archive-device-sessions" data-testid="archive-device-sessions">
      <h4>Devices</h4>
      <p className="scenario-script-status">
        As each device VUser&apos;s Appium server reported them, from its latest session.
        {omitted > 0 && ` ${omitted} more ${omitted === 1 ? 'VUser is' : 'VUsers are'} not listed.`}
      </p>
      <div className="table-viewport-wrap">
        <table className="data-table" data-table-pagination="off">
          <thead>
            <tr><th>Group</th><th className="num">VUser</th><th>Provider</th><th>Model</th><th>OS</th><th>Screen</th><th title="A short hash of the device's udid; the udid itself is never kept">Device tag</th></tr>
          </thead>
          <tbody>
            {rows.map(row => (
              <tr key={`${row.group}\u0000${row.vuser_id}`}>
                <td>{row.group}</td>
                <td className="num">{row.vuser_id}</td>
                <td>{providerLabel(row.provider)}</td>
                <td>{[row.manufacturer, row.model].filter(Boolean).join(' ') || '—'}</td>
                <td>{[row.platform, row.platform_version].filter(Boolean).join(' ') || '—'}</td>
                <td className="cell-mono">{row.screen || '—'}</td>
                <td className="cell-mono">{row.device_tag || '—'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
