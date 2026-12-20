import { useEffect, useRef, useState } from 'react'

import type { AppiumConfig } from '../types/scripts'
import MillisecondsInput from './MillisecondsInput'
import { CanonicalSubGroup } from './runtime-settings/CanonicalSubGroup'
import { secretReferenceNames } from './protocolRuntimeOptions'
import { appiumProviderFor } from './appiumRuntimeModel'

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
        </div>
      </CanonicalSubGroup>
    </>
  )
}
