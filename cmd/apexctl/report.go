package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const reportUsage = `apexctl report - export a finished run's report from the controller

Usage:
  apexctl report export <run> [--definition <id|name> | --profile <id>] --format html|pdf|docx|pptx|csv [-o file]
  apexctl report definitions --project <id> [--format text|json]

export renders the run's report on the controller (no browser), from a report
definition (a built-in such as builtin:engineer, or one of the project's
templates by id or by name) or a built-in profile (executive, engineer,
audit). A name is matched within the run's project, ignoring case, and must
name exactly one definition. Dashboard cards with no server rendering are
listed on standard error as not captured; the export still succeeds.

definitions lists the definitions a project can export with: the built-ins
and the project's templates (id, name, kind built-in or template, base
profile, visible blocks).

Flags:
  --api URL            Controller URL (or APEXLOAD_API) [default: http://127.0.0.1:8080]
  --api-key KEY        Controller API key (or APEXLOAD_API_KEY)
  --bearer-token TOKEN Controller bearer token (or APEXLOAD_BEARER_TOKEN)
  --definition ID|NAME Report definition (export)
  --profile ID         Built-in profile (export; not with --definition) [default: engineer]
  --format FORMAT      export: html, pdf, docx, pptx or csv; definitions: text or json
  -o, --out PATH       Write the report here (- for standard output) [default: the controller's file name]
  --project ID         Project whose definitions to list (definitions)

-o - refuses a pdf, docx or pptx report when standard output is a terminal.

Exit codes: 0 written, 2 usage (including an unknown built-in or profile, an
unknown or ambiguous definition name, a name the CLI cannot resolve because
the controller does not say which project the run belongs to, and a binary
report to a terminal), 3 controller or transport error (including the
controller refusing a template id) or the report could not be written.`

// reportExportTimeout bounds one export: a PDF or deck of a large run can
// take a while to render.
const reportExportTimeout = 5 * time.Minute

func reportCmd() {
	os.Exit(executeReportCommand(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
}

func executeReportCommand(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, reportUsage)
		if len(args) == 0 {
			return exitCodeUsageOrConfiguration
		}
		return exitCodeSuccess
	}
	switch args[0] {
	case "export":
		return executeReportExport(ctx, args[1:], out, errOut)
	case "definitions":
		return executeReportDefinitions(ctx, args[1:], out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown report command %q (want export or definitions)\n", args[0])
		return exitCodeUsageOrConfiguration
	}
}

// reportClientFlags registers the controller flags.
func reportClientFlags(flags *flag.FlagSet) (endpoint, apiKey, bearer *string) {
	endpoint = flags.String("api", firstNonEmptyCLI(os.Getenv("APEXLOAD_API"), "http://127.0.0.1:8080"), "controller URL")
	apiKey = flags.String("api-key", os.Getenv("APEXLOAD_API_KEY"), "controller API key")
	bearer = flags.String("bearer-token", os.Getenv("APEXLOAD_BEARER_TOKEN"), "controller bearer token")
	return endpoint, apiKey, bearer
}

// reportExportRequest is a parsed export.
type reportExportRequest struct {
	run, definition, profile, format, output string
}

// reportExportFormats are the formats export takes.
var reportExportFormats = map[string]bool{"html": true, "pdf": true, "docx": true, "pptx": true, "csv": true}

// parseReportExportArgs parses export's arguments; the run comes first.
func parseReportExportArgs(args []string) (reportExportRequest, *flag.FlagSet, [3]*string, error) {
	request := reportExportRequest{}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || strings.TrimSpace(args[0]) == "" {
		return request, nil, [3]*string{}, errors.New("usage: apexctl report export <run> [--definition <id|name> | --profile <id>] --format html|pdf|docx|pptx|csv [-o file]")
	}
	request.run = strings.TrimSpace(args[0])
	flags := flag.NewFlagSet("apexctl report export", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	endpoint, apiKey, bearer := reportClientFlags(flags)
	flags.StringVar(&request.definition, "definition", "", "report definition id or name")
	flags.StringVar(&request.profile, "profile", "", "built-in profile")
	flags.StringVar(&request.format, "format", "", "html, pdf, docx, pptx or csv")
	flags.StringVar(&request.output, "o", "", "output file")
	flags.StringVar(&request.output, "out", "", "output file")
	if err := flags.Parse(args[1:]); err != nil {
		return request, nil, [3]*string{}, err
	}
	if flags.NArg() != 0 {
		return request, nil, [3]*string{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	request.definition, request.profile = strings.TrimSpace(request.definition), strings.ToLower(strings.TrimSpace(request.profile))
	request.format = strings.ToLower(strings.TrimSpace(request.format))
	switch {
	case request.definition != "" && request.profile != "":
		return request, nil, [3]*string{}, errors.New("--definition and --profile cannot be used together; a definition names its own base profile")
	case request.format == "":
		return request, nil, [3]*string{}, errors.New("--format is required: html, pdf, docx, pptx or csv")
	case !reportExportFormats[request.format]:
		return request, nil, [3]*string{}, fmt.Errorf("--format must be html, pdf, docx, pptx or csv, not %q", request.format)
	case request.profile != "" && !reportBuiltinProfileKnown(request.profile):
		return request, nil, [3]*string{}, fmt.Errorf("--profile must be %s, not %q", strings.Join(reportBuiltinProfiles, ", "), request.profile)
	}
	// A built-in is checked here, before any controller lookup, so an
	// unknown one is a usage error whether or not the controller says which
	// project the run belongs to.
	if lower := strings.ToLower(request.definition); strings.HasPrefix(lower, "builtin:") && !reportBuiltinProfileKnown(strings.TrimPrefix(lower, "builtin:")) {
		return request, nil, [3]*string{}, fmt.Errorf("%q is not a built-in report definition (built-ins: builtin:%s)", request.definition, strings.Join(reportBuiltinProfiles, ", builtin:"))
	}
	return request, flags, [3]*string{endpoint, apiKey, bearer}, nil
}

// reportBuiltinProfiles are the controller's built-in report profiles, and
// so its built-in definitions (builtin:<profile>). pkg/api's
// TestApexctlReportBuiltinProfilesMatchTheController pins this list to
// buildRunArchiveReportProfiles.
var reportBuiltinProfiles = []string{"executive", "engineer", "audit"}

func reportBuiltinProfileKnown(id string) bool {
	for _, profile := range reportBuiltinProfiles {
		if profile == id {
			return true
		}
	}
	return false
}

// reportBinaryFormats are the export formats that are not text.
var reportBinaryFormats = map[string]bool{"pdf": true, "docx": true, "pptx": true}

// reportOutputIsTerminal says the writer is an interactive terminal (a
// character device other than the null device). A variable so tests can
// stand in for a terminal.
var reportOutputIsTerminal = func(out io.Writer) bool {
	file, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(info, null) {
		return false
	}
	return true
}

// reportExportPath is the GET report route for the request, with the
// definition already resolved to an id: the HTML report route for html, the
// archive report route with format= for the others.
func reportExportPath(run, definitionID, profile, format string) string {
	query := url.Values{}
	if definitionID != "" {
		query.Set("definition", definitionID)
	}
	if profile != "" {
		query.Set("profile", profile)
	}
	escaped := url.PathEscape(run)
	if format == "html" {
		path := "/api/v1/tests/" + escaped + "/report"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return path
	}
	query.Set("format", format)
	return "/api/v1/tests/" + escaped + "/archive/report?" + query.Encode()
}

// reportDefinitionResolutionError is an unknown or ambiguous definition:
// a usage error.
type reportDefinitionResolutionError struct{ message string }

func (e *reportDefinitionResolutionError) Error() string { return e.message }

// resolveReportDefinition turns --definition into an id, from the run's
// project's definitions (the built-ins and the project's templates): first
// as an id, then as a name ignoring case, which must name exactly one
// definition. A built-in id (builtin:…) must be one the controller lists.
// A template id (a UUID) the list does not hold is passed to the
// controller, whose answer is the verdict. When the controller does not
// say which project the run belongs to, a built-in or UUID passes as is.
func resolveReportDefinition(ctx context.Context, client *ApiClient, run, definition string) (string, error) {
	builtin := strings.HasPrefix(strings.ToLower(definition), "builtin:")
	test, err := client.GetTestStatusContext(ctx, run)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(test.ProjectID) == "" {
		if builtin || isReportTemplateID(definition) {
			return definition, nil
		}
		return "", &reportDefinitionResolutionError{"the controller did not say which project the run belongs to, so a definition name cannot be resolved; pass its id"}
	}
	list, err := client.ListReportDefinitions(ctx, test.ProjectID)
	if err != nil {
		return "", err
	}
	return matchReportDefinition(list.Definitions, definition, test.ProjectID)
}

// isReportTemplateID says the value has a template id's shape (a UUID).
func isReportTemplateID(value string) bool {
	_, err := uuid.Parse(strings.TrimSpace(value))
	return err == nil && len(strings.TrimSpace(value)) == 36
}

// matchReportDefinition finds the definition an id or name names.
func matchReportDefinition(definitions []ReportDefinitionSummary, wanted, projectID string) (string, error) {
	for _, definition := range definitions {
		if definition.ID == wanted {
			return definition.ID, nil
		}
	}
	if strings.HasPrefix(strings.ToLower(wanted), "builtin:") {
		for _, definition := range definitions {
			if definition.Kind == reportDefinitionKindBuiltin && strings.EqualFold(definition.ID, wanted) {
				return definition.ID, nil
			}
		}
		var builtins []string
		for _, definition := range definitions {
			if definition.Kind == reportDefinitionKindBuiltin {
				builtins = append(builtins, definition.ID)
			}
		}
		return "", &reportDefinitionResolutionError{fmt.Sprintf("%q is not a built-in report definition (built-ins: %s)", wanted, strings.Join(builtins, ", "))}
	}
	var matches []ReportDefinitionSummary
	for _, definition := range definitions {
		if strings.EqualFold(strings.TrimSpace(definition.Name), strings.TrimSpace(wanted)) {
			matches = append(matches, definition)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].ID, nil
	case 0:
		if isReportTemplateID(wanted) {
			// An id the list does not hold (another project's, or one
			// just deleted): the controller's 404 or 400 is the answer.
			return strings.TrimSpace(wanted), nil
		}
		return "", &reportDefinitionResolutionError{fmt.Sprintf("no report definition in project %s has the id or name %q (see apexctl report definitions --project %s)", projectID, wanted, projectID)}
	default:
		ids := make([]string, 0, len(matches))
		for _, match := range matches {
			ids = append(ids, match.ID)
		}
		sort.Strings(ids)
		return "", &reportDefinitionResolutionError{fmt.Sprintf("the name %q matches %d report definitions (%s); pass the id instead", wanted, len(matches), strings.Join(ids, ", "))}
	}
}

func executeReportExport(ctx context.Context, args []string, out, errOut io.Writer) int {
	request, _, clientFlags, err := parseReportExportArgs(args)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return exitCodeUsageOrConfiguration
	}
	if request.output == "-" && reportBinaryFormats[request.format] && reportOutputIsTerminal(out) {
		fmt.Fprintf(errOut, "refusing to write a %s report to a terminal; redirect standard output or pass -o <file>\n", request.format)
		return exitCodeUsageOrConfiguration
	}
	address := strings.TrimRight(strings.TrimSpace(*clientFlags[0]), "/")
	if err := validateCLIControllerURL(address); err != nil {
		fmt.Fprintln(errOut, err)
		return exitCodeUsageOrConfiguration
	}
	client := NewApiClientWithAuth(address, *clientFlags[1], *clientFlags[2])
	ctx, cancel := context.WithTimeout(ctx, reportExportTimeout)
	defer cancel()
	definitionID := ""
	if request.definition != "" {
		definitionID, err = resolveReportDefinition(ctx, client, request.run, request.definition)
		if err != nil {
			fmt.Fprintln(errOut, err)
			var resolution *reportDefinitionResolutionError
			if errors.As(err, &resolution) {
				return exitCodeUsageOrConfiguration
			}
			return exitCodeControllerOrTransport
		}
	}
	result, err := client.ExportReport(ctx, reportExportPath(request.run, definitionID, request.profile, request.format))
	if err != nil {
		fmt.Fprintln(errOut, err)
		return exitCodeControllerOrTransport
	}
	for _, label := range result.NotCaptured {
		fmt.Fprintf(errOut, "warning: not captured: %s\n", briefErrorExcerpt([]byte(label)))
	}
	destination := request.output
	if destination == "" {
		destination = firstNonEmptyCLI(result.Filename, "apexload-report-"+sanitizeDatasetCLIFileSegment(request.run)+"."+request.format)
	}
	// A report that was rendered but could not be written locally is an
	// output failure, not a usage error: exit 3, as other failures after
	// the request was made.
	if destination == "-" {
		if _, err := out.Write(result.Body); err != nil {
			fmt.Fprintln(errOut, err)
			return exitCodeControllerOrTransport
		}
		return exitCodeSuccess
	}
	if err := writeReportFile(destination, result.Body); err != nil {
		fmt.Fprintln(errOut, err)
		return exitCodeControllerOrTransport
	}
	fmt.Fprintf(out, "Wrote %s (%d bytes)\n", destination, len(result.Body))
	return exitCodeSuccess
}

// writeReportFile writes the report atomically: a temporary file beside it,
// renamed into place.
func writeReportFile(path string, body []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	tmp, err := createReportTempFile(dir)
	if err != nil {
		return fmt.Errorf("create output file: %w", err)
	}
	tmpPath := tmp.Name()
	_, writeErr := tmp.Write(body)
	closeErr := tmp.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = os.Rename(tmpPath, path)
	}
	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write %s: %w", path, writeErr)
	}
	return nil
}

// createReportTempFile creates a new temporary file in dir with mode 0644
// less the process umask, as os.WriteFile would make the report (os.CreateTemp
// makes 0600, which other readers of a shared output directory cannot open).
func createReportTempFile(dir string) (*os.File, error) {
	var lastErr error
	for attempt := 0; attempt < 16; attempt++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(filepath.Join(dir, ".apexload-report-"+hex.EncodeToString(suffix[:])+".tmp"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func executeReportDefinitions(ctx context.Context, args []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("apexctl report definitions", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	endpoint, apiKey, bearer := reportClientFlags(flags)
	project := flags.String("project", "", "project id")
	format := flags.String("format", "text", "text or json")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || strings.TrimSpace(*project) == "" {
		fmt.Fprintln(errOut, "usage: apexctl report definitions --project <id> [--format text|json]")
		return exitCodeUsageOrConfiguration
	}
	if *format != "text" && *format != "json" {
		fmt.Fprintln(errOut, "--format must be text or json")
		return exitCodeUsageOrConfiguration
	}
	address := strings.TrimRight(strings.TrimSpace(*endpoint), "/")
	if err := validateCLIControllerURL(address); err != nil {
		fmt.Fprintln(errOut, err)
		return exitCodeUsageOrConfiguration
	}
	client := NewApiClientWithAuth(address, *apiKey, *bearer)
	list, err := client.ListReportDefinitions(ctx, strings.TrimSpace(*project))
	if err != nil {
		fmt.Fprintln(errOut, err)
		return exitCodeControllerOrTransport
	}
	if *format == "json" {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(list); err != nil {
			fmt.Fprintln(errOut, err)
			return exitCodeControllerOrTransport
		}
		return exitCodeSuccess
	}
	for _, definition := range list.Definitions {
		visible := 0
		for _, block := range definition.Blocks {
			if !block.Hidden {
				visible++
			}
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%d blocks\n", definition.ID, definition.Name, definition.Kind, definition.BaseProfile, visible)
	}
	return exitCodeSuccess
}
