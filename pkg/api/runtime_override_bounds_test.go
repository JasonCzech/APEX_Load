package api

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func envOverrideRow(n int) *RuntimeSettingsOverride {
	row := &RuntimeSettingsOverride{Env: make(map[string]string, n), OverrideFields: make([]string, 0, n)}
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("K%06d", i)
		row.Env[key] = "v"
		row.OverrideFields = append(row.OverrideFields, "env."+key)
	}
	return row
}

func TestRuntimeOverrideFieldCountIsBoundedOnRequests(t *testing.T) {
	if err := validateRuntimeOverrideFieldCount(envOverrideRow(maxRuntimeOverrideFields)); err != nil {
		t.Fatalf("a row at the limit was refused: %v", err)
	}
	err := validateRuntimeOverrideFieldCount(envOverrideRow(maxRuntimeOverrideFields + 1))
	if err == nil || !strings.Contains(err.Error(), "override_fields") || !strings.Contains(err.Error(), fmt.Sprint(maxRuntimeOverrideFields)) {
		t.Fatalf("a row over the limit = %v, want a refusal naming override_fields and the limit", err)
	}
	// Rows already in storage are repaired, and rows the controller merged
	// from several layers are protected, never refused for their size.
	if _, _, _, err := protectStoredRuntimeOverrideSecrets("scope", -1, nil, envOverrideRow(maxRuntimeOverrideFields+1)); err != nil {
		t.Fatalf("a stored row over the limit was refused on load: %v", err)
	}
	if _, _, err := protectRuntimeOverrideSecrets("scope", -1, nil, envOverrideRow(maxRuntimeOverrideFields+1), false); err != nil {
		t.Fatalf("a merged row over the limit was refused at compile: %v", err)
	}
}

func TestCreateTestRefusesOversizedOverrideFields(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-bounds-run", "Bounds run"))
	_, err := server.runner.CreateTest(CreateTestRequest{Name: "Bounds", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-bounds-run", VUsers: 1, RuntimeSettings: envOverrideRow(maxRuntimeOverrideFields + 1)}}})
	if err == nil || !strings.Contains(err.Error(), "override_fields") {
		t.Fatalf("CreateTest with an oversized override_fields = %v, want a refusal", err)
	}
}

// The bound is per row a client sends: a Command Center edit within it is
// accepted even when the stored group row it merges onto brings the
// combined list over the bound.
func TestUpdateTestGroupRuntimeSettingsBoundsOnlyTheIncomingRow(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-bounds-merged", "Bounds merged"))
	const half = maxRuntimeOverrideFields/2 + 100
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "Bounds", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-bounds-merged", VUsers: 1, RuntimeSettings: envOverrideRow(half)}}})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	incoming := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{DefaultHeaders: map[string]string{}}}
	for i := 0; i < half; i++ {
		key := fmt.Sprintf("X-H%06d", i)
		incoming.HTTP.DefaultHeaders[key] = "v"
		incoming.OverrideFields = append(incoming.OverrideFields, "http.default_headers."+key)
	}
	if _, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers",
		mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers"), incoming, []string{"http"}); err != nil {
		t.Fatalf("a group edit within the bound was refused for the merged row: %v", err)
	}
}

func TestStoreScenarioRefusesOversizedOverrideFields(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-bounds", "Bounds"))
	_, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "big", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-bounds", VUsers: 1, RuntimeSettings: envOverrideRow(maxRuntimeOverrideFields + 1)}}})
	if err == nil || !strings.Contains(err.Error(), "override_fields") {
		t.Fatalf("StoreScenario with an oversized override_fields = %v, want a refusal", err)
	}
}

func TestValidateExecutionPlanRefusesOversizedOverrideFields(t *testing.T) {
	row := envOverrideRow(maxRuntimeOverrideFields + 1)
	status, message := validateExecutionPlanRow(t, map[string]any{"env": row.Env, "override_fields": row.OverrideFields})
	if status != http.StatusBadRequest || !strings.Contains(message, "override_fields") {
		t.Fatalf("validation = (%d, %q), want 400 naming override_fields", status, message)
	}
}

func TestUpdateTestGroupRuntimeSettingsRefusesOversizedOverrideFields(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-bounds-cc", "Bounds CC"))
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "Bounds", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-bounds-cc", VUsers: 1}}})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	incoming := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{DefaultHeaders: map[string]string{}}}
	for i := 0; i <= maxRuntimeOverrideFields; i++ {
		key := fmt.Sprintf("X-H%06d", i)
		incoming.HTTP.DefaultHeaders[key] = "v"
		incoming.OverrideFields = append(incoming.OverrideFields, "http.default_headers."+key)
	}
	started := time.Now()
	_, err = server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers",
		mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers"), incoming, []string{"http"})
	if err == nil || !strings.Contains(err.Error(), "override_fields") {
		t.Fatalf("oversized group edit = %v, want a refusal naming override_fields", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("oversized group edit took %s to refuse", elapsed)
	}
}

// combineOverrideFieldsByScan is the direct statement of the combine rule:
// a base path survives unless a group path covers it, and a group path is
// added unless a path already kept covers it.
func combineOverrideFieldsByScan(baseFields, groupFields []string) []string {
	out := make([]string, 0, len(baseFields)+len(groupFields))
	for _, bf := range baseFields {
		replaced := false
		for _, gf := range groupFields {
			if runtimeOverridePathCovers(gf, bf) {
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, bf)
		}
	}
	for _, gf := range groupFields {
		covered := false
		for _, existing := range out {
			if runtimeOverridePathCovers(existing, gf) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, gf)
		}
	}
	return out
}

func TestCombineOverrideFieldsFollowsCoverageRule(t *testing.T) {
	cases := []struct{ base, group []string }{
		{[]string{"http"}, []string{"http.auth.token"}},
		{[]string{"http.auth.token", "pacing.delay_ms"}, []string{"http"}},
		{[]string{"http.default_headers.X-A", "http.default_headers.X-A.b"}, []string{"http.default_headers"}},
		{[]string{"http.default_headers.X-A"}, []string{"http.default_headers.X-A.b", "http.default_headers.X-A"}},
		{[]string{"env.a", "env.a.b"}, []string{"env.a"}},
		{[]string{"env"}, []string{"env.a", "env"}},
		{[]string{"run_logic.iterations", "log.level"}, []string{"run_logic", "log.level", "log.level"}},
		{nil, []string{"think_time", "think_time.mean_ms"}},
		{[]string{"think_time.mean_ms", "think_time"}, nil},
	}
	for _, tc := range cases {
		got := combineOverrideFields(tc.base, tc.group)
		want := combineOverrideFieldsByScan(tc.base, tc.group)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("combineOverrideFields(%q, %q) = %q, want %q", tc.base, tc.group, got, want)
		}
	}
}

func TestCombineOverrideFieldsIsLinearInPathCount(t *testing.T) {
	const n = 20000
	base := make([]string, 0, n)
	group := make([]string, 0, n)
	for i := 0; i < n; i++ {
		base = append(base, fmt.Sprintf("env.B%06d", i))
		group = append(group, fmt.Sprintf("env.G%06d", i))
	}
	started := time.Now()
	got := combineOverrideFields(base, group)
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("combining %d + %d paths took %s", n, n, elapsed)
	}
	if len(got) != 2*n || got[0] != base[0] || got[n] != group[0] {
		t.Fatalf("combined %d paths, want %d in base-then-group order", len(got), 2*n)
	}
}

func TestDeepCopyReflectValueCopiesScalarsWithoutEncoding(t *testing.T) {
	type leaves struct {
		S string
		B bool
		I int64
		U uint16
		F float64
	}
	src := reflect.ValueOf(leaves{S: "x", B: true, I: -4, U: 7, F: 1.5})
	var dst leaves
	dv := reflect.ValueOf(&dst).Elem()
	allocs := testing.AllocsPerRun(50, func() {
		for i := 0; i < src.NumField(); i++ {
			deepCopyReflectValue(dv.Field(i), src.Field(i))
		}
	})
	if dst != (leaves{S: "x", B: true, I: -4, U: 7, F: 1.5}) {
		t.Fatalf("copied leaves = %+v", dst)
	}
	if allocs != 0 {
		t.Fatalf("copying scalar leaves allocated %.0f times per run, want none", allocs)
	}
}

// headerAndEnvOverrideRow is a partial row listing n paths, half default
// headers and half env keys, the two map sections that grow with a row.
func headerAndEnvOverrideRow(n int, prefix string) *RuntimeSettingsOverride {
	row := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{DefaultHeaders: map[string]string{}}, Env: map[string]string{}}
	for i := 0; i < n/2; i++ {
		header := fmt.Sprintf("X-%s%04d", prefix, i)
		row.HTTP.DefaultHeaders[header] = "v"
		row.OverrideFields = append(row.OverrideFields, "http.default_headers."+header)
		key := fmt.Sprintf("%s_%04d", prefix, i)
		row.Env[key] = "v"
		row.OverrideFields = append(row.OverrideFields, "env."+key)
	}
	return row
}

// Merging two 400-path rows and applying the result to a script stays within
// a fixed allocation budget per path and grows linearly with the row, so a
// change that doubles the per-path work or turns a pass quadratic fails here.
func TestPartialRowMergeAndApplyWorkIsBoundedPerPath(t *testing.T) {
	measure := func(n int) (merge, apply float64, paths int) {
		base := headerAndEnvOverrideRow(n, "B")
		group := headerAndEnvOverrideRow(n, "G")
		merged := mergeRuntimeSettingsPartial(base, group)
		script := httpScript("bounded", "Bounded")
		if err := applyRuntimeOverrides(script, merged); err != nil {
			t.Fatalf("apply a %d-path row: %v", len(merged.OverrideFields), err)
		}
		if got := len(script.Config.HTTP.DefaultHeaders); got != n {
			t.Fatalf("applied %d default headers, want %d", got, n)
		}
		merge = testing.AllocsPerRun(5, func() { _ = mergeRuntimeSettingsPartial(base, group) })
		apply = testing.AllocsPerRun(5, func() { _ = applyRuntimeOverrides(httpScript("bounded", "Bounded"), merged) })
		return merge, apply, len(merged.OverrideFields)
	}
	merge400, apply400, paths := measure(400)
	// About 73 merge and 120 apply allocations per merged path today.
	const mergeBudget, applyBudget = 110.0, 180.0
	if perPath := merge400 / float64(paths); perPath > mergeBudget {
		t.Errorf("merging two 400-path rows allocated %.0f times per path, budget %.0f", perPath, mergeBudget)
	}
	if perPath := apply400 / float64(paths); perPath > applyBudget {
		t.Errorf("applying an %d-path row allocated %.0f times per path, budget %.0f", paths, perPath, applyBudget)
	}
	merge200, apply200, _ := measure(200)
	if merge400 > 2.3*merge200 || apply400 > 2.3*apply200 {
		t.Errorf("work is not linear in path count: merge %.0f -> %.0f, apply %.0f -> %.0f for 200 -> 400 paths", merge200, merge400, apply200, apply400)
	}
}
