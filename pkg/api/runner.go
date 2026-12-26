package api

import "github.com/jasonczech/apexload/pkg/internal/importreview"

import (
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/contentmutation"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
	"golang.org/x/sync/singleflight"
)

type scriptPersistence interface {
	SaveScript(script *dsl.Script) error
	DeleteScript(id string) error
	ListScripts(projectID string, folderID *string) ([]*dsl.Script, error)
	MoveScript(id string, folderID *string) error
}

type testPersistence interface {
	SaveTest(test *storage.TestRecord) error
	GetTest(id string) (*storage.TestRecord, error)
	ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error)
	ListTestsByContext(applicationID string, releaseID string, scenarioID string) ([]*storage.TestRecord, error)
	UpdateTestStatus(id string, status string, endTime *time.Time, errStr string) error
	DeleteTest(id string) error
	MoveTest(id string, folderID *string) error
}

type createOnlyTestPersistence interface {
	CreateTestIfAbsent(test *storage.TestRecord) (bool, error)
	CreateTestIfAbsentIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error)
}

type leaseTermCreateOnlyTestPersistence interface {
	CreateTestIfAbsentIfLeaseTermHeld(test *storage.TestRecord, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

type leaseFencedTestDeletePersistence interface {
	DeleteTestIfLeaseHeld(id, leaseName, leaseOwnerID string) (storage.LeaseFencedDeleteResult, error)
}

type leaseFencedTestSavePersistence interface {
	SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error)
}

type atomicRunMonitorTestPersistence interface {
	SaveTestWithRunMonitors(test *storage.TestRecord, leaseName, leaseOwnerID string, terminal bool) (bool, error)
}

type shakeoutTransitionTestPersistence interface {
	TransitionTestFromShakeout(transition storage.TestShakeoutTransition) (storage.TestStatusTransitionResult, error)
}

type activeTestStatusPersistence interface {
	UpdateTestStatusIfActive(id string, status string, endTime *time.Time, errStr string) (storage.TestStatusTransitionResult, error)
}

type leaseFencedActiveTestStatusPersistence interface {
	UpdateTestStatusIfActiveAndLeaseHeld(id string, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error)
}

type leaseFencedProjectDeletePersistence interface {
	DeleteProjectIfLeaseHeld(id, leaseName, leaseOwnerID string) (storage.LeaseFencedDeleteResult, error)
}

type auditPersistence interface {
	ListAuditEvents(filter storage.AuditEventFilter) ([]*storage.AuditEvent, error)
}

type scenarioPersistence interface {
	SaveScenario(scenario *storage.Scenario, scripts []storage.ScenarioScript) error
	GetScenario(id string) (*storage.Scenario, []storage.ScenarioScript, error)
	ListScenarios() ([]*storage.Scenario, error)
	DeleteScenario(id string) error
	SaveScenarioSchedule(schedule *storage.ScenarioSchedule) error
	GetScenarioSchedule(id string) (*storage.ScenarioSchedule, error)
	ListScenarioSchedules(scenarioID string) ([]*storage.ScenarioSchedule, error)
	ListAllScenarioSchedules() ([]*storage.ScenarioSchedule, error)
	DeleteScenarioSchedule(id string) error
	SaveScenarioScheduleOccurrence(occurrence *storage.ScenarioScheduleOccurrence) error
	GetScenarioScheduleOccurrence(id string) (*storage.ScenarioScheduleOccurrence, error)
	GetScenarioScheduleOccurrenceByScheduleAndPlannedAt(scheduleID string, plannedAt time.Time) (*storage.ScenarioScheduleOccurrence, error)
	ListScenarioScheduleOccurrences(scheduleID string) ([]*storage.ScenarioScheduleOccurrence, error)
	ListAllScenarioScheduleOccurrences() ([]*storage.ScenarioScheduleOccurrence, error)
	DeleteScenarioScheduleOccurrence(id string) error
	SaveScenarioScheduleApproval(approval *storage.ScenarioScheduleApproval) error
	GetScenarioScheduleApproval(id string) (*storage.ScenarioScheduleApproval, error)
	ListScenarioScheduleApprovals(scheduleID string) ([]*storage.ScenarioScheduleApproval, error)
	TryAcquireSchedulerLease(name string, ownerID string, now time.Time, ttl time.Duration) (bool, error)
	GetSchedulerLease(name string) (*storage.SchedulerLease, error)
	SaveScenarioDataPoolBindings(scenarioID string, bindings []storage.ScenarioDataPoolBinding) error
	ListScenarioDataPoolBindings(scenarioID string) ([]storage.ScenarioDataPoolBinding, error)
	SaveAuditEvent(event *storage.AuditEvent) error
}

type atomicScenarioPersistence interface {
	SaveScenarioWithDataPoolBindings(scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) error
}

type dataPoolPersistence interface {
	GetDataPool(id string) (*storage.SharedDataPool, error)
	ListDataPoolRows(poolID string) ([]*storage.SharedDataPoolRow, error)
}

type projectPersistence interface {
	GetProject(id string) (*storage.Project, error)
}

type releasePersistence interface {
	GetRelease(id string) (*storage.Release, error)
}

type historyPersistence interface {
	SaveHistory(testID string, timestamp time.Time, metrics any) error
	GetHistory(testID string) ([]any, error)
}

type limitedHistoryPersistence interface {
	GetHistoryLimit(testID string, limit int) ([]any, error)
}

type archivePersistence interface {
	SaveRunArchive(record *storage.RunArchiveRecord) error
	GetRunArchive(testID string) (*storage.RunArchiveRecord, error)
}

type archiveTrendPointPersistence interface {
	UpdateRunArchiveTrendPointIfUnchanged(expected *storage.RunArchiveRecord, trendPointJSON string) (bool, error)
}

type testNotesPersistence interface {
	ListTestNotes(testID string) ([]*storage.TestNote, error)
}

type settingsPersistence interface {
	SaveSetting(key string, value string) error
	GetSetting(key string) (string, error)
}

type settingsCompareAndSwapper interface {
	CompareAndSwapSetting(key, expected, value string) (bool, error)
}

type capacityFencedSettingsCompareAndSwapper interface {
	CompareAndSwapSettingWithCapacityFence(
		key, expected, value string,
		updatedAt time.Time,
		validate func(current string, approved []*storage.CapacityReservation) error,
	) (bool, error)
}

type usageSnapshotPersistence interface {
	SaveUsageAccountingSnapshot(snapshot *storage.UsageAccountingSnapshot) error
	ListUsageAccountingSnapshots(projectID string, limit int, offset int) ([]*storage.UsageAccountingSnapshot, error)
}

// reservationPersistence is the slice of storage.Store used to bind a capacity
// timeslot to a test at creation and to make admission control reservation-aware.
type reservationPersistence interface {
	GetCapacityReservation(id string) (*storage.CapacityReservation, error)
	UpdateCapacityReservationBinding(id string, testID *string, testStatus *string, updatedAt time.Time) (bool, error)
	ClearCapacityReservationBinding(id string, testID string, updatedAt time.Time) (bool, error)
	ListCapacityReservationsByTimeRange(projectID string, startAt, endAt time.Time) ([]*storage.CapacityReservation, error)
}

type atomicCapacityBindingPersistence interface {
	CreateTestAndBindCapacityReservation(*storage.TestRecord, string, time.Time) (storage.CapacityBindingResult, error)
	CreateTestAndBindCapacityReservationIfLeaseHeld(*storage.TestRecord, string, time.Time, string, string) (storage.CapacityBindingResult, error)
	BindCapacityReservationToTest(string, string, time.Time) (storage.CapacityBindingResult, error)
	BindCapacityReservationToTestIfLeaseHeld(string, string, time.Time, string, string) (storage.CapacityBindingResult, error)
	ClearCapacityReservationBindingAndTestIfLeaseHeld(string, string, time.Time, string, string) (storage.CapacityBindingReleaseResult, error)
	RepairCapacityReservationBindings() (int64, error)
	RepairCapacityReservationBindingsIfLeaseHeld(string, string) (bool, int64, error)
}

type leaseTermAtomicCapacityBindingPersistence interface {
	CreateTestAndBindCapacityReservationIfLeaseTermHeld(*storage.TestRecord, string, time.Time, string, string, uint64) (storage.CapacityBindingResult, error)
}

type fullWindowAtomicCapacityBindingPersistence interface {
	BindCapacityReservationToTestWithWindow(string, string, time.Time, time.Time, time.Time) (storage.CapacityBindingResult, error)
	BindCapacityReservationToTestWithWindowIfLeaseHeld(string, string, time.Time, time.Time, time.Time, string, string) (storage.CapacityBindingResult, error)
}

type runtimeSecretRecoveryState struct {
	mu         sync.Mutex
	timer      *time.Timer
	at         time.Time
	generation uint64
	stopped    bool
	active     map[string]struct{}
	// running/drained account for admitted recovery scans and timer callbacks.
	// Admission and shutdown share mu; a stopped timer alone cannot join work.
	running int
	drained chan struct{}
}

type TestRunner struct {
	// metricSLALiveCache holds provisional metric SLA evaluations of active
	// runs (display only; see metric_sla_live.go).
	metricSLALiveOnce  sync.Once
	metricSLALiveCache *metricSLALiveCache
	// telemetrySegmentMu serializes telemetry policy changes (TEL-B).
	telemetrySegmentMu sync.Mutex
	grantStateSeq      atomic.Uint64
	// deviceDeletionWaits holds back the deletion of expired device files
	// until the first sweep (deviceEvidenceSweeper).
	deviceDeletionWaits atomic.Bool
	// Run drivers register under mu before dispatch and stay owned through terminal finalization.
	executionWorkerMu      sync.Mutex
	executionWorkers       int
	executionWorkerChanged chan struct{}

	archiveCacheOwner archiveCacheOwner
	// collectionCacheVerdicts remembers the collection-cache publications
	// that leave nothing retirable on this controller's root
	// (keptCollectionCacheVerdict), so cleanup does not re-read them.
	collectionCacheVerdicts sync.Map
	// evidenceAcknowledgements tracks background acknowledgements of
	// published run evidence to generators.
	evidenceAcknowledgements sync.WaitGroup
	// retiredShardAccountingWG tracks in-flight post-retirement VUser ramp and
	// durable quota reconciliation goroutines so shutdown waits cleanly.
	retiredShardAccountingWG sync.WaitGroup
	// acknowledgedEvidence remembers which published evidence generators
	// confirmed, so later commits of a run do not acknowledge it again.
	acknowledgedEvidence acknowledgedEvidenceSet
	// storedRuntimeIssueLog logs each unusable stored scenario runtime row
	// once per change of that row, not on every library reload.
	storedRuntimeIssueLog storedRuntimeIssueLog
	elasticPrepare        func(context.Context, storage.MonitorSource, *storage.ExpandedElasticConnectionSnapshot) error
	prometheusPrepare     func(context.Context, storage.MonitorSource, *storage.PrometheusConnectionSnapshot, []analysis.MonitorRule) error
	dynatracePrepare      func(context.Context, storage.MonitorSource, *storage.DynatraceConnectionSnapshot) error
	thresholdJournal      *thresholdJournalWriter
	tests                 map[string]*ManagedTest
	scripts               map[string]*StoredScript
	privateCISnapshots    map[string]int
	scenarios             map[string]*StoredScenario
	archives              map[string]*storage.RunArchiveRecord
	deletingProjects      map[string]struct{}
	projectDeletionGates  projectMutationCoordinator
	projectDeletionUnlock map[string]func()
	// retiredRuntimeSecrets remembers the governed runtime credentials this
	// controller retired recently, so a run compiled from a cached scenario
	// version that still references one is refused instead of stored.
	retiredRuntimeSecrets retiredRuntimeSecretLog
	// secretReferenceMutations is shared with Server so every durable script
	// mutation path fences the usage snapshots used by secret create/rotation.
	secretReferenceMutations         *projectMutationCoordinator
	shuttingDown                     bool
	shutdownOnce                     sync.Once
	shutdownCh                       chan struct{}
	mu                               sync.RWMutex
	scriptMutationMu                 contentmutation.Coordinator
	scenarioMutationMu               contentmutation.Coordinator
	compatCreateMu                   sync.Mutex
	reservedLaunchCreateMu           sync.Mutex
	podCapacityMutationMu            sync.Mutex
	archiveSourceIntentMu            sync.Mutex // serializes a run's archive source read-modify-writes; see extendRunArchiveSources
	contentRevision                  uint64
	contentReloadMu                  sync.Mutex
	scriptReloadInstalls             uint64 // full script snapshot installs, guarded by mu; see reloadStoredScriptsApplied
	scenarioReloadInstalls           uint64 // full scenario snapshot installs, guarded by mu
	haScriptRefresh                  haRefreshCoalescer
	haScriptContent                  haContentToken
	testReloadMu                     sync.Mutex
	runChangeSync                    runChangeCursor // follower's run change log position; guarded by testReloadMu
	haTestRefresh                    haRefreshCoalescer
	capacityBindingRefresh           haRefreshCoalescer
	haScenarioRefreshMu              sync.Mutex
	haScenarioRefreshAt              time.Time
	haScenarioContent                haContentToken
	schedulerContentMu               sync.Mutex
	schedulerContentToken            string
	schedulerContentKnown            bool
	schedulerContentStale            atomic.Bool // set under mu when the cache diverged from the sweep's token; see invalidateScenarioContentTokensLocked
	activeStopMu                     sync.Mutex
	runtimeAdjustmentGatesMu         sync.Mutex
	runtimeAdjustmentGates           map[string]*runtimeAdjustmentGate
	scaleQuotaLocksMu                sync.Mutex
	scaleQuotaLocks                  map[string]*scaleQuotaLockGate
	remoteControlMu                  sync.Mutex
	remoteControlGates               map[string]*distributedControlGate
	hub                              *Hub
	maxTests                         int
	defaultMaxTests                  int
	settings                         SystemSettings
	settingsRefreshMu                sync.Mutex
	settingsWriteMu                  sync.Mutex
	settingsAuthRefreshAt            time.Time
	settingsRefreshInFlight          chan struct{}
	systemSettingsRaw                string
	settingsRevision                 uint64
	scaleOutEnabled                  bool
	scaleOutMaxSlots                 int
	slotPlacementMu                  sync.Mutex
	generatorWaitBackoffUntil        map[int]time.Time
	generatorWaitBackoffCapacityOnly map[int]bool
	grantFirstSeenAt                 map[string]time.Time
	wokenGrantIDs                    map[string]struct{}
	refusedWorkerGrants              map[string]cachedWorkerGrantOutcome
	refusedWorkerGrantOrder          []string
	completedWorkerGrants            map[string]cachedWorkerGrantOutcome
	completedWorkerGrantOrder        []string
	inFlightGrants                   map[string]int
	slotCandidateProvider            func(ctx context.Context) ([]slotPlacementCandidate, int, error)
	boundSlotCandidateProvider       func(ctx context.Context, boundSlot int) ([]slotPlacementCandidate, int, error)
	scaleOutDemandHook               func(reason string)
	rawGeneratorTargetsFn            func() []string
	// refreshGeneratorInventoryFn runs one bounded inventory probe that
	// refreshes the cached generator inventory, pod placement included.
	refreshGeneratorInventoryFn func(context.Context)
	// nodeZoneFn returns a node's zone, "" when unknown (see generatorNodeZone).
	nodeZoneFn func(context.Context, string) string
	// scaleLimitReadErrFn reports a failed autoscaler read still cached.
	scaleLimitReadErrFn func() error
	peerCommandCaller   func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error)
	// allowRetainedCredentialTransportEdits mirrors
	// settings.ScriptImports.AllowRetainedCredentialTransportEdits for writers
	// that already hold mu, where reading the settings snapshot would deadlock.
	allowRetainedCredentialTransportEdits atomic.Bool
	// readinessRuntime is a fixed-size immutable projection published only
	// while mu is held. readinessScheduler is the mutable counter source for
	// that combined projection and is likewise guarded by mu.
	readinessRuntime             atomic.Pointer[runnerReadinessSnapshot]
	readinessScheduler           schedulerReadinessProjection
	scriptStore                  scriptPersistence
	testStore                    testPersistence
	startAdmissionRevisionStore  startAdmissionRevisionPersistence
	scenarioStore                scenarioPersistence
	dataPoolStore                dataPoolPersistence
	rendezvousMu                 sync.Mutex
	rendezvousGroups             map[string]*runGroupRendezvous
	liveTablesMu                 sync.Mutex
	liveTablesRecoveryReserved   int64
	liveTablesRecoveryByProject  map[string]int64
	liveTablesInspectMu          sync.Mutex
	liveTablesResponseMu         sync.Mutex
	liveTables                   map[string]*runLiveTables
	projectLiveTables            map[string]*projectLiveTableRuntime
	projectLiveMaintenanceMu     sync.Mutex
	projectLiveMaintenanceCursor string
	projectLiveLeaseMu           sync.Mutex
	projectLiveLeadership        *executionLeadership
	projectLiveLeaseCancel       context.CancelFunc
	projectLiveLeaseDone         chan struct{}

	projectStore projectPersistence
	releaseStore releasePersistence
	historyStore historyPersistence
	// prunedHistory caches the archive-derived history windows of runs whose
	// interval rows retention removed (WP5.7).
	prunedHistory          *prunedHistoryCache
	storedHistoryCache     *storedTestHistoryCache
	archiveStore           archivePersistence
	githubCheckStore       storage.GitHubEnterpriseStore
	testNotesStore         testNotesPersistence
	auditStore             auditPersistence
	settingsStore          settingsPersistence
	usageStore             usageSnapshotPersistence
	projectSecretStore     secretstore.Store
	applicationSecretStore secretstore.Store
	applicationStore       applicationPersistence
	libraryAssignmentStore storage.LibraryAssignmentStore
	// continuityKeyWrapper seals the run-supervision token into HA run-continuity
	// checkpoints (run_continuity.go). Nil disables arming.
	continuityKeyWrapper  keywrap.KeyWrapper
	elkStore              storage.ELKConnectionStore
	dynatraceStore        storage.DynatraceConnectionStore
	dynatraceOAuthMu      sync.Mutex
	dynatraceOAuthTokens  map[string]dynatraceOAuthToken
	dynatraceOAuthRefresh singleflight.Group
	secretAttemptStore    storage.RuntimeSecretProvisioningAttemptStore
	secretRecovery        runtimeSecretRecoveryState
	// objectRepoStore resolves object_ref bindings into concrete selectors when a
	// load run is compiled (generators have no store, so binding must resolve here).
	objectRepoStore objectRepositoryReader
	// reservationStore binds capacity timeslots at test create and feeds
	// reservation-aware admission control.
	reservationStore reservationPersistence
	// execPlanRunStore persists sequential execution-plan run progress; seqMu
	// guards the in-memory orchestration state (kept off tr.mu since advancing
	// a plan calls CreateTest/StartTest, which take tr.mu).
	execPlanRunStore executionPlanRunPersistence
	seqMu            sync.Mutex
	seqPlanRuns      map[string]*seqPlanRunState
	seqPlanByTest    map[string]string
	seqPlanRetrying  map[string]struct{}
	// seqPlanRecoveryRerun holds the recovery retry workers (by retry key) that
	// were asked for another pass while already running; such a worker runs
	// it before it exits (guarded by seqMu).
	seqPlanRecoveryRerun map[string]struct{}
	// planMaterializing counts, per execution-plan run ID and lease term, the
	// starts and materializations of that run this process has in flight
	// (holdExecutionPlanRunMaterialization). Plan recovery leaves a run held
	// under its own term alone: its running row is a live materialization, not
	// an interrupted one. Guarded by planMaterializeMu, which is never held
	// while another lock is taken.
	planMaterializeMu sync.Mutex
	planMaterializing map[string]map[executionLeaseTerm]int
	// planAbandoned holds the parallel execution-plan runs whose
	// materialization this process gave up on and reported as failed to its
	// caller while their anchor may still be running
	// (markParallelMaterializationAbandoned). Recovery closes such a run as
	// rolled back instead of completing it. Guarded by planMaterializeMu.
	planAbandoned map[string]struct{}
	// parallelPlanBeforeFinalTransitionHook, when set by a test, runs after a
	// parallel materialization has created its tests and before it persists
	// the run's final transition.
	parallelPlanBeforeFinalTransitionHook func(runID string)
	// sequentialPlanBeforeRegisterHook, when set by a test, runs after a
	// sequential start has written its running anchor and before it registers
	// the run's in-memory state.
	sequentialPlanBeforeRegisterHook func(runID string)
	// executionPlanStarts serializes starting runs of one plan, so the overlap
	// policy's check and the new run's anchor cannot interleave with another
	// start of the same plan.
	executionPlanStarts sync.Map // plan ID -> *sync.Mutex
	// pendingPlanStops bridges durable Stop requests to recovery snapshots read
	// before the stop was persisted and not yet installed (guarded by seqMu).
	pendingPlanStops map[string]string
	// Accepted CI retries share one term-bound coordinator. Per-row goroutines
	// would create an unbounded timer/provider herd during a shared outage.
	ciRecoveryRetrying        map[string]queuedCIRecoveryRetryState
	ciRecoveryRetryWorkerTerm executionLeaseTerm
	ciRecoveryRetryWorkerUp   bool
	ciRecoveryRetryWake       chan struct{}
	// pendingPromotionRetryActive/Term guard one bounded-backoff queue sweep per
	// execution term. Promotion scans the whole queue, so per-test workers would
	// add contention without improving liveness.
	pendingPromotionRetryActive bool
	pendingPromotionRetryTerm   executionLeaseTerm
	// pendingPromotionRetryAgain: another pass asked for a retry since the
	// active one last looked at the queue.
	pendingPromotionRetryAgain bool
	reconcilePendingMu         sync.Mutex
	reconcilePendingActive     bool
	reconcilePendingDirty      bool
	// promotePendingMu guards the scale-out single-flight state of
	// promotePendingTests: one pass runs at a time and a call that arrives
	// during it asks for one more pass.
	promotePendingMu     sync.Mutex
	promotePendingActive bool
	promotePendingDirty  bool
	// deviceAppUploads holds the PENDING runs whose app files are being
	// uploaded, by test id; guarded by mu (device_app_run_upload.go).
	deviceAppUploads map[string]*deviceAppRunUpload
	// promotePendingReruns counts the goroutines that run coalesced
	// promotion passes (launchPromotePendingReruns); server shutdown waits
	// for them (waitPromotePendingReruns) before the store closes.
	promotePendingReruns sync.WaitGroup
	// reconcilePendingPassHook and promotePendingPassHook, when set (tests
	// only, through setReconcilePendingPassHook and
	// setPromotePendingPassHook), run at the start of every reconcile and
	// promotion pass. They are atomic because passes run on background
	// goroutines while a test installs or clears them.
	reconcilePendingPassHook atomic.Pointer[func(pass int)]
	promotePendingPassHook   atomic.Pointer[func()]
	acquireRecoveryStepHook  func(step string) // test hook: slot-0 acquisition recovery steps, in order
	// scriptShakeoutFingerprintKey authenticates exact executable inputs only
	// inside this controller process. Durable evidence receives a separately
	// disclosure-safe digest so low-entropy credentials never become a public
	// offline guessing oracle.
	scriptShakeoutFingerprintKey [32]byte
	terminalRetryMu              sync.Mutex
	terminalRetrying             map[string]struct{}
	pendingQuotaReleases         map[string]pendingQuotaReleaseRetry
	quotaRaiseSeq                map[string]uint64
	quotaKnownUpdatedAtUnixNano  map[string]int64
	primaryQuotaRaiseSeq         map[string]uint64
	fanoutStateChanged           func()
	// stopTeardownRetries records the strongest pending teardown intent per
	// test. Versioning lets the deduplicated worker detect a force-abort upgrade
	// that arrives while a graceful attempt is in flight before it retires.
	stopTeardownRetries map[string]stopTeardownRetryIntent
	terminalObserverMu  sync.RWMutex
	terminalObserver    func(string)
	// archiveCommitGates serialize archive publication with deletion per test.
	// Entries are reference-counted and removed after their last waiter exits.
	archiveCommitMu    sync.Mutex
	archiveCommitGates map[string]*archiveCommitGate
	// Archive orphan recovery retains a directory stream across bounded sweeps.
	// A new leader starts at the beginning, and a completed pass starts again
	// so archives created during an earlier pass are still found.
	orphanArchiveScanMu sync.Mutex
	orphanArchiveScan   *orphanArchiveScanner
	// Serialize sweeps while allowing leadership loss and shutdown to close
	// the directory stream without waiting for archive/DB processing.
	orphanRecoveryMu sync.Mutex
	// execPlanScheduleStore persists recurring execution-plan schedules and their
	// occurrences; the leader-gated sweep materializes due plan schedules.
	execPlanScheduleStore executionPlanSchedulePersistence
	// fleetStore resolves fleet-pool membership for pool-aware generator assignment.
	fleetStore fleetMembershipReader
	// leadership gates live test-execution mutations to a single replica when
	// HA leader election is enabled. nil means "always leader" (single-node /
	// test default), so behavior is unchanged unless election is wired in.
	leadership            *executionLeadership
	durableExecutionFence bool
	// evacuationRollbackRecovery writes version 4 evacuation journals and lets
	// a successor roll a prepared or staged evacuation back to its prior
	// topology. Off until that recovery is qualified for a deployment.
	evacuationRollbackRecovery bool
	// evacuationRollForwardRecovery, with evacuationRollbackRecovery, writes
	// version 5 evacuation journals and lets a successor roll an evacuation
	// forward once its replacement may have received CommitWork. Off until
	// that recovery is qualified for a deployment.
	evacuationRollForwardRecovery bool
	// evacuationReplacementRestart, with both settings above, writes version 6
	// journals and lets a successor restart the moved share of an evacuation
	// whose replacement provably never committed or stopped, for the eligible
	// stateless-HTTP workload. Off until that recovery is qualified.
	evacuationReplacementRestart bool
	// evacuationHolds is each run's latest interrupted-evacuation hold; the
	// run's single background hold retry (evacuationHoldRetrying) writes it.
	evacuationHoldsMu      sync.Mutex
	evacuationHolds        map[string]*interruptedRunEvacuationHold
	evacuationHoldRetrying map[string]struct{}
	// evacuationHoldWrites is each run's hold write lock, shared by every
	// hold object of the run.
	evacuationHoldWrites map[string]*sync.Mutex
	// afterLiveTableFinalizeCheck is a deterministic test barrier between a
	// live-table finalization's ownership check and the finalization itself.
	// Production leaves it nil.
	afterLiveTableFinalizeCheck func()
	// beforeLiveTableRestoreRegistration is a deterministic test barrier
	// between a restore's reads and its registration of the tables.
	// Production leaves it nil.
	beforeLiveTableRestoreRegistration func()
	// runAdoptionDoneGeneration is the durable execution generation whose
	// acquire-time run adoption (Phase A) has finished for the active slot.
	// The generator epoch keeper waits for it instead of for the whole reconcile.
	runAdoptionDoneGeneration       atomic.Uint64
	runAdoptionDoneMu               sync.Mutex
	runAdoptionDoneBySlot           map[int]uint64
	runAdoptionKeeperWaitOverrideNs atomic.Int64
	// runAdoptionHolds are Phase A holds whose write failed and is retried
	// (run_adoption_hold_retry.go), one per run; runAdoptionHoldWG counts
	// their goroutines for shutdown, and runAdoptionHoldStop ends them.
	runAdoptionHoldMu      sync.Mutex
	runAdoptionHolds       map[string]*runAdoptionHoldRetry
	runAdoptionHoldWG      sync.WaitGroup
	runAdoptionHoldStop    chan struct{}
	runAdoptionHoldStopped bool
	// interruptedRunHeldHook, when set, is called after a run is held as an
	// interrupted run, so the server's settle loop for this term sees it even
	// if it had already finished (holdInterruptedDistributedRun).
	interruptedRunHeldHook atomic.Pointer[func()]
	// testOnlyAllowUnfencedDeploymentLeaseStart is never enabled by production
	// construction. A test-only option defined in a _test.go file enables it for
	// narrow fault-injection stores that intentionally implement only SaveTest.
	testOnlyAllowUnfencedDeploymentLeaseStart bool
	// beforeExecutionPlanStartMutation is a deterministic test barrier between
	// an execution-plan caller's outer term check and the term-aware StartTest
	// mutation. Production leaves it nil.
	beforeExecutionPlanStartMutation func()
	// generatorAvailabilityOverride, when set (tests only), replaces the
	// start gate's judgment of the fleet (startGeneratorAvailabilityError).
	generatorAvailabilityOverride func() error
	// preparedReadyPollInterval, when positive (tests only), replaces the
	// 250 ms poll of a prepared run waiting for its consume.
	preparedReadyPollInterval time.Duration
	// afterExecutionPlanEntryClaim is a test barrier between a sequential
	// entry's durable claim and the creation of its run.
	afterExecutionPlanEntryClaim func()
	// beforeLocalBuildFailureFinalize is a deterministic test barrier between a
	// local engine build failure and the lifecycle-fenced terminal transition.
	// Production leaves it nil.
	beforeLocalBuildFailureFinalize func()
	// beforeQueuedCIRecoveryEmptyRelease is a deterministic test barrier inside
	// the coordinator's atomic empty-queue/worker-ownership handoff. Production
	// leaves it nil.
	beforeQueuedCIRecoveryEmptyRelease func()
	// beforePassiveTransitionRescan is a deterministic test barrier before a
	// successor reloads one old-term passive transition. Production leaves it nil.
	beforePassiveTransitionRescan func(string)
	// beforeScenarioScheduleStartLifecycleRelease is a deterministic test
	// barrier after the scheduler has reacquired mu and committed occurrence /
	// parent correlation, but before it releases the per-test lifecycle gate.
	// Production leaves it nil.
	beforeScenarioScheduleStartLifecycleRelease func()
	liveState                                   LiveStateStore
	snapshotWriteMu                             sync.Mutex
	snapshotWrites                              map[string]*runSnapshotWriteState
	historyBatchMu                              sync.Mutex
	historyBatchScheduled                       bool
	historyBatchQueue                           []historyBatchRequest
	execution                                   testExecutionBackend
	notifier                                    *notificationDispatcher
	notifications                               atomic.Value
	// archiveAttachedHook, installed by Server, runs (in its own goroutine)
	// after a finalized archive is attached to its run.
	archiveAttachedHook              func(testID string)
	telemetryNotificationPublication func(context.Context, string, *RunArchiveManifest) (storage.TelemetryNotificationPublication, error)
	routeCache                       map[string]latencyRouteCacheEntry
	latencyRouteProbeSlotsOnce       sync.Once
	latencyRouteProbeSlots           chan struct{}
	// importPublicationSnapshot is installed by Server after construction. It
	// reads the durable direct-import journal and returns assets that have been
	// created but whose containing batch has not committed. Keeping the callback
	// off the storage interfaces lets create-only persistence continue to use raw
	// rows for recovery while every user-visible runner read fails closed.
	importPublicationMu       sync.RWMutex
	importPublicationSnapshot func() (map[string]struct{}, error)
	importPublicationStore    storage.Store
	// afterImportPublicationSnapshot is a deterministic test barrier used to
	// prove that rollback between the claim read and asset revalidation cannot
	// publish a stale pre-rollback snapshot.
	afterImportPublicationSnapshot func()

	// Reference-key state. envCode, script/scenario counters, and the index are
	// guarded by mu. Run sequences use a shared dedicated allocator so request
	// snapshots can reserve unique keys without holding mu across settings I/O.
	// envCode is the short,
	// environment-aware prefix resolved once at startup; the seq counters are
	// monotonic per (env, artifact type) and backed by persisted settings so
	// they survive restarts. refKeyIndex maps a reference key to its UUID.
	envCode                 string
	refScriptSeq            int
	refScenarioSeq          int
	scriptRefSeqAllocator   *artifactReferenceSequenceAllocator
	scenarioRefSeqAllocator *artifactReferenceSequenceAllocator
	runRefSeqAllocator      *runReferenceSequenceAllocator
	refKeyIndex             map[string]string

	// capacityAdvisoryCache memoizes estimateCapacityAdvisoryForAssignment. Its
	// inputs are settings (generation-invalidated) and reservation-window time
	// (bounded by a short TTL); live-inventory availability bypasses the cache,
	// see capacity_advisory_cache.go. The generation is guarded by tr.mu (same
	// contract as tr.settings); the cache map has its own mutex because it is
	// written even when callers hold only tr.mu.RLock (estimate/preflight); the
	// hit/miss counters are atomic.
	capacityAdvisoryCache   map[string]cachedCapacityAdvisory
	capacityAdvisoryCacheMu sync.Mutex
	capacityAdvisoryGen     uint64
	capacityAdvisoryHits    uint64
	capacityAdvisoryMisses  uint64

	// durableWritesInFlight counts the runner's durable writes that are currently
	// inside the storage driver. The run-driver panic backstop reads it to tell a
	// transition blocked on slow durable I/O (which waiting does recover from)
	// from one blocked on an orphaned lock (which it never does); the liveness
	// probe reads it to tell a runner read that would block behind such a write
	// from one that would not.
	//
	// Every durable test-store write the runner issues while holding tr.mu is
	// counted, not only the status write: stopTest, failClosedUncertainVUserScale
	// and every VUser-scale reservation hold tr.mu across a store call, and so do
	// the operator-triggered paths (comparison-baseline pin/unpin, folder move,
	// delete). A gauge blind to any of those classifies a healthy-but-stalled
	// mutex as orphaned and re-panics the controller into exactly the crash-loop
	// the backstop's extension exists to prevent. The enumeration is enforced by
	// TestEveryTestStoreWriteIsCountedOrDocumented rather than by this comment:
	// every tr.testStore write call site must go through trackDurableWrite or be
	// listed there with the reason it runs off-lock.
	//
	// The gauge is deliberately NOT scoped to the test store, because neither
	// reader is asking about a table - both are asking whether the goroutine
	// holding tr.mu is inside the storage driver. Ordinary script/scenario saves
	// and their reference allocation now run outside this mutex, but several
	// compatibility and lifecycle paths still issue lock-held writes: deletes,
	// folder moves, GitHub import, runtime-profile application, and some archive
	// transitions. Those sections are bracketed by beginLockHeldDurableWrite rather
	// than wrapped call by call, because they reach storage through shared helpers
	// that a per-call wrapper would silently miss;
	// TestEveryLockHeldDurableWriteIsCounted enforces that no lock-held write to
	// any store escapes the gauge.
	//
	// It is a process-wide gauge, not a per-run one, so it can only delay the
	// backstop's re-panic, never suppress it: under a healthy store a write
	// clears in milliseconds, and the extension count is capped regardless.
	durableWritesInFlight atomic.Int64

	liveInventoryMu sync.RWMutex
	liveInventory   []GeneratorInventoryEntry
	liveInventoryAt time.Time
	// The pod list contains StatefulSet ordinals absent from headless DNS while
	// Pending, NotReady, or terminating. It is published with liveInventory.
	livePodSnapshot recoveryPodSnapshot

	// clockObservationSpacing keeps at most one clock observation per source
	// in each window; zero means a minute. Tests shorten it before a run.
	clockObservationSpacing time.Duration
	// phaseLogs holds each run's *phaseEventLog by test ID. It is a sync.Map,
	// not a ManagedTest field, because lifecycle broadcasts record phases and
	// some run while holding mu.
	phaseLogs sync.Map
	// businessKeys caches each project's business-key digester.
	businessKeys sync.Map
	// continuityCASMu and continuityCASGates serialize per-run off-lock continuity
	// checkpoint CAS + in-memory application outside tr.mu.
	continuityCASMu    sync.Mutex
	continuityCASGates map[string]*archiveCommitGate
}

type archiveCommitGate struct {
	mu   sync.Mutex
	refs int
}

func lockRefCountedGate(mu *sync.Mutex, gates *map[string]*archiveCommitGate, key string) func() {
	mu.Lock()
	if *gates == nil {
		*gates = make(map[string]*archiveCommitGate)
	}
	gate := (*gates)[key]
	if gate == nil {
		gate = &archiveCommitGate{}
		(*gates)[key] = gate
	}
	gate.refs++
	mu.Unlock()

	gate.mu.Lock()
	return func() {
		gate.mu.Unlock()
		mu.Lock()
		gate.refs--
		if gate.refs == 0 && (*gates)[key] == gate {
			delete(*gates, key)
		}
		mu.Unlock()
	}
}

func (tr *TestRunner) lockArchiveCommitFence(testID string) func() {
	return lockRefCountedGate(&tr.archiveCommitMu, &tr.archiveCommitGates, testID)
}

func (tr *TestRunner) lockContinuityCAS(testID string) func() {
	if tr == nil {
		return func() {}
	}
	return lockRefCountedGate(&tr.continuityCASMu, &tr.continuityCASGates, testID)
}

func (tr *TestRunner) bumpContinuityStateSeqLocked(test *ManagedTest) {
	if tr == nil || test == nil {
		return
	}
	test.continuityStateSeq = tr.grantStateSeq.Add(1)
}

func (tr *TestRunner) setStopAtTriggeredLocked(test *ManagedTest, triggered bool) {
	if test == nil || test.stopAtTriggered == triggered {
		return
	}
	test.stopAtTriggered = triggered
	if tr != nil {
		tr.bumpContinuityStateSeqLocked(test)
		if tr.durableExecutionFence && tr.leadership != nil && strings.TrimSpace(test.continuityCheckpoint) != "" {
			test.stopAtContinuityDirty = true
		}
	}
}

func (tr *TestRunner) markStopAtDurationAdjustFallbackLocked(test *ManagedTest) {
	if test == nil || test.stopAtDurationAdjustFallback {
		return
	}
	test.stopAtDurationAdjustFallback = true
	if tr != nil {
		tr.bumpContinuityStateSeqLocked(test)
		if tr.durableExecutionFence && tr.leadership != nil && strings.TrimSpace(test.continuityCheckpoint) != "" {
			test.stopAtContinuityDirty = true
		}
	}
}

type ManagedTest struct {
	AnalysisPolicySelections    *RunAnalysisPolicySelections `json:"analysis_policy_selections,omitempty"`
	telemetryCheckpointRevision int64
	telemetryCheckpointRestored bool
	telemetryCheckpointReadOnly bool
	lastTelemetryCheckpointAt   time.Time
	telemetryCheckpointTimer    *time.Timer
	goalUpdateSeq               uint64

	MonitorBindings *storage.MonitorBindings `json:"monitor_bindings,omitempty"`
	TraceContext    *RunTraceContextSettings `json:"trace_context,omitempty"`
	MonitorWarnings []string                 `json:"monitor_warnings,omitempty"`
	// IgnoredRuntimeFields is set only on a create response: the paths of
	// values the request's partial runtime rows held that their
	// override_fields do not list, and of author-only values a row sets or
	// names (appium.evidence.keep_pixels_after_sensitive_input). Those
	// values do not apply to the run.
	IgnoredRuntimeFields []string `json:"ignored_runtime_fields,omitempty" openapi:"readonly"`
	// ScriptSourcedRedactionDroppedGroups names the groups whose
	// config.log.redact_run_evidence is on but whose script credential values
	// exceed the redaction matcher limit, so they are not redacted from this
	// run's evidence. Secret-store values stay redacted regardless.
	ScriptSourcedRedactionDroppedGroups []string               `json:"script_sourced_redaction_dropped_groups,omitempty"`
	Activity                            *ObjectActivitySummary `json:"activity,omitempty"`
	// GoalAttainment is a finished goal run's attainment for the results
	// list, set when its archive is finalized and read back from the
	// archive's trend point for a run loaded from storage.
	GoalAttainment *TestGoalAttainmentSummary `json:"goal_attainment,omitempty" openapi:"readonly"`
	// GoalCalibrationProgress is how pre-run goal calibration is going while
	// the run is INITIALIZING; live state only, never stored.
	GoalCalibrationProgress *GoalCalibrationProgressSnapshot `json:"goal_calibration_progress,omitempty" openapi:"readonly"`
	preparationID           string
	// preparedWaiting is set while the prepared run waits in the ready loop
	// for its consume; preparedWaitAbort, when set, makes that loop fail the
	// run and its preparation with this reason (an HA-20 rotation that must
	// not wait for it). Both protected by tr.mu.
	preparedWaiting   bool
	preparedWaitAbort string
	// preCalibration is the run's inputs as they stood before its pre-run
	// calibration changed any (starting VUsers, paced scripts, receipts), so a
	// revision of what the author set is still taken on them.
	preCalibration *goalPreCalibrationInputs
	// Immutable controller-resolved placement, protected by tr.mu. Preparations
	// retain the authored assignment in their revision while provisioned targets
	// are used for execution.
	preparationCapacityAssignment *preparationCapacityAssignment
	// Protected by tr.mu; checks only generator control-plane reservations.
	preparationPeerCheck func(context.Context) error
	// preparationDeviceHubCheck is preparationPeerCheck that also has the
	// generators ask the Appium servers of the run's device groups. It is nil
	// without such a group and runs once, when the prepared run starts.
	preparationDeviceHubCheck func(context.Context) error
	// Protected by tr.mu; retained through terminal persistence retries.
	localArchiveFinalizationFailed bool
	// http3Preflight is the scenario HTTP/3 preflight, set once before the
	// run starts and replaced, never mutated (protected by tr.mu).
	http3Preflight *RunArchiveHTTP3Preflight

	TerminationMode    string `json:"termination_mode,omitempty"`
	podCapacityEnabled bool
	ID                 string `json:"id"`
	RefKey             string `json:"ref_key,omitempty"`
	MaterializationKey string `json:"-"`
	Name               string `json:"name"`
	Status             string `json:"status"`
	ApplicationID      string `json:"application_id,omitempty"`
	ReleaseID          string `json:"release_id,omitempty"`
	ScenarioID         string `json:"scenario_id,omitempty"`
	// ScenarioAutoAssigned: storage gave this scripts-only run its project's
	// scenario; the run did not choose it (storage.ScenarioChosenByRun).
	ScenarioAutoAssigned  bool                              `json:"scenario_auto_assigned,omitempty"`
	ProjectID             string                            `json:"project_id,omitempty"`
	FolderID              *string                           `json:"folder_id,omitempty"`
	DataPools             []storage.ScenarioDataPoolBinding `json:"data_pools,omitempty"`
	Groups                []TestGroup                       `json:"groups"`
	CapacityAdvisory      *CapacityAdvisory                 `json:"capacity_advisory,omitempty"`
	RuntimeSettingsReview *RuntimeSettingsReview            `json:"runtime_settings_review,omitempty"`
	Assignment            *GeneratorAssignmentSettings      `json:"assignment,omitempty"`
	ScenarioMode          string                            `json:"scenario_mode,omitempty"`
	ScriptShakeout        bool                              `json:"script_shakeout,omitempty"`
	ResourceBaseline      bool                              `json:"resource_baseline,omitempty"`
	StartDelay            string                            `json:"start_delay,omitempty"`
	GoalConfig            *GoalConfig                       `json:"goal_config,omitempty"`
	GoalTargets           map[string]GoalTargetStatus       `json:"goal_targets,omitempty"`
	// Continuity is the HA run-continuity state (docs/HA_RUN_CONTINUITY_PLAN.md);
	// derived on read, never persisted from this field.
	Continuity           *RunContinuityStatus     `json:"continuity,omitempty"`
	EvacuationQuarantine *RunEvacuationQuarantine `json:"evacuation_quarantine,omitempty"`
	TrafficProfile       *TrafficProfile          `json:"traffic_profile,omitempty"`
	// JointEvidence is the run's joint evidence v4 projection (B5), frozen
	// into provenance at Start.
	JointEvidence                     *engine.JointProjection  `json:"joint_evidence,omitempty"`
	RuntimeSettings                   *RuntimeSettingsOverride `json:"runtime_settings,omitempty"`
	ELKCapture                        *ELKCaptureConfig        `json:"elk_capture,omitempty"`
	elkArtifacts                      *runArtifacts
	DynatraceCapture                  *DynatraceCaptureConfig `json:"dynatrace_capture,omitempty"`
	dynatraceArtifacts                *runArtifacts
	clockObservations                 *clockObservationLog                    // measured source clocks; created on first observation
	telemetrySources                  *telemetrySourceLedger                  // source-epoch publication coverage; created on first publication
	telemetryStages                   *telemetryStageRecorder                 // per-stage latency distributions; created on first sample
	telemetryResourceSamples          []TelemetryResourceSample               // bounded controller/generator resource samples (TEL-B1)
	telemetryResourceSamplesTruncated bool                                    // true when older telemetry resource samples were evicted
	historyTrimmed                    int64                                   // history points dropped by the in-memory bounds
	clockCalibrations                 *clockCalibrations                      // current generator clock offsets; created on first probe
	browserClockTracker               *browserClockTracker                    // controller-bracketed generator monotonic readings for distributed browser proof
	liveBrowserIntelligence           *liveBrowserIntelligenceState           // non-verdict live browser intelligence state while active/finalizing
	provisionalBrowserIntelligence    *ProvisionalBrowserIntelligenceSnapshot // latest provisional browser intelligence snapshot
	TotalVUsers                       int                                     `json:"total_vusers"`
	GeneratorShards                   []GeneratorShardSummary                 `json:"generator_shards,omitempty"`
	Duration                          time.Duration                           `json:"duration_ns"`
	DurationStr                       string                                  `json:"duration"`
	CreatedAt                         time.Time                               `json:"created_at"`
	ScheduledStartAt                  *time.Time                              `json:"scheduled_start_at,omitempty"`
	StopAt                            *time.Time                              `json:"stop_at,omitempty"`
	stopAtMinAnchorAt                 time.Time
	stopAtDurationAdjustFallback      bool
	stopAtTriggered                   bool
	stopAtContinuityDirty             bool
	continuityStateSeq                uint64
	evacuationActive                  int
	TimeslotID                        *string                                  `json:"timeslot_id,omitempty"`
	PendingSince                      *time.Time                               `json:"pending_since,omitempty"`
	priorPendingSince                 *time.Time                               `json:"-"`
	PendingReason                     string                                   `json:"pending_reason,omitempty"`
	QueuePosition                     int                                      `json:"queue_position,omitempty"`
	ExecutionSlot                     *int                                     `json:"execution_slot,omitempty"`
	OwnerControllerID                 string                                   `json:"owner_controller_id,omitempty"`
	BaselinePinned                    bool                                     `json:"baseline_pinned,omitempty"`
	BaselinePinnedAt                  *time.Time                               `json:"baseline_pinned_at,omitempty"`
	StartedAt                         *time.Time                               `json:"started_at,omitempty"`
	PausedAt                          *time.Time                               `json:"paused_at,omitempty"`
	CumulativePause                   time.Duration                            `json:"cumulative_pause_ns,omitempty"`
	CapacityWindowStartAt             *time.Time                               `json:"capacity_window_start_at,omitempty"`
	CapacityWindowEndAt               *time.Time                               `json:"capacity_window_end_at,omitempty"`
	EndedAt                           *time.Time                               `json:"ended_at,omitempty"`
	CreatedBySubject                  string                                   `json:"created_by_subject,omitempty"`
	CreatedByDisplayName              string                                   `json:"created_by_display_name,omitempty"`
	StartedBySubject                  string                                   `json:"started_by_subject,omitempty"`
	StartedByDisplayName              string                                   `json:"started_by_display_name,omitempty"`
	StoppedBySubject                  string                                   `json:"stopped_by_subject,omitempty"`
	StoppedByDisplayName              string                                   `json:"stopped_by_display_name,omitempty"`
	StartAuthorization                *QueuedStartAuthorization                `json:"start_authorization,omitempty"`
	ExecutionPlanApproval             *RunArchiveExecutionPlanApprovalSnapshot `json:"execution_plan_approval,omitempty"`
	ExecutionPlan                     *TestExecutionPlanLink                   `json:"execution_plan,omitempty"`
	VUserRamps                        map[string]VUserRampStatus               `json:"vuser_ramps,omitempty"`
	LiveMetrics                       *LiveMetrics                             `json:"live_metrics,omitempty"`
	History                           []*LiveMetrics                           `json:"history,omitempty"`
	Sparkline                         []TestSparklinePoint                     `json:"sparkline,omitempty"`
	ComparisonBaseline                *RunComparisonBaseline                   `json:"comparison_baseline,omitempty"`
	ArchiveFailure                    *storage.RunArchiveFailure               `json:"archive_failure,omitempty"`
	ArchiveRecovery                   *RunArchiveRecovery                      `json:"archive_recovery,omitempty"`
	Archive                           *storage.RunArchiveRecord                `json:"archive,omitempty"`
	TelemetryHealth                   *TelemetryRunHealth                      `json:"telemetry_health,omitempty"`
	Error                             string                                   `json:"error,omitempty"`
	// TelemetryPolicySegments lists the run's telemetry policy segments, the
	// admission receipt first, once its policy changed while it ran (TEL-B).
	// It is computed on read from telemetryPolicySegments.
	TelemetryPolicySegments []TelemetryPolicySegmentReceipt `json:"telemetry_policy_segments,omitempty"`

	// TelemetryAcceptancePolicyID names the project telemetry acceptance
	// policy the run asked for instead of the project's default (TEL-B); its
	// revision is pinned at Start.
	TelemetryAcceptancePolicyID string `json:"telemetry_acceptance_policy_id,omitempty"`
	// TelemetryBudgetPolicyID names the project telemetry budget policy
	// (telemetry_policy) the run asked for instead of the system threshold
	// settings (TEL-B); its revision is pinned at Start and sets the run's
	// budget receipt.
	TelemetryBudgetPolicyID string `json:"telemetry_budget_policy_id,omitempty"`

	// ImportedFrom records cross-domain / cross-instance origin metadata when
	// the test was created by importing a portable results dataset or archive.
	ImportedFrom *RunArchiveImportProvenance `json:"imported_from,omitempty"`

	// deprecated single-script fields kept for backwards compat in JSON
	ScriptID   string `json:"script_id,omitempty"`
	ScriptName string `json:"script_name,omitempty"`

	multiEngine                    *engine.MultiGroupEngine
	executionCtx                   context.Context
	executionGeneration            uint64
	executionSlot                  int
	placementState                 string
	intendedSlot                   int
	grantSlot                      int
	grantOwnerID                   string
	grantGeneration                uint64
	grantID                        string
	lastGrantID                    string
	grantHistory                   []string
	uncommittedGrantIDs            []string
	grantStateSeq                  uint64
	reservedVUsers                 int
	reservedWindowEndAt            *time.Time
	inFlightGrantToken             string
	inFlightGrantReservationVUsers int
	pendingGrantAcceptance         *storage.TestStartGrantAcceptance
	pendingInlineShakeoutLaunch    *storage.TestStartInlineShakeoutLaunch
	pendingRemoteGrant             *executeStartGrantRequest
	// durableExecutionGeneration identifies archived/read evidence, including on
	// passive replicas. It never grants process-local execution ownership.
	durableExecutionGeneration uint64
	// continuityCheckpoint is the stored HA adoption checkpoint (opaque JSON,
	// never serialized); continuityArmedGeneration is its decoded term (0 when
	// absent). Set both through setContinuityCheckpointLocked. adoptedResume is
	// set between a successful adoption claim and the runtime rebuild that
	// follows admission (run_adoption.go).
	continuityCheckpoint      string
	continuityArmedGeneration uint64
	// interruptedProofGate serializes concurrent automatic interrupted-run proof attempts
	// (settle loop vs terminal retry) without blocking operator attestation.
	interruptedProofGate chan struct{}
	// rolledBackArchiveSources are evacuation replacement candidates whose
	// staging this process saw positively rolled back before any CommitWork,
	// still waiting to leave the run's archive collection intent because the
	// write failed (retractRolledBackArchiveSources). Each maps to the run's
	// continuity record when the rollback ran (its evacuation journal): no
	// CommitWork was sent under that journal, so its next topology does not
	// make the candidate a participant while the record is unchanged. Guarded
	// by the runner's mutex; never persisted.
	rolledBackArchiveSources map[string]string
	// keptEvacuationJournal is a prepared or staged evacuation journal this
	// process rolled back cleanly but kept in the continuity column because a
	// rolled-back candidate's retraction did not commit: a successor that
	// finds it rolls the evacuation back again and retracts the candidate
	// with it. The next evacuation or continuity re-arm of the run restores
	// it away once the retraction commits (restoreKeptEvacuationJournal).
	// Guarded by the runner's mutex.
	keptEvacuationJournal string
	// abortOrigin is who first stopped the run in this process, for its
	// test_aborted notification (testAbortOrigin*, HA-18). It is not
	// persisted: a stop by a user is also recorded durably as stopped_by.
	abortOrigin string
	// abortNotified records that a path which sends test_aborted for this
	// run (StopTest's pre-start abort, completeTestRun, a staged plan abort)
	// has ended it here. A staged abort whose committed write raced such a
	// path sends nothing more; a cached run that is merely terminal (a reload
	// copied the stored status, or a repeated abort refreshed the cache) does
	// not suppress it. Not persisted, and not copied from stored records.
	abortNotified                   bool
	evacuationQuarantineRetries     int
	evacuationQuarantineNextRetryAt *time.Time
	adoptedResume                   *adoptedRunResume
	// runAdoptionPass marks a run the Phase A pass in flight has taken as a
	// candidate (adoptOrphanedRuns sets and clears it under tr.mu). Until the
	// pass ends, no reload or durable read replaces or refreshes the object:
	// the pass writes the run's new execution term and intent to the store
	// before it records them here, so a row read meanwhile looks like another
	// identity, and a replacement would leave the pass binding an object no
	// longer in tr.tests while its generators run the adopted load.
	runAdoptionPass *runAdoptionPassMark
	// stageScheduleResume makes stage schedules started after adoption
	// fast-forward to the run clock instead of replaying from stage 0.
	stageScheduleResume bool
	// continuityHandoff marks a run a successor will adopt when this replica
	// steps down voluntarily (graceful shutdown or failed recovery): shutdown
	// does not stop it and leadership-loss teardown detaches it without a
	// generator Stop. Set only by markContinuityHandoff.
	continuityHandoff bool
	// continuityFailovers is the run's failover history: loaded from the
	// checkpoint, appended on adoption, written into every re-arm. It is the
	// single source for RunContinuityStatus, so a failed re-arm cannot hide a
	// failover the run survived.
	continuityFailovers          []RunFailover
	pendingScriptShakeoutOutcome *pendingScriptShakeoutOutcome
	validatedScriptShakeoutPass  string
	validatedScriptShakeoutTerm  executionLeaseTerm
	// shakeoutAdmissionReservation belongs to one active start operation. Its
	// context retires the private handoff reservation on leadership loss.
	shakeoutAdmissionReservation *shakeoutAdmissionReservation
	durationAdjustmentPrevious   time.Duration
	scaleAdjustmentPrevious      map[string]int
	cancel                       context.CancelFunc
	groupSpecs                   []engine.GroupConfig
	// goalCalibrationSpent is set once the run's pre-run calibration has
	// finished: its time is then no longer ahead of the run
	// (goalCalibrationWindow).
	goalCalibrationSpent bool
	// trafficProfileRises are the rises a TPS profile has pre-warmed groups
	// for and not yet stepped to, by group: until then the group's VUsers
	// beyond its current target are not spare (yieldHeldTrafficProfileVUsers).
	// Guarded by the runner's mu.
	trafficProfileRises map[string]trafficProfileRise
	// trafficProfileSizedFor is the target each TPS-profile group's VUsers
	// were last sized for: raised when a step lands, lowered when a release
	// trims the group. Guarded by tr.mu.
	trafficProfileSizedFor map[string]float64
	pinnedSecrets          *runPinnedSecretState
	runtimeHydrationError  string
	// storedRuntimeSettingsError and unreadableRuntimeSettings record a root
	// runtime settings row that could not be decoded on load: the run cannot
	// be restored for execution, and a rewrite keeps the row as stored.
	storedRuntimeSettingsError    string
	unreadableRuntimeSettings     json.RawMessage
	runtimeSnapshotRepairRequired bool
	creationAdopted               bool
	// Expected parent revisions are create-boundary CAS evidence. Storage locks
	// and verifies these rows in the same transaction that inserts the test, so
	// off-lock project/release/application reads cannot become stale authority.
	expectedProjectUpdatedAt       time.Time
	expectedApplicationUpdatedAt   time.Time
	expectedReleaseUpdatedAt       time.Time
	expectedStartAdmissionRevision int64
	historyBytes                   int64
	historyWeights                 []int64
	// archiveTargetLog holds the targets of every row History has held, for
	// the distributed archive (remoteArchiveTargetLog).
	archiveTargetLog *remoteArchiveTargetLog
	// storedTerminalSummary is the row's undecoded terminal summary
	// (tests.terminal_summary_json, WP5.3), carried from managedTestFromRecord
	// to the hydration that applies it (loadStoredTerminalTestSummary), so a
	// reload that reuses its replica never decodes it.
	storedTerminalSummary string
	// terminalGroupRuntimeTrimmed records that terminal compaction discarded
	// process-private group material needed to reconstruct groups_json. Legacy
	// compatibility stores that still require a full-row SaveTest use it to
	// preserve the immutable durable group snapshot instead of writing the
	// compacted in-memory projection back over it.
	terminalGroupRuntimeTrimmed bool
	// comparisonBreakdown retains the transaction and dependency-health
	// breakdown of the run's last metric point across terminal compaction, which
	// releases those cardinality-unbounded maps from the resident tail. The
	// run-comparison baseline is built exclusively from in-memory candidates
	// (buildRunComparisonBaselineLocked), so without this a run that terminalized
	// in this process would stop serving as a baseline the instant it finished.
	// It is bounded by maxComparisonBaselineBreakdownEntries per map, so it
	// cannot reintroduce the unbounded residency compaction exists to prevent.
	comparisonBreakdown   *runComparisonBreakdown
	goalControl           *goalControllerState
	resumePersistPending  bool
	executionBackend      testExecutionBackend
	lastNetworkLatency    *NetworkLatency
	latencyProbeInFlight  bool
	latencyEndpointsCache latencyEndpointCache
	latencyProbeSamples   map[string][]latencyProbeSample

	// Distributed remote execution runtime state (managed by distributedBackend
	// via prepareDistributedRuntimeState and its rollback helper).
	distributedTestRuntime
	// autoStopTrigger is the first automatic stop requested for the run
	// (guarded by tr.mu); the archive manifest keeps it as StopTrigger.
	autoStopTrigger *RunStopTrigger
	// pendingJointPublications hold the joint evidence of source batches
	// accepted since the last published point (B5); the next installed
	// publication carries them (pendingJointBytes estimates their size).
	// jointPublicationsDropped counts those dropped past the bound and those
	// released because no point or archive of this controller will carry
	// them (the run's archive was committed, none was collected here, or
	// leadership was lost).
	// jointHeldFromStart is set when this controller starts the distributed
	// run, so it has held every batch accepted since; a run it loaded after a
	// restart, or adopted, cannot know what another controller held.
	pendingJointPublications []*storage.NativePublicationEvidence
	pendingJointBytes        int64
	jointPublicationsDropped int64
	jointHeldFromStart       bool
	// executionFence is the scheduler-lease owner token captured by the epoch
	// that created/claimed this run. It is intentionally process-private and is
	// checked transactionally for every production full-row save.
	executionFence string
	// evacuationHoldOwner is the lease owner under which an interrupted
	// evacuation hold last wrote this run STOPPING. A reload keeps that newer
	// local hold over a row read before the write only within the same term.
	evacuationHoldOwner string
	// passiveOperationToken serializes process-local transitions that persist a
	// startable row after releasing tr.mu. The HA execution fence cannot provide
	// this protection when durable fencing is disabled, so every controller mode
	// claims this independent token before terminalizing or otherwise mutating a
	// passive row. It is never serialized.
	passiveOperationToken string
	telemetryDiagnostic   telemetryDiagnosticState
	// telemetryPolicySegments are the run's stored telemetry policy changes
	// (sequence 2 on); telemetrySegmentPendingAt is the boundary of a change
	// still being persisted; telemetryLastClassifiedAt is where the previous
	// live classification's interval ended. All guarded by tr.mu.
	telemetryPolicySegments   []TelemetryPolicySegmentReceipt
	telemetrySegmentPendingAt *time.Time
	telemetryLastClassifiedAt time.Time
	// telemetrySegmentsUnavailable: an adopted run's stored segments could
	// not be read, so no segment classifies its live intervals; the read is
	// retried from telemetrySegmentsRetryAt.
	telemetrySegmentsUnavailable bool
	telemetrySegmentsRetryAt     time.Time
	// telemetrySegmentsInvalid are the stored segments whose receipts do not
	// validate (listed without one): the run stays unavailable without
	// retries (a re-read cannot repair them) and its policy cannot change.
	telemetrySegmentsInvalid []TelemetryPolicySegmentReceipt
	// telemetrySegmentsMark counts the failures that marked the segments for
	// a re-read: a re-read clears the mark only if none came after it began.
	telemetrySegmentsMark uint64
	// Threshold-alert webhook dedupe (guarded by tr.mu): alerts rebuild every
	// metrics tick while breached, so webhook dispatch fires once per breach
	// episode. thresholdAlertActive marks episode keys (metric["|"transaction])
	// already notified for their ongoing episode (cleared on recovery, so it is
	// bounded by the ≤5 alerts a tick can produce); thresholdAlertNotifiedAt is
	// the re-notify cooldown keyed PER METRIC (bounded by the fixed metric set)
	// so rotating hottest-transaction keys cannot amplify webhook volume.
	// In-memory only — restart/failover may re-notify once.
	thresholdAlertActive     map[string]bool
	thresholdAlertNotifiedAt map[string]time.Time
	// p99BreachConsecutive counts consecutive metrics evaluations with P99
	// above thresholds.max_p99_latency_ms for the opt-in sustained auto-stop.
	p99BreachConsecutive int
	// phaseLatencyBreachConsecutive counts each stop-enabled phase latency
	// rule's consecutive breaching evaluations, keyed by its alert metric.
	phaseLatencyBreachConsecutive map[string]int
	earlyStopBreachStartedAt      *time.Time
	errorPatterns                 map[string]*LiveErrorPattern
	liveErrorEvidence             map[string][]LiveErrorEvidence
	vuserScaleRamps               map[string]*vuserScaleRamp
	openWorkloadSheddingWarned    bool
	// runTotals keeps the run-to-date counters (from published samples for a
	// local run, from accepted generator windows for a distributed one) so
	// dashboards can show a run's error rate instead of the last second's.
	runTotals      runTotalsAccumulator
	llmWindow      llmRollingWindow
	ciSLAEvaluated bool
	ciSLABreached  bool
	ciSLADetails   []string
	// initialArchiveProvenance is an immutable, masked start-of-run snapshot.
	// Persisting it keeps distributed finalization honest across restart/failover.
	initialArchiveProvenance *RunArchiveProvenance
	// promotionQuotaDeferralReason remembers, in memory only, the user-facing
	// reason a promotion attempt was last refused by the durable quota ledger.
	// The queue projection shows it while its own quota check finds no block,
	// so the run never reads "ready to start" while the ledger keeps refusing.
	// It is never persisted and is dropped once the run leaves PENDING.
	promotionQuotaDeferralReason string
	// recheckDeviceApps marks, in memory only, a queued run that comes from a
	// review: its provider account may have been changed there, so its
	// uploaded app is compared with it once more before a shakeout opens it.
	recheckDeviceApps bool
}

type distributedTestRuntime struct {
	remoteTarget              string
	remoteClient              generatorClient
	remoteMetricsStream       *generatorrpc.MetricsStream
	remoteGroupTargets        map[string]string
	remoteGroupShards         map[string][]GeneratorShardSummary
	remoteRetiredGroups       map[string]bool
	remoteRetiredGroupTargets map[string]bool
	remoteClientsByTarget     map[string]generatorClient
	// remoteDevicesOpened is the most device sessions each generator said a
	// device group opened on it, by "target\x00group"; a generator that has
	// not said so has no entry.
	remoteDevicesOpened map[string]int32
	// remoteDeviceErrors is, by group, why its first failed device session
	// did not open (noteRemoteDeviceSessionErrorsLocked).
	remoteDeviceErrors map[string]string
	// remoteThroughputCaps is each generator's last accepted throughput-cap
	// share by "target\x00group", so unchanged shares are not re-sent.
	remoteThroughputCaps        map[string]float64
	remoteGroupCapTargets       map[string]float64
	remoteShardDeliveryCapacity map[string]float64
	remoteCapSyncPending        bool
	remoteCapEpoch              uint64
	remoteScaleTopologyEpoch    uint64
	remoteGroupScaleEpochs      map[string]uint64
	// remoteArchiveRoot, set only on a collection retry's own snapshot of a
	// terminal run, is the archive root that retry collects in
	// (archiveCollectionRoot). Empty means this controller's slot root.
	remoteArchiveRoot string
	// remoteArchiveClientsByTarget retains positively stopped evacuation
	// sources for the final archive merge. They are deliberately excluded from
	// active topology and every mutable-control fan-out.
	remoteArchiveClientsByTarget     map[string]generatorClient
	remoteMetricsStreamsByTarget     map[string]*generatorrpc.MetricsStream
	remoteMetricsBatchesByTarget     map[string]generatorrpc.MetricsBatch
	remoteTransactionResponseTimeSLA map[string]*transactionResponseTimeSLAAccumulator
	// remoteDevicePendingByTarget holds each generator's device summaries
	// (window counts) accepted since the last installed publication, merged
	// in arrival order; the next installed point takes them once. Stored
	// batches never carry a device summary, so no window repeats in later
	// points or is lost when two arrive between publications.
	remoteDevicePendingByTarget map[string]*protocol.DeviceSummary
	// remoteTransactionResponseTimeSLALegacyByTarget retains cumulative
	// controller-side counters for generators that do not yet publish the
	// cumulative SLA contract. Keeping these counters per target lets a rolling
	// upgrade merge legacy transaction windows with upgraded generator counters
	// without either double-counting or discarding prior evidence.
	remoteTransactionResponseTimeSLALegacyByTarget map[string]map[string]*transactionResponseTimeSLAAccumulator
	remoteTargetStates                             map[string]string
	remoteFinalizing                               bool
	remoteWorkloadCompleted                        bool
	// remoteLoadEndedAt is when each target reported that its executions
	// had all ended (finalizing, or terminal); remoteLoadEndedBeforeStop is
	// set as a stop is taken when all had.
	remoteLoadEndedAt            map[string]time.Time
	remoteLoadEndedBeforeStop    bool
	remoteLifecycleCtx           context.Context
	remoteLifecycleCancel        context.CancelFunc
	remoteStopFinalizerRunning   bool
	remoteMetricsLastPublishedAt time.Time
	remoteMetricsFlushScheduled  bool
	// remoteMetricsStoredRevisionByTarget is the accepted revision of each
	// target's latest stored window, and remoteMetricsGateRevision the
	// accepted revision at the gate's last publication: a target has a new
	// window when its stored revision is the greater.
	remoteMetricsStoredRevisionByTarget map[string]uint64
	remoteMetricsGateRevision           uint64
	// Accepted/published revisions and the gate make distributed aggregate
	// publication monotonic when per-target consumers finish out of order.
	remoteMetricsAcceptedRevision   uint64
	remoteMetricsPublishedRevision  uint64
	remoteMetricsPublishGate        chan struct{}
	remoteGoalAcceptedErrorWindows  map[string]distributedGoalErrorAccumulator
	remoteGoalPublishedErrorWindows map[string]distributedGoalErrorAccumulator
	remoteGoalUpdateRunning         bool
	remoteGoalUpdateRevision        uint64
	// remoteSecretSnapshots are bounded, run-lifetime-only controller snapshots
	// shared by initial and evacuation assignments. They are never serialized.
	remoteSecretSnapshots map[string]distributedRunSecretSnapshot
	// remoteActivated is set only after every assigned generator acknowledges
	// CommitWork. The durable RUNNING transition intentionally precedes those
	// acknowledgements, so non-stop controls must remain closed while this is
	// false to avoid mutating a partially committed fleet.
	remoteActivated                      bool
	remoteActivationPending              bool
	remoteControlGeneration              uint64
	remotePauseOperationSequence         uint64
	remoteRunSupervisionToken            [generatorrpc.RunSupervisionTokenSize]byte
	remoteRunSupervisionCancel           context.CancelFunc
	remoteRunSupervisionDone             chan struct{}
	remoteRunSupervisionKeeperGeneration uint64
	remoteRunSupervisionFencedTargets    map[string]bool
}

type TestSparklinePoint struct {
	Timestamp time.Time `json:"timestamp"`
	TPS       float64   `json:"tps"`
}

type ScaleVUsersOptions struct {
	RampDuration      time.Duration
	inheritedQuota    *runtimeQuotaAdjustment
	deferQuotaRelease bool
	rampQuotaSink     *runtimeQuotaAdjustment
}

type GoalTargetUpdate struct {
	TestID           string                      `json:"test_id"`
	Group            string                      `json:"group"`
	TargetTPS        float64                     `json:"target_tps"`
	TargetAverageTPS float64                     `json:"target_average_tps"`
	GoalTargets      map[string]GoalTargetStatus `json:"goal_targets"`
	Status           string                      `json:"status"`
}

type vuserScaleRamp struct {
	cancel        context.CancelFunc
	status        VUserRampStatus
	done          chan error
	quotaAdj      runtimeQuotaAdjustment
	quotaReleased atomic.Bool
}

func (r *vuserScaleRamp) takeQuotaAdj() (runtimeQuotaAdjustment, bool) {
	if r == nil || !r.quotaAdj.applied || r.quotaReleased.Swap(true) {
		return runtimeQuotaAdjustment{}, false
	}
	return r.quotaAdj, true
}

type VUserRampStatus struct {
	Group               string    `json:"group"`
	StartVUsers         int       `json:"start_vusers"`
	TargetVUsers        int       `json:"target_vusers"`
	StartedAt           time.Time `json:"started_at"`
	RampDuration        string    `json:"ramp_duration"`
	RampDurationSeconds int64     `json:"ramp_duration_seconds"`
}

type TestGroup struct {
	// Original source proof is controller-owned, never decoded from a public group.
	browserAuthoredDefinition protocol.BrowserAuthoredDefinition
	// throughputCapInitialCost is goal calibration's measured transactions
	// per iteration, sent with a distributed group's throughput cap (0: none).
	throughputCapInitialCost float64
	Name                     string `json:"name"`
	ScriptID                 string `json:"script_id"`
	ScriptName               string `json:"script_name"`
	Protocol                 string `json:"protocol"`
	Role                     string `json:"role,omitempty"`
	VUsers                   int    `json:"vusers"`
	StartOffset              string `json:"start_offset,omitempty"`
	// TargetDuration is this group's operator-controlled active runtime. Empty
	// legacy snapshots inherit the enclosing test duration.
	TargetDuration string              `json:"target_duration,omitempty"`
	EffectiveEndAt *time.Time          `json:"effective_end_at,omitempty"`
	RuntimeState   string              `json:"runtime_state,omitempty"`
	EndedAt        *time.Time          `json:"ended_at,omitempty"`
	RampUp         string              `json:"ramp_up,omitempty"`
	RampDown       string              `json:"ramp_down,omitempty"`
	Stages         []storage.LoadStage `json:"stages,omitempty"`
	ActiveStage    *ActiveLoadLevel    `json:"active_stage,omitempty"`
	// Iterations is the effective root+group value retained for API compatibility.
	Iterations *int `json:"iterations,omitempty"`
	// IterationOverride records group-owned intent supplied through the compact
	// CreateGroupEntry.iterations field. Canonical group runtime settings retain
	// their own provenance in RuntimeSettings. A known nil means this compact
	// layer inherits root/group runtime settings; older snapshots omit the known
	// marker because they persisted only the effective Iterations value.
	IterationOverride      *int                         `json:"iteration_override,omitempty"`
	IterationOverrideKnown bool                         `json:"iteration_override_known,omitempty"`
	RuntimeSettings        *RuntimeSettingsOverride     `json:"runtime_settings,omitempty"`
	Assignment             *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	RunLogicGoals          *RunLogicGoalSnapshot        `json:"run_logic_goals,omitempty"`
	Initialization         string                       `json:"initialization,omitempty"`
	// TransactionResponseTimeSLAMs overrides the scenario default for every
	// named business transaction emitted by this group. Nil inherits the root.
	TransactionResponseTimeSLAMs *float64 `json:"transaction_response_time_sla_ms,omitempty"`
	// ResolvedTransactionSLA freezes the merged per-group SLA policy (default,
	// explicit transaction targets, opt-outs, and provenance sources) at run
	// compile time for verdicts, archives, and dashboards.
	ResolvedTransactionSLA *dsl.ResolvedTransactionSLAPolicy `json:"resolved_transaction_sla,omitempty"`
	// ParameterOverrides is the merged sparse override set applied to this
	// group's script when the run was created (scenario, then plan entry, then
	// request), kept internally for run persistence and ParameterOverrideSources
	// maintenance without exposing raw parameter values in TestGroup JSON.
	ParameterOverrides map[string]dsl.ParameterPatch `json:"-"`
	// ParameterOverrideSources records, per parameter and JSON field, the layer
	// that set the effective value: scenario | plan_entry | run.
	ParameterOverrideSources map[string]map[string]string `json:"parameter_override_sources,omitempty"`
	// ReplacedScriptSources lists the script data sources a binding alias replaced.
	ReplacedScriptSources []string `json:"replaced_script_sources,omitempty"`
	// ReplacedScriptSourceTypes records the DSL type of each data source a
	// binding replaced, by lower-cased name, so effective inputs can say a
	// binding overrides the script's data pool even without a base script.
	ReplacedScriptSourceTypes map[string]string `json:"replaced_script_source_types,omitempty"`
	// LinkedDataPools lists the script datasets whose rows were copied from the
	// data pools they link when the test was created.
	LinkedDataPools []LinkedDataPoolUse `json:"linked_data_pools,omitempty" openapi:"readonly"`
	// DeclaredLiveTables lists the live tables the group's script declared when
	// the test was created. The declaration became a run binding (or an
	// execution plan entry or run binding of the same name overrode it) and was
	// stripped from the compiled script.
	DeclaredLiveTables []DeclaredLiveTableUse `json:"declared_live_tables,omitempty" openapi:"readonly"`
	// DeviceApp is the app file the run uploaded to the group's device cloud
	// while it was prepared, and the reference its sessions open.
	DeviceApp *DeviceAppUpload `json:"device_app,omitempty" openapi:"readonly"`
	// DeviceCount is how many devices the group's list names, one VUser each;
	// 0 without a list. It is set when the group is compiled and kept past
	// terminal compaction.
	DeviceCount int `json:"device_count,omitempty" openapi:"readonly"`
	// SingleDeviceCount is the VUsers, one device each, that an Appium group
	// without a list was compiled with; set and kept like DeviceCount. VUsers
	// itself drops to 0 when the group ends, also when no device of it opened.
	SingleDeviceCount int `json:"single_device_count,omitempty" openapi:"readonly"`
	// DeviceProvider is the device provider that the devices the group names
	// run on, in its list or its capabilities, set and kept like DeviceCount;
	// empty when it names none.
	DeviceProvider string `json:"device_provider,omitempty" openapi:"readonly"`
	// DeviceAvailability is what the run was told about those devices before
	// it opened them.
	DeviceAvailability *GroupDeviceAvailability `json:"device_availability,omitempty" openapi:"readonly"`
	// ContinueOnError records how the scenario's enabled-by-default
	// continue-on-error policy resolved for this group, including whether a more
	// specific layer diverged from it. The test run manifest reads it to surface
	// conflicts.
	ContinueOnError *ContinueOnErrorResolution `json:"continue_on_error,omitempty"`
	rampUpDur       time.Duration
	stageDriven     bool
	initialVUsers   int
	currentVUsers   int
	// Frozen execution intent survives terminal compaction and durable run snapshots.
	BrowserDocumentCaptureRequested bool `json:"browser_document_capture_requested,omitempty"`
	// browserHARCaptureRequested is internal frozen execution intent used to
	// preserve browser_native_har_v1 across lightweight snapshots and terminal
	// runtime compaction without changing the public TestGroup JSON schema.
	browserHARCaptureRequested bool
	// NoDeviceTransitionTransactions is read-side: the group's shipped
	// script emits no transaction the Appium built-in transition SLA judges
	// (only its iteration), so the built-in has nothing to judge. Set when
	// the group is compiled and kept past terminal compaction. False when
	// unknown, which keeps the conservative answer.
	NoDeviceTransitionTransactions bool `json:"no_device_transition_transactions,omitempty"`
	script                         *dsl.Script
	// scheduleOverriddenScriptIterations is the script-sourced per-VUser
	// iteration cap that applyScheduleIterationAuthority removed from the
	// compiled script because the scenario schedule owns run length (0 = none).
	// It is review/logging provenance only: it is recomputed whenever the group
	// is compiled or restored, so it is deliberately not part of the API JSON or
	// the stored group snapshot.
	scheduleOverriddenScriptIterations int
	// deviceStagesDropped marks a group of devices whose load stages the
	// compile left out. Like the field above it is review provenance only.
	deviceStagesDropped bool
	// javaVuserCapacityPlan is the compact immutable admission projection for
	// this group's executable script. Request-scoped capacity snapshots retain it
	// instead of retaining the full parsed script graph.
	javaVuserCapacityPlan      engine.JavaVuserCapacityPlan
	javaVuserCapacityPlanKnown bool
	runtimeResourcePlan        engine.RuntimeResourcePlan
	runtimeResourcePlanKnown   bool
	runtimeResourcePlanError   string
	messagingRuntimeFeatures   []string
	// requiredRuntimeFeature is the complete compact feature contract captured
	// only by a lightweight capacity snapshot that drops executable scripts.
	// A present script always remains authoritative when resolving features.
	requiredRuntimeFeature      string
	requiredRuntimeFeatureKnown bool
	// baseScript is the immutable executable input before test/group runtime
	// overrides. It lets a revised queued copy apply intentional runtime edits
	// without recompiling mutable script or data-pool resources. Older rows may
	// lack it; their exact compiled script remains sufficient for a no-op copy.
	baseScript *dsl.Script
	// scriptRuntime is the script's own runtime configuration as this group
	// compiled it, before run, scenario and group overrides, masked as script
	// reads mask it, with the saved revision it came from. The run manifest
	// lists it so a run report can name each setting's effective value and
	// source. It survives terminal compaction (it holds no executable graph and
	// no credential) and is persisted beside the stored group snapshot.
	scriptRuntime *groupScriptRuntime
	// sharedDataSources is the exact shared-pool projection appended at creation.
	// It is stored separately from baseScript so a revision can change only pool
	// bindings without reloading mutable script code.
	sharedDataSources []dsl.DataSource
	redactionRules    []engine.RedactionRule
	// runtimeSecretValues is an execution-only overlay. It is deliberately
	// unexported so runtime override credentials cannot enter API JSON, stored
	// group snapshots, archives, script caches, or assignment fingerprints.
	runtimeSecretValues map[string]string
	// literalRuntimeIdentities records that the run's root runtime row was
	// protected as an execution plan entry's row (plain usernames kept
	// literal). It is stored with the group (storedTestGroup) so restore and
	// Command Center edits apply the same rule to a run without a plan link,
	// such as a revised copy of a plan entry run.
	literalRuntimeIdentities bool
	// earlyEnd is the TargetDuration a runtime adjustment set a deadline for,
	// 0 without one. TargetDuration alone does not tell: every group has one
	// from its creation. It is stored with the group (storedTestGroup), so a
	// controller that adopts the run sets the deadline again.
	earlyEnd time.Duration
}

type GeneratorShardSummary struct {
	RuntimeResourceClaim     *pb.RuntimeResourceClaim     `json:"runtime_resource_claim,omitempty"`
	RuntimeResourceAdmission *pb.RuntimeResourceAdmission `json:"runtime_resource_admission,omitempty"`
	JavaHost                 *JavaHostPlacementSummary    `json:"java_host,omitempty"`
	// JavaVM is how the generator staged a group that asked for shared JVMs.
	JavaVM        *JavaVMShardOutcome `json:"java_vm,omitempty"`
	Group         string              `json:"group"`
	Target        string              `json:"target"`
	VUsers        int                 `json:"vusers"`
	ShardStrategy string              `json:"shard_strategy,omitempty"`
	ShardOrdinal  uint32              `json:"shard_ordinal,omitempty"`
	ShardCount    uint32              `json:"shard_count,omitempty"`
	VUserIDOffset uint64              `json:"vuser_id_offset,omitempty"`
	// ParameterOffset, ParameterSpan, and ParameterPopulation are this shard's
	// range of dense logical VUser ordinals (engine.ParameterAllocation). They
	// are fixed at placement and resent unchanged when the shard is scaled or moved.
	ParameterOffset     uint32 `json:"parameter_offset,omitempty"`
	ParameterPopulation uint32 `json:"parameter_population,omitempty"`
	ParameterSpan       uint32 `json:"parameter_span,omitempty"`
}

// JavaVMShardOutcome is a generator's value-free shared-JVM outcome: "shared"
// with its JVM count, or "dedicated" with the stable reason the group fell back.
type JavaVMShardOutcome struct {
	Mode         string   `json:"mode"`
	Reason       string   `json:"reason,omitempty"`
	JVMs         int      `json:"jvms,omitempty"`
	VUsersPerJVM int      `json:"vusers_per_jvm,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

type RunLogicGoalSnapshot struct {
	GlobalIterations int   `json:"global_iterations,omitempty"`
	MaxTransactions  int64 `json:"max_transactions,omitempty"`
}

type LiveMetrics struct {
	LLM                 *LiveLLMMetrics                       `json:"llm,omitempty"`
	JavaHTTP            *protocol.JavaHTTPActions             `json:"java_http,omitempty"`
	BrowserDocuments    *protocol.BrowserDocumentSummary      `json:"browser_documents,omitempty"`
	MessagingProgress   *protocol.MessagingProgressSnapshot   `json:"messaging_progress,omitempty"`
	Messaging           map[string]*protocol.MessagingSummary `json:"messaging,omitempty"`
	NativeEvidence      *storage.NativeIntervalEvidence       `json:"native_evidence,omitempty"`
	StatisticalFindings []StatisticalFinding                  `json:"statistical_findings,omitempty"`
	// ObservationState is stale for expired active observations and historical for
	// terminal projections. Values and sample timestamps remain unchanged.
	// ObservationValidUntil bounds freshness, including the oldest distributed
	// contributor; reading or relaying a snapshot never extends this deadline.
	ObservationValidUntil *time.Time `json:"observation_valid_until,omitempty"`
	ObservationState      string     `json:"observation_state,omitempty"`
	CompletedIterations   int64      `json:"completed_iterations"`
	Timestamp             time.Time  `json:"timestamp"`
	ActiveVUsers          int64      `json:"active_vusers"`
	TPS                   float64    `json:"tps"`
	TargetTPS             float64    `json:"target_tps,omitempty"`
	// AttemptedTPS is the run's attempted business transactions per second,
	// passed and failed. Set on goal runs when the sample recorded failures,
	// so a failing target can be told from a load shortfall; otherwise it
	// equals TPS and is omitted.
	AttemptedTPS           float64  `json:"attempted_tps,omitempty"`
	ThroughputGapPct       float64  `json:"throughput_gap_pct,omitempty"`
	ThroughputTargetMissed bool     `json:"throughput_target_missed,omitempty"`
	GoalWindowTPS          float64  `json:"goal_window_tps,omitempty"`        // goal run: TPS over goalThroughputWindow
	GoalWindowTargetTPS    float64  `json:"goal_window_target_tps,omitempty"` // the targets in force over that window, averaged
	GoalGapPct             *float64 `json:"goal_gap_pct,omitempty"`           // signed: + under target, - over
	AvgResponseMs          float64  `json:"avg_response_ms"`
	ErrorPct               float64  `json:"error_pct"`
	TotalTx                int64    `json:"total_transactions"`
	TotalErrors            int64    `json:"total_errors"`
	// ErrorPct, TotalTx and TotalErrors describe one sample window
	// (SampleWindowSeconds, normally 1 s). The Run* fields are the same
	// counters accumulated from the start of the run, so a run-level error
	// rate is not dominated by whichever second was sampled last. They are
	// pointers so samples recorded before run counters existed stay absent
	// (not a misleading zero) while new samples always carry them.
	RunTotalTx     *int64   `json:"run_total_transactions,omitempty"`
	RunTotalErrors *int64   `json:"run_total_errors,omitempty"`
	RunErrorPct    *float64 `json:"run_error_pct,omitempty"`
	// Requests counts every attempted request in the sample window, failed
	// ones included: every result that is not a business transaction, which
	// is the report's request population. RequestRate is Requests per
	// second. A script without transactions still sends requests, so these,
	// not TPS and the transaction counters, are the run's live throughput
	// and error rate whenever it has sent any. The RunRequest* fields are
	// the same counters from the start of the run, absent like the other
	// run counters on samples recorded before they existed. A run whose
	// request counts are incomplete (a generator in its fleet does not count
	// them, or a controller took it over from history without them) carries
	// none, run-to-date or window, so it is read in transactions.
	Requests           int64    `json:"requests,omitempty"`
	RequestErrors      int64    `json:"request_errors,omitempty"`
	RequestRate        float64  `json:"request_rate,omitempty"`
	RunTotalRequests   *int64   `json:"run_total_requests,omitempty"`
	RunRequestErrors   *int64   `json:"run_request_errors,omitempty"`
	RunRequestErrorPct *float64 `json:"run_request_error_pct,omitempty"`
	P50Ms              float64  `json:"p50_ms"`
	P90Ms              float64  `json:"p90_ms"`
	P95Ms              float64  `json:"p95_ms"`
	P99Ms              float64  `json:"p99_ms"`
	PercentileQuality  string   `json:"percentile_quality,omitempty"`
	// NotTimed counts the window's transactions holding a device step whose
	// screen was already there before its command (NotTimedErrors the failed
	// ones). They are in the counts and in none of the times. When no
	// transaction was timed the times are zero and PercentileQuality is
	// "unavailable". Generators that predate the counts send none.
	NotTimed       int64   `json:"not_timed,omitempty"`
	NotTimedErrors int64   `json:"not_timed_errors,omitempty"`
	AvgDNSMs       float64 `json:"avg_dns_ms,omitempty"`
	AvgConnectMs   float64 `json:"avg_connect_ms,omitempty"`
	AvgTLSMs       float64 `json:"avg_tls_ms,omitempty"`
	AvgTTFBMs      float64 `json:"avg_ttfb_ms,omitempty"`
	// AvgWaitMs is the download tail, duration - TTFB. When PhaseObserved is
	// known it counts only samples that got a first byte (a timeout's time is
	// AvgNoResponseMs instead); from an older generator it is avg duration -
	// avg TTFB.
	AvgWaitMs     float64                   `json:"avg_wait_ms,omitempty"`
	PhaseObserved *engine.PhaseObservations `json:"phase_observed,omitempty"` // nil when a generator predates it
	// AvgServerMs is TTFB minus connection setup over the samples that got a
	// first byte, and AvgNoResponseMs the time after setup of the samples that
	// got none (both divided by every sample). With them avg DNS + connect +
	// TLS + server + wait + no-response equals AvgResponseMs. Both are absent
	// when PhaseObserved is unknown.
	AvgServerMs     *float64 `json:"avg_server_ms,omitempty"`
	AvgNoResponseMs *float64 `json:"avg_no_response_ms,omitempty"`
	// PhasePercentiles are each network phase's P50/P90/P95/P99 over the
	// business transactions that spent time in it (DNS, connect and TLS when
	// the phase took time; server and download when a first byte arrived).
	// Absent when unknown: a contributing generator predates per-phase
	// sketches, or the window's sketch budget left them out.
	PhasePercentiles           *engine.PhasePercentileSet           `json:"phase_percentiles,omitempty"`
	ErrorBreakdown             map[string]int64                     `json:"error_breakdown,omitempty"`
	Transactions               map[string]*TxMetrics                `json:"transactions,omitempty"`
	SLAEligible                *int64                               `json:"sla_eligible,omitempty"`
	SLAMissed                  *int64                               `json:"sla_missed,omitempty"`
	TransactionResponseTimeSLA []TransactionResponseTimeSLAResult   `json:"transaction_response_time_sla,omitempty"`
	HTTPVersions               *RunArchiveHTTPVersionMix            `json:"http_versions,omitempty"` // run-to-date version mix, ratios and Protocol Mix finding
	DependencyHealth           map[string]*TxMetrics                `json:"dependency_health,omitempty"`
	DependencyMap              *LiveDependencyMap                   `json:"dependency_map,omitempty"`
	ErrorPatterns              []LiveErrorPattern                   `json:"error_patterns,omitempty"`
	SOAPOperations             map[string]*TxMetrics                `json:"soap_operations,omitempty"`
	NetworkProfiles            map[string]*TxMetrics                `json:"network_profiles,omitempty"`
	Properties                 map[string]*TxMetrics                `json:"properties,omitempty"`
	ByRegion                   map[string]*TxMetrics                `json:"by_region,omitempty"`
	GroupMetrics               map[string]*GroupLiveMetrics         `json:"groups,omitempty"`
	Browser                    *BrowserLiveMetrics                  `json:"browser,omitempty"`
	BrowserByDevice            map[string]*BrowserDeviceLiveMetrics `json:"browser_by_device,omitempty"`
	// Device is the interval's device observer samples per device label
	// (Appium): each metric's average, maximum, latest value and count,
	// plus the sample, skipped-tick and dropped-round counts.
	Device               *protocol.DeviceSummary               `json:"device,omitempty"`
	GoalStatus           *GoalStatus                           `json:"goal_status,omitempty"`
	CapacityStatus       *LiveCapacityStatus                   `json:"capacity_status,omitempty"`
	TelemetryPolicy      *TelemetryPolicyEvidence              `json:"telemetry_policy,omitempty"`
	TelemetryStatus      *TelemetryRunHealth                   `json:"telemetry_status,omitempty"`
	Telemetry            *TelemetryHealth                      `json:"telemetry,omitempty"`
	Resources            *engine.SystemResources               `json:"resources,omitempty"`
	GeneratorResources   map[string]*GeneratorResourceSnapshot `json:"generator_resources,omitempty"`
	Latency              *NetworkLatency                       `json:"latency,omitempty"`
	ELK                  *ELKCaptureStatus                     `json:"elk,omitempty"`
	Dynatrace            *DynatraceCaptureStatus               `json:"dynatrace,omitempty"`
	LoadLevels           []ActiveLoadLevel                     `json:"load_levels,omitempty"`
	ActiveRuntimeSeconds float64                               `json:"-"`
	SampleWindowSeconds  float64                               `json:"-"`
	ErrorEvidence        []LiveErrorEvidence                   `json:"-"`
	// slaTelemetryPeaks retains, per SLA metric evaluated against
	// per-transaction server telemetry, the worst transaction's summary. It is
	// written only by terminal compaction (compactTerminalLiveMetricsTail), which
	// drops Transactions from the resident terminal point, and read only through
	// ciGitHubCheckMaxServerTelemetry. Keys are the slaTelemetryMetric*
	// constants; values are immutable once retained. It is bounded by the fixed
	// metric set and is process-local: a point rehydrated from storage carries
	// none, exactly as it carries no Transactions.
	slaTelemetryPeaks map[string]*ServerTelemetrySummary
}

// GeneratorResourceSnapshot is one generator's latest window. ErrorPct is that
// window's error rate, 0 included; it is absent only when the window had no
// transactions.
type GeneratorResourceSnapshot struct {
	PodCapacity     *protocol.CapacitySnapshot `json:"pod_capacity,omitempty"`
	GeneratorID     string                     `json:"generator_id"`
	Target          string                     `json:"target"`
	Region          string                     `json:"region,omitempty"`
	ActiveVUsers    int32                      `json:"active_vusers"`
	TPS             float64                    `json:"tps,omitempty"`
	ErrorPct        *float64                   `json:"error_pct,omitempty"`
	P95Ms           float64                    `json:"p95_ms,omitempty"`
	P99Ms           float64                    `json:"p99_ms,omitempty"`
	SaturationState string                     `json:"saturation_state,omitempty"`
	ImpactReasons   []string                   `json:"impact_reasons,omitempty"`
	Resources       *engine.SystemResources    `json:"resources,omitempty"`
	Timestamp       time.Time                  `json:"timestamp"`
}

type LiveCapacityStatus struct {
	AllocatedVUsers       int                               `json:"allocated_vusers"`
	AvailableGenerators   int                               `json:"available_generators"`
	RecommendedGenerators int                               `json:"recommended_generators"`
	Saturated             bool                              `json:"saturated"`
	QueuedVUsers          int                               `json:"queued_vusers"`
	RejectedVUsers        int                               `json:"rejected_vusers"`
	ByProtocol            map[string]*LiveCapacityBreakdown `json:"by_protocol,omitempty"`
	ByRegion              map[string]*LiveCapacityBreakdown `json:"by_region,omitempty"`
}

type LiveCapacityBreakdown struct {
	AllocatedVUsers int `json:"allocated_vusers,omitempty"`
	QueuedVUsers    int `json:"queued_vusers,omitempty"`
	RejectedVUsers  int `json:"rejected_vusers,omitempty"`
}

type BrowserLiveMetrics struct {
	Samples              int64   `json:"samples"`
	DocumentLoads        int64   `json:"document_loads"`
	AvgFCPMs             float64 `json:"avg_fcp_ms,omitempty"`
	AvgLCPMs             float64 `json:"avg_lcp_ms,omitempty"`
	AvgCLSScore          float64 `json:"avg_cls_score,omitempty"`
	AvgINPMs             float64 `json:"avg_inp_ms,omitempty"`
	AvgTTFBMs            float64 `json:"avg_ttfb_ms,omitempty"`
	AvgBlockingResources float64 `json:"avg_blocking_resources,omitempty"`
	AvgLongTaskCount     float64 `json:"avg_long_task_count,omitempty"`
	AvgJSHeapUsedMB      float64 `json:"avg_js_heap_used_mb,omitempty"`
	AvgBrowserProcessCPU float64 `json:"avg_browser_process_cpu_pct,omitempty"`
	AvgBrowserProcessMem float64 `json:"avg_browser_process_mem_mb,omitempty"`
}

type BrowserDeviceLiveMetrics struct {
	DeviceProfile        string  `json:"device_profile,omitempty"`
	DevicePlatform       string  `json:"device_platform,omitempty"`
	DeviceTier           string  `json:"device_tier,omitempty"`
	BrowserEngine        string  `json:"browser_engine,omitempty"`
	Samples              int64   `json:"samples"`
	DocumentLoads        int64   `json:"document_loads"`
	AvgFCPMs             float64 `json:"avg_fcp_ms,omitempty"`
	AvgLCPMs             float64 `json:"avg_lcp_ms,omitempty"`
	AvgCLSScore          float64 `json:"avg_cls_score,omitempty"`
	AvgINPMs             float64 `json:"avg_inp_ms,omitempty"`
	AvgTTFBMs            float64 `json:"avg_ttfb_ms,omitempty"`
	AvgBlockingResources float64 `json:"avg_blocking_resources,omitempty"`
	AvgLongTaskCount     float64 `json:"avg_long_task_count,omitempty"`
	AvgJSHeapUsedMB      float64 `json:"avg_js_heap_used_mb,omitempty"`
	AvgBrowserProcessCPU float64 `json:"avg_browser_process_cpu_pct,omitempty"`
	AvgBrowserProcessMem float64 `json:"avg_browser_process_mem_mb,omitempty"`
}

type ServerTelemetrySummary struct {
	Messaging                 *protocol.MessagingSummary   `json:"messaging,omitempty"`
	ConsumerLagSamples        int64                        `json:"consumer_lag_samples,omitempty"`
	ConsumerOffsetLagSamples  int64                        `json:"consumer_offset_lag_samples,omitempty"`
	DiagnosticFindings        []protocol.DiagnosticFinding `json:"diagnostic_findings,omitempty"`
	FirstEventSamples         int64                        `json:"first_event_samples,omitempty"`
	WebSocket                 *protocol.WebSocketSummary   `json:"websocket,omitempty"`
	JavaHTTP                  *protocol.JavaHTTPSummary    `json:"java_http,omitempty"`
	GRPC                      *protocol.GRPCSummary        `json:"grpc,omitempty"`
	Samples                   int64                        `json:"samples"`
	AvgServerProcessingMs     float64                      `json:"avg_server_processing_ms,omitempty"`
	AvgTransferMs             float64                      `json:"avg_transfer_ms,omitempty"`
	AvgRequestPayloadKB       float64                      `json:"avg_request_payload_kb,omitempty"`
	AvgResponsePayloadKB      float64                      `json:"avg_response_payload_kb,omitempty"`
	RequestPayloadHistogram   map[string]int64             `json:"request_payload_histogram,omitempty"`
	ResponsePayloadHistogram  map[string]int64             `json:"response_payload_histogram,omitempty"`
	AvgFirstEventMs           float64                      `json:"avg_first_event_ms,omitempty"`
	MaxFirstEventMs           float64                      `json:"max_first_event_ms,omitempty"`
	EventCount                int64                        `json:"event_count,omitempty"`
	AvgMessageLatencyMs       float64                      `json:"avg_message_latency_ms,omitempty"`
	MaxMessageLatencyMs       float64                      `json:"max_message_latency_ms,omitempty"`
	MessagesSent              int64                        `json:"messages_sent,omitempty"`
	MessagesReceived          int64                        `json:"messages_received,omitempty"`
	AvgMessagesSentPerSec     float64                      `json:"avg_messages_sent_per_sec,omitempty"`
	AvgMessagesReceivedPerSec float64                      `json:"avg_messages_received_per_sec,omitempty"`
	AvgConsumerLagMs          float64                      `json:"avg_consumer_lag_ms,omitempty"`
	MaxConsumerLagMs          float64                      `json:"max_consumer_lag_ms,omitempty"`
	AvgConsumerOffsetLag      float64                      `json:"avg_consumer_offset_lag,omitempty"`
	MaxConsumerOffsetLag      int64                        `json:"max_consumer_offset_lag,omitempty"`
	SendFailureCount          int64                        `json:"send_failure_count,omitempty"`
	RedeliveryCount           int64                        `json:"redelivery_count,omitempty"`
	DeadLetteredCount         int64                        `json:"dead_lettered_count,omitempty"`
	DuplicateCount            int64                        `json:"duplicate_count,omitempty"`
	OutOfOrderCount           int64                        `json:"out_of_order_count,omitempty"`
	CommitCount               int64                        `json:"commit_count,omitempty"`
	AbortCount                int64                        `json:"abort_count,omitempty"`
	// Derived reliability rates (P4.1), percent of received messages.
	RedeliveryRatePct float64 `json:"redelivery_rate_pct,omitempty"`
	DeadLetterRatePct float64 `json:"dead_letter_rate_pct,omitempty"`
	DuplicateRatePct  float64 `json:"duplicate_rate_pct,omitempty"`
	// Event Hubs / streaming ingestion aggregates (EH.4).
	TotalThrottledRequests  int64            `json:"total_throttled_requests,omitempty"`
	TotalServerBusyCount    int64            `json:"total_server_busy_count,omitempty"`
	TotalQuotaExceededCount int64            `json:"total_quota_exceeded_count,omitempty"`
	TotalEventTooLargeCount int64            `json:"total_event_too_large_count,omitempty"`
	AvgEndToEndLatencyMs    float64          `json:"avg_end_to_end_latency_ms,omitempty"`
	MaxEndToEndLatencyMs    float64          `json:"max_end_to_end_latency_ms,omitempty"`
	PartitionEvents         map[string]int64 `json:"partition_events,omitempty"`
	PartitionSkewPct        float64          `json:"partition_skew_pct,omitempty"`
	RequestSizeClasses      map[string]int64 `json:"request_size_classes,omitempty"`
	ResponseSizeClasses     map[string]int64 `json:"response_size_classes,omitempty"`
	ConnectionReusedCount   int64            `json:"connection_reused_count,omitempty"`
	ConnectionReusedPct     float64          `json:"connection_reused_pct,omitempty"`
}

type TelemetryHealth struct {
	DroppedResultsAvailable  bool      `json:"dropped_results_available,omitempty"`
	DroppedResults           int64     `json:"dropped_results,omitempty"`
	SheddedArrivals          int64     `json:"shedded_arrivals,omitempty"`
	DroppedSubscriberBatches int64     `json:"dropped_subscriber_batches,omitempty"`
	MissingMetricWindows     int64     `json:"missing_metric_windows,omitempty"`
	HistoryPoints            int       `json:"history_points,omitempty"`
	WebsocketClients         int       `json:"websocket_clients,omitempty"`
	WebsocketDroppedMessages int64     `json:"websocket_dropped_messages,omitempty"`
	WebsocketDroppedEvents   int64     `json:"websocket_dropped_events,omitempty"`
	GeneratorPublishedAt     time.Time `json:"generator_published_at,omitempty"`
	ControllerReceivedAt     time.Time `json:"controller_received_at,omitempty"`
	CollectedAt              time.Time `json:"collected_at,omitempty"`
	PublishedAt              time.Time `json:"published_at,omitempty"`
	GeneratorProcessingLagMs float64   `json:"generator_processing_lag_ms,omitempty"`
	TransportLagMs           float64   `json:"transport_lag_ms,omitempty"`
	ControllerFanoutLagMs    float64   `json:"controller_fanout_lag_ms,omitempty"`
	BrowserRenderLagMs       float64   `json:"browser_render_lag_ms,omitempty"`
	SampleAgeMs              float64   `json:"sample_age_ms,omitempty"`
	// StageDistributions are the run's per-stage latency distributions so
	// far (C5), one entry per stage; percentiles only where sampled.
	StageDistributions []TelemetryStageDistribution `json:"stage_distributions,omitempty"`
	// Sources rolls up per-generator source epochs: publications lost
	// between received sequence numbers, exact or a lower bound.
	Sources *TelemetrySourceSummary `json:"sources,omitempty"`
	// Loss is the run's total of each loss counter, exact, an observed lower
	// bound or unavailable, with the reason it is not exact. The cumulative
	// fields above stay as reported.
	Loss *TelemetryLossAccounting `json:"loss,omitempty"`
	// Coverage is the run's wall-time observation coverage so far: the
	// time every required generator was observed, and the unknown rest.
	Coverage *TelemetryCoverage `json:"coverage,omitempty"`
	// Acceptance is the run's provisional telemetry verdict under its pinned
	// acceptance policy; the finalized verdict is in the run report.
	Acceptance *TelemetryAcceptanceVerdict `json:"acceptance,omitempty"`
	// Publication identifies this live publication to dashboard viewers, and
	// RenderPopulation is the run's render accounting so far (TEL-A).
	Publication             *TelemetryPublication           `json:"publication,omitempty"`
	RenderPopulation        *TelemetryRenderPopulation      `json:"render_population,omitempty"`
	PolicySegments          []TelemetryPolicySegmentReceipt `json:"policy_segments,omitempty"`
	StageBudgets            []TelemetryStageBudget          `json:"stage_budgets,omitempty"`
	IntervalConditionLabels []string                        `json:"interval_condition_labels,omitempty"`
	ValidityFindings        []TelemetryValidityFinding      `json:"validity_findings,omitempty"`
	// publicationRepeated is set by a distributed install guard when every
	// collection the point carries was already published; newestCollectedAt is
	// a fleet point's newest contributing collection time; collectedAtAssumed
	// marks a point whose collection time was not reported (the publication
	// time stands in).
	publicationRepeated         bool
	newestCollectedAt           time.Time
	oldestObservationStartAt    time.Time
	newestCollectedControllerAt time.Time
	collectedAtAssumed          bool
	// restoredFromHistory marks health rebuilt from a stored interval
	// summary (a restarted controller, a follower): it carries none of the
	// loss, coverage or stage evidence a verdict reads, so none is shown.
	restoredFromHistory bool
	// TransportLagQuality and SampleAgeQuality qualify the stages measured
	// across a generator's clock and the controller's: qualified when a
	// current offset calibration corrected them. Absent for a run executed
	// in the controller's own process.
	TransportLagQuality *generatorrpc.ClockQuality `json:"transport_lag_quality,omitempty"`
	SampleAgeQuality    *generatorrpc.ClockQuality `json:"sample_age_quality,omitempty"`
	// collectedAtQuality and collectedAtOffsetMs map the oldest sample's
	// collection time to the controller's clock when the age is computed.
	collectedAtQuality  *generatorrpc.ClockQuality
	collectedAtOffsetMs float64
	// collectedAtBoundUnixMs is the controller-clock instant the qualified
	// generators' oldest samples were certainly collected by (0 = none).
	collectedAtBoundUnixMs float64
	// SampleAgeUnavailable: no generator reported a sample, so no sample-age
	// budget decision is made. It is retained with the interval so a later
	// re-evaluation makes the same decision.
	SampleAgeUnavailable bool `json:"sample_age_unavailable,omitempty"`
	// qualifiedAt and qualifiedMonotonic are the controller's wall time and
	// monotonic reading when collectedAtQuality was judged; a step between
	// then and publication voids it.
	qualifiedAt        time.Time
	qualifiedMonotonic time.Duration
}

type TelemetryRunHealth struct {
	Status           string   `json:"status"`
	Severity         string   `json:"severity"`
	Summary          string   `json:"summary,omitempty"`
	CurrentSignature string   `json:"current_signature,omitempty"`
	Conditions       []string `json:"conditions,omitempty"`
	// Unscored lists the budget decisions on cross-host durations that could
	// not be scored (stage:reason); with no breach the status is "unscored".
	Unscored          []string   `json:"unscored,omitempty"`
	BreachActive      bool       `json:"breach_active,omitempty"`
	SustainedBreach   bool       `json:"sustained_breach,omitempty"`
	BreachDurationSec int        `json:"breach_duration_sec,omitempty"`
	BreachStartedAt   *time.Time `json:"breach_started_at,omitempty"`
	LastObservedAt    time.Time  `json:"last_observed_at"`
	LastTransitionAt  time.Time  `json:"last_transition_at,omitempty"`
	// PolicySegment is the telemetry policy segment that classified this
	// interval (TEL-B; 1 is the admission receipt). It is absent for an
	// interval a segment boundary fell inside, which no segment classifies,
	// and for a run without a receipt.
	PolicySegment   int64                  `json:"policy_segment,omitempty"`
	ConditionLabels []string               `json:"condition_labels,omitempty"`
	StageBudgets    []TelemetryStageBudget `json:"stage_budgets,omitempty"`
	// recovered: this healthy status ends a degraded or breached spell that
	// was announced (an unscored stretch in between does not end it);
	// announce: this degraded or breached status is not the one announced.
	recovered, announce bool
}

type NetworkLatency struct {
	Targets []LatencyTarget `json:"targets"`
}

type LatencyTarget struct {
	Name           string    `json:"name"`
	Endpoint       string    `json:"endpoint"`
	LatencyMs      float64   `json:"latency_ms"`
	ProbeTotalMs   float64   `json:"probe_total_ms,omitempty"`
	DNSMs          float64   `json:"dns_ms,omitempty"`
	ConnectMs      float64   `json:"connect_ms,omitempty"`
	TLSMs          float64   `json:"tls_ms,omitempty"`
	TTFBMs         float64   `json:"ttfb_ms,omitempty"`
	HTTPStatus     int       `json:"http_status,omitempty"`
	ProbeMethod    string    `json:"probe_method,omitempty"`
	IP             string    `json:"ip,omitempty"`
	Hops           int       `json:"hops,omitempty"`
	LastSuccess    bool      `json:"last_success"`
	JitterMs       float64   `json:"jitter_ms,omitempty"`
	SuccessRatePct float64   `json:"success_rate_pct,omitempty"`
	SampleCount    int       `json:"sample_count,omitempty"`
	RouteStatus    string    `json:"route_status,omitempty"`
	Error          string    `json:"error,omitempty"`
	Timestamp      time.Time `json:"timestamp"`
}

type GoalStatus struct {
	Mode                          string     `json:"mode"`
	CurrentTPS                    float64    `json:"current_tps"`
	CurrentTotalVUsers            int        `json:"current_total_vusers"`
	TargetAverageTPS              *float64   `json:"target_average_tps,omitempty"`
	MaxErrorCount                 *int       `json:"max_error_count,omitempty"`
	MinVUsers                     *int       `json:"min_vusers,omitempty"`
	MaxVUsers                     *int       `json:"max_vusers,omitempty"`
	SuggestedTotalVUsers          int        `json:"suggested_total_vusers,omitempty"`
	LastScaleDirection            string     `json:"last_scale_direction,omitempty"`
	LastScaleReason               string     `json:"last_scale_reason,omitempty"`
	LastScaleAt                   *time.Time `json:"last_scale_at,omitempty"`
	LatencyBreached               bool       `json:"latency_breached,omitempty"`
	ErrorBreached                 bool       `json:"error_breached,omitempty"`
	ServerProcessingBreached      bool       `json:"server_processing_breached,omitempty"`
	TransferBreached              bool       `json:"transfer_breached,omitempty"`
	ErrorCountBreached            bool       `json:"error_count_breached,omitempty"`
	LCPBreached                   bool       `json:"lcp_breached,omitempty"`
	INPBreached                   bool       `json:"inp_breached,omitempty"`
	CLSBreached                   bool       `json:"cls_breached,omitempty"`
	ThrottledRequestsBreached     bool       `json:"throttled_requests_breached,omitempty"`
	EndToEndLatencyBreached       bool       `json:"end_to_end_latency_breached,omitempty"`
	PartitionSkewBreached         bool       `json:"partition_skew_breached,omitempty"`
	RedeliveryRateBreached        bool       `json:"redelivery_rate_breached,omitempty"`
	DeadLetterRateBreached        bool       `json:"dead_letter_rate_breached,omitempty"`
	LLMP95TTFTBreached            bool       `json:"llm_p95_ttft_breached,omitempty"`
	LLMP95TPOTBreached            bool       `json:"llm_p95_tpot_breached,omitempty"`
	LLMOutputTokensPerSecBreached bool       `json:"llm_output_tokens_per_sec_breached,omitempty"`
	LLMGoodputBreached            bool       `json:"llm_goodput_breached,omitempty"`
	LLMThrottleRateBreached       bool       `json:"llm_throttle_rate_breached,omitempty"`
	BreachActive                  bool       `json:"breach_active,omitempty"`
	BreachDurationSec             int        `json:"breach_duration_sec,omitempty"`
	StopTriggered                 bool       `json:"stop_triggered,omitempty"`
	StopReason                    string     `json:"stop_reason,omitempty"`
	LiveTableNote                 string     `json:"live_table_note,omitempty"` // consumers idling on an empty live table, and whether scale-up is held
}

type GoalTargetStatus struct {
	Group     string    `json:"group"`
	TargetTPS float64   `json:"target_tps"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

type RunComparisonBaseline struct {
	SourceTestID     string                `json:"source_test_id"`
	SourceTestName   string                `json:"source_test_name"`
	Policy           string                `json:"policy,omitempty"`
	CompletedAt      time.Time             `json:"completed_at,omitempty"`
	Transactions     map[string]*TxMetrics `json:"transactions,omitempty"`
	DependencyHealth map[string]*TxMetrics `json:"dependency_health,omitempty"`
}

type TelemetryDiagnostic struct {
	Severity   string   `json:"severity"`
	Summary    string   `json:"summary"`
	Conditions []string `json:"conditions,omitempty"`
	// Unscored lists budget decisions on cross-host durations that could not
	// be made, with the reason (an unqualified clock, or an uncertainty that
	// straddles the threshold): neither a breach nor a pass.
	Unscored  []string           `json:"unscored,omitempty"`
	Samples   []DiagnosticSample `json:"samples,omitempty"`
	Telemetry *TelemetryHealth   `json:"telemetry,omitempty"`
}

type DiagnosticSample struct {
	Issue                     string   `json:"issue"`
	Transaction               string   `json:"transaction"`
	DependencyType            string   `json:"dependency_type,omitempty"`
	DependencyTarget          string   `json:"dependency_target,omitempty"`
	CorrelationIDs            []string `json:"correlation_ids,omitempty"`
	Count                     int64    `json:"count,omitempty"`
	Errors                    int64    `json:"errors,omitempty"`
	ErrorPct                  float64  `json:"error_pct,omitempty"`
	AvgMs                     float64  `json:"avg_ms,omitempty"`
	P99Ms                     float64  `json:"p99_ms,omitempty"`
	AvgMessageLatencyMs       float64  `json:"avg_message_latency_ms,omitempty"`
	AvgConsumerLagMs          float64  `json:"avg_consumer_lag_ms,omitempty"`
	AvgMessagesSentPerSec     float64  `json:"avg_messages_sent_per_sec,omitempty"`
	AvgMessagesReceivedPerSec float64  `json:"avg_messages_received_per_sec,omitempty"`
	AvgEndToEndLatencyMs      float64  `json:"avg_end_to_end_latency_ms,omitempty"`
	ThrottledRequests         int64    `json:"throttled_requests,omitempty"`
	PartitionSkewPct          float64  `json:"partition_skew_pct,omitempty"`
}

type goalControllerState struct {
	breachStartedAt         *time.Time
	latencyBreach           bool       // the breach is, or was last seen as, one of the P95 goal
	latencyHeldAt           *time.Time // the last window that only held that breach
	lastScaleAt             *time.Time
	lastScaleDirection      string
	lastScaleReason         string
	cumulativeErrors        int64
	errorWindowsTracked     bool
	lastErrorWindowBySource map[string]time.Time
	throughputWindow        []goalThroughputSample
	// capSync serializes the run's throughput-cap syncs (see
	// syncGoalThroughputCaps); it is released with the run's goal state.
	capSync sync.Mutex
	// capRetryArmed is set while a retry of caps a generator's epoch fence
	// refused is scheduled, and capFenceEpisodes counts each shard's retries
	// under the current term (see claimThroughputCapRetry). Both are
	// guarded by capRetryMu.
	capRetryMu       sync.Mutex
	capRetryArmed    bool
	capFenceEpisodes map[string]goalThroughputCapFenceEpisode
	// liveTableEmpties is each live table's empty-outcome count at the last
	// scale-up check, liveTableNote the starvation reported with it, and
	// liveTableHolding whether that check held the scale-up.
	liveTableEmpties map[string]uint64
	liveTableNote    string
	liveTableHolding bool
	// groupRates is each goal group's last measured attempted TPS per active
	// VUser (see recordGoalGroupRates), kept so a group a traffic profile
	// suspends at zero can be woken, and a profile step pre-sized, at the
	// VUsers the new target needs rather than one.
	groupRates map[string]float64
	// groupScaleUps is each goal group's last per-group scale-up, so one that
	// added VUsers without adding attempts is not repeated.
	groupScaleUps map[string]goalGroupScaleUp
	// groupIdleCeilings bounds how far each goal group is grown while its
	// VUsers wait on the cap (see boundGoalIdleScaleUp).
	groupIdleCeilings map[string]goalIdleCeiling
	// groupShortSince is when each goal group's current shortfall began
	// (see trackGoalGroupShortfall).
	groupShortSince map[string]goalShortfallSpell
	// shortAcrossTargets is set for a run whose targets a TPS traffic
	// profile moves: a group's shortfall spell then carries over a target
	// change (see trackGoalGroupShortfall).
	shortAcrossTargets bool
}

type telemetryDiagnosticState struct {
	LastSignature   string
	LastPublishedAt time.Time
	Health          *TelemetryRunHealth
	BreachStartedAt *time.Time
	// announced is the degraded or breached status last announced, until a
	// healthy status ends the spell (an unscored stretch does not).
	announced string
}

type goalControllerUpdate struct {
	Status         *GoalStatus
	ShouldScale    bool
	TargetTotal    int
	ScaleDirection string
	ScaleReason    string
	ShouldStop     bool
	StopReason     string
	// GroupTargets, when set, are the VUsers of the groups to scale, sized per
	// group (goal_group_sizing.go); groups it leaves out keep their VUsers.
	// TargetTotal is then the resulting total. Unset, TargetTotal is split
	// across the groups by distributeTrafficProfileTargetVUsers.
	GroupTargets map[string]int
	// GroupTargetTPS is the TPS target each of GroupTargets was sized for.
	GroupTargetTPS map[string]float64
	// GroupAttempted is each of GroupTargets' attempted TPS when it was
	// sized, to judge whether the scale-up helped (goalScaleUpWasIneffective).
	GroupAttempted map[string]float64
	// PlannedGroupBefore and PlannedGroupTargets snapshot each group's configured
	// VUsers and target TPS under the planner lock so applyGoalControllerUpdate
	// classifies op.up, weights, and staleness consistently across unlock gaps.
	PlannedGroupBefore  map[string]int
	PlannedGroupTargets map[string]float64
}

type TxMetrics struct {
	messagingAggregate bool
	DurationDigest     *engine.TDigestSnapshot `json:"-"`
	Name               string                  `json:"name"`
	TPS                float64                 `json:"tps"`
	DependencyType     string                  `json:"dependency_type,omitempty"`
	DependencyTarget   string                  `json:"dependency_target,omitempty"`
	LastErrorMessage   string                  `json:"last_error_message,omitempty"`
	LastStatusCode     int                     `json:"last_status_code,omitempty"`
	LastErrorAt        time.Time               `json:"last_error_at,omitempty"`
	ServerTelemetry    *ServerTelemetrySummary `json:"server_telemetry,omitempty"`
	AvgDNSMs           float64                 `json:"avg_dns_ms,omitempty"`
	AvgConnectMs       float64                 `json:"avg_connect_ms,omitempty"`
	AvgTLSMs           float64                 `json:"avg_tls_ms,omitempty"`
	AvgTTFBMs          float64                 `json:"avg_ttfb_ms,omitempty"`
	CorrelationIDs     []string                `json:"correlation_ids,omitempty"`
	CorrelationCount   int64                   `json:"correlation_count,omitempty"`
	Count              int64                   `json:"count"`
	Errors             int64                   `json:"errors"`
	// LastErrorDependencyType is the dependency of the failed row that
	// LastErrorMessage is from; DependencyType covers every row of the name.
	LastErrorDependencyType string `json:"-"`
	// NotTimed and NotTimedErrors are as on LiveMetrics, for this name.
	NotTimed          int64   `json:"not_timed,omitempty"`
	NotTimedErrors    int64   `json:"not_timed_errors,omitempty"`
	SLAEligible       *int64  `json:"sla_eligible,omitempty"`
	SLAMissed         *int64  `json:"sla_missed,omitempty"`
	BytesSent         int64   `json:"bytes_sent,omitempty"`
	BytesReceived     int64   `json:"bytes_received,omitempty"`
	ByteEvidence      string  `json:"byte_evidence,omitempty"`
	ByteSamples       int64   `json:"byte_samples,omitempty"`
	AvgMs             float64 `json:"avg_ms"`
	P50Ms             float64 `json:"p50_ms"`
	P90Ms             float64 `json:"p90_ms"`
	P95Ms             float64 `json:"p95_ms,omitempty"`
	P99Ms             float64 `json:"p99_ms"`
	PercentileQuality string  `json:"percentile_quality,omitempty"`
	// DurationSketch is the mergeable distribution behind the percentiles;
	// DurationDigest is kept for consumers that predate it.
	DurationSketch *engine.DurationSketchSnapshot `json:"-"`
	// Exemplars are this window's requests whose trace context was sent.
	Exemplars []engine.TraceExemplar `json:"exemplars,omitempty"`
	// Groups are the groups whose VUsers ran the transaction in the window,
	// sorted; none when the source does not attribute transactions (a
	// generator that predates it). ByGroup is each group's share when more
	// than one group ran it.
	Groups  []string                          `json:"groups,omitempty"`
	ByGroup map[string]*TransactionGroupShare `json:"by_group,omitempty"`

	// PhaseObserved counts samples that spent time in DNS, connect and TLS;
	// nil when a contributing generator predates it.
	PhaseObserved *engine.PhaseObservations `json:"phase_observed,omitempty"`
	// AvgServerMs and AvgNoResponseMs split the time after setup as on
	// LiveMetrics; absent when PhaseObserved is unknown.
	AvgServerMs     *float64 `json:"avg_server_ms,omitempty"`
	AvgNoResponseMs *float64 `json:"avg_no_response_ms,omitempty"`
	// PhasePercentiles are per-phase percentiles as on LiveMetrics; absent
	// when unknown.
	PhasePercentiles *engine.PhasePercentileSet `json:"phase_percentiles,omitempty"`
}

// TransactionGroupShare is one group's part of a transaction more than one
// group ran in the window: its attempts, failures, rate and response times.
type TransactionGroupShare struct {
	TPS         float64 `json:"tps"`
	Count       int64   `json:"count"`
	Errors      int64   `json:"errors"`
	NotTimed    int64   `json:"not_timed,omitempty"` // in Count, not in the times
	SLAEligible *int64  `json:"sla_eligible,omitempty"`
	SLAMissed   *int64  `json:"sla_missed,omitempty"`
	AvgMs       float64 `json:"avg_ms"`
	P50Ms       float64 `json:"p50_ms"`
	P90Ms       float64 `json:"p90_ms"`
	P95Ms       float64 `json:"p95_ms,omitempty"`
	P99Ms       float64 `json:"p99_ms"`
}

type LiveErrorPattern struct {
	Signature      string    `json:"signature"`
	Sample         string    `json:"sample"`
	Count          int64     `json:"count"`
	FirstSeen      time.Time `json:"first_seen"`
	LatestSeen     time.Time `json:"latest_seen"`
	Actions        []string  `json:"actions,omitempty"`
	AffectedGroups []string  `json:"affected_groups,omitempty"`
	StatusCode     int       `json:"status_code,omitempty"`
	// Deprecated: no longer set (it was one action's one-second error rate).
	ErrorPct float64 `json:"error_pct,omitempty"`
	// ShareOfErrorsPct is this signature's share of the errors counted across
	// the run's tracked signatures (they add up to 100).
	ShareOfErrorsPct float64 `json:"share_of_errors_pct,omitempty"`
	SnapshotURL      string  `json:"snapshot_url,omitempty"`
	EvidenceURL      string  `json:"evidence_url,omitempty"`
	EvidenceCount    int     `json:"evidence_count,omitempty"`
	LatestEvidenceID string  `json:"latest_evidence_id,omitempty"`
}

type LiveErrorEvidence struct {
	ID             string                  `json:"id"`
	Signature      string                  `json:"signature"`
	Action         string                  `json:"action"`
	Group          string                  `json:"group,omitempty"`
	Timestamp      time.Time               `json:"timestamp"`
	DurationMs     float64                 `json:"duration_ms"`
	Status         string                  `json:"status"`
	StatusCode     int                     `json:"status_code,omitempty"`
	ErrorMessage   string                  `json:"error_message,omitempty"`
	Snapshot       *protocol.ErrorSnapshot `json:"snapshot,omitempty"`
	Region         string                  `json:"region,omitempty"`
	NetworkProfile string                  `json:"network_profile,omitempty"`
	Hierarchy      string                  `json:"hierarchy,omitempty"`
	Phase          string                  `json:"phase,omitempty"`
}

type LiveDependencyMap struct {
	Nodes []LiveDependencyNode `json:"nodes"`
	Edges []LiveDependencyEdge `json:"edges"`
}

type LiveDependencyNode struct {
	ID             string  `json:"id"`
	Label          string  `json:"label"`
	Kind           string  `json:"kind"`
	DependencyType string  `json:"dependency_type,omitempty"`
	Status         string  `json:"status,omitempty"`
	Transactions   int64   `json:"transactions,omitempty"`
	Errors         int64   `json:"errors,omitempty"`
	ErrorPct       float64 `json:"error_pct,omitempty"`
	P95Ms          float64 `json:"p95_ms,omitempty"`
}

type LiveDependencyEdge struct {
	Source         string  `json:"source"`
	Target         string  `json:"target"`
	DependencyType string  `json:"dependency_type,omitempty"`
	Transactions   int64   `json:"transactions,omitempty"`
	Errors         int64   `json:"errors,omitempty"`
	ErrorPct       float64 `json:"error_pct,omitempty"`
	P95Ms          float64 `json:"p95_ms,omitempty"`
}

type GroupLiveMetrics struct {
	Name            string   `json:"name"`
	VUsers          int      `json:"vusers"`
	Transactions    int64    `json:"transactions"`
	Errors          int64    `json:"errors"`
	RunTransactions *int64   `json:"run_transactions,omitempty"`
	RunErrors       *int64   `json:"run_errors,omitempty"`
	RunErrorPct     *float64 `json:"run_error_pct,omitempty"`
	// Request counters as on LiveMetrics, for the group's own requests.
	Requests           int64    `json:"requests,omitempty"`
	RequestErrors      int64    `json:"request_errors,omitempty"`
	RequestRate        float64  `json:"request_rate,omitempty"`
	RunRequests        *int64   `json:"run_requests,omitempty"`
	RunRequestErrors   *int64   `json:"run_request_errors,omitempty"`
	RunRequestErrorPct *float64 `json:"run_request_error_pct,omitempty"`
	TPS                float64  `json:"tps"`
	TargetTPS          float64  `json:"target_tps,omitempty"`
	// AttemptedTPS is the goal group's attempted business transactions per
	// second, passed and failed: the rate its throughput cap holds to the
	// target. Set on goal runs when the sample recorded failures; otherwise it
	// equals TPS and is omitted.
	AttemptedTPS           float64 `json:"attempted_tps,omitempty"`
	ThroughputGapPct       float64 `json:"throughput_gap_pct,omitempty"`
	ThroughputTargetMissed bool    `json:"throughput_target_missed,omitempty"`
	// goalPlaceholder marks metrics the goal layer added for a group the
	// sample did not report, so goal sizing does not read them as measured.
	goalPlaceholder bool
	// CompletedIterations is the group's iterations completed so far in the
	// run (a running total); nil when a source does not count them, as a
	// generator that predates it does not.
	CompletedIterations *int64 `json:"completed_iterations,omitempty"`
	// CapWaitingVUsers is the mean number of the group's VUsers that waited
	// on its throughput cap over the sample's window (summed across
	// generators); nil when the group has no cap or a source does not report
	// it. VUsers waiting on the cap are spare: goal sizing does not count
	// them as delivering.
	CapWaitingVUsers    *float64 `json:"cap_waiting_vusers,omitempty"`
	capAllShardsWaiting *bool    `json:"-"`
	GoalWindowTPS       float64  `json:"goal_window_tps,omitempty"`        // goal run: TPS over goalThroughputWindow
	GoalWindowTargetTPS float64  `json:"goal_window_target_tps,omitempty"` // the targets in force over that window, averaged
	GoalGapPct          *float64 `json:"goal_gap_pct,omitempty"`           // signed: + under target, - over
	// NotTimed and NotTimedErrors are as on LiveMetrics, for this group.
	NotTimed       int64   `json:"not_timed,omitempty"`
	NotTimedErrors int64   `json:"not_timed_errors,omitempty"`
	AvgResponseMs  float64 `json:"avg_response_ms"`
	P50Ms          float64 `json:"p50_ms"`
	P90Ms          float64 `json:"p90_ms"`
	P95Ms          float64 `json:"p95_ms,omitempty"`
	P99Ms          float64 `json:"p99_ms"`
	// PercentileQuality has the same provenance vocabulary as an archived
	// interval summary. It is normally omitted from live metrics and populated
	// when distributed archive finalization must distinguish a source-generator
	// quantile from an exact raw-event recomputation or an unavailable fleet
	// distribution.
	PercentileQuality string                  `json:"percentile_quality,omitempty"`
	DurationDigest    *engine.TDigestSnapshot `json:"-"`
	// DurationSketch is the mergeable distribution behind the percentiles.
	DurationSketch *engine.DurationSketchSnapshot `json:"-"`
}

type StoredScript struct {
	ContentRevision     string                     `json:"content_revision,omitempty"`
	AuthoringProjection *ScriptAuthoringProjection `json:"authoring_projection,omitempty"`
	ArchivedAt          *time.Time                 `json:"archived_at,omitempty"`
	Activity            *ObjectActivitySummary     `json:"activity,omitempty"`
	LibraryAssignment   *storage.LibraryAssignment `json:"library_assignment,omitempty"`
	ID                  string                     `json:"id"`
	RefKey              string                     `json:"ref_key,omitempty"`
	Name                string                     `json:"name"`
	Protocol            string                     `json:"protocol"`
	Version             string                     `json:"version"`
	ProjectID           string                     `json:"project_id,omitempty"`
	FolderID            *string                    `json:"folder_id,omitempty"`
	CreatedAt           time.Time                  `json:"created_at"`
	ScenarioCount       int                        `json:"scenario_count,omitempty"`
	AssociatedScenarios []ScenarioRef              `json:"associated_scenarios,omitempty"`
	AssociatedReleases  []ReleaseRef               `json:"associated_releases,omitempty"`
	ScenarioRunReleases []ReleaseRef               `json:"scenario_run_releases,omitempty"`
	LastRunAt           *time.Time                 `json:"last_run_at,omitempty"`
	AuthoringHealth     *AuthoringHealth           `json:"authoring_health,omitempty"`
	Script              *dsl.Script                `json:"script"`
}

type StoredScenario struct {
	ArchivedAt        *time.Time                   `json:"archived_at,omitempty"`
	Activity          *ObjectActivitySummary       `json:"activity,omitempty"`
	TerminationMode   string                       `json:"termination_mode,omitempty"`
	LibraryAssignment *storage.LibraryAssignment   `json:"library_assignment,omitempty"`
	ID                string                       `json:"id"`
	RefKey            string                       `json:"ref_key,omitempty"`
	Name              string                       `json:"name"`
	WorkloadShapeID   string                       `json:"workload_shape_id,omitempty"`
	ProjectID         string                       `json:"project_id,omitempty"`
	Duration          string                       `json:"duration"`
	StartDelay        string                       `json:"start_delay,omitempty"`
	ScenarioMode      string                       `json:"scenario_mode,omitempty"`
	ScriptShakeout    bool                         `json:"script_shakeout,omitempty"`
	ResourceBaseline  bool                         `json:"resource_baseline,omitempty"`
	Assignment        *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	GoalConfig        *GoalConfig                  `json:"goal_config,omitempty"`
	TrafficProfile    *TrafficProfile              `json:"traffic_profile,omitempty"`
	RuntimeSettings   *RuntimeSettingsOverride     `json:"runtime_settings,omitempty"`
	// JointEvidence is the joint evidence v4 projection every run created
	// from this scenario captures, unless the run's request names another.
	JointEvidence *engine.JointProjection `json:"joint_evidence,omitempty"`
	// TelemetryAcceptancePolicyID names the project telemetry acceptance
	// policy every run created from this scenario is judged by, unless the
	// run's request names another; empty uses the project's default.
	TelemetryAcceptancePolicyID string `json:"telemetry_acceptance_policy_id,omitempty"`
	// TelemetryBudgetPolicyID names the project telemetry budget policy that
	// sets the live budgets of every run created from this scenario, unless
	// the run's request names another; empty uses the system threshold
	// settings.
	TelemetryBudgetPolicyID string                      `json:"telemetry_budget_policy_id,omitempty"`
	Scripts                 []ScenarioScriptRef         `json:"scripts"`
	Schedules               []*storage.ScenarioSchedule `json:"schedules,omitempty"`
	// DataPools holds leftover binding rows for internal reloads only.
	// Scenario data bindings are retired, so the field is never serialized.
	DataPools          []storage.ScenarioDataPoolBinding `json:"-"`
	CreatedAt          time.Time                         `json:"created_at"`
	UpdatedAt          time.Time                         `json:"updated_at"`
	ScriptCount        int                               `json:"script_count"`
	ResultCount        int                               `json:"result_count,omitempty"`
	AssociatedReleases []ReleaseRef                      `json:"associated_releases,omitempty"`
	LastRunTestID      string                            `json:"last_run_test_id,omitempty"`
	LastRunAt          *time.Time                        `json:"last_run_at,omitempty"`
	LastRunEndedAt     *time.Time                        `json:"last_run_ended_at,omitempty"`
	// ContentRevision and AuthoringProjection are set on create and save
	// responses from the snapshot read in the write transaction, and on an
	// idempotent create replay only when the durable snapshot is the state in
	// the body (equal updated_at).
	ContentRevision     string                       `json:"content_revision,omitempty"`
	AuthoringProjection *ScenarioAuthoringProjection `json:"authoring_projection,omitempty"`
	InputWarnings       []EffectiveInputsIssue       `json:"input_warnings,omitempty"`
	// RuntimeSettingsIssues lists the stored runtime settings rows of this
	// scenario this controller cannot use: a row it cannot decode, or
	// override_fields naming a path it does not know (written by a newer
	// build, or a field a later release renamed). The scenario still loads,
	// but it cannot run until its runtime settings are saved again.
	RuntimeSettingsIssues []string `json:"runtime_settings_issues,omitempty" openapi:"readonly"`
	// IgnoredRuntimeFields is set only on a create or save response: the
	// paths of values the request's partial runtime rows held that their
	// override_fields do not list (those values were not stored), and of
	// author-only values a row sets or names
	// (appium.evidence.keep_pixels_after_sensitive_input), which are stored
	// but never applied.
	IgnoredRuntimeFields []string `json:"ignored_runtime_fields,omitempty" openapi:"readonly"`
	// unreadableRuntimeSettings is the root row as stored when this build
	// cannot use it (RuntimeSettingsIssues: it could not be decoded, or it
	// names an override path this build does not know), kept so a rewrite of
	// the scenario for another reason stores it again unchanged.
	unreadableRuntimeSettings json.RawMessage
}

type ScenarioScriptRef struct {
	Order                        int                          `json:"order"`
	Name                         string                       `json:"name,omitempty"`
	ScriptID                     string                       `json:"script_id"`
	ScriptName                   string                       `json:"script_name,omitempty"`
	Protocol                     string                       `json:"protocol,omitempty"`
	Role                         string                       `json:"role,omitempty"`
	VUsers                       int                          `json:"vusers"`
	RampUp                       string                       `json:"ramp_up,omitempty"`
	RampDown                     string                       `json:"ramp_down,omitempty"`
	StartOffset                  string                       `json:"start_offset,omitempty"`
	Stages                       []storage.LoadStage          `json:"stages,omitempty"`
	Iterations                   *int                         `json:"iterations,omitempty"`
	Initialization               string                       `json:"initialization,omitempty"`
	RuntimeSettings              *RuntimeSettingsOverride     `json:"runtime_settings,omitempty"`
	Assignment                   *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	TransactionResponseTimeSLAMs *float64                     `json:"transaction_response_time_sla_ms,omitempty"`
	// scenarioTransactionResponseTimeSLAMs carries the enclosing test or scenario
	// goal_config.transaction_response_time_sla_ms into group compilation.
	scenarioTransactionResponseTimeSLAMs *float64
	ParameterOverrides                   map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
	// unreadableRuntimeSettings is the group row as stored when this build
	// cannot use it (see StoredScenario.unreadableRuntimeSettings).
	unreadableRuntimeSettings json.RawMessage
}

const (
	generatorAssignmentModeInherit          = "inherit"
	generatorAssignmentModeAuto             = "auto"
	generatorAssignmentModeSpecificHosts    = "specific_hosts"
	generatorAssignmentModeRegionWeighted   = "region_weighted"
	generatorAssignmentModeLoadZoneWeighted = "load_zone_weighted"
	generatorShardStrategyCapacityWeighted  = "capacity_weighted"
	maxManagedTestHistory                   = 3600
	maxManagedTestHistoryBytes              = 64 << 20
	telemetryDiagnosticSampleInterval       = 5 * time.Second
	// thresholdAlertRenotifyInterval bounds threshold-alert webhook re-fires: a
	// metric oscillating around its threshold re-notifies at most this often.
	thresholdAlertRenotifyInterval       = 5 * time.Minute
	telemetrySustainedBreachWindow       = 15 * time.Second
	maxTelemetryDiagnosticSamples        = 3
	maxLiveErrorEvidencePerRun           = 256
	maxLiveErrorEvidencePerSignature     = 50
	defaultLiveErrorEvidenceLimit        = 20
	maxLiveErrorEvidenceLimit            = 100
	maxLiveErrorPatternsPerRun           = 256
	slowTransactionDiagnosticThresholdMs = 1000.0
	jmsBrokerPressureMinLagMs            = 200.0
	jmsBrokerPressureLagMultiplier       = 2.0
	jmsBrokerPressureSendRecvRatio       = 1.5
	// eventHubsPartitionSkewWarnPct flags a producer transaction whose per-partition
	// produce volume has a coefficient of variation at/above this percent — a hot
	// partition that will throttle before the namespace aggregate does.
	eventHubsPartitionSkewWarnPct = 50.0
	latencyStabilityWindowSize    = 12
	latencyRouteCacheTTL          = 5 * time.Minute
)

type latencyProbeSample struct {
	totalMs   float64
	success   bool
	timestamp time.Time
}

type latencyRouteCacheEntry struct {
	hops      int
	status    string
	checkedAt time.Time
}

type GeneratorAssignmentSettings struct {
	// RecoverySpareVUsers opts into single-worker spare admission. It is a quota
	// envelope for dedicated idle spare pods, not additional executable VUsers.
	RecoverySpareVUsers int `json:"recovery_spare_vusers,omitempty"`

	SourceAffinity  string                      `json:"source_affinity,omitempty"` // single_generator: preserved source-engine requirement; execution currently gated.
	SharingMode     string                      `json:"sharing_mode,omitempty"`
	Mode            string                      `json:"mode,omitempty"`
	SelectedTargets []string                    `json:"selected_targets,omitempty"`
	RegionWeights   map[string]int              `json:"region_weights,omitempty"`
	LoadZoneWeights map[string]int              `json:"load_zone_weights,omitempty"`
	ShardStrategy   string                      `json:"shard_strategy,omitempty"`
	RequiredLabels  map[string]string           `json:"required_labels,omitempty"`
	JavaHost        *JavaHostAssignmentSettings `json:"java_host,omitempty"`
	// TolerateGeneratorLoss allows the controller to keep a distributed run alive
	// when one generator disappears by resharding safe stateless groups onto
	// surviving generators. Strict failure remains the default.
	TolerateGeneratorLoss bool `json:"tolerate_generator_loss,omitempty"`
	// PoolID restricts a run to the generators in a managed fleet pool. It is
	// resolved to the pool's member targets at create time (as specific_hosts),
	// then enforced leniently at placement (offline members are skipped).
	// Supported only on the TEST-level assignment; a pool_id on a group-level
	// assignment is rejected (it would never be resolved — see
	// normalizeGroupGeneratorAssignmentSettings).
	PoolID string `json:"pool_id,omitempty"`
	// FailoverPolicy selects what happens to this run if the HA execution leader
	// is lost mid-run: "fail" (default; the successor marks it FAILED) or
	// "continue" (the successor adopts the running generators). It is
	// test-scoped and only takes effect for distributed runs on an HA
	// controller with a configured key wrapper; see
	// docs/HA_RUN_CONTINUITY_PLAN.md.
	FailoverPolicy string `json:"failover_policy,omitempty"`
}

// fleetMembershipReader resolves a fleet pool's member generator targets (the
// store satisfies it). Used to make generator assignment pool-aware.
type fleetMembershipReader interface {
	GetFleetPool(id string) (*storage.FleetPool, error)
	ListFleetPools(limit int, offset int) ([]*storage.FleetPool, error)
	ListFleetPoolMembers(poolID string) ([]*storage.FleetPoolMember, error)
	ListGeneratorMetadata(limit int, offset int) ([]*storage.GeneratorMetadata, error)
}

type ScenarioFootprint struct {
	TotalVUsers      int     `json:"total_vusers"`
	Duration         string  `json:"duration"`
	ComplexityScore  float64 `json:"complexity_score"`
	EstimatedCPU     float64 `json:"estimated_cpu_cores"`
	EstimatedMemory  float64 `json:"estimated_memory_mb"`
	EstimatedNetwork float64 `json:"estimated_network_mbps"`
}

type AssignmentRecommendation struct {
	Mode               string              `json:"mode"`
	AvailableTargets   []string            `json:"available_targets,omitempty"`
	AvailableRegions   []string            `json:"available_regions,omitempty"`
	AvailableLabels    map[string][]string `json:"available_labels,omitempty"`
	RecommendedTargets []string            `json:"recommended_targets,omitempty"`
	Summary            string              `json:"summary,omitempty"`
	Warnings           []string            `json:"warnings,omitempty"`
}

type ReleaseRef struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ApplicationID string `json:"application_id"`
}

type ScenarioRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type archiveRecorder interface {
	engine.ResultSink
	RecordResourceSample(timestamp time.Time, activeVUsers int64, resources *engine.SystemResources) error
	RecordIntervalSummary(live *LiveMetrics) error
	Finalize(status string, completedAt time.Time, errStr string, slaEvaluated bool, slaBreached bool, slaDetails []string) (*storage.RunArchiveRecord, error)
}

type runArtifacts struct {
	runner                   *TestRunner
	test                     *ManagedTest
	recorder                 archiveRecorder
	saveRecord               func(record *storage.RunArchiveRecord) error
	externalMetrics          *externalMetricCollector
	monitorMu                sync.Mutex
	monitorStarted           bool
	monitorStopped           bool
	monitorCancel            context.CancelFunc
	monitorWorkers           sync.WaitGroup
	monitorHTTPClient        *http.Client // Optional fixture client; production uses the restricted client.
	elkPollMu                sync.Mutex
	elkMu                    sync.Mutex
	elkLastPoll              time.Time
	elkStatus                *ELKCaptureStatus
	elkSampleIDs             map[string]struct{}
	elkLookups               exemplarLookupSet // guarded by elkMu
	elkTraceIDs              map[string]struct{}
	elasticTraceEnabled      bool
	elasticTraceLimitReached bool
	elkSamples               []ELKLogSample
	dynatracePollMu          sync.Mutex
	dynatraceMu              sync.Mutex
	dynatraceLastPoll        time.Time
	dynatraceStatus          *DynatraceCaptureStatus
	dynatraceEvidenceIDs     map[string]struct{}
	dynatraceLookups         exemplarLookupSet // legacy capture polls; guarded by dynatraceMu
	nativeTraceLookups       exemplarLookupSet // native trace proof; guarded by dynatraceMu
	nativeTraceStored        map[string]bool   // guarded by dynatraceMu
	nativeDynatrace          atomic.Bool
	nativeTraceChecked       bool // guarded by monitorMu
	dynatraceLogs            []DynatraceLogSample
	dynatraceProblems        []DynatraceProblemSummary
	slaEvaluated             bool
	slaBreached              bool
	slaDetails               []string
	// Provider lookup outcomes for distributed archives; local runs also
	// stream them through the archive writer.
	lookupMu                 sync.Mutex
	providerLookups          []ProviderLookupRecord
	providerLookupsTruncated bool
}

// TestRunnerOption customizes a TestRunner at construction. Options are applied
// before stored state is loaded so they can influence boot reconciliation (e.g.
// suppressing it on a non-leader replica under HA leader election).
type TestRunnerOption func(*TestRunner)

// WithExecutionLeadership attaches an HA execution-leader coordinator. When the
// replica is not (yet) the leader, boot reconciliation and all execution
// mutations are suppressed until leadership is acquired.
func WithExecutionLeadership(leadership *executionLeadership) TestRunnerOption {
	return func(tr *TestRunner) {
		tr.leadership = leadership
		tr.durableExecutionFence = leadership != nil && sameStoreInstance(leadership.store, tr.testStore)
		if distributed, ok := tr.execution.(*distributedExecutionBackend); ok && distributed != nil {
			distributed.executionSlot = tr.runnerExecutionSlot
		}
	}
}

// WithExecutionBackend installs the execution backend before persisted state is
// loaded and reconciled. Pending tests bind their backend when promoted.
func WithExecutionBackend(backend testExecutionBackend) TestRunnerOption {
	return func(tr *TestRunner) {
		if backend != nil {
			tr.execution = backend
			if distributed, ok := backend.(*distributedExecutionBackend); ok && distributed != nil {
				distributed.executionSlot = tr.runnerExecutionSlot
			}
		}
	}
}

// WithScaleOut configures horizontal scale-out mode and slot limit on the
// TestRunner before startup initialization reads durable state.
func WithScaleOut(enabled bool, maxSlots int) TestRunnerOption {
	return func(tr *TestRunner) {
		tr.scaleOutEnabled = enabled
		tr.scaleOutMaxSlots = maxSlots
	}
}

func (tr *TestRunner) effectiveScaleOutMaxSlots() int {
	if tr == nil || !tr.scaleOutEnabled {
		return 1
	}
	deployedCap := tr.scaleOutMaxSlots
	if deployedCap > 64 {
		deployedCap = 64
	}
	if configured := tr.GetSystemSettings().ControllerScaling.MaxSlots; configured >= 1 {
		if configured > 64 {
			configured = 64
		}
		if deployedCap >= 1 && configured > deployedCap {
			return deployedCap
		}
		return configured
	}
	if deployedCap >= 1 {
		return deployedCap
	}
	return 8
}

func WithProjectSecretStore(store secretstore.Store) TestRunnerOption {
	return func(tr *TestRunner) {
		tr.projectSecretStore = store
	}
}

func WithApplicationSecretStore(store secretstore.Store) TestRunnerOption {
	return func(tr *TestRunner) { tr.applicationSecretStore = store }
}

func withSecretReferenceMutationCoordinator(coordinator *projectMutationCoordinator) TestRunnerOption {
	return func(tr *TestRunner) {
		if coordinator != nil {
			tr.secretReferenceMutations = coordinator
		}
	}
}

func (tr *TestRunner) secretResolverForProject(projectID string) engine.SecretResolver {
	return tr.secretResolverForLayers(projectID, "")
}

// secretResolverForLayers resolves a script's secret keys against the
// application's secrets (when applicationID is set) ahead of the project's,
// then the read-only environment/Key Vault namespace for secret values.
// Bound value keys (NAME:field) come only from the row that answers NAME, so
// an application override without the field never reads the project's.
func (tr *TestRunner) secretResolverForLayers(projectID, applicationID string) engine.SecretResolver {
	var projectStore, applicationStore secretstore.Store
	if tr != nil {
		projectStore, applicationStore = tr.projectSecretStore, tr.applicationSecretStore
	}
	layers := make([]secretstore.ResolverLayer, 0, 2)
	if applicationID != "" && applicationStore != nil {
		layers = append(layers, secretstore.ResolverLayer{Store: applicationStore, ScopeID: storage.ApplicationSecretScopeID(applicationID)})
	}
	if projectStore != nil {
		layers = append(layers, secretstore.ResolverLayer{Store: projectStore, ScopeID: projectID})
	}
	options := secretstore.ScopedResolverOptions{Fallback: engine.NewProjectSecretResolver(projectID)}
	if secretBindingEnforcementDisabled() {
		// Explicitly opted-in development mode keeps secret placeholders runnable
		// without governed project secret setup. A configured secret always wins,
		// and ONLY a genuine miss falls back to the placeholder: the scoped
		// resolver reports a provider error (timeout, 5xx, throttling) as a
		// failed read, never as a miss, so a fake credential is never cached
		// over a real configured secret during a transient failure.
		options.OnMiss = func(key string) (string, bool) {
			placeholder := "apexload-dev-secret"
			if _, field, bound, err := engine.ParseSecretReferenceKey(key); err == nil && bound {
				placeholder = "apexload-dev-" + field
			}
			slog.Warn("substituting placeholder for unconfigured project secret",
				"secret", key, "project_id", projectID, "env", devFakeSecretsEnv)
			return placeholder, true
		}
	}
	if len(layers) == 0 && options.OnMiss == nil {
		return engine.CacheSecretResolverForRun(options.Fallback)
	}
	return engine.CacheSecretResolverForRun(secretstore.NewScopedResolver(layers, options))
}

// scriptSecretBinding is where a script's secret references resolve: its
// project's secrets, with an application's secrets ahead of them, or nothing
// at all when the application is refused (it belongs to another project, no
// longer exists or cannot be read) or the assignment cannot be read. Err
// holds a failed read, which resolves nothing too.
type scriptSecretBinding struct {
	ProjectID     string
	ApplicationID string
	Refused       bool
	Err           error
}

// A run binds the application selected for that run. Script-only operations
// use the library assignment instead, allowing one shared application binding
// to serve every script in that application.
func (tr *TestRunner) secretBindingForScope(projectID, applicationID string) scriptSecretBinding {
	binding := scriptSecretBinding{ProjectID: projectID}
	applicationID = strings.TrimSpace(applicationID)
	if applicationID == "" || tr == nil || tr.applicationSecretStore == nil {
		return binding
	}
	if tr.applicationStore != nil {
		app, err := tr.applicationStore.GetApplication(applicationID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			binding.Refused, binding.Err = true, err
			return binding
		}
		if err != nil || app == nil || normalizeProjectID(app.ProjectID) != normalizeProjectID(projectID) {
			binding.Refused = true
			return binding
		}
	}
	binding.ApplicationID = applicationID
	return binding
}

func (tr *TestRunner) secretBindingForScript(script *dsl.Script) scriptSecretBinding {
	if script == nil {
		return scriptSecretBinding{}
	}
	if tr != nil && tr.libraryAssignmentStore != nil && strings.TrimSpace(script.ID) != "" {
		assignments, err := tr.libraryAssignmentStore.ListLibraryAssignments("script", []string{script.ID})
		if err != nil {
			return scriptSecretBinding{ProjectID: script.ProjectID, Refused: true, Err: err}
		}
		if assignment := assignments[script.ID]; assignment != nil && assignment.Application != nil {
			return tr.secretBindingForScope(script.ProjectID, assignment.Application.ID)
		}
	}
	return scriptSecretBinding{ProjectID: script.ProjectID}
}

func (tr *TestRunner) secretResolverForScope(projectID, applicationID string) engine.SecretResolver {
	return tr.secretResolverForBinding(tr.secretBindingForScope(projectID, applicationID))
}

func (tr *TestRunner) secretResolverForScript(script *dsl.Script) engine.SecretResolver {
	return tr.secretResolverForBinding(tr.secretBindingForScript(script))
}

func (tr *TestRunner) secretResolverForBinding(binding scriptSecretBinding) engine.SecretResolver {
	if binding.Refused {
		return engine.SecretResolverFunc(func(string) (string, bool) { return "", false })
	}
	return tr.secretResolverForLayers(binding.ProjectID, binding.ApplicationID)
}

func NewTestRunner(maxTests int, hub *Hub, store storage.Store, opts ...TestRunnerOption) *TestRunner {
	tr := &TestRunner{
		tests:                        make(map[string]*ManagedTest),
		scripts:                      make(map[string]*StoredScript),
		privateCISnapshots:           make(map[string]int),
		scenarios:                    make(map[string]*StoredScenario),
		archives:                     make(map[string]*storage.RunArchiveRecord),
		deletingProjects:             make(map[string]struct{}),
		projectDeletionUnlock:        make(map[string]func()),
		secretReferenceMutations:     &projectMutationCoordinator{},
		shutdownCh:                   make(chan struct{}),
		hub:                          hub,
		maxTests:                     maxTests,
		defaultMaxTests:              maxTests,
		scriptStore:                  store,
		testStore:                    store,
		scenarioStore:                store,
		dataPoolStore:                store,
		projectStore:                 store,
		releaseStore:                 store,
		historyStore:                 store,
		storedHistoryCache:           newStoredTestHistoryCache(),
		prunedHistory:                &prunedHistoryCache{},
		archiveStore:                 store,
		testNotesStore:               store,
		auditStore:                   store,
		settingsStore:                store,
		usageStore:                   store,
		objectRepoStore:              store,
		reservationStore:             store,
		execPlanRunStore:             store,
		execPlanScheduleStore:        store,
		seqPlanRuns:                  make(map[string]*seqPlanRunState),
		seqPlanByTest:                make(map[string]string),
		seqPlanRetrying:              make(map[string]struct{}),
		ciRecoveryRetrying:           make(map[string]queuedCIRecoveryRetryState),
		ciRecoveryRetryWake:          make(chan struct{}, 1),
		scaleQuotaLocks:              make(map[string]*scaleQuotaLockGate),
		dynatraceOAuthTokens:         make(map[string]dynatraceOAuthToken),
		scriptShakeoutFingerprintKey: newScriptShakeoutFingerprintKey(),
		terminalRetrying:             make(map[string]struct{}),
		pendingQuotaReleases:         make(map[string]pendingQuotaReleaseRetry),
		quotaRaiseSeq:                make(map[string]uint64),
		quotaKnownUpdatedAtUnixNano:  make(map[string]int64),
		stopTeardownRetries:          make(map[string]stopTeardownRetryIntent),
		fleetStore:                   store,
		execution:                    localExecutionBackend{},
		notifier:                     newNotificationDispatcher(nil),
		routeCache:                   make(map[string]latencyRouteCacheEntry),
		latencyRouteProbeSlots:       make(chan struct{}, maxConcurrentRouteProbes),
	}
	if assignments, ok := store.(storage.LibraryAssignmentStore); ok {
		tr.libraryAssignmentStore = assignments
	}
	if applications, ok := store.(applicationPersistence); ok {
		tr.applicationStore = applications
	}
	if journal, ok := store.(storage.ThresholdIncidentStore); ok {
		tr.thresholdJournal = &thresholdJournalWriter{store: journal}
	}
	if elkStore, ok := any(store).(storage.ELKConnectionStore); ok {
		tr.elkStore = elkStore
	}
	if dynatraceStore, ok := any(store).(storage.DynatraceConnectionStore); ok {
		tr.dynatraceStore = dynatraceStore
	}
	if githubStore, ok := store.(storage.GitHubEnterpriseStore); ok {
		tr.githubCheckStore = githubStore
	}
	if revisionStore, ok := any(store).(startAdmissionRevisionPersistence); ok {
		tr.startAdmissionRevisionStore = revisionStore
	}
	for _, opt := range opts {
		if opt != nil {
			opt(tr)
		}
	}
	if attemptStore, ok := any(store).(storage.RuntimeSecretProvisioningAttemptStore); ok {
		tr.secretAttemptStore = attemptStore
	}
	if tr.runnerExecutionSlot() == 0 && (!tr.durableExecutionFence || tr.holdsExecutionLeadership()) {
		if err := tr.repairCapacityReservationBindings(); err != nil {
			slog.Warn("capacity timeslot binding repair failed during startup", "error", err)
		}
	}
	tr.loadSystemSettings(maxTests)
	tr.loadStoredScripts()
	tr.loadStoredScenarios()
	if tr.runnerExecutionSlot() == 0 {
		tr.scheduleRuntimeOverrideSecretAttemptReconciliation()
	}
	tr.loadStoredTests()
	tr.initRefKeys()
	if tr.runnerExecutionSlot() == 0 && tr.holdsExecutionLeadership() {
		if err := tr.cleanupLeakedCIScriptSnapshots(); err != nil {
			slog.Warn("leaked CI script snapshot cleanup failed during startup", "error", err)
		}
		if err := tr.recoverQueuedCIRuns(); err != nil && !errors.Is(err, errNotExecutionLeader) {
			slog.Warn("queued CI run recovery failed during startup", "error", err)
		}
		tr.ReconcilePendingTests()
	}
	tr.mu.Lock()
	tr.resetSchedulerReadinessLocked(time.Now().UTC())
	tr.mu.Unlock()

	return tr
}

func newScriptShakeoutFingerprintKey() [32]byte {
	var key [32]byte
	if _, err := cryptorand.Read(key[:]); err != nil {
		// Without an unpredictable process key, hashing exact executable inputs
		// could expose low-entropy embedded credentials to offline guessing.
		panic("generate script shakeout fingerprint key: " + err.Error())
	}
	return key
}

func (tr *TestRunner) setExecutionBackend(backend testExecutionBackend) {
	if backend == nil {
		backend = localExecutionBackend{}
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if distributed, ok := backend.(*distributedExecutionBackend); ok && distributed != nil {
		distributed.executionSlot = tr.runnerExecutionSlot
	}
	tr.execution = backend
	tr.publishRuntimeReadinessLocked(time.Now().UTC())
}

func (tr *TestRunner) setLiveStateStore(store LiveStateStore) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.liveState = store
}

func (tr *TestRunner) getExecutionBackend() testExecutionBackend {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return tr.execution
}

func (tr *TestRunner) activeMetricStreamCount() int {
	if tr == nil {
		return 0
	}
	if provider, ok := tr.getExecutionBackend().(interface{ ActiveMetricStreamCount() int64 }); ok {
		if count := provider.ActiveMetricStreamCount(); count > 0 {
			return int(count)
		}
	}
	return 0
}

// errNotExecutionLeader is returned by execution-mutating runner methods when
// this replica does not hold the HA execution lease. Handlers translate it into
// an HTTP 503 so clients retry against the active leader.
var errNotExecutionLeader = errors.New("controller is not the active execution leader")

// errWrongExecutionSlot is returned when a controller holding slot S receives
// a mutation or active-run control for a test assigned to another slot.
var errWrongExecutionSlot = errors.New("test belongs to another controller execution slot")

// errPrimarySlotRequired is returned when a global or slot-0-only operation
// reaches a non-primary worker slot controller.
var errPrimarySlotRequired = errors.New("this operation requires primary controller slot 0")

type executionLeaseTermContextKey struct{}

func executionLeaseTermFromContext(ctx context.Context) (executionLeaseTerm, bool) {
	if ctx == nil {
		return executionLeaseTerm{}, false
	}
	term, ok := ctx.Value(executionLeaseTermContextKey{}).(executionLeaseTerm)
	return term, ok && term.valid()
}

// isExecutionLeader reports whether this replica may mutate live test-execution
// state. With no leadership coordinator (single-node / tests) it is always true.
func (tr *TestRunner) isExecutionLeader() bool {
	if tr == nil {
		return true
	}
	if tr.leadership == nil {
		return true
	}
	return tr.leadership.IsAdmitted()
}

// isPrimaryExecutionLeader reports whether this replica holds execution
// leadership for primary slot 0.
func (tr *TestRunner) isPrimaryExecutionLeader() bool {
	return tr.isExecutionLeader() && tr.runnerExecutionSlot() == 0
}

// ownsExecutionSlot reports whether this replica holds the execution lease for
// slot (including acquire-time recovery before admission opens). With no
// leadership coordinator (single-node / tests), slot 0 is owned.
func (tr *TestRunner) ownsExecutionSlot(slot int) bool {
	if tr == nil || tr.leadership == nil {
		return slot == 0
	}
	return tr.holdsExecutionLeadership() && tr.runnerExecutionSlot() == slot
}

// isAdmittedOwnerOfSlot reports whether this replica is the admitted execution
// leader for slot. With no leadership coordinator, slot 0 is owned.
func (tr *TestRunner) isAdmittedOwnerOfSlot(slot int) bool {
	if tr == nil || tr.leadership == nil {
		return slot == 0
	}
	return tr.isExecutionLeader() && tr.runnerExecutionSlot() == slot
}

// holdsExecutionLeadership reports whether this replica owns the current lease,
// including the acquire-time recovery window before public mutation admission
// opens. Recovery code must use this predicate; request paths must continue to
// use isExecutionLeader so they remain closed until recovery succeeds.
func (tr *TestRunner) holdsExecutionLeadership() bool {
	if tr == nil || tr.leadership == nil {
		return true
	}
	return tr.leadership.IsLeader()
}

func (tr *TestRunner) executionLeaseName() string {
	if tr != nil && tr.leadership != nil {
		return tr.leadership.effectiveLeaseName()
	}
	return executionLeaseName
}

func (tr *TestRunner) runnerExecutionSlot() int {
	if tr != nil && tr.leadership != nil {
		return tr.leadership.slot()
	}
	return 0
}

func (tr *TestRunner) runnerArchiveRoot() string {
	return resolveSlottedArchiveRoot(tr.runnerExecutionSlot())
}

// executionOperationContext combines caller cancellation with the current
// leadership epoch and its immutable durable lease term. Single-controller
// deployments retain ordinary caller cancellation semantics.
func (tr *TestRunner) executionOperationContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if tr == nil || tr.leadership == nil {
		return context.WithCancel(parent)
	}
	return tr.leadership.operationContext(parent)
}

func (tr *TestRunner) currentExecutionFenceToken() string {
	if tr == nil || !tr.durableExecutionFence || tr.leadership == nil {
		return ""
	}
	return tr.leadership.executionFenceToken()
}

func normalizeTestPlacementState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "bound_idle":
		return "bound_idle"
	case "granted":
		return "granted"
	case "in_window":
		return "in_window"
	case "completed":
		return "completed"
	default:
		return "unbound"
	}
}

func effectivePlacementState(placementState, status string, executionSlot int) string {
	if runcontract.LoadGeneratingRunStatuses.Contains(status) {
		return "in_window"
	}
	if strings.TrimSpace(placementState) != "" {
		norm := normalizeTestPlacementState(placementState)
		if norm == "unbound" && isTerminalTestStatus(status) {
			return "completed"
		}
		if norm == "unbound" && executionSlot != 0 {
			return "bound_idle"
		}
		return norm
	}
	if isTerminalTestStatus(status) {
		return "completed"
	}
	if executionSlot != 0 {
		return "bound_idle"
	}
	return "unbound"
}

func (tr *TestRunner) durableExecutionLeaseStillHeld(leaseName, expectedOwnerID string) bool {
	if tr == nil || !tr.holdsExecutionLeadership() {
		return false
	}
	expectedOwnerID = strings.TrimSpace(expectedOwnerID)
	leaseName = strings.TrimSpace(leaseName)
	if expectedOwnerID == "" || leaseName == "" {
		return false
	}
	type schedulerLeaseStateReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	type schedulerLeaseReader interface {
		GetSchedulerLease(name string) (*storage.SchedulerLease, error)
	}
	if tr.leadership != nil {
		if stateReader, ok := tr.leadership.store.(schedulerLeaseStateReader); ok && stateReader != nil {
			state, found, err := stateReader.SchedulerLeaseStateContext(context.Background(), leaseName)
			if err != nil || !found {
				return false
			}
			return strings.TrimSpace(state.OwnerID) == expectedOwnerID && !state.Expired
		}
	}
	if stateReader, ok := tr.testStore.(schedulerLeaseStateReader); ok && stateReader != nil {
		state, found, err := stateReader.SchedulerLeaseStateContext(context.Background(), leaseName)
		if err != nil || !found {
			return false
		}
		return strings.TrimSpace(state.OwnerID) == expectedOwnerID && !state.Expired
	}
	var reader schedulerLeaseReader
	if tr.leadership != nil {
		reader, _ = tr.leadership.store.(schedulerLeaseReader)
	}
	if reader == nil {
		reader, _ = tr.testStore.(schedulerLeaseReader)
	}
	if reader == nil {
		return true
	}
	lease, err := reader.GetSchedulerLease(leaseName)
	if err != nil || lease == nil {
		return false
	}
	return strings.TrimSpace(lease.OwnerID) == expectedOwnerID && lease.ExpiresAt.After(time.Now().UTC())
}

func effectiveRemoteWorkerExecutionGeneration(test *ManagedTest) uint64 {
	if test == nil {
		return 0
	}
	if test.durableExecutionGeneration > 0 {
		return test.durableExecutionGeneration
	}
	return test.executionGeneration
}

func (tr *TestRunner) canPrimaryReclaimOrphanedWorkerPreExecutionLocked(test *ManagedTest) bool {
	if tr == nil || !tr.scaleOutEnabled || tr.runnerExecutionSlot() != 0 || test == nil {
		return false
	}
	if test.executionSlot < 1 || managedTestEffectivePlacementState(test) != "in_window" {
		return false
	}
	if test.StartedAt != nil || test.cancel != nil || test.executionCtx != nil {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(test.Status))
	return status == "SHAKEOUT" || status == "INITIALIZING"
}

func effectiveOwnerSlotForPlacement(placementState, status string, executionSlot int) int {
	if effectivePlacementState(placementState, status, executionSlot) == "in_window" {
		return executionSlot
	}
	return 0
}

func managedTestEffectivePlacementState(test *ManagedTest) string {
	if test == nil {
		return "unbound"
	}
	return effectivePlacementState(test.placementState, test.Status, test.executionSlot)
}

func recordEffectivePlacementState(record *storage.TestRecord) string {
	if record == nil {
		return "unbound"
	}
	return effectivePlacementState(record.PlacementState, record.Status, record.ExecutionSlot)
}

func managedTestEffectiveOwnerSlot(test *ManagedTest) int {
	if test == nil {
		return 0
	}
	return effectiveOwnerSlotForPlacement(test.placementState, test.Status, test.executionSlot)
}

func recordEffectiveOwnerSlot(record *storage.TestRecord) int {
	if record == nil {
		return 0
	}
	return effectiveOwnerSlotForPlacement(record.PlacementState, record.Status, record.ExecutionSlot)
}

func managedTestExclusivelyOwnedBySlot(test *ManagedTest, ownSlot int) bool {
	if test == nil || isTerminalTestStatus(test.Status) {
		return false
	}
	if managedTestEffectiveOwnerSlot(test) != ownSlot {
		return false
	}
	effPS := managedTestEffectivePlacementState(test)
	if ownSlot == 0 && (test.executionSlot != 0 || effPS == "bound_idle" || (effPS == "granted" && test.grantSlot != 0)) {
		return false
	}
	return true
}

func recordExclusivelyOwnedBySlot(record *storage.TestRecord, ownSlot int) bool {
	if record == nil || isTerminalTestStatus(record.Status) {
		return false
	}
	if recordEffectiveOwnerSlot(record) != ownSlot {
		return false
	}
	effPS := recordEffectivePlacementState(record)
	if ownSlot == 0 && (record.ExecutionSlot != 0 || effPS == "bound_idle" || (effPS == "granted" && record.GrantSlot != 0)) {
		return false
	}
	return true
}

func (tr *TestRunner) requireTestExecutionSlotLocked(test *ManagedTest) error {
	if tr == nil || test == nil || tr.leadership == nil {
		return nil
	}
	ownerSlot := managedTestEffectiveOwnerSlot(test)
	if ownerSlot != tr.runnerExecutionSlot() {
		return fmt.Errorf("%w: test %s is owned by execution slot %d (this controller holds slot %d)", errWrongExecutionSlot, test.ID, ownerSlot, tr.runnerExecutionSlot())
	}
	return nil
}

type runtimeAdjustmentGate struct {
	mu   sync.RWMutex
	refs int
}

func (tr *TestRunner) lockTestRuntimeAdjustment(id string, exclusive bool) func() {
	if tr == nil {
		return func() {}
	}
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	tr.mu.RUnlock()
	if strings.TrimSpace(resolvedID) == "" {
		return func() {}
	}
	tr.runtimeAdjustmentGatesMu.Lock()
	if tr.runtimeAdjustmentGates == nil {
		tr.runtimeAdjustmentGates = make(map[string]*runtimeAdjustmentGate)
	}
	gate := tr.runtimeAdjustmentGates[resolvedID]
	if gate == nil {
		gate = &runtimeAdjustmentGate{}
		tr.runtimeAdjustmentGates[resolvedID] = gate
	}
	gate.refs++
	tr.runtimeAdjustmentGatesMu.Unlock()

	if exclusive {
		gate.mu.Lock()
	} else {
		gate.mu.RLock()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if exclusive {
				gate.mu.Unlock()
			} else {
				gate.mu.RUnlock()
			}
			tr.runtimeAdjustmentGatesMu.Lock()
			gate.refs--
			if gate.refs <= 0 && tr.runtimeAdjustmentGates[resolvedID] == gate {
				delete(tr.runtimeAdjustmentGates, resolvedID)
			}
			tr.runtimeAdjustmentGatesMu.Unlock()
		})
	}
}

func (tr *TestRunner) lockTestRuntimeAdjustmentExclusive(id string) func() {
	return tr.lockTestRuntimeAdjustment(id, true)
}

func (tr *TestRunner) lockTestRuntimeAdjustmentShared(id string) func() {
	return tr.lockTestRuntimeAdjustment(id, false)
}

type scaleQuotaLockGate struct {
	mu   sync.Mutex
	refs int
}

func (tr *TestRunner) lockTestScaleQuota(id string) func() {
	if tr == nil {
		return func() {}
	}
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	tr.mu.RUnlock()
	if strings.TrimSpace(resolvedID) == "" {
		return func() {}
	}
	tr.scaleQuotaLocksMu.Lock()
	if tr.scaleQuotaLocks == nil {
		tr.scaleQuotaLocks = make(map[string]*scaleQuotaLockGate)
	}
	gate := tr.scaleQuotaLocks[resolvedID]
	if gate == nil {
		gate = &scaleQuotaLockGate{}
		tr.scaleQuotaLocks[resolvedID] = gate
	}
	gate.refs++
	tr.scaleQuotaLocksMu.Unlock()

	gate.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			gate.mu.Unlock()
			tr.scaleQuotaLocksMu.Lock()
			gate.refs--
			if gate.refs <= 0 && tr.scaleQuotaLocks[resolvedID] == gate {
				delete(tr.scaleQuotaLocks, resolvedID)
			}
			tr.scaleQuotaLocksMu.Unlock()
		})
	}
}

func activeAndRampFloorVUsersLocked(test *ManagedTest) int {
	if test == nil {
		return 0
	}
	floor := admissionVUserCeiling(test)
	if len(test.VUserRamps) == 0 || len(test.Groups) == 0 {
		return floor
	}
	proposal := *test
	proposal.Groups = append([]TestGroup(nil), test.Groups...)
	changed := false
	for groupName, ramp := range test.VUserRamps {
		if ramp.TargetVUsers <= 0 {
			continue
		}
		for i := range proposal.Groups {
			if proposal.Groups[i].Name != groupName {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(proposal.Groups[i].RuntimeState), "ended") {
				break
			}
			if proposal.Groups[i].stageDriven {
				if ramp.TargetVUsers > proposal.Groups[i].currentVUsers {
					proposal.Groups[i].currentVUsers = ramp.TargetVUsers
					changed = true
				}
			} else if ramp.TargetVUsers > proposal.Groups[i].VUsers {
				proposal.Groups[i].VUsers = ramp.TargetVUsers
				changed = true
			}
			break
		}
	}
	if changed {
		proposal.TotalVUsers = capacityVUsersForGroups(proposal.Groups)
		if candidate := admissionVUserCeiling(&proposal); candidate > floor {
			floor = candidate
		}
	}
	return floor
}

// refreshForeignSlotProjectionIfNeeded syncs tr.tests[id] from durable
// storage when the cached entry is missing or belongs to another controller slot,
// preventing stale Primary mirrors from triggering wrong-slot or live checks on
// runs that already completed on a worker.
func (tr *TestRunner) refreshForeignSlotProjectionIfNeeded(id string) string {
	if tr == nil {
		return id
	}
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	cur := tr.tests[resolvedID]
	ownSlot := tr.runnerExecutionSlot()
	needRefresh := tr.hasExecutionPeers() && tr.testStore != nil &&
		(cur == nil ||
			managedTestEffectiveOwnerSlot(cur) != ownSlot ||
			cur.executionSlot != ownSlot ||
			(managedTestEffectivePlacementState(cur) == "granted" && cur.grantSlot != ownSlot && cur.grantOwnerID != "" && cur.grantGeneration > 0))
	tr.mu.RUnlock()
	if needRefresh {
		tr.refreshTestProjectionFromStore(resolvedID)
	}
	return resolvedID
}

func (tr *TestRunner) checkTestExecutionSlot(id string) error {
	if tr == nil || !tr.hasExecutionPeers() {
		return nil
	}
	resolvedID := tr.refreshForeignSlotProjectionIfNeeded(id)
	ownSlot := tr.runnerExecutionSlot()
	tr.mu.RLock()
	resolvedID = tr.resolveRefKeyLocked(resolvedID)
	test := tr.tests[resolvedID]
	if test != nil {
		slot := managedTestEffectiveOwnerSlot(test)
		testID := test.ID
		tr.mu.RUnlock()
		if slot != ownSlot {
			return fmt.Errorf("%w: test %s is owned by execution slot %d (this controller holds slot %d)", errWrongExecutionSlot, testID, slot, ownSlot)
		}
		return nil
	}
	tr.mu.RUnlock()
	if tr.testStore != nil {
		if record, err := tr.testStore.GetTest(resolvedID); err == nil && record != nil {
			slot := recordEffectiveOwnerSlot(record)
			if slot != ownSlot {
				return fmt.Errorf("%w: test %s is owned by execution slot %d (this controller holds slot %d)", errWrongExecutionSlot, record.ID, slot, ownSlot)
			}
		}
	}
	return nil
}

func (tr *TestRunner) claimTestExecutionFence(test *ManagedTest) error {
	if err := tr.requireTestExecutionSlotLocked(test); err != nil {
		return err
	}
	if tr == nil || test == nil || !tr.durableExecutionFence {
		return nil
	}
	if tr.leadership == nil {
		return errNotExecutionLeader
	}
	token, generation := tr.leadership.executionLeaseTerm()
	if token == "" || generation == 0 {
		return errNotExecutionLeader
	}
	// A non-empty token belongs to the operation that created or previously
	// claimed this in-memory runtime. Never let an old goroutine adopt a later
	// term after same-process leadership reacquisition. Rehydrated durable tests
	// start with an empty process-private token and may be claimed normally.
	if test.executionFence != "" && test.executionFence != token {
		return errNotExecutionLeader
	}
	test.executionFence = token
	test.executionGeneration = generation
	return nil
}

// claimTestExecutionFenceWithTerm binds a test to one immutable execution
// lease term. Unlike claimTestExecutionFence it never reads and adopts whatever
// term happens to be current after a same-process leadership reacquisition.
// Callers that use this for a start transition must hold tr.mu.
func (tr *TestRunner) claimTestExecutionFenceWithTerm(test *ManagedTest, term executionLeaseTerm) error {
	reclaimingWorker := tr.canPrimaryReclaimOrphanedWorkerPreExecutionLocked(test)
	if !reclaimingWorker {
		if err := tr.requireTestExecutionSlotLocked(test); err != nil {
			return err
		}
	}
	if tr == nil || test == nil || !tr.durableExecutionFence {
		return nil
	}
	if !tr.executionLeaseTermLocallyCurrent(term) {
		return errNotExecutionLeader
	}
	if test.executionFence != "" && test.executionFence != term.ownerID && !reclaimingWorker {
		return errNotExecutionLeader
	}
	test.executionFence = term.ownerID
	test.executionGeneration = term.generation
	return nil
}

const (
	refRunDateLayout = "20060102"
)

// Helper to convert map back to LiveMetrics (since GetHistory returns any)

type CreateTestRequest struct {
	AnalysisPolicySelections *RunAnalysisPolicySelections `json:"analysis_policy_selections,omitempty"`
	MonitorBindings          *[]storage.MonitorBinding    `json:"monitor_bindings,omitempty"`
	TraceContext             *RunTraceContextSettings     `json:"trace_context,omitempty"`
	TerminationMode          string                       `json:"termination_mode,omitempty"`
	Name                     string                       `json:"name"`
	// RequestedTestID is used by controller-to-controller run creation to make
	// the remote side effect recoverable across a lost response. It must be a
	// UUID and is always persisted through the create-only test path.
	RequestedTestID       string                         `json:"requested_test_id,omitempty"`
	MaterializationKey    string                         `json:"-"`
	ExecutionPlanApproval *storage.ExecutionPlanApproval `json:"-"`
	ExecutionPlan         *TestExecutionPlanLink         `json:"-"`
	Duration              string                         `json:"duration"`
	StartDelay            string                         `json:"start_delay,omitempty"`
	ReserveLaunchWindow   bool                           `json:"reserve_launch_window,omitempty"`
	ApplicationID         string                         `json:"application_id,omitempty"`
	ReleaseID             string                         `json:"release_id,omitempty"`
	ScenarioID            string                         `json:"scenario_id,omitempty"`
	// RevisionSourceTestID identifies the immutable queued-run snapshot used to
	// reconcile masked runtime credentials while creating a revised copy. It is
	// never persisted on the new run and is accepted only for a QUEUED source in
	// the same project as every other referenced resource.
	RevisionSourceTestID string     `json:"revision_source_test_id,omitempty"`
	ProjectID            string     `json:"project_id,omitempty"`
	FolderID             *string    `json:"folder_id,omitempty"`
	ScheduledStartAt     *time.Time `json:"scheduled_start_at,omitempty"`
	// StopAt sets an optional wall-clock deadline by which active load, ramp-down,
	// and any post-run resource baseline window must vacate.
	StopAt *time.Time `json:"stop_at,omitempty"`
	// TimeslotID, when set, binds the run to an approved capacity timeslot as part
	// of creation; if the timeslot can't be bound the create fails (strict).
	TimeslotID       *string                      `json:"timeslot_id,omitempty"`
	ScenarioMode     string                       `json:"scenario_mode,omitempty"`
	ScriptShakeout   bool                         `json:"script_shakeout,omitempty"`
	ResourceBaseline bool                         `json:"resource_baseline,omitempty"`
	Assignment       *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	GoalConfig       *GoalConfig                  `json:"goal_config,omitempty"`
	// GoalCalibration turns pre-run goal calibration on or off for this
	// run, over the goal config's own setting; omitted, that setting
	// stands. Goal-oriented runs only. Calibration probes each group before
	// the load starts, and its time is part of the run's window.
	GoalCalibration *bool           `json:"goal_calibration,omitempty"`
	TrafficProfile  *TrafficProfile `json:"traffic_profile,omitempty"`
	// JointEvidence chooses the run's joint evidence v4 projection.
	JointEvidence *engine.JointProjection `json:"joint_evidence,omitempty"`
	Groups        []CreateGroupEntry      `json:"groups,omitempty"`
	// DataPools is the run's own data-pool binding list: each binding replaces
	// the data a script supplies under the same data name. A scenario supplies
	// no bindings (they are retired).
	DataPools []storage.ScenarioDataPoolBinding `json:"data_pools,omitempty"`
	// Single-script shorthand (backwards compatible)
	ScriptID string `json:"script_id,omitempty"`
	VUsers   int    `json:"vusers,omitempty"`
	RampUp   string `json:"ramp_up,omitempty"`
	// Test-level runtime overrides (mirrors LR Controller override behavior)
	RuntimeSettings  *RuntimeSettingsOverride `json:"runtime_settings,omitempty"`
	ELKCapture       *ELKCaptureConfig        `json:"elk_capture,omitempty"`
	DynatraceCapture *DynatraceCaptureConfig  `json:"dynatrace_capture,omitempty"`

	// TelemetryAcceptancePolicyID chooses one of the project's telemetry
	// acceptance policies instead of its default; a revised copy keeps its
	// source's choice unless it names another, or project_default.
	TelemetryAcceptancePolicyID string `json:"telemetry_acceptance_policy_id,omitempty"`
	// TelemetryBudgetPolicyID chooses one of the project's telemetry budget
	// policies (telemetry_policy) to set the run's live budgets instead of
	// the system threshold settings; a revised copy keeps its source's
	// choice unless it names another, or project_default.
	TelemetryBudgetPolicyID string `json:"telemetry_budget_policy_id,omitempty"`
	// telemetryPolicyInherited says the choice came from the revision
	// source, for an error that names where it came from.
	telemetryPolicyInherited bool
	// telemetryBudgetPolicyInherited is telemetryPolicyInherited for the
	// budget policy choice.
	telemetryBudgetPolicyInherited bool
	// telemetryPolicyFromScenario says the choice came from the run's
	// scenario (a direct start, a schedule or a plan entry).
	telemetryPolicyFromScenario bool
	// telemetryBudgetPolicyFromScenario is telemetryPolicyFromScenario for
	// the budget policy choice.
	telemetryBudgetPolicyFromScenario bool
	// workloadShapeID is the load shape of the scenario the run or draft
	// comes from (CreateScenarioRequest.WorkloadShapeID), never from JSON.
	workloadShapeID string
	// runtimeSecretReconcileErr names a masked credential the request echoed
	// that has no saved value to keep (createTestRequestFromScenarioRevision);
	// the build refuses the run with it.
	runtimeSecretReconcileErr error
	// skipTelemetryPolicyCheck builds a capacity estimate or preview (an
	// editor's estimate or load-model check, a schedule's capacity preview, a
	// plan entry's secret preflight), which does not depend on the run's
	// telemetry policy. Launch preflight and real creates judge it.
	skipTelemetryPolicyCheck bool
	// skipAnalysisPolicySelectionCheck skips policy-store validation when
	// building a schedule capacity/conflict preview so a deleted or
	// unreadable analysis policy records a failed occurrence with
	// ReasonCode = "analysis_policy_unavailable" rather than failing the
	// capacity preview first.
	skipAnalysisPolicySelectionCheck bool

	scriptShakeoutProvided   bool
	resourceBaselineProvided bool
	creationActor            testCreationActor
	// clientAuthoredRuntime marks a request body a client wrote (the run
	// create route): its runtime rows may not author a controller-reserved
	// secret reference, except an unchanged echo of the scenario's or the
	// revised run's stored sealed leaf at the same place.
	clientAuthoredRuntime bool
	// allowLegacyDataPoolModes is set only by trusted materializers reading
	// already-durable snapshots (currently execution plans). New API payloads
	// must never set it and remain subject to the strict read-only contract.
	allowLegacyDataPoolModes    bool
	planEntryParameterOverrides map[string]map[string]dsl.ParameterPatch
	// runtimeLayersOverScenario makes RuntimeSettings an override layered over
	// the scenario's root runtime row (mergeRuntimeSettings) rather than its
	// replacement. Set by execution-plan entries; run-only editors submit a
	// complete clone and keep replacement semantics.
	runtimeLayersOverScenario bool
	// planEntryRuntimeSettings marks RuntimeSettings as an execution plan
	// entry's row (buildPlanEntryCreateRequest), whose plain usernames stay
	// literal instead of being sealed (protectPlanEntryRuntimeOverrideSecrets).
	planEntryRuntimeSettings bool
	projectQuotaEvidence     projectQuotaEvidence
	releaseContextEvidence   createTestReleaseEvidence
	deferRunRefKey           bool
	buildReferenceAt         time.Time
}

type CreateScenarioRequest struct {
	TerminationMode  string                       `json:"termination_mode,omitempty"`
	Name             string                       `json:"name"`
	ProjectID        string                       `json:"project_id,omitempty"`
	WorkloadShapeID  *string                      `json:"workload_shape_id,omitempty"`
	Duration         string                       `json:"duration"`
	StartDelay       string                       `json:"start_delay,omitempty"`
	ScenarioMode     string                       `json:"scenario_mode,omitempty"`
	ScriptShakeout   bool                         `json:"script_shakeout,omitempty"`
	ResourceBaseline bool                         `json:"resource_baseline,omitempty"`
	Assignment       *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	GoalConfig       *GoalConfig                  `json:"goal_config,omitempty"`
	TrafficProfile   *TrafficProfile              `json:"traffic_profile,omitempty"`
	RuntimeSettings  *RuntimeSettingsOverride     `json:"runtime_settings,omitempty"`
	// JointEvidence chooses the joint evidence v4 projection of every run
	// created from the scenario (by a direct run, a schedule or a plan).
	JointEvidence *engine.JointProjection `json:"joint_evidence,omitempty"`
	// TelemetryAcceptancePolicyID chooses one of the project's telemetry
	// acceptance policies for every run created from the scenario, unless
	// the run's request names another; empty or project_default uses the
	// project's default. It is validated when the scenario is saved.
	TelemetryAcceptancePolicyID string `json:"telemetry_acceptance_policy_id,omitempty"`
	// TelemetryBudgetPolicyID chooses one of the project's telemetry budget
	// policies (telemetry_policy) to set the live budgets of every run
	// created from the scenario, unless the run's request names another;
	// empty or project_default uses the system threshold settings. It is
	// validated when the scenario is saved.
	TelemetryBudgetPolicyID string                            `json:"telemetry_budget_policy_id,omitempty"`
	Groups                  []CreateGroupEntry                `json:"groups"`
	DataPools               []storage.ScenarioDataPoolBinding `json:"data_pools,omitempty"`
	// SourceScenarioID names the stored scenario a new scenario was copied
	// from. A masked credential ([REDACTED]) in the copy's rows is restored
	// from the source's row of the same group (same script and name), so the
	// copy keeps the source's stored credentials. The source must be in the
	// copy's project. It is ignored on an update and never stored.
	SourceScenarioID string `json:"source_scenario_id,omitempty"`

	creationActor testCreationActor
	// clientAuthoredRuntime marks a request body a client wrote (the
	// scenario create and update routes): its runtime rows may not author a
	// controller-reserved secret reference (an unchanged echo of a stored
	// sealed leaf aside). Apply to groups and library import build their
	// rows from stored content and leave it unset.
	clientAuthoredRuntime bool
	// unreadableRuntimeSettings carries the stored root row this build
	// cannot use (see CreateGroupEntry.unreadableRuntimeSettings).
	unreadableRuntimeSettings json.RawMessage
}

type GoalConfig = runcontract.GoalConfig

type EarlyStopConfig = runcontract.EarlyStopConfig

type SteppedRampDefinition = runcontract.SteppedRampDefinition

type SteppedRampConfig = runcontract.SteppedRampConfig

type ClosedVUserDefinition = runcontract.ClosedVUserDefinition

type ClosedVUserConfig = runcontract.ClosedVUserConfig

type GoalDrivenARTConfig = runcontract.GoalDrivenARTConfig

type GoalDrivenGroupDefinition = runcontract.GoalDrivenGroupDefinition

type GoalDrivenConfig = runcontract.GoalDrivenConfig

type CapacitySweepConfig = runcontract.CapacitySweepConfig

type WorkloadShapeConfig = runcontract.WorkloadShapeConfig

type ActiveLoadLevel struct {
	Group        string    `json:"group"`
	StageIndex   int       `json:"stage_index"`
	Name         string    `json:"name,omitempty"`
	TargetVUsers int       `json:"target_vusers"`
	TargetTPS    float64   `json:"target_tps,omitempty"`
	Kind         string    `json:"kind,omitempty"`
	Warmup       bool      `json:"warmup,omitempty"`
	Duration     string    `json:"duration"`
	StartedAt    time.Time `json:"started_at"`
}

type TransactionSLARule = runcontract.TransactionSLARule

// RuntimeBrowserOverride is the legacy compact browser block of a runtime
// override: only the fields it sets apply, and BrowserConfig wins over it.
type RuntimeBrowserOverride struct {
	Headless      *bool  `json:"headless,omitempty"`
	DeviceProfile string `json:"device_profile,omitempty"`
	TouchMode     *bool  `json:"touch_mode,omitempty"`
	Orientation   string `json:"orientation,omitempty"`
}

// RuntimeJavaVuserOverride carries the script-owned Java Env settings that a
// scenario may override per group. It is deliberately a closed struct: the
// operator-owned runner fields (enablement, runner command, harness jar, work
// directory, capacity) have no counterpart here and cannot be smuggled in.
// Overridden values re-enter dsl.ValidateScriptIssues (VM-parameter denylist,
// classpath validation, JDK selection checks) before test creation succeeds.
type RuntimeJavaVuserOverride struct {
	JDKSelection            string   `json:"jdk_selection,omitempty"`
	JDKHome                 string   `json:"jdk_home,omitempty"`
	AdditionalVMParameters  []string `json:"additional_vm_parameters,omitempty"`
	Classpath               []string `json:"classpath,omitempty"`
	UseXBootClasspath       *bool    `json:"use_xbootclasspath,omitempty"`
	DedicatedClassLoader    *bool    `json:"dedicated_class_loader,omitempty"`
	SkipParameterEvaluation *bool    `json:"skip_parameter_evaluation,omitempty"`
	// JVMSharing ("dedicated", "shared" or "threads") and VUsersPerJVM
	// override the script's shared-JVM opt-in for this group. Switching to
	// dedicated also clears VUsersPerJVM, which applies only to shared JVMs.
	// Switching into thread mode needs the script's approval again.
	JVMSharing   string `json:"jvm_sharing,omitempty"`
	VUsersPerJVM int    `json:"vusers_per_jvm,omitempty"`
	// StartupTimeoutMs and ActionTimeoutMs bound JVM startup and one Java
	// action (0 keeps the script's value under v1 semantics; list the field
	// in override_fields to reset it). ParamLeftBrace/ParamRightBrace are
	// the lr.eval_string delimiters and must be set together.
	StartupTimeoutMs int    `json:"startup_timeout_ms,omitempty"`
	ActionTimeoutMs  int    `json:"action_timeout_ms,omitempty"`
	ParamLeftBrace   string `json:"param_left_brace,omitempty"`
	ParamRightBrace  string `json:"param_right_brace,omitempty"`
}

// RuntimeSettingsOverride is one runtime override row: the script config
// sections a scenario, group, run, plan entry or debug session changes at
// test time, mirroring LoadRunner Controller's override capability. The row
// has two shapes, chosen by OverrideFields; docs/RUNTIME_SETTINGS_PARITY.md
// (Runtime Override Rows) is the reference.
type RuntimeSettingsOverride struct {
	Results        *dsl.ResultsConfig        `json:"results,omitempty"`
	WebSocket      *dsl.WebSocketConfig      `json:"websocket,omitempty"`
	Iterations     *int                      `json:"iterations,omitempty"`
	Pacing         *dsl.PacingConfig         `json:"pacing,omitempty"`
	ThinkTime      *dsl.ThinkTimeConfig      `json:"think_time,omitempty"`
	ErrorHandling  *dsl.ErrorHandlingConfig  `json:"error_handling,omitempty"`
	TransactionSLA *dsl.TransactionSLAConfig `json:"transaction_sla,omitempty"`
	Log            *dsl.LogConfig            `json:"log,omitempty"`
	RunLogic       *dsl.RunLogicConfig       `json:"run_logic,omitempty"`
	HTTP           *dsl.HTTPConfig           `json:"http,omitempty"`
	WebRuntime     *dsl.WebRuntimeConfig     `json:"web_runtime,omitempty"`
	SOAP           *dsl.SOAPConfig           `json:"soap,omitempty"`
	JavaVuser      *RuntimeJavaVuserOverride `json:"java_vuser,omitempty"`
	// BrowserConfig is the full browser section (whole-section replace); it wins over
	// the legacy 4-field Browser partial-merge below when both are present.
	BrowserConfig *dsl.BrowserConfig      `json:"browser_config,omitempty"`
	Browser       *RuntimeBrowserOverride `json:"browser,omitempty"`
	// BrowserEmulation is the HTTP-transport browser-emulation section
	// (whole-section replace). It is distinct from BrowserConfig, which is the
	// Playwright browser protocol's device/runtime section.
	BrowserEmulation *dsl.BrowserEmulationConfig `json:"browser_emulation,omitempty"`
	// Native protocol sections. Each is a whole-section replace without
	// override_fields (v1) and is addressable leaf by leaf with them; see
	// runtimeProtocolOverrideSections. Their credential leaves follow the
	// same protect/mask/reconcile lifecycle as http and soap.
	Kafka     *dsl.KafkaConfig     `json:"kafka,omitempty"`
	JMS       *dsl.JMSConfig       `json:"jms,omitempty"`
	EventHubs *dsl.EventHubsConfig `json:"eventhubs,omitempty"`
	GRPC      *dsl.GRPCConfig      `json:"grpc,omitempty"`
	Database  *dsl.DatabaseConfig  `json:"database,omitempty"`
	Network   *dsl.NetworkConfig   `json:"network,omitempty"`
	Appium    *dsl.AppiumConfig    `json:"appium,omitempty"`
	JavaHTTP  *dsl.JavaHTTPConfig  `json:"java_http,omitempty"`
	// LogLevel/Iterations/AutoTransactions are legacy single-field aliases for the
	// Log/RunLogic sections above; the section wins when both are present.
	LogLevel         string                 `json:"log_level,omitempty"`
	AutoTransactions string                 `json:"auto_transactions,omitempty"`
	BaseURL          string                 `json:"base_url,omitempty"`
	Env              map[string]string      `json:"env,omitempty"`
	RedactionRules   []engine.RedactionRule `json:"redaction_rules,omitempty"`
	// OverrideFields selects the row's shape. Empty is a v1 row: each section
	// it gives replaces the lower layer's section whole (web_runtime,
	// java_vuser, the compact Browser block and Env merge instead). Non-empty
	// is a partial row: only the listed paths (normalizeOneRuntimeOverrideField)
	// apply, a listed path without a value clears it, and an unlisted value is
	// ignored. Stored v1 rows keep v1 semantics.
	OverrideFields []string `json:"override_fields,omitempty"`
}

type CreateGroupEntry struct {
	Name     string `json:"name"`
	ScriptID string `json:"script_id"`
	// RevisionSourceGroupIndex is an immutable request-only identity for a group
	// in RevisionSourceTestID. Display names are editable and therefore cannot
	// safely reconcile masked credentials when one script appears more than once.
	RevisionSourceGroupIndex *int `json:"revision_source_group_index,omitempty"`
	// RevisionNewGroup disambiguates an intentionally added/replaced group from
	// a source group whose immutable index was accidentally omitted.
	RevisionNewGroup             bool                         `json:"revision_new_group,omitempty"`
	VUsers                       int                          `json:"vusers"`
	RampUp                       string                       `json:"ramp_up,omitempty"`
	RampDown                     string                       `json:"ramp_down,omitempty"`
	StartOffset                  string                       `json:"start_offset,omitempty"`
	Stages                       []storage.LoadStage          `json:"stages,omitempty"`
	Iterations                   *int                         `json:"iterations,omitempty"`
	RuntimeSettings              *RuntimeSettingsOverride     `json:"runtime_settings,omitempty"`
	Assignment                   *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	TransactionResponseTimeSLAMs *float64                     `json:"transaction_response_time_sla_ms,omitempty"`
	// scenarioTransactionResponseTimeSLAMs carries the enclosing test or scenario
	// goal_config.transaction_response_time_sla_ms into group compilation.
	scenarioTransactionResponseTimeSLAMs *float64
	ParameterOverrides                   map[string]dsl.ParameterPatch `json:"parameter_overrides,omitempty"`
	// scenarioParameterOverrides is the saved scenario group's layer; it is
	// set by createTestRequestFromScenarioRevision, never by JSON.
	scenarioParameterOverrides map[string]dsl.ParameterPatch
	// planEntryParameterOverrides is the plan entry's group-keyed layer,
	// shared by every group of the request.
	planEntryParameterOverrides map[string]map[string]dsl.ParameterPatch
	// dataBindings are the run's normalized data bindings, so group build can
	// drop the script data sources they replace.
	dataBindings []storage.ScenarioDataPoolBinding
	// dataPoolLinks turns the script's data_pool links into rows. Test builds
	// set it; structural compiles (scenario save, runtime edits) leave it nil
	// and keep the links, which the engine refuses if one ever reaches a run.
	dataPoolLinks *dataPoolLinkResolver
	// declaredLiveTables are the live tables the group's script declares, as
	// test creation merged them into the run's bindings, each marked when an
	// execution plan entry or run binding of the same name overrode it.
	declaredLiveTables []DeclaredLiveTableUse
	// linkedRowsSource is a stored group whose compiled script holds the rows
	// it copied for its links: a restart that rebuilds the group reuses them.
	linkedRowsSource *TestGroup
	// deferDataPoolLinks keeps a test build from resolving links: load-model
	// validation reports a link's problems as items, as it does for bindings.
	deferDataPoolLinks bool
	// storedVUserCount says VUsers comes from a stored scenario or run, not
	// from a request: a device group then takes its list's length instead.
	storedVUserCount bool
	// stagesFromLoadShape says the scenario has a load shape, which writes
	// the groups' stages: an observer device group drops them.
	stagesFromLoadShape bool
	// deferParameterOverrides keeps group build from applying overrides
	// (scenario save and load-model preview validate them separately).
	deferParameterOverrides bool
	InitStrategy            string `json:"initialization,omitempty"` // "at_runtime", "at_once"
	// Role distinguishes load-bearing groups ("load", default) from experience
	// canaries ("observer", alias "canary"): small browser groups that emit
	// Web Vitals continuously, or Appium groups that each drive one device,
	// pinned during goal-based scaling, and stay
	// within the diagnostic canary density envelope. Use the group Assignment
	// to place observers on dedicated capacity or a specific load zone.
	Role string `json:"role,omitempty"`
	// runtimeSecretScope is a process-only namespace (normally the preassigned
	// test UUID) used to derive non-colliding governed runtime secret names.
	// preserveJMeterDraft is set only while saving a scenario, never by JSON
	// requests or run compilation. It retains blocked messaging library drafts.
	preserveJMeterDraft bool
	runtimeSecretScope  string
	iterationCompletion bool
	// literalRuntimeIdentities protects the run's root runtime settings as an
	// execution plan entry's row (CreateTestRequest.planEntryRuntimeSettings).
	literalRuntimeIdentities bool
	// unreadableRuntimeSettings carries a stored group row this build cannot
	// use into a scenario write built from the stored scenario (a library
	// import rollback), so the write stores it again as it was.
	unreadableRuntimeSettings json.RawMessage
}

type StartTestOptions struct {
	PreparationID                string `json:"preparation_id,omitempty"`
	ExpectedPreparationRevision  string `json:"expected_preparation_revision,omitempty"`
	prepareOnly                  bool
	shakeoutAdmissionReservation *shakeoutAdmissionReservation
	OverrideCapacityShortfall    bool `json:"override_capacity_shortfall,omitempty"`
	OverrideScriptShakeoutError  bool `json:"override_script_shakeout_failure,omitempty"`
	SkipLaunchWindowPreflight    bool `json:"-"`
	excludeScheduleID            string
	// deferPostShakeoutRecoveryEnqueue lets recurring schedules durably publish
	// their occurrence and parent-schedule projections before the shared
	// recovery coordinator is allowed to launch the prepared run.
	deferPostShakeoutRecoveryEnqueue bool
	// expectedRecoveryIdentity confines an asynchronous recovery attempt to the
	// durable test incarnation that originally entered its coordinator.
	expectedRecoveryIdentity *queuedStartRecoveryIdentity
	actor                    testCreationActor
	// traceContext carries only a detached SpanContext from an inbound request.
	// It never carries request cancellation, credentials, or arbitrary values.
	traceContext context.Context
}

type shakeoutAdmissionReservation struct {
	ctx context.Context
}

// QueuedStartAuthorization is the durable provenance for explicit start-gate
// overrides that must survive a fair-share queue delay and HA failover. Capacity
// approval is bounded to the workload/shortfall the operator actually reviewed;
// a worse advisory requires a new explicit override instead of inheriting a
// stale boolean forever.
type GrantStartOptionsSnapshot struct {
	GrantID                     string `json:"grant_id,omitempty"`
	OverrideCapacityShortfall   bool   `json:"override_capacity_shortfall,omitempty"`
	OverrideScriptShakeoutError bool   `json:"override_script_shakeout_error,omitempty"`
	SkipLaunchWindowPreflight   bool   `json:"skip_launch_window_preflight,omitempty"`
}

type LastGrantOutcomeSnapshot struct {
	GrantID              string            `json:"grant_id,omitempty"`
	OutcomeStatus        string            `json:"outcome_status,omitempty"`
	ErrorCode            string            `json:"error_code,omitempty"`
	ErrorMessage         string            `json:"error_message,omitempty"`
	DeferToPendingReason string            `json:"defer_to_pending_reason,omitempty"`
	BlockingConflicts    []LaunchConflict  `json:"blocking_conflicts,omitempty"`
	CapacityAdvisory     *CapacityAdvisory `json:"capacity_advisory,omitempty"`
	OverrideAvailable    bool              `json:"override_available,omitempty"`
	CancelAvailable      bool              `json:"cancel_available,omitempty"`
}

type QueuedStartAuthorization struct {
	CapacityShortfall  *CapacityShortfallStartAuthorization `json:"capacity_shortfall,omitempty"`
	ScriptShakeout     *ScriptShakeoutStartAuthorization    `json:"script_shakeout,omitempty"`
	ScriptShakeoutPass *ScriptShakeoutPassEvidence          `json:"script_shakeout_pass,omitempty"`
	GrantStartOptions  *GrantStartOptionsSnapshot           `json:"grant_start_options,omitempty"`
	LastGrantOutcome   *LastGrantOutcomeSnapshot            `json:"last_grant_outcome,omitempty"`
	PendingReason      string                               `json:"pending_reason,omitempty"`
}

type CapacityShortfallStartAuthorization struct {
	ApprovedAt            time.Time `json:"approved_at"`
	ApprovedBySubject     string    `json:"approved_by_subject,omitempty"`
	ApprovedByDisplayName string    `json:"approved_by_display_name,omitempty"`
	TotalVUsers           int       `json:"total_vusers"`
	RecommendedGenerators int       `json:"recommended_generators"`
	AvailableGenerators   int       `json:"available_generators"`
	ShortfallGenerators   int       `json:"shortfall_generators"`
}

type ScriptShakeoutStartAuthorization struct {
	ApprovedAt            time.Time `json:"approved_at"`
	ApprovedBySubject     string    `json:"approved_by_subject,omitempty"`
	ApprovedByDisplayName string    `json:"approved_by_display_name,omitempty"`
	ReviewEvidenceSHA256  string    `json:"review_evidence_sha256,omitempty"`
}

// ScriptShakeoutPassEvidence is controller-authored proof that the immutable
// runtime snapshot already completed its one-shot shakeout. It is intentionally
// distinct from ScriptShakeoutStartAuthorization, which records a human
// decision to override a failed shakeout.
type ScriptShakeoutPassEvidence struct {
	PassedAt             time.Time `json:"passed_at"`
	EvidenceSHA256       string    `json:"evidence_sha256"`
	ReusableAfterRestart bool      `json:"reusable_after_restart,omitempty"`
}

type CapacityShortfallError struct {
	TestID   string
	Advisory *CapacityAdvisory
	Message  string
}

// BrowserDensityGateError is returned by the start chokepoints when a test's
// browser-VUser density exceeds the diagnostic-canary envelope and the
// benchmark-evidence + override release gate has not been satisfied. It mirrors
// the blocking conflict the preflight endpoint reports so a direct call to
// POST /tests/{id}/start cannot bypass the governance gate.
type BrowserDensityGateError struct {
	TestID   string
	Advisory *CapacityAdvisory
	Message  string
}

func (e *BrowserDensityGateError) Error() string {
	if e == nil {
		return "browser density release gate"
	}
	if e.Message != "" {
		return e.Message
	}
	return "browser VUser density exceeds the diagnostic canary envelope"
}

type ScriptShakeoutGateError struct {
	TestID string
	Report *ScriptShakeoutReport
}

func (e *ScriptShakeoutGateError) Error() string {
	if e == nil || e.Report == nil || e.Report.Summary == "" {
		return "script shakeout failed; full load test has not started"
	}
	return e.Report.Summary
}

type ScriptShakeoutReport struct {
	Passed    bool                   `json:"passed"`
	Summary   string                 `json:"summary"`
	StartedAt time.Time              `json:"started_at"`
	EndedAt   time.Time              `json:"ended_at"`
	Results   []ScriptShakeoutResult `json:"results"`
}

// pendingScriptShakeoutOutcome retains a completed one-shot shakeout result
// while its durable state transition is retryable. It is deliberately
// process-private: a controller that cannot prove the outcome after a crash
// must fail closed rather than replay externally visible shakeout actions.
type pendingScriptShakeoutOutcome struct {
	Report                ScriptShakeoutReport
	ExecutableFingerprint scriptShakeoutInputFingerprint
	ExecutionTerm         executionLeaseTerm
	PassStatus            string
	PendingSince          *time.Time
	PendingReason         string
	LastGrantOutcome      *LastGrantOutcomeSnapshot
	ReleaseSlotPlacement  bool
	HasWakeMetadata       bool
	WakePromoteOnSuccess  bool
	WakeWaitKind          string
	WakeTerminalError     string
	WakePendingReason     string
	// VerificationPending means the externally visible one-shot actions have
	// completed successfully, but the controller could not re-read the exact
	// executable-input fingerprint after those actions. The outcome remains
	// process-private in SHAKEOUT until that comparison can be completed; the
	// actions must never be replayed to obtain the missing evidence.
	VerificationPending bool
}

type ScriptShakeoutResult struct {
	GroupName  string `json:"group_name"`
	ScriptID   string `json:"script_id,omitempty"`
	ScriptName string `json:"script_name,omitempty"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	// Warnings are notes that do not fail the shakeout, such as script-sourced
	// run-evidence redaction dropped on a matcher bound.
	Warnings []string `json:"warnings,omitempty"`
	// runError, when set, stands for Error in the run's own error, which
	// leaves APEX in CI answers: a device driver's words can name the device.
	runError string
}

type DraftCapacityEstimate struct {
	TerminationMode       string                       `json:"termination_mode,omitempty"`
	PodPlacements         []PodCapacityPreview         `json:"pod_placements,omitempty"`
	PodCapacityWarnings   []string                     `json:"pod_capacity_warnings,omitempty"`
	ScenarioMode          string                       `json:"scenario_mode,omitempty"`
	TotalVUsers           int                          `json:"total_vusers"`
	Duration              string                       `json:"duration"`
	ResourceBaseline      bool                         `json:"resource_baseline,omitempty"`
	Groups                []TestGroup                  `json:"groups"`
	Assignment            *GeneratorAssignmentSettings `json:"assignment,omitempty"`
	Footprint             *ScenarioFootprint           `json:"footprint,omitempty"`
	Recommendation        *AssignmentRecommendation    `json:"assignment_recommendation,omitempty"`
	CapacityAdvisory      *CapacityAdvisory            `json:"capacity_advisory,omitempty"`
	RuntimeSettingsReview *RuntimeSettingsReview       `json:"runtime_settings_review,omitempty"`
}

func pluralSuffix(value int) string {
	if value == 1 {
		return ""
	}
	return "s"
}

func (e *CapacityShortfallError) Error() string {
	if e == nil {
		return "capacity shortfall"
	}
	if e.Message != "" {
		return e.Message
	}
	return "insufficient load generator capacity"
}

var firstNonEmpty = importreview.FirstNonEmpty

func cloneTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cloned := value.UTC()
	return &cloned
}

func cloneStringPtr(value *string) *string {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

var normalizeProjectID = importreview.NormalizeProjectID

// hasExecutionPeers reports whether other controller replicas may share this
// controller's store and change it behind its back: true under HA leadership,
// false for the one-replica standalone execution term (and without leadership),
// whose in-memory state is authoritative and needs no per-request refresh.
func (tr *TestRunner) hasExecutionPeers() bool {
	return tr != nil && tr.leadership != nil && !tr.leadership.standalone
}
