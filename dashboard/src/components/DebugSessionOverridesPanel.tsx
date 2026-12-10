import { useEffect, useMemo, useRef, useState } from 'react'
import './DebugSessionOverridesPanel.css'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { RuntimeSettingsEditor } from './runtime-settings/RuntimeSettingsEditor'
import type { CanonicalRuntimeGroupId } from './runtime-settings/canonicalRuntimeTaxonomy'
import {
  MaskedTextOverrideInput,
  RuntimeOverrideField,
  RuntimeOverridePanelList,
  SecretOverrideInput,
  TriStateOverrideSelect,
} from './runtime-settings/ScenarioOverrideFields'
import { formatOverrideValue } from './runtime-settings/scenarioOverrideValues'
import { runtimeFieldEffectiveDefault } from './runtime-settings/runtimeEffectiveDefaults'
import {
  browserEmulationUserAgent,
  DEBUG_MULTI_VUSER_PACING_LABEL,
  DEBUG_PACING_SKIPPED_LABEL,
  DEBUG_SESSION_PRECEDENCE,
  effectiveDebugValue,
  hasPacingSessionOverride,
  inheritedDebugValue,
  isSessionOverridden,
  resetSessionOverride,
  scriptDefaultHeaderValue,
  sessionOverrideCount,
  sessionOverridePaths,
  sessionOverrideProvenance,
  sessionOverrideValue,
  setSessionOverride,
  type DebugSessionOverrideDraft,
} from './debugSessionOverrides'
import {
  DEBUG_HEADER_EDITOR_LABEL,
  DEBUG_HEADER_MAP_PATH,
  DEBUG_SESSION_OVERRIDE_SCOPE,
  debugOverrideFieldsFor,
  debugOverrideSearchFields,
  isDebugHttpLikeProtocol,
  pacingModeUsesField,
  sessionHeaderOverrides,
  sessionPromotePreview,
  thinkTimeModeUsesField,
  unrenderedSessionOverrides,
  type DebugOverrideFieldSpec,
} from './debugSessionOverrideFields'
import { concurrencyDebugProtocolUnsupportedReason } from './debugConcurrencyModel'
import { ENGINE_DEFAULTS_FALLBACK } from './debugEngineDefaults'
import { RuntimeUnitHint } from './MillisecondsInput'
import FieldHelpTip from './ux/FieldHelpTip'

// The debugger's session runtime overrides, in the shared runtime settings
// editor (debug mode): temporary values for the next debug run only. Edits stay
// in the debugger's session options; script.config is never touched until the
// user promotes them through the Author edit path.

export interface DebugSessionOverridesPanelProps {
  script: ScriptDefinition
  overrides?: DebugSessionOverrideDraft
  onChange: (next: DebugSessionOverrideDraft | undefined) => void
  /** A run is live: overrides apply to the next run, so they stay read-only now. */
  disabled: boolean
  /**
   * The run sends no script body: the script is saved, has no unsaved edits and
   * its stored revision is known (see storedSessionSendsScriptBody).
   */
  storedUnmodified: boolean
  /** Debug options skip think time, so think-time overrides have no effect. */
  ignoreThinkTime: boolean
  engineDefaults?: ScriptConfig
  /** Writes the overrides into script.config (marks the script modified), then clears them. */
  onPromote?: () => number
  /** Why Promote is unavailable right now (for example, unapplied Source edits); the overrides stay. */
  promoteDisabledReason?: string
  /** The debugger's Runtime overrides entry opened the panel: bring it into view and focus its search. */
  focusRequested?: boolean
  onFocusHandled?: () => void
  onSelectField?: (path: string | null) => void
  onActiveGroupChange?: (group: CanonicalRuntimeGroupId) => void
  /** Compact variant inside #debug-session-options keeps Base URL + active override list and links out to full Runtime settings. */
  variant?: 'compact' | 'full'
  /** Hides the inner heading when hosted inside a parent disclosure summary. */
  hideHeader?: boolean
  /** Hides the footer Clear session overrides button when the workspace header already owns Reset session overrides. */
  hideResetButton?: boolean
  onOpenAllOverrides?: () => void
  multiVUser?: boolean
  /** Increments when the parent resets all debug options so transient confirmation/notice state clears. */
  resetVersion?: number
}

/** The select value for a spec's explicitEmptyLabel choice; the select's own "" is Inherit. */
const EXPLICIT_EMPTY_OPTION = '__explicit_empty__'

function numberRangeNotice(spec: DebugOverrideFieldSpec): string {
  if (spec.min !== undefined && spec.max !== undefined) return `${spec.label} must be from ${spec.min} to ${spec.max}; the override was not changed. Clear the field to inherit.`
  if (spec.min !== undefined) return `${spec.label} must be at least ${spec.min}; the override was not changed. Clear the field to inherit.`
  return `${spec.label} must be at most ${spec.max}; the override was not changed.`
}

export default function DebugSessionOverridesPanel({
  script,
  overrides,
  onChange,
  disabled,
  storedUnmodified,
  ignoreThinkTime,
  engineDefaults,
  onPromote,
  promoteDisabledReason,
  focusRequested,
  onFocusHandled,
  onSelectField,
  onActiveGroupChange,
  variant = 'full',
  hideHeader = false,
  hideResetButton = false,
  onOpenAllOverrides,
  multiVUser = false,
  resetVersion,
}: DebugSessionOverridesPanelProps) {
  const sectionRef = useRef<HTMLElement>(null)
  useEffect(() => {
    if (!focusRequested) return
    sectionRef.current?.scrollIntoView?.({ block: 'start' })
    sectionRef.current?.querySelector<HTMLElement>('input:not(:disabled), select:not(:disabled), textarea:not(:disabled), button:not(:disabled)')?.focus()
    onFocusHandled?.()
  }, [focusRequested, onFocusHandled])
  const [groupId, setGroupId] = useState<CanonicalRuntimeGroupId>('target_identity')
  useEffect(() => {
    onActiveGroupChange?.(groupId)
  }, [groupId, onActiveGroupChange])
  const [headerName, setHeaderName] = useState('')
  const [headerValue, setHeaderValue] = useState('')
  const [notice, setNotice] = useState('')
  const [confirmingPromote, setConfirmingPromote] = useState(false)
  const [showMultiVUserPacing, setShowMultiVUserPacing] = useState(false)
  const lastResetVersionRef = useRef(resetVersion)
  useEffect(() => {
    if (lastResetVersionRef.current === resetVersion) return
    lastResetVersionRef.current = resetVersion
    setConfirmingPromote(false)
    setNotice('')
    setHeaderName('')
    setHeaderValue('')
  }, [resetVersion])
  const protocol = script.protocol || 'http'
  const httpLike = isDebugHttpLikeProtocol(protocol)
  const concurrencySupported = !concurrencyDebugProtocolUnsupportedReason(protocol)
  const pacingFieldsEnabled = concurrencySupported && (multiVUser || showMultiVUserPacing || hasPacingSessionOverride(overrides))
  const effectiveMultiVUser = Boolean(multiVUser || pacingFieldsEnabled)
  const count = sessionOverrideCount(overrides, effectiveMultiVUser)
  useEffect(() => {
    if (count === 0 && confirmingPromote) setConfirmingPromote(false)
  }, [confirmingPromote, count])
  const provenance = useMemo(() => sessionOverrideProvenance(overrides, effectiveMultiVUser), [effectiveMultiVUser, overrides])
  const layers = { script: script.config, engine: engineDefaults ?? ENGINE_DEFAULTS_FALLBACK }
  const thinkTimeType = effectiveDebugValue('think_time.type', { session: overrides, ...layers }, effectiveMultiVUser).value
  const pacingType = effectiveDebugValue('pacing.type', { session: overrides, ...layers }, effectiveMultiVUser).value
  // Search hits exactly what the panel renders (think-time/pacing filter, headers editor).
  const searchFields = useMemo(
    () => debugOverrideSearchFields(protocol, { thinkTimeType, pacingType, multiVUser: effectiveMultiVUser, overrides }),
    [effectiveMultiVUser, overrides, pacingType, protocol, thinkTimeType],
  )
  // Mode-specific think-time and pacing fields show for the type that uses them,
  // and whenever the session sets them, so an override always keeps its reset.
  const fields = debugOverrideFieldsFor(groupId, protocol, effectiveMultiVUser)
    .filter(spec => (
      (thinkTimeModeUsesField(spec, thinkTimeType) && pacingModeUsesField(spec, pacingType))
      || isSessionOverridden(overrides, spec.path, effectiveMultiVUser)
    ))
  const leftover = unrenderedSessionOverrides(overrides, protocol, effectiveMultiVUser)
  const emulatedUserAgent = browserEmulationUserAgent(script.config)
  const usernameTokenSet = (() => {
    const username = effectiveDebugValue('soap.ws_security.username_token.username', { session: overrides, script: script.config }, effectiveMultiVUser).value
    return typeof username === 'string' && username.trim() !== ''
  })()
  const promotePreview = confirmingPromote && count > 0 ? sessionPromotePreview(script.config, overrides, effectiveMultiVUser) : undefined

  const set = (path: string, value: unknown) => {
    setNotice('')
    onChange(setSessionOverride(overrides, path, value, effectiveMultiVUser))
  }
  const reset = (path: string) => { setNotice(''); setConfirmingPromote(false); onChange(resetSessionOverride(overrides, path)) }

  /** Why a field cannot take a session value now, or '' when it can. */
  const fieldBlockedReason = (spec: DebugOverrideFieldSpec): string => {
    if (spec.path === 'http.user_agent' && emulatedUserAgent) return emulatedUserAgent.note
    if (spec.requiresUsernameToken && !usernameTokenSet) return 'Applies to a WS-Security UsernameToken: set a WS-Security username (and password) first.'
    return ''
  }

  const inheritedLabel = (path: string) => {
    const inherited = inheritedDebugValue(path, layers)
    const fallback = inherited.value === undefined ? inheritedDebugValue(path, { engine: ENGINE_DEFAULTS_FALLBACK }) : inherited
    // A field the defaults payload omits (a zero sentinel, a float default) runs with its catalog or built-in value.
    const shown = fallback.value === undefined || fallback.value === '' ? runtimeFieldEffectiveDefault(path) : fallback.value
    return shown === undefined || shown === null || shown === '' ? 'Inherit (not set)' : `Inherit (${formatOverrideValue(shown)})`
  }

  const renderControl = (spec: DebugOverrideFieldSpec) => {
    const overridden = isSessionOverridden(overrides, spec.path, effectiveMultiVUser)
    const value = sessionOverrideValue(overrides, spec.path, effectiveMultiVUser)
    const inherited = inheritedDebugValue(spec.path, layers)
    // A blocked field keeps an existing override editable so it can be cleared.
    const blocked = Boolean(fieldBlockedReason(spec)) && !overridden
    switch (spec.kind) {
      case 'tri':
        return (
          <TriStateOverrideSelect
            label={spec.label}
            value={overridden ? Boolean(value) : undefined}
            inheritedValue={Boolean(inherited.value)}
            disabled={disabled || blocked}
            onChange={next => (next === undefined ? reset(spec.path) : set(spec.path, next))}
          />
        )
      case 'presence': {
        // Off is the block listed with no value; a TTL typed afterwards fills
        // the listed block, which turns it back on.
        const on = overridden ? value !== undefined && value !== null : undefined
        return (
          <TriStateOverrideSelect
            label={spec.label}
            value={on}
            inheritedValue={inherited.value !== undefined && inherited.value !== null}
            enabledLabel="Sent"
            disabledLabel="Not sent"
            disabled={disabled}
            onChange={next => {
              if (next === undefined) return reset(spec.path)
              if (!next) return set(spec.path, undefined)
              const kept = value !== undefined && value !== null && typeof value === 'object' ? value : {}
              set(spec.path, kept)
            }}
          />
        )
      }
      case 'secret':
        return (
          <SecretOverrideInput
            label={spec.label}
            value={overridden ? (value === undefined || value === null ? '' : String(value)) : undefined}
            inheritsValue={Boolean(inherited.value)}
            // A debug session's only lower layer is the script.
            inheritedPlaceholder="Inherit (set by the script)"
            onChange={next => (next === undefined ? reset(spec.path) : set(spec.path, next))}
          />
        )
      case 'username':
        return (
          <MaskedTextOverrideInput
            label={spec.label}
            value={overridden ? String(value ?? '') : undefined}
            inheritPlaceholder={inheritedLabel(spec.path)}
            onChange={next => (next === undefined ? reset(spec.path) : set(spec.path, next))}
          />
        )
      case 'select': {
        const explicitEmpty = spec.explicitEmptyLabel !== undefined && overridden && (value === undefined || value === null || value === '')
        return (
          <label>
            <span>{spec.label}</span>
            <select
              className="settings-input"
              aria-label={spec.label}
              disabled={blocked}
              value={explicitEmpty ? EXPLICIT_EMPTY_OPTION : overridden ? String(value ?? '') : ''}
              onChange={event => {
                const next = event.target.value
                if (next === '') reset(spec.path)
                else set(spec.path, next === EXPLICIT_EMPTY_OPTION ? '' : next)
              }}
            >
              <option value="">{inheritedLabel(spec.path)}</option>
              {spec.explicitEmptyLabel !== undefined && <option value={EXPLICIT_EMPTY_OPTION}>{spec.explicitEmptyLabel}</option>}
              {(spec.options ?? []).map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
        )
      }
      case 'number':
        return (
          <label>
            <span>{spec.label}</span>
            <input
              className="settings-input"
              type="number"
              aria-label={spec.label}
              disabled={blocked}
              min={spec.min}
              max={spec.max}
              step={spec.decimal ? 'any' : 1}
              value={overridden && value !== undefined && value !== null ? String(value) : ''}
              placeholder={inheritedLabel(spec.path)}
              onChange={event => {
                const raw = event.target.value.trim()
                if (raw === '') return reset(spec.path)
                const parsed = Number(raw)
                if (!Number.isFinite(parsed)) return
                const typed = spec.decimal ? parsed : Math.trunc(parsed)
                // Never store a different value than the one typed (a 0 timeout
                // clamped to 1 ms would fail every request): out of range leaves
                // the override as it was and says why.
                if ((spec.min !== undefined && typed < spec.min) || (spec.max !== undefined && typed > spec.max)) {
                  setNotice(numberRangeNotice(spec))
                  return
                }
                set(spec.path, typed)
              }}
            />
            <RuntimeUnitHint path={spec.path} value={overridden ? value : undefined} />
          </label>
        )
      default:
        return (
          <label>
            <span>{spec.label}</span>
            <input
              className="settings-input"
              type={spec.kind === 'url' ? 'url' : 'text'}
              aria-label={spec.label}
              disabled={blocked}
              autoComplete="off"
              value={overridden ? String(value ?? '') : ''}
              placeholder={inheritedLabel(spec.path)}
              onChange={event => (event.target.value.trim() === '' ? reset(spec.path) : set(spec.path, event.target.value))}
            />
          </label>
        )
    }
  }

  const headerRows = sessionHeaderOverrides(overrides)
  const addHeader = () => {
    const name = headerName.trim()
    if (!name) return
    set(`${DEBUG_HEADER_MAP_PATH}.${name}`, headerValue)
    setHeaderName('')
    setHeaderValue('')
  }

  const groupNote = (() => {
    if (groupId === 'run_logic_pacing') {
      if (multiVUser) {
        return `Pacing: ${DEBUG_MULTI_VUSER_PACING_LABEL}. Stop conditions and VUsers come from the multi-VUser run configuration.`
      }
      if (effectiveMultiVUser) {
        return `Pacing: ${DEBUG_MULTI_VUSER_PACING_LABEL}. Single-VUser debug replay still skips pacing.`
      }
      return `Pacing: ${DEBUG_PACING_SKIPPED_LABEL}. Iterations come from the Debug run mode, and the action sequence follows the script.`
    }
    if (groupId === 'think_time' && ignoreThinkTime) return 'Ignore think time is on in Debug options, so this run skips think time. These overrides apply once you turn it off.'
    if (groupId === 'errors_logging_diagnostics') return 'What follows a failure is a Debug option and wins over these settings. The Log level Debug option filters only the debugger log; Log level here sets the script’s VUser logging.'
    return ''
  })()
  const showHeaders = groupId === 'protocol_behavior_session' && httpLike
  // Promote stays visibly unavailable, with the reason beside it, until a session override exists.
  const promoteBlockedReason = count === 0 ? 'Nothing to promote yet: set a session override first.' : promoteDisabledReason
  const baseUrlSpec = useMemo(
    () => debugOverrideFieldsFor('target_identity', protocol, effectiveMultiVUser).find(spec => spec.path === 'base_url'),
    [effectiveMultiVUser, protocol],
  )
  const compactOtherOverrides = useMemo(
    () => sessionOverridePaths(overrides, effectiveMultiVUser).filter(path => path !== 'base_url'),
    [effectiveMultiVUser, overrides],
  )

  const selectCatalogPath = (path: string) => {
    if (path === 'http.headers' || path.startsWith('http.headers.') || path === 'http.default_headers') {
      onSelectField?.(runtimeConfigField('config.http.default_headers') ? 'config.http.default_headers' : null)
      return
    }
    let candidate = path.startsWith('config.') ? path : `config.${path}`
    while (candidate.includes('.')) {
      const field = runtimeConfigField(candidate)
      if (field) {
        onSelectField?.(field.path)
        return
      }
      const dot = candidate.lastIndexOf('.')
      if (dot <= 'config'.length) break
      candidate = candidate.slice(0, dot)
    }
    onSelectField?.(null)
  }

  const renderSpecField = (spec: DebugOverrideFieldSpec) => {
    const blockedReason = fieldBlockedReason(spec)
    const emulationOwns = spec.path === 'http.user_agent' && Boolean(emulatedUserAgent)
    const overridden = isSessionOverridden(overrides, spec.path, effectiveMultiVUser)
    return (
      <div
        key={spec.path}
        onFocusCapture={() => selectCatalogPath(spec.path)}
        onClickCapture={() => selectCatalogPath(spec.path)}
      >
        <RuntimeOverrideField
          path={spec.path}
          label={spec.label}
          provenance={!emulationOwns && overridden ? 'session_override' : inheritedDebugValue(spec.path, layers).provenance}
          overridden={overridden}
          onReset={() => reset(spec.path)}
        >
          {renderControl(spec)}
          {blockedReason && <small className="form-hint" data-testid={`debug-session-field-note-${spec.path}`}>{blockedReason}</small>}
        </RuntimeOverrideField>
      </div>
    )
  }

  return (
    <section
      ref={sectionRef}
      id="debug-session-runtime-overrides"
      className={`debug-session-runtime-overrides${variant === 'compact' ? ' debug-session-runtime-overrides--compact' : ''}`}
      aria-label="Session overrides"
      data-testid="debug-session-runtime-overrides"
    >
      {!hideHeader && (
        <div className="debugger-settings-head">
          <strong>Session overrides{count > 0 ? ` (${count})` : ''}</strong>
        </div>
      )}
      {variant === 'compact' ? (
        <p className="form-hint" data-testid="debug-session-overrides-source">
          {storedUnmodified
            ? 'Applied by the controller to the saved script. The script itself is not sent. Debug options win over session overrides.'
            : 'The run sends the editor’s copy of the script with these overrides applied on top. Debug options win over session overrides.'}
        </p>
      ) : (
        <p className="replay-panel-subtitle" data-testid="debug-session-overrides-source">
          {storedUnmodified
            ? 'Runs the saved script with these overrides applied by the controller. The script itself is not sent, so imported credentials and Java VUser approval stay valid.'
            : 'The run sends the editor’s copy of the script (it has unsaved edits, or its saved revision is not loaded), and these overrides apply on top of it. Overrides never change the script; promote them to keep them.'}{' '}
          <FieldHelpTip label="About session override precedence">{DEBUG_SESSION_PRECEDENCE}</FieldHelpTip>
        </p>
      )}
      {variant === 'compact' ? (
        <fieldset className="replay-options-grid debug-session-override-fields" disabled={disabled}>
          <legend className="sr-only">Session runtime overrides</legend>
          {baseUrlSpec && renderSpecField(baseUrlSpec)}
          <RuntimeOverridePanelList
            entries={compactOtherOverrides.map(path => ({ path, value: sessionOverrideValue(overrides, path, effectiveMultiVUser) }))}
            provenance="session_override"
            onReset={reset}
          />
          {!baseUrlSpec && compactOtherOverrides.length === 0 && (
            <p className="form-hint">Additional overrides for headers, TLS, proxy, and think time live in Runtime settings.</p>
          )}
        </fieldset>
      ) : (
        <RuntimeSettingsEditor mode="debug" protocol={protocol} script={script} activeGroupId={groupId} onSelectGroup={next => { setGroupId(next); onSelectField?.(null) }} provenance={provenance} searchFields={searchFields}>
          <fieldset className="replay-options-grid debug-session-override-fields" disabled={disabled} data-canonical-group={groupId}>
            <legend className="sr-only">Session runtime overrides</legend>
            {groupNote && <p className="form-hint">{groupNote}</p>}
            {groupId === 'run_logic_pacing' && concurrencySupported && !multiVUser && (
              <label className="checkbox-label full-width">
                <input
                  type="checkbox"
                  checked={pacingFieldsEnabled}
                  disabled={disabled || hasPacingSessionOverride(overrides)}
                  onChange={event => setShowMultiVUserPacing(event.target.checked)}
                />
                <span>Configure multi-VUser pacing overrides</span>
              </label>
            )}
            {fields.map(renderSpecField)}
            {showHeaders && (
              <div
                className="full-width debug-session-header-overrides"
                data-catalog-path="config.http.default_headers"
                onFocusCapture={() => selectCatalogPath('http.default_headers')}
                onClickCapture={() => selectCatalogPath('http.default_headers')}
              >
                <span>{DEBUG_HEADER_EDITOR_LABEL}</span>
                {headerRows.map(row => {
                  const scriptValue = scriptDefaultHeaderValue(script.config, row.name)
                  return (
                    <RuntimeOverrideField key={row.path} path={row.path} label={`Header ${row.name}`} provenance="session_override" overridden onReset={() => reset(row.path)}>
                      <label>
                        <span>{row.name}</span>
                        <input className="settings-input" aria-label={`Header ${row.name}`} autoComplete="off" value={String(row.value ?? '')} onChange={event => set(row.path, event.target.value)} />
                      </label>
                      {scriptValue !== undefined && (
                        <small className="form-hint" data-testid={`debug-session-header-script-value-${row.name}`}>Replaces the script value: {scriptValue}</small>
                      )}
                    </RuntimeOverrideField>
                  )
                })}
                <div className="debug-session-header-add">
                  <input className="settings-input" aria-label="Header name" placeholder="Header name" autoComplete="off" value={headerName} onChange={event => setHeaderName(event.target.value)} />
                  <input className="settings-input" aria-label="Header value" placeholder="Value" autoComplete="off" value={headerValue} onChange={event => setHeaderValue(event.target.value)} />
                  <button type="button" className="btn btn-sm btn-secondary" disabled={!headerName.trim()} onClick={addHeader}>Add header</button>
                </div>
                <small>Adds to or replaces the script’s default header of the same name (any letter case) for this session. A header an action sets itself still wins.</small>
              </div>
            )}
            {fields.length === 0 && !showHeaders && (groupId !== 'run_logic_pacing' || effectiveMultiVUser) && (
              <p className="form-hint" data-testid="debug-session-overrides-empty-group">No session overrides in this section. {DEBUG_SESSION_OVERRIDE_SCOPE} Change other settings in Runtime settings.</p>
            )}
            <RuntimeOverridePanelList
              entries={leftover.map(path => ({ path, value: sessionOverrideValue(overrides, path, effectiveMultiVUser) }))}
              provenance="session_override"
              onReset={reset}
            />
          </fieldset>
        </RuntimeSettingsEditor>
      )}
      <div className="debug-session-overrides-actions">
        {!hideResetButton && (
          <button type="button" className="btn btn-sm btn-ghost" disabled={disabled || count === 0} onClick={() => { setNotice(''); setConfirmingPromote(false); onChange(undefined) }}>
            Clear session overrides
          </button>
        )}
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          disabled={disabled || count === 0 || !onPromote || Boolean(promoteDisabledReason)}
          title={promoteBlockedReason || 'Writes these values into the script’s runtime settings as an unsaved edit, then clears them here.'}
          aria-describedby={promoteBlockedReason ? 'debug-session-promote-blocked' : undefined}
          aria-expanded={confirmingPromote}
          onClick={() => { setNotice(''); setConfirmingPromote(true) }}
        >
          Promote session overrides to script
        </button>
        {onOpenAllOverrides && (
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            data-testid="debug-open-all-session-overrides"
            onClick={onOpenAllOverrides}
          >
            Open all runtime session overrides →
          </button>
        )}
      </div>
      {promotePreview && count > 0 && (
        <div className="debug-session-promote-preview" role="group" aria-label="Promote session overrides to script" data-testid="debug-session-promote-preview">
          {promotePreview.count > 0
            ? <p>Promote writes these values into the script’s runtime settings:</p>
            : <p>No session override here is a script runtime setting, so nothing would be promoted.</p>}
          {promotePreview.groups.map(group => (
            <div key={group.groupId}>
              <strong>{group.label}</strong>
              <ul>
                {group.rows.map(row => (
                  <li key={row.path} data-testid={`debug-session-promote-row-${row.path}`}>
                    {row.label}: {row.current} → {row.next}
                  </li>
                ))}
              </ul>
            </div>
          ))}
          {promotePreview.skipped.length > 0 && (
            <p className="form-hint" data-testid="debug-session-promote-skipped">Stays a session override (no script runtime setting holds it): {promotePreview.skipped.join(', ')}</p>
          )}
          <p className="form-hint">The script then has unsaved edits: save it to keep them, and the next debug run sends the editor’s copy of the script.</p>
          <div className="debug-session-overrides-actions">
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={disabled || promotePreview.count === 0 || !onPromote || Boolean(promoteDisabledReason)}
              onClick={() => {
                setConfirmingPromote(false)
                const promoted = onPromote?.() ?? 0
                setNotice(promoted > 0 ? `Promoted ${promoted} ${promoted === 1 ? 'setting' : 'settings'} to the script’s runtime settings. Save the script to keep ${promoted === 1 ? 'it' : 'them'}.` : '')
              }}
            >
              {`Promote ${promotePreview.count} ${promotePreview.count === 1 ? 'setting' : 'settings'}`}
            </button>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => setConfirmingPromote(false)}>Cancel</button>
          </div>
        </div>
      )}
      {promoteBlockedReason && <p id="debug-session-promote-blocked" className="form-hint" data-testid="debug-session-promote-blocked">{promoteBlockedReason}</p>}
      {notice && <p role="status" className="form-hint">{notice}</p>}
    </section>
  )
}
