//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEntraCallbackAuditLockHonorsCancellationPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_callback_cancellation")
	peer, name := sourcePeer(t, url, "callback_audit_wait")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	login := seedEntraLoginAdmissionFixture(t, ctx, store.SQLiteStore, time.Now().UTC())
	login.AllowJIT = false
	blocker, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	request, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	done := make(chan error, 1)
	go func() {
		_, err := peer.CompleteEntraLogin(request, login)
		done <- err
	}()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
	cancelRequest()
	finishCtx, cancelFinish := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFinish()
	if err := finishEntraPostgresWrite(t, finishCtx, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled callback audit wait returned %v", err)
	}
}

func TestEntraLoginAttemptRuntimeLockHonorsCancellationPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_attempt_cancellation")
	peer, name := sourcePeer(t, url, "attempt_runtime_wait")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	login := seedEntraLoginAdmissionFixture(t, ctx, store.SQLiteStore, now)
	blocker, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := lockEntraGeneration(ctx, blocker, login.Directory.Generation); err != nil {
		t.Fatal(err)
	}
	request, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	done := make(chan error, 1)
	go func() {
		done <- peer.SaveEntraLoginAttempt(request, EntraLoginAttempt{
			StateHash: "state", BrowserHash: "browser", Nonce: "nonce", Verifier: "verifier", ReturnTo: "/",
			Generation: login.Directory.Generation, ExpiresAt: now.Add(time.Minute),
		})
	}()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
	cancelRequest()
	finish, cancelFinish := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFinish()
	if err := finishEntraPostgresWrite(t, finish, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("save attempt with canceled runtime wait returned %v", err)
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	var attempts, sequence int
	if err := store.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM entra_login_attempts),
		observation_sequence FROM entra_auth_runtime WHERE id = 'current'`).Scan(&attempts, &sequence); err != nil || attempts != 0 || sequence != 0 {
		t.Fatalf("canceled login published attempts=%d sequence=%d, err=%v", attempts, sequence, err)
	}
}

func TestEntraNewLoginExpiresDuringObservationWritesPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "entra_enrollment_expiry")
	testEntraNewLoginExpiresDuringObservationWrites(t, store.SQLiteStore, true)
}

func TestEntraLoginUsesPostLockClockPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_login_clock")
	peer, name := sourcePeer(t, url, "login")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	login := seedEntraLoginAdmissionFixture(t, ctx, store.SQLiteStore, time.Now().UTC())
	if status, err := store.CompleteEntraLogin(ctx, login); status != "active" || err != nil {
		t.Fatalf("initial login = %q, %v", status, err)
	}

	blocker, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := lockAuthMutationTablesContext(ctx, blocker); err != nil {
		t.Fatal(err)
	}
	login.Now, err = preciseDatabaseTimeContext(ctx, blocker, storeDialectPostgres)
	if err != nil {
		t.Fatal(err)
	}
	evidenceExpiry := login.Now.Add(2 * time.Second)
	if _, err := blocker.ExecContext(ctx, `UPDATE user_directory_observations SET expires_at = ? WHERE user_id = ? AND kind = 'graph_group'`, evidenceExpiry, login.UserID); err != nil {
		t.Fatal(err)
	}
	login.SessionHash = "waited-past-evidence-expiry"
	login.Observations = []EntraObservation{{Kind: "token_app_role", Available: true, IssuedAt: login.Now, ExpiresAt: login.ExpiresAt, Sequence: 2}}
	var status string
	done := make(chan error, 1)
	go func() {
		var err error
		status, err = peer.CompleteEntraLogin(ctx, login)
		done <- err
	}()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
	waitEntraPostgresExpiry(t, ctx, store.SQLiteStore, evidenceExpiry)
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := finishEntraPostgresWrite(t, ctx, done); status != "no_effective_access" || err != nil {
		t.Fatalf("admission used Graph evidence that expired while waiting: %q, %v", status, err)
	}
	assertEntraDeniedAdmission(t, ctx, store.SQLiteStore, login, 2)
}
