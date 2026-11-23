import { type ContentCheckConfig } from '../../types/scripts'

/** The scopes the engine accepts (pkg/dsl/validate.go); an empty scope means any response. */
const SCOPE_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: 'any_response', label: 'Any response' },
  { value: 'main_document', label: 'Main document' },
  { value: 'resource', label: 'Resource' },
]

export interface ContentCheckRowsProps {
  checks: ContentCheckConfig[]
  /** Hand back the whole check list (an empty list when the last row is removed). */
  onChange: (next: ContentCheckConfig[]) => void
  /** Appends a new check; the caller decides what a new check starts from. */
  onAdd: () => void
  rowClassName?: string
  addButtonClassName?: string
}

/**
 * ContentCheckRows is the one content-check editor, shared by the script
 * editor and the scenario Web/HTTP tab. Each check is a row of its own fields,
 * so text and boundaries hold any characters (a pipe, a trailing space) byte
 * for byte, and editing one check never rewrites another. A stored scope the
 * list does not offer stays selected as it is until another is picked.
 */
export default function ContentCheckRows({ checks, onChange, onAdd, rowClassName = 'scenario-browser-grid', addButtonClassName = 'btn btn-sm btn-secondary' }: ContentCheckRowsProps) {
  const patch = (index: number, next: Partial<ContentCheckConfig>) =>
    onChange(checks.map((check, i) => (i === index ? { ...check, ...next } : check)))
  return (
    <>
      {checks.map((check, index) => {
        const scope = check.scope || ''
        const storedScope = scope !== '' && !SCOPE_OPTIONS.some(option => option.value === scope)
        const row = `Content check ${index + 1}`
        return (
          <div className={rowClassName} key={`content-check-${index}`} role="group" aria-label={row}>
            <label><span>Text</span><input className="settings-input" type="text" aria-label={`${row} text`} value={check.text || ''} onChange={event => patch(index, { text: event.target.value || undefined })} placeholder="expected text" /></label>
            <label><span>Left boundary</span><input className="settings-input" type="text" aria-label={`${row} left boundary`} value={check.left_boundary || ''} onChange={event => patch(index, { left_boundary: event.target.value || undefined })} /></label>
            <label><span>Right boundary</span><input className="settings-input" type="text" aria-label={`${row} right boundary`} value={check.right_boundary || ''} onChange={event => patch(index, { right_boundary: event.target.value || undefined })} /></label>
            <label>
              <span>Scope</span>
              <select className="settings-input" aria-label={`${row} scope`} value={scope} onChange={event => patch(index, { scope: event.target.value || undefined })}>
                <option value="">Default (any response)</option>
                {SCOPE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                {storedScope && <option value={scope}>{`${scope} (stored, not supported)`}</option>}
              </select>
            </label>
            <label className={`scenario-option-card ${check.fail_if_found !== false ? 'selected' : ''}`}>
              <input type="checkbox" checked={check.fail_if_found !== false} onChange={event => patch(index, { fail_if_found: event.target.checked })} />
              <div><strong>Fail if found</strong></div>
            </label>
            <label className={`scenario-option-card ${check.case_insensitive ? 'selected' : ''}`}>
              <input type="checkbox" checked={Boolean(check.case_insensitive)} onChange={event => patch(index, { case_insensitive: event.target.checked })} />
              <div><strong>Case insensitive</strong></div>
            </label>
            <button type="button" className="link-button runtime-override-action-link" aria-label={`Remove content check ${index + 1}`} onClick={() => onChange(checks.filter((_, i) => i !== index))}>Remove</button>
          </div>
        )
      })}
      <button type="button" className={addButtonClassName} onClick={onAdd}>Add content check</button>
    </>
  )
}
