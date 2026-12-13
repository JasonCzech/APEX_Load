package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// networkPhaseHistorySample is a live interval as the controller marshals it:
// the fleet phase averages, the server/no-response split and the phase
// observation counts. Zero averages are omitted, as LiveMetrics omits them.
func networkPhaseHistorySample(at time.Time, dns float64) map[string]any {
	sample := map[string]any{
		"timestamp":          at,
		"avg_response_ms":    120.0,
		"avg_connect_ms":     4.5,
		"avg_tls_ms":         9.25,
		"avg_ttfb_ms":        80.0,
		"avg_wait_ms":        30.0,
		"avg_server_ms":      62.0,
		"avg_no_response_ms": 6.0,
		"phase_observed":     json.RawMessage(`{"dns":3,"connect":4,"tls":4,"no_ttfb":1,"no_ttfb_setup_ms":2.5,"no_ttfb_remainder_ms":60}`),
	}
	if dns > 0 {
		sample["avg_dns_ms"] = dns
	}
	return sample
}

// exerciseNetworkPhaseHistory saves a legacy row with no phase data and two
// rows with phases, and checks the phases survive the round trip while the
// legacy row reads back as unknown.
func exerciseNetworkPhaseHistory(t *testing.T, store *SQLiteStore, now time.Time) {
	t.Helper()
	for _, id := range []string{"run", "older", "percentiles-run"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveHistory("run", now, map[string]any{"timestamp": now, "avg_response_ms": 100.0}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory("run", now.Add(time.Second), networkPhaseHistorySample(now.Add(time.Second), 1.75)); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory("run", now.Add(2*time.Second), networkPhaseHistorySample(now.Add(2*time.Second), 0)); err != nil {
		t.Fatal(err)
	}
	history, err := store.GetHistory("run")
	if err != nil || len(history) != 3 {
		t.Fatalf("GetHistory: %+v, err=%v", history, err)
	}
	if legacy := history[0].(IntervalSummaryRecord); legacy.NetworkPhases != nil {
		t.Fatalf("a row without phases must read back as unknown, got %+v", legacy.NetworkPhases)
	}
	for index, dns := range map[int]float64{1: 1.75, 2: 0} {
		got := history[index].(IntervalSummaryRecord).NetworkPhases
		if got == nil {
			t.Fatalf("row %d lost its network phases", index)
		}
		if got.AvgDNSMs != dns || got.AvgConnectMs != 4.5 || got.AvgTLSMs != 9.25 || got.AvgTTFBMs != 80 || got.AvgWaitMs != 30 {
			t.Fatalf("row %d phase averages = %+v", index, got)
		}
		if got.AvgServerMs == nil || *got.AvgServerMs != 62 || got.AvgNoResponseMs == nil || *got.AvgNoResponseMs != 6 {
			t.Fatalf("row %d server/no-response split = %v / %v", index, got.AvgServerMs, got.AvgNoResponseMs)
		}
		var observed map[string]float64
		if err := json.Unmarshal(got.PhaseObserved, &observed); err != nil {
			t.Fatalf("row %d phase_observed %q: %v", index, got.PhaseObserved, err)
		}
		if observed["dns"] != 3 || observed["connect"] != 4 || observed["tls"] != 4 || observed["no_ttfb"] != 1 || observed["no_ttfb_setup_ms"] != 2.5 || observed["no_ttfb_remainder_ms"] != 60 {
			t.Fatalf("row %d phase_observed = %+v", index, observed)
		}
	}
	// A generator that predates phase observations sends averages only, or an
	// explicit null: the averages are kept and the observations stay unknown.
	for offset, observed := range map[int]any{3: nil, 4: json.RawMessage(`null`)} {
		at := now.Add(time.Duration(offset) * time.Second)
		sample := map[string]any{"timestamp": at, "avg_connect_ms": 4.5, "avg_ttfb_ms": 80.0}
		if observed != nil {
			sample["phase_observed"] = observed
		}
		if err := store.SaveHistory("older", at, sample); err != nil {
			t.Fatal(err)
		}
	}
	older, err := store.GetHistory("older")
	if err != nil || len(older) != 2 {
		t.Fatalf("GetHistory(older): %+v, err=%v", older, err)
	}
	for index, row := range older {
		got := row.(IntervalSummaryRecord).NetworkPhases
		if got == nil || got.AvgConnectMs != 4.5 || got.AvgTTFBMs != 80 || len(got.PhaseObserved) != 0 || got.AvgServerMs != nil || got.AvgNoResponseMs != nil {
			t.Fatalf("older row %d phases = %+v", index, got)
		}
	}
	limited, err := store.GetHistoryLimit("run", 1)
	if err != nil || len(limited) != 1 || limited[0].(IntervalSummaryRecord).NetworkPhases == nil {
		t.Fatalf("GetHistoryLimit lost the phases: %+v, err=%v", limited, err)
	}

	// Per-phase percentiles ride inside the existing network_phases_json column:
	// they round-trip verbatim, a row without them reads back with none
	// (unknown, never zero), and a null blob counts as absent. Exercised here
	// so both SQLite and PostgreSQL parity tests cover them.
	const percentiles = `{"version":1,"dns":{"samples":3,"p50_ms":1,"p90_ms":2,"p95_ms":2.5,"p99_ms":3},"server":{"samples":9,"p50_ms":50,"p90_ms":80,"p95_ms":90,"p99_ms":99}}`
	withPercentiles := networkPhaseHistorySample(now.Add(time.Second), 1.75)
	withPercentiles["phase_percentiles"] = json.RawMessage(percentiles)
	nullPercentiles := networkPhaseHistorySample(now.Add(2*time.Second), 1.75)
	nullPercentiles["phase_percentiles"] = json.RawMessage(`null`)
	percentilesOnly := map[string]any{"timestamp": now.Add(3 * time.Second), "phase_percentiles": json.RawMessage(percentiles)}
	for index, sample := range []map[string]any{
		networkPhaseHistorySample(now, 1.75), // averages without percentiles
		withPercentiles, nullPercentiles, percentilesOnly,
	} {
		if err := store.SaveHistory("percentiles-run", now.Add(time.Duration(index)*time.Second), sample); err != nil {
			t.Fatal(err)
		}
	}
	pctHistory, err := store.GetHistory("percentiles-run")
	if err != nil || len(pctHistory) != 4 {
		t.Fatalf("GetHistory(percentiles-run): %+v, err=%v", pctHistory, err)
	}
	pctTests := []struct {
		name  string
		index int
		want  bool
	}{
		{"averages without percentiles", 0, false},
		{"with percentiles", 1, true},
		{"null percentiles", 2, false},
		{"percentiles only", 3, true},
	}
	for _, tc := range pctTests {
		t.Run(tc.name, func(t *testing.T) {
			phases := pctHistory[tc.index].(IntervalSummaryRecord).NetworkPhases
			if !tc.want {
				if phases != nil && len(phases.PhasePercentiles) != 0 {
					t.Fatalf("invented percentiles: %s", phases.PhasePercentiles)
				}
				return
			}
			if phases == nil {
				t.Fatal("row lost its network phases")
			}
			var got, want map[string]any
			if err := json.Unmarshal(phases.PhasePercentiles, &got); err != nil {
				t.Fatalf("phase_percentiles %q: %v", phases.PhasePercentiles, err)
			}
			if err := json.Unmarshal([]byte(percentiles), &want); err != nil {
				t.Fatal(err)
			}
			if len(got) != len(want) || got["version"] != want["version"] {
				t.Fatalf("phase_percentiles = %v, want %v", got, want)
			}
		})
	}
}

func TestSQLiteNetworkPhaseHistoryRoundTrip(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "phases.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exerciseNetworkPhaseHistory(t, store, time.Now().UTC().Truncate(time.Millisecond))
}

func TestSQLiteNetworkPhasePercentilesRoundTrip(t *testing.T) {
	// Old rows (no percentiles key anywhere in the stored blob) still decode.
	phases, _, _, err := unmarshalIntervalNetworkPhasesAndSLA(`{"avg_connect_ms":4.5}`)
	if err != nil || phases == nil || len(phases.PhasePercentiles) != 0 {
		t.Fatalf("old-format blob = %+v, err=%v", phases, err)
	}
}
