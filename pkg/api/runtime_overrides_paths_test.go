package api

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

func TestNormalizeRuntimeOverrideFieldsGrammar(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"mixed case folds to canonical tags", []string{"Config.HTTP.TLS.Min_Version"}, []string{"http.tls.min_version"}},
		{"config prefix is stripped", []string{"config.pacing"}, []string{"pacing"}},
		{"compact iterations alias", []string{"iterations"}, []string{"run_logic.iterations"}},
		{"compact log_level alias", []string{"LOG_LEVEL"}, []string{"log.level"}},
		{"compact auto_transactions alias", []string{"auto_transactions"}, []string{"run_logic.auto_transactions"}},
		{"browser_config names the browser section", []string{"browser_config"}, []string{"browser"}},
		{"browser_config leaf rewrites to browser", []string{"browser_config.proxy.password"}, []string{"browser.proxy.password"}},
		{"duplicates collapse in first-seen order", []string{"http.request_timeout_ms", "pacing", "HTTP.Request_Timeout_Ms", "pacing"}, []string{"http.request_timeout_ms", "pacing"}},
		{"env key keeps its case and dots", []string{"env.Api.Host"}, []string{"env.Api.Host"}},
		{"map key tail is kept verbatim", []string{"kafka.properties.SSL.Endpoint.Algo"}, []string{"kafka.properties.SSL.Endpoint.Algo"}},
		{"whole env and redaction rules", []string{"ENV", "redaction_rules"}, []string{"env", "redaction_rules"}},
		{"java_vuser leaf", []string{"java_vuser.JDK_Home"}, []string{"java_vuser.jdk_home"}},
		{"network from and to", []string{"network.from", "network.to"}, []string{"network.from", "network.to"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeRuntimeOverrideFields(tc.in)
			if err != nil {
				t.Fatalf("normalizeRuntimeOverrideFields(%q): %v", tc.in, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("normalizeRuntimeOverrideFields(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	refused := []string{
		"",
		"   ",
		"config.",
		"env.",
		"nosuchsection",
		"nosuchsection.leaf",
		"http.no_such_leaf",
		"http.default_header_list.0.name",
		"http.request_timeout_ms.deeper",
		"kafka.properties.",
		"java_vuser.enabled",
		"java_vuser.jdk_home.deeper",
	}
	for _, raw := range refused {
		if got, err := normalizeRuntimeOverrideFields([]string{raw}); err == nil {
			t.Errorf("normalizeRuntimeOverrideFields(%q) = %q, want an error", raw, got)
		}
	}
}

func TestRuntimeOverridePathCoversMatchesWholeSegments(t *testing.T) {
	cases := []struct {
		ancestor, path string
		want           bool
	}{
		{"http", "http.tls.min_version", true},
		{"http.tls", "http.tls.min_version", true},
		{"http.tls", "http.tlsx", false},
		{"kafka.properties", "kafka.properties.a.b", true},
		{"kafka.properties.a", "kafka.properties.a.b", false},
		{"kafka.properties.a", "kafka.properties.a", true},
		{"env", "env.HOST.PORT", true},
		{"env.HOST", "env.HOST.PORT", false},
		{"java_vuser", "java_vuser.jdk_home", true},
	}
	for _, tc := range cases {
		if got := runtimeOverridePathCovers(tc.ancestor, tc.path); got != tc.want {
			t.Errorf("runtimeOverridePathCovers(%q, %q) = %v, want %v", tc.ancestor, tc.path, got, tc.want)
		}
	}
}

func dottedKeyScript() *dsl.Script {
	return &dsl.Script{
		Name:     "dotted keys",
		Protocol: "kafka",
		Config: dsl.ScriptConfig{
			Kafka: dsl.KafkaConfig{Properties: map[string]string{"a": "script-a", "a.b": "script-ab"}},
		},
		Actions: []dsl.Action{{
			Name:   "request",
			Type:   "request",
			Target: "https://example.test/{{env.HOST}}/{{env.HOST.PORT}}",
		}},
	}
}

func TestMergeRuntimeSettingsPartialKeepsDottedMapAndEnvKeys(t *testing.T) {
	longer := &RuntimeSettingsOverride{
		Kafka:          &dsl.KafkaConfig{Properties: map[string]string{"a.b": "long"}},
		Env:            map[string]string{"HOST.PORT": "8443"},
		OverrideFields: []string{"kafka.properties.a.b", "env.HOST.PORT"},
	}
	shorter := &RuntimeSettingsOverride{
		Kafka:          &dsl.KafkaConfig{Properties: map[string]string{"a": "short"}},
		Env:            map[string]string{"HOST": "api"},
		OverrideFields: []string{"kafka.properties.a", "env.HOST"},
	}
	for _, order := range []struct {
		name        string
		base, group *RuntimeSettingsOverride
	}{
		{"longer key at the root", longer, shorter},
		{"shorter key at the root", shorter, longer},
	} {
		t.Run(order.name, func(t *testing.T) {
			merged := mergeRuntimeSettings(cloneRuntimeSettings(order.base), cloneRuntimeSettings(order.group))
			for _, path := range []string{"kafka.properties.a", "kafka.properties.a.b", "env.HOST", "env.HOST.PORT"} {
				if !slices.Contains(merged.OverrideFields, path) {
					t.Fatalf("merged.OverrideFields = %q, want it to list %q", merged.OverrideFields, path)
				}
				if !runtimeOverrideAppliesField(merged, path) {
					t.Fatalf("runtimeOverrideAppliesField(merged, %q) = false", path)
				}
			}
			script := dottedKeyScript()
			if err := applyRuntimeOverrides(script, merged); err != nil {
				t.Fatalf("applyRuntimeOverrides: %v", err)
			}
			props := script.Config.Kafka.Properties
			if props["a"] != "short" || props["a.b"] != "long" {
				t.Fatalf("kafka properties = %#v, want a=short and a.b=long", props)
			}
			if target := script.Actions[0].Target; target != "https://example.test/api/8443" {
				t.Fatalf("target = %q, want both env keys applied", target)
			}
		})
	}
}

func TestRuntimeOverrideAppliesFieldDoesNotTreatMapKeyAsAncestor(t *testing.T) {
	row := &RuntimeSettingsOverride{
		Kafka:          &dsl.KafkaConfig{Properties: map[string]string{"a": "x"}},
		Env:            map[string]string{"HOST": "api"},
		OverrideFields: []string{"kafka.properties.a", "env.HOST"},
	}
	for _, path := range []string{"kafka.properties.a.b", "env.HOST.PORT"} {
		if runtimeOverrideAppliesField(row, path) {
			t.Errorf("runtimeOverrideAppliesField(row, %q) = true, want false", path)
		}
	}
	if !overrideFieldsCoverPath([]string{"kafka.properties"}, "kafka.properties.a.b") {
		t.Fatal("a listed map must cover its dotted keys")
	}
	if overrideFieldsCoverPath([]string{"kafka.properties.a"}, "kafka.properties.a.b") {
		t.Fatal("a listed map key must not cover a longer key")
	}
}

func TestMergeRuntimeSettingsPartialAncestorAndDescendantPaths(t *testing.T) {
	sectionGroup := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 7000},
		OverrideFields: []string{"http"},
	}
	leafBase := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{TLS: dsl.TLSConfig{MinVersion: "1.3"}},
		OverrideFields: []string{"http.tls.min_version"},
	}

	// A group section replaces a base leaf under it.
	merged := mergeRuntimeSettings(cloneRuntimeSettings(leafBase), cloneRuntimeSettings(sectionGroup))
	if !slices.Equal(merged.OverrideFields, []string{"http"}) {
		t.Fatalf("section over leaf OverrideFields = %q, want [http]", merged.OverrideFields)
	}
	script := &dsl.Script{Config: dsl.ScriptConfig{HTTP: dsl.HTTPConfig{TLS: dsl.TLSConfig{MinVersion: "1.2"}, RequestTimeoutMs: 1000}}}
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if script.Config.HTTP.TLS.MinVersion != "" || script.Config.HTTP.RequestTimeoutMs != 7000 {
		t.Fatalf("section over leaf applied http = %#v, want the group section", script.Config.HTTP)
	}

	// A group leaf under a base section stays inside the section.
	sectionBase := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 7000, TLS: dsl.TLSConfig{MinVersion: "1.2"}},
		OverrideFields: []string{"http"},
	}
	merged = mergeRuntimeSettings(cloneRuntimeSettings(sectionBase), cloneRuntimeSettings(leafBase))
	if !slices.Equal(merged.OverrideFields, []string{"http"}) {
		t.Fatalf("leaf under section OverrideFields = %q, want [http]", merged.OverrideFields)
	}
	script = &dsl.Script{Config: dsl.ScriptConfig{HTTP: dsl.HTTPConfig{RequestTimeoutMs: 1000}}}
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if script.Config.HTTP.TLS.MinVersion != "1.3" || script.Config.HTTP.RequestTimeoutMs != 7000 {
		t.Fatalf("leaf under section applied http = %#v, want base section with the group leaf", script.Config.HTTP)
	}
}

func TestMergeRuntimeSettingsPartialClearsListedEnvAndRedactionRules(t *testing.T) {
	base := &RuntimeSettingsOverride{
		Env:            map[string]string{"HOST": "api"},
		RedactionRules: []engine.RedactionRule{{Name: "token", Pattern: "tok_[a-z]+"}},
		OverrideFields: []string{"env", "redaction_rules"},
	}
	group := &RuntimeSettingsOverride{OverrideFields: []string{"env", "redaction_rules"}}
	merged := mergeRuntimeSettings(cloneRuntimeSettings(base), cloneRuntimeSettings(group))
	if len(merged.Env) != 0 {
		t.Fatalf("merged.Env = %#v, want the listed empty env to clear the root env", merged.Env)
	}
	if len(merged.RedactionRules) != 0 {
		t.Fatalf("merged.RedactionRules = %#v, want the listed empty rules to clear the root rules", merged.RedactionRules)
	}

	kept := mergeRuntimeSettings(cloneRuntimeSettings(base), &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{},
		OverrideFields: []string{"pacing"},
	})
	if kept.Env["HOST"] != "api" || len(kept.RedactionRules) != 1 {
		t.Fatalf("unlisted env/redaction_rules = %#v / %#v, want the root values kept", kept.Env, kept.RedactionRules)
	}
}

func browserScript() *dsl.Script {
	headless := true
	return &dsl.Script{
		Name:     "browser",
		Protocol: "browser",
		Config: dsl.ScriptConfig{Browser: dsl.BrowserConfig{
			Engine:        "firefox",
			Locale:        "de-DE",
			DeviceProfile: "ipad",
			Headless:      &headless,
		}},
	}
}

func TestPartialBrowserPathWithCompactBlockKeepsScriptBrowserFields(t *testing.T) {
	headless := false
	row := &RuntimeSettingsOverride{
		Browser:        &RuntimeBrowserOverride{Headless: &headless},
		OverrideFields: []string{"browser"},
	}
	fields := resolveEffectiveOverrideFields(row)
	if !slices.Equal(fields, []string{"browser.headless"}) {
		t.Fatalf("resolveEffectiveOverrideFields = %q, want [browser.headless]", fields)
	}
	script := browserScript()
	if err := applyRuntimeOverrides(script, row); err != nil {
		t.Fatal(err)
	}
	b := script.Config.Browser
	if b.Engine != "firefox" || b.Locale != "de-DE" || b.DeviceProfile != "ipad" || b.Headless == nil || *b.Headless {
		t.Fatalf("browser = %#v, want the script section with headless=false", b)
	}
	merged := mergeRuntimeSettings(nil, cloneRuntimeSettings(row))
	script = browserScript()
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if script.Config.Browser.Engine != "firefox" || *script.Config.Browser.Headless {
		t.Fatalf("merged browser = %#v, want the script section with headless=false", script.Config.Browser)
	}

	// browser_config with the whole path still replaces the section.
	whole := &RuntimeSettingsOverride{
		BrowserConfig:  &dsl.BrowserConfig{Engine: "chromium"},
		OverrideFields: []string{"browser"},
	}
	script = browserScript()
	if err := applyRuntimeOverrides(script, whole); err != nil {
		t.Fatal(err)
	}
	if b := script.Config.Browser; b.Engine != "chromium" || b.Locale != "" || b.DeviceProfile != "" {
		t.Fatalf("whole browser = %#v, want the section replaced", b)
	}
}

func javaScript() *dsl.Script {
	return &dsl.Script{
		Name:     "java",
		Protocol: "java_vuser",
		Config: dsl.ScriptConfig{JavaVuser: dsl.JavaVuserConfig{
			Enabled:       true,
			RunnerCommand: "runner",
			HarnessJar:    "harness.jar",
			WorkDir:       "/work",
			MaxProcesses:  3,
			JDKHome:       "/script/jdk",
			JDKSelection:  "custom",
			Classpath:     []string{"script.jar"},
		}},
	}
}

func TestPartialJavaVuserWholePathMergesLikeSequentialApply(t *testing.T) {
	cases := []struct {
		name        string
		base, group *RuntimeSettingsOverride
	}{
		{
			"whole base, leaf clear",
			&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKHome: "/root/jdk"}, OverrideFields: []string{"java_vuser"}},
			&RuntimeSettingsOverride{OverrideFields: []string{"java_vuser.jdk_home"}},
		},
		{
			"whole base, leaf set",
			&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKHome: "/root/jdk"}, OverrideFields: []string{"java_vuser"}},
			&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKHome: "/group/jdk"}, OverrideFields: []string{"java_vuser.jdk_home"}},
		},
		{
			"absent whole base, leaf set",
			&RuntimeSettingsOverride{OverrideFields: []string{"java_vuser"}},
			&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKHome: "/group/jdk"}, OverrideFields: []string{"java_vuser.jdk_home"}},
		},
		{
			"leaf base, whole group",
			&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKHome: "/root/jdk", Classpath: []string{"root.jar"}}, OverrideFields: []string{"java_vuser.jdk_home", "java_vuser.classpath"}},
			&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKSelection: "bundled"}, OverrideFields: []string{"java_vuser"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sequential := javaScript()
			if err := applyRuntimeOverrides(sequential, cloneRuntimeSettings(tc.base)); err != nil {
				t.Fatal(err)
			}
			if err := applyRuntimeOverrides(sequential, cloneRuntimeSettings(tc.group)); err != nil {
				t.Fatal(err)
			}
			merged := javaScript()
			if err := applyRuntimeOverrides(merged, mergeRuntimeSettings(cloneRuntimeSettings(tc.base), cloneRuntimeSettings(tc.group))); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(merged.Config.JavaVuser, sequential.Config.JavaVuser) {
				t.Fatalf("merged java_vuser = %#v\nsequential = %#v", merged.Config.JavaVuser, sequential.Config.JavaVuser)
			}
		})
	}
}

func TestPartialJavaVuserWholePathKeepsOperatorFields(t *testing.T) {
	row := &RuntimeSettingsOverride{OverrideFields: []string{"java_vuser"}}
	fields := resolveEffectiveOverrideFields(row)
	if slices.Contains(fields, "java_vuser") || !slices.Contains(fields, "java_vuser.jdk_home") {
		t.Fatalf("resolveEffectiveOverrideFields = %q, want the whole path listed as its leaves", fields)
	}
	script := javaScript()
	if err := applyRuntimeOverrides(script, row); err != nil {
		t.Fatal(err)
	}
	jv := script.Config.JavaVuser
	if !jv.Enabled || jv.RunnerCommand != "runner" || jv.HarnessJar != "harness.jar" || jv.WorkDir != "/work" || jv.MaxProcesses != 3 {
		t.Fatalf("operator-owned java fields changed: %#v", jv)
	}
	if jv.JDKHome != "" || len(jv.Classpath) != 0 {
		t.Fatalf("listed absent java_vuser left override leaves set: %#v", jv)
	}

	set := &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKHome: "/row/jdk"}, OverrideFields: []string{"java_vuser"}}
	if got := resolveEffectiveOverrideFields(set); !slices.Equal(got, []string{"java_vuser.jdk_home"}) {
		t.Fatalf("resolveEffectiveOverrideFields(set) = %q, want [java_vuser.jdk_home]", got)
	}
	script = javaScript()
	if err := applyRuntimeOverrides(script, set); err != nil {
		t.Fatal(err)
	}
	if script.Config.JavaVuser.JDKHome != "/row/jdk" || script.Config.JavaVuser.JDKSelection != "custom" {
		t.Fatalf("java_vuser = %#v, want only jdk_home overlaid", script.Config.JavaVuser)
	}
}

func TestPartialUnlistedRunLogicIterationsIsIgnored(t *testing.T) {
	row := &RuntimeSettingsOverride{
		RunLogic:       &dsl.RunLogicConfig{Iterations: 10, WorkloadModel: "closed"},
		OverrideFields: []string{"run_logic.workload_model"},
	}
	if fields := resolveEffectiveOverrideFields(row); slices.Contains(fields, "run_logic.iterations") {
		t.Fatalf("resolveEffectiveOverrideFields = %q, want no run_logic.iterations", fields)
	}
	if runtimeOverridesSpecifiesIterations(row) {
		t.Fatal("runtimeOverridesSpecifiesIterations = true for an unlisted iterations value")
	}
	script := &dsl.Script{Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 3}}}
	if err := applyRuntimeOverrides(script, row); err != nil {
		t.Fatal(err)
	}
	if script.Config.RunLogic.Iterations != 3 || script.Config.RunLogic.WorkloadModel != "closed" {
		t.Fatalf("run_logic = %#v, want iterations 3 kept and workload_model applied", script.Config.RunLogic)
	}

	// A pinned count on a partial row with a run_logic section lists its path.
	pinned := setRuntimeSettingsIteration(row, 7)
	if !slices.Contains(pinned.OverrideFields, "run_logic.iterations") {
		t.Fatalf("pinned.OverrideFields = %q, want run_logic.iterations listed", pinned.OverrideFields)
	}
	if slices.Contains(row.OverrideFields, "run_logic.iterations") {
		t.Fatal("setRuntimeSettingsIteration modified the caller's row")
	}
	if value, present := runtimeSettingsIterationValue(pinned); !present || value != 7 {
		t.Fatalf("runtimeSettingsIterationValue(pinned) = %d, %v; want 7, true", value, present)
	}
	script = &dsl.Script{Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 3}}}
	if err := applyRuntimeOverrides(script, pinned); err != nil {
		t.Fatal(err)
	}
	if script.Config.RunLogic.Iterations != 7 {
		t.Fatalf("pinned iterations = %d, want 7", script.Config.RunLogic.Iterations)
	}
	// A v1 row stays v1.
	if v1 := setRuntimeSettingsIteration(&RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{}}, 4); len(v1.OverrideFields) != 0 {
		t.Fatalf("v1 pinned OverrideFields = %q, want none", v1.OverrideFields)
	}
}

func TestPartialBrowserCredentialOverrideFields(t *testing.T) {
	for _, spelling := range []string{"browser.", "browser_config."} {
		t.Run(spelling, func(t *testing.T) {
			row := &RuntimeSettingsOverride{
				BrowserConfig: &dsl.BrowserConfig{
					Proxy:           dsl.BrowserProxyConfig{Server: "http://proxy.example.test:3128", Username: "proxy-user", Password: "proxy-pass"},
					HTTPCredentials: dsl.BrowserHTTPCredentials{Username: "unlisted-user", Password: "basic-pass"},
				},
				OverrideFields: []string{
					spelling + "proxy.username",
					spelling + "proxy.password",
					spelling + "http_credentials.password",
					spelling + "storage_state",
				},
			}
			protected, values, err := protectRuntimeOverrideSecrets("browser-scope", 0, nil, row, false)
			if err != nil {
				t.Fatalf("protectRuntimeOverrideSecrets: %v", err)
			}
			b := protected.BrowserConfig
			for name, leaf := range map[string]string{"proxy.username": b.Proxy.Username, "proxy.password": b.Proxy.Password, "http_credentials.password": b.HTTPCredentials.Password} {
				if !strings.HasPrefix(leaf, "{{secret.") {
					t.Fatalf("listed %s = %q, want a sealed reference", name, leaf)
				}
			}
			if b.Proxy.Server != "" || b.HTTPCredentials.Username != "" {
				t.Fatalf("unlisted browser leaves survived protection: %#v", b)
			}
			plain := make([]string, 0, len(values))
			for _, value := range values {
				plain = append(plain, value)
			}
			slices.Sort(plain)
			if !slices.Equal(plain, []string{"basic-pass", "proxy-pass", "proxy-user"}) {
				t.Fatalf("sealed values = %q, want the three listed credentials", plain)
			}

			masked := maskRuntimeSettings(row)
			if masked.BrowserConfig.Proxy.Password != scrub.Redacted || masked.BrowserConfig.HTTPCredentials.Password != scrub.Redacted {
				t.Fatalf("masked browser = %#v, want passwords redacted", masked.BrowserConfig)
			}
			restored := reconcileGroupRuntimeSecrets(masked, row)
			if restored.BrowserConfig.Proxy.Password != "proxy-pass" || restored.BrowserConfig.HTTPCredentials.Password != "basic-pass" {
				t.Fatalf("restored browser = %#v, want the prior passwords", restored.BrowserConfig)
			}

			script := &dsl.Script{Protocol: "browser", Config: dsl.ScriptConfig{Browser: dsl.BrowserConfig{
				Engine:       "chromium",
				StorageState: "{{secret.project_state}}",
				Proxy:        dsl.BrowserProxyConfig{Server: "http://script-proxy:1", Password: "script-pass"},
			}}}
			if err := applyRuntimeOverrides(script, row); err != nil {
				t.Fatal(err)
			}
			got := script.Config.Browser
			if got.StorageState != "" {
				t.Fatalf("listed empty storage_state = %q, want it cleared", got.StorageState)
			}
			if got.Proxy.Password != "proxy-pass" || got.Proxy.Server != "http://script-proxy:1" || got.Engine != "chromium" {
				t.Fatalf("applied browser = %#v, want listed leaves applied and unlisted ones kept", got)
			}
		})
	}
}

func TestPartialNetworkFromToOverrideFields(t *testing.T) {
	row := &RuntimeSettingsOverride{
		Network:        &dsl.NetworkConfig{From: "loadtest@example.test", To: []string{"a@example.test", "b@example.test"}, Host: "unlisted"},
		OverrideFields: []string{"network.from", "network.to"},
	}
	script := &dsl.Script{Config: dsl.ScriptConfig{Network: dsl.NetworkConfig{Host: "smtp.example.test", From: "script@example.test", To: []string{"old@example.test"}}}}
	if err := applyRuntimeOverrides(script, row); err != nil {
		t.Fatal(err)
	}
	n := script.Config.Network
	if n.From != "loadtest@example.test" || !slices.Equal(n.To, []string{"a@example.test", "b@example.test"}) || n.Host != "smtp.example.test" {
		t.Fatalf("network = %#v, want from/to applied and host kept", n)
	}
	merged := mergeRuntimeSettings(cloneRuntimeSettings(row), &RuntimeSettingsOverride{
		Network:        &dsl.NetworkConfig{},
		OverrideFields: []string{"network.to"},
	})
	script = &dsl.Script{Config: dsl.ScriptConfig{Network: dsl.NetworkConfig{Host: "smtp.example.test", To: []string{"old@example.test"}}}}
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if script.Config.Network.From != "loadtest@example.test" || len(script.Config.Network.To) != 0 {
		t.Fatalf("merged network = %#v, want root from and the group's cleared to", script.Config.Network)
	}
}
