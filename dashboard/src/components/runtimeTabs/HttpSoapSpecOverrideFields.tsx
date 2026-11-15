import { Fragment, type ReactNode } from 'react'

import { INHERIT_NOT_SET, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { ParsedDraftInput } from '../ParsedDraftText'
import { MaskedTextOverrideInput, SecretOverrideInput, TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { ScriptValueInheritText } from '../runtime-settings/inheritedScriptValue'
import { useInheritsUnknownScriptValue } from '../runtime-settings/inheritedScriptValueState'
import { editorRuntimeFieldLabel } from '../runtime-settings/effectiveRuntimeSummaryModel'
import {
  httpSoapSharedControlPaths,
  httpSoapSpecDefaultOn,
  requireHttpSoapOverrideFieldSpec,
  type HttpSoapOverrideFieldSpec,
  type HttpSoapOverrideTab,
} from '../runtime-settings/httpSoapOverrideFieldSpecs'
import { DurationHint } from '../MillisecondsInput'

/** A comma-separated list: trimmed, non-empty entries. */
const parseCommaEntries = (text: string): string[] => text.split(',').map(entry => entry.trim()).filter(Boolean)
const formatCommaEntries = (entries: string[]): string => entries.join(', ')

/** The select value for a spec's explicitEmptyLabel choice; the select's own "" is Inherit. */
const EXPLICIT_EMPTY_OPTION = '__explicit_empty__'

/** What the scenario editor's layer exposes to the shared HTTP/SOAP control. */
export interface HttpSoapSpecOverrideContext {
  /** Whether this layer overrides a path, and the value it holds there. */
  overridden: (path: string) => boolean
  overrideValue: (path: string) => unknown
  /** This layer's boolean override (a covered path with no value follows the field's nil rule). */
  boolOverride: (path: string) => boolean | undefined
  /** This layer's string override ("" for a covered path with no value), undefined while it inherits. */
  stringOverride: (path: string) => string | undefined
  /** What a tri-state's Inherit resolves to, given the lower layers' and the effective value. */
  triInherited: (path: string, inheritedValue: boolean, effectiveValue: boolean) => boolean
  /** The value the layers below this one supply, and the value this layer runs with. */
  inheritedAt: (path: string) => unknown
  effectiveAt: (path: string) => unknown
  /** Sets one path on this layer; undefined returns it to inherited. */
  setPath: (path: string, value: unknown) => void
  /** Lists the path on this layer with the empty value (the explicit none). */
  setExplicitEmpty: (path: string) => void
  /** Wraps a control with its provenance badge and reset action. */
  renderField: (path: string, label: string, control: ReactNode) => ReactNode
  /** Why a control is read-only now (the cookie jar while each iteration is a new user), or undefined. */
  disabled?: (path: string) => boolean
}

/** An Inherit choice that names the inherited value by its option label. */
function inheritChoiceLabel(spec: HttpSoapOverrideFieldSpec, inherited: unknown): string {
  if (inherited === undefined || inherited === null || inherited === '') return INHERIT_NOT_SET
  const value = String(inherited)
  if (spec.formatInherited) return `Inherit (${spec.formatInherited(value)})`
  const wanted = value.trim().toLowerCase()
  return `Inherit (${spec.options?.find(option => option.value.toLowerCase() === wanted)?.label ?? value})`
}

/** A typed number for a field whose 0 means the engine default: 0 (or less) returns it to inherited. */
function zeroInheritsValue(raw: string): number | undefined {
  if (raw === '') return undefined
  const value = Math.trunc(Number(raw))
  return Number.isFinite(value) && value >= 1 ? value : undefined
}

type SpecControlProps = { spec: HttpSoapOverrideFieldSpec; label: string; ctx: HttpSoapSpecOverrideContext }

/** The spec's control; on a mount with no single script, its inherit text says the script decides. */
function SpecControl(props: SpecControlProps) {
  const scriptValueUnknown = useInheritsUnknownScriptValue([props.spec.path])
  return <ScriptValueInheritText unknown={scriptValueUnknown}>{specControl(props)}</ScriptValueInheritText>
}

function specControl({ spec, label, ctx }: SpecControlProps): ReactNode {
  const { path } = spec
  const overridden = ctx.overridden(path)
  const value = overridden ? ctx.overrideValue(path) : undefined
  const inherited = ctx.inheritedAt(path)
  const disabled = ctx.disabled?.(path) ?? false
  switch (spec.kind) {
    case 'number':
      if (spec.zeroInherits) {
        return (
          <label data-http-soap-spec={path}><span>{label}</span>
            <input className="settings-input" type="number" min={spec.min} max={spec.max} step={1}
              value={typeof value === 'number' && value ? value : ''}
              onChange={event => ctx.setPath(path, zeroInheritsValue(event.target.value))}
              placeholder={overridden && !value ? 'Engine default' : inh(inherited)} />
            {path.endsWith('_ms') && <DurationHint valueMs={typeof value === 'number' ? value : undefined} />}
          </label>
        )
      }
      return (
        <label data-http-soap-spec={path}><span>{label}</span>
          <input className="settings-input" type="number" min={spec.min ?? 0} max={spec.max}
            value={typeof value === 'number' ? value : ''}
            onChange={event => ctx.setPath(path, event.target.value === '' ? undefined : Number(event.target.value))}
            placeholder={inh(inherited)} />
          {path.endsWith('_ms') && <DurationHint valueMs={typeof value === 'number' ? value : undefined} />}
        </label>
      )
    case 'select': {
      const selected = overridden && spec.explicitEmptyLabel && !value ? EXPLICIT_EMPTY_OPTION : String(value ?? '')
      return (
        <label data-http-soap-spec={path}><span>{label}</span>
          <select className="settings-input" value={selected} disabled={disabled}
            onChange={event => (event.target.value === EXPLICIT_EMPTY_OPTION
              ? ctx.setExplicitEmpty(path)
              : ctx.setPath(path, event.target.value || undefined))}>
            <option value="">{inheritChoiceLabel(spec, inherited)}</option>
            {spec.explicitEmptyLabel && <option value={EXPLICIT_EMPTY_OPTION}>{spec.explicitEmptyLabel}</option>}
            {(spec.options ?? []).map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
      )
    }
    case 'tri': {
      const defaultOn = httpSoapSpecDefaultOn(path)
      const inheritedOn = defaultOn ? inherited !== false : Boolean(inherited)
      const effective = ctx.effectiveAt(path)
      const effectiveOn = defaultOn ? effective !== false : Boolean(effective)
      return (
        <div data-http-soap-spec={path}>
          <TriStateOverrideSelect label={label} value={ctx.boolOverride(path)}
            inheritedValue={ctx.triInherited(path, inheritedOn, effectiveOn)}
            enabledLabel={spec.enabledLabel} disabledLabel={spec.disabledLabel} disabled={disabled}
            onChange={next => ctx.setPath(path, next)} />
        </div>
      )
    }
    case 'username':
      return (
        <div data-http-soap-spec={path}>
          <MaskedTextOverrideInput label={label} path={path} value={ctx.stringOverride(path)} inheritPlaceholder={inh(inherited)}
            onChange={next => ctx.setPath(path, next)} />
        </div>
      )
    case 'secret':
      return (
        <div data-http-soap-spec={path}>
          <SecretOverrideInput label={label} path={path} value={ctx.stringOverride(path)} inheritsValue={Boolean(inherited)}
            onChange={next => ctx.setPath(path, next)} />
        </div>
      )
    case 'list': {
      const list = Array.isArray(value) ? value.map(String) : []
      const inheritedList = Array.isArray(inherited) ? inherited.map(String).join(', ') : undefined
      return (
        <label data-http-soap-spec={path}><span>{label}</span>
          <ParsedDraftInput className="settings-input" type="text" value={list} parse={parseCommaEntries} format={formatCommaEntries}
            onValue={entries => ctx.setPath(path, entries.length ? entries : undefined)}
            placeholder={inh(inheritedList)} />
          {spec.example && <small className="form-hint" data-field-example={path}>For example {spec.example}</small>}
        </label>
      )
    }
    case 'text':
    case 'url':
      return (
        <label data-http-soap-spec={path}><span>{label}</span>
          <input className="settings-input" type="text" value={String(value ?? '')}
            onChange={event => ctx.setPath(path, event.target.value || undefined)}
            placeholder={inh(inherited)} />
          {spec.example && <small className="form-hint" data-field-example={path}>For example {spec.example}</small>}
        </label>
      )
    default:
      throw new Error(`${path}: a ${spec.kind} field needs its own editor`)
  }
}

/** One HTTP or SOAP override field, rendered from its spec. */
function renderHttpSoapSpecField(path: string, ctx: HttpSoapSpecOverrideContext): ReactNode {
  const spec = requireHttpSoapOverrideFieldSpec(path)
  const label = editorRuntimeFieldLabel(spec.path)
  return ctx.renderField(spec.path, label, <SpecControl spec={spec} label={label} ctx={ctx} />)
}

/**
 * Every field of a tab the shared control renders, in spec order. `after`
 * places a tab's own notes after a field (the HTTP/3 issues after the HTTP
 * version).
 */
export function HttpSoapSpecOverrideFields({ tab, ctx, after = {} }: {
  tab: HttpSoapOverrideTab
  ctx: HttpSoapSpecOverrideContext
  after?: Readonly<Record<string, ReactNode>>
}) {
  return (
    <>
      {httpSoapSharedControlPaths(tab).map(path => (
        <Fragment key={path}>
          {renderHttpSoapSpecField(path, ctx)}
          {after[path]}
        </Fragment>
      ))}
    </>
  )
}

export default HttpSoapSpecOverrideFields
