import type { DashboardAuthSettings } from './auth'
import type { CapacityReservation } from './capacity'
import type { MetricSLA } from './metricSla'

// Persisted dashboard/system settings transport contracts. Runtime form state
// and secret-entry drafts stay with their owning components.

/** Network phases a phase latency threshold can judge. */
export type PhaseLatencyPhase = 'dns' | 'connect' | 'tls' | 'server' | 'download'

/**
 * A phase-aware latency threshold: the fleet's percentile of one network
 * phase above max_ms in a live sample (e.g. connect P95 above 500 ms).
 * Alert-only unless stop_consecutive_samples is set; unknown phase data (an
 * older load generator) never breaches it.
 */
export interface DashboardPhaseLatencyThreshold {
  phase: PhaseLatencyPhase
  percentile: 50 | 90 | 95 | 99
  max_ms: number
  stop_consecutive_samples?: number
}

export interface DashboardThresholdSettings {
  max_error_rate_pct?: number
  max_p99_latency_ms?: number
  // Auto-stop after this many consecutive breached P99 samples; unset/0 keeps
  // the P99 threshold alert-only.
  p99_latency_stop_consecutive_samples?: number
  phase_latency?: DashboardPhaseLatencyThreshold[]
  max_avg_server_processing_ms?: number
  max_avg_transfer_ms?: number
  max_telemetry_sample_age_ms?: number
  max_telemetry_generator_lag_ms?: number
  max_telemetry_transport_lag_ms?: number
  max_telemetry_controller_fanout_ms?: number
  max_telemetry_browser_render_lag_ms?: number
  fleet_constrained_available_slots?: number
  fleet_saturated_available_slots?: number
}

export interface DashboardGeneralSettings {
  api_endpoint: string
  max_concurrent_tests: number
  metrics_interval_seconds: number
  usage_snapshot_interval_seconds?: number
}

export interface DashboardCapacityGeneratorSettings {
  cpu_cores: number
  memory_mb: number
  network_mbps: number
  max_vusers: number
}

export interface DashboardCapacityAvailabilitySettings {
  source: 'configured' | 'configured_plus_live'
  configured_available_generators: number
}

export interface DashboardCapacityPlanningSettings {
  pod_reservations_enabled?: boolean
  headroom_pct: number
  generator: DashboardCapacityGeneratorSettings
  availability: DashboardCapacityAvailabilitySettings
  reservations?: CapacityReservation[]
}

export interface DashboardArchiveRetentionPolicy {
  name?: string
  project_id?: string
  release_id?: string
  run_status?: string
  run_type?: string
  artifact_type?: string
  compliance_class?: string
  reason?: string
  retention_days: number
}

export interface DashboardArchiveRetentionSettings {
  enabled: boolean
  default_retention_days: number
  har_retention_days?: number
  // device_evidence_retention_days is how long device screen recordings,
  // screenshots and device logs are kept after a run (7 when unset or 0, -1
  // as long as the run archive). Then the controller deletes the files.
  device_evidence_retention_days?: number
  har_artifact_dir?: string
  policies?: DashboardArchiveRetentionPolicy[]
}

export interface DashboardScheduleDefaultsSettings {
  approval_policy?: 'auto' | 'manual_review' | 'manual' | 'high_cost' | 'off_hours' | 'production' | 'quota_burst' | string
  missed_run_policy?: 'skip' | 'catch_up_once' | 'catch_up_all' | 'require_operator_decision' | string
  blackout_start_time?: string
  blackout_end_time?: string
  availability_start_time?: string
  availability_end_time?: string
}

export interface DashboardNotificationWebhook {
  name?: string
  enabled: boolean
  url: string
  url_redacted?: boolean
  format: 'slack' | 'teams' | 'dynatrace' | 'grafana' | 'cloudevents'
  events?: string[]
  api_token?: string
  has_api_token?: boolean
  entity_selector?: string
  timeout_minutes?: number
}

export interface DashboardNotificationsSettings {
  webhooks: DashboardNotificationWebhook[]
}

export interface DashboardGitHubSettings {
  enabled: boolean
  client_id: string
  client_secret_env_var: string
  app_id: number
  app_slug: string
  app_private_key_env_var: string
  app_private_key_file: string
  webhook_secret_env_var: string
  pat_env_var: string
  automation_mode: string
  checks_enabled: boolean
  api_base_url: string
  web_base_url: string
  ca_cert_file: string
  tls_insecure_skip_verify: boolean
  scopes: string[]
  default_repo: string
  default_branch: string
  path_template: string
}

export interface DashboardPrometheusSettings {
  enabled: boolean
  base_url: string
  timeout_seconds: number
  bearer_token_env_var?: string
  allow_label_values: boolean
}

export interface DashboardGrafanaSettings {
  enabled: boolean
  base_url: string
  service_account_token_env_var: string
  timeout_seconds: number
}

export interface DashboardOpenSearchSettings {
  enabled: boolean
  base_url: string
  timeout_seconds: number
  username?: string
  password_env_var?: string
  bearer_token_env_var?: string
}

export interface DashboardPowerBISettings {
  enabled: boolean
  tenant_id?: string
  client_id?: string
  client_secret_env_var?: string
  workspace_id?: string
  dataset_name?: string
  auth_base_url?: string
  api_base_url?: string
  scope?: string
  timeout_seconds?: number
  dashboard_base_url?: string
}

export interface DashboardConfluenceSystemSettings {
  enabled: boolean
  allow_data_center: boolean
  allow_cloud: boolean
  allowed_hosts?: string[]
  approved_private_cidrs?: string[]
  ca_cert_file?: string
  ca_cert_pem?: string
  has_ca_cert_pem?: boolean
  clear_ca_cert_pem?: boolean
  public_base_url?: string
  timeout_seconds: number
  max_attachment_mb: number
  allow_html_attachments: boolean
}

export interface DashboardPowerBIPublish {
  id: string
  test_id: string
  project_id: string
  workspace_id: string
  dataset_id?: string
  dataset_name?: string
  schema_version: number
  status: 'pending' | 'partial' | 'complete' | 'failed' | string
  run_rows_pushed: number
  transaction_rows_pushed: number
  transaction_rows_total: number
  error?: string
  requested_by?: string
  published_at?: string
  created_at: string
  updated_at: string
}

export interface PowerBIPublishResponse {
  publish: DashboardPowerBIPublish
}

export interface PowerBIPublishStatusResponse {
  enabled: boolean
  publishes: DashboardPowerBIPublish[]
}

export interface PowerBITestConnectionResponse {
  ok: boolean
  error?: string
  workspace_id?: string
  dataset_name?: string
  dataset_exists?: boolean
  dataset_id?: string
}

export interface PowerBIDatasetRecreateResponse {
  dataset_id: string
  dataset_name: string
  schema_version: number
}

export interface DashboardAIAgentSettings {
  enabled: boolean
  provider?: string
  base_url?: string
  model?: string
  api_key_env_var?: string
  ca_cert_file?: string
  system_prompt?: string
  timeout_seconds?: number
  max_tokens?: number
  temperature?: number
  has_stored_api_key?: boolean
  has_env_api_key?: boolean
  key_storage_available?: boolean
}

export interface AIAgentTestConnectionResponse {
  ok: boolean
  provider?: string
  model?: string
  latency_ms?: number
  error?: string
}

export interface AIAgentCredentialsResponse {
  ok: boolean
  has_stored_api_key: boolean
  updated_at?: string
}

export interface DashboardAdminSupportSettings {
  enabled: boolean
  channel_label?: string
  guidance?: string
  dashboard_base_url?: string
  entra_auth_mode?: 'client_secret' | 'workload_identity' | string
  tenant_id?: string
  client_id?: string
  auth_base_url?: string
  scope?: string
  client_secret_env_var?: string
  webhook_url_env_var?: string
  allow_agent_requests: boolean
  retention_days?: number
  active_source?: string
  has_stored_webhook_url?: boolean
  has_env_webhook_url?: boolean
  webhook_host?: string
  client_secret_source?: string
  has_stored_client_secret?: boolean
  has_env_client_secret?: boolean
  workload_identity_available?: boolean
  key_storage_available?: boolean
}

export interface DashboardClientAppSettings {
  availability: 'enabled' | 'disabled' | string
}

export interface DashboardClientDownloadsSettings {
  enabled: boolean
}

export interface DashboardScriptImportSettings {
  allow_source_secret_migration: boolean
  /** Lets authors change the proxy and TLS settings of a script that keeps imported credentials. */
  allow_retained_credential_transport_edits: boolean
}

export interface DashboardControllerScalingSettings {
  placement_threshold: number
  scale_out_threshold: number
  release_hysteresis: number
  max_active_metric_streams_per_slot: number
  max_hosted_sessions_per_slot: number
  scale_out_cooldown_seconds: number
  scale_in_cooldown_seconds: number
  max_slots?: number
  standbys?: number
}

export interface DashboardSystemSettings {
  /** Opaque optimistic-concurrency token returned with the settings ETag. */
  revision?: string
  general: DashboardGeneralSettings
  thresholds: DashboardThresholdSettings
  capacity_planning: DashboardCapacityPlanningSettings
  archive_retention: DashboardArchiveRetentionSettings
  schedule_defaults: DashboardScheduleDefaultsSettings
  notifications: DashboardNotificationsSettings
  auth: DashboardAuthSettings
  github: DashboardGitHubSettings
  prometheus: DashboardPrometheusSettings
  opensearch?: DashboardOpenSearchSettings
  grafana?: DashboardGrafanaSettings
  powerbi?: DashboardPowerBISettings
  confluence?: DashboardConfluenceSystemSettings
  ai_agent?: DashboardAIAgentSettings
  admin_support?: DashboardAdminSupportSettings
  client_app: DashboardClientAppSettings
  client_downloads: DashboardClientDownloadsSettings
  script_imports: DashboardScriptImportSettings
  /** Deployment-wide metric SLA defaults; scenarios inherit, override or turn off each one. */
  metric_slas: DashboardMetricSLASettings
  controller_scaling?: DashboardControllerScalingSettings
}

export interface DashboardMetricSLASettings {
  defaults: MetricSLA[]
}
