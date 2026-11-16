package storage

import (
	"encoding/json"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// ExecutionPlanApproval gates an execution-plan run that governance flagged
// (e.g. its aggregate peak VUsers would exceed the project quota). A pending
// approval blocks the run until a project admin approves; an approved, unconsumed
// approval (RunID empty) authorizes the next run, which then stamps its RunID.
type ExecutionPlanApproval struct {
	ID              string     `json:"id"`
	PlanID          string     `json:"plan_id"`
	ProjectID       string     `json:"project_id,omitempty"`
	Policy          string     `json:"policy"`
	Status          string     `json:"status"` // pending | approved | rejected
	RequestedBy     string     `json:"requested_by,omitempty"`
	RequestedAt     time.Time  `json:"requested_at"`
	ResolvedBy      string     `json:"resolved_by,omitempty"`
	ResolvedAt      *time.Time `json:"resolved_at,omitempty"`
	DecisionReason  string     `json:"decision_reason,omitempty"`
	RequiredRole    string     `json:"required_role,omitempty"`
	PlanContentHash string     `json:"plan_content_hash,omitempty"`
	RunID           string     `json:"run_id,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ExecutionPlanSchedule is a recurring trigger for an execution plan — the
// plan-level analog of ScenarioSchedule. It reuses the same cron grammar,
// timezone evaluation, missed-run policy, and date-range pause; materialization
// starts an ExecutionPlanRun (recorded as LastRunRunID) rather than a single test.
type ExecutionPlanSchedule struct {
	ID                 string     `json:"id"`
	PlanID             string     `json:"plan_id"`
	ProjectID          string     `json:"project_id,omitempty"`
	Revision           int        `json:"revision,omitempty"`
	Name               string     `json:"name"`
	CronExpr           string     `json:"cron_expr"`
	Timezone           string     `json:"timezone,omitempty"`
	ReleaseID          string     `json:"release_id,omitempty"` // empty = the plan's release
	RunNameTemplate    string     `json:"run_name_template,omitempty"`
	Enabled            bool       `json:"enabled"`
	MissedRunPolicy    string     `json:"missed_run_policy,omitempty"`
	ConflictSummary    string     `json:"conflict_summary,omitempty"`
	NextRequiredAction string     `json:"next_required_action,omitempty"`
	LastRunRunID       string     `json:"last_run_run_id,omitempty"`
	LastRunAt          *time.Time `json:"last_run_at,omitempty"`
	NextRunAt          *time.Time `json:"next_run_at,omitempty"`
	// DisabledFrom/DisabledUntil pause the schedule over an absolute date range
	// without disabling it; either bound may be nil for an open-ended pause.
	DisabledFrom  *time.Time `json:"disabled_from,omitempty"`
	DisabledUntil *time.Time `json:"disabled_until,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	// Actor* is the durable principal whose authority is used when a future
	// occurrence materializes tests. Values are stamped server-side; keeping the
	// principal on the schedule prevents a scheduler/recovery process from
	// silently acquiring system-level secret-write authority.
	ActorType        string    `json:"actor_type,omitempty"`
	ActorSubject     string    `json:"actor_subject,omitempty"`
	ActorDisplayName string    `json:"actor_display_name,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// ExecutionPlanScheduleOccurrence records one materialization (or skip/block) of
// an execution-plan schedule. UNIQUE(schedule_id, planned_at) makes the sweep
// idempotent. RunID points at the ExecutionPlanRun that was started.
type ExecutionPlanScheduleOccurrence struct {
	ID               string `json:"id"`
	ScheduleID       string `json:"schedule_id"`
	PlanID           string `json:"plan_id"`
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
	RunID           string     `json:"run_id,omitempty"`
	ApprovalID      string     `json:"approval_id,omitempty"`
	ConflictSummary string     `json:"conflict_summary,omitempty"`
	// Actor* is the immutable authority snapshot captured when this occurrence
	// was claimed. It deliberately lives on the occurrence as well as the parent
	// schedule so a concurrent schedule update cannot change recovery authority.
	ActorType        string    `json:"actor_type,omitempty"`
	ActorSubject     string    `json:"actor_subject,omitempty"`
	ActorDisplayName string    `json:"actor_display_name,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// ExecutionPlan is an ordered collection of scenario runs — the LoadRunner
// Enterprise "test set / test instance" analog. Unlike a scenario (whose groups
// run within a single test), an execution plan orchestrates multiple test runs,
// in parallel or in sequence. Entries are stored inline as JSON.
type ExecutionPlan struct {
	ID          string               `json:"id"`
	ProjectID   string               `json:"project_id,omitempty"`
	Revision    int64                `json:"revision"`
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Entries     []ExecutionPlanEntry `json:"entries"`
	RunMode     string               `json:"run_mode"` // parallel | sequential
	TimeslotID  *string              `json:"timeslot_id,omitempty"`
	// ApplicationID and ReleaseID file every run the plan starts under that
	// release, as New run does. Empty files them under the project's legacy
	// release, as before plans carried one.
	ApplicationID string `json:"application_id,omitempty"`
	ReleaseID     string `json:"release_id,omitempty"`
	// OverlapPolicy decides what happens when the plan is started while an
	// earlier run of it is still running: skip, queue or allow. Empty is
	// allow, the behaviour of plans saved before the policy existed.
	OverlapPolicy string    `json:"overlap_policy,omitempty"`
	Status        string    `json:"status,omitempty"` // draft | ...
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Execution-plan overlap policies.
const (
	ExecutionPlanOverlapSkip  = "skip"
	ExecutionPlanOverlapQueue = "queue"
	ExecutionPlanOverlapAllow = "allow"
)

type ExecutionPlanDeleteResult string

const (
	ExecutionPlanDeleteDeleted                          ExecutionPlanDeleteResult = "deleted"
	ExecutionPlanDeleteMissing                          ExecutionPlanDeleteResult = "missing"
	ExecutionPlanDeleteBlockedByActiveRun               ExecutionPlanDeleteResult = "blocked_active_run"
	ExecutionPlanDeleteBlockedByMaterializingOccurrence ExecutionPlanDeleteResult = "blocked_materializing_occurrence"
)

// ExecutionPlanEntry references a scenario to run, with optional runtime
// overrides. RuntimeOverrides is opaque JSON so the storage layer stays
// decoupled from the api package's RuntimeSettingsOverride type.
type ExecutionPlanEntry struct {
	Order            int             `json:"order"`
	ScenarioID       string          `json:"scenario_id"`
	ScenarioName     string          `json:"scenario_name,omitempty"`
	Enabled          *bool           `json:"enabled,omitempty"` // nil = enabled (default)
	RuntimeOverrides json.RawMessage `json:"runtime_overrides,omitempty"`
	// RuntimeOverridesSchema is the runtime-overrides schema the row was
	// validated under, recorded by the controller on every plan write (0 for
	// rows written before it existed). A row keeps the semantics of the schema
	// it was written under: keys a later schema recognizes stay ignored.
	// Server-set: a write stamps the current schema over the client's value.
	RuntimeOverridesSchema int    `json:"runtime_overrides_schema,omitempty" openapi:"readonly"`
	FailurePolicy          string `json:"failure_policy,omitempty"` // halt | skip
	// DataPools, when non-empty, overrides the scenario's shared data-pool
	// bindings for this entry's run (the materialize step passes them through,
	// and an explicit override wins over the scenario defaults).
	DataPools []ScenarioDataPoolBinding `json:"data_pools,omitempty"`
	// ParameterOverrides holds sparse parameter overrides for this entry's run,
	// keyed by effective group name, then parameter name.
	ParameterOverrides map[string]map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
	// TimeslotID, when set, binds this entry's run to an approved capacity
	// timeslot at create (strict); falls back to the plan-level TimeslotID.
	TimeslotID *string `json:"timeslot_id,omitempty"`
}

// IsEnabled reports whether the entry participates in a run. Entries are enabled
// by default; only an explicit "enabled": false disables one.
func (e ExecutionPlanEntry) IsEnabled() bool {
	return e.Enabled == nil || *e.Enabled
}

// ExecutionPlanRun is a single materialization of an execution plan. Sequential
// runs advance entry-by-entry, gated on each run reaching a terminal state; the
// row is persisted at every transition so progress survives both dashboard
// reloads and controller/leadership failover.
type ExecutionPlanRun struct {
	ID        string                  `json:"id"`
	PlanID    string                  `json:"plan_id"`
	ProjectID string                  `json:"project_id,omitempty"`
	RunMode   string                  `json:"run_mode"` // parallel | sequential
	Status    string                  `json:"status"`   // running | completed | halted | failed
	Entries   []ExecutionPlanRunEntry `json:"entries"`
	Revision  int64                   `json:"revision,omitempty"`
	// TransitionToken is an internal compare-and-swap fence. It must never be
	// exposed through the REST representations that marshal this storage type.
	TransitionToken string     `json:"-"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
}

// ExecutionPlanRunEntry is the per-entry status within a plan run.
type ExecutionPlanRunEntry struct {
	Order        int    `json:"order"`
	ScenarioID   string `json:"scenario_id"`
	ScenarioName string `json:"scenario_name,omitempty"`
	TestID       string `json:"test_id,omitempty"`
	Status       string `json:"status"` // pending | running | complete | failed | skipped
	Detail       string `json:"detail,omitempty"`

	// The remaining fields are the immutable materialization snapshot needed to
	// resume a sequential run after a controller restart. They live inside the
	// existing entries_json column, so adding them requires no SQL migration and
	// old rows remain readable (their zero values use the safe halt policy).
	FailurePolicy    string          `json:"failure_policy,omitempty"`
	RuntimeOverrides json.RawMessage `json:"runtime_overrides,omitempty"`
	// RuntimeOverridesSchema is copied from the plan entry (see
	// ExecutionPlanEntry.RuntimeOverridesSchema).
	RuntimeOverridesSchema int                       `json:"runtime_overrides_schema,omitempty" openapi:"readonly"`
	DataPools              []ScenarioDataPoolBinding `json:"data_pools,omitempty"`
	// ParameterOverrides holds sparse parameter overrides for this entry's run,
	// keyed by effective group name, then parameter name.
	ParameterOverrides  map[string]map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
	TimeslotID          *string                                  `json:"timeslot_id,omitempty"`
	RunName             string                                   `json:"run_name,omitempty"`
	AttribSubject       string                                   `json:"attrib_subject,omitempty"`
	AttribName          string                                   `json:"attrib_name,omitempty"`
	ActorType           string                                   `json:"actor_type,omitempty"`
	ActorSubject        string                                   `json:"actor_subject,omitempty"`
	ActorDisplayName    string                                   `json:"actor_display_name,omitempty"`
	ActivityInitiatedBy string                                   `json:"activity_initiated_by,omitempty"`
	ApprovalID          string                                   `json:"approval_id,omitempty"`
	MaterializationKey  string                                   `json:"materialization_key,omitempty"`
	// PlanName, ApplicationID and ReleaseID snapshot the plan's name and where
	// the entry's run is filed, so a resumed sequence files and names later
	// entries as the run began.
	PlanName      string `json:"plan_name,omitempty"`
	ApplicationID string `json:"application_id,omitempty"`
	ReleaseID     string `json:"release_id,omitempty"`
	// Stopped marks the entries Stop plan ended or skipped; Detail says who
	// stopped the plan.
	Stopped bool `json:"stopped,omitempty"`
}
