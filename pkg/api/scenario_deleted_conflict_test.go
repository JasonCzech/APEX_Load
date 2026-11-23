package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A write whose scenario was deleted while it waited is a 409 asking to
// reload, wrapped or not; any other error is left to the caller.
func TestScenarioDeletedWhileSavingIsAConflict(t *testing.T) {
	for _, err := range []error{storage.ErrScenarioDeletedConcurrently, fmt.Errorf("%w: scenario-x", storage.ErrScenarioDeletedConcurrently)} {
		recorder := httptest.NewRecorder()
		if !writeScenarioDeletedConflict(recorder, err) || recorder.Code != http.StatusConflict ||
			!strings.Contains(recorder.Body.String(), "reload and retry") {
			t.Fatalf("%v: wrote %d %s", err, recorder.Code, recorder.Body.String())
		}
	}
	recorder := httptest.NewRecorder()
	if writeScenarioDeletedConflict(recorder, errors.New("other")) || writeScenarioDeletedConflict(recorder, nil) || recorder.Body.Len() != 0 {
		t.Fatal("another error was written as a conflict")
	}
}
