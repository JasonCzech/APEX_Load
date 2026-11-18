package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// changingBulkWriteStore changes the data pool after the import handler has
// read it and checked its preconditions, just before the bulk write: the
// window only a check under the write's own lock closes.
type changingBulkWriteStore struct {
	SQLiteStore *storage.SQLiteStore
	// beforeWrite runs once, when the handler reaches the guarded write.
	beforeWrite func()
	writes      int
	// beforePageState runs once, when the handler reads the rows revision
	// for its early check.
	beforePageState func()
	// beforeListRows runs once, when the handler lists the existing rows of
	// an append: after its first read of the data pool, before its checks.
	beforeListRows func()
}

func (s *changingBulkWriteStore) ListDataPoolRows(poolID string) ([]*storage.SharedDataPoolRow, error) {
	if s.beforeListRows != nil {
		change := s.beforeListRows
		s.beforeListRows = nil
		change()
	}
	return s.SQLiteStore.ListDataPoolRows(poolID)
}

func (s *changingBulkWriteStore) DataPoolRowsPageState(poolID string) (string, int, error) {
	if s.beforePageState != nil {
		change := s.beforePageState
		s.beforePageState = nil
		change()
	}
	return s.SQLiteStore.DataPoolRowsPageState(poolID)
}

func (s *changingBulkWriteStore) BulkWriteDataPoolRowsIfUnchanged(poolID string, rows []*storage.SharedDataPoolRow, replace bool, guard storage.DataPoolBulkWriteGuard) (bool, error) {
	s.writes++
	if s.beforeWrite != nil {
		change := s.beforeWrite
		s.beforeWrite = nil
		change()
	}
	return s.SQLiteStore.BulkWriteDataPoolRowsIfUnchanged(poolID, rows, replace, guard)
}

// An import that names the data pool as the client read it (if_updated_at,
// if_columns, if_rows_revision) is refused with 409 data_pool_changed when
// the data pool changes between the handler's read of it and the write, and
// its rows are kept: the preconditions are checked again inside the write's
// transaction, under its lock.
func TestImportPreconditionsAreCheckedUnderTheWriteLock(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	pool := &storage.SharedDataPool{ID: "pool-guarded", Name: "Guarded", ProjectID: storage.DefaultProjectID, Columns: []string{"email"}}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-kept", PoolID: pool.ID, Data: map[string]string{"email": "kept@example.test"}}); err != nil {
		t.Fatal(err)
	}
	fake := &changingBulkWriteStore{SQLiteStore: store}
	server := NewServer(ServerConfig{Store: sqliteOverlay(fake)})

	asRead := func() map[string]string {
		t.Helper()
		current, err := store.GetDataPool(pool.ID)
		if err != nil {
			t.Fatal(err)
		}
		revision, _, err := store.DataPoolRowsPageState(pool.ID)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{"if_updated_at": current.UpdatedAt.Format(time.RFC3339Nano), "if_rows_revision": revision, "if_columns": `["email"]`}
	}
	serve := func(mode string, conditions map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		params := map[string]string{"mode": mode}
		for key, value := range conditions {
			params[key] = value
		}
		w := httptest.NewRecorder()
		server.mux.ServeHTTP(w, newDataPoolImportRequestWithFilename(t, pool.ID, params, "rows.csv", "email\nnew@example.test\n"))
		return w
	}
	keptRows := func(context string) {
		t.Helper()
		rows, err := store.ListDataPoolRows(pool.ID)
		if err != nil || len(rows) != 1 || rows[0].ID != "row-kept" {
			t.Fatalf("%s: rows = %v, %v; want the row the data pool had", context, rows, err)
		}
	}
	refused := func(context string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) {
			t.Fatalf("%s: %d %s, want 409 data_pool_changed", context, w.Code, w.Body)
		}
		keptRows(context)
	}

	// Renamed between the read and the write: its updated_at moved on.
	for _, mode := range []string{"replace", "append"} {
		conditions := asRead()
		fake.beforeWrite = func() {
			current, err := store.GetDataPool(pool.ID)
			if err != nil {
				t.Fatal(err)
			}
			renamed := *current
			renamed.Name = "Renamed for " + mode
			if ok, err := store.UpdateDataPoolIfUnchanged(&renamed, current.UpdatedAt); err != nil || !ok {
				t.Fatalf("rename = %v, %v", ok, err)
			}
		}
		writes := fake.writes
		refused("a "+mode+" import into a data pool renamed after the handler read it", serve(mode, map[string]string{"if_updated_at": conditions["if_updated_at"]}))
		if fake.writes != writes+1 {
			t.Fatalf("the %s import did not reach the guarded write (%d writes)", mode, fake.writes-writes)
		}
	}

	// Its columns reordered between the read and the write.
	conditions := asRead()
	fake.beforeWrite = func() {
		current, err := store.GetDataPool(pool.ID)
		if err != nil {
			t.Fatal(err)
		}
		reordered := *current
		reordered.Columns = []string{"tier", "email"}
		if ok, err := store.UpdateDataPoolAndColumnsIfUnchanged(&reordered, current.UpdatedAt); err != nil || !ok {
			t.Fatalf("column change = %v, %v", ok, err)
		}
	}
	refused("an import into a data pool whose columns changed after the handler read it", serve("replace", map[string]string{"if_columns": conditions["if_columns"]}))
	if current, err := store.GetDataPool(pool.ID); err != nil || strings.Join(current.Columns, ",") != "tier,email" {
		t.Fatalf("the refused import changed the columns: %v, %v", current, err)
	}

	// Deleted between the read and the write: also a changed data pool.
	scratch := &storage.SharedDataPool{ID: "pool-scratch", Name: "Scratch", ProjectID: storage.DefaultProjectID}
	if err := store.SaveDataPool(scratch); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetDataPool(scratch.ID)
	if err != nil {
		t.Fatal(err)
	}
	fake.beforeWrite = func() {
		if err := store.DeleteDataPool(scratch.ID); err != nil {
			t.Fatal(err)
		}
	}
	deletedWrites := fake.writes
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, newDataPoolImportRequestWithFilename(t, scratch.ID, map[string]string{"mode": "replace", "if_updated_at": stored.UpdatedAt.Format(time.RFC3339Nano)}, "rows.csv", "email\nnew@example.test\n"))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) || fake.writes != deletedWrites+1 {
		t.Fatalf("an import into a data pool deleted after the handler read it: %d %s (%d guarded writes)", w.Code, w.Body, fake.writes-deletedWrites)
	}
	// Deleted while the handler was preparing the import, before its own
	// early check of the rows revision: the same answer, not a server error.
	if err := store.SaveDataPool(scratch); err != nil {
		t.Fatal(err)
	}
	fake.beforePageState = func() {
		if err := store.DeleteDataPool(scratch.ID); err != nil {
			t.Fatal(err)
		}
	}
	w = httptest.NewRecorder()
	server.mux.ServeHTTP(w, newDataPoolImportRequestWithFilename(t, scratch.ID, map[string]string{"mode": "replace", "if_rows_revision": "0"}, "rows.csv", "email\nnew@example.test\n"))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"data_pool_changed"`) {
		t.Fatalf("an import into a data pool deleted before the early check: %d %s", w.Code, w.Body)
	}

	// Unchanged between the read and the write: imported, through the same
	// guarded write. A dry run writes nothing and never reaches it.
	writes := fake.writes
	if w := serve("replace", map[string]string{"if_updated_at": asRead()["if_updated_at"], "if_columns": `["tier","email"]`, "dry_run": "true"}); w.Code != http.StatusOK {
		t.Fatalf("dry run: %d %s", w.Code, w.Body)
	}
	if fake.writes != writes {
		t.Fatalf("a dry run reached the write")
	}
	keptRows("after a dry run")
	conditions = asRead()
	conditions["if_columns"] = `["tier","email"]`
	if w := serve("replace", conditions); w.Code != http.StatusOK {
		t.Fatalf("import into the data pool as read: %d %s", w.Code, w.Body)
	}
	if rows, err := store.ListDataPoolRows(pool.ID); err != nil || len(rows) != 1 || rows[0].Data["email"] != "new@example.test" || fake.writes != writes+1 {
		t.Fatalf("rows after the import = %v, %v (%d guarded writes)", rows, err, fake.writes-writes)
	}
	// An import that names nothing is written as before, not through the guard.
	writes = fake.writes
	if w := serve("append", nil); w.Code != http.StatusOK || fake.writes != writes {
		t.Fatalf("unconditional import: %d %s (%d guarded writes)", w.Code, w.Body, fake.writes-writes)
	}
}

// After a guarded import that named the data pool's columns, the file's new
// columns are added to the order the write just confirmed, not to the one
// the handler read first: that one may be older, and the save of the new
// order is conditional on the stored one.
func TestGuardedImportRemembersColumnsFromTheConfirmedOrder(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	pool := &storage.SharedDataPool{ID: "pool-order", Name: "Order", ProjectID: storage.DefaultProjectID, Columns: []string{"email"}}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	fake := &changingBulkWriteStore{SQLiteStore: store}
	server := NewServer(ServerConfig{Store: sqliteOverlay(fake)})
	// Someone adds a column after the handler's first read of the data pool;
	// the client had already read it with that column.
	fake.beforeListRows = func() {
		current, err := store.GetDataPool(pool.ID)
		if err != nil {
			t.Fatal(err)
		}
		widened := *current
		widened.Columns = []string{"email", "tier"}
		if ok, err := store.UpdateDataPoolAndColumnsIfUnchanged(&widened, current.UpdatedAt); err != nil || !ok {
			t.Fatalf("column change = %v, %v", ok, err)
		}
	}
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, newDataPoolImportRequestWithFilename(t, pool.ID, map[string]string{"mode": "append", "if_columns": `["email","tier"]`}, "rows.csv", "email,region\na@example.test,east\n"))
	if w.Code != http.StatusOK {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	if fake.beforeListRows != nil || fake.writes != 1 {
		t.Fatalf("the import did not take the expected path (%d guarded writes)", fake.writes)
	}
	current, err := store.GetDataPool(pool.ID)
	if err != nil || strings.Join(current.Columns, ",") != "email,tier,region" {
		t.Fatalf("columns after the import = %v, %v; want the confirmed order with the file's new column", current, err)
	}
}
