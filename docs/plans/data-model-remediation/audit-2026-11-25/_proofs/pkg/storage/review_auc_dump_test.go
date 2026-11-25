package storage

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const reviewAUCOutDir = "/private/tmp/claude-501/-Users-jasonczech-Documents-GitHub-Project-Stormrunner/463f0001-73e7-435c-aa8e-8479df590c44/scratchpad/auc-out"

func reviewAUCQueryMaps(t *testing.T, db interface {
	Query(string, ...any) (*sql.Rows, error)
}, query string, args ...any) []map[string]any {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		row := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				row[c] = string(b)
			} else {
				row[c] = vals[i]
			}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func reviewAUCWrite(t *testing.T, name string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reviewAUCOutDir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReviewAUCDumpSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "auc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	raw := store.db.db
	out := map[string]any{}
	master := reviewAUCQueryMaps(t, raw, `SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name`)
	out["master"] = master
	tables := map[string]any{}
	for _, row := range master {
		if row["type"] != "table" {
			continue
		}
		name := row["name"].(string)
		entry := map[string]any{}
		entry["columns"] = reviewAUCQueryMaps(t, raw, `SELECT * FROM pragma_table_xinfo(?)`, name)
		entry["fks"] = reviewAUCQueryMaps(t, raw, `SELECT * FROM pragma_foreign_key_list(?)`, name)
		idx := reviewAUCQueryMaps(t, raw, `SELECT * FROM pragma_index_list(?)`, name)
		for _, i := range idx {
			i["cols"] = reviewAUCQueryMaps(t, raw, `SELECT * FROM pragma_index_xinfo(?)`, i["name"])
		}
		entry["indexes"] = idx
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		entry["rows"] = n
		tables[name] = entry
	}
	out["tables"] = tables
	reviewAUCWrite(t, "sqlite.json", out)
}
