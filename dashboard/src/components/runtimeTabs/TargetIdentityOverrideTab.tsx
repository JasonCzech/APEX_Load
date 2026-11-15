import type { ReactNode } from 'react'

import type { ProtocolOverrideFieldSpec } from '../runtime-settings/protocolOverrideFieldSpecs'
import { inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { setOverrideField } from '../runtimeSettingsModel'
import MapOverrideEditor from './MapOverrideEditor'
import type { RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

/** Environment variables are a string map edited key by key; credential-named keys are typed hidden. */
const ENV_MAP_SPEC: ProtocolOverrideFieldSpec = { path: 'env', label: 'Environment variables', kind: 'map', credentialKeys: 'setting' }

export interface TargetIdentityOverrideTabProps {
  ctx: RuntimeOverrideTabContext
  /** Whether a member protocol targets config.base_url. */
  baseURLApplicable: boolean
  /** config.base_url in the protocol's words (WebSocket URL, gRPC target). */
  baseUrlLabel: string
  inheritedBaseURL: string
  browserEmulationApplicable: boolean
  /** Whether the HTTP transport panels show (an HTTP-family group is in scope). */
  httpTransportApplicable?: boolean
  /**
   * The environment variables this layer runs with and the ones the layers
   * below supply; unset hides the editor (a host that cannot save them).
   */
  env?: { effective: Record<string, unknown>; inherited: Record<string, unknown> }
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/** The scenario editor's Target & identity tab: the base URL and environment variable overrides. */
export default function TargetIdentityOverrideTab({ ctx, baseURLApplicable, baseUrlLabel, inheritedBaseURL, browserEmulationApplicable, httpTransportApplicable = true, env, children }: TargetIdentityOverrideTabProps) {
  const { row, commit, resetPaths, overridden, overrideValue, field } = ctx
  const baseURLOverridden = overridden('base_url')
  return (
    <>
      {!baseURLApplicable && (
        <p className="form-hint">{baseURLOverridden
          ? 'This protocol has no base URL, so the run ignores this override. Reset it to clear it.'
          : 'This protocol has no base URL: its scripts address their own brokers, databases or hosts.'}</p>
      )}
      {(baseURLApplicable || baseURLOverridden) && <div className="scenario-browser-grid">
        {field('base_url', baseUrlLabel, (
          <label className="scenario-browser-grid-wide">
            <span>{baseUrlLabel}</span>
            <input
              className="settings-input"
              type="url"
              value={String(overrideValue('base_url') ?? '')}
              placeholder={inh(inheritedBaseURL)}
              onChange={event => {
                const value = event.target.value.trim()
                if (value) commit(setOverrideField(row, 'base_url', value))
                else resetPaths('base_url')
              }}
            />
          </label>
        ), true)}
      </div>}
      {baseURLApplicable && <p className="form-hint">{httpTransportApplicable
        ? `Requests with relative URLs resolve against this base URL. User agent and language are under HTTP Transport → Request Defaults${browserEmulationApplicable ? '; the emulated browser identity is under Browser Emulation' : ''}.`
        : 'Relative URLs resolve against this base URL.'}</p>}
      {env && (
        <div className="scenario-browser-grid" data-testid="scenario-env-overrides">
          <div className="scenario-browser-grid-wide">
            <MapOverrideEditor
              spec={ENV_MAP_SPEC}
              effective={env.effective}
              inherited={env.inherited}
              overridden={overridden}
              setPath={(path, value) => commit(setOverrideField(row, path, value))}
              resetPath={path => resetPaths(path)}
            />
            <p className="form-hint">Scripts read these as {'{{env.NAME}}'}. Names are case-sensitive. An execution plan accepts a credential value only as a {'{{secret.NAME}}'} reference.</p>
          </div>
        </div>
      )}
      {children}
    </>
  )
}
