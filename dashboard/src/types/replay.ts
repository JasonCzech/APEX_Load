import type { ClientMetrics } from './metrics'
import type { PartialRuntimeSettingsOverride, RedactionRule } from './runtimeSettings'
import type { BrowserConfig, HTTPActionVersion, ReplayPreflight, ScriptDefinition } from './scripts'
import type { JsonRequestBody, operations } from './generated/openapi'

/** Transport and view contracts for browser replay and script debugging. */
export interface BrowserReplayConsoleEntry {
  level?: string
  text?: string
  source?: string
  timestamp?: string
}

/**
 * Bounded HTTP transport trace (pkg/protocol HTTPNetworkTrace). The
 * request-level trace describes the final hop's connection; per-hop traces on
 * network entries cover earlier hops. List fields are always arrays on the
 * wire; cookie lists carry names only.
 */
export interface HTTPNetworkTrace {
  dns_resolved_ips?: string[]
  dns_coalesced?: boolean
  remote_addr?: string
  local_addr?: string
  /** true: pooled socket; false: fresh socket; absent: no connection observed. */
  connection_reused?: boolean
  was_idle?: boolean
  idle_time_ms?: number
  wait_100_continue_ms?: number
  got_100_continue?: boolean
  tls_version?: string
  tls_cipher_suite?: string
  tls_negotiated_proto?: string
  tls_server_name?: string
  tls_did_resume?: boolean
  tls_cert_subject?: string
  tls_cert_issuer?: string
  tls_cert_expiry?: string
  http_protocol?: string
  request_compression?: string
  content_encoding?: string
  transfer_encoding?: string[]
  encoded_body_bytes?: number
  decoded_body_bytes?: number
  cookies_sent_count?: number
  cookie_names_sent?: string[]
  set_cookies_received_count?: number
  set_cookie_names_received?: string[]
  cross_origin_redirect?: boolean
  stripped_redirect_headers?: string[]
}

export interface ReplayHARPhase {
  name: 'dns' | 'connect' | 'tls' | 'send' | 'request_wait' | 'response' | string
  start_ms?: number | null
  end_ms?: number | null
  unavailable_reason?: string
}

export interface ReplayHARBody {
  size_bytes?: number | null
  text?: string
  state: 'retained' | 'size_limit' | 'total_limit' | 'binary' | 'unavailable' | 'redacted' | string
  mime_type?: string
}

export interface ReplayHARExchange {
  id?: string
  started_at?: string
  phases?: ReplayHARPhase[] | null
  request_body?: ReplayHARBody | null
  response_body?: ReplayHARBody | null
}

export interface BrowserReplayNetworkEntry {
  /** Per-request browser evidence; carries the negotiated protocol when document evidence capture is on. */
  browser_evidence?: import('./browserResourceEvidence').BrowserResourceEvidenceV2 | null
  har?: ReplayHARExchange | null
  trace?: HTTPNetworkTrace | null
  failure_kind?: string
  url?: string
  method?: string
  status_code?: number
  resource_type?: string
  duration_ms?: number
  bytes_received?: number
  request_headers?: Record<string, string>
  request_body?: string
  request_body_encoding?: string
  request_body_truncated?: boolean
  response_headers?: Record<string, string>
}


export interface BrowserReplayDomSummary {
  title?: string
  ready_state?: string
  visible_text?: string[]
}

export interface ReplayHAROptions {
 bodies: 'none' | 'request' | 'response' | 'both'
 redirects: boolean
 timings: boolean
 max_body_bytes: number
 max_total_body_bytes: number
}
export interface ReplayRuntimeProfile {
 har_options?: ReplayHAROptions
 network_trace?: boolean
  name?: string
  capture_mode?: string
  log_level?: string
  ignore_think_time?: boolean
  browser_engine?: string
  device_profile?: string
  headless?: boolean
  failure_policy?: string
  experience_canary?: boolean
  har_capture_policy?: string
}

export interface ReplayArtifactManifest {
  replay_id?: string
  script_hash?: string
  script_revision?: string
  created_at?: string
  runtime_profile?: ReplayRuntimeProfile
  data_sources?: string[]
  seed_variables?: string[]
  screenshots?: number
  network_entries?: number
  console_entries?: number
  snapshots?: number
  html_captured?: boolean
  browser_evidence?: boolean
  protocol_artifacts?: Record<string, number>
}

export interface ProtocolEvidence {
  /** Concurrent request extraction evidence did not fit or could not be retained. */
  concurrent_group_extractions_omitted?: boolean
  /** Number omitted when the bounded debugger capture could count them. */
  concurrent_group_extractions_omitted_count?: number
  response_content_state?: 'complete' | 'collection_window' | 'unavailable'
  response_content_basis?: 'decoded' | 'identity'
  response_content_source?: 'wire' | 'cache'
  http_version_policy?: HTTPActionVersion
  http_version_negotiated?: '1.1' | '2' | '3'
  /** Failed HTTP/3 request: whether it may have reached the target. */
  http3_failure_certainty?: 'not_sent' | 'possibly_sent' | 'rejected_unprocessed'
  /** HTTP/3 version receipt (evidence version 2). */
  http_version_selection_reason?: string
  /** auto+h3: how a hop that tried QUIC ended up on TCP, or none. */
  http_version_fallback?: 'none' | 'quic_connect_failed' | 'h3_version_fallback' | 'misdirected_request'
  quic_attempted?: boolean
  quic_connection?: 'new' | 'reused' | 'shared_pending' | 'dial_failed'
  quic_error_class?: string
  attempt_count?: number
  tls_in_transport_handshake?: boolean
  tls_resumed?: boolean
  ttfb_boundary?: 'first_byte' | 'headers'
  timing_availability?: Record<string, string>
  http_version_source?: 'wire' | 'cache'
  alt_svc_h3_advertised?: boolean
  network_trace?: HTTPNetworkTrace
  protocol?: string
  operation?: string
  target?: string
  status?: string
  timings?: Record<string, unknown>
  messages?: Record<string, unknown>
  metadata?: Record<string, unknown>
  rows?: Record<string, unknown>
  records?: Record<string, unknown>
  transcript?: unknown[]
  [key: string]: unknown
}

export interface ReplayDiagnosis {
  category: string
  severity: string
  cause: string
  evidence?: string
  action?: string
  signals?: string[]
  frame_context?: string
  suggested_locator?: string
  /** Set when this failure follows the run's first failure (a session-loss signal). */
  follows_failure_event_id?: string
  /** The first failure's action name. */
  follows_failure_action?: string
  /** aura_invalid_session | http_401 | http_403 | unresolved_variable */
  follows_reason?: string
  /** Names of {{var.NAME}} tokens still present in the request. */
  unresolved_variables?: string[]
}

export interface ReplayRepairSuggestion {
  id: string
  title: string
  description: string
  draft_patch_type: string
  action?: string
  confidence?: number
  fields?: Record<string, string>
}

export interface ReplayDiagnosisSummary {
  failure_count: number
  categories?: Record<string, number>
  first_failure_event_id?: string
  first_failure_action?: string
  first_failure_cause?: string
  /** Failures linked to the first failure (they follow it). */
  following_failure_count?: number
}

export interface BrowserReplaySnapshot {
  resources?: import('./scripts').ScriptResourceSnapshot[]
  omitted_resources?: number
  response_body_state?: 'captured' | 'partial' | 'empty' | 'redacted' | 'not_captured' | 'expired'
  request_method?: string
  request_url?: string
  request_headers?: Record<string, string>
  request_headers_omitted?: boolean
  request_wire_headers_unavailable?: boolean
  request_body?: string
  response_status?: number
  response_headers?: Record<string, string>
  response_body?: string
  page_url?: string
  page_title?: string
  html?: string
  screenshot_base64?: string
  screenshot_omitted?: boolean
  console_entries?: BrowserReplayConsoleEntry[]
  network_entries?: BrowserReplayNetworkEntry[]
  dom_summary?: BrowserReplayDomSummary
  client_metrics?: ClientMetrics
}

export interface StreamedReplayChild {
  action_name: string
  success: boolean
  error_message?: string
  extractions?: Record<string, string>
  extractions_omitted_count?: number
  unapplied_extractions?: Record<string, string>
  unapplied_extractions_omitted_count?: number
  credential_classification_error?: string
}

export interface BrowserReplayEvent {
  event_id?: string
  action_index?: number
  event_index?: number
  phase: string
  action_name: string
  action_type: string
  source_profile?: string
  source_step_id?: string
  source_step_index?: number
  source_action?: string
  source_action_name?: string
  source_transaction?: string
  method?: string
  target: string
  selector?: string
  value?: string
  headers?: Record<string, string>
  body?: string
  status_code?: number
  success: boolean
  error_message?: string
  started_at: string
  completed_at: string
  duration_ms: number
  extractions?: Record<string, string>
  unapplied_extractions?: Record<string, string>
  unapplied_extractions_omitted_count?: number
  streamed_children?: StreamedReplayChild[]
  streamed_children_omitted_count?: number
  protocol_evidence_omitted_count?: number
  credential_classification_error?: string
  page_url?: string
  page_title?: string
  html?: string
  screenshot_base64?: string
  screenshot_omitted?: boolean
  console_entries?: BrowserReplayConsoleEntry[]
  network_entries?: BrowserReplayNetworkEntry[]
  dom_summary?: BrowserReplayDomSummary
  client_metrics?: ClientMetrics
  response_body_state?: string
  snapshot?: BrowserReplaySnapshot
  protocol_evidence?: ProtocolEvidence
  diagnosis?: ReplayDiagnosis
  repair_suggestions?: ReplayRepairSuggestion[]
  // Sub-request / sub-step identity for leaves of a container action
	// (http_sequence / control_if / control_switch / control_loop). Absent for a plain action.
  parent_action_name?: string
  request_index?: number
  request_count?: number
  leaf_ordinal?: number
  step_path?: string[]
  iteration?: number
  iteration_path?: number[]
  vuser_id?: number
  run_iteration?: number
}

export interface BrowserReplayReport {
  /** Bounded capture failures; absence does not establish native capture coverage. */
  native_har_capture_omissions?: Record<string, number>
  runtime_evidence_unavailable?: boolean
  dropped_event_count?: number
  truncated_event_evidence_count?: number
  stopped?: boolean
  replay_session_id?: string
  script_hash?: string
  script_revision?: string
  runtime_profile?: ReplayRuntimeProfile
  artifact_manifest?: ReplayArtifactManifest
  diagnosis_summary?: ReplayDiagnosisSummary
  repair_suggestions?: ReplayRepairSuggestion[]
  group: string
  protocol: string
  started_at: string
  completed_at: string
  success: boolean
  error?: string
  events: BrowserReplayEvent[]
  final_variables?: Record<string, string>
}

export interface BrowserReplaySession {
  /** The value {{run.id}} takes in this session. */
  run_id?: string
  /** Whether the session carries on after a failed action. */
  continue_on_error?: boolean
  runtime_evidence_unavailable?: boolean
  dropped_event_count?: number
  id: string
  mode?: string
  script_id?: string
  project_id?: string
  status: 'queued' | 'running' | 'paused' | 'completed' | 'failed' | 'stopped'
  group: string
  protocol: string
  runtime_profile?: ReplayRuntimeProfile
  preflight?: ReplayPreflight
  started_at?: string
  completed_at?: string
  current_event_index: number
  current_event?: BrowserReplayEvent
  events?: BrowserReplayEvent[]
  report?: BrowserReplayReport
  error?: string
}

export interface LiveTableSandboxSeed {
  alias: string
  profile?: 'native_queue' | 'vts_columns'
  columns: string[]
  rows: Array<{ values: Record<string, string> }>
  /** Acquires a row before each iteration: manual, next, pop or lease. */
  strategy?: 'manual' | 'next' | 'pop' | 'lease'
  empty_policy?: 'error' | 'skip' | 'wait'
  wait_ms?: number
}

export interface BrowserReplayStartRequest {
  live_table_seeds?: LiveTableSandboxSeed[]
  group_name?: string
  project_id?: string
  replay_session_id?: string
  variables?: Record<string, string>
  redaction_rules?: RedactionRule[]
  start_paused?: boolean
  breakpoints?: number[]
  browser?: BrowserConfig
  ignore_think_time?: boolean
  /** The value of {{run.id}} in the session; omitted uses "debug-<session id>". */
  run_id?: string
  /** What follows a failed action; omitted does what a test run of the script would. */
  continue_on_error?: boolean
  /** The debugger's session runtime overrides, applied to an execution-only
   * copy of the script as on the debug start; `browser` wins where both set a value. */
  runtime_overrides?: PartialRuntimeSettingsOverride
  /** Record a native HAR of the replay (opt-in; recording runs under the
   * HAR size and memory limits). Otherwise the replay serves the native HAR
   * its script's own capture policy recorded, if any, or else the synthetic
   * HAR built from the report's network entries. */
  record_har?: boolean
  script?: ScriptDefinition
}

export interface BrowserReplayStartResponse {
  script_id: string
  replay_session_id: string
  session: BrowserReplaySession
  preflight?: ReplayPreflight
  warnings?: string[]
}

export interface BrowserReplaySessionResponse {
  session: BrowserReplaySession
  preflight?: ReplayPreflight
  warnings?: string[]
}

export type ScriptDebugLogLevel = 'error' | 'warn' | 'info' | 'debug' | 'trace'

export interface ScriptDebugBreakpoint {
  disabled?: boolean
  hit_count?: number
  iteration?: number
  once?: boolean
  phase: 'init' | 'action' | 'teardown' | string
  action_index: number
  // Optional sub-request / sub-step targeting within a container action. Absent
  // = whole-action breakpoint (stops once at the first executed leaf).
  request_index?: number
  step_path?: string[]
}

export interface ScriptDebugLogEntry {
  id: string
  seq?: number
  timestamp: string
  level: ScriptDebugLogLevel
  category: string
  message: string
  raw?: string
  phase?: string
  action_index?: number
  action_name?: string
  /** Replay event this line reports; set only on the per-event result line. */
  event_index?: number
  vuser_id?: number
  run_iteration?: number
}

export interface ScriptDebugAction {
  event_id?: string
  phase: string
  action_index: number
  event_index: number
  action_name: string
  action_type: string
  method?: string
  target?: string
  selector?: string
  source_step_id?: string
  // Sub-request / sub-step identity when paused inside a container action.
  parent_action_name?: string
  request_index?: number
  request_count?: number
  leaf_ordinal?: number
  step_path?: string[]
  iteration?: number
  iteration_path?: number[]
  vuser_id?: number
  run_iteration?: number
}

// ConditionEvidence captures the evaluated operands and outcome of a control_if,
// control_switch, or control_loop predicate so the debugger can explain routing.
export interface ConditionEvidence {
  expr?: string
  left?: string
  op?: string
  right?: string
  result: boolean
  branch?: string
}

// Step modes accepted by POST /script-debug/sessions/{id}/step.
export type ScriptDebugStepMode = 'into' | 'over' | 'loop_end'

export type DebugRuntimeUnavailableReason = 'boundary_held' | 'not_paused' | 'pause_pending' | 'snapshot_unavailable' | 'context_canceled' | 'integrity_fence_lost' | 'runtime_evidence_unavailable' | 'session_terminal' | 'session_retired' | 'revision_exhausted'

export interface ReplayRuntimeSnapshot {
  state: 'complete' | 'bounded' | 'unavailable'
  boundary: 'before_action' | 'after_action'
  location: ScriptDebugAction
  variables: Array<{ name: string; value_state: 'assigned' | 'redacted' | 'omitted'; value?: string }>
  parameters: Array<{ name: string; state: 'not_evaluated' | 'prepared' | 'observed' | 'exhausted' | 'unavailable'; update_policy: 'once' | 'each_iteration' | 'each_occurrence' | 'unavailable'; value_state: 'observed' | 'assigned' | 'redacted' | 'omitted'; value?: string; observed_event_id?: string }>
  rows: Array<{ kind: 'datasource' | 'parameter' | 'foreach'; source: string; name: string; row_ordinal?: number; selection: 'sequential' | 'random' | 'unique' | 'pop' | 'same_line' | 'foreach' | 'fixed' | 'unavailable'; state: 'selected' | 'exhausted' | 'unavailable'; observed_event_id?: string }>
  frames: Array<{ kind: 'phase' | 'http_sequence' | 'control_if' | 'control_switch' | 'control_loop' | 'foreach' | 'parallel' | 'parallel_branch'; phase: 'init' | 'action' | 'teardown'; action_index: number; step_path?: string[]; iteration_path?: number[]; branch_index?: number }>
  omissions: { variables: number; parameters: number; rows: number; frames: number; values: number }
  runtime_evidence_unavailable?: boolean
  unavailable_reason?: 'publication_unavailable' | 'work_limit'
}

export interface ScriptDebugRuntimeState {
  version: 1
  kind: 'full'
  session_id: string
  session_incarnation: string
  state_revision: string
  state: 'paused' | 'unavailable'
  reason: DebugRuntimeUnavailableReason
  snapshot: ReplayRuntimeSnapshot | null
}

export interface ScriptDebugHARAvailability {
 options?: ReplayHAROptions
  eligible: boolean
  available: boolean
  retained_request_count: number
  reason?: string
  limitations: string
}

export interface ScriptDebugSession {
  har?: ScriptDebugHARAvailability
  session_incarnation?: string
  state_revision?: string
  runtime_state?: ScriptDebugRuntimeState
  runtime_evidence_unavailable?: boolean
  dropped_event_count?: number
  id: string
  mode?: string
  script_id?: string
  project_id?: string
  content_hash?: string
  status: BrowserReplaySession['status']
  group: string
  protocol: string
  log_level: ScriptDebugLogLevel
  /** The runtime override paths the session applied (names only, never values). */
  runtime_override_fields?: string[]
  runtime_profile?: ReplayRuntimeProfile
  preflight?: ReplayPreflight
  started_at?: string
  completed_at?: string
  current_event_index: number
  current_action?: ScriptDebugAction
  current_event?: BrowserReplayEvent
  breakpoints?: ScriptDebugBreakpoint[]
  break_on_failure?: boolean
  /** The value {{run.id}} takes in this session. */
  run_id?: string
  /** Whether the session carries on after a failure it does not pause on. */
  continue_on_error?: boolean
  events?: BrowserReplayEvent[]
  logs?: ScriptDebugLogEntry[]
  raw_output?: string[]
  report?: BrowserReplayReport
  error?: string
  // Condition evidence keyed by `${phase}#${action_index}#${step_path.join('/')}`.
  condition_evidence?: Record<string, ConditionEvidence>
  concurrency?: ScriptDebugSessionConcurrency
}

export type ScriptDebugSessionConcurrency = NonNullable<NonNullable<operations['handleGetScriptDebugSession']['responses']['200']['content']['application/json']['session']>['concurrency']>
export type ScriptDebugConcurrencyOptions = ScriptDebugSessionConcurrency['config']
export type ScriptDebugConcurrencyProgress = NonNullable<ScriptDebugSessionConcurrency['progress']>
export type ScriptDebugConcurrencySummary = NonNullable<ScriptDebugSessionConcurrency['summary']>
export type ScriptDebugConcurrencyMetricRow = NonNullable<ScriptDebugConcurrencySummary['transactions']>[number]
export type ScriptDebugConcurrencyVUserRow = NonNullable<ScriptDebugConcurrencySummary['vuser_rows']>[number]
export type ScriptDebugConcurrencyErrorGroup = NonNullable<ScriptDebugConcurrencySummary['error_groups']>[number]
export type ScriptDebugConcurrencyTimelinePoint = NonNullable<ScriptDebugConcurrencySummary['timeline']>[number]
export type ScriptDebugConcurrencyPreflightResponse = operations['handleScriptDebugConcurrencyPreflightDraft']['responses']['200']['content']['application/json']
export type ScriptDebugConcurrencyPreflightDraftBody = Omit<JsonRequestBody<'handleScriptDebugConcurrencyPreflightDraft'>, 'script' | 'runtime_overrides'> & {
  script: ScriptDefinition
  runtime_overrides?: PartialRuntimeSettingsOverride
}
export type ScriptDebugConcurrencyPreflightStoredBody = Omit<JsonRequestBody<'handleScriptDebugConcurrencyPreflightStored'>, 'script' | 'runtime_overrides'> & {
  script?: ScriptDefinition
  runtime_overrides?: PartialRuntimeSettingsOverride
}

/**
 * A debug session start request: the generated transport body (stored-script
 * route), with the script typed by the DSL's own definition. The generated
 * contract carries a script's open maps (assertions, conditions, control
 * steps) as open objects, which ScriptDefinition narrows; every other field is
 * the transport's own type.
 */
export type ScriptDebugStartRequest = Omit<JsonRequestBody<'handleStartScriptDebugScript'>, 'script'> & { script?: ScriptDefinition }

export interface ScriptDebugStartResponse {
  script_id: string
  replay_session_id: string
  debug_session_id: string
  session: ScriptDebugSession
  preflight?: ReplayPreflight
  warnings?: string[]
}

export interface ScriptDebugSessionResponse {
  session: ScriptDebugSession
  preflight?: ReplayPreflight
  warnings?: string[]
}

export type ScriptDebugSavedRunMode = 'script_debug' | 'concurrency'

export type ScriptDebugSavedRunOutcome = 'passed' | 'failed' | 'stopped'

export interface ScriptDebugTrimmedCounts {
  screenshots?: number
  html?: number
  network_bodies?: number
  snapshots?: number
  raw_output_lines?: number
  debug_logs?: number
  compacted_events?: number
  dropped_passing_events?: number
  dropped_failed_events?: number
  dropped_logs?: number
}

export interface ScriptDebugSingleUserHeader {
  outcome: ScriptDebugSavedRunOutcome | string
  protocol: string
  iterations: number
  passed_actions: number
  failed_actions: number
  elapsed_ms: number
  started_at: string
  completed_at: string
  evidence_trimmed: boolean
  trimmed_counts?: ScriptDebugTrimmedCounts
}

export interface ScriptDebugConcurrencyTrimmedCounts {
  dropped_sampled_success_events?: number
  dropped_info_debug_logs?: number
  dropped_non_sample_failure_events?: number
  dropped_error_warn_logs?: number
  dropped_sample_failure_events?: number
}

export interface ScriptDebugConcurrencySavedHeader {
  outcome: ScriptDebugSavedRunOutcome | string
  protocol: string
  vusers: number
  stop_mode: string
  duration_seconds?: number
  target_iterations?: number
  iterations: number
  error_rate: number
  elapsed_ms: number
  started_at: string
  completed_at: string
  evidence_trimmed: boolean
  trimmed_counts?: ScriptDebugConcurrencyTrimmedCounts
}

export interface ScriptDebugSavedRunLocation {
  phase: string
  actionIndex: number
  path: string[]
}

export interface ScriptDebugSavedRunTransactionDef {
  key: string
  name: string
  kind: string
  mode: string
  phase: string
  loopDepth: number
  location?: ScriptDebugSavedRunLocation
  start?: ScriptDebugSavedRunLocation
  end?: ScriptDebugSavedRunLocation
  children: ScriptDebugSavedRunTransactionDef[]
}

export interface ScriptDebugSavedRunInputRef {
  name: string
  source: string
  selection: string
  update?: string
  startRow?: number
  seed?: number
}

export interface ScriptDebugSavedRunClientContext {
  script_name?: string
  target?: string
  failure_policy?: string
  iterations?: number
  data_source_count?: number
  capture?: 'diagnostic' | 'errors' | 'script' | string
  network_trace?: boolean
  ignore_think_time?: boolean
  after_failure?: 'test-run' | 'continue' | 'stop' | string
  seed_variable_names?: string[]
  runtime_override_paths?: string[]
  transactions?: ScriptDebugSavedRunTransactionDef[]
  inputs?: ScriptDebugSavedRunInputRef[]
}

export interface ScriptDebugSavedRunConfig {
  group?: string
  protocol?: string
  iterations?: number
  log_level?: string
  continue_on_error?: boolean
  runtime_override_fields?: string[]
  script_content_revision?: string
  [key: string]: unknown
}

export interface ScriptDebugSavedRunHeader {
  id: string
  project_id: string
  script_id: string
  source_session_id: string
  name: string
  note: string
  mode: ScriptDebugSavedRunMode
  outcome: ScriptDebugSavedRunOutcome | string
  protocol: string
  script_content_revision: string
  script_content_hash: string
  vusers: number
  stop_mode: string
  iterations: number
  duration_ms: number
  started_at: string
  completed_at: string
  header: ScriptDebugSingleUserHeader | ScriptDebugConcurrencySavedHeader | Record<string, unknown>
  evidence_bytes: number
  created_by: string
  created_at: string
  expires_at: string
}

export interface ScriptDebugSavedRunMeta extends ScriptDebugSavedRunHeader {
  config: ScriptDebugSavedRunConfig
  summary?: ScriptDebugConcurrencySummary
}

export interface ScriptDebugSavedRunSaveRequest {
  name: string
  note?: string
  client_context?: ScriptDebugSavedRunClientContext
}

export interface ScriptDebugSavedRunSaveResponse {
  run: ScriptDebugSavedRunMeta
  created: boolean
}

export interface ScriptDebugSavedRunListResponse {
  script_id: string
  runs: ScriptDebugSavedRunHeader[]
  count: number
  limit: number
}

export interface ScriptDebugSavedRunDetailResponse {
  run: ScriptDebugSavedRunMeta
}

export interface ScriptDebugSavedRunEvidenceResponse {
  run_id: string
  script_id: string
  project_id: string
  mode: ScriptDebugSavedRunMode
  header: ScriptDebugSingleUserHeader | ScriptDebugConcurrencySavedHeader | Record<string, unknown>
  evidence: {
    session?: ScriptDebugSession
    events?: BrowserReplayEvent[]
    logs?: ScriptDebugLogEntry[]
    [key: string]: unknown
  }
  client_context?: ScriptDebugSavedRunClientContext | null
}
