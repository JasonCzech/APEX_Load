import { useEffect, useRef, useState } from 'react'

import type { AppiumConfig } from '../types/scripts'
import MillisecondsInput from './MillisecondsInput'
import { CanonicalSubGroup } from './runtime-settings/CanonicalSubGroup'
import { secretReferenceNames } from './protocolRuntimeOptions'
import {
  APPIUM_DEFAULT_METRICS_INTERVAL_MS, APPIUM_DEFAULT_STABLE_MS, APPIUM_MAX_METRICS_INTERVAL_MS, APPIUM_MAX_STABLE_MS, APPIUM_MIN_METRICS_INTERVAL_MS,
  APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS, APPIUM_MAX_VIDEO_SEGMENT_SECONDS, APPIUM_MIN_VIDEO_SEGMENT_SECONDS,
  appiumEvidenceWith, appiumMetricsOn, appiumMetricsWith, appiumProviderFor, appiumTimingWith,
} from './appiumRuntimeModel'
import type { AppiumEvidenceConfig, AppiumMetricsConfig, AppiumTimingConfig } from '../types/scripts'

function formatCapabilities(capabilities?: Record<string, unknown>): string {
  return JSON.stringify(capabilities || {}, null, 2)
}

/**
 * The connection of a device observer script: the Appium server (a device
 * cloud's hub, with its credentials as {{secret.NAME}} references, or Appium
 * on a Mac driving a simulator) and the capabilities naming the device and app.
 */
export default function AppiumRuntimeFields({
  config,
  onChange,
}: {
  config?: AppiumConfig
  onChange: (config: AppiumConfig) => void
}) {
  const current = config || {}
  // The capabilities are edited as JSON; a draft that does not parse stays
  // here, with the reason, until it does.
  const [draft, setDraft] = useState(() => formatCapabilities(current.capabilities))
  const [draftError, setDraftError] = useState('')
  const draftRef = useRef(draft)
  const committed = formatCapabilities(current.capabilities)
  // Capabilities changed elsewhere (a reset, a protocol switch) replace a
  // draft that does not already say the same.
  useEffect(() => {
    let same = false
    try {
      same = formatCapabilities(JSON.parse(draftRef.current)) === committed
    } catch {
      // A draft that does not parse yet is replaced by the saved value.
    }
    if (!same) {
      draftRef.current = committed
      setDraft(committed)
      setDraftError('')
    }
  }, [committed])

  const editCapabilities = (text: string) => {
    draftRef.current = text
    setDraft(text)
    try {
      const parsed = JSON.parse(text)
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setDraftError('Capabilities must be a JSON object.')
        return
      }
      setDraftError('')
      onChange({ ...current, capabilities: parsed as Record<string, unknown> })
    } catch {
      setDraftError('Capabilities must be valid JSON.')
    }
  }

  // Secret references stay references: the URL and capabilities show
  // {{secret.NAME}} as written and name the project secrets they resolve.
  const serverReferences = secretReferenceNames(current.server_url)
  const capabilityReferences = [...new Set(secretReferenceNames(committed))]
  // The server takes the name in any case and spacing.
  const providerName = (current.provider?.name || '').trim().toLowerCase()
  const timing = current.timing || {}
  const settle = (timing.settle || '').trim().toLowerCase()
  const probe = (timing.probe || '').trim().toLowerCase()
  const setTiming = (change: Partial<AppiumTimingConfig>) => onChange({ ...current, timing: appiumTimingWith(current.timing, change) })
  const metrics = current.metrics || {}
  const metricsChoice = typeof metrics.enabled === 'boolean' ? (metrics.enabled ? 'on' : 'off') : ''
  const setMetrics = (change: Partial<AppiumMetricsConfig>) => onChange({ ...current, metrics: appiumMetricsWith(current.metrics, change) })
  const evidence = current.evidence || {}
  const setEvidence = (change: Partial<AppiumEvidenceConfig>) => onChange({ ...current, evidence: appiumEvidenceWith(current.evidence, change) })

  // Laid out in the canonical groups the catalog assigns each field.
  return (
    <>
      <CanonicalSubGroup group="target_identity" heading="Target & identity">
        <div className="form-grid">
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
              onChange={e => onChange({ ...current, provider: appiumProviderFor(e.target.value) })}
            >
              <option value="">Generic: the session as written (default)</option>
              {providerName === 'generic' && <option value="generic">Generic</option>}
              <option value="local">Local lab device or emulator</option>
              {providerName && !['generic', 'local'].includes(providerName) && (
                <option value={providerName}>{providerName} (not supported)</option>
              )}
            </select>
            <span className="field-hint">
              Local is a device or emulator the lab runs next to the generator; APEX does not start Appium or the emulator.
            </span>
          </label>
        </div>
      </CanonicalSubGroup>
      <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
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
      </CanonicalSubGroup>
      <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
        <div className="form-grid">
          <label className="full-width" data-catalog-path="config.appium.capabilities">
            <span>Capabilities (JSON)</span>
            <textarea
              rows={7}
              value={draft}
              onChange={e => editCapabilities(e.target.value)}
              aria-invalid={!!draftError}
              spellCheck={false}
            />
            {draftError
              ? <span className="field-error" role="alert">{draftError}</span>
              : <span className="field-hint">platformName, appium:automationName, appium:deviceName or appium:udid, and appium:app or appium:bundleId.</span>}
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
              <option value="">{`Provider default (${appiumMetricsOn({ ...current, metrics: undefined }) ? 'on' : 'off'}: on for local, off for generic)`}</option>
              <option value="on">On</option>
              <option value="off">Off</option>
            </select>
            <span className="field-hint">
              CPU, memory, battery, network and frames, sampled only between steps. CPU, frames and battery temperature need the local provider and Appium started with --allow-insecure=uiautomator2:adb_shell.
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
          <label className="checkbox-label" data-catalog-path="config.appium.evidence.video">
            <input
              type="checkbox"
              checked={evidence.video === true}
              onChange={e => setEvidence({ video: e.target.checked || undefined })}
            />
            <span>Record the device screen</span>
          </label>
          <label data-catalog-path="config.appium.evidence.video_segment_seconds">
            <span>Video segment length (s)</span>
            <input
              type="number"
              min={APPIUM_MIN_VIDEO_SEGMENT_SECONDS}
              max={APPIUM_MAX_VIDEO_SEGMENT_SECONDS}
              step={1}
              placeholder={String(APPIUM_DEFAULT_VIDEO_SEGMENT_SECONDS)}
              disabled={evidence.video !== true}
              value={evidence.video_segment_seconds ?? ''}
              onChange={e => {
                const seconds = Number.parseInt(e.target.value, 10)
                setEvidence({ video_segment_seconds: Number.isFinite(seconds) && seconds > 0 ? seconds : undefined })
              }}
            />
            <span className="field-hint">
              Segments are cut between steps, from {APPIUM_MIN_VIDEO_SEGMENT_SECONDS} to {APPIUM_MAX_VIDEO_SEGMENT_SECONDS} seconds: Android stops a recording by itself at 180.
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
              onChange={e => setEvidence({ device_log: e.target.checked || undefined })}
            />
            <span>Keep the device log</span>
          </label>
        </div>
      </CanonicalSubGroup>
    </>
  )
}
