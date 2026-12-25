package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

// JUnit XML structures. The schema is the de-facto Ant/Surefire dialect that
// GitHub Actions, Azure DevOps (PublishTestResults), and Jenkins (junit step)
// all consume, so a single artifact gates pipelines across every major CI.

type junitTestsuites struct {
	XMLName  xml.Name         `xml:"testsuites"`
	Name     string           `xml:"name,attr"`
	Tests    int              `xml:"tests,attr"`
	Failures int              `xml:"failures,attr"`
	Errors   int              `xml:"errors,attr"`
	Time     string           `xml:"time,attr"`
	Suites   []junitTestsuite `xml:"testsuite"`
}

type junitTestsuite struct {
	Name       string          `xml:"name,attr"`
	Tests      int             `xml:"tests,attr"`
	Failures   int             `xml:"failures,attr"`
	Errors     int             `xml:"errors,attr"`
	Skipped    int             `xml:"skipped,attr"`
	Time       string          `xml:"time,attr"`
	Timestamp  string          `xml:"timestamp,attr"`
	Properties []junitProperty `xml:"properties>property"`
	Cases      []junitTestcase `xml:"testcase"`
}

type junitProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type junitTestcase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	Error     *junitFailure `xml:"error,omitempty"`
	Skipped   *junitSkipped `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr,omitempty"`
	Body    string `xml:",chardata"`
}

type junitSkipped struct {
	Message string `xml:"message,attr,omitempty"`
}

// junitInput is the protocol-agnostic view the report is built from, so the
// local-engine and API-driven run paths produce identical XML.
type junitInput struct {
	suiteName    string
	classname    string
	duration     time.Duration
	transactions int64
	errors       int64
	tps          float64
	runErr       error
	sla          *SLASummary
	// telemetry is a controller CI run's telemetry acceptance verdict; it
	// gets its own test case, apart from execution and SLA.
	telemetry *CITelemetryVerdict
}

func buildJUnitReport(in junitInput) junitTestsuites {
	suiteName := strings.TrimSpace(in.suiteName)
	if suiteName == "" {
		suiteName = "apexload"
	}
	classname := strings.TrimSpace(in.classname)
	if classname == "" {
		classname = suiteName
	}
	seconds := fmt.Sprintf("%.3f", in.duration.Seconds())

	suite := junitTestsuite{
		Name:      suiteName,
		Time:      seconds,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Properties: []junitProperty{
			{Name: "transactions", Value: fmt.Sprintf("%d", in.transactions)},
			{Name: "errors", Value: fmt.Sprintf("%d", in.errors)},
			{Name: "tps", Value: fmt.Sprintf("%.2f", in.tps)},
			{Name: "duration_ms", Value: fmt.Sprintf("%d", in.duration.Milliseconds())},
		},
	}
	if in.sla != nil {
		for index, note := range in.sla.DeviceNotes {
			suite.Properties = append(suite.Properties, junitProperty{Name: fmt.Sprintf("device_note.%d", index), Value: cliSafeText(note, 512)})
		}
		for index, result := range in.sla.TransactionRuleResults {
			encoded, err := json.Marshal(result)
			if err != nil {
				continue
			}
			suite.Properties = append(suite.Properties, junitProperty{
				Name: fmt.Sprintf("transaction_sla_rule.%d", index), Value: string(encoded),
			})
		}
		for index, result := range in.sla.TransactionResponseTimeSLAResults {
			encoded, err := json.Marshal(result)
			if err != nil {
				continue
			}
			suite.Properties = append(suite.Properties, junitProperty{
				Name: fmt.Sprintf("transaction_response_time_sla.%d", index), Value: string(encoded),
			})
		}
		for index, result := range in.sla.MetricSLAResults {
			encoded, err := json.Marshal(result)
			if err != nil {
				continue
			}
			suite.Properties = append(suite.Properties, junitProperty{
				Name: fmt.Sprintf("metric_sla.%d", index), Value: string(encoded),
			})
		}
	}

	// Execution testcase: a transport/runtime error is an "error" (the test
	// could not be evaluated), distinct from an SLA "failure".
	exec := junitTestcase{Name: "execution", Classname: classname, Time: seconds}
	var incomplete *slaIncompleteError
	if in.runErr != nil && !errors.As(in.runErr, &incomplete) {
		exec.Error = &junitFailure{
			Message: truncateMessage(in.runErr.Error()),
			Type:    "ExecutionError",
			Body:    in.runErr.Error(),
		}
	}
	suite.Cases = append(suite.Cases, exec)

	// SLA testcase: present only when thresholds were evaluated. A breach is a
	// failure with all breached details in the body so CI surfaces them inline.
	if in.sla != nil && (in.sla.Evaluated || in.sla.Breached || in.sla.Incomplete) {
		sla := junitTestcase{Name: "sla", Classname: classname, Time: "0"}
		if in.sla.Incomplete && !in.sla.Breached {
			// An acceptance outcome, not an execution error: the evidence
			// to judge the SLAs was incomplete.
			sla.Failure = &junitFailure{Message: "SLA incomplete: the run's acceptance evidence was incomplete", Type: "SLAIncomplete", Body: strings.Join(in.sla.Details, "\n")}
		}
		if in.sla.Breached {
			sla.Failure = &junitFailure{
				Message: truncateMessage(strings.Join(in.sla.Details, "; ")),
				Type:    "SLABreach",
				Body:    strings.Join(in.sla.Details, "\n"),
			}
		}
		suite.Cases = append(suite.Cases, sla)
	} else if in.sla != nil && slaSummaryJudgedMetricSLA(in.sla) {
		// Only metric SLAs (for example system defaults) judged the run and
		// none failed it: the SLA gate passed; each one has its own testcase.
		suite.Cases = append(suite.Cases, junitTestcase{Name: "sla", Classname: classname, Time: "0"})
	} else {
		message := "no SLA thresholds configured"
		if in.sla != nil && slices.ContainsFunc(in.sla.MetricSLAResults, metricSLADeviceUnjudged) {
			message = "no SLA judged the run; see the metric_sla cases"
		}
		if in.sla != nil && slaSummaryHasCriteria(in.sla) {
			message = "SLA thresholds could not be fully evaluated"
			if lines := slaNotJudgedLines(in.sla.Notes, in.sla.TransactionResponseTimeSLAResults); len(lines) > 0 {
				message += ": " + truncateMessage(strings.Join(lines, "; "))
			}
		}
		suite.Cases = append(suite.Cases, junitTestcase{
			Name:      "sla",
			Classname: classname,
			Time:      "0",
			Skipped:   &junitSkipped{Message: message},
		})
	}

	if in.sla != nil {
		suite.Cases = append(suite.Cases, metricSLAJUnitTestcases(classname, in.sla.MetricSLAResults)...)
	}

	if in.telemetry != nil {
		suite.Properties = append(suite.Properties,
			junitProperty{Name: "telemetry_verdict", Value: in.telemetry.Outcome},
			junitProperty{Name: "telemetry_policy_mode", Value: in.telemetry.Mode})
		suite.Cases = append(suite.Cases, telemetryAcceptanceTestcase(classname, in.telemetry))
	}

	suite.Tests = len(suite.Cases)
	for _, c := range suite.Cases {
		switch {
		case c.Error != nil:
			suite.Errors++
		case c.Failure != nil:
			suite.Failures++
		case c.Skipped != nil:
			suite.Skipped++
		}
	}

	return junitTestsuites{
		Name:     "apexload",
		Tests:    suite.Tests,
		Failures: suite.Failures,
		Errors:   suite.Errors,
		Time:     seconds,
		Suites:   []junitTestsuite{suite},
	}
}

func marshalJUnit(report junitTestsuites) ([]byte, error) {
	body, err := xml.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(body, '\n')...), nil
}

func writeJUnitReport(path string, in junitInput) error {
	report := buildJUnitReport(in)
	body, err := marshalJUnit(report)
	if err != nil {
		return fmt.Errorf("marshal junit: %w", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return fmt.Errorf("write junit %s: %w", path, err)
	}
	return nil
}

// writeRunJUnit adapts either run path (local engine result or API result) into
// a single JUnit artifact so pipelines get identical output regardless of how
// the test executed.
func writeRunJUnit(args runArgs, script *dsl.Script, result *engine.RunResult, apiResult *ApiTestResult, sla *SLASummary, runErr error) error {
	in := junitInput{
		suiteName: junitSuiteName(args, script),
		classname: "apexload",
		sla:       sla,
		runErr:    runErr,
	}
	switch {
	case result != nil:
		in.duration = result.Duration
		in.transactions = result.TotalTransactions
		in.errors = result.TotalErrors
		in.tps = result.FinalSnapshot.TPS
	case apiResult != nil:
		in.duration = apiResult.Duration
		in.transactions = apiResult.TotalTransactions
		in.errors = apiResult.TotalErrors
		in.tps = apiResult.FinalSnapshot.TPS
	}
	return writeJUnitReport(args.junit, in)
}

// junitSuiteName prefers the script's declared name, falling back to the script
// file's base name so reports are identifiable in CI test dashboards.
func junitSuiteName(args runArgs, script *dsl.Script) string {
	if script != nil && strings.TrimSpace(script.Name) != "" {
		return "apexload:" + strings.TrimSpace(script.Name)
	}
	if args.script != "" {
		base := filepath.Base(args.script)
		base = strings.TrimSuffix(base, filepath.Ext(base))
		if base != "" {
			return "apexload:" + base
		}
	}
	return "apexload"
}

// telemetryAcceptanceTestcase is the telemetry verdict's own test case. A
// verdict that decided the outcome is a failure (or, for an inconclusive
// verdict with no caller mapping, an error). An advisory verdict that did not
// pass is skipped with its reasons, so a JUnit gate never fails on it.
func telemetryAcceptanceTestcase(classname string, verdict *CITelemetryVerdict) junitTestcase {
	testcase := junitTestcase{Name: "telemetry_acceptance", Classname: classname, Time: "0"}
	if verdict.Outcome == "pass" {
		return testcase
	}
	reasons := strings.Join(verdict.Reasons, "; ")
	body := strings.Join(verdict.Reasons, "\n")
	switch {
	case verdict.Enforced && verdict.Outcome == "inconclusive" && verdict.InconclusivePolicy == "":
		testcase.Error = &junitFailure{Message: truncateMessage("inconclusive telemetry verdict with no mapping: " + reasons), Type: "TelemetryInconclusive", Body: body}
	case verdict.Enforced:
		testcase.Failure = &junitFailure{Message: truncateMessage("telemetry " + verdict.Outcome + ": " + reasons), Type: "TelemetryAcceptance", Body: body}
	case verdict.Outcome == "inconclusive" && verdict.InconclusivePolicy == "pass" && verdict.Mode == "fail_ci":
		// The caller mapped an inconclusive verdict to pass.
	default:
		testcase.Skipped = &junitSkipped{Message: truncateMessage(verdict.Mode + " telemetry verdict " + verdict.Outcome + " (does not change the outcome): " + reasons)}
	}
	return testcase
}

// truncateMessage keeps failure-message attributes readable in CI summaries.
func truncateMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	const max = 240
	runes := []rune(msg)
	if len(runes) <= max {
		return msg
	}
	// Cut on a character boundary: messages carry user-authored metric names.
	return string(runes[:max-1]) + "…"
}
