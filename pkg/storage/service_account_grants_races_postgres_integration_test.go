//go:build postgres_integration

package storage

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func reviewL1BIsDeadlock(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "40P01") || strings.Contains(strings.ToLower(err.Error()), "deadlock"))
}

func reviewL1BRun(fns ...func() error) []error {
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, len(fns))
	for i, fn := range fns {
		wg.Add(1)
		go func(i int, fn func() error) {
			defer wg.Done()
			<-start
			errs[i] = fn()
		}(i, fn)
	}
	close(start)
	wg.Wait()
	return errs
}

func reviewL1BEdit(store *SQLiteStore, id string, mutate func(*ServiceAccount)) func() error {
	return func() error {
		current, err := store.GetServiceAccount(id)
		if err != nil {
			return err
		}
		next := *current
		mutate(&next)
		next.UpdatedAt = time.Now().UTC().Add(time.Duration(time.Now().UnixNano()%1000) * time.Microsecond)
		_, err = store.UpdateServiceAccountMetadata(&next, current.UpdatedAt)
		if errors.Is(err, ErrRoleScopeNotFound) {
			return nil
		}
		return err
	}
}

func reviewL1BBindingsOn(t *testing.T, store *SQLiteStore, scopeType, scopeID string) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM service_account_role_bindings WHERE scope_type = ? AND scope_id = ?`, scopeType, scopeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func reviewL1BExists(t *testing.T, store *SQLiteStore, table, id string) bool {
	t.Helper()
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// Project delete vs edits granting / keeping that project, two accounts,
// account delete in the mix.
func TestReviewL1BProjectDeleteVsGrantEditsPostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "l1b_project_race")
	store := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"keep-a", "keep-b"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		p := fmt.Sprintf("race-%02d", i)
		if err := store.SaveProject(&Project{ID: p, Name: p, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		a, b, c := "a-"+p, "b-"+p, "c-"+p
		for _, acc := range []*ServiceAccount{
			{ID: a, Name: a, KeyHash: "h" + a, ProjectRoles: map[string][]string{p: {"editor"}, "keep-a": {"viewer"}}, CreatedAt: now, UpdatedAt: now},
			{ID: b, Name: b, KeyHash: "h" + b, ProjectRoles: map[string][]string{"keep-b": {"viewer"}, p: {"viewer"}}, CreatedAt: now, UpdatedAt: now},
			{ID: c, Name: c, KeyHash: "h" + c, ProjectRoles: map[string][]string{p: {"viewer"}}, CreatedAt: now, UpdatedAt: now},
		} {
			if err := store.SaveServiceAccount(acc); err != nil {
				t.Fatal(err)
			}
		}
		errs := reviewL1BRun(
			func() error { return store.DeleteProject(p) },
			reviewL1BEdit(store, a, func(n *ServiceAccount) { n.Name = "renamed"; n.ProjectRoles["keep-b"] = []string{"editor"} }),
			reviewL1BEdit(store, b, func(n *ServiceAccount) {
				n.ProjectRoles = map[string][]string{"keep-a": {"editor"}, "keep-b": {"editor"}, p: {"editor"}}
			}),
			func() error { return store.DeleteServiceAccount(c) },
			reviewL1BEdit(store, a, func(n *ServiceAccount) { n.ProjectRoles = map[string][]string{"keep-a": {"editor"}} }),
		)
		for j, err := range errs {
			if reviewL1BIsDeadlock(err) {
				t.Errorf("iteration %d op %d deadlocked: %v", i, j, err)
			} else if err != nil {
				t.Errorf("iteration %d op %d: %v", i, j, err)
			}
		}
		if !reviewL1BExists(t, store, "projects", p) {
			if n := reviewL1BBindingsOn(t, store, "project", p); n != 0 {
				t.Errorf("iteration %d: %d bindings survive on deleted project %s", i, n, p)
			}
		}
	}
}

// Domain delete vs edits granting the domain and its repository.
func TestReviewL1BDomainDeleteVsGrantEditsPostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "l1b_domain_race")
	store := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	for i := 0; i < 30; i++ {
		d := fmt.Sprintf("dom-%02d", i)
		r := d + "-repo"
		if err := store.CreateDomainHierarchy(&Domain{ID: d, Name: d}, &ApplicationRepository{ID: r, DomainID: d, Name: d},
			&RepositoryCategory{ID: d + "-cat", DomainID: d, RepositoryID: r, Name: d}); err != nil {
			t.Fatal(err)
		}
		a, b := "a-"+d, "b-"+d
		for _, acc := range []*ServiceAccount{
			{ID: a, Name: a, KeyHash: "h" + a, DomainRoles: map[string][]string{d: {"viewer"}}, CreatedAt: now, UpdatedAt: now},
			{ID: b, Name: b, KeyHash: "h" + b, RepositoryRoles: map[string][]string{r: {"viewer"}}, CreatedAt: now, UpdatedAt: now},
		} {
			if err := store.SaveServiceAccount(acc); err != nil {
				t.Fatal(err)
			}
		}
		errs := reviewL1BRun(
			func() error { return store.DeleteDomain(d) },
			reviewL1BEdit(store, a, func(n *ServiceAccount) { n.RepositoryRoles = map[string][]string{r: {"editor"}} }),
			reviewL1BEdit(store, b, func(n *ServiceAccount) {
				n.DomainRoles = map[string][]string{d: {"editor"}, DefaultDomainID: {"viewer"}}
			}),
			reviewL1BEdit(store, a, func(n *ServiceAccount) { n.Name = "x" }),
		)
		for j, err := range errs {
			if err != nil {
				t.Errorf("iteration %d op %d (deadlock=%t): %v", i, j, reviewL1BIsDeadlock(err), err)
			}
		}
		if !reviewL1BExists(t, store, "domains", d) {
			if n := reviewL1BBindingsOn(t, store, "domain", d) + reviewL1BBindingsOn(t, store, "application_repository", r); n != 0 {
				t.Errorf("iteration %d: %d bindings survive on deleted domain %s", i, n, d)
			}
		}
	}
}

// Two edits on overlapping scopes in opposite map orders.
func TestReviewL1BOverlappingEditsPostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "l1b_overlap")
	store := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.CreateDomainHierarchy(&Domain{ID: "ov", Name: "ov"}, &ApplicationRepository{ID: "ov-repo", DomainID: "ov", Name: "ov"},
		&RepositoryCategory{ID: "ov-cat", DomainID: "ov", RepositoryID: "ov-repo", Name: "ov"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ov-1", "ov-2", "ov-3"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"ov-a", "ov-b"} {
		if err := store.SaveServiceAccount(&ServiceAccount{ID: id, Name: id, KeyHash: "h" + id,
			ProjectRoles: map[string][]string{"ov-1": {"viewer"}, "ov-2": {"viewer"}, "ov-3": {"viewer"}}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 60; i++ {
		errs := reviewL1BRun(
			reviewL1BEdit(store, "ov-a", func(n *ServiceAccount) {
				n.ProjectRoles = map[string][]string{"ov-3": {"editor"}, "ov-1": {"viewer"}}
				n.DomainRoles = map[string][]string{"ov": {"viewer"}}
			}),
			reviewL1BEdit(store, "ov-b", func(n *ServiceAccount) {
				n.ProjectRoles = map[string][]string{"ov-1": {"editor"}, "ov-2": {"viewer"}, "ov-3": {"viewer"}}
				n.RepositoryRoles = map[string][]string{"ov-repo": {"viewer"}}
			}),
			reviewL1BEdit(store, "ov-a", func(n *ServiceAccount) {
				n.ProjectRoles = map[string][]string{"ov-1": {"viewer"}, "ov-2": {"viewer"}, "ov-3": {"viewer"}}
				n.RepositoryRoles = map[string][]string{"ov-repo": {"editor"}}
			}),
			reviewL1BEdit(store, "ov-b", func(n *ServiceAccount) {
				n.ProjectRoles = map[string][]string{"ov-2": {"editor"}}
				n.DomainRoles = map[string][]string{"ov": {"editor"}}
			}),
		)
		for j, err := range errs {
			if err != nil {
				t.Errorf("iteration %d op %d (deadlock=%t): %v", i, j, reviewL1BIsDeadlock(err), err)
			}
		}
	}
}

// TestReviewL1BAPIKeyLookupPlanPostgres: the joined lookup must use the
// bindings/scopes primary keys, not scan them.
func TestReviewL1BAPIKeyLookupPlanPostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "l1b_plan")
	store := pg.SQLiteStore
	now := time.Now().UTC()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3000; i++ {
		id := fmt.Sprintf("plan-%05d", i)
		if _, err := tx.Exec(`INSERT INTO service_accounts (id, name, description, key_hash, active, created_at, updated_at) VALUES (?, 'n', '', ?, true, ?, ?)`, id, "h-"+id, now, now); err != nil {
			t.Fatal(err)
		}
		for j, role := range []string{"viewer", "editor", "project_admin"} {
			if _, err := tx.Exec(`INSERT INTO service_account_role_bindings (service_account_id, scope_type, scope_id, role) VALUES (?, 'project', ?, ?)`, id, fmt.Sprintf("p%d", i%50), role); err != nil {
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
	for _, q := range []struct{ label, sql string }{
		{"key lookup", `EXPLAIN ` + serviceAccountWithGrantsQuery(`sa.key_hash = ?`, serviceAccountGrantOrder)},
		{"scope select", `EXPLAIN SELECT DISTINCT service_account_id FROM service_account_role_bindings WHERE scope_type = ? AND scope_id = ? ORDER BY service_account_id`},
	} {
		args := serviceAccountWithGrantsArgs([]any{"h-plan-01500"})
		if q.label == "scope select" {
			args = []any{"project", "p7"}
		}
		rows, err := store.db.Query(q.sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		text := strings.Join(plan, "\n")
		t.Logf("%s plan:\n%s", q.label, text)
		if strings.Contains(text, "Seq Scan on service_account") {
			t.Errorf("%s seq-scans a grant table", q.label)
		}
	}
}

// An edit paused between reading the current grants and its CAS, while the
// project is deleted, must not write a grant on the deleted project back.
func TestReviewL1BEditPausedAcrossProjectDeletePostgres(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "l1b_paused")
	store := pg.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"gone", "kept"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, keep := range []bool{true, false} {
		if !reviewL1BExists(t, store, "projects", "gone") {
			if err := store.SaveProject(&Project{ID: "gone", Name: "gone", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		id := fmt.Sprintf("paused-%t", keep)
		if err := store.SaveServiceAccount(&ServiceAccount{ID: id, Name: id, KeyHash: "h" + id,
			ProjectRoles: map[string][]string{"gone": {"editor"}, "kept": {"viewer"}}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		before, err := store.GetServiceAccount(id)
		if err != nil {
			t.Fatal(err)
		}
		next := *before
		next.ProjectRoles = map[string][]string{"kept": {"editor"}}
		if keep {
			next.ProjectRoles["gone"] = []string{"editor"}
		}
		next.UpdatedAt = now.Add(time.Hour)
		paused, resume := make(chan struct{}), make(chan struct{})
		var once sync.Once
		prior := SetQueryObserver(func(e QueryEvent) {
			if strings.HasPrefix(e.Statement, "SELECT sa.id") && strings.Contains(e.Statement, "sa.id = ") {
				once.Do(func() { close(paused); <-resume })
			}
		})
		done := make(chan error, 1)
		var updated bool
		go func() {
			var err error
			updated, err = store.UpdateServiceAccountMetadata(&next, before.UpdatedAt)
			done <- err
		}()
		<-paused
		SetQueryObserver(prior)
		if err := store.DeleteProject("gone"); err != nil {
			t.Fatal(err)
		}
		close(resume)
		err = <-done
		if err != nil && !errors.Is(err, ErrRoleScopeNotFound) {
			t.Fatalf("keep=%t: %v", keep, err)
		}
		if n := reviewL1BBindingsOn(t, store, "project", "gone"); n != 0 || (updated && keep) {
			t.Fatalf("keep=%t: edit across delete updated=%t, %d bindings on the deleted project", keep, updated, n)
		}
		t.Logf("keep=%t: updated=%t err=%v", keep, updated, err)
	}
}
