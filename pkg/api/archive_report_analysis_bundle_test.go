package api

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"io"
	"strings"
	"testing"
)

func TestRunArchiveAnalysisBundleProvidesRowBasedProfileTables(t *testing.T) {
	report := samplePDFRunArchiveReport()
	for _, profile := range []string{"executive", "engineer", "audit"} {
		t.Run(profile, func(t *testing.T) {
			var output bytes.Buffer
			if err := writeRunArchiveAnalysisBundle(report, &output, profile, nil, nil); err != nil {
				t.Fatal(err)
			}
			archive, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
			if err != nil {
				t.Fatal(err)
			}
			summary, err := csv.NewReader(bytes.NewReader(readDOCXTestPart(t, archive, "run_summary.csv"))).ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			if len(summary) != 2 || summary[1][0] != report.Manifest.TestID || summary[1][1] != profile {
				t.Fatalf("run summary rows = %#v", summary)
			}
			if profile == "audit" {
				if strings.Contains(strings.Join(summary[0], ","), "peak_successful_transaction_tps") {
					t.Fatal("audit table disclosed performance measures")
				}
				if _, err := zipPart(archive, "artifacts.csv"); err != nil {
					t.Fatal(err)
				}
				if _, err := zipPart(archive, "transaction_sla.csv"); err == nil {
					t.Fatal("audit bundle included technical SLA table")
				}
			} else {
				part, err := zipPart(archive, "transaction_sla.csv")
				if err != nil {
					t.Fatal(err)
				}
				reader, err := part.Open()
				if err != nil {
					t.Fatal(err)
				}
				sla, err := io.ReadAll(reader)
				_ = reader.Close()
				if err != nil {
					t.Fatal(err)
				}
				// EX5.2: the stable status key beside the label text.
				if header := strings.SplitN(string(sla), "\n", 2)[0]; !strings.HasSuffix(strings.TrimSpace(header), "result,result_kind,result_status") {
					t.Fatalf("transaction_sla.csv header = %q", header)
				}
				if _, err := zipPart(archive, "findings.csv"); err != nil {
					t.Fatal(err)
				}
				if _, err := zipPart(archive, "root_cause_hypotheses.csv"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := zipPart(archive, "README.txt"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRunArchiveAnalysisBundleRejectsIncompleteReportAndUnknownProfile(t *testing.T) {
	var output bytes.Buffer
	if err := writeRunArchiveAnalysisBundle(nil, &output, "executive", nil, nil); err == nil {
		t.Fatal("nil report was accepted")
	}
	if err := writeRunArchiveAnalysisBundle(samplePDFRunArchiveReport(), &output, "unknown", nil, nil); err == nil || !strings.Contains(err.Error(), "unknown report profile") {
		t.Fatalf("unknown profile error = %v", err)
	}
}

// A name from the system under test is text in every table, not a formula.
func TestRunArchiveAnalysisBundleCellsAreNotFormulas(t *testing.T) {
	formula := `=HYPERLINK("https://evil.example")`
	report := samplePDFRunArchiveReport()
	view := reportRootCauseFromV2(reportOnsetTestAssessment(), nil)
	view.Hypotheses[0].Title, view.Hypotheses[0].Falsification = formula, "@"+formula
	view.Causes = []ReportRootCauseCause{{Signature: "slow_query", Title: formula, Reason: "+1+1"}}
	report.RootCauseView = &view
	var output bytes.Buffer
	if err := writeRunArchiveAnalysisBundle(report, &output, "engineer", nil, nil); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	if err != nil {
		t.Fatal(err)
	}
	escaped := 0
	for _, file := range archive.File {
		if !strings.HasSuffix(file.Name, ".csv") {
			continue
		}
		rows, err := csv.NewReader(bytes.NewReader(readDOCXTestPart(t, archive, file.Name))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			for _, cell := range row {
				if reportCSVSafeCell(cell) != cell {
					t.Errorf("%s: %q", file.Name, cell)
				}
				if strings.HasPrefix(cell, "'") {
					escaped++
				}
			}
		}
	}
	if escaped < 4 {
		t.Errorf("%d cells escaped", escaped)
	}
}
