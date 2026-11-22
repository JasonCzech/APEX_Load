package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestEntraUserPagesKeepOneSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "entra-users.db")
	reader, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	testEntraUserPagesKeepOneSnapshot(t, reader, writer)
}

func testEntraUserPagesKeepOneSnapshot(t *testing.T, reader, writer *SQLiteStore) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Second)
	seeded, err := reader.SeedEntraSettings(ctx, "", entraFixtureSettings, nil, &AuditEvent{ID: "seed", CreatedAt: now})
	if err != nil || !seeded {
		t.Fatalf("seed Entra settings: %v, %v", seeded, err)
	}
	const count = 201
	for i := range count {
		id := fmt.Sprintf("user-%03d", i)
		user := &User{ID: id, Subject: id, Active: true, CreatedAt: now, UpdatedAt: now}
		grant := &UserRoleBinding{ID: id + "-viewer", UserID: id, ScopeType: "project", ScopeID: DefaultProjectID, Role: "viewer", CreatedAt: now, UpdatedAt: now}
		if err := reader.SaveUserWithRoleBindings(user, []*UserRoleBinding{grant}); err != nil {
			t.Fatal(err)
		}
	}
	directory := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1}
	const lastID = "user-200"
	seen, pages := 0, 0
	err = reader.VisitEntraUserPages(ctx, directory, now, nil, func(page EntraUserPage) error {
		pages++
		if scope := page.ProjectScopes[DefaultProjectID]; scope.DomainID != DefaultDomainID || scope.RepositoryID != DefaultApplicationRepositoryID {
			t.Fatalf("default project scope: %+v", scope)
		}
		for _, user := range page.Users {
			if want := fmt.Sprintf("user-%03d", seen); user.ID != want {
				t.Fatalf("user at index %d: got %s, want %s", seen, user.ID, want)
			}
			if len(user.Bindings) != 1 || user.Bindings[0].Role != "viewer" {
				t.Fatalf("unexpected grants for %s: %+v", user.ID, user.Bindings)
			}
			seen++
		}
		if pages == 1 {
			// Reorder the last user ahead of the first page and add a grant while
			// the scan is open. Both changes belong to the next snapshot.
			updatedAt := now.Add(time.Minute)
			user := &User{ID: lastID, Subject: lastID, Active: true, CreatedAt: now, UpdatedAt: updatedAt}
			grant := &UserRoleBinding{ID: lastID + "-editor", UserID: lastID, ScopeType: "project", ScopeID: DefaultProjectID, Role: "editor", CreatedAt: updatedAt, UpdatedAt: updatedAt}
			return writer.SaveUserWithRoleBindings(user, []*UserRoleBinding{grant})
		}
		return nil
	})
	if err != nil || seen != count || pages != 2 {
		t.Fatalf("snapshot returned %d users across %d pages: %v", seen, pages, err)
	}
	users, err := reader.ListUsers(UserFilter{Limit: 1})
	if err != nil || len(users) != 1 || users[0].ID != lastID || len(users[0].Bindings) != 2 {
		t.Fatalf("next read did not see the committed reorder and grant: %+v, %v", users, err)
	}
}
