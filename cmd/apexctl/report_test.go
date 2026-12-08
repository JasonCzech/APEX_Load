package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reportTestServer serves a run in project p1, the definitions list and the
// report routes, recording every request.
func reportTestServer(t *testing.T, notCaptured string, requests *[]*http.Request) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests = append(*requests, r)
		switch {
		case r.URL.Path == "/api/v1/tests/run-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"run-1","name":"Run","status":"COMPLETED","project_id":"p1"}`))
		case r.URL.Path == "/api/v1/reports/definitions":
			if r.URL.Query().Get("project_id") != "p1" {
				http.Error(w, `{"error":"project_id is required"}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"catalog_version":"abc","definitions":[` +
				`{"id":"builtin:engineer","name":"Engineer","base_profile":"engineer","blocks":[{"block":"section.verdict"}]},` +
				`{"id":"t-1","name":"Weekly Review","base_profile":"executive","blocks":[{"block":"card.timeline"},{"block":"card.exemplars","hidden":true}]},` +
				`{"id":"t-2","name":"Duplicate","base_profile":"engineer","blocks":[]},` +
				`{"id":"t-3","name":"duplicate","base_profile":"engineer","blocks":[]}]}`))
		case strings.HasSuffix(r.URL.Path, "/report") || strings.HasSuffix(r.URL.Path, "/archive/report"):
			if r.URL.Query().Get("definition") != "" {
				w.Header().Set("X-Report-Not-Captured", notCaptured)
			}
			w.Header().Set("Content-Disposition", `attachment; filename="apexload-archive-report-run-1-engineer.`+firstNonEmptyCLI(r.URL.Query().Get("format"), "html")+`"`)
			_, _ = w.Write([]byte("REPORT"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestReportExportCommandBuildsRequest(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantPath  string
		wantQuery url.Values
	}{
		{"builtin pptx", []string{"--definition", "builtin:engineer", "--format", "pptx"}, "/api/v1/tests/run-1/archive/report", url.Values{"definition": {"builtin:engineer"}, "format": {"pptx"}}},
		{"template by name", []string{"--definition", "weekly review", "--format", "pdf"}, "/api/v1/tests/run-1/archive/report", url.Values{"definition": {"t-1"}, "format": {"pdf"}}},
		{"template by id", []string{"--definition", "t-2", "--format", "csv"}, "/api/v1/tests/run-1/archive/report", url.Values{"definition": {"t-2"}, "format": {"csv"}}},
		{"html uses the report route", []string{"--definition", "builtin:engineer", "--format", "html"}, "/api/v1/tests/run-1/report", url.Values{"definition": {"builtin:engineer"}}},
		{"profile", []string{"--profile", "Executive", "--format", "docx"}, "/api/v1/tests/run-1/archive/report", url.Values{"profile": {"executive"}, "format": {"docx"}}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var requests []*http.Request
			server := reportTestServer(t, "", &requests)
			output := filepath.Join(t.TempDir(), "out", "report.bin")
			var out, errOut bytes.Buffer
			args := append([]string{"export", "run-1", "--api", server.URL, "-o", output}, test.args...)
			if code := executeReportCommand(context.Background(), args, &out, &errOut); code != exitCodeSuccess {
				t.Fatalf("exit %d: %s", code, errOut.String())
			}
			last := requests[len(requests)-1]
			if last.URL.Path != test.wantPath || last.URL.Query().Encode() != test.wantQuery.Encode() {
				t.Fatalf("request %s?%s, want %s?%s", last.URL.Path, last.URL.RawQuery, test.wantPath, test.wantQuery.Encode())
			}
			if body, err := os.ReadFile(output); err != nil || string(body) != "REPORT" {
				t.Fatalf("output %q %v", body, err)
			}
			if !strings.Contains(out.String(), "Wrote "+output) {
				t.Fatalf("stdout %q", out.String())
			}
		})
	}
	// Without -o the controller's file name is used, in the working directory.
	var requests []*http.Request
	server := reportTestServer(t, "", &requests)
	t.Chdir(t.TempDir())
	var out, errOut bytes.Buffer
	if code := executeReportCommand(context.Background(), []string{"export", "run-1", "--api", server.URL, "--format", "pptx"}, &out, &errOut); code != exitCodeSuccess {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if _, err := os.Stat("apexload-archive-report-run-1-engineer.pptx"); err != nil {
		t.Fatal(err)
	}
	// "-o -" writes to standard output.
	out.Reset()
	if code := executeReportCommand(context.Background(), []string{"export", "run-1", "--api", server.URL, "--format", "csv", "-o", "-"}, &out, &errOut); code != exitCodeSuccess || out.String() != "REPORT" {
		t.Fatalf("stdout export: exit %d %q", code, out.String())
	}
}

func TestReportExportWarnsOnNotCapturedBlocks(t *testing.T) {
	var requests []*http.Request
	header := url.QueryEscape("Trace exemplars") + "," + url.QueryEscape("Iteration replay, step 2")
	server := reportTestServer(t, header, &requests)
	var out, errOut bytes.Buffer
	args := []string{"export", "run-1", "--api", server.URL, "--definition", "builtin:engineer", "--format", "pdf", "-o", filepath.Join(t.TempDir(), "r.pdf")}
	if code := executeReportCommand(context.Background(), args, &out, &errOut); code != exitCodeSuccess {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, want := range []string{"warning: not captured: Trace exemplars\n", "warning: not captured: Iteration replay, step 2\n"} {
		if !strings.Contains(errOut.String(), want) {
			t.Fatalf("stderr %q lacks %q", errOut.String(), want)
		}
	}
	// An empty header warns about nothing.
	server = reportTestServer(t, "", &requests)
	errOut.Reset()
	args[3] = server.URL
	if code := executeReportCommand(context.Background(), args, &out, &errOut); code != exitCodeSuccess || strings.Contains(errOut.String(), "warning") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if got := decodeReportNotCaptured(" , a%2Cb ,%E2%80%94,"); len(got) != 2 || got[0] != "a,b" || got[1] != "—" {
		t.Fatalf("decode = %q", got)
	}
}

func TestReportExportRejectsDefinitionAndProfileTogether(t *testing.T) {
	var requests []*http.Request
	server := reportTestServer(t, "", &requests)
	cases := []struct {
		args []string
		want string
		code int
	}{
		{[]string{"export", "run-1", "--definition", "builtin:engineer", "--profile", "engineer", "--format", "pdf"}, "cannot be used together", exitCodeUsageOrConfiguration},
		{[]string{"export", "run-1", "--definition", "builtin:engineer"}, "--format is required", exitCodeUsageOrConfiguration},
		{[]string{"export", "run-1", "--format", "xlsx"}, "--format must be", exitCodeUsageOrConfiguration},
		{[]string{"export", "--format", "pdf"}, "usage:", exitCodeUsageOrConfiguration},
		{[]string{"export", "run-1", "--definition", "DUPLICATE", "--format", "pdf"}, `matches 2 report definitions (t-2, t-3)`, exitCodeUsageOrConfiguration},
		{[]string{"export", "run-1", "--definition", "missing", "--format", "pdf"}, `no report definition in project p1`, exitCodeUsageOrConfiguration},
		{[]string{"export", "unknown-run", "--definition", "weekly review", "--format", "pdf"}, "404", exitCodeControllerOrTransport},
		{[]string{"frobnicate"}, "unknown report command", exitCodeUsageOrConfiguration},
	}
	for _, test := range cases {
		requests = nil
		var out, errOut bytes.Buffer
		args := append(append([]string{}, test.args...), "--api", server.URL)
		if test.args[0] == "frobnicate" {
			args = test.args
		}
		code := executeReportCommand(context.Background(), args, &out, &errOut)
		if code != test.code || !strings.Contains(errOut.String(), test.want) {
			t.Errorf("%v: exit %d, stderr %q, want %d and %q", test.args, code, errOut.String(), test.code, test.want)
		}
		for _, request := range requests {
			if strings.Contains(request.URL.Path, "report") && request.URL.Path != "/api/v1/reports/definitions" {
				t.Errorf("%v: a refused export still requested %s", test.args, request.URL.Path)
			}
		}
	}
}

func TestReportDefinitionsCommandListsProject(t *testing.T) {
	var requests []*http.Request
	server := reportTestServer(t, "", &requests)
	var out, errOut bytes.Buffer
	if code := executeReportCommand(context.Background(), []string{"definitions", "--project", "p1", "--api", server.URL}, &out, &errOut); code != exitCodeSuccess {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "t-1\tWeekly Review\texecutive\t1 blocks\n") {
		t.Fatalf("stdout %q", out.String())
	}
	if code := executeReportCommand(context.Background(), []string{"definitions", "--api", server.URL}, &out, &errOut); code != exitCodeUsageOrConfiguration {
		t.Fatalf("missing --project: exit %d", code)
	}
	if handler, ok := apexctlCommandHandlers["report"]; !ok || handler == nil {
		t.Fatal("apexctl report is not wired into apexctlCommandHandlers")
	}
}
