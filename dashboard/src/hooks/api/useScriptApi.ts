import type { EnterpriseArchiveFidelityReport, ExcludeImportDraftActionsRequest, ExcludeImportDraftActionsResponse, JMeterBatchRepairRequest, JMeterBatchRepairResponse, SecretBindingRequirement } from '../../types/scriptImports'
import { useCallback, useMemo } from 'react'
import type { GoalCalibrationProbeRequest, GoalCalibrationProbeResponse } from '../../types/goals'

import {
  AuthoringComponent,
  AuthoringHealth,
  AuthoringCorrelationPreviewRequest,
  AuthoringCorrelationPreviewResponse,
  AuthoringSession,
  TestSummary,
} from '../../types'
import type { LibraryAssignment, ScenarioAuthoringBaseline, ScriptAuthoringBaseline, StoredScenario, StoredScript } from '../../types/storedContent'
import type { ScenarioGroupPayload, ScenarioUpsertPayload } from '../../components/scenarioPayloadUtils'
import type { PartialRuntimeSettingsOverride, RuntimeSettingsOverride } from '../../types/runtimeSettings'
import type {
  DataPoolColumnFacet,
  DataPoolCommitRequest,
  DataPoolCommitResponse,
  DataPoolRunColumns,
  ScenarioDataPoolBinding,
  SharedDataPool,
  SharedDataPoolListEntry,
  SharedDataPoolRow,
} from '../../types/dataPools'
import type {
  BrowserReplayNetworkEntry,
  BrowserReplaySessionResponse,
  BrowserReplayStartRequest,
  BrowserReplayStartResponse,
  ScriptDebugBreakpoint,
  ScriptDebugConcurrencyPreflightDraftBody,
  ScriptDebugConcurrencyPreflightResponse,
  ScriptDebugConcurrencyPreflightStoredBody,
  ScriptDebugSavedRunDetailResponse,
  ScriptDebugSavedRunEvidenceResponse,
  ScriptDebugSavedRunListResponse,
  ScriptDebugSavedRunMode,
  ScriptDebugSavedRunSaveRequest,
  ScriptDebugSavedRunSaveResponse,
  ScriptDebugSessionResponse,
  ScriptDebugStartRequest,
  ScriptDebugStartResponse,
  ScriptDebugStepMode,
} from '../../types/replay'
import { type AuthoringTemplate } from '../../types'
import { type CorrelationDiagnoseResponse, type CorrelationStep, type ScriptDefinition, type ScriptExportResponse, type ScriptReplayResponse, type ScriptValidationContext, type ScriptValidationResponse } from '../../types/scripts'
import { type CloneScriptDraftResponse, type DiscardImportSecretSessionRequest, type MigrateImportSecretsRequest, type MigrateImportSecretsResponse, type RebindScriptSecretReferenceResponse, type ScriptSecretStatus } from '../../types/secrets'
import { type BrunoInspectResponse, type ImportSourceRevision, type BrunoSupportMatrixResponse, type CommitBrunoImportRequest, type CommitBrunoImportResponse } from '../../types/scriptImports'
import { downloadFilenameFromDisposition } from '../../utils/fileUtils'
import { importFileLogicalPath } from '../../importLogicalPath'
import { canonicalImportURL, restoreImportAliases } from './importResponse'

export interface ScriptRecordingStatus {
  exists: boolean
  correlation_usable?: boolean
  correlation_unavailable_reason?: string
  request_count?: number
  correlation_request_count?: number
  correlation_truncated?: boolean
  source?: string
  sensitivity?: string
  captured_at?: string
}
// One import finding on a saved script and the repair for it
// (POST /scripts/{id}/repairs/{preview|apply}). The script and its revision
// come from the path and If-Match, never from the body.
export interface ScriptRepairRequest {
  finding: string
  action_path: string
  operation: { type: string; [key: string]: unknown }
}

// A guided repair of a saved script, as an import repair reports one: what
// the repaired script's evaluation finds. content_revision is the revision the
// repair was computed from. Only a preview returns the disclosure-safe script
// before and after. Apply omits both and returns the persisted script and its
// validation instead, so a large script's receipt carries it once and stays
// under the response cap.
export interface ScriptRepairResponse {
  script_id: string
  content_revision: string
  script?: ScriptDefinition
  before?: ScriptDefinition
  findings: Array<{ code: string; action_path?: string; source_ref?: string; detail: string; gate?: string; severity?: string }>
  readiness: { replay_ready: boolean; promotion_ready: boolean; blocking_codes?: string[]; validation_issues?: string[]; unresolved_bindings?: number }
  secret_binding_requirements: SecretBindingRequirement[]
  fidelity_report: EnterpriseArchiveFidelityReport
  stored?: StoredScript
  validation?: ScriptValidationResponse
}
// A preview always carries the two scripts it compares.
export type ScriptRepairPreviewResponse = ScriptRepairResponse & { script: ScriptDefinition; before: ScriptDefinition }

import { type ApplyImportTransportRequest, type ApplyImportTransportResponse, type ApplyParameterizationRequest, type ApplyParameterizationResponse, type ApplySecretBindingsRequest, type ApplySecretBindingsResponse, type ApplySharedValuesRequest, type ApplySharedValuesResponse, type AuthoringCapabilitiesResponse, type Parameterization, type AsyncAPIImportResult, type AsyncAPISupportMatrixResponse, type BrokerConfigImportResult, type BrokerConfigSupportMatrixResponse, type BrowserRecordingImportResult, type CloudTestImportResult, type CloudTestSupportMatrixResponse, type CommitAsyncAPIImportBatchRequest, type CommitAsyncAPIImportBatchResponse, type CommitAsyncAPIImportRequest, type CommitAsyncAPIImportResponse, type CommitGenericImportBatchRequest, type CommitGenericImportBatchResponse, type CommitOpenAPIImportRequest, type CommitOpenAPIImportResponse, type DevWebImportResult, type DevWebSupportMatrixResponse, type EventHubsCaptureImportResult, type EventHubsCaptureSupportMatrixResponse, type HARImportResult, type ImportAssetUploadResponse, type JavaClasspathAssetUploadResponse, type JavaCompileDiagnostic, type JavaCompileRequest, type JavaCompileResponse, type JMeterImportResult, type JMeterSupportMatrixResponse, type K6ImportResult, type K6SupportMatrixResponse, type EnterpriseArchiveImportResult, type EnterpriseArchiveSupportMatrixResponse, type OpenAPIImportResult, type OpenAPISupportMatrixResponse, type OracleEBusinessReviewRequest, type OracleEBusinessReviewResponse, type OracleEBusinessSupportMatrixResponse, type PostmanImportResult, type PostmanSupportMatrixResponse, type RAMLImportResult, type RAMLSupportMatrixResponse, type SalesforceImportResult, type SampleImportResult, type SaveEnterpriseArchiveImportRequest, type SaveEnterpriseArchiveImportResponse, type SaveJMeterImportRequest, type SaveJMeterImportResponse, type SavePostmanImportRequest, type SavePostmanImportResponse, type WSDLImportResult } from '../../types/scriptImports'
import { type JsonRequestBody } from '../../types/generated/openapi'
import type { ScriptLoadRunsResponse } from '../../types/scriptLoadRuns'
import { ApiError, REQUEST_ID_HEADER, apiFetch, request, requestWithResponse } from '../apiClient'
import { type ApiCallOptions, withCallOptions } from './requestOptions'
import { keyedAuthoringCreate } from './keyedAuthoringCreate'

import { admitScriptAuthoringBaseline, baselineFromSavedScript, ScriptSaveOutcomeUnknown, withoutScriptAuthoringReadContext } from '../../utils/scriptAuthoringRevision'
import { admitScenarioAuthoringBaseline, baselineFromSavedScenario, ScenarioChangedSinceObserved, scenarioBaselineFromRead, ScenarioSaveOutcomeUnknown } from '../../utils/scenarioAuthoringRevision'

type DraftScriptDebugStartRequestBody = JsonRequestBody<'handleStartScriptDebugDraftScript'>
type ScriptDebugStepRequestBody = JsonRequestBody<'handleStepScriptDebugSession'>
type ScriptDebugBreakpointsRequestBody = JsonRequestBody<'handleUpdateScriptDebugBreakpoints'>
type ScriptDebugOptionsRequestBody = JsonRequestBody<'handleUpdateScriptDebugOptions'>

// The draft route takes the same body as the stored-script route, plus the
// script itself (required). runtime_overrides is the dashboard's partial
// override row (debugSessionOverrides.ts), the same JSON the generated type
// describes with looser header entries.
type DraftScriptDebugStartBody = Omit<DraftScriptDebugStartRequestBody, 'script' | 'runtime_overrides'> & { script: ScriptDefinition; runtime_overrides?: PartialRuntimeSettingsOverride }
type StoredScriptDebugStartBody = Omit<ScriptDebugStartRequest, 'runtime_overrides'> & { runtime_overrides?: PartialRuntimeSettingsOverride }

type ScriptListResponse = {
  scripts: StoredScript[]
  count: number
  limit?: number
  offset?: number
}

type ScriptListOptions = {
  archiveState?: "active" | "archived" | "all"
  limit?: number
  offset?: number
  search?: string
}

type DeleteScriptResponse = {
  deleted: string
}

type MoveScriptResponse = {
  id: string
  folder_id?: string | null
}

type ScenarioListResponse = {
  scenarios: StoredScenario[]
  count: number
}

type ScenarioDeleteResponse = {
  deleted: string
}

type ScenarioResultsResponse = {
  tests: TestSummary[]
  count: number
}

// Share the serialized scenario fields with the authoring/run builders while
// preserving optional API defaults and the existing request runtime contract.
type ScenarioUpsertRequest = Omit<Partial<ScenarioUpsertPayload>, 'name' | 'duration' | 'groups' | 'runtime_settings'> & {
  name: string
  duration: string
  runtime_settings?: RuntimeSettingsOverride
  groups: Array<Omit<ScenarioGroupPayload, 'initialization' | 'runtime_settings'> & {
    initialization?: ScenarioGroupPayload['initialization']
    runtime_settings?: RuntimeSettingsOverride
  }>
}

type DataPoolListResponse = {
  data_pools: SharedDataPoolListEntry[]
  count: number
}

type DataPoolDetailsResponse = {
  data_pool: SharedDataPool
  rows: SharedDataPoolRow[]
  /** With runColumns: what a run reads of the data pool's columns. */
  run_columns?: DataPoolRunColumns
  facets?: Record<string, DataPoolColumnFacet>
  count?: number
  /** Rows the request matches: every row without a search. */
  total?: number
  /** The data pool's row count, whatever the search. */
  unfiltered_total?: number
  limit?: number
  offset?: number
  revision?: string
  has_more?: boolean
  next_cursor?: string
}

/**
 * One page of a data pool's rows. Search, filter, facets, and sort run on the
 * server and use offset paging (they cannot be combined with a cursor); a sorted
 * read pages up to row 10,000. Send back the first page's revision to have
 * the server refuse a later page (409) when the rows changed in between; an
 * empty revision fences nothing. An empty `cursor` is left out when search,
 * filters, facets, sort, or revision is set; a non-empty one is refused by the
 * server (400).
 */
export type DataPoolRowsPageOptions = {
  limit?: number
  offset?: number
  cursor?: string
  runColumns?: boolean
  search?: string
  searchColumn?: string
  filters?: Record<string, string[]>
  facets?: boolean
  sort?: string
  order?: 'asc' | 'desc'
  revision?: string
}

export type DataPoolImportOptions = {
  mode?: 'append' | 'replace'
  delimiter?: 'auto' | 'comma' | 'tab'
  header?: boolean
  columns?: string[]
  dryRun?: boolean
  /** Imports only while the data pool is as read: its updated_at, rows revision and columns (409 otherwise). */
  ifUpdatedAt?: string
  ifRowsRevision?: string
  ifColumns?: string[]
}

/** What a conditional delete expects of a data pool: it is deleted only while each given one matches (409 otherwise). */
export type DataPoolExpectation = {
  ifUpdatedAt?: string
  ifRowsRevision?: string
  ifColumns?: string[]
}

function dataPoolExpectationQuery(expect?: DataPoolExpectation): string {
  const query = new URLSearchParams()
  if (expect?.ifUpdatedAt) query.set('if_updated_at', expect.ifUpdatedAt)
  if (expect?.ifRowsRevision) query.set('if_rows_revision', expect.ifRowsRevision)
  if (expect?.ifColumns) query.set('if_columns', JSON.stringify(expect.ifColumns))
  const text = query.toString()
  return text ? `?${text}` : ''
}

export type DataPoolImportResult = {
  dry_run?: boolean
  mode: string
  columns: string[]
  row_count?: number
  sample_rows?: Record<string, string>[]
  imported?: number
  deleted?: number
  total?: number
  warnings?: string[]
  // Set on dry runs when the same upload cannot be committed in append mode
  // (for example, an engine-cap violation or a replace-only empty backup).
  append_warning?: string
}

type DataPoolDeleteResponse = {
  deleted: string
}

type DataPoolUpsertRequest = Pick<SharedDataPool, 'name'> & Partial<Pick<SharedDataPool, 'id' | 'description' | 'schema' | 'columns' | 'project_id'>>
type DataPoolUpdateRequest =
  Pick<SharedDataPool, 'name' | 'updated_at'>
  & Partial<Pick<SharedDataPool, 'description' | 'schema' | 'columns' | 'archived_at'>>

type DataPoolRowUpsertRequest = Pick<SharedDataPoolRow, 'data'> & Partial<Pick<SharedDataPoolRow, 'status' | 'version'>>
type DataPoolRowUpdateRequest = Pick<SharedDataPoolRow, 'data' | 'version'> & Partial<Pick<SharedDataPoolRow, 'status'>>

type ScenarioDataPoolResponse = {
  data_pools: ScenarioDataPoolBinding[]
  count: number
}

type AuthoringTemplatesResponse = {
  templates: AuthoringTemplate[]
  count: number
}

type AuthoringComponentsResponse = {
  components: AuthoringComponent[]
  count: number
}

type AuthoringSessionsResponse = {
  sessions: AuthoringSession[]
  count: number
}

type CreateAuthoringSessionRequest = {
  project_id?: string
  /** Keeps the draft in the folder the author was working in; validated on create and again on approve. */
  folder_id?: string | null
  source: string
  name: string
  status?: string
  draft: ScriptDefinition
  review_state?: Record<string, unknown>
  idempotency_key?: string
}

type AuthoringSessionApprovalResponse = {
  session: AuthoringSession
  script: StoredScript
  authoring_health: AuthoringHealth
}

type EnterpriseArchiveImportOptions = {
  archive_member?: string
  name?: string
  base_url?: string
  include_assertions?: boolean
  preserve_transactions?: boolean
  migration_block_statuses?: string[]
  project_id?: string
  har_file?: File
  supplemental_files?: File[]
  folder_files?: File[]
  salesforce_native?: boolean
  expire_draft?: boolean
}

type PostmanImportOptions = {
  name?: string
  base_url?: string
  project_id?: string
  environment_file?: File
  include_assertions?: boolean
  sanitize_sensitive?: boolean
  use_parameter_data_source?: boolean
  default_think_time_ms?: number
  agentforce_transform?: boolean
}

export type BrowserToHTTPPreviewRequest = {
  name?: string
  project_id?: string
  replay_session_id?: string
  source_browser_script?: ScriptDefinition
  network_entries?: BrowserReplayNetworkEntry[]
  include_static_assets?: boolean
  /** How captured HTTP versions become request policies; the server defaults to upgrade. */
  http_version_mode?: 'upgrade' | 'exact' | 'inherit'
}

export type BrowserToHTTPPreviewResponse = {
  schema_version: string
  generated_at: string
  replay_session_id?: string
  source_browser_script?: ScriptDefinition
  generated_script?: ScriptDefinition
  warnings?: string[]
  review: {
    status: string
	promotion_status: string
    source_browser_actions: number
    captured_requests: number
    generated_http_actions: number
    skipped_static_assets: number
    correlation_candidates?: Array<{ name: string; source: string; evidence?: string; action?: string }>
    data_source_candidates?: Array<{ name: string; source: string; value?: string; evidence?: string; action?: string }>
    auth_findings?: Array<{ severity: string; summary: string; evidence?: string; action?: string }>
    cookie_findings?: Array<{ severity: string; summary: string; evidence?: string; action?: string }>
    blocking_findings?: Array<{ severity: string; summary: string; evidence?: string; action?: string }>
    findings?: string[]
	next_actions?: string[]
	evidence: {
	  replay_session_id?: string
	  replay_session_resolved: boolean
	  replay_session_status?: string
	  replay_session_successful: boolean
	  replay_network_entries?: number
	  network_durable: boolean
	  correlation_durable: boolean
	  durable: boolean
	  verification_status: string
	  network_entries: number
	  correlation_observations?: number
	  source_browser_script_id?: string
	  source_browser_script_name?: string
	  required_artifacts?: string[]
	}
  }
	governance: {
	  status: string
	  approval_required: boolean
	  approval_status: string
	  approved_by?: string
	  approved_at?: string
	  required_evidence?: string[]
	  blockers?: Array<{ severity: string; summary: string; evidence?: string; action?: string }>
	  next_actions?: string[]
	}
	diff: {
	  source_protocol?: string
	  generated_protocol?: string
	  source_browser_actions: number
	  generated_http_actions: number
	  captured_requests: number
	  endpoint_coverage_pct: number
	  hosts?: string[]
	  methods?: string[]
	  notes?: string[]
	}
  scenario_template: {
    name: string
    duration: string
    groups: Array<{ name: string; script_id: string; protocol: string; vusers: number; purpose: string; claim_policy?: string }>
    notes?: string[]
  }
}

/** A compile the server refused or javac failed, with javac's messages. */
export class JavaCompileError extends Error {
  constructor(
    message: string,
    readonly code: string,
    readonly diagnostics: JavaCompileDiagnostic[],
    readonly unavailableClasspath: string[],
  ) {
    super(message)
    this.name = 'JavaCompileError'
  }
}

// errorMessageFromResponse pulls a server-provided error string from a failed
// response body, falling back to the HTTP status text. It type-guards the
// `error` field so a non-string (object/array) payload cannot stringify into a
// "[object Object]" message.
async function errorMessageFromResponse(res: Response): Promise<string> {
  const body = await res.json().catch(() => undefined)
  if (body && typeof (body as { error?: unknown }).error === 'string') {
    return (body as { error: string }).error
  }
  return res.statusText
}

async function postCanonicalMultipartImport<T>(endpoint: string, body: FormData): Promise<T> {
  const res = await apiFetch(canonicalImportURL(endpoint), {
    method: 'POST',
    body,
  })
  if (!res.ok) {
    throw new Error(await errorMessageFromResponse(res))
  }
  return restoreImportAliases(await res.json() as T)
}

const enterpriseArchiveImportTimeoutMs = 210_000

// The controller bounds HAR processing at five minutes. The client waits a
// little longer so the controller's own error reaches the user whenever it can
// answer at all, and a controller that never answers still ends the request.
export const HAR_IMPORT_TIMEOUT_MS = 330_000

// The client deadline starts before the multipart body is sent, while the
// controller's processing window starts only once the body has arrived, so the
// deadline also grants the upload time. The controller accepts an upload for
// up to largeUploadReadWindow (five minutes) and drops a slower one itself, so
// the allowance never exceeds that window. It is estimated at a slow 512 KiB/s
// so a remote controller still answering after a slow upload gets the chance;
// a capture pair of 150 MiB or more always gets the full five minutes.
const harImportUploadBytesPerSecond = 512 * 1024
const harImportUploadWindowMs = 300_000

export function harImportTimeoutMs(uploadBytes = 0): number {
  const uploadMs = Math.ceil((Math.max(0, uploadBytes) / harImportUploadBytesPerSecond) * 1000)
  return HAR_IMPORT_TIMEOUT_MS + Math.min(uploadMs, harImportUploadWindowMs)
}

export function harImportTimeoutMessage(timeoutMs: number = HAR_IMPORT_TIMEOUT_MS, route: 'har' | 'salesforce' = 'har'): string {
  const minutes = Math.round((timeoutMs / 60_000) * 10) / 10
  const shrink = route === 'har'
    ? 'To shrink a large HAR pair, leave Include static assets off, re-export the captures without static assets (images, fonts, scripts, stylesheets), or import a single HAR without the comparison capture.'
    : 'To shrink a large capture, re-export it without static assets (images, fonts, scripts, stylesheets) or record a shorter flow.'
  return `The controller did not answer the ${route === 'har' ? 'HAR' : 'Salesforce'} import within ${minutes} ${minutes === 1 ? 'minute' : 'minutes'}. `
    + `Check the controller console for the /api/v1/scripts/import/${route} request to see whether it is still running or failed; `
    + 'the controller may still be processing it, so wait for it to finish before retrying. '
    + shrink
}

// One deadline covers the whole HAR (or Salesforce HAR) import: upload, processing and reading the
// result body. apiFetch's own timeoutMs ends when the response headers arrive,
// and a body that stalls after them would leave the importer busy again. The
// returned signal also follows the caller's signal. `expired` and `canceled`
// reject on their own, so a transport that does not settle on abort still ends
// the request: at the deadline with the timeout message, or at once with the
// caller's abort reason.
function startHARImportDeadline(timeoutMs: number, callerSignal?: AbortSignal, route: 'har' | 'salesforce' = 'har') {
  const controller = new AbortController()
  let timedOut = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let rejectCanceled: (reason: unknown) => void = () => {}
  const canceled = new Promise<never>((_resolve, reject) => { rejectCanceled = reject })
  const followCaller = () => {
    const reason = callerSignal?.reason ?? new DOMException('The operation was aborted.', 'AbortError')
    controller.abort(reason)
    rejectCanceled(reason)
  }
  if (callerSignal?.aborted) followCaller()
  else callerSignal?.addEventListener('abort', followCaller, { once: true })
  const expired = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => {
      timedOut = true
      controller.abort()
      reject(new Error(harImportTimeoutMessage(timeoutMs, route)))
    }, timeoutMs)
  })
  // Every await below races `expired` and `canceled`; this only keeps a
  // rejection that lands between two of them from being reported as unhandled.
  expired.catch(() => {})
  canceled.catch(() => {})
  return {
    signal: controller.signal,
    within: <T>(work: Promise<T>) => Promise.race([work, canceled, expired]),
    timedOut: () => timedOut,
    clear: () => {
      clearTimeout(timer)
      callerSignal?.removeEventListener('abort', followCaller)
    },
  }
}

function rethrowEnterpriseArchiveReviewError(error: unknown): never {
  if (error instanceof Error && error.message === `Request timed out after ${enterpriseArchiveImportTimeoutMs}ms`) {
    throw new Error('Import review timed out after 3 minutes 30 seconds. Your archive remains in the queue. Retry validation.')
  }
  throw error
}

function buildScriptQuery(projectId?: string, folderId?: string | null, options?: ScriptListOptions) {
  const query = new URLSearchParams()
  if (projectId) query.set('project_id', projectId)
  if (folderId !== undefined) query.set('folder_id', folderId || '')
  if (options?.limit !== undefined) query.set('limit', String(options.limit))
  if (options?.offset !== undefined) query.set('offset', String(options.offset))
  if (options?.search?.trim()) query.set('q', options.search.trim())
  if (options?.archiveState) query.set("archive_state", options.archiveState)
  const suffix = query.toString()
  return suffix ? `?${suffix}` : ''
}

function buildScenarioQuery(projectId?: string) {
  if (!projectId) return ''
  const query = new URLSearchParams()
  query.set('project_id', projectId)
  return `?${query.toString()}`
}

// scenarioPrecondition reads the scenario's current strong tag for a writer
// whose own revision guards its sub-resource (library assignment) or whose
// confirmation was made against a listed scenario (delete). With
// observedUpdatedAt the read must still show the scenario the user confirmed
// against. A controller without durable revisions serves no tag; the write
// then goes unconditioned and the project's policy decides.
async function scenarioPrecondition(id: string, observedUpdatedAt?: string): Promise<HeadersInit | undefined> {
  const current = await request<StoredScenario>(`/scenarios/${encodeURIComponent(id)}`)
  if (observedUpdatedAt !== undefined && current.updated_at !== observedUpdatedAt) throw new ScenarioChangedSinceObserved()
  if (!current.authoring_projection) return undefined
  return { 'If-Match': scenarioBaselineFromRead(current).etag }
}

export function useScriptApi() {
  const listScripts = useCallback(
    (projectId?: string, folderId?: string | null, options?: ScriptListOptions) =>
      request<ScriptListResponse>(`/scripts${buildScriptQuery(projectId, folderId, options)}`),
    [],
  )

  // Pass an Idempotency-Key header in options to make a user-initiated retry
  // return the script the first attempt created instead of a duplicate.
  const createScript = useCallback(
    (script: ScriptDefinition, projectId?: string, folderId?: string | null, sourceRecordingSessionId?: string, options?: ApiCallOptions) =>
      request<StoredScript>('/scripts', withCallOptions({
        method: 'POST',
        body: JSON.stringify({
          script,
          project_id: projectId,
          folder_id: folderId,
          source_recording_session_id: sourceRecordingSessionId,
        }),
      }, options)),
    [],
  )

  // An ordinary create under a draft-owned intent key (AUTH-1): a retry
  // after a lost response replays the script the first attempt created.
  const createScriptKeyed = useCallback(
    (script: ScriptDefinition, projectId: string | undefined, folderId: string | null | undefined, key: string) =>
      keyedAuthoringCreate<StoredScript>('/scripts', JSON.stringify({ script, project_id: projectId, folder_id: folderId }), key, 'script'),
    [],
  )

  const getScript = useCallback((id: string) => request<StoredScript>(`/scripts/${id}`), [])

  const getScriptAuthoring = useCallback(async (id: string, projectId?: string, signal?: AbortSignal): Promise<ScriptAuthoringBaseline> => {
    const response = await requestWithResponse<unknown>(`/scripts/${encodeURIComponent(id)}?view=authoring`, {
      timeoutMs: 30_000, maxResponseBytes: 12 << 20, signal,
    })
    return admitScriptAuthoringBaseline(response.body, response.headers.get('ETag'), id, projectId)
  }, [])

  const updateScript = useCallback(async (id: string, script: ScriptDefinition, baseline: ScriptAuthoringBaseline): Promise<StoredScript> => {
    const admitted = admitScriptAuthoringBaseline(baseline?.projection, baseline?.etag ?? null, id, script.project_id || undefined)
    const response = await requestWithResponse<StoredScript>(`/scripts/${encodeURIComponent(id)}`, {
      method: 'PUT', headers: { 'If-Match': admitted.etag }, body: JSON.stringify({ script }),
      timeoutMs: 30_000, maxResponseBytes: 12 << 20,
    })
    if (response.headers.get('X-APEX-Script-Save-Mode') !== 'conditioned' || response.body?.id !== id) throw new ScriptSaveOutcomeUnknown()
    baselineFromSavedScript(response.body, admitted.projection.project_id)
    return response.body
  }, [])

  // A guided repair on the saved copy, computed from the baseline's exact
  // revision (If-Match). Apply persists it as a conditioned save, so its
  // receipt is checked as a save's is; it carries no before/after scripts.
  const scriptRepair = useCallback(async <T extends ScriptRepairResponse>(mode: 'preview' | 'apply', id: string, repair: ScriptRepairRequest, baseline: ScriptAuthoringBaseline, projectId?: string): Promise<T> => {
    const admitted = admitScriptAuthoringBaseline(baseline?.projection, baseline?.etag ?? null, id, projectId)
    const response = await requestWithResponse<T>(`/scripts/${encodeURIComponent(id)}/repairs/${mode}`, {
      method: 'POST', headers: { 'If-Match': admitted.etag }, body: JSON.stringify(repair),
      timeoutMs: 30_000, maxResponseBytes: 12 << 20,
    })
    if (mode === 'apply') {
      const stored = response.body?.stored
      if (response.headers.get('X-APEX-Script-Save-Mode') !== 'conditioned' || !stored || stored.id !== id) throw new ScriptSaveOutcomeUnknown()
      baselineFromSavedScript(stored, admitted.projection.project_id)
    }
    return response.body
  }, [])
  const previewScriptRepair = useCallback(
    (id: string, repair: ScriptRepairRequest, baseline: ScriptAuthoringBaseline, projectId?: string) => scriptRepair<ScriptRepairPreviewResponse>('preview', id, repair, baseline, projectId),
    [scriptRepair],
  )
  const applyScriptRepair = useCallback(
    (id: string, repair: ScriptRepairRequest, baseline: ScriptAuthoringBaseline, projectId?: string) => scriptRepair<ScriptRepairResponse>('apply', id, repair, baseline, projectId),
    [scriptRepair],
  )

  const deleteScript = useCallback((id: string) => request<DeleteScriptResponse>(`/scripts/${id}`, { method: 'DELETE' }), [])

  // The assignment's expected_revision guards the placement itself; a
  // scenario assignment also carries the scenario's current tag.
  const replaceLibraryAssignment = useCallback(
    async (kind: 'scripts' | 'scenarios', id: string, applicationId: string | null, releaseIds: string[], expectedRevision: number) => {
      const body = JSON.stringify({ application_id: applicationId, release_ids: releaseIds, expected_revision: expectedRevision })
      if (kind === 'scripts') return request<LibraryAssignment>(`/scripts/${encodeURIComponent(id)}/library-assignment`, { method: 'PUT', body })
      const headers = await scenarioPrecondition(id)
      return request<LibraryAssignment>(`/scenarios/${encodeURIComponent(id)}/library-assignment`, { method: 'PUT', body, ...(headers ? { headers } : {}) })
    }, [],
  )

  const moveScript = useCallback(
    (id: string, folderId: string | null) =>
      request<MoveScriptResponse>(`/scripts/${id}/move`, { method: 'PATCH', body: JSON.stringify({ folder_id: folderId }) }),
    [],
  )

  const validateScript = useCallback((id: string) => request<ScriptValidationResponse>(`/scripts/${id}/validate`, { method: 'POST' }), [])

  const getScriptSecretStatus = useCallback(
    (id: string, options?: { details?: boolean }) => request<ScriptSecretStatus>(`/scripts/${encodeURIComponent(id)}/secret-status${options?.details ? '?details=bindings' : ''}`),
    [],
  )

  const rebindScriptSecretReference = useCallback(
    (script: ScriptDefinition, oldName: string, newName: string, baseline?: ScriptAuthoringBaseline) => {
      const observed = baseline ? admitScriptAuthoringBaseline(baseline.projection, baseline.etag, script.id || '', script.project_id) : null
      return request<RebindScriptSecretReferenceResponse>('/scripts/secret-references/rebind', {
        method: 'POST',
        ...(observed ? { headers: { 'If-Match': observed.etag } } : {}),
        timeoutMs: 30_000,
        maxResponseBytes: 12 << 20,
        body: JSON.stringify({ script, old_name: oldName, new_name: newName }),
      }).then(response => {
        if (!observed) return response
        const authored = withoutScriptAuthoringReadContext(response.script)
        if (authored.id !== observed.projection.id || authored.project_id !== observed.projection.project_id) {
          throw new Error('The helper returned a different script or project. Your original draft is retained.')
        }
        return { ...response, script: authored }
      })
    },
    [],
  )

  const cloneScriptDraft = useCallback(
    (id: string, options?: { import_detected_credential_values?: boolean }) =>
      request<CloneScriptDraftResponse>(`/scripts/${encodeURIComponent(id)}/clone-draft`, {
        method: 'POST',
        body: JSON.stringify(options || {}),
      }),
    [],
  )

  const migrateImportSecrets = useCallback(
    (payload: MigrateImportSecretsRequest) =>
      request<MigrateImportSecretsResponse>('/scripts/import/secrets/migrate', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    [],
  )

  const discardImportSecretSession = useCallback(
    (payload: DiscardImportSecretSessionRequest) =>
      request<void>('/scripts/import/secrets/discard', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    [],
  )

  // fingerprint is the editor's digest of the exact draft it sends; the
  // controller echoes it so the result binds to that document.
  const validateDraftScript = useCallback(
    (script: ScriptDefinition, projectId?: string, folderId?: string | null, variables?: Record<string, string>, options?: { fingerprint?: string }) =>
      request<ScriptValidationResponse>('/scripts/validate', { method: 'POST', body: JSON.stringify({ script, project_id: projectId, folder_id: folderId, variables, ...(options?.fingerprint ? { fingerprint: options.fingerprint } : {}) }) }),
    [],
  )

  // The controller's current validation context for a draft or a stored
  // script (AUTH-B): a result validated under another revision is stale.
  const getScriptValidationContext = useCallback(
    (body: { project_id?: string; folder_id?: string | null; script?: ScriptDefinition; script_id?: string; content_revision?: string }) =>
      // Bounded, so a stalled probe cannot hold off every later one.
      request<ScriptValidationContext>('/scripts/validation-context', { method: 'POST', body: JSON.stringify(body), timeoutMs: 30_000 }),
    [],
  )

  const listAuthoringCapabilities = useCallback(
    (projectId?: string) => request<AuthoringCapabilitiesResponse>(`/scripts/authoring/capabilities${projectId ? `?project_id=${encodeURIComponent(projectId)}` : ''}`),
    [],
  )

  const listAuthoringTemplates = useCallback(
    (params?: { protocol?: string; use_case?: string; projectId?: string }) => {
      const query = new URLSearchParams()
      if (params?.protocol) query.set('protocol', params.protocol)
      if (params?.use_case) query.set('use_case', params.use_case)
      if (params?.projectId) query.set('project_id', params.projectId)
      const suffix = query.toString()
      return request<AuthoringTemplatesResponse>(`/scripts/authoring/templates${suffix ? `?${suffix}` : ''}`)
    },
    [],
  )

  const listAuthoringComponents = useCallback(
    (params?: { kind?: string; protocol?: string; projectId?: string }) => {
      const query = new URLSearchParams()
      if (params?.kind) query.set('kind', params.kind)
      if (params?.protocol) query.set('protocol', params.protocol)
      if (params?.projectId) query.set('project_id', params.projectId)
      const suffix = query.toString()
      return request<AuthoringComponentsResponse>(`/scripts/authoring/components${suffix ? `?${suffix}` : ''}`)
    },
    [],
  )

  // Save the current selection of actions as a project-scoped reusable block, or remove one.
  const createAuthoringComponent = useCallback(
    (payload: AuthoringComponent & { project_id: string }) =>
      request<AuthoringComponent>('/scripts/authoring/components', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const deleteAuthoringComponent = useCallback(
    (id: string) => request<{ deleted: string }>(`/scripts/authoring/components/${id}`, { method: 'DELETE' }),
    [],
  )

  const listAuthoringSessions = useCallback(
    (projectId?: string) => request<AuthoringSessionsResponse>(`/scripts/authoring/sessions${projectId ? `?project_id=${encodeURIComponent(projectId)}` : ''}`),
    [],
  )

  const createAuthoringSession = useCallback(
    (payload: CreateAuthoringSessionRequest) => request<AuthoringSession>('/scripts/authoring/sessions', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const approveAuthoringSession = useCallback(
    (id: string) => request<AuthoringSessionApprovalResponse>(`/scripts/authoring/sessions/${id}/approve`, { method: 'POST' }),
    [],
  )

  const deleteAuthoringSession = useCallback(
    (id: string) => request<{ deleted: string }>(`/scripts/authoring/sessions/${id}`, { method: 'DELETE' }),
    [],
  )

  const previewAuthoringCorrelation = useCallback(
    (id: string, payload: AuthoringCorrelationPreviewRequest) =>
      request<AuthoringCorrelationPreviewResponse>(`/scripts/authoring/sessions/${id}/correlations/preview`, { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const getScriptRecordingStatus = useCallback(
    (id: string) => request<ScriptRecordingStatus>(`/scripts/${id}/recording/status`),
    [],
  )

  /** Recent finished load runs of the script, newest first (debug vs load). */
  const listScriptLoadRuns = useCallback(
    (id: string, options?: ApiCallOptions & { limit?: number }) =>
      request<ScriptLoadRunsResponse>(`/scripts/${encodeURIComponent(id)}/load-runs${options?.limit ? `?limit=${options.limit}` : ''}`, withCallOptions(undefined, options)),
    [],
  )

  const diagnoseScriptReplay = useCallback(
    (id: string, replay: CorrelationStep[], replaySessionId?: string) =>
      request<CorrelationDiagnoseResponse>(`/scripts/${id}/diagnose-replay`, {
        method: 'POST',
        body: JSON.stringify({ replay, replay_session_id: replaySessionId || undefined }),
      }),
    [],
  )

  const diagnoseCorrelations = useCallback(
    (recorded: CorrelationStep[], replay: CorrelationStep[]) =>
      request<CorrelationDiagnoseResponse>('/correlations/diagnose', { method: 'POST', body: JSON.stringify({ recorded, replay }) }),
    [],
  )

  const replayScript = useCallback(
    // runtime_overrides: a partial override row the controller applies to a clone of
    // the script (debugSessionOverrides.ts); omit `script` to replay the stored script.
    (id: string, payload?: { live_table_seeds?: import('../../types/replay').LiveTableSandboxSeed[]; group_name?: string; project_id?: string; replay_session_id?: string; variables?: Record<string, string>; ignore_think_time?: boolean; script?: ScriptDefinition; runtime_overrides?: PartialRuntimeSettingsOverride }) =>
      request<ScriptReplayResponse>(`/scripts/${id}/replay`, { method: 'POST', body: JSON.stringify(payload || {}) }),
    [],
  )

  const replayDraftScript = useCallback(
    (payload: { live_table_seeds?: import('../../types/replay').LiveTableSandboxSeed[]; script: ScriptDefinition; group_name?: string; project_id?: string; replay_session_id?: string; variables?: Record<string, string>; ignore_think_time?: boolean; runtime_overrides?: PartialRuntimeSettingsOverride }) =>
      request<ScriptReplayResponse>('/scripts/replay', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const startBrowserReplaySession = useCallback(
    (id: string, payload?: BrowserReplayStartRequest) =>
      request<BrowserReplayStartResponse>(`/scripts/${id}/browser-replay/sessions`, { method: 'POST', body: JSON.stringify(payload || {}) }),
    [],
  )

  const startDraftBrowserReplaySession = useCallback(
    (payload: BrowserReplayStartRequest & { script: ScriptDefinition }) =>
      request<BrowserReplayStartResponse>('/scripts/browser-replay/sessions', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const startScriptDebugSession = useCallback(
    (id: string, payload?: StoredScriptDebugStartBody) => {
      const body: StoredScriptDebugStartBody = payload || {}
      return request<ScriptDebugStartResponse>(`/scripts/${id}/debug/sessions`, { method: 'POST', body: JSON.stringify(body) })
    },
    [],
  )

  const startDraftScriptDebugSession = useCallback(
    (payload: DraftScriptDebugStartBody) => {
      const body: DraftScriptDebugStartBody = payload
      return request<ScriptDebugStartResponse>('/scripts/debug/sessions', { method: 'POST', body: JSON.stringify(body) })
    },
    [],
  )

  const preflightScriptDebugConcurrency = useCallback(
    (id: string, payload: ScriptDebugConcurrencyPreflightStoredBody) =>
      request<ScriptDebugConcurrencyPreflightResponse>(`/scripts/${id}/debug/concurrency/preflight`, {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    [],
  )

  const calibrateGoalScript = useCallback(
    // A 503 (with Retry-After) means the controller's global or per-project
    // probe limit is reached; callers tell the author to try again shortly.
    (id: string, payload: GoalCalibrationProbeRequest, options?: ApiCallOptions) =>
      request<GoalCalibrationProbeResponse>(`/scripts/${encodeURIComponent(id)}/calibrate-goal`, withCallOptions({
        method: 'POST',
        body: JSON.stringify(payload),
      }, options)),
    [],
  )

  const preflightDraftScriptDebugConcurrency = useCallback(
    (payload: ScriptDebugConcurrencyPreflightDraftBody) =>
      request<ScriptDebugConcurrencyPreflightResponse>('/scripts/debug/concurrency/preflight', {
        method: 'POST',
        body: JSON.stringify(payload),
      }),
    [],
  )

  const previewBrowserToHTTP = useCallback(
    (payload: BrowserToHTTPPreviewRequest) =>
      request<BrowserToHTTPPreviewResponse>('/scripts/browser-to-http/preview', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const getBrowserReplaySession = useCallback(
    (sessionId: string) => request<BrowserReplaySessionResponse>(`/browser-replay/sessions/${sessionId}`),
    [],
  )

  const stopBrowserReplaySession = useCallback(
    (sessionId: string) => request<BrowserReplaySessionResponse>(`/browser-replay/sessions/${sessionId}/stop`, { method: 'POST' }),
    [],
  )

  const pauseBrowserReplaySession = useCallback(
    (sessionId: string) => request<BrowserReplaySessionResponse>(`/browser-replay/sessions/${sessionId}/pause`, { method: 'POST' }),
    [],
  )

  const resumeBrowserReplaySession = useCallback(
    (sessionId: string) => request<BrowserReplaySessionResponse>(`/browser-replay/sessions/${sessionId}/resume`, { method: 'POST' }),
    [],
  )

  const getScriptDebugSession = useCallback(
    (sessionId: string, params?: { events_after?: number; logs_after?: number }) => {
      const query = new URLSearchParams()
      if (typeof params?.events_after === 'number' && Number.isInteger(params.events_after) && params.events_after >= 0) {
        query.set('events_after', String(params.events_after))
      }
      if (typeof params?.logs_after === 'number' && Number.isInteger(params.logs_after) && params.logs_after >= 0) {
        query.set('logs_after', String(params.logs_after))
      }
      const qs = query.toString()
      return request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}${qs ? `?${qs}` : ''}`)
    },
    [],
  )

  const stopScriptDebugSession = useCallback(
    (sessionId: string) => request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}/stop`, { method: 'POST' }),
    [],
  )

  const pauseScriptDebugSession = useCallback(
    (sessionId: string) => request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}/pause`, { method: 'POST' }),
    [],
  )

  const resumeScriptDebugSession = useCallback(
    (sessionId: string) => request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}/resume`, { method: 'POST' }),
    [],
  )

  const stepScriptDebugSession = useCallback(
    (sessionId: string, mode: ScriptDebugStepMode = 'into') => {
      const body: ScriptDebugStepRequestBody = { mode }
      return request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}/step`, { method: 'POST', body: JSON.stringify(body) })
    },
    [],
  )

  const updateScriptDebugBreakpoints = useCallback(
    (sessionId: string, breakpoints: ScriptDebugBreakpoint[]) => {
      const transportBreakpoints: ScriptDebugBreakpointsRequestBody['breakpoints'] = breakpoints.map(breakpoint => ({
        ...breakpoint,
        phase: breakpoint.phase as ScriptDebugBreakpointsRequestBody['breakpoints'][number]['phase'],
      }))
      const body: ScriptDebugBreakpointsRequestBody = { breakpoints: transportBreakpoints }
      return request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}/breakpoints`, { method: 'PATCH', body: JSON.stringify(body) })
    },
    [],
  )

  const updateScriptDebugOptions = useCallback(
    (sessionId: string, options: { break_on_failure?: boolean }) => {
      // Existing callers may send an empty object; retain that behavior while
      // deriving the accepted field and value type from the generated body.
      const body: Partial<ScriptDebugOptionsRequestBody> = options
      return request<ScriptDebugSessionResponse>(`/replay/sessions/${sessionId}/options`, { method: 'PATCH', body: JSON.stringify(body) })
    },
    [],
  )

  const exportScriptDebugSession = useCallback(
    async (sessionId: string, format: 'json' | 'log' | 'har' | 'csv' = 'json') => {
      const res = await apiFetch(`/replay/sessions/${sessionId}/export?format=${encodeURIComponent(format)}`)
      if (!res.ok) {
        const failure = await res.json().catch(() => null) as { error?: unknown } | null
        throw new Error(typeof failure?.error === 'string' ? failure.error : res.statusText || 'Failed to export script debugger session')
      }
      return format === 'log' ? res.text() : res.blob()
    },
    [],
  )

  const saveScriptDebugSession = useCallback(
    (sessionId: string, body: ScriptDebugSavedRunSaveRequest) =>
      request<ScriptDebugSavedRunSaveResponse>(`/script-debug/sessions/${encodeURIComponent(sessionId)}/save`, {
        method: 'POST',
        body: JSON.stringify(body),
      }),
    [],
  )

  const listScriptDebugRuns = useCallback(
    (scriptId: string, options?: { mode?: ScriptDebugSavedRunMode; limit?: number }) => {
      const params = new URLSearchParams()
      if (options?.mode) {
        params.set('mode', options.mode)
      }
      if (typeof options?.limit === 'number' && Number.isFinite(options.limit)) {
        params.set('limit', String(options.limit))
      }
      const query = params.toString()
      return request<ScriptDebugSavedRunListResponse>(
        `/scripts/${encodeURIComponent(scriptId)}/debug/runs${query ? `?${query}` : ''}`,
      )
    },
    [],
  )

  const getScriptDebugRun = useCallback(
    (scriptId: string, runId: string) =>
      request<ScriptDebugSavedRunDetailResponse>(
        `/scripts/${encodeURIComponent(scriptId)}/debug/runs/${encodeURIComponent(runId)}`,
      ),
    [],
  )

  const getScriptDebugRunEvidence = useCallback(
    (scriptId: string, runId: string) =>
      request<ScriptDebugSavedRunEvidenceResponse>(
        `/scripts/${encodeURIComponent(scriptId)}/debug/runs/${encodeURIComponent(runId)}/evidence`,
      ),
    [],
  )

  const exportScriptDebugRun = useCallback(
    async (scriptId: string, runId: string, format: 'json' | 'csv' = 'json'): Promise<{ blob: Blob; filename: string }> => {
      const res = await apiFetch(
        `/scripts/${encodeURIComponent(scriptId)}/debug/runs/${encodeURIComponent(runId)}/export?format=${encodeURIComponent(format)}`,
      )
      if (!res.ok) {
        const failure = await res.json().catch(() => null) as { error?: unknown } | null
        throw new Error(typeof failure?.error === 'string' ? failure.error : res.statusText || 'Failed to export saved debug run')
      }
      const fallback = `script-debug-run-${runId || 'run'}.${format}`
      const filename = downloadFilenameFromDisposition(res.headers.get('Content-Disposition'), fallback) || fallback
      return { blob: await res.blob(), filename }
    },
    [],
  )

  const deleteScriptDebugRun = useCallback(
    (scriptId: string, runId: string) =>
      request<void>(
        `/scripts/${encodeURIComponent(scriptId)}/debug/runs/${encodeURIComponent(runId)}`,
        { method: 'DELETE' },
      ),
    [],
  )

  const exportScript = useCallback(
    (id: string, outputDir?: string, filename?: string) =>
      request<ScriptExportResponse>(`/scripts/${id}/export`, {
        method: 'POST',
        body: JSON.stringify({ output_dir: outputDir, filename }),
      }),
    [],
  )

  const downloadScript = useCallback(async (id: string) => {
    const res = await apiFetch(`/scripts/${encodeURIComponent(id)}/download`)
    if (!res.ok) {
      throw new Error(res.statusText || 'Failed to download script')
    }
    return res.text()
  }, [])

  const importEnterpriseArchive = useCallback(
    async (file: File, options?: EnterpriseArchiveImportOptions): Promise<EnterpriseArchiveImportResult> => {
      const formData = new FormData()
      // The server authorizes scope before accepting archive bytes.
      if (options?.project_id) formData.append('project_id', options.project_id)
      if (options?.folder_files?.length) {
        options.folder_files.forEach(folderFile => {
          formData.append(`file:${encodeURIComponent(importFileLogicalPath(folderFile))}`, folderFile, folderFile.name)
        })
      } else formData.append('file', file)
      if (options?.har_file) formData.append('har_file', options.har_file)
      if (options?.supplemental_files?.length) {
        options.supplemental_files.forEach((supplementalFile) => {
          formData.append('supplemental_file', supplementalFile)
        })
      }
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.include_assertions) formData.append('include_assertions', 'true')
      if (options?.preserve_transactions !== undefined) formData.append('preserve_transactions', String(options.preserve_transactions))
      if (options?.migration_block_statuses?.length) formData.append('migration_block_statuses', options.migration_block_statuses.join(','))
      if (options?.archive_member) formData.append('archive_member', options.archive_member)
      if (options?.salesforce_native) formData.append('salesforce_native', 'true')
      if (options?.expire_draft) formData.append('expire_draft', 'true')

      // request keeps the deadline active through JSON body consumption.
      return request<EnterpriseArchiveImportResult>(canonicalImportURL('/scripts/import/enterprise-script-archive'), {
        method: 'POST',
        body: formData,
        timeoutMs: enterpriseArchiveImportTimeoutMs,
      }).then(restoreImportAliases).catch(rethrowEnterpriseArchiveReviewError)
    },
    [],
  )

  const validateEnterpriseArchiveImport = useCallback(
    async (file: File, options?: EnterpriseArchiveImportOptions): Promise<EnterpriseArchiveImportResult> => {
      const formData = new FormData()
      // The server authorizes scope before accepting archive bytes.
      if (options?.project_id) formData.append('project_id', options.project_id)
      if (options?.folder_files?.length) {
        options.folder_files.forEach(folderFile => {
          formData.append(`file:${encodeURIComponent(importFileLogicalPath(folderFile))}`, folderFile, folderFile.name)
        })
      } else formData.append('file', file)
      if (options?.har_file) formData.append('har_file', options.har_file)
      if (options?.supplemental_files?.length) {
        options.supplemental_files.forEach((supplementalFile) => {
          formData.append('supplemental_file', supplementalFile)
        })
      }
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.include_assertions) formData.append('include_assertions', 'true')
      if (options?.preserve_transactions !== undefined) formData.append('preserve_transactions', String(options.preserve_transactions))
      if (options?.migration_block_statuses?.length) formData.append('migration_block_statuses', options.migration_block_statuses.join(','))
      if (options?.archive_member) formData.append('archive_member', options.archive_member)
      if (options?.salesforce_native) formData.append('salesforce_native', 'true')
      if (options?.expire_draft) formData.append('expire_draft', 'true')

      return request<EnterpriseArchiveImportResult>(canonicalImportURL('/scripts/import/enterprise-script-archive/validate'), {
        method: 'POST',
        body: formData,
        timeoutMs: enterpriseArchiveImportTimeoutMs,
      }).then(restoreImportAliases).catch(rethrowEnterpriseArchiveReviewError)
    },
    [],
  )

  const getEnterpriseArchiveSupportMatrix = useCallback(
    () => request<EnterpriseArchiveSupportMatrixResponse>('/scripts/import/enterprise-script-archive/support-matrix'),
    [],
  )

  const importJMeter = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; include_assertions?: boolean; scenario_draft?: boolean; project_id?: string; time_mode?: string; timezone?: string; variable_bindings?: Record<string, string> }): Promise<JMeterImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.include_assertions) formData.append('include_assertions', 'true')
      if (options?.scenario_draft) formData.append('scenario_draft', 'true')
      if (options?.time_mode) formData.append('time_mode', options.time_mode)
      if (options?.timezone) formData.append('timezone', options.timezone)
      if (options?.variable_bindings) formData.append('variable_bindings', JSON.stringify(options.variable_bindings))

      return postCanonicalMultipartImport<JMeterImportResult>('/scripts/import/jmeter', formData)
    },
    [],
  )

  const validateJMeterImport = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; include_assertions?: boolean; scenario_draft?: boolean; project_id?: string; time_mode?: string; timezone?: string; variable_bindings?: Record<string, string> }): Promise<JMeterImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.include_assertions) formData.append('include_assertions', 'true')
      if (options?.scenario_draft) formData.append('scenario_draft', 'true')
      if (options?.time_mode) formData.append('time_mode', options.time_mode)
      if (options?.timezone) formData.append('timezone', options.timezone)
      if (options?.variable_bindings) formData.append('variable_bindings', JSON.stringify(options.variable_bindings))

      return postCanonicalMultipartImport<JMeterImportResult>('/scripts/import/jmeter/validate', formData)
    },
    [],
  )

  const getJMeterSupportMatrix = useCallback(
    () => request<JMeterSupportMatrixResponse>('/scripts/import/jmeter/support-matrix'),
    [],
  )

  const getDevWebSupportMatrix = useCallback(
    () => request<DevWebSupportMatrixResponse>('/scripts/import/devweb/support-matrix'),
    [],
  )

  const getK6SupportMatrix = useCallback(
    () => request<K6SupportMatrixResponse>('/scripts/import/k6/support-matrix'),
    [],
  )

  const getCloudTestSupportMatrix = useCallback(
    () => request<CloudTestSupportMatrixResponse>('/scripts/import/cloudtest/support-matrix'),
    [],
  )

  const getRAMLSupportMatrix = useCallback(
    () => request<RAMLSupportMatrixResponse>('/scripts/import/raml/support-matrix'),
    [],
  )

  const getOpenAPISupportMatrix = useCallback(
    () => request<OpenAPISupportMatrixResponse>('/scripts/import/openapi/support-matrix'),
    [],
  )

  const getAsyncAPISupportMatrix = useCallback(
    () => request<AsyncAPISupportMatrixResponse>('/scripts/import/asyncapi/support-matrix'),
    [],
  )

  const getPostmanSupportMatrix = useCallback(
    () => request<PostmanSupportMatrixResponse>('/scripts/import/postman/support-matrix'),
    [],
  )

  const getEventHubsCaptureSupportMatrix = useCallback(
    () => request<EventHubsCaptureSupportMatrixResponse>('/scripts/import/eventhubs-capture/support-matrix'),
    [],
  )

  const getBrokerConfigSupportMatrix = useCallback(
    () => request<BrokerConfigSupportMatrixResponse>('/scripts/import/broker-config/support-matrix'),
    [],
  )

  const getOracleEBusinessSupportMatrix = useCallback(
    () => request<OracleEBusinessSupportMatrixResponse>('/scripts/import/oracle-ebusiness/support-matrix'),
    [],
  )

  const repairJMeterBatch = useCallback(
    (payload: JMeterBatchRepairRequest, apply = false) => apply
      ? request<JMeterBatchRepairResponse>('/scripts/import/repairs/apply', { method: 'POST', body: JSON.stringify(payload) })
      : request<JMeterBatchRepairResponse>('/scripts/import/repairs/preview', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const saveJMeterImport = useCallback(
    (payload: SaveJMeterImportRequest) =>
      request<SaveJMeterImportResponse>('/scripts/import/jmeter/save', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const saveEnterpriseArchiveImport = useCallback(
    (payload: SaveEnterpriseArchiveImportRequest) =>
      request<SaveEnterpriseArchiveImportResponse>('/scripts/import/enterprise-script-archive/save', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const savePostmanImport = useCallback(
    (payload: SavePostmanImportRequest) =>
      request<SavePostmanImportResponse>('/scripts/import/postman/save', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const commitOpenAPIImport = useCallback(
    (payload: CommitOpenAPIImportRequest) =>
      request<CommitOpenAPIImportResponse>('/scripts/import/openapi/commit', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const commitAsyncAPIImport = useCallback(
    (payload: CommitAsyncAPIImportRequest) =>
      request<CommitAsyncAPIImportResponse>('/scripts/import/asyncapi/commit', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const commitAsyncAPIImportBatch = useCallback(
    (payload: CommitAsyncAPIImportBatchRequest) =>
      request<CommitAsyncAPIImportBatchResponse>('/scripts/import/asyncapi/commit-batch', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const commitGenericImportBatch = useCallback(
    (payload: CommitGenericImportBatchRequest) =>
      request<CommitGenericImportBatchResponse>('/scripts/import/commit-batch', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const importSample = useCallback(
    (data: {
      name?: string
      project_id?: string
      format: string
      content: string
      response_content?: string
      options?: {
        base_url?: string
        include_assertions?: boolean
        infer_extractors?: boolean
        sanitize_sensitive?: boolean
        include_static_assets?: boolean
        http_version_mode?: 'upgrade' | 'exact' | 'inherit'
      }
    }) => request<SampleImportResult>(canonicalImportURL('/scripts/import/sample'), { method: 'POST', body: JSON.stringify(data) }).then(restoreImportAliases),
    [],
  )

  const uploadImportAsset = useCallback(
    async (importId: string, file: File, options?: { project_id?: string; name?: string; asset_name?: string; content_type?: string }): Promise<ImportAssetUploadResponse> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.asset_name) formData.append('asset_name', options.asset_name)
      if (options?.content_type) formData.append('content_type', options.content_type)
      const query = options?.project_id ? `?project_id=${encodeURIComponent(options.project_id)}` : ''
      const res = await apiFetch(`/scripts/import/${encodeURIComponent(importId)}/assets/upload${query}`, {
        method: 'POST',
        body: formData,
      })
      if (!res.ok) {
        throw new Error(await errorMessageFromResponse(res))
      }
      return res.json() as Promise<ImportAssetUploadResponse>
    },
    [],
  )

  const uploadJavaClasspathJar = useCallback(
    async (importId: string, file: File, options: { project_id: string; entry?: string }): Promise<JavaClasspathAssetUploadResponse> => {
      const formData = new FormData()
      formData.append('file', file)
      if (options.entry) formData.append('entry', options.entry)
      formData.append('project_id', options.project_id)
      // project_id is passed in the query so authorization resolves without
      // consuming the multipart body (the server streams the JAR to disk).
      const query = `?project_id=${encodeURIComponent(options.project_id)}`
      const res = await apiFetch(`/scripts/import/${encodeURIComponent(importId)}/java-classpath/upload${query}`, {
        method: 'POST',
        body: formData,
      })
      if (!res.ok) {
        throw new Error(await errorMessageFromResponse(res))
      }
      return res.json() as Promise<JavaClasspathAssetUploadResponse>
    },
    [],
  )

  // The file goes to the device cloud only when a run or debug session of a
  // script that names it is prepared.
  const uploadDeviceApp = useCallback(
    async (file: File, options: { project_id: string }): Promise<JavaClasspathAssetUploadResponse> => {
      // An app belongs to no import, so the route's import id is a fixed word.
      const importId = 'device-app'
      const formData = new FormData()
      formData.append('file', file)
      const query = `?project_id=${encodeURIComponent(options.project_id)}`
      const res = await apiFetch(`/scripts/import/${encodeURIComponent(importId)}/device-app/upload${query}`, { method: 'POST', body: formData })
      if (!res.ok) {
        throw new Error(await errorMessageFromResponse(res))
      }
      return res.json() as Promise<JavaClasspathAssetUploadResponse>
    },
    [],
  )

  const compileJavaSource = useCallback(
    async (importId: string, body: JavaCompileRequest): Promise<JavaCompileResponse> => {
      const query = `?project_id=${encodeURIComponent(body.project_id)}`
      const res = await apiFetch(`/scripts/import/${encodeURIComponent(importId)}/java-compile${query}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      if (!res.ok) {
        const failure = await res.json().catch(() => null) as { error?: string; code?: string; diagnostics?: JavaCompileDiagnostic[]; unavailable_classpath?: string[] } | null
        throw new JavaCompileError(
          failure?.error || `Compile failed (${res.status})`,
          failure?.code || '',
          failure?.diagnostics || [],
          failure?.unavailable_classpath || [],
        )
      }
      return res.json() as Promise<JavaCompileResponse>
    },
    [],
  )

  const importDevWeb = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string }): Promise<DevWebImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      return postCanonicalMultipartImport<DevWebImportResult>('/scripts/import/devweb', formData)
    },
    [],
  )

  const importK6 = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string }): Promise<K6ImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.name) formData.append('script_name', options.name)

      return postCanonicalMultipartImport<K6ImportResult>('/scripts/import/k6', formData)
    },
    [],
  )

  const importCloudTest = useCallback(
    async (file: File, options?: { project_id?: string }): Promise<CloudTestImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)

      return postCanonicalMultipartImport<CloudTestImportResult>('/scripts/import/cloudtest', formData)
    },
    [],
  )

  const importEventHubsCapture = useCallback(
    async (file: File, options?: { project_id?: string; event_hub?: string; max_events?: number }): Promise<EventHubsCaptureImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      const query = new URLSearchParams()
      if (options?.event_hub) query.set('event_hub', options.event_hub)
      if (typeof options?.max_events === 'number') query.set('max_events', String(options.max_events))
      const suffix = query.toString()

      return postCanonicalMultipartImport<EventHubsCaptureImportResult>(
        `/scripts/import/eventhubs-capture${suffix ? `?${suffix}` : ''}`,
        formData,
      )
    },
    [],
  )

  const importBrokerConfig = useCallback(
    async (file: File, options?: { project_id?: string; format?: string; max_destinations?: number }): Promise<BrokerConfigImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      const query = new URLSearchParams()
      if (options?.format) query.set('format', options.format)
      if (typeof options?.max_destinations === 'number') query.set('max_destinations', String(options.max_destinations))
      const suffix = query.toString()

      return postCanonicalMultipartImport<BrokerConfigImportResult>(
        `/scripts/import/broker-config${suffix ? `?${suffix}` : ''}`,
        formData,
      )
    },
    [],
  )

  const importHAR = useCallback(
    async (file: File, options?: {
      name?: string
      base_url?: string
      project_id?: string
      include_static_assets?: boolean
      secondary_file?: File
      artifact_mode?: string
      retention_days?: number
      redact_sensitive?: boolean
      salesforce_native?: boolean
      agentforce_transform?: boolean
      salvage_truncated?: boolean
      http_version_mode?: 'upgrade' | 'exact' | 'inherit'
      /** Time each user step (split at recorded pauses) as a transaction. */
      step_transactions?: boolean
      /** Replay the requests the browser had in flight together concurrently. */
      recorded_concurrency?: boolean
      /** Omit browser client-telemetry beacons (e.g. Aura InstrumentationBeacon / o11y). */
      filter_client_telemetry?: boolean
      /**
       * Inspects and converts without retaining full source texts or allocating
       * a source-secret session. A credential-preserving draft still receives a
       * short-lived save attestation (import_draft_expires_at), so the reviewed
       * draft stays savable without a second upload.
       */
      validate_only?: boolean
      signal?: AbortSignal
      timeoutMs?: number
    }): Promise<HARImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.include_static_assets) formData.append('include_static_assets', 'true')
      if (options?.secondary_file) formData.append('secondary_file', options.secondary_file)
      if (options?.artifact_mode) formData.append('artifact_mode', options.artifact_mode)
      if (typeof options?.retention_days === 'number') formData.append('retention_days', String(options.retention_days))
      if (typeof options?.redact_sensitive === 'boolean') formData.append('redact_sensitive', options.redact_sensitive ? 'true' : 'false')
      if (options?.salvage_truncated) formData.append('salvage_truncated', 'true')
      if (options?.http_version_mode) formData.append('http_version_mode', options.http_version_mode)
      if (typeof options?.step_transactions === 'boolean') formData.append('step_transactions', options.step_transactions ? 'true' : 'false')
      if (typeof options?.recorded_concurrency === 'boolean') formData.append('recorded_concurrency', options.recorded_concurrency ? 'true' : 'false')
      if (typeof options?.filter_client_telemetry === 'boolean') formData.append('filter_client_telemetry', options.filter_client_telemetry ? 'true' : 'false')
      if (options?.validate_only) formData.append('validate_only', 'true')

      const query = new URLSearchParams()
      if (options?.project_id) query.set('project_id', options.project_id)
      if (options?.salesforce_native === false) query.set('salesforce_native', 'false')
      if (options?.agentforce_transform) query.set('agentforce_transform', 'true')
      if (options?.validate_only) query.set('validate_only', 'true')
      const suffix = query.toString()
      // A caller abort surfaces as the fetch AbortError; only this request's
      // own deadline becomes the actionable timeout message.
      const timeoutMs = options?.timeoutMs ?? harImportTimeoutMs(file.size + (options?.secondary_file?.size ?? 0))
      const deadline = startHARImportDeadline(timeoutMs, options?.signal)
      try {
        const res = await deadline.within(apiFetch(canonicalImportURL(`/scripts/import/har${suffix ? `?${suffix}` : ''}`), {
          method: 'POST',
          body: formData,
          signal: deadline.signal,
        }))
        if (!res.ok) {
          throw new Error(await deadline.within(errorMessageFromResponse(res)))
        }
        return restoreImportAliases(await deadline.within(res.json() as Promise<HARImportResult>))
      } catch (error) {
        if (deadline.timedOut()) throw new Error(harImportTimeoutMessage(timeoutMs))
        throw error
      } finally {
        deadline.clear()
      }
    },
    [],
  )

  const importSalesforce = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string; agentforce_transform?: boolean; signal?: AbortSignal; timeoutMs?: number }): Promise<SalesforceImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      const query = new URLSearchParams()
      if (options?.project_id) query.set('project_id', options.project_id)
      if (options?.agentforce_transform) query.set('agentforce_transform', 'true')
      const suffix = query.toString()
      // The controller gives Salesforce HAR imports the same upload and
      // processing windows as HAR imports, so the same deadline applies.
      const timeoutMs = options?.timeoutMs ?? harImportTimeoutMs(file.size)
      const deadline = startHARImportDeadline(timeoutMs, options?.signal, 'salesforce')
      try {
        const res = await deadline.within(apiFetch(canonicalImportURL(`/scripts/import/salesforce${suffix ? `?${suffix}` : ''}`), {
          method: 'POST',
          body: formData,
          signal: deadline.signal,
        }))
        if (!res.ok) {
          throw new Error(await deadline.within(errorMessageFromResponse(res)))
        }
        return restoreImportAliases(await deadline.within(res.json() as Promise<SalesforceImportResult>))
      } catch (error) {
        if (deadline.timedOut()) throw new Error(harImportTimeoutMessage(timeoutMs, 'salesforce'))
        throw error
      } finally {
        deadline.clear()
      }
    },
    [],
  )

  const reviewOracleEBusiness = useCallback(
    (payload: OracleEBusinessReviewRequest) =>
      request<OracleEBusinessReviewResponse>('/scripts/import/oracle-ebusiness/review', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const importBrowserRecording = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string }): Promise<BrowserRecordingImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      return postCanonicalMultipartImport<BrowserRecordingImportResult>('/scripts/import/recorder', formData)
    },
    [],
  )

  const validateBrowserRecordingImport = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string }): Promise<BrowserRecordingImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      return postCanonicalMultipartImport<BrowserRecordingImportResult>('/scripts/import/recorder/validate', formData)
    },
    [],
  )

  const replayBrowserRecordingImport = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string }): Promise<BrowserRecordingImportResult & BrowserReplayStartResponse> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      return postCanonicalMultipartImport<BrowserRecordingImportResult & BrowserReplayStartResponse>('/scripts/import/recorder/replay', formData)
    },
    [],
  )

  const importOpenAPI = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string; agentforce_transform?: boolean }): Promise<OpenAPIImportResult> => {
      const formData = new FormData()
      // Authorize the project before the server consumes uploaded bytes.
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('script_name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      return postCanonicalMultipartImport<OpenAPIImportResult>(
        `/scripts/import/openapi${options?.agentforce_transform ? '?agentforce_transform=true' : ''}`,
        formData,
      )
    },
    [],
  )

  const importRAML = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; project_id?: string; agentforce_transform?: boolean }): Promise<RAMLImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('script_name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)

      return postCanonicalMultipartImport<RAMLImportResult>(
        `/scripts/import/raml${options?.agentforce_transform ? '?agentforce_transform=true' : ''}`,
        formData,
      )
    },
    [],
  )

  const importPostmanUpload = useCallback(
    async (endpoint: '/scripts/import/postman' | '/scripts/import/postman/validate', file: File, options?: PostmanImportOptions): Promise<PostmanImportResult> => {
      const formData = new FormData()
      // Authorization reads only fields before the first file.
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('script_name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.environment_file) formData.append('environment', options.environment_file)
      if (options?.include_assertions !== undefined) formData.append('include_assertions', String(options.include_assertions))
      if (options?.sanitize_sensitive !== undefined) formData.append('sanitize_sensitive', String(options.sanitize_sensitive))
      if (options?.use_parameter_data_source !== undefined) formData.append('use_parameter_data_source', String(options.use_parameter_data_source))
      if (options?.default_think_time_ms !== undefined) formData.append('default_think_time_ms', String(options.default_think_time_ms))

      const query = new URLSearchParams()
      if (options?.project_id) query.set('project_id', options.project_id)
      if (options?.agentforce_transform) query.set('agentforce_transform', 'true')
      return postCanonicalMultipartImport<PostmanImportResult>(`${endpoint}${query.size ? `?${query}` : ''}`, formData)
    },
    [],
  )

  const importPostman = useCallback(
    (file: File, options?: PostmanImportOptions): Promise<PostmanImportResult> =>
      importPostmanUpload('/scripts/import/postman', file, options),
    [importPostmanUpload],
  )

  const validatePostmanImport = useCallback(
    (file: File, options?: PostmanImportOptions): Promise<PostmanImportResult> =>
      importPostmanUpload('/scripts/import/postman/validate', file, options),
    [importPostmanUpload],
  )

  const importWSDL = useCallback(
    async (file: File, options?: { name?: string; base_url?: string; soap_version?: string; project_id?: string }): Promise<WSDLImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('script_name', options.name)
      if (options?.base_url) formData.append('base_url', options.base_url)
      if (options?.soap_version) formData.append('soap_version', options.soap_version)

      return postCanonicalMultipartImport<WSDLImportResult>('/scripts/import/wsdl', formData)
    },
    [],
  )

  const importAsyncAPI = useCallback(
    async (file: File, options?: {
      name?: string
      project_id?: string
      brokers?: string
      channels?: string
      mock?: boolean
      include_assertions?: boolean
      default_think_time_ms?: number
      schema_registry_url?: string
      schema_id?: number
      subject?: string
      serialization?: string
    }): Promise<AsyncAPIImportResult> => {
      const formData = new FormData()
      if (options?.project_id) formData.append('project_id', options.project_id)
      formData.append('file', file)
      if (options?.name) formData.append('script_name', options.name)
      if (options?.brokers) formData.append('brokers', options.brokers)
      if (options?.channels) formData.append('channels', options.channels)
      if (typeof options?.mock === 'boolean') formData.append('mock', String(options.mock))
      if (typeof options?.include_assertions === 'boolean') formData.append('include_assertions', String(options.include_assertions))
      if (typeof options?.default_think_time_ms === 'number') formData.append('default_think_time_ms', String(options.default_think_time_ms))
      if (options?.schema_registry_url) formData.append('schema_registry_url', options.schema_registry_url)
      if (typeof options?.schema_id === 'number' && Number.isFinite(options.schema_id) && options.schema_id > 0) formData.append('schema_id', String(options.schema_id))
      if (options?.subject) formData.append('subject', options.subject)
      if (options?.serialization) formData.append('serialization', options.serialization)

      return postCanonicalMultipartImport<AsyncAPIImportResult>('/scripts/import/asyncapi', formData)
    },
    [],
  )

  const getBrunoSupportMatrix = useCallback(
    () => request<BrunoSupportMatrixResponse>('/scripts/import/bruno/support-matrix'),
    [],
  )

  const inspectBrunoImport = useCallback(
    async (
      files: File[],
      options: {
        project_id: string
        output_mode?: 'native_requests'
      },
    ): Promise<BrunoInspectResponse> => {
      if (files.length === 0) throw new Error('At least one Bruno source file is required.')
      const formData = new FormData()
      formData.append('project_id', options.project_id)
      formData.append('options', JSON.stringify({ output_mode: 'native_requests' }))
      const directoryUpload = files.length > 1 || files.some(file => Boolean(file.webkitRelativePath))
      files.forEach(file => {
        const relative = importFileLogicalPath(file)
        const field = directoryUpload ? `file:${encodeURIComponent(relative)}` : 'file'
        formData.append(field, file, file.name)
      })
	      const response = await apiFetch(`/scripts/import/bruno/inspect?project_id=${encodeURIComponent(options.project_id)}`, { method: 'POST', body: formData })
      if (!response.ok) {
        const payload = await response.json().catch(() => ({ error: response.statusText }))
        const message = typeof payload?.error === 'string' ? payload.error : response.statusText
        throw new ApiError(message, response.status, payload, response.headers.get(REQUEST_ID_HEADER))
      }
      return response.json() as Promise<BrunoInspectResponse>
    },
    [],
  )

  const getBrunoImportSessionSource = useCallback(
    async (importSessionId: string, projectId: string, sourcePath: string): Promise<string> => {
      const query = new URLSearchParams({ project_id: projectId, path: sourcePath })
      const response = await apiFetch(`/scripts/import/bruno/sessions/${encodeURIComponent(importSessionId)}/source?${query.toString()}`)
      if (!response.ok) {
        const payload = await response.json().catch(() => ({ error: response.statusText }))
        const message = typeof payload?.error === 'string' ? payload.error : response.statusText
        throw new ApiError(message, response.status, payload, response.headers.get(REQUEST_ID_HEADER))
      }
      return response.text()
    },
    [],
  )

  const commitBrunoImport = useCallback(
    async (payload: CommitBrunoImportRequest): Promise<CommitBrunoImportResponse> => {
      const response = await apiFetch('/scripts/import/bruno/commit', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      })
      if (!response.ok) {
        const errorPayload = await response.json().catch(() => ({ error: response.statusText }))
        const message = typeof errorPayload?.error === 'string' ? errorPayload.error : response.statusText
        throw new ApiError(message, response.status, errorPayload, response.headers.get(REQUEST_ID_HEADER))
      }
      const result = await response.json() as CommitBrunoImportResponse
      if (!result || typeof result !== 'object') {
        throw new Error('Bruno commit response must be a JSON object.')
      }
      return {
        ...result,
        _http_status: response.status,
      } as CommitBrunoImportResponse
    },
    [],
  )

  const listBrunoRevisions = useCallback(
    (scriptId: string) =>
      request<{ revisions: ImportSourceRevision[]; count: number }>(`/scripts/${scriptId}/imports/revisions`),
    [],
  )

  const rollbackBrunoRevision = useCallback(
    (scriptId: string, revisionId: string, expectedActiveRevisionId?: string) =>
      request<{ revision: ImportSourceRevision }>(`/scripts/${scriptId}/imports/rollback`, {
        method: 'POST',
        body: JSON.stringify({
          revision_id: revisionId,
          expected_active_revision_id: expectedActiveRevisionId,
        }),
      }),
    [],
  )

  const applyImportTransport = useCallback(
    (payload: ApplyImportTransportRequest) =>
      request<ApplyImportTransportResponse>('/scripts/import/transport/apply', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const excludeImportDraftActions = useCallback(
    (payload: ExcludeImportDraftActionsRequest) =>
      request<ExcludeImportDraftActionsResponse>('/scripts/import/exclude-actions', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const applyImportParameterization = useCallback(
    (payload: ApplyParameterizationRequest) =>
      request<ApplyParameterizationResponse>('/scripts/import/parameterize/apply', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  // Collection-wide values entered once during import review. Unlike
  // parameterization, this applies across every script of a multi-script import
  // in one round trip, because one value can touch all of them.
  const applyImportSharedValues = useCallback(
    (payload: ApplySharedValuesRequest) =>
      request<ApplySharedValuesResponse>('/scripts/import/shared-values/apply', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  const applySecretBindings = useCallback(
    (payload: ApplySecretBindingsRequest) =>
      request<ApplySecretBindingsResponse>('/scripts/secret-bindings/apply', { method: 'POST', body: JSON.stringify(payload) }),
    [],
  )

  // Run the deterministic parameterization engine over a saved script (editor "Deep scan").
  // The note explains correlations are out of scope without captured observations.
  const suggestParameterization = useCallback(
    (scriptId: string) =>
      request<Parameterization & { note?: string }>(`/scripts/${scriptId}/parameterize/suggest`, { method: 'POST' }),
    [],
  )

  const listScenarios = useCallback((projectId?: string, archiveState?: "active" | "archived" | "all") => request<ScenarioListResponse>(`/scenarios${buildScenarioQuery(projectId)}${archiveState ? `${projectId ? "&" : "?"}archive_state=${archiveState}` : ""}`), [])

  const createScenario = useCallback(
    (data: ScenarioUpsertRequest, options?: ApiCallOptions) => request<StoredScenario>('/scenarios', withCallOptions({ method: 'POST', body: JSON.stringify(data) }, options)),
    [],
  )

  const createScenarioKeyed = useCallback(
    (data: ScenarioUpsertRequest, key: string) => keyedAuthoringCreate<StoredScenario>('/scenarios', JSON.stringify(data), key, 'scenario'),
    [],
  )

  const getScenario = useCallback((id: string) => request<StoredScenario>(`/scenarios/${id}`), [])

  // A scenario save presents the baseline its draft was loaded from and
  // returns the committed scenario, whose projection is the next baseline.
  const updateScenario = useCallback(async (id: string, data: ScenarioUpsertRequest, baseline: ScenarioAuthoringBaseline): Promise<StoredScenario> => {
    const admitted = admitScenarioAuthoringBaseline(baseline?.projection, baseline?.etag ?? null, id, data.project_id || undefined)
    const response = await requestWithResponse<StoredScenario>(`/scenarios/${encodeURIComponent(id)}`, {
      method: 'PUT', headers: { 'If-Match': admitted.etag }, body: JSON.stringify(data),
    })
    if (response.headers.get('X-APEX-Scenario-Save-Mode') !== 'conditioned' || response.body?.id !== id) throw new ScenarioSaveOutcomeUnknown()
    baselineFromSavedScenario(response.body, admitted.projection.project_id)
    return response.body
  }, [])

  // Deleting a listed scenario re-reads it first: a scenario whose authored
  // fields changed (its update time) since the user confirmed is refused
  // locally, and the delete carries the current tag. Placement and
  // monitor-binding changes do not move the update time.
  const deleteScenario = useCallback(async (id: string, observedUpdatedAt?: string) => {
    const headers = await scenarioPrecondition(id, observedUpdatedAt)
    return request<ScenarioDeleteResponse>(`/scenarios/${encodeURIComponent(id)}`, { method: 'DELETE', ...(headers ? { headers } : {}) })
  }, [])

  const listScenarioResults = useCallback(
    (id: string, params?: { application_id?: string; release_id?: string }) => {
      const query = new URLSearchParams()
      if (params?.application_id) query.set('application_id', params.application_id)
      if (params?.release_id) query.set('release_id', params.release_id)
      const suffix = query.toString()
      return request<ScenarioResultsResponse>(`/scenarios/${id}/results${suffix ? `?${suffix}` : ''}`)
    },
    [],
  )

  const listDataPools = useCallback(
    (projectId?: string, includeArchived = false) => {
      const query = new URLSearchParams()
      if (projectId) query.set('project_id', projectId)
      if (includeArchived) query.set('include_archived', 'true')
      const suffix = query.toString()
      return request<DataPoolListResponse>(`/data-pools${suffix ? `?${suffix}` : ''}`)
    },
    [],
  )

  const createDataPool = useCallback(
    (data: DataPoolUpsertRequest) => request<SharedDataPool>('/data-pools', { method: 'POST', body: JSON.stringify(data) }),
    [],
  )

  const getDataPool = useCallback((id: string, page?: DataPoolRowsPageOptions) => {
    const query = new URLSearchParams()
    if (page?.limit !== undefined) query.set('limit', String(page.limit))
    if (page?.offset !== undefined) query.set('offset', String(page.offset))
    const search = page?.search?.trim() ?? ''
    const searchColumn = page?.searchColumn?.trim() ?? ''
    const filterEntries = Object.entries(page?.filters ?? {}).filter(([, vals]) => Array.isArray(vals) && vals.length > 0)
    const hasFilters = filterEntries.length > 0
    const facets = Boolean(page?.facets)
    const sort = page?.sort?.trim() ?? ''
    const queries = search !== '' || searchColumn !== '' || hasFilters || facets || sort !== '' || !!page?.revision
    if (search) query.set('search', search)
    if (searchColumn) query.set('search_column', searchColumn)
    if (hasFilters) query.set('filters', JSON.stringify(Object.fromEntries(filterEntries)))
    if (facets) query.set('facets', 'true')
    if (sort) {
      query.set('sort', sort)
      if (page?.order) query.set('order', page.order)
    }
    if (page?.revision) query.set('revision', page.revision)
    // An explicitly empty cursor selects the first keyset page. Omitting the
    // field preserves the legacy bounded details request for other consumers.
    // The server refuses a cursor beside search, filters, facets, sort or revision,
    // so an empty (first-page) cursor is left out when any of them is set. A real
    // cursor is sent anyway: the server's 400 beats silently restarting at
    // the first page.
    if (page?.cursor !== undefined && (!queries || page.cursor !== '')) query.set('cursor', page.cursor)
    // Opt-in: the columns a run reads, from a bounded scan of every row.
    if (page?.runColumns) query.set('run_columns', 'true')
    const suffix = query.toString()
    return request<DataPoolDetailsResponse>(`/data-pools/${encodeURIComponent(id)}${suffix ? `?${suffix}` : ''}`)
  }, [])

  const updateDataPool = useCallback(
    (id: string, data: DataPoolUpdateRequest) => request<SharedDataPool>(`/data-pools/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(data) }),
    [],
  )

  const deleteDataPool = useCallback((id: string, expect?: DataPoolExpectation) => request<DataPoolDeleteResponse>(`/data-pools/${encodeURIComponent(id)}${dataPoolExpectationQuery(expect)}`, { method: 'DELETE' }), [])

  const createDataPoolRow = useCallback(
    (poolId: string, data: DataPoolRowUpsertRequest) => request<SharedDataPoolRow>(`/data-pools/${encodeURIComponent(poolId)}/rows`, { method: 'POST', body: JSON.stringify(data) }),
    [],
  )

  const updateDataPoolRow = useCallback(
    (poolId: string, rowId: string, data: DataPoolRowUpdateRequest) => request<SharedDataPoolRow>(`/data-pools/${encodeURIComponent(poolId)}/rows/${encodeURIComponent(rowId)}`, { method: 'PUT', body: JSON.stringify(data) }),
    [],
  )

  const deleteDataPoolRow = useCallback((poolId: string, rowId: string) => request<DataPoolDeleteResponse>(`/data-pools/${encodeURIComponent(poolId)}/rows/${encodeURIComponent(rowId)}`, { method: 'DELETE' }), [])

  const commitDataPoolChanges = useCallback(
    (poolId: string, body: DataPoolCommitRequest) => request<DataPoolCommitResponse>(`/data-pools/${encodeURIComponent(poolId)}/commit`, { method: 'POST', body: JSON.stringify(body) }),
    [],
  )

  const importDataPoolRows = useCallback(
    async (poolId: string, file: File, options?: DataPoolImportOptions): Promise<DataPoolImportResult> => {
      const formData = new FormData()
      formData.append('file', file)
      if (options?.mode) formData.append('mode', options.mode)
      if (options?.delimiter) formData.append('delimiter', options.delimiter)
      if (options?.header === false) formData.append('header', 'false')
      if (options?.columns?.length) formData.append('columns', options.columns.join(','))
      if (options?.dryRun) formData.append('dry_run', 'true')
      if (options?.ifUpdatedAt) formData.append('if_updated_at', options.ifUpdatedAt)
      if (options?.ifRowsRevision) formData.append('if_rows_revision', options.ifRowsRevision)
      if (options?.ifColumns) formData.append('if_columns', JSON.stringify(options.ifColumns))
      const res = await apiFetch(`/data-pools/${encodeURIComponent(poolId)}/rows/import`, { method: 'POST', body: formData })
      if (!res.ok) {
        // With its status: a 409 says the data pool changed meanwhile.
        throw new ApiError(await errorMessageFromResponse(res), res.status)
      }
      return res.json() as Promise<DataPoolImportResult>
    },
    [],
  )

  const exportDataPoolRows = useCallback(
    async (poolId: string, status?: 'active' | 'all'): Promise<{ blob: Blob; filename: string | null }> => {
      const query = status && status !== 'all' ? `?status=${status}` : ''
      const res = await apiFetch(`/data-pools/${encodeURIComponent(poolId)}/rows/export${query}`)
      if (!res.ok) {
        throw new Error(await errorMessageFromResponse(res))
      }
      const filename = downloadFilenameFromDisposition(res.headers.get('Content-Disposition'), '')
      return { blob: await res.blob(), filename: filename || null }
    },
    [],
  )

  const listScenarioDataPools = useCallback((scenarioId: string) => request<ScenarioDataPoolResponse>(`/scenarios/${scenarioId}/data-pools`), [])


  return useMemo(
    () => ({
      listScripts,
      createScript,
      createScriptKeyed,
      getScript,
      getScriptAuthoring,
      updateScript,
      previewScriptRepair,
      applyScriptRepair,
      deleteScript,
      moveScript,
      replaceLibraryAssignment,
      validateScript,
      getScriptSecretStatus,
      rebindScriptSecretReference,
      cloneScriptDraft,
      migrateImportSecrets,
      discardImportSecretSession,
      validateDraftScript,
      getScriptValidationContext,
      listAuthoringCapabilities,
      listAuthoringTemplates,
      listAuthoringComponents,
      createAuthoringComponent,
      deleteAuthoringComponent,
      listAuthoringSessions,
      createAuthoringSession,
      approveAuthoringSession,
      deleteAuthoringSession,
      previewAuthoringCorrelation,
      getScriptRecordingStatus,
      listScriptLoadRuns,
      diagnoseScriptReplay,
      diagnoseCorrelations,
      replayScript,
      replayDraftScript,
      startBrowserReplaySession,
      startDraftBrowserReplaySession,
      startScriptDebugSession,
      startDraftScriptDebugSession,
      preflightScriptDebugConcurrency,
      preflightDraftScriptDebugConcurrency,
      calibrateGoalScript,
      previewBrowserToHTTP,
      getBrowserReplaySession,
      stopBrowserReplaySession,
      pauseBrowserReplaySession,
      resumeBrowserReplaySession,
      getScriptDebugSession,
      stopScriptDebugSession,
      pauseScriptDebugSession,
      resumeScriptDebugSession,
      stepScriptDebugSession,
      updateScriptDebugBreakpoints,
      updateScriptDebugOptions,
      exportScriptDebugSession,
      saveScriptDebugSession,
      listScriptDebugRuns,
      getScriptDebugRun,
      getScriptDebugRunEvidence,
      exportScriptDebugRun,
      deleteScriptDebugRun,
      exportScript,
      downloadScript,
      importEnterpriseArchive,
      validateEnterpriseArchiveImport,
      getEnterpriseArchiveSupportMatrix,
      importJMeter,
      validateJMeterImport,
      getJMeterSupportMatrix,
      getDevWebSupportMatrix,
		getK6SupportMatrix,
		getCloudTestSupportMatrix,
      getRAMLSupportMatrix,
      getOpenAPISupportMatrix,
      getAsyncAPISupportMatrix,
      getPostmanSupportMatrix,
      getEventHubsCaptureSupportMatrix,
      getBrokerConfigSupportMatrix,
      getOracleEBusinessSupportMatrix,
      saveJMeterImport,
      repairJMeterBatch,
      saveEnterpriseArchiveImport,
      savePostmanImport,
      commitOpenAPIImport,
      commitAsyncAPIImport,
      commitAsyncAPIImportBatch,
      commitGenericImportBatch,
      importSample,
      uploadImportAsset,
      uploadJavaClasspathJar,
      uploadDeviceApp,
      compileJavaSource,
      importDevWeb,
		importK6,
		importCloudTest,
      importEventHubsCapture,
      importBrokerConfig,
      importHAR,
      importSalesforce,
      reviewOracleEBusiness,
      importBrowserRecording,
      validateBrowserRecordingImport,
      replayBrowserRecordingImport,
      importOpenAPI,
      importRAML,
      importPostman,
      validatePostmanImport,
      importWSDL,
      importAsyncAPI,
      getBrunoSupportMatrix,
      inspectBrunoImport,
      getBrunoImportSessionSource,
      commitBrunoImport,
      listBrunoRevisions,
      rollbackBrunoRevision,
      applyImportParameterization,
      applyImportTransport,
      excludeImportDraftActions,
      applyImportSharedValues,
      applySecretBindings,
      suggestParameterization,
      listScenarios,
      createScenario,
      createScenarioKeyed,
      getScenario,
      updateScenario,
      deleteScenario,
      listScenarioResults,
      listDataPools,
      createDataPool,
      getDataPool,
      updateDataPool,
      deleteDataPool,
      createDataPoolRow,
      updateDataPoolRow,
      deleteDataPoolRow,
      commitDataPoolChanges,
      importDataPoolRows,
      exportDataPoolRows,
      listScenarioDataPools,
    }),
    [
      listScripts,
      createScript,
      createScriptKeyed,
      getScript,
      getScriptAuthoring,
      updateScript,
      previewScriptRepair,
      applyScriptRepair,
      deleteScript,
      moveScript,
      replaceLibraryAssignment,
      validateScript,
      getScriptSecretStatus,
      rebindScriptSecretReference,
      cloneScriptDraft,
      migrateImportSecrets,
      discardImportSecretSession,
      validateDraftScript,
      getScriptValidationContext,
      listAuthoringCapabilities,
      listAuthoringTemplates,
      listAuthoringComponents,
      createAuthoringComponent,
      deleteAuthoringComponent,
      listAuthoringSessions,
      createAuthoringSession,
      approveAuthoringSession,
      deleteAuthoringSession,
      previewAuthoringCorrelation,
      getScriptRecordingStatus,
      listScriptLoadRuns,
      diagnoseScriptReplay,
      diagnoseCorrelations,
      replayScript,
      replayDraftScript,
      startBrowserReplaySession,
      startDraftBrowserReplaySession,
      startScriptDebugSession,
      startDraftScriptDebugSession,
      preflightScriptDebugConcurrency,
      preflightDraftScriptDebugConcurrency,
      calibrateGoalScript,
      previewBrowserToHTTP,
      getBrowserReplaySession,
      stopBrowserReplaySession,
      pauseBrowserReplaySession,
      resumeBrowserReplaySession,
      getScriptDebugSession,
      stopScriptDebugSession,
      pauseScriptDebugSession,
      resumeScriptDebugSession,
      stepScriptDebugSession,
      updateScriptDebugBreakpoints,
      updateScriptDebugOptions,
      exportScriptDebugSession,
      saveScriptDebugSession,
      listScriptDebugRuns,
      getScriptDebugRun,
      getScriptDebugRunEvidence,
      exportScriptDebugRun,
      deleteScriptDebugRun,
      exportScript,
      downloadScript,
      importEnterpriseArchive,
      validateEnterpriseArchiveImport,
      getEnterpriseArchiveSupportMatrix,
      importJMeter,
      validateJMeterImport,
      getJMeterSupportMatrix,
      getDevWebSupportMatrix,
      getK6SupportMatrix,
      getCloudTestSupportMatrix,
      getRAMLSupportMatrix,
      getOpenAPISupportMatrix,
      getAsyncAPISupportMatrix,
      getPostmanSupportMatrix,
      getEventHubsCaptureSupportMatrix,
      getBrokerConfigSupportMatrix,
      getOracleEBusinessSupportMatrix,
      saveJMeterImport,
      repairJMeterBatch,
      saveEnterpriseArchiveImport,
      savePostmanImport,
      commitOpenAPIImport,
      commitAsyncAPIImport,
      commitAsyncAPIImportBatch,
      commitGenericImportBatch,
      importSample,
      uploadImportAsset,
      uploadJavaClasspathJar,
      uploadDeviceApp,
      compileJavaSource,
      importDevWeb,
      importK6,
      importCloudTest,
      importEventHubsCapture,
      importBrokerConfig,
      importHAR,
      importSalesforce,
      reviewOracleEBusiness,
      importBrowserRecording,
      validateBrowserRecordingImport,
      replayBrowserRecordingImport,
      importOpenAPI,
      importRAML,
      importPostman,
      validatePostmanImport,
      importWSDL,
      importAsyncAPI,
      getBrunoSupportMatrix,
      inspectBrunoImport,
      getBrunoImportSessionSource,
      commitBrunoImport,
      listBrunoRevisions,
      rollbackBrunoRevision,
      applyImportParameterization,
      applyImportTransport,
      excludeImportDraftActions,
      applyImportSharedValues,
      applySecretBindings,
      suggestParameterization,
      listScenarios,
      createScenario,
      createScenarioKeyed,
      getScenario,
      updateScenario,
      deleteScenario,
      listScenarioResults,
      listDataPools,
      createDataPool,
      getDataPool,
      updateDataPool,
      deleteDataPool,
      createDataPoolRow,
      updateDataPoolRow,
      deleteDataPoolRow,
      commitDataPoolChanges,
      importDataPoolRows,
      exportDataPoolRows,
      listScenarioDataPools,
    ],
  )
}
