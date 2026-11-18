import type { ScriptDefinition } from './scripts'
import type { SecretBindingRequirement } from './scriptImports'

/**
 * A named, non-secret value stored with a secret, such as the user name that
 * belongs to a password. Scripts read one as `{{secret.NAME:field}}`. Bound
 * values are plain: listed in clear and shown in run evidence.
 */
export interface SecretBoundValue {
  name: string
  value: string
}

export interface ProjectSecretMetadata {
  name: string
  provider: string
  writable: boolean
  created_at?: string
  updated_at?: string
  created_by?: string
  bound_values?: SecretBoundValue[]
  bound_values_revision?: string
}

export interface ProjectSecretStatus {
  name: string
  configured: boolean
  provider?: string
  writable?: boolean
  source_scope?: 'project' | 'application'
  bound_values?: SecretBoundValue[]
}

export interface ProjectSecretCapabilities {
  provider: string
  writable: boolean
  create_supported: boolean
  replace_supported: boolean
  bound_values_supported?: boolean
  source_secret_migration_policy_enabled: boolean
}

export interface ProjectSecretsResponse {
  project_id: string
  capabilities: ProjectSecretCapabilities
  secrets: ProjectSecretMetadata[]
  count: number
}

export interface ProjectSecretStatusesResponse {
  project_id: string
  capabilities: ProjectSecretCapabilities
  secrets: ProjectSecretStatus[]
}

export interface ProjectSecretWrite {
  name: string
  value: string
  bound_values?: SecretBoundValue[]
  expected_usage?: {
    usage_revision: string
    exclusive_script_id?: string
  }
}

export interface ProjectSecretsWriteResponse {
  project_id: string
  secrets?: ProjectSecretMetadata[]
  secret?: ProjectSecretMetadata
  count?: number
  usage?: ProjectSecretUsage
}

export interface ProjectSecretConsumer {
  resource_type?: string
  resource_id?: string
  script_id: string
  script_name: string
  reference_count: number
}

export function secretConsumerKey(consumer: ProjectSecretConsumer): string {
  return `${consumer.resource_type || 'script'}:${consumer.resource_id || consumer.script_id}`
}

export interface ProjectSecretUsage {
  project_id: string
  name: string
  usage_revision: string
  consumer_count: number
  reference_count: number
  consumers: ProjectSecretConsumer[]
  limit: number
  offset: number
  has_more: boolean
}

export interface ScriptSecretBinding extends ProjectSecretStatus {
  occurrence_count: number
  locations: string[]
  /** Bound value names the script reads through {{secret.NAME:field}}. */
  referenced_bound_values?: string[]
}

export interface ScriptSecretStatus {
  script_id: string
  project_id: string
  application_id?: string
  required: string[]
  configured: string[]
  missing: string[]
  /** NAME:field keys a run reads, and those the answering secret lacks. */
  required_bound_values?: string[]
  missing_bound_values?: string[]
  secrets: ProjectSecretStatus[]
  capabilities: ProjectSecretCapabilities
  bindings?: ScriptSecretBinding[]
}

/** Options for rotating a secret; bound_values replaces them in the same write. */
export interface SecretRotationOptions {
  expected_usage_revision?: string
  acknowledge_shared_usage?: boolean
  bound_values?: SecretBoundValue[]
  expected_bound_values_revision?: string
}

/** Body of PUT .../secrets/{name}/bound-values (full replacement). */
export interface SecretBoundValuesUpdate {
  bound_values: SecretBoundValue[]
  expected_bound_values_revision: string
  expected_usage_revision?: string
  acknowledge_shared_usage?: boolean
}

export interface RebindScriptSecretReferenceResponse {
  script: ScriptDefinition
  old_name: string
  new_name: string
  changed_locations: string[]
  changed_count: number
}

export interface CloneScriptDraftResponse {
  script: ScriptDefinition
  secret_binding_requirements: SecretBindingRequirement[]
  source_secret_session_id?: string
  source_secret_session_expires_at?: string
  source_value_requirement_ids?: string[]
  secret_provider_capabilities: ProjectSecretCapabilities
}

export interface MigrateImportSecretsRequest {
  project_id: string
  source_secret_session_id: string
  secrets: Array<{
    requirement_id: string
    secret_name: string
  }>
}

export interface MigrateImportSecretsResponse {
  project_id: string
  secrets: ProjectSecretMetadata[]
  count: number
}

export interface DiscardImportSecretSessionRequest {
  project_id: string
  source_secret_session_id: string
}
