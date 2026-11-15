import { useState } from 'react'

export default function ParameterRenameInput({ name, disabled = false, onRename }: { name: string; disabled?: boolean; onRename: (name: string) => void }) {
  const [draft, setDraft] = useState(name)
  const changed = draft.trim() !== name
  return <div className="parameter-rename-control">
    <input aria-label="Parameter name" disabled={disabled} value={draft} onChange={event => setDraft(event.target.value)} onKeyDown={event => { if (event.key === 'Escape') setDraft(name) }} />
    {changed && !disabled && <>
      <p>Rename <code>{name}</code> to <code>{draft}</code> and update its template and same-row references together. See Usage for affected references.</p>
      <button className="btn btn-sm btn-secondary" type="button" onClick={() => onRename(draft)}>Rename references</button>
      <button className="btn btn-sm btn-ghost" type="button" onClick={() => setDraft(name)}>Cancel</button>
    </>}
  </div>
}
