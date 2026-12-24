/* eslint-disable react-refresh/only-export-components -- This module exposes the shared editor context and its field controls together. */
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { ApiError, request } from '../hooks/apiClient'
import type { AppiumDevice, ScriptDefinition, ThinkTimeConfig } from '../types/scripts'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import type { EnterpriseArchiveFidelityReport, SecretBindingRequirement } from '../types/scriptImports'
import DeviceListEditor from './DeviceListEditor'
import { describeDeviceList } from './deviceListModel'
import type { ImportFinding } from './importReviewIssues'
import { IMPORT_RUNTIME_GROUP_ID_BY_LABEL, readSetting, resolveCanonicalRuntimeGroup, type CanonicalRuntimeGroup } from './importRuntimeSettingsModel'
import { importRefusesRestoring } from './importSettingCredentialMaterial'
import { importedSelectOptionLabel, parseLines } from './protocolRuntimeOptions'
import { KeyValueMapField } from './RuntimeConfigFieldControls'
import { runtimeSelectOptionLabel } from './runtime-settings/scenarioOverrideOptions'
import { defaultValueLabel } from './runtime-settings/runtimeEffectiveDefaults'
import { formatRuntimeUnitValue, runtimeUnitReadableHint } from './runtimeTiming'
import { canonicalThinkTimeType, thinkTimeConfigForType } from './thinkTimeConfig'
import './ImportSettingsTables.css'

export type SettingsResult = { fidelity_report?: EnterpriseArchiveFidelityReport; script: ScriptDefinition; import_draft_expires_at?: string; import_session_id?: string; expires_at?: string; validation_issues: string[]; findings: ImportFinding[]; readiness: { replay_ready: boolean; promotion_ready: boolean; unresolved_bindings?: number }; secret_binding_requirements: SecretBindingRequirement[] }
export type SettingChange = { path: string; parameter?: string; value: unknown }
/** `derived` names the think-time companions a Mode change queued, which the user did not type. */
type Editor = { changes: Record<string, SettingChange>; errors: Record<string, string>; derived?: Record<string, true> }
export type ImportDataView = 'parameters' | 'sources' | 'allocation'
type SettingsContextValue = {
 viewGeneration: number; dataView: ImportDataView; setDataView: (view: ImportDataView) => void
 /** The draft as this review opened it; applied edits are measured against it. */
 original: ScriptDefinition
 script: ScriptDefinition; disabled: boolean; busy: boolean; editors: Record<string, Editor>
 begin: (category: string) => void; cancel: (category: string) => void
 change: (category: string, field: SettingChange) => void; apply: (category: string) => Promise<void>
}
const Context = createContext<SettingsContextValue | null>(null)
export const settingKey = (change: Pick<SettingChange, 'path' | 'parameter'>) => change.parameter ? `${change.parameter}.${change.path}` : change.path
export const useImportSettings = () => useContext(Context)

const sameValue = (left: unknown, right: unknown) => JSON.stringify(left ?? null) === JSON.stringify(right ?? null)
const THINK_TIME_TYPE = 'config.think_time.type'
const THINK_TIME_COMPANIONS = ['mean_ms', 'std_ms', 'min_ms', 'max_ms', 'min_percent', 'max_percent'] as const
const isPlainObject = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value)

/**
 * Carries the review-open baseline across a rotation the settings editor did
 * not make (transport apply, guided repair): a setting the rotation left alone
 * keeps its review-open value, a setting it changed takes the new value.
 */
export function rebaseOriginalSetting(original: unknown, previous: unknown, next: unknown): unknown {
 if (isPlainObject(next) || isPlainObject(previous)) {
  const [base, before, after] = [original, previous, next].map(value => isPlainObject(value) ? value : {})
  const result: Record<string, unknown> = {}
  for (const key of new Set([...Object.keys(base), ...Object.keys(before), ...Object.keys(after)])) {
   const value = rebaseOriginalSetting(base[key], before[key], after[key])
   if (value !== undefined) result[key] = value
  }
  return Object.keys(result).length || isPlainObject(next) ? result : undefined
 }
 return sameValue(previous, next) ? original : next
}

// The same import keeps its name, protocol, project and source across in-review rotations.
const importIdentity = (script: ScriptDefinition) => JSON.stringify([script.project_id || '', script.name, script.protocol || '', script.metadata?.import?.source || ''])

/** True when a pending edit or an applied edit changed this path from the draft the review opened with. */
export function isSettingModified(context: SettingsContextValue | null, path: string): boolean {
 if (!context) return false
 if (Object.entries(context.editors).some(([category, editor]) => !category.startsWith('parameters:') && editor.changes[path])) return true
 return !sameValue(readSetting(context.script, path), readSetting(context.original, path))
}

// A validation issue that names another setting ("config.results.message_detail.mode
// must be ...") belongs on that setting's control as well as the category.
const ISSUE_PATH = /^(config(?:\.[A-Za-z0-9_]+)+)[\s:]/
function attachIssueToNamedSetting(errors: Record<string, string>): Record<string, string> {
 const issue = errors.category
 const path = issue?.match(ISSUE_PATH)?.[1]
 return path && !errors[path] ? { ...errors, [path]: issue } : errors
}

function resolveActiveEditorCategory(
 editors: Record<string, Editor> | undefined,
 category: string,
 path: string,
): string {
 if (!editors) return category
 if (editors[category]) return category
 const canonicalGroup = resolveCanonicalRuntimeGroup(category, path)
 if (editors[canonicalGroup]) return canonicalGroup
 if ((path === 'config.http.proxy_mode' || path.startsWith('config.http.proxy.')) && editors.HTTP) return 'HTTP'
 return category
}

export function ImportSettingsProvider({ script, identity, importSessionId, disabled, onApplied, onChangesApplied, onBusyChange, children }: {
 script: ScriptDefinition; disabled: boolean; onApplied?: (result: SettingsResult) => void; onBusyChange: (busy: boolean) => void; children: ReactNode
 /**
  * Receives the changes each successful apply sent, just before onApplied,
  * for a host that replays the reviewed changes on its own save (Bruno's
  * native commit builds the saved scripts server side).
  */
 onChangesApplied?: (changes: SettingChange[]) => void
 /**
  * Names the script under review (archive item and script index, say). A change
  * starts a new baseline even when two scripts share a name; without it the
  * provider falls back to the script's name, project, protocol and source.
  */
 identity?: string
 /**
  * The protected import session of a draft without a draft capability. The
  * apply replaces it and answers the new session, so a protected commit still
  * keeps the uploaded source.
  */
 importSessionId?: string
}) {
 const [editors, setEditors] = useState<Record<string, Editor>>({})
 const [viewGeneration, setViewGeneration] = useState(0)
 const [dataView, setDataView] = useState<ImportDataView>('parameters')
 const [original, setOriginal] = useState(script)
 const [busy, setBusy] = useState(false)
 const [announcement, setAnnouncement] = useState('')
 const token = script.metadata?.import?.preserved?.server_import_attestation_v1
 const scope = token ? `${script.project_id || ''}:${String(token)}` : script
 const current = useRef(scope); current.current = scope
 const mounted = useRef(true)
 const requestInFlight = useRef<object | null>(null)
 const appliedScript = useRef<ScriptDefinition | null>(null)
 const previousScope = useRef(scope)
 const previousIdentity = useRef(identity)
 // The draft as last rendered (this provider's own applies included), to tell which settings a rotation changed.
 const previousScript = useRef(script)
 useEffect(() => {
  const previous = previousScript.current
  previousScript.current = script
  const identityChanged = previousIdentity.current !== identity
  previousIdentity.current = identity
  if (previousScope.current === scope && !identityChanged) return
  previousScope.current = scope
  const applied = appliedScript.current
  // Importers may attach fresh preflight metadata to our result. Its actual
  // settings and action objects still identify this provider's own rotation.
  const ownRotation = !identityChanged && applied && applied.project_id === script.project_id && applied.config === script.config && applied.parameters === script.parameters && applied.actions === script.actions
  appliedScript.current = null
  requestInFlight.current = null
  setBusy(false)
  if (!ownRotation) {
   setEditors({}); setAnnouncement(''); setDataView('parameters'); setViewGeneration(generation => generation + 1)
   // A different import starts a new baseline; a rotation of this import keeps
   // earlier applied edits Modified and resettable to the imported value.
   setOriginal(baseline => identityChanged || importIdentity(previous) !== importIdentity(script) ? script : { ...script, config: rebaseOriginalSetting(baseline.config, previous.config, script.config) as ScriptDefinition['config'] })
  }
 }, [identity, scope, script])
 const notify = useRef(onBusyChange); notify.current = onBusyChange
 const pending = Object.keys(editors).length > 0
 useEffect(() => { notify.current(pending || busy) }, [pending, busy])
 useEffect(() => { mounted.current = true; return () => { mounted.current = false; requestInFlight.current = null; notify.current(false) } }, [])
 useEffect(() => {
  const warn = (event: BeforeUnloadEvent) => { if (pending) { event.preventDefault(); event.returnValue = '' } }
  window.addEventListener('beforeunload', warn); return () => window.removeEventListener('beforeunload', warn)
 }, [pending])
 const cancel = (category: string) => setEditors(previous => { const next = { ...previous }; delete next[category]; return next })
 async function apply(category: string) {
  const editor = editors[category]
  if (requestInFlight.current || busy || disabled || !editor || !onApplied) return
  const changes = Object.values(editor.changes)
  if (!changes.length) { cancel(category); return }
  const requestScope = current.current
  const operation = {}
  requestInFlight.current = operation
  const isCurrent = () => mounted.current && current.current === requestScope && requestInFlight.current === operation
  setBusy(true)
  const apiCategory =
   category !== 'Think time' && category in IMPORT_RUNTIME_GROUP_ID_BY_LABEL
    ? IMPORT_RUNTIME_GROUP_ID_BY_LABEL[category as CanonicalRuntimeGroup]
    : category
  try {
   const result = await request<SettingsResult>('/scripts/import/settings', { method: 'POST', body: JSON.stringify({ script, ...(importSessionId ? { import_session_id: importSessionId } : {}), category: apiCategory, changes }) })
   if (!isCurrent()) return
   cancel(category)
   appliedScript.current = result.script
   onChangesApplied?.(changes)
   onApplied(result)
   setAnnouncement('Settings applied to the draft. Review checks refreshed; replay must be run again.')
  } catch (error) {
   if (!isCurrent()) return
   const payload = error instanceof ApiError ? error.payload as { field_errors?: Record<string, string> } : undefined
   const errors = payload?.field_errors || { category: error instanceof Error ? error.message : 'Could not apply settings' }
   setEditors(previous => ({ ...previous, [category]: { ...editor, errors: attachIssueToNamedSetting(errors) } }))
  } finally { if (requestInFlight.current === operation) { requestInFlight.current = null; if (mounted.current) setBusy(false) } }
 }
 const value: SettingsContextValue = { viewGeneration, dataView, setDataView, original, script, editors, busy, disabled: disabled || !onApplied, apply, cancel,
  begin: category => setEditors(previous => ({ ...previous, [category]: previous[category] || { changes: {}, errors: {} } })),
  change: (category, field) => setEditors(previous => {
   const key = settingKey(field)
   const changes = { ...previous[category]?.changes }
   // A setting edited back to the draft's own value (an unset one included)
   // is no pending change: it is not Modified and Apply does not send it.
   const unchanged = field.value === undefined || (!field.parameter && sameValue(field.value, readSetting(script, field.path)))
   if (unchanged) delete changes[key]
   else changes[key] = field
   const errors = { ...previous[category]?.errors }
   delete errors[key]
   delete errors.category
   const derived = { ...previous[category]?.derived }
   // A value the user types is theirs, not a Mode companion.
   if (!field.parameter) delete derived[key]
   if (!field.parameter && field.path === THINK_TIME_TYPE) {
    // A Mode change replaces the companions the previous Mode change queued; a
    // reset (to imported or default) only removes them, leaving the draft's values.
    for (const path of Object.keys(derived)) { delete changes[path]; delete errors[path]; delete derived[path] }
    if (typeof field.value === 'string' && !unchanged) {
     const typed = (base: Partial<ThinkTimeConfig> | undefined) => {
      const merged: Partial<ThinkTimeConfig> = { ...base }
      for (const change of Object.values(changes)) if (!change.parameter && change.path.startsWith('config.think_time.') && change.path !== THINK_TIME_TYPE) Object.assign(merged, { [change.path.slice('config.think_time.'.length)]: change.value ?? undefined })
      return merged
     }
     const current = typed(script.config.think_time)
     // Back to the imported Mode restores the imported companions (an applied
     // Mode change may have dropped them), not fresh defaults for that Mode.
     const importedType = readSetting(original, THINK_TIME_TYPE)
     const restoresImported = typeof importedType === 'string' && canonicalThinkTimeType(importedType) === canonicalThinkTimeType(field.value)
     const next = thinkTimeConfigForType(restoresImported ? typed(original.config?.think_time) : current, field.value)
     for (const companion of THINK_TIME_COMPANIONS) {
      if (next[companion] !== current[companion]) {
       const path = `config.think_time.${companion}`
       changes[path] = { path, value: next[companion] ?? null }
       derived[path] = true
       delete errors[path]
      }
     }
    }
   }
   return { ...previous, [category]: { changes, errors, derived } }
  }) }
 return <Context.Provider value={value}>
  {pending && <div className="import-settings-pending" role="status"><span>Finish editing {Object.keys(editors).map(c => c.replace('parameters:', '')).join(', ')}. Apply or cancel in the table before saving or changing the import.</span><button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => setEditors({})}>Discard settings edits</button></div>}
  {announcement && <p role="status">{announcement}</p>}{children}
 </Context.Provider>
}

export function CategoryActions({ category }: { category: string }) {
 const context = useImportSettings()
 if (!context) return null
 const editor = context.editors[category]
 return <span className="import-category-actions">{editor ? <>
  <button type="button" className="btn btn-primary btn-sm" disabled={context.disabled || context.busy} onClick={() => void context.apply(category)}>{context.busy ? 'Applying…' : `Apply ${category.replace('parameters:', '')}`}</button>
  <button type="button" className="btn btn-secondary btn-sm" disabled={context.busy} onClick={() => context.cancel(category)}>Cancel</button>
 </> : <button type="button" className="btn btn-secondary btn-sm" disabled={context.disabled || context.busy} onClick={() => context.begin(category)}>Edit {category.replace('parameters:', '')}</button>}
 {editor?.errors.category && <span role="alert">{editor.errors.category}</span>}
 </span>
}

export function SettingValue({ category, path, parameter, value, label, type = 'text', options, readOnly = false, credentialReference = false, clearOnly = false, fallbackValue }: {
 category: string; path: string; parameter?: string; value: unknown; label: string; type?: string; options?: string[]; readOnly?: boolean
 /** A new value must be a Credentials reference; the imported value stays readable and editable. */
 credentialReference?: boolean
 /** Validation rejects any value: a stored value can only be removed. */
 clearOnly?: boolean
 /**
  * Shown, outside editing, while the draft leaves the setting unset; never
  * treated as the draft's value. A host that offers it as the value to apply
  * queues it when editing begins, so the control shows only what is queued.
  */
 fallbackValue?: unknown
}) {
 const context = useImportSettings()
 const key = settingKey({ path, parameter })
 const activeCategory = resolveActiveEditorCategory(context?.editors, category, path)
 const editor = context?.editors[activeCategory]
 const pendingValue = editor?.changes[key] ? editor.changes[key].value : value
 const currentValue = editor?.changes[key] ? pendingValue : editor && !readOnly ? value : value ?? fallbackValue
 if (path === SOAP_TIMESTAMP_TTL && !parameter) {
  const draftPresent = !!context && isSettingObject(readSetting(context.script, SOAP_TIMESTAMP))
  if (!editor || readOnly) return <span className="import-setting-value">{soapTimestampSummary(draftPresent, value)}</span>
  return <SoapTimestampSettingInput label={label} value={value} draftPresent={draftPresent} pending={editor.changes[key]} error={editor.errors[key]}
   disabled={context?.disabled || context?.busy} original={context?.original} change={next => context?.change(activeCategory, { path, value: next })} />
 }
 const unit = parameter ? undefined : runtimeConfigField(path)?.unit
 if (!editor || readOnly) return <span className="import-setting-value">{formatSettingValueInUnit(currentValue, unit, path)}</span>
 const change = (next: unknown) => context?.change(activeCategory, { path, parameter, value: next })
 const structured = type === 'key_value_map' || type === 'object_list' || type === 'object'
 const nonEmptyOptions = options?.filter(option => option !== '')
 const importedOption = value != null && value !== '' && !nonEmptyOptions?.includes(String(value)) ? String(value) : null
 const currentOutOfCatalog = currentValue != null && currentValue !== '' && !nonEmptyOptions?.includes(String(currentValue)) ? String(currentValue) : null
 const preservedOption = importedOption ?? currentOutOfCatalog
 const props = { 'aria-label': label, disabled: context?.disabled || context?.busy, 'aria-invalid': !!editor.errors[key] }
 // A map or list editor holds several inputs, so it sits in a group, not a label.
 const Shell = structured && !clearOnly ? 'div' : 'label'
 return <Shell className="import-setting-input" data-dsl-field={!parameter && path.startsWith('config.') ? path : undefined}>{Shell === 'label' && <span className="sr-only">{label}</span>}
  {clearOnly ? <span className="import-setting-value">{formatSettingValue(currentValue, path)}</span>
   : type === 'key_value_map' ? <KeyValueMapField label={label} path={path} value={stringMap(currentValue)} onChange={next => change(next ?? null)} keyPlaceholder="Name" valuePlaceholder="Value" addLabel="Add entry" />
   : path === DEVICE_LIST ? <DeviceListSettingInput script={context?.script} changes={editor.changes} disabled={props.disabled} value={currentValue} onChange={change} />
   : type === 'object_list' || type === 'object' ? <JsonSettingInput {...props} kind={type} value={currentValue} onChange={change} />
   : type === 'boolean' ? <select {...props} value={currentValue == null ? '' : String(currentValue)} onChange={e => change(e.target.value === '' ? null : e.target.value === 'true')}><option value="">{importDefaultLabel(path)}</option><option value="true">Enabled</option><option value="false">Disabled</option></select>
   : type === 'select' ? <select {...props} value={String(currentValue ?? '')} onChange={e => change(importedOption !== null && e.target.value === importedOption ? undefined : (e.target.value || null))}><option value="">{importDefaultLabel(path)}</option>{preservedOption ? <option value={preservedOption}>{importedSelectOptionLabel(path, preservedOption)}</option> : null}{nonEmptyOptions?.map(option => <option key={option} value={option}>{runtimeSelectOptionLabel(path, option) ?? option.replace(/_/g, ' ')}</option>)}</select>
   : type === 'lines' ? <LinesSettingInput {...props} value={currentValue} onChange={change} />
   : type === 'number' || type === 'signed' ? <NumberSettingInput {...props} signed={type === 'signed'} unit={unit} value={currentValue} placeholder={importDefaultLabel(path)} onChange={change} />
   : <input {...props} type="text" value={String(currentValue ?? '')} placeholder={importDefaultLabel(path)} onChange={e => change(e.target.value === '' ? null : e.target.value)} />}
  {credentialReference && <small className="import-settings-hint">{credentialReferenceHint(path)}</small>}
  {clearOnly && <small className="import-settings-hint">{clearOnlyHint(path)}</small>}
  {!parameter && <SettingResetActions path={path} label={label} draftValue={value} currentValue={pendingValue} onChange={change} disabled={props.disabled} acceptedOptions={clearOnly ? [] : type === 'select' ? nonEmptyOptions : undefined} credentialReference={credentialReference} removeLabel={clearOnly ? 'Remove value' : undefined} />}
  {editor.errors[key] && <span role="alert">{editor.errors[key]}</span>}
 </Shell>
}

/** Why a clear-only setting takes no new value, for the protocol it belongs to. */
function clearOnlyHint(path: string): string {
 if (path.startsWith('config.kafka.')) return 'Raw Kafka client properties are not executable, and validation rejects any value. A stored value can only be removed. Use the typed Kafka settings instead.'
 if (path.startsWith('config.java_http.')) return 'Embedded Java over HTTP does not support this setting, and validation rejects any value. A stored value can only be removed.'
 return 'Validation rejects any value for this setting. A stored value can only be removed.'
}

const DEVICE_LIST = 'config.appium.devices'

/** The Appium device list, whose rules read the provider and capabilities as this review has them. */
function DeviceListSettingInput({ script, changes, disabled, value, onChange }: {
 script?: ScriptDefinition; changes: Record<string, SettingChange>; disabled?: boolean; value: unknown; onChange: (next: unknown) => void
}) {
 const pending = (path: string) => changes[path] ? changes[path].value : script && readSetting(script, path)
 const map = (path: string) => { const found = pending(path); return isPlainObject(found) ? found : undefined }
 return <fieldset className="import-device-list" disabled={disabled}>
  <DeviceListEditor devices={Array.isArray(value) ? value as AppiumDevice[] : []} provider={String(pending('config.appium.provider.name') ?? '')}
   capabilities={map('config.appium.capabilities')} options={map('config.appium.provider.options')} rowClassName="import-device-row" onChange={next => onChange(next.length ? next : null)} />
 </fieldset>
}

const stringMap = (value: unknown): Record<string, string> | undefined => isPlainObject(value)
 ? Object.fromEntries(Object.entries(value).map(([entryKey, entryValue]) => [entryKey, typeof entryValue === 'string' ? entryValue : JSON.stringify(entryValue)]))
 : undefined

type InputProps = { 'aria-label': string; disabled?: boolean; 'aria-invalid': boolean }

/**
 * A number field. Text the browser cannot read as a number (a lone "-" or
 * "1e") queues nothing, so Apply never clears the value over it; the field
 * says it is invalid until the text is a number or empty.
 */
function NumberSettingInput({ value, onChange, signed, unit, placeholder, ...props }: InputProps & { value: unknown; signed: boolean; unit?: string; placeholder: string; onChange: (next: unknown) => void }) {
 const [badInput, setBadInput] = useState(false)
 // A millisecond or byte value reads at a glance beside the field ("45 s", "1 MiB").
 const hint = typeof value === 'number' ? runtimeUnitReadableHint(value, unit) : ''
 return <>
  <input {...props} aria-invalid={props['aria-invalid'] || badInput} type="number" min={signed ? undefined : 0} step="any" value={String(value ?? '')} placeholder={placeholder} onChange={e => {
   if (e.target.validity?.badInput) { setBadInput(true); return }
   setBadInput(false)
   onChange(e.target.value === '' ? null : Number(e.target.value))
  }} />
  {hint && !badInput && <small className="import-settings-hint" data-unit-hint aria-hidden="true">{hint}</small>}
  {badInput && <small className="import-settings-hint" role="alert">Enter a number, or clear the field for the default.</small>}
 </>
}

/**
 * A list of objects or an object edited as JSON. Only text that parses to the
 * expected shape is queued (empty text is unset); other text stays in the
 * field, marked invalid, and the last valid value remains the pending one.
 */
function JsonSettingInput({ value, onChange, kind, ...props }: InputProps & { value: unknown; kind: 'object_list' | 'object'; onChange: (next: unknown) => void }) {
 const stored = value == null ? '' : JSON.stringify(value, null, 2)
 const [draft, setDraft] = useState<{ text: string; error: string } | null>(null)
 const parse = (text: string): { value?: unknown; error: string } => {
  if (text.trim() === '') return { value: null, error: '' }
  try {
   const parsed: unknown = JSON.parse(text)
   if (kind === 'object' ? isPlainObject(parsed) : Array.isArray(parsed) && parsed.every(isPlainObject)) return { value: parsed, error: '' }
  } catch { /* reported below */ }
  return { error: kind === 'object' ? 'Enter a JSON object, such as {"name": "value"}.' : 'Enter a JSON list of objects, such as [{"name": "value"}].' }
 }
 const shown = draft && (draft.error || sameValue(parse(draft.text).value, value)) ? draft.text : stored
 const error = draft && shown === draft.text ? draft.error : ''
 return <>
  <textarea {...props} aria-invalid={props['aria-invalid'] || !!error} rows={4} spellCheck={false} value={shown} onBlur={() => { if (!error) setDraft(null) }} onChange={e => {
   const result = parse(e.target.value)
   setDraft({ text: e.target.value, error: result.error })
   if (!result.error) onChange(result.value)
  }} />
  {error && <small className="import-settings-hint" role="alert">{error}</small>}
 </>
}

const SOAP_TIMESTAMP = 'config.soap.ws_security.timestamp'
const SOAP_TIMESTAMP_TTL = 'config.soap.ws_security.timestamp.ttl_seconds'
const isSettingObject = (value: unknown) => typeof value === 'object' && value !== null && !Array.isArray(value)
const positiveSeconds = (value: unknown) => typeof value === 'number' && value > 0 ? value : null

function soapTimestampSummary(present: boolean, ttl: unknown): string {
 if (!present) return 'Not sent'
 const seconds = positiveSeconds(ttl)
 return seconds === null ? 'Sent, 300 s TTL (default)' : `Sent, ${seconds} s TTL`
}

/**
 * The WS-Security timestamp: the block's presence sends a wsu:Timestamp, so
 * the TTL row carries an explicit on/off control. The server removes the
 * timestamp when the TTL is cleared (null) and keeps it with the 300 s default
 * when the TTL is 0, so "on, default TTL" is sent as 0.
 */
function SoapTimestampSettingInput({ label, value, draftPresent, pending, error, disabled, original, change }: {
 label: string; value: unknown; draftPresent: boolean; pending?: SettingChange; error?: string; disabled?: boolean
 original?: ScriptDefinition; change: (next: unknown) => void
}) {
 // A pending change of null turns the timestamp off; any number keeps it on.
 const on = pending ? pending.value !== null : draftPresent
 const ttl = positiveSeconds(pending ? pending.value : value)
 // The change that represents a state, or undefined when it is the draft's own.
 const draftState = draftPresent ? positiveSeconds(value) ?? 0 : null
 const toChange = (state: number | null) => state === draftState ? undefined : state
 const currentState = on ? ttl ?? 0 : null
 const importedPresent = !!original && isSettingObject(readSetting(original, SOAP_TIMESTAMP))
 const importedState = original && importedPresent ? positiveSeconds(readSetting(original, SOAP_TIMESTAMP_TTL)) ?? 0 : null
 return <label className="import-setting-input"><span className="sr-only">{label}</span>
  <span><input type="checkbox" aria-label="Send WS-Security timestamp" checked={on} disabled={disabled} onChange={e => change(toChange(e.target.checked ? 0 : null))} /> Send WS-Security timestamp</span>
  {on && <input aria-label={label} type="number" min={1} step={1} disabled={disabled} aria-invalid={!!error} value={ttl === null ? '' : String(ttl)} placeholder="300 (default)"
   onChange={e => { const seconds = Number(e.target.value); change(toChange(e.target.value === '' || !Number.isFinite(seconds) || seconds <= 0 ? 0 : seconds)) }} />}
  <small className="import-settings-hint">{on ? 'Empty uses the 300 s (5 min) default TTL.' : 'No wsu:Timestamp header is sent.'}</small>
  {currentState !== importedState && <button type="button" className="btn btn-secondary btn-sm" disabled={disabled} aria-label={`Reset ${label} to imported value`} onClick={() => change(toChange(importedState))}>Reset to imported</button>}
  {error && <span role="alert">{error}</span>}
 </label>
}

/**
 * A list edited one entry per line. The change carries trimmed, non-blank
 * entries (an all-blank list is unset), while the raw text, a trailing new
 * line included, stays in the textarea until it loses focus.
 */
function LinesSettingInput({ value, onChange, ...props }: InputProps & { value: unknown; onChange: (next: unknown) => void }) {
 const stored = Array.isArray(value) ? value.map(String).join('\n') : ''
 const [draft, setDraft] = useState<string | null>(null)
 const shown = draft !== null && parseLines(draft).join('\n') === stored ? draft : stored
 return <textarea {...props} rows={3} value={shown} onBlur={() => setDraft(null)} onChange={e => {
  setDraft(e.target.value)
  const lines = parseLines(e.target.value)
  onChange(lines.length ? lines : null)
 }} />
}

/**
 * The hint under a setting whose new value must be a Credentials reference.
 * The imported value is script-sourced: it stays as it is and resubmits
 * unchanged; only a newly typed literal is refused.
 */
export function credentialReferenceHint(path: string): string {
 if (path === 'config.http.proxy.username' || path === 'config.browser.proxy.username') return 'Enter a Credentials reference such as {{secret.PROXY_USER}}. The import refuses a typed username.'
 return 'Enter a Credentials reference such as {{secret.NAME}} to change this value. The import refuses a newly typed value; the imported value can stay as it is.'
}

// Settings the draft must hold a value for: clearing them is a new validation
// issue the import refuses (config.base_url is empty), so they have no default.
const SETTINGS_WITHOUT_DEFAULT = new Set(['config.base_url'])

function SettingResetActions({ path, label, draftValue, currentValue, onChange, disabled, acceptedOptions, credentialReference = false, removeLabel }: {
 path: string; label: string; draftValue: unknown; currentValue: unknown; onChange: (next: unknown) => void; disabled?: boolean
 /** A select's accepted values; an imported value outside them cannot be sent back. */
 acceptedOptions?: string[]
 credentialReference?: boolean
 /** Replaces "Reset to default" for a clear-only setting. */
 removeLabel?: string
}) {
 const context = useImportSettings()
 if (!context) return null
 const importedValue = readSetting(context.original, path)
 // Back to the draft's own value drops the pending change instead of resending it.
 const restore = (target: unknown) => onChange(sameValue(draftValue, target) ? undefined : target ?? null)
 // The import refuses a select value outside its options, so an imported value
 // the draft no longer holds (legacy TLS 1.0, say) cannot be restored.
 const importedEmpty = importedValue == null || importedValue === ''
 const importedRejected = !!acceptedOptions && !importedEmpty && !acceptedOptions.includes(String(importedValue)) && !sameValue(draftValue, importedValue)
 // Once an apply replaced an imported typed credential (a proxy username, URL
 // userinfo, a sig= or other credential query parameter), sending it back
 // reads as a new typed credential unless the draft still carries that
 // material (on a masked URL setting, every part the masking hides: a short
 // token=ab or svc:@ userinfo counts), and the import refuses it. Dropping a
 // pending change still restores it.
 const importedCredentialLost = !sameValue(draftValue, importedValue) && importRefusesRestoring(importedValue, draftValue, credentialReference, path)
 const differsFromImported = !sameValue(currentValue, importedValue)
 // An unset imported value is the default: Reset to default covers it.
 const canResetImported = differsFromImported && !importedRejected && !importedCredentialLost && !importedEmpty
 const canResetDefault = currentValue != null && currentValue !== '' && !SETTINGS_WITHOUT_DEFAULT.has(path)
 if (!canResetImported && !canResetDefault && !(differsFromImported && (importedRejected || importedCredentialLost))) return null
 return <span className="import-setting-reset-actions">
  {differsFromImported && importedRejected && <small className="import-settings-hint">The imported value {String(importedValue)} is not a supported option, so it cannot be restored.{path.startsWith('config.http.tls.') ? ' Legacy TLS versions stay migrated.' : ''}</small>}
  {differsFromImported && importedCredentialLost && <small className="import-settings-hint">The imported value cannot be restored here because the import refuses a typed credential. Use a Credentials reference instead.</small>}
  {canResetImported && <button type="button" className="btn btn-secondary btn-sm" disabled={disabled} aria-label={`Reset ${label} to imported value`} onClick={() => restore(importedValue)}>Reset to imported</button>}
  {canResetDefault && <button type="button" className="btn btn-secondary btn-sm" disabled={disabled} aria-label={removeLabel ? `${removeLabel}: ${label}` : `Reset ${label} to default`} onClick={() => restore(null)}>{removeLabel ?? 'Reset to default'}</button>}
 </span>
}
/** What an unset setting runs with, in its option's words: "Default (60000)", "Default (Enabled)", else "Default". */
function importDefaultLabel(path: string): string {
 return defaultValueLabel(path, value => typeof value === 'boolean' ? (value ? 'Enabled' : 'Disabled') : runtimeSelectOptionLabel(path, String(value)) ?? String(value))
}

/** A stored value as the table shows it; a millisecond or byte number carries its unit and readable hint. */
export function formatSettingValueInUnit(value: unknown, unit: string | undefined, path?: string): string {
 return typeof value === 'number' && Number.isFinite(value) && unit ? formatRuntimeUnitValue(value, unit) : formatSettingValue(value, path)
}

/** A setting's value as review text; an unset one names the default it runs with when the path is given. */
export function formatSettingValue(value: unknown, path?: string): string {
 if (value == null || value === '') return path ? importDefaultLabel(path) : 'Default / not set'
 if (typeof value === 'boolean') return value ? 'Enabled' : 'Disabled'
 if (path === DEVICE_LIST && Array.isArray(value)) return describeDeviceList(value)
 if (Array.isArray(value)) {
  if (!value.some(item => item && typeof item === 'object')) return value.join(', ') || '(empty list)'
  // A list of objects: its size, and the names of the first entries.
  const names = value.map(item => isPlainObject(item) ? ['name', 'id', 'label', 'username', 'path'].map(name => item[name]).find(name => typeof name === 'string' && name.trim() !== '') : undefined).filter(Boolean)
  return `${entryCount(value.length)}${names.length ? `: ${previewList(names as string[])}` : ''}`
 }
 if (isPlainObject(value)) {
  const entries = Object.entries(value)
  return entries.length ? `${entryCount(entries.length)}: ${previewList(entries.map(([name, entry]) => `${name}=${typeof entry === 'string' ? entry : JSON.stringify(entry)}`))}` : '(no entries)'
 }
 return String(value)
}

const entryCount = (count: number) => `${count} ${count === 1 ? 'entry' : 'entries'}`
const previewList = (items: string[]) => items.slice(0, 3).join(', ') + (items.length > 3 ? ', …' : '')
