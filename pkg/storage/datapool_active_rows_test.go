package storage

import (
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

// checkCountActiveDataPoolRows: the active count follows the row rule runs
// use, whatever spaces or case a stored status carries.
func checkCountActiveDataPoolRows(t *testing.T, store *SQLiteStore) {
	t.Helper()
	poolID := "pool-active-" + uuid.NewString()
	if err := store.SaveDataPool(&SharedDataPool{ID: poolID, ProjectID: DefaultProjectID, Name: "Active " + poolID}); err != nil {
		t.Fatal(err)
	}
	for index, status := range []string{"", "active", " Consumed\t", "used ", "\r\nDISABLED", "exhausted", "reserved"} {
		row := &SharedDataPoolRow{ID: poolID + "-" + string(rune('a'+index)), PoolID: poolID, Status: status, Data: map[string]string{"email": "x"}}
		if err := store.SaveDataPoolRow(row); err != nil {
			t.Fatal(err)
		}
	}
	active, err := store.CountActiveDataPoolRows(poolID)
	if err != nil {
		t.Fatal(err)
	}
	if active != 3 {
		t.Fatalf("active rows = %d, want 3 (blank, active, reserved)", active)
	}
	for _, status := range []string{" Consumed\t", "used ", "\r\nDISABLED"} {
		if IsActiveDataPoolRowStatus(status) || liveSeedRowActive(status) {
			t.Fatalf("status %q counts as active", status)
		}
	}
}

func TestCountActiveDataPoolRowsFollowsTheRowRule(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "active.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkCountActiveDataPoolRows(t, store)
}
