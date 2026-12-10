package storage

import (
	"context"
	"testing"
	"time"
)

func TestExecutionSlotLeaseNaming(t *testing.T) {
	t.Run("ExecutionLeaseNameForSlot", func(t *testing.T) {
		cases := []struct {
			slot    int
			want    string
			wantErr bool
		}{
			{slot: 0, want: ExecutionLeaseName},
			{slot: 1, want: "controller-execution-slot-1"},
			{slot: 8, want: "controller-execution-slot-8"},
			{slot: -1, wantErr: true},
		}
		for _, tc := range cases {
			got, err := ExecutionLeaseNameForSlot(tc.slot)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ExecutionLeaseNameForSlot(%d) = %q, want error", tc.slot, got)
				}
				continue
			}
			if err != nil || got != tc.want {
				t.Fatalf("ExecutionLeaseNameForSlot(%d) = (%q, %v), want (%q, nil)", tc.slot, got, err, tc.want)
			}
		}
	})

	t.Run("ExecutionSlotForLeaseName", func(t *testing.T) {
		cases := []struct {
			name     string
			wantSlot int
			wantOK   bool
		}{
			{name: ExecutionLeaseName, wantSlot: 0, wantOK: true},
			{name: "  " + ExecutionLeaseName + "  ", wantSlot: 0, wantOK: true},
			{name: "controller-execution-slot-1", wantSlot: 1, wantOK: true},
			{name: "controller-execution-slot-12", wantSlot: 12, wantOK: true},
			{name: "controller-execution-slot-0", wantSlot: 0, wantOK: false},
			{name: "controller-execution-slot-01", wantSlot: 0, wantOK: false},
			{name: "controller-execution-slot-", wantSlot: 0, wantOK: false},
			{name: "controller-execution-slot-abc", wantSlot: 0, wantOK: false},
			{name: "execution-generation", wantSlot: 0, wantOK: false},
			{name: "", wantSlot: 0, wantOK: false},
		}
		for _, tc := range cases {
			slot, ok := ExecutionSlotForLeaseName(tc.name)
			if slot != tc.wantSlot || ok != tc.wantOK {
				t.Fatalf("ExecutionSlotForLeaseName(%q) = (%d, %v), want (%d, %v)", tc.name, slot, ok, tc.wantSlot, tc.wantOK)
			}
		}
	})
}

func TestOwnershipSafeguardsSQLite(t *testing.T) {
	s := newHAFencingStore(t)

	now := time.Now().UTC().Truncate(time.Millisecond)
	row := &TestRecord{
		ID:        "slot0-run",
		Name:      "slot0-run",
		ProjectID: DefaultProjectID,
		StartTime: now,
		Status:    "QUEUED",
		Groups:    []any{},
	}
	if err := s.SaveTest(row); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	got, err := s.GetTest(row.ID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	if got.ExecutionSlot != 0 {
		t.Fatalf("default ExecutionSlot = %d, want 0", got.ExecutionSlot)
	}

	// Guard B: worker execution leases require PostgreSQL.
	if acquired, _, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-1", now, time.Minute); err == nil || acquired {
		t.Fatalf("SQLite acquired worker lease: acquired=%v err=%v", acquired, err)
	}

	// Guard A: SQLite refuses non-zero execution_slot rows via trigger.
	if _, err := s.SetTestExecutionSlot(context.Background(), row.ID, 1); err == nil {
		t.Fatal("SetTestExecutionSlot succeeded on SQLite, want trigger refusal")
	}
	if _, err := s.db.Exec(`INSERT INTO tests (id, name, project_id, start_time, status, execution_slot) VALUES ('bad-slot-insert', 'bad', ?, ?, 'QUEUED', 1)`, DefaultProjectID, now); err == nil {
		t.Fatal("raw INSERT with execution_slot=1 succeeded on SQLite, want trigger refusal")
	}
	got, err = s.GetTest(row.ID)
	if err != nil {
		t.Fatalf("GetTest after refused slot update: %v", err)
	}
	if got.ExecutionSlot != 0 {
		t.Fatalf("ExecutionSlot mutated to %d after trigger refusal", got.ExecutionSlot)
	}

	// Full-row SaveTest and SaveTestWithRunMonitors ignore caller-set ExecutionSlot.
	held, ownerTerm, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-owner", now, time.Minute)
	if err != nil || !held {
		t.Fatalf("acquire primary lease: held=%v err=%v", held, err)
	}
	modified := *got
	modified.ExecutionSlot = 2
	modified.Status = "RUNNING"
	if err := s.SaveTest(&modified); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	modified.ExecutionSlot = 3
	if ok, err := s.SaveTestWithRunMonitors(&modified, ExecutionLeaseName, ownerTerm.OwnerID, false); err != nil || !ok {
		t.Fatalf("SaveTestWithRunMonitors: ok=%v err=%v", ok, err)
	}
	reloaded, err := s.GetTest(row.ID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	if reloaded.ExecutionSlot != 0 {
		t.Fatalf("SaveTest/SaveTestWithRunMonitors overwrote ExecutionSlot to %d, want 0", reloaded.ExecutionSlot)
	}
}
