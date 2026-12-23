import { type ReactNode, useEffect, useState } from 'react'
import {
  type ContentCheckConfig,
  type DFETransform,
  type NetworkSimulationConfig,
  type WebRuntimeConfig,
} from '../../types/scripts'
import NetworkProfileRows from './NetworkProfileRows'
import SoapInactiveBadge from '../runtime-settings/SoapInactiveBadge'
import { TriStateOverrideSelect } from '../runtime-settings/ScenarioOverrideFields'
import { ScriptValueInheritText } from '../runtime-settings/inheritedScriptValue'
import { useInheritedScriptValueAt, useInheritsUnknownScriptValue } from '../runtime-settings/inheritedScriptValueState'
import ContentCheckRows from './ContentCheckRows'
import { ParsedDraftInput, ParsedDraftTextarea } from '../ParsedDraftText'
import { NETWORK_PRESET_OPTIONS, networkSimulationModeChosen, withImpliedNetworkSimulationMode } from './networkProfileModel'
import { formatKeyValues, formatList, inheritLabel, inheritedPlaceholder as inh, parseIntegerInput, parseKeyValues, parseList } from '../runtimeFieldParsers'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../../types/generated/runtimeConfigCatalog'
import { storedValueNotSupportedLabel } from '../protocolRuntimeOptions'
import { DurationHint } from '../MillisecondsInput'
import { RuntimeSectionHeading } from './RuntimeHeadingContext'
import '../runtime-settings/ScenarioOverrideFields.css'

// The options of each Web/HTTP select, so an inheriting option names the inherited value by its label.
const DOWNLOAD_FILTER_MODE_OPTIONS = [
  { value: 'none', label: 'None' },
  { value: 'allow_list', label: 'Allow list' },
  { value: 'block_list', label: 'Block list' },
] as const

const NETWORK_SIMULATION_MODE_OPTIONS = [
  { value: 'max', label: 'Maximum throughput' },
  { value: 'preset', label: 'Preset' },
  { value: 'custom', label: 'Custom' },
] as const

const STREAMING_MODE_OPTIONS = [
  { value: 'adaptive', label: 'Adaptive' },
  { value: 'fixed', label: 'Fixed bitrate' },
] as const

const STREAMING_BANDWIDTH_ESTIMATION_OPTIONS = [
  { value: 'rolling', label: 'Rolling average' },
  { value: 'instant', label: 'Instant' },
] as const

// The transforms pkg/dsl/validate.go isAllowedDataFormattingTransform accepts
// (WebHttpTab.test.tsx reads that list), in its order.
const DATA_FORMATTING_TRANSFORM_TYPES = ['base64', 'gzip', 'json_to_xml', 'xml_to_json', 'url_decode', 'url_encode', 'html_unescape', 'html_escape'] as const

/** A whole number of seconds (Go int), named and bounded by the catalog. */
const STREAMING_BUFFER_FIELD = runtimeConfigField('web_runtime.streaming.buffer_size_seconds')
const STREAMING_BUFFER_LABEL = runtimeConfigFieldDisplayLabel('web_runtime.streaming.buffer_size_seconds') ?? 'Streaming buffer duration (s)'

export interface WebHttpTabProps {
  web?: WebRuntimeConfig
  /** The value this section inherits (scenario default) — fills input placeholders. */
  inheritedWeb?: WebRuntimeConfig
  /** Hand back this layer's whole web_runtime section (undefined clears it). The
   * runtime editor lists only the leaves that changed, so a control must not copy
   * inherited values into the section. */
  setWeb: (next: WebRuntimeConfig | undefined) => void
  /** Whether this layer lists `path` (a stored empty list comes back without a value). */
  overridden?: (path: string) => boolean
  /** Returns one path to inherited. Without it the tab clears the value itself. */
  resetPath?: (path: string) => void
  /** Wraps each control with its provenance badge and reset action (paths under web_runtime.). */
  renderField?: (path: string, label: string, control: ReactNode, wide?: boolean) => ReactNode
  /** Every protocol of the mount is SOAP: the download filter does not act on its POST XML requests. */
  soapOnly?: boolean
}

/**
 * Each list and map below (content checks, profiles, transforms, source IPs,
 * filter hosts, attributes) is one override unit: a layer that sets it replaces
 * the inherited one whole. These helpers show what is inherited and what an
 * edit replaces, so adding one entry never silently drops the inherited ones.
 */
function InheritedUnitNote({ testId, inheritedCount, noun, listed, ownCount, entries, addStartsFromInherited, onCopy, onReset }: {
  testId: string
  inheritedCount: number
  noun: string
  listed: boolean
  ownCount: number
  entries?: ReactNode[]
  /** A list edited with an Add button: the first Add starts from the inherited entries. A typed field starts empty. */
  addStartsFromInherited?: boolean
  onCopy?: () => void
  onReset: () => void
}) {
  if (!listed) {
    if (inheritedCount === 0) return null
    return (
      <div className="runtime-inherited-unit" data-testid={`${testId}-inherited`}>
        <p className="form-hint">
          Inherited {noun} ({inheritedCount}). {addStartsFromInherited
            ? `Adding here replaces the inherited ${noun} for this layer; the first Add starts from the inherited entries, so you can keep them.`
            : `What you type here replaces the inherited ${noun} for this layer.${onCopy ? ` To keep them, use Edit inherited ${noun} here first.` : ''}`}
        </p>
        {entries && entries.length > 0 && (
          <ul className="runtime-inherited-unit-list" aria-label={`Inherited ${noun}`}>
            {entries.map((entry, index) => <li key={index}>{entry}</li>)}
          </ul>
        )}
        {onCopy && <button type="button" className="link-button runtime-override-reset" onClick={onCopy}>Edit inherited {noun} here</button>}
      </div>
    )
  }
  if (ownCount > 0) {
    return inheritedCount > 0
      ? <p className="form-hint" data-testid={`${testId}-replaces`}>These {noun} replace the {inheritedCount} inherited for this layer. <button type="button" className="link-button runtime-override-reset" aria-label={`Reset to inherited (${noun})`} onClick={onReset}>Reset to inherited</button></p>
      : null
  }
  return (
    <p className="form-hint" data-testid={`${testId}-none`}>
      No {noun} for this layer{inheritedCount > 0 ? `: this replaces the ${inheritedCount} inherited` : ''}. <button type="button" className="link-button runtime-override-reset" aria-label={`Reset to inherited (${noun})`} onClick={onReset}>Reset to inherited</button>
    </p>
  )
}

const NETWORK_SIMULATION_PATH = 'web_runtime.network_simulation.'
const NETWORK_SIMULATION_LEAVES = ['mode', 'preset', 'bandwidth_kbps', 'download_kbps', 'upload_kbps', 'latency_ms', 'jitter_ms', 'packet_loss_pct'] as const satisfies ReadonlyArray<keyof NetworkSimulationConfig>

/**
 * The network simulation a mode-less profile row layers onto, leaf by leaf:
 * this layer's value where it states the leaf (a v1 whole-section row states
 * every leaf, so one it omits runs unset), else the inherited one.
 */
function profileBaseSimulation(own: NetworkSimulationConfig | undefined, inherited: NetworkSimulationConfig | undefined, stated: (path: string) => boolean): NetworkSimulationConfig | undefined {
  if (!own && !inherited) return undefined
  const base: Record<string, unknown> = {}
  for (const leaf of NETWORK_SIMULATION_LEAVES) {
    const value = stated(`${NETWORK_SIMULATION_PATH}${leaf}`) ? own?.[leaf] : inherited?.[leaf]
    if (value !== undefined) base[leaf] = value
  }
  return base as NetworkSimulationConfig
}

function contentCheckSummary(check: ContentCheckConfig): string {
  const target = check.text || [check.left_boundary, check.right_boundary].filter(Boolean).join(' ... ') || 'Empty check'
  const scope = check.scope === 'main_document' ? 'main document' : check.scope === 'resource' ? 'resource' : 'any response'
  return `${target} (${check.fail_if_found !== false ? 'fail if found' : 'fail if missing'}, ${scope})`
}

function hasWebRuntimeValue(value: unknown): boolean {
  if (value === undefined || value === null || value === '') return false
  // A list is an override unit even when empty: removing its last entry keeps
  // an explicit empty list (no entries for this layer) until it is reset,
  // whatever else the section sets. A new blank row is retained too, so the
  // operator can fill it instead of having it disappear.
  if (Array.isArray(value)) return true
  if (typeof value === 'object') return Object.values(value as Record<string, unknown>).some(hasWebRuntimeValue)
  // Explicit false and zero are meaningful overrides.
  return true
}

function isWebEmpty(web: WebRuntimeConfig): boolean {
  // An attribute is a name, so "name=" (an empty value) is still an entry
  // this layer sets, typed or stored.
  return !Object.entries(web).some(([key, value]) => key === 'additional_attributes'
    ? Object.keys(value ?? {}).length > 0
    : hasWebRuntimeValue(value))
}

function looksLikeIp(value: string): boolean {
  const trimmed = value.trim()
  const ipv4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(trimmed)
  if (ipv4) return ipv4.slice(1).every(octet => Number(octet) <= 255)
  return trimmed.includes(':')
    && /^[0-9a-fA-F:]+$/.test(trimmed)
    && (trimmed.match(/:/g)?.length ?? 0) >= 2
}

/**
 * WebHttpTab edits the full WebRuntimeConfig override section — source IPs,
 * additional attributes, download filters, network simulation, streaming,
 * content checks, network-profile mix, and data formatting. It merges field
 * edits into the section and collapses an emptied section back to undefined so
 * an all-cleared tab does not emit a spurious override.
 */
export default function WebHttpTab({ web, inheritedWeb, setWeb, overridden, resetPath, renderField, soapOnly }: WebHttpTabProps) {
  const wrap = (path: string, label: string, control: ReactNode, wide?: boolean): ReactNode =>
    (renderField ? renderField(`web_runtime.${path}`, label, control, wide) : control)
  // On a mount with no single script, an inheriting field resolves to each script's value.
  // A row below that states one leaf leaves the others unknown: each field follows its own path.
  const scriptValueUnknown = useInheritsUnknownScriptValue(['web_runtime'])
  const unknownAt = useInheritedScriptValueAt()
  // Whether the network simulation mode was picked in the Mode select, so a
  // value typed and cleared again does not drop it back to Inherit. A stored
  // mode its values do not imply reads as picked.
  const [modeChosen, setModeChosen] = useState(() => networkSimulationModeChosen(web?.network_simulation))
  // A block cleared from outside (reset to inherited, another layer) starts
  // over: nothing is picked until the Mode select is used again.
  const networkSimulationCleared = !web?.network_simulation
  useEffect(() => {
    if (networkSimulationCleared) setModeChosen(false)
  }, [networkSimulationCleared])
  const patchWeb = (next: Partial<WebRuntimeConfig>) => {
    const merged = { ...web, ...next } as WebRuntimeConfig
    setWeb(isWebEmpty(merged) ? undefined : merged)
  }
  const listed = (path: string, own: unknown) => own !== undefined || Boolean(overridden?.(`web_runtime.${path}`))
  const reset = (path: string, clear: () => void) => () => (resetPath ? resetPath(`web_runtime.${path}`) : clear())
  // Whether this layer states one network-simulation leaf: a value it sets, or a path it covers.
  const simulationLeafStated = (path: string) => {
    if (!path.startsWith(NETWORK_SIMULATION_PATH)) return false
    const leaf = path.slice(NETWORK_SIMULATION_PATH.length) as keyof NetworkSimulationConfig
    return web?.network_simulation?.[leaf] !== undefined || Boolean(overridden?.(path))
  }

  const contentChecks = web?.content_checks ?? []
  const profiles = web?.network_profiles ?? []
  const chain = web?.data_formatting?.chain ?? []
  const inheritedChecks = inheritedWeb?.content_checks ?? []
  const inheritedProfiles = inheritedWeb?.network_profiles ?? []
  const inheritedChain = inheritedWeb?.data_formatting?.chain ?? []
  const inheritedSourceIps = inheritedWeb?.source_ips ?? []
  const inheritedHosts = inheritedWeb?.download_filters?.hosts ?? []
  const inheritedAttributes = inheritedWeb?.additional_attributes ?? {}
  const checksListed = listed('content_checks', web?.content_checks)
  const profilesListed = listed('network_profiles', web?.network_profiles)
  const chainListed = listed('data_formatting.chain', web?.data_formatting?.chain)
  const sourceIpsListed = listed('source_ips', web?.source_ips)
  const hostsListed = listed('download_filters.hosts', web?.download_filters?.hosts)
  const attributesListed = listed('additional_attributes', web?.additional_attributes)
  // The first edit of an inherited list starts from the inherited entries, so
  // adding one keeps the rest instead of replacing them with a single entry.
  const baseChecks = checksListed ? contentChecks : inheritedChecks
  const baseProfiles = profilesListed ? profiles : inheritedProfiles
  const baseChain = chainListed ? chain : inheritedChain
  const patchChain = (next: DFETransform[] | undefined) => patchWeb({ data_formatting: { ...web?.data_formatting, chain: next } })
  const hasInvalidSourceIp = (web?.source_ips ?? []).some(sourceIp => !looksLikeIp(sourceIp))

  const supportedTransformType = (type: string | undefined) => (DATA_FORMATTING_TRANSFORM_TYPES as readonly string[]).includes((type ?? '').trim())
  const transformTypeValue = (type: string | undefined) => (supportedTransformType(type) ? (type ?? '').trim() : type ?? '')
  const transformTypeOutside = (type: string | undefined) => (type ?? '').trim() !== '' && !supportedTransformType(type)
  const patchTransform = (index: number, next: Partial<DFETransform>) => {
    const updated = chain.map((transform, i) => (i === index ? { ...transform, ...next } : transform))
    patchWeb({ data_formatting: { ...web?.data_formatting, chain: updated } })
  }

  return (
    <ScriptValueInheritText unknown={scriptValueUnknown} unknownAt={unknownAt}>
      <div className="scenario-browser-grid">
        {/* Each unit's inherited note holds a list and buttons, so it sits beside the field's label, not inside it. */}
        {wrap('source_ips', 'Source IPs', <div key="source_ips" className="runtime-inherited-unit-field" data-inherit-path="web_runtime.source_ips">
          <label>
            <span>Source IPs</span>
            <ParsedDraftInput
              className="settings-input"
              type="text"
              value={web?.source_ips}
              parse={parseList}
              format={formatList}
              aria-invalid={hasInvalidSourceIp}
              onValue={ips => patchWeb({ source_ips: ips?.length ? ips : undefined })}
              placeholder={sourceIpsListed ? undefined : inh(formatList(inheritedSourceIps))}
            />
            <small className="form-hint">Comma-separated IPv4 or IPv6 addresses, for example 10.0.0.1, 10.0.0.2.</small>
            {hasInvalidSourceIp && <small className="settings-field-error" role="alert">Enter valid IPv4 or IPv6 addresses.</small>}
          </label>
          <InheritedUnitNote
            testId="web-source-ips"
            noun="source IPs"
            inheritedCount={inheritedSourceIps.length}
            listed={sourceIpsListed}
            ownCount={web?.source_ips?.length ?? 0}
            onCopy={() => patchWeb({ source_ips: [...inheritedSourceIps] })}
            onReset={reset('source_ips', () => patchWeb({ source_ips: undefined }))}
          />
        </div>)}
        {wrap('additional_attributes', 'Additional attributes', <div key="additional_attributes" className="runtime-inherited-unit-field" data-inherit-path="web_runtime.additional_attributes">
          <label>
            <span>Additional attributes</span>
            <ParsedDraftTextarea
              className="settings-input"
              rows={3}
              value={web?.additional_attributes}
              parse={parseKeyValues}
              format={formatKeyValues}
              onValue={map => patchWeb({ additional_attributes: map && Object.keys(map).length ? map : undefined })}
              placeholder={attributesListed ? undefined : inh(formatKeyValues(inheritedAttributes))}
            />
            <small className="form-hint">One key=value per line.</small>
          </label>
          <InheritedUnitNote
            testId="web-additional-attributes"
            noun="additional attributes"
            inheritedCount={Object.keys(inheritedAttributes).length}
            listed={attributesListed}
            ownCount={Object.keys(web?.additional_attributes ?? {}).length}
            onCopy={() => patchWeb({ additional_attributes: { ...inheritedAttributes } })}
            onReset={reset('additional_attributes', () => patchWeb({ additional_attributes: undefined }))}
          />
        </div>)}
      </div>

      <div className="scenario-assignment-header">
        <div><RuntimeSectionHeading>Download filters</RuntimeSectionHeading>{soapOnly && <SoapInactiveBadge block="download_filters" />}</div>
      </div>
      <div className="scenario-browser-grid">
        {wrap('download_filters.mode', 'Filter mode', <label key="download_filters.mode" data-inherit-path="web_runtime.download_filters.mode">
          <span>Filter mode</span>
          <select
            className="settings-input"
            value={web?.download_filters?.mode || ''}
            onChange={event => patchWeb({ download_filters: { ...web?.download_filters, mode: event.target.value || undefined } })}
          >
            <option value="">{inheritLabel(inheritedWeb?.download_filters?.mode, DOWNLOAD_FILTER_MODE_OPTIONS)}</option>
            {DOWNLOAD_FILTER_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>)}
        {wrap('download_filters.hosts', 'Filter hosts', <div key="download_filters.hosts" className="runtime-inherited-unit-field" data-inherit-path="web_runtime.download_filters.hosts">
          <label>
            <span>Filter hosts</span>
            <ParsedDraftInput
              className="settings-input"
              type="text"
              value={web?.download_filters?.hosts}
              parse={parseList}
              format={formatList}
              onValue={hosts => patchWeb({ download_filters: { ...web?.download_filters, hosts: hosts?.length ? hosts : undefined } })}
              placeholder={hostsListed ? undefined : inh(formatList(inheritedHosts))}
            />
            <small className="form-hint">Comma-separated, for example cdn.example.com, static.example.com.</small>
          </label>
          <InheritedUnitNote
            testId="web-filter-hosts"
            noun="filter hosts"
            inheritedCount={inheritedHosts.length}
            listed={hostsListed}
            ownCount={web?.download_filters?.hosts?.length ?? 0}
            onCopy={() => patchWeb({ download_filters: { ...web?.download_filters, hosts: [...inheritedHosts] } })}
            onReset={reset('download_filters.hosts', () => patchWeb({ download_filters: { ...web?.download_filters, hosts: undefined } }))}
          />
        </div>)}
      </div>

      <div className="scenario-assignment-header">
        <div><RuntimeSectionHeading>Network simulation</RuntimeSectionHeading></div>
      </div>
      <div className="scenario-browser-grid">
        {wrap('network_simulation.mode', 'Network simulation mode', <label key="network_simulation.mode" data-inherit-path="web_runtime.network_simulation.mode">
          <span>Mode</span>
          <select className="settings-input" value={web?.network_simulation?.mode || ''} onChange={event => {
            setModeChosen(Boolean(event.target.value))
            patchWeb({ network_simulation: { ...web?.network_simulation, mode: event.target.value || undefined } })
          }}>
            <option value="">{inheritLabel(inheritedWeb?.network_simulation?.mode, NETWORK_SIMULATION_MODE_OPTIONS)}</option>
            {NETWORK_SIMULATION_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>)}
        {wrap('network_simulation.preset', 'Preset', <label key="network_simulation.preset" data-inherit-path="web_runtime.network_simulation.preset">
          <span>Preset</span>
          <select className="settings-input" value={web?.network_simulation?.preset || ''} onChange={event => patchWeb({ network_simulation: withImpliedNetworkSimulationMode({ ...web?.network_simulation, preset: event.target.value || undefined }, web?.network_simulation, modeChosen) })}>
            <option value="">{inheritLabel(inheritedWeb?.network_simulation?.preset, NETWORK_PRESET_OPTIONS)}</option>
            {NETWORK_PRESET_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>)}
        {wrap('network_simulation.bandwidth_kbps', 'Bandwidth (kbps)', <label key="network_simulation.bandwidth_kbps" data-inherit-path="web_runtime.network_simulation.bandwidth_kbps"><span>Bandwidth (kbps)</span><input className="settings-input" type="number" min={0} value={web?.network_simulation?.bandwidth_kbps ?? ''} onChange={event => patchWeb({ network_simulation: withImpliedNetworkSimulationMode({ ...web?.network_simulation, bandwidth_kbps: event.target.value === '' ? undefined : Number(event.target.value) }, web?.network_simulation, modeChosen) })} placeholder={inh(inheritedWeb?.network_simulation?.bandwidth_kbps)} /></label>)}
        {wrap('network_simulation.download_kbps', 'Download (kbps)', <label key="network_simulation.download_kbps" data-inherit-path="web_runtime.network_simulation.download_kbps"><span>Download (kbps)</span><input className="settings-input" type="number" min={0} value={web?.network_simulation?.download_kbps ?? ''} onChange={event => patchWeb({ network_simulation: withImpliedNetworkSimulationMode({ ...web?.network_simulation, download_kbps: event.target.value === '' ? undefined : Number(event.target.value) }, web?.network_simulation, modeChosen) })} placeholder={inh(inheritedWeb?.network_simulation?.download_kbps)} /></label>)}
        {wrap('network_simulation.upload_kbps', 'Upload (kbps)', <label key="network_simulation.upload_kbps" data-inherit-path="web_runtime.network_simulation.upload_kbps"><span>Upload (kbps)</span><input className="settings-input" type="number" min={0} value={web?.network_simulation?.upload_kbps ?? ''} onChange={event => patchWeb({ network_simulation: withImpliedNetworkSimulationMode({ ...web?.network_simulation, upload_kbps: event.target.value === '' ? undefined : Number(event.target.value) }, web?.network_simulation, modeChosen) })} placeholder={inh(inheritedWeb?.network_simulation?.upload_kbps)} /></label>)}
        {wrap('network_simulation.latency_ms', 'Latency (ms)', <label key="network_simulation.latency_ms" data-inherit-path="web_runtime.network_simulation.latency_ms"><span>Latency (ms)</span><input className="settings-input" type="number" min={0} value={web?.network_simulation?.latency_ms ?? ''} onChange={event => patchWeb({ network_simulation: withImpliedNetworkSimulationMode({ ...web?.network_simulation, latency_ms: event.target.value === '' ? undefined : Number(event.target.value) }, web?.network_simulation, modeChosen) })} placeholder={inh(inheritedWeb?.network_simulation?.latency_ms)} /><DurationHint valueMs={web?.network_simulation?.latency_ms} /></label>)}
        {wrap('network_simulation.jitter_ms', 'Jitter (ms)', <label key="network_simulation.jitter_ms" data-inherit-path="web_runtime.network_simulation.jitter_ms"><span>Jitter (ms)</span><input className="settings-input" type="number" min={0} value={web?.network_simulation?.jitter_ms ?? ''} onChange={event => patchWeb({ network_simulation: { ...web?.network_simulation, jitter_ms: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedWeb?.network_simulation?.jitter_ms)} /><DurationHint valueMs={web?.network_simulation?.jitter_ms} /></label>)}
        {wrap('network_simulation.packet_loss_pct', 'Packet loss (%)', <label key="network_simulation.packet_loss_pct" data-inherit-path="web_runtime.network_simulation.packet_loss_pct"><span>Packet loss (%)</span><input className="settings-input" type="number" min={0} value={web?.network_simulation?.packet_loss_pct ?? ''} onChange={event => patchWeb({ network_simulation: { ...web?.network_simulation, packet_loss_pct: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedWeb?.network_simulation?.packet_loss_pct)} /></label>)}
      </div>

      <div className="scenario-assignment-header">
        <div><RuntimeSectionHeading>Streaming</RuntimeSectionHeading></div>
      </div>
      <div className="scenario-browser-grid">
        {wrap('streaming.mode', 'Streaming mode', <label key="streaming.mode" data-inherit-path="web_runtime.streaming.mode">
          <span>Mode</span>
          <select className="settings-input" value={web?.streaming?.mode || ''} onChange={event => patchWeb({ streaming: { ...web?.streaming, mode: event.target.value || undefined } })}>
            <option value="">{inheritLabel(inheritedWeb?.streaming?.mode, STREAMING_MODE_OPTIONS)}</option>
            {STREAMING_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>)}
        {wrap('streaming.buffer_size_seconds', STREAMING_BUFFER_LABEL, <label key="streaming.buffer_size_seconds" data-inherit-path="web_runtime.streaming.buffer_size_seconds"><span>{STREAMING_BUFFER_LABEL}</span><input className="settings-input" type="number" step={1} min={STREAMING_BUFFER_FIELD?.min ?? 0} max={STREAMING_BUFFER_FIELD?.max} value={web?.streaming?.buffer_size_seconds ?? ''} onChange={event => patchWeb({ streaming: { ...web?.streaming, buffer_size_seconds: parseIntegerInput(event.target.value, STREAMING_BUFFER_FIELD?.min ?? 0, STREAMING_BUFFER_FIELD?.max) } })} placeholder={inh(inheritedWeb?.streaming?.buffer_size_seconds)} /></label>)}
        {wrap('streaming.fixed_bitrate_kbps', 'Fixed bitrate (kbps)', <label key="streaming.fixed_bitrate_kbps" data-inherit-path="web_runtime.streaming.fixed_bitrate_kbps"><span>Fixed bitrate (kbps)</span><input className="settings-input" type="number" min={0} value={web?.streaming?.fixed_bitrate_kbps ?? ''} onChange={event => patchWeb({ streaming: { ...web?.streaming, fixed_bitrate_kbps: event.target.value === '' ? undefined : Number(event.target.value) } })} placeholder={inh(inheritedWeb?.streaming?.fixed_bitrate_kbps)} /></label>)}
        {wrap('streaming.bandwidth_estimation', 'Bandwidth estimation', <label key="streaming.bandwidth_estimation" data-inherit-path="web_runtime.streaming.bandwidth_estimation">
          <span>Bandwidth estimation</span>
          <select className="settings-input" value={web?.streaming?.bandwidth_estimation || ''} onChange={event => patchWeb({ streaming: { ...web?.streaming, bandwidth_estimation: event.target.value || undefined } })}>
            <option value="">{inheritLabel(inheritedWeb?.streaming?.bandwidth_estimation, STREAMING_BANDWIDTH_ESTIMATION_OPTIONS)}</option>
            {STREAMING_BANDWIDTH_ESTIMATION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>)}
      </div>

      <div className="scenario-assignment-header">
        <div><RuntimeSectionHeading>Content checks</RuntimeSectionHeading></div>
      </div>
      {wrap('content_checks', 'Content checks', (
        <div className="runtime-override-unit">
      <InheritedUnitNote
        testId="web-content-checks"
        addStartsFromInherited
        noun="content checks"
        inheritedCount={inheritedChecks.length}
        listed={checksListed}
        ownCount={contentChecks.length}
        entries={inheritedChecks.map(contentCheckSummary)}
        onCopy={() => patchWeb({ content_checks: structuredClone(inheritedChecks) })}
        onReset={reset('content_checks', () => patchWeb({ content_checks: undefined }))}
      />
      <ContentCheckRows
        checks={contentChecks}
        onChange={next => patchWeb({ content_checks: next })}
        onAdd={() => patchWeb({ content_checks: [...structuredClone(baseChecks), {}] })}
      />
        </div>
      ), true)}

      <div className="scenario-assignment-header">
        <div><RuntimeSectionHeading>Network profile mix</RuntimeSectionHeading></div>
      </div>
      {wrap('network_profiles', 'Network profile mix', (
        <div className="runtime-override-unit">
      <InheritedUnitNote
        testId="web-network-profiles"
        addStartsFromInherited
        noun="network profiles"
        inheritedCount={inheritedProfiles.length}
        listed={profilesListed}
        ownCount={profiles.length}
        entries={inheritedProfiles.map(profile => `${profile.name || 'Unnamed profile'} (weight ${profile.weight ?? 0}${profile.preset ? `, ${profile.preset}` : ''})`)}
        onCopy={() => patchWeb({ network_profiles: structuredClone(inheritedProfiles) })}
        onReset={reset('network_profiles', () => patchWeb({ network_profiles: undefined }))}
      />
      <NetworkProfileRows profiles={profiles} addFrom={baseProfiles} inherited={profileBaseSimulation(web?.network_simulation, inheritedWeb?.network_simulation, simulationLeafStated)} statedByThisLayer={simulationLeafStated} removeButtonClassName="link-button runtime-override-action-link" onChange={next => patchWeb({ network_profiles: next })} />
        </div>
      ), true)}

      <div className="scenario-assignment-header">
        <div><RuntimeSectionHeading>Data formatting</RuntimeSectionHeading></div>
      </div>
      <div className="scenario-browser-grid">
        {wrap('data_formatting.auto_detect', 'Auto-detect formatting', (
          <TriStateOverrideSelect
            label="Auto-detect formatting"
            hint="Detect and decode response encodings automatically."
            value={web?.data_formatting?.auto_detect}
            inheritedValue={Boolean(inheritedWeb?.data_formatting?.auto_detect)}
            paths={renderField ? undefined : ['web_runtime.data_formatting.auto_detect']}
            onChange={next => (next === undefined
              ? reset('data_formatting.auto_detect', () => patchWeb({ data_formatting: { ...web?.data_formatting, auto_detect: undefined } }))()
              : patchWeb({ data_formatting: { ...web?.data_formatting, auto_detect: next } }))}
          />
        ))}
      </div>
      {wrap('data_formatting.chain', 'Data formatting transforms', (
        <div className="runtime-override-unit">
      <InheritedUnitNote
        testId="web-transform-chain"
        addStartsFromInherited
        noun="transforms"
        inheritedCount={inheritedChain.length}
        listed={chainListed}
        ownCount={chain.length}
        entries={inheritedChain.map(transform => transform.type || 'Untyped transform')}
        onCopy={() => patchChain(structuredClone(inheritedChain))}
        onReset={reset('data_formatting.chain', () => patchChain(undefined))}
      />
      {chain.map((transform, index) => (
        <div className="scenario-browser-grid" key={`dfe-${index}`}>
          <label>
            <span>Transform type</span>
            {/* The validator trims the type; a stored type it refuses stays shown, but cannot be chosen anew. */}
            <select className="settings-input" aria-label="Transform type" value={transformTypeValue(transform.type)} onChange={event => patchTransform(index, { type: event.target.value || undefined })}>
              <option value="">Select a transform</option>
              {transformTypeOutside(transform.type) && <option value={transform.type} disabled>{storedValueNotSupportedLabel(transform.type ?? '')}</option>}
              {DATA_FORMATTING_TRANSFORM_TYPES.map(type => <option key={type} value={type}>{type}</option>)}
            </select>
          </label>
          <label>
            <span>Options</span>
            <ParsedDraftTextarea
              className="settings-input"
              rows={2}
              value={transform.options}
              parse={parseKeyValues}
              format={formatKeyValues}
              onValue={map => patchTransform(index, { options: map && Object.keys(map).length ? map : undefined })}
              placeholder={'key=value\nper line'}
            />
          </label>
          <button type="button" className="link-button runtime-override-action-link" aria-label={`Remove transform ${index + 1}`} onClick={() => patchChain(chain.filter((_, i) => i !== index))}>Remove</button>
        </div>
      ))}
      <button type="button" className="btn btn-sm btn-secondary" onClick={() => patchChain([...structuredClone(baseChain), {}])}>Add transform</button>
        </div>
      ), true)}
    </ScriptValueInheritText>
  )
}
