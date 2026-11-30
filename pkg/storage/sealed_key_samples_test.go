package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// sealedKeySampleIndexName is the index the window of query is read through
// on store's dialect.
func sealedKeySampleIndexName(store *SQLiteStore, query sealedKeySampleQuery) string {
	if query.index != "pk" {
		return query.index
	}
	if store.db.dialect == storeDialectPostgres {
		return query.table + "_pkey"
	}
	return "sqlite_autoindex_" + query.table + "_1"
}

// checkSealedKeySampleQueriesReadABoundedWindow: every store's sampling query
// reads its rows through an index, with a LIMIT, and never scans or sorts the
// whole table. On PostgreSQL sequential and bitmap scans and sorts are
// disabled for the plan, so a query with no ordered index path would still
// plan one of them (the fixture is too small for the cost model to prefer
// the index on its own).
func checkSealedKeySampleQueriesReadABoundedWindow(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	queries := sealedKeySampleQueries()
	if len(queries) != 8 {
		t.Fatalf("%d sampling queries, want one per store (8)", len(queries))
	}
	for _, query := range queries {
		t.Run(string(query.source), func(t *testing.T) {
			index := sealedKeySampleIndexName(store, query)
			args := query.args(now, 2)
			if store.db.dialect == storeDialectPostgres {
				checkPostgresSealedKeySampleWindow(ctx, t, store, query, index, args)
				return
			}
			plan, err := explainStorageQuery(store, query.sql, args)
			if err != nil {
				t.Fatalf("explain: %v\n%s", err, query.sql)
			}
			uses := regexp.MustCompile(`^(SCAN|SEARCH) ` + query.table + ` USING (COVERING )?INDEX ` + regexp.QuoteMeta(index) + `( |$)`)
			used := false
			for _, detail := range plan.sqliteDetails {
				if detail == "SCAN "+query.table {
					t.Fatalf("the query scans %s without an index:\n%s", query.table, plan.text)
				}
				used = used || uses.MatchString(detail)
			}
			if !used {
				t.Fatalf("the query does not read %s through %s:\n%s", query.table, index, plan.text)
			}
		})
	}
}

// checkPostgresSealedKeySampleWindow explains query with sequential and
// bitmap scans and sorts disabled and requires a Limit over an index scan of the table through
// index, with no sort and no other scan of the table under it.
func checkPostgresSealedKeySampleWindow(ctx context.Context, t *testing.T, store *SQLiteStore, query sealedKeySampleQuery, index string, args []any) {
	t.Helper()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	// With sequential and bitmap scans and sorts disabled, the planner still
	// plans one when the query has no other way: an ordered index scan.
	for _, setting := range []string{"enable_seqscan", "enable_bitmapscan", "enable_sort"} {
		if _, err := tx.ExecContext(ctx, `SET LOCAL `+setting+` = off`); err != nil {
			t.Fatal(err)
		}
	}
	var raw string
	if err := tx.QueryRowContext(ctx, `EXPLAIN (FORMAT JSON) `+query.sql, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v\n%s", err, query.sql)
	}
	var explained []struct {
		Plan postgresPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &explained); err != nil || len(explained) != 1 {
		t.Fatalf("decode plan (%v): %s", err, raw)
	}
	var limit *postgresPlanNode
	var find func(node *postgresPlanNode)
	find = func(node *postgresPlanNode) {
		if node.RelationName == query.table && limit == nil {
			t.Fatalf("%s is read outside the window's Limit: %s", query.table, raw)
		}
		if node.NodeType == "Limit" && limit == nil {
			limit = node
			return
		}
		for i := range node.Plans {
			find(&node.Plans[i])
		}
	}
	find(&explained[0].Plan)
	if limit == nil {
		t.Fatalf("no Limit in the plan: %s", raw)
	}
	indexed := false
	var walk func(node postgresPlanNode)
	walk = func(node postgresPlanNode) {
		switch {
		case node.NodeType == "Sort" || node.NodeType == "Incremental Sort":
			t.Fatalf("the window sorts the table's rows: %s", raw)
		case node.RelationName == query.table && (node.NodeType == "Index Scan" || node.NodeType == "Index Only Scan") && node.IndexName == index:
			indexed = true
		case node.RelationName == query.table:
			t.Fatalf("the window reads %s by %s: %s", query.table, node.NodeType, raw)
		}
		for _, child := range node.Plans {
			walk(child)
		}
	}
	walk(*limit)
	if !indexed {
		t.Fatalf("the window does not read %s through %s: %s", query.table, index, raw)
	}
}

// checkSealedKeySamplesReadOnlyTheirWindow: a store's sample comes from the
// first rows of its index only. Keys beyond the window are not found, however
// few rows in it hold one; within it, the newest rows holding a key win.
func checkSealedKeySamplesReadOnlyTheirWindow(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveProject(&Project{ID: "sample-project", Name: "sample-project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	insert := func(name, provider, wrapped string, updated time.Time) {
		t.Helper()
		if _, err := store.db.Exec(`INSERT INTO project_secrets (project_id, secret_name, provider, ciphertext, wrapped_key_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			"sample-project", name, provider, "ciphertext", wrapped, updated, updated); err != nil {
			t.Fatal(err)
		}
	}
	projectSecrets := func() []SealedKeySample {
		t.Helper()
		samples, err := store.SampleSealedKeys(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		var found []SealedKeySample
		for _, sample := range samples {
			if sample.Source == SealedKeyProjectSecret {
				found = append(found, sample)
			}
		}
		return found
	}
	// A full window of rows without a key, then keyed rows after it.
	for i := range sealedKeySampleWindow {
		insert(fmt.Sprintf("m-%03d", i), "env", "", now)
	}
	insert("z-keyed", encryptedSecretProvider, `{"ciphertext":"z"}`, now.Add(time.Hour))
	if found := projectSecrets(); len(found) != 0 {
		t.Fatalf("a key beyond the window was sampled: %+v", found)
	}
	// Keyed rows inside the window: the newest two of them.
	insert("a-old", encryptedSecretProvider, `{"ciphertext":"old"}`, now.Add(-time.Hour))
	insert("b-newest", encryptedSecretProvider, `{"ciphertext":"newest"}`, now.Add(2*time.Hour))
	insert("c-newer", encryptedSecretProvider, `{"ciphertext":"newer"}`, now.Add(time.Minute))
	found := projectSecrets()
	if len(found) != 2 || found[0].Name != "b-newest" || found[1].Name != "c-newer" || found[0].Wrapped != `{"ciphertext":"newest"}` {
		t.Fatalf("samples = %+v, want b-newest then c-newer", found)
	}
}

func TestSealedKeySampleQueriesReadABoundedWindow(t *testing.T) {
	checkSealedKeySampleQueriesReadABoundedWindow(t, newSealedKeySampleStore(t))
}

func TestSealedKeySamplesReadOnlyTheirWindow(t *testing.T) {
	checkSealedKeySamplesReadOnlyTheirWindow(t, newSealedKeySampleStore(t))
}

func newSealedKeySampleStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// A live table's key is read from a prefix of its seed metadata: the key
// member, which precedes the encrypted seed, and nothing else.
func TestSealedKeyOfSeedMetadata(t *testing.T) {
	key := `{"provider":"master","ciphertext":"abc"}`
	seed := `"` + strings.Repeat("A", 2*liveTableKeyPrefixChars) + `"`
	prefix := func(metadata string) string {
		return metadata[:min(len(metadata), liveTableKeyPrefixChars)]
	}
	for _, tc := range []struct {
		name, metadata, want string
	}{
		{"key then a seed longer than the prefix", `{"version":1,"key":` + key + `,"seed":` + seed + `}`, key},
		{"key only", `{"version":1,"key":` + key + `}`, key},
		{"whitespace", "{ \"version\" : 1 , \"key\" : " + key + " }", key},
		{"no key", `{"version":1,"seed":` + seed + `}`, ""},
		{"seed before the key", `{"version":1,"seed":` + seed + `,"key":` + key + `}`, ""},
		{"null key", `{"version":1,"key":null}`, ""},
		{"key not an object", `{"version":1,"key":"text"}`, ""},
		{"key cut by the prefix", `{"version":1,"key":{"ciphertext":"` + strings.Repeat("B", liveTableKeyPrefixChars) + `"}}`, ""},
		{"not an object", `[1,2]`, ""},
		{"empty", ``, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sealedKeyOfSeedMetadata(prefix(tc.metadata)); got != tc.want {
				t.Fatalf("key = %q, want %q", got, tc.want)
			}
		})
	}
}
