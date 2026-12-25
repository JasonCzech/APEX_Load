package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/llmperf/econ"
	"github.com/jasonczech/apexload/pkg/recordingprofile"
)

const DefaultProjectID = config.DefaultProjectID
const DefaultDomainID = "default"
const DefaultApplicationRepositoryID = "default-application-repository"
const DefaultRepositoryCategoryID = "uncategorized"
const LegacyApplicationID = "legacy"
const LegacyReleaseID = "legacy-imported"

var ErrScenarioScheduleOccurrenceCorrelationAmbiguous = errors.New("test is correlated to multiple scenario schedule occurrences")

// Store defines the interface for persisting APEX Load data.
type Store interface {
	// Domains and application repository hierarchy
	SaveDomain(domain *Domain) error
	GetDomain(id string) (*Domain, error)
	ListDomains() ([]*Domain, error)
	DeleteDomain(id string) error
	SaveApplicationRepository(repository *ApplicationRepository) error
	GetApplicationRepository(domainID string) (*ApplicationRepository, error)
	SaveRepositoryCategory(category *RepositoryCategory) error
	GetRepositoryCategory(id string) (*RepositoryCategory, error)
	ListRepositoryCategories(domainID string) ([]*RepositoryCategory, error)
	DeleteRepositoryCategory(id string) error

	// Applications and releases
	SaveApplication(application *Application) error
	GetApplication(id string) (*Application, error)
	ListApplications() ([]*Application, error)
	DeleteApplication(id string) error
	SaveRelease(release *Release) error
	GetRelease(id string) (*Release, error)
	ListReleases(applicationID string, includeArchived bool) ([]*Release, error)
	ListReleasesByProject(projectID string, includeArchived bool) ([]*Release, error)
	ArchiveRelease(id string) error
	DeleteRelease(id string) error

	// Reusable scenarios
	SaveScenario(scenario *Scenario, scripts []ScenarioScript) error
	GetScenario(id string) (*Scenario, []ScenarioScript, error)
	ListScenarios() ([]*Scenario, error)
	DeleteScenario(id string) error
	SaveScenarioSchedule(schedule *ScenarioSchedule) error
	GetScenarioSchedule(id string) (*ScenarioSchedule, error)
	ListScenarioSchedules(scenarioID string) ([]*ScenarioSchedule, error)
	ListAllScenarioSchedules() ([]*ScenarioSchedule, error)
	DeleteScenarioSchedule(id string) error
	SaveScenarioScheduleOccurrence(occurrence *ScenarioScheduleOccurrence) error
	GetScenarioScheduleOccurrence(id string) (*ScenarioScheduleOccurrence, error)
	GetScenarioScheduleOccurrenceByScheduleAndPlannedAt(scheduleID string, plannedAt time.Time) (*ScenarioScheduleOccurrence, error)
	ListScenarioScheduleOccurrences(scheduleID string) ([]*ScenarioScheduleOccurrence, error)
	ListAllScenarioScheduleOccurrences() ([]*ScenarioScheduleOccurrence, error)
	DeleteScenarioScheduleOccurrence(id string) error
	SaveScenarioScheduleApproval(approval *ScenarioScheduleApproval) error
	GetScenarioScheduleApproval(id string) (*ScenarioScheduleApproval, error)
	ListScenarioScheduleApprovals(scheduleID string) ([]*ScenarioScheduleApproval, error)
	TryAcquireSchedulerLease(name string, ownerID string, now time.Time, ttl time.Duration) (bool, error)
	GetSchedulerLease(name string) (*SchedulerLease, error)
	SaveScenarioDataPoolBindings(scenarioID string, bindings []ScenarioDataPoolBinding) error
	ListScenarioDataPoolBindings(scenarioID string) ([]ScenarioDataPoolBinding, error)
	DeleteScenarioDataPoolBinding(id string) error

	// Capacity reservations (timeslots) — forward-booking of a future window.
	SaveCapacityReservation(reservation *CapacityReservation) error
	GetCapacityReservation(id string) (*CapacityReservation, error)
	ListCapacityReservations(projectID string, limit int, offset int) ([]*CapacityReservation, error)
	ListCapacityReservationsByTimeRange(projectID string, startAt, endAt time.Time) ([]*CapacityReservation, error)
	// UpdateCapacityReservationDetails updates editor-owned reservation fields
	// without rewriting approval/binding state from a stale read. When resetApproval
	// is true, approval and binding are deliberately cleared for changed terms.
	UpdateCapacityReservationDetails(reservation *CapacityReservation, resetApproval bool) error
	// UpdateCapacityReservationBinding atomically binds both the reservation and
	// test rows only if neither side is already bound; the bool reports success.
	UpdateCapacityReservationBinding(id string, testID *string, testStatus *string, updatedAt time.Time) (bool, error)
	// ClearCapacityReservationBinding releases a reservation only if it is still
	// bound to the supplied test id.
	ClearCapacityReservationBinding(id string, testID string, updatedAt time.Time) (bool, error)
	// UpdateCapacityReservationApprovalState atomically flips approval_state only
	// when the row is currently in one of fromStates, closing the read-modify-write
	// TOCTOU in the approve/reject handler. Returns false if no row matched.
	UpdateCapacityReservationApprovalState(id string, fromStates []string, toState string, updatedAt time.Time) (bool, error)
	// DeleteCapacityReservationsEndedBefore prunes reservations whose window has
	// fully elapsed (end_at < cutoff). Returns the number of rows removed.
	DeleteCapacityReservationsEndedBefore(cutoff time.Time) (int64, error)
	// DeleteRejectedCapacityReservationsBefore prunes rejected reservations last
	// touched before cutoff. Returns the number of rows removed.
	DeleteRejectedCapacityReservationsBefore(cutoff time.Time) (int64, error)
	DeleteCapacityReservation(id string) error

	// Fleet pools, generator metadata, and cloud provisioning.
	SaveFleetPool(pool *FleetPool) error
	GetFleetPool(id string) (*FleetPool, error)
	ListFleetPools(limit int, offset int) ([]*FleetPool, error)
	// DeleteFleetPool removes the pool and clears the pool reference from its
	// members and generator metadata (application-level integrity).
	DeleteFleetPool(id string) error
	SaveFleetPoolMembers(poolID string, members []*FleetPoolMember) error
	ListFleetPoolMembers(poolID string) ([]*FleetPoolMember, error)
	SaveGeneratorMetadata(metadata *GeneratorMetadata) error
	GetGeneratorMetadata(generatorID string) (*GeneratorMetadata, error)
	ListGeneratorMetadata(limit int, offset int) ([]*GeneratorMetadata, error)
	DeleteGeneratorMetadata(generatorID string) error
	SaveProvisioningRequest(req *ProvisioningRequest) error
	GetProvisioningRequest(id string) (*ProvisioningRequest, error)
	ListProvisioningRequests(fleetPoolID string, limit int, offset int) ([]*ProvisioningRequest, error)
	SaveProvisioningEvent(event *ProvisioningEvent) error
	ListProvisioningEvents(requestID string) ([]*ProvisioningEvent, error)
	SaveFleetAlertAck(ack *FleetAlertAck) error
	DeleteFleetAlertAck(id string) error
	ListFleetAlertAcks() ([]*FleetAlertAck, error)

	// Execution plans (ordered cross-run orchestration).
	SaveExecutionPlan(plan *ExecutionPlan) error
	GetExecutionPlan(id string) (*ExecutionPlan, error)
	ListExecutionPlans(projectID string, limit int, offset int) ([]*ExecutionPlan, error)
	DeleteExecutionPlan(id string) error

	// Execution plan runs (per-materialization progress; updated at each transition).
	SaveExecutionPlanRun(run *ExecutionPlanRun) error
	GetExecutionPlanRun(id string) (*ExecutionPlanRun, error)
	ListExecutionPlanRuns(planID string, limit int, offset int) ([]*ExecutionPlanRun, error)

	// Execution plan schedules (recurring plan triggers) + their occurrences.
	SaveExecutionPlanSchedule(schedule *ExecutionPlanSchedule) error
	GetExecutionPlanSchedule(id string) (*ExecutionPlanSchedule, error)
	ListExecutionPlanSchedules(planID string) ([]*ExecutionPlanSchedule, error)
	ListAllExecutionPlanSchedules() ([]*ExecutionPlanSchedule, error)
	DeleteExecutionPlanSchedule(id string) error
	CreateExecutionPlanScheduleOccurrenceIfAbsent(occurrence *ExecutionPlanScheduleOccurrence) (bool, error)
	SaveExecutionPlanScheduleOccurrence(occurrence *ExecutionPlanScheduleOccurrence) error
	GetExecutionPlanScheduleOccurrenceByScheduleAndPlannedAt(scheduleID string, plannedAt time.Time) (*ExecutionPlanScheduleOccurrence, error)
	ListExecutionPlanScheduleOccurrences(scheduleID string) ([]*ExecutionPlanScheduleOccurrence, error)
	ListAllExecutionPlanScheduleOccurrences() ([]*ExecutionPlanScheduleOccurrence, error)

	// Execution plan run approvals (governance gate).
	SaveExecutionPlanApproval(approval *ExecutionPlanApproval) error
	GetExecutionPlanApproval(id string) (*ExecutionPlanApproval, error)
	ListExecutionPlanApprovals(planID string) ([]*ExecutionPlanApproval, error)
	// ClaimExecutionPlanApproval atomically consumes an approved, unconsumed
	// approval (single-use); UpdateExecutionPlanApprovalResolution atomically
	// resolves a still-pending approval. Both report whether they won the race.
	ClaimExecutionPlanApproval(id, runID string, updatedAt time.Time) (bool, error)
	UpdateExecutionPlanApprovalResolution(id, toStatus, resolvedBy, reason string, resolvedAt time.Time) (bool, error)

	// Object repositories (project-scoped reusable element-descriptor catalogs).
	SaveObjectRepository(repo *ObjectRepository) error
	GetObjectRepository(id string) (*ObjectRepository, error)
	ListObjectRepositories(projectID string, limit int, offset int) ([]*ObjectRepository, error)
	DeleteObjectRepository(id string) error

	// Correlation rulesets: project-scoped catalogs of learned correlation rules.
	SaveCorrelationRuleset(ruleset *CorrelationRuleset) error
	GetCorrelationRuleset(id string) (*CorrelationRuleset, error)
	ListCorrelationRulesets(projectID string, limit int, offset int) ([]*CorrelationRuleset, error)
	DeleteCorrelationRuleset(id string) error

	// Monitoring collectors (restricted-network agent control plane).
	// CreateMonitoringCollector is create-only: a taken id is refused with
	// ErrMonitoringCollectorExists (edits use the PATCH/rotation methods).
	CreateMonitoringCollector(collector *MonitoringCollector) error
	GetMonitoringCollector(id string) (*MonitoringCollector, error)
	ListMonitoringCollectors(projectID string, limit int, offset int) ([]*MonitoringCollector, error)
	DeleteMonitoringCollector(id string) error
	// UpdateMonitoringCollectorHealth atomically records a collector heartbeat
	// (health + last-seen) without rewriting the rest of the row.
	UpdateMonitoringCollectorHealth(id string, health string, lastSeenAt time.Time) error

	// Imported Grafana dashboards (panel definitions rendered as APEX graph cards).
	SaveGrafanaDashboard(dashboard *GrafanaDashboard) error
	UpdateGrafanaDashboardIfUnchanged(dashboard *GrafanaDashboard, expectedUpdatedAt time.Time) (bool, error)
	GetGrafanaDashboard(id string) (*GrafanaDashboard, error)
	ListGrafanaDashboards(projectID string, limit int, offset int) ([]*GrafanaDashboard, error)
	DeleteGrafanaDashboardIfUnchanged(id, projectID string, expectedUpdatedAt time.Time) (bool, error)
	SaveGrafanaImportSession(session *GrafanaImportSession, maxActive int, maxActiveBytes int64) error
	GetGrafanaImportSession(id, projectID string, now time.Time) (*GrafanaImportSession, error)
	ClaimGrafanaImportSession(id, projectID, token string, now time.Time, staleAfter time.Duration) (*GrafanaImportSession, bool, error)
	ReleaseGrafanaImportSession(id, projectID, token string) error
	DeleteClaimedGrafanaImportSession(id, projectID, token string) (bool, error)
	DeleteExpiredGrafanaImportSessions(now time.Time) (int64, error)
	SaveGrafanaDashboardSnapshot(snapshot *GrafanaDashboardSnapshot) error
	GetGrafanaDashboardSnapshot(testID, projectID string) (*GrafanaDashboardSnapshot, error)

	// Reusable blocks: user-saved authoring components, scoped per project.
	// CreateReusableBlock is create-only: a taken id is refused with
	// ErrReusableBlockExists. Blocks have no update path.
	CreateReusableBlock(block *ReusableBlock) error
	GetReusableBlock(id string) (*ReusableBlock, error)
	ListReusableBlocks(projectID string) ([]*ReusableBlock, error)
	DeleteReusableBlock(id string) error

	// Shared data pools
	SaveDataPool(pool *SharedDataPool) error
	GetDataPool(id string) (*SharedDataPool, error)
	ListDataPools(includeArchived bool) ([]*SharedDataPool, error)
	DeleteDataPool(id string) error
	SaveDataPoolRow(row *SharedDataPoolRow) error
	ListDataPoolRows(poolID string) ([]*SharedDataPoolRow, error)
	DeleteDataPoolRow(id string) error

	// Projects
	SaveProject(project *Project) error
	GetProject(id string) (*Project, error)
	ListProjects() ([]*Project, error)
	DeleteProject(id string) error

	// Folders
	SaveFolder(folder *Folder) error
	GetFolder(id string) (*Folder, error)
	ListFolders(projectID string, category string) ([]*Folder, error)
	MoveFolder(id string, newParentID *string) error
	DeleteFolder(id string) error

	// Scripts
	SaveScript(script *dsl.Script) error
	GetScript(id string) (*dsl.Script, error)
	ListScripts(projectID string, folderID *string) ([]*dsl.Script, error)
	DeleteScript(id string) error
	MoveScript(id string, folderID *string) error

	// Recorded baselines (the original recorded exchanges a script was generated
	// from, used to diagnose record-vs-replay correlation issues).
	SaveScriptRecording(record *ScriptRecordingRecord) error
	GetScriptRecording(scriptID string) (*ScriptRecordingRecord, error)
	GetScriptRecordingStatus(scriptID string) (*ScriptRecordingStatusRecord, error)
	DeleteScriptRecording(scriptID string) error

	// Tests
	SaveTest(test *TestRecord) error
	TransitionTestFromShakeout(transition TestShakeoutTransition) (TestStatusTransitionResult, error)
	GetTest(id string) (*TestRecord, error)
	ListTests(projectID string, folderID *string) ([]*TestRecord, error)
	ListTestsByContext(applicationID string, releaseID string, scenarioID string) ([]*TestRecord, error)
	UpdateTestStatus(id string, status string, endTime *time.Time, errStr string) error
	DeleteTest(id string) error
	MoveTest(id string, folderID *string) error

	// History
	SaveHistory(testID string, timestamp time.Time, metrics any) error
	GetHistory(testID string) ([]any, error)
	SaveRunArchive(record *RunArchiveRecord) error
	GetRunArchive(testID string) (*RunArchiveRecord, error)
	CreateTestNote(note *TestNote) error
	ListTestNotes(testID string) ([]*TestNote, error)
	GetTestNote(id string) (*TestNote, error)
	UpdateTestNote(note *TestNote) error
	DeleteTestNote(id string) error

	// System settings
	SaveSetting(key string, value string) error
	GetSetting(key string) (string, error)
	SaveServiceAccount(account *ServiceAccount) error
	// UpdateServiceAccountMetadata atomically updates non-secret service-account
	// fields only when the row still has expectedUpdatedAt. It deliberately never
	// writes key material, key-rotation state, or last-used state. A false result
	// means the account was deleted or changed concurrently.
	UpdateServiceAccountMetadata(account *ServiceAccount, expectedUpdatedAt time.Time) (bool, error)
	GetServiceAccount(id string) (*ServiceAccount, error)
	GetServiceAccountByKeyHash(keyHash string) (*ServiceAccount, error)
	ListServiceAccounts() ([]*ServiceAccount, error)
	RotateServiceAccountKey(id string, keyHash string, updatedAt time.Time) error
	UpdateServiceAccountLastUsed(id string, lastUsedAt time.Time) error
	UpdateServiceAccountActive(id string, active bool, updatedAt time.Time) error
	DeleteServiceAccount(id string) error
	SaveUser(user *User) error
	// UpdateUserGuardLastAdmin atomically updates administrator-managed profile
	// fields while refusing any change that would make the last active global
	// system administrator unreachable or inactive.
	UpdateUserGuardLastAdmin(user *User) (bool, error)
	UpdateUserIdentitySeen(id string, displayName string, email string, lastSeenAt time.Time, updatedAt time.Time) error
	GetUser(id string) (*User, error)
	GetUserBySubject(subject string) (*User, error)
	ListUsers(filter UserFilter) ([]*User, error)
	// CountUsers returns the total number of users matching all non-pagination
	// filter predicates, ignoring limit/offset.
	CountUsers(filter UserFilter) (int, error)
	UpdateUserActive(id string, active bool, updatedAt time.Time) error
	// BumpUserSessionEpoch increments the user's session epoch (revoking existing OIDC
	// sessions) and returns the new value.
	BumpUserSessionEpoch(id string, updatedAt time.Time) (int, error)
	DeleteUser(id string) error
	// CountActiveGlobalRoleHolders returns the number of distinct active users holding
	// the given role via a global-scope binding. Used to prevent removing the last
	// system administrator (self-lockout protection).
	CountActiveGlobalRoleHolders(role string) (int, error)
	SaveUserRoleBinding(binding *UserRoleBinding) error
	DeleteUserRoleBinding(id string) error
	ListUserRoleBindings(userID string) ([]*UserRoleBinding, error)
	SaveAuditEvent(event *AuditEvent) error
	ListAuditEvents(filter AuditEventFilter) ([]*AuditEvent, error)
	// DeleteAuditEventsBefore prunes audit and object activity rows created
	// strictly before cutoff, oldest first in bounded batches that prune both
	// tables to the same instant, and returns how many audit rows were removed
	// (retention enforcement). It stops between batches when ctx is done. On an
	// error the count still covers the batches committed before it.
	DeleteAuditEventsBefore(ctx context.Context, cutoff time.Time) (int64, error)
	SaveUsageAccountingSnapshot(snapshot *UsageAccountingSnapshot) error
	ListUsageAccountingSnapshots(projectID string, limit int, offset int) ([]*UsageAccountingSnapshot, error)
	// DeleteUsageAccountingSnapshotsBefore prunes snapshot rows created strictly
	// before cutoff and returns how many were removed (retention enforcement).
	DeleteUsageAccountingSnapshotsBefore(cutoff time.Time) (int64, error)

	Close() error
}

type UserFilter struct {
	Query     string
	Active    *bool
	Role      string
	DomainID  string
	ProjectID string
	Limit     int
	Offset    int
}

type User struct {
	ID                string             `json:"id"`
	Subject           string             `json:"subject"`
	Email             string             `json:"email,omitempty"`
	DisplayName       string             `json:"display_name,omitempty"`
	Active            bool               `json:"active"`
	Bindings          []*UserRoleBinding `json:"bindings,omitempty"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
	LastSeenAt        *time.Time         `json:"last_seen_at,omitempty"`
	DisabledAt        *time.Time         `json:"disabled_at,omitempty"`
	IdentityProvider  string             `json:"identity_provider,omitempty"`
	EntraCloud        string             `json:"entra_cloud,omitempty"`
	EntraTenantID     string             `json:"entra_tenant_id,omitempty"`
	EntraObjectID     string             `json:"entra_object_id,omitempty"`
	UserPrincipalName string             `json:"user_principal_name,omitempty"`
	ProvisionedBy     string             `json:"provisioned_by,omitempty"`
	DirectoryBindings []*UserRoleBinding `json:"directory_bindings,omitempty"`

	// SessionEpoch is a monotonic counter embedded in the user's OIDC session cookie
	// at login and compared on each request; bumping it (BumpUserSessionEpoch) revokes
	// that user's existing sessions without disabling the account or rotating the
	// global session secret.
	SessionEpoch int `json:"session_epoch,omitempty"`
}

type UserRoleBinding struct {
	ID         string    `json:"id"`
	UserID     string    `json:"user_id"`
	ScopeType  string    `json:"scope_type"`
	ScopeID    string    `json:"scope_id,omitempty"`
	Role       string    `json:"role"`
	MappingID  string    `json:"mapping_id,omitempty"`
	SourceType string    `json:"source_type,omitempty"`
	SourceName string    `json:"source_name,omitempty"`
	ExternalID string    `json:"external_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// LocalAuthCredential and LocalAuthSession are internal non-production login
// records. Password hashes and bearer-session hashes are never serialized by
// the public user APIs.
type LocalAuthCredential struct {
	Username     string    `json:"username"`
	UserID       string    `json:"user_id"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type LocalAuthSession struct {
	TokenHash    string    `json:"-"`
	UserID       string    `json:"user_id"`
	SessionEpoch int       `json:"session_epoch"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type LocalAuthFixture struct {
	Credential LocalAuthCredential
	User       User
	Bindings   []*UserRoleBinding
}

type ServiceAccount struct {
	ID                   string              `json:"id"`
	Name                 string              `json:"name"`
	Description          string              `json:"description,omitempty"`
	OwnerID              string              `json:"owner_id,omitempty"`
	ContactEmail         string              `json:"contact_email,omitempty"`
	KeyHash              string              `json:"-"`
	Active               bool                `json:"active"`
	GlobalRoles          []string            `json:"global_roles,omitempty"`
	ProjectRoles         map[string][]string `json:"project_roles,omitempty"`
	DomainRoles          map[string][]string `json:"domain_roles,omitempty"`
	RepositoryRoles      map[string][]string `json:"application_repository_roles,omitempty"`
	Scopes               []string            `json:"scopes,omitempty"`
	CreatedAt            time.Time           `json:"created_at"`
	UpdatedAt            time.Time           `json:"updated_at"`
	LastUsedAt           *time.Time          `json:"last_used_at,omitempty"`
	ExpiresAt            *time.Time          `json:"expires_at,omitempty"`
	KeyRotatedAt         *time.Time          `json:"key_rotated_at,omitempty"`
	RotationIntervalDays int                 `json:"rotation_interval_days,omitempty"`
	RotationDueAt        *time.Time          `json:"rotation_due_at,omitempty"`
}

// GitHubConnection is a per-user GitHub OAuth connection. Token fields hold
// already-encrypted ciphertext — the storage layer never sees plaintext tokens;
// encryption/decryption happens in the API layer.
type GitHubConnection struct {
	UserID          string     `json:"user_id"`
	GitHubLogin     string     `json:"github_login"`
	GitHubUserID    string     `json:"github_user_id"`
	AccessTokenEnc  string     `json:"-"`
	RefreshTokenEnc string     `json:"-"`
	TokenType       string     `json:"token_type,omitempty"`
	Scopes          string     `json:"scopes,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	ConnectedAt     time.Time  `json:"connected_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// GitHubConnectionStore is an optional capability (type-asserted from Store,
// like BackendInfoProvider) for persisting per-user GitHub OAuth connections.
type GitHubConnectionStore interface {
	SaveGitHubConnection(conn *GitHubConnection) error
	// GetGitHubConnection returns (nil, nil) when the user has no connection.
	GetGitHubConnection(userID string) (*GitHubConnection, error)
	DeleteGitHubConnection(userID string) error
}

// GitHubScriptLink records the GitHub location a local script is synced to. It is
// keyed by ScriptID and drives optimistic-concurrency pushes, local/remote drift
// detection, and the "View on GitHub" deep link. For pull-request heads, Base*
// retains the separately preflighted base-branch blob (including known-missing)
// so a later direct push cannot silently overwrite base changes.
type GitHubScriptLink struct {
	ScriptID        string
	RefKey          string
	Owner           string
	Repo            string
	Branch          string
	Path            string
	LastCommitSHA   string
	RemoteBlobSHA   string
	RemoteCommitSHA string
	BaseBranch      string
	BaseBlobSHA     string
	BaseMissing     bool
	ContentHash     string
	SyncedAt        time.Time
	UpdatedAt       time.Time
}

// GitHubScriptSyncClaim is a durable, bounded lease around one script's
// GitHub preflight, remote mutation, and link finalization. ClaimID is an
// opaque operation token generated by the caller; it is never a controller
// replica identity and must not be reused across sync operations.
type GitHubScriptSyncClaim struct {
	ScriptID  string
	ProjectID string
	ClaimID   string
	ExpiresAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// GitHubScriptSyncTarget identifies one GitHub file coordinate protected by a
// sync operation. Owner and Repo are compared case-insensitively; Branch and
// Path remain case-sensitive because Git refs and repository paths are.
type GitHubScriptSyncTarget struct {
	Owner  string
	Repo   string
	Branch string
	Path   string
}

type GitHubScriptImportOutcome string

const (
	GitHubScriptImportCreated   GitHubScriptImportOutcome = "created"
	GitHubScriptImportUpdated   GitHubScriptImportOutcome = "updated"
	GitHubScriptImportUnchanged GitHubScriptImportOutcome = "unchanged"
	GitHubScriptImportConflict  GitHubScriptImportOutcome = "conflict"
)

// ErrGitHubScriptSyncBusy is returned when deleting or replacing durable state
// would invalidate an unexpired GitHub sync claim. API callers should map this
// to a conflict rather than retrying the destructive operation immediately.
var ErrGitHubScriptSyncBusy = errors.New("github script sync is active")

func IsGitHubScriptSyncBusy(err error) bool {
	return errors.Is(err, ErrGitHubScriptSyncBusy)
}

// GitHubScriptLinkStore is an optional capability (type-asserted from Store) for
// persisting the local-script ↔ GitHub-file mapping.
type GitHubScriptLinkStore interface {
	SaveGitHubScriptLink(link *GitHubScriptLink) error
	// GetGitHubScriptLink returns (nil, nil) when the script has no link.
	GetGitHubScriptLink(scriptID string) (*GitHubScriptLink, error)
	DeleteGitHubScriptLink(scriptID string) error
}

// GitHubScriptSyncClaimStore provides the durable HA fence around GitHub
// preflight, remote mutation, and link finalization. It is separate from the
// legacy link-store capability so deployments cannot silently fall back to an
// unfenced implementation.
type GitHubScriptSyncClaimStore interface {
	// AcquireGitHubScriptSyncClaim succeeds only when no claim exists or the
	// previous claim is expired according to the database clock.
	AcquireGitHubScriptSyncClaim(scriptID, claimID string, targets []GitHubScriptSyncTarget, expiresAt time.Time) (bool, error)
	// RenewGitHubScriptSyncClaim extends only the same still-unexpired claim.
	RenewGitHubScriptSyncClaim(scriptID, claimID string, expiresAt time.Time) (bool, error)
	// FinalizeGitHubScriptSyncClaim atomically verifies the same unexpired claim,
	// persists the link, and consumes the claim.
	FinalizeGitHubScriptSyncClaim(link *GitHubScriptLink, claimID string) (bool, error)
	// ReleaseGitHubScriptSyncClaim removes only a claim with the matching token.
	ReleaseGitHubScriptSyncClaim(scriptID, claimID string) (bool, error)
}

// GitHubScriptImportStore commits one parsed GitHub file as a script, its link,
// and its normalized target ownership in one transaction. expectedUpdatedAt is
// zero for create-only imports and the exact durable script revision for an
// update. Conflict is a normal fenced outcome and never changes any row.
type GitHubScriptImportStore interface {
	CommitGitHubScriptImport(script *dsl.Script, link *GitHubScriptLink, expectedUpdatedAt time.Time) (GitHubScriptImportOutcome, error)
}

type GitHubProjectPolicy struct {
	Enabled              bool                `json:"enabled,omitempty"`
	AllowedRepos         []string            `json:"allowed_repos,omitempty"`
	AllowedBranches      []string            `json:"allowed_branches,omitempty"`
	PathTemplate         string              `json:"path_template,omitempty"`
	RequirePullRequest   bool                `json:"require_pull_request,omitempty"`
	AllowDirectCommit    bool                `json:"allow_direct_commit,omitempty"`
	AllowImport          bool                `json:"allow_import,omitempty"`
	AllowPush            bool                `json:"allow_push,omitempty"`
	BulkSyncEnabled      bool                `json:"bulk_sync_enabled,omitempty"`
	AutoSyncEnabled      bool                `json:"auto_sync_enabled,omitempty"`
	ChecksEnabled        bool                `json:"checks_enabled,omitempty"`
	AppInstallationID    int64               `json:"app_installation_id,omitempty"`
	AutomationIdentity   string              `json:"automation_identity,omitempty"`
	DefaultRepo          string              `json:"default_repo,omitempty"`
	DefaultBranch        string              `json:"default_branch,omitempty"`
	DefaultSyncDirectory string              `json:"default_sync_directory,omitempty"`
	Actions              GitHubActionsPolicy `json:"actions,omitempty"`
}

// GitHubActionsPolicy is the project-scoped trust boundary for controller-backed
// GitHub Actions runs. It is deliberately separate from the source-sync policy
// above: enabling repository import or push must never implicitly authorize a
// workflow to start load against project targets.
type GitHubActionsPolicy struct {
	Enabled                   bool      `json:"enabled,omitempty"`
	Issuer                    string    `json:"issuer,omitempty"`
	ServerURL                 string    `json:"server_url,omitempty"`
	Audience                  string    `json:"audience,omitempty"`
	AllowedRepositoryIDs      []string  `json:"allowed_repository_ids,omitempty"`
	AllowedRepositories       []string  `json:"allowed_repositories,omitempty"`
	AllowedRefs               []string  `json:"allowed_refs,omitempty"`
	AllowedWorkflowRefs       []string  `json:"allowed_workflow_refs,omitempty"`
	AllowedEnvironments       []string  `json:"allowed_environments,omitempty"`
	RequiredRunnerEnvironment string    `json:"required_runner_environment,omitempty"`
	MaxVUsers                 int       `json:"max_vusers,omitempty"`
	MaxDurationMinutes        int       `json:"max_duration_minutes,omitempty"`
	AllowedProtocols          []string  `json:"allowed_protocols,omitempty"`
	AllowedTargetHosts        []string  `json:"allowed_target_hosts,omitempty"`
	ChecksEnabled             bool      `json:"checks_enabled,omitempty"`
	Revision                  int64     `json:"revision,omitempty"`
	UpdatedAt                 time.Time `json:"updated_at,omitempty"`
	UpdatedBy                 string    `json:"updated_by,omitempty"`

	// ValidityGate fails a CI run whose run validity is "invalid", or with
	// "suspect" also one that is suspect. Empty keeps validity advisory, as
	// for every project that has not opted in. Changing it is a new policy
	// revision; each CI run keeps the gate it was accepted under.
	ValidityGate string `json:"validity_gate,omitempty"`

	// AllowTelemetryPolicySelection lets a CI run choose which of the
	// project's telemetry acceptance policies judges it, and which of its
	// telemetry budget policies sets its live budgets. Off, a CI run is
	// judged by the project's default under the system threshold settings,
	// so a pipeline cannot exchange the default's fail_ci gate, or the
	// budgets behind its breached-time criterion, for weaker ones. Changing
	// it is a new policy revision.
	AllowTelemetryPolicySelection bool `json:"allow_telemetry_policy_selection,omitempty"`
}

type GitHubAppInstallation struct {
	InstallationID      int64      `json:"installation_id"`
	AccountLogin        string     `json:"account_login"`
	AccountType         string     `json:"account_type"`
	RepositorySelection string     `json:"repository_selection"`
	PermissionsJSON     string     `json:"permissions_json,omitempty"`
	EventsJSON          string     `json:"events_json,omitempty"`
	HTMLURL             string     `json:"html_url,omitempty"`
	SuspendedAt         *time.Time `json:"suspended_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type GitHubSyncJob struct {
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	Kind        string     `json:"kind"`
	Status      string     `json:"status"`
	Owner       string     `json:"owner,omitempty"`
	Repo        string     `json:"repo,omitempty"`
	Branch      string     `json:"branch,omitempty"`
	Path        string     `json:"path,omitempty"`
	Total       int        `json:"total"`
	Processed   int        `json:"processed"`
	Created     int        `json:"created"`
	Updated     int        `json:"updated"`
	Conflicts   int        `json:"conflicts"`
	Errors      int        `json:"errors"`
	SummaryJSON string     `json:"summary_json,omitempty"`
	StartedBy   string     `json:"started_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

type GitHubWebhookDelivery struct {
	DeliveryID  string     `json:"delivery_id"`
	Event       string     `json:"event"`
	Action      string     `json:"action,omitempty"`
	Owner       string     `json:"owner,omitempty"`
	Repo        string     `json:"repo,omitempty"`
	Ref         string     `json:"ref,omitempty"`
	CommitSHA   string     `json:"commit_sha,omitempty"`
	Status      string     `json:"status"`
	SummaryJSON string     `json:"summary_json,omitempty"`
	ReceivedAt  time.Time  `json:"received_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
}

type GitHubCheckLink struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"`
	TestID      string `json:"test_id"`
	ScriptID    string `json:"script_id,omitempty"`
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	CommitSHA   string `json:"commit_sha"`
	CheckRunID  int64  `json:"check_run_id"`
	CheckRunURL string `json:"check_run_url,omitempty"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion,omitempty"`
	// PendingConclusion is the durable, compare-and-set terminal conclusion
	// claimed before the controller calls GitHub. It is intentionally not
	// exposed through the API: callers should only observe GitHub's status and
	// the final persisted conclusion.
	PendingConclusion string `json:"-"`
	// SummaryAnalysisID is the root-cause analysis the completed Check's summary
	// was last published with; saving a link without one keeps the stored one.
	SummaryAnalysisID string    `json:"-"`
	PublishedAt       time.Time `json:"published_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// GitHubCheckSummaryRefresh is a completed controller Check and the run's newest
// ended root-cause analysis, which its summary does not have yet.
type GitHubCheckSummaryRefresh struct {
	Link       *GitHubCheckLink
	AnalysisID string
}

// GitHubCheckIntent is the durable outbox record created before a controller-
// backed CI test is materialized. It closes the crash window between accepting
// a required Check and persisting the GitHub Check link.
type GitHubCheckIntent struct {
	TestID                 string     `json:"test_id"`
	ProjectID              string     `json:"project_id"`
	InstallationID         int64      `json:"installation_id"`
	Owner                  string     `json:"owner"`
	Repo                   string     `json:"repo"`
	CommitSHA              string     `json:"commit_sha"`
	CreationClaim          string     `json:"-"`
	CreationClaimExpiresAt *time.Time `json:"-"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

type GitHubEnterpriseStore interface {
	SaveGitHubAppInstallation(installation *GitHubAppInstallation) error
	GetGitHubAppInstallation(installationID int64) (*GitHubAppInstallation, error)
	ListGitHubAppInstallations() ([]*GitHubAppInstallation, error)
	SaveGitHubSyncJob(job *GitHubSyncJob) error
	GetGitHubSyncJob(id string) (*GitHubSyncJob, error)
	ListGitHubSyncJobs(projectID string, limit int) ([]*GitHubSyncJob, error)
	SaveGitHubWebhookDelivery(delivery *GitHubWebhookDelivery) error
	GetGitHubWebhookDelivery(deliveryID string) (*GitHubWebhookDelivery, error)
	ListGitHubWebhookDeliveries(limit int) ([]*GitHubWebhookDelivery, error)
	SaveGitHubCheckLink(link *GitHubCheckLink) error
	SaveGitHubCheckLinkIfCreationClaimHeld(link *GitHubCheckLink, claimant string) (bool, error)
	GetGitHubCheckLink(id string) (*GitHubCheckLink, error)
	ListGitHubCheckLinks(testID string, scriptID string, limit int) ([]*GitHubCheckLink, error)
	ListIncompleteGitHubCheckLinks(limit int) ([]*GitHubCheckLink, error)
	TouchGitHubCheckLink(id string, updatedAt time.Time) error
	ClaimGitHubCheckConclusion(id string, conclusion string) (*GitHubCheckLink, error)
	ListGitHubCheckSummaryRefreshes(endedSince time.Time, limit int, skip func(GitHubCheckSummaryRefresh) bool) ([]GitHubCheckSummaryRefresh, error)
	MarkGitHubCheckSummaryPublished(id string, conclusion string, analysisID string) (bool, error)
	SaveGitHubCheckIntent(intent *GitHubCheckIntent) error
	GetGitHubCheckIntent(testID string) (*GitHubCheckIntent, error)
	ListPendingGitHubCheckIntents(limit int) ([]*GitHubCheckIntent, error)
	TouchGitHubCheckIntent(testID string, updatedAt time.Time) error
	ClaimGitHubCheckCreation(testID string, claimant string, lease time.Duration) (bool, error)
	RenewGitHubCheckCreation(testID string, claimant string, lease time.Duration) (bool, error)
	ReleaseGitHubCheckCreation(testID string, claimant string) error
	DeleteGitHubCheckIntent(testID string) error
}

type AuditEventFilter struct {
	FleetOnly bool
	Limit     int
	Offset    int
	// AfterID is a keyset cursor: the ID of the last event of the previous
	// page. The list resumes with the event listed right after it (Offset, if
	// any, counts from there), so rows written while a reader pages do not
	// shift its pages. An ID that names no event the filter matches lists
	// nothing, so a cursor outside the reader's scope reveals nothing; and
	// retention, the only thing that deletes audit rows, has removed every
	// older row with the cursor's.
	AfterID      string
	Action       string
	ActorType    string
	ActorSubject string
	ProjectID    string
	// ProjectIDs, when non-nil, restricts results to events whose project_id is in
	// the set — an authorization allow-list applied on top of the other filters. It is
	// the load-bearing scope guard for non-global admins reading user activity; nil
	// means unrestricted/global visibility, while an empty slice means authorized-none.
	ProjectIDs    []string
	DomainID      string
	ResourceType  string
	ResourceID    string
	Status        string
	CreatedAfter  *time.Time
	CreatedBefore *time.Time
}

type AuditEvent struct {
	ID               string         `json:"id"`
	Action           string         `json:"action"`
	ActorType        string         `json:"actor_type"`
	ActorSubject     string         `json:"actor_subject"`
	ActorDisplayName string         `json:"actor_display_name,omitempty"`
	ProjectID        string         `json:"project_id,omitempty"`
	DomainID         string         `json:"domain_id,omitempty"`
	ResourceType     string         `json:"resource_type,omitempty"`
	ResourceID       string         `json:"resource_id,omitempty"`
	Status           string         `json:"status"`
	Details          map[string]any `json:"details,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

type ReleaseSLAWaiver struct {
	ID         string     `json:"id"`
	ReleaseID  string     `json:"release_id"`
	ProjectID  string     `json:"project_id,omitempty"`
	Scope      string     `json:"scope"`
	Reason     string     `json:"reason"`
	ApprovedBy string     `json:"approved_by,omitempty"`
	Status     string     `json:"status"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type ExternalResultImportFilter struct {
	ProjectID     string
	ApplicationID string
	ReleaseID     string
	Provider      string
	Limit         int
	Offset        int
}

type ExternalResultImport struct {
	Activity      *ObjectActivitySummary `json:"activity,omitempty"`
	ID            string                 `json:"id"`
	Provider      string                 `json:"provider"`
	Name          string                 `json:"name"`
	ProjectID     string                 `json:"project_id,omitempty"`
	ApplicationID string                 `json:"application_id,omitempty"`
	ReleaseID     string                 `json:"release_id,omitempty"`
	ScenarioID    string                 `json:"scenario_id,omitempty"`
	Source        string                 `json:"source,omitempty"`
	Summary       map[string]any         `json:"summary,omitempty"`
	RawResult     map[string]any         `json:"raw_result,omitempty"`
	// ArchiveRecord is durable internal storage metadata for an imported APEX
	// Load evidence bundle. It is intentionally omitted from API JSON so object
	// backend bucket/container details and local cache paths are not exposed.
	ArchiveRecord *RunArchiveRecord `json:"-"`
	ContentHash   string            `json:"content_hash,omitempty"`
	HasArchive    bool              `json:"has_archive,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
}

type UsageAccountingSnapshot struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id,omitempty"`
	GeneratedAt time.Time `json:"generated_at"`
	PayloadJSON string    `json:"payload_json"`
	CreatedAt   time.Time `json:"created_at"`
}

type AuthoringSession struct {
	ID                   string         `json:"id"`
	ProjectID            string         `json:"project_id,omitempty"`
	Source               string         `json:"source"`
	Name                 string         `json:"name"`
	Status               string         `json:"status"`
	Draft                *dsl.Script    `json:"draft,omitempty"`
	ReviewState          map[string]any `json:"review_state,omitempty"`
	NextActions          []string       `json:"next_actions,omitempty"`
	BlockingHealthInputs []string       `json:"blocking_health_inputs,omitempty"`
	ApprovalReady        bool           `json:"approval_ready"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
	LastAccessedAt       time.Time      `json:"last_accessed_at"`
}

type Domain struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DomainFeaturePolicy stores the domain-level feature configuration. An absent
// row is represented by callers as revision "0" with no disabled features.
// DisabledFeatureIDs may contain identifiers introduced by a newer controller;
// writers must preserve those identifiers during mixed-version upgrades.
type DomainFeaturePolicy struct {
	DomainID           string    `json:"domain_id"`
	DisabledFeatureIDs []string  `json:"disabled_feature_ids"`
	Revision           string    `json:"revision"`
	CreatedAt          time.Time `json:"created_at,omitempty"`
	UpdatedAt          time.Time `json:"updated_at,omitempty"`
}

type ApplicationRepository struct {
	ID          string    `json:"id"`
	DomainID    string    `json:"domain_id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type RepositoryCategory struct {
	ID           string    `json:"id"`
	DomainID     string    `json:"domain_id"`
	RepositoryID string    `json:"repository_id"`
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	SortOrder    int       `json:"sort_order,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Application struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id,omitempty"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Release struct {
	ID                   string            `json:"id"`
	GroupID              string            `json:"group_id,omitempty"`
	ApplicationID        string            `json:"application_id"`
	ApplicationReleaseID string            `json:"application_release_id,omitempty"`
	MemberIDs            map[string]string `json:"member_ids,omitempty"`
	ProjectID            string            `json:"project_id,omitempty"`
	Name                 string            `json:"name"`
	CreatedAt            time.Time         `json:"created_at"`
	UpdatedAt            time.Time         `json:"updated_at"`
	ArchivedAt           *time.Time        `json:"archived_at,omitempty"`
}

type Scenario struct {
	ArchivedAt       *time.Time `json:"archived_at,omitempty"`
	TerminationMode  string     `json:"termination_mode,omitempty"`
	ID               string     `json:"id"`
	RefKey           string     `json:"ref_key,omitempty"`
	Name             string     `json:"name"`
	WorkloadShapeID  string     `json:"workload_shape_id,omitempty"`
	Duration         string     `json:"duration"`
	StartDelay       string     `json:"start_delay,omitempty"`
	ScenarioMode     string     `json:"scenario_mode,omitempty"`
	ScriptShakeout   bool       `json:"script_shakeout,omitempty"`
	ResourceBaseline bool       `json:"resource_baseline,omitempty"`
	Assignment       any        `json:"assignment,omitempty"`
	GoalConfig       any        `json:"goal_config,omitempty"`
	RuntimeSettings  any        `json:"runtime_settings,omitempty"`
	TrafficProfile   any        `json:"traffic_profile,omitempty"`
	// JointEvidence is the scenario's joint evidence v4 projection (JSON
	// blob), carried to every run created from the scenario.
	JointEvidence any `json:"joint_evidence,omitempty"`
	// ProjectID is the project that owns the scenario (scenarios.project_id,
	// WP4.2). Every script of the scenario belongs to it, and a scenario
	// with no scripts keeps it. A write that leaves it empty keeps the
	// stored project, or for a new scenario takes its scripts' project (the
	// default project when it has none). It never changes once stored.
	ProjectID string `json:"project_id,omitempty"`
	// TelemetryAcceptancePolicyID names the project telemetry acceptance
	// policy every run created from the scenario inherits; empty uses the
	// project's default.
	TelemetryAcceptancePolicyID string `json:"telemetry_acceptance_policy_id,omitempty"`
	// TelemetryBudgetPolicyID names the project telemetry budget policy that
	// sets the live budgets of every run created from the scenario; empty
	// uses the system threshold settings.
	TelemetryBudgetPolicyID string    `json:"telemetry_budget_policy_id,omitempty"`
	CreatedAt               time.Time `json:"created_at"`
	UpdatedAt               time.Time `json:"updated_at"`
}

type ScenarioScript struct {
	ScenarioID     string      `json:"scenario_id,omitempty"`
	Order          int         `json:"order"`
	Name           string      `json:"name,omitempty"`
	ScriptID       string      `json:"script_id"`
	VUsers         int         `json:"vusers"`
	RampUp         string      `json:"ramp_up,omitempty"`
	RampDown       string      `json:"ramp_down,omitempty"`
	StartOffset    string      `json:"start_offset,omitempty"`
	Stages         []LoadStage `json:"stages,omitempty"`
	Iterations     *int        `json:"iterations,omitempty"`
	Initialization string      `json:"initialization,omitempty"`
	// Role distinguishes load groups ("load", default) from browser experience
	// canaries ("observer"); validated against the script protocol at test
	// creation.
	Role string `json:"role,omitempty"`
	// RuntimeSettings holds per-group runtime overrides as an opaque JSON value
	// (mirrors Scenario.RuntimeSettings); decoded into *RuntimeSettingsOverride upstream.
	RuntimeSettings any `json:"runtime_settings,omitempty"`
	// Assignment holds per-group generator placement overrides as opaque JSON
	// (mirrors Scenario.Assignment); decoded into *GeneratorAssignmentSettings upstream.
	Assignment any `json:"assignment,omitempty"`
	// TransactionResponseTimeSLAMs overrides the scenario-wide default for this
	// group. Nil means inherit the scenario default.
	TransactionResponseTimeSLAMs *float64 `json:"transaction_response_time_sla_ms,omitempty"`
	// ParameterOverrides are this group's sparse script-parameter overrides,
	// keyed by parameter name. Nil means the group overrides nothing.
	ParameterOverrides map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
}

type LoadStage struct {
	Name         string   `json:"name,omitempty"`
	Type         string   `json:"type"`
	Duration     string   `json:"duration"`
	TargetVUsers int      `json:"target_vusers,omitempty"`
	TargetTPS    *float64 `json:"target_tps,omitempty"`
	Warmup       bool     `json:"warmup,omitempty"`
}

type ScenarioSchedule struct {
	ID                       string                      `json:"id"`
	ScenarioID               string                      `json:"scenario_id"`
	ProjectID                string                      `json:"project_id,omitempty"`
	Revision                 int                         `json:"revision,omitempty"`
	Name                     string                      `json:"name"`
	CronExpr                 string                      `json:"cron_expr"`
	Timezone                 string                      `json:"timezone,omitempty"`
	ReleaseID                string                      `json:"release_id,omitempty"`
	TimeslotID               string                      `json:"timeslot_id,omitempty"`
	RunNameTemplate          string                      `json:"run_name_template,omitempty"`
	Enabled                  bool                        `json:"enabled"`
	ApprovalPolicy           string                      `json:"approval_policy,omitempty"`
	MissedRunPolicy          string                      `json:"missed_run_policy,omitempty"`
	ConflictSummary          string                      `json:"conflict_summary,omitempty"`
	LastOccurrence           *ScenarioScheduleOccurrence `json:"last_occurrence,omitempty"`
	NextRequiredAction       string                      `json:"next_required_action,omitempty"`
	PendingApprovalID        string                      `json:"pending_approval_id,omitempty"`
	OwnerSubject             string                      `json:"owner_subject,omitempty"`
	OwnerDisplayName         string                      `json:"owner_display_name,omitempty"`
	Governance               *ScenarioScheduleGovernance `json:"governance,omitempty"`
	BlackoutWindows          []ScenarioScheduleWindow    `json:"blackout_windows,omitempty"`
	MaintenanceWindows       []ScenarioScheduleWindow    `json:"maintenance_windows,omitempty"`
	AvailabilityWindows      []ScenarioScheduleWindow    `json:"availability_windows,omitempty"`
	AnalysisPolicySelections any                         `json:"analysis_policy_selections,omitempty"`
	LastRunTestID            string                      `json:"last_run_test_id,omitempty"`
	LastRunAt                *time.Time                  `json:"last_run_at,omitempty"`
	NextRunAt                *time.Time                  `json:"next_run_at,omitempty"`
	// DisabledFrom/DisabledUntil define an optional date-range pause: while a
	// candidate run time falls within [DisabledFrom, DisabledUntil) the schedule
	// is suppressed without disabling it outright. Either bound may be nil
	// (open-ended pause start/end).
	DisabledFrom  *time.Time `json:"disabled_from,omitempty"`
	DisabledUntil *time.Time `json:"disabled_until,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type ScenarioScheduleGovernance struct {
	RBACReview    ScenarioScheduleRBACReview  `json:"rbac_review"`
	QuotaReview   ScenarioScheduleQuotaReview `json:"quota_review"`
	PolicyVersion string                      `json:"policy_version,omitempty"`
}

type ScenarioScheduleRBACReview struct {
	Decision      string    `json:"decision"`
	ReviewedAt    time.Time `json:"reviewed_at"`
	ReviewedBy    string    `json:"reviewed_by,omitempty"`
	RequiredRoles []string  `json:"required_roles,omitempty"`
	ReviewSource  string    `json:"review_source,omitempty"`
}

type ScenarioScheduleQuotaReview struct {
	Decision             string   `json:"decision"`
	ProjectMaxConcurrent int      `json:"project_max_concurrent_tests,omitempty"`
	ProjectMaxVUsers     int      `json:"project_max_vusers,omitempty"`
	EstimatedPeakVUsers  int      `json:"estimated_peak_vusers,omitempty"`
	Findings             []string `json:"findings,omitempty"`
}

type ScenarioScheduleWindow struct {
	Name       string `json:"name,omitempty"`
	DaysOfWeek []int  `json:"days_of_week,omitempty"`
	StartTime  string `json:"start_time"`
	EndTime    string `json:"end_time"`
	Timezone   string `json:"timezone,omitempty"`
}

type ScenarioScheduleOccurrence struct {
	ID               string `json:"id"`
	ScheduleID       string `json:"schedule_id"`
	ScenarioID       string `json:"scenario_id"`
	ProjectID        string `json:"project_id,omitempty"`
	ScheduleRevision int    `json:"schedule_revision,omitempty"`
	Revision         int64  `json:"revision,omitempty"`
	// TransitionToken is an internal compare-and-swap fence. It must never be
	// exposed through the REST representations that marshal this storage type.
	TransitionToken string     `json:"-"`
	PlannedAt       time.Time  `json:"planned_at"`
	MaterializedAt  *time.Time `json:"materialized_at,omitempty"`
	Status          string     `json:"status"`
	ReasonCode      string     `json:"reason_code,omitempty"`
	TestID          string     `json:"test_id,omitempty"`
	ApprovalID      string     `json:"approval_id,omitempty"`
	ConflictSummary string     `json:"conflict_summary,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ScheduleDeleteResult distinguishes a missing schedule from a schedule whose
// durable occurrence anchor is still in flight. Callers must surface the latter
// as a conflict; cascading it would erase the scheduler's idempotency fence.
type ScheduleDeleteResult string

const (
	ScheduleDeleteDeleted                   ScheduleDeleteResult = "deleted"
	ScheduleDeleteMissing                   ScheduleDeleteResult = "missing"
	ScheduleDeleteBlockedByActiveOccurrence ScheduleDeleteResult = "blocked_active_occurrence"
)

// ScheduleOccurrenceDeleteResult permits pruning only terminal history. An
// active occurrence is the durable correlation boundary for materialization and
// cannot be removed safely while a test/run side effect may still be pending.
type ScheduleOccurrenceDeleteResult string

const (
	ScheduleOccurrenceDeleteDeleted         ScheduleOccurrenceDeleteResult = "deleted"
	ScheduleOccurrenceDeleteMissing         ScheduleOccurrenceDeleteResult = "missing"
	ScheduleOccurrenceDeleteBlockedByStatus ScheduleOccurrenceDeleteResult = "blocked_nonterminal_status"
)

type ScenarioScheduleApproval struct {
	ID               string     `json:"id"`
	ScheduleID       string     `json:"schedule_id"`
	ScenarioID       string     `json:"scenario_id"`
	ProjectID        string     `json:"project_id,omitempty"`
	ScheduleRevision int        `json:"schedule_revision,omitempty"`
	Policy           string     `json:"policy"`
	Status           string     `json:"status"`
	RequestedBy      string     `json:"requested_by,omitempty"`
	RequestedAt      time.Time  `json:"requested_at"`
	ResolvedBy       string     `json:"resolved_by,omitempty"`
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`
	DecisionReason   string     `json:"decision_reason,omitempty"`
	RequiredRole     string     `json:"required_role,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// CapacityReservation is a forward-booking of a capacity window (the
// LoadRunner Enterprise "timeslot" analog). It reuses the project/approval
// vocabulary of scenario schedules: ApprovalState moves pending → approved →
// rejected, and a reservation may be bound to exactly one test run.
type CapacityReservation struct {
	ID                string                      `json:"id"`
	ProjectID         string                      `json:"project_id"`
	ScenarioID        *string                     `json:"scenario_id,omitempty"`
	StartAt           time.Time                   `json:"start_at"`
	EndAt             time.Time                   `json:"end_at"`
	Timezone          string                      `json:"timezone,omitempty"`
	RequestedCapacity *CapacityReservationRequest `json:"requested_capacity,omitempty"`
	ApprovalState     string                      `json:"approval_state"`
	ApprovalID        *string                     `json:"approval_id,omitempty"`
	BoundTestID       *string                     `json:"bound_test_id,omitempty"`
	BoundTestStatus   *string                     `json:"bound_test_status,omitempty"`
	ConflictSummary   string                      `json:"conflict_summary,omitempty"`
	CreatedAt         time.Time                   `json:"created_at"`
	UpdatedAt         time.Time                   `json:"updated_at"`
}

// CapacityReservationRequest is the requested capacity envelope for a timeslot.
type CapacityReservationRequest struct {
	Generators *int   `json:"generators,omitempty"`
	VUsers     *int   `json:"vusers,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	LoadZone   string `json:"load_zone,omitempty"`
	// PoolID scopes a forward-booked timeslot to a specific fleet pool's capacity
	// envelope. Empty means a global timeslot (unchanged). Stored in the
	// requested_capacity_json blob, so no schema migration is required.
	PoolID string `json:"pool_id,omitempty"`
}

type SchedulerLease struct {
	Name       string    `json:"name"`
	OwnerID    string    `json:"owner_id"`
	Generation uint64    `json:"generation"`
	AcquiredAt time.Time `json:"acquired_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	// SlotAware records whether the holder's build declared slot awareness via
	// apexload.slot_aware before writing the lease row (migration 105).
	SlotAware bool `json:"-"`
	// PreviousOwnerID is the owner token the row named just before the
	// acquisition or renewal that returned this term, read in the same
	// transaction (TryAcquireSchedulerLeaseTermContext), or "" when that
	// acquisition created the row. PreviousOwnerKnown reports whether the
	// store answered it. Neither is stored or serialized.
	PreviousOwnerID    string `json:"-"`
	PreviousOwnerKnown bool   `json:"-"`
	// LockWait is how long the statement that returned this term waited
	// between its receipt by the database and the row update, by the
	// database's clock: mostly a wait for the lease row's lock (PostgreSQL;
	// zero where the store does not measure it). The execution leader keeps
	// it out of the link latency it bounds renewal attempts by. Neither
	// stored nor serialized.
	LockWait time.Duration `json:"-"`
}

type SharedDataPool struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Schema      map[string]string `json:"schema,omitempty"`
	ProjectID   string            `json:"project_id,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	ArchivedAt  *time.Time        `json:"archived_at,omitempty"`
	// Columns is the display and export order of the pool's parameters: the
	// source file's header order, then columns added in the editor. Row data
	// is a map, so without it every view would sort columns alphabetically.
	// It is an order hint only; a row key it does not list still shows, after
	// the listed columns.
	Columns []string `json:"columns,omitempty"`
}

type SharedDataPoolRow struct {
	ID        string            `json:"id"`
	PoolID    string            `json:"pool_id"`
	Data      map[string]string `json:"data"`
	Status    string            `json:"status,omitempty"`
	Version   int               `json:"version"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type ScenarioDataPoolBinding struct {
	ID                string            `json:"id"`
	ScenarioID        string            `json:"scenario_id,omitempty"`
	PoolID            string            `json:"pool_id"`
	PoolName          string            `json:"pool_name,omitempty"`
	Alias             string            `json:"alias"`
	AccessMode        string            `json:"access_mode"`
	SelectionStrategy string            `json:"selection_strategy"`
	LiveOptions       *LiveTableOptions `json:"live_options,omitempty"`
	Scope             string            `json:"scope,omitempty"`
	ProjectTableID    string            `json:"project_table_id,omitempty"`
	CreatedAt         time.Time         `json:"created_at,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at,omitempty"`
}

type Project struct {
	ID         string          `json:"id"`
	DomainID   string          `json:"domain_id,omitempty"`
	CategoryID string          `json:"category_id,omitempty"`
	Name       string          `json:"name"`
	Settings   ProjectSettings `json:"settings,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// ProjectAuthoringPolicy applies only to ordinary PUT script/scenario saves. Other
// authored mutations retain their independently declared compatibility policy.
type ProjectAuthoringPolicy struct {
	RequireScriptSaveIfMatch   bool `json:"require_script_save_if_match,omitempty"`
	RequireScenarioSaveIfMatch bool `json:"require_scenario_save_if_match,omitempty"`
}

// ProjectTelemetryPolicy holds a project's telemetry evidence opt-ins.
type ProjectTelemetryPolicy struct {
	// ClientRenderEvidence lets dashboard tabs viewing the project's live
	// runs report how long a publication took from receipt to render
	// (advisory; it never affects run health).
	ClientRenderEvidence bool `json:"client_render_evidence,omitempty"`
}

// ProjectAnalysisSettings are a project's analysis opt-ins. Each flag is on
// when it is set here or when the deployment's matching environment list
// names the project; the environment lists stay deployment-wide overrides.
// The block changes only through PUT /projects/{id}/analysis-settings, which
// stamps Revision, UpdatedAt and UpdatedBy and audits the change.
type ProjectAnalysisSettings struct {
	RootCause    ProjectRootCauseSettings   `json:"root_cause"`
	BusinessKeys ProjectBusinessKeySettings `json:"business_keys"`
	Revision     int64                      `json:"revision"`
	UpdatedAt    time.Time                  `json:"updated_at"`
	UpdatedBy    string                     `json:"updated_by,omitempty"`
}

// ProjectRootCauseSettings gate root-cause v2 for a project. Enabled computes
// analyses, Present shows them in summaries and reports, AutoAnalyze queues
// one for every archived run (it needs Enabled) and AutoEnrich freezes an
// enriched evidence revision when a run's archive is finalized. Narrate lets the
// configured AI model write a completed analysis up when an editor asks; no
// deployment list turns it on.
type ProjectRootCauseSettings struct {
	Enabled     bool `json:"enabled"`
	Present     bool `json:"present"`
	AutoAnalyze bool `json:"auto_analyze"`
	AutoEnrich  bool `json:"auto_enrich"`
	Narrate     bool `json:"narrate"`
}

// ProjectBusinessKeySettings gate business-key digests and lookups.
type ProjectBusinessKeySettings struct {
	Enabled bool `json:"enabled"`
}

type ProjectSettings struct {
	Authoring *ProjectAuthoringPolicy `json:"authoring,omitempty"`
	Telemetry *ProjectTelemetryPolicy `json:"telemetry,omitempty"`
	// Analysis holds the project's analysis opt-ins; nil means none is set.
	Analysis           *ProjectAnalysisSettings `json:"analysis,omitempty"`
	RedactionRules     []engine.RedactionRule   `json:"redaction_rules,omitempty"`
	MaxConcurrentTests int                      `json:"max_concurrent_tests,omitempty"`
	MaxVUsers          int                      `json:"max_vusers,omitempty"`
	GitHub             GitHubProjectPolicy      `json:"github,omitempty"`
	// Per-test hard caps (reject at creation, not queue). MaxVUsersPerTest bounds
	// a single test's VUser count; MaxTestDurationMinutes bounds a single test's
	// duration. Zero means no limit.
	MaxVUsersPerTest       int `json:"max_vusers_per_test,omitempty"`
	MaxTestDurationMinutes int `json:"max_test_duration_minutes,omitempty"`
	// PoolQuotas caps this project's footprint on a specific fleet pool, keyed by
	// fleet-pool ID. It is an ADDITIVE admission gate: a pool-assigned run must pass
	// both the project-wide limits above and the matching pool quota here. Zero
	// fields mean no limit; an absent key means no pool-specific cap.
	PoolQuotas map[string]PoolProjectQuota `json:"pool_quotas,omitempty"`
	Features   ProjectFeatureFlags         `json:"features,omitempty"`
	// RecordingProfiles are the project's saved recording options, applied
	// by the proxy and browser recorders and HAR imports.
	RecordingProfiles []recordingprofile.Profile `json:"recording_profiles,omitempty"`
	// LLMDeployments holds user-configured LLM deployment cost profiles (WP5.3).
	LLMDeployments []econ.DeploymentSpec `json:"llm_deployments,omitempty"`
}

// ProjectFeatureFlags are explicit preview opt-ins. They default false so a
// script cannot silently activate higher-risk runtime behavior merely by being
// copied into another project.
type ProjectFeatureFlags struct {
	SuccessfulMessageDetail bool `json:"successful_message_detail,omitempty"`
	ControlParallel         bool `json:"control_parallel,omitempty"`
	NativeElasticCapacity   bool `json:"native_elastic_capacity,omitempty"`
	PrivilegedMonitors      bool `json:"privileged_monitors,omitempty"`
	MediaStream             bool `json:"media_stream,omitempty"`
}

// PoolProjectQuota bounds a single project's concurrent footprint on one fleet
// pool (admission-time, queue-on-exceed — same semantics as the project-wide
// concurrency/VUser limits).
type PoolProjectQuota struct {
	MaxVUsers          int `json:"max_vusers,omitempty"`
	MaxConcurrentTests int `json:"max_concurrent_tests,omitempty"`
}

type Folder struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	ParentID  *string   `json:"parent_id,omitempty"`
	Name      string    `json:"name"`
	Category  string    `json:"category"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type RunArchiveRecord struct {
	// RunIncarnation and ExecutionGeneration carry verified orphan identity in
	// the finalization outbox.
	// Catalog reads recover identity from their integrity-anchored manifest.
	RunIncarnation       string    `json:"run_incarnation,omitempty"`
	ExecutionGeneration  uint64    `json:"execution_generation,omitempty"`
	TestID               string    `json:"test_id"`
	RefKey               string    `json:"ref_key,omitempty"`
	SchemaVersion        string    `json:"schema_version"`
	ArchiveBackend       string    `json:"archive_backend,omitempty"`
	ArchivePath          string    `json:"archive_path"`
	ManifestPath         string    `json:"manifest_path"`
	ManifestSHA256       string    `json:"manifest_sha256,omitempty"`
	ArchiveURI           string    `json:"archive_uri,omitempty"`
	ManifestURI          string    `json:"manifest_uri,omitempty"`
	TransactionCount     int64     `json:"transaction_count"`
	ResourceSampleCount  int64     `json:"resource_sample_count"`
	IntervalSummaryCount int64     `json:"interval_summary_count"`
	TrendPointJSON       string    `json:"trend_point_json,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	CompletedAt          time.Time `json:"completed_at"`
}

// ArchiveCleanupJob is a durable outbox entry for archive object deletion.
// Test and project metadata can be removed transactionally, while the serialized
// archive record remains available until physical backend/local cleanup succeeds.
type ArchiveCleanupJob struct {
	TestID        string           `json:"test_id"`
	ProjectID     string           `json:"project_id"`
	ArchiveRecord RunArchiveRecord `json:"archive_record"`
	Attempts      int              `json:"attempts"`
	LastError     string           `json:"last_error,omitempty"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}

// ArchiveVersionCleanupJob durably retains a superseded immutable object-store
// publication until its exact URI prefix has been removed. It is separate from
// ArchiveCleanupJob because one test can accumulate several retired versions,
// while test/project deletion has only one current catalog pointer.
type ArchiveVersionCleanupJob struct {
	ID            string           `json:"id"`
	TestID        string           `json:"test_id"`
	ProjectID     string           `json:"project_id"`
	ArchiveRecord RunArchiveRecord `json:"archive_record"`
	Attempts      int              `json:"attempts"`
	LastError     string           `json:"last_error,omitempty"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}

// ArchiveFinalizationJob is the durable intent to finish publishing an archive
// and commit its catalog record. The local archive is already committed before
// this row is written. Adjunct publication prepares its next manifest bytes and
// digest durably before local replacement, allowing fenced retries after a
// restart without changing the immutable telemetry trust anchors.
type ArchiveFinalizationJob struct {
	TestID           string           `json:"test_id"`
	ProjectID        string           `json:"project_id"`
	ArchiveRecord    RunArchiveRecord `json:"archive_record"`
	PersistArtifacts bool             `json:"persist_artifacts"`
	Generation       int64            `json:"generation"`
	// IntentToken is regenerated for every logical upsert. Unlike Generation,
	// it cannot suffer ABA when a completed row is deleted and later recreated.
	IntentToken string `json:"-"`
	// RefreshToken is the archive-refresh intent observed while this publication
	// was created. Completion conditionally acknowledges only that token.
	// PreparedManifestJSON is a private durable commit marker for adjunct recovery.
	// It is loaded only for individual jobs, never in list snapshots or API JSON.
	PreparedManifestJSON string    `json:"-"`
	RefreshToken         string    `json:"-"`
	Attempts             int       `json:"attempts"`
	LastError            string    `json:"last_error,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// ArchiveRefreshJob records that archive adjunct artifacts (currently test
// notes and the generated manifest) must be rebuilt. It deliberately carries
// no archive pointer: note CRUD can commit the dirty bit even before an archive
// exists, and the leader resolves the current catalog/finalization record while
// holding the per-test publication fence.
type ArchiveRefreshJob struct {
	TestID      string    `json:"test_id"`
	ProjectID   string    `json:"project_id"`
	Generation  int64     `json:"generation"`
	IntentToken string    `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type TestNote struct {
	ID        string    `json:"id"`
	TestID    string    `json:"test_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// ScriptRecordingObservation is one recorded request/response exchange in a
// script's baseline. It mirrors correlate.Observation but keeps the storage
// layer free of a dependency on the convert/correlate package.
type ScriptRecordingObservation struct {
	ID              int               `json:"id"`
	RequestURL      string            `json:"request_url,omitempty"`
	RequestBody     string            `json:"request_body,omitempty"`
	RequestHeaders  map[string]string `json:"request_headers,omitempty"`
	ResponseBody    string            `json:"response_body,omitempty"`
	ResponseHeaders map[string]string `json:"response_headers,omitempty"`
}

// ScriptRecordingRecord is a per-script recorded baseline: the original recorded
// exchanges that the script was generated from, keyed by the DSL action index
// each exchange produced. Observations is the disclosure-safe persistence view.
// CorrelationObservations is accepted only as a legacy in-memory input and is
// discarded; diagnosis uses EncryptedCorrelationObservations.
type ScriptRecordingRecord struct {
	ScriptID      string `json:"script_id"`
	SchemaVersion string `json:"schema_version,omitempty"`
	// ProjectID and ScriptIncarnation bind this sidecar to one durable script
	// row, not merely to a reusable caller-controlled script ID. They remain
	// storage-internal because callers authorize against the parent script.
	ProjectID         string `json:"-"`
	ScriptIncarnation string `json:"-"`
	// ScriptUpdatedAt is the optimistic fence used only while saving. The
	// recording row is accepted only if this exact parent revision is still live.
	ScriptUpdatedAt time.Time `json:"-"`
	// ActionGraphDigest binds the observations to the exact canonical action
	// graph that produced them. It is storage-internal because exposing a digest
	// of credential-bearing request structure is unnecessary at the API boundary.
	ActionGraphDigest string                       `json:"-"`
	Source            string                       `json:"source,omitempty"`
	Sensitivity       string                       `json:"sensitivity,omitempty"`
	RequestCount      int                          `json:"request_count"`
	Observations      []ScriptRecordingObservation `json:"observations"`
	// CorrelationObservations is a legacy in-memory compatibility input that the
	// persistence boundary discards. It may contain raw credentials, so it must
	// never participate in generic JSON serialization.
	CorrelationObservations []ScriptRecordingObservation `json:"-"`
	// EncryptedCorrelationObservations is an opaque API-layer AES-GCM payload.
	// Storage never decrypts it and never persists CorrelationObservations as
	// plaintext. The field is intentionally excluded from API serialization.
	EncryptedCorrelationObservations string    `json:"-"`
	CreatedAt                        time.Time `json:"created_at"`
	UpdatedAt                        time.Time `json:"updated_at"`
}

const (
	ScriptRecordingSidecarNone = iota
	ScriptRecordingSidecarV1
	ScriptRecordingSidecarV2
	ScriptRecordingSidecarV3
)

// ScriptRecordingStatusRecord is the bounded metadata projection used by the
// viewer-polled recording status endpoint. It deliberately contains neither
// observations_json nor correlation_observations_json. CorrelationMetadataCurrent
// is true only when the count and sidecar-version witnesses describe this exact
// recording revision.
type ScriptRecordingStatusRecord struct {
	ScriptID                    string
	ProjectID                   string
	ScriptIncarnation           string
	SchemaVersion               string
	ActionGraphDigest           string
	Source                      string
	Sensitivity                 string
	RequestCount                int
	CorrelationObservationCount int
	CorrelationSidecarVersion   int
	CorrelationMetadataCurrent  bool
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
}

// TestRecord represents a persisted test run.
type TestRecord struct {
	// ScenarioAutoAssigned: the run named no scenario and storage gave it its
	// project's scenario for its scripts (scripts_only_run_scenario.go); the
	// run did not choose it (ScenarioChosenByRun).
	ScenarioAutoAssigned bool       `json:"scenario_auto_assigned,omitempty"`
	TerminationMode      string     `json:"termination_mode,omitempty"`
	ID                   string     `json:"id"`
	RefKey               string     `json:"ref_key,omitempty"`
	MaterializationKey   string     `json:"materialization_key,omitempty"`
	Name                 string     `json:"name"`
	Status               string     `json:"status"`
	ApplicationID        string     `json:"application_id,omitempty"`
	ReleaseID            string     `json:"release_id,omitempty"`
	ScenarioID           string     `json:"scenario_id,omitempty"`
	ProjectID            string     `json:"project_id,omitempty"`
	FolderID             *string    `json:"folder_id,omitempty"`
	ScenarioMode         string     `json:"scenario_mode,omitempty"`
	ScriptShakeout       bool       `json:"script_shakeout,omitempty"`
	ResourceBaseline     bool       `json:"resource_baseline,omitempty"`
	StartDelay           string     `json:"start_delay,omitempty"`
	Assignment           any        `json:"assignment,omitempty"` // JSON blob
	TotalVUsers          int        `json:"total_vusers"`
	Duration             int64      `json:"duration_ns"`
	StartTime            time.Time  `json:"start_time"`
	ScheduledStartAt     *time.Time `json:"scheduled_start_at,omitempty"`
	StopAt               *time.Time `json:"stop_at,omitempty"`
	StartedAt            *time.Time `json:"started_at,omitempty"`
	PendingSince         *time.Time `json:"pending_since,omitempty"`
	PausedAt             *time.Time `json:"paused_at,omitempty"`
	CumulativePause      int64      `json:"cumulative_pause_ns,omitempty"`
	// ContinuityCheckpoint is the controller-owned adoption checkpoint for HA
	// run continuity (docs/HA_RUN_CONTINUITY_PLAN.md). It is opaque JSON written
	// only through UpdateTestContinuityCheckpointIfLeaseHeld, never by SaveTest,
	// and never serialized: it carries a wrapped run-supervision credential.
	// The run's terminal status transaction retires it to the record a
	// finished run still needs (RetireRunContinuityCheckpointJSON), without
	// the credential.
	ContinuityCheckpoint  string                    `json:"-"`
	CapacityWindowStartAt *time.Time                `json:"capacity_window_start_at,omitempty"`
	CapacityWindowEndAt   *time.Time                `json:"capacity_window_end_at,omitempty"`
	BaselinePinned        bool                      `json:"baseline_pinned,omitempty"`
	BaselinePinnedAt      *time.Time                `json:"baseline_pinned_at,omitempty"`
	EndTime               *time.Time                `json:"end_time,omitempty"`
	Error                 string                    `json:"error,omitempty"`
	CreatedBySubject      string                    `json:"created_by_subject,omitempty"`
	CreatedByDisplayName  string                    `json:"created_by_display_name,omitempty"`
	StartedBySubject      string                    `json:"started_by_subject,omitempty"`
	StartedByDisplayName  string                    `json:"started_by_display_name,omitempty"`
	StoppedBySubject      string                    `json:"stopped_by_subject,omitempty"`
	StoppedByDisplayName  string                    `json:"stopped_by_display_name,omitempty"`
	Groups                any                       `json:"groups"`                     // JSON blob
	DataPools             []ScenarioDataPoolBinding `json:"data_pools,omitempty"`       // JSON blob
	RuntimeSettings       any                       `json:"runtime_settings,omitempty"` // JSON blob
	GoalConfig            any                       `json:"goal_config,omitempty"`      // JSON blob
	TrafficProfile        any                       `json:"traffic_profile,omitempty"`  // JSON blob
	ELKCapture            any                       `json:"elk_capture,omitempty"`      // JSON blob
	MonitorBindings       *MonitorBindings          `json:"monitor_bindings,omitempty"`
	TraceContext          any                       `json:"trace_context,omitempty"` // JSON blob
	// JointEvidence is the run's joint evidence v4 projection (JSON blob).
	JointEvidence            any `json:"joint_evidence,omitempty"`
	AnalysisPolicySelections any `json:"analysis_policy_selections,omitempty"`
	DynatraceCapture         any `json:"dynatrace_capture,omitempty"`       // JSON blob
	StartAuthorization       any `json:"start_authorization,omitempty"`     // JSON blob
	ExecutionPlanApproval    any `json:"execution_plan_approval,omitempty"` // JSON blob
	ExecutionPlan            any `json:"execution_plan,omitempty"`          // JSON blob: the plan run that started this run
	// InitialProvenance is the immutable, masked start-of-run archive snapshot.
	// It is stored as an opaque JSON blob because the API archive model must not
	// become a dependency of the storage package.
	InitialProvenance any `json:"initial_provenance,omitempty"`
	// TimeslotID persists the capacity reservation a run is bound to, so the
	// binding survives a controller restart / HA failover and can be re-validated
	// at launch time.
	TimeslotID *string `json:"timeslot_id,omitempty"`
	// TelemetryAcceptancePolicyID names the telemetry acceptance policy the
	// run asked for instead of its project's default; empty uses the default.
	TelemetryAcceptancePolicyID string `json:"telemetry_acceptance_policy_id,omitempty"`
	// TelemetryBudgetPolicyID names the telemetry budget policy the run asked
	// for instead of the system threshold settings; empty uses the settings.
	TelemetryBudgetPolicyID string `json:"telemetry_budget_policy_id,omitempty"`
	// ExecutionGeneration is the HA execution lease generation of the term that
	// executes the run. The lease-fenced Start transition stamps it and run
	// adoption advances it; SaveTest never writes it. Zero means the run was
	// never started under a durable execution fence. Archive recovery compares
	// it with the archive provenance to identify a failed-over run's archive.
	ExecutionGeneration uint64 `json:"-"`
	// ExecutionSlot records which controller execution slot owns or bound the
	// run (0 = primary/default). SaveTest never writes it; only slot-binding
	// transitions set it (migration 104).
	ExecutionSlot int `json:"-"`
	// Phase 3 (migration 108) placement-state, advisory intended_slot,
	// grant-term fencing, and durable quota ceiling fields. Controller-owned
	// and excluded from testRowColumnNames so full-row saves never overwrite them.
	PlacementState  string `json:"-"`
	IntendedSlot    int    `json:"-"`
	GrantSlot       int    `json:"-"`
	GrantOwnerID    string `json:"-"`
	GrantGeneration uint64 `json:"-"`
	GrantID         string `json:"-"`
	ReservedVUsers  int    `json:"-"`
	// TerminalSummaryJSON is the finished run's summary (its compacted last
	// metrics point and sparkline), an opaque JSON blob with a schema_version
	// that the API package owns (data-model remediation WP5.3). It is written
	// once, in the same statement that records the terminal status: a status
	// write and a full-row save of a terminal run store it only while the row
	// has none, and a write that leaves the run non-terminal clears it. Boot
	// and HA reload read it instead of the interval history.
	TerminalSummaryJSON string `json:"-"`

	// Expected parent revisions are optional create-only compare-and-swap
	// evidence. They are checked while the parent rows are locked in the same
	// transaction that inserts the test and are never persisted with the row.
	ExpectedProjectUpdatedAt       time.Time `json:"-"`
	ExpectedApplicationUpdatedAt   time.Time `json:"-"`
	ExpectedReleaseUpdatedAt       time.Time `json:"-"`
	ExpectedStartAdmissionRevision int64     `json:"-"`
	// Transient admission quota context populated by slot-0 start paths so the
	// start transaction re-validates global/project/pool ceilings atomically
	// before inserting test_quota_reservations.
	EnforceQuotaOnStart      bool `json:"-"`
	GlobalMaxConcurrentTests int  `json:"-"`
	PrecomputedQuotaCeiling  int  `json:"-"`
	// SkipQuotaLedgerOnStart keeps a slot-0 start from writing its
	// test_quota_reservations row. Set with scale-out off, where nothing reads
	// the ledger and the pre-scale-out start wrote no such row.
	SkipQuotaLedgerOnStart bool `json:"-"`
}

// TestCapacityBindingState is the lightweight durable projection used by HA
// list readers to reconcile reciprocal timeslot fields without hydrating full
// test rows, histories, or archives.
type TestCapacityBindingState struct {
	ID                    string
	ProjectID             string
	StartTime             time.Time
	TimeslotID            *string
	CapacityWindowStartAt *time.Time
	CapacityWindowEndAt   *time.Time
}

// TestVUserScaleUpdate is the narrow durable projection a VUser scale
// reservation owns: the group workload snapshot and the run's total VUsers.
// Nothing else a scale step mutates is persisted, so the write does not need
// the full-row upsert's placement re-validation or its unrelated JSON columns.
type TestVUserScaleUpdate struct {
	ID          string
	TotalVUsers int
	Groups      any // JSON blob, marshalled by the store while the caller still holds its lock
}

// TestVUserScaleWriter is an optional narrow-write capability. It is kept off
// the Store interface so compatibility persistence implementations (and test
// doubles) keep working via the full-row SaveTest path; callers type-assert for
// it and fall back when it is absent.
type TestVUserScaleWriter interface {
	UpdateTestVUserScale(update TestVUserScaleUpdate) (bool, error)
}

// LeaseFencedTestVUserScaleWriter is the execution-lease fenced form of
// TestVUserScaleWriter, used when the controller runs with durable execution
// fencing enabled.
type LeaseFencedTestVUserScaleWriter interface {
	UpdateTestVUserScaleIfLeaseHeld(update TestVUserScaleUpdate, leaseName, leaseOwnerID string) (bool, error)
}

// TestBaselineState is the durable baseline projection returned after an
// atomic independent baseline pin/unpin operation.
type TestBaselineState struct {
	ID       string
	Pinned   bool
	PinnedAt *time.Time
}

type TestStatusTransitionResult string

const (
	TestStatusTransitionUpdated   TestStatusTransitionResult = "updated"
	TestStatusTransitionUnchanged TestStatusTransitionResult = "unchanged"
	TestStatusTransitionFenced    TestStatusTransitionResult = "fenced"
	TestStatusTransitionMissing   TestStatusTransitionResult = "missing"
)

// TestPendingTransition is the minimal durable projection needed to queue a
// startable test. It deliberately excludes groups, reservation bindings, and
// other mutable control-plane fields so a stale admission callback cannot
// overwrite a concurrent edit. ExpectedStartAdmissionRevision fences the
// evidence used to choose PENDING; the optional lease term fences HA writers.
type TestPendingTransition struct {
	ID                             string
	RefKey                         string
	ProjectID                      string
	StartTime                      time.Time
	ExpectedStatus                 string
	PendingSince                   time.Time
	StartAuthorization             any
	StartedBySubject               string
	StartedByDisplayName           string
	ExpectedStartAdmissionRevision int64
	ExecutionLeaseName             string
	ExecutionLeaseOwnerID          string
	ExecutionLeaseGeneration       uint64
	SetIntendedSlot                *int
}

// TestShakeoutTransition is the narrow durable compare-and-swap used to
// publish a completed one-shot script shakeout. It deliberately updates only
// lifecycle evidence owned by the shakeout operation; a concurrent Abort or
// replacement incarnation therefore cannot be overwritten by a stale full-row
// snapshot.
type TestShakeoutTransition struct {
	ID                       string
	RefKey                   string
	ProjectID                string
	StartTime                time.Time
	Status                   string
	PendingSince             *time.Time
	Error                    string
	StartAuthorization       any
	ExecutionLeaseName       string
	ExecutionLeaseOwnerID    string
	ExecutionLeaseGeneration uint64
	// ReleaseSlotPlacement clears worker slot affinity back to unbound slot 0
	// when reverting from SHAKEOUT before any generator execution began.
	ReleaseSlotPlacement bool
}
