package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Data-model remediation WP5.8: retention deletes in bounded batches, oldest
// first and to one instant across both tables, and the audit and activity
// lists page by keyset cursor as they do by offset. The PostgreSQL twins are
// in audit_retention_keyset_postgres_integration_test.go.

func newAuditRetentionTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "audit-retention.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// rowPoisoner makes deleting the row with id from table fail, and returns a
// func that removes the failpoint.
type rowPoisoner func(t *testing.T, store *SQLiteStore, table, id string) (remove func())

func sqliteRowPoison(t *testing.T, store *SQLiteStore, table, id string) func() {
	t.Helper()
	name := "poison_" + table
	if _, err := store.db.Exec(`CREATE TRIGGER ` + name + ` BEFORE DELETE ON ` + table + ` WHEN OLD.id = '` + id + `' BEGIN SELECT RAISE(ABORT, 'failpoint'); END`); err != nil {
		t.Fatalf("install row failpoint on %s: %v", table, err)
	}
	return func() {
		if _, err := store.db.Exec(`DROP TRIGGER ` + name); err != nil {
			t.Fatalf("remove row failpoint on %s: %v", table, err)
		}
	}
}

// retentionRow is a seeded row; rows are inserted in slice order.
type retentionRow struct {
	id string
	at time.Time
}

// retentionSeed is what a retention test wrote to each table, in insertion
// order, and the cutoff it prunes to.
type retentionSeed struct {
	cutoff time.Time
	tables map[string][]retentionRow
}

func seedRetentionTable(t *testing.T, store *SQLiteStore, table string, rows []retentionRow) {
	t.Helper()
	const batch = 200
	for start := 0; start < len(rows); start += batch {
		var values []string
		var args []any
		for _, r := range rows[start:min(start+batch, len(rows))] {
			if table == "audit_events" {
				values = append(values, "(?, 'auth.login', 'user', 'user:a', '', ?, 'retention', ?, 'success', '{}', ?)")
			} else {
				values = append(values, "(?, ?, 'script', ?, 'Script', 'modify', 'user:a', ?, 'success', '{}')")
			}
			args = append(args, r.id, DefaultProjectID, r.id, r.at)
		}
		statement := `INSERT INTO object_activity_events (id, project_id, resource_type, resource_id, resource_name, action, actor_subject, created_at, status, payload) VALUES `
		if table == "audit_events" {
			statement = `INSERT INTO audit_events (id, action, actor_type, actor_subject, actor_display_name, project_id, resource_type, resource_id, status, details_json, created_at) VALUES `
		}
		if _, err := store.db.Exec(statement+strings.Join(values, ", "), args...); err != nil {
			t.Fatalf("seed %s: %v", table, err)
		}
	}
}

func (seed retentionSeed) write(t *testing.T, store *SQLiteStore) {
	t.Helper()
	for table, rows := range seed.tables {
		seedRetentionTable(t, store, table, rows)
	}
}

// remaining reads which seeded rows of table are still there.
func (seed retentionSeed) remaining(t *testing.T, store *SQLiteStore, table string) map[string]bool {
	t.Helper()
	rows, err := store.db.Query(`SELECT id FROM ` + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	present := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		present[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return present
}

// check asserts what any prune, finished or stopped by a failure, leaves:
// no row at or after the cutoff is deleted; each table lost a prefix of its
// expired rows in insertion order (oldest first, insertion order among
// ties); every deleted row of either table is no newer than every expired
// row left in either (both tables pruned to one instant); and the audit rows
// deleted since the last check equal what the prune reported. It returns the
// number of rows each table holds.
func (seed retentionSeed) check(t *testing.T, store *SQLiteStore, deletedBefore map[string]int, prunedAudit int64) map[string]int {
	t.Helper()
	var newestDeleted, oldestKept time.Time
	deleted := map[string]int{}
	for table, rows := range seed.tables {
		present := seed.remaining(t, store, table)
		gap := false
		for i, r := range rows {
			switch {
			case !r.at.Before(seed.cutoff):
				if !present[r.id] {
					t.Fatalf("%s lost %s, created at or after the cutoff", table, r.id)
				}
			case present[r.id]:
				gap = true
				if oldestKept.IsZero() || r.at.Before(oldestKept) {
					oldestKept = r.at
				}
			default:
				if gap {
					t.Fatalf("%s deleted expired row %d (%s) after keeping an older one: not oldest first", table, i, r.id)
				}
				deleted[table]++
				if r.at.After(newestDeleted) {
					newestDeleted = r.at
				}
			}
		}
	}
	if !oldestKept.IsZero() && newestDeleted.After(oldestKept) {
		t.Fatalf("a deleted row (created %s) is newer than an expired row kept (created %s): the tables were not pruned to one instant", newestDeleted, oldestKept)
	}
	if got := deleted["audit_events"] - deletedBefore["audit_events"]; int64(got) != prunedAudit {
		t.Fatalf("prune reported %d audit rows, deleted %d", prunedAudit, got)
	}
	return deleted
}

// expiredInThrees is count rows ending before cutoff, in threes that share
// created_at (batch bounds then fall inside a tie, so only insertion order
// separates the rows of one), with IDs opposite to insertion order, so a
// delete that ordered by ID would take the newest first; then kept rows at
// and after the cutoff.
func expiredInThrees(prefix string, count int, cutoff time.Time) []retentionRow {
	base := cutoff.Add(-24 * time.Hour)
	var rows []retentionRow
	for i := range count {
		rows = append(rows, retentionRow{fmt.Sprintf("%s-%05d", prefix, 99999-i), base.Add(time.Duration(i/3) * time.Second)})
	}
	for i := range 5 {
		rows = append(rows, retentionRow{fmt.Sprintf("%s-kept-%d", prefix, i), cutoff.Add(time.Duration(i) * time.Second)})
	}
	return rows
}

var retentionCutoff = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func TestAuditRetentionDeletesInBatches(t *testing.T) {
	assertAuditRetentionDeletesInBatches(t, newAuditRetentionTestStore(t), sqliteRowPoison)
}

// assertAuditRetentionDeletesInBatches: 12,000 expired rows per table take
// more than two batches; a failure in the second batch keeps the first
// committed and rolls back both statements of the second; the next prune
// resumes and finishes.
func assertAuditRetentionDeletesInBatches(t *testing.T, store *SQLiteStore, poison rowPoisoner) {
	t.Helper()
	seed := retentionSeed{cutoff: retentionCutoff, tables: map[string][]retentionRow{
		"audit_events":           expiredInThrees("aud", 2*auditRetentionBatchRows+2000, retentionCutoff),
		"object_activity_events": expiredInThrees("act", 2*auditRetentionBatchRows+2000, retentionCutoff),
	}}
	seed.write(t, store)

	// Row 7,000 is in the second batch.
	remove := poison(t, store, "audit_events", seed.tables["audit_events"][7000].id)
	pruned, err := store.DeleteAuditEventsBefore(t.Context(), retentionCutoff)
	remove()
	if err == nil || pruned <= 0 || pruned > auditRetentionBatchRows {
		t.Fatalf("prune failing in the second batch = %d, %v; want one committed batch (1 to %d rows) and an error", pruned, err, auditRetentionBatchRows)
	}
	deleted := seed.check(t, store, nil, pruned)
	if deleted["object_activity_events"] != deleted["audit_events"] {
		t.Fatalf("one batch deleted %d activity and %d audit rows from identical tables", deleted["object_activity_events"], deleted["audit_events"])
	}

	pruned, err = store.DeleteAuditEventsBefore(t.Context(), retentionCutoff)
	if err != nil {
		t.Fatal(err)
	}
	deleted = seed.check(t, store, deleted, pruned)
	if want := 2*auditRetentionBatchRows + 2000; deleted["audit_events"] != want || deleted["object_activity_events"] != want {
		t.Fatalf("after the prune finished: deleted %v, want %d of each table", deleted, want)
	}
	if pruned, err = store.DeleteAuditEventsBefore(t.Context(), retentionCutoff); err != nil || pruned != 0 {
		t.Fatalf("prune with nothing expired = %d, %v; want 0", pruned, err)
	}
}

func TestAuditRetentionPrunesBothTablesToOneInstant(t *testing.T) {
	assertAuditRetentionPrunesBothTablesToOneInstant(t, newAuditRetentionTestStore(t), sqliteRowPoison)
}

// assertAuditRetentionPrunesBothTablesToOneInstant: with ten times more
// activity than audit rows, a batch bound by the activity table's 5,000th
// row must not take audit rows newer than the activity it keeps, even when
// a later batch fails.
func assertAuditRetentionPrunesBothTablesToOneInstant(t *testing.T, store *SQLiteStore, poison rowPoisoner) {
	t.Helper()
	base := retentionCutoff.Add(-10 * 24 * time.Hour)
	seed := retentionSeed{cutoff: retentionCutoff, tables: map[string][]retentionRow{}}
	for day := range 10 {
		at := base.Add(time.Duration(day) * 24 * time.Hour)
		for i := range 1000 {
			seed.tables["object_activity_events"] = append(seed.tables["object_activity_events"], retentionRow{fmt.Sprintf("act-%d-%04d", day, i), at.Add(time.Duration(i) * time.Second)})
		}
		for i := range 100 {
			seed.tables["audit_events"] = append(seed.tables["audit_events"], retentionRow{fmt.Sprintf("aud-%d-%03d", day, i), at.Add(time.Duration(i*10) * time.Second)})
		}
	}
	seed.write(t, store)
	remove := poison(t, store, "object_activity_events", "act-5-0000")
	pruned, err := store.DeleteAuditEventsBefore(t.Context(), retentionCutoff)
	remove()
	if err == nil {
		t.Fatal("prune with a failing activity row returned no error")
	}
	deleted := seed.check(t, store, nil, pruned)
	if deleted["audit_events"] >= 1000 {
		t.Fatalf("a failed prune deleted every audit row while activity of later days is kept: %v", deleted)
	}
	pruned, err = store.DeleteAuditEventsBefore(t.Context(), retentionCutoff)
	if err != nil {
		t.Fatal(err)
	}
	if deleted = seed.check(t, store, deleted, pruned); deleted["audit_events"] != 1000 || deleted["object_activity_events"] != 10000 {
		t.Fatalf("after the prune finished: deleted %v, want every expired row", deleted)
	}
}

func TestAuditRetentionProgressesThroughATieLargerThanABatch(t *testing.T) {
	assertAuditRetentionProgressesThroughATie(t, newAuditRetentionTestStore(t))
}

// assertAuditRetentionProgressesThroughATie: 12,000 activity rows share one
// created_at, so no batch can bound below it; retention deletes them 5,000 at
// a time, with the audit rows of that instant and before, and finishes.
func assertAuditRetentionProgressesThroughATie(t *testing.T, store *SQLiteStore) {
	t.Helper()
	at := retentionCutoff.Add(-time.Hour)
	seed := retentionSeed{cutoff: retentionCutoff, tables: map[string][]retentionRow{}}
	for i := range 2*auditRetentionBatchRows + 2000 {
		seed.tables["object_activity_events"] = append(seed.tables["object_activity_events"], retentionRow{fmt.Sprintf("act-%05d", 99999-i), at})
	}
	for i := range 20 {
		seed.tables["audit_events"] = append(seed.tables["audit_events"], retentionRow{fmt.Sprintf("aud-%02d", i), at.Add(time.Duration(i-10) * time.Minute)})
	}
	seed.write(t, store)
	pruned, err := store.DeleteAuditEventsBefore(t.Context(), retentionCutoff)
	if err != nil {
		t.Fatal(err)
	}
	if deleted := seed.check(t, store, nil, pruned); deleted["audit_events"] != 20 || deleted["object_activity_events"] != 2*auditRetentionBatchRows+2000 {
		t.Fatalf("deleted %v, want every expired row", deleted)
	}
}

func TestAuditRetentionStopsWhenTheContextIsDone(t *testing.T) {
	store := newAuditRetentionTestStore(t)
	seed := retentionSeed{cutoff: retentionCutoff, tables: map[string][]retentionRow{
		"audit_events": expiredInThrees("aud", 10, retentionCutoff),
	}}
	seed.write(t, store)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if pruned, err := store.DeleteAuditEventsBefore(ctx, retentionCutoff); !errors.Is(err, context.Canceled) || pruned != 0 {
		t.Fatalf("prune with a cancelled context = %d, %v; want 0 and context.Canceled", pruned, err)
	}
	seed.check(t, store, nil, 0)
}

// TestAuditKeysetCursorOutsideTheFilterListsNothing: a cursor naming an
// event the list's filter excludes (another project's) answers as an unknown
// ID does, so it reveals neither that the event exists nor when it happened.
func TestAuditKeysetCursorOutsideTheFilterListsNothing(t *testing.T) {
	assertAuditKeysetCursorOutsideTheFilterListsNothing(t, newAuditRetentionTestStore(t))
}

func assertAuditKeysetCursorOutsideTheFilterListsNothing(t *testing.T, store *SQLiteStore) {
	t.Helper()
	if err := store.SaveProject(&Project{ID: "other", Name: "Other", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for i := range 10 {
		id := fmt.Sprintf("mine-%d", i)
		if err := store.SaveObjectActivity(&ObjectActivityEvent{ID: id, ProjectID: DefaultProjectID, ResourceType: "script", ResourceID: "s", ResourceName: "S", Action: "modify", ActorSubject: "u", Status: "success", CreatedAt: base.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveAuditEvent(&AuditEvent{ID: id, Action: "script.update", ActorType: "user", ActorSubject: "u", ProjectID: DefaultProjectID, ResourceType: "script", ResourceID: "s", Status: "success", CreatedAt: base.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	secretAt := base.Add(5*time.Minute + 30*time.Second)
	if err := store.SaveObjectActivity(&ObjectActivityEvent{ID: "secret", ProjectID: "other", ResourceType: "test", ResourceID: "t-secret", ResourceName: "T", Action: "create", ActorSubject: "u", Status: "success", CreatedAt: secretAt}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAuditEvent(&AuditEvent{ID: "secret", Action: "test.create", ActorType: "user", ActorSubject: "u", ProjectID: "other", ResourceType: "test", ResourceID: "t-secret", Status: "success", CreatedAt: secretAt}); err != nil {
		t.Fatal(err)
	}
	for _, after := range []string{"secret", "no-such-event"} {
		activity, err := store.ListObjectActivity(ObjectActivityFilter{ProjectID: DefaultProjectID, Limit: 50, AfterID: after})
		if err != nil || len(activity) != 0 {
			t.Fatalf("activity of %s after %q = %d rows, %v; want none", DefaultProjectID, after, len(activity), err)
		}
		// A read-scoped reader (script history only) holding a test event's ID.
		scoped, err := store.ListObjectActivity(ObjectActivityFilter{ProjectID: "other", ResourceTypes: []string{"script"}, Limit: 50, AfterID: after})
		if err != nil || len(scoped) != 0 {
			t.Fatalf("script activity of other after %q = %d rows, %v; want none", after, len(scoped), err)
		}
		for _, filter := range []AuditEventFilter{
			{ProjectID: DefaultProjectID, Limit: 50, AfterID: after},
			{ProjectIDs: []string{DefaultProjectID}, Limit: 50, AfterID: after},
			{ActorSubject: "someone-else", Limit: 50, AfterID: after},
		} {
			audit, err := store.ListAuditEvents(filter)
			if err != nil || len(audit) != 0 {
				t.Fatalf("audit %+v = %d rows, %v; want none", filter, len(audit), err)
			}
		}
	}
	// The cursor still works inside the scope.
	if audit, err := store.ListAuditEvents(AuditEventFilter{ProjectID: DefaultProjectID, Limit: 50, AfterID: "mine-6"}); err != nil || len(audit) != 6 {
		t.Fatalf("audit after mine-6 = %d rows, %v; want 6", len(audit), err)
	}
}

func TestAuditKeysetPagingMatchesOffsetPaging(t *testing.T) {
	assertAuditKeysetPagingMatchesOffsetPaging(t, newAuditRetentionTestStore(t), nil)
}

const keysetPagingRows = 30

// keysetPagingID names the i-th row in insertion order. IDs are scrambled
// against insertion order, so only the insertion tiebreak lists them right.
func keysetPagingID(i int) string { return fmt.Sprintf("ks-%02d", (i*7)%keysetPagingRows) }

// assertAuditKeysetPagingMatchesOffsetPaging writes audit and activity rows in
// fours that share created_at, a few in another project, and checks that
// walking each list by AfterID returns exactly the offset walk, for several
// page sizes, with and without a filter. prepare, when set, runs after the
// seed (PostgreSQL clears some insert_seq values there); without it the full
// list must be reverse insertion order.
func assertAuditKeysetPagingMatchesOffsetPaging(t *testing.T, store *SQLiteStore, prepare func(t *testing.T, store *SQLiteStore)) {
	t.Helper()
	const otherProject = "keyset-other"
	if err := store.SaveProject(&Project{ID: otherProject, Name: "Keyset other", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var inserted []string
	for i := range keysetPagingRows {
		project := DefaultProjectID
		if i%5 == 4 {
			project = otherProject
		}
		at := base.Add(time.Duration(i/4) * time.Second)
		id := keysetPagingID(i)
		if err := store.SaveAuditEvent(&AuditEvent{ID: id, Action: "script.update", ActorType: "user", ActorSubject: "user:a", ProjectID: project, ResourceType: "script", ResourceID: "s", Status: "success", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveObjectActivity(&ObjectActivityEvent{ID: id, ProjectID: project, ResourceType: "script", ResourceID: "s", ResourceName: "S", Action: "modify", ActorType: "user", ActorSubject: "user:a", Status: "success", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
		inserted = append(inserted, id)
	}
	if prepare != nil {
		prepare(t, store)
	}

	auditIDs := func(filter AuditEventFilter) []string {
		t.Helper()
		events, err := store.ListAuditEvents(filter)
		if err != nil {
			t.Fatalf("ListAuditEvents(%+v): %v", filter, err)
		}
		ids := []string{}
		for _, event := range events {
			ids = append(ids, event.ID)
		}
		return ids
	}
	activityIDs := func(filter ObjectActivityFilter) []string {
		t.Helper()
		events, err := store.ListObjectActivity(filter)
		if err != nil {
			t.Fatalf("ListObjectActivity(%+v): %v", filter, err)
		}
		ids := []string{}
		for _, event := range events {
			ids = append(ids, event.ID)
		}
		return ids
	}
	type lister struct {
		name string
		// list reads one page: size rows, skipping offset, after the cursor.
		list func(size, offset int, after string) []string
	}
	listers := []lister{
		{"audit", func(size, offset int, after string) []string {
			return auditIDs(AuditEventFilter{Limit: size, Offset: offset, AfterID: after})
		}},
		{"audit in project", func(size, offset int, after string) []string {
			return auditIDs(AuditEventFilter{Limit: size, Offset: offset, AfterID: after, ProjectID: DefaultProjectID})
		}},
		{"activity", func(size, offset int, after string) []string {
			return activityIDs(ObjectActivityFilter{ProjectID: DefaultProjectID, Limit: size, Offset: offset, AfterID: after})
		}},
		{"activity of other project", func(size, offset int, after string) []string {
			return activityIDs(ObjectActivityFilter{ProjectID: otherProject, Limit: size, Offset: offset, AfterID: after})
		}},
	}
	for _, l := range listers {
		full := l.list(100, 0, "")
		if len(full) == 0 {
			t.Fatalf("%s: empty list", l.name)
		}
		if l.name == "audit" && prepare == nil {
			want := slices.Clone(inserted)
			slices.Reverse(want)
			if !slices.Equal(full, want) {
				t.Fatalf("%s lists %v, want reverse insertion order %v", l.name, full, want)
			}
		}
		for _, size := range []int{1, 3, 4, 7} {
			var byOffset, byCursor []string
			for offset := 0; ; offset += size {
				page := l.list(size, offset, "")
				byOffset = append(byOffset, page...)
				if len(page) < size {
					break
				}
			}
			after := ""
			for {
				page := l.list(size, 0, after)
				byCursor = append(byCursor, page...)
				if len(page) < size {
					break
				}
				after = page[len(page)-1]
			}
			if !slices.Equal(byOffset, full) || !slices.Equal(byCursor, full) {
				t.Fatalf("%s, pages of %d:\n  full   %v\n  offset %v\n  cursor %v", l.name, size, full, byOffset, byCursor)
			}
		}
		// A cursor and an offset combine: the offset counts from the cursor.
		if got, want := l.list(3, 2, full[4]), full[min(7, len(full)):min(10, len(full))]; !slices.Equal(got, want) {
			t.Fatalf("%s after %s skipping 2 = %v, want %v", l.name, full[4], got, want)
		}
		// After the last row, and after an unknown ID, nothing is listed.
		if got := l.list(5, 0, full[len(full)-1]); len(got) != 0 {
			t.Fatalf("%s after the last row = %v, want nothing", l.name, got)
		}
		if got := l.list(5, 0, "no-such-event"); len(got) != 0 {
			t.Fatalf("%s after an unknown ID = %v, want nothing", l.name, got)
		}
	}
}
