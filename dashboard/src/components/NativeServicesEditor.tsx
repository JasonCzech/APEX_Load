import { useState } from 'react'
import type { NativeTableDeclaration } from './nativeServicesModel'
import { nativeDeclarationErrors, NATIVE_TABLE_OPERATIONS, NATIVE_JAVA_EXAMPLES } from './nativeServicesModel'

export interface NativeServicesEditorProps {
  declarations?: NativeTableDeclaration[]
  onChange: (value: NativeTableDeclaration[]) => void
  alias?: string
  disabled?: boolean
  onOpenAlias?: (alias: string) => void
  onOpenRuntimeSettings?: () => void
}

// Most scripts declare no native services: the section then starts folded
// when shown inside Runtime settings, so it does not push the target fields
// down; one with declarations (or an alias-scoped view) opens directly.
export default function NativeServicesEditor({
  declarations = [],
  onChange,
  alias,
  disabled = false,
  onOpenAlias,
  onOpenRuntimeSettings,
}: NativeServicesEditorProps) {
  const scopedAlias = alias?.trim() || ''
  const scopedKey = scopedAlias.toLowerCase()
  const entries = declarations
    .map((declaration, index) => ({ declaration, index }))
    .filter(({ declaration }) => !scopedKey || declaration.alias.trim().toLowerCase() === scopedKey)
  const update = (index: number, patch: Partial<NativeTableDeclaration>) => onChange(declarations.map((value, position) => position === index ? { ...value, ...patch } : value))
  const errors = nativeDeclarationErrors(scopedKey ? entries.map(entry => entry.declaration) : declarations)
  const canAdd = !disabled && declarations.length < 16 && (!scopedKey || entries.length === 0)
  const [startOpen] = useState(declarations.length > 0)
  const body = (
    <>
      {!scopedAlias && (
        <p>Declare the live-table aliases and operations used by native Java or host JavaScript. Bind each alias in the scenario’s Data step. Declarations grant guest operations only; the runtime manages renewal and cleanup separately.</p>
      )}
      {scopedAlias && onOpenRuntimeSettings && (
        <div className="native-services-alias-actions">
          <button type="button" className="btn btn-sm btn-ghost" onClick={onOpenRuntimeSettings}>Open in Runtime settings</button>
        </div>
      )}
      {scopedAlias && entries.length === 0 && (
        <p className="parameter-info-help">Native Java or host JavaScript does not use this alias.</p>
      )}
      {errors.map(error => <p key={error} role="alert">{error}</p>)}
      {entries.map(({ declaration, index }, visibleIndex) => {
        const cleanAlias = declaration.alias.trim()
        return <fieldset key={index} disabled={disabled}><legend>Live-table declaration {scopedAlias ? visibleIndex + 1 : index + 1}</legend>
          {scopedAlias ? (
            <p>Alias <code>{declaration.alias}</code></p>
          ) : (
            <label>Alias<input maxLength={64} value={declaration.alias} disabled={disabled} onChange={event => update(index, { alias: event.target.value })} /></label>
          )}
          <div className="settings-grid">{NATIVE_TABLE_OPERATIONS.map(operation => <label key={operation}><input type="checkbox" disabled={disabled} checked={declaration.operations.includes(operation)} onChange={event => update(index, { operations: event.target.checked ? [...declaration.operations, operation] : declaration.operations.filter(value => value !== operation) })} />{operation.replace(/_/g, ' ')}</label>)}</div>
          <div className="native-services-declaration-actions">
            {!scopedAlias && onOpenAlias && cleanAlias && (
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => onOpenAlias(cleanAlias)}>Open in Data and parameters</button>
            )}
            <button type="button" className="btn btn-ghost" disabled={disabled} onClick={() => onChange(declarations.filter((_, position) => position !== index))}>Remove declaration {scopedAlias ? visibleIndex + 1 : index + 1}</button>
          </div>
        </fieldset>
      })}
      <button type="button" className="btn btn-secondary" disabled={!canAdd} onClick={() => onChange([...declarations, { alias: scopedAlias, operations: [] }])}>Add live-table declaration</button>
      {!scopedAlias && <>
        <details><summary>Native Java examples</summary>
          <p>Compile one example as <code>Actions.java</code> with the native <code>apexload.data</code> SDK. Declare the listed operations for <code>work</code> and bind a native queue with an <code>id</code> column. Use the runner’s init/action/end lifecycle; one-shot full lifecycle and background-thread callbacks are unsupported. These examples do not add permissions automatically.</p>
          {NATIVE_JAVA_EXAMPLES.map(example => <details key={example.name}><summary>{example.name}</summary><p>Required operations: {example.operations.join(', ')}.</p><textarea aria-label={`Java ${example.name.toLowerCase()} example`} rows={14} readOnly value={example.source} spellCheck={false} /></details>)}
        </details>
        <p>Java requires a runner advertising native callbacks. Host JavaScript requires an isolated worker with enforced memory limits; unsupported execution hosts refuse launch. Page JavaScript has no access to these services.</p>
      </>}
    </>
  )
  if (scopedAlias) {
    return (
      <section className="sub-section" aria-label={`Native code access to ${scopedAlias}`}>
        {body}
      </section>
    )
  }
  return (
    <section className="sub-section native-services-section" aria-label="Native script services">
      <details className="native-services-disclosure" open={startOpen} data-testid="native-services-disclosure">
        <summary><h3 className="native-services-heading">Native script services</h3> <span className="text-muted">{declarations.length === 0 ? 'None declared' : `${declarations.length} live-table ${declarations.length === 1 ? 'declaration' : 'declarations'}`}</span></summary>
        {body}
      </details>
    </section>
  )
}
