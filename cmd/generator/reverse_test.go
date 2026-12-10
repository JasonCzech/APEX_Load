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
		http.StatusConflict:            false,
		http.StatusTooManyRequests:     false,
		http.StatusRequestTimeout:      false,
		http.StatusServiceUnavailable:  false,
		http.StatusInternalServerError: false,
	} {
		if got := reverseEnrollmentRejectionIsPermanent(status); got != want {
			t.Errorf("reverseEnrollmentRejectionIsPermanent(%d) = %v, want %v", status, got, want)
		}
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

// TestReverseConnectorRetriesAmbiguousPoolOwnershipAtMaxBackoff: ambiguous
// fleet-pool ownership is logged and retried at the maximum backoff, never a
// terminal exit (a 409 was always retried; the generator must join by itself
// once an administrator fixes the pools).
func TestReverseConnectorRetriesAmbiguousPoolOwnershipAtMaxBackoff(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"ambiguous","code":"ambiguous_fleet_pool_ownership"}`))
	}))
	defer server.Close()
	// The first retry waits reverseConnectMaxBackoff, so within a few
	// seconds there is exactly one attempt and the connector is still
	// running when the context ends.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("connector error = %v, want it still retrying at the deadline", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d within 4s, want 1 (retry at the %s maximum backoff)", got, reverseConnectMaxBackoff)
	}
}
