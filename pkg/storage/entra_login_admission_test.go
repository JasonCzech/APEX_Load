package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func seedEntraLoginAdmissionFixture(t *testing.T, ctx context.Context, store *SQLiteStore, now time.Time) EntraLogin {
	t.Helper()
	directory := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1, GraphEnabled: true}
	settings := strings.Replace(entraFixtureSettings, `"client_id":"client"`, `"client_id":"client","graph_enabled":true`, 1)
	mapping := &DirectoryRoleMapping{ID: "graph-map", Cloud: directory.Cloud, TenantID: directory.TenantID, SourceType: "group", ExternalID: "group",
		Grants: []DirectoryRoleGrant{{ID: "viewer", ScopeType: "global", Role: "viewer"}}}
	if seeded, err := store.SeedEntraSettings(ctx, "", settings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	return EntraLogin{Directory: directory, UserID: "user", Subject: "entra:tenant:user", ObjectID: "user", SessionHash: "initial",
		AllowJIT: true, Now: now, ExpiresAt: now.Add(time.Hour), Observations: []EntraObservation{{Kind: "graph_group",
			ExternalIDs: []string{"group"}, Available: true, IssuedAt: now, ExpiresAt: now.Add(time.Hour), Sequence: 1}}}
}

func assertEntraDeniedAdmission(t *testing.T, ctx context.Context, store *SQLiteStore, in EntraLogin, sequence int64) {
	t.Helper()
	var session int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM entra_sessions WHERE token_hash = ?`, in.SessionHash).Scan(&session); err != nil || session != 0 {
		t.Fatalf("denied session count = %d, %v", session, err)
	}
	if sequence != 0 {
		var actual int64
		if err := store.db.QueryRowContext(ctx, `SELECT observation_sequence FROM user_directory_observations
			WHERE user_id = ? AND kind = 'token_app_role'`, in.UserID).Scan(&actual); err != nil || actual != sequence {
			t.Fatalf("verified role evidence sequence = %d, want %d: %v", actual, sequence, err)
		}
	}
}

func TestEntraLoginUsesCurrentAdmissionTime(t *testing.T) {
	ctx := context.Background()
	store := newAuthPhase1SQLiteStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	login := seedEntraLoginAdmissionFixture(t, ctx, store, now)

	expired := login
	expired.Now, expired.ExpiresAt = now.Add(-time.Minute), now.Add(-time.Second)
	expired.SessionHash = "expired-before-jit"
	expired.Bootstrap = true
	if status, err := store.CompleteEntraLogin(ctx, expired); status != "expired" || err != nil {
		t.Fatalf("expired bootstrap = %q, %v", status, err)
	}
	assertEntraDeniedAdmission(t, ctx, store, expired, 0)
	if _, err := store.GetUser(login.UserID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expired bootstrap created a user: %v", err)
	}

	staleGroup := login
	staleGroup.Now, staleGroup.SessionHash = expired.Now, "stale-group-before-jit"
	staleGroup.Observations = []EntraObservation{{Kind: "graph_group", ExternalIDs: []string{"group"}, Available: true,
		IssuedAt: expired.Now, ExpiresAt: expired.ExpiresAt, Sequence: 1}}
	if status, err := store.CompleteEntraLogin(ctx, staleGroup); status != "not_onboarded" || err != nil {
		t.Fatalf("stale Graph JIT = %q, %v", status, err)
	}
	assertEntraDeniedAdmission(t, ctx, store, staleGroup, 0)
	if _, err := store.GetUser(login.UserID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale Graph proof created a user: %v", err)
	}

	if status, err := store.CompleteEntraLogin(ctx, login); status != "active" || err != nil {
		t.Fatalf("initial login = %q, %v", status, err)
	}
	expired.SessionHash = "expired-existing"
	expired.Observations = []EntraObservation{{Kind: "token_app_role", Available: true, IssuedAt: expired.Now, ExpiresAt: expired.ExpiresAt, Sequence: 2}}
	if status, err := store.CompleteEntraLogin(ctx, expired); status != "expired" || err != nil {
		t.Fatalf("expired existing login = %q, %v", status, err)
	}
	assertEntraDeniedAdmission(t, ctx, store, expired, 2)
}

func TestEntraNewLoginExpiresDuringObservationWrites(t *testing.T) {
	for _, bootstrap := range []bool{true, false} {
		name := "jit"
		if bootstrap {
			name = "bootstrap"
		}
		t.Run(name, func(t *testing.T) {
			testEntraNewLoginExpiresDuringObservationWrites(t, newAuthPhase1SQLiteStore(t), bootstrap)
		})
	}
}

func testEntraNewLoginExpiresDuringObservationWrites(t *testing.T, store *SQLiteStore, bootstrap bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	login := seedEntraLoginAdmissionFixture(t, ctx, store, time.Now().UTC())
	login.Bootstrap = bootstrap
	login.Now = time.Now().UTC()
	cutoff := login.Now.Add(2 * time.Second)
	want := "not_onboarded"
	if bootstrap {
		login.ExpiresAt = cutoff
		want = "expired"
	} else {
		login.Observations[0].ExpiresAt = cutoff
	}
	var wroteMembership atomic.Bool
	previous := SetQueryObserver(func(event QueryEvent) {
		if event.Operation == QueryOperationExec && strings.HasPrefix(event.Statement, "INSERT INTO user_directory_memberships") && wroteMembership.CompareAndSwap(false, true) {
			time.Sleep(time.Until(cutoff) + 50*time.Millisecond)
		}
	})
	defer SetQueryObserver(previous)
	if status, err := store.CompleteEntraLogin(ctx, login); status != want || err != nil || !wroteMembership.Load() {
		t.Fatalf("login crossed its cutoff during a membership write: status=%q, wrote membership=%t, err=%v", status, wroteMembership.Load(), err)
	}
	assertEntraDeniedAdmission(t, ctx, store, login, 0)
	if _, err := store.GetUser(login.UserID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("denied login published an identity: %v", err)
	}
	for _, table := range []string{"user_role_bindings", "user_directory_observations", "user_directory_memberships"} {
		var count int
		if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE user_id = ?`, login.UserID).Scan(&count); err != nil || count != 0 {
			t.Fatalf("denied login published %d rows in %s: %v", count, table, err)
		}
	}
	var denials, approvals int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN action = 'auth.oidc.login_rejected' THEN 1 END),
		COUNT(CASE WHEN action <> 'auth.oidc.login_rejected' THEN 1 END) FROM audit_events WHERE actor_subject = ?`,
		login.Subject).Scan(&denials, &approvals); err != nil || denials != 1 || approvals != 0 {
		t.Fatalf("denied login audit: denials=%d other=%d err=%v", denials, approvals, err)
	}
}
