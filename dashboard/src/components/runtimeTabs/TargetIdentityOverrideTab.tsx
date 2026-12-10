import type { ReactNode } from 'react'

import { inheritedPlaceholder as inh } from '../runtimeFieldParsers'
import { setOverrideField } from '../runtimeSettingsModel'
import { useRuntimeCompanionRail } from '../runtime-settings/RuntimeCompanionRailContext'
import type { RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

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
  /** The panel list of this tab's other overrides. */
  children?: ReactNode
}

/** The scenario editor's Target & identity tab: the base URL override (environment variables are their own panel). */
export default function TargetIdentityOverrideTab({ ctx, baseURLApplicable, baseUrlLabel, inheritedBaseURL, browserEmulationApplicable, httpTransportApplicable = true, children }: TargetIdentityOverrideTabProps) {
  const companionRail = useRuntimeCompanionRail()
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
      {!companionRail && baseURLApplicable && <p className="form-hint">{httpTransportApplicable
        ? `Requests with relative URLs resolve against this base URL. User agent and language are under HTTP transport → Request defaults${browserEmulationApplicable ? '; the emulated browser identity is under Browser emulation' : ''}.`
        : 'Relative URLs resolve against this base URL.'}</p>}
      {children}
    </>
  )
}
