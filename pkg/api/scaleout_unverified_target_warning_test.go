package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// SO-56 owner decision 4: under scale-out with more than one slot, a save
// that adds a generator host name that cannot be resolved is accepted with a
// warning instead of refused with 409. The runtime stays the guard (see
// TestSO56UnverifiedWorkerNameIsRefusedOnceItResolves).

const unverifiedTargetLogMessage = "saved generator targets whose host names could not be resolved"

// unverifiedNameResolver times out on every gen-flaky* name and answers the
// rest from hosts (an unknown name fails too).
func unverifiedNameResolver() *fakeHostResolver {
	resolver := &fakeHostResolver{hosts: map[string][]string{}, errs: map[string]error{}}
	for _, host := range []string{"gen-flaky.gen.svc", "gen-flaky-2.gen.svc", "gen-flaky-3.gen.svc", "gen-flaky-4.gen.svc", "gen-flaky-5.gen.svc"} {
		resolver.errs[host] = &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true, IsTemporary: true}
	}
	return resolver
}

// callSaveHandler runs a save handler and decodes its JSON object body.
func callSaveHandler(t *testing.T, handler http.HandlerFunc, method, path, id, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if id != "" {
		req.SetPathValue("id", id)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s %s: decode %d %q: %v", method, path, rec.Code, rec.Body.String(), err)
	}
	return rec.Code, decoded
}

// saveWarnings returns the body's warnings and whether the field is present.
func saveWarnings(t *testing.T, body map[string]any) ([]string, bool) {
	t.Helper()
	raw, present := body["warnings"]
	if !present {
		return nil, false
	}
	list, ok := raw.([]any)
	if !ok {
		t.Fatalf("warnings = %#v, want an array of strings", raw)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("warning = %#v, want a string", item)
		}
		out = append(out, text)
	}
	return out, true
}

// expectOneWarningNaming checks that body carries exactly one warning, naming
// every name in want and none in notWant, and explaining what it means.
func expectOneWarningNaming(t *testing.T, label string, body map[string]any, want, notWant []string) {
	t.Helper()
	warnings, present := saveWarnings(t, body)
	if !present || len(warnings) != 1 {
		t.Fatalf("%s: warnings = %v (present %v), want exactly one", label, warnings, present)
	}
	for _, name := range want {
		if !strings.Contains(warnings[0], name) {
			t.Fatalf("%s: warning %q does not name %s", label, warnings[0], name)
		}
	}
	for _, name := range notWant {
		if strings.Contains(warnings[0], name) {
			t.Fatalf("%s: warning %q names %s, which is verified or already saved", label, warnings[0], name)
		}
	}
	for _, phrase := range []string{"Cannot verify yet", "belong to no other controller slot", "until their names resolve", "refuses any that belongs to another slot"} {
		if !strings.Contains(warnings[0], phrase) {
			t.Fatalf("%s: warning %q does not say %q", label, warnings[0], phrase)
		}
	}
}

func expectNoWarningsField(t *testing.T, label string, body map[string]any) {
	t.Helper()
	if warnings, present := saveWarnings(t, body); present {
		t.Fatalf("%s: response has warnings %v, want no warnings field", label, warnings)
	}
}

func jsonKeys(body map[string]any) []string {
	keys := make([]string, 0, len(body))
	for key := range body {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// TestSO56UnresolvedNameSavesWarnUnderScaleOut: every save path that checks
// generator targets (fleet pool create and update, execution target create
// and update, generator metadata patch) accepts a host name it adds that
// cannot be resolved with its normal status and one warning naming it, logged
// once per save. A name already saved on the same pool or target and slot is
// not reported again, and other refusals are unchanged.
func TestSO56UnresolvedNameSavesWarnUnderScaleOut(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = unverifiedNameResolver()
	logs := captureLogs(t)
	logged := func() int { return strings.Count(logs.String(), unverifiedTargetLogMessage) }

	// Fleet pool create: 201 with the pool's fields and one warning naming
	// only the unresolvable member. Two checks report it; it is logged once.
	code, body := callSaveHandler(t, srv.handleCreateFleetPool, http.MethodPost, "/api/v1/fleet/pools", "",
		`{"name":"so56-pool","cloud_provider":"static","execution_slot":0,"members":[{"generator_id":"g-gen-flaky","target":"gen-flaky.gen.svc:9090"},{"generator_id":"g-ip10","target":"10.98.0.1:9090"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("pool create with an unresolvable member = %d %v, want 201", code, body)
	}
	poolID, _ := body["id"].(string)
	if poolID == "" || body["name"] != "so56-pool" || body["cloud_provider"] != "static" {
		t.Fatalf("pool create response lost the pool's fields: %v", body)
	}
	expectOneWarningNaming(t, "pool create", body, []string{"gen-flaky.gen.svc:9090"}, []string{"10.98.0.1"})
	members, err := st.ListFleetPoolMembers(poolID)
	if err != nil || len(members) != 2 {
		t.Fatalf("stored members = %v, %v; want both saved", members, err)
	}
	if n := logged(); n != 1 {
		t.Fatalf("pool create logged the warning %d times, want once:\n%s", n, logs.String())
	}

	// Fleet pool update: only the added unresolvable member is reported.
	code, body = callSaveHandler(t, srv.handleUpdateFleetPool, http.MethodPut, "/api/v1/fleet/pools/"+poolID, poolID,
		`{"name":"so56-pool","cloud_provider":"static","members":[{"generator_id":"g-gen-flaky","target":"gen-flaky.gen.svc:9090"},{"generator_id":"g-gen-flaky-2","target":"gen-flaky-2.gen.svc:9090"}]}`)
	if code != http.StatusOK {
		t.Fatalf("pool update adding an unresolvable member = %d %v, want 200", code, body)
	}
	expectOneWarningNaming(t, "pool update", body, []string{"gen-flaky-2.gen.svc:9090"}, []string{"gen-flaky.gen.svc:9090"})
	// An edit that adds no name reports nothing, and logs nothing.
	code, body = callSaveHandler(t, srv.handleUpdateFleetPool, http.MethodPut, "/api/v1/fleet/pools/"+poolID, poolID,
		`{"name":"so56-pool","cloud_provider":"static","description":"renamed","members":[{"generator_id":"g-gen-flaky","target":"gen-flaky.gen.svc:9090"},{"generator_id":"g-gen-flaky-2","target":"gen-flaky-2.gen.svc:9090"}]}`)
	if code != http.StatusOK {
		t.Fatalf("pool update adding no name = %d %v, want 200", code, body)
	}
	expectNoWarningsField(t, "pool update adding no name", body)
	if n := logged(); n != 2 {
		t.Fatalf("after the pool updates the warning was logged %d times, want 2", n)
	}

	// Execution target create and update (static addresses).
	code, body = callSaveHandler(t, srv.handleCreateExecutionTarget, http.MethodPost, "/api/v1/system/execution-targets", "",
		`{"id":"so56-et","name":"so56-et","kind":"static","static":{"targets":["gen-flaky-3.gen.svc:9090"]}}`)
	if code != http.StatusCreated {
		t.Fatalf("execution target create with an unresolvable address = %d %v, want 201", code, body)
	}
	if body["id"] != "so56-et" || body["kind"] != "static" || body["static"] == nil {
		t.Fatalf("execution target create response lost the target's fields: %v", body)
	}
	expectOneWarningNaming(t, "execution target create", body, []string{"gen-flaky-3.gen.svc:9090"}, nil)
	stored, err := st.GetExecutionTarget("so56-et")
	if err != nil {
		t.Fatalf("load execution target: %v", err)
	}
	update, err := json.Marshal(map[string]any{
		"name": "so56-et", "kind": "static", "updated_at": stored.UpdatedAt.Format(time.RFC3339Nano),
		"static": map[string]any{"targets": []string{"gen-flaky-3.gen.svc:9090", "gen-flaky-4.gen.svc:9090"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	code, body = callSaveHandler(t, srv.handleUpdateExecutionTarget, http.MethodPut, "/api/v1/system/execution-targets/so56-et", "so56-et", string(update))
	if code != http.StatusOK {
		t.Fatalf("execution target update adding an unresolvable address = %d %v, want 200", code, body)
	}
	expectOneWarningNaming(t, "execution target update", body, []string{"gen-flaky-4.gen.svc:9090"}, []string{"gen-flaky-3.gen.svc:9090"})

	// Generator metadata patch: a generator joins the pool by an unresolvable target.
	code, body = callSaveHandler(t, srv.handlePatchGeneratorMetadata, http.MethodPatch, "/api/v1/fleet/generators/gen-so56", "gen-so56",
		`{"target":"gen-flaky-5.gen.svc:9090","fleet_pool_id":"`+poolID+`"}`)
	if code != http.StatusOK {
		t.Fatalf("generator metadata patch with an unresolvable target = %d %v, want 200", code, body)
	}
	if body["generator_id"] != "gen-so56" || body["target"] != "gen-flaky-5.gen.svc:9090" {
		t.Fatalf("generator metadata response lost its fields: %v", body)
	}
	expectOneWarningNaming(t, "generator metadata patch", body, []string{"gen-flaky-5.gen.svc:9090"}, nil)
	if n := logged(); n != 5 {
		t.Fatalf("five saves with unverified names logged the warning %d times, want 5", n)
	}

	// Other refusals are unchanged: an unresolvable name spelled like another
	// slot's APEXLOAD_GENERATORS entry is still refused with 409.
	srv.rawGeneratorTargets = []string{"gen-w{slot}.gen.svc:9090"}
	code, body = callSaveHandler(t, srv.handleCreateFleetPool, http.MethodPost, "/api/v1/fleet/pools", "",
		`{"name":"so56-overlap","cloud_provider":"static","execution_slot":0,"members":[{"generator_id":"g-gen-w1","target":"gen-w1.gen.svc:9090"}]}`)
	if refusal, _ := body["error"].(string); code != http.StatusConflict || !strings.Contains(refusal, "slot 1") {
		t.Fatalf("pool create overlapping slot 1's entry by spelling = %d %v, want 409 naming slot 1", code, body)
	}
}

// TestSO56UnresolvedNameSaveUnchangedWithoutScaleOutOrWithOneSlot (invariant
// 9): with scale-out off, or on with a single slot, the same saves answer as
// before, with no warnings field and nothing logged.
func TestSO56UnresolvedNameSaveUnchangedWithoutScaleOutOrWithOneSlot(t *testing.T) {
	cases := map[string]func(t *testing.T) *Server{
		"scale-out off": func(t *testing.T) *Server {
			srv, _ := newTimeslotServer(t)
			return srv
		},
		"one slot": func(t *testing.T) *Server {
			srv, _, _ := newScaleOutBindServer(t)
			srv.scaleOutMaxSlots = 1
			srv.generatorDiscovery.resolver = unverifiedNameResolver()
			return srv
		},
	}
	for name, newServer := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newServer(t)
			logs := captureLogs(t)
			code, body := callSaveHandler(t, srv.handleCreateFleetPool, http.MethodPost, "/api/v1/fleet/pools", "",
				`{"name":"so56-pool","cloud_provider":"static","members":[{"generator_id":"g-gen-flaky","target":"gen-flaky.gen.svc:9090"}]}`)
			if code != http.StatusCreated {
				t.Fatalf("pool create = %d %v, want 201", code, body)
			}
			expectNoWarningsField(t, "pool create", body)
			poolID, _ := body["id"].(string)
			getCode, got := callSaveHandler(t, srv.handleGetFleetPool, http.MethodGet, "/api/v1/fleet/pools/"+poolID, poolID, "")
			if getCode != http.StatusOK || !slices.Equal(jsonKeys(body), jsonKeys(got)) {
				t.Fatalf("pool create response keys %v differ from the pool's %v (GET %d)", jsonKeys(body), jsonKeys(got), getCode)
			}
			code, body = callSaveHandler(t, srv.handleUpdateFleetPool, http.MethodPut, "/api/v1/fleet/pools/"+poolID, poolID,
				`{"name":"so56-pool","cloud_provider":"static","members":[{"generator_id":"g-gen-flaky","target":"gen-flaky.gen.svc:9090"},{"generator_id":"g-gen-flaky-2","target":"gen-flaky-2.gen.svc:9090"}]}`)
			if code != http.StatusOK {
				t.Fatalf("pool update = %d %v, want 200", code, body)
			}
			expectNoWarningsField(t, "pool update", body)
			code, body = callSaveHandler(t, srv.handleCreateExecutionTarget, http.MethodPost, "/api/v1/system/execution-targets", "",
				`{"id":"so56-et","name":"so56-et","kind":"static","static":{"targets":["gen-flaky-3.gen.svc:9090"]}}`)
			if code != http.StatusCreated {
				t.Fatalf("execution target create = %d %v, want 201", code, body)
			}
			expectNoWarningsField(t, "execution target create", body)
			code, body = callSaveHandler(t, srv.handlePatchGeneratorMetadata, http.MethodPatch, "/api/v1/fleet/generators/gen-so56", "gen-so56",
				`{"target":"gen-flaky-5.gen.svc:9090","fleet_pool_id":"`+poolID+`"}`)
			if code != http.StatusOK {
				t.Fatalf("generator metadata patch = %d %v, want 200", code, body)
			}
			expectNoWarningsField(t, "generator metadata patch", body)
			if strings.Contains(logs.String(), unverifiedTargetLogMessage) {
				t.Fatalf("logged an unverified-name warning:\n%s", logs.String())
			}
		})
	}
}

// TestSO56UnverifiedWorkerNameIsRefusedOnceItResolves: the runtime guard the
// decision relies on. A worker slot's name saved unverified is bound by name
// only (no generator is reached through it while it does not resolve); once
// it resolves, every bind compares it by address: reaching a generator slot 0
// has, the worker drops the entry (slot 0 keeps the generator and still
// counts the worker as an owner, so it never takes a generation the worker
// claimed); reaching another worker's generator, the worker's bind fails.
func TestSO56UnverifiedWorkerNameIsRefusedOnceItResolves(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	priorRetry := generatorNameRetryDelay
	generatorNameRetryDelay = 0
	t.Cleanup(func() { generatorNameRetryDelay = priorRetry })
	resolver := &fakeHostResolver{hosts: map[string][]string{}, errs: map[string]error{
		"gen-late.gen.svc": &net.DNSError{Err: "i/o timeout", Name: "gen-late.gen.svc", IsTimeout: true, IsTemporary: true},
	}}
	srv.generatorDiscovery.resolver = resolver
	if err := st.CreateFleetPoolWithMembers(&storage.FleetPool{ID: "p-so56-late-s0", Name: "p-so56-late-s0", CloudProvider: "static", ExecutionSlot: 0, Status: "active"},
		[]*storage.FleetPoolMember{{ID: "m-so56-late-s0", PoolID: "p-so56-late-s0", GeneratorID: "g-so56-late-s0", Target: "10.97.0.1:9090", Status: "ready"}}); err != nil {
		t.Fatalf("create slot 0 pool: %v", err)
	}
	unverified, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-late.gen.svc:9090"}, "", "")
	if err != nil || !slices.Equal(unverified, []string{"gen-late.gen.svc:9090"}) {
		t.Fatalf("worker save of the unresolvable name = %v, %v; want accepted unverified", unverified, err)
	}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{
		{ID: "p-so56-late-w1", Name: "p-so56-late-w1", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
			Members: []*storage.FleetPoolMember{{ID: "m-so56-late-w1", PoolID: "p-so56-late-w1", GeneratorID: "g-so56-late-w1", Target: "gen-late.gen.svc:9090", Status: "ready"}}},
		{ID: "p-so56-late-w2", Name: "p-so56-late-w2", CloudProvider: "static", ExecutionSlot: 2, Status: "active",
			Members: []*storage.FleetPoolMember{{ID: "m-so56-late-w2", PoolID: "p-so56-late-w2", GeneratorID: "g-so56-late-w2", Target: "10.97.0.2:9090", Status: "ready"}}},
	}}

	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1 before the name resolves: %v", err)
	}
	if !slices.Equal(part.staticTargets, []string{"gen-late.gen.svc:9090"}) || len(part.conflicts) != 0 {
		t.Fatalf("before it resolves the worker binds the name only: static=%v conflicts=%v", part.staticTargets, part.conflicts)
	}

	// The name now resolves to slot 0's generator: the worker drops it.
	delete(resolver.errs, "gen-late.gen.svc")
	resolver.hosts["gen-late.gen.svc"] = []string{"10.97.0.1"}
	part, err = srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1 after the name resolves: %v", err)
	}
	if len(part.staticTargets) != 0 || len(part.conflicts) != 0 || len(part.yieldConflicts) == 0 || part.withheld == 0 {
		t.Fatalf("a worker name reaching slot 0's generator must be dropped and reported: static=%v conflicts=%v reported=%v withheld=%d",
			part.staticTargets, part.conflicts, part.yieldConflicts, part.withheld)
	}
	if _, excluded := part.otherSlotAddresses["10.97.0.1:9090"]; !excluded {
		t.Fatalf("slot 0's generator must be on the worker's exclusion list: %v", part.otherSlotAddresses)
	}
	part0, err := srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("partition 0: %v", err)
	}
	if !slices.Contains(part0.staticTargets, "10.97.0.1:9090") || !slices.Contains(part0.otherSlotOwners["10.97.0.1:9090"], 1) {
		t.Fatalf("slot 0 must keep its generator and count the worker as an owner: static=%v owners=%v", part0.staticTargets, part0.otherSlotOwners["10.97.0.1:9090"])
	}

	// The name now resolves to slot 2's generator: the worker's bind fails.
	resolver.hosts["gen-late.gen.svc"] = []string{"10.97.0.2"}
	srv.generatorNames.mu.Lock()
	delete(srv.generatorNames.entries, "gen-late.gen.svc")
	srv.generatorNames.mu.Unlock()
	part, err = srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1 after the name moves: %v", err)
	}
	if len(part.conflicts) == 0 {
		t.Fatalf("a worker name reaching another worker's generator must fail the bind: conflicts=%v reported=%v", part.conflicts, part.yieldConflicts)
	}
}

// TestSO56FallbackOnlyNameIsStillRefusedOnSave (review MEDIUM): a name only
// the system-resolver fallback answered resolves for dialing, so the controller
// would use it at once on a possibly partial answer: every save path still
// refuses it with 409. A name no resolver answers is saved with a warning.
func TestSO56FallbackOnlyNameIsStillRefusedOnSave(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &strictFallbackResolver{
		strict: func(_ context.Context, host string) ([]string, error) {
			return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
		},
		lenient: func(_ context.Context, host string) ([]string, error) {
			if strings.HasPrefix(host, "gen-partial") {
				return []string{"10.94.0.1"}, nil
			}
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true, IsTemporary: true}
		},
	}
	expectRefused := func(label string, code int, body map[string]any, name string) {
		t.Helper()
		refusal, _ := body["error"].(string)
		if code != http.StatusConflict || !strings.Contains(refusal, name) || !strings.Contains(refusal, "only the system resolver answered") {
			t.Fatalf("%s with a fallback-only name = %d %v, want 409 naming %s", label, code, body, name)
		}
	}
	code, body := callSaveHandler(t, srv.handleCreateFleetPool, http.MethodPost, "/api/v1/fleet/pools", "",
		`{"name":"so56-partial","cloud_provider":"static","execution_slot":0,"members":[{"generator_id":"g-partial","target":"gen-partial.gen.svc:9090"}]}`)
	expectRefused("pool create", code, body, "gen-partial.gen.svc:9090")
	code, body = callSaveHandler(t, srv.handleCreateExecutionTarget, http.MethodPost, "/api/v1/system/execution-targets", "",
		`{"id":"so56-partial-et","name":"so56-partial-et","kind":"static","static":{"targets":["gen-partial-2.gen.svc:9090"]}}`)
	expectRefused("execution target create", code, body, "gen-partial-2.gen.svc:9090")

	// A name no resolver answers is saved with a warning; a pool update and a
	// generator joining that pool by a fallback-only name are refused.
	code, body = callSaveHandler(t, srv.handleCreateFleetPool, http.MethodPost, "/api/v1/fleet/pools", "",
		`{"name":"so56-failed","cloud_provider":"static","execution_slot":0,"members":[{"generator_id":"g-failed","target":"gen-failed.gen.svc:9090"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("pool create with a name no resolver answers = %d %v, want 201", code, body)
	}
	expectOneWarningNaming(t, "pool create", body, []string{"gen-failed.gen.svc:9090"}, nil)
	poolID, _ := body["id"].(string)
	code, body = callSaveHandler(t, srv.handleUpdateFleetPool, http.MethodPut, "/api/v1/fleet/pools/"+poolID, poolID,
		`{"name":"so56-failed","cloud_provider":"static","members":[{"generator_id":"g-failed","target":"gen-failed.gen.svc:9090"},{"generator_id":"g-partial-3","target":"gen-partial-3.gen.svc:9090"}]}`)
	expectRefused("pool update", code, body, "gen-partial-3.gen.svc:9090")
	code, body = callSaveHandler(t, srv.handlePatchGeneratorMetadata, http.MethodPatch, "/api/v1/fleet/generators/gen-so56-partial", "gen-so56-partial",
		`{"target":"gen-partial-4.gen.svc:9090","fleet_pool_id":"`+poolID+`"}`)
	expectRefused("generator metadata patch", code, body, "gen-partial-4.gen.svc:9090")
}

// TestSO56SavedMemberMetadataTargetIsNotWarnedAgain (review LOW 1): a pool
// member listed by generator id brings its generator metadata target into
// the save's names; once saved, it is part of the pool's names, so a later
// edit of the pool, or of the generator's other metadata, does not warn again.
func TestSO56SavedMemberMetadataTargetIsNotWarnedAgain(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = unverifiedNameResolver()
	target := "gen-flaky.gen.svc:9090"
	if _, err := st.PatchGeneratorMetadata("g-so56-meta", storage.GeneratorMetadataPatch{Target: &target}); err != nil {
		t.Fatalf("seed generator metadata: %v", err)
	}
	members := `"members":[{"generator_id":"g-so56-meta","target":"10.98.2.1:9090"}]`
	code, body := callSaveHandler(t, srv.handleCreateFleetPool, http.MethodPost, "/api/v1/fleet/pools", "",
		`{"name":"so56-meta","cloud_provider":"static","execution_slot":0,`+members+`}`)
	if code != http.StatusCreated {
		t.Fatalf("pool create = %d %v, want 201", code, body)
	}
	expectOneWarningNaming(t, "pool create with a member's unresolvable metadata target", body, []string{target}, []string{"10.98.2.1"})
	poolID, _ := body["id"].(string)
	code, body = callSaveHandler(t, srv.handleUpdateFleetPool, http.MethodPut, "/api/v1/fleet/pools/"+poolID, poolID,
		`{"name":"so56-meta-renamed","cloud_provider":"static",`+members+`}`)
	if code != http.StatusOK {
		t.Fatalf("pool rename = %d %v, want 200", code, body)
	}
	expectNoWarningsField(t, "pool rename", body)
	code, body = callSaveHandler(t, srv.handlePatchGeneratorMetadata, http.MethodPatch, "/api/v1/fleet/generators/g-so56-meta", "g-so56-meta",
		`{"region":"us-east"}`)
	if code != http.StatusOK {
		t.Fatalf("generator metadata patch of the region = %d %v, want 200", code, body)
	}
	expectNoWarningsField(t, "generator metadata patch of the region", body)
}

// TestSO56DisabledExecutionTargetEditIsNotWarnedAgain (review LOW 2): a
// disabled static execution target's saved names are its own when it is
// edited, so a rename does not warn again.
func TestSO56DisabledExecutionTargetEditIsNotWarnedAgain(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = unverifiedNameResolver()
	code, body := callSaveHandler(t, srv.handleCreateExecutionTarget, http.MethodPost, "/api/v1/system/execution-targets", "",
		`{"id":"so56-off","name":"so56-off","kind":"static","status":"disabled","static":{"targets":["gen-flaky-3.gen.svc:9090"]}}`)
	if code != http.StatusCreated {
		t.Fatalf("disabled execution target create = %d %v, want 201", code, body)
	}
	expectOneWarningNaming(t, "disabled execution target create", body, []string{"gen-flaky-3.gen.svc:9090"}, nil)
	stored, err := st.GetExecutionTarget("so56-off")
	if err != nil {
		t.Fatalf("load execution target: %v", err)
	}
	update, err := json.Marshal(map[string]any{
		"name": "so56-off-renamed", "kind": "static", "status": "disabled", "updated_at": stored.UpdatedAt.Format(time.RFC3339Nano),
		"static": map[string]any{"targets": []string{"gen-flaky-3.gen.svc:9090"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	code, body = callSaveHandler(t, srv.handleUpdateExecutionTarget, http.MethodPut, "/api/v1/system/execution-targets/so56-off", "so56-off", string(update))
	if code != http.StatusOK {
		t.Fatalf("disabled execution target rename = %d %v, want 200", code, body)
	}
	expectNoWarningsField(t, "disabled execution target rename", body)
}

// TestSO56EnablingDisabledExecutionTargetChecksItsNamesAgain (review round 2
// MEDIUM): a disabled static target's stored names are already saved only
// while it stays disabled. Enabling it puts them into use (the slot binds and
// dials them), so they are checked as new: a name only the system-resolver
// fallback answers is refused with 409, one no resolver answers is saved
// with a warning.
func TestSO56EnablingDisabledExecutionTargetChecksItsNamesAgain(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	// Saved while DNS answered: stored directly, as the earlier save left it.
	if err := st.CreateExecutionTarget(&storage.ExecutionTarget{ID: "so56-reenable", Name: "so56-reenable", Kind: "static", Status: "disabled",
		Static: &storage.StaticExecutionTargetSpec{Targets: []string{"gen-failed-r.gen.svc:9090", "gen-partial-r.gen.svc:9090"}}}); err != nil {
		t.Fatalf("seed disabled execution target: %v", err)
	}
	// DNS degrades: strict lookups fail; the system resolver answers only
	// gen-partial-*.
	srv.generatorDiscovery.resolver = &strictFallbackResolver{
		strict: func(_ context.Context, host string) ([]string, error) {
			return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
		},
		lenient: func(_ context.Context, host string) ([]string, error) {
			if strings.HasPrefix(host, "gen-partial") {
				return []string{"10.94.1.1"}, nil
			}
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true, IsTemporary: true}
		},
	}
	put := func(status string, targets ...string) (int, map[string]any) {
		t.Helper()
		stored, err := st.GetExecutionTarget("so56-reenable")
		if err != nil {
			t.Fatalf("load execution target: %v", err)
		}
		body, err := json.Marshal(map[string]any{
			"name": "so56-reenable", "kind": "static", "status": status, "updated_at": stored.UpdatedAt.Format(time.RFC3339Nano),
			"static": map[string]any{"targets": targets},
		})
		if err != nil {
			t.Fatal(err)
		}
		return callSaveHandler(t, srv.handleUpdateExecutionTarget, http.MethodPut, "/api/v1/system/execution-targets/so56-reenable", "so56-reenable", string(body))
	}

	// Kept disabled: its names stay as saved, neither refused nor reported.
	code, body := put("disabled", "gen-failed-r.gen.svc:9090", "gen-partial-r.gen.svc:9090")
	if code != http.StatusOK {
		t.Fatalf("edit keeping the target disabled = %d %v, want 200", code, body)
	}
	expectNoWarningsField(t, "edit keeping the target disabled", body)

	// Enabled with the fallback-only name: refused, and nothing is stored.
	code, body = put("active", "gen-failed-r.gen.svc:9090", "gen-partial-r.gen.svc:9090")
	if refusal, _ := body["error"].(string); code != http.StatusConflict || !strings.Contains(refusal, "gen-partial-r.gen.svc:9090") || !strings.Contains(refusal, "only the system resolver answered") {
		t.Fatalf("enabling with a fallback-only name = %d %v, want 409 naming it", code, body)
	}
	if stored, err := st.GetExecutionTarget("so56-reenable"); err != nil || stored.Status != "disabled" {
		t.Fatalf("after the refusal the target = %+v, %v; want it still disabled", stored, err)
	}

	// Enabled with only the name no resolver answers: saved with a warning.
	code, body = put("active", "gen-failed-r.gen.svc:9090")
	if code != http.StatusOK {
		t.Fatalf("enabling with a name no resolver answers = %d %v, want 200", code, body)
	}
	expectOneWarningNaming(t, "enabling with a name no resolver answers", body, []string{"gen-failed-r.gen.svc:9090"}, []string{"gen-partial-r"})
}
