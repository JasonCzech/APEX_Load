package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestEntraManualGraphSyncRetriesThrottledWork(t *testing.T) {
	testEntraManualGraphSyncRetriesThrottledWork(t, newAuthPhase1SQLiteStore(t))
}

func testEntraManualGraphSyncRetriesThrottledWork(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Second)
	directory := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1, GraphEnabled: true}
	settings := strings.Replace(entraFixtureSettings, `"client_id":"client"`, `"client_id":"client","graph_enabled":true`, 1)
	mapping := &DirectoryRoleMapping{ID: "graph-map", SourceType: "group", Cloud: directory.Cloud, TenantID: directory.TenantID, ExternalID: "group",
		Grants: []DirectoryRoleGrant{{ID: "graph-viewer", ScopeType: "global", Role: "viewer"}}}
	if seeded, err := store.SeedEntraSettings(ctx, "", settings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil || !seeded {
		t.Fatalf("seed settings: %t %v", seeded, err)
	}
	login := EntraLogin{Directory: directory, UserID: "graph-user", Subject: "entra:tenant:graph-user", ObjectID: "graph-user",
		SessionHash: "session", AllowJIT: true, Now: now, ExpiresAt: now.Add(time.Hour),
		Observations: []EntraObservation{{Kind: "graph_group", Available: true, ExternalIDs: []string{"group"},
			IssuedAt: now, ExpiresAt: now.Add(45 * time.Minute), Sequence: 1}}}
	if status, err := store.CompleteEntraLogin(ctx, login); err != nil || status != "active" {
		t.Fatalf("admit Graph user: %q %v", status, err)
	}
	requestedAt, attemptedAt, dueAt := now.Add(time.Minute), now.Add(2*time.Minute), now.Add(5*time.Minute)
	if id, err := store.RequestEntraGraphSync(ctx, directory.Generation, "manual", requestedAt); err != nil || id != "manual" {
		t.Fatalf("request sync: %q %v", id, err)
	}
	work, err := store.ListEntraGraphWork(ctx, directory, attemptedAt, 0, 10)
	if err != nil || len(work) != 1 {
		t.Fatalf("load due Graph user: %+v %v", work, err)
	}
	if err := store.PublishEntraGraphRefresh(ctx, EntraGraphRefresh{Directory: directory, User: work[0], Now: attemptedAt,
		RetryAt: dueAt, ErrorCode: "throttled", Observation: EntraObservation{Sequence: 2}}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishEntraGraphSync(ctx, directory, attemptedAt, "", "", 0); err != nil {
		t.Fatal(err)
	}
	status, err := store.EntraGraphSyncStatus(ctx, directory, attemptedAt)
	if err != nil || status.RequestID != "manual" || status.CompletedAt != nil || status.Pending != 1 || status.Covered != 1 {
		t.Fatalf("throttle completed sync or removed existing evidence: %+v %v", status, err)
	}
	if id, err := store.RequestEntraGraphSync(ctx, directory.Generation, "second-request", attemptedAt); err != nil || id != "manual" {
		t.Fatalf("outstanding retry did not coalesce: %q %v", id, err)
	}
	if work, err := store.ListEntraGraphWork(ctx, directory, dueAt.Add(-time.Second), 0, 10); err != nil || len(work) != 0 {
		t.Fatalf("ran before Retry-After: %+v %v", work, err)
	}
	work, err = store.ListEntraGraphWork(ctx, directory, dueAt, 0, 10)
	if err != nil || len(work) != 1 || work[0].ID != login.UserID {
		t.Fatalf("no manual retry when due: %+v %v", work, err)
	}
	if err := store.PublishEntraGraphRefresh(ctx, EntraGraphRefresh{Directory: directory, User: work[0], Now: dueAt, RetryAt: dueAt,
		Observation: EntraObservation{Kind: "graph_group", Available: true, IssuedAt: dueAt, ExpiresAt: dueAt.Add(45 * time.Minute), Sequence: 3}}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishEntraGraphSync(ctx, directory, dueAt, "", "", 0); err != nil {
		t.Fatal(err)
	}
	status, err = store.EntraGraphSyncStatus(ctx, directory, dueAt)
	if err != nil || status.CompletedAt == nil || !status.CompletedAt.Equal(dueAt) || status.Pending != 0 || status.Failed != 0 {
		t.Fatalf("manual sync did not complete after successful retry: %+v %v", status, err)
	}
	resolved, err := store.ResolveEntraSession(ctx, directory, login.SessionHash, dueAt)
	if err != nil || resolved.Status != "no_effective_access" {
		t.Fatalf("successful empty observation did not remove access: %+v %v", resolved, err)
	}
}
