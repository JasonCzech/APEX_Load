import { type ReactNode } from 'react'
import { RuntimeSectionHeading } from './RuntimeHeadingContext'

import { type ScenarioRuntimeSettingsDraft } from '../../types'
import { type AppiumDevice } from '../../types/scripts'
import { INHERIT_NOT_SET, inheritLabel, inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { resetOverrideField, setOverrideField } from '../runtimeSettingsModel'
import { ClearableTextOverrideInput, MaskedTextOverrideInput, SecretOverrideInput, TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { REDACTED_SECRET } from '../runtime-settings/scenarioOverrideValues'
import { protocolLeafSecretBearing } from '../runtime-settings/protocolCredentialLeaves'
import { RUNTIME_CONFIG_FIELDS, runtimeConfigField, runtimeConfigGroupLabel } from '../../types/generated/runtimeConfigCatalog'
import { CANONICAL_RUNTIME_GROUP_IDS, getCanonicalGroupForPath, type CanonicalRuntimeGroupId } from '../runtime-settings/canonicalRuntimeTaxonomy'
import { runtimeSelectOptionLabel } from '../runtime-settings/scenarioOverrideOptions'
import ListOverrideTextarea from './ListOverrideTextarea'
import MapOverrideEditor from './MapOverrideEditor'
import DeviceListOverrideField from './DeviceListOverrideField'
import { storedValueNotSupportedLabel } from '../protocolRuntimeOptions'
import SecretNameOverrideInput from './SecretNameOverrideInput'
import {
  PROTOCOL_OVERRIDE_CREDENTIAL_SOURCE_PAIRS,
  PROTOCOL_OVERRIDE_FIELD_SPECS,
  PROTOCOL_OVERRIDE_NUMBER_BOUNDS,
  PROTOCOL_OVERRIDE_OPTION_LABELS,
  protocolOverrideFieldLabel,
  PROTOCOL_OVERRIDE_PAIRED_PATHS,
  PROTOCOL_OVERRIDE_TAB_LABELS,
  protocolOverrideNumberIssue,
  protocolOverrideProfileDefault,
  protocolOverrideSpecShown,
  type ProtocolOverrideFieldSpec,
  type ProtocolOverrideSpecSection,
} from '../runtime-settings/protocolOverrideFieldSpecs'
import { RuntimeUnitHint } from '../MillisecondsInput'

type Draft = ScenarioRuntimeSettingsDraft | undefined

const CATALOG_GROUP_REFS = RUNTIME_CONFIG_FIELDS.map(field => ({ path: field.path, group: field.group }))

export interface ProtocolOverrideTabProps {
  section: ProtocolOverrideSpecSection
  /**
   * The value this layer runs with at a path, and the value the layers below
   * supply (scenario default, script, engine default). The host resolves both
   * through the shared runtime resolver (effectiveRuntimeValue), the same one
   * that picks each field's provenance badge.
   */
  effectiveAt: (path: string) => unknown
  inheritedAt: (path: string) => unknown
  /** Whether this layer overrides a path, and the value it holds there. */
  overridden: (path: string) => boolean
  overrideValue: (path: string) => unknown
  /** Applies an edit through the runtime settings model (setOverrideField / resetOverrideField). */
  edit: (update: (draft: Draft) => ScenarioRuntimeSettingsDraft) => void
  /**
   * Wraps a control with its provenance badge and reset action. `ownsChildren`
   * marks a map control, which also renders the per-key paths under it.
   */
  renderField: (path: string, label: string, control: ReactNode, wide?: boolean, onReset?: () => void, ownsChildren?: boolean) => ReactNode
  /** Limits the tab to these paths (the Java Env tab shows only the fields its own editor lacks). */
  paths?: readonly string[]
  /**
   * Shows only the fields of this canonical group, as the protocol's
   * sub-section inside that group: no group heading, and labels and
   * sub-headings without the protocol's name in front ("Client ID" under
   * Kafka, not "Kafka client ID").
   */
  groupId?: CanonicalRuntimeGroupId
  /**
   * The script protocols of the groups in scope, for provider-specific fields
   * (the Solace message VPN shows for a jms-solace group). Unset or empty
   * shows them all.
   */
  protocols?: readonly string[]
  /**
   * Whether effectiveAt reads one group's script config (default). A
   * scope-wide mount passes false: each member group's script decides its
   * mode, so mode-specific fields (Event Hubs processor, SMTP) all show.
   */
  valuesKnown?: boolean
  /** Suppresses inline catalog descriptions when paired with ScenarioRightRail Contextual help. */
  companionRail?: boolean
}

/** A label or sub-heading without a leading protocol name ("Kafka TLS" → "TLS" inside the Kafka sub-section). */
export function withoutProtocolPrefix(text: string, protocolLabel: string): string {
  if (!text.startsWith(`${protocolLabel} `)) return text === protocolLabel ? '' : text
  const rest = text.slice(protocolLabel.length + 1)
  return /^[a-z]/.test(rest) && !/^[a-z]+[A-Z]/.test(rest) ? rest.charAt(0).toUpperCase() + rest.slice(1) : rest
}

/** The canonical groups that hold at least one of a section's override fields. */
export function protocolOverrideSectionGroups(section: ProtocolOverrideSpecSection, paths?: readonly string[]): CanonicalRuntimeGroupId[] {
  const groups = new Set(PROTOCOL_OVERRIDE_FIELD_SPECS[section].filter(spec => !paths || paths.includes(spec.path)).map(protocolOverrideSpecGroup))
  return CANONICAL_RUNTIME_GROUP_IDS.filter(groupId => groups.has(groupId))
}

/**
 * An option's label: the override editor's own wording where it has no Author
 * equivalent, else the Author view's label for the same value, else the value.
 */
function optionLabel(path: string, value: string): string {
  const key = `${path}:${value}`
  return PROTOCOL_OVERRIDE_OPTION_LABELS[key] ?? runtimeSelectOptionLabel(path, value) ?? (value === '' ? 'Not set' : value)
}

/**
 * The canonical group a spec's field belongs to: its catalog row, else the
 * row holding it (a map key under its map), else Protocol behavior & session.
 */
function protocolOverrideSpecGroup(spec: ProtocolOverrideFieldSpec): CanonicalRuntimeGroupId {
  const exact = runtimeConfigField(`config.${spec.path}`)?.group
  if (exact) return exact
  return getCanonicalGroupForPath(spec.path, CATALOG_GROUP_REFS) ?? 'protocol_behavior_session'
}

/**
 * The select value of the catalog's "" choice. The select's own "" is Inherit,
 * so the explicit none (the path listed with no value) needs a value of its own.
 */
const NONE_OPTION_VALUE = '__apex_none__'

function hasText(value: unknown): boolean {
  return value !== undefined && value !== null && String(value) !== ''
}

/** A sentence-case label inside a sentence: "Database connection string" reads "database connection string"; acronyms and names (SASL, Event Hubs) stay. */
function inSentence(label: string): string {
  const [first, second] = label.split(' ')
  const plainWord = /^[A-Z][a-z]+$/.test(first ?? '')
  const nameContinues = second !== undefined && /^[A-Z]/.test(second)
  return plainWord && !nameContinues ? label.charAt(0).toLowerCase() + label.slice(1) : label
}

function asRecord(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

/**
 * Override controls for one runtime section, driven by the catalog field specs
 * (protocolOverrideFieldSpecs). Every control writes only its own path through
 * the runtime settings model, so a group pins exactly the leaves it edits;
 * maps are edited key by key (`kafka.properties.KEY`), so editing one property
 * never copies the script's other properties into the row. Credentials use the
 * override secret lifecycle: a stored one comes back as "[REDACTED]" and is
 * sent back unchanged, "" clears it.
 */
/**
 * The tab's content as a plain render function: the host calls it during its
 * own render, so every renderField call has run before the host lists the
 * section's remaining overrides.
 */
export function renderProtocolOverrideFields({ section, effectiveAt, inheritedAt, overridden, overrideValue, edit, renderField, paths, groupId, protocols = [], valuesKnown = true, companionRail = false }: ProtocolOverrideTabProps): ReactNode {
  const specs = PROTOCOL_OVERRIDE_FIELD_SPECS[section]
    .filter(spec => !paths || paths.includes(spec.path))
    .filter(spec => !groupId || protocolOverrideSpecGroup(spec) === groupId)
    // A provider- or mode-specific field shows where it applies, and wherever
    // this layer overrides it (so it can be reset).
    .filter(spec => protocolOverrideSpecShown(spec, { effectiveAt, protocols, valuesKnown, overridden }))
  const protocolLabel = PROTOCOL_OVERRIDE_TAB_LABELS[section]
  // Inside the protocol's own sub-section the protocol name is not repeated.
  const fieldLabel = (spec: ProtocolOverrideFieldSpec) => groupId ? withoutProtocolPrefix(protocolOverrideFieldLabel(spec), protocolLabel) : protocolOverrideFieldLabel(spec)
  const setPath = (path: string, value: unknown) => edit(draft => setOverrideField(draft, path, value))
  // Splitting a map this layer lists whole also lists the keys the layers below
  // supply, so the ones the row was clearing stay cleared.
  const lowerMapKeys = (mapPath: string) => Object.keys(asRecord(inheritedAt(mapPath)))
  const resetPath = (path: string) => edit(draft => resetOverrideField(draft, path, { lowerMapKeys }))
  const setOrReset = (path: string, value: unknown) => (value === undefined ? resetPath(path) : setPath(path, value))
  /** This layer's string at `path`: undefined inherits; a covered path with no value is an explicit "". */
  const stringOverride = (path: string): string | undefined => {
    if (!overridden(path)) return undefined
    const value = overrideValue(path)
    return value === undefined || value === null ? '' : String(value)
  }
  /**
   * The value shown while no layer sets `spec.path`: a profile-dependent engine
   * default (the eventhubs Kafka profile's SASL_SSL + PLAIN, from the effective
   * kafka.profile the host resolves), else the spec's documented default.
   */
  const fallbackFor = (spec: ProtocolOverrideFieldSpec) => protocolOverrideProfileDefault(spec.path, effectiveAt) ?? spec.defaultValue
  const placeholderFor = (spec: ProtocolOverrideFieldSpec) => {
    const fallback = fallbackFor(spec)
    return inh(inheritedAt(spec.path), inheritLabel(fallback))
  }

  // A paired field (the parameter delimiters) applies only together with its
  // partner, so setting one pins the other at its effective value.
  /** What typing a delimiter pins an unset or cleared partner at: the value below this layer, else the default. */
  const partnerPinValue = (partner: string) => {
    const below = inheritedAt(partner)
    return hasText(below) ? below : specs.find(spec => spec.path === partner)?.defaultValue
  }
  const setPaired = (path: string, value: unknown) => {
    const partner = PROTOCOL_OVERRIDE_PAIRED_PATHS[path]
    if (!partner) {
      setOrReset(path, value)
      return
    }
    if (value === undefined) {
      // Erasing one delimiter (backspacing it to retype) keeps a partner this
      // layer set apart from what would be pinned: discarding it would lose the
      // user's value. A partner equal to the pin value (the automatic pin, or a
      // value that changes nothing) resets with it, so an auto-pin never stays
      // pinned beside an inherited delimiter. This is decided from the row
      // alone, so a blur or remount between typing and erasing changes nothing.
      // The reset action (resetFor) still resets both, and a partner cleared
      // with the pair resets with it.
      const partnerValue = overrideValue(partner)
      const keepPartner = overridden(partner) && hasText(partnerValue) && String(partnerValue) !== String(partnerPinValue(partner) ?? '')
      edit(draft => keepPartner ? resetOverrideField(draft, path) : resetOverrideField(resetOverrideField(draft, path), partner))
      return
    }
    // "" on one delimiter ("Override with no value") clears the pair: the run
    // accepts both unset (the engine default) but refuses one empty and one set.
    if (value === '') {
      edit(draft => setOverrideField(setOverrideField(draft, path, ''), partner, ''))
      return
    }
    // A value on one delimiter pins the partner at its effective value, or, when
    // that is empty (this layer or one below cleared the pair), at the value
    // below this layer, else the default: never "" beside a set delimiter.
    const partnerCleared = overridden(partner) && !hasText(overrideValue(partner))
    const belowOrDefault = partnerPinValue(partner)
    const partnerValue = partnerCleared
      ? belowOrDefault
      : hasText(effectiveAt(partner)) ? effectiveAt(partner) : belowOrDefault
    edit(draft => {
      const next = setOverrideField(draft, path, value)
      return overridden(partner) && !partnerCleared ? next : setOverrideField(next, partner, partnerValue)
    })
  }
  /**
   * The warning under the unset half of a delimiter pair while the other half
   * is set at any layer: the run refuses one delimiter without the other.
   */
  const pairedWarning = (path: string): ReactNode => {
    const partner = PROTOCOL_OVERRIDE_PAIRED_PATHS[path]
    if (!partner || hasText(effectiveAt(path)) || !hasText(effectiveAt(partner))) return null
    return (
      <span className="form-error" role="alert" data-testid="java-vuser-delimiter-pair-warning">
        Set both delimiters or reset both: the run refuses one delimiter without the other.
      </span>
    )
  }
  const resetFor = (path: string) => {
    const partner = PROTOCOL_OVERRIDE_PAIRED_PATHS[path]
    return partner ? () => edit(draft => resetOverrideField(resetOverrideField(draft, path), partner)) : undefined
  }

  /**
   * The note under one half of a credential pair this layer sets while leaving
   * the other half alone: the run then clears that other half from below.
   */
  const credentialSourceHint = (path: string): ReactNode => {
    const sibling = PROTOCOL_OVERRIDE_CREDENTIAL_SOURCE_PAIRS[path]
    if (!sibling || !overridden(path) || !hasText(overrideValue(path)) || overridden(sibling)) return null
    const siblingSpec = PROTOCOL_OVERRIDE_FIELD_SPECS[section].find(candidate => candidate.path === sibling)
    if (!siblingSpec) return null
    return <span className="form-hint" data-credential-source-hint>{`Replaces the ${inSentence(siblingSpec.label)} from the layers below for this run.`}</span>
  }

  const control = (spec: ProtocolOverrideFieldSpec): ReactNode => {
    const label = fieldLabel(spec)
    const { path } = spec
    switch (spec.kind) {
      case 'bool': {
        // Most booleans in these sections are plain Go bools: the server drops
        // false (omitempty) and keeps the path, so a covered path with no value
        // is an explicit Disabled. websocket.reconnect is a *bool that keeps an
        // explicit false; the server reads a listed path with no value (a row
        // saved before it kept false) as Disabled too.
        const value = overridden(path) ? Boolean(overrideValue(path)) : undefined
        const below = inheritedAt(path)
        return (
          <TriStateOverrideSelect
            label={label}
            value={value}
            inheritedValue={below === undefined ? Boolean(spec.defaultValue) : Boolean(below)}
            onChange={next => setOrReset(path, next)}
          />
        )
      }
      case 'select': {
        // "" in the catalog options is an explicit none, distinct from Inherit:
        // it lists the path with no value. A stored row listing a path with no
        // value reads as that choice even where the catalog offers none.
        const stored = stringOverride(path)
        const options = spec.options ?? []
        // The validator trims and lower-cases these values, so a stored SASL_SSL
        // (an API or import row) is the sasl_ssl choice; the row is unchanged
        // until the select is edited.
        const current = stored === undefined ? undefined
          : options.find(option => option !== '' && option.toLowerCase() === stored.trim().toLowerCase()) ?? stored
        const offersNone = options.includes('') || current === ''
        // A stored value the list no longer offers (one the validator refuses
        // here) stays visible so it can be cleared, but cannot be chosen anew.
        const storedOutside = current !== undefined && current !== '' && !options.includes(current)
        const inherited = inheritedAt(path)
        const profileDefault = protocolOverrideProfileDefault(path, effectiveAt)
        const below = String((profileDefault !== undefined && !hasText(inherited) ? profileDefault : inherited) ?? spec.defaultValue ?? '')
        // Under a profile that fills "" in (eventhubs: kafka.go turns an empty
        // mechanism into PLAIN and an empty protocol into SASL_SSL), the explicit
        // no-value choice runs with that default, not with no SASL or plaintext.
        const noneLabel = profileDefault !== undefined ? `No value (profile default: ${optionLabel(path, String(profileDefault))})` : optionLabel(path, '')
        return (
          <label>
            <span>{label}</span>
            <select
              className="settings-input"
              aria-label={label}
              value={current === undefined ? '' : current === '' ? NONE_OPTION_VALUE : current}
              onChange={event => {
                const next = event.target.value
                if (next === '') resetPath(path)
                else setPath(path, next === NONE_OPTION_VALUE ? '' : next)
              }}
            >
              <option value="">{below ? inheritLabel(optionLabel(path, below)) : INHERIT_NOT_SET}</option>
              {offersNone && <option value={NONE_OPTION_VALUE}>{noneLabel}</option>}
              {storedOutside && <option value={current}>{storedValueNotSupportedLabel(current)}</option>}
              {options.filter(option => option !== '').map(option => <option key={option} value={option}>{optionLabel(path, option)}</option>)}
            </select>
          </label>
        )
      }
      case 'number': {
        // A listed field with no stored value is the 0 the backend applies (the
        // model reads it back as 0), never the inherited value. Every number
        // field is a Go int: a typed fraction is truncated.
        const bounds = PROTOCOL_OVERRIDE_NUMBER_BOUNDS[path]
        const issue = overridden(path) ? protocolOverrideNumberIssue(path, overrideValue(path)) : undefined
        return (
          <label>
            <span>{label}</span>
            <input
              className="settings-input"
              type="number"
              min={bounds?.min ?? 0}
              max={bounds?.max}
              step={1}
              aria-label={label}
              aria-invalid={issue ? true : undefined}
              value={stringOverride(path) ?? ''}
              placeholder={placeholderFor(spec)}
              onChange={event => setPaired(path, event.target.value === '' ? undefined : Math.max(0, Math.trunc(Number(event.target.value)) || 0))}
            />
            <RuntimeUnitHint path={path} value={Number(overridden(path) ? overrideValue(path) : inheritedAt(path)) || undefined} />
            {issue && <span className="form-error" role="alert">{issue}</span>}
          </label>
        )
      }
      case 'secret':
        return (
          <>
            <SecretOverrideInput
              label={label}
              path={path}
              value={stringOverride(path)}
              inheritsValue={Boolean(inheritedAt(path))}
              onChange={next => setOrReset(path, next)}
            />
            {credentialSourceHint(path)}
          </>
        )
      case 'identity':
      case 'url':
        return (
          <MaskedTextOverrideInput
            label={label}
            path={path}
            value={stringOverride(path)}
            inheritPlaceholder={placeholderFor(spec)}
            inheritsValue={hasText(inheritedAt(path))}
            onChange={next => setOrReset(path, next)}
            sealsValue={spec.kind === 'url' ? typed => protocolLeafSecretBearing({ path, fieldPath: path, kind: 'url', value: typed }) : undefined}
          />
        )
      case 'secret_name':
        return (
          <>
            <SecretNameOverrideInput
              key={path}
              label={label}
              path={path}
              value={stringOverride(path)}
              inheritPlaceholder={inh(inheritedAt(path), 'Inherit (secret name or {{secret.NAME}})')}
              inheritsValue={hasText(inheritedAt(path))}
              onChange={next => setOrReset(path, next)}
            />
            {credentialSourceHint(path)}
          </>
        )
      case 'list':
      case 'brokers': {
        const listed = overridden(path) ? (overrideValue(path) as string[] | undefined) ?? [] : undefined
        const below = (inheritedAt(path) as string[] | undefined) ?? []
        const masked = spec.kind === 'brokers' && (listed ?? []).some(broker => broker.includes(REDACTED_SECRET))
        // Erasing the typed entries returns to inherited; "Override with no entries"
        // holds an empty list that clears the inherited one. An empty broker list
        // is not runnable, so only other lists offer the clear.
        const clearable = spec.kind === 'list'
        return (
          <div className="runtime-override-input-field">
            <label>
              <span>{label}</span>
              <ListOverrideTextarea
                label={label}
                listed={listed}
                placeholder={listed !== undefined && listed.length === 0 ? 'No entries (overrides inherited)' : below.length > 0 ? inh(below.join(', ')) : 'Inherit (not set; one per line)'}
                onList={next => setOrReset(path, next.length === 0 ? undefined : next)}
              />
            </label>
            {clearable && listed === undefined && below.length > 0 && (
              <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Override with no entries (${label})`} onClick={() => setPath(path, [])}>
                Override with no entries
              </button>
            )}
            {masked && (
              <span className="form-hint">
                Masked brokers keep their stored credentials only while the rest of the list is unchanged. After any other edit, re-enter the credential brokers.
              </span>
            )}
          </div>
        )
      }
      case 'devices':
        return (
          <DeviceListOverrideField
            label={label}
            inherited={(inheritedAt(path) as AppiumDevice[] | undefined) ?? []}
            listed={overridden(path) ? (overrideValue(path) as AppiumDevice[] | undefined) ?? [] : undefined}
            // A scope-wide mount does not know each group's provider, so it offers every field.
            provider={String(effectiveAt('appium.provider.name') || (valuesKnown ? '' : 'any'))}
            capabilities={asRecord(effectiveAt('appium.capabilities'))}
            options={asRecord(effectiveAt('appium.provider.options'))}
            onChange={next => setPath(path, next)}
          />
        )
      case 'map':
      case 'capabilities':
        return <MapOverrideEditor spec={spec} effective={asRecord(effectiveAt(path))} inherited={asRecord(inheritedAt(path))} overridden={overridden} setPath={setPath} resetPath={resetPath} />
      case 'textarea':
      default: {
        // Three states: inherit, a value, or listed with no value (the clear).
        return (
          <>
            <ClearableTextOverrideInput
              label={label}
              path={path}
              value={stringOverride(path)}
              inheritsValue={hasText(inheritedAt(path))}
              inheritPlaceholder={placeholderFor(spec)}
              multiline={spec.kind === 'textarea'}
              maxLength={spec.maxLength}
              onChange={next => setPaired(path, next)}
            />
            {pairedWarning(path)}
          </>
        )
      }
    }
  }

  // The tab lays its fields out in the canonical groups the catalog assigns
  // them (as the Author view's protocol sections do), each group holding the
  // fields' catalog subgroups, so a group pill lands on its own sub-group.
  const canonicalGroups: Array<{ id: CanonicalRuntimeGroupId; subgroups: Array<{ name: string; specs: ProtocolOverrideFieldSpec[] }> }> = []
  for (const canonicalGroupId of CANONICAL_RUNTIME_GROUP_IDS) {
    const subgroups: Array<{ name: string; specs: ProtocolOverrideFieldSpec[] }> = []
    for (const spec of specs) {
      if (protocolOverrideSpecGroup(spec) !== canonicalGroupId) continue
      // A remove-only map can only take away what the layers below supply, so
      // it is shown only while they supply (or this layer removed) an entry.
      if (spec.removeOnly && Object.keys(asRecord(inheritedAt(spec.path))).length === 0 && Object.keys(asRecord(effectiveAt(spec.path))).length === 0 && !overridden(spec.path)) continue
      const name = groupId ? withoutProtocolPrefix(spec.group ?? '', protocolLabel) : spec.group ?? ''
      const existing = subgroups.find(subgroup => subgroup.name === name)
      if (existing) existing.specs.push(spec)
      else subgroups.push({ name, specs: [spec] })
    }
    if (subgroups.length > 0) canonicalGroups.push({ id: canonicalGroupId, subgroups })
  }

  return (
    <div className="runtime-protocol-overrides" data-testid={`runtime-${section}-overrides`}>
      {canonicalGroups.map(group => (
        <div key={group.id} className="runtime-protocol-override-group" data-canonical-group={group.id}>
          {!groupId && <RuntimeSectionHeading>{runtimeConfigGroupLabel(group.id)}</RuntimeSectionHeading>}
          {group.subgroups.map(subgroup => (
            <section key={subgroup.name || 'fields'}>
              {/* One level below the sub-section heading above it: the canonical group heading when the tab shows several groups, else the protocol's panel heading. */}
              {subgroup.name && (
                <RuntimeSectionHeading sub={!groupId} className="runtime-protocol-override-subheading">{subgroup.name}</RuntimeSectionHeading>
              )}
              <div className="scenario-browser-grid">
                {subgroup.specs.map(spec => {
                  const owns = spec.kind === 'map' || spec.kind === 'capabilities'
                  const wide = owns || spec.kind === 'textarea' || spec.kind === 'list' || spec.kind === 'brokers' || spec.kind === 'devices'
                  // A curated hint (the Solace message VPN) wins over the catalog description.
                  // When paired with ScenarioRightRail Contextual help, catalog descriptions
                  // render in the companion panel instead of repeating in narrow grid cells.
                  const help = companionRail ? undefined : (spec.help ?? runtimeConfigField(spec.path)?.description)
                  const body = help
                    ? <>{control(spec)}<small className="form-hint runtime-override-field-help" data-testid={`protocol-override-help-${spec.path}`} data-field-help={spec.path}>{help}</small></>
                    : control(spec)
                  return renderField(spec.path, fieldLabel(spec), body, wide, resetFor(spec.path), owns)
                })}
              </div>
            </section>
          ))}
        </div>
      ))}
    </div>
  )
}
