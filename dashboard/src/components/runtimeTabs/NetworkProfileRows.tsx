import { type NetworkProfileWeight, type NetworkSimulationConfig } from '../../types/scripts'
import { inheritLabel } from '../runtimeFieldParsers'
import { ScriptValueInheritText } from '../runtime-settings/inheritedScriptValue'
import { useInheritedScriptValueAt } from '../runtime-settings/inheritedScriptValueState'
import { NETWORK_PRESET_OPTIONS, NEW_NETWORK_PROFILE, effectiveNetworkProfileMode } from './networkProfileModel'
import { formatMillisecondsAsSecondsValue } from '../runtimeTiming'

const MODE_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: 'custom', label: 'Custom' },
  { value: 'preset', label: 'Preset' },
  { value: 'max', label: 'Maximum throughput' },
]

function optionalNumber(value: string): number | undefined {
  return value === '' ? undefined : Number(value)
}

/** A mode change drops the values the new mode ignores, so the row stores what applies. */
function modePatch(mode: string): Partial<NetworkProfileWeight> {
  switch (mode) {
    case 'preset':
      return { mode, bandwidth_kbps: undefined, download_kbps: undefined, upload_kbps: undefined, latency_ms: undefined }
    case 'custom':
      return { mode, preset: undefined }
    case 'max':
      return { mode, preset: undefined, bandwidth_kbps: undefined, download_kbps: undefined, upload_kbps: undefined, latency_ms: undefined }
    default:
      // Inherit: values that imply a mode would keep shaping on their own.
      return { mode: undefined, preset: undefined, bandwidth_kbps: undefined, download_kbps: undefined, upload_kbps: undefined, latency_ms: undefined }
  }
}

export interface NetworkProfileRowsProps {
  profiles: NetworkProfileWeight[]
  /** Hand back the whole profile list (an empty list when the last row is removed). */
  onChange: (next: NetworkProfileWeight[]) => void
  /** The list Add appends to (default: profiles), e.g. the inherited mix a first edit starts from. */
  addFrom?: NetworkProfileWeight[]
  rowClassName?: string
  addButtonClassName?: string
  removeButtonClassName?: string
  /** The single network simulation a mode-less row inherits and layers onto, named in its Inherit options. */
  inherited?: NetworkSimulationConfig
  /** Whether the edited layer states the network-simulation leaf at `path`, so `inherited` names its known value there. */
  statedByThisLayer?: (path: string) => boolean
}

/** The readable hint beside a millisecond field, e.g. "300 ms (0.3 s)". */
function millisecondsHint(valueMs?: number) {
  if (valueMs === undefined || !Number.isFinite(valueMs)) return null
  return <small className="form-hint">{`${valueMs} ms (${formatMillisecondsAsSecondsValue(valueMs)} s)`}</small>
}

/**
 * NetworkProfileRows is the one network-profile mix editor, shared by the
 * script editor and the scenario Web/HTTP tab. Each row carries its own mode
 * so it shapes its VUsers as entered: the preset select shows for preset mode,
 * bandwidth and latency for custom mode, and jitter and packet loss always
 * (they apply in every mode). A row with no mode inherits the script-level
 * network simulation and shows every value it may layer onto it.
 */
export default function NetworkProfileRows({
  profiles,
  onChange,
  addFrom,
  rowClassName = 'scenario-browser-grid',
  addButtonClassName = 'btn btn-sm btn-secondary',
  removeButtonClassName = 'link-button',
  inherited,
  statedByThisLayer,
}: NetworkProfileRowsProps) {
  // A mode-less row inherits the network simulation: on a mount with no single
  // script, each field resolves to each script's value unless this layer or the
  // row below states that field's leaf.
  const unknownAt = useInheritedScriptValueAt()
  const simulationUnknownAt = (paths: readonly string[]) => !paths.every(path => statedByThisLayer?.(path) ?? false) && unknownAt(paths)
  const scriptValueUnknown = simulationUnknownAt(['web_runtime.network_simulation'])
  const patchProfile = (index: number, next: Partial<NetworkProfileWeight>) => {
    onChange(profiles.map((profile, i) => {
      if (i !== index) return profile
      const merged = { ...profile, ...next }
      // A value typed into a mode-less row writes the mode it implies, so the
      // stored row says how it shapes.
      const implied = merged.mode ? '' : effectiveNetworkProfileMode(merged)
      return implied ? { ...merged, mode: implied } : merged
    }))
  }

  return (
    <ScriptValueInheritText unknown={scriptValueUnknown} unknownAt={simulationUnknownAt}>
      {profiles.map((profile, index) => {
        const mode = effectiveNetworkProfileMode(profile)
        return (
          <div className={rowClassName} key={`profile-${index}`} data-testid="network-profile-row">
            <label><span>Name</span><input aria-label="Profile name" className="settings-input" type="text" value={profile.name || ''} onChange={event => patchProfile(index, { name: event.target.value })} placeholder="profile name" /></label>
            <label><span>Weight</span><input aria-label="Profile weight" className="settings-input" type="number" min={0} value={profile.weight ?? ''} onChange={event => patchProfile(index, { weight: event.target.value === '' ? 0 : Number(event.target.value) })} placeholder="0" /></label>
            <label data-inherit-path="web_runtime.network_simulation.mode">
              <span>Mode</span>
              <select aria-label="Profile mode" className="settings-input" value={mode} onChange={event => patchProfile(index, modePatch(event.target.value))}>
                <option value="">{inheritLabel(inherited?.mode, MODE_OPTIONS)}</option>
                {MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select>
            </label>
            {(mode === '' || mode === 'preset') && (
              <label data-inherit-path="web_runtime.network_simulation.preset">
                <span>Preset</span>
                <select
                  aria-label="Profile preset"
                  className="settings-input"
                  value={profile.preset || ''}
                  onChange={event => {
                    const preset = event.target.value || undefined
                    patchProfile(index, preset ? { mode: 'preset', preset, bandwidth_kbps: undefined, download_kbps: undefined, upload_kbps: undefined, latency_ms: undefined } : { preset })
                  }}
                >
                  <option value="">{mode === 'preset' ? 'Choose a preset' : inheritLabel(inherited?.preset, NETWORK_PRESET_OPTIONS)}</option>
                  {NETWORK_PRESET_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                </select>
              </label>
            )}
            {(mode === '' || mode === 'custom') && (
              <>
                <label data-inherit-path="web_runtime.network_simulation.bandwidth_kbps"><span>Bandwidth (kbps)</span><input aria-label="Profile bandwidth" className="settings-input" type="number" min={0} value={profile.bandwidth_kbps ?? ''} onChange={event => patchProfile(index, { bandwidth_kbps: optionalNumber(event.target.value) })} placeholder={inheritLabel(inherited?.bandwidth_kbps)} /></label>
                <label data-inherit-path="web_runtime.network_simulation.download_kbps"><span>Download (kbps)</span><input aria-label="Profile download" className="settings-input" type="number" min={0} value={profile.download_kbps ?? ''} onChange={event => patchProfile(index, { download_kbps: optionalNumber(event.target.value) })} placeholder={inheritLabel(inherited?.download_kbps)} /></label>
                <label data-inherit-path="web_runtime.network_simulation.upload_kbps"><span>Upload (kbps)</span><input aria-label="Profile upload" className="settings-input" type="number" min={0} value={profile.upload_kbps ?? ''} onChange={event => patchProfile(index, { upload_kbps: optionalNumber(event.target.value) })} placeholder={inheritLabel(inherited?.upload_kbps)} /></label>
                <label data-inherit-path="web_runtime.network_simulation.latency_ms"><span>Latency (ms)</span><input aria-label="Profile latency" className="settings-input" type="number" min={0} value={profile.latency_ms ?? ''} onChange={event => patchProfile(index, { latency_ms: optionalNumber(event.target.value) })} placeholder={inheritLabel(inherited?.latency_ms)} />{millisecondsHint(profile.latency_ms)}</label>
              </>
            )}
            <label data-inherit-path="web_runtime.network_simulation.jitter_ms"><span>Jitter (ms)</span><input aria-label="Profile jitter" className="settings-input" type="number" min={0} value={profile.jitter_ms ?? ''} onChange={event => patchProfile(index, { jitter_ms: optionalNumber(event.target.value) })} placeholder={inheritLabel(inherited?.jitter_ms)} />{millisecondsHint(profile.jitter_ms)}</label>
            <label data-inherit-path="web_runtime.network_simulation.packet_loss_pct"><span>Packet loss (%)</span><input aria-label="Profile packet loss" className="settings-input" type="number" min={0} max={100} step={0.1} value={profile.packet_loss_pct ?? ''} onChange={event => patchProfile(index, { packet_loss_pct: optionalNumber(event.target.value) })} placeholder={inheritLabel(inherited?.packet_loss_pct)} /></label>
            {mode === 'preset' && !profile.preset && <small className="settings-field-error" role="alert">Choose a preset, or this profile applies no shaping.</small>}
            <button type="button" className={removeButtonClassName} aria-label={`Remove network profile ${index + 1}`} onClick={() => onChange(profiles.filter((_, i) => i !== index))}>Remove</button>
          </div>
        )
      })}
      <button type="button" className={addButtonClassName} onClick={() => onChange([...structuredClone(addFrom ?? profiles), { ...NEW_NETWORK_PROFILE }])}>Add network profile</button>
    </ScriptValueInheritText>
  )
}
