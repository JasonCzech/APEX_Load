package api

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
)

func observerOverlapGroup(name string, usernames ...string) TestGroup {
	identities := make([]dsl.BrowserIdentity, len(usernames))
	for i, username := range usernames {
		identities[i] = dsl.BrowserIdentity{Username: username, StorageState: "{{secret.state}}"}
	}
	return TestGroup{Name: name, Protocol: "browser", Role: GroupRoleObserver, script: &dsl.Script{Protocol: "browser",
		Config: dsl.ScriptConfig{Browser: dsl.BrowserConfig{Session: &dsl.BrowserSessionConfig{Strategy: dsl.BrowserSessionStorageStatePool, Identities: identities}}}}}
}

// Launch preflight warns when an observer's user also signs in as load, in a
// list parameter or a data source (inline, base64 or a file asset), or as
// another observer group's user; disjoint pools pass quietly.
func TestObserverIdentityOverlapLaunchWarnings(t *testing.T) {
	root := t.TempDir()
	if err := fileasset.RegisterRoot(root); err != nil {
		t.Fatal(err)
	}
	usersFile := filepath.Join(root, "load-users.csv")
	if err := os.WriteFile(usersFile, []byte("username,password\nload1@acme.test,x\n\"perf3@acme.test\",y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	load := TestGroup{Name: "load", Protocol: "http", script: &dsl.Script{Protocol: "http",
		Parameters: []dsl.Parameter{{Name: "user", Type: "list", Values: []string{"load2@acme.test", "PERF1@acme.test"}}},
		DataSources: []dsl.DataSource{
			{Name: "inline", Type: "csv", InlineData: "username\nload3@acme.test\nperf2@acme.test\n"},
			{Name: "encoded", Type: "csv", Encoding: "base64", InlineData: base64.StdEncoding.EncodeToString([]byte("perf4@acme.test\tsecret"))},
			{Name: "file", Type: "csv", Path: usersFile},
			{Name: "missing", Type: "csv", Path: filepath.Join(root, "missing.csv")},
		}}}
	observers := observerOverlapGroup("observers", "perf1@acme.test", "perf2@acme.test", "perf3@acme.test", "perf4@acme.test", "perf9@acme.test")
	second := observerOverlapGroup("second observers", "perf9@acme.test", "perf10@acme.test")
	warnings := observerIdentityOverlapLaunchWarnings([]TestGroup{observers, load, second})
	if len(warnings) != 2 {
		t.Fatalf("warnings = %+v", warnings)
	}
	byOther := map[string]LaunchConflict{}
	for _, warning := range warnings {
		if warning.Code != "observer_identity_overlap" || warning.Severity != "warning" || warning.ResourceID != "observers" {
			t.Fatalf("warning = %+v", warning)
		}
		for _, other := range []string{`group "load"`, `group "second observers"`} {
			if strings.Contains(warning.Message, other) {
				byOther[other] = warning
			}
		}
	}
	if got := byOther[`group "load"`].Message; !strings.Contains(got, `shares users with group "load": perf1@acme.test, perf2@acme.test, perf3@acme.test, perf4@acme.test.`) {
		t.Fatalf("load overlap = %q", got)
	}
	if got := byOther[`group "second observers"`].Message; !strings.Contains(got, `shares users with group "second observers": perf9@acme.test.`) {
		t.Fatalf("observer overlap = %q", got)
	}
	if warnings := observerIdentityOverlapLaunchWarnings([]TestGroup{observerOverlapGroup("observers", "obs1@acme.test"), load}); len(warnings) != 0 {
		t.Fatalf("disjoint pools warned: %+v", warnings)
	}
	if warnings := observerIdentityOverlapLaunchWarnings([]TestGroup{load}); warnings != nil {
		t.Fatalf("a run without observers warned: %+v", warnings)
	}
}

// One warning names at most five users and counts the rest.
func TestObserverIdentityOverlapBoundsNamedUsers(t *testing.T) {
	usernames := []string{"u1@a.test", "u2@a.test", "u3@a.test", "u4@a.test", "u5@a.test", "u6@a.test", "u7@a.test"}
	load := TestGroup{Name: "load", script: &dsl.Script{Parameters: []dsl.Parameter{{Name: "user", Type: "list", Values: usernames}}}}
	warnings := observerIdentityOverlapLaunchWarnings([]TestGroup{observerOverlapGroup("observers", usernames...), load})
	if len(warnings) != 1 || !strings.Contains(warnings[0].Message, "u5@a.test and 2 more.") || strings.Contains(warnings[0].Message, "u6@a.test") {
		t.Fatalf("warnings = %+v", warnings)
	}
}

// The scenario builder's launch review carries the warning.
func TestPreflightLaunchWarnsWhenObserversShareLoadUsers(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	runner.StoreScript(&dsl.Script{
		ID: "observer-script", Name: "Observer", Protocol: "browser", Version: "1.0.0",
		Config: dsl.ScriptConfig{BaseURL: "https://acme.lightning.force.com", Browser: dsl.BrowserConfig{Session: &dsl.BrowserSessionConfig{
			Strategy:   dsl.BrowserSessionStorageStatePool,
			Identities: []dsl.BrowserIdentity{{Username: "perf1@acme.test", StorageState: "{{secret.sf_state_1}}"}},
		}}},
		Actions: []dsl.Action{{Name: "Home", Type: "browser_navigate", Target: "/lightning/page/home"}},
	})
	runner.StoreScript(&dsl.Script{
		ID: "load-script", Name: "Load", Protocol: "http", Version: "1.0.0",
		Config:     dsl.ScriptConfig{BaseURL: "https://acme.my.salesforce.com"},
		Parameters: []dsl.Parameter{{Name: "user", Type: "list", Values: []string{"perf1@acme.test", "load1@acme.test"}}},
		Actions:    []dsl.Action{{Name: "Query", Type: "request", Method: "GET", Target: "/services/data/v61.0/query?q={{user}}"}},
	})
	preflight, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: CreateTestRequest{
		Name: "Observed load", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "observers", ScriptID: "observer-script", VUsers: 1}, {Name: "load", ScriptID: "load-script", VUsers: 2}},
	}})
	if err != nil {
		t.Fatalf("PreflightLaunch: %v", err)
	}
	for _, warning := range preflight.Warnings {
		if warning.Code == "observer_identity_overlap" && strings.Contains(warning.Message, `Observer group "observers" shares users with group "load": perf1@acme.test.`) {
			return
		}
	}
	t.Fatalf("warnings = %+v", preflight.Warnings)
}

func storeAppiumObserverScripts(runner *TestRunner) {
	runner.StoreScript(&dsl.Script{
		ID: "ipad-script", Name: "iPad search", Protocol: "appium", Version: "1.0.0",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    "http://127.0.0.1:4723",
			Capabilities: map[string]any{"platformName": "iOS", "appium:bundleId": "com.example.search"},
		}},
		Actions: []dsl.Action{{Name: "Search", Type: "appium_tap", Target: "Search"}},
	})
	runner.StoreScript(&dsl.Script{
		ID: "api-script", Name: "API", Protocol: "http", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions: []dsl.Action{{Name: "Query", Type: "request", Method: "GET", Target: "/search"}},
	})
}

// An Appium group may be an observer; one left without a role is still a
// load group of any size, as stored scenarios expect.
func TestAppiumGroupAcceptsExplicitObserverRole(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	storeAppiumObserverScripts(runner)
	preflight, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: CreateTestRequest{
		Name: "Device under load", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "ipad", ScriptID: "ipad-script", VUsers: 1, Role: "observer"}, {Name: "load", ScriptID: "api-script", VUsers: 20}},
	}})
	if err != nil {
		t.Fatalf("PreflightLaunch: %v", err)
	}
	for _, warning := range preflight.Warnings {
		if warning.Code == "appium_load_group_resizable" {
			t.Fatalf("an observer device group was warned about: %+v", warning)
		}
	}
	if _, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: CreateTestRequest{
		Name: "Too many devices", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "ipad", ScriptID: "ipad-script", VUsers: observerMaxVUsers + 1, Role: "observer"}},
	}}); err == nil || !strings.Contains(err.Error(), "capped at") {
		t.Fatalf("an observer device group over the cap: %v", err)
	}
}

// An observer group that names no vusers (an API or apexctl request)
// gets one virtual user for an Appium script, since each opens a session on
// the same device, and keeps the browser canary density for a browser one.
func TestAppiumObserverWithoutVUsersGetsOneDevice(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	storeAppiumObserverScripts(runner)
	runner.StoreScript(&dsl.Script{
		ID: "browser-script", Name: "Home page", Protocol: "browser", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://app.example.test"},
		Actions: []dsl.Action{{Name: "Home", Type: "browser_navigate", Target: "/"}},
	})
	test, err := runner.CreateTest(CreateTestRequest{
		Name: "Device under load", Duration: "5m",
		Groups: []CreateGroupEntry{
			{Name: "ipad", ScriptID: "ipad-script", Role: "observer"},
			{Name: "browser", ScriptID: "browser-script", Role: "observer"},
			{Name: "load", ScriptID: "api-script", VUsers: 20},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	sizes := map[string]int{}
	for _, group := range test.Groups {
		sizes[group.Name] = group.VUsers
	}
	if sizes["ipad"] != 1 || sizes["browser"] != observerDefaultVUsers || sizes["load"] != 20 {
		t.Fatalf("group sizes = %v, want ipad 1, browser %d, load 20", sizes, observerDefaultVUsers)
	}
}

func TestAppiumGroupWithoutRoleStaysLoad(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	storeAppiumObserverScripts(runner)
	preflight, err := runner.PreflightLaunch(LaunchPreflightRequest{CreateTestRequest: CreateTestRequest{
		Name: "Stored device group", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "ipads", ScriptID: "ipad-script", VUsers: 10}},
	}})
	if err != nil {
		t.Fatalf("a role-less Appium group with 10 VUsers: %v", err)
	}
	for _, warning := range preflight.Warnings {
		if warning.Code == "appium_load_group_resizable" {
			t.Fatalf("a fixed-size test warned about resizing: %+v", warning)
		}
	}
	if len(preflight.Warnings) > 0 {
		t.Logf("other warnings: %+v", preflight.Warnings)
	}
}

// When goal scaling can resize load groups, an Appium load group is warned
// about: each VUser it gains or loses opens or closes a device session.
func TestPreflightWarnsAboutResizableAppiumLoadGroup(t *testing.T) {
	test := &ManagedTest{ScenarioMode: "goal_oriented", Groups: []TestGroup{
		{Name: "ipads", Protocol: "appium", Role: GroupRoleLoad},
		{Name: "watcher", Protocol: "appium", Role: GroupRoleObserver},
		{Name: "load", Protocol: "http", Role: GroupRoleLoad},
	}}
	warnings := appiumLoadGroupLaunchWarnings(test)
	if len(warnings) != 1 || warnings[0].ResourceID != "ipads" || warnings[0].Severity != "warning" || !strings.Contains(warnings[0].Message, "role to observer") {
		t.Fatalf("warnings = %+v", warnings)
	}
	test.ScenarioMode = "vuser_driven"
	if warnings := appiumLoadGroupLaunchWarnings(test); len(warnings) != 0 {
		t.Fatalf("a fixed-size test: %+v", warnings)
	}
	test.TrafficProfile = &TrafficProfile{}
	if warnings := appiumLoadGroupLaunchWarnings(test); len(warnings) != 0 {
		t.Fatalf("an empty traffic profile: %+v", warnings)
	}
	test.TrafficProfile = &TrafficProfile{Mappings: []TrafficProfileMapping{{GroupName: "load"}}}
	if warnings := appiumLoadGroupLaunchWarnings(test); len(warnings) != 0 {
		t.Fatalf("a traffic profile that maps only the HTTP group: %+v", warnings)
	}
	test.TrafficProfile = &TrafficProfile{Mappings: []TrafficProfileMapping{{GroupName: "load"}, {GroupName: "ipads"}}}
	if warnings := appiumLoadGroupLaunchWarnings(test); len(warnings) != 1 || warnings[0].ResourceID != "ipads" {
		t.Fatalf("a traffic profile that maps the Appium group: %+v", warnings)
	}
	// A profile resizes an observer it maps too, whatever its script.
	test.Groups = append(test.Groups, TestGroup{Name: "canary", Protocol: "browser", Role: "canary"})
	test.TrafficProfile = &TrafficProfile{Mappings: []TrafficProfileMapping{{GroupName: "Watcher"}, {GroupName: "canary"}}}
	warnings = appiumLoadGroupLaunchWarnings(test)
	if len(warnings) != 2 || warnings[0].ResourceID != "watcher" || warnings[1].ResourceID != "canary" ||
		warnings[0].Code != "observer_group_profile_mapped" || !strings.Contains(warnings[0].Message, "above 5 VUsers") {
		t.Fatalf("a traffic profile that maps observers: %+v", warnings)
	}
	test.ScenarioMode = "goal_oriented"
	test.TrafficProfile = nil
	for _, warning := range appiumLoadGroupLaunchWarnings(test) {
		if warning.Code == "observer_group_profile_mapped" {
			t.Fatalf("goal-based scaling leaves observers alone: %+v", warning)
		}
	}
}
