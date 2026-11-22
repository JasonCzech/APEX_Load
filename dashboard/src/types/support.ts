export type AdminSupportCategory = 'assistance' | 'bug'
export type AdminSupportSeverity = 'normal' | 'high' | 'blocking'
export type AdminSupportSource = 'operator_ui' | 'ai_companion' | 'agent_api' | 'mcp'
export type AdminSupportStatus = 'open' | 'acknowledged' | 'resolved'
export type AdminSupportDeliveryStatus = 'pending' | 'accepted' | 'failed'

export interface SupportStatusResponse {
  enabled: boolean
  configured: boolean
  allow_agent_requests: boolean
  channel_label?: string
  guidance?: string
}

export interface SupportClientErrorItem {
  kind: string
  message: string
  stack?: string
  component_stack?: string
  path?: string
  timestamp?: string
}

export interface SupportAPIFailureItem {
  method: string
  path: string
  status: number
  request_id?: string
  message?: string
  timestamp?: string
}

export interface SupportAICompanionTurn {
  role: string
  content: string
  timestamp?: string
}

export interface CreateSupportRequestPayload {
  category: AdminSupportCategory
  severity?: AdminSupportSeverity
  source?: AdminSupportSource
  surface?: string
  title: string
  description: string
  contact_note?: string
  page_route?: string
  project_id?: string
  test_id?: string
  script_id?: string
  replay_session_id?: string
  attach_diagnostics?: boolean
  client_errors?: SupportClientErrorItem[]
  api_failures?: SupportAPIFailureItem[]
  ai_companion_turns?: SupportAICompanionTurn[]
  desktop_diagnostics?: Record<string, unknown>
}

export interface CreateSupportRequestResponse {
  id: string
  status: AdminSupportStatus | string
  delivery_status: AdminSupportDeliveryStatus | string
  delivery_error?: string
  channel_label?: string
  created_at: string
  truncation_notes?: string[]
}

export interface AdminSupportRequestItem {
  id: string
  category: AdminSupportCategory | string
  severity: AdminSupportSeverity | string
  source: AdminSupportSource | string
  status: AdminSupportStatus | string
  status_updated_by?: string
  status_updated_at?: string
  delivery_status: AdminSupportDeliveryStatus | string
  delivery_attempts: number
  delivery_error?: string
  reporter_type: string
  reporter_id?: string
  reporter_subject: string
  reporter_display_name?: string
  reporter_email?: string
  reporter_contact_note?: string
  project_id?: string
  test_id?: string
  script_id?: string
  page_route?: string
  title: string
  description: string
  diagnostic_bundle_json?: string
  created_at: string
  updated_at: string
}

export interface SupportDiagnosticBundle {
  schema_version: string
  generated_at: string
  app_build: {
    version: string
    commit?: string
    surface: string
    user_agent?: string
  }
  reporter: {
    principal_type: string
    id?: string
    subject: string
    display_name?: string
    email?: string
    contact_note?: string
    global_roles?: string[]
    domain_roles?: string[]
    application_repository_roles?: string[]
    project_roles?: string[]
  }
  verified_context: {
    page_route?: string
    project_id?: string
    project_name?: string
    test_id?: string
    script_id?: string
    replay_session_id?: string
  }
  run_diagnostics: {
    test_id: string
    name: string
    status: string
    failure_reason?: string
    telemetry_status?: string
    telemetry_conditions?: string[]
    recent_errors?: Array<{
      action?: string
      group?: string
      status_code?: number
      error: string
      count: number
    }>
  } | null
  replay_diagnostics: {
    session_id: string
    kind: string
    script_id?: string
    protocol?: string
    status: string
    error?: string
    failed_events?: string[]
  } | null
  client_reported: {
    trust_notice: string
    unverified_context?: Record<string, string>
    client_errors: SupportClientErrorItem[]
    api_failures: SupportAPIFailureItem[]
    desktop_diagnostics?: Record<string, unknown>
    ai_companion_turns: SupportAICompanionTurn[]
  }
  truncation_notes: string[]
}

export interface ListAdminSupportRequestsResponse {
  requests: AdminSupportRequestItem[]
  total: number
  limit: number
  offset: number
}

export interface AdminSupportRequestDetailResponse {
  request: AdminSupportRequestItem
  diagnostic_bundle?: SupportDiagnosticBundle
}

export interface AdminSupportCredentialsResponse {
  ok: boolean
  has_stored_webhook_url: boolean
  has_stored_client_secret: boolean
  webhook_host?: string
  updated_at?: string
}

export interface AdminSupportTestWebhookResponse {
  ok: boolean
  delivery_status: string
  webhook_host?: string
}

export interface AdminSupportDialogPrefill {
  category?: AdminSupportCategory
  severity?: AdminSupportSeverity
  source?: AdminSupportSource
  title?: string
  description?: string
  projectId?: string
  testId?: string
  scriptId?: string
  replaySessionId?: string
  aiCompanionTurns?: SupportAICompanionTurn[]
}
