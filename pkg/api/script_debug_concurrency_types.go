package api

import "time"

// ScriptDebugConcurrencyStop defines when a multi-VUser debug run finishes.
type ScriptDebugConcurrencyStop struct {
	Mode               string `json:"mode"` // "duration" | "iterations"
	DurationSeconds    int    `json:"duration_seconds,omitempty"`
	IterationsPerVUser int    `json:"iterations_per_vuser,omitempty"`
}

// ScriptDebugConcurrencyCapture controls full action evidence sampling.
type ScriptDebugConcurrencyCapture struct {
	SampledVUsers *int `json:"sampled_vusers,omitempty"` // 1..10, <= vusers (default 3)
}

// ScriptDebugConcurrencyOptions configures an isolated multi-VUser debug run
// on ScriptDebugStartRequest.
type ScriptDebugConcurrencyOptions struct {
	VUsers        int                           `json:"vusers"`
	Stop          ScriptDebugConcurrencyStop    `json:"stop"`
	RampUpSeconds int                           `json:"ramp_up_seconds,omitempty"`
	ThinkTime     string                        `json:"think_time,omitempty"` // "script" (default) | "ignore"
	Capture       ScriptDebugConcurrencyCapture `json:"capture,omitempty"`
}

// ScriptDebugConcurrencyLimits reports the server-configured ceilings for
// multi-VUser debug sessions.
type ScriptDebugConcurrencyLimits struct {
	MaxVUsers          int `json:"max_vusers"`
	MaxDurationSeconds int `json:"max_duration_seconds"`
	MaxIterations      int `json:"max_iterations"`
	MaxPerProject      int `json:"max_per_project"`
	MaxActive          int `json:"max_active"`
}

// ScriptDebugConcurrencyEffectiveSettings echoes the load-equivalent runtime
// settings that a multi-VUser debug session will use.
type ScriptDebugConcurrencyEffectiveSettings struct {
	Pacing                 string   `json:"pacing"`
	ThinkTime              string   `json:"think_time"`
	IterationCap           int      `json:"iteration_cap"`
	IterationCapOverridden bool     `json:"iteration_cap_overridden"`
	ErrorHandling          string   `json:"error_handling"`
	LogLevel               string   `json:"log_level"`
	NetworkProfile         string   `json:"network_profile"`
	RuntimeOverrideFields  []string `json:"runtime_override_fields,omitempty"`
}

// ScriptDebugConcurrencyDataRequirement summarizes one unique parameter's row
// demand vs bounded debug supply.
type ScriptDebugConcurrencyDataRequirement struct {
	Parameter        string `json:"parameter"`
	DataSource       string `json:"data_source,omitempty"`
	RowsNeeded       any    `json:"rows_needed"` // integer or "unbounded"
	RowsAvailable    int    `json:"rows_available"`
	ExhaustionPolicy string `json:"exhaustion_policy"`
}

// ScriptDebugConcurrencyPreflightResponse reports resolved limits, settings,
// data requirements, warnings, and blocking issues without starting a session.
type ScriptDebugConcurrencyPreflightResponse struct {
	Valid             bool                                    `json:"valid"`
	Issues            []string                                `json:"issues,omitempty"`
	Warnings          []string                                `json:"warnings,omitempty"`
	Preflight         *ReplayPreflight                        `json:"preflight,omitempty"`
	Limits            ScriptDebugConcurrencyLimits            `json:"limits"`
	EffectiveSettings ScriptDebugConcurrencyEffectiveSettings `json:"effective_settings"`
	DataRequirements  []ScriptDebugConcurrencyDataRequirement `json:"data_requirements,omitempty"`
}

// ScriptDebugConcurrencyProgress reports throttled live execution metrics for
// an active multi-VUser debug run.
type ScriptDebugConcurrencyProgress struct {
	Phase               string  `json:"phase"` // "preparing" | "ramping" | "steady" | "stopping" | "finalizing"
	ElapsedMs           float64 `json:"elapsed_ms"`
	DurationMs          float64 `json:"duration_ms,omitempty"`
	PlannedVUsers       int     `json:"planned_vusers"`
	StartedVUsers       int     `json:"started_vusers"`
	ActiveVUsers        int     `json:"active_vusers"`
	IterationsCompleted int64   `json:"iterations_completed"`
	Requests            int64   `json:"requests"`
	Failures            int64   `json:"failures"`
	Transactions        int64   `json:"transactions"`
	RequestsPerSec      float64 `json:"requests_per_sec"`
	ErrorsPerSec        float64 `json:"errors_per_sec"`
}

// ScriptDebugSessionConcurrency lives on ScriptDebugSession when Mode is
// "concurrency".
type ScriptDebugSessionConcurrency struct {
	Config   ScriptDebugConcurrencyOptions   `json:"config"`
	Progress *ScriptDebugConcurrencyProgress `json:"progress,omitempty"`
	Summary  *ScriptDebugConcurrencySummary  `json:"summary,omitempty"`
}

// ScriptDebugConcurrencyVUserStats summarizes virtual user lifecycle counts.
type ScriptDebugConcurrencyVUserStats struct {
	Planned      int `json:"planned"`
	Started      int `json:"started"`
	PeakActive   int `json:"peak_active"`
	InitFailures int `json:"init_failures"`
}

// ScriptDebugConcurrencyIterationStats summarizes iteration lifecycle counts.
type ScriptDebugConcurrencyIterationStats struct {
	Expected    int64 `json:"expected,omitempty"`
	Started     int64 `json:"started"`
	Completed   int64 `json:"completed"`
	Passed      int64 `json:"passed"`
	Failed      int64 `json:"failed"`
	Interrupted int64 `json:"interrupted"`
}

// ScriptDebugConcurrencyTotals reports action-phase aggregate volume and rates.
type ScriptDebugConcurrencyTotals struct {
	Requests               int64   `json:"requests"`
	RequestFailures        int64   `json:"request_failures"`
	RequestInterrupted     int64   `json:"request_interrupted"`
	Transactions           int64   `json:"transactions"`
	TransactionFailures    int64   `json:"transaction_failures"`
	TransactionInterrupted int64   `json:"transaction_interrupted"`
	ErrorRate              float64 `json:"error_rate"`
	BytesSent              int64   `json:"bytes_sent"`
	BytesReceived          int64   `json:"bytes_received"`
	ThroughputRPS          float64 `json:"throughput_rps"`
	SteadyStateRPS         float64 `json:"steady_state_rps"`
}

// ScriptDebugConcurrencyMetricRow summarizes counts, bytes, error rate, and
// percentiles for one transaction or request row tagged by phase.
type ScriptDebugConcurrencyMetricRow struct {
	Name              string           `json:"name"`
	Phase             string           `json:"phase"`
	Count             int64            `json:"count"`
	Failures          int64            `json:"failures"`
	Interrupted       int64            `json:"interrupted"`
	MinMs             float64          `json:"min_ms"`
	AvgMs             float64          `json:"avg_ms"`
	P50Ms             float64          `json:"p50_ms"`
	P90Ms             float64          `json:"p90_ms"`
	P95Ms             float64          `json:"p95_ms"`
	P99Ms             float64          `json:"p99_ms"`
	MaxMs             float64          `json:"max_ms"`
	Bytes             int64            `json:"bytes"`
	PercentileQuality string           `json:"percentile_quality,omitempty"`
	ErrorBreakdown    map[string]int64 `json:"error_breakdown,omitempty"`
}

// ScriptDebugConcurrencyVUserFirstError records a VUser's earliest error.
type ScriptDebugConcurrencyVUserFirstError struct {
	OffsetMs float64 `json:"offset_ms"`
	Action   string  `json:"action"`
	Phase    string  `json:"phase,omitempty"`
	Message  string  `json:"message"`
}

// ScriptDebugConcurrencyVUserRow summarizes one virtual user's execution.
type ScriptDebugConcurrencyVUserRow struct {
	VUserID             int                                    `json:"vuser_id"`
	Sampled             bool                                   `json:"sampled"`
	InitFailed          bool                                   `json:"init_failed,omitempty"`
	InitError           string                                 `json:"init_error,omitempty"`
	IterationsCompleted int64                                  `json:"iterations_completed"`
	IterationsFailed    int64                                  `json:"iterations_failed"`
	Requests            int64                                  `json:"requests"`
	Failures            int64                                  `json:"failures"`
	AvgIterationMs      float64                                `json:"avg_iteration_ms"`
	FirstError          *ScriptDebugConcurrencyVUserFirstError `json:"first_error,omitempty"`
}

// ScriptDebugConcurrencyErrorGroup groups failures across VUsers.
type ScriptDebugConcurrencyErrorGroup struct {
	Class             string   `json:"class"`
	Action            string   `json:"action"`
	Phase             string   `json:"phase,omitempty"`
	StatusCode        int      `json:"status_code,omitempty"`
	Message           string   `json:"message"`
	Count             int64    `json:"count"`
	VUsersAffected    []int    `json:"vusers_affected,omitempty"`
	FirstSeenOffsetMs float64  `json:"first_seen_offset_ms"`
	LastSeenOffsetMs  float64  `json:"last_seen_offset_ms"`
	SampleEventIDs    []string `json:"sample_event_ids,omitempty"`
}

// ScriptDebugConcurrencyTimelinePoint holds one 1-second execution bucket.
type ScriptDebugConcurrencyTimelinePoint struct {
	SecondOffset      int       `json:"second_offset"`
	Timestamp         time.Time `json:"timestamp"`
	ActiveVUsers      int       `json:"active_vusers"`
	Requests          int64     `json:"requests"`
	Failures          int64     `json:"failures"`
	Transactions      int64     `json:"transactions"`
	RequestP95Ms      float64   `json:"request_p95_ms"`
	PercentileQuality string    `json:"percentile_quality,omitempty"`
}

// ScriptDebugConcurrencyEvidenceStats records retained vs dropped evidence.
type ScriptDebugConcurrencyEvidenceStats struct {
	SampledVUserIDs       []int `json:"sampled_vuser_ids,omitempty"`
	EventsRetained        int   `json:"events_retained"`
	EventsDropped         int   `json:"events_dropped"`
	FailureEventsRetained int   `json:"failure_events_retained"`
	FailureEventsDropped  int   `json:"failure_events_dropped"`
	LogsRetained          int   `json:"logs_retained"`
	LogsDropped           int   `json:"logs_dropped"`
}

// ScriptDebugConcurrencyReconciliation compares sink totals against the engine
// run result and completed iterations counter.
type ScriptDebugConcurrencyReconciliation struct {
	Status                    string `json:"status"` // "consistent" | "engine_metrics_dropped" | "inconsistent"
	Note                      string `json:"note,omitempty"`
	SinkTransactions          int64  `json:"sink_transactions"`
	EngineTransactions        int64  `json:"engine_transactions"`
	SinkTransactionFailures   int64  `json:"sink_transaction_failures"`
	EngineTransactionErrors   int64  `json:"engine_transaction_errors"`
	SinkIterationsCompleted   int64  `json:"sink_iterations_completed"`
	EngineIterationsCompleted int64  `json:"engine_iterations_completed"`
	EngineDroppedResults      int64  `json:"engine_dropped_results"`
}

// ScriptDebugConcurrencySummary is the terminal summary report for a
// multi-VUser debug session (`apexload.script_debug_concurrency_summary.v1`).
type ScriptDebugConcurrencySummary struct {
	Schema          string                                `json:"schema"`
	Outcome         string                                `json:"outcome"` // "passed" | "failed" | "stopped"
	OutcomeReasons  []string                              `json:"outcome_reasons,omitempty"`
	Config          ScriptDebugConcurrencyOptions         `json:"config"`
	ScriptID        string                                `json:"script_id,omitempty"`
	ScriptName      string                                `json:"script_name,omitempty"`
	ContentRevision string                                `json:"content_revision,omitempty"`
	ContentHash     string                                `json:"content_hash,omitempty"`
	StartedAt       *time.Time                            `json:"started_at,omitempty"`
	CompletedAt     *time.Time                            `json:"completed_at,omitempty"`
	ElapsedMs       float64                               `json:"elapsed_ms"`
	RampUpMs        float64                               `json:"ramp_up_ms,omitempty"`
	SteadyStateMs   float64                               `json:"steady_state_ms,omitempty"`
	VUsers          ScriptDebugConcurrencyVUserStats      `json:"vusers"`
	Iterations      ScriptDebugConcurrencyIterationStats  `json:"iterations"`
	Totals          ScriptDebugConcurrencyTotals          `json:"totals"`
	Transactions    []ScriptDebugConcurrencyMetricRow     `json:"transactions,omitempty"`
	Requests        []ScriptDebugConcurrencyMetricRow     `json:"requests,omitempty"`
	VUserRows       []ScriptDebugConcurrencyVUserRow      `json:"vuser_rows,omitempty"`
	ErrorGroups     []ScriptDebugConcurrencyErrorGroup    `json:"error_groups,omitempty"`
	ErrorsTruncated bool                                  `json:"errors_truncated,omitempty"`
	Timeline        []ScriptDebugConcurrencyTimelinePoint `json:"timeline,omitempty"`
	Evidence        ScriptDebugConcurrencyEvidenceStats   `json:"evidence"`
	Reconciliation  ScriptDebugConcurrencyReconciliation  `json:"reconciliation"`
	Caveats         []string                              `json:"caveats,omitempty"`
	Warnings        []string                              `json:"warnings,omitempty"`
}
