//go:build multirun_audit_regression

package engine

import "testing"

func TestMultirunAudit_H5_ResponseCaptureBudgetExhaustionClassifiedAsOther(t *testing.T) {
	class := ClassifyError(0, "HTTP response capture memory budget (268435456 bytes) exhausted", false)
	if class == ErrorClassOther {
		t.Fatalf("response capture budget exhaustion classified as %q instead of %q (H5)", class, ErrorClassResourceLimit)
	}
}
