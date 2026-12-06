package runcontract

import "strings"

// StatusSet is a named set of canonical run statuses (the vocabulary of
// tests.status). Canonical means upper case with no surrounding space; storage
// writes statuses in that form (CanonicalTestStatus), so SQL may compare the
// column to a set's values directly. Storage renders a set into SQL as bind
// placeholders, so these sets are the only place a run-status list is spelled.
//
// Several sets look alike on purpose: each answers a different question, and
// its comment says which. Do not merge two sets without checking every caller.
type StatusSet struct {
	name   string
	values []string
}

func newStatusSet(name string, values ...string) StatusSet {
	return StatusSet{name: name, values: values}
}

// Name identifies the set in errors and tests.
func (s StatusSet) Name() string { return s.name }

// Values returns the set's canonical statuses in a fixed order.
func (s StatusSet) Values() []string { return append([]string(nil), s.values...) }

// Contains reports whether status, compared case-insensitively and ignoring
// surrounding space, is in the set.
func (s StatusSet) Contains(status string) bool {
	status = CanonicalTestStatus(status)
	for _, value := range s.values {
		if value == status {
			return true
		}
	}
	return false
}

// CanonicalTestStatus is the stored form of a run status: upper case with no
// surrounding space.
func CanonicalTestStatus(status string) string {
	return strings.ToUpper(strings.TrimSpace(status))
}

var (
	// TerminalRunStatuses are the statuses a run never leaves: it has finished
	// and its results and archive are final.
	TerminalRunStatuses = newStatusSet("terminal", "COMPLETE", "FAILED", "ABORTED")

	// ActiveRunStatuses are every non-terminal lifecycle status, from a
	// reservation to a run stopping. A guarded terminal write
	// (UpdateTestStatusIfActive and its fenced variants) may move a run out of
	// any of them, and out of nothing else.
	ActiveRunStatuses = newStatusSet("active",
		"INITIALIZING", "STARTING", "RUNNING", "PAUSED", "STOPPING",
		"RESERVED", "PENDING", "SCHEDULED", "SHAKEOUT", "SHAKEOUT_REVIEW", "QUEUED")

	// ExecutingRunStatuses are the statuses in which a run owns a controller
	// execution term: its execution generation may advance and its continuity
	// and telemetry checkpoints may be written. Unlike
	// LoadGeneratingRunStatuses it does not include SHAKEOUT.
	ExecutingRunStatuses = newStatusSet("executing",
		"INITIALIZING", "STARTING", "RUNNING", "PAUSED", "STOPPING")

	// LoadGeneratingRunStatuses are ExecutingRunStatuses plus SHAKEOUT: every
	// status in which virtual users may be running. A deployment lease counts
	// these runs, and a run in one of them cannot be deleted.
	LoadGeneratingRunStatuses = newStatusSet("load-generating",
		"INITIALIZING", "STARTING", "SHAKEOUT", "RUNNING", "PAUSED", "STOPPING")

	// CollectingRunStatuses are the statuses in which run monitors collect
	// from their providers.
	CollectingRunStatuses = newStatusSet("collecting", "RUNNING", "PAUSED")

	// MonitorReferenceHoldingRunStatuses are the statuses in which a consumed
	// preparation that has not yet produced run monitor jobs still holds the
	// monitor connections and secrets it references.
	MonitorReferenceHoldingRunStatuses = newStatusSet("monitor-reference-holding",
		"INITIALIZING", "RUNNING", "PAUSED", "STOPPING")

	// LiveTableAttachedRunStatuses are the statuses in which a run keeps its
	// project live table attachments; maintenance detaches tables from runs
	// in any other status.
	LiveTableAttachedRunStatuses = newStatusSet("live-table-attached",
		"QUEUED", "INITIALIZING", "STARTING", "RUNNING", "PAUSED", "STOPPING", "SHAKEOUT")

	// IdleLeaseReleasableRunStatuses are the statuses that let an execution
	// lease term be released early (ReleaseSchedulerLeaseTermIfTestsIdle).
	// It is an allow-list: any other status, including NULL or one this set
	// does not know, keeps the lease.
	IdleLeaseReleasableRunStatuses = newStatusSet("idle-lease-releasable",
		"DRAFT", "PENDING", "QUEUED", "SHAKEOUT_REVIEW", "COMPLETE", "FAILED", "ABORTED")

	// ThresholdIncidentClosingRunStatuses close a run's threshold incidents.
	// They are TerminalRunStatuses plus STOPPED and ERROR, which runs do not
	// take today; the extra two keep incidents closed for rows written with
	// those statuses.
	ThresholdIncidentClosingRunStatuses = newStatusSet("threshold-incident-closing",
		"COMPLETE", "FAILED", "ABORTED", "STOPPED", "ERROR")

	// CapacityReleasingRunStatuses let an expired or rejected capacity
	// reservation bound to the run be deleted. They are TerminalRunStatuses
	// plus STOPPED and CANCELLED, which runs do not take today.
	CapacityReleasingRunStatuses = newStatusSet("capacity-releasing",
		"COMPLETE", "FAILED", "ABORTED", "STOPPED", "CANCELLED")

	// PreExecutionRunStatuses are ActiveRunStatuses prior to controller
	// execution (RESERVED, PENDING, SCHEDULED, SHAKEOUT_REVIEW, QUEUED).
	// Runs with execution_generation > 0 in these statuses are 'bound_idle'.
	PreExecutionRunStatuses = newStatusSet("pre-execution",
		"RESERVED", "PENDING", "SCHEDULED", "SHAKEOUT_REVIEW", "QUEUED")
)

// RegisteredRunStatusSets lists every exported set, for registry tests.
func RegisteredRunStatusSets() []StatusSet {
	return []StatusSet{
		TerminalRunStatuses,
		ActiveRunStatuses,
		ExecutingRunStatuses,
		LoadGeneratingRunStatuses,
		CollectingRunStatuses,
		MonitorReferenceHoldingRunStatuses,
		LiveTableAttachedRunStatuses,
		IdleLeaseReleasableRunStatuses,
		ThresholdIncidentClosingRunStatuses,
		CapacityReleasingRunStatuses,
		PreExecutionRunStatuses,
	}
}
