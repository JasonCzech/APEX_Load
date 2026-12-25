//go:build postgres_integration

package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// The lock fault against a real PostgreSQL: orders wait for it, the lab's probe
// and exporter see them wait, they take every pooled connection, and all of that
// ends when it is cleared.
func TestLockFaultBlocksOrders(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if address == "" {
		t.Fatal("APEXLOAD_TEST_POSTGRES_URL is required")
	}
	const schema = "apexrca_lock_test"
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal("APEXLOAD_TEST_POSTGRES_URL is not a URL")
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	t.Setenv("DATABASE_URL", parsed.String())

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := openDatabase("apexrca-service", defaultPool)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	drop := func() { _, _ = db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE") }
	drop()
	defer drop()
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	if err := createSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	reader, err := openDatabase("apexrca-exporter", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	locker, err := openDatabase("apexrca-lock", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()

	// The probe's own query.
	source, err := os.ReadFile("../../scripts/rca-lab/rcafaults.py")
	if err != nil {
		t.Fatal(err)
	}
	probe := regexp.MustCompile(`waiting = \("(.*)"\s+"(.*)"\)`).FindStringSubmatch(string(source))
	if probe == nil {
		t.Fatal("rcafaults.py has no query of blocked sessions")
	}

	service := &service{app: newApp(roleService), db: db, began: time.Now().Add(-time.Hour), work: make([]byte, workBytes)}
	order := func() time.Duration {
		began := time.Now()
		if w := service.get(service.order); w.Code != http.StatusOK {
			t.Errorf("order: %d", w.Code)
		}
		return time.Since(began)
	}
	order() // connects
	lock := newFaults(roleExporter)
	stopped := make(chan struct{})
	locking, stop := context.WithCancel(ctx)
	go func() { lockRows(locking, lock, locker); close(stopped) }()
	defer func() { stop(); <-stopped }()
	if err := lock.set(map[string]int{lockHoldMS: 2000}); err != nil {
		t.Fatal(err)
	}
	for held := 0; held == 0; time.Sleep(20 * time.Millisecond) {
		if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'apexrca-lock' AND state = 'idle in transaction'").Scan(&held); err != nil {
			t.Fatal(err)
		}
	}

	var orders sync.WaitGroup
	for range defaultPool + 10 {
		orders.Go(func() { order() })
	}
	blocked, exported := 0, 0.0
	for deadline := time.Now().Add(10 * time.Second); (blocked == 0 || exported == 0) && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var n int
		if err := reader.QueryRowContext(ctx, probe[1]+probe[2]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		blocked = max(blocked, n)
		metrics, err := databaseMetrics(ctx, reader)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range metrics {
			if m.name == "pg_lock_wait_sessions" {
				exported = max(exported, m.value)
			}
		}
	}
	if blocked == 0 || exported == 0 {
		t.Errorf("the probe saw %d orders wait for the lock, and the exporter %.0f", blocked, exported)
	}
	orders.Wait()
	if db.Stats().WaitCount == 0 {
		t.Error("no order waited for a connection: the pool is no consequence of the lock")
	}
	if err := lock.set(map[string]int{lockHoldMS: 0}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if took := order(); took > time.Second {
		t.Errorf("once cleared an order took %s", took)
	}
}
