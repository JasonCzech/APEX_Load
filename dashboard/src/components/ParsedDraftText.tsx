import { useState, type InputHTMLAttributes, type TextareaHTMLAttributes } from 'react'

/**
 * The text of a control whose stored value is parsed from what is typed (a
 * list, key=value lines, a transform chain). The typed text is shown as
 * written while it still parses to the stored value, so a separator, an Enter
 * or a space typed at the end is not wiped by re-formatting the stored value
 * on the next render; the stored value's own text shows again once the field
 * is left, or when the stored value changes to something the text does not
 * parse to (a reset, another layer). Every keystroke still commits the parsed
 * value, so the stored shape is exactly what the parser gives.
 */
function useParsedTextDraft<T>(stored: T, parse: (text: string) => T, format: (value: T) => string) {
  const [draft, setDraft] = useState<string | null>(null)
  const storedText = format(stored)
  const text = draft !== null && format(parse(draft)) === storedText ? draft : storedText
  return {
    text,
    /** Keeps the typed text and returns the value it parses to. */
    type: (typed: string): T => {
      setDraft(typed)
      return parse(typed)
    },
    leave: () => setDraft(null),
  }
}

interface ParsedDraftProps<T> {
  value: T
  parse: (text: string) => T
  format: (value: T) => string
  onValue: (value: T) => void
}

/** A textarea over a parsed value (see useParsedTextDraft). */
export function ParsedDraftTextarea<T>({ value, parse, format, onValue, onBlur, ...props }: ParsedDraftProps<T> & Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, 'value' | 'onChange'>) {
  const draft = useParsedTextDraft(value, parse, format)
  return (
    <textarea
      {...props}
      value={draft.text}
      onChange={event => onValue(draft.type(event.target.value))}
      onBlur={event => {
        draft.leave()
        onBlur?.(event)
      }}
    />
  )
}

/** A single-line input over a parsed value, such as a comma list (see useParsedTextDraft). */
export function ParsedDraftInput<T>({ value, parse, format, onValue, onBlur, ...props }: ParsedDraftProps<T> & Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange'>) {
  const draft = useParsedTextDraft(value, parse, format)
  return (
    <input
      {...props}
      value={draft.text}
      onChange={event => onValue(draft.type(event.target.value))}
      onBlur={event => {
        draft.leave()
        onBlur?.(event)
      }}
    />
  )
}
