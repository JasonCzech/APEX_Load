import type { ReactNode } from 'react'

export default function DebugReadOnlyBanner({ onEditInAuthor, note, action }: {
  onEditInAuthor: () => void
  /** A second line saying what Debug offers instead. */
  note?: ReactNode
  /** A further button beside "Edit in Author". */
  action?: ReactNode
}) {
  return (
    <div className="debug-readonly-banner" role="status">
      <p>Editing is off while debugging. Switch to Author to change the script.</p>
      {note && <p className="debug-readonly-note">{note}</p>}
      <div className="settings-inline-actions">
        <button type="button" className="btn btn-sm btn-secondary" onClick={onEditInAuthor}>Edit in Author</button>
        {action}
      </div>
    </div>
  )
}
