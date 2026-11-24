package storage

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// reviewL1BSQLitePlan returns the SQLite query plan of a one-account lookup.
func reviewL1BSQLitePlan(t *testing.T, store *SQLiteStore, where string, args ...any) string {
	t.Helper()
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN `+serviceAccountWithGrantsQuery(where, serviceAccountGrantOrder), serviceAccountWithGrantsArgs(args)...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// TestReviewL1BAPIKeyLookupUsesIndexesSQLite: the auth hot path must not scan
// every account's grant rows.
func TestReviewL1BAPIKeyLookupUsesIndexesSQLite(t *testing.T) {
	store := newServiceAccountGrantsSQLiteStore(t)
	now := time.Now().UTC()
	for i := 0; i < 50; i++ {
		if err := store.SaveServiceAccount(&ServiceAccount{ID: fmt.Sprintf("plan-%03d", i), Name: "p", KeyHash: fmt.Sprintf("plan-hash-%03d", i),
			GlobalRoles: []string{"viewer", "editor"}, Scopes: []string{"a", "b", "c"}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}
	plan := reviewL1BSQLitePlan(t, store, `sa.key_hash = ?`, "plan-hash-007")
	t.Logf("plan:\n%s", plan)
	for _, line := range strings.Split(plan, "\n") {
		if strings.HasPrefix(line, "SCAN ") && !strings.Contains(line, "USING") {
			t.Errorf("API-key lookup scans a table: %q", line)
		}
	}
	// Statement count of the API-key lookup.
	var statements int
	prior := SetQueryObserver(func(QueryEvent) { statements++ })
	if _, err := store.GetServiceAccountByKeyHash("plan-hash-007"); err != nil {
		t.Fatal(err)
	}
	SetQueryObserver(prior)
	t.Logf("GetServiceAccountByKeyHash statements = %d", statements)
	statements = 0
	prior = SetQueryObserver(func(QueryEvent) { statements++ })
	if _, err := store.ListServiceAccounts(); err != nil {
		t.Fatal(err)
	}
	SetQueryObserver(prior)
	t.Logf("ListServiceAccounts statements = %d", statements)
	if statements > 1 {
		t.Errorf("ListServiceAccounts issued %d statements", statements)
	}
}

func TestReviewL1BAPIKeyLookupCostSQLite(t *testing.T) {
	store := newServiceAccountGrantsSQLiteStore(t)
	now := time.Now().UTC()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5000; i++ {
		id := fmt.Sprintf("cost-%05d", i)
		if _, err := tx.Exec(`INSERT INTO service_accounts (id, name, description, key_hash, active, created_at, updated_at) VALUES (?, 'n', '', ?, 1, ?, ?)`, id, "h-"+id, now, now); err != nil {
			t.Fatal(err)
		}
		for j, role := range []string{"viewer", "editor", "project_admin", "ci_runner"} {
			if _, err := tx.Exec(`INSERT INTO service_account_role_bindings (service_account_id, scope_type, scope_id, role) VALUES (?, 'global', '', ?)`, id, role); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`INSERT INTO service_account_scopes (service_account_id, ordinal, scope) VALUES (?, ?, 's')`, id, j); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}
	// The regression check is the plan on the large data set: every lookup
	// by id or key hash finds the account by its key and its grants by the
	// grant tables' primary keys, so its cost does not grow with the number
	// of accounts. Wall time is only logged.
	for _, lookup := range []struct {
		where string
		arg   string
	}{{`sa.key_hash = ?`, "h-cost-02500"}, {`sa.id = ?`, "cost-02500"}, {`sa.id = ? AND sa.key_hash = ?`, "cost-02500"}} {
		args := []any{lookup.arg}
		if lookup.where == `sa.id = ? AND sa.key_hash = ?` {
			args = append(args, "h-cost-02500")
		}
		plan := reviewL1BSQLitePlan(t, store, lookup.where, args...)
		for _, line := range strings.Split(plan, "\n") {
			if strings.HasPrefix(line, "SCAN ") && !strings.Contains(line, "USING") {
				t.Errorf("lookup %s scans a table: %q\n%s", lookup.where, line, plan)
			}
		}
		// b and s are the role-binding and API-scope arms' aliases; their
		// primary keys lead on service_account_id.
		for _, alias := range []string{"b", "s"} {
			if !strings.Contains(plan, "SEARCH "+alias+" USING") || !strings.Contains(plan, "(service_account_id=?") {
				t.Errorf("lookup %s does not search grant table %s by service_account_id:\n%s", lookup.where, alias, plan)
			}
		}
	}
	start := time.Now()
	const n = 50
	for i := 0; i < n; i++ {
		if _, err := store.GetServiceAccountByKeyHash("h-cost-02500"); err != nil {
			t.Fatal(err)
		}
	}
	per := time.Since(start) / n
	t.Logf("5000 accounts x 8 grant rows: API-key lookup %v", per)
}
