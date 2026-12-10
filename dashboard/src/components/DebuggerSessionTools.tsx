import { Suspense, lazy, useEffect, useMemo, useState } from 'react'
import type {
  BrowserReplayEvent,
  BrowserReplayReport,
  ScriptDebugBreakpoint,
  ScriptDebugSavedRunHeader,
  ReplayRuntimeSnapshot,
} from '../types/replay'
import type { ScriptDefinition } from '../types/scripts'
import type { ReplayOptionsState } from './scriptEditorState'
import { compareRuns, eventLocation, readProfiles, safeProfile, variablesAt, type DebugRunRecord } from './debuggerExperience'
import { buildMultiVUserRunDiff, findConcurrencyOnlyFailures } from './debugConcurrencySummaryModel'
import { formatConcurrencyVUserLabel } from './debugConcurrencyModel'
import { debugRunConfiguration } from './debugRunConfigurationModel'
import { formatParameterTypeLabel } from './parameterChoiceCopy'
import { omitUnavailableReplayReport, RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE } from './runtimeVariableEvidence'
import BrowserReplayDebugger from './BrowserReplayDebugger'
import LazyLoadBoundary from './LazyLoadBoundary'
// The run comparison (two retained runs) loads on first use, off ScriptEditor's chunk.
const DebugRunDiffPanel = lazy(() => import('./DebugRunDiffPanel'))
import { buildRunDiffOptions } from './waterfall/debugRunDiff'
import { HTTPVersionReplayEvidence } from './HTTPVersionReplayEvidence'
import { HTTPResponseContentEvidence } from './HTTPResponseContentEvidence'
import { HTTPNetworkTraceEvidence } from './HTTPNetworkTraceEvidence'
import SnapshotBodyPreview from './SnapshotBodyPreview'
import SnapshotTextPreview from './SnapshotTextPreview'
import { canonicalParameterType, parameterReadsDataset, parameterUsesInlineValues } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { parseFirstDataSourceValue } from './scriptEditorParameterDataModel'
import InspectorHeaderTable from './InspectorHeaderTable'
import { isPasswordLikeFieldName, MASKED_VALUE } from './inspectorHeadersModel'
import type { RuntimeInspectionMode } from './debugRuntimeState'
import { DebugRuntimeStateEvidence } from './DebugRuntimeStateEvidence'
import { appliedReplayExtractions } from './replayExtractionValues'
import { ReplayExtractions } from './ReplayExtractions'
import { placeSteps, stepOutputs } from './referenceScopeModel'
import { isCredentialLocatorName, isSensitiveCredentialPreviewHeader, isSensitiveCredentialPreviewName } from './credentialPreviewPolicy'

function formatWatchTypeChipLabel(type: string): string {
  if (type === 'var') return 'Variable'
  if (type === 'param') return 'Parameter'
  return formatParameterTypeLabel(type)
}

function collectScriptAuthoredVariables(script?: ScriptDefinition): Map<string, string> {
  const result = new Map<string, string>()
  if (!script) return result
  for (const { action } of placeSteps(script)) {
    const label = action.name ? `Authored in ${action.name}` : 'Authored in script'
    for (const output of stepOutputs(action)) {
      const key = output.expression.startsWith('var.') ? output.expression.slice(4) : output.expression
      if (key && !result.has(key)) result.set(key, label)
    }
    const forEach = (action.control as { for_each?: { var?: string } } | undefined)?.for_each
    if (forEach?.var && !result.has(forEach.var)) result.set(forEach.var, label)
  }
  return result
}

function collectScriptParameters(script?: ScriptDefinition): Map<string, { configuredValue: string | undefined; provenance: string; type: string }> {
  const result = new Map<string, { configuredValue: string | undefined; provenance: string; type: string }>()
  if (!script?.parameters?.length) return result
  for (const parameter of script.parameters) {
    const rawName = parameter.name?.trim()
    if (!rawName) continue
    const key = `param.${rawName}`
    const canonicalType = canonicalParameterType(parameter.type, FALLBACK_DSL_PARAMETER_CATALOG) || 'list'
    const paramType = (parameter.type || 'list').trim() || 'list'
    const usesInlineValues = parameterUsesInlineValues(parameter, FALLBACK_DSL_PARAMETER_CATALOG)
    const readsDataset = parameterReadsDataset(parameter, FALLBACK_DSL_PARAMETER_CATALOG)
    const protectedParam = isSensitiveCredentialPreviewName(rawName) || (readsDataset && isSensitiveCredentialPreviewName(parameter.column || '')) || /\[REDACTED\]|\[MASKED\]|<redacted>/i.test(JSON.stringify(parameter))
    const provenance = usesInlineValues
      ? 'Inline values'
      : readsDataset && parameter.data_source
        ? `Data source (${parameter.data_source}${parameter.column ? `.${parameter.column}` : ''})`
        : `${formatParameterTypeLabel(paramType)} generator`
    let configuredValue: string | undefined
    if (protectedParam) {
      configuredValue = '[REDACTED]'
    } else if (usesInlineValues) {
      if (canonicalType === 'host') {
        configuredValue = parameter.values?.map(v => v.trim()).find(Boolean)
      } else {
        const idx = Math.max(0, (parameter.start_row ?? 1) - 1)
        configuredValue = parameter.values![idx] ?? parameter.values![0]
      }
    } else if (readsDataset && parameter.data_source) {
      configuredValue = parseFirstDataSourceValue(script, parameter)
    } else if (canonicalType === 'counter') {
      configuredValue = String(parameter.start ?? 1)
    } else if (canonicalType === 'current_iteration' || canonicalType === 'vuser_id') {
      configuredValue = '1'
    } else if (parameter.type) {
      configuredValue = `Generated (${formatParameterTypeLabel(parameter.type)})`
    }
    result.set(key, { configuredValue, provenance, type: paramType })
  }
  return result
}

export function DebugProfiles({ options, onChange, disabled }: { options: ReplayOptionsState; onChange: (options: ReplayOptionsState) => void; disabled: boolean }) {
  const [profiles, setProfiles] = useState(() => { try { return readProfiles(localStorage.getItem('apexload.debug.profiles.v1')) } catch { return [] } })
  const [name, setName] = useState('')
  const [notice, setNotice] = useState('')
  return <div className="debug-profiles-bar">
    <div className="replay-options-grid debug-profiles-grid">
      <label><span>Run profile</span><select className="settings-input" disabled={disabled} value="" onChange={e => { const profile = profiles.find(p => p.name === e.target.value); if (profile) onChange({ ...options, ...profile.options }) }}><option value="">Custom session settings</option>{profiles.map(p => <option key={p.name}>{p.name}</option>)}</select></label>
      <div className="debug-profile-save-row">
        <label><span>Profile name</span><input className="settings-input" disabled={disabled} value={name} maxLength={60} placeholder="Save current options as…" onChange={e => setName(e.target.value)} /></label>
        <button type="button" className="btn btn-sm btn-secondary" disabled={disabled || !name.trim()} onClick={() => { const next = [...profiles.filter(p => p.name !== name.trim()), safeProfile(name, options)].slice(-10); setProfiles(next); try { localStorage.setItem('apexload.debug.profiles.v1', JSON.stringify(next)); setNotice('Saved execution controls only. Session variables and target are not stored.') } catch { setNotice('Profile available until this editor closes; browser storage is unavailable.') } }}>Save profile</button>
      </div>
    </div>
    <small className="form-hint" role="status">{notice || 'Profiles store execution controls only; session variables, sandbox seeds, and runtime overrides remain specific to this script.'}</small>
  </div>
}

export function DebugVariableWatches({ events, seed, latest, selected, onSelect, evidenceUnavailable = false, historyIncomplete = false, snapshot = null, currentReason = 'Current state unavailable. Pause at an engine boundary to inspect values.', mode, onModeChange, completed = false, finalValuesRecorded = false, canInspectFrame, onInspectFrame, onSelectParameter, script, replaying = false }: { events: BrowserReplayEvent[]; seed: Record<string, string>; latest: Record<string, string> | null; selected: number | null; onSelect: (index: number) => void; evidenceUnavailable?: boolean; historyIncomplete?: boolean; snapshot?: ReplayRuntimeSnapshot | null; currentReason?: string; mode?: RuntimeInspectionMode; onModeChange?: (mode: RuntimeInspectionMode) => void; completed?: boolean; finalValuesRecorded?: boolean; canInspectFrame?: (frame: ReplayRuntimeSnapshot['frames'][number]) => boolean; onInspectFrame?: (frame: ReplayRuntimeSnapshot['frames'][number]) => void; onSelectParameter?: (name: string) => void; script?: ScriptDefinition; replaying?: boolean }) {
  const [localMode, setLocalMode] = useState<RuntimeInspectionMode>('current')
  const [explicitCurrent, setExplicitCurrent] = useState(false)
  const requested = mode || localMode
  const authoredVariables = useMemo(() => collectScriptAuthoredVariables(script), [script])
  const scriptParameters = useMemo(() => collectScriptParameters(script), [script])
  const hasScriptDefinitions = scriptParameters.size > 0 || authoredVariables.size > 0
  // Once the session has ended "Current paused state" can only say it is
  // unavailable, so show the recorded values by default until the engineer
  // asks for the current state.
  // The choice is published to the shared mode, so every debugger panel shows the same point in time.
  // Final values are only supplied once a recorded scope is chosen, so the caller says they exist.
  const hasRecordedValues = events.length > 0 || finalValuesRecorded || Object.keys(latest || {}).length > 0 || (completed && hasScriptDefinitions)
  const fallbackScope: RuntimeInspectionMode | null = requested === 'selected' && selected == null ? 'retained' : requested === 'current' && completed && !snapshot && !explicitCurrent && hasRecordedValues ? selected != null ? 'selected' : 'retained' : null
  const scope: RuntimeInspectionMode = fallbackScope || requested
  useEffect(() => {
    if (!fallbackScope) return
    setLocalMode(fallbackScope)
    onModeChange?.(fallbackScope)
  }, [fallbackScope, onModeChange])
  const changeMode = (value: RuntimeInspectionMode) => { setExplicitCurrent(value === 'current'); setLocalMode(value); onModeChange?.(value) }
  const [search, setSearch] = useState('')
  const [changedOnly, setChangedOnly] = useState(false)
  const [selectedTypes, setSelectedTypes] = useState<string[]>([])
  const [pinned, setPinned] = useState<string[]>([])
  const index = scope === 'selected' ? selected ?? -1 : events.length - 1
  const reconstructed = useMemo(() => evidenceUnavailable || scope === 'current' ? {} : variablesAt(events, seed, index), [scope, events, seed, index, evidenceUnavailable])
  const incompleteValuesUnverified = historyIncomplete && !(scope === 'retained' && completed && finalValuesRecorded && latest)
  const values = scope === 'retained' && !evidenceUnavailable ? latest || reconstructed : reconstructed
  const before = useMemo(() => evidenceUnavailable || scope === 'current' ? {} : variablesAt(events, seed, index - 1), [scope, events, seed, index, evidenceUnavailable])
  const lastChanged = useMemo(() => {
    const positions = new Map<string, number>()
    const current = new Map(Object.entries(seed))
    for (let i = 0; i <= index && i < events.length; i++) {
      for (const [name, value] of Object.entries(appliedReplayExtractions(events[i]))) {
        if (!current.has(name) || current.get(name) !== value) positions.set(name, i)
        current.set(name, value)
      }
    }
    return positions
  }, [events, index, seed])
  const showPreRunTable = Boolean(script) && !replaying && !completed && !snapshot && !explicitCurrent && events.length === 0
  const showWatchTable = scope !== 'current' || showPreRunTable
  const valueForName = (source: Record<string, string>, name: string) => Object.prototype.hasOwnProperty.call(source, name) ? source[name] : undefined
  const displayValueForName = (name: string) => {
    const runtimeVal = valueForName(values, name) ?? ((!finalValuesRecorded || showPreRunTable) ? valueForName(seed, name) : undefined)
    if (runtimeVal !== undefined) return runtimeVal
    return scriptParameters.get(name)?.configuredValue
  }
  const variableTypeForName = (name: string) => {
    const paramInfo = scriptParameters.get(name)
    if (paramInfo) return paramInfo.type
    if (name.startsWith('param.')) return 'param'
    return name.includes('.') ? name.split('.')[0] : 'var'
  }
  const changedAtExecution = (name: string) => !historyIncomplete && scope !== 'current' && valueForName(values, name) !== undefined && valueForName(values, name) === valueForName(reconstructed, name) && valueForName(before, name) !== valueForName(reconstructed, name)
  const candidateNames = [
    ...Object.keys(values),
    ...(script ? Object.keys(seed) : []),
    ...authoredVariables.keys(),
    ...scriptParameters.keys(),
    ...pinned,
  ]
  const allCandidateNames = [...new Set(candidateNames)]
  const availableTypes = (() => {
    const ordered: string[] = ['var']
    for (const info of scriptParameters.values()) {
      if (!ordered.includes(info.type)) ordered.push(info.type)
    }
    for (const name of allCandidateNames) {
      const paramInfo = scriptParameters.get(name)
      const type = paramInfo ? paramInfo.type : name.startsWith('param.') ? 'param' : name.includes('.') ? name.split('.')[0] : 'var'
      if (!ordered.includes(type)) ordered.push(type)
    }
    if (ordered.length < 2) ordered.push('param')
    return ordered
  })()
  const activeSelectedTypes = selectedTypes.filter(type => availableTypes.includes(type))
  const names = allCandidateNames
    .filter(name => {
      const varType = variableTypeForName(name)
      return (activeSelectedTypes.length === 0 || activeSelectedTypes.includes(varType)) && `${name} ${varType} ${formatWatchTypeChipLabel(varType)} ${displayValueForName(name) ?? ''} ${scriptParameters.get(name)?.provenance ?? ''} ${authoredVariables.get(name) ?? ''}`.toLowerCase().includes(search.toLowerCase()) && (!changedOnly || changedAtExecution(name))
    })
    .sort((a, b) => Number(pinned.includes(b)) - Number(pinned.includes(a)) || a.localeCompare(b))
  if (evidenceUnavailable) return <section aria-label="Variable watches" className="debug-watch-panel" data-table-pagination="off"><p role="status">{RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE}</p></section>
  return <section aria-label="Variable watches" className="debug-watch-panel" data-table-pagination="off">
    <div className="debug-session-tools"><label>Values at<select title="Variable inspection scope" value={scope} onChange={e => changeMode(e.target.value as RuntimeInspectionMode)}><option value="current">Current paused state</option><option value="retained">Retained history</option><option value="selected" disabled={selected == null}>Selected execution (after)</option></select></label>{showWatchTable && <><label>Search variables<input value={search} onChange={e => setSearch(e.target.value)} /></label><div className="debug-watch-type-filter ux-segmented-control" role="group" aria-label="Filter by parameter or variable type"><span className="debug-watch-type-filter-label">Type</span><button type="button" className={`ux-segmented-item debug-watch-type-chip${activeSelectedTypes.length === 0 ? ' active' : ''}`} aria-pressed={activeSelectedTypes.length === 0} onClick={() => setSelectedTypes([])}>All types</button>{availableTypes.map(type => { const isSelected = activeSelectedTypes.includes(type); return <button key={type} type="button" className={`ux-segmented-item debug-watch-type-chip${isSelected ? ' active' : ''}`} aria-pressed={isSelected} onClick={() => setSelectedTypes(prev => { const base = prev.filter(item => availableTypes.includes(item)); return base.includes(type) ? base.filter(item => item !== type) : [...base, type] })}>{formatWatchTypeChipLabel(type)}</button> })}</div>{scope !== 'current' && <label><input type="checkbox" checked={changedOnly} onChange={e => setChangedOnly(e.target.checked)} />Changed at this execution</label>}</>}</div>
    {scope === 'current' && snapshot ? <DebugRuntimeStateEvidence snapshot={snapshot} canInspectFrame={canInspectFrame} onInspectFrame={onInspectFrame} /> : null}
    {scope === 'current' && !snapshot && !showPreRunTable ? <p role="status">{currentReason}</p> : null}
    {showWatchTable && <>
    {scope !== 'current' && <p role="status">Retained history · {scope === 'selected' && selected != null && events[selected] ? `After ${eventLocation(events[selected])}` : completed ? 'Final historical values' : 'Reconstructed from session inputs and retained extractions'} · This is historical evidence, not current engine state. Values omitted from retained evidence cannot be reconstructed.</p>}
    {scope !== 'current' && historyIncomplete && <p role="status">Execution evidence may be incomplete; variable origins and changes are unavailable.{incompleteValuesUnverified ? ' Reconstructed values are unverified and may be stale.' : ''}</p>}
    <div className="debug-watch-table-scroll" role="region" aria-label="Variable values and provenance" tabIndex={0}>
    <table className="debug-watch-table" data-table-pagination="off"><caption className="sr-only">Variable values and provenance</caption><colgroup><col className="debug-watch-column-action" /><col className="debug-watch-column-name" /><col className="debug-watch-column-value" /><col className="debug-watch-column-changed" /></colgroup><thead><tr><th scope="col"><span className="sr-only">Watch</span></th><th scope="col">Name / namespace</th><th scope="col">Value</th><th scope="col">Last changed</th></tr></thead><tbody>{names.map(name => {
      const changed = lastChanged.get(name) ?? -1
      const runtimeVal = valueForName(values, name) ?? ((!finalValuesRecorded || showPreRunTable) ? valueForName(seed, name) : undefined)
      const paramInfo = scriptParameters.get(name)
      const paramShortName = paramInfo ? name.replace(/^param\./, '') : ''
      const value = runtimeVal !== undefined ? runtimeVal : paramInfo?.configuredValue
      const originKnown = !historyIncomplete && scope !== 'current' && valueForName(reconstructed, name) !== undefined && reconstructed[name] === runtimeVal
      const rowChanged = changedAtExecution(name)
      const valueDisplay = value === undefined ? undefined : value === '' ? '(empty)' : value
      const originLabel = originKnown && changed >= 0
        ? `${events[changed].action_name} · ${eventLocation(events[changed])}`
        : (originKnown || showPreRunTable) && valueForName(seed, name) !== undefined && valueForName(seed, name) === value
          ? 'Session input'
          : paramInfo
            ? paramInfo.provenance
            : authoredVariables.has(name) && runtimeVal === undefined
              ? authoredVariables.get(name)!
              : 'Unknown / not retained'
      return <tr key={name} className={rowChanged ? 'is-changed' : undefined}><td><button type="button" className="debug-watch-pin-btn" aria-label={`Pin ${name}`} title={pinned.includes(name) ? 'Unpin' : 'Pin'} aria-pressed={pinned.includes(name)} onClick={() => setPinned(p => p.includes(name) ? p.filter(n => n !== name) : [...p, name])}>{pinned.includes(name) ? '★' : '☆'}</button></td><th scope="row" title={name}>{paramInfo && onSelectParameter ? <button type="button" className="link-button debug-watch-param-link" onClick={() => onSelectParameter(paramShortName)}>{name}</button> : name}<small><span className="ux-type-chip">{paramInfo ? `param · ${formatParameterTypeLabel(paramInfo.type)}` : name.includes('.') ? name.split('.')[0] : 'var'}</span></small></th><td title={valueDisplay ?? 'Not resolved yet'}>{valueDisplay === undefined ? <span className="debug-watch-unset" title="Not resolved yet">—<span className="sr-only"> Not available</span></span> : <code>{valueDisplay}</code>}{rowChanged && <small>Changed</small>}</td><td title={originLabel}>{originKnown && changed >= 0 ? <button type="button" onClick={() => onSelect(changed)}>{originLabel}</button> : originLabel}</td></tr>
    })}</tbody></table></div>{!names.length && <p>No variables match this view.</p>}
    {scope !== 'current' && <details><summary>Values as JSON</summary><SnapshotBodyPreview body={JSON.stringify(values, null, 2)} headers={{ 'Content-Type': 'application/json' }} /></details>}
    </>}
  </section>
}

function normalizeHistoricalHeaders(
  headers: Readonly<Record<string, string>> | string | null | undefined,
): { record: Record<string, string> | null; fallbackText: string | null } {
  if (!headers) return { record: null, fallbackText: null }
  if (typeof headers === 'string') {
    const parsed: Record<string, string> = {}
    for (const rawLine of headers.split(/\r?\n/)) {
      const line = rawLine.trim()
      if (!line) continue
      const colonIdx = line.indexOf(':')
      if (colonIdx <= 0) continue
      const name = line.slice(0, colonIdx).trim()
      const value = line.slice(colonIdx + 1).trim()
      if (!name) continue
      parsed[name] = parsed[name] !== undefined ? `${parsed[name]}, ${value}` : value
    }
    if (Object.keys(parsed).length > 0) return { record: parsed, fallbackText: null }
    return { record: null, fallbackText: headers.trim() ? headers : null }
  }
  return { record: Object.keys(headers).length > 0 ? { ...headers } : null, fallbackText: null }
}

function isSensitiveHistoricalHeader(name: string): boolean {
  const trimmed = name.trim()
  if (!trimmed || isCredentialLocatorName(trimmed)) return false
  return (
    isSensitiveCredentialPreviewHeader(trimmed) ||
    isSensitiveCredentialPreviewName(trimmed) ||
    isPasswordLikeFieldName(trimmed)
  )
}

function maskHistoricalHeaderRecord(
  record: Record<string, string> | null,
  revealedKeys: ReadonlySet<string>,
  prefix: string,
): { maskedRecord: Record<string, string> | null; sensitiveNames: string[] } {
  if (!record) return { maskedRecord: null, sensitiveNames: [] }
  const maskedRecord: Record<string, string> = {}
  const sensitiveNames: string[] = []
  for (const [name, value] of Object.entries(record)) {
    if (value && isSensitiveHistoricalHeader(name)) {
      sensitiveNames.push(name)
      maskedRecord[name] = revealedKeys.has(`${prefix}:${name}`) ? value : MASKED_VALUE
    } else {
      maskedRecord[name] = value
    }
  }
  return { maskedRecord, sensitiveNames }
}

export function HistoricalEvidence({ report }: { report: BrowserReplayReport }) {
  const [selected, setSelected] = useState(0)
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const [revealedHeaders, setRevealedHeaders] = useState<Set<string>>(() => new Set())
  const event = report.events[selected]
  if (report.runtime_evidence_unavailable) return <p role="status">{RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE}</p>
  if (report.protocol === 'browser') return <BrowserReplayDebugger report={report} running={false} selectedEventIndex={selected} onSelectEvent={setSelected} />
  const rawReqHeaders = (event?.snapshot ? event.snapshot.request_headers : event?.headers) as Readonly<Record<string, string>> | string | undefined
  const rawResHeaders = event?.snapshot?.response_headers as Readonly<Record<string, string>> | string | undefined
  const reqHeaders = normalizeHistoricalHeaders(rawReqHeaders)
  const resHeaders = normalizeHistoricalHeaders(rawResHeaders)
  const maskedReq = maskHistoricalHeaderRecord(reqHeaders.record, revealedHeaders, `req:${selected}`)
  const maskedRes = maskHistoricalHeaderRecord(resHeaders.record, revealedHeaders, `res:${selected}`)
  const toggleRevealHeader = (key: string) => {
    setRevealedHeaders(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }
  const handleCopy = (key: string, value: string) => {
    setCopiedKey(key)
    void navigator.clipboard?.writeText(value)
  }
  return <div className="debug-history-evidence"><label>Historical execution<select title={event ? `${eventLocation(event)} · ${event.action_name} · ${event.success ? 'Passed' : 'Failed'}` : 'Historical execution'} value={selected} onChange={e => setSelected(Number(e.target.value))}>{report.events.map((e, index) => <option value={index} key={index}>{eventLocation(e)} · {e.action_name} · {e.success ? 'Passed' : 'Failed'}</option>)}</select></label>{event ? <>
    <p>{event.error_message || `${event.method || event.action_type} ${event.target}`}</p><p>Response status: {event.status_code ?? 'Not captured'}</p>
    <HTTPVersionReplayEvidence evidence={event.protocol_evidence} />
    <HTTPResponseContentEvidence evidence={event.protocol_evidence} bodyState={event.snapshot?.response_body_state || event.response_body_state} />
    <HTTPNetworkTraceEvidence evidence={event.protocol_evidence} networkEntries={event.network_entries || event.snapshot?.network_entries} />
    <div className="debug-history-columns"><section><h4>Request</h4>{event.snapshot?.request_wire_headers_unavailable && <p role="status">Actual wire headers could not be verified; the displayed headers describe the connection attempt and may be incomplete.</p>}{event.snapshot?.request_headers_omitted && <p role="status">Some request headers were omitted or shortened by retention limits.</p>}<SnapshotTextPreview text={`${event.snapshot?.request_method || event.method || event.action_type} ${event.snapshot?.request_url || event.target}`} />{reqHeaders.fallbackText ? <pre>{reqHeaders.fallbackText}</pre> : <><InspectorHeaderTable direction="request" headers={maskedReq.maskedRecord} label="Historical request headers" copyKeyPrefix={`hist-req-${selected}`} copiedKey={copiedKey} onCopy={handleCopy} />{maskedReq.sensitiveNames.map(name => { const key = `req:${selected}:${name}`; const isRevealed = revealedHeaders.has(key); return <button key={key} type="button" className="btn btn-sm btn-ghost inspector-header-reveal-btn" aria-label={isRevealed ? `Hide ${name} value` : `Show ${name} value`} onClick={() => toggleRevealHeader(key)}>{isRevealed ? 'Hide' : 'Show value'}</button> })}</>}<SnapshotBodyPreview body={event.snapshot ? event.snapshot.request_body : event.body} emptyMessage="No request body retained" /></section><section><h4>Response</h4>{resHeaders.fallbackText ? <pre>{resHeaders.fallbackText}</pre> : <><InspectorHeaderTable direction="response" headers={maskedRes.maskedRecord} label="Historical response headers" copyKeyPrefix={`hist-res-${selected}`} copiedKey={copiedKey} onCopy={handleCopy} />{maskedRes.sensitiveNames.map(name => { const key = `res:${selected}:${name}`; const isRevealed = revealedHeaders.has(key); return <button key={key} type="button" className="btn btn-sm btn-ghost inspector-header-reveal-btn" aria-label={isRevealed ? `Hide ${name} value` : `Show ${name} value`} onClick={() => toggleRevealHeader(key)}>{isRevealed ? 'Hide' : 'Show value'}</button> })}</>}<SnapshotBodyPreview body={event.snapshot?.response_body} headers={event.snapshot?.response_headers} emptyMessage={`Response body: ${event.snapshot?.response_body_state || event.response_body_state || 'not retained'}`} /></section></div>
    {Boolean(event.protocol_evidence_omitted_count) && <p role="status">{event.protocol_evidence_omitted_count} protocol evidence {event.protocol_evidence_omitted_count === 1 ? 'item was' : 'items were'} omitted or shortened by retention limits.</p>}
    {event.protocol_evidence && <details><summary>Protocol evidence</summary><SnapshotBodyPreview body={JSON.stringify(event.protocol_evidence, null, 2)} /></details>}<details><summary>Extracted variables</summary>{event.action_type === 'live_table' ? <SnapshotBodyPreview body={JSON.stringify(event.extractions || {}, null, 2)} /> : <ReplayExtractions event={event} />}</details>
  </> : <p>No retained executions.</p>}</div>
}
export function DebugRunHistory({
  runs,
  current,
  currentRecord,
  savedRuns,
  savedRunRecords,
  loadingSavedRunId,
  savedRunLoadError,
  onLoadSavedRun,
}: {
  runs: DebugRunRecord[]
  current: BrowserReplayReport | null
  currentRecord?: Omit<DebugRunRecord, 'report'> | null
  savedRuns?: readonly ScriptDebugSavedRunHeader[]
  savedRunRecords?: Readonly<Record<string, DebugRunRecord>>
  loadingSavedRunId?: string | null
  savedRunLoadError?: string
  onLoadSavedRun?: (runId: string) => Promise<void> | void
}) {
  const [selectedId, setSelectedId] = useState(''), [pinnedBaselineId, setPinnedBaselineId] = useState<string | null>(null)
  const admittedRuns = useMemo(() => runs.map(run => run.report.runtime_evidence_unavailable
    ? { ...run, report: omitUnavailableReplayReport(run.report) } : run), [runs])
  const admittedCurrent = useMemo(() => current?.runtime_evidence_unavailable ? omitUnavailableReplayReport(current) : current, [current])
  const admittableSavedRuns = useMemo(() => {
    if (!savedRuns?.length) return []
    const knownIds = new Set<string>()
    if (admittedCurrent?.replay_session_id) knownIds.add(admittedCurrent.replay_session_id)
    if (currentRecord?.id) knownIds.add(currentRecord.id)
    for (const run of admittedRuns) {
      knownIds.add(run.id)
      if (run.report.replay_session_id) knownIds.add(run.report.replay_session_id)
    }
    return savedRuns.filter(saved => (
      saved.mode === 'script_debug' &&
      !knownIds.has(`saved:${saved.id}`) &&
      (!saved.source_session_id || !knownIds.has(saved.source_session_id))
    ))
  }, [admittedCurrent, admittedRuns, currentRecord?.id, savedRuns])
  const canCompareTiming = useMemo(
    () => buildRunDiffOptions(admittedRuns, admittedCurrent, currentRecord).length + admittableSavedRuns.length > 1,
    [admittedCurrent, admittedRuns, admittableSavedRuns.length, currentRecord],
  )
  const selected = admittedRuns.find(r => r.id === selectedId) || admittedRuns[0]
  const baseline = admittedRuns.find(run => run.id === pinnedBaselineId) || selected
  const selectedConcurrencySummary = selected?.concurrencySummary || (selected?.id === currentRecord?.id ? currentRecord?.concurrencySummary : undefined)
  const selectedVUserCount = selected?.concurrency?.vusers ?? selectedConcurrencySummary?.vusers.planned
  const selectedVUserLabel = selectedVUserCount && selectedVUserCount > 1 ? `${selectedVUserCount} VUsers` : '1 VUser'
  const concurrencyOnlyFailures = useMemo(() => {
    const selectedUsesCurrent = selected?.id === currentRecord?.id
    const selectedFingerprint = selected?.contentFingerprint || (selectedUsesCurrent ? currentRecord?.contentFingerprint : undefined)
    const selectedHash = selected?.contentHash || (selectedUsesCurrent ? currentRecord?.contentHash : undefined)
    const selectedEvents = selectedUsesCurrent && admittedCurrent ? admittedCurrent.events : selected?.report.events
    if (selectedConcurrencySummary) {
      return findConcurrencyOnlyFailures({
        summary: selectedConcurrencySummary,
        currentContentFingerprint: selectedFingerprint,
        currentContentHash: selectedHash,
        currentScriptRevision: selected?.report.script_revision,
        currentEvents: selectedEvents,
        history: admittedRuns,
      })
    }
    if (currentRecord?.concurrencySummary) {
      return findConcurrencyOnlyFailures({
        summary: currentRecord.concurrencySummary,
        currentContentFingerprint: currentRecord.contentFingerprint,
        currentContentHash: currentRecord.contentHash,
        currentScriptRevision: admittedCurrent?.script_revision,
        currentEvents: admittedCurrent?.events,
        history: admittedRuns,
      })
    }
    return null
  }, [admittedCurrent, admittedRuns, currentRecord, selected, selectedConcurrencySummary])
  const compareTarget = useMemo(() => {
    const canCompareSelectedHistorical = Boolean(
      pinnedBaselineId
      && baseline
      && selected
      && pinnedBaselineId !== selected.id
      && (!currentRecord?.concurrencySummary || !admittedCurrent)
      && (selectedConcurrencySummary || !admittedCurrent),
    )
    if (canCompareSelectedHistorical && selected) {
      return {
        label: 'selected run' as const,
        heading: 'Selected configuration' as const,
        record: selected,
        report: selected.report,
        summary: selectedConcurrencySummary,
      }
    }
    if (admittedCurrent) {
      return {
        label: 'current run' as const,
        heading: 'Current configuration' as const,
        record: currentRecord,
        report: admittedCurrent,
        summary: currentRecord?.concurrencySummary,
      }
    }
    return null
  }, [admittedCurrent, baseline, currentRecord, pinnedBaselineId, selected, selectedConcurrencySummary])
  const diff = useMemo(() => baseline && compareTarget ? compareRuns(baseline.report, compareTarget.report) : [], [baseline, compareTarget])
  const multiVUserSummaryDeltas = useMemo(() => {
    if (!baseline?.concurrencySummary || !compareTarget?.summary || baseline.id === compareTarget.record?.id) return []
    return buildMultiVUserRunDiff(baseline.concurrencySummary, compareTarget.summary)
  }, [baseline?.concurrencySummary, baseline?.id, compareTarget])
  if (!selected) {
    if (!canCompareTiming) return null
    return (
      <details className="debug-run-history">
        <summary>Recent runs ({runs.length}) · Compare evidence</summary>
        <details className="debug-run-diff-section" open>
          <summary>Compare timing between runs</summary>
          <LazyLoadBoundary title="The run comparison could not be loaded.">
            <Suspense fallback={<p role="status">Loading the run comparison…</p>}>
              <DebugRunDiffPanel
                runs={admittedRuns}
                current={admittedCurrent}
                currentRecord={currentRecord}
                savedRuns={admittableSavedRuns}
                savedRunRecords={savedRunRecords}
                loadingSavedRunId={loadingSavedRunId}
                savedRunLoadError={savedRunLoadError}
                onLoadSavedRun={onLoadSavedRun}
              />
            </Suspense>
          </LazyLoadBoundary>
        </details>
      </details>
    )
  }
  return <details className="debug-run-history"><summary>Recent runs ({runs.length}) · Compare evidence</summary><p>Evidence stays in this editor session (up to 5 runs). Export to retain it before closing.</p><label>Inspect run<select title={`${selected.report.started_at} · ${selected.report.protocol}`} value={selected.id} onChange={e => setSelectedId(e.target.value)}>{admittedRuns.map(r => { const vuCount = r.concurrency?.vusers ?? r.concurrencySummary?.vusers.planned; const vuText = vuCount && vuCount > 1 ? `${vuCount} VUsers` : '1 VUser'; return <option key={r.id} value={r.id}>{r.report.started_at} · {vuText} · {r.report.protocol} · {r.report.stopped ? 'Stopped' : r.report.success ? 'Passed' : 'Failed'}</option> })}</select></label><button type="button" aria-pressed={pinnedBaselineId === selected.id} onClick={() => setPinnedBaselineId(selected.id)}>Pin comparison baseline</button>
    <p><span className="ux-type-chip" data-testid="debug-history-vuser-badge">{selectedVUserLabel}</span> {selected.draft ? 'Unsaved draft' : 'Saved script'} · {selected.report.script_revision || selected.report.script_hash || 'Revision identity unavailable'} · {selected.target} · {selected.failurePolicy}</p>
    {concurrencyOnlyFailures && concurrencyOnlyFailures.items.length > 0 && (
      <section className="concurrency-only-failures" aria-label="Fails only under concurrency" data-testid="history-concurrency-only-failures">
        <h4>Fails only under concurrency</h4>
        <ul className="concurrency-only-list">
          {concurrencyOnlyFailures.items.map((item, idx) => (
            <li key={`${item.phase}:${item.action}:${item.message}:${idx}`} className="concurrency-only-item">
              <strong>{item.action}</strong> ({item.phase}) · {item.count} {item.count === 1 ? 'failure' : 'failures'} — {item.message}
              {item.vusersAffected.length > 0 && ` · VUsers: ${item.vusersAffected.map(id => formatConcurrencyVUserLabel(id)).join(', ')}`}
            </li>
          ))}
        </ul>
      </section>
    )}
    {Boolean(selected.report.dropped_event_count || selected.report.truncated_event_evidence_count) && <p className="debug-history-retention">{selected.report.dropped_event_count || 0} executions omitted · {selected.report.truncated_event_evidence_count || 0} execution details truncated in retained evidence.</p>}
    {canCompareTiming && (
      <details className="debug-run-diff-section" open>
        <summary>Compare timing between runs</summary>
        <LazyLoadBoundary title="The run comparison could not be loaded.">
          <Suspense fallback={<p role="status">Loading the run comparison…</p>}>
            <DebugRunDiffPanel
              runs={admittedRuns}
              current={admittedCurrent}
              currentRecord={currentRecord}
              savedRuns={admittableSavedRuns}
              savedRunRecords={savedRunRecords}
              loadingSavedRunId={loadingSavedRunId}
              savedRunLoadError={savedRunLoadError}
              onLoadSavedRun={onLoadSavedRun}
            />
          </Suspense>
        </LazyLoadBoundary>
      </details>
    )}
    <HistoricalEvidence key={selected.id} report={selected.report} />
    {compareTarget && <details><summary>Compare baseline with {compareTarget.label}</summary><p>Baseline: {baseline.report.started_at} · {compareTarget.label === 'selected run' ? 'Selected' : 'Current'}: {compareTarget.report.started_at}</p><div className="debug-history-columns"><section><h4>Baseline configuration</h4><SnapshotBodyPreview body={JSON.stringify(debugRunConfiguration(baseline, baseline.report), null, 2)} /></section><section><h4>{compareTarget.heading}</h4><SnapshotBodyPreview body={JSON.stringify(debugRunConfiguration(compareTarget.record, compareTarget.report), null, 2)} /></section></div>{multiVUserSummaryDeltas.length > 0 && <section aria-label="Multi-VUser metric deltas"><h4>Multi-VUser summary deltas</h4><ul>{multiVUserSummaryDeltas.map(row => <li key={row.key}><strong>{row.name}</strong> ({row.kind} · {row.phase}): count {row.baselineCount} → {row.currentCount} ({row.countDelta >= 0 ? `+${row.countDelta}` : row.countDelta}), failures {row.baselineFailures} → {row.currentFailures} ({row.failuresDelta >= 0 ? `+${row.failuresDelta}` : row.failuresDelta}), P95 {row.baselineP95Ms.toFixed(1)} → {row.currentP95Ms.toFixed(1)} ms ({row.p95DeltaMs >= 0 ? `+${row.p95DeltaMs.toFixed(1)}` : row.p95DeltaMs.toFixed(1)} ms)</li>)}</ul></section>}{diff.filter(row => row.fields.length).map(row => <details key={row.key}><summary>{(row.after || row.before)!.action_name} · {eventLocation((row.after || row.before)!)} · {row.fields.join(', ')}</summary><div className="debug-history-columns"><SnapshotBodyPreview body={JSON.stringify(row.before || null, null, 2)} /><SnapshotBodyPreview body={JSON.stringify(row.after || null, null, 2)} /></div></details>)}{multiVUserSummaryDeltas.length === 0 && diff.every(row => !row.fields.length) && <p>No outcome, request, response, assertion or variable differences in retained evidence.</p>}</details>}
  </details>
}

function BreakpointNumber({ label, value, minimum, placeholder, disabled, onCommit }: { label: string; value: number | undefined; minimum: number; placeholder: string; disabled: boolean; onCommit: (value: number | undefined) => void }) {
  const [draft, setDraft] = useState(value == null ? '' : String(value))
  useEffect(() => setDraft(value == null ? '' : String(value)), [value, disabled])
  const commit = () => {
    const parsed = draft.trim() === '' ? undefined : Number(draft)
    if (parsed != null && !Number.isFinite(parsed)) { setDraft(value == null ? '' : String(value)); return }
    const next = parsed == null ? undefined : Math.max(minimum, Math.min(1000000, Math.trunc(parsed)))
    setDraft(next == null ? '' : String(next))
    if (next !== value) onCommit(next)
  }
  return <label>{label}<input type="number" min={minimum} max={1000000} disabled={disabled} value={draft} placeholder={placeholder} onChange={e => setDraft(e.target.value)} onBlur={commit} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); e.currentTarget.blur() } }} /></label>
}

export function DebugBreakpointControls({ breakpoints, disabled, disabledTitle, onChange }: { breakpoints: ScriptDebugBreakpoint[]; disabled: boolean; disabledTitle?: string; onChange: (next: ScriptDebugBreakpoint[]) => void }) {
  const persistent = breakpoints.filter(b => !b.once)
  return <details className="debug-breakpoint-controls" title={disabled ? disabledTitle : undefined}><summary>Breakpoints ({persistent.length})</summary><button type="button" disabled={disabled || !persistent.length} title={disabled ? disabledTitle : undefined} onClick={() => onChange(breakpoints.map(b => b.once ? b : { ...b, disabled: persistent.some(p => !p.disabled) }))}>{persistent.some(b => !b.disabled) ? 'Disable all breakpoints' : 'Enable all breakpoints'}</button><p>Hit count counts eligible visits during this run. Iteration is zero-based and available on nested action breakpoints; it targets the innermost loop. Editing breakpoints resets hit counts.</p>{persistent.map((bp, index) => <div className="debug-session-tools" key={index}><span>{bp.phase} {bp.action_index + 1}{bp.step_path?.length ? ` › ${bp.step_path.join(' › ')}` : bp.request_index != null ? ` › request ${bp.request_index + 1}` : ''}</span><label><input type="checkbox" disabled={disabled} checked={!bp.disabled} onChange={e => onChange(breakpoints.map(b => b === bp ? { ...b, disabled: !e.target.checked } : b))} />Enabled</label><BreakpointNumber label="Break on hit" minimum={1} disabled={disabled} value={bp.hit_count || undefined} placeholder="Every hit" onCommit={hit_count => onChange(breakpoints.map(b => b === bp ? { ...b, hit_count } : b))} /><BreakpointNumber label="Loop iteration" minimum={0} disabled={disabled || (!bp.step_path?.length && bp.request_index == null)} value={bp.iteration} placeholder="Any" onCommit={iteration => onChange(breakpoints.map(b => b === bp ? { ...b, iteration } : b))} /></div>)}</details>
}
