import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import NativeServicesEditor from './NativeServicesEditor'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import { ImportedScheduleMetadata } from './ImportedScheduleMetadata'
import { SelectField } from './RuntimeConfigFieldControls'
import { selectOptionsWithStored } from './protocolRuntimeOptions'
import { hasReadOnlyScheduleCompatibility } from './runtime-settings'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { requiresScriptBaseURL } from './scriptAuthoringAssist'
import {
  SCRIPT_PROTOCOL_OPTIONS,
  baseUrlFieldLabel,
  formatScriptProtocolLabel,
  getRuntimeProtocolCapabilities,
  isUnrunnableLegacyHTTPProtocol,
} from './scriptEditorRuntimeSettingsModel'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'

export interface ScriptConfigRuntimeSectionProps extends RuntimeSettingsSectionProps {
  /** Whether the protocol is a select (a new script) or read-only. */
  canEditProtocol: boolean
  onUpdateProtocol: (protocol: string) => void
  onOpenDataAlias?: (alias: string) => void
}

/**
 * The Author view's Target & identity section: protocol, version, base URL
 * (or the native target a protocol uses), native service bindings, and the
 * read-only schedule compatibility notice.
 */
export function ScriptConfigRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField, canEditProtocol, onUpdateProtocol, onOpenDataAlias }: ScriptConfigRuntimeSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const updateProtocol = onUpdateProtocol
  const readOnlyScheduleNotice = hasReadOnlyScheduleCompatibility(script.config)
  const capabilities = getRuntimeProtocolCapabilities(script.protocol, { webSocketSteps: scriptUsesWebSocketSteps(script) })
  const {
    browser: isBrowserScript,
    database: isDatabaseScript,
    grpc: isGrpcScript,
    javaHttp: isJavaHttpScript,
    jms: isJmsScript,
    network: isNetworkScript,
    soap: isSoapScript,
    webSocket: isWebSocketScript,
  } = capabilities
  return (
    <div className={`settings-section ${runtimeSectionIsActive('script_config') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('script_config')} onClick={() => selectRuntimeSettingsSection('script_config')}>
        <RuntimeSectionIcon section="script_config" />
        <span className="section-label">Script configuration</span>
        <span className="section-summary">{formatScriptProtocolLabel(script.protocol)}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('script_config') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('script_config') && (
        <div className="section-body">
          {readOnlyScheduleNotice && (
            <div className="parameter-empty-state" role="status" data-testid="readonly-schedule-compatibility-notice" style={{ marginBottom: 12 }}>
              Read-only compatibility notice: imported JMeter or sampler schedule metadata (config.jmeter / config.sampler_schedules) is preserved on this script for scenario conversion.
              <ImportedScheduleMetadata config={script.config} />
            </div>
          )}
          <div className="form-grid">
            <label data-catalog-path="protocol">
              <span>Protocol</span>
              {canEditProtocol ? (
                <select value={script.protocol} onChange={e => updateProtocol(e.target.value)} aria-label="Protocol">
                  {SCRIPT_PROTOCOL_OPTIONS.map(option => (
                    <option key={option.value} value={option.value}>{option.label}</option>
                  ))}
                </select>
              ) : (
                <div className="form-readonly-value" aria-label="Protocol">
                  <strong>{formatScriptProtocolLabel(script.protocol)}</strong>
                  <small>{script.protocol}</small>
                </div>
              )}
            </label>
            {isUnrunnableLegacyHTTPProtocol(script.protocol) && (
              <div className="parameter-empty-state full-width" role="alert" data-testid="legacy-protocol-notice">
                Protocol {script.protocol} is not a runnable protocol, so a run fails at start. Change it to HTTP: TLS follows the base URL&apos;s https scheme.{' '}
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => updateProtocol('http')}>Change protocol to HTTP</button>
              </div>
            )}
            <label data-catalog-path="version">
              <span>Version</span>
              <input value={script.version} onChange={e => updateField('version', e.target.value)} placeholder="1.0.0" />
            </label>
            {capabilities.requiresBaseURL && (
              <label data-catalog-path="config.base_url">
                <span>{baseUrlFieldLabel(script.protocol)}</span>
                <input data-author-field="base_url" required={requiresScriptBaseURL(script.protocol)} value={script.config.base_url} onChange={e => updateField('config.base_url', e.target.value)} placeholder={isGrpcScript ? 'dns:///api.example.com:443' : isWebSocketScript ? 'wss://api.example.com' : 'https://api.example.com'} />
              </label>
            )}
            {isDatabaseScript && (
              <>
                <label data-catalog-path="config.database.driver">
                  <span>{runtimeConfigFieldDisplayLabel('config.database.driver')}</span>
                  {/* Driver is required: an unset driver shows as unset, never as a
                      driver the script does not store. */}
                  <select aria-label={runtimeConfigFieldDisplayLabel('config.database.driver')} value={script.config.database?.driver || ''} onChange={e => updateField('config.database.driver', e.target.value || undefined)}>
                    {!script.config.database?.driver && <option value="">Choose a driver (required)</option>}
                    {selectOptionsWithStored('config.database.driver', script.config.database?.driver).map(option => (
                      <option key={option.value} value={option.value}>{option.label}</option>
                    ))}
                  </select>
                </label>
              </>
            )}
            {isNetworkScript && (
              <>
                <SelectField label="Subprotocol" path="config.network.subprotocol" value={script.config.network?.subprotocol} defaultValue="tcp"
                  onChange={value => updateField('config.network.subprotocol', value)} />
                <label data-catalog-path="config.network.host">
                  <span>{runtimeConfigFieldDisplayLabel('config.network.host')}</span>
                  <input value={script.config.network?.host || ''} onChange={e => updateField('config.network.host', e.target.value)} placeholder="localhost" />
                </label>
                <label data-catalog-path="config.network.port">
                  <span>{runtimeConfigFieldDisplayLabel('config.network.port')}</span>
                  <input type="number" value={script.config.network?.port || 0} onChange={e => updateField('config.network.port', Number(e.target.value) || undefined)} placeholder="443" />
                </label>
              </>
            )}
          </div>
          {/* Base URL, protocol and version come first; native services follow, folded while the script declares none. */}
          <div data-catalog-path="config.native_services.live_tables">
          <NativeServicesEditor declarations={script.config.native_services?.live_tables} onChange={live_tables => updateField('config.native_services', { ...script.config.native_services, live_tables })} onOpenAlias={onOpenDataAlias} />
          </div>
          {isJmsScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              {formatScriptProtocolLabel(script.protocol)} scripts use publish, consume, and request/reply actions with message body, headers, properties, correlation IDs, and reply destinations in the action editor below.
            </div>
          )}
          {isBrowserScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              Browser scripts can use navigate, click, fill, select, wait, tap, long-press, swipe, and screenshot actions with device presets, touch controls, and client metrics in the action editor below.
            </div>
          )}
          {isSoapScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              SOAP scripts reuse the HTTP transport model and add SOAP envelope, namespace, WS-Security, SOAPAction, and fault-handling settings below.
            </div>
          )}
          {isJavaHttpScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              Java-over-HTTP scripts reuse the HTTP transport client, run the embedded helper, and currently ship with the `java_serialized_object_base64` codec where request bodies are base64-encoded serialized bytes.
            </div>
          )}
          {isWebSocketScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              WebSocket scripts model connection lifecycle, message send/receive steps, handshake headers, subprotocol/origin settings, and transcript evidence for replay.
            </div>
          )}
          {isGrpcScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              gRPC scripts model service/method calls, reflection or proto setup, metadata/TLS/authority, stream controls, and gRPC status evidence.
            </div>
          )}
          {isDatabaseScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              Database scripts model secret-backed DSNs, query/exec/transaction actions, bind parameters, row/scalar assertions, extractors, and read-only replay guards.
            </div>
          )}
          {isNetworkScript && (
            <div className="parameter-empty-state" style={{ marginTop: 12 }}>
              Network scripts model DNS, TCP, UDP, Winsock-style sockets, FTP, SMTP, POP3, IMAP, and LDAP actions with transcript and record evidence.
            </div>
          )}
        </div>
      )}
    </div>
  )
}
