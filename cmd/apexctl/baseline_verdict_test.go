package main

import (
	"errors"
	"testing"
)

func TestBaselineVerdictCIGate(t *testing.T) {
	for _, tc := range []struct {
		body string
		code int
	}{{`{"verdict":{"status":"passed","unavailable":0,"evaluated":3}}`, 0}, {`{"verdict":{"status":"regressed","unavailable":1}}`, exitCodeTestFailure}, {`{"verdict":{"status":"regressed","unavailable":0,"evaluated":1,"evidence":[{"metric":"device_ui_p90","status":"regressed","current":4000,"baseline":800,"reason":"The baseline had more runs that failed or were not timed: 3 of 300 (1.0%) against 0 of 300 (0.0%) in the current run. The baseline's P90 leaves those runs out, but they are too few to explain the slower P90"}]}}`, exitCodeTestFailure}, {`{"verdict":{"status":"not_evaluated"}}`, exitCodeControllerOrTransport}, {`{"verdict":{"status":"passed","unavailable":1}}`, exitCodeControllerOrTransport}, {`{"verdict":{"status":"passed","unavailable":0,"evaluated":0}}`, exitCodeControllerOrTransport}, {`{}`, exitCodeControllerOrTransport}, {`broken`, exitCodeControllerOrTransport}} {
		err := checkBaselineVerdict([]byte(tc.body))
		if tc.code == 0 {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		var e *verdictError
		if !errors.As(err, &e) || e.code != tc.code {
			t.Fatalf("%s: %v", tc.body, err)
		}
	}
}
