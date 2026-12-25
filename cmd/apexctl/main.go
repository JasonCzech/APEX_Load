package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

var apexctlCommandHandlers = map[string]func(){
	"run":          runTest,
	"brief":        briefCmd,
	"report":       reportCmd,
	"ci":           ciCmd,
	"script":       scriptCmd,
	"status":       statusCmd,
	"wait":         waitCmd,
	"archive":      archiveCmd,
	"record":       recordCmd,
	"record-agent": recordAgentCmd,
	"github":       githubCmd,
	"import":       importCmd,
	"library":      libraryCmd,
	"prepare":      prepareCmd,
	"schedule":     scheduleCmd,
	"monitor":      monitorCmd,
	"analysis":     analysisCmd,
	"rca":          rcaCmd,
	"qa":           qaCmd,
	"prometheus":   prometheusCmd,
	"dynatrace":    dynatraceCmd,
	"elastic":      elasticCmd,
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	loadLocalDotEnv()

	if len(os.Args) < 2 {
		printUsage()
		os.Exit(exitCodeUsageOrConfiguration)
	}

	if handler, ok := apexctlCommandHandlers[os.Args[1]]; ok {
		handler()
		return
	}
	switch os.Args[1] {
	case "version":
		info := buildinfo.Get()
		fmt.Printf("apexctl %s (%s, %s)\n", info.DisplayVersion, firstNonEmptyCLI(info.Commit, "unknown"), firstNonEmptyCLI(info.BuildTime, "unknown"))
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(exitCodeUsageOrConfiguration)
	}
}

func loadLocalDotEnv() {
	appEnv := strings.ToLower(strings.TrimSpace(os.Getenv("APEXLOAD_ENV")))
	if appEnv == "production" || appEnv == "prod" {
		return
	}
	if err := config.LoadDotEnv(".env"); err != nil {
		if os.IsNotExist(err) {
			return
		}
		slog.Warn("failed to load local .env", "err", err)
	}
}

func runTest() {
	args := parseRunArgs(os.Args[2:])
	if args.err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", args.err)
		os.Exit(exitCodeUsageOrConfiguration)
	}
	if args.help {
		printUsage()
		return
	}

	if args.script == "" {
		fmt.Fprintln(os.Stderr, "error: --script is required")
		os.Exit(exitCodeUsageOrConfiguration)
	}

	script, cliRedaction, err := loadScriptForCLIExecution(args.script, args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error preparing script: %s\n", scrubCLIText(err.Error(), cliRedaction))
		os.Exit(exitCodeUsageOrConfiguration)
	}
	cliRedaction, err = withRuntimeOverrideCredentialRedaction(cliRedaction, args.runtimeOverrides)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err.Error())
		os.Exit(exitCodeUsageOrConfiguration)
	}
	if overrides := args.runtimeOverrides; overrides != nil {
		for _, field := range overrides.unknownFields {
			fmt.Fprintf(os.Stderr, "warning: runtime overrides field %s is not one this apexctl knows; it is sent as given, and a controller that does not know it refuses the run (exit 2), or ignores it if it predates that check\n", scrubCLIText(field, cliRedaction))
		}
		for _, field := range overrides.unvaluedFields {
			fmt.Fprintln(os.Stderr, unvaluedOverrideFieldWarning(scrubCLIText(field, cliRedaction)))
		}
	}
	if warning := runtimeOverrideServiceAccountWarning(args); warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}
	goalConfig := resolveGoalConfig(script, args)
	if args.api == "" && goalConfig != nil && len(goalConfig.TransactionRules) > 0 {
		fmt.Fprintln(os.Stderr, "error: transaction SLA rules require --api because they are evaluated from the complete durable archive")
		os.Exit(exitCodeUsageOrConfiguration)
	}

	var result *engine.RunResult
	var apiResult *ApiTestResult
	var runErr error
	var slaSummary *SLASummary

	if args.api != "" {
		scriptBody, err := marshalScriptForUpload(script)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error preparing upload script: %s\n", scrubCLIText(err.Error(), cliRedaction))
			os.Exit(exitCodeUsageOrConfiguration)
		}
		client := NewApiClientWithAuth(args.api, args.apiKey, args.bearerToken)
		client.PollTimeout = args.timeout
		client.TelemetryPolicy = args.telemetryPolicy
		client.TelemetryBudgetPolicy = args.telemetryBudgetPolicy
		client.BrowserPolicy = args.browserPolicy
		client.JourneyPolicy = args.journeyPolicy
		if args.runtimeOverrides != nil {
			client.RuntimeSettings = args.runtimeOverrides.raw
		}
		// The controller knows the count of a run that names none: --runtime-overrides
		// may bring a device list of its own.
		vusers := 0
		if args.vusersGiven {
			vusers = args.vusers
		}
		apiResult, runErr = client.RunPreparedTest(args.script, scriptBody, vusers, args.duration.String(), args.rampUp.String(), args.format, goalConfig)
		if apiResult != nil {
			slaSummary = apiResult.SLASummary
		}
	} else {
		resolvedSLA, slaErr := resolveLocalTransactionSLA(script, args.runtimeOverrides)
		if slaErr != nil {
			fmt.Fprintf(os.Stderr, "error: %s\n", slaErr)
			os.Exit(exitCodeUsageOrConfiguration)
		}
		vusers := scriptVUsers(script, args.vusers, args.vusersGiven)
		eng, err := newCLIRunEngine(script, vusers, args.duration, args.rampUp, cliRedaction)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error creating engine: %s\n", scrubCLIText(err.Error(), cliRedaction))
			os.Exit(exitCodeUsageOrConfiguration)
		}

		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		if args.format != "json" {
			fmt.Printf("Starting test: %s\n", scrubCLIText(script.Name, cliRedaction))
			fmt.Printf("  Protocol: %s\n", script.Protocol)
			fmt.Printf("  VUsers:   %d\n", vusers)
			fmt.Printf("  Duration: %s\n", args.duration)
			if args.rampUp > 0 {
				fmt.Printf("  Ramp-up:  %s\n", args.rampUp)
			}
			if line := localTransactionSLASummary(resolvedSLA); line != "" {
				fmt.Printf("  SLA:      %s\n", line)
			}
			fmt.Println()
		}

		result, runErr = eng.Run(ctx)
		slaSummary = evaluateLocalSLA(result, goalConfig)
	}

	if runErr != nil {
		runErr = scrubRunError(runErr, cliRedaction)
	}

	var evidenceErr error
	if args.junit != "" {
		evidenceErr = writeRedactedRunJUnit(args, script, cliRedaction, result, apiResult, slaSummary, runErr)
		if evidenceErr != nil {
			fmt.Fprintf(os.Stderr, "error: %s\n", scrubCLIText(evidenceErr.Error(), cliRedaction))
		}
	}

	if args.format == "json" {
		out := map[string]any{
			"status": testRunOutcome(args.api != "", apiTestStatus(apiResult), slaSummary != nil && slaSummary.Breached, runErr),
		}
		if slaSummary != nil && slaSummary.Incomplete {
			out["sla_incomplete"] = true
		}
		if slaSummary != nil && len(slaSummary.DeviceNotes) > 0 {
			out["device_notes"] = slaSummary.DeviceNotes
		}
		if slaSummary != nil && (slaSummary.Evaluated || slaSummary.Breached) {
			out["sla_evaluated"] = true
			out["sla_breached"] = slaSummary.Breached
			if len(slaSummary.Details) > 0 {
				out["sla_details"] = slaSummary.Details
			}
		}
		if slaSummary != nil && len(slaSummary.Notes) > 0 {
			out["sla_notes"] = slaSummary.Notes
		}
		if slaSummary != nil && len(slaSummary.TransactionRuleResults) > 0 {
			out["transaction_rule_results"] = slaSummary.TransactionRuleResults
		}
		if slaSummary != nil && len(slaSummary.TransactionResponseTimeSLAResults) > 0 {
			out["transaction_response_time_sla_results"] = slaSummary.TransactionResponseTimeSLAResults
		}
		if slaSummary != nil && len(slaSummary.MetricSLAResults) > 0 {
			out["metric_sla_results"] = slaSummary.MetricSLAResults
		}
		if slaSummary != nil && slaSummary.Breached {
			if runErr != nil {
				out["error"] = runErr.Error()
			} else {
				out["error"] = "SLA thresholds breached"
			}
		} else if runErr != nil {
			out["error"] = runErr.Error()
		}
		if result != nil {
			out["duration_ms"] = result.Duration.Milliseconds()
			out["transactions"] = result.TotalTransactions
			out["errors"] = result.TotalErrors
			out["tps"] = result.FinalSnapshot.TPS
			if versions := httpVersionSummaryJSON(result.FinalSnapshot.HTTPVersions); versions != nil {
				out["http_versions"] = versions
			}
			if len(result.JavaVMPlacements) > 0 {
				out["java_vm"] = result.JavaVMPlacements
			}
			if result.FinalSnapshot.LLM != nil && result.FinalSnapshot.LLM.Requests > 0 {
				out["llm"] = result.FinalSnapshot.LLM.NumbersOnly()
			}
		} else if apiResult != nil {
			if apiResult.TestID != "" {
				out["test_id"] = apiResult.TestID
			}
			if apiResult.Status != "" {
				out["test_status"] = apiResult.Status
			}
			out["duration_ms"] = apiResult.Duration.Milliseconds()
			out["transactions"] = apiResult.TotalTransactions
			out["errors"] = apiResult.TotalErrors
			out["tps"] = apiResult.FinalSnapshot.TPS
			if versions := httpVersionSummaryJSON(apiResult.FinalSnapshot.HTTPVersions); versions != nil {
				out["http_versions"] = versions
			}
			if apiResult.FinalSnapshot.LLM != nil && apiResult.FinalSnapshot.LLM.Requests > 0 {
				out["llm"] = apiResult.FinalSnapshot.LLM.NumbersOnly()
			}
		}

		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))

		if evidenceErr != nil {
			os.Exit(exitCodeUsageOrConfiguration)
		}
		if code := testRunExitCode(args.api != "", apiTestStatus(apiResult), slaSummary != nil && slaSummary.Breached, runErr); code != exitCodeSuccess {
			os.Exit(code)
		}
		return
	}
	if runErr != nil && result == nil && (apiResult == nil || !isTerminalStatus(apiResult.Status)) {
		fmt.Fprintf(os.Stderr, "test failed: %v\n", runErr)
		if evidenceErr != nil {
			os.Exit(exitCodeUsageOrConfiguration)
		}
		os.Exit(testRunExitCode(args.api != "", apiTestStatus(apiResult), false, runErr))
	}

	fmt.Println("\n=== Test Complete ===")
	if result != nil {
		fmt.Printf("  Duration:     %s\n", result.Duration.Round(time.Millisecond))
		fmt.Printf("  Transactions: %d\n", result.TotalTransactions)
		fmt.Printf("  Errors:       %d\n", result.TotalErrors)
		if result.TotalTransactions > 0 {
			errorPct := float64(result.TotalErrors) / float64(result.TotalTransactions) * 100
			fmt.Printf("  Error Rate:   %.2f%%\n", errorPct)
		}
		snap := result.FinalSnapshot
		if snap.Transactions > 0 {
			fmt.Printf("  TPS:          %.1f\n", snap.TPS)
		}
		for _, line := range httpVersionSummaryLines(snap.HTTPVersions) {
			fmt.Println(line)
		}
		for _, line := range javaVMSummaryLines(result.JavaVMPlacements) {
			fmt.Println(line)
		}
		if snap.LLM != nil && snap.LLM.Requests > 0 {
			fmt.Printf("  LLM Requests: %d (completed=%d, failed=%d, throttled_429=%d, truncated=%d, refused=%d)\n",
				snap.LLM.Requests, snap.LLM.SuccessfulRequests, snap.LLM.FailedRequests,
				snap.LLM.ThrottledRequests, snap.LLM.TruncatedRequests, snap.LLM.ContentFilterRequests)
			fmt.Printf("  LLM TTFT ms:  p50=%.1f p95=%.1f p99=%.1f\n",
				snap.LLM.P50TTFTMs, snap.LLM.P95TTFTMs, snap.LLM.P99TTFTMs)
			fmt.Printf("  LLM TPOT ms:  p50=%.1f p95=%.1f p99=%.1f\n",
				snap.LLM.P50TPOTMs, snap.LLM.P95TPOTMs, snap.LLM.P99TPOTMs)
			fmt.Printf("  LLM Tokens:   prompt=%d completion=%d total=%d\n",
				snap.LLM.PromptTokens, snap.LLM.CompletionTokens, snap.LLM.TotalTokens)
		}
	} else if apiResult != nil {
		fmt.Printf("  Duration:     %s\n", apiResult.Duration.Round(time.Millisecond))
		fmt.Printf("  Transactions: %d\n", apiResult.TotalTransactions)
		fmt.Printf("  Errors:       %d\n", apiResult.TotalErrors)
		if apiResult.TotalTransactions > 0 {
			errorPct := float64(apiResult.TotalErrors) / float64(apiResult.TotalTransactions) * 100
			fmt.Printf("  Error Rate:   %.2f%%\n", errorPct)
		}
		fmt.Printf("  TPS:          %.1f\n", apiResult.FinalSnapshot.TPS)
		for _, line := range httpVersionSummaryLines(apiResult.FinalSnapshot.HTTPVersions) {
			fmt.Println(line)
		}
	}
	if slaSummary != nil {
		for _, note := range slaSummary.DeviceNotes {
			fmt.Printf("  Devices:      %s\n", cliSafeText(note, 512))
		}
	}
	if slaSummary != nil && (slaSummary.Evaluated || slaSummary.Breached || slaSummary.Incomplete || len(slaSummary.Notes) > 0 || len(slaSummary.TransactionResponseTimeSLAResults) > 0 || len(metricSLAResultLines(slaSummary.MetricSLAResults)) > 0) {
		status := "not evaluated"
		if slaSummary.Evaluated || slaSummaryJudgedMetricSLA(slaSummary) {
			status = "passing"
		}
		if slaSummary.Incomplete {
			status = "incomplete"
		}
		if slaSummary.Breached {
			status = "breached"
		}
		fmt.Printf("  SLA:          %s\n", status)
		for _, detail := range slaSummary.Details {
			fmt.Printf("    - %s\n", detail)
		}
		for _, note := range slaSummary.Notes {
			fmt.Printf("    - %s\n", note)
		}
		for _, row := range slaSummary.TransactionResponseTimeSLAResults {
			fmt.Printf("    - %s / %s: <= %.0f ms (>= %.6g%%) [%s]\n", row.Group, firstNonEmptyCLI(row.Transaction, "All transactions"), row.ThresholdMs, row.RequiredMetPct, responseTimeSLAStatus(row))
		}
		for _, line := range metricSLAResultLines(slaSummary.MetricSLAResults) {
			fmt.Printf("    - %s\n", line)
		}
	}
	if evidenceErr != nil {
		os.Exit(exitCodeUsageOrConfiguration)
	}
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "test failed: %v\n", runErr)
		os.Exit(testRunExitCode(args.api != "", apiTestStatus(apiResult), false, runErr))
	}
	if slaSummary != nil && slaSummary.Breached {
		os.Exit(exitCodeTestFailure)
	}
}

func apiTestStatus(result *ApiTestResult) string {
	if result == nil {
		return ""
	}
	return result.Status
}

// scrubRunError rebuilds a run error from its scrubbed text, keeping the
// input or configuration classification that decides the exit code.
func scrubRunError(err error, rc *engine.RedactionConfig) error {
	var incomplete *slaIncompleteError
	if errors.As(err, &incomplete) {
		// Fixed text with no run data; its type decides exit 1.
		return err
	}
	scrubbed := errors.New(scrubCLIText(err.Error(), rc))
	var configurationErr *cliConfigurationError
	if errors.As(err, &configurationErr) {
		return &cliConfigurationError{cause: scrubbed}
	}
	var inputErr *cliInputError
	if errors.As(err, &inputErr) {
		return &cliInputError{cause: scrubbed}
	}
	return scrubbed
}

// newCLIRunEngine builds the engine for a run on this machine (apexctl run
// without --api, and local apexctl ci). The CLI redaction config goes to the
// engine so run evidence redacts script and --env literals exactly when
// config.log.redact_run_evidence is on.
func newCLIRunEngine(script *dsl.Script, vusers int, duration, rampUp time.Duration, cliRedaction *engine.RedactionConfig) (*engine.Engine, error) {
	return engine.New(engine.Config{
		Script:          script,
		VUsers:          vusers,
		Duration:        duration,
		RampUp:          rampUp,
		RedactionConfig: cliRedaction,
	})
}

// scriptVUsers is the VUser count of a run of the script: the one the user
// gave, else one per device of its device list, else the default.
func scriptVUsers(script *dsl.Script, vusers int, given bool) int {
	if devices := dsl.AppiumDevices(script); !given && len(devices) > 0 {
		return len(devices)
	}
	return vusers
}

// flagGiven reports whether the command line set one of the flags.
func flagGiven(flags *flag.FlagSet, names ...string) bool {
	given := false
	flags.Visit(func(set *flag.Flag) { given = given || slices.Contains(names, set.Name) })
	return given
}

type runArgs struct {
	err                      error
	help                     bool
	script                   string
	api                      string
	apiKey                   string
	bearerToken              string
	baseURL                  string
	format                   string
	junit                    string
	vusers                   int
	vusersGiven              bool
	duration                 time.Duration
	rampUp                   time.Duration
	timeout                  time.Duration
	env                      map[string]string
	p95LatencyMs             *float64
	maxErrorPct              *float64
	maxAvgServerProcessingMs *float64
	maxAvgTransferMs         *float64
	maxErrorCount            *int
	transactionRules         []runcontract.TransactionSLARule
	transactionRulesFile     string
	telemetryPolicy          string
	telemetryBudgetPolicy    string
	browserPolicyRaw         string
	journeyPolicyRaw         string
	browserPolicy            *runcontract.AnalysisPolicySelection
	journeyPolicy            *runcontract.AnalysisPolicySelection
	runtimeOverridesSource   runtimeOverrideSource
	runtimeOverrides         *cliRuntimeOverrides
}

type envAssignments map[string]string

func (values envAssignments) String() string { return "key=value" }

func (values envAssignments) Set(raw string) error {
	key, value, ok := parseEnvAssignment(raw)
	if !ok {
		return fmt.Errorf("invalid environment assignment %q; expected key=value", raw)
	}
	values[key] = value
	return nil
}

func parseRunArgs(args []string) runArgs {
	r := runArgs{
		api:         strings.TrimSpace(os.Getenv("APEXLOAD_API")),
		apiKey:      strings.TrimSpace(os.Getenv("APEXLOAD_API_KEY")),
		bearerToken: strings.TrimSpace(os.Getenv("APEXLOAD_BEARER_TOKEN")),
		vusers:      10,
		duration:    60 * time.Second,
		format:      "text",
		env:         make(map[string]string),
	}
	flags := flag.NewFlagSet("apexctl run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&r.help, "help", false, "show help")
	flags.BoolVar(&r.help, "h", false, "show help")
	flags.StringVar(&r.script, "script", "", "script path")
	flags.StringVar(&r.script, "s", "", "script path")
	flags.StringVar(&r.api, "api", r.api, "controller URL")
	flags.StringVar(&r.apiKey, "api-key", r.apiKey, "API key")
	flags.StringVar(&r.bearerToken, "bearer-token", r.bearerToken, "bearer token")
	flags.StringVar(&r.baseURL, "base-url", "", "base URL")
	flags.Var(envAssignments(r.env), "env", "environment key=value")
	flags.StringVar(&r.format, "format", r.format, "output format")
	flags.StringVar(&r.junit, "junit", "", "JUnit output")
	flags.IntVar(&r.vusers, "vusers", r.vusers, "virtual users")
	flags.IntVar(&r.vusers, "v", r.vusers, "virtual users")
	flags.DurationVar(&r.duration, "duration", r.duration, "duration")
	flags.DurationVar(&r.duration, "d", r.duration, "duration")
	flags.DurationVar(&r.rampUp, "ramp-up", 0, "ramp up")
	flags.DurationVar(&r.rampUp, "r", 0, "ramp up")
	flags.DurationVar(&r.timeout, "timeout", 0, "controller wait timeout")
	floatPointerFlag(flags, "p95-latency-ms", &r.p95LatencyMs)
	floatPointerFlag(flags, "max-error-pct", &r.maxErrorPct)
	floatPointerFlag(flags, "max-avg-server-processing-ms", &r.maxAvgServerProcessingMs)
	floatPointerFlag(flags, "max-avg-transfer-ms", &r.maxAvgTransferMs)
	flags.Func("max-error-count", "maximum error count", func(raw string) error {
		value, err := strconv.Atoi(raw)
		if err != nil {
			return err
		}
		r.maxErrorCount = &value
		return nil
	})
	flags.Func("transaction-rule", "exact transaction SLA rule: transaction|metric|comparator|threshold|severity", func(raw string) error {
		rule, err := parseTransactionSLARule(raw)
		if err != nil {
			return err
		}
		r.transactionRules = append(r.transactionRules, rule)
		return nil
	})
	flags.StringVar(&r.transactionRulesFile, "transaction-rules-file", "", "JSON transaction SLA rule file")
	flags.StringVar(&r.telemetryPolicy, "telemetry-policy", "", "judge the run by this project telemetry acceptance policy (its ID) instead of the project's default")
	flags.StringVar(&r.telemetryBudgetPolicy, "telemetry-budget-policy", "", "set the run's live telemetry budgets from this project telemetry budget policy (its ID) instead of the system threshold settings")
	flags.StringVar(&r.browserPolicyRaw, "browser-policy", "", "pin this project browser policy revision (<id>@<revision> or project_default) for the run")
	flags.StringVar(&r.journeyPolicyRaw, "journey-policy", "", "pin this project journey policy revision (<id>@<revision> or project_default) for the run")
	// The override flags are counted, not just read: a blank value is refused
	// rather than taken as "no overrides", and a repeat is refused rather
	// than silently keeping the last one.
	inlineOverrideFlags, fileOverrideFlags := 0, 0
	flags.Func("runtime-overrides", "runtime settings override JSON object for the run", func(raw string) error {
		inlineOverrideFlags++
		r.runtimeOverridesSource.inline, r.runtimeOverridesSource.inlineGiven = raw, true
		return nil
	})
	flags.Func("runtime-overrides-file", "file (or - for standard input) holding a runtime settings override JSON object for the run", func(raw string) error {
		fileOverrideFlags++
		r.runtimeOverridesSource.path, r.runtimeOverridesSource.pathGiven = raw, true
		return nil
	})
	flags.BoolVar(&r.runtimeOverridesSource.allowUnknown, "allow-unknown-runtime-overrides", false, "send runtime override fields this apexctl does not know (for a newer controller)")
	err := flags.Parse(args)
	r.vusersGiven = flagGiven(flags, "vusers", "v")
	if err != nil {
		r.err = err
	} else if inlineOverrideFlags > 1 || fileOverrideFlags > 1 {
		r.err = fmt.Errorf("give --runtime-overrides or --runtime-overrides-file once")
	} else if flags.NArg() != 0 {
		r.err = fmt.Errorf("unexpected argument %q", flags.Arg(0))
	} else if r.vusers <= 0 {
		r.err = fmt.Errorf("--vusers must be greater than zero")
	} else if r.duration <= 0 {
		r.err = fmt.Errorf("--duration must be greater than zero")
	} else if r.rampUp < 0 {
		r.err = fmt.Errorf("--ramp-up cannot be negative")
	} else if r.timeout < 0 {
		r.err = fmt.Errorf("--timeout cannot be negative")
	} else if err := validateCLIOutputFormat(r.format); err != nil {
		r.err = err
	} else if err := validateCLIControllerURL(r.api); err != nil {
		r.err = err
	} else if err := validateSLAThresholdValues(
		r.p95LatencyMs,
		r.maxErrorPct,
		r.maxAvgServerProcessingMs,
		r.maxAvgTransferMs,
		r.maxErrorCount,
	); err != nil {
		r.err = err
	} else if err := mergeTransactionSLARuleFile(&r); err != nil {
		r.err = err
	} else if err := runcontract.ValidateTransactionSLARules(r.transactionRules); err != nil {
		r.err = fmt.Errorf("invalid transaction SLA rule: %w", err)
	} else if policy := strings.TrimSpace(r.telemetryPolicy); policy != "" && policy != "project_default" && strings.TrimSpace(r.api) == "" {
		r.err = fmt.Errorf("--telemetry-policy requires --api: a local run has no telemetry acceptance policy")
	} else if policy := strings.TrimSpace(r.telemetryBudgetPolicy); policy != "" && policy != "project_default" && strings.TrimSpace(r.api) == "" {
		r.err = fmt.Errorf("--telemetry-budget-policy requires --api: a local run has no telemetry budget policy")
	} else if bp, _, err := parseAnalysisPolicyFlag("--browser-policy", r.browserPolicyRaw); err != nil {
		r.err = err
	} else if bp != nil && strings.TrimSpace(r.api) == "" {
		r.err = fmt.Errorf("--browser-policy requires --api: a local run has no browser policy")
	} else if jp, _, err := parseAnalysisPolicyFlag("--journey-policy", r.journeyPolicyRaw); err != nil {
		r.err = err
	} else if jp != nil && strings.TrimSpace(r.api) == "" {
		r.err = fmt.Errorf("--journey-policy requires --api: a local run has no journey policy")
	} else if r.timeout == 0 {
		r.browserPolicy = bp
		r.journeyPolicy = jp
		// The default also covers a finished run's SLA outcome that is still
		// pending while its archive finalizes.
		r.timeout = r.duration + 30*time.Minute + slaStatusPendingWait
	} else {
		r.browserPolicy = bp
		r.journeyPolicy = jp
	}
	// project_default is the project's default, which omitting the flag
	// already selects.
	if r.telemetryPolicy = strings.TrimSpace(r.telemetryPolicy); r.telemetryPolicy == "project_default" {
		r.telemetryPolicy = ""
	}
	// For the budget choice, project_default is the system threshold
	// settings, which omitting the flag already selects.
	if r.telemetryBudgetPolicy = strings.TrimSpace(r.telemetryBudgetPolicy); r.telemetryBudgetPolicy == "project_default" {
		r.telemetryBudgetPolicy = ""
	}
	r.api = strings.TrimRight(strings.TrimSpace(r.api), "/")
	r.apiKey = strings.TrimSpace(r.apiKey)
	r.bearerToken = strings.TrimSpace(r.bearerToken)
	r.format = strings.ToLower(strings.TrimSpace(r.format))
	if r.err == nil {
		if overrides, err := loadRuntimeOverrides(r.runtimeOverridesSource); err != nil {
			r.err = err
		} else if err := validateRuntimeOverridesWithFlags(overrides, r); err != nil {
			r.err = err
		} else {
			r.runtimeOverrides = overrides
		}
	}
	return r
}

func floatPointerFlag(flags *flag.FlagSet, name string, target **float64) {
	flags.Var(optionalFloat{value: target}, name, name)
}

func printUsage() {
	fmt.Println(`apexctl - APEX Load Performance Testing CLI

Usage:
  apexctl <command> [flags]

Commands:
  run       Execute a performance test
  ci        Run a CI performance gate locally or through a controller
  brief     Print a finished run's agent brief: verdict, reasons, findings (JSON, Markdown or CTRF)
  report    Export a finished run's report (html, pdf, docx, pptx, csv) or list report definitions
  script    Validate or explain a JSON DSL script
  status    Print a test's current status + SLA verdict (exits 1 on breach/failure)
  wait      Block until a started test finishes, then report SLA verdict
  archive   Export, import, verify, or capture evidence for a run archive
  record    Record a browser script with the embedded recorder (ranked selectors + side-car HAR)
  record-agent  Start the localhost browser recording bridge for a remote dashboard
  github    Inspect and run GitHub Enterprise sync/check workflows
  import    Import Bruno collections or Grafana dashboards
  library   Export or import portable project library bundles
  prepare   Prepare, inspect, renew, cancel, or start a prepared run
  schedule  Manage scenario schedules and occurrence resolutions
  monitor   Configure run-bound monitoring sources and scenario bindings
  prometheus  Manage target-system monitoring connections, discovery and previews
  dynatrace  Manage Dynatrace SaaS connections, discovery and query previews
  analysis  Import/query datasets, save analysis definitions, and assess baseline regressions
  rca       Run, poll, inspect, export, or evaluate root-cause analyses
  qa        Record and read feature acceptance evidence (record-acceptance, acceptance)
  elastic     Manage Elastic/OpenSearch connections, discovery and previews
  version   Print version information
  help      Show this help

Run Flags:
  --script, -s    Path to test script (JSON DSL)     [required]
  --vusers, -v    Number of virtual users             [default: 10; one per device of a script's device list]
  --duration, -d  Test duration (e.g. 5m, 1h)         [default: 1m]
  --ramp-up, -r   Ramp-up period (e.g. 30s, 2m)       [default: 0s]
	--timeout        API run wait timeout                 [default: duration + 65m]
  --env, -env     Runtime variable override (k=v)     [repeatable]
  --base-url      Override scenario base URL at run time
  --api           Run via API instead of locally (e.g. http://localhost:8080)
  --api-key       API key for secured controller calls (or APEXLOAD_API_KEY)
  --bearer-token  Bearer token for secured controller calls (or APEXLOAD_BEARER_TOKEN)
  --format        Output format (text, json)          [default: text]
  --junit         Write a JUnit XML report to this path (for CI test reporting)
  --p95-latency-ms Maximum allowed P95 latency in ms
  --max-error-pct  Maximum allowed error rate percentage
  --max-avg-server-processing-ms  Maximum allowed average server processing time in ms
  --max-avg-transfer-ms           Maximum allowed average transfer time in ms
  --max-error-count               Maximum allowed total error count
  --transaction-rule              Exact terminal SLA rule: transaction|metric|comparator|threshold|severity (repeatable; requires --api)
  --transaction-rules-file        JSON array or {"transaction_rules": [...]} rule file (requires --api)
  --telemetry-policy ID           Judge the run by this project telemetry acceptance policy instead of the
                                  project's default (requires --api). The controller must confirm the choice
                                  before the run starts; otherwise the queued run is deleted (exit 2), or
                                  named if it could not be deleted (exit 3).
  --telemetry-budget-policy ID    Set the run's live telemetry budgets from this project telemetry budget
                                  policy instead of the system threshold settings (requires --api). The
                                  controller must confirm it as for --telemetry-policy.
  --browser-policy ID@REV         Pin this project browser policy revision (<id>@<revision> or project_default)
                                  for the run instead of the project's default (requires --api).
  --journey-policy ID@REV         Pin this project journey policy revision (<id>@<revision> or project_default)
                                  for the run instead of the project's default (requires --api).
  --runtime-overrides JSON        Runtime settings for the run, as the controller's runtime_settings object
                                  (http, soap, think_time, pacing, run_logic, error_handling, log, env,
                                  base_url, override_fields, ...; requires --api). With override_fields only
                                  the listed fields replace the script's; without it most sections given
                                  replace the script's whole section, while web_runtime, java_vuser, the
                                  compact browser block and env merge the values given (see
                                  docs/RUNTIME_SETTINGS_PARITY.md#runtime-override-rows). Credentials in it
                                  become platform secrets on the controller, and credentials apexctl
                                  recognizes are scrubbed from its output; a service account or CI
                                  identity (an API key or bearer token) must reference project secrets
                                  with {{secret.NAME}} instead, since the controller refuses to make
                                  secrets from its credentials. A
                                  {{secret.APEX_RUNTIME_OVERRIDE_*}} reference or a [REDACTED] credential is
                                  refused. --env and --base-url still apply to the script and combine with
                                  it; the same key or base URL set to different values in both is refused.
                                  With override_fields, the [REDACTED] and conflict checks cover only the
                                  fields the run keeps (the listed fields, and env when no env field is listed);
                                  a listed env.KEY needs its env value (an empty string clears it); a listed
                                  base_url or env.KEY with an empty value conflicts with a flag that sets
                                  it, and any other listed field with no value is warned about (the run
                                  clears it; a listed websocket.reconnect with no value turns reconnect
                                  off). A field this apexctl does not know is refused, every
                                  one listed; an empty value is refused ({} means no overrides). With
                                  override_fields the controller must advertise and confirm partial
                                  overrides, and without them every section given must come back in the run;
                                  otherwise the queued run is deleted (exit 2). A controller refusal of the
                                  overrides themselves exits 2 and deletes the script uploaded for the run.
  --runtime-overrides-file PATH   Read the --runtime-overrides JSON object from a UTF-8 file, or from standard
                                  input for - (use one or the other, once).
  --allow-unknown-runtime-overrides
                                  Send runtime override fields this apexctl does not know, for a newer
                                  controller, with a warning for each.

Examples:
  apexctl run --script order-flow.json --vusers 100 --duration 5m
  apexctl script validate --script order-flow.json --format json
  apexctl script explain --script order-flow.json
  apexctl run --script order-flow.json -env target_namespace=pr-123 --base-url https://preview.example.com
  apexctl run --script order-flow.json --p95-latency-ms 800 --max-error-pct 2.5
  apexctl run --api http://localhost:8080 --script order-flow.json --transaction-rule 'Checkout|p95_duration_ms|lte|800|fail'
  apexctl run --api http://localhost:8080 --script order-flow.json --format json
  apexctl run --api http://localhost:8080 --script order-flow.json --runtime-overrides '{"override_fields":["think_time.type"],"think_time":{"type":"none"}}'
  apexctl run --script order-flow.json --p95-latency-ms 800 --junit results.xml
  apexctl wait --api http://localhost:8080 --test <id> --junit results.xml
  apexctl github diagnostics --api http://localhost:8080
  apexctl github sync --api http://localhost:8080 --project <id> --kind import
  apexctl import bruno --api http://localhost:8080 --path ./collection --project <id> --output native --folder <id>
  apexctl library export --api http://localhost:8080 --kind scenario --id <id> --output scenario-bundle.json
  apexctl library import --api http://localhost:8080 --project <id> --file scenario-bundle.json`)
	fmt.Println()
	fmt.Println(ctlUsage())
	fmt.Println()
	fmt.Println(archiveUsage())
}

// javaVMSummaryLines reports how a script that asked for shared JVMs ran.
func javaVMSummaryLines(placements []engine.JavaVMPlacement) []string {
	var lines []string
	for _, p := range placements {
		switch {
		case p.Mode == "shared":
			lines = append(lines, fmt.Sprintf("  Java VMs:     shared (%d JVMs, up to %d VUsers each)", p.JVMs, p.VUsersPerJVM))
		case p.Reason != "":
			lines = append(lines, fmt.Sprintf("  Java VMs:     one per VUser (shared JVMs refused: %s)", p.Reason))
		default:
			lines = append(lines, "  Java VMs:     one per VUser")
		}
		for _, warning := range p.Warnings {
			lines = append(lines, "    - "+warning)
		}
	}
	return lines
}

func writeRedactedRunJUnit(args runArgs, script *dsl.Script, rc *engine.RedactionConfig, result *engine.RunResult, apiResult *ApiTestResult, sla *SLASummary, runErr error) error {
	jArgs := args
	if jArgs.script != "" {
		base := filepath.Base(jArgs.script)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		jArgs.script = scrubCLIText(stem, rc) + ext
	}
	junitScript := script
	if script != nil {
		copied := *script
		copied.Name = scrubCLIText(strings.TrimSpace(copied.Name), rc)
		junitScript = &copied
	}
	return writeRunJUnit(jArgs, junitScript, result, apiResult, sla, runErr)
}

// resolveLocalTransactionSLA resolves the response-time SLA policy a local
// run is judged by, with the controller's resolver
// (dsl.ResolveScriptTransactionSLAPolicy: the script's section, the run's
// transaction_sla override as the group row, and the Appium built-in when no
// default threshold is set). A run with a transaction_sla override gets its
// folded copy shipped into the script the engine runs, as the controller
// does; the engine (dsl.NewTransactionSLAJudgeForScript) derives the
// built-in from that copy again.
func resolveLocalTransactionSLA(script *dsl.Script, overrides *cliRuntimeOverrides) (dsl.ResolvedTransactionSLAPolicy, error) {
	if script == nil {
		return dsl.ResolvedTransactionSLAPolicy{}, nil
	}
	var groupLayer dsl.TransactionSLALayer
	hasOverride := overrides != nil && (overrides.parsed.TransactionSLA != nil || len(overrides.parsed.OverrideFields) > 0)
	if hasOverride {
		filteredSLA := dsl.FilterTransactionSLAConfigByOverrideFields(overrides.parsed.TransactionSLA, overrides.parsed.OverrideFields)
		if issues := dsl.ValidateTransactionSLAOverrideIssues(filteredSLA); len(issues) > 0 {
			return dsl.ResolvedTransactionSLAPolicy{}, fmt.Errorf("invalid transaction SLA overrides: %s", strings.Join(issues, "; "))
		}
		groupLayer = dsl.TransactionSLALayer{Config: overrides.parsed.TransactionSLA, OverrideFields: overrides.parsed.OverrideFields}
	}
	resolved := dsl.ResolveScriptTransactionSLAPolicy(script, script.Config.TransactionSLA, dsl.TransactionSLALayer{}, groupLayer, nil, nil)
	if hasOverride {
		script.Config.TransactionSLA = resolved.ToScriptConfig()
		if issues := dsl.ValidateTransactionSLAConfigIssues(script.Config.TransactionSLA); len(issues) > 0 {
			return dsl.ResolvedTransactionSLAPolicy{}, fmt.Errorf("invalid transaction SLA overrides: %s", strings.Join(issues, "; "))
		}
	}
	return resolved, nil
}

// localTransactionSLASummary names the Appium built-in in a local run's
// header, so a run judged by a target nobody wrote says so.
func localTransactionSLASummary(policy dsl.ResolvedTransactionSLAPolicy) string {
	if !policy.TransitionsOnly || policy.DefaultThresholdMs == nil {
		return ""
	}
	return fmt.Sprintf("%.0f ms per device transition (built-in; set config.transaction_sla.default_threshold_ms to replace it)", *policy.DefaultThresholdMs)
}
