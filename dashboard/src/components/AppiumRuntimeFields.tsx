import './AppiumRuntimeFields.css'
import { useEffect, useId, useRef, useState } from 'react'

import type { AppiumConfig } from '../types/scripts'
import AppiumAdvanced from './AppiumAdvanced'
import AppiumAppFields from './AppiumAppFields'
import { appiumTargetsIOS, ipadFreezeCheck, withIPadFreezeCheck } from './appiumIPadModel'
import AppiumIPadSetup, { AppiumVideoNote } from './AppiumIPadSetup'
import type { AppiumAppUpload } from './useAppiumAppUpload'
import { MAX_GROUP_DEVICES } from './deviceListModel'
import DeviceListEditor from './DeviceListEditor'
import MillisecondsInput from './MillisecondsInput'
import { useCanonicalGroupFilter } from './runtime-settings/canonicalGroupFilter'
import { CanonicalSubGroup } from './runtime-settings/CanonicalSubGroup'
import { secretReferenceNames } from './protocolRuntimeOptions'
import {
  APPIUM_DEFAULT_METRICS_INTERVAL_MS, APPIUM_DEFAULT_STABLE_MS, APPIUM_MAX_METRICS_INTERVAL_MS, APPIUM_MAX_STABLE_MS, APPIUM_MIN_METRICS_INTERVAL_MS,
  APPIUM_DEFAULT_IOS_VIDEO_SEGMENT_SECONDS, APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS, APPIUM_MAX_VIDEO_SEGMENT_SECONDS, APPIUM_MIN_VIDEO_SEGMENT_SECONDS,
  APPIUM_DEVICE_CLOUDS, appiumDefaultVideoSegmentSeconds, appiumDeviceCloud, appiumEvidenceWith, appiumMetricsOn, appiumMetricsWith, appiumOptionsForCloud, appiumProviderFor, appiumProviderWithOptions, appiumTimingWith,
} from './appiumRuntimeModel'
import type { AppiumEvidenceConfig, AppiumMetricsConfig, AppiumTimingConfig } from '../types/scripts'

function formatObject(value?: Record<string, unknown>): string {
  return JSON.stringify(value || {}, null, 2)
}

/**
 * A JSON object edited as text: a draft that does not parse stays here, with
 * the reason, until it does.
 */
function JSONObjectField({ id, name, rows, value, hint, onChange }: {
  /** Ties the field to a label that names it with htmlFor. */
  id?: string
  name: string
  rows: number
  value?: Record<string, unknown>
  hint: string
  onChange: (value: Record<string, unknown>) => void
}) {
  const committed = formatObject(value)
  const [draft, setDraft] = useState(committed)
  const [draftError, setDraftError] = useState('')
  const draftRef = useRef(draft)
  // A value changed elsewhere (a reset, a protocol switch) replaces a draft
  // that does not already say the same.
  useEffect(() => {
    let same = false
    try {
      same = formatObject(JSON.parse(draftRef.current)) === committed
    } catch {
      // A draft that does not parse yet is replaced by the saved value.
    }
    if (!same) {
      draftRef.current = committed
      setDraft(committed)
      setDraftError('')
    }
  }, [committed])

  const edit = (text: string) => {
    draftRef.current = text
    setDraft(text)
    try {
      const parsed = JSON.parse(text)
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setDraftError(`${name} must be a JSON object.`)
        return
      }
      setDraftError('')
      onChange(parsed as Record<string, unknown>)
    } catch {
      setDraftError(`${name} must be valid JSON.`)
    }
  }

  return (
    <>
      <textarea id={id} rows={rows} value={draft} onChange={e => edit(e.target.value)} aria-invalid={!!draftError} spellCheck={false} />
      {draftError
        ? <span className="field-error" role="alert">{draftError}</span>
        : <span className="field-hint">{hint}</span>}
    </>
  )
}

/**
 * The connection of a device observer script: the Appium server (a device
 * cloud's hub, with its credentials as {{secret.NAME}} references, or Appium
 * on a Mac driving a simulator) and the capabilities naming the device and app.
 */
export default function AppiumRuntimeFields({
  config,
  appUpload,
  onChange,
}: {
  config?: AppiumConfig
  appUpload?: AppiumAppUpload
  onChange: (config: AppiumConfig) => void
}) {
  const current = config || {}
  // Secret references stay references: the URL and capabilities show
  // {{secret.NAME}} as written and name the project secrets they resolve.
  const serverReferences = secretReferenceNames(current.server_url)
  const capabilityReferences = [...new Set(secretReferenceNames(formatObject(current.capabilities)))]
  // The server takes the name in any case and spacing.
  const providerName = (current.provider?.name || '').trim().toLowerCase()
  const cloud = appiumDeviceCloud(providerName)
  const providerOptions = current.provider?.options
  const providerOptionsId = useId()
  // Options by cloud, so a change of provider and back loses nothing.
  const optionsByCloud = useRef<Record<string, Record<string, unknown>>>({})
  const lastCloud = useRef('')
  const [localChosen, setLocalChosen] = useState(false)
  // A provider the author picks here, Generic included, is not replaced by Local.
  const providerPicked = useRef(false)
  const chooseProvider = (name: string) => {
    providerPicked.current = true
    setLocalChosen(false)
    if (cloud) optionsByCloud.current[providerName] = providerOptions || {}
    if (cloud) lastCloud.current = providerName
    const options = appiumOptionsForCloud(name, optionsByCloud.current[name], optionsByCloud.current[lastCloud.current])
    onChange({ ...current, provider: appiumProviderWithOptions(appiumProviderFor(name), options) })
  }
  const timing = current.timing || {}
  const settle = (timing.settle || '').trim().toLowerCase()
  const probe = (timing.probe || '').trim().toLowerCase()
  const setTiming = (change: Partial<AppiumTimingConfig>) => onChange({ ...current, timing: appiumTimingWith(current.timing, change) })
  const metrics = current.metrics || {}
  const metricsChoice = typeof metrics.enabled === 'boolean' ? (metrics.enabled ? 'on' : 'off') : ''
  const setMetrics = (change: Partial<AppiumMetricsConfig>) => onChange({ ...current, metrics: appiumMetricsWith(current.metrics, change) })
  const evidence = current.evidence || {}
  const setEvidence = (change: Partial<AppiumEvidenceConfig>) => onChange({ ...current, evidence: appiumEvidenceWith(current.evidence, change) })
  // An iPad or iPhone script leads with its setup and keeps the rest under Advanced.
  const ios = appiumTargetsIOS(current)
  const shownGroup = useCanonicalGroupFilter()
  const deviceLogHintId = useId()
  const videoHintId = useId()
  const freezeHintId = useId()
  // The check is APEX's own on an iPad's Appium server; a device cloud has none.
  const freeze = ipadFreezeCheck(current)
  const changeSetup = (change: AppiumConfig) => {
    const next = providerPicked.current && change.provider?.name !== current.provider?.name ? { ...change, provider: current.provider } : change
    if (!current.provider?.name && next.provider?.name === 'local') setLocalChosen(true)
    onChange(next)
  }

  const connection = (
    <>
      <label className="full-width" data-catalog-path="config.appium.server_url">
        <span>Appium server URL</span>
        <input
          autoComplete="off"
          spellCheck={false}
          value={current.server_url || ''}
          onChange={e => onChange({ ...current, server_url: e.target.value })}
          placeholder="http://127.0.0.1:4723 or https://{{secret.CLOUD_USER}}:{{secret.CLOUD_KEY}}@hub.example.com/wd/hub"
        />
        {serverReferences.length > 0 && (
          <span className="field-hint" data-secret-reference-note>
            References project secret {serverReferences.join(', ')}, resolved at run time and never shown here.
          </span>
        )}
      </label>
      <label data-catalog-path="config.appium.provider.name">
        <span>Device provider</span>
        <select
          value={providerName}
          onChange={e => chooseProvider(e.target.value)}
        >
          <option value="">Generic: the session as written (default)</option>
          {providerName === 'generic' && <option value="generic">Generic</option>}
          <option value="local">Local lab device, emulator or simulator</option>
          {Object.entries(APPIUM_DEVICE_CLOUDS).map(([name, { label }]) => (
            <option key={name} value={name}>{label} (not yet verified live)</option>
          ))}
          {providerName && !cloud && !['generic', 'local'].includes(providerName) && (
            <option value={providerName}>{providerName} (not supported)</option>
          )}
        </select>
        <span className="field-hint">
          {cloud
            ? `Opens the session on ${cloud.label}. The server URL must be https://{{secret.USER}}:{{secret.KEY}}@${cloud.hub}/wd/hub. Built from ${cloud.label}'s public documentation; not yet run against a live account.`
            : ios
            ? `${providerName === 'local' ? 'Local is an iPad or simulator next to the generator, named by its UDID; APEX does not start Appium.' : providerName ? 'For an iPad next to the generator choose Local.' : 'APEX sets Local when you enter the UDID here, unless you picked a provider.'} iOS is checked on a simulated iPad only, never on a real one.`
            : 'Local is a phone, iPad, emulator or simulator the lab runs next to the generator; APEX does not start Appium or the emulator. For an iPad, write its udid: iOS is checked on a simulated iPad only, never on a real one.'}
        </span>
      </label>
    </>
  )

  // Laid out in the canonical groups the catalog assigns each field.
  return (
    <>
      <CanonicalSubGroup group="target_identity" heading="Target & identity">
        {ios && <AppiumIPadSetup config={current} connection={connection} localChosen={localChosen} onChange={changeSetup} />}
        <AppiumAdvanced
          collapsible={ios}
          title="devices and app"
          set={[
            providerOptions && 'Device cloud options', !!current.devices?.length && 'Devices', current.app?.ref && 'App reference',
            current.app?.file && 'App file', current.app?.id && 'App ID', current.app?.version && 'App version', current.app?.build && 'App build',
          ]}
        >
        <div className="form-grid">
          {!ios && connection}
          {(cloud || providerOptions) && (
            <label className="full-width" htmlFor={providerOptionsId} data-catalog-path="config.appium.provider.options">
              <span>Device cloud options (JSON)</span>
              <JSONObjectField
                key={providerName}
                id={providerOptionsId}
                name="Device cloud options"
                rows={4}
                value={providerOptions}
                hint={cloud ? `Any of ${cloud.options.join(', ')}. Capabilities win over them.` : 'This provider takes no options.'}
                onChange={options => onChange({ ...current, provider: appiumProviderWithOptions(current.provider, options) })}
              />
            </label>
          )}
          <div className="device-list-field" role="group" aria-label="Devices" data-catalog-path="config.appium.devices">
            <span className="device-list-heading">Devices</span>
            <span className="field-hint">
              Each listed device gets its own VUser, in this order, so the list sets a group&apos;s VUsers (at most {MAX_GROUP_DEVICES}). With no list, every VUser opens the device the capabilities name.
            </span>
            <DeviceListEditor
              devices={current.devices || []}
              provider={providerName}
              capabilities={current.capabilities}
              options={providerOptions}
              rowClassName="form-grid"
              onChange={devices => {
                const next: AppiumConfig = { ...current, devices }
                if (devices.length === 0) delete next.devices
                onChange(next)
              }}
            />
          </div>
          <AppiumAppFields config={current} cloudLabel={cloud?.label} appUpload={appUpload} onChange={onChange} />
        </div>
        </AppiumAdvanced>
      </CanonicalSubGroup>
      <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
        <AppiumAdvanced
          collapsible={ios}
          title="timeouts"
          set={[current.session_timeout_ms !== undefined && 'Session start timeout', current.element_timeout_ms !== undefined && 'Element wait']}
        >
        <div className="form-grid">
          <label data-catalog-path="config.appium.session_timeout_ms">
            <span>Session start timeout (ms)</span>
            <MillisecondsInput
              valueMs={current.session_timeout_ms}
              fallbackMs={180000}
              onChangeMs={value => onChange({ ...current, session_timeout_ms: value || undefined })}
            />
          </label>
          <label data-catalog-path="config.appium.element_timeout_ms">
            <span>Element wait (ms)</span>
            <MillisecondsInput
              valueMs={current.element_timeout_ms}
              fallbackMs={15000}
              onChangeMs={value => onChange({ ...current, element_timeout_ms: value || undefined })}
            />
          </label>
        </div>
        </AppiumAdvanced>
      </CanonicalSubGroup>
      <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
        <AppiumAdvanced
          collapsible={ios}
          title="capabilities, timing, metrics and evidence"
          set={[
            current.timing && 'Step timing', current.metrics && 'Device metrics', evidence.relaunch_after_crash === false && 'Relaunch off',
            ios && freeze.on && 'Frozen app check',
            !!evidence.video_segment_seconds && 'Video segment length', evidence.keep_pixels_after_sensitive_input && 'Keep pixels', evidence.device_log && 'Device log',
          ]}
        >
        <div className="form-grid">
          <label className="full-width" data-catalog-path="config.appium.capabilities">
            <span>Capabilities (JSON)</span>
            <JSONObjectField
              name="Capabilities"
              rows={7}
              value={current.capabilities}
              hint="platformName, appium:automationName, appium:deviceName or appium:udid, and appium:app or appium:bundleId. For an iPad: iOS, XCUITest, its appium:udid, the installed app's appium:bundleId and appium:noReset true. An app launch step on iOS needs appium:bundleId or the App ID above: appium:app alone does not name the app."
              onChange={capabilities => onChange({ ...current, capabilities })}
            />
            {capabilityReferences.length > 0 && (
              <span className="field-hint" data-secret-reference-note>
                Capabilities reference project secret {capabilityReferences.join(', ')}, resolved at run time.
              </span>
            )}
          </label>
          <label data-catalog-path="config.appium.timing.settle">
            <span>Step timing</span>
            <select value={settle === 'auto' ? '' : settle} onChange={e => setTiming({ settle: e.target.value })}>
              <option value="">Until the next screen is ready (default)</option>
              <option value="stable">Same as default (stable screen)</option>
              <option value="none">The whole step, as before</option>
              {settle && !['auto', 'stable', 'none'].includes(settle) && (
                <option value={settle}>{settle} (not supported)</option>
              )}
            </select>
            <span className="field-hint">
              Taps end when the step&apos;s ready element shows, or else when the screen has changed and holds; app launches only with a ready element. Finding the element and the server round trip are left out.
            </span>
          </label>
          <label data-catalog-path="config.appium.timing.stable_ms">
            <span>Stable screen window (ms)</span>
            <MillisecondsInput
              valueMs={timing.stable_ms}
              fallbackMs={APPIUM_DEFAULT_STABLE_MS}
              max={APPIUM_MAX_STABLE_MS}
              onChangeMs={value => setTiming({ stable_ms: value || undefined })}
            />
          </label>
          <label data-catalog-path="config.appium.timing.probe">
            <span>Stable screen probe</span>
            <select value={probe === 'source' ? '' : probe} onChange={e => setTiming({ probe: e.target.value })}>
              <option value="">Page source (default)</option>
              <option value="screenshot">Screenshots</option>
              {probe && !['source', 'screenshot'].includes(probe) && (
                <option value={probe}>{probe} (not supported)</option>
              )}
            </select>
          </label>
          <label className="checkbox-label" data-catalog-path="config.appium.timing.hub_correction">
            <input
              type="checkbox"
              checked={timing.hub_correction !== false}
              onChange={e => setTiming({ hub_correction: e.target.checked ? undefined : false })}
            />
            <span>Subtract the Appium server round trip</span>
          </label>
          <label data-catalog-path="config.appium.metrics.enabled">
            <span>Device metrics</span>
            <select
              value={metricsChoice}
              onChange={e => setMetrics({ enabled: e.target.value === '' ? undefined : e.target.value === 'on' })}
            >
              <option value="">{`Provider default (${appiumMetricsOn({ ...current, metrics: undefined }) ? 'on' : 'off'}: off only for generic)`}</option>
              <option value="on">On</option>
              <option value="off">Off</option>
            </select>
            <span className="field-hint">
              {ios
                ? 'On an iPad: battery level only, sampled between steps. CPU, memory, network and frames are not measured.'
                : 'CPU, memory, battery, network and frames, sampled only between steps. CPU, frames and battery temperature need adb shell: the local provider with Appium started with --allow-insecure=uiautomator2:adb_shell, or Kobiton.'}
            </span>
          </label>
          <label data-catalog-path="config.appium.metrics.interval_ms">
            <span>Device metrics interval (ms)</span>
            <MillisecondsInput
              valueMs={metrics.interval_ms}
              fallbackMs={APPIUM_DEFAULT_METRICS_INTERVAL_MS}
              min={APPIUM_MIN_METRICS_INTERVAL_MS}
              max={APPIUM_MAX_METRICS_INTERVAL_MS}
              disabled={!appiumMetricsOn(current)}
              onChangeMs={value => setMetrics({ interval_ms: value || undefined })}
            />
          </label>
          <label className="checkbox-label" data-catalog-path="config.appium.evidence.relaunch_after_crash">
            <input
              type="checkbox"
              checked={evidence.relaunch_after_crash !== false}
              onChange={e => setEvidence({ relaunch_after_crash: e.target.checked ? undefined : false })}
            />
            <span>Relaunch the app after a crash</span>
          </label>
          {ios && !cloud && (
            <div className="appium-wide" data-override-path="config.appium.capabilities">
              <label className="checkbox-label">
                <input
                  type="checkbox"
                  checked={freeze.on}
                  aria-describedby={freezeHintId}
                  onChange={e => onChange(withIPadFreezeCheck(current, e.target.checked))}
                />
                <span>Detect a frozen app</span>
              </label>
              <span id={freezeHintId}>
                {freeze.ignored && <span className="field-error">The accessibilityDeadline in Capabilities leaves the check off: it must be from 5 to 600 seconds.</span>}
                {freeze.on && freeze.seconds > 5 && <span className="field-hint">This script sets {freeze.seconds} seconds: a freeze is reported, but a count of 0 is not. Use 5 for that.</span>}
                {freeze.on && probe === 'screenshot' && <span className="field-hint">With the Screenshots probe, freezes are not measured.</span>}
                <span className="field-hint">
                  A step that finds the app frozen for about 5 seconds fails and has no time, so the times can look better while the app got worse: read the failed steps too, and compare only runs with the same setting. Needs XCUITest driver 12.22.4 or later. The check starts with the first tap or typing that is timed to its next screen. On a simulator, steps took about 15 to 25 ms longer. Writes appium:settings[accessibilityDeadline].
                </span>
              </span>
            </div>
          )}
          {/* The iPad setup has this switch; here it stands beside its segment length, unless both are on screen. */}
          {(!ios || shownGroup !== null) && (
            <div data-catalog-path="config.appium.evidence.video">
              <label className="checkbox-label">
                <input
                  type="checkbox"
                  checked={evidence.video === true}
                  aria-describedby={videoHintId}
                  onChange={e => setEvidence({ video: e.target.checked || undefined })}
                />
                <span>Record the device screen</span>
              </label>
              <AppiumVideoNote id={videoHintId} cloud={!!cloud} />
            </div>
          )}
          <label data-catalog-path="config.appium.evidence.video_segment_seconds">
            <span>Video segment length (s)</span>
            <input
              type="number"
              min={APPIUM_MIN_VIDEO_SEGMENT_SECONDS}
              max={APPIUM_MAX_VIDEO_SEGMENT_SECONDS}
              step={1}
              placeholder={String(appiumDefaultVideoSegmentSeconds(current))}
              disabled={evidence.video !== true}
              value={evidence.video_segment_seconds ?? ''}
              onChange={e => {
                const seconds = Number.parseInt(e.target.value, 10)
                setEvidence({ video_segment_seconds: Number.isFinite(seconds) && seconds > 0 ? seconds : undefined })
              }}
            />
            <span className="field-hint">
              Segments are cut between steps, from {APPIUM_MIN_VIDEO_SEGMENT_SECONDS} to {APPIUM_MAX_VIDEO_SEGMENT_SECONDS} seconds: Android stops a recording by itself at 180. Unset, it is {APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS} seconds, or {APPIUM_DEFAULT_IOS_VIDEO_SEGMENT_SECONDS} on an iPad of your own Appium server.
            </span>
          </label>
          <label className="checkbox-label" data-catalog-path="config.appium.evidence.keep_pixels_after_sensitive_input">
            <input
              type="checkbox"
              checked={evidence.keep_pixels_after_sensitive_input === true}
              onChange={e => setEvidence({ keep_pixels_after_sensitive_input: e.target.checked || undefined })}
            />
            <span>Keep screenshots and video after a secret is sent to the device</span>
          </label>
          <label className="checkbox-label" data-catalog-path="config.appium.evidence.device_log">
            <input
              type="checkbox"
              checked={evidence.device_log === true}
              // On iOS it keeps nothing; one that is on can still be turned off.
              disabled={ios && evidence.device_log !== true}
              aria-describedby={ios ? deviceLogHintId : undefined}
              onChange={e => setEvidence({ device_log: e.target.checked || undefined })}
            />
            <span>Keep the device log</span>
          </label>
          {ios && <span id={deviceLogHintId} className="field-hint appium-wide">Android only; on an iPad APEX reads the log only to say why the app stopped.</span>}
        </div>
        </AppiumAdvanced>
      </CanonicalSubGroup>
    </>
  )
}
