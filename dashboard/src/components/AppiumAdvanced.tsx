import { useState, type ReactNode } from 'react'

/**
 * The settings an iPad script rarely needs, closed until asked for. It opens
 * by itself when a settings search or a link moves focus into it
 * (focusRuntimeSettingControl). Where nothing is to be hidden (collapsible
 * false, an Android script) it is only an open box without a heading, so the
 * fields stay mounted when a script's platform changes as it is typed.
 */
export default function AppiumAdvanced({ collapsible, title, set, problem, children }: {
  collapsible: boolean
  title: string
  /** The names of the hidden settings that have a value, shown while closed. */
  set: Array<string | false | undefined>
  /** Something wrong inside, said also while closed. */
  problem?: string
  children: ReactNode
}) {
  const [open, setOpen] = useState(false)
  const named = set.filter(Boolean)
  return (
    <details
      className="appium-advanced"
      open={!collapsible || open}
      onToggle={event => { if (collapsible) setOpen(event.currentTarget.open) }}
      // A field being typed in stays in view when the script becomes an iPad one.
      onFocus={event => { if (!(event.target as Element).closest('summary')) setOpen(true) }}
    >
      <summary hidden={!collapsible}>
        Advanced: {title}
        {named.length > 0 && <span className="field-hint"> Set here: {named.join(', ')}.</span>}
        {problem && <span className="field-error"> {problem}</span>}
      </summary>
      {children}
    </details>
  )
}
