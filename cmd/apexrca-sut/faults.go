package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Fault settings, each a whole number; 0 is off.
const (
	cpuWorkers      = "cpu_workers"       // goroutines that never yield
	gcLiveMiB       = "gc_live_mib"       // retained heap; the memory limit is set just above it
	gcChurnMiB      = "gc_churn_mib"      // garbage made each second
	poolMax         = "pool_max"          // database connections, fewer than usual
	poolHoldMS      = "pool_hold_ms"      // how long a request keeps its connection when done with it
	delayMS         = "delay_ms"          // added to each answer
	failPercent     = "fail_percent"      // answers that are a 503, after the work was done
	payloadKiB      = "payload_kib"       // size of a catalog answer
	quotaRPS        = "quota_rps"         // requests a second let through; the others get a 429
	retryAttempts   = "retry_attempts"    // calls in all for one request that keeps failing
	consumerDelayMS = "consumer_delay_ms" // added to each message
	lockHoldMS      = "lock_hold_ms"      // how long each transaction holds every stock row
)

// roleSettings are the settings each role has, with their greatest values. A
// setting sent to another role is refused, not ignored.
var roleSettings = map[string]map[string]int{
	roleGateway:  {quotaRPS: 10000, retryAttempts: 10},
	roleService:  {cpuWorkers: 16, gcLiveMiB: 160, gcChurnMiB: 4096, poolMax: defaultPool, poolHoldMS: 5000, delayMS: 10000, failPercent: 100, payloadKiB: 8192},
	roleConsumer: {consumerDelayMS: 10000},
	roleExporter: {lockHoldMS: 60000},
}

const defaultAdminAddress = "127.0.0.1:9180"

// faults is a role's settings in force.
type faults struct {
	mu     sync.Mutex
	limits map[string]int
	values map[string]int
	// changed is called with the new settings, one call at a time.
	changed func(map[string]int)
}

func newFaults(role string) *faults {
	return &faults{limits: roleSettings[role], values: map[string]int{}}
}

func (f *faults) get(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.values[name]
}

func (f *faults) all() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]int, len(f.limits))
	for name := range f.limits {
		out[name] = f.values[name]
	}
	return out
}

// set changes the settings named, all of them or none.
func (f *faults) set(changes map[string]int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := maps.Clone(f.values)
	for name, value := range changes {
		limit, ok := f.limits[name]
		switch {
		case !ok:
			return fmt.Errorf("this role has no setting %q (it has %s)", name, strings.Join(slices.Sorted(maps.Keys(f.limits)), ", "))
		case value < 0 || value > limit:
			return fmt.Errorf("%s must be 0 to %d", name, limit)
		}
		next[name] = value
	}
	f.values = next
	if f.changed != nil {
		f.changed(maps.Clone(next))
	}
	return nil
}

// handler serves the settings: GET reads them and PATCH changes those named.
func (f *faults) handler() http.Handler {
	mux := http.NewServeMux()
	answer := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f.all())
	}
	mux.HandleFunc("GET /faults", func(w http.ResponseWriter, _ *http.Request) { answer(w) })
	mux.HandleFunc("PATCH /faults", func(w http.ResponseWriter, r *http.Request) {
		var changes map[string]int
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&changes); err != nil {
			http.Error(w, "settings must be a JSON object of whole numbers", http.StatusBadRequest)
			return
		}
		if err := f.set(changes); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answer(w)
	})
	return mux
}

// listenAdmin opens the admin port, which only this pod may reach: anything but
// a loopback address is refused.
func listenAdmin(address string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("admin address: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("the admin port listens on a loopback address only, not %q", host)
	}
	return net.Listen("tcp", address)
}

// adminClient reads or changes the settings of the process beside it, for
// kubectl exec: "get", or "set name=value ...".
func adminClient(ctx context.Context, address string, args []string, out io.Writer) error {
	method, body := http.MethodGet, []byte(nil)
	switch {
	case len(args) == 1 && args[0] == "get":
	case len(args) > 1 && args[0] == "set":
		changes := map[string]int{}
		for _, arg := range args[1:] {
			name, text, _ := strings.Cut(arg, "=")
			value, err := strconv.Atoi(text)
			if err != nil {
				return fmt.Errorf("%q is not name=whole number", arg)
			}
			changes[name] = value
		}
		method = http.MethodPatch
		body, _ = json.Marshal(changes)
	default:
		return errors.New("usage: apexrca-sut admin get | admin set name=value ...")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+address+"/faults", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New(strings.TrimSpace(string(answer)))
	}
	_, err = out.Write(answer)
	return err
}

func adminAddress() string {
	if address := os.Getenv("APEXRCA_ADMIN"); address != "" {
		return address
	}
	return defaultAdminAddress
}
