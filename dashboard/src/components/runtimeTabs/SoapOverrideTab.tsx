import { useState, type ReactNode } from 'react'
import { RuntimeSectionHeading } from './RuntimeHeadingContext'
import { useRuntimeCompanionRail } from '../runtime-settings/RuntimeCompanionRailContext'

import { type ScenarioRuntimeSettingsDraft } from '../../types'
import { type SOAPConfig } from '../../types/scripts'
import { runtimeConfigFieldDisplayLabel } from '../../types/generated/runtimeConfigCatalog'
import { inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { EMPTY_RUNTIME_DRAFT, resetOverrideField, setOverrideField } from '../runtimeSettingsModel'
import { defaultSOAPEnvelopeNamespace, syncSOAPEnvelopeNamespace } from '../scriptEditorRuntimeSettingsModel'
import { SoapNamespacesBodyModeBadge } from '../runtime-settings/SoapInactiveBadge'
import { MaskedTextOverrideInput, SecretOverrideInput, TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { isCredentialShapedValue } from '../runtime-settings/protocolCredentialLeaves'
import { requireHttpSoapOverrideFieldSpec } from '../runtime-settings/httpSoapOverrideFieldSpecs'

type Draft = ScenarioRuntimeSettingsDraft | undefined

export interface SoapOverrideTabProps {
  /** The SOAP section this layer runs with (inherited, with this layer's paths laid over). */
  effective: SOAPConfig
  /** The SOAP section the layers below supply. */
  inherited: SOAPConfig
  /** Whether this layer overrides a path, and the value it holds there. */
  overridden: (path: string) => boolean
  overrideValue: (path: string) => unknown
  /** Applies an edit through the runtime settings model (setOverrideField / resetOverrideField). */
  edit: (update: (draft: Draft) => ScenarioRuntimeSettingsDraft) => void
  /** Wraps a control with its provenance badge and reset action (onReset replaces the plain path reset).
   *  `ownsChildren` marks a control that also renders every path under its own. */
  renderField: (path: string, label: string, control: ReactNode, wide?: boolean, onReset?: () => void, ownsChildren?: boolean) => ReactNode
  /** The mount has no script of its own (scenario defaults, test overrides):
   *  each member script keeps its own namespaces below this layer. */
  scriptless?: boolean
  /** This layer lists soap.namespaces (or all of soap) whole, so it replaces
   *  the namespace map of every script below it. */
  namespacesListedWhole?: boolean
  /**
   * The canonical group's part to show: the envelope, namespaces and faults
   * (Protocol behavior & session) or WS-Security (Security, proxy & auth).
   * Unset shows both.
   */
  part?: 'envelope' | 'ws_security'
}

const VERSION = 'soap.version'
const FAIL_ON_FAULT = 'soap.fault_handling.fail_on_fault'
const FAIL_ON_FAULT_LABEL = runtimeConfigFieldDisplayLabel(FAIL_ON_FAULT) ?? FAIL_ON_FAULT
const NAMESPACES = 'soap.namespaces'
const TOKEN = 'soap.ws_security.username_token'
const TIMESTAMP = 'soap.ws_security.timestamp'
const TTL = 'soap.ws_security.timestamp.ttl_seconds'
// The option lists the debugger offers for the same fields (httpSoapOverrideFieldSpecs).
const SOAP_VERSION_CHOICES = requireHttpSoapOverrideFieldSpec(VERSION).options ?? []
const PASSWORD_TYPE_CHOICES = requireHttpSoapOverrideFieldSpec(`${TOKEN}.password_type`).options ?? []

const sameNamespaces = (a: Record<string, string>, b: Record<string, string>) => {
  const keys = Object.keys(a)
  return keys.length === Object.keys(b).length && keys.every(key => Object.prototype.hasOwnProperty.call(b, key) && a[key] === b[key])
}

/**
 * SOAP overrides for a group (or scenario default) whose scripts use the soap
 * protocol: envelope version, fault handling, namespaces and WS-Security. A
 * WS-Security password typed here follows the override secret lifecycle: a
 * stored one comes back as "[REDACTED]" and is sent back unchanged, "" clears it.
 */
export default function SoapOverrideTab({ effective, inherited, overridden, overrideValue, edit, renderField, scriptless, namespacesListedWhole, part }: SoapOverrideTabProps) {
  const companionRail = useRuntimeCompanionRail()
  const [newPrefix, setNewPrefix] = useState('')
  const [newUri, setNewUri] = useState('')
  // A prefix edit that would be empty or collide with another row stays local
  // (shown with an inline error) instead of rewriting the map and losing a row.
  const [prefixDrafts, setPrefixDrafts] = useState<Record<number, string>>({})

  const boolOverride = (path: string): boolean | undefined =>
    overridden(path) ? Boolean(overrideValue(path)) : undefined
  const setPath = (path: string, value: unknown) => edit(draft => setOverrideField(draft, path, value))
  const resetPath = (path: string) => edit(draft => resetOverrideField(draft, path))
  const setOrReset = (path: string, value: unknown) => (value === undefined ? resetPath(path) : setPath(path, value))

  const inheritedToken = inherited.ws_security?.username_token ?? {}
  // Any token leaf override makes the run carry a UsernameToken, and validation
  // then requires a username and password on it.
  const effectiveToken = effective.ws_security?.username_token
  const tokenNeedsUsername = Boolean(effectiveToken) && !effectiveToken?.username &&
    ['username', 'password', 'password_type', 'nonce', 'created'].some(leaf => overridden(`${TOKEN}.${leaf}`))
  const inheritedTimestamp = inherited.ws_security?.timestamp
  // The timestamp block's presence is what sends a wsu:Timestamp. This layer
  // turns it off by listing the block with no value (override_fields names
  // soap.ws_security.timestamp, the row carries none), and on by listing it
  // with a block; a TTL override alone also sends one.
  const ttlOverride = overridden(TTL) ? overrideValue(TTL) : undefined
  const timestampOff = overridden(TIMESTAMP) && overrideValue(TIMESTAMP) === undefined && ttlOverride === undefined
  const timestampOverride: boolean | undefined = timestampOff ? false : overrideValue(TIMESTAMP) !== undefined ? true : undefined
  // In the one Inherit format, like every other override input.
  const ttlPlaceholder = timestampOverride === true
    ? 'Inherit (default 300)'
    : inheritedTimestamp === undefined
      ? 'Inherit (not sent)'
      : inheritedTimestamp.ttl_seconds && inheritedTimestamp.ttl_seconds > 0 ? inh(inheritedTimestamp.ttl_seconds) : 'Inherit (default 300)'
  const setTimestamp = (next: boolean | undefined) => {
    if (next === undefined) {
      resetPath(TIMESTAMP)
      return
    }
    // The block is one override: Sent over an inherited timestamp keeps the
    // TTL it inherits instead of falling back to the 300 s default.
    const inheritedTTL = inheritedTimestamp?.ttl_seconds && inheritedTimestamp.ttl_seconds > 0 ? inheritedTimestamp.ttl_seconds : undefined
    const ttl = typeof ttlOverride === 'number' && ttlOverride > 0 ? ttlOverride : inheritedTTL
    setPath(TIMESTAMP, next ? (ttl === undefined ? {} : { ttl_seconds: ttl }) : undefined)
  }
  const namespaces = Object.entries(effective.namespaces ?? {})

  const inheritedNamespaces = inherited.namespaces ?? {}
  // A mount without a script cannot show what each script declares, so a
  // whole-map write there would silently replace every script's namespaces.
  // It edits key by key instead (soap.namespaces.PREFIX): an added prefix is
  // merged into each script's map, and removing a prefix a lower layer supplies
  // lists it with no value (the backend deletes that key). A row that already
  // lists the map whole keeps whole-map edits.
  const perKey = Boolean(scriptless) && !namespacesListedWhole
  const keyPath = (prefix: string) => `${NAMESPACES}.${prefix}`
  const hasKey = (record: Record<string, string>, key: string) => Object.prototype.hasOwnProperty.call(record, key)
  // Inherited prefixes this layer removed key by key: listed with no value.
  const removedPrefixes = perKey
    ? Object.keys(inheritedNamespaces).filter(prefix => !hasKey(effective.namespaces ?? {}, prefix) && overridden(keyPath(prefix)))
    : []
  /** Moves `draft` from the effective map to `next`. Namespaces are one override
   *  leaf at a mount with a script: the whole effective map is written, and
   *  removing the last entry over inherited namespaces writes an explicit empty
   *  map. Key by key otherwise (see perKey). */
  const applyNamespaces = (draft: Draft, next: Record<string, string>): ScenarioRuntimeSettingsDraft => {
    if (!perKey) {
      if (Object.keys(next).length === 0 && Object.keys(inheritedNamespaces).length === 0) return resetOverrideField(draft, NAMESPACES)
      return setOverrideField(draft, NAMESPACES, next)
    }
    const before = effective.namespaces ?? {}
    let updated: ScenarioRuntimeSettingsDraft = draft ?? { ...EMPTY_RUNTIME_DRAFT }
    for (const [prefix, uri] of Object.entries(next)) {
      if (hasKey(before, prefix) && before[prefix] === uri) continue
      updated = hasKey(inheritedNamespaces, prefix) && inheritedNamespaces[prefix] === uri
        ? resetOverrideField(updated, keyPath(prefix))
        : setOverrideField(updated, keyPath(prefix), uri)
    }
    for (const prefix of Object.keys(before)) {
      if (hasKey(next, prefix)) continue
      updated = hasKey(inheritedNamespaces, prefix)
        ? setOverrideField(updated, keyPath(prefix), undefined)
        : resetOverrideField(updated, keyPath(prefix))
    }
    return updated
  }
  const writeNamespaces = (next: Record<string, string>) => edit(draft => applyNamespaces(draft, next))
  const replaceNamespace = (index: number, prefix: string, uri: string) => {
    const next: Record<string, string> = {}
    namespaces.forEach(([key, value], position) => {
      if (position === index) next[prefix] = uri
      else next[key] = value
    })
    writeNamespaces(next)
  }
  const prefixError = (index: number, prefix: string): string | undefined => {
    const trimmed = prefix.trim()
    if (!trimmed) return 'A namespace prefix is required.'
    if (namespaces.some(([key], position) => position !== index && key === trimmed)) return `Prefix "${trimmed}" is already used.`
    return undefined
  }
  const editPrefix = (index: number, prefix: string, uri: string) => {
    if (prefixError(index, prefix)) {
      setPrefixDrafts(current => ({ ...current, [index]: prefix }))
      return
    }
    setPrefixDrafts(current => {
      const rest = { ...current }
      delete rest[index]
      return rest
    })
    replaceNamespace(index, prefix.trim(), uri)
  }
  const removeNamespace = (index: number) => {
    setPrefixDrafts({})
    writeNamespaces(Object.fromEntries(namespaces.filter((_, position) => position !== index)))
  }

  const usernameValue = overridden(`${TOKEN}.username`) ? String(overrideValue(`${TOKEN}.username`) ?? '') : undefined
  const passwordValue = overridden(`${TOKEN}.password`) ? String(overrideValue(`${TOKEN}.password`) ?? '') : undefined
  const inheritedVersion = inherited.version || '1.1'
  // Inheriting the version again also undoes the soapenv sync the version pick
  // made: soapenv goes back to the inherited version's envelope namespace, and
  // the namespaces override is dropped when that leaves exactly the inherited map.
  const inheritVersion = () => {
    const namespacesOverridden = overridden(NAMESPACES)
    const resynced = syncSOAPEnvelopeNamespace(inheritedVersion, effective.namespaces, effective.version || '1.1')
    // A soapenv entry the sync added over an inherited map without one goes too.
    const withoutAddedEnvelope = { ...resynced }
    if (!('soapenv' in inheritedNamespaces) && withoutAddedEnvelope.soapenv === defaultSOAPEnvelopeNamespace(inheritedVersion)) delete withoutAddedEnvelope.soapenv
    edit(draft => {
      const next = resetOverrideField(draft, VERSION)
      if (!namespacesOverridden) return next
      if (perKey) return applyNamespaces(next, withoutAddedEnvelope)
      if (sameNamespaces(resynced, inheritedNamespaces) || sameNamespaces(withoutAddedEnvelope, inheritedNamespaces)) return resetOverrideField(next, NAMESPACES)
      return sameNamespaces(resynced, effective.namespaces ?? {}) ? next : setOverrideField(next, NAMESPACES, resynced)
    })
  }

  return (
    <div className="runtime-soap-overrides" data-testid="runtime-soap-overrides" data-soap-part={part}>
      {part !== 'ws_security' && <>
      <RuntimeSectionHeading>Envelope</RuntimeSectionHeading>
      <div className="scenario-browser-grid">
        {renderField(VERSION, 'SOAP version', (
          <label>
            <span>SOAP version</span>
            <select
              className="settings-input"
              aria-label="SOAP version"
              value={overridden(VERSION) ? String(overrideValue(VERSION) ?? '') : ''}
              onChange={event => {
                const version = event.target.value
                if (!version) {
                  inheritVersion()
                  return
                }
                // Keep the soapenv prefix on the envelope namespace of the new
                // version when it still holds the previous version's default.
                const synced = syncSOAPEnvelopeNamespace(version, effective.namespaces, effective.version || '1.1')
                const namespacesChanged = JSON.stringify(synced) !== JSON.stringify(effective.namespaces ?? {})
                edit(draft => {
                  const next = setOverrideField(draft, VERSION, version)
                  return namespacesChanged && effective.namespaces && Object.keys(effective.namespaces).length > 0
                    ? applyNamespaces(next, synced)
                    : next
                })
              }}
            >
              <option value="">Inherit ({SOAP_VERSION_CHOICES.find(option => option.value === inheritedVersion)?.label ?? inheritedVersion})</option>
              {SOAP_VERSION_CHOICES.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ), false, inheritVersion)}
        {renderField(FAIL_ON_FAULT, FAIL_ON_FAULT_LABEL, (
          <TriStateOverrideSelect
            label={FAIL_ON_FAULT_LABEL}
            value={boolOverride(FAIL_ON_FAULT)}
            // An unset fail_on_fault is false: a 2xx response carrying a SOAP Fault passes (a 5xx still fails on its status).
            inheritedValue={Boolean(inherited.fault_handling?.fail_on_fault)}
            onChange={next => setOrReset(FAIL_ON_FAULT, next)}
          />
        ))}
      </div>

      <div className="sub-header">
        <RuntimeSectionHeading>Namespaces</RuntimeSectionHeading>
        <SoapNamespacesBodyModeBadge />
      </div>
      {renderField(NAMESPACES, 'Namespaces', (
        <div className="runtime-override-kv-table" role="group" aria-label="SOAP namespaces">
          {!companionRail && perKey && (
            <p className="form-hint" data-testid="soap-namespaces-merge-hint">
              Each script keeps its own namespaces. Prefixes added here are merged into each script's namespaces, and a prefix set here wins over the script's.
            </p>
          )}
          {scriptless && namespacesListedWhole && (
            <p className="form-hint" role="note" data-testid="soap-namespaces-replace-warning">
              This layer replaces each script's namespaces with the list below. Reset to inherited to merge prefixes into each script's namespaces instead.
            </p>
          )}
          {!companionRail && !scriptless && namespaces.length === 0 && removedPrefixes.length === 0 && <p className="form-hint">No namespaces. Generated envelopes use the version default.</p>}
          {namespaces.map(([prefix, uri], position) => {
            const draftPrefix = prefixDrafts[position]
            const error = draftPrefix === undefined ? undefined : prefixError(position, draftPrefix)
            return (
              <div key={position} className="runtime-override-kv-row">
                <input
                  className="settings-input"
                  aria-label={`Namespace ${position + 1} prefix`}
                  aria-invalid={error ? true : undefined}
                  value={draftPrefix ?? prefix}
                  onChange={event => editPrefix(position, event.target.value, uri)}
                />
                <input className="settings-input" aria-label={`Namespace ${position + 1} URI`} value={uri} onChange={event => replaceNamespace(position, prefix, event.target.value)} />
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  aria-label={`Remove namespace ${prefix || position + 1}`}
                  onClick={() => removeNamespace(position)}
                >
                  Remove
                </button>
                {error && <p className="form-error" role="alert" data-testid={`soap-namespace-prefix-error-${position}`}>{error} The saved prefix stays "{prefix}" until this is fixed.</p>}
              </div>
            )
          })}
          {removedPrefixes.map(prefix => (
            <div key={`removed-${prefix}`} className="runtime-override-kv-row runtime-override-kv-removed" data-override-path={keyPath(prefix)}>
              <code><s>{prefix}</s></code>
              <span className="form-hint">Removed for this layer</span>
              <button type="button" className="link-button runtime-override-reset" aria-label={`Reset to inherited (namespace ${prefix})`} onClick={() => resetPath(keyPath(prefix))}>
                Reset to inherited
              </button>
            </div>
          ))}
          <div className="runtime-override-kv-row">
            <input className="settings-input" aria-label="New namespace prefix" placeholder="Namespace prefix" value={newPrefix} onChange={event => setNewPrefix(event.target.value)} />
            <input className="settings-input" aria-label="New namespace URI" placeholder="Namespace URI" value={newUri} onChange={event => setNewUri(event.target.value)} />
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              disabled={!newPrefix.trim()}
              onClick={() => {
                writeNamespaces({ ...(effective.namespaces ?? {}), [newPrefix.trim()]: newUri.trim() })
                setNewPrefix('')
                setNewUri('')
              }}
            >
              Add namespace
            </button>
          </div>
        </div>
      ), true, undefined, true)}
      </>}

      {part !== 'envelope' && <>
      <RuntimeSectionHeading>WS-Security username token</RuntimeSectionHeading>
      <div className="scenario-browser-grid">
        {renderField(`${TOKEN}.username`, 'WS-Security username', (
          // A masked stored username is sent back unchanged until replaced;
          // erasing typed text sends the mask back, and it can be cleared and restored.
          <MaskedTextOverrideInput
            label="WS-Security username"
            path={`${TOKEN}.username`}
            value={usernameValue}
            storedPlaceholder="Stored username (unchanged)"
            inheritPlaceholder={inh(inheritedToken.username)}
            // The controller seals a typed username only when it is credential-shaped.
            sealsValue={isCredentialShapedValue}
            onChange={next => setOrReset(`${TOKEN}.username`, next)}
          />
        ))}
        {renderField(`${TOKEN}.password`, 'WS-Security password', (
          <SecretOverrideInput
            label="WS-Security password"
            path={`${TOKEN}.password`}
            value={passwordValue}
            inheritsValue={Boolean(inheritedToken.password)}
            onChange={next => setOrReset(`${TOKEN}.password`, next)}
          />
        ))}
        {renderField(`${TOKEN}.password_type`, 'Password type', (
          <label>
            <span>Password type</span>
            <select
              className="settings-input"
              value={overridden(`${TOKEN}.password_type`) ? String(overrideValue(`${TOKEN}.password_type`) ?? '') : ''}
              onChange={event => setOrReset(`${TOKEN}.password_type`, event.target.value || undefined)}
            >
              <option value="">Inherit ({PASSWORD_TYPE_CHOICES.find(option => option.value === (inheritedToken.password_type || 'text'))?.label ?? inheritedToken.password_type})</option>
              {PASSWORD_TYPE_CHOICES.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        ))}
        {renderField(`${TOKEN}.nonce`, 'Include nonce', (
          <TriStateOverrideSelect label="Include nonce" value={boolOverride(`${TOKEN}.nonce`)} inheritedValue={Boolean(inheritedToken.nonce)} onChange={next => setOrReset(`${TOKEN}.nonce`, next)} />
        ))}
        {renderField(`${TOKEN}.created`, 'Include created timestamp', (
          <TriStateOverrideSelect label="Include created timestamp" value={boolOverride(`${TOKEN}.created`)} inheritedValue={Boolean(inheritedToken.created)} onChange={next => setOrReset(`${TOKEN}.created`, next)} />
        ))}
      </div>
      {tokenNeedsUsername && (
        <p className="form-error" role="alert" data-testid="soap-token-needs-username">
          These overrides add a WS-Security username token, which needs a username and password. Set them here or in the script, or reset these overrides.
        </p>
      )}
      <RuntimeSectionHeading>WS-Security timestamp</RuntimeSectionHeading>
      <div className="scenario-browser-grid">
        {renderField(TIMESTAMP, 'Send WS-Security timestamp', (
          <TriStateOverrideSelect
            label="Send WS-Security timestamp"
            value={timestampOverride}
            inheritedValue={inheritedTimestamp !== undefined}
            enabledLabel="Sent"
            disabledLabel="Not sent"
            onChange={setTimestamp}
          />
        ))}
        {!timestampOff && renderField(TTL, 'Timestamp TTL (seconds)', (
          <label>
            <span>Timestamp TTL (seconds)</span>
            <input
              className="settings-input"
              type="number"
              min={1}
              value={overridden(TTL) ? String(overrideValue(TTL) ?? '') : ''}
              placeholder={ttlPlaceholder}
              onChange={event => {
                if (event.target.value === '') {
                  resetPath(TTL)
                  return
                }
                // 0 does not turn the timestamp off (the runtime reads it as the 300 s default), so only a positive TTL is written.
                const seconds = Math.trunc(Number(event.target.value))
                if (Number.isFinite(seconds) && seconds >= 1) setPath(TTL, seconds)
              }}
            />
          </label>
        ))}
      </div>
      {!companionRail && (
        <p className="form-hint">
          {timestampOff
            ? 'No wsu:Timestamp is sent, whatever the script or the layers below set.'
            : `A TTL override sends a wsu:Timestamp on every request${inheritedTimestamp === undefined ? ', although the script sends none' : ''}. Leave it empty to inherit; the default TTL is 300 s (5 min). Choose Not sent to turn the timestamp off.`}
        </p>
      )}
      </>}
    </div>
  )
}
