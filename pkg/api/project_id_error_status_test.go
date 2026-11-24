package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// WP4.1: a store write refused by a project_id constraint is the caller's
// missing project, so a handler that reports it as an internal error answers
// 400 with the sentinel's text and none of the driver detail.
func TestWriteErrorAnswersProjectIDConstraintAsBadRequest(t *testing.T) {
	// The store wraps the driver's refusal this way (storage
	// classifyProjectIDConstraint, proven per dialect by
	// TestProjectIDRejectsNullAndEmpty).
	cause := fmt.Errorf("%w: constraint failed: CHECK constraint failed: project_id <> '' (275)", storage.ErrProjectIDRequired)
	recorder := httptest.NewRecorder()
	writeError(recorder, http.StatusInternalServerError, fmt.Sprintf("save application: %v", cause))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%s)", recorder.Code, recorder.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["error"] != storage.ErrProjectIDRequired.Error() || strings.Contains(recorder.Body.String(), "constraint") {
		t.Fatalf("body = %s, want only the sentinel", recorder.Body.String())
	}

	// Any other internal error keeps the generic envelope.
	recorder = httptest.NewRecorder()
	writeError(recorder, http.StatusInternalServerError, "database is locked")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("other internal error status = %d, want 500", recorder.Code)
	}
}
