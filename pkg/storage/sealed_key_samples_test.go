package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// sealedKeySampleIndexName is index ("pk": the primary key) on store's
// dialect.
func sealedKeySampleIndexName(store *SQLiteStore, table, index string) string {
	if index != "pk" {
		return index
	}
	if store.db.dialect == storeDialectPostgres {
		return table + "_pkey"
	}
	return "sqlite_autoindex_" + table + "_1"
}

// checkSealedKeySampleQueriesReadABoundedWindow: every store's sampling query
// reads each of its windows through the window's index, with a LIMIT, and
// never scans or sorts the whole table. On PostgreSQL sequential and bitmap
// scans and sorts are disabled for the plan, so a query with no ordered index
// path would still plan one of them (the fixture is too small for the cost
// model to prefer the index on its own).
func checkSealedKeySampleQueriesReadABoundedWindow(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	queries := sealedKeySampleQueries()
	if len(queries) != SealedKeySampleStores {
		t.Fatalf("%d sampling queries, want one per store (%d)", len(queries), SealedKeySampleStores)
	}
	for _, query := range queries {
		t.Run(string(query.source), func(t *testing.T) {
			if windows := 1 + min(query.walkWindow, 1); len(query.indexes) != windows {
				t.Fatalf("%d indexes for %d windows", len(query.indexes), windows)
			}
			want := map[string]int{}
			for _, index := range query.indexes {
				want[sealedKeySampleIndexName(store, query.table, index)]++
			}
			// A cursor part-way through the index, as a later call has.
			args := query.args(now, 2, []string{"m", "m"})
			if store.db.dialect == storeDialectPostgres {
				checkPostgresSealedKeySampleWindows(ctx, t, store, query, want, args)
				return
			}
			plan, err := explainStorageQuery(store, query.sql, args)
			if err != nil {
				t.Fatalf("explain: %v\n%s", err, query.sql)
			}
			uses := regexp.MustCompile(`^(SCAN|SEARCH) ` + query.table + ` USING (COVERING )?INDEX (\S+)( |$)`)
			used := map[string]int{}
			for _, detail := range plan.sqliteDetails {
				if match := uses.FindStringSubmatch(detail); match != nil {
					used[match[3]]++
					continue
				}
				if strings.HasPrefix(detail, "SCAN "+query.table) || strings.HasPrefix(detail, "SEARCH "+query.table) {
					t.Fatalf("the query reads %s without an index (%s):\n%s", query.table, detail, plan.text)
				}
			}
			if !maps.Equal(used, want) {
				t.Fatalf("the query reads %s through %v, want %v:\n%s", query.table, used, want, plan.text)
			}
		})
	}
}

// checkPostgresSealedKeySampleWindows explains query with sequential and
// bitmap scans and sorts disabled and requires each read of the table to be
// an index scan through one of want's indexes under a Limit, with no sort
// between the two, and want's indexes to be read once each per entry.
func checkPostgresSealedKeySampleWindows(ctx context.Context, t *testing.T, store *SQLiteStore, query sealedKeySampleQuery, want map[string]int, args []any) {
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
	used := map[string]int{}
	var find func(node postgresPlanNode, limited, sorted bool)
	find = func(node postgresPlanNode, limited, sorted bool) {
		switch {
		case node.NodeType == "Limit":
			limited, sorted = true, false
		case limited && (node.NodeType == "Sort" || node.NodeType == "Incremental Sort"):
			sorted = true
		}
		if node.RelationName == query.table {
			switch {
			case !limited:
				t.Fatalf("%s is read outside a window's Limit: %s", query.table, raw)
			case sorted:
				t.Fatalf("a window sorts the table's rows: %s", raw)
			case node.NodeType != "Index Scan" && node.NodeType != "Index Only Scan":
				t.Fatalf("a window reads %s by %s: %s", query.table, node.NodeType, raw)
			}
			used[node.IndexName]++
		}
		for _, child := range node.Plans {
			find(child, limited, sorted)
		}
	}
	find(explained[0].Plan, false, false)
	if !maps.Equal(used, want) {
		t.Fatalf("the windows read %s through %v, want %v: %s", query.table, used, want, raw)
	}
}

// sampledProjectSecrets is the project secrets one call samples, at most
// two, and the cursors it returns.
func sampledProjectSecrets(t *testing.T, store *SQLiteStore, cursors SealedKeySampleCursors) ([]SealedKeySample, SealedKeySampleCursors) {
	t.Helper()
	set, err := store.SampleSealedKeys(context.Background(), SealedKeySampleRequest{PerSource: 2, Cursors: cursors})
	if err != nil {
		t.Fatal(err)
	}
	var found []SealedKeySample
	for _, sample := range set.Samples {
		if sample.Source == SealedKeyProjectSecret {
			found = append(found, sample)
		}
	}
	return found, set.Cursors
}

// checkSealedKeySamplesWalkTheStore: a store's sample comes from its walking
// window and its tail window only, newest first. A key in neither is not
// found by that call, but the cursors it returns move the walking window on,
// so a later call finds it; the walk then starts over. The sample is the same
// for the same rows and cursors.
func checkSealedKeySamplesWalkTheStore(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	for _, project := range []string{"sample-a", "sample-b"} {
		if err := store.SaveProject(&Project{ID: project, Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(project, name, provider, wrapped string, updated time.Time) {
		t.Helper()
		if _, err := store.db.Exec(`INSERT INTO project_secrets (project_id, secret_name, provider, ciphertext, wrapped_key_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			project, name, provider, "ciphertext", wrapped, updated, updated); err != nil {
			t.Fatal(err)
		}
	}
	// A full walking window of rows without a key in the first project, a
	// keyed row after them, and, in the last project, a full tail window of
	// newer rows without a key.
	for i := range sealedKeySampleWalkWindow {
		insert("sample-a", fmt.Sprintf("a-%03d", i), "env", "", now)
	}
	insert("sample-a", "m-keyed", encryptedSecretProvider, `{"ciphertext":"m"}`, now.Add(-time.Hour))
	for i := range sealedKeySampleWindow {
		insert("sample-b", fmt.Sprintf("z-%03d", i), "env", "", now.Add(time.Minute))
	}
	found, cursors := sampledProjectSecrets(t, store, nil)
	if len(found) != 0 {
		t.Fatalf("a key outside both windows was sampled: %+v", found)
	}
	if got := cursors[SealedKeyProjectSecret]; !slices.Equal(got, []string{"sample-a", fmt.Sprintf("a-%03d", sealedKeySampleWalkWindow-1)}) {
		t.Fatalf("cursor = %q, want the walking window's last key", got)
	}
	if again, _ := sampledProjectSecrets(t, store, nil); len(again) != 0 {
		t.Fatalf("the same rows and cursors sampled differently: %+v", again)
	}
	// The next call walks on, across projects, and reaches the end.
	found, next := sampledProjectSecrets(t, store, cursors)
	if len(found) != 1 || found[0].ID != "sample-a" || found[0].Name != "m-keyed" || found[0].Wrapped != `{"ciphertext":"m"}` {
		t.Fatalf("second call = %+v, want m-keyed", found)
	}
	if _, ok := next[SealedKeyProjectSecret]; ok {
		t.Fatalf("cursors after the end = %v, want the walk to start over", next)
	}
	if found, _ := sampledProjectSecrets(t, store, next); len(found) != 0 {
		t.Fatalf("the walk did not start over: %+v", found)
	}
	// A store is listed as ended by the call whose walking window reaches the
	// end of its index; the empty stores, and sessions (no walking window), at
	// every call.
	ended := func(cursors SealedKeySampleCursors) (map[SealedKeySource]bool, SealedKeySampleCursors) {
		t.Helper()
		set, err := store.SampleSealedKeys(context.Background(), SealedKeySampleRequest{PerSource: 2, Cursors: cursors})
		if err != nil {
			t.Fatal(err)
		}
		listed := map[SealedKeySource]bool{}
		for _, source := range set.Ended {
			if listed[source] {
				t.Fatalf("%s listed twice: %v", source, set.Ended)
			}
			listed[source] = true
		}
		return listed, set.Cursors
	}
	walked, cursors := ended(nil)
	if walked[SealedKeyProjectSecret] || len(walked) != SealedKeySampleStores-1 {
		t.Fatalf("ended at the first call = %v, want every store but project secrets", walked)
	}
	if walked, _ = ended(cursors); !walked[SealedKeyProjectSecret] || len(walked) != SealedKeySampleStores {
		t.Fatalf("ended at the second call = %v, want every store", walked)
	}
	if set, err := store.SampleSealedKeys(context.Background(), SealedKeySampleRequest{PerSource: 1, First: true, Cursors: cursors}); err != nil || len(set.Samples) != 1 || len(set.Ended) != 1 || set.Ended[0] != SealedKeyProjectSecret {
		t.Fatalf("a First call stopping at project secrets = %+v, %v; want only that store listed", set, err)
	}
	// A larger walking window (a caller walking every store to its end) reads
	// past the default window at once.
	set, err := store.SampleSealedKeys(context.Background(), SealedKeySampleRequest{PerSource: 2, WalkWindow: 2 * sealedKeySampleWalkWindow})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Samples) != 1 || set.Samples[0].Name != "m-keyed" || !slices.Contains(set.Ended, SealedKeyProjectSecret) {
		t.Fatalf("a larger walking window = %+v, want m-keyed and the walk ended", set)
	}

	// Keyed rows in the tail window: the newest two of them, at the first
	// call.
	insert("sample-b", "z-old", encryptedSecretProvider, `{"ciphertext":"old"}`, now.Add(30*time.Second))
	insert("sample-b", "z-newest", encryptedSecretProvider, `{"ciphertext":"newest"}`, now.Add(3*time.Minute))
	insert("sample-b", "z-newer", encryptedSecretProvider, `{"ciphertext":"newer"}`, now.Add(2*time.Minute))
	found, _ = sampledProjectSecrets(t, store, nil)
	if len(found) != 2 || found[0].Name != "z-newest" || found[1].Name != "z-newer" {
		t.Fatalf("samples = %+v, want z-newest then z-newer", found)
	}
	// Both windows together: the newest of either, each row once.
	found, _ = sampledProjectSecrets(t, store, cursors)
	if len(found) != 2 || found[0].Name != "z-newest" || found[1].Name != "z-newer" {
		t.Fatalf("samples with the walk at m-keyed = %+v, want z-newest then z-newer", found)
	}

	// First stops at the first store holding a key.
	set, err = store.SampleSealedKeys(context.Background(), SealedKeySampleRequest{PerSource: 1, First: true})
	if err != nil || len(set.Samples) != 1 || set.Samples[0].Source != SealedKeyProjectSecret {
		t.Fatalf("first = %+v, %v", set, err)
	}
	if set, err := store.SampleSealedKeys(context.Background(), SealedKeySampleRequest{}); err != nil || len(set.Samples) != 0 {
		t.Fatalf("zero per source = %+v, %v", set, err)
	}
}

func TestSealedKeySampleQueriesReadABoundedWindow(t *testing.T) {
	checkSealedKeySampleQueriesReadABoundedWindow(t, newSealedKeySampleStore(t))
}

func TestSealedKeySamplesWalkTheStore(t *testing.T) {
	checkSealedKeySamplesWalkTheStore(t, newSealedKeySampleStore(t))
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

// A requested walking window replaces a smaller default, up to its bound;
// run live tables are bounded by their dialect's seed window, and a store
// without a walking window keeps none.
func TestSealedKeySampleWalkWindowFor(t *testing.T) {
	queries := map[SealedKeySource]sealedKeySampleQuery{}
	for _, query := range sealedKeySampleQueries() {
		queries[query.source] = query
	}
	secrets, seeded, sessions := queries[SealedKeyProjectSecret], queries[SealedKeyRunLiveTable], queries[SealedKeyProtectedSourceSession]
	for _, tc := range []struct {
		query     sealedKeySampleQuery
		requested int
		dialect   storeDialect
		want      int
	}{
		{secrets, 0, storeDialectSQLite, sealedKeySampleWalkWindow},
		{secrets, 10, storeDialectSQLite, sealedKeySampleWalkWindow},
		{secrets, 1024, storeDialectSQLite, 1024},
		{secrets, 1 << 20, storeDialectPostgres, sealedKeySampleMaxWalkWindow},
		{seeded, 0, storeDialectPostgres, sealedKeySampleSeedWindow},
		{seeded, 1024, storeDialectSQLite, sealedKeySampleSeedWalkWindowSQLite},
		{seeded, 1024, storeDialectPostgres, sealedKeySampleSeedWalkWindowPostgres},
		{sessions, 1024, storeDialectPostgres, 0},
	} {
		if got := sealedKeySampleWalkWindowFor(tc.query, tc.requested, tc.dialect); got != tc.want {
			t.Errorf("%s with %d on %v = %d, want %d", tc.query.source, tc.requested, tc.dialect, got, tc.want)
		}
	}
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
