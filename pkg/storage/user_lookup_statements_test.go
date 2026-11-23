package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// WP5.9: the user lookups behind OIDC, trusted-header and local sessions read
// the user and its role bindings in one statement, and ListUsers reads the
// page's bindings in one statement instead of one per user. Each exercise runs
// on SQLite here and on PostgreSQL in user_lookup_statements_postgres_integration_test.go.

func newUserLookupSQLiteStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "user-lookup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

var userLookupStart = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

func seedUserLookupUser(t *testing.T, store *SQLiteStore, id string, offset int) *User {
	t.Helper()
	at := userLookupStart.Add(time.Duration(offset) * time.Minute)
	user := &User{
		ID:          id,
		Subject:     "subject-" + id,
		Email:       id + "@example.test",
		DisplayName: "User " + id,
		Active:      true,
		CreatedAt:   at,
		UpdatedAt:   at,
	}
	if err := store.SaveUser(user); err != nil {
		t.Fatalf("save user %s: %v", id, err)
	}
	return user
}

// insertUserLookupBinding writes the row directly so tests can store what the
// public API never writes (a legacy NULL scope_id) and scopes without seeding
// their parents.
func insertUserLookupBinding(t *testing.T, store *SQLiteStore, id, userID, scopeType string, scopeID any, role string, offset int) {
	t.Helper()
	at := userLookupStart.Add(time.Duration(offset) * time.Second)
	if _, err := store.db.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, userID, scopeType, scopeID, role, at, at.Add(time.Second)); err != nil {
		t.Fatalf("insert binding %s: %v", id, err)
	}
}

// seedUserLookupBindings gives userID bindings inserted out of their read
// order, across scope types, including a legacy NULL scope_id, so the joined
// read has to apply ListUserRoleBindings' ORDER BY to match it.
func seedUserLookupBindings(t *testing.T, store *SQLiteStore, userID string) {
	t.Helper()
	insertUserLookupBinding(t, store, userID+"-b1", userID, "project", "project-b", storageViewerRole, 1)
	insertUserLookupBinding(t, store, userID+"-b2", userID, "global", "", storageViewerRole, 2)
	insertUserLookupBinding(t, store, userID+"-b3", userID, "project", "project-a", storageEditorRole, 3)
	insertUserLookupBinding(t, store, userID+"-b4", userID, "domain", "domain-a", storageViewerRole, 4)
	insertUserLookupBinding(t, store, userID+"-b5", userID, "project", nil, storageViewerRole, 5)
	insertUserLookupBinding(t, store, userID+"-b6", userID, "project", "project-a", storageViewerRole, 6)
}

// twoStatementUser is the pre-WP5.9 read: the user row, then
// ListUserRoleBindings. It is the expected value for the joined read.
func twoStatementUser(t *testing.T, store *SQLiteStore, id string) *User {
	t.Helper()
	user, err := scanUser(store.db.QueryRow(userSelectColumns()+` FROM users WHERE id = ?`, id))
	if err != nil {
		t.Fatalf("read user %s: %v", id, err)
	}
	bindings, err := store.ListUserRoleBindings(id)
	if err != nil {
		t.Fatalf("read bindings %s: %v", id, err)
	}
	user.Bindings = bindings
	return user
}

func bindingIDs(user *User) []string {
	ids := make([]string, 0, len(user.Bindings))
	for _, binding := range user.Bindings {
		ids = append(ids, binding.ID)
	}
	return ids
}

// userLookups are every lookup key the per-request auth paths use.
func userLookups(store *SQLiteStore, user *User) map[string]func() (*User, error) {
	return map[string]func() (*User, error){
		"GetUser":          func() (*User, error) { return store.GetUser(user.ID) },
		"GetUserBySubject": func() (*User, error) { return store.GetUserBySubject("  " + user.Subject + " ") },
		"GetUserBySubjectContext": func() (*User, error) {
			return store.GetUserBySubjectContext(context.Background(), user.Subject)
		},
	}
}

func exerciseGetUserIssuesOneStatement(t *testing.T, store *SQLiteStore) {
	user := seedUserLookupUser(t, store, "one-statement", 0)
	seedUserLookupBindings(t, store, user.ID)
	bare := seedUserLookupUser(t, store, "one-statement-bare", 1)
	for _, subject := range []*User{user, bare} {
		for name, lookup := range userLookups(store, subject) {
			var got *User
			var err error
			statements := countDataStatements(t, func() { got, err = lookup() })
			if err != nil {
				t.Fatalf("%s(%s): %v", name, subject.ID, err)
			}
			if len(statements) != 1 {
				t.Fatalf("%s(%s) ran %d statements, want 1: %q", name, subject.ID, len(statements), statements)
			}
			if got.ID != subject.ID {
				t.Fatalf("%s(%s) returned user %q", name, subject.ID, got.ID)
			}
		}
	}
	for name, lookup := range userLookups(store, &User{ID: "missing", Subject: "subject-missing"}) {
		var err error
		statements := countDataStatements(t, func() { _, err = lookup() })
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s(missing) error = %v, want sql.ErrNoRows", name, err)
		}
		if len(statements) != 1 {
			t.Fatalf("%s(missing) ran %d statements, want 1: %q", name, len(statements), statements)
		}
	}
}

func exerciseGetUserMatchesTwoStatementRead(t *testing.T, store *SQLiteStore) {
	user := seedUserLookupUser(t, store, "joined", 0)
	seen := userLookupStart.Add(time.Hour)
	if err := store.UpdateUserIdentitySeen(user.ID, user.DisplayName, user.Email, seen, seen); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BumpUserSessionEpoch(user.ID, seen); err != nil {
		t.Fatal(err)
	}
	seedUserLookupBindings(t, store, user.ID)
	// Another user's bindings must not leak into the join.
	other := seedUserLookupUser(t, store, "joined-other", 1)
	insertUserLookupBinding(t, store, "joined-other-b1", other.ID, "global", "", storageEditorRole, 9)

	want := twoStatementUser(t, store, user.ID)
	if len(want.Bindings) != 6 || want.LastSeenAt == nil || want.SessionEpoch == 0 {
		t.Fatalf("fixture did not take: %+v (bindings %v)", want, bindingIDs(want))
	}
	for name, lookup := range userLookups(store, user) {
		got, err := lookup()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v bindings %v, want %+v bindings %v", name, got, bindingIDs(got), want, bindingIDs(want))
		}
	}
}

func exerciseGetUserWithoutBindingsIsFound(t *testing.T, store *SQLiteStore) {
	user := seedUserLookupUser(t, store, "no-bindings", 0)
	want := twoStatementUser(t, store, user.ID)
	for name, lookup := range userLookups(store, user) {
		got, err := lookup()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Bindings == nil || len(got.Bindings) != 0 {
			t.Fatalf("%s bindings = %#v, want empty and non-nil", name, got.Bindings)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v, want %+v", name, got, want)
		}
	}
}

func exerciseGetUserReflectsRevocationImmediately(t *testing.T, store *SQLiteStore) {
	user := seedUserLookupUser(t, store, "revoked", 0)
	admin := &UserRoleBinding{ID: "revoked-admin", UserID: user.ID, ScopeType: "global", Role: storageSystemAdminRole, CreatedAt: userLookupStart, UpdatedAt: userLookupStart}
	viewer := &UserRoleBinding{ID: "revoked-viewer", UserID: user.ID, ScopeType: "global", Role: storageViewerRole, CreatedAt: userLookupStart, UpdatedAt: userLookupStart}
	for _, binding := range []*UserRoleBinding{admin, viewer} {
		if err := store.SaveUserRoleBinding(binding); err != nil {
			t.Fatal(err)
		}
	}
	for name, lookup := range userLookups(store, user) {
		got, err := lookup()
		if err != nil {
			t.Fatalf("%s before revocation: %v", name, err)
		}
		if ids := bindingIDs(got); !reflect.DeepEqual(ids, []string{"revoked-admin", "revoked-viewer"}) {
			t.Fatalf("%s before revocation bindings = %v", name, ids)
		}
	}
	if err := store.DeleteUserRoleBinding(admin.ID); err != nil {
		t.Fatal(err)
	}
	for name, lookup := range userLookups(store, user) {
		got, err := lookup()
		if err != nil {
			t.Fatalf("%s after revocation: %v", name, err)
		}
		if ids := bindingIDs(got); !reflect.DeepEqual(ids, []string{"revoked-viewer"}) {
			t.Fatalf("%s after revocation bindings = %v, want [revoked-viewer]", name, ids)
		}
	}
	listed, err := store.ListUsers(UserFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || !reflect.DeepEqual(bindingIDs(listed[0]), []string{"revoked-viewer"}) {
		t.Fatalf("ListUsers after revocation = %+v", listed)
	}
	if err := store.DeleteUserRoleBinding(viewer.ID); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetUserBySubject(user.Subject)
	if err != nil {
		t.Fatalf("user with every binding revoked must still be found: %v", err)
	}
	if got.Bindings == nil || len(got.Bindings) != 0 {
		t.Fatalf("bindings after full revocation = %#v", got.Bindings)
	}
}

// seedUserLookupPage adds count users, every third without bindings, the rest
// with the out-of-order binding set.
func seedUserLookupPage(t *testing.T, store *SQLiteStore, prefix string, count int) {
	t.Helper()
	for index := 0; index < count; index++ {
		user := seedUserLookupUser(t, store, fmt.Sprintf("%s-%03d", prefix, index), index)
		if index%3 != 2 {
			seedUserLookupBindings(t, store, user.ID)
		}
	}
}

func listUsersStatements(t *testing.T, store *SQLiteStore, filter UserFilter) ([]*User, []string) {
	t.Helper()
	var users []*User
	var err error
	statements := countDataStatements(t, func() { users, err = store.ListUsers(filter) })
	if err != nil {
		t.Fatal(err)
	}
	return users, statements
}

func assertListedUsersMatchTwoStatementReads(t *testing.T, store *SQLiteStore, users []*User) {
	t.Helper()
	for _, user := range users {
		want := twoStatementUser(t, store, user.ID)
		if !reflect.DeepEqual(user, want) {
			t.Fatalf("ListUsers %s = %+v bindings %v, want %+v bindings %v", user.ID, user, bindingIDs(user), want, bindingIDs(want))
		}
	}
}

func exerciseListUsersStatementCountIndependentOfUserCount(t *testing.T, store *SQLiteStore, otherStore *SQLiteStore) {
	seedUserLookupPage(t, store, "small", 3)
	small, smallStatements := listUsersStatements(t, store, UserFilter{Limit: 100})
	if len(small) != 3 {
		t.Fatalf("small page = %d users, want 3", len(small))
	}
	assertListedUsersMatchTwoStatementReads(t, store, small)

	seedUserLookupPage(t, otherStore, "large", 60)
	large, largeStatements := listUsersStatements(t, otherStore, UserFilter{Limit: 100})
	if len(large) != 60 {
		t.Fatalf("large page = %d users, want 60", len(large))
	}
	assertListedUsersMatchTwoStatementReads(t, otherStore, large)

	if len(smallStatements) != len(largeStatements) {
		t.Fatalf("ListUsers ran %d statements for 3 users and %d for 60: %q vs %q", len(smallStatements), len(largeStatements), smallStatements, largeStatements)
	}
	if len(largeStatements) != 2 {
		t.Fatalf("ListUsers ran %d statements, want 2 (users, bindings): %q", len(largeStatements), largeStatements)
	}

	// A filtered page keeps the same shape, and an empty page reads no bindings.
	filtered, filteredStatements := listUsersStatements(t, otherStore, UserFilter{Role: storageEditorRole, Limit: 10})
	if len(filtered) != 10 || len(filteredStatements) != 2 {
		t.Fatalf("role-filtered page = %d users in %d statements", len(filtered), len(filteredStatements))
	}
	assertListedUsersMatchTwoStatementReads(t, otherStore, filtered)
	empty, emptyStatements := listUsersStatements(t, otherStore, UserFilter{Query: "nobody-matches-this"})
	if len(empty) != 0 || len(emptyStatements) != 1 {
		t.Fatalf("empty page = %d users in %d statements, want 0 in 1", len(empty), len(emptyStatements))
	}
}

func TestGetUserIssuesOneStatement(t *testing.T) {
	exerciseGetUserIssuesOneStatement(t, newUserLookupSQLiteStore(t))
}

func TestGetUserMatchesTwoStatementRead(t *testing.T) {
	exerciseGetUserMatchesTwoStatementRead(t, newUserLookupSQLiteStore(t))
}

func TestGetUserWithoutBindingsIsFound(t *testing.T) {
	exerciseGetUserWithoutBindingsIsFound(t, newUserLookupSQLiteStore(t))
}

func TestGetUserReflectsRevocationImmediately(t *testing.T) {
	exerciseGetUserReflectsRevocationImmediately(t, newUserLookupSQLiteStore(t))
}

func TestListUsersStatementCountIndependentOfUserCount(t *testing.T) {
	exerciseListUsersStatementCountIndependentOfUserCount(t, newUserLookupSQLiteStore(t), newUserLookupSQLiteStore(t))
}

// A binding row with a NULL id is corrupt (SQLite lets a non-INTEGER PRIMARY
// KEY hold NULL; PostgreSQL does not). The two-statement read failed the
// lookup scanning it, and the joined read must too rather than skip it as
// "no binding".
func TestGetUserFailsOnBindingWithNullID(t *testing.T) {
	store := newUserLookupSQLiteStore(t)
	user := seedUserLookupUser(t, store, "null-binding-id", 0)
	insertUserLookupBinding(t, store, "null-binding-id-ok", user.ID, "global", "", storageViewerRole, 1)
	if _, err := store.db.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at) VALUES (NULL, ?, ?, ?, ?, ?, ?)`,
		user.ID, "project", "project-a", storageEditorRole, userLookupStart, userLookupStart); err != nil {
		t.Fatalf("insert NULL-id binding: %v", err)
	}
	if _, err := store.ListUserRoleBindings(user.ID); err == nil {
		t.Fatal("fixture: ListUserRoleBindings accepted the NULL-id row")
	}
	for name, lookup := range userLookups(store, user) {
		got, err := lookup()
		if err == nil {
			t.Fatalf("%s returned %+v bindings %v, want a scan error for the NULL-id binding", name, got, bindingIDs(got))
		}
		if errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s error = %v, want a scan error, not not-found", name, err)
		}
	}
	if _, err := store.ListUsers(UserFilter{}); err == nil {
		t.Fatal("ListUsers accepted the NULL-id binding")
	}
}

// The context lookup's binding cap rejects only a population above it.
func TestGetUserBySubjectContextAcceptsExactlyTheBindingCap(t *testing.T) {
	store := newUserLookupSQLiteStore(t)
	user := seedUserLookupUser(t, store, "binding-cap", 0)
	tx, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for index := 0; index < maxBrowserResourceAuthBindings; index++ {
		scopeID := fmt.Sprintf("cap-scope-%05d", index)
		if _, err := tx.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			"cap-"+scopeID, user.ID, "project", scopeID, storageViewerRole, userLookupStart, userLookupStart); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetUserBySubjectContext(context.Background(), user.Subject)
	if err != nil {
		t.Fatalf("exactly %d bindings rejected: %v", maxBrowserResourceAuthBindings, err)
	}
	if len(got.Bindings) != maxBrowserResourceAuthBindings {
		t.Fatalf("got %d bindings, want %d", len(got.Bindings), maxBrowserResourceAuthBindings)
	}
	want, err := store.ListUserRoleBindings(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Bindings, want) {
		t.Fatal("capped lookup bindings differ from ListUserRoleBindings")
	}
}
