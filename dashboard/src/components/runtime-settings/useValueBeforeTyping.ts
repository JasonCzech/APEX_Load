import { createContext, useContext, useRef } from 'react'
import { REDACTED_SECRET } from './scenarioOverrideValues'

/**
 * What one credential control remembers about its own edits. The editor
 * keeps these per override path (TypingRecordContext), so a control that
 * unmounts when the user opens another group, and mounts again on return,
 * still knows what the field held before the typing began.
 */
export interface TypingRecord {
  /** The text the control last emitted while the user typed; undefined when it emitted none. */
  typed?: string
  /** What the field held before the typing began: the value erasing the text returns to. */
  before?: unknown
  /** The field held this layer's stored (masked) value since the row was loaded. */
  storedSeen?: boolean
}

/** The records of one editor layer (one group's row), keyed by override path. */
export interface TypingRecordStore {
  scope: string
  records: Map<string, TypingRecord>
}

/**
 * Provided by the runtime settings editor. The editor drops a scope's records
 * when a row it did not emit is swapped in (a reload, another entry), so a
 * record never outlives the row it was made for.
 */
export const TypingRecordContext = createContext<TypingRecordStore | null>(null)

/** The prefix a scope's record keys start with. */
export function typingRecordScopePrefix(scope: string): string {
  return `${scope}\u0000`
}

/**
 * The record of the field at `path`: the editor's when the control names its
 * path inside an editor, else one this control keeps while it is mounted.
 */
export function useTypingRecord(path?: string): TypingRecord {
  const local = useRef<TypingRecord>({})
  const store = useContext(TypingRecordContext)
  if (!store || !path) return local.current
  const key = typingRecordScopePrefix(store.scope) + path
  let record = store.records.get(key)
  if (!record) {
    record = {}
    store.records.set(key, record)
  }
  return record
}

/**
 * Typing over a stored secret (REDACTED_SECRET) or a cleared value and then
 * erasing the text returns the field to what it held before the typing began,
 * so the server keeps the stored secret; a field that inherited goes back to
 * inheriting. Returns the value to emit for the input's new text. With
 * `path`, the pre-typing value survives the control unmounting and mounting
 * again (another group opened and closed in between).
 */
export function useValueBeforeTyping(value: string | undefined, path?: string): (next: string) => string | undefined {
  const record = useTypingRecord(path)
  return (next: string) => {
    // A value this field did not type (first keystroke, or a draft swapped in
    // from outside) is the new "before": only a mask or a clear is restorable.
    const typedHere = record.typed !== undefined && value === record.typed
    if (!typedHere) record.before = value === REDACTED_SECRET || value === '' ? value : undefined
    record.typed = next === '' ? undefined : next
    return next === '' ? record.before as string | undefined : next
  }
}

/**
 * Whether this layer's stored (masked) value at `path` was cleared or reset in
 * the draft and can be put back: the field showed the mask since the row was
 * loaded and now holds no value. Putting the mask back sends it to the server,
 * which keeps the stored value.
 */
export function useStoredValueRestorable(value: string | undefined, path?: string): boolean {
  const record = useTypingRecord(path)
  if (value === REDACTED_SECRET) record.storedSeen = true
  return Boolean(record.storedSeen) && (value === undefined || value === '')
}
