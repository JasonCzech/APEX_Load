package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReportExportExitCodesWithoutProject: when the controller does not say
// which project the run belongs to, a definition name, an unknown built-in
// and an unknown profile are usage errors (exit 2) and no report is
// requested; a built-in or a profile still exports.
func TestReportExportExitCodesWithoutProject(t *testing.T) {
	var requests []*http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r)
		switch {
		case r.URL.Path == "/api/v1/tests/run-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"run-1","name":"Run","status":"COMPLETED"}`))
		case strings.HasSuffix(r.URL.Path, "/archive/report"):
			_, _ = w.Write([]byte("REPORT"))
		default:
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	cases := []struct {
		args []string
		want string
		code int
	}{
		{[]string{"--definition", "Weekly Review"}, "a definition name cannot be resolved", exitCodeUsageOrConfiguration},
		{[]string{"--definition", "builtin:nope"}, "is not a built-in report definition", exitCodeUsageOrConfiguration},
		{[]string{"--definition", "BUILTIN:NOPE"}, "is not a built-in report definition", exitCodeUsageOrConfiguration},
		{[]string{"--profile", "nope"}, "--profile must be executive, engineer, audit", exitCodeUsageOrConfiguration},
		{[]string{"--definition", "builtin:audit"}, "", exitCodeSuccess},
		{[]string{"--profile", "Executive"}, "", exitCodeSuccess},
	}
	for _, test := range cases {
		requests = nil
		var out, errOut bytes.Buffer
		args := append([]string{"export", "run-1", "--api", server.URL, "--format", "pdf", "-o", filepath.Join(t.TempDir(), "r.pdf")}, test.args...)
		code := executeReportCommand(context.Background(), args, &out, &errOut)
		if code != test.code || !strings.Contains(errOut.String(), test.want) {
			t.Errorf("%v: exit %d, stderr %q, want %d and %q", test.args, code, errOut.String(), test.code, test.want)
		}
		if test.code != exitCodeSuccess {
			for _, request := range requests {
				if strings.Contains(request.URL.Path, "report") {
					t.Errorf("%v: a refused export still requested %s", test.args, request.URL.Path)
				}
			}
		}
	}
}

// TestReportExportRefusesBinaryToTerminal: -o - refuses pdf, docx and pptx
// when standard output is a terminal (exit 2, nothing requested); html and
// csv, and any format to a pipe, are written.
func TestReportExportRefusesBinaryToTerminal(t *testing.T) {
	var requests []*http.Request
	server := reportTestServer(t, "", &requests)
	terminal := true
	previous := reportOutputIsTerminal
	reportOutputIsTerminal = func(io.Writer) bool { return terminal }
	t.Cleanup(func() { reportOutputIsTerminal = previous })
	for _, format := range []string{"pdf", "docx", "pptx", "html", "csv"} {
		requests = nil
		var out, errOut bytes.Buffer
		code := executeReportCommand(context.Background(), []string{"export", "run-1", "--api", server.URL, "--profile", "engineer", "--format", format, "-o", "-"}, &out, &errOut)
		binary := format == "pdf" || format == "docx" || format == "pptx"
		switch {
		case binary && (code != exitCodeUsageOrConfiguration || !strings.Contains(errOut.String(), "refusing to write") || len(requests) != 0):
			t.Errorf("%s to a terminal: exit %d, stderr %q, %d requests", format, code, errOut.String(), len(requests))
		case !binary && (code != exitCodeSuccess || out.String() != "REPORT"):
			t.Errorf("%s to a terminal: exit %d, out %q", format, code, out.String())
		}
	}
	terminal = false
	var out, errOut bytes.Buffer
	if code := executeReportCommand(context.Background(), []string{"export", "run-1", "--api", server.URL, "--format", "pdf", "-o", "-"}, &out, &errOut); code != exitCodeSuccess || out.String() != "REPORT" {
		t.Fatalf("pdf to a pipe: exit %d, stderr %q", code, errOut.String())
	}
	// The real check: a buffer and the null device are not terminals.
	if previous(&bytes.Buffer{}) {
		t.Fatal("a buffer counts as a terminal")
	}
	if null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		defer null.Close()
		if previous(null) {
			t.Fatal("the null device counts as a terminal")
		}
	}
}
