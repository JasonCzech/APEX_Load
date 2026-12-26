package storage

import (
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// PrometheusDiagnosticObservationTimes is when an alert or target was first
// and last seen, and when it fired or was down: only its latest state is kept
// as evidence, which says neither.
type PrometheusDiagnosticObservationTimes struct {
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	// Faults are when it began to fire or to be down: the first time and the
	// latest ones, of FaultCount in all. An alert's is its active time, a
	// target's the poll that first saw it down.
	Faults     []time.Time `json:"faults,omitempty"`
	FaultCount int         `json:"fault_count,omitempty"`
	// Faulty is whether it was at Last.
	Faulty bool `json:"faulty,omitempty"`
}

// maxDiagnosticFaults bounds the fault starts one diagnostic keeps.
const maxDiagnosticFaults = 4

// diagnosticReplicaSpread is how far apart replicas of one Prometheus may say
// that one alert began: each says when its own evaluation first saw it.
const diagnosticReplicaSpread = time.Minute

// observe records the state of the latest observation. before is when the one
// before it was.
func (t *PrometheusDiagnosticObservationTimes) observe(d monitorprovider.Diagnostic, before time.Time) {
	if d.Status != "firing" && d.Status != "down" {
		t.Faulty = false
		return
	}
	start := d.TimestampUTC.UTC()
	if active, err := time.Parse(time.RFC3339Nano, d.Properties["active_at"]); err == nil && !active.After(start) {
		start = active.UTC()
		if slices.ContainsFunc(t.Faults, func(known time.Time) bool { return start.Sub(known).Abs() <= diagnosticReplicaSpread }) {
			t.Faulty = true
			return
		}
		// It can stop and fire again between two polls. One that says it began
		// before the last of them, which saw it firing, is another replica's
		// account of the same fault.
		if t.Faulty && start.After(before) {
			t.Faulty = false
		}
	}
	if t.Faulty {
		return
	}
	t.Faulty = true
	t.FaultCount++
	t.Faults = append(append([]time.Time(nil), t.Faults...), start)
	if len(t.Faults) > maxDiagnosticFaults {
		t.Faults = append(t.Faults[:1], t.Faults[2:]...)
	}
}

func retainPrometheusDiagnosticTimes(job *RunMonitorJob, key string, diagnostic monitorprovider.Diagnostic) (first, latest bool, err error) {
	if job.PrometheusDiagnosticTimes == nil {
		job.PrometheusDiagnosticTimes = map[string]PrometheusDiagnosticObservationTimes{}
	}
	previous, exists := job.PrometheusDiagnosticTimes[key]
	if !exists && len(job.PrometheusDiagnosticTimes) >= 1000 {
		return false, false, errors.New("Prometheus diagnostic identity budget exceeded")
	}
	at := diagnostic.TimestampUTC.UTC()
	first = previous.First.IsZero() || at.Before(previous.First)
	latest = previous.Last.IsZero() || !at.Before(previous.Last)
	if first {
		previous.First = at
	}
	if latest {
		before := previous.Last
		previous.Last = at
		previous.observe(diagnostic, before)
	}
	job.PrometheusDiagnosticTimes[key] = previous
	return first, latest, nil
}

// ListProviderFirstDiagnosticHeads resolves only the identities in the requested
// evidence page. Its SQL work and result count remain bounded by that page.
func (s *SQLiteStore) ListProviderFirstDiagnosticHeads(project, run string, keys []string) ([]ObservationHead, error) {
	if len(keys) > 999 {
		return nil, errors.New("first diagnostic head page exceeds limits")
	}
	if len(keys) == 0 {
		return []ObservationHead{}, nil
	}
	args := []any{project, run}
	for _, key := range keys {
		if len(key) != 64 {
			return nil, errors.New("invalid diagnostic identity")
		}
		if _, err := hex.DecodeString(key); err != nil {
			return nil, errors.New("invalid diagnostic identity")
		}
		args = append(args, "first:"+key)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")
	rows, err := s.db.Query(`SELECT h.job_id,h.record_key,h.sequence,h.record_index,h.record_kind FROM run_monitor_observation_heads h JOIN run_monitor_jobs j ON j.id=h.job_id WHERE j.project_id=? AND j.test_id=? AND h.record_kind='diagnostic_first' AND h.record_key IN (`+placeholders+`) ORDER BY h.record_key,h.job_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	heads := []ObservationHead{}
	for rows.Next() {
		var head ObservationHead
		if err := rows.Scan(&head.JobID, &head.Key, &head.Sequence, &head.Index, &head.Kind); err != nil {
			return nil, err
		}
		heads = append(heads, head)
	}
	return heads, rows.Err()
}
