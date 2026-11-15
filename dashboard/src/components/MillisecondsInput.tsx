import {
  useEffect,
  useId,
  useState,
  type FocusEventHandler,
  type InputHTMLAttributes,
} from 'react'

import { formatMillisecondsReadable, parseMillisecondsInput as parseMilliseconds } from './runtimeTiming'

/**
 * The readable reading of a millisecond value ("45 s") shown beside its
 * field, so every runtime surface edits milliseconds and still reads at a
 * glance. Renders nothing for an unset, zero or sub-second value.
 */
export function DurationHint({ valueMs, id }: { valueMs: number | null | undefined; id?: string }) {
  if (valueMs === undefined || valueMs === null || !Number.isFinite(valueMs) || Math.abs(valueMs) < 1000) return null
  return <small id={id} className="field-hint" data-duration-hint aria-hidden="true">{formatMillisecondsReadable(valueMs)}</small>
}

export interface MillisecondsInputProps
  extends Omit<
    InputHTMLAttributes<HTMLInputElement>,
    'defaultValue' | 'min' | 'onChange' | 'step' | 'type' | 'value'
  > {
  valueMs?: number | null
  /** The value shown when none is stored, unless emptyWhenUndefined. */
  fallbackMs?: number
  emptyWhenUndefined?: boolean
  min?: number
  onChangeMs: (valueMs: number | undefined) => void
}

/**
 * Edits a millisecond runtime setting in milliseconds, the unit the catalog
 * and every other surface use, with the readable seconds hint beside it
 * ("45000" reads "45 s"). An in-progress draft is kept while focused.
 */
export default function MillisecondsInput({
  valueMs,
  fallbackMs = 0,
  emptyWhenUndefined = false,
  min = 0,
  onChangeMs,
  onFocus,
  onBlur,
  'aria-describedby': describedBy,
  ...inputProps
}: MillisecondsInputProps) {
  const shownMs = valueMs ?? (emptyWhenUndefined ? undefined : fallbackMs)
  const formattedValue = shownMs === undefined || !Number.isFinite(shownMs) ? '' : String(shownMs)
  const [draftValue, setDraftValue] = useState(formattedValue)
  const [focused, setFocused] = useState(false)
  const hintId = useId()

  useEffect(() => {
    if (!focused) setDraftValue(formattedValue)
  }, [focused, formattedValue])

  const handleFocus: FocusEventHandler<HTMLInputElement> = event => {
    setFocused(true)
    setDraftValue(formattedValue)
    onFocus?.(event)
  }

  const handleBlur: FocusEventHandler<HTMLInputElement> = event => {
    setFocused(false)
    onBlur?.(event)
  }

  const draftMs = focused ? parseMilliseconds(draftValue, min) : shownMs
  const hintMs = draftMs === null ? undefined : draftMs
  const hinted = hintMs !== undefined && Math.abs(hintMs) >= 1000
  return (
    <>
      <input
        {...inputProps}
        type="number"
        min={min}
        step={1}
        value={focused ? draftValue : formattedValue}
        aria-describedby={[describedBy, hinted ? hintId : undefined].filter(Boolean).join(' ') || undefined}
        onFocus={handleFocus}
        onBlur={handleBlur}
        onChange={event => {
          const nextValue = event.target.value
          setDraftValue(nextValue)
          const nextMilliseconds = parseMilliseconds(nextValue, min)
          if (nextMilliseconds !== null) onChangeMs(nextMilliseconds)
        }}
      />
      <DurationHint id={hintId} valueMs={hintMs} />
    </>
  )
}
