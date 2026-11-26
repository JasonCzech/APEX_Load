package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// archiveCmd dispatches `apexctl archive <subcommand>`.
func archiveCmd() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "error: archive subcommand required (export, import, verify, evidence)")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, archiveUsage())
		os.Exit(exitCodeUsageOrConfiguration)
	}
	switch os.Args[2] {
	case "export":
		os.Exit(runArchiveExportCommand(os.Args[3:], os.Stdout, os.Stderr))
	case "import":
		os.Exit(runArchiveImportCommand(os.Args[3:], os.Stdout, os.Stderr))
	case "evidence":
		os.Exit(runArchiveEvidenceCommand(os.Args[3:], os.Stdout, os.Stderr))
	case "verify":
		archiveVerifyCmd(os.Args[3:])
	case "help", "--help", "-h":
		fmt.Println(archiveUsage())
	default:
		fmt.Fprintf(os.Stderr, "unknown archive subcommand: %s\n", os.Args[2])
		fmt.Fprintln(os.Stderr, archiveUsage())
		os.Exit(exitCodeUsageOrConfiguration)
	}
}

// parseArchiveVerifyArgs parses the flags/positional for `archive verify`. The
// controller URL and credentials default to the same environment variables the
// rest of the CLI honors (APEXLOAD_API / APEXLOAD_API_KEY / APEXLOAD_BEARER_TOKEN),
// matching the github/record subcommands. The first bare (non-flag) argument is
// the positional test ID, so both `archive verify <id>` and
// `archive verify --test <id>` work.
func parseArchiveVerifyArgs(args []string) ctlArgs {
	c := ctlArgs{
		format:      "text",
		api:         firstNonEmptyCLI(os.Getenv("APEXLOAD_API"), "http://localhost:8080"),
		apiKey:      os.Getenv("APEXLOAD_API_KEY"),
		bearerToken: os.Getenv("APEXLOAD_BEARER_TOKEN"),
	}
	flags := flag.NewFlagSet("apexctl archive verify", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flaggedTest := ""
	flags.BoolVar(&c.help, "help", false, "show help")
	flags.BoolVar(&c.help, "h", false, "show help")
	flags.StringVar(&c.api, "api", c.api, "controller URL")
	flags.StringVar(&c.apiKey, "api-key", c.apiKey, "API key")
	flags.StringVar(&c.bearerToken, "bearer-token", c.bearerToken, "bearer token")
	flags.StringVar(&flaggedTest, "test", "", "test ID")
	flags.StringVar(&flaggedTest, "test-id", "", "test ID")
	flags.StringVar(&flaggedTest, "t", "", "test ID")
	flags.StringVar(&c.format, "format", c.format, "output format")

	// The documented form puts the positional test ID before optional flags.
	// Go's standard flag package stops at the first positional, so parse the
	// remainder once more after consuming that single positional argument.
	if err := flags.Parse(args); err != nil {
		c.err = err
		return c
	}
	remainder := flags.Args()
	positionalTest := ""
	if len(remainder) > 0 {
		positionalTest = remainder[0]
		if err := flags.Parse(remainder[1:]); err != nil {
			c.err = err
			return c
		}
		if flags.NArg() != 0 {
			c.err = fmt.Errorf("unexpected argument %q", flags.Arg(0))
			return c
		}
	}
	if positionalTest != "" && flaggedTest != "" {
		c.err = fmt.Errorf("test ID was supplied both positionally and with --test")
		return c
	}
	c.test = firstNonEmptyCLI(flaggedTest, positionalTest)
	c.api = strings.TrimRight(strings.TrimSpace(c.api), "/")
	c.apiKey = strings.TrimSpace(c.apiKey)
	c.bearerToken = strings.TrimSpace(c.bearerToken)
	c.test = strings.TrimSpace(c.test)
	c.format = strings.ToLower(strings.TrimSpace(c.format))
	if err := validateCLIOutputFormat(c.format); c.err == nil && err != nil {
		c.err = err
	} else if err := validateCLIControllerURL(c.api); c.err == nil && err != nil {
		c.err = err
	}
	return c
}

// archiveVerifyCmd recomputes each archived artifact's SHA-256 and compares it to
// the hash recorded in the run manifest, reporting match / mismatch (tampered) /
// missing (corrupt). It exits non-zero when the archive is not verified so CI
// pipelines can gate on tamper detection.
func archiveVerifyCmd(args []string) {
	c := parseArchiveVerifyArgs(args)
	if c.err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", c.err)
		os.Exit(exitCodeUsageOrConfiguration)
	}
	if c.help {
		fmt.Println(archiveUsage())
		return
	}
	if c.api == "" {
		fmt.Fprintln(os.Stderr, "error: --api is required (e.g. http://localhost:8080) or set APEXLOAD_API")
		os.Exit(exitCodeUsageOrConfiguration)
	}
	if c.test == "" {
		fmt.Fprintln(os.Stderr, "error: a test id is required (positional <test-id> or --test <id>)")
		os.Exit(exitCodeUsageOrConfiguration)
	}

	client := NewApiClientWithAuth(c.api, c.apiKey, c.bearerToken)
	report, err := client.VerifyArchive(c.test)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error verifying archive: %v\n", err)
		os.Exit(exitCodeControllerOrTransport)
	}

	if c.format == "json" {
		b, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("Test:      %s\n", report.TestID)
		fmt.Printf("Integrity: %s\n", strings.ToUpper(report.Status))
		fmt.Printf("Summary:   %s\n", report.Summary)
		fmt.Printf("Artifacts: %d matched, %d mismatched, %d missing", report.Matched, report.Mismatched, report.Missing)
		if report.Unverifiable > 0 {
			fmt.Printf(", %d unverifiable", report.Unverifiable)
		}
		fmt.Println()
		for _, artifact := range report.Artifacts {
			line := fmt.Sprintf("  [%s] %s", strings.ToUpper(artifact.Status), artifact.Name)
			if artifact.Detail != "" {
				line += " — " + artifact.Detail
			}
			fmt.Println(line)
		}
	}

	if !report.Verified {
		os.Exit(exitCodeTestFailure)
	}
}

type archiveExportArgs struct {
	err         error
	help        bool
	api         string
	apiKey      string
	bearerToken string
	test        string
	output      string
	includeHAR  bool
	format      string
	timeout     time.Duration
}

type archiveImportArgs struct {
	err           error
	help          bool
	api           string
	apiKey        string
	bearerToken   string
	file          string
	projectID     string
	applicationID string
	releaseID     string
	name          string
	format        string
	timeout       time.Duration
}

func parseArchiveExportArgs(args []string) archiveExportArgs {
	c := archiveExportArgs{
		format:      "text",
		api:         firstNonEmptyCLI(os.Getenv("APEXLOAD_API"), "http://localhost:8080"),
		apiKey:      os.Getenv("APEXLOAD_API_KEY"),
		bearerToken: os.Getenv("APEXLOAD_BEARER_TOKEN"),
		timeout:     10 * time.Minute,
	}
	flags := flag.NewFlagSet("apexctl archive export", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flaggedTest := ""
	flags.BoolVar(&c.help, "help", false, "show help")
	flags.BoolVar(&c.help, "h", false, "show help")
	flags.StringVar(&c.api, "api", c.api, "controller URL")
	flags.StringVar(&c.apiKey, "api-key", c.apiKey, "API key")
	flags.StringVar(&c.bearerToken, "bearer-token", c.bearerToken, "bearer token")
	flags.StringVar(&flaggedTest, "test", "", "test ID")
	flags.StringVar(&flaggedTest, "test-id", "", "test ID")
	flags.StringVar(&flaggedTest, "t", "", "test ID")
	flags.StringVar(&c.output, "output", "", "output ZIP file path")
	flags.StringVar(&c.output, "o", "", "output ZIP file path")
	flags.BoolVar(&c.includeHAR, "include-har", false, "include scrubbed browser HARs (requires editor role)")
	flags.StringVar(&c.format, "format", c.format, "output format")
	flags.DurationVar(&c.timeout, "timeout", c.timeout, "transfer timeout")

	if err := flags.Parse(args); err != nil {
		c.err = err
		return c
	}
	remainder := flags.Args()
	positionalTest := ""
	if len(remainder) > 0 {
		positionalTest = remainder[0]
		if err := flags.Parse(remainder[1:]); err != nil {
			c.err = err
			return c
		}
		if flags.NArg() != 0 {
			c.err = fmt.Errorf("unexpected argument %q", flags.Arg(0))
			return c
		}
	}
	if positionalTest != "" && flaggedTest != "" {
		c.err = fmt.Errorf("test ID was supplied both positionally and with --test")
		return c
	}
	c.test = strings.TrimSpace(firstNonEmptyCLI(flaggedTest, positionalTest))
	c.output = strings.TrimSpace(c.output)
	c.api = strings.TrimRight(strings.TrimSpace(c.api), "/")
	c.apiKey = strings.TrimSpace(c.apiKey)
	c.bearerToken = strings.TrimSpace(c.bearerToken)
	c.format = strings.ToLower(strings.TrimSpace(c.format))
	if c.timeout <= 0 {
		c.err = fmt.Errorf("--timeout must be positive")
	} else if err := validateCLIOutputFormat(c.format); err != nil {
		c.err = err
	} else if err := validateCLIControllerURL(c.api); err != nil {
		c.err = err
	}
	return c
}

func runArchiveExportCommand(args []string, stdout, stderr io.Writer) int {
	c := parseArchiveExportArgs(args)
	if c.err != nil {
		fmt.Fprintf(stderr, "error: %v\n", c.err)
		return exitCodeUsageOrConfiguration
	}
	if c.help {
		fmt.Fprintln(stdout, archiveUsage())
		return exitCodeSuccess
	}
	if c.api == "" {
		fmt.Fprintln(stderr, "error: --api is required (e.g. http://localhost:8080) or set APEXLOAD_API")
		return exitCodeUsageOrConfiguration
	}
	if c.test == "" {
		fmt.Fprintln(stderr, "error: a test id is required (positional <test-id> or --test <id>)")
		return exitCodeUsageOrConfiguration
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	client := NewApiClientWithAuth(c.api, c.apiKey, c.bearerToken)
	savedPath, sizeBytes, err := client.ExportArchiveDataset(ctx, c.test, c.output, c.includeHAR)
	if err != nil {
		fmt.Fprintf(stderr, "error exporting run dataset: %v\n", err)
		return exitCodeControllerOrTransport
	}
	if c.format == "json" {
		b, _ := json.MarshalIndent(map[string]any{
			"test_id":     c.test,
			"output":      savedPath,
			"size_bytes":  sizeBytes,
			"include_har": c.includeHAR,
		}, "", "  ")
		fmt.Fprintln(stdout, string(b))
	} else {
		fmt.Fprintf(stdout, "Exported run dataset for %s -> %s (%d bytes)\n", c.test, savedPath, sizeBytes)
	}
	return exitCodeSuccess
}

func parseArchiveImportArgs(args []string) archiveImportArgs {
	c := archiveImportArgs{
		format:      "text",
		api:         firstNonEmptyCLI(os.Getenv("APEXLOAD_API"), "http://localhost:8080"),
		apiKey:      os.Getenv("APEXLOAD_API_KEY"),
		bearerToken: os.Getenv("APEXLOAD_BEARER_TOKEN"),
		timeout:     10 * time.Minute,
	}
	flags := flag.NewFlagSet("apexctl archive import", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flaggedFile := ""
	flags.BoolVar(&c.help, "help", false, "show help")
	flags.BoolVar(&c.help, "h", false, "show help")
	flags.StringVar(&c.api, "api", c.api, "controller URL")
	flags.StringVar(&c.apiKey, "api-key", c.apiKey, "API key")
	flags.StringVar(&c.bearerToken, "bearer-token", c.bearerToken, "bearer token")
	flags.StringVar(&flaggedFile, "file", "", "path to dataset ZIP archive")
	flags.StringVar(&flaggedFile, "f", "", "path to dataset ZIP archive")
	flags.StringVar(&c.projectID, "project", "", "target project ID")
	flags.StringVar(&c.applicationID, "application", "", "target application ID")
	flags.StringVar(&c.releaseID, "release", "", "target release ID")
	flags.StringVar(&c.name, "name", "", "optional imported run name override")
	flags.StringVar(&c.format, "format", c.format, "output format")
	flags.DurationVar(&c.timeout, "timeout", c.timeout, "transfer timeout")

	if err := flags.Parse(args); err != nil {
		c.err = err
		return c
	}
	remainder := flags.Args()
	positionalFile := ""
	if len(remainder) > 0 {
		positionalFile = remainder[0]
		if err := flags.Parse(remainder[1:]); err != nil {
			c.err = err
			return c
		}
		if flags.NArg() != 0 {
			c.err = fmt.Errorf("unexpected argument %q", flags.Arg(0))
			return c
		}
	}
	if positionalFile != "" && flaggedFile != "" {
		c.err = fmt.Errorf("archive path was supplied both positionally and with --file")
		return c
	}
	c.file = strings.TrimSpace(firstNonEmptyCLI(flaggedFile, positionalFile))
	c.projectID = strings.TrimSpace(c.projectID)
	c.applicationID = strings.TrimSpace(c.applicationID)
	c.releaseID = strings.TrimSpace(c.releaseID)
	c.name = strings.TrimSpace(c.name)
	c.api = strings.TrimRight(strings.TrimSpace(c.api), "/")
	c.apiKey = strings.TrimSpace(c.apiKey)
	c.bearerToken = strings.TrimSpace(c.bearerToken)
	c.format = strings.ToLower(strings.TrimSpace(c.format))
	if c.timeout <= 0 {
		c.err = fmt.Errorf("--timeout must be positive")
	} else if (c.applicationID == "") != (c.releaseID == "") {
		c.err = fmt.Errorf("--application and --release must be specified together")
	} else if err := validateCLIOutputFormat(c.format); err != nil {
		c.err = err
	} else if err := validateCLIControllerURL(c.api); err != nil {
		c.err = err
	}
	return c
}

func runArchiveImportCommand(args []string, stdout, stderr io.Writer) int {
	c := parseArchiveImportArgs(args)
	if c.err != nil {
		fmt.Fprintf(stderr, "error: %v\n", c.err)
		return exitCodeUsageOrConfiguration
	}
	if c.help {
		fmt.Fprintln(stdout, archiveUsage())
		return exitCodeSuccess
	}
	if c.api == "" {
		fmt.Fprintln(stderr, "error: --api is required (e.g. http://localhost:8080) or set APEXLOAD_API")
		return exitCodeUsageOrConfiguration
	}
	if c.file == "" {
		fmt.Fprintln(stderr, "error: a dataset ZIP path is required (positional <zip-path> or --file <path>)")
		return exitCodeUsageOrConfiguration
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	client := NewApiClientWithAuth(c.api, c.apiKey, c.bearerToken)
	res, err := client.ImportArchiveDataset(ctx, c.file, c.projectID, c.applicationID, c.releaseID, c.name)
	if err != nil {
		fmt.Fprintf(stderr, "error importing run dataset: %v\n", err)
		return exitCodeControllerOrTransport
	}
	if c.format == "json" {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Fprintln(stdout, string(b))
	} else if res != nil && res.Test != nil {
		fmt.Fprintf(stdout, "Imported run dataset: %s", res.Test.ID)
		if res.Test.RefKey != "" {
			fmt.Fprintf(stdout, " (%s)", res.Test.RefKey)
		}
		fmt.Fprintln(stdout)
		if res.Test.Name != "" {
			fmt.Fprintf(stdout, "  Name:    %s\n", res.Test.Name)
		}
		if res.Test.ProjectID != "" {
			fmt.Fprintf(stdout, "  Project: %s\n", res.Test.ProjectID)
		}
		if res.ImportedFrom != nil && (res.ImportedFrom.SourceDomainName != "" || res.ImportedFrom.SourceProjectName != "") {
			fmt.Fprintf(stdout, "  Source:  %s / %s\n", res.ImportedFrom.SourceDomainName, res.ImportedFrom.SourceProjectName)
		}
		for _, w := range res.Warnings {
			fmt.Fprintf(stderr, "warning: %s\n", w)
		}
	}
	return exitCodeSuccess
}

func archiveUsage() string {
	return strings.TrimSpace(`
Archive subcommands:
  export    Download a portable results dataset ZIP for a completed run
  import    Import a portable results dataset (or run archive) ZIP into a project
  verify    Recompute archive artifact integrity
  evidence  Capture incarnation-bound final archive evidence (--help for flags)

Common Flags:
  --api          Controller base URL (default APEXLOAD_API or http://localhost:8080)
  --api-key      API key for secured controllers (or APEXLOAD_API_KEY)
  --bearer-token Bearer token for secured controllers (or APEXLOAD_BEARER_TOKEN)
  --format       Output format (text, json)                         [default: text]

Export Flags (apexctl archive export <test-id>):
  --test, -t     Test ID to export (alternative to positional argument)
  --output, -o   Destination ZIP file path (defaults to server filename)
  --include-har  Include scrubbed browser HAR artifacts (requires editor role)
  --timeout      Transfer timeout                                   [default: 10m]

Import Flags (apexctl archive import <zip-path>):
  --file, -f     Path to dataset ZIP archive (alternative to positional argument)
  --project      Target project ID (required when auth scopes by project)
  --application  Target application ID (requires --release)
  --release      Target release ID (requires --application)
  --name         Optional imported run name override
  --timeout      Transfer timeout                                   [default: 10m]

Verify Flags (apexctl archive verify <test-id>):
  --test, -t     Test ID to verify (alternative to the positional argument)

Examples:
  apexctl archive export <test-id> --output ./run-dataset.zip --api http://localhost:8080
  apexctl archive import ./run-dataset.zip --project proj-1 --api http://other-controller:8080
  apexctl archive verify <test-id> --api http://localhost:8080`)
}
