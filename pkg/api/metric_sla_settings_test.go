package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

func newMetricSLASettingsServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return NewServer(ServerConfig{Store: store, MaxConcurrent: 10, Addr: ":8080"}), store
}

func putMetricSLADefaults(t *testing.T, server *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewReader([]byte(body))), server))
	return resp
}

const metricSLALatencyDefault = `{"id":"route-latency","family":"network_latency","metric":"latency_ms","unit":"ms","statistic":"avg","comparator":"lte","threshold":100,"severity":"fail","enabled":true}`

func TestMetricSLASettingsUpdateRules(t *testing.T) {
	server, _ := newMetricSLASettingsServer(t)

	resp := putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[`+metricSLALatencyDefault+`,{"family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"warning","enabled":true}]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", resp.Code, resp.Body.String())
	}
	defaults := server.runner.GetSystemSettings().MetricSLAs.Defaults
	if len(defaults) != 2 || defaults[0].ID != "route-latency" || !strings.HasPrefix(defaults[1].ID, "sla-") {
		t.Fatalf("stored defaults = %+v, want the given id kept and a minted id", defaults)
	}
	minted := defaults[1].ID

	// An omitted section is preserved.
	resp = putMetricSLADefaults(t, server, `{"general":{"api_endpoint":":9191","max_concurrent_tests":4,"metrics_interval_seconds":2}}`)
	if resp.Code != http.StatusOK || len(server.runner.GetSystemSettings().MetricSLAs.Defaults) != 2 {
		t.Fatalf("omitted section: %d %s %+v", resp.Code, resp.Body.String(), server.runner.GetSystemSettings().MetricSLAs)
	}

	rejections := []struct {
		name string
		body string
		want string
	}{
		{"identity lock", `{"metric_slas":{"defaults":[{"id":"route-latency","family":"network_latency","metric":"jitter_ms","unit":"ms","statistic":"avg","comparator":"lte","threshold":100,"severity":"fail","enabled":true}]}}`, "cannot change"},
		{"duplicate id", `{"metric_slas":{"defaults":[` + metricSLALatencyDefault + `,` + metricSLALatencyDefault + `]}}`, "duplicate id"},
		{"source pin", `{"metric_slas":{"defaults":[{"id":"pinned","family":"monitor","metric":"m","unit":"ms","source_id":"src","statistic":"avg","comparator":"lt","threshold":1,"severity":"fail","enabled":true}]}}`, "cannot pin"},
		{"bad statistic", `{"metric_slas":{"defaults":[{"id":"bad","family":"monitor","metric":"m","unit":"ms","statistic":"p99","comparator":"lt","threshold":1,"severity":"fail","enabled":true}]}}`, "statistic"},
		{"latency unit", `{"metric_slas":{"defaults":[{"id":"bad","family":"network_latency","metric":"latency_ms","unit":"s","statistic":"avg","comparator":"lt","threshold":1,"severity":"fail","enabled":true}]}}`, "measured in ms"},
	}
	for _, tc := range rejections {
		resp := putMetricSLADefaults(t, server, tc.body)
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), tc.want) || !strings.Contains(resp.Body.String(), "metric_slas.") {
			t.Fatalf("%s: %d %s, want 400 naming metric_slas and %q", tc.name, resp.Code, resp.Body.String(), tc.want)
		}
	}
	if got := server.runner.GetSystemSettings().MetricSLAs.Defaults; len(got) != 2 {
		t.Fatalf("rejected writes changed the stored defaults: %+v", got)
	}

	// Changing the limit of an existing default is allowed; removing one is too.
	resp = putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[{"id":"route-latency","family":"network_latency","metric":"latency_ms","unit":"ms","statistic":"max","comparator":"lte","threshold":250,"severity":"warning","enabled":false}]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", resp.Code, resp.Body.String())
	}

	// The audit record names what changed.
	auditResp := httptest.NewRecorder()
	server.mux.ServeHTTP(auditResp, httptest.NewRequest(http.MethodGet, "/api/v1/auth/audit-events?action=system.settings.update&limit=1&offset=0", nil))
	var audit AuthAuditEventListResponse
	if err := json.Unmarshal(auditResp.Body.Bytes(), &audit); err != nil || len(audit.Events) != 1 {
		t.Fatalf("audit list %d %s: %v", auditResp.Code, auditResp.Body.String(), err)
	}
	details := audit.Events[0].Details
	changed, _ := json.Marshal(details["metric_sla_default_ids_changed"])
	removed, _ := json.Marshal(details["metric_sla_default_ids_removed"])
	if details["metric_sla_defaults_changed"] != true || string(changed) != `["route-latency"]` || string(removed) != `["`+minted+`"]` ||
		details["metric_sla_default_count_before"] != float64(2) || details["metric_sla_default_count_after"] != float64(1) || details["metric_sla_defaults_reordered"] != false {
		t.Fatalf("audit details = %#v", details)
	}

	// The id of a removed default may be used again (spec WP1.5): scenario
	// overrides written for the removed default then apply to the new one.
	resp = putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[{"id":"route-latency","family":"network_latency","metric":"latency_ms","unit":"ms","statistic":"max","comparator":"lte","threshold":250,"severity":"warning","enabled":false},{"id":"`+minted+`","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"warning","enabled":true}]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("reusing a removed default's id: %d %s", resp.Code, resp.Body.String())
	}
	// Reordering the defaults is a change the audit record carries.
	resp = putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[{"id":"`+minted+`","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"warning","enabled":true},{"id":"route-latency","family":"network_latency","metric":"latency_ms","unit":"ms","statistic":"max","comparator":"lte","threshold":250,"severity":"warning","enabled":false}]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("reorder = %d %s", resp.Code, resp.Body.String())
	}

	auditResp = httptest.NewRecorder()
	server.mux.ServeHTTP(auditResp, httptest.NewRequest(http.MethodGet, "/api/v1/auth/audit-events?action=system.settings.update&limit=1&offset=0", nil))
	audit = AuthAuditEventListResponse{}
	if err := json.Unmarshal(auditResp.Body.Bytes(), &audit); err != nil || len(audit.Events) != 1 {
		t.Fatalf("audit list %d %s: %v", auditResp.Code, auditResp.Body.String(), err)
	}
	if details := audit.Events[0].Details; details["metric_sla_defaults_changed"] != true || details["metric_sla_defaults_reordered"] != true || details["metric_sla_default_count_before"] != float64(2) {
		t.Fatalf("reorder audit details = %#v", details)
	}

	// An explicit empty section clears the defaults.
	resp = putMetricSLADefaults(t, server, `{"metric_slas":{}}`)
	if resp.Code != http.StatusOK || len(server.runner.GetSystemSettings().MetricSLAs.Defaults) != 0 {
		t.Fatalf("reset: %d %s", resp.Code, resp.Body.String())
	}
	var body map[string]any
	getResp := httptest.NewRecorder()
	server.mux.ServeHTTP(getResp, httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil))
	if err := json.Unmarshal(getResp.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if section, ok := body["metric_slas"].(map[string]any); !ok || section["defaults"] == nil {
		t.Fatalf("GET must always carry metric_slas.defaults as a list: %v", body["metric_slas"])
	}
}

func TestMetricSLASettingsInvalidStoredBlobDoesNotResetSettings(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	blob := defaultSystemSettings(10)
	blob.General.MaxConcurrentTests = 7
	good := analysis.MetricSLA{ID: "good", Family: "network_latency", Metric: "latency_ms", Unit: "ms", Statistic: "avg", Comparator: "lte", Threshold: 1, Severity: "fail", Enabled: true}
	bad := good
	bad.ID, bad.Statistic = "bad", "p99"
	blob.MetricSLAs.Defaults = []analysis.MetricSLA{good, bad, good}
	encoded, err := json.Marshal(blob)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSetting(systemSettingsStoreKey, string(encoded)); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 10, Addr: ":8080"})
	loaded := server.runner.GetSystemSettings()
	if loaded.General.MaxConcurrentTests != 7 {
		t.Fatalf("a bad metric SLA default reset the whole settings blob: %+v", loaded.General)
	}
	if len(loaded.MetricSLAs.Defaults) != 1 || loaded.MetricSLAs.Defaults[0].ID != "good" {
		t.Fatalf("loaded defaults = %+v, want only the valid, de-duplicated entry", loaded.MetricSLAs.Defaults)
	}
	// A blob written before the section existed loads with an empty list.
	var legacy map[string]any
	_ = json.Unmarshal(encoded, &legacy)
	delete(legacy, "metric_slas")
	encoded, _ = json.Marshal(legacy)
	if err := store.SaveSetting(systemSettingsStoreKey, string(encoded)); err != nil {
		t.Fatal(err)
	}
	server = NewServer(ServerConfig{Store: store, MaxConcurrent: 10, Addr: ":8080"})
	if got := server.runner.GetSystemSettings().MetricSLAs.Defaults; got == nil || len(got) != 0 {
		t.Fatalf("legacy blob defaults = %#v, want empty non-nil list", got)
	}
}

func TestCloneSystemSettingsDeepCopiesMetricSLAs(t *testing.T) {
	in := defaultSystemSettings(1)
	in.MetricSLAs.Defaults = []analysis.MetricSLA{{ID: "a", Dimensions: map[string]string{"host": "x"}}}
	out := cloneSystemSettings(in)
	out.MetricSLAs.Defaults[0].Dimensions["host"] = "y"
	out.MetricSLAs.Defaults[0].ID = "b"
	if in.MetricSLAs.Defaults[0].Dimensions["host"] != "x" || in.MetricSLAs.Defaults[0].ID != "a" {
		t.Fatal("cloneSystemSettings aliases metric SLA defaults")
	}
}

func TestDiffMetricSLADefaults(t *testing.T) {
	a := analysis.MetricSLA{ID: "a", Threshold: 1}
	b := analysis.MetricSLA{ID: "b"}
	a2 := a
	a2.Threshold = 2
	c := analysis.MetricSLA{ID: "c"}
	added, changed, removed := diffMetricSLADefaults([]analysis.MetricSLA{a, b}, []analysis.MetricSLA{a2, c})
	if strings.Join(added, ",") != "c" || strings.Join(changed, ",") != "a" || strings.Join(removed, ",") != "b" {
		t.Fatalf("added %v changed %v removed %v", added, changed, removed)
	}
	if added, changed, removed := diffMetricSLADefaults([]analysis.MetricSLA{a}, []analysis.MetricSLA{a}); len(added)+len(changed)+len(removed) != 0 {
		t.Fatal("unchanged list reported a change")
	}
	withEmptyDims := a
	withEmptyDims.Dimensions = map[string]string{}
	if _, changed, _ := diffMetricSLADefaults([]analysis.MetricSLA{a}, []analysis.MetricSLA{withEmptyDims}); len(changed) != 0 {
		t.Fatal("an empty dimension map was reported as a change")
	}
}

func TestNormalizeLoadedMetricSLASettingsDropsOverflowAndDuplicates(t *testing.T) {
	var in MetricSLASettings
	for i := 0; i < analysis.MaxMetricSLADefaults+2; i++ {
		in.Defaults = append(in.Defaults, analysis.MetricSLA{ID: fmt.Sprintf("d-%d", i), Family: "network_latency", Metric: "latency_ms", Unit: "ms", Statistic: "avg", Comparator: "lte", Threshold: 1, Severity: "fail", Enabled: true})
	}
	if out := normalizeLoadedMetricSLASettings(in); len(out.Defaults) != analysis.MaxMetricSLADefaults || out.Defaults[0].ID != "d-0" {
		t.Fatalf("kept %d defaults, want the first %d", len(out.Defaults), analysis.MaxMetricSLADefaults)
	}
	// An invalid copy of an id does not hide its valid copy.
	bad := in.Defaults[0]
	bad.Statistic = "p99"
	if out := normalizeLoadedMetricSLASettings(MetricSLASettings{Defaults: []analysis.MetricSLA{bad, in.Defaults[0], in.Defaults[0]}}); len(out.Defaults) != 1 || out.Defaults[0].Statistic != "avg" {
		t.Fatalf("valid copy lost: %+v", out)
	}
}

// The identity lock is a write-time rule, so it also holds for a write that
// does not go through the settings service.
func TestMetricSLAIdentityLockIsAWriteTimeRule(t *testing.T) {
	stored := []analysis.MetricSLA{{ID: "a", Family: "network_latency", Metric: "latency_ms", Unit: "ms", Statistic: "avg", Comparator: "lte", Threshold: 1, Severity: "fail", Enabled: true}}
	changed := analysis.CloneMetricSLAs(stored)
	changed[0].Metric = "jitter_ms"
	if err := validateSystemSettingsUpdateRules(SystemSettings{MetricSLAs: MetricSLASettings{Defaults: changed}}, stored); err == nil || !strings.Contains(err.Error(), "metric_slas.defaults[0]") || !strings.Contains(err.Error(), "cannot change") {
		t.Fatalf("identity change accepted: %v", err)
	}
	edited := analysis.CloneMetricSLAs(stored)
	edited[0].Threshold, edited[0].Severity = 9, "warning"
	if err := validateSystemSettingsUpdateRules(SystemSettings{MetricSLAs: MetricSLASettings{Defaults: edited}}, stored); err != nil {
		t.Fatalf("limit edit rejected: %v", err)
	}
	// A removed id is free again, for any metric.
	if err := validateSystemSettingsUpdateRules(SystemSettings{MetricSLAs: MetricSLASettings{Defaults: changed}}, nil); err != nil {
		t.Fatalf("reuse of a removed id rejected: %v", err)
	}
	server := NewServer(ServerConfig{MaxConcurrent: 10, Addr: ":8080"})
	settings := server.runner.GetSystemSettings()
	settings.MetricSLAs.Defaults = stored
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	settings = server.runner.GetSystemSettings()
	settings.MetricSLAs.Defaults = changed
	if _, err := server.runner.UpdateSystemSettings(settings); err == nil || !strings.Contains(err.Error(), "cannot change") {
		t.Fatalf("a direct settings write bypassed the identity lock: %v", err)
	}
}

func TestMetricSLADefaultsReordered(t *testing.T) {
	ids := func(list ...string) []analysis.MetricSLA {
		out := make([]analysis.MetricSLA, len(list))
		for i, id := range list {
			out[i] = analysis.MetricSLA{ID: id}
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		before, after []analysis.MetricSLA
		want          bool
	}{
		{"same", ids("a", "b", "c"), ids("a", "b", "c"), false},
		{"swap", ids("a", "b", "c"), ids("b", "a", "c"), true},
		{"removal keeps order", ids("a", "b", "c"), ids("a", "c"), false},
		{"insert keeps order", ids("a", "c"), ids("a", "b", "c"), false},
		{"replace and swap", ids("a", "b", "c"), ids("c", "x", "a"), true},
	} {
		if got := metricSLADefaultsReordered(tc.before, tc.after); got != tc.want {
			t.Errorf("%s: reordered = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBuildFingerprintIgnoresMetricSLADefaults(t *testing.T) {
	a := defaultSystemSettings(1)
	b := cloneSystemSettings(a)
	b.MetricSLAs.Defaults = []analysis.MetricSLA{{ID: "x"}}
	if managedTestBuildSettingsFingerprint(a) != managedTestBuildSettingsFingerprint(b) {
		t.Fatal("editing metric SLA defaults must not invalidate an in-flight test build")
	}
	b.General.MaxConcurrentTests++
	if managedTestBuildSettingsFingerprint(a) == managedTestBuildSettingsFingerprint(b) {
		t.Fatal("fingerprint ignores other settings")
	}
}
