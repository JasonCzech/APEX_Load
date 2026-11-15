import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import { JavaEnvSettingsFields } from './JavaEnvSettingsFields'
import { readImportedJavaVMParameters } from './scriptEditorImportModel'
import { RuntimeSectionIcon } from './RuntimeSectionIcon'
import { CanonicalSubGroup } from './runtime-settings/CanonicalSubGroup'
import AppiumRuntimeFields from './AppiumRuntimeFields'
import { appiumDeviceSummary } from './appiumRuntimeModel'
import { CheckboxField, CredentialField, IntegerField, KeyValueMapField, LineListField, SelectField, TextField } from './RuntimeConfigFieldControls'
import { databaseDSNPlaceholder, javaVuserParamBraceIssue } from './protocolRuntimeOptions'
import MillisecondsInput from './MillisecondsInput'
import { type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'

/**
 * The Author view's sections for the native protocols that carry their own
 * runtime block (Event Hubs, WebSocket, gRPC, Database, Network, Appium,
 * Java VUser),
 * split out of ScriptRuntimeSettingsView like the JMS, Kafka and SOAP sections.
 * Each owns one collapsible section: it reads the draft script, reports which
 * section is open, and writes through onUpdateField. The caller keeps the
 * protocol guard, so the section list and the detail pane share one
 * capability lookup.
 */

export function EventHubsRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const eventHubsSummary = script.config.eventhubs?.mock
    ? 'Mock broker'
    : script.config.eventhubs?.namespace
      ? `${script.config.eventhubs.namespace}${script.config.eventhubs.event_hub ? ` · ${script.config.eventhubs.event_hub}` : ''}`
      : 'Not configured'
  return (
    <div className={`settings-section ${runtimeSectionIsActive('eventhubs') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('eventhubs')} onClick={() => selectRuntimeSettingsSection('eventhubs')}>
        <RuntimeSectionIcon section="eventhubs" />
        <span className="section-label">Event Hubs runtime</span>
        <span className="section-summary">{eventHubsSummary}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('eventhubs') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('eventhubs') && (
        <div className="section-body">
          {/* Laid out in the canonical groups the catalog assigns each field. */}
          <CanonicalSubGroup group="target_identity" heading="Target & identity">
            <div className="form-grid">
              <label className="full-width" data-catalog-path="config.eventhubs.namespace"><span>{runtimeConfigFieldDisplayLabel('config.eventhubs.namespace')}</span>
                <input value={script.config.eventhubs?.namespace || ''} placeholder="contoso.servicebus.windows.net"
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, namespace: e.target.value })} /></label>
              <label data-catalog-path="config.eventhubs.event_hub"><span>{runtimeConfigFieldDisplayLabel('config.eventhubs.event_hub')}</span>
                <input value={script.config.eventhubs?.event_hub || ''} placeholder="orders"
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, event_hub: e.target.value })} /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.eventhubs.timeout_ms"><span>Timeout (ms)</span>
                <MillisecondsInput valueMs={script.config.eventhubs?.timeout_ms} fallbackMs={5000}
                  onChangeMs={value => updateField('config.eventhubs', { ...script.config.eventhubs, timeout_ms: value ?? 0 })} /></label>
              {(script.config.eventhubs?.consumer_mode === 'processor' || script.config.eventhubs?.processor_max_partitions !== undefined) && (
                <IntegerField label="Max processor partitions" path="config.eventhubs.processor_max_partitions" value={script.config.eventhubs?.processor_max_partitions} min={0} max={32} placeholder="32"
                  onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, processor_max_partitions: value })} />
              )}
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="security_proxy_auth" heading="Security, proxy & auth">
            <div className="form-grid">
              <SelectField label="Authentication" path="config.eventhubs.auth_type" value={script.config.eventhubs?.auth_type} defaultValue="connection_string"
                onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, auth_type: value })} />
              <label data-catalog-path="config.eventhubs.connection_string_secret"><span>{runtimeConfigFieldDisplayLabel('config.eventhubs.connection_string_secret')}</span>
                <input value={script.config.eventhubs?.connection_string_secret || ''} placeholder="eventhubs-primary"
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, connection_string_secret: e.target.value })} /></label>
              <CredentialField label="Connection string" path="config.eventhubs.connection_string" value={script.config.eventhubs?.connection_string}
                onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, connection_string: value })} />
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label className="checkbox-label" data-catalog-path="config.eventhubs.mock">
                <input type="checkbox" checked={script.config.eventhubs?.mock ?? false}
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, mock: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.eventhubs.mock')}</span>
              </label>
              <label data-catalog-path="config.eventhubs.partition_key"><span>{runtimeConfigFieldDisplayLabel('config.eventhubs.partition_key')}</span>
                <input value={script.config.eventhubs?.partition_key || ''} placeholder="{{customer_id}}"
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, partition_key: e.target.value })} /></label>
              <label data-catalog-path="config.eventhubs.partition_id"><span>{runtimeConfigFieldDisplayLabel('config.eventhubs.partition_id')}</span>
                <input value={script.config.eventhubs?.partition_id || ''} placeholder="0"
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, partition_id: e.target.value })} /></label>
              <label data-catalog-path="config.eventhubs.consumer_group"><span>{runtimeConfigFieldDisplayLabel('config.eventhubs.consumer_group')}</span>
                <input value={script.config.eventhubs?.consumer_group || ''} placeholder="$Default"
                  onChange={e => updateField('config.eventhubs', { ...script.config.eventhubs, consumer_group: e.target.value })} /></label>
              <SelectField label="Observer start position" path="config.eventhubs.start_position" value={script.config.eventhubs?.start_position} defaultValue="latest"
                onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, start_position: value })} />
            </div>
            <div className="settings-sub-group" data-testid="eventhubs-consumer-fields">
              <h5>Consumer processing</h5>
              <div className="form-grid">
                <SelectField label="Consumer mode" path="config.eventhubs.consumer_mode" value={script.config.eventhubs?.consumer_mode} defaultValue="observer"
                  onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, consumer_mode: value })} />
                {(script.config.eventhubs?.consumer_mode === 'processor' || script.config.eventhubs?.checkpoint_container_url) && (
                  <TextField fullWidth label="Checkpoint Blob container URL" path="config.eventhubs.checkpoint_container_url" value={script.config.eventhubs?.checkpoint_container_url}
                    placeholder="https://account.blob.core.windows.net/checkpoints"
                    onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, checkpoint_container_url: value || undefined })} />
                )}
                {(script.config.eventhubs?.consumer_mode === 'exclusive' || (script.config.eventhubs?.owner_level !== undefined && script.config.eventhubs?.owner_level !== null)) && (
                  <IntegerField label="Exclusive owner level" path="config.eventhubs.owner_level" value={script.config.eventhubs?.owner_level} min={0}
                    onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, owner_level: value })} />
                )}
              </div>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="errors_logging_diagnostics" heading="Errors, logging & diagnostics" testId="eventhubs-partition-tail-fields">
            {/* Partition-tail settings are processor-only (catalog_eventhubs_validation.go); a stored value stays visible so it can be cleared. */}
            {(script.config.eventhubs?.consumer_mode === 'processor' || Boolean(script.config.eventhubs?.tail_poll_interval_ms) || Boolean(script.config.eventhubs?.observe_partition_tail)) ? (
              <>
                <div className="form-grid">
                  <IntegerField label="Tail poll interval (ms)" path="config.eventhubs.tail_poll_interval_ms" value={script.config.eventhubs?.tail_poll_interval_ms} min={10000} max={300000} placeholder="10000"
                    onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, tail_poll_interval_ms: value })} />
                </div>
                <div className="runtime-checkbox-list">
                  <CheckboxField label="Observe partition tail lag" path="config.eventhubs.observe_partition_tail" checked={Boolean(script.config.eventhubs?.observe_partition_tail)}
                    onChange={value => updateField('config.eventhubs', { ...script.config.eventhubs, observe_partition_tail: value || undefined })} />
                </div>
              </>
            ) : (
              <p className="form-hint">Partition tail lag diagnostics apply to the processor consumer mode (Protocol behavior &amp; session).</p>
            )}
          </CanonicalSubGroup>
          <CanonicalSubGroup group="target_identity" className="parameter-empty-state runtime-protocol-build-note">
            Event Hubs real execution requires a build that includes the Azure adapter (-tags eventhubs_real); use mock replay for local shakeout.
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

export function WebSocketRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  return (
    <div className={`settings-section ${runtimeSectionIsActive('websocket') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('websocket')} onClick={() => selectRuntimeSettingsSection('websocket')}>
        <RuntimeSectionIcon section="websocket" />
        <span className="section-label">WebSocket runtime</span>
        <span className="section-summary">{(script.config.websocket?.reconnect ?? true) ? 'Reconnect enabled' : 'Single connection'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('websocket') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('websocket') && (
        <div className="section-body" data-testid="websocket-runtime-section">
          {/* Laid out in the canonical groups the catalog assigns each field. */}
          <CanonicalSubGroup group="target_identity" heading="Target & identity">
            <div className="form-grid">
              <label data-catalog-path="config.websocket.origin"><span>{runtimeConfigFieldDisplayLabel('config.websocket.origin')}</span>
                <input value={script.config.websocket?.origin || ''}
                  onChange={e => updateField('config.websocket', { ...script.config.websocket, origin: e.target.value })} placeholder="https://app.example.com" /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.websocket.read_timeout_ms"><span>Read timeout (ms)</span>
                <MillisecondsInput valueMs={script.config.websocket?.read_timeout_ms} fallbackMs={30000}
                  onChangeMs={value => updateField('config.websocket', { ...script.config.websocket, read_timeout_ms: value ?? 0 })} /></label>
              <label data-catalog-path="config.websocket.write_timeout_ms"><span>Write timeout (ms)</span>
                <MillisecondsInput valueMs={script.config.websocket?.write_timeout_ms} fallbackMs={10000}
                  onChangeMs={value => updateField('config.websocket', { ...script.config.websocket, write_timeout_ms: value ?? 0 })} /></label>
              <label data-catalog-path="config.websocket.max_message_size"><span>{runtimeConfigFieldDisplayLabel('config.websocket.max_message_size')}</span>
                <input type="number" value={script.config.websocket?.max_message_size || 1048576}
                  onChange={e => updateField('config.websocket', { ...script.config.websocket, max_message_size: Number(e.target.value) })} /></label>
              <label className="checkbox-label" data-catalog-path="config.websocket.compression">
                <input type="checkbox" checked={script.config.websocket?.compression ?? false}
                  onChange={e => updateField('config.websocket', { ...script.config.websocket, compression: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.websocket.compression')}</span>
              </label>
              <label className="checkbox-label" data-catalog-path="config.websocket.reconnect">
                <input type="checkbox" checked={script.config.websocket?.reconnect ?? true}
                  onChange={e => updateField('config.websocket', { ...script.config.websocket, reconnect: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.websocket.reconnect')}</span>
              </label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label data-catalog-path="config.websocket.callback_interval_ms"><span>{runtimeConfigFieldDisplayLabel('config.websocket.callback_interval_ms')}</span><input type="number" min={1} max={60000} value={script.config.websocket?.callback_interval_ms || 500} onChange={e => updateField('config.websocket', {...script.config.websocket,callback_interval_ms:Number(e.target.value)})} /></label>
              <label data-catalog-path="config.websocket.subprotocol"><span>{runtimeConfigFieldDisplayLabel('config.websocket.subprotocol')}</span>
                <input value={script.config.websocket?.subprotocol || ''}
                  onChange={e => updateField('config.websocket', { ...script.config.websocket, subprotocol: e.target.value })} placeholder="graphql-transport-ws" /></label>
            </div>
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

export function GrpcRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  return (
    <div className={`settings-section ${runtimeSectionIsActive('grpc') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('grpc')} onClick={() => selectRuntimeSettingsSection('grpc')}>
        <RuntimeSectionIcon section="grpc" />
        <span className="section-label">gRPC runtime</span>
        <span className="section-summary">{script.config.grpc?.use_reflection ? 'Reflection' : script.config.grpc?.proto_files?.length ? 'Proto files' : 'Contract pending'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('grpc') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('grpc') && (
        <div className="section-body">
          {/* Laid out in the canonical groups the catalog assigns each field. */}
          <CanonicalSubGroup group="target_identity" heading="Target & identity">
            <div className="form-grid">
              <label data-catalog-path="config.grpc.authority"><span>{runtimeConfigFieldDisplayLabel('config.grpc.authority')}</span>
                <input value={script.config.grpc?.authority || ''}
                  onChange={e => updateField('config.grpc', { ...script.config.grpc, authority: e.target.value })} placeholder="api.example.com" /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.grpc.timeout_ms"><span>Timeout (ms)</span>
                <MillisecondsInput valueMs={script.config.grpc?.timeout_ms} fallbackMs={30000}
                  onChangeMs={value => updateField('config.grpc', { ...script.config.grpc, timeout_ms: value ?? 0 })} /></label>
              <label data-catalog-path="config.grpc.max_recv_msg_size"><span>{runtimeConfigFieldDisplayLabel('config.grpc.max_recv_msg_size')}</span>
                <input type="number" value={script.config.grpc?.max_recv_msg_size || 4194304}
                  onChange={e => updateField('config.grpc', { ...script.config.grpc, max_recv_msg_size: Number(e.target.value) })} /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="security_proxy_auth" heading="Security, proxy & auth">
            <div className="form-grid">
              <label className="checkbox-label" data-catalog-path="config.grpc.plain_text">
                <input type="checkbox" checked={script.config.grpc?.plain_text ?? false}
                  onChange={e => updateField('config.grpc', { ...script.config.grpc, plain_text: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.grpc.plain_text')}</span>
              </label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label className="checkbox-label" data-catalog-path="config.grpc.use_reflection">
                {/* The gRPC adapter enables reflection only when use_reflection is true. */}
                <input type="checkbox" checked={script.config.grpc?.use_reflection ?? false}
                  onChange={e => updateField('config.grpc', { ...script.config.grpc, use_reflection: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.grpc.use_reflection')}</span>
              </label>
              <label className="full-width" data-catalog-path="config.grpc.proto_files"><span>Proto files</span>
                <input value={(script.config.grpc?.proto_files || []).join(', ')}
                  onChange={e => updateField('config.grpc', { ...script.config.grpc, proto_files: e.target.value.split(',').map(value => value.trim()).filter(Boolean) })}
                  placeholder="contracts/orders.proto, contracts/common.proto" /></label>
            </div>
            <KeyValueMapField
              label="Default call metadata"
              path="config.grpc.metadata"
              value={script.config.grpc?.metadata}
              keyPlaceholder="x-tenant-id"
              valuePlaceholder="{{tenant_id}}"
              addLabel="Add metadata"
              onChange={metadata => updateField('config.grpc', { ...script.config.grpc, metadata })}
            />
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

export function DatabaseRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  return (
    <div className={`settings-section ${runtimeSectionIsActive('database') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('database')} onClick={() => selectRuntimeSettingsSection('database')}>
        <RuntimeSectionIcon section="database" />
        <span className="section-label">Database runtime</span>
        <span className="section-summary">{script.config.database?.dsn?.trim() ? 'DSN configured' : script.config.database?.dsn_secret?.trim() ? 'Secret-backed DSN' : 'Not configured'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('database') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('database') && (
        <div className="section-body" data-testid="database-runtime-section">
          {/* Laid out in the canonical groups the catalog assigns each field; the
              driver is the script's target and stays with the script settings. */}
          <CanonicalSubGroup group="security_proxy_auth" heading="Security, proxy & auth">
            <div className="form-grid">
              <label data-catalog-path="config.database.dsn_secret">
                <span>{runtimeConfigFieldDisplayLabel('config.database.dsn_secret')}</span>
                <input value={script.config.database?.dsn_secret || ''} onChange={e => updateField('config.database.dsn_secret', e.target.value)} placeholder="DB_DSN" autoComplete="off" spellCheck={false} />
                {script.config.database?.dsn_secret?.trim() && (script.config.database.dsn?.trim()
                  // The database protocol reads the DSN first and uses the secret only when it is empty.
                  ? <small className="field-hint" data-secret-reference-note>The DSN / fixture below is used at run time; clear it to use project secret {script.config.database.dsn_secret.trim()}.</small>
                  : <small className="field-hint" data-secret-reference-note>Project secret {script.config.database.dsn_secret.trim()} is resolved at run time.</small>)}
              </label>
              <CredentialField fullWidth label="DSN / fixture" path="config.database.dsn" value={script.config.database?.dsn}
                onChange={value => updateField('config.database.dsn', value)} placeholder={databaseDSNPlaceholder(script.config.database?.driver)} />
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.database.query_timeout_ms"><span>Query timeout (ms)</span>
                <MillisecondsInput valueMs={script.config.database?.query_timeout_ms} fallbackMs={30000}
                  onChangeMs={value => updateField('config.database', { ...script.config.database, query_timeout_ms: value ?? 0 })} /></label>
              <IntegerField label="Max open connections" path="config.database.max_open_conns" value={script.config.database?.max_open_conns} min={0} placeholder="Unlimited"
                onChange={value => updateField('config.database', { ...script.config.database, max_open_conns: value })} />
              <label data-catalog-path="config.database.conn_max_lifetime_ms"><span>Connection max lifetime (ms)</span>
                <MillisecondsInput aria-label="Connection max lifetime" valueMs={script.config.database?.conn_max_lifetime_ms} emptyWhenUndefined placeholder="No limit"
                  onChangeMs={value => updateField('config.database', { ...script.config.database, conn_max_lifetime_ms: value || undefined })} /></label>
              <label data-catalog-path="config.database.max_idle_conns"><span>{runtimeConfigFieldDisplayLabel('config.database.max_idle_conns')}</span>
                <input type="number" value={script.config.database?.max_idle_conns || 0}
                  onChange={e => updateField('config.database', { ...script.config.database, max_idle_conns: Number(e.target.value) || undefined })} /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label data-catalog-path="config.database.max_rows"><span>{runtimeConfigFieldDisplayLabel('config.database.max_rows')}</span>
                <input type="number" value={script.config.database?.max_rows || 100}
                  onChange={e => updateField('config.database', { ...script.config.database, max_rows: Number(e.target.value) })} /></label>
              <label className="checkbox-label" data-catalog-path="config.database.read_only">
                {/* Unset is off at run time (database_read_only is sent only when true). */}
                <input type="checkbox" checked={script.config.database?.read_only ?? false}
                  onChange={e => updateField('config.database', { ...script.config.database, read_only: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.database.read_only')}</span>
              </label>
              <label className="checkbox-label" data-catalog-path="config.database.rollback_on_teardown">
                <input type="checkbox" checked={script.config.database?.rollback_on_teardown ?? false}
                  onChange={e => updateField('config.database', { ...script.config.database, rollback_on_teardown: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.database.rollback_on_teardown')}</span>
              </label>
            </div>
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

export function NetworkRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  return (
    <div className={`settings-section ${runtimeSectionIsActive('network') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('network')} onClick={() => selectRuntimeSettingsSection('network')}>
        <RuntimeSectionIcon section="network" />
        <span className="section-label">Network runtime</span>
        <span className="section-summary">{script.config.network?.subprotocol || 'tcp'} · {script.config.network?.host || script.config.network?.address || 'host pending'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('network') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('network') && (
        <div className="section-body" data-testid="network-runtime-section">
          {/* Laid out in the canonical groups the catalog assigns each field; the
              subprotocol, host and port are the script's target and stay with
              the script settings. */}
          <CanonicalSubGroup group="target_identity" heading="Target & identity">
            <div className="form-grid">
              <label data-catalog-path="config.network.address"><span>{runtimeConfigFieldDisplayLabel('config.network.address')}</span>
                <input value={script.config.network?.address || ''}
                  onChange={e => updateField('config.network', { ...script.config.network, address: e.target.value })} placeholder="127.0.0.1:2525" /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            <div className="form-grid">
              <label data-catalog-path="config.network.timeout_ms"><span>Timeout (ms)</span>
                <MillisecondsInput valueMs={script.config.network?.timeout_ms} fallbackMs={30000}
                  onChangeMs={value => updateField('config.network', { ...script.config.network, timeout_ms: value ?? 0 })} /></label>
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="security_proxy_auth" heading="Security, proxy & auth">
            <div className="form-grid">
              <label className="checkbox-label" data-catalog-path="config.network.tls">
                <input type="checkbox" checked={script.config.network?.tls ?? false}
                  onChange={e => updateField('config.network', { ...script.config.network, tls: e.target.checked })} />
                <span>{runtimeConfigFieldDisplayLabel('config.network.tls')}</span>
              </label>
              <label data-catalog-path="config.network.username"><span>{runtimeConfigFieldDisplayLabel('config.network.username')}</span>
                <input value={script.config.network?.username || ''}
                  onChange={e => updateField('config.network', { ...script.config.network, username: e.target.value })} /></label>
              <CredentialField label="Password" path="config.network.password" value={script.config.network?.password}
                onChange={value => updateField('config.network', { ...script.config.network, password: value })} />
            </div>
          </CanonicalSubGroup>
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
            <div className="form-grid">
              <label data-catalog-path="config.network.base_dn"><span>{runtimeConfigFieldDisplayLabel('config.network.base_dn')}</span>
                <input value={script.config.network?.base_dn || ''}
                  onChange={e => updateField('config.network', { ...script.config.network, base_dn: e.target.value })} placeholder="dc=example,dc=com" /></label>
            </div>
            {((script.config.network?.subprotocol || '').trim().toLowerCase() === 'smtp' || Boolean(script.config.network?.from) || Boolean(script.config.network?.to?.length)) && <div className="settings-sub-group" data-testid="network-smtp-defaults">
              <h5>SMTP defaults</h5>
              <div className="form-grid">
                <TextField label="Sender address (MAIL FROM)" path="config.network.from" value={script.config.network?.from} placeholder="loadtest@example.test"
                  onChange={value => updateField('config.network', { ...script.config.network, from: value || undefined })} />
                <LineListField label="Recipient addresses (RCPT TO)" path="config.network.to" value={script.config.network?.to} placeholder={'ops@example.test\nqa@example.test'}
                  onChange={value => updateField('config.network', { ...script.config.network, to: value.length > 0 ? value : undefined })} />
              </div>
            </div>}
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}

export function AppiumRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  return (
    <div className={`settings-section ${runtimeSectionIsActive('appium') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('appium')} onClick={() => selectRuntimeSettingsSection('appium')}>
        <RuntimeSectionIcon section="appium" />
        <span className="section-label">Appium device</span>
        <span className="section-summary">{appiumDeviceSummary(script.config.appium)}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('appium') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('appium') && (
        <div className="section-body" data-testid="appium-runtime-section">
          <AppiumRuntimeFields config={script.config.appium} onChange={appium => updateField('config.appium', appium)} />
        </div>
      )}
    </div>
  )
}

function flattenRuntimeActions(actions: ScriptActionDefinition[]): ScriptActionDefinition[] {
  return actions.flatMap(action => [
    action,
    ...flattenRuntimeActions(action.control?.steps || []),
    ...flattenRuntimeActions(action.control?.else || []),
  ])
}

/** Whether every java_vuser_run step calls one lifecycle method (not the legacy full_lifecycle one-shot). */
function usesPersistentJavaVuserLifecycle(script: ScriptDefinition): boolean {
  const javaActions = flattenRuntimeActions([
    ...(script.init || []),
    ...(script.actions || []),
    ...(script.teardown || []),
  ]).filter(action => action.type === 'java_vuser_run')
  return javaActions.length > 0 && javaActions.every(action => {
    const method = String(action.params?.method || '').trim().toLowerCase()
    return method !== '' && method !== 'full_lifecycle'
  })
}

export function JavaVuserRuntimeSection({ script, sectionIsActive, onSelectSection, onUpdateField }: RuntimeSettingsSectionProps) {
  const runtimeSectionIsActive = sectionIsActive
  const selectRuntimeSettingsSection = onSelectSection
  const updateField = onUpdateField
  const persistentJavaVuserLifecycle = usesPersistentJavaVuserLifecycle(script)
  const importedJavaVMParameters = readImportedJavaVMParameters(script.metadata?.import)
  return (
    <div className={`settings-section ${runtimeSectionIsActive('java_vuser') ? 'open' : ''}`}>
      <button className="section-toggle" aria-expanded={runtimeSectionIsActive('java_vuser')} onClick={() => selectRuntimeSettingsSection('java_vuser')}>
        <RuntimeSectionIcon section="java_vuser" />
        <span className="section-label">Java VUser settings</span>
        <span className="section-summary">{script.config.java_vuser?.jdk_selection === 'specified' ? 'Specified JDK' : 'Internal JDK logic'}</span>
        <span className="chevron" aria-hidden="true">{runtimeSectionIsActive('java_vuser') ? '▾' : '▸'}</span>
      </button>
      {runtimeSectionIsActive('java_vuser') && (
        <div className="section-body">
          <CanonicalSubGroup group="protocol_behavior_session" heading="Protocol behavior & session">
          <JavaEnvSettingsFields
            idPrefix="script-java-vuser"
            part="behavior"
            value={script.config.java_vuser ?? {}}
            importedVMParameters={importedJavaVMParameters}
            onChange={next => updateField('config.java_vuser', { ...(script.config.java_vuser || {}), ...next })}
            dedicatedClassLoaderNote={persistentJavaVuserLifecycle
              ? 'Each Java VUser keeps its own Actions instance and child loader for its full lifecycle, and its own JVM unless shared JVMs are on. Java fields and saved LoadRunner parameters persist across init, repeated action iterations, and end, then the session is closed during teardown.'
              : 'This legacy full_lifecycle script uses one-shot JVM execution. Java fields and saved LoadRunner parameters do not persist between action invocations. Re-import the Java archive to generate the combined init/action/end lifecycle.'}
          />
          </CanonicalSubGroup>

          <CanonicalSubGroup group="transport_connections" heading="Transport & connections">
            {/* JVM sharing decides how VUsers map onto JVM processes: the catalog files it under Transport & connections. */}
            <JavaEnvSettingsFields
              idPrefix="script-java-vuser"
              part="sharing"
              value={script.config.java_vuser ?? {}}
              onChange={next => updateField('config.java_vuser', { ...(script.config.java_vuser || {}), ...next })}
            />
            <h5>Runner timeouts</h5>
            <div className="form-grid">
              <label>
                <span>Startup timeout (ms)</span>
                <MillisecondsInput
                  valueMs={script.config.java_vuser?.startup_timeout_ms}
                  emptyWhenUndefined
                  placeholder="0"
                  aria-label="Java VUser startup timeout"
                  onChangeMs={value => updateField('config.java_vuser.startup_timeout_ms', value)}
                />
              </label>
              <label>
                <span>Action timeout (ms)</span>
                <MillisecondsInput
                  valueMs={script.config.java_vuser?.action_timeout_ms}
                  emptyWhenUndefined
                  placeholder="30000"
                  aria-label="Java VUser action timeout"
                  onChangeMs={value => updateField('config.java_vuser.action_timeout_ms', value)}
                />
              </label>
            </div>
          </CanonicalSubGroup>

          <CanonicalSubGroup group="protocol_behavior_session" testId="java-vuser-parameter-braces">
            <h5>Parameter delimiters</h5>
            <div className="form-grid">
              <TextField label="Parameter left brace" path="config.java_vuser.param_left_brace" value={script.config.java_vuser?.param_left_brace} placeholder="{"
                onChange={value => updateField('config.java_vuser.param_left_brace', value || undefined)} />
              <TextField label="Parameter right brace" path="config.java_vuser.param_right_brace" value={script.config.java_vuser?.param_right_brace} placeholder="}"
                onChange={value => updateField('config.java_vuser.param_right_brace', value || undefined)} />
            </div>
            {javaVuserParamBraceIssue(script.config.java_vuser?.param_left_brace, script.config.java_vuser?.param_right_brace) && (
              <p className="field-error" role="alert">{javaVuserParamBraceIssue(script.config.java_vuser?.param_left_brace, script.config.java_vuser?.param_right_brace)}</p>
            )}
            <p className="form-hint">lr.eval_string resolves parameters between these delimiters; empty keeps {'{'} and {'}'}.</p>
          </CanonicalSubGroup>
        </div>
      )}
    </div>
  )
}
