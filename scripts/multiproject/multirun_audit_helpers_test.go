//go:build multirun_audit

package multiproject

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const auditTargetSecretName = "target_load_token"

var auditTerminalStatuses = map[string]bool{
	"COMPLETE":  true,
	"COMPLETED": true,
	"FAILED":    true,
	"ABORTED":   true,
	"STOPPED":   true,
	"CANCELLED": true,
}

func auditShardTargets(run testRun) []string {
	set := map[string]bool{}
	for _, shard := range run.GeneratorShards {
		if shard.Target != "" {
			set[shard.Target] = true
		}
	}
	out := make([]string, 0, len(set))
	for target := range set {
		out = append(out, target)
	}
	sort.Strings(out)
	return out
}

type auditConfig struct {
	suite          suiteConfig
	ComposeProject string
	MetricsURLs    []string
	PGPassword     string
	RedisPassword  string
	WorkDir        string
	EvidenceRoot   string
	Reps           int
}

func loadAuditConfig(t *testing.T) auditConfig {
	t.Helper()
	sc := loadSuiteConfig(t)
	env := func(k string) string { return strings.TrimSpace(os.Getenv(k)) }
	evRoot := env("APEXLOAD_AUDIT_EVIDENCE_DIR")
	if evRoot == "" {
		evRoot = filepath.Join("..", "..", "docs", "qa", "multirun-audit", "evidence")
	}
	var metricsURLs []string
	for _, raw := range strings.Split(env("APEXLOAD_AUDIT_METRICS_URLS"), ",") {
		if u := strings.TrimSpace(raw); u != "" {
			metricsURLs = append(metricsURLs, u)
		}
	}
	reps := 3
	if raw := env("APEXLOAD_AUDIT_REPS"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 10 {
			reps = v
		}
	}
	return auditConfig{
		suite:          sc,
		ComposeProject: env("APEXLOAD_AUDIT_COMPOSE_PROJECT"),
		MetricsURLs:    metricsURLs,
		PGPassword:     env("APEXLOAD_AUDIT_POSTGRES_PASSWORD"),
		RedisPassword:  env("APEXLOAD_AUDIT_REDIS_PASSWORD"),
		WorkDir:        env("APEXLOAD_AUDIT_WORK_DIR"),
		EvidenceRoot:   evRoot,
		Reps:           reps,
	}
}

type auditUser struct {
	Subject string
	Role    string
	Client  *apiClient
}

type auditApp struct {
	ID        string
	Name      string
	ReleaseID string
}

type auditProject struct {
	Index     int
	Name      string
	ID        string
	Apps      []auditApp
	Viewer    *auditUser
	Editor    *auditUser
	Admin     *auditUser
	ScriptIDs map[string]string // script key -> id
}

type auditTenantEnv struct {
	PrimaryDomainID string
	PrimaryCatID    string
	ForeignDomainID string
	ForeignCatID    string
	Projects        []*auditProject
	DomainViewer    *auditUser
	DualUser        *auditUser
}

type extendedTargetSnapshot struct {
	SchemaVersion              int               `json:"schema_version"`
	RunID                      string            `json:"run_id"`
	TestID                     string            `json:"test_id"`
	TargetInstanceID           string            `json:"target_instance_id"`
	StartedAt                  float64           `json:"started_at_unix"`
	ObservedAt                 float64           `json:"observed_at_unix"`
	TargetRequests             uint64            `json:"target_requests"`
	FirstRequestAt             float64           `json:"first_request_unix,omitempty"`
	LastRequestAt              float64           `json:"last_request_unix,omitempty"`
	AbortedRequests            uint64            `json:"aborted_requests,omitempty"`
	PerSecondRequests          map[string]uint64 `json:"per_second_requests,omitempty"`
	ServiceTime                *serviceTimeStats `json:"service_time,omitempty"`
	PerGenerationRequests      map[string]uint64 `json:"per_generation_requests,omitempty"`
	HighestGeneration          uint64            `json:"highest_generation,omitempty"`
	DuplicateGenerationOverlap uint64            `json:"duplicate_generation_overlap,omitempty"`
}

type serviceTimeStats struct {
	Count  uint64  `json:"count"`
	MinMS  float64 `json:"min_ms"`
	MaxMS  float64 `json:"max_ms"`
	MeanMS float64 `json:"mean_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	P99MS  float64 `json:"p99_ms"`
}

func fetchTargetSnapshot(ctx context.Context, obs *targetObserver, testID string) (extendedTargetSnapshot, error) {
	var snap extendedTargetSnapshot
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, obs.base+"/snapshot", nil)
	if err != nil {
		return snap, err
	}
	req.Header.Set("Authorization", "Bearer "+obs.token)
	req.Header.Set("X-Apexload-Fault-Test", testID)
	resp, err := obs.http.Do(req)
	if err != nil {
		return snap, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return snap, err
	}
	if resp.StatusCode != http.StatusOK {
		return snap, fmt.Errorf("snapshot HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return snap, err
	}
	return snap, nil
}

type auditHarness struct {
	t      *testing.T
	ctx    context.Context
	cfg    auditConfig
	admin  *apiClient
	rep1   *apiClient
	rep2   *apiClient
	obs    *targetObserver
	env    *auditTenantEnv
	prefix string
}

func newAuditHarness(t *testing.T, ctx context.Context) *auditHarness {
	t.Helper()
	cfg := loadAuditConfig(t)
	adminID := apiKeyIdentity("admin", cfg.suite.AdminAPIKey)
	if cfg.suite.AdminAPIKey == "" {
		adminID = trustedHeaderIdentity("admin", cfg.suite.AdminSubject, cfg.suite.ProxySecret)
	}
	h := &auditHarness{
		t:      t,
		ctx:    ctx,
		cfg:    cfg,
		admin:  newAPIClient(cfg.suite.BaseURL, adminID),
		obs:    &targetObserver{base: cfg.suite.ObserverURL, token: cfg.suite.ObserverToken, runID: cfg.suite.TargetRunID, http: &http.Client{Timeout: 10 * time.Second}},
		prefix: cfg.suite.Prefix,
	}
	if len(cfg.suite.ControllerURLs) >= 2 {
		h.rep1 = newAPIClient(cfg.suite.ControllerURLs[0], adminID)
		h.rep2 = newAPIClient(cfg.suite.ControllerURLs[1], adminID)
	}
	return h
}

func (h *auditHarness) userClient(subject string) *apiClient {
	return newAPIClient(h.cfg.suite.BaseURL, trustedHeaderIdentity(subject, subject, h.cfg.suite.ProxySecret))
}

func (h *auditHarness) userClientOn(base, subject string) *apiClient {
	return newAPIClient(base, trustedHeaderIdentity(subject, subject, h.cfg.suite.ProxySecret))
}

func (h *auditHarness) preflightAndProvision() {
	h.t.Helper()
	// Ensure bootstrap admin grant + readiness
	if err := h.admin.get(h.ctx, "/api/v1/system/execution-readiness", nil); err != nil {
		h.t.Fatalf("execution-readiness: %v", err)
	}
	if err := h.admin.get(h.ctx, "/api/v1/auth/users?limit=1", nil); err != nil {
		h.t.Fatalf("admin auth check: %v", err)
	}
	h.setGlobalMaxConcurrentTests(32)
	h.provisionDomainTopology()
}

func (h *auditHarness) setGlobalMaxConcurrentTests(limit int) {
	h.t.Helper()
	var last error
	for attempt := 1; attempt <= 10; attempt++ {
		var settings map[string]any
		hdr, err := h.admin.do(h.ctx, http.MethodGet, "/api/v1/system/settings", nil, &settings)
		if err != nil {
			h.t.Fatalf("get system settings: %v", err)
		}
		general, _ := settings["general"].(map[string]any)
		if general == nil {
			h.t.Fatalf("system settings missing general section")
		}
		general["max_concurrent_tests"] = limit
		etag := hdr.Get("ETag")
		_, err = h.admin.doWithHeaders(h.ctx, http.MethodPut, "/api/v1/system/settings", http.Header{"If-Match": {etag}}, settings, nil)
		if err == nil {
			return
		}
		if statusOf(err) != http.StatusPreconditionFailed {
			h.t.Fatalf("put global max_concurrent_tests=%d: %v", limit, err)
		}
		last = err
		time.Sleep(time.Duration(attempt) * 250 * time.Millisecond)
	}
	h.t.Fatalf("put global max_concurrent_tests=%d failed: %v", limit, last)
}

func (h *auditHarness) provisionDomainTopology() {
	h.t.Helper()
	createDomain := func(name string) (string, string) {
		var resp struct {
			Domain struct {
				ID string `json:"id"`
			} `json:"domain"`
			DefaultCategory struct {
				ID string `json:"id"`
			} `json:"default_category"`
		}
		if err := h.admin.post(h.ctx, "/api/v1/domains", map[string]any{
			"name":        h.prefix + "-" + name,
			"description": "Multi-run concurrency audit domain",
		}, &resp); err != nil || resp.Domain.ID == "" {
			h.t.Fatalf("create domain %s: err=%v resp=%+v", name, err, resp)
		}
		return resp.Domain.ID, resp.DefaultCategory.ID
	}

	primID, primCat := createDomain("audit-domain-primary")
	forID, forCat := createDomain("audit-domain-foreign")
	env := &auditTenantEnv{
		PrimaryDomainID: primID,
		PrimaryCatID:    primCat,
		ForeignDomainID: forID,
		ForeignCatID:    forCat,
	}

	onboardUser := func(subject string, bindings []map[string]any) *auditUser {
		if err := h.admin.post(h.ctx, "/api/v1/auth/users/onboard", map[string]any{
			"subject":      subject,
			"display_name": subject,
			"email":        subject + "@audit.local",
			"bindings":     bindings,
		}, nil); err != nil {
			h.t.Fatalf("onboard user %s: %v", subject, err)
		}
		return &auditUser{Subject: subject, Client: h.userClient(subject)}
	}

	for i := 1; i <= 6; i++ {
		pname := fmt.Sprintf("%s-proj-%d", h.prefix, i)
		var pResp struct {
			ID string `json:"id"`
		}
		if err := h.admin.post(h.ctx, "/api/v1/projects", map[string]any{
			"name":        pname,
			"domain_id":   primID,
			"category_id": primCat,
			"settings": map[string]any{
				"max_concurrent_tests": 24,
			},
		}, &pResp); err != nil || pResp.ID == "" {
			h.t.Fatalf("create project %s: err=%v", pname, err)
		}
		proj := &auditProject{
			Index:     i,
			Name:      pname,
			ID:        pResp.ID,
			ScriptIDs: make(map[string]string),
		}
		for a := 1; a <= 2; a++ {
			aname := fmt.Sprintf("app-%d-%d", i, a)
			var aResp struct {
				ID string `json:"id"`
			}
			if err := h.admin.post(h.ctx, "/api/v1/applications", map[string]any{
				"name":       aname,
				"project_id": proj.ID,
			}, &aResp); err != nil || aResp.ID == "" {
				h.t.Fatalf("create app %s: err=%v", aname, err)
			}
			var rResp struct {
				ID                   string            `json:"id"`
				ApplicationReleaseID string            `json:"application_release_id"`
				MemberIDs            map[string]string `json:"member_ids"`
			}
			if err := h.admin.post(h.ctx, "/api/v1/applications/"+aResp.ID+"/releases", map[string]any{
				"name":       "v1",
				"project_id": proj.ID,
			}, &rResp); err != nil || (rResp.ID == "" && rResp.ApplicationReleaseID == "") {
				h.t.Fatalf("create release for app %s: err=%v", aname, err)
			}
			relID := firstNonEmpty(rResp.MemberIDs[aResp.ID], rResp.ApplicationReleaseID, rResp.ID)
			proj.Apps = append(proj.Apps, auditApp{ID: aResp.ID, Name: aname, ReleaseID: relID})
		}
		if err := h.admin.post(h.ctx, "/api/v1/projects/"+proj.ID+"/secrets", map[string]any{
			"secrets": []any{map[string]any{"name": auditTargetSecretName, "value": h.cfg.suite.TargetLoadToken}},
		}, nil); err != nil {
			h.t.Fatalf("create secret for %s: %v", pname, err)
		}

		proj.Viewer = onboardUser(fmt.Sprintf("%s-p%d-viewer", h.prefix, i), []map[string]any{
			{"scope_type": "project", "scope_id": proj.ID, "role": "viewer"},
		})
		proj.Viewer.Role = "viewer"
		proj.Editor = onboardUser(fmt.Sprintf("%s-p%d-editor", h.prefix, i), []map[string]any{
			{"scope_type": "project", "scope_id": proj.ID, "role": "editor"},
		})
		proj.Editor.Role = "editor"
		proj.Admin = onboardUser(fmt.Sprintf("%s-p%d-admin", h.prefix, i), []map[string]any{
			{"scope_type": "project", "scope_id": proj.ID, "role": "project_admin"},
		})
		proj.Admin.Role = "project_admin"

		env.Projects = append(env.Projects, proj)
	}

	env.DomainViewer = onboardUser(h.prefix+"-domain-viewer", []map[string]any{
		{"scope_type": "domain", "scope_id": primID, "role": "viewer"},
	})
	env.DomainViewer.Role = "domain_viewer"

	env.DualUser = onboardUser(h.prefix+"-dual-user", []map[string]any{
		{"scope_type": "project", "scope_id": env.Projects[0].ID, "role": "editor"},
		{"scope_type": "project", "scope_id": env.Projects[1].ID, "role": "viewer"},
	})
	env.DualUser.Role = "dual"

	h.env = env
}

func (h *auditHarness) createHTTPScript(proj *auditProject, key, name string, doc map[string]any) string {
	h.t.Helper()
	var resp struct {
		ID string `json:"id"`
	}
	if err := proj.Editor.Client.post(h.ctx, "/api/v1/scripts", map[string]any{
		"project_id": proj.ID,
		"script":     doc,
	}, &resp); err != nil || resp.ID == "" {
		h.t.Fatalf("create script %s in %s: %v", name, proj.Name, err)
	}
	proj.ScriptIDs[key] = resp.ID
	return resp.ID
}

func (h *auditHarness) closedScriptDoc(name string, intervalMS, delayMS int, extraHeaders map[string]any) map[string]any {
	headers := map[string]any{
		"Authorization":         "Bearer {{secret." + auditTargetSecretName + "}}",
		"X-Apexload-Fault-Run":  h.cfg.suite.TargetRunID,
		"X-Apexload-Fault-Test": "{{run.id}}",
	}
	if delayMS > 0 {
		headers["X-Apexload-Fault-Delay-MS"] = strconv.Itoa(delayMS)
	}
	for k, v := range extraHeaders {
		headers[k] = v
	}
	return map[string]any{
		"name":     name,
		"version":  "1.0.0",
		"protocol": "http",
		"config": map[string]any{
			"base_url": h.cfg.suite.TargetURL,
			"run_logic": map[string]any{
				"workload_model": "closed",
			},
			"pacing": map[string]any{
				"type":        "fixed_interval",
				"interval_ms": intervalMS,
			},
			"http": map[string]any{
				"connect_timeout_ms": 3000,
				"request_timeout_ms": 15000,
			},
		},
		"actions": []any{map[string]any{
			"type":    "http",
			"name":    "target-req",
			"method":  "GET",
			"target":  "/load",
			"headers": headers,
		}},
	}
}

func (h *auditHarness) openScriptDoc(name string, tps float64, delayMS int, maxInFlight int) map[string]any {
	headers := map[string]any{
		"Authorization":         "Bearer {{secret." + auditTargetSecretName + "}}",
		"X-Apexload-Fault-Run":  h.cfg.suite.TargetRunID,
		"X-Apexload-Fault-Test": "{{run.id}}",
	}
	if delayMS > 0 {
		headers["X-Apexload-Fault-Delay-MS"] = strconv.Itoa(delayMS)
	}
	if maxInFlight <= 0 {
		maxInFlight = 64
	}
	return map[string]any{
		"name":     name,
		"version":  "1.0.0",
		"protocol": "http",
		"config": map[string]any{
			"base_url": h.cfg.suite.TargetURL,
			"run_logic": map[string]any{
				"workload_model": "open",
				"max_in_flight":  maxInFlight,
			},
			"pacing": map[string]any{
				"type":            "tps",
				"tps":             tps,
				"arrival_process": "uniform",
			},
			"http": map[string]any{
				"connect_timeout_ms": 3000,
				"request_timeout_ms": 15000,
			},
		},
		"actions": []any{map[string]any{
			"type":    "http",
			"name":    "target-req",
			"method":  "GET",
			"target":  "/load",
			"headers": headers,
		}},
	}
}

type auditRun struct {
	ID            string
	Name          string
	Project       *auditProject
	AppID         string
	Client        *apiClient
	StartSentAt   time.Time
	RunningAt     time.Time
	StopSentAt    time.Time
	TerminalAt    time.Time
	FinalStatus   string
	Error         string
	PendingReason string
	Shards        []string
}

func (h *auditHarness) tryCreateRunWithPayload(proj *auditProject, client *apiClient, appIdx int, payload map[string]any) (*auditRun, error) {
	if client == nil {
		client = proj.Editor.Client
	}
	app := proj.Apps[appIdx%len(proj.Apps)]
	body := map[string]any{
		"project_id":     proj.ID,
		"application_id": app.ID,
		"release_id":     app.ReleaseID,
	}
	for k, v := range payload {
		body[k] = v
	}
	var created testRun
	if err := client.post(h.ctx, "/api/v1/tests", body, &created); err != nil {
		return nil, err
	}
	if created.ID == "" {
		return nil, fmt.Errorf("create run in %s returned empty id", proj.Name)
	}
	name, _ := body["name"].(string)
	return &auditRun{
		ID:      created.ID,
		Name:    name,
		Project: proj,
		AppID:   app.ID,
		Client:  client,
	}, nil
}

func (h *auditHarness) createRunWithPayload(proj *auditProject, client *apiClient, appIdx int, payload map[string]any) *auditRun {
	h.t.Helper()
	run, err := h.tryCreateRunWithPayload(proj, client, appIdx, payload)
	if err != nil {
		h.t.Fatalf("create run in %s: err=%v", proj.Name, err)
	}
	return run
}

func (h *auditHarness) startRun(r *auditRun) error {
	r.StartSentAt = time.Now()
	return r.Client.post(h.ctx, "/api/v1/tests/"+r.ID+"/start", map[string]any{}, nil)
}

func (h *auditHarness) getRunFrom(client *apiClient, id string) (testRun, error) {
	var tr testRun
	err := client.get(h.ctx, "/api/v1/tests/"+id, &tr)
	tr.Status = strings.ToUpper(tr.Status)
	return tr, err
}

func (h *auditHarness) waitRunning(r *auditRun, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tr, err := h.getRunFrom(h.admin, r.ID)
		if err == nil {
			r.PendingReason = tr.PendingReason
			if tr.Status == "RUNNING" {
				r.RunningAt = time.Now()
				r.Shards = auditShardTargets(tr)
				return nil
			}
			if auditTerminalStatuses[tr.Status] {
				r.FinalStatus = tr.Status
				r.Error = tr.Error
				return fmt.Errorf("%s ended %s (%s) before RUNNING", r.Name, tr.Status, tr.Error)
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("%s timed out waiting for RUNNING", r.Name)
}

func (h *auditHarness) waitTargetTraffic(r *auditRun, timeout time.Duration) error {
	return eventually(h.ctx, timeout, 250*time.Millisecond, func() (bool, error) {
		c, err := h.obs.count(h.ctx, r.ID)
		return c > 0, err
	})
}

func (h *auditHarness) stopRun(r *auditRun) error {
	r.StopSentAt = time.Now()
	return r.Client.post(h.ctx, "/api/v1/tests/"+r.ID+"/stop", map[string]any{}, nil)
}

func (h *auditHarness) waitTerminal(r *auditRun, timeout time.Duration) (testRun, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tr, err := h.getRunFrom(h.admin, r.ID)
		if err == nil && auditTerminalStatuses[tr.Status] {
			r.TerminalAt = time.Now()
			r.FinalStatus = tr.Status
			r.Error = tr.Error
			r.Shards = auditShardTargets(tr)
			return tr, nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return testRun{}, fmt.Errorf("%s did not reach terminal within %s", r.Name, timeout)
}

func (h *auditHarness) waitReport(r *auditRun, timeout time.Duration) (map[string]any, time.Duration, error) {
	started := time.Now()
	var report map[string]any
	err := eventually(h.ctx, timeout, 500*time.Millisecond, func() (bool, error) {
		report = nil
		if err := r.Client.get(h.ctx, "/api/v1/tests/"+r.ID+"/archive/report", &report); err != nil {
			return false, err
		}
		return report != nil, nil
	})
	return report, time.Since(started), err
}

func (h *auditHarness) quiesceAll(runs ...*auditRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, r := range runs {
		if r == nil {
			continue
		}
		var tr testRun
		if err := h.admin.get(ctx, "/api/v1/tests/"+r.ID, &tr); err != nil {
			continue
		}
		st := strings.ToUpper(tr.Status)
		if auditTerminalStatuses[st] {
			continue
		}
		if reservingStatuses[st] {
			_ = h.admin.post(ctx, "/api/v1/tests/"+r.ID+"/stop", map[string]any{}, nil)
		} else {
			_ = h.admin.post(ctx, "/api/v1/tests/"+r.ID+"/abort", map[string]any{}, nil)
		}
	}
	for _, r := range runs {
		if r == nil {
			continue
		}
		_ = eventually(ctx, 90*time.Second, 500*time.Millisecond, func() (bool, error) {
			var tr testRun
			if err := h.admin.get(ctx, "/api/v1/tests/"+r.ID, &tr); err != nil {
				return false, err
			}
			return auditTerminalStatuses[strings.ToUpper(tr.Status)], nil
		})
	}
}

func (h *auditHarness) startTogether(runs ...*auditRun) []error {
	gate := make(chan struct{})
	errs := make([]error, len(runs))
	var wg sync.WaitGroup
	for i, r := range runs {
		wg.Add(1)
		go func(idx int, run *auditRun) {
			defer wg.Done()
			<-gate
			errs[idx] = h.startRun(run)
		}(i, r)
	}
	close(gate)
	wg.Wait()
	return errs
}

// --- Generator Discovery & Pool Helpers ------------------------------------

type discoveredGenerator struct {
	GeneratorID string `json:"generator_id"`
	Target      string `json:"target"`
}

func (h *auditHarness) discoverGenerators() []discoveredGenerator {
	h.t.Helper()
	var inv struct {
		Generators []discoveredGenerator `json:"generators"`
	}
	if err := h.admin.get(h.ctx, "/api/v1/system/inventory", &inv); err != nil {
		h.t.Fatalf("system inventory: %v", err)
	}
	sort.Slice(inv.Generators, func(i, j int) bool {
		return inv.Generators[i].GeneratorID < inv.Generators[j].GeneratorID
	})
	return inv.Generators
}

func (h *auditHarness) deleteAllFleetPools() {
	h.t.Helper()
	var resp struct {
		FleetPools []struct {
			ID string `json:"id"`
		} `json:"fleet_pools"`
	}
	if err := h.admin.get(h.ctx, "/api/v1/fleet/pools?limit=100", &resp); err != nil {
		return
	}
	for _, p := range resp.FleetPools {
		_, _ = h.admin.do(h.ctx, http.MethodDelete, "/api/v1/fleet/pools/"+p.ID, nil, nil)
	}
}

func (h *auditHarness) createFleetPool(name, domainID string, gens []discoveredGenerator) string {
	h.t.Helper()
	var members []map[string]any
	for _, g := range gens {
		members = append(members, map[string]any{
			"generator_id": g.GeneratorID,
			"target":       g.Target,
			"status":       "ready",
		})
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := h.admin.post(h.ctx, "/api/v1/fleet/pools", map[string]any{
		"name":           h.prefix + "-" + name,
		"cloud_provider": "kubernetes",
		"domain_id":      domainID,
		"status":         "active",
		"members":        members,
	}, &resp); err != nil || resp.ID == "" {
		h.t.Fatalf("create fleet pool %s: err=%v", name, err)
	}
	return resp.ID
}

// --- Sampler Process & Evidence Helpers ------------------------------------

type samplerProc struct {
	cmd         *exec.Cmd
	rawDir      string
	testIDsFile string
	verdictFile string
	timeline    string
}

func (h *auditHarness) startSampler(repDir string, watchedIDs []string, extraArgs ...string) *samplerProc {
	h.t.Helper()
	rawDir := filepath.Join(repDir, "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	idsPath := filepath.Join(rawDir, "test_ids.json")
	writeJSONFile(idsPath, watchedIDs)
	timelinePath := filepath.Join(rawDir, "timeline.jsonl")
	verdictPath := filepath.Join(rawDir, "env_verdict.json")

	ctrlArg := ""
	if len(h.cfg.suite.ControllerURLs) >= 2 {
		ctrlArg = fmt.Sprintf("controller-1=%s,controller-2=%s", h.cfg.suite.ControllerURLs[0], h.cfg.suite.ControllerURLs[1])
	}
	metArg := ""
	if len(h.cfg.MetricsURLs) >= 2 {
		metArg = fmt.Sprintf("controller-1=%s,controller-2=%s", h.cfg.MetricsURLs[0], h.cfg.MetricsURLs[1])
	}
	scriptPath := filepath.Join(".", "audit_sampler.py")
	if _, err := os.Stat(scriptPath); err != nil {
		scriptPath = filepath.Join("scripts", "multiproject", "audit_sampler.py")
	}
	argv := []string{
		scriptPath,
		"--project=" + h.cfg.ComposeProject,
		"--out=" + timelinePath,
		"--verdict-out=" + verdictPath,
		"--controllers=" + ctrlArg,
		"--metrics=" + metArg,
		"--target-url=" + h.cfg.suite.ObserverURL,
		"--target-observer-token=" + h.cfg.suite.ObserverToken,
		"--proxy-secret=" + h.cfg.suite.ProxySecret,
		"--admin-subject=" + h.cfg.suite.AdminSubject,
		"--pg-password=" + h.cfg.PGPassword,
		"--redis-password=" + h.cfg.RedisPassword,
		"--test-ids-file=" + idsPath,
	}
	argv = append(argv, extraArgs...)
	cmd := exec.Command("python3", argv...)
	cmd.Stdout = io.Discard
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		h.t.Fatalf("start audit_sampler.py: %v", err)
	}
	return &samplerProc{
		cmd:         cmd,
		rawDir:      rawDir,
		testIDsFile: idsPath,
		verdictFile: verdictPath,
		timeline:    timelinePath,
	}
}

func (s *samplerProc) setWatched(ids []string) {
	writeJSONFile(s.testIDsFile, ids)
}

func (s *samplerProc) stop() (map[string]any, map[string]any) {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return nil, nil
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	_ = s.cmd.Wait()
	var envVerdict map[string]any
	if raw, err := os.ReadFile(s.verdictFile); err == nil {
		_ = json.Unmarshal(raw, &envVerdict)
	}
	summary := summarizeTimeline(s.timeline)
	return envVerdict, summary
}

func summarizeTimeline(path string) map[string]any {
	f, err := os.Open(path)
	if err != nil {
		return map[string]any{}
	}
	defer f.Close()

	var lockWaitsMax, pgConnsMax int
	var lockWaitsTicks int
	var leaderCPUs, c1CPUs, c2CPUs, totalCPUs []float64
	var xactPrev *float64
	var tsPrev float64
	var xactRates []float64
	var redisOpsMax float64
	var hubBroadcastDropsMax, hubClientDropsMax, subBatchDropsMax float64
	var testCountMax, wsClientsMax, transportLagMaxMS, fanoutLagMaxMS float64
	var leaderMemMaxMiB float64

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 4<<20)
	for scanner.Scan() {
		var row map[string]any
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			continue
		}
		tval, _ := row["t"].(float64)
		if stats, ok := row["stats"].(map[string]any); ok {
			if tc, ok := stats["total_cpu_pct"].(float64); ok {
				totalCPUs = append(totalCPUs, tc)
			}
			if svcs, ok := stats["services"].(map[string]any); ok {
				if c1, ok := svcs["controller-1"].(map[string]any); ok {
					if v, ok := c1["cpu_pct"].(float64); ok {
						c1CPUs = append(c1CPUs, v)
					}
				}
				if c2, ok := svcs["controller-2"].(map[string]any); ok {
					if v, ok := c2["cpu_pct"].(float64); ok {
						c2CPUs = append(c2CPUs, v)
					}
				}
			}
		}
		// Identify leader controller CPU/metrics dynamically
		leaderSvc := ""
		if ctrls, ok := row["controllers"].(map[string]any); ok {
			for name, rawC := range ctrls {
				if cm, ok := rawC.(map[string]any); ok {
					if ex, _ := cm["execution"].(float64); ex == 200 {
						leaderSvc = name
					}
				}
			}
		}
		if leaderSvc != "" {
			if stats, ok := row["stats"].(map[string]any); ok {
				if svcs, ok := stats["services"].(map[string]any); ok {
					if lc, ok := svcs[leaderSvc].(map[string]any); ok {
						if v, ok := lc["cpu_pct"].(float64); ok {
							leaderCPUs = append(leaderCPUs, v)
						}
						if mb, ok := lc["mem_bytes"].(float64); ok && mb/(1024*1024) > leaderMemMaxMiB {
							leaderMemMaxMiB = mb / (1024 * 1024)
						}
					}
				}
			}
		}
		if pg, ok := row["postgres"].(map[string]any); ok {
			if act, ok := pg["activity"].(map[string]any); ok {
				if lw, ok := act["lock_waits"].(float64); ok {
					if int(lw) > lockWaitsMax {
						lockWaitsMax = int(lw)
					}
					if lw > 0 {
						lockWaitsTicks++
					}
				}
				if tot, ok := act["total"].(float64); ok && int(tot) > pgConnsMax {
					pgConnsMax = int(tot)
				}
			}
			if db, ok := pg["db"].(map[string]any); ok {
				if xc, ok := db["xact_commit"].(float64); ok {
					if xactPrev != nil && tval > tsPrev {
						rate := (xc - *xactPrev) / (tval - tsPrev)
						if rate >= 0 {
							xactRates = append(xactRates, rate)
						}
					}
					v := xc
					xactPrev = &v
					tsPrev = tval
				}
			}
		}
		if red, ok := row["redis"].(map[string]any); ok {
			if ops, ok := red["instantaneous_ops_per_sec"].(float64); ok && ops > redisOpsMax {
				redisOpsMax = ops
			}
		}
		if mets, ok := row["metrics"].(map[string]any); ok {
			for _, rawM := range mets {
				mm, _ := rawM.(map[string]any)
				for k, v := range mm {
					vf, _ := v.(float64)
					if k == "apexload_test_count" && vf > testCountMax {
						testCountMax = vf
					}
					if k == "apexload_websocket_clients" && vf > wsClientsMax {
						wsClientsMax = vf
					}
					if strings.HasPrefix(k, "apexload_websocket_dropped_events_total") && vf > hubBroadcastDropsMax {
						hubBroadcastDropsMax = vf
					}
					if strings.HasPrefix(k, "apexload_websocket_dropped_messages_total") && vf > hubClientDropsMax {
						hubClientDropsMax = vf
					}
					if strings.HasPrefix(k, "apexload_telemetry_dropped_subscriber_batches_total") && vf > subBatchDropsMax {
						subBatchDropsMax = vf
					}
					if strings.HasPrefix(k, "apexload_telemetry_transport_lag_ms") && vf > transportLagMaxMS {
						transportLagMaxMS = vf
					}
					if strings.HasPrefix(k, "apexload_telemetry_controller_fanout_lag_ms") && vf > fanoutLagMaxMS {
						fanoutLagMaxMS = vf
					}
				}
			}
		}
	}
	return map[string]any{
		"leader_cpu_p50_pct":        pctFloat(leaderCPUs, 0.50),
		"leader_cpu_p95_pct":        pctFloat(leaderCPUs, 0.95),
		"leader_cpu_max_pct":        pctFloat(leaderCPUs, 1.00),
		"controller1_cpu_p50_pct":   pctFloat(c1CPUs, 0.50),
		"controller2_cpu_p50_pct":   pctFloat(c2CPUs, 0.50),
		"total_cpu_p95_pct":         pctFloat(totalCPUs, 0.95),
		"total_cpu_max_pct":         pctFloat(totalCPUs, 1.00),
		"leader_mem_max_mib":        math.Round(leaderMemMaxMiB*100) / 100,
		"pg_lock_waits_max":         lockWaitsMax,
		"pg_lock_waits_ticks":       lockWaitsTicks,
		"pg_conns_max":              pgConnsMax,
		"pg_xact_rate_p50":          pctFloat(xactRates, 0.50),
		"pg_xact_rate_max":          pctFloat(xactRates, 1.00),
		"redis_ops_max":             redisOpsMax,
		"prom_test_count_max":       testCountMax,
		"prom_ws_clients_max":       wsClientsMax,
		"prom_hub_bcast_drops":      hubBroadcastDropsMax,
		"prom_hub_client_drops":     hubClientDropsMax,
		"prom_sub_batch_drops":      subBatchDropsMax,
		"prom_transport_lag_max_ms": transportLagMaxMS,
		"prom_fanout_lag_max_ms":    fanoutLagMaxMS,
	}
}

func pctFloat(vals []float64, q float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	idx := int(math.Round(q * float64(len(cp)-1)))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return math.Round(cp[idx]*100) / 100
}

func writeJSONFile(path string, v any) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	raw, _ := json.MarshalIndent(v, "", "  ")
	_ = os.WriteFile(path, append(raw, '\n'), 0o644)
}

type runFidelity struct {
	TestID                  string            `json:"test_id"`
	Name                    string            `json:"name"`
	ProjectID               string            `json:"project_id"`
	FinalStatus             string            `json:"final_status"`
	Error                   string            `json:"error,omitempty"`
	Generators              []string          `json:"generators,omitempty"`
	TargetRequests          uint64            `json:"target_requests"`
	TargetAborted           uint64            `json:"target_aborted"`
	TargetServiceTime       *serviceTimeStats `json:"target_service_time,omitempty"`
	TargetInteriorRPS       float64           `json:"target_interior_rps"`
	ArchiveTransactions     int64             `json:"archive_transactions"`
	ArchiveErrors           int64             `json:"archive_errors"`
	LiveTransactions        int64             `json:"live_transactions"`
	CountDelta              int64             `json:"count_delta"`
	CountDeltaPct           float64           `json:"count_delta_pct"`
	CountFlagged            bool              `json:"count_flagged"`
	ReportP50MS             float64           `json:"report_p50_ms"`
	ReportP95MS             float64           `json:"report_p95_ms"`
	ReportP99MS             float64           `json:"report_p99_ms"`
	ReportAvgMS             float64           `json:"report_avg_ms"`
	RateGapPct              float64           `json:"rate_gap_pct"`
	RateFlagged             bool              `json:"rate_flagged"`
	LeaderHistoryCount      int               `json:"leader_history_count"`
	FollowerHistoryCount    int               `json:"follower_history_count"`
	HistoryMissingSeconds   int               `json:"history_missing_seconds"`
	HistoryDuplicateSeconds int               `json:"history_duplicate_seconds"`
	HistoryGapMaxS          float64           `json:"history_gap_max_s"`
	FollowerLiveRequests    int64             `json:"follower_live_requests"`
	FollowerFrozen          bool              `json:"follower_frozen"`
	StartToRunningS         float64           `json:"start_to_running_s"`
	StartToFirstReqS        float64           `json:"start_to_first_req_s"`
	StopToLastReqS          float64           `json:"stop_to_last_req_s"`
	ReportReadyWaitS        float64           `json:"report_ready_wait_s"`
	TelemetryStatus         string            `json:"telemetry_status,omitempty"`
	DroppedResults          int64             `json:"dropped_results,omitempty"`
	WSDroppedMessages       int64             `json:"ws_dropped_messages,omitempty"`
	WSDroppedEvents         int64             `json:"ws_dropped_events,omitempty"`
	ValidityStatus          string            `json:"validity_status,omitempty"`
	ValidityReasons         []string          `json:"validity_reasons,omitempty"`
}

func (h *auditHarness) evaluateRunFidelity(r *auditRun, expectedRPS float64, report map[string]any, reportWait time.Duration) runFidelity {
	f := runFidelity{
		TestID:           r.ID,
		Name:             r.Name,
		ProjectID:        r.Project.ID,
		FinalStatus:      r.FinalStatus,
		Error:            r.Error,
		Generators:       r.Shards,
		ReportReadyWaitS: math.Round(reportWait.Seconds()*1000) / 1000,
	}
	if !r.RunningAt.IsZero() && !r.StartSentAt.IsZero() {
		f.StartToRunningS = math.Round(r.RunningAt.Sub(r.StartSentAt).Seconds()*1000) / 1000
	}
	snap, err := fetchTargetSnapshot(h.ctx, h.obs, r.ID)
	if err == nil {
		f.TargetRequests = snap.TargetRequests
		f.TargetAborted = snap.AbortedRequests
		f.TargetServiceTime = snap.ServiceTime
		if snap.FirstRequestAt > 0 && !r.StartSentAt.IsZero() {
			f.StartToFirstReqS = math.Round((snap.FirstRequestAt-float64(r.StartSentAt.UnixNano())/1e9)*1000) / 1000
		}
		if snap.LastRequestAt > 0 && !r.StopSentAt.IsZero() {
			f.StopToLastReqS = math.Round((snap.LastRequestAt-float64(r.StopSentAt.UnixNano())/1e9)*1000) / 1000
		}
		f.TargetInteriorRPS = interiorRPS(snap.PerSecondRequests)
		if expectedRPS > 0 {
			f.RateGapPct = math.Round(((f.TargetInteriorRPS-expectedRPS)/expectedRPS)*10000) / 100
			if math.Abs(f.RateGapPct) > 2.0 {
				f.RateFlagged = true
			}
		}
	}
	if report != nil {
		if pops, ok := report["metric_populations"].(map[string]any); ok {
			if act, ok := pops["action"].(map[string]any); ok {
				f.ArchiveTransactions = int64(asFloat(act["transactions"]))
				f.ArchiveErrors = int64(asFloat(act["errors"]))
				f.ReportP50MS = asFloat(act["p50_ms"])
				f.ReportP95MS = asFloat(act["p95_ms"])
				f.ReportP99MS = asFloat(act["p99_ms"])
				f.ReportAvgMS = asFloat(act["avg_response_ms"])
			}
		}
		if ov, ok := report["overview"].(map[string]any); ok {
			if f.ArchiveTransactions == 0 {
				f.ArchiveTransactions = int64(asFloat(ov["transactions"]))
				f.ArchiveErrors = int64(asFloat(ov["errors"]))
			}
			if f.ReportP50MS == 0 {
				f.ReportP50MS = asFloat(ov["p50_ms"])
			}
			if f.ReportP95MS == 0 {
				f.ReportP95MS = asFloat(ov["p95_ms"])
			}
			if f.ReportP99MS == 0 {
				f.ReportP99MS = asFloat(ov["p99_ms"])
			}
			if f.ReportAvgMS == 0 {
				f.ReportAvgMS = asFloat(ov["avg_response_ms"])
			}
			if tel, ok := ov["telemetry"].(map[string]any); ok {
				f.TelemetryStatus, _ = tel["status"].(string)
				f.DroppedResults = int64(asFloat(tel["dropped_results"]))
				f.WSDroppedMessages = int64(asFloat(tel["websocket_dropped_messages"]))
				f.WSDroppedEvents = int64(asFloat(tel["websocket_dropped_events"]))
			}
		}
	}

	// Read RCA validity verdict if available
	var rcaResp map[string]any
	if err := r.Client.get(h.ctx, "/api/v1/tests/"+r.ID+"/archive/root-cause", &rcaResp); err == nil && rcaResp != nil {
		if v, ok := rcaResp["validity"].(map[string]any); ok {
			f.ValidityStatus, _ = v["status"].(string)
			if reasons, ok := v["reasons"].([]any); ok {
				for _, x := range reasons {
					if s, ok := x.(string); ok {
						f.ValidityReasons = append(f.ValidityReasons, s)
					}
				}
			}
		}
	}

	// Compare leader vs follower /metrics
	if h.rep1 != nil && h.rep2 != nil {
		var m1, m2 map[string]any
		_ = h.rep1.get(h.ctx, "/api/v1/tests/"+r.ID+"/metrics", &m1)
		_ = h.rep2.get(h.ctx, "/api/v1/tests/"+r.ID+"/metrics", &m2)
		l1, f1 := extractMetricsHistoryStats(m1)
		l2, f2 := extractMetricsHistoryStats(m2)
		// Leader is whichever has more live/history points (or read readiness)
		leaderMap := m1
		followerLive := f2
		if l2 > l1 {
			leaderMap = m2
			followerLive = f1
			f.LeaderHistoryCount = l2
			f.FollowerHistoryCount = l1
		} else {
			f.LeaderHistoryCount = l1
			f.FollowerHistoryCount = l2
		}
		f.LiveTransactions = extractLiveTransactions(leaderMap)
		f.FollowerLiveRequests = followerLive
		if f.LeaderHistoryCount > 0 && f.FollowerHistoryCount == 0 {
			f.FollowerFrozen = true
		}
		f.HistoryMissingSeconds, f.HistoryDuplicateSeconds, f.HistoryGapMaxS = analyzeHistorySeries(leaderMap)
	}

	f.CountDelta = f.ArchiveTransactions - int64(f.TargetRequests)
	if f.TargetRequests > 0 {
		f.CountDeltaPct = math.Round((float64(f.CountDelta)/float64(f.TargetRequests))*10000) / 100
	}
	tol := int64(math.Max(2, 0.005*float64(f.TargetRequests)))
	if f.CountDelta < -tol || f.CountDelta > tol {
		f.CountFlagged = true
	}
	return f
}

func interiorRPS(perSec map[string]uint64) float64 {
	if len(perSec) == 0 {
		return 0
	}
	type pair struct {
		sec int64
		cnt uint64
	}
	var items []pair
	for k, v := range perSec {
		s, err := strconv.ParseInt(k, 10, 64)
		if err == nil {
			items = append(items, pair{s, v})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].sec < items[j].sec })
	if len(items) > 4 {
		items = items[2 : len(items)-2]
	}
	var sum uint64
	for _, it := range items {
		sum += it.cnt
	}
	return math.Round((float64(sum)/float64(len(items)))*100) / 100
}

func extractMetricsHistoryStats(m map[string]any) (int, int64) {
	if m == nil {
		return 0, 0
	}
	hist, _ := m["history"].([]any)
	return len(hist), extractLiveTransactions(m)
}

func extractLiveTransactions(m map[string]any) int64 {
	if m == nil {
		return 0
	}
	met, _ := m["metrics"].(map[string]any)
	if met == nil {
		return 0
	}
	return int64(asFloat(met["total_requests"]))
}

func analyzeHistorySeries(m map[string]any) (missing int, dups int, maxGap float64) {
	if m == nil {
		return 0, 0, 0
	}
	hist, _ := m["history"].([]any)
	if len(hist) < 2 {
		return 0, 0, 0
	}
	var times []time.Time
	for _, raw := range hist {
		pt, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if tsStr, ok := pt["timestamp"].(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, tsStr); err == nil {
				times = append(times, t)
			}
		}
	}
	if len(times) < 2 {
		return 0, 0, 0
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	for i := 1; i < len(times); i++ {
		d := times[i].Sub(times[i-1]).Seconds()
		if d < 0.2 {
			dups++
		} else if d > 2.0 {
			missing += int(math.Floor(d - 1.0))
		}
		if d > maxGap {
			maxGap = math.Round(d*1000) / 1000
		}
	}
	return missing, dups, maxGap
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	default:
		return 0
	}
}

func (h *auditHarness) runWithValidRetry(expName string, rep int, fn func(repDir string) (meta map[string]any, verdicts map[string]any, envStatus string)) {
	h.t.Helper()
	baseDir := filepath.Join(h.cfg.EvidenceRoot, expName)
	for attempt := 0; attempt < 3; attempt++ {
		repDir := filepath.Join(baseDir, fmt.Sprintf("rep-%d", rep))
		if attempt > 0 {
			_ = os.RemoveAll(repDir)
		}
		meta, verdicts, envStatus := fn(repDir)
		if meta != nil {
			meta["experiment"] = expName
			meta["rep"] = rep
			meta["attempt"] = attempt + 1
			meta["recorded_at_utc"] = time.Now().UTC().Format(time.RFC3339)
			writeJSONFile(filepath.Join(repDir, "meta.json"), meta)
		}
		if verdicts != nil {
			verdicts["experiment"] = expName
			verdicts["rep"] = rep
			verdicts["env_status"] = envStatus
			writeJSONFile(filepath.Join(repDir, "verdicts.json"), verdicts)
		}
		if envStatus != "INVALID" {
			return
		}
		invalidDir := filepath.Join(baseDir, fmt.Sprintf("rep-%d.invalid-%d", rep, attempt+1))
		_ = os.RemoveAll(invalidDir)
		_ = os.Rename(repDir, invalidDir)
		h.t.Logf("%s rep-%d attempt %d marked INVALID by sampler; rerunning", expName, rep, attempt+1)
		time.Sleep(3 * time.Second)
	}
	h.t.Fatalf("%s rep-%d failed all 3 attempts with ENV=INVALID", expName, rep)
}
