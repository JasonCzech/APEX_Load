import { useId } from 'react'

import { boundValueDraftsIssue, MAX_BOUND_VALUES, newBoundValueDraft, type BoundValueDraft } from './secretBoundValues'

interface Props {
  value: BoundValueDraft[]
  onChange: (next: BoundValueDraft[]) => void
  /** The secret's name, for the length check and the example reference. */
  secretName?: string
  /** The value the same form writes, if any: a bound value may not repeat it. */
  secretValue?: string
  disabled?: boolean
  /** Shown as the heading; defaults to "Bound values". */
  label?: string
}

/**
 * Rows of plain name/value pairs stored with a secret, such as its user name.
 * Values are typed in clear: bound values are not encrypted and are shown in
 * the Secrets list and in run evidence.
 */
export default function SecretBoundValuesEditor({ value, onChange, secretName = '', secretValue = '', disabled = false, label = 'Bound values' }: Props) {
  const idPrefix = useId().replace(/:/g, '')
  const issue = boundValueDraftsIssue(value, secretName.trim(), secretValue)
  const exampleSecret = secretName.trim() || 'NAME'
  const update = (id: string, patch: Partial<BoundValueDraft>) => {
    onChange(value.map(draft => draft.id === id ? { ...draft, ...patch } : draft))
  }
  return (
    <fieldset className="secret-bound-values-editor" disabled={disabled}>
      <legend>{label}</legend>
      <p className="setting-desc">
        Optional. Stored with the secret and shown in clear, for example a user name or client ID. Scripts read one as{' '}
        <code>{`{{secret.${exampleSecret}:username}}`}</code>.
      </p>
      {value.map((draft, index) => (
        <div className="secret-bound-value-row" key={draft.id}>
          <label htmlFor={`${idPrefix}-name-${index}`}>
            <span>Name</span>
            <input
              id={`${idPrefix}-name-${index}`}
              className="settings-input"
              value={draft.name}
              onChange={event => update(draft.id, { name: event.target.value })}
              autoComplete="off"
              spellCheck={false}
              placeholder="username"
            />
          </label>
          <label htmlFor={`${idPrefix}-value-${index}`}>
            <span>Value</span>
            <input
              id={`${idPrefix}-value-${index}`}
              className="settings-input"
              type="text"
              value={draft.value}
              onChange={event => update(draft.id, { value: event.target.value })}
              autoComplete="off"
              spellCheck={false}
              placeholder="svc_load"
            />
          </label>
          <button
            className="btn btn-ghost btn-sm"
            type="button"
            aria-label={`Remove bound value ${draft.name.trim() || index + 1}`}
            onClick={() => onChange(value.filter(candidate => candidate.id !== draft.id))}
          >
            Remove
          </button>
        </div>
      ))}
      <button
        className="btn btn-secondary btn-sm"
        type="button"
        disabled={value.length >= MAX_BOUND_VALUES}
        onClick={() => onChange([...value, newBoundValueDraft()])}
      >
        Add bound value
      </button>
      {issue && <p className="settings-error-inline" role="alert">{issue}</p>}
    </fieldset>
  )
}
