import { useEffect, useId, useRef, useState, type Ref } from 'react'

/**
 * A whole-number input that never rewrites what the user typed. Out-of-range,
 * blank or fractional entries are reported next to the field (and not
 * committed) instead of being silently clamped to the nearest valid value.
 */
export default function IntegerField({ id, inputRef, value, min, max, label, unit, onCommit, className = 'settings-input', advisory, externalError, onValidityChange }: {
  id?: string
  inputRef?: Ref<HTMLInputElement>
  value: number
  min: number
  max?: number
  label: string
  unit?: string
  onCommit: (value: number) => void
  className?: string
  /** A soft warning shown for a valid value (for example, above known capacity). */
  advisory?: (value: number) => string | undefined
  /** Cross-field or server preflight error attached to this input. */
  externalError?: string
  /** Notifies parent form when local un-committed text is invalid (empty, fractional, out of bounds). */
  onValidityChange?: (error: string) => void
}) {
  const errorId = useId()
  const [text, setText] = useState(String(value))
  // Follow outside changes (templates, undo) unless the field holds an invalid draft for them.
  useEffect(() => { setText(current => (Number(current) === value && current.trim() !== '' ? current : String(value))) }, [value])
  const parsed = Number(text)
  const localError = text.trim() === ''
    ? `Enter ${label.toLowerCase()}.`
    : !Number.isInteger(parsed)
      ? 'Enter a whole number.'
      : parsed < min
        ? `Must be at least ${min.toLocaleString()}.`
        : max !== undefined && parsed > max
          ? `Must be at most ${max.toLocaleString()}.`
          : ''
  const error = localError || externalError || ''
  useEffect(() => {
    onValidityChange?.(localError)
  }, [localError, onValidityChange])
  const valueRef = useRef(value)
  valueRef.current = value
  const onCommitRef = useRef(onCommit)
  onCommitRef.current = onCommit
  const prevBoundsRef = useRef({ min, max })
  useEffect(() => {
    const prev = prevBoundsRef.current
    if (prev.min === min && prev.max === max) return
    prevBoundsRef.current = { min, max }
    if (text.trim() !== '' && Number.isInteger(parsed) && parsed >= min && (max === undefined || parsed <= max) && parsed !== valueRef.current) {
      onCommitRef.current(parsed)
    }
  }, [min, max, parsed, text])
  const note = !error ? advisory?.(parsed) : undefined
  return <>
    <input
      id={id}
      ref={inputRef}
      className={className}
      type="number"
      inputMode="numeric"
      aria-label={label}
      min={min}
      max={max}
      step={1}
      value={text}
      aria-invalid={Boolean(error) || undefined}
      aria-describedby={error || note ? errorId : undefined}
      onChange={event => {
        const next = event.target.value
        setText(next)
        const number = Number(next)
        if (next.trim() !== '' && Number.isInteger(number) && number >= min && (max === undefined || number <= max)) onCommit(number)
      }}
    />
    {unit && <span>{unit}</span>}
    {(error || note) && <small id={errorId} className={error ? 'field-error' : 'field-advisory'} role={error ? 'alert' : 'status'}>{error || note}</small>}
  </>
}
