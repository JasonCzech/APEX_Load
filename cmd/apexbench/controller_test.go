package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv(controllerHelperEnv) == "1" {
		if err := runControllerHelper(); err != nil {
			fmt.Fprintln(os.Stderr, "apexbench controller helper:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestMeasureControllerCapacitySmoke(t *testing.T) {
	for _, isolate := range []bool{false, true} {
		name := "in-process"
		wantIsolation := "in-process"
		if isolate {
			name = "out-of-process"
			wantIsolation = "out-of-process"
		}
		t.Run(name, func(t *testing.T) {
			cfg, err := defaultControllerCalibrationConfig("smoke")
			if err != nil {
				t.Fatalf("defaultControllerCalibrationConfig: %v", err)
			}
			cfg.IsolateGenerators = isolate
			// Includes schema setup and helper startup under the race detector.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()

			report, err := MeasureControllerCapacity(ctx, cfg)
			if err != nil {
				t.Fatalf("MeasureControllerCapacity: %v", err)
			}
			if report.GeneratorIsolation != wantIsolation {
				t.Fatalf("GeneratorIsolation = %q, want %q", report.GeneratorIsolation, wantIsolation)
			}
			if report.CacheType == "" || report.HostOS == "" || report.HostArch == "" || report.HostLogicalCores <= 0 {
				t.Fatalf("missing provenance fields in report: %+v", report)
			}
			if len(report.Tiers) != 1 {
				t.Fatalf("tiers len = %d, want 1", len(report.Tiers))
			}
			tier := report.Tiers[0]
			if tier.ActiveRuns != 2 {
				t.Fatalf("ActiveRuns = %d, want 2", tier.ActiveRuns)
			}
			if tier.ActiveMetricStreams < 4 {
				t.Fatalf("ActiveMetricStreams = %d, want >= 4", tier.ActiveMetricStreams)
			}
			if tier.HostedSessions < 2 {
				t.Fatalf("HostedSessions = %d, want >= 2", tier.HostedSessions)
			}
			if tier.ObservedWSClients < 4 {
				t.Fatalf("ObservedWSClients = %d, want >= 4", tier.ObservedWSClients)
			}
			if tier.FanoutMessagesPerSec <= 0 {
				t.Fatalf("FanoutMessagesPerSec = %v, want > 0", tier.FanoutMessagesPerSec)
			}
			if tier.LoadScore <= 0 {
				t.Fatalf("LoadScore = %v, want > 0", tier.LoadScore)
			}
			for _, key := range []string{"heap", "cpu", "metric_streams", "fanout_lag", "websocket_clients", "sessions", "db_pool_wait"} {
				if _, ok := tier.LoadComponents[key]; !ok {
					t.Fatalf("missing load component %q in %+v", key, tier.LoadComponents)
				}
			}
			md := RenderControllerCalibrationMarkdown(report)
			if !strings.Contains(md, "Controller Calibration Report") || !strings.Contains(md, "| smoke |") {
				t.Fatalf("unexpected markdown:\n%s", md)
			}
		})
	}
}
