package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/api"
)

func TestReportCatalogWritesThenChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "reportBlockCatalog.ts")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-check", "-out", path}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "is stale") {
		t.Fatalf("check before write: code %d stderr %q", code, stderr.String())
	}
	stderr.Reset()
	if code := run([]string{"-out", path}, &stdout, &stderr); code != 0 {
		t.Fatalf("write: code %d stderr %q", code, stderr.String())
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := api.GenerateReportBlockCatalogTS()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, want) {
		t.Fatal("written catalog differs from the generator's output")
	}
	if code := run([]string{"-check", "-out", path}, &stdout, &stderr); code != 0 {
		t.Fatalf("check after write: code %d stderr %q", code, stderr.String())
	}
	if err := os.WriteFile(path, append(written, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"-check", "-out", path}, &stdout, &stderr); code != 1 {
		t.Fatalf("check after an edit: code %d", code)
	}
}

func TestReportCatalogRejectsUnknownFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-bogus"}, &stdout, &stderr); code != 2 {
		t.Fatalf("unknown flag: code %d", code)
	}
}
