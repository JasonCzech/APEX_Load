//go:build multirun_audit_regression

package http

import "testing"

func TestMultirunAudit_H5_ResponseCaptureBudgetExhaustionMaskedOnHTTPRead(t *testing.T) {
	budget := &responseCaptureBudget{limit: 8}
	lease := budget.lease()
	_ = lease.reserve(8)

	surfaced := fixedResponseReadError(lease.exhaustedError())
	if surfaced == "response content read failed" {
		t.Fatalf("response capture budget exhaustion masked to generic %q (H5)", surfaced)
	}
}
