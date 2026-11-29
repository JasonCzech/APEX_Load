//go:build postgres_integration

package storage

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

// postgresOwnSessionCondition is a pg_stat_activity condition that matches
// the sessions of one test store: column (the application_name column, for
// example "application_name" or "a.application_name") equals nameExpr (the
// store's own application_name, a placeholder or an expression), or carries
// the fence tag of a lease of this store's own scheduler_leases table.
//
// A session inside a fenced transaction carries the fence tag instead of the
// store's application_name for the rest of that transaction
// (postgresFenceTag), so a waiter detected by application_name alone is
// missed whenever the write fences first. The tag's lease identity
// (postgresFenceLeaseIdentity) names this store's lease table, unique per
// schema, so other tests' sessions on the shared server are not matched. The
// condition must run on the store's own connection (its search_path).
func postgresOwnSessionCondition(column, nameExpr string) string {
	return `(` + column + ` = ` + nameExpr + ` OR left(` + column + `, ` + strconv.Itoa(len(postgresFenceTagPrefix)+13) + `) IN (SELECT '` +
		postgresFenceTagPrefix + `' || ` + postgresFenceLeaseIdentity("scheduler_leases.name") + ` || '/' FROM scheduler_leases))`
}

// Review round 10 (the reviewer's probe, made permanent the other way
// round): a fenced write that waits on a later lock carries the fence tag, so
// its own application_name does not find it, while postgresOwnSessionCondition
// does.
func TestPostgresOwnSessionConditionFindsAFencedWaiter(t *testing.T) {
	store, url := newPostgresTestStore(t, "own_session_fence_tag")
	peer, name := sourcePeer(t, url, "own_tag")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	now := time.Now().UTC()
	d := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1, GraphEnabled: true}
	settings := strings.Replace(entraFixtureSettings, `"client_id":"client"`, `"client_id":"client","graph_enabled":true`, 1)
	mapping := &DirectoryRoleMapping{ID: "graph-map", SourceType: "group", ExternalID: "group", Cloud: d.Cloud, TenantID: d.TenantID,
		Grants: []DirectoryRoleGrant{{ID: "graph-viewer", ScopeType: "global", Role: "viewer"}}}
	if seeded, err := store.SeedEntraSettings(ctx, "", settings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	if _, err := store.RequestEntraGraphSync(ctx, d.Generation, "sync-request", now); err != nil {
		t.Fatal(err)
	}
	blocker, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := lockEntraGeneration(ctx, blocker, d.Generation); err != nil {
		t.Fatal(err)
	}
	ok, lease, err := store.TryAcquireSchedulerLeaseTerm("complete", "leader", time.Time{}, 5*time.Second)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	done := make(chan error, 1)
	go func() { done <- peer.FinishEntraGraphSync(ctx, d, now, "complete", "leader", lease.Generation) }()
	deadline := time.Now().Add(4 * time.Second)
	var byName, byCondition bool
	for time.Now().Before(deadline) && !byCondition {
		_ = store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name = ? AND wait_event_type = 'Lock')`, name).Scan(&byName)
		_ = store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE `+postgresOwnSessionCondition("application_name", "?")+` AND wait_event_type = 'Lock')`, name).Scan(&byCondition)
		time.Sleep(10 * time.Millisecond)
	}
	_ = blocker.Rollback()
	<-done
	if !byCondition {
		t.Fatal("postgresOwnSessionCondition did not find the store's fenced lock waiter")
	}
	if byName {
		t.Log("the waiter was also found by its own application_name (it had not fenced yet)")
	}
}
