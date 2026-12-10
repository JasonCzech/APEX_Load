// Command reportcatalog regenerates the dashboard's report block catalog
// (dashboard/src/types/generated/reportBlockCatalog.ts) from the block
// catalog in pkg/api: every report block, the ReportBlockId union and the
// shared metric, SLA status and time vocabularies. Run from the repository
// root:
//
//	go run ./cmd/reportcatalog           # rewrite the catalog
//	go run ./cmd/reportcatalog -check    # exit non-zero if it is stale
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jasonczech/apexload/pkg/api"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the command, separated from main so tests can drive it.
func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("reportcatalog", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("out", api.ReportBlockCatalogTSPath, "output path for the generated TypeScript report block catalog")
	check := flags.Bool("check", false, "verify the committed catalog matches instead of writing")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	content, err := api.GenerateReportBlockCatalogTS()
	if err != nil {
		fmt.Fprintf(stderr, "generate report block catalog: %v\n", err)
		return 1
	}
	if *check {
		existing, err := os.ReadFile(*out)
		if err != nil || !bytes.Equal(existing, content) {
			fmt.Fprintf(stderr, "%s is stale — run `go run ./cmd/reportcatalog`\n", *out)
			return 1
		}
		return 0
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fmt.Fprintf(stderr, "mkdir %s: %v\n", filepath.Dir(*out), err)
		return 1
	}
	if err := os.WriteFile(*out, content, 0o644); err != nil {
		fmt.Fprintf(stderr, "write %s: %v\n", *out, err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s\n", *out)
	return 0
}
