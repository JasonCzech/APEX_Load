import type { DebugSessionOverrideDraft } from './debugSessionOverrides'
import { SESSION_OVERRIDE_MARK } from './debugRunConfigurationModel'
import { debugSessionOverrideRunRows } from './debugSessionOverrideRunRowsModel'

/** The Run configuration rows of a run's session overrides, one per overridden setting. */
export default function DebugSessionOverrideRunRows({ session }: { session?: DebugSessionOverrideDraft }) {
  return <>
    {debugSessionOverrideRunRows(session).map(row => (
      <tr key={row.path} data-session-override-path={row.path}>
        <th scope="row">{row.label}</th>
        <td>{`${row.value}${SESSION_OVERRIDE_MARK}`}</td>
      </tr>
    ))}
  </>
}
