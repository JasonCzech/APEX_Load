import { useState } from 'react'

import { isCredentialCapabilityKey, isSensitiveSettingName } from '../runtime-settings/protocolCredentialLeaves'
import { isRuntimeSensitiveHeader } from '../runtime-settings/runtimeCredentialNames'
import { REDACTED_SECRET } from '../runtime-settings/scenarioOverrideValues'
import { useTypingRecord } from '../runtime-settings/useValueBeforeTyping'
import { credentialShownAsText, SECRET_REFERENCE_PLACEHOLDER, useCredentialReferencesOnly } from '../runtime-settings/credentialEntryMode'
import { type ProtocolOverrideFieldSpec } from '../runtime-settings/protocolOverrideFieldSpecs'

const NOT_PARSED = Symbol('not parsed')

/**
 * Capability text as a value of the given type. Text is always a string (an
 * Appium platformVersion "17.0" or a numeric udid stays a string); a number
 * needs number text; JSON takes any JSON value. Text that does not fit the
 * type is not written.
 */
function parseCapability(text: string, type: 'text' | 'number' | 'json'): unknown {
  if (type === 'text') return text
  const trimmed = text.trim()
  if (type === 'number') return trimmed !== '' && Number.isFinite(Number(trimmed)) ? Number(trimmed) : NOT_PARSED
  try { return JSON.parse(trimmed) } catch { return NOT_PARSED }
}

/** The type an existing capability value keeps while it is edited. */
function capabilityType(value: unknown): 'text' | 'number' | 'json' {
  if (typeof value === 'string') return 'text'
  if (typeof value === 'number') return 'number'
  return 'json'
}

/** A capability value as the text field shows it: strings as written, anything else as JSON. */
function capabilityText(value: unknown): string {
  return typeof value === 'string' ? value : JSON.stringify(value)
}

/**
 * Whether a map key names a credential, the way the backend classifies the
 * leaf (runtimeCredentialFreeText / runtimeCredentialHeader), so its value is
 * typed hidden.
 */
function credentialKey(spec: ProtocolOverrideFieldSpec, key: string): boolean {
  const name = key.trim()
  if (!name) return false
  switch (spec.credentialKeys) {
    case 'setting': return isSensitiveSettingName(name)
    case 'header': return isRuntimeSensitiveHeader(name)
    case 'capability': return isSensitiveSettingName(name) || isCredentialCapabilityKey(name)
    default: return false
  }
}

const hasKey = (record: Record<string, unknown>, key: string) => Object.prototype.hasOwnProperty.call(record, key)

/**
 * Maps whose keys the run reads in any letter case as one name (gRPC metadata
 * names), where an execution plan refuses case-variant keys
 * (executionPlanCaseInsensitiveMaps). Other map keys are case-sensitive.
 */
const CASE_INSENSITIVE_MAP_PATHS = new Set(['grpc.metadata'])

/** Groups of keys that differ only in letter case, each in key order. */
function caseVariantKeyGroups(keys: string[]): string[][] {
  const groups = new Map<string, string[]>()
  for (const key of keys) {
    const folded = key.toLowerCase()
    groups.set(folded, [...(groups.get(folded) ?? []), key])
  }
  return [...groups.values()].filter(group => group.length > 1)
}

/**
 * One map value input. A capability keeps the type it has (a string stays a
 * string, a number a number); while a typed value does not parse yet ("12."),
 * the text is kept locally and nothing is written.
 */
function MapValueInput({ label, path, value, capability, secret, readOnly, owned, onValue, onInherit }: {
  label: string
  /** The key's override path: what it held before typing survives the input unmounting. */
  path: string
  value: unknown
  capability: boolean
  /** A credential-named key: the value is typed hidden. */
  secret: boolean
  /** The value is shown but cannot be edited (only removed). */
  readOnly?: boolean
  /** This layer overrides the key (else its value comes from a layer below). */
  owned: boolean
  onValue: (value: unknown) => void
  /** Returns the key to inheriting from the layers below. */
  onInherit: () => void
}) {
  // Text the field shows instead of the stored value: an entry that does not
  // parse (invalid), or one that parses but would not show as typed (a
  // trailing "12." of a number being typed), kept until the field is left.
  const [draft, setDraft] = useState<{ text: string, invalid: boolean } | null>(null)
  const masked = value === REDACTED_SECRET
  const type = capability ? capabilityType(value) : 'text'
  // Erasing typed text over a masked value returns the key to what it was
  // before the typing began, however many characters were typed first: the
  // mask when this layer stored it (the server keeps the stored value), or
  // inheriting when it came from a layer below. Writing the mask at this layer
  // for an inherited value would list a key with no prior value here, which the
  // server reconciles as a removal of the inherited credential.
  const record = useTypingRecord(path)
  const restoreFor = (text: string): 'mask' | 'inherit' | undefined => {
    const typedHere = record.typed !== undefined && value === record.typed
    if (!typedHere) record.before = masked ? (owned ? 'mask' : 'inherit') : undefined
    record.typed = text === '' ? undefined : text
    return text === '' ? record.before as 'mask' | 'inherit' | undefined : undefined
  }
  // A credential value that is one {{secret.NAME}} reference names a secret
  // and is shown as text; on a reference-only mount every credential value is.
  const referencesOnly = useCredentialReferencesOnly()
  const hidden = secret && !credentialShownAsText(value, referencesOnly)
  return (
    <input
      className="settings-input"
      type={hidden ? 'password' : 'text'}
      autoComplete="off"
      spellCheck={secret ? false : undefined}
      readOnly={readOnly}
      aria-label={label}
      aria-invalid={draft?.invalid ? true : undefined}
      value={draft?.text ?? (masked ? '' : capabilityText(value))}
      placeholder={masked ? 'Stored secret (unchanged)' : secret && referencesOnly ? SECRET_REFERENCE_PLACEHOLDER : undefined}
      onBlur={() => setDraft(null)}
      onChange={event => {
        if (readOnly) return
        const text = event.target.value
        const restore = restoreFor(text)
        if (restore) {
          setDraft(null)
          if (restore === 'mask') onValue(REDACTED_SECRET)
          else onInherit()
          return
        }
        const parsed = parseCapability(text, type)
        if (parsed === NOT_PARSED) {
          setDraft({ text, invalid: true })
          return
        }
        setDraft(capabilityText(parsed) === text ? null : { text, invalid: false })
        onValue(parsed)
      }}
    />
  )
}

interface MapOverrideEditorProps {
  spec: ProtocolOverrideFieldSpec
  effective: Record<string, unknown>
  inherited: Record<string, unknown>
  overridden: (path: string) => boolean
  setPath: (path: string, value: unknown) => void
  resetPath: (path: string) => void
}

/**
 * A string map (or the Appium capability map) edited key by key: a value
 * edit lists `path.KEY`, removing a key the lower layers supply lists it with
 * no value (the backend deletes it) and shows it struck out with its own
 * Reset to inherited, and removing one only this layer added resets it. A
 * stored credential value comes back masked and is sent back unchanged until
 * replaced.
 */
export default function MapOverrideEditor({ spec, effective, inherited, overridden, setPath, resetPath }: MapOverrideEditorProps) {
  const removeOnly = Boolean(spec.removeOnly)
  const [newKey, setNewKey] = useState('')
  const [newValue, setNewValue] = useState('')
  const [newType, setNewType] = useState<'text' | 'json'>('text')
  const capability = spec.kind === 'capabilities'
  const entries = Object.entries(effective)
  const keyPath = (key: string) => `${spec.path}.${key}`
  const remove = (key: string) => {
    if (hasKey(inherited, key)) setPath(keyPath(key), undefined)
    else resetPath(keyPath(key))
  }
  // Inherited keys this layer removed: listed with no value, so absent from the effective map.
  const removed = Object.keys(inherited).filter(key => !hasKey(effective, key) && overridden(keyPath(key)))
  const resetButton = (key: string) => (
    <button type="button" className="link-button runtime-override-reset" aria-label={`Reset ${spec.label} ${key} to inherited`} onClick={() => resetPath(keyPath(key))}>
      Reset to inherited
    </button>
  )
  const newParsed = capability ? parseCapability(newValue, newType) : newValue
  const caseVariants = caseVariantKeyGroups(entries.map(([key]) => key))
  const caseInsensitive = CASE_INSENSITIVE_MAP_PATHS.has(spec.path)
  const referencesOnly = useCredentialReferencesOnly()
  const newValueSecret = credentialKey(spec, newKey)
  return (
    <div className="runtime-override-kv-table" role="group" aria-label={spec.label}>
      <span>{spec.label}</span>
      {removeOnly && (
        <p className="form-hint">
          {spec.removeOnlyNote ?? 'These properties come from the script or a scenario default and do not run as written. To set a client setting, use its typed field above; here you can remove an inherited property for this layer.'}
        </p>
      )}
      {entries.length === 0 && removed.length === 0 && <p className="form-hint">No entries.</p>}
      {caseVariants.map(group => (
        <p key={group.join('\u0000')} className="form-hint runtime-override-kv-warning" role="status" data-testid="map-override-case-variant-warning">
          {caseInsensitive
            ? `${group.join(', ')} are one name in any letter case, so an execution plan refuses them. Keep one.`
            : `${group.join(', ')} differ only in letter case. They are kept as separate keys.`}
        </p>
      ))}
      {entries.map(([key, value]) => (
        <div key={key} className="runtime-override-kv-row" data-override-path={keyPath(key)}>
          <code>{key}</code>
          <MapValueInput
            label={`${spec.label} ${key} value`}
            path={keyPath(key)}
            value={value}
            capability={capability}
            secret={credentialKey(spec, key)}
            readOnly={removeOnly}
            owned={overridden(keyPath(key))}
            onValue={next => setPath(keyPath(key), next)}
            onInherit={() => resetPath(keyPath(key))}
          />
          {overridden(keyPath(key)) && hasKey(inherited, key) && resetButton(key)}
          <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove ${spec.label} ${key}`} onClick={() => remove(key)}>
            Remove
          </button>
        </div>
      ))}
      {removed.map(key => (
        <div key={key} className="runtime-override-kv-row runtime-override-kv-removed" data-override-path={keyPath(key)}>
          <code><s>{key}</s></code>
          <span className="form-hint">Removed for this layer</span>
          {resetButton(key)}
        </div>
      ))}
      {!removeOnly && <div className="runtime-override-kv-row">
        <input className="settings-input" aria-label={`New ${spec.label} key`} placeholder="Key" value={newKey} onChange={event => setNewKey(event.target.value)} />
        <input
          className="settings-input"
          type={newValueSecret && !credentialShownAsText(newValue, referencesOnly) ? 'password' : 'text'}
          autoComplete="off"
          aria-label={`New ${spec.label} value`}
          aria-invalid={newParsed === NOT_PARSED ? true : undefined}
          placeholder={newType === 'json' ? 'JSON value' : newValueSecret && referencesOnly ? SECRET_REFERENCE_PLACEHOLDER : 'Value'}
          value={newValue}
          onChange={event => setNewValue(event.target.value)}
        />
        {capability && (
          <select className="settings-input" aria-label={`New ${spec.label} value type`} value={newType} onChange={event => setNewType(event.target.value === 'json' ? 'json' : 'text')}>
            <option value="text">Text</option>
            <option value="json">JSON (number, boolean, object or list)</option>
          </select>
        )}
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          aria-label={`Add ${spec.label} entry`}
          disabled={!newKey.trim() || newParsed === NOT_PARSED}
          onClick={() => {
            setPath(keyPath(newKey.trim()), newParsed)
            setNewKey('')
            setNewValue('')
            setNewType('text')
          }}
        >
          Add entry
        </button>
      </div>}
    </div>
  )
}
