import { useState, type InputHTMLAttributes } from 'react'

type DraftTextInputProps = Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange'> & {
  /** Canonical text for the stored value. */
  value: string
  /**
   * Canonical text the stored value would have after committing raw, or null
   * when raw does not show what it stores (the stored value is shown instead).
   */
  normalize: (raw: string) => string | null
  /** Store the parsed value of raw (called on every keystroke). */
  onCommit: (raw: string) => void
}

/**
 * A list input that commits on every keystroke but keeps showing what the
 * author typed (a trailing "," or ":") while it still parses to the stored
 * value. Re-rendering from the parsed value alone would drop the separator
 * the moment it is typed.
 */
export function DraftTextInput({ value, normalize, onCommit, onBlur, ...inputProps }: DraftTextInputProps) {
  const [draft, setDraft] = useState<string | null>(null)
  const normalized = draft !== null ? normalize(draft) : null
  const shown = draft !== null && normalized !== null && normalized === value ? draft : value
  return (
    <input
      {...inputProps}
      value={shown}
      onChange={event => {
        setDraft(event.target.value)
        onCommit(event.target.value)
      }}
      onBlur={event => {
        setDraft(null)
        onBlur?.(event)
      }}
    />
  )
}
