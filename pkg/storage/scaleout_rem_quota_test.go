package storage

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fullSchemaMigrationRegistry is the registry as built, captured before any
// test swaps schemaMigrations (withSchemaMigrations).
var fullSchemaMigrationRegistry = append([]schemaMigration(nil), schemaMigrations...)

// schemaMigrationsThrough is the full registry up to and including version,
// so a test can build a database as an older release left it and then apply
// the next migration, however many migrations follow.
func schemaMigrationsThrough(t *testing.T, version int) []schemaMigration {
	t.Helper()
	for i, m := range fullSchemaMigrationRegistry {
		if m.version == version {
			return append([]schemaMigration(nil), fullSchemaMigrationRegistry[:i+1]...)
		}
	}
	t.Fatalf("no schema migration %d in the registry", version)
	return nil
}

const remQuotaProfileJSON = `{"version":1,"runtime_target":"vusers","mappings":[{"group_name":"buyers","peak_target":80,"points":[{"offset_ms":0,"target":40},{"offset_ms":60000,"target":80}]}]}`

// remQuotaSeedProfileReservation saves an in-window running test whose
// traffic profile peaks at 80 VUsers over a 10-VUser static group, with a
// local active reservation of reserved VUsers, as migration 109 left it.
func remQuotaSeedProfileReservation(t *testing.T, store *SQLiteStore, id string, reserved int) {
	t.Helper()
	remQuotaSeedReservation(t, store, id, "RUNNING", "", reserved)
}

// remQuotaRun is the stored shape of a seeded run: its total, groups and
// traffic profile, and who wrote its reservation. By default migration 109
// did (created a day ago and never updated); runtimeWritten makes it a row
// the runtime wrote after 109, and modified one updated since it was written.
type remQuotaRun struct {
	totalVUsers    int
	groups         []any
	profileJSON    string
	runtimeWritten bool
	modified       bool
}

// remQuotaProfileRun peaks at 80 VUsers (its profile) over a 10-VUser static
// group; migration 109's figure for it is 10.
var remQuotaProfileRun = remQuotaRun{
	totalVUsers: 10,
	groups:      []any{map[string]any{"name": "buyers", "vusers": 10}},
	profileJSON: remQuotaProfileJSON,
}

func remQuotaSeedReservation(t *testing.T, store *SQLiteStore, id, status, grantID string, reserved int) {
	t.Helper()
	remQuotaSeedRun(t, store, id, status, grantID, reserved, remQuotaProfileRun)
}

func remQuotaSeedRun(t *testing.T, store *SQLiteStore, id, status, grantID string, reserved int, run remQuotaRun) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	groupsBytes, err := json.Marshal(run.groups)
	if err != nil {
		t.Fatalf("marshal groups %s: %v", id, err)
	}
	createdAt := now.Add(-24 * time.Hour) // before the store applied 109
	if run.runtimeWritten {
		createdAt = now
	}
	updatedAt := createdAt
	if run.modified {
		updatedAt = createdAt.Add(time.Minute)
	}
	// Seed directly with the columns present at migration 117 so later
	// migrations that add columns to tests do not break pre-118 fixtures.
	insertTest := `INSERT INTO tests (id, ref_key, project_id, name, status, total_vusers, start_time, groups_json, placement_state, traffic_profile_json, reserved_vusers)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'in_window', ?, ?)`
	deleteReservation := `DELETE FROM test_quota_reservations WHERE test_id = ?`
	insertReservation := `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, pool_id, recommended_generators_json, window_start_at, window_end_at, grant_id, created_at, updated_at)
		VALUES (?, ?, 0, 'active', ?, '', '[]', ?, NULL, ?, ?, ?)`
	if store.db.dialect == storeDialectPostgres {
		insertTest = `INSERT INTO tests (id, ref_key, project_id, name, status, total_vusers, start_time, groups_json, placement_state, traffic_profile_json, reserved_vusers)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'in_window', $9, $10)`
		deleteReservation = `DELETE FROM test_quota_reservations WHERE test_id = $1`
		insertReservation = `INSERT INTO test_quota_reservations (test_id, project_id, execution_slot, state, reserved_vusers, pool_id, recommended_generators_json, window_start_at, window_end_at, grant_id, created_at, updated_at)
		VALUES ($1, $2, 0, 'active', $3, '', '[]', $4, NULL, $5, $6, $7)`
	}
	if _, err := store.db.db.ExecContext(
		ctx,
		insertTest,
		id,
		"RUN-"+id,
		DefaultProjectID,
		"Profile reservation "+id,
		status,
		run.totalVUsers,
		now,
		string(groupsBytes),
		run.profileJSON,
		reserved,
	); err != nil {
		t.Fatalf("insert test %s: %v", id, err)
	}
	if _, err := store.db.db.ExecContext(ctx, deleteReservation, id); err != nil {
		t.Fatalf("clear reservation %s: %v", id, err)
	}
	if _, err := store.db.db.ExecContext(ctx, insertReservation, id, DefaultProjectID, reserved, createdAt, grantID, createdAt, updatedAt); err != nil {
		t.Fatalf("insert reservation %s: %v", id, err)
	}
}

func remQuotaReserved(t *testing.T, store *SQLiteStore, id string) (ledger, test int) {
	t.Helper()
	ctx := context.Background()
	res, err := store.GetTestQuotaReservation(ctx, id)
	if err != nil {
		t.Fatalf("GetTestQuotaReservation %s: %v", id, err)
	}
	if err := store.db.db.QueryRowContext(ctx, `SELECT COALESCE(reserved_vusers, 0) FROM tests WHERE id = ?`, id).Scan(&test); err != nil {
		t.Fatalf("read tests.reserved_vusers %s: %v", id, err)
	}
	return res.ReservedVUsers, test
}

// remQuotaMixedRun has a mapped group (static 10, profile peak 60) that runs
// throughout and two unmapped 50-VUser groups that run one after the other.
// The runtime reserves 110 (the mapping's peak plus the unmapped groups that
// run together, TestRemQuotaRuntimeFiguresBehindMigration118Cases), and 109's
// figure is also 110 (the groups summed), while 118's formula gives 160 (it
// sums the unmapped groups).
func remQuotaMixedRun(runtimeWritten bool) remQuotaRun {
	return remQuotaRun{
		totalVUsers: 110,
		groups: []any{
			map[string]any{"name": "a", "vusers": 10},
			map[string]any{"name": "b", "vusers": 50, "target_duration": "30m"},
			map[string]any{"name": "c", "vusers": 50, "target_duration": "30m", "start_offset": "30m"},
		},
		profileJSON:    `{"version":1,"runtime_target":"vusers","mappings":[{"group_name":"a","peak_target":60}]}`,
		runtimeWritten: runtimeWritten,
	}
}

// TestRemQuotaMigration118RaisesBackfilledReservationsToTrafficProfile
// (SO-14): migration 109 sized backfilled reservations from traffic-profile
// fields the profile never serializes, so an in-window profile-driven run
// was recorded at its static group size. Migration 118 raises such a
// reservation to the profile peak, leaves larger, granted and finished ones
// alone, and changes nothing when run again. It raises only rows still
// exactly as 109 wrote them: a row the runtime wrote after 109 keeps its
// figure even where 118's formula is larger (the runtime counts unmapped
// static groups only while they run together), and so does a 109 row updated
// since.
func TestRemQuotaMigration118RaisesBackfilledReservationsToTrafficProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rem-quota-118.db")
	withSchemaMigrations(t, schemaMigrationsThrough(t, 117)...)
	at117, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open store at 117: %v", err)
	}
	remQuotaSeedProfileReservation(t, at117, "rq-undersized", 10)
	remQuotaSeedProfileReservation(t, at117, "rq-raised", 120)
	remQuotaSeedReservation(t, at117, "rq-granted", "RUNNING", "grant-1", 10)
	remQuotaSeedReservation(t, at117, "rq-finished", "COMPLETED", "", 10)
	modified := remQuotaProfileRun
	modified.modified = true
	remQuotaSeedRun(t, at117, "rq-modified", "RUNNING", "", 10, modified)
	// 100 VUsers for the first 30 minutes, then 100 for the next 30: the
	// runtime reserves 100 (109's figure is 200).
	remQuotaSeedRun(t, at117, "rq-staggered", "RUNNING", "", 100, remQuotaRun{
		totalVUsers: 200,
		groups: []any{
			map[string]any{"name": "first", "vusers": 100, "target_duration": "30m"},
			map[string]any{"name": "second", "vusers": 100, "target_duration": "30m", "start_offset": "30m"},
		},
		runtimeWritten: true,
	})
	remQuotaSeedRun(t, at117, "rq-mixed-runtime", "RUNNING", "", 110, remQuotaMixedRun(true))
	remQuotaSeedRun(t, at117, "rq-mixed-backfilled", "RUNNING", "", 110, remQuotaMixedRun(false))
	if err := at117.Close(); err != nil {
		t.Fatal(err)
	}

	withSchemaMigrations(t, schemaMigrationsThrough(t, 118)...)
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("upgrade to 118: %v", err)
	}
	defer store.Close()
	want := map[string]int{
		"rq-undersized":       80,
		"rq-raised":           120,
		"rq-granted":          10,
		"rq-finished":         10,
		"rq-modified":         10,
		"rq-staggered":        100,
		"rq-mixed-runtime":    110,
		"rq-mixed-backfilled": 160,
	}
	check := func(stage string) {
		t.Helper()
		for id, reserved := range want {
			if ledger, test := remQuotaReserved(t, store, id); ledger != reserved || test != reserved {
				t.Errorf("%s: %s reserved ledger=%d tests=%d, want %d", stage, id, ledger, test, reserved)
			}
		}
	}
	check("after 118")
	if err := resizeBackfilledQuotaReservationsV118(context.Background(), migrationTx{runner: store.db.db, dialect: storeDialectSQLite}); err != nil {
		t.Fatalf("rerun 118 data step: %v", err)
	}
	check("after a second run")
}

// TestRemQuotaReleaseFloorUsesAdmittedFloor (L5): a raise rollback stops at
// the admitted floor the caller passes, not at the storage formula's figure
// for the stored run (which knows nothing of amplitude, windows or sizing).
// Only a release with no admitted floor falls back to that formula.
func TestRemQuotaReleaseFloorUsesAdmittedFloor(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "rem-quota-release-floor.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	held, term, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "primary", time.Now().UTC(), time.Minute)
	if err != nil || !held {
		t.Fatalf("acquire slot 0: held=%v err=%v", held, err)
	}
	// The stored run's formula gives 80 (its profile peak); after a raise the
	// reservation is 100.
	remQuotaSeedProfileReservation(t, store, "rq-release", 100)
	release := func(floor int) int {
		t.Helper()
		ok, res, err := store.ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx, term.OwnerID, term.Generation, "rq-release", 10, floor, nil, false)
		if err != nil || !ok || res == nil {
			t.Fatalf("release with floor %d: held=%v res=%+v err=%v", floor, ok, res, err)
		}
		return res.ReservedVUsers
	}
	if got := release(40); got != 40 {
		t.Fatalf("release with admitted floor 40 left %d reserved, want 40", got)
	}
	if ledger, test := remQuotaReserved(t, store, "rq-release"); ledger != 40 || test != 40 {
		t.Fatalf("after release ledger=%d tests=%d, want 40", ledger, test)
	}
	// No admitted floor: the stored run's formula keeps it at no less than its
	// peak, and a release never raises a reservation.
	if got := release(0); got != 40 {
		t.Fatalf("release with no floor raised the reservation to %d, want 40", got)
	}
	if _, err := store.db.db.ExecContext(ctx, `UPDATE test_quota_reservations SET reserved_vusers = 100 WHERE test_id = ?`, "rq-release"); err != nil {
		t.Fatal(err)
	}
	if got := release(0); got != 80 {
		t.Fatalf("release with no floor left %d reserved, want the stored run's peak 80", got)
	}
}

// TestRemQuotaProductionStorageDoesNotImportTesting (admission Low): the
// production storage package must not link the testing package; test-only
// hooks still recognise a go test binary.
func TestRemQuotaProductionStorageDoesNotImportTesting(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range file.Imports {
			if path, _ := strconv.Unquote(imp.Path.Value); path == "testing" {
				t.Errorf("%s imports testing", name)
			}
		}
	}
	if !runningUnderGoTest() {
		t.Fatal("runningUnderGoTest() = false inside go test")
	}
	if err := checkSetTestExecutionSlotAllowed(runningUnderGoTest()); err != nil {
		t.Fatalf("test-only hook refused inside go test: %v", err)
	}
}
