import type { RuntimeProtocolSectionKey } from '../../types/runtimeSettings'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../../types/generated/runtimeConfigCatalog'

// The override fields the scenario and group runtime editor offers for the
// native protocol sections, the complete websocket section and the Java Env
// timeouts and parameter delimiters. Each entry is a pkg/dsl/config_catalog.go
// field: its path, label, subgroup, select options and documented default.
// protocolOverrideFieldSpecs.parity.test.ts reads the Go catalog, so a field
// the catalog adds (or an option list it changes) fails until it is mirrored.

/**
 * - text, textarea, number, select, bool, list: a plain leaf.
 * - secret: a credential (SecretOverrideInput: stored values come back masked).
 * - secret_name: names a project secret (NAME or {{secret.NAME}}), never the value.
 * - identity: a username the server may return masked.
 * - url: a URL whose credentials the server masks.
 * - brokers: the Kafka broker list, whose credential brokers come back masked.
 * - map: a string map edited key by key (`path.KEY` override paths).
 * - capabilities: the Appium capability map (values may be JSON).
 * - devices: the Appium device list, overridden as a whole (a udid comes back masked).
 */
export type ProtocolOverrideFieldKind =
  | 'text'
  | 'textarea'
  | 'number'
  | 'select'
  | 'bool'
  | 'list'
  | 'secret'
  | 'secret_name'
  | 'identity'
  | 'url'
  | 'brokers'
  | 'map'
  | 'capabilities'
  | 'devices'

export interface ProtocolOverrideFieldSpec {
  /** Canonical override path (catalog path without `config.`). */
  path: string
  label: string
  kind: ProtocolOverrideFieldKind
  /** Catalog subgroup, the heading the field is listed under. */
  group?: string
  /**
   * Select values (an Inherit choice is always offered). "" is the catalog's
   * explicit none: it lists the path with no value, which clears what a lower
   * layer sets, and is a different choice from Inherit.
   */
  options?: readonly string[]
  /**
   * The catalog Default: what the engine runs with while no layer sets the
   * field (the parity test pins each one to pkg/dsl/config_catalog.go, which
   * pkg/engine pins to the adapter constants). Absent where unset means no
   * limit or a choice made from other fields; the placeholder reads Inherit.
   */
  defaultValue?: string | number | boolean
  /** A hint shown under the control. */
  help?: string
  /**
   * A map the engine refuses entries in (Kafka generic properties are not
   * executable: pkg/protocol/kafka/kafka.go), so the editor only removes or
   * resets keys the layers below supply and never adds or edits one. Set from
   * the catalog's clear_only marker, never by hand.
   */
  removeOnly?: boolean
  /** The note a removeOnly map shows in place of the generic-properties one. */
  removeOnlyNote?: string
  /**
   * The validator refuses any value here (the catalog's clear_only marker, as
   * pkg/dsl/catalog_java_http_validation.go does for embedded java_http), so the
   * editor offers only Inherit and the explicit none for a scalar, and removal
   * for a map: a stored value can be cleared but nothing new can be written.
   * Set from the catalog, never by hand.
   */
  unsupported?: boolean
  /**
   * How a map key is judged credential-named, so its value is typed hidden
   * (protocolCredentialLeaves): a setting name (properties), an HTTP-style
   * header (gRPC metadata) or an Appium capability (device-cloud keys too).
   */
  credentialKeys?: 'setting' | 'header' | 'capability'
  /** The longest text the validator accepts (the Java parameter delimiters: 8 characters). */
  maxLength?: number
  /**
   * When the field applies, as the Author view shows it: a provider-specific
   * field (the Solace message VPN) or one used only in one mode (Event Hubs
   * processor checkpoints, SMTP recipients). The editor always shows a field
   * this layer overrides, so it can be reset.
   */
  shownWhen?: (context: ProtocolOverrideShownContext) => boolean
}

/** What a spec's shownWhen reads: the effective values and the group protocols in scope. */
export interface ProtocolOverrideShownContext {
  effectiveAt: (path: string) => unknown
  /** The script protocols of the groups in scope; empty when none is known. */
  protocols: readonly string[]
  /**
   * Whether effectiveAt reads one group's script config. A scenario-, plan- or
   * test-wide mount reads none (each member group's script decides its mode
   * or provider), so a mode- or provider-specific field shows there.
   */
  valuesKnown: boolean
}

/** Whether the editor shows a spec field: it applies here, or this layer overrides it (so it can be reset). */
export function protocolOverrideSpecShown(
  spec: Pick<ProtocolOverrideFieldSpec, 'path' | 'shownWhen'>,
  context: ProtocolOverrideShownContext & { overridden: (path: string) => boolean },
): boolean {
  return !spec.shownWhen || context.overridden(spec.path) || spec.shownWhen(context)
}

function normalizedText(value: unknown): string {
  return typeof value === 'string' ? value.trim().toLowerCase() : ''
}

/** A JMS group of this provider (jms-solace), or a generic jms group whose config names it; any group while none is known. */
function jmsProviderIs(provider: string): (context: ProtocolOverrideShownContext) => boolean {
  return ({ effectiveAt, protocols, valuesKnown }) => {
    const known = protocols.map(normalizedText).filter(Boolean)
    if (known.length === 0) return true
    return known.some(protocol => protocol === `jms-${provider}`
      || (protocol === 'jms' && (!valuesKnown || normalizedText(effectiveAt('jms.provider')) === provider)))
  }
}

/** The effective Event Hubs consumer mode is this one (observer when unset); any mode while no group's script is read. */
function eventHubsModeIs(mode: string): (context: ProtocolOverrideShownContext) => boolean {
  return ({ effectiveAt, valuesKnown }) => !valuesKnown || (normalizedText(effectiveAt('eventhubs.consumer_mode')) || 'observer') === mode
}

/** The effective network subprotocol is this one; any subprotocol while no group's script is read. */
function networkSubprotocolIs(subprotocol: string): (context: ProtocolOverrideShownContext) => boolean {
  return ({ effectiveAt, valuesKnown }) => !valuesKnown || normalizedText(effectiveAt('network.subprotocol')) === subprotocol
}

/** The unit a catalog label leaves out, by path suffix: milliseconds and bytes on every surface. */
const RUNTIME_FIELD_UNITS: ReadonlyArray<readonly [RegExp, string]> = [
  [/_ms$/, '(ms)'],
  [/(_|^)bytes$/, '(bytes)'],
  [/_pct$/, '(%)'],
  [/_seconds$/, '(seconds)'],
]

/** A catalog label with the unit its path stores, unless the label already names one. */
export function runtimeFieldLabelWithUnit(path: string, label: string): string {
  if (label.includes('(')) return label
  const unit = RUNTIME_FIELD_UNITS.find(([pattern]) => pattern.test(path))?.[1]
  return unit ? `${label} ${unit}` : label
}

/**
 * The name the override editor and the read-only views give a spec field: the
 * generated catalog label with its catalog unit ("Maximum record size (bytes)"),
 * else the spec label with the unit its path stores.
 */
export function protocolOverrideFieldLabel(spec: Pick<ProtocolOverrideFieldSpec, 'path' | 'label'>): string {
  return runtimeConfigFieldDisplayLabel(spec.path) ?? runtimeFieldLabelWithUnit(spec.path, spec.label)
}

/**
 * Sections the editor renders from these specs. `browser` holds the Playwright
 * context settings the Browser (Playwright) sub-section has no hand-written
 * control for (locale, access, diagnostics); they write config.browser only.
 */
export type ProtocolOverrideSpecSection = RuntimeProtocolSectionKey | 'websocket' | 'java_vuser' | 'browser'

/** Help shown under jms.message_vpn: only the sidecar adapter receives it (pkg/protocol/jms). */
export const JMS_MESSAGE_VPN_HELP = 'Used only with the sidecar adapter (properties.adapter=sidecar). The built-in AMQP adapter selects the VPN from the broker URL port or TLS SNI.'

/** The out-of-range message for a typed number, or undefined when it is accepted (0 always is). */
export function protocolOverrideNumberIssue(path: string, value: unknown): string | undefined {
  if (typeof value !== 'number' || value === 0) return undefined
  const bounds = PROTOCOL_OVERRIDE_NUMBER_BOUNDS[path]
  const min = bounds?.min ?? 0
  if (value < min || (bounds?.max !== undefined && value > bounds.max)) {
    return bounds?.max !== undefined ? `Enter 0 or a value from ${min} to ${bounds.max}.` : `Enter a value of at least ${min}.`
  }
  return undefined
}

const PROTOCOL_OVERRIDE_FIELD_ROWS: Readonly<Record<ProtocolOverrideSpecSection, readonly ProtocolOverrideFieldSpec[]>> = {
  kafka: [
    { path: 'kafka.brokers', label: 'Bootstrap broker addresses', kind: 'brokers', group: 'Kafka' },
    { path: 'kafka.profile', label: 'Kafka broker profile', kind: 'select', group: 'Kafka', options: ['', 'eventhubs'] },
    { path: 'kafka.client_id', label: 'Kafka client ID', kind: 'text', group: 'Kafka' },
    { path: 'kafka.topic', label: 'Default Kafka topic', kind: 'text', group: 'Kafka' },
    { path: 'kafka.consumer_group', label: 'Consumer group ID', kind: 'text', group: 'Kafka consumer' },
    { path: 'kafka.consumer_transactions', label: 'Transactional consumer-producer commits', kind: 'bool', group: 'Kafka consumer' },
    { path: 'kafka.auto_offset_reset', label: 'Initial offset reset policy', kind: 'select', group: 'Kafka consumer', options: ['earliest', 'latest'], defaultValue: 'latest' },
    { path: 'kafka.isolation_level', label: 'Consumer transaction isolation level', kind: 'select', group: 'Kafka consumer', options: ['', 'read_uncommitted', 'read_committed'] },
    { path: 'kafka.acks', label: 'Producer acknowledgement level', kind: 'select', group: 'Kafka producer', options: ['none', 'leader', 'all'], defaultValue: 'all' },
    { path: 'kafka.idempotence', label: 'Idempotent producer mode', kind: 'select', group: 'Kafka producer', options: ['', 'enabled', 'disabled'] },
    { path: 'kafka.transactional_id', label: 'Producer transactional ID', kind: 'text', group: 'Kafka producer' },
    { path: 'kafka.compression', label: 'Record batch compression', kind: 'select', group: 'Kafka producer', options: ['none', 'gzip', 'snappy', 'lz4', 'zstd'], defaultValue: 'none' },
    { path: 'kafka.partition_strategy', label: 'Partition routing strategy', kind: 'select', group: 'Kafka producer', options: ['key-hash', 'round-robin', 'explicit'], defaultValue: 'key-hash' },
    { path: 'kafka.partitions', label: 'Mock topic partition count', kind: 'number', group: 'Kafka', defaultValue: 4 },
    { path: 'kafka.timeout_ms', label: 'Kafka operation timeout', kind: 'number', group: 'Kafka', defaultValue: 5000 },
    { path: 'kafka.max_message_bytes', label: 'Maximum record size', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.retries', label: 'Producer delivery retries', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.linger_ms', label: 'Producer batch linger delay', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.batch_bytes', label: 'Producer batch size', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.buffer_bytes', label: 'Producer memory buffer', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.admission_timeout_ms', label: 'Buffer admission timeout', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.delivery_timeout_ms', label: 'End-to-end delivery timeout', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.request_timeout_ms', label: 'Broker request timeout', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.producer.max_in_flight_requests', label: 'Maximum in-flight requests per connection', kind: 'number', group: 'Kafka producer' },
    { path: 'kafka.security_protocol', label: 'Kafka security protocol', kind: 'select', group: 'Kafka security', options: ['plaintext', 'ssl', 'sasl_plaintext', 'sasl_ssl'], defaultValue: 'plaintext' },
    { path: 'kafka.sasl_mechanism', label: 'SASL authentication mechanism', kind: 'select', group: 'Kafka security', options: ['', 'plain', 'scram-sha-256', 'scram-sha-512', 'oauthbearer'] },
    { path: 'kafka.sasl_username', label: 'SASL username', kind: 'identity', group: 'Kafka security' },
    { path: 'kafka.sasl_password', label: 'SASL password', kind: 'secret', group: 'Kafka security' },
    { path: 'kafka.sasl_password_secret', label: 'SASL password secret name', kind: 'secret_name', group: 'Kafka security' },
    { path: 'kafka.oauth_scope', label: 'Managed identity OAuth scope', kind: 'text', group: 'Kafka OAuth' },
    { path: 'kafka.oauth.mode', label: 'Kafka OAuth mode', kind: 'select', group: 'Kafka OAuth', options: ['client_credentials'] },
    { path: 'kafka.oauth.token_url', label: 'OAuth token endpoint URL', kind: 'url', group: 'Kafka OAuth' },
    { path: 'kafka.oauth.client_id', label: 'OAuth client ID', kind: 'text', group: 'Kafka OAuth' },
    { path: 'kafka.oauth.client_secret', label: 'OAuth client secret', kind: 'secret', group: 'Kafka OAuth' },
    { path: 'kafka.oauth.client_secret_ref', label: 'OAuth client secret name', kind: 'secret_name', group: 'Kafka OAuth' },
    { path: 'kafka.oauth.scope', label: 'OAuth token scope', kind: 'text', group: 'Kafka OAuth' },
    { path: 'kafka.oauth.authentication_method', label: 'OAuth token authentication method', kind: 'select', group: 'Kafka OAuth', options: ['', 'client_secret_basic', 'client_secret_post', 'kafka_3_3_1_basic'] },
    { path: 'kafka.tls.min_version', label: 'Kafka minimum TLS version', kind: 'select', group: 'Kafka TLS', options: ['1.2', '1.3'], defaultValue: '1.2' },
    { path: 'kafka.tls.max_version', label: 'Kafka maximum TLS version', kind: 'select', group: 'Kafka TLS', options: ['1.2', '1.3'], defaultValue: '1.3' },
    { path: 'kafka.tls.insecure_skip_verify', label: 'Skip Kafka TLS certificate verification', kind: 'bool', group: 'Kafka TLS' },
    { path: 'kafka.tls.client_cert_file', label: 'Kafka client certificate file', kind: 'text', group: 'Kafka TLS' },
    { path: 'kafka.tls.client_key_file', label: 'Kafka client private key file', kind: 'text', group: 'Kafka TLS' },
    { path: 'kafka.tls.ca_cert_file', label: 'Kafka CA certificate file', kind: 'text', group: 'Kafka TLS' },
    { path: 'kafka.serialization', label: 'Record value serialization', kind: 'select', group: 'Kafka schema registry', options: ['', 'raw', 'json_schema', 'avro'] },
    { path: 'kafka.schema_registry_url', label: 'Schema Registry URL', kind: 'url', group: 'Kafka schema registry' },
    { path: 'kafka.subject', label: 'Schema Registry subject', kind: 'text', group: 'Kafka schema registry' },
    { path: 'kafka.schema', label: 'Inline schema definition', kind: 'textarea', group: 'Kafka schema registry' },
    { path: 'kafka.schema_id', label: 'Static schema ID', kind: 'number', group: 'Kafka schema registry' },
    { path: 'kafka.properties', label: 'Additional Kafka client properties', kind: 'map', group: 'Kafka', credentialKeys: 'setting' },
    { path: 'kafka.mock', label: 'Use in-memory mock Kafka broker', kind: 'bool', group: 'Kafka' },
  ],
  jms: [
    { path: 'jms.broker_url', label: 'JMS broker URL', kind: 'url', group: 'JMS' },
    { path: 'jms.message_vpn', label: 'Solace message VPN', kind: 'text', group: 'JMS', help: JMS_MESSAGE_VPN_HELP, shownWhen: jmsProviderIs('solace') },
    { path: 'jms.username', label: 'JMS broker username', kind: 'identity', group: 'JMS' },
    { path: 'jms.password', label: 'JMS broker password', kind: 'secret', group: 'JMS' },
    { path: 'jms.client_id', label: 'JMS durable client ID', kind: 'text', group: 'JMS' },
    { path: 'jms.destination', label: 'Default JMS destination', kind: 'text', group: 'JMS' },
    { path: 'jms.destination_type', label: 'JMS destination type', kind: 'select', group: 'JMS', options: ['queue', 'topic'], defaultValue: 'queue' },
    { path: 'jms.subscription', label: 'Topic subscription name', kind: 'text', group: 'JMS' },
    { path: 'jms.reply_to', label: 'Default JMSReplyTo destination', kind: 'text', group: 'JMS' },
    { path: 'jms.acknowledgement', label: 'Session acknowledgement mode', kind: 'select', group: 'JMS', options: ['auto', 'dups_ok', 'client', 'transacted'], defaultValue: 'auto' },
    { path: 'jms.delivery_mode', label: 'Message delivery mode', kind: 'select', group: 'JMS', options: ['persistent', 'non_persistent'], defaultValue: 'persistent' },
    { path: 'jms.timeout_ms', label: 'JMS operation timeout', kind: 'number', group: 'JMS', defaultValue: 5000 },
    { path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' },
    { path: 'jms.tls.ca_cert_secret', label: 'JMS CA certificate secret', kind: 'secret_name', group: 'JMS TLS' },
    { path: 'jms.tls.trust_store_ref', label: 'JMS trust store reference', kind: 'text', group: 'JMS TLS' },
    { path: 'jms.tls.insecure_skip_verify', label: 'Skip JMS TLS certificate verification', kind: 'bool', group: 'JMS TLS' },
    { path: 'jms.mock', label: 'Use in-memory mock JMS broker', kind: 'bool', group: 'JMS' },
  ],
  eventhubs: [
    { path: 'eventhubs.namespace', label: 'Event Hubs namespace', kind: 'text', group: 'Event Hubs' },
    { path: 'eventhubs.event_hub', label: 'Event Hub name', kind: 'text', group: 'Event Hubs' },
    { path: 'eventhubs.auth_type', label: 'Event Hubs authentication mode', kind: 'select', group: 'Event Hubs', options: ['connection_string', 'aad'] },
    { path: 'eventhubs.connection_string', label: 'Event Hubs SAS connection string', kind: 'secret', group: 'Event Hubs' },
    { path: 'eventhubs.connection_string_secret', label: 'Connection string secret name', kind: 'secret_name', group: 'Event Hubs' },
    { path: 'eventhubs.consumer_group', label: 'Event Hubs consumer group', kind: 'text', group: 'Event Hubs', defaultValue: '$Default' },
    { path: 'eventhubs.consumer_mode', label: 'Consumer execution mode', kind: 'select', group: 'Event Hubs', options: ['observer', 'processor', 'exclusive'], defaultValue: 'observer' },
    { path: 'eventhubs.checkpoint_container_url', label: 'Checkpoint Blob container URL', kind: 'url', group: 'Event Hubs', shownWhen: eventHubsModeIs('processor') },
    { path: 'eventhubs.processor_max_partitions', label: 'Maximum processor partitions', kind: 'number', group: 'Event Hubs', defaultValue: 32, shownWhen: eventHubsModeIs('processor') },
    { path: 'eventhubs.owner_level', label: 'Exclusive consumer owner level', kind: 'number', group: 'Event Hubs', shownWhen: eventHubsModeIs('exclusive') },
    // Partition-tail settings are processor-only (catalog_eventhubs_validation.go).
    { path: 'eventhubs.observe_partition_tail', label: 'Observe partition tail lag', kind: 'bool', group: 'Event Hubs', shownWhen: eventHubsModeIs('processor') },
    { path: 'eventhubs.tail_poll_interval_ms', label: 'Partition tail poll interval', kind: 'number', group: 'Event Hubs', defaultValue: 10000, shownWhen: eventHubsModeIs('processor') },
    { path: 'eventhubs.partition_key', label: 'Default partition routing key', kind: 'text', group: 'Event Hubs' },
    { path: 'eventhubs.partition_id', label: 'Default explicit partition ID', kind: 'text', group: 'Event Hubs' },
    { path: 'eventhubs.start_position', label: 'Observer start position', kind: 'select', group: 'Event Hubs', options: ['latest', 'earliest'], defaultValue: 'latest' },
    { path: 'eventhubs.timeout_ms', label: 'Event Hubs operation timeout', kind: 'number', group: 'Event Hubs', defaultValue: 5000 },
    { path: 'eventhubs.mock', label: 'Use in-memory mock Event Hub', kind: 'bool', group: 'Event Hubs' },
  ],
  grpc: [
    { path: 'grpc.proto_files', label: 'Protobuf descriptor files', kind: 'list', group: 'gRPC' },
    { path: 'grpc.use_reflection', label: 'Use gRPC server reflection', kind: 'bool', group: 'gRPC', defaultValue: false },
    { path: 'grpc.plain_text', label: 'Use plaintext h2c connection', kind: 'bool', group: 'gRPC' },
    { path: 'grpc.max_recv_msg_size', label: 'Maximum receive message size', kind: 'number', group: 'gRPC', defaultValue: 8388608 },
    { path: 'grpc.timeout_ms', label: 'Default RPC timeout', kind: 'number', group: 'gRPC', defaultValue: 30000 },
    { path: 'grpc.metadata', label: 'Default gRPC metadata', kind: 'map', group: 'gRPC', credentialKeys: 'header' },
    { path: 'grpc.authority', label: 'HTTP/2 :authority override', kind: 'text', group: 'gRPC' },
  ],
  database: [
    { path: 'database.driver', label: 'Database driver', kind: 'select', group: 'Database', options: ['sqlite', 'postgres'] },
    { path: 'database.dsn', label: 'Database connection string (DSN)', kind: 'secret', group: 'Database' },
    { path: 'database.dsn_secret', label: 'DSN project secret name', kind: 'secret_name', group: 'Database' },
    { path: 'database.max_open_conns', label: 'Maximum open database connections', kind: 'number', group: 'Database' },
    { path: 'database.max_idle_conns', label: 'Maximum idle database connections', kind: 'number', group: 'Database' },
    { path: 'database.conn_max_lifetime_ms', label: 'Connection maximum lifetime', kind: 'number', group: 'Database' },
    { path: 'database.query_timeout_ms', label: 'Query execution timeout', kind: 'number', group: 'Database', defaultValue: 30000 },
    { path: 'database.max_rows', label: 'Maximum rows fetched per query', kind: 'number', group: 'Database', defaultValue: 100 },
    { path: 'database.read_only', label: 'Read-only session mode', kind: 'bool', group: 'Database' },
    { path: 'database.rollback_on_teardown', label: 'Rollback uncommitted transactions on teardown', kind: 'bool', group: 'Database' },
  ],
  network: [
    { path: 'network.subprotocol', label: 'Network subprotocol', kind: 'select', group: 'Network', options: ['dns', 'tcp', 'udp', 'winsock', 'ftp', 'smtp', 'pop3', 'imap', 'ldap'] },
    { path: 'network.host', label: 'Target host', kind: 'text', group: 'Network' },
    { path: 'network.port', label: 'Target port', kind: 'number', group: 'Network' },
    { path: 'network.address', label: 'Target host:port address', kind: 'url', group: 'Network' },
    { path: 'network.timeout_ms', label: 'Network operation timeout', kind: 'number', group: 'Network', defaultValue: 30000 },
    { path: 'network.tls', label: 'Enable TLS encryption', kind: 'bool', group: 'Network' },
    { path: 'network.username', label: 'Network username or bind DN', kind: 'identity', group: 'Network' },
    { path: 'network.password', label: 'Network password', kind: 'secret', group: 'Network' },
    { path: 'network.from', label: 'SMTP sender address', kind: 'text', group: 'Network', shownWhen: networkSubprotocolIs('smtp') },
    { path: 'network.to', label: 'SMTP recipient addresses', kind: 'list', group: 'Network', shownWhen: networkSubprotocolIs('smtp') },
    { path: 'network.base_dn', label: 'LDAP base DN', kind: 'text', group: 'Network' },
  ],
  appium: [
    { path: 'appium.server_url', label: 'Appium WebDriver server URL', kind: 'url', group: 'Appium' },
    { path: 'appium.provider.name', label: 'Device provider', kind: 'select', group: 'Appium', options: ['generic', 'local', 'browserstack', 'kobiton'], defaultValue: 'generic' },
    { path: 'appium.provider.options', label: 'Device cloud options', kind: 'capabilities', group: 'Appium', credentialKeys: 'capability' },
    { path: 'appium.devices', label: 'Devices', kind: 'devices', group: 'Appium' },
    { path: 'appium.app.ref', label: 'App reference', kind: 'url', group: 'Appium' },
    { path: 'appium.app.id', label: 'App ID', kind: 'text', group: 'Appium' },
    { path: 'appium.app.version', label: 'App version', kind: 'text', group: 'Appium' },
    { path: 'appium.app.build', label: 'App build', kind: 'text', group: 'Appium' },
    { path: 'appium.timing.settle', label: 'Step timing', kind: 'select', group: 'Appium', options: ['auto', 'stable', 'none'], defaultValue: 'auto' },
    { path: 'appium.timing.stable_ms', label: 'Stable screen window', kind: 'number', group: 'Appium', defaultValue: 500 },
    { path: 'appium.timing.probe', label: 'Stable screen probe', kind: 'select', group: 'Appium', options: ['source', 'screenshot'], defaultValue: 'source' },
    { path: 'appium.timing.hub_correction', label: 'Subtract server round trip', kind: 'bool', group: 'Appium', defaultValue: true },
    { path: 'appium.metrics.enabled', label: 'Sample device metrics', kind: 'bool', group: 'Appium' },
    { path: 'appium.metrics.interval_ms', label: 'Device metrics interval', kind: 'number', group: 'Appium', defaultValue: 5000 },
    { path: 'appium.evidence.relaunch_after_crash', label: 'Relaunch after a crash', kind: 'bool', group: 'Appium', defaultValue: true },
    { path: 'appium.evidence.video', label: 'Record the device screen', kind: 'bool', group: 'Appium', defaultValue: false },
    { path: 'appium.evidence.video_segment_seconds', label: 'Video segment length', kind: 'number', group: 'Appium', defaultValue: 120 },
    { path: 'appium.evidence.device_log', label: 'Keep the device log', kind: 'bool', group: 'Appium', defaultValue: false },
    { path: 'appium.capabilities', label: 'Desired device capabilities', kind: 'capabilities', group: 'Appium', credentialKeys: 'capability' },
    { path: 'appium.session_timeout_ms', label: 'Session provisioning timeout', kind: 'number', group: 'Appium', defaultValue: 180000 },
    { path: 'appium.element_timeout_ms', label: 'Element wait timeout', kind: 'number', group: 'Appium', defaultValue: 15000 },
  ],
  java_http: [
    { path: 'java_http.codec', label: 'Java payload codec', kind: 'select', group: 'Java over HTTP', options: ['java_serialized_object_base64'], defaultValue: 'java_serialized_object_base64' },
    { path: 'java_http.helper_mode', label: 'Java serializer helper mode', kind: 'select', group: 'Java over HTTP', options: ['', 'embedded'], defaultValue: 'embedded' },
    { path: 'java_http.content_type', label: 'Default Content-Type header', kind: 'text', group: 'Java over HTTP', defaultValue: 'application/x-java-serialized-object' },
    { path: 'java_http.accept', label: 'Default Accept header', kind: 'text', group: 'Java over HTTP' },
    { path: 'java_http.body_encoding', label: 'Request body encoding', kind: 'select', group: 'Java over HTTP', options: ['base64'], defaultValue: 'base64' },
    { path: 'java_http.object_schema', label: 'Java object class or schema', kind: 'select', group: 'Java over HTTP', options: [''] },
    {
      path: 'java_http.request_mapping',
      label: 'Request field mapping',
      kind: 'map',
      group: 'Java over HTTP',
      removeOnlyNote: 'Embedded Java over HTTP does not support request mapping, so no entry can be added or edited here. You can remove an entry the script or a scenario default supplies.',
    },
    { path: 'java_http.response_mapping', label: 'Response field mapping', kind: 'map', group: 'Java over HTTP' },
    { path: 'java_http.extractor_type', label: 'Default response extractor type', kind: 'select', group: 'Java over HTTP', options: [''] },
    { path: 'java_http.preserve_binary_result', label: 'Preserve binary response payload', kind: 'bool', group: 'Java over HTTP' },
  ],
  websocket: [
    { path: 'websocket.callback_interval_ms', label: 'Callback dispatch interval', kind: 'number', group: 'WebSocket', defaultValue: 500 },
    { path: 'websocket.read_timeout_ms', label: 'WebSocket read timeout', kind: 'number', group: 'WebSocket', defaultValue: 30000 },
    { path: 'websocket.write_timeout_ms', label: 'WebSocket write timeout', kind: 'number', group: 'WebSocket', defaultValue: 10000 },
    { path: 'websocket.max_message_size', label: 'Maximum WebSocket message size', kind: 'number', group: 'WebSocket', defaultValue: 1048576 },
    { path: 'websocket.subprotocol', label: 'WebSocket subprotocol', kind: 'text', group: 'WebSocket' },
    { path: 'websocket.origin', label: 'WebSocket Origin header', kind: 'text', group: 'WebSocket' },
    { path: 'websocket.compression', label: 'Enable per-message deflate compression', kind: 'bool', group: 'WebSocket' },
    // The adapter reconnects when no layer sets the value (pkg/protocol/websocket).
    { path: 'websocket.reconnect', label: 'Reconnect on unexpected close', kind: 'bool', group: 'WebSocket', defaultValue: true },
  ],
  java_vuser: [
    // Unset or 0 sets no startup limit (pkg/protocol/java_vuser); actions get 30 s.
    { path: 'java_vuser.startup_timeout_ms', label: 'JVM startup timeout', kind: 'number', group: 'Java VUser', help: 'Unset or 0 sets no startup limit.' },
    { path: 'java_vuser.action_timeout_ms', label: 'Java action timeout', kind: 'number', group: 'Java VUser', defaultValue: 30000 },
    { path: 'java_vuser.param_left_brace', label: 'Parameter left delimiter', kind: 'text', group: 'Java VUser', defaultValue: '{', maxLength: 8 },
    { path: 'java_vuser.param_right_brace', label: 'Parameter right delimiter', kind: 'text', group: 'Java VUser', defaultValue: '}', maxLength: 8 },
  ],
  browser: [
    { path: 'browser.locale', label: 'Browser locale', kind: 'text', group: 'Browser identity' },
    { path: 'browser.timezone', label: 'Browser timezone', kind: 'text', group: 'Browser identity' },
    { path: 'browser.storage_state', label: 'Pre-authenticated storage state secret', kind: 'secret', group: 'Browser session' },
    { path: 'browser.http_credentials.username', label: 'Browser HTTP auth username', kind: 'identity', group: 'Browser HTTP credentials' },
    { path: 'browser.http_credentials.password', label: 'Browser HTTP auth password', kind: 'secret', group: 'Browser HTTP credentials' },
    { path: 'browser.http_credentials.origin', label: 'Browser HTTP auth origin', kind: 'text', group: 'Browser HTTP credentials' },
    { path: 'browser.http_credentials.send', label: 'Browser HTTP auth send mode', kind: 'select', group: 'Browser HTTP credentials', options: ['', 'unauthorized', 'always'] },
    { path: 'browser.proxy.server', label: 'Browser proxy server URL', kind: 'url', group: 'Browser proxy' },
    { path: 'browser.proxy.bypass', label: 'Browser proxy bypass list', kind: 'text', group: 'Browser proxy' },
    { path: 'browser.proxy.username', label: 'Browser proxy username', kind: 'identity', group: 'Browser proxy' },
    { path: 'browser.proxy.password', label: 'Browser proxy password', kind: 'secret', group: 'Browser proxy' },
    { path: 'browser.traceparent', label: 'Inject browser W3C traceparent', kind: 'bool', group: 'Observability', defaultValue: false },
    { path: 'browser.experience_canary', label: 'Enable experience canary diagnostics', kind: 'bool', group: 'Browser diagnostics', defaultValue: false },
    { path: 'browser.ept_calibration', label: 'Enable Salesforce EPT calibration', kind: 'bool', group: 'Browser diagnostics', defaultValue: false },
    { path: 'browser.har_capture', label: 'HAR network capture mode', kind: 'select', group: 'Browser diagnostics', options: ['off', 'on_error', 'on_sla_breach', 'manual', 'always'], defaultValue: 'off' },
    { path: 'browser.har_sla_threshold_ms', label: 'HAR SLA breach threshold', kind: 'number', group: 'Browser diagnostics' },
  ],
}

/**
 * A catalog clear_only setting (validation refuses any value it holds) is
 * unsupported, and as a map remove-only: the flags come from the catalog so a
 * new clear_only row needs no hand-written flag here.
 */
function withCatalogClearOnly(spec: ProtocolOverrideFieldSpec): ProtocolOverrideFieldSpec {
  if (!runtimeConfigField(spec.path)?.clear_only) return spec
  return { ...spec, unsupported: true, ...(spec.kind === 'map' ? { removeOnly: true } : {}) }
}

function withCatalogFlags(rows: Readonly<Record<ProtocolOverrideSpecSection, readonly ProtocolOverrideFieldSpec[]>>): Record<ProtocolOverrideSpecSection, readonly ProtocolOverrideFieldSpec[]> {
  const specs = {} as Record<ProtocolOverrideSpecSection, readonly ProtocolOverrideFieldSpec[]>
  for (const section of Object.keys(rows) as ProtocolOverrideSpecSection[]) specs[section] = rows[section].map(withCatalogClearOnly)
  return specs
}

export const PROTOCOL_OVERRIDE_FIELD_SPECS: Readonly<Record<ProtocolOverrideSpecSection, readonly ProtocolOverrideFieldSpec[]>> = withCatalogFlags(PROTOCOL_OVERRIDE_FIELD_ROWS)

/**
 * Scenario-scoped browser settings the scenario editor leaves to the script,
 * each with the words its note uses: geolocation is one coordinate (latitude
 * and longitude apply together), and client certificates and observer
 * sessions are lists of files and identities. A group override of one is
 * still listed with its reset action.
 */
export const SCENARIO_BROWSER_SCRIPT_ONLY: ReadonlyArray<{ prefix: string; label: string }> = [
  { prefix: 'browser.geolocation', label: 'geolocation' },
  { prefix: 'browser.client_certificates', label: 'client certificates' },
  { prefix: 'browser.session', label: 'observer sessions' },
]

/** Option labels that read better than the stored value (`path:` is the "" choice, "Not set" otherwise). */
/**
 * Option labels only the override editor needs. Every other value takes the
 * Author view's label (PROTOCOL_RUNTIME_SELECT_OPTIONS), so one value reads
 * the same on both surfaces.
 */
export const PROTOCOL_OVERRIDE_OPTION_LABELS: Readonly<Record<string, string>> = {
  // Raw serialization stated explicitly; the "" choice is the raw-bytes default.
  'kafka.serialization:raw': 'Raw',
  // Embedded java_http refuses any value here: the only override is clearing one below.
  'java_http.object_schema:': 'Override with no value',
  'java_http.extractor_type:': 'Override with no value',
}

/** The tab label for each section. */
export const PROTOCOL_OVERRIDE_TAB_LABELS: Readonly<Record<ProtocolOverrideSpecSection, string>> = {
  kafka: 'Kafka',
  jms: 'JMS',
  eventhubs: 'Event Hubs',
  grpc: 'gRPC',
  database: 'Database',
  network: 'Network',
  appium: 'Appium',
  java_http: 'Java over HTTP',
  websocket: 'WebSocket',
  java_vuser: 'Java VUser',
  // The Playwright sub-section's name, which no field label starts with: the
  // browser fields keep "Browser" in front, beside the HTTP proxy and auth.
  browser: 'Browser (Playwright)',
}

/**
 * What the eventhubs Kafka profile fills in for fields no layer sets, before
 * connecting (pkg/protocol/kafka/kafka.go): SASL_SSL + PLAIN, and the literal
 * username "$ConnectionString" while the mechanism is PLAIN. Author
 * (KafkaRuntimeSection) and the override editor both show these; the parity
 * test pins them against kafka.go.
 */
export const KAFKA_EVENTHUBS_PROFILE_DEFAULTS = {
  security_protocol: 'sasl_ssl',
  sasl_mechanism: 'plain',
  sasl_username: '$ConnectionString',
  // kafka.EventHubsProfileMaxMessageBytes: plain Kafka leaves the client maximum.
  max_message_bytes: 1048576,
} as const

/**
 * Whether a kafka.profile value selects Azure Event Hubs. The validator
 * (pkg/dsl/catalog_kafka_validation.go) and the engine (kafka.go) trim and
 * lowercase the profile first, so " EventHubs" is the eventhubs profile too.
 */
export function isKafkaEventHubsProfile(profile: unknown): boolean {
  return typeof profile === 'string' && profile.trim().toLowerCase() === 'eventhubs'
}

/**
 * The profile-dependent default the engine applies at `path` when no layer
 * sets it, given the effective values (`effectiveAt`, resolved by the host
 * through the shared runtime resolver). undefined means the spec's static
 * defaultValue applies.
 */
export function protocolOverrideProfileDefault(path: string, effectiveAt: (path: string) => unknown): string | number | undefined {
  if (!isKafkaEventHubsProfile(effectiveAt('kafka.profile'))) return undefined
  switch (path) {
    case 'kafka.security_protocol':
      return KAFKA_EVENTHUBS_PROFILE_DEFAULTS.security_protocol
    case 'kafka.sasl_mechanism':
      return KAFKA_EVENTHUBS_PROFILE_DEFAULTS.sasl_mechanism
    case 'kafka.max_message_bytes':
      return KAFKA_EVENTHUBS_PROFILE_DEFAULTS.max_message_bytes
    case 'kafka.sasl_username': {
      const mechanism = effectiveAt('kafka.sasl_mechanism')
      return mechanism === undefined || mechanism === null || mechanism === '' || mechanism === KAFKA_EVENTHUBS_PROFILE_DEFAULTS.sasl_mechanism
        ? KAFKA_EVENTHUBS_PROFILE_DEFAULTS.sasl_username
        : undefined
    }
    default:
      return undefined
  }
}

/**
 * Fields that apply only together (the lr.eval_string delimiters): setting
 * one pins its partner at its effective value, and resetting one resets both.
 */
export const PROTOCOL_OVERRIDE_PAIRED_PATHS: Readonly<Record<string, string>> = {
  'java_vuser.param_left_brace': 'java_vuser.param_right_brace',
  'java_vuser.param_right_brace': 'java_vuser.param_left_brace',
}

/** The catalog default of a spec path (undefined when the catalog states none). */
export function protocolOverrideSpecDefault(path: string): string | number | boolean | undefined {
  for (const specs of Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS)) {
    const spec = specs.find(candidate => candidate.path === path)
    if (spec) return spec.defaultValue
  }
  return undefined
}

/**
 * The two ways a script supplies one protocol credential: a value and a
 * project secret name. A layer that sets one half replaces the whole source,
 * so the other half from the layers below is cleared for the run
 * (pkg/api/runtime_credential_sources.go).
 */
export const PROTOCOL_OVERRIDE_CREDENTIAL_SOURCE_PAIRS: Readonly<Record<string, string>> = {
  'database.dsn': 'database.dsn_secret',
  'database.dsn_secret': 'database.dsn',
  'kafka.sasl_password': 'kafka.sasl_password_secret',
  'kafka.sasl_password_secret': 'kafka.sasl_password',
  'kafka.oauth.client_secret': 'kafka.oauth.client_secret_ref',
  'kafka.oauth.client_secret_ref': 'kafka.oauth.client_secret',
  'eventhubs.connection_string': 'eventhubs.connection_string_secret',
  'eventhubs.connection_string_secret': 'eventhubs.connection_string',
}

/**
 * Minimums only the validator states (pkg/dsl/catalog_eventhubs_validation.go:
 * a set tail poll interval is 10000-300000); 0 stays the explicit engine default.
 */
const VALIDATOR_ONLY_NUMBER_MINIMUMS: Readonly<Record<string, number>> = {
  'eventhubs.tail_poll_interval_ms': 10000,
}

/**
 * The accepted range of each number field, read from the generated catalog
 * (its max is the DSL jsonschema `maximum`; protocolOverrideFieldSpecs.parity.test.ts
 * keeps them in step) plus the validator-only minimums. Every number field is
 * a whole number no lower than 0; 0 is the explicit "engine default" for the
 * fields that have one.
 */
export const PROTOCOL_OVERRIDE_NUMBER_BOUNDS: Readonly<Record<string, { min?: number; max?: number }>> = Object.fromEntries(
  Object.values(PROTOCOL_OVERRIDE_FIELD_SPECS).flat()
    .filter(spec => spec.kind === 'number')
    .flatMap(spec => {
      const field = runtimeConfigField(spec.path)
      const min = VALIDATOR_ONLY_NUMBER_MINIMUMS[spec.path]
      const max = field?.max
      if (min === undefined && max === undefined) return []
      return [[spec.path, { ...(min !== undefined ? { min } : {}), ...(max !== undefined ? { max: field?.exclusive_max ? max - 1 : max } : {}) }]]
    }),
)
