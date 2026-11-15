import type { ReactNode } from 'react'
import type { ScriptDefinition } from '../types/scripts'
import { formatScriptHTTPVersion } from './httpVersionModel'
import { isHTTPFamilyProtocol, runtimeProtocolFamily } from './runtimeSettingsModel'
import { buildScriptRuntimeSummary, formatRuntimeSettingStatusLabel } from './scriptEditorRuntimeSettingsModel'

interface RuntimeParityEntry {
  area: string
  id: string
  status: string
}

interface ScriptRuntimeSettingsSidebarProps {
  parityEntries: RuntimeParityEntry[]
  paritySummary?: string
  readiness: ReactNode
  script: Pick<ScriptDefinition, 'config'> & Partial<Pick<ScriptDefinition, 'protocol'>>
  /** Opens the Imported Source Runtime Settings section for the full per-key list. */
  onOpenImportedSource?: () => void
}

export function ScriptRuntimeSettingsSidebar({
  parityEntries,
  paritySummary,
  readiness,
  script,
  onOpenImportedSource,
}: ScriptRuntimeSettingsSidebarProps) {
  const { httpProxySummary, logLevelLabel, runLogicLabel, thinkTimeLabel } = buildScriptRuntimeSummary(script)
  const httpVersionSummary = formatScriptHTTPVersion(script.protocol, script.config.http?.version)
  // HTTP version and the HTTP proxy are HTTP replay settings (an unset protocol
  // is HTTP). A browser script takes its proxy from its browser settings;
  // other protocols read neither.
  const httpLike = isHTTPFamilyProtocol(script.protocol?.trim() || 'http')
  const isBrowser = runtimeProtocolFamily(script.protocol) === 'browser'
  const browserProxySummary = script.config.browser?.proxy?.server?.trim() ? 'Browser proxy configured' : 'Default'
  return (
    <>
      <div className="utility-card">
        <div className="utility-card-header">
          <strong>Runtime summary</strong>
          <span>{runLogicLabel}</span>
        </div>
        <ul className="utility-list">
          <li className="utility-list-item">Think time: {thinkTimeLabel}</li>
          <li className="utility-list-item">Log level: {logLevelLabel}</li>
          {httpLike && <li className="utility-list-item">HTTP version: {httpVersionSummary}</li>}
          {httpLike && <li className="utility-list-item">Proxy: {httpProxySummary}</li>}
          {isBrowser && <li className="utility-list-item">Proxy: {browserProxySummary}</li>}
        </ul>
      </div>
      {readiness}
      {parityEntries.length > 0 && (
        <div className="utility-card">
          <div className="utility-card-header">
            <strong>Runtime parity</strong>
            <span>{paritySummary || 'No parity issues'}</span>
          </div>
          <ul className="utility-list">
            {parityEntries.slice(0, 6).map(entry => (
              <li key={`${entry.id}:runtime-sidebar`} className="utility-list-item">
                {formatRuntimeSettingStatusLabel(entry.status)}: {entry.area}
              </li>
            ))}
          </ul>
          {onOpenImportedSource && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={onOpenImportedSource}>
              {parityEntries.length > 6 ? `View all ${parityEntries.length} in imported source settings` : 'View imported source settings'}
            </button>
          )}
        </div>
      )}
    </>
  )
}
