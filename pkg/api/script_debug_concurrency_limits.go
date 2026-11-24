package api

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/recordbridge"
)

const (
	defaultScriptDebugConcurrencyMaxVUsers      = 50
	hardCeilingScriptDebugConcurrencyVUsers     = 500
	defaultScriptDebugConcurrencyMaxDuration    = 10 * time.Minute
	hardCeilingScriptDebugConcurrencyDuration   = 60 * time.Minute
	defaultScriptDebugConcurrencyMaxIterations  = 100
	hardCeilingScriptDebugConcurrencyIterations = 1000
	defaultScriptDebugConcurrencyMaxPerProject  = 1
	defaultScriptDebugConcurrencyMaxActive      = 2

	defaultScriptDebugConcurrencyMinVUsers        = 2
	defaultScriptDebugConcurrencyMaxRampUpSeconds = 300
	defaultScriptDebugConcurrencyDefaultSampled   = 3
	defaultScriptDebugConcurrencyMinSampled       = 1
	defaultScriptDebugConcurrencyMaxSampled       = 10

	defaultScriptDebugConcurrencyMaxEvents       = 5000
	defaultScriptDebugConcurrencyMaxEventBytes   = 32 << 20
	defaultScriptDebugConcurrencyFailureReserve  = 200
	defaultScriptDebugConcurrencyMaxLogs         = 5000
	defaultScriptDebugConcurrencyMaxLogBytes     = 32 << 20
	defaultScriptDebugConcurrencySummarySchema   = "apexload.script_debug_concurrency_summary.v1"
	defaultScriptDebugConcurrencyExportRunSchema = "apexload.script_debug_concurrency_run.v1"
)

func currentScriptDebugConcurrencyLimits() ScriptDebugConcurrencyLimits {
	maxVUsers := recordbridge.FirstConfiguredPositiveInt(defaultScriptDebugConcurrencyMaxVUsers, "APEXLOAD_DEBUG_CONCURRENCY_MAX_VUSERS")
	if maxVUsers > hardCeilingScriptDebugConcurrencyVUsers {
		maxVUsers = hardCeilingScriptDebugConcurrencyVUsers
	}
	maxDur := recordbridge.FirstConfiguredDuration(
		defaultScriptDebugConcurrencyMaxDuration,
		"APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION_SECONDS",
		"APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION",
	)
	if maxDur > hardCeilingScriptDebugConcurrencyDuration {
		maxDur = hardCeilingScriptDebugConcurrencyDuration
	}
	maxDurSec := int(maxDur / time.Second)
	if maxDurSec < 1 {
		maxDurSec = 1
	}
	maxIters := recordbridge.FirstConfiguredPositiveInt(defaultScriptDebugConcurrencyMaxIterations, "APEXLOAD_DEBUG_CONCURRENCY_MAX_ITERATIONS")
	if maxIters > hardCeilingScriptDebugConcurrencyIterations {
		maxIters = hardCeilingScriptDebugConcurrencyIterations
	}
	maxPerProj := recordbridge.FirstConfiguredPositiveInt(defaultScriptDebugConcurrencyMaxPerProject, "APEXLOAD_DEBUG_CONCURRENCY_MAX_PER_PROJECT")
	maxActive := recordbridge.FirstConfiguredPositiveInt(defaultScriptDebugConcurrencyMaxActive, "APEXLOAD_DEBUG_CONCURRENCY_MAX_ACTIVE")
	return ScriptDebugConcurrencyLimits{
		MaxVUsers:          maxVUsers,
		MaxDurationSeconds: maxDurSec,
		MaxIterations:      maxIters,
		MaxPerProject:      maxPerProj,
		MaxActive:          maxActive,
	}
}

func isConcurrencyDebugProtocolSupported(proto string) bool {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "http", "soap", "websocket", "grpc":
		return true
	default:
		return false
	}
}

// validateConcurrencyStartRequest enforces mutual exclusion with single-user
// debugger controls and isolated sandbox/browser options.
func validateConcurrencyStartRequest(req *ScriptDebugStartRequest) error {
	if req == nil || req.Concurrency == nil {
		return nil
	}
	var bad []string
	checkKey := func(jsonKey string, fallback bool) {
		if req.rawJSONKeys != nil {
			if _, ok := req.rawJSONKeys[jsonKey]; ok {
				bad = append(bad, jsonKey)
				return
			}
		}
		if fallback {
			bad = append(bad, jsonKey)
		}
	}
	checkKey("breakpoints", len(req.Breakpoints) > 0)
	checkKey("start_paused", req.StartPaused)
	checkKey("break_on_failure", req.BreakOnFailure)
	checkKey("iterations", req.Iterations != 0)
	checkKey("browser", req.Browser != nil)
	checkKey("live_table_seeds", len(req.LiveTableSeeds) > 0)
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return fmt.Errorf("concurrency runs cannot set %s", strings.Join(bad, ", "))
}

const (
	defaultScriptDebugSavedRunMaxBytes = 4 << 20
	ceilingScriptDebugSavedRunMaxBytes = 16 << 20
)

func resolveScriptDebugSavedRunMaxBytes() int {
	limit := recordbridge.FirstConfiguredPositiveInt(defaultScriptDebugSavedRunMaxBytes, "APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES")
	if limit > ceilingScriptDebugSavedRunMaxBytes {
		return ceilingScriptDebugSavedRunMaxBytes
	}
	return limit
}
