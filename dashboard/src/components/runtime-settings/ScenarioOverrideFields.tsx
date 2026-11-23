import type { ReactNode } from 'react'
import './ScenarioOverrideFields.css'
import { RUNTIME_VALUE_PROVENANCE_LABELS, type RuntimeValueProvenance } from './canonicalRuntimeTaxonomy'
import { OverrideFieldPathsProvider, ScriptValueInheritText } from './inheritedScriptValue'
import { INHERIT_SCRIPT_VALUE, useInheritsUnknownScriptValue } from './inheritedScriptValueState'
import { isProjectSecretReference } from './protocolCredentialLeaves'
import { effectiveRuntimeFieldLabel } from './effectiveRuntimeSummaryModel'
import { formatOverrideEntryValue, parseTriStateSelectValue, REDACTED_SECRET, triStateSelectValue } from './scenarioOverrideValues'
import { useStoredValueRestorable, useValueBeforeTyping } from './useValueBeforeTyping'
import { credentialShownAsText, referenceOnlyIssue, SECRET_REFERENCE_PLACEHOLDER, useCredentialReferencesOnly } from './credentialEntryMode'

// Field-level building blocks for the scenario and group override editor: a
// provenance badge and "Reset to inherited" action per field, a three-state
// boolean select, the masked-secret input, and a panel list of the overridden
// fields a panel's own controls do not show.

export function RuntimeFieldProvenanceBadge({ provenance, label }: { provenance: RuntimeValueProvenance; label?: string }) {
  return (
    <span className={`repository-status-pill runtime-field-provenance provenance-${provenance}`} data-provenance={provenance}>
      {label ?? RUNTIME_VALUE_PROVENANCE_LABELS[provenance]}
    </span>
  )
}

export function ResetToInheritedButton({ fieldLabel, onReset }: { fieldLabel: string; onReset: () => void }) {
  return (
    <button type="button" className="link-button runtime-override-reset" aria-label={`Reset to inherited (${fieldLabel})`} onClick={onReset}>
      Reset to inherited
    </button>
  )
}

export interface RuntimeOverrideFieldProps {
  /** Canonical override path the control edits. */
  path: string
  /** Field label, used in the reset action's accessible name. */
  label: string
  provenance: RuntimeValueProvenance
  /** Label shown for this layer's own provenance (e.g. "Scenario default" on the scenario mount). */
  badgeLabel?: string
  /** True when this layer overrides the path, so it can be reset. */
  overridden: boolean
  onReset: () => void
  wide?: boolean
  /** Why the server refused this field's value, shown beside the control. */
  error?: string
  /** Further override paths the control writes (see the editor's field renderer). */
  alsoPaths?: readonly string[]
  children: ReactNode
}

/**
 * A control with its provenance badge and, when this layer overrides it, a
 * reset action. Where the value below this layer comes from a script the
 * mount does not know, its inherit text says "Inherit (script value)".
 */
export function RuntimeOverrideField({ path, label, provenance, badgeLabel, overridden, onReset, wide, error, alsoPaths, children }: RuntimeOverrideFieldProps) {
  const paths = alsoPaths && alsoPaths.length > 0 ? [path, ...alsoPaths] : [path]
  const scriptValueUnknown = useInheritsUnknownScriptValue(paths)
  return (
    <div className={`runtime-override-field${wide ? ' scenario-browser-grid-wide' : ''}`} data-override-path={path} data-provenance={provenance}>
      <OverrideFieldPathsProvider paths={paths}>
        <ScriptValueInheritText unknown={scriptValueUnknown}>{children}</ScriptValueInheritText>
      </OverrideFieldPathsProvider>
      {error && <p className="runtime-override-field-error" role="alert">{error}</p>}
      <div className="runtime-override-field-meta">
        <RuntimeFieldProvenanceBadge provenance={provenance} label={badgeLabel} />
        {overridden && <ResetToInheritedButton fieldLabel={label} onReset={onReset} />}
      </div>
    </div>
  )
}

export interface TriStateOverrideSelectProps {
  label: string
  ariaLabel?: string
  /** This layer's override, or undefined when it inherits. */
  value: boolean | undefined
  /** What the field resolves to when this layer inherits. */
  inheritedValue: boolean
  /** The override paths the select edits, when it renders outside a RuntimeOverrideField. */
  paths?: readonly string[]
  /** The Inherit option where each script decides the value; defaults to INHERIT_SCRIPT_VALUE. */
  scriptValueInheritLabel?: string
  /** undefined returns the field to inherited. */
  onChange: (next: boolean | undefined) => void
  enabledLabel?: string
  disabledLabel?: string
  disabled?: boolean
  /** What the setting does, under the select (an option card's description). */
  hint?: ReactNode
}

/**
 * Inherit / Enabled / Disabled: an override can turn a field the lower layers
 * enable off (or the reverse), and Inherit returns it to the lower layers.
 */
export function TriStateOverrideSelect({
  label,
  ariaLabel,
  value,
  inheritedValue,
  paths,
  scriptValueInheritLabel = INHERIT_SCRIPT_VALUE,
  onChange,
  enabledLabel = 'Enabled',
  disabledLabel = 'Disabled',
  disabled,
  hint,
}: TriStateOverrideSelectProps) {
  // On a mount with no single script, Inherit resolves to each script's value.
  const scriptValueUnknown = useInheritsUnknownScriptValue(paths)
  return (
    <label>
      <span>{label}</span>
      <select
        className="settings-input"
        aria-label={ariaLabel ?? label}
        value={triStateSelectValue(value)}
        disabled={disabled}
        onChange={event => onChange(parseTriStateSelectValue(event.target.value))}
      >
        <option value="">{scriptValueUnknown ? scriptValueInheritLabel : `Inherit (${inheritedValue ? enabledLabel : disabledLabel})`}</option>
        <option value="true">{enabledLabel}</option>
        <option value="false">{disabledLabel}</option>
      </select>
      {hint && <small className="form-hint">{hint}</small>}
    </label>
  )
}

/**
 * The controller seals a credential typed into an override as a run secret,
 * and a browser group whose run holds secret material keeps no screenshots
 * or HAR (pixels and raw HAR cannot be scrubbed). A {{secret.NAME}} reference
 * is a project secret already; inheriting or clearing seals nothing.
 */
export const RUN_SECRET_EVIDENCE_HINT = 'Typed credentials are stored as run secrets; browser groups that use them keep no screenshots or HAR.'

function sealsTypedCredential(value: string | undefined, sealsValue?: (value: string) => boolean): boolean {
  if (value === undefined || value === '' || isProjectSecretReference(value)) return false
  // A masked stored value was sealed by the server; a typed one is sealed
  // only when the field's rule says it is credential material.
  return value === REDACTED_SECRET || !sealsValue || sealsValue(value)
}

function RunSecretEvidenceHint({ value, sealsValue }: { value: string | undefined; sealsValue?: (value: string) => boolean }) {
  if (!sealsTypedCredential(value, sealsValue)) return null
  return <span className="form-hint runtime-override-run-secret-hint">{RUN_SECRET_EVIDENCE_HINT}</span>
}

export interface SecretOverrideInputProps {
  label: string
  ariaLabel?: string
  /**
   * The override path the field edits. Inside the editor, what the field held
   * before typing (and a stored value to restore) then survives the control
   * unmounting while another group is open.
   */
  path?: string
  /** This layer's value: undefined inherits, REDACTED_SECRET is a stored secret, "" is an explicit clear. */
  value: string | undefined
  /** Whether a lower layer supplies a value this field would inherit. */
  inheritsValue: boolean
  /** Placeholder while a lower layer supplies the value; names the layers a surface has. */
  inheritedPlaceholder?: string
  /** undefined returns to inherited, "" clears, REDACTED_SECRET keeps the stored secret. */
  onChange: (next: string | undefined) => void
}

/** The secret placeholder while a lower layer (the script or the scenario) supplies the value. */
export const INHERIT_SECRET_FROM_LOWER_LAYER = 'Inherit (set by the script or scenario)'

/** What each action on a stored credential does, under the field. */
export const STORED_CREDENTIAL_ACTIONS_HINT = 'Typing replaces the stored value; erasing what you typed keeps it. Clear runs with no value. Reset to inherited uses the value from the layers below.'

/** The same, on a reference-only mount (a plan entry), which refuses a kept stored value. */
export const STORED_CREDENTIAL_REFERENCE_ONLY_HINT = `A stored value cannot be kept here: enter a ${SECRET_REFERENCE_PLACEHOLDER} reference, clear it to run with no value, or reset it to inherited.`

/**
 * The actions a field holding (or having held) this layer's stored masked
 * value offers: clear it, put it back after a clear or reset, and what each
 * action does. A reference-only mount refuses a kept or restored mask, so
 * there it offers no restore and says what the field takes instead.
 */
function StoredValueActions({ value, restorable: restorableValue, noun, label, onChange }: {
  value: string | undefined
  /** The field's label, so each action names the field it acts on. */
  label: string
  restorable: boolean
  noun: 'secret' | 'value'
  onChange: (next: string | undefined) => void
}) {
  const referencesOnly = useCredentialReferencesOnly()
  const stored = value === REDACTED_SECRET
  const restorable = restorableValue && !referencesOnly
  if (!stored && !restorable) return null
  return (
    <>
      {stored && (
        <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Clear stored ${noun} (${label})`} onClick={() => onChange('')}>
          Clear stored {noun}
        </button>
      )}
      {restorable && (
        <button type="button" className="link-button runtime-override-secret-restore" aria-label={`Restore stored ${noun} (${label})`} onClick={() => onChange(REDACTED_SECRET)}>
          Restore stored {noun}
        </button>
      )}
      <span className="form-hint runtime-override-stored-hint">{referencesOnly ? STORED_CREDENTIAL_REFERENCE_ONLY_HINT : STORED_CREDENTIAL_ACTIONS_HINT}</span>
    </>
  )
}

/**
 * A credential typed into an override. A stored one comes back masked and is
 * sent back as the mask (the server keeps it); typing replaces it, and Clear
 * sends "" so the server removes it. A cleared or reset stored secret can be
 * restored until the row is saved. A {{secret.NAME}} reference names a
 * project secret and is shown as text; on a reference-only mount (a plan
 * entry) every value is, and a typed credential is flagged beside the field.
 */
export function SecretOverrideInput({ label, ariaLabel, path, value, inheritsValue, inheritedPlaceholder = INHERIT_SECRET_FROM_LOWER_LAYER, onChange }: SecretOverrideInputProps) {
  const stored = value === REDACTED_SECRET
  const cleared = value === ''
  const emitFor = useValueBeforeTyping(value, path)
  const restorable = useStoredValueRestorable(value, path)
  const referencesOnly = useCredentialReferencesOnly()
  const issue = referenceOnlyIssue(value, referencesOnly)
  // The editor read keeps a project-secret reference readable; name the
  // secret the field binds.
  const boundSecret = value && isProjectSecretReference(value) ? /secret\.\s*([^}\s]+)/.exec(value)?.[1] : undefined
  const placeholder = stored
    ? 'Stored secret (unchanged)'
    : cleared
      ? 'Cleared'
      : referencesOnly
        ? SECRET_REFERENCE_PLACEHOLDER
        : inheritsValue
          ? inheritedPlaceholder
          : 'Inherit (not set)'
  return (
    <div className="runtime-override-input-field">
      <label>
        <span>{label}</span>
        <input
          className="settings-input"
          type={credentialShownAsText(value, referencesOnly) ? 'text' : 'password'}
          autoComplete="off"
          spellCheck={false}
          aria-label={ariaLabel ?? label}
          aria-invalid={issue ? true : undefined}
          value={stored || cleared ? '' : value ?? ''}
          placeholder={placeholder}
          // Emptying a typed value returns to what was there before typing: the
          // stored secret, the cleared state the user chose, or inherit.
          onChange={event => onChange(emitFor(event.target.value))}
        />
      </label>
      {issue && <span className="form-error" role="alert">{issue}</span>}
      {boundSecret && <span className="runtime-override-secret-reference">Uses project secret {boundSecret}</span>}
      {inheritsValue && value === undefined && (
        <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Override with no value (${label})`} onClick={() => onChange('')}>
          Override with no value
        </button>
      )}
      <StoredValueActions value={value} restorable={restorable} noun="secret" label={label} onChange={onChange} />
      {!referencesOnly && <RunSecretEvidenceHint value={value} />}
    </div>
  )
}

export interface MaskedTextOverrideInputProps {
  label: string
  /** The override path the field edits (see SecretOverrideInputProps.path). */
  path?: string
  /** This layer's value: undefined inherits, REDACTED_SECRET is a stored masked value, "" is an explicit clear. */
  value: string | undefined
  /** Placeholder while the field inherits. */
  inheritPlaceholder?: string
  /** Placeholder while the field holds the stored masked value. */
  storedPlaceholder?: string
  /** Whether a lower layer supplies a value; the field then offers "Override with no value". */
  inheritsValue?: boolean
  /** undefined returns to inherited, "" overrides with no value, REDACTED_SECRET keeps the stored value. */
  onChange: (next: string | undefined) => void
  /**
   * Whether a typed value is credential material the controller seals as a
   * run secret (a URL is only when it carries a credential). Omitted: every
   * typed value is.
   */
  sealsValue?: (value: string) => boolean
}

/**
 * A visible text field (a username) the server may return masked. A masked
 * stored value shows as a placeholder and is sent back as the mask until the
 * user types a replacement; erasing typed text restores the mask, and the
 * stored value can be cleared (run with no value) and restored again.
 */
export function MaskedTextOverrideInput({ label, path, value, inheritPlaceholder, storedPlaceholder = 'Stored value (unchanged)', inheritsValue, onChange, sealsValue }: MaskedTextOverrideInputProps) {
  const stored = value === REDACTED_SECRET
  const emitFor = useValueBeforeTyping(value, path)
  const restorable = useStoredValueRestorable(value, path)
  return (
    <div className="runtime-override-input-field">
      <label>
        <span>{label}</span>
        <input
          className="settings-input"
          type="text"
          autoComplete="off"
          aria-label={label}
          value={stored ? '' : value ?? ''}
          placeholder={stored ? storedPlaceholder : value === '' ? 'Cleared' : inheritPlaceholder}
          onChange={event => onChange(emitFor(event.target.value))}
        />
      </label>
      {inheritsValue && value === undefined && (
        <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Override with no value (${label})`} onClick={() => onChange('')}>
          Override with no value
        </button>
      )}
      <StoredValueActions value={value} restorable={restorable} noun="value" label={label} onChange={onChange} />
      <RunSecretEvidenceHint value={value} sealsValue={sealsValue} />
    </div>
  )
}

export interface ClearableTextOverrideInputProps {
  label: string
  /** The override path the field edits (see SecretOverrideInputProps.path). */
  path?: string
  /** This layer's value: undefined inherits, "" is an explicit override with no value. */
  value: string | undefined
  /** Whether a lower layer supplies a value this field would inherit. */
  inheritsValue: boolean
  inheritPlaceholder?: string
  multiline?: boolean
  /** The longest value the field accepts. */
  maxLength?: number
  /** undefined returns to inherited, "" overrides with no value. */
  onChange: (next: string | undefined) => void
}

/**
 * A plain text (or textarea) override with three states: inherit, a typed
 * value, or "Override with no value", which lists the path with no value so
 * the field runs empty instead of with what a lower layer sets. Erasing typed
 * text returns to the state before typing (the clear, or inherit).
 */
export function ClearableTextOverrideInput({ label, path, value, inheritsValue, inheritPlaceholder, multiline, maxLength, onChange }: ClearableTextOverrideInputProps) {
  const cleared = value === ''
  const emitFor = useValueBeforeTyping(value, path)
  const common = {
    className: 'settings-input',
    'aria-label': label,
    value: value ?? '',
    placeholder: cleared ? 'No value (overrides inherited)' : inheritPlaceholder,
    maxLength,
    onChange: (event: { target: { value: string } }) => onChange(emitFor(event.target.value)),
  }
  return (
    <div className="runtime-override-input-field">
      <label>
        <span>{label}</span>
        {multiline ? <textarea rows={4} {...common} /> : <input {...common} />}
      </label>
      {inheritsValue && value === undefined && (
        <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Override with no value (${label})`} onClick={() => onChange('')}>
          Override with no value
        </button>
      )}
    </div>
  )
}

export interface RuntimeOverridePanelListProps {
  entries: ReadonlyArray<{ path: string; value: unknown }>
  provenance: RuntimeValueProvenance
  badgeLabel?: string
  onReset: (path: string) => void
}

/**
 * Overridden fields of a panel that its own controls do not show, each with a
 * reset action, named by the field's label with its path beside it.
 */
export function RuntimeOverridePanelList({ entries, provenance, badgeLabel, onReset }: RuntimeOverridePanelListProps) {
  if (entries.length === 0) return null
  return (
    <div className="runtime-override-panel-list" data-testid="runtime-override-panel-list">
      <strong>Other overrides in this section</strong>
      <ul>
        {entries.map(entry => {
          // The name on screen is the setting's label; its path stays on hover for support.
          const label = effectiveRuntimeFieldLabel(entry.path)
          return (
            <li key={entry.path} data-override-path={entry.path}>
              <span className="runtime-override-panel-label" title={entry.path}>{label}</span>
              <span className="runtime-override-panel-value">{formatOverrideEntryValue(entry.path, entry.value)}</span>
              <RuntimeFieldProvenanceBadge provenance={provenance} label={badgeLabel} />
              <ResetToInheritedButton fieldLabel={label} onReset={() => onReset(entry.path)} />
            </li>
          )
        })}
      </ul>
    </div>
  )
}
