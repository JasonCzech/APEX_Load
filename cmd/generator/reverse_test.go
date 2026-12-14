package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReverseConnectorConfigRequiresSecureProductionEnrollment(t *testing.T) {
	base := reverseConnectorConfig{
		URL: "https://controller.example", GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32), Production: true,
	}
	if err := base.validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	insecure := base
	insecure.URL = "http://controller.example"
	if err := insecure.validate(); err == nil {
		t.Fatal("production HTTP controller URL was accepted")
	}
	burst := base
	burst.Lifecycle = "burst"
	if err := burst.validate(); err == nil {
		t.Fatal("burst config without launch nonce was accepted")
	}
}

func TestReverseConnectorBuildsGatewayURL(t *testing.T) {
	config := reverseConnectorConfig{URL: "https://controller.example/base/?old=true"}
	if got, want := config.websocketURL(), "wss://controller.example/base/api/v1/generator-gateway/connect"; got != want {
		t.Fatalf("websocketURL = %q, want %q", got, want)
	}
	slot2 := 2
	slotConfig := reverseConnectorConfig{URL: "https://controller.example/base", ExecutionSlot: &slot2}
	if got, want := slotConfig.websocketURL(), "wss://controller.example/base/api/v1/generator-gateway/slots/2/connect"; got != want {
		t.Fatalf("slot2 websocketURL = %q, want %q", got, want)
	}
	slot0 := 0
	if got, want := slotConfig.websocketURLForSlot(&slot0), "wss://controller.example/base/api/v1/generator-gateway/connect"; got != want {
		t.Fatalf("slot0 websocketURLForSlot = %q, want %q", got, want)
	}
}

func TestReverseEnrollmentRejectionIsPermanent(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusUnauthorized:        true,
		http.StatusForbidden:           true,
		http.StatusBadRequest:          true,
		http.StatusConflict:            true,
		http.StatusTooManyRequests:     false,
		http.StatusRequestTimeout:      false,
		http.StatusServiceUnavailable:  false,
		http.StatusInternalServerError: false,
	} {
		if got := reverseEnrollmentRejectionIsPermanent(status, ""); got != want {
			t.Errorf("reverseEnrollmentRejectionIsPermanent(%d) = %v, want %v", status, got, want)
		}
	}
	// Only a wrong-slot redirect makes a 409 transient.
	if reverseEnrollmentRejectionIsPermanent(http.StatusConflict, reverseWrongExecutionSlotCode) {
		t.Error("a 409 wrong_execution_slot redirect must be retried")
	}
	if !reverseEnrollmentRejectionIsPermanent(http.StatusConflict, reverseAmbiguousOwnershipCode) {
		t.Error("a 409 ambiguous fleet-pool ownership must end the connector, as before scale-out")
	}
	if reverseConnectMaxBackoff > 15*time.Second {
		t.Fatalf("reverse reconnect backoff cap %s exceeds the HA takeover budget", reverseConnectMaxBackoff)
	}
}

func TestReverseConnectorFollowsWrongExecutionSlotRedirect(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/generator-gateway/connect":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"wrong slot","code":"wrong_execution_slot","execution_slot":` + strconv.Itoa(2) + `}`))
		case "/api/v1/generator-gateway/slots/2/connect":
			http.Error(w, "reached slot 2; end test", http.StatusUnauthorized)
		default:
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("connector error = %v, want HTTP 401 after slot 2 redirect", err)
	}
	if len(paths) != 2 || paths[0] != "/api/v1/generator-gateway/connect" || paths[1] != "/api/v1/generator-gateway/slots/2/connect" {
		t.Fatalf("dial paths = %v, want slot 0 -> slots/2", paths)
	}
}

// A throttled enrollment must be retried; only a permanent rejection ends the
// connector.
func TestReverseConnectorRetriesRateLimitedEnrollment(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "generator gateway rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "generator enrollment was rejected", http.StatusUnauthorized)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("connector error = %v, want the permanent 401 rejection", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("enrollment attempts = %d, want 2 (429 retried, 401 final)", got)
	}
}

// TestReverseConnectorExitsOnAmbiguousPoolOwnership: ambiguous fleet-pool
// ownership is a 409 only an administrator can resolve. As before scale-out
// existed, the connector ends with that reason instead of retrying forever
// (only a wrong_execution_slot 409 is retried).
func TestReverseConnectorExitsOnAmbiguousPoolOwnership(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"ambiguous","code":"ambiguous_fleet_pool_ownership"}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "more than one fleet pool") {
		t.Fatalf("connector error = %v, want a terminal ambiguous-ownership rejection", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1 (no retry)", got)
	}
}
