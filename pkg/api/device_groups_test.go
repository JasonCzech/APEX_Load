package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// markerUDID is a udid no message may contain.
const markerUDID = "00008110-000A1B2C3D4E801E"

func deviceListScript(id, name string, devices ...dsl.AppiumDevice) *dsl.Script {
	return &dsl.Script{
		ID: id, Name: name, Protocol: "appium", Version: "1.0.0",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    "http://user:{{secret.hub_key}}@appium.test:4723/wd/hub",
			Capabilities: map[string]any{"platformName": "Android", "appium:appPackage": "com.example.search"},
			Devices:      devices,
		}},
		Actions: []dsl.Action{{Name: "Search", Type: "appium_tap", Target: "id=search"}},
	}
}

func namedDevices(count int) []dsl.AppiumDevice {
	devices := make([]dsl.AppiumDevice, count)
	for index := range devices {
		devices[index].Name = fmt.Sprintf("Pixel %d", index+1)
	}
	return devices
}

func devicesOverride(devices ...dsl.AppiumDevice) *RuntimeSettingsOverride {
	return &RuntimeSettingsOverride{
		Appium:         &dsl.AppiumConfig{Devices: devices},
		OverrideFields: []string{"appium.devices"},
	}
}

func newDeviceGroupRunner(t *testing.T, scripts ...*dsl.Script) *TestRunner {
	t.Helper()
	runner := NewTestRunner(20, NewHub(), nil)
	runner.StoreScript(httpScript("load", "Load"))
	for _, script := range scripts {
		runner.StoreScript(script)
	}
	return runner
}

func deviceRunRequest(groups ...CreateGroupEntry) CreateTestRequest {
	return CreateTestRequest{Name: "Device matrix", Duration: "5m", Groups: groups}
}

func requireErrorSays(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one with %q", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error = %q, want it to say %q", err, part)
		}
	}
	if strings.Contains(err.Error(), markerUDID) {
		t.Fatalf("error names the udid: %q", err)
	}
}

func TestDeviceGroupVUserCountMustMatchDevices(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(3)...))
	create := func(entry CreateGroupEntry) (*ManagedTest, error) {
		entry.Name, entry.ScriptID = "Phones", "phones"
		return runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 1}, entry))
	}
	for name, count := range map[string]int{"omitted": 0, "the same": 3} {
		test, err := create(CreateGroupEntry{VUsers: count})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if group := test.Groups[1]; group.VUsers != 3 || group.Role != GroupRoleObserver || test.TotalVUsers != 4 {
			t.Fatalf("%s: %d VUsers, role %q, %d in all; want 3 observers and 4", name, group.VUsers, group.Role, test.TotalVUsers)
		}
	}
	_, err := create(CreateGroupEntry{VUsers: 5})
	requireErrorSays(t, err, `group[1] "Phones": the device list names 3 devices but the group has 5 VUsers; use 3, or leave the count out`)

	// The group's own list replaces the script's as a whole.
	test, err := create(CreateGroupEntry{RuntimeSettings: devicesOverride(dsl.AppiumDevice{Name: "Galaxy S24"})})
	if err != nil {
		t.Fatal(err)
	}
	if got := dsl.AppiumDevices(test.Groups[1].script); test.Groups[1].VUsers != 1 || len(got) != 1 || got[0].Name != "Galaxy S24" {
		t.Fatalf("overridden: %d VUsers on %+v", test.Groups[1].VUsers, got)
	}
	_, err = create(CreateGroupEntry{VUsers: 3, RuntimeSettings: devicesOverride(dsl.AppiumDevice{Name: "Galaxy S24"})})
	requireErrorSays(t, err, "names 1 device but the group has 3 VUsers")

	// An empty list means none: the count and the role are free again.
	test, err = create(CreateGroupEntry{VUsers: 7, RuntimeSettings: devicesOverride()})
	if err != nil {
		t.Fatal(err)
	}
	if group := test.Groups[1]; group.VUsers != 7 || group.Role != GroupRoleLoad || isDeviceGroup(group) {
		t.Fatalf("emptied: %d VUsers, role %q, device group %t", group.VUsers, group.Role, isDeviceGroup(group))
	}
	// A partial row for another Appium field leaves the list alone.
	timeout := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{SessionTimeoutMs: 90000}, OverrideFields: []string{"appium.session_timeout_ms"}}
	if test, err = create(CreateGroupEntry{RuntimeSettings: timeout}); err != nil || test.Groups[1].VUsers != 3 {
		t.Fatalf("partial row: %v, %+v", err, test)
	}
	// The run's own layer sits between the two.
	req := deviceRunRequest(CreateGroupEntry{ScriptID: "phones"})
	req.RuntimeSettings = devicesOverride(namedDevices(2)...)
	if test, err = runner.CreateTest(req); err != nil || test.Groups[0].VUsers != 2 {
		t.Fatalf("scenario layer: %v, %+v", err, test)
	}
}

func TestDeviceListAndUDIDCapabilityFromDifferentLayersConflict(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones"))
	req := deviceRunRequest(CreateGroupEntry{ScriptID: "phones", RuntimeSettings: devicesOverride(namedDevices(2)...)})
	if _, err := runner.CreateTest(req); err != nil {
		t.Fatalf("a list from an override alone: %v", err)
	}
	req.RuntimeSettings = &RuntimeSettingsOverride{
		Appium:         &dsl.AppiumConfig{Capabilities: map[string]any{"appium:udid": markerUDID}},
		OverrideFields: []string{"appium.capabilities"},
	}
	_, err := runner.CreateTest(req)
	requireErrorSays(t, err, "config.appium.devices")
}

func TestGroupEditKeepsTheDeviceCount(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(2)...))
	test, err := server.runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "phones"}))
	if err != nil {
		t.Fatal(err)
	}
	edit := func(devices ...dsl.AppiumDevice) error {
		_, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Phones", mustGroupSettingsRevision(t, server.runner, test.ID, "Phones"),
			devicesOverride(devices...), []string{"appium"})
		return err
	}
	requireErrorSays(t, edit(namedDevices(3)...), "names 3 devices but the group has 2 VUsers")
	if err := edit(dsl.AppiumDevice{Name: "Galaxy S24"}, dsl.AppiumDevice{Name: "Galaxy A55"}); err != nil {
		t.Fatalf("a list of the same length: %v", err)
	}
	managed, _ := server.runner.GetTest(test.ID)
	if got := dsl.AppiumDevices(managed.Groups[0].script); len(got) != 2 || got[1].Name != "Galaxy A55" {
		t.Fatalf("devices after the edit = %+v", got)
	}
}

func TestDuplicateUDIDAcrossGroupsIsRejected(t *testing.T) {
	marked := dsl.AppiumDevice{Name: "Pixel 8", UDID: markerUDID}
	onlyUDID := deviceListScript("cap-phone", "Capability phone")
	onlyUDID.Config.Appium.Capabilities["appium:udid"] = markerUDID
	otherServer := deviceListScript("elsewhere", "Elsewhere", marked)
	otherServer.Config.Appium.ServerURL = "http://appium.test:4724"
	samePort := deviceListScript("same-port", "Same port", marked)
	samePort.Config.Appium.ServerURL = "http://APPIUM.test:4723/"
	secret := deviceListScript("secret", "Secret", dsl.AppiumDevice{UDID: "{{secret.phone}}"})
	server, _ := newRuntimeOverrideTestServer(t)
	runner := server.runner
	for _, script := range []*dsl.Script{
		onlyUDID, otherServer, samePort, secret,
		deviceListScript("phones", "Phones", dsl.AppiumDevice{Name: "Pixel 7"}, marked),
		deviceListScript("others", "Others", namedDevices(2)...),
	} {
		runner.StoreScript(script)
	}
	pair := func(first, second string) []CreateGroupEntry {
		return []CreateGroupEntry{{Name: "First", ScriptID: first}, {Name: "Second", ScriptID: second, VUsers: map[bool]int{true: 1}[second == "cap-phone"]}}
	}
	save := func(name string, groups []CreateGroupEntry) error {
		_, err := runner.StoreScenario(CreateScenarioRequest{Name: name, Duration: "5m", Groups: groups})
		return err
	}
	for second, says := range map[string]string{
		"same-port": `device 2 of group "First" and device 1 of group "Second" are the same device`,
		"cap-phone": `device 2 of group "First" and group "Second" are the same device`,
	} {
		_, err := runner.CreateTest(deviceRunRequest(pair("phones", second)...))
		requireErrorSays(t, err, says)
		requireErrorSays(t, save("save "+second, pair("phones", second)), says)
	}
	for _, second := range []string{"elsewhere", "others", "secret"} {
		if _, err := runner.CreateTest(deviceRunRequest(pair("phones", second)...)); err != nil {
			t.Fatalf("%s: %v", second, err)
		}
		if err := save("save "+second, pair("phones", second)); err != nil {
			t.Fatalf("save %s: %v", second, err)
		}
	}
	// Two groups without a list may name one phone, as they always could.
	listless := []CreateGroupEntry{{Name: "First", ScriptID: "cap-phone", VUsers: 1}, {Name: "Second", ScriptID: "cap-phone", VUsers: 1}}
	if _, err := runner.CreateTest(deviceRunRequest(listless...)); err != nil {
		t.Fatalf("two listless groups: %v", err)
	}

	test, err := runner.CreateTest(deviceRunRequest(pair("phones", "others")...))
	if err != nil {
		t.Fatal(err)
	}
	_, err = runner.UpdateTestGroupRuntimeSettings(test.ID, "Second", mustGroupSettingsRevision(t, runner, test.ID, "Second"),
		devicesOverride(marked, dsl.AppiumDevice{Name: "Pixel 1"}), []string{"appium"})
	requireErrorSays(t, err, `device 2 of group "First" and device 1 of group "Second" are the same device`)
}

func TestAppiumServerKeyIsHostAndPort(t *testing.T) {
	for url, want := range map[string]string{
		"http://Appium.test/wd/hub":                 "appium.test:80",
		"https://user:{{secret.K}}@hub.test./x?a=b": "hub.test:443",
		"http://u:p@ss@10.0.0.1:04723":              "10.0.0.1:4723",
		"http://{{secret.HOST}}:4723":               "",
		"appium.test:4723":                          "",
	} {
		if got := appiumServerKey(url); got != want {
			t.Errorf("appiumServerKey(%q) = %q, want %q", url, got, want)
		}
	}
}

// An edit that gives a group of a shaped scenario a device list drops the
// shape's stages with a warning, as creating the run does.
func TestGroupEditDropsLoadShapeStages(t *testing.T) {
	stages := []storage.LoadStage{{Type: "ramp_up", Duration: "1m", TargetVUsers: 2}, {Type: "hold", Duration: "4m", TargetVUsers: 2}}
	entry := CreateGroupEntry{Name: "Phones", ScriptID: "phones", Role: GroupRoleObserver, VUsers: 2, Stages: stages}
	shape := "ramp-up-hold"
	sweep := &GoalConfig{WorkloadShapeConfig: &WorkloadShapeConfig{CapacitySweep: &CapacitySweepConfig{Group: "Load", Levels: []float64{2, 4}, WarmupDuration: "30s", MeasureDuration: "1m"}}}
	for name, tc := range map[string]struct {
		shape   *string
		goal    *GoalConfig
		refused bool
	}{
		"the scenario's shape": {shape: &shape},
		"the run's goal":       {goal: sweep},
		"no shape":             {refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			server.runner.StoreScript(deviceListScript("phones", "Phones"))
			server.runner.StoreScript(httpScript("load", "Load"))
			request := deviceRunRequest(CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4}, entry)
			request.GoalConfig = tc.goal
			if tc.goal == nil {
				scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "Nightly", Duration: "5m", WorkloadShapeID: tc.shape, Groups: request.Groups})
				if err != nil {
					t.Fatal(err)
				}
				request = CreateTestRequest{Name: "Nightly run", ScenarioID: scenario.ID}
			}
			test, err := server.runner.CreateTest(request)
			if err != nil {
				t.Fatal(err)
			}
			if tc.goal != nil {
				// Its scenario may be gone by the time of the edit.
				server.runner.mu.Lock()
				delete(server.runner.scenarios, server.runner.tests[test.ID].ScenarioID)
				server.runner.mu.Unlock()
			}
			if group := test.Groups[1]; len(group.Stages) != 2 || group.RampUp != "1m0s" {
				t.Fatalf("before the edit: %d stages, ramp %q", len(group.Stages), group.RampUp)
			}
			edit := func(settings *RuntimeSettingsOverride, field string) error {
				_, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Phones", mustGroupSettingsRevision(t, server.runner, test.ID, "Phones"), settings, []string{field})
				return err
			}
			err = edit(devicesOverride(namedDevices(2)...), "appium")
			if tc.refused {
				requireErrorSays(t, err, "device list", "stages")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			warned := func() bool {
				managed, _ := server.runner.GetTest(test.ID)
				group := managed.Groups[1]
				if len(group.Stages) != 0 || group.RampUp != "" || group.VUsers != 2 || group.DeviceCount != 2 {
					t.Fatalf("after the edit: %d stages, ramp %q, %d VUsers, %d devices", len(group.Stages), group.RampUp, group.VUsers, group.DeviceCount)
				}
				return managed.RuntimeSettingsReview != nil && slices.ContainsFunc(managed.RuntimeSettingsReview.Findings, func(finding RuntimeSettingsFinding) bool {
					return finding.ID == "device_list_stages_dropped" && finding.Group == "Phones"
				})
			}
			if !warned() {
				t.Fatal("the edit dropped the stages without a warning")
			}
			// A later edit of something else keeps the warning.
			if err := edit(&RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 3000}}, "pacing"); err != nil {
				t.Fatal(err)
			}
			if !warned() {
				t.Fatal("the next edit lost the warning")
			}
		})
	}
}

func TestRampsWithoutStagesKeepsTheGroupsOwn(t *testing.T) {
	stages := []storage.LoadStage{{Type: "ramp_up", Duration: "1m", TargetVUsers: 2}, {Type: "ramp_down", Duration: "30s"}}
	for _, tc := range []struct {
		group    TestGroup
		up, down string
	}{
		{TestGroup{RampUp: "1m0s", RampDown: "30s", Stages: stages}, "", ""},
		{TestGroup{RampUp: "10s", RampDown: "5s", Stages: stages}, "10s", "5s"},
		{TestGroup{RampUp: "10s", RampDown: "5s"}, "10s", "5s"},
	} {
		if up, down := rampsWithoutStages(tc.group); up != tc.up || down != tc.down {
			t.Errorf("ramps %q and %q with %d stages: %q and %q", tc.group.RampUp, tc.group.RampDown, len(tc.group.Stages), up, down)
		}
	}
}

func holdStages(vusers int) []storage.LoadStage {
	return []storage.LoadStage{{Type: "hold", Duration: "5m", TargetVUsers: vusers}}
}

func TestDeviceGroupRejectsOwnStagesAndOpenWorkload(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(2)...))
	load := CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4, Stages: holdStages(4)}
	phones := CreateGroupEntry{Name: "Phones", ScriptID: "phones"}
	if test, err := runner.CreateTest(deviceRunRequest(load, phones)); err != nil || len(test.Groups[0].Stages) != 1 {
		t.Fatalf("another group's stages: %v", err)
	}

	staged := phones
	staged.Stages = holdStages(2)
	_, err := runner.CreateTest(deviceRunRequest(load, staged))
	requireErrorSays(t, err, `group[1] "Phones"`, "device list", "stages")
	atOnce := phones
	atOnce.InitStrategy = "at_once"
	_, err = runner.CreateTest(deviceRunRequest(load, atOnce))
	requireErrorSays(t, err, "device list", "at_once")
	open := phones
	open.RuntimeSettings = &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{WorkloadModel: "open"}, OverrideFields: []string{"run_logic.workload_model"}}
	_, err = runner.CreateTest(deviceRunRequest(load, open))
	requireErrorSays(t, err, "device list", "closed workload")

	sweep := func(group string) *GoalConfig {
		return &GoalConfig{WorkloadShapeConfig: &WorkloadShapeConfig{CapacitySweep: &CapacitySweepConfig{
			Group: group, Levels: []float64{2, 4}, WarmupDuration: "30s", MeasureDuration: "1m",
		}}}
	}
	plainLoad := CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4}
	swept := deviceRunRequest(plainLoad, phones)
	swept.GoalConfig = sweep("Phones")
	_, err = runner.CreateTest(swept)
	requireErrorSays(t, err, `group "Phones" has a device list`, "capacity sweep")
	onlyPhones := deviceRunRequest(phones)
	onlyPhones.GoalConfig = sweep("")
	_, err = runner.CreateTest(onlyPhones)
	requireErrorSays(t, err, "capacity sweep", "device list")

	droppedWarnings := func(test *ManagedTest) int {
		count := 0
		if test.RuntimeSettingsReview != nil {
			for _, finding := range test.RuntimeSettingsReview.Findings {
				if finding.ID == "device_list_stages_dropped" && finding.Group == "Phones" {
					count++
				}
			}
		}
		return count
	}
	swept.GoalConfig = sweep("")
	test, err := runner.CreateTest(swept)
	if err != nil {
		t.Fatalf("an unnamed sweep: %v", err)
	}
	if len(test.Groups[0].Stages) == 0 || len(test.Groups[1].Stages) != 0 || test.Groups[1].VUsers != 2 || droppedWarnings(test) != 1 {
		t.Fatalf("an unnamed sweep: load stages %d, phone stages %d, %d phones, %d warnings", len(test.Groups[0].Stages), len(test.Groups[1].Stages), test.Groups[1].VUsers, droppedWarnings(test))
	}
	asLoad := phones
	asLoad.Role = GroupRoleLoad
	loadSwept := deviceRunRequest(plainLoad, asLoad)
	loadSwept.GoalConfig = sweep("")
	_, err = runner.CreateTest(loadSwept)
	requireErrorSays(t, err, "device list", "stages")

	// A scenario with a load shape: its stages are not the author's.
	shape := "ramp-up-hold"
	draft := CreateScenarioRequest{Name: "Shaped", Duration: "5m", WorkloadShapeID: &shape, Groups: []CreateGroupEntry{load, staged}}
	scenario, err := runner.StoreScenario(draft)
	if err != nil {
		t.Fatalf("a shaped scenario: %v", err)
	}
	test, err = runner.CreateTest(CreateTestRequest{Name: "Shaped run", ScenarioID: scenario.ID})
	if err != nil || len(test.Groups[1].Stages) != 0 || droppedWarnings(test) != 1 {
		t.Fatalf("a shaped run: %v, %+v", err, test)
	}
	if _, err := runner.CreateTest(createTestRequestFromScenarioDraft(draft)); err != nil {
		t.Fatalf("a shaped draft: %v", err)
	}
	draft.Name, draft.WorkloadShapeID = "Unshaped", nil
	_, err = runner.StoreScenario(draft)
	requireErrorSays(t, err, "device list", "stages")
}

func TestAppiumObserverCapIsTwentyAtEverySite(t *testing.T) {
	browser := &dsl.Script{ID: "browser", Name: "Browser", Protocol: "browser", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions: []dsl.Action{{Name: "Home", Type: "browser_navigate", Target: "/"}}}
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones"), browser)
	for _, site := range []struct {
		script, protocol string
		limit            int
	}{{"phones", "appium", 20}, {"browser", "browser", 5}} {
		t.Run(site.protocol, func(t *testing.T) {
			live := &ManagedTest{ID: "live-" + site.protocol, Status: "RUNNING", Duration: time.Minute,
				Groups: []TestGroup{{Name: "watchers", Protocol: site.protocol, Role: GroupRoleObserver, VUsers: 1}}, TotalVUsers: 1}
			runner.mu.Lock()
			runner.tests[live.ID] = live
			runner.mu.Unlock()
			for _, count := range []int{site.limit, site.limit + 1} {
				_, created := runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "watchers", ScriptID: site.script, VUsers: count, Role: GroupRoleObserver}))
				_, _, adjusted := applyRuntimeAdjustmentRequest(live, RuntimeAdjustmentRequest{Groups: []RuntimeAdjustmentGroupRequest{{Name: "watchers", TargetDuration: "1m", TargetVUsers: &count}}})
				runner.mu.Lock()
				_, scaled := runner.buildVUserScaleProposalLocked(live, "watchers", count, time.Now(), launchWindowEvidence{})
				runner.mu.Unlock()
				for name, err := range map[string]error{"creation": created, "runtime adjustment": adjusted, "scale": scaled} {
					refused := err != nil && strings.Contains(err.Error(), fmt.Sprintf("%d VUsers", site.limit))
					if refused != (count > site.limit) {
						t.Errorf("%s at %d VUsers: %v", name, count, err)
					}
				}
			}
			live.TrafficProfile = &TrafficProfile{Mappings: []TrafficProfileMapping{{GroupName: "watchers"}}}
			warnings := appiumLoadGroupLaunchWarnings(live)
			if len(warnings) != 1 || !strings.Contains(warnings[0].Message, fmt.Sprintf("above %d VUsers", site.limit)) {
				t.Errorf("launch warning = %+v", warnings)
			}
		})
	}
}

func TestDeviceGroupInGoalRunWithSLAOnly(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(3)...))
	p95, target := 900.0, 25.0
	req := CreateTestRequest{Name: "CI", Duration: "5m", ScriptID: "phones", ScenarioMode: "goal_oriented", GoalConfig: &GoalConfig{P95LatencyMs: &p95}}
	test, err := runner.CreateTest(req)
	if err != nil {
		t.Fatal(err)
	}
	if test.Groups[0].VUsers != 3 || test.Groups[0].Role != GroupRoleObserver {
		t.Fatalf("group = %d VUsers, role %q", test.Groups[0].VUsers, test.Groups[0].Role)
	}
	req.GoalConfig = &GoalConfig{TargetAverageTPS: &target}
	_, err = runner.CreateTest(req)
	requireErrorSays(t, err, "target TPS", "device list")

	mixed := deviceRunRequest(CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 2}, CreateGroupEntry{Name: "Phones", ScriptID: "phones"})
	mixed.ScenarioMode, mixed.GoalConfig = "goal_oriented", &GoalConfig{TargetAverageTPS: &target}
	if _, err = runner.CreateTest(mixed); err != nil {
		t.Fatalf("beside a load group: %v", err)
	}
	mixed.Groups[1].Role = GroupRoleLoad
	_, err = runner.CreateTest(mixed)
	requireErrorSays(t, err, `group "Phones" has a device list`, "target TPS")
	mixed.GoalConfig = &GoalConfig{P95LatencyMs: &p95}
	if test, err = runner.CreateTest(mixed); err != nil || test.Groups[1].Role != GroupRoleLoad {
		t.Fatalf("a load-role device group without a target TPS: %v", err)
	}
}

// A target TPS set while the test runs is held to the rules of creation, at
// both entry points.
func TestLiveTargetTPSForDeviceGroups(t *testing.T) {
	const refused = "device list"
	for _, tc := range []struct {
		name, role, state, target, want string
		profile                         *TrafficProfile
	}{
		{name: "an observer device group", role: GroupRoleObserver, target: "Phones", want: refused},
		{name: "a load-role device group", role: GroupRoleLoad, target: "Phones", want: refused},
		{name: "another group, which it would share with", role: GroupRoleLoad, target: "Load", want: `group "Phones" has the load role`},
		{name: "another group beside an observer", role: GroupRoleObserver, target: "Load"},
		{name: "another group once it has ended", role: GroupRoleLoad, state: "ended", target: "Load"},
		{name: "another group under a TPS profile", role: GroupRoleLoad, target: "Load",
			profile: &TrafficProfile{RuntimeTarget: "tps", Mappings: []TrafficProfileMapping{{GroupName: "Load"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			runner := server.runner
			test := newDeviceShardRun(t, runner, &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 8)}, nil)
			p95, target := 900.0, 25.0
			test.ScenarioMode, test.GoalConfig, test.TrafficProfile = "goal_oriented", &GoalConfig{P95LatencyMs: &p95}, tc.profile
			test.Groups[1] = deviceRunGroup("Phones", 3)
			test.Groups[1].Role, test.Groups[1].RuntimeState = tc.role, tc.state
			test.distributedTestRuntime = distributedTestRuntime{}

			_, _, previewed := applyRuntimeAdjustmentRequest(test, RuntimeAdjustmentRequest{Groups: []RuntimeAdjustmentGroupRequest{{Name: tc.target, TargetTPS: &target}}})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"group":%q,"target_tps":25}`, tc.target)))
			request.SetPathValue("id", test.ID)
			server.handleUpdateGoalTarget(recorder, request)
			if tc.want == "" {
				if previewed != nil || recorder.Code != http.StatusOK {
					t.Fatalf("preview: %v; update: %d %s", previewed, recorder.Code, recorder.Body)
				}
				return
			}
			requireErrorSays(t, previewed, tc.want)
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != http.StatusBadRequest || !strings.Contains(body.Error, tc.want) {
				t.Fatalf("update: %d %s, %v", recorder.Code, recorder.Body, err)
			}
			if test.GoalConfig.TargetAverageTPS != nil || len(test.GoalTargets) != 0 {
				t.Fatalf("a refused target was kept: %+v, %v", test.GoalTargets, test.GoalConfig.TargetAverageTPS)
			}
		})
	}
}

func TestProfileRulesForDeviceGroups(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	runner := server.runner
	runner.StoreScript(httpScript("load", "Load"))
	runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(2)...))
	runner.StoreScript(deviceListScript("listless", "Listless"))
	minimum, maximum := 1, 10
	csvShape := csvDrivenShapeID
	for _, tc := range []struct {
		name, target, mode, mapped string
		goal                       *GoalConfig
		shape                      *string
		says                       string
	}{
		{name: "VUsers", target: "vusers", mode: "vuser_driven", mapped: "Phones", says: "a traffic profile cannot drive it"},
		{name: "TPS", target: "tps", mode: "goal_oriented", mapped: "Phones", goal: &GoalConfig{MinVUsers: &minimum, MaxVUsers: &maximum}, says: "a traffic profile cannot drive it"},
		{name: "CSV", target: "vusers", mode: "vuser_driven", mapped: "Checkout", shape: &csvShape, says: "a CSV-driven scenario cannot hold it"},
		{name: "VUsers beside", target: "vusers", mode: "vuser_driven", mapped: "Checkout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := testTrafficProfile(tc.target)
			profile.Mappings[0].GroupName = tc.mapped
			draft := CreateScenarioRequest{
				Name: "Profile " + tc.name, Duration: "10s", ScenarioMode: tc.mode, GoalConfig: tc.goal, WorkloadShapeID: tc.shape, TrafficProfile: profile,
				Groups: []CreateGroupEntry{{Name: "Checkout", ScriptID: "load", VUsers: 5}, {Name: "Phones", ScriptID: "phones"}},
			}
			_, created := runner.CreateTest(createTestRequestFromScenarioDraft(draft))
			_, saved := runner.StoreScenario(draft)
			for at, err := range map[string]error{"creation": created, "save": saved} {
				if tc.says == "" {
					if err != nil {
						t.Fatalf("%s: %v", at, err)
					}
					continue
				}
				requireErrorSays(t, err, `group "Phones" has a device list`, tc.says)
			}
		})
	}

	// A list that arrives with a group edit meets the same rule.
	profile := testTrafficProfile("vusers")
	profile.Mappings[0].GroupName = "Listless"
	test, err := runner.CreateTest(CreateTestRequest{Name: "Profiled", Duration: "10s", TrafficProfile: profile, Groups: []CreateGroupEntry{{Name: "Listless", ScriptID: "listless", VUsers: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runner.UpdateTestGroupRuntimeSettings(test.ID, "Listless", mustGroupSettingsRevision(t, runner, test.ID, "Listless"),
		devicesOverride(namedDevices(5)...), []string{"appium"})
	requireErrorSays(t, err, `group "Listless" has a device list`, "traffic profile")
}

func TestRevisionThatRemovesTheDeviceListMayMapTheGroup(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("listless", "Listless"))
	source, err := runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "listless", RuntimeSettings: devicesOverride(namedDevices(2)...)}))
	if err != nil {
		t.Fatal(err)
	}
	first := 0
	revise := func(vusers int, settings *RuntimeSettingsOverride) error {
		profile := testTrafficProfile("vusers")
		profile.Mappings[0].GroupName = "Phones"
		_, err := runner.CreateTest(CreateTestRequest{Name: "Revised", Duration: "10s", RevisionSourceTestID: source.ID, TrafficProfile: profile,
			Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "listless", VUsers: vusers, Role: GroupRoleLoad, RevisionSourceGroupIndex: &first, RuntimeSettings: settings}}})
		return err
	}
	requireErrorSays(t, revise(2, devicesOverride(namedDevices(2)...)), `group "Phones" has a device list`, "traffic profile")
	if err := revise(5, &RuntimeSettingsOverride{}); err != nil {
		t.Fatalf("a revision without the list: %v", err)
	}
}

func TestPlanPeakFollowsTheEntrysDeviceList(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(2)...))
	scenario, err := runner.StoreScenario(CreateScenarioRequest{Name: "Nightly", Duration: "5m", RuntimeSettings: devicesOverride(namedDevices(3)...),
		Groups: []CreateGroupEntry{{Name: "Load", ScriptID: "load", VUsers: 4}, {Name: "Phones", ScriptID: "phones"}}})
	if err != nil {
		t.Fatal(err)
	}
	pacing := &RuntimeSettingsOverride{Iterations: new(int), OverrideFields: []string{"iterations"}}
	*pacing.Iterations = 7
	hashes := map[string]bool{}
	for _, tc := range []struct {
		name      string
		overrides *RuntimeSettingsOverride
		want      int
	}{{"none", nil, 7}, {"longer", devicesOverride(namedDevices(8)...), 12}, {"shorter", devicesOverride(namedDevices(1)...), 5}, {"unrelated", pacing, 7}} {
		entry := storage.ExecutionPlanEntry{ScenarioID: scenario.ID, RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema}
		if tc.overrides != nil {
			if entry.RuntimeOverrides, err = json.Marshal(tc.overrides); err != nil {
				t.Fatal(err)
			}
		}
		plan := &storage.ExecutionPlan{ID: "plan", RunMode: "parallel", Entries: []storage.ExecutionPlanEntry{entry}}
		if got := runner.executionPlanAggregatePeak(plan); got != tc.want {
			t.Errorf("%s: peak %d VUsers, want %d", tc.name, got, tc.want)
		}
		req, err := buildPlanEntryCreateRequest("Plan", scenario.ProjectID, nil, entry)
		if err != nil {
			t.Fatal(err)
		}
		if run, err := runner.CreateTest(req); err != nil || run.TotalVUsers != tc.want {
			t.Errorf("%s: the run it creates: %v, %+v", tc.name, err, run)
		}
		stored, _ := runner.GetScenario(scenario.ID)
		fingerprint := executionPlanScenarioApprovalFingerprint(runner.scenarioAsPlanEntryRun(stored, entry))
		if fingerprint.PeakVUsers != tc.want {
			t.Errorf("%s: the approval is for %d VUsers, want %d", tc.name, fingerprint.PeakVUsers, tc.want)
		}
		hashes[runner.executionPlanApprovalContentHash(plan)] = true
	}
	if len(hashes) != 4 {
		t.Errorf("%d approval hashes for 4 entries", len(hashes))
	}
}

// A saved device group stores no count. When its list is gone, the plan peak
// counts what the run it creates gets: the default of the group's role.
func TestPlanPeakCountsADeviceGroupWithoutItsList(t *testing.T) {
	server, _ := newTimeslotServer(t)
	runner := server.runner
	script := deviceListScript("phones", "Phones", namedDevices(3)...)
	script.ProjectID = "proj-a"
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	section := script.Config.Appium
	section.ServerURL, section.Devices = "http://appium.test:4723/wd/hub", nil
	rows := map[string]*RuntimeSettingsOverride{"empty list": devicesOverride(), "v1 section": {Appium: &section}}
	for role, want := range map[string]int{"": observerDefaultVUsers, GroupRoleLoad: loadDefaultVUsers} {
		scenario, err := runner.StoreScenario(CreateScenarioRequest{Name: "Nightly" + role, ProjectID: "proj-a", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", Role: role}}})
		if err != nil {
			t.Fatal(err)
		}
		for name, row := range rows {
			overrides, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			entry := storage.ExecutionPlanEntry{ScenarioID: scenario.ID, RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema, RuntimeOverrides: overrides}
			plan := &storage.ExecutionPlan{ID: "plan", RunMode: "parallel", Entries: []storage.ExecutionPlanEntry{entry}}
			if got := runner.executionPlanAggregatePeak(plan); got != want {
				t.Errorf("role %q, %s: peak %d VUsers, want %d", role, name, got, want)
			}
			req, err := buildPlanEntryCreateRequest("Plan", scenario.ProjectID, nil, entry)
			if err != nil {
				t.Fatal(err)
			}
			if run, err := runner.CreateTest(req); err != nil || run.TotalVUsers != want {
				t.Errorf("role %q, %s: the run it creates: %v, %+v", role, name, err, run)
			}

			// A stale cached scenario is read from its durable row instead.
			runner.mu.Lock()
			cached := runner.scenarios[scenario.ID]
			fresh := cached.UpdatedAt
			cached.UpdatedAt = fresh.Add(-time.Hour)
			runner.mu.Unlock()
			if _, ok := runner.GetScenario(scenario.ID); ok {
				t.Fatal("the stale scenario was served from the cache")
			}
			if got := runner.executionPlanAggregatePeak(plan); got != want {
				t.Errorf("role %q, %s: peak %d VUsers from the durable row, want %d", role, name, got, want)
			}
			// A traffic profile finds its groups by name.
			if durable, ok := runner.executionPlanGovernanceScenario(entry); !ok || durable.Scripts[0].Name != "Phones" {
				t.Errorf("role %q, %s: the durable row reads as %+v", role, name, durable)
			}
			runner.mu.Lock()
			cached.UpdatedAt = fresh
			runner.mu.Unlock()
		}
	}
}

func TestPlanPeakCountsAScenarioThatEndsByIterations(t *testing.T) {
	for _, mode := range []string{"", "iterations"} {
		scenario := &StoredScenario{TerminationMode: mode, Scripts: []ScenarioScriptRef{{Name: "a", VUsers: 4}, {Name: "b", VUsers: 1, Stages: []storage.LoadStage{{TargetVUsers: 6}}}}}
		if got := scenarioPeakVUsers(scenario); got != 10 {
			t.Errorf("mode %q without a duration: peak %d VUsers, want 10", mode, got)
		}
	}
}

func TestDeviceScenarioCountsAScriptThatLostItsList(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	runner := server.runner
	runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(3)...))
	shape := "ramp-up-hold"
	for name, tc := range map[string]struct {
		group CreateGroupEntry
		want  int
	}{
		"observer": {CreateGroupEntry{}, observerDefaultVUsers},
		"load":     {CreateGroupEntry{Role: GroupRoleLoad}, loadDefaultVUsers},
		"stages":   {CreateGroupEntry{Role: GroupRoleObserver, Stages: holdStages(4)}, 4},
	} {
		runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(3)...))
		tc.group.Name, tc.group.ScriptID = "Phones", "phones"
		req := CreateScenarioRequest{Name: name, Duration: "5m", Groups: []CreateGroupEntry{tc.group}}
		if len(tc.group.Stages) > 0 {
			req.WorkloadShapeID = &shape
		}
		scenario, err := runner.StoreScenario(req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		runner.StoreScript(deviceListScript("phones", "Phones"))
		stored, _ := runner.GetScenario(scenario.ID)
		now := time.Now().UTC()
		schedule := &storage.ScenarioSchedule{ID: "nightly", ScenarioID: scenario.ID}
		runner.mu.RLock()
		governance := runner.scenarioScheduleGovernanceLocked(stored, schedule, CreateScenarioScheduleRequest{}, now, projectQuotaEvidence{})
		event := runner.launchCapacityEventForScenarioLocked(schedule, stored, now)
		runner.mu.RUnlock()
		run, err := runner.CreateTest(CreateTestRequest{Name: name + " run", ScenarioID: scenario.ID})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for where, got := range map[string]int{
			"run": run.TotalVUsers, "schedule quota": governance.QuotaReview.EstimatedPeakVUsers, "launch preflight": event.VUsers,
			"calendar": runner.runCalendarSnapshot(stored.ProjectID, now, now.Add(time.Hour)).Scenarios[scenario.ID].TotalVUsers,
			"plan":     runner.executionPlanAggregatePeak(&storage.ExecutionPlan{RunMode: "parallel", Entries: []storage.ExecutionPlanEntry{{ScenarioID: scenario.ID}}}),
		} {
			if got != tc.want {
				t.Errorf("%s: %s counts %d VUsers, want %d", name, where, got, tc.want)
			}
		}
	}
}

// The calendar sizes a plan entry with the entry's own device list, as the
// plan gate and the run do.
func TestRunCalendarSizesAPlanEntryWithItsRuntimeRow(t *testing.T) {
	server, store := newTimeslotServer(t)
	runner := server.runner
	script := deviceListScript("phones", "Phones", namedDevices(1)...)
	script.ProjectID = "proj-a"
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	scenario, err := runner.StoreScenario(CreateScenarioRequest{Name: "Nightly", ProjectID: "proj-a", Duration: "20m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones"}}})
	if err != nil {
		t.Fatal(err)
	}
	longer, err := json.Marshal(devicesOverride(namedDevices(6)...))
	if err != nil {
		t.Fatal(err)
	}
	off := false
	entries := []storage.ExecutionPlanEntry{
		{Order: 0, ScenarioID: scenario.ID, RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema, RuntimeOverrides: longer},
		{Order: 1, ScenarioID: scenario.ID},
		{Order: 2, ScenarioID: scenario.ID, Enabled: &off, RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema, RuntimeOverrides: longer},
	}
	now := time.Now().UTC()
	for mode, want := range map[string]int{"parallel": 7, "sequential": 6} {
		plan := &storage.ExecutionPlan{ID: "plan-" + mode, ProjectID: "proj-a", Name: mode, RunMode: mode, Entries: entries}
		if err := store.SaveExecutionPlan(plan); err != nil {
			t.Fatal(err)
		}
		schedule, err := runner.CreateExecutionPlanSchedule(plan.ID, CreateExecutionPlanScheduleRequest{Name: mode, CronExpr: "0 * * * *"})
		if err != nil {
			t.Fatal(err)
		}
		past := now.Truncate(time.Hour).Add(-2 * time.Hour)
		if err := store.SaveExecutionPlanScheduleOccurrence(&storage.ExecutionPlanScheduleOccurrence{ID: "occ-" + mode, ScheduleID: schedule.ID, PlanID: plan.ID, ProjectID: "proj-a",
			PlannedAt: past, MaterializedAt: &past, Status: "materialized", RunID: "run-" + mode, CreatedAt: past, UpdatedAt: past}); err != nil {
			t.Fatal(err)
		}
		if got := runner.executionPlanAggregatePeak(plan); got != want {
			t.Fatalf("%s: plan peak %d, want %d", mode, got, want)
		}
		calendar := runner.BuildRunCalendar(now.Add(-3*time.Hour), now.Add(3*time.Hour), "proj-a", now, SystemInventoryResponse{}, RunCalendarRange{}, 0)
		seen := map[bool]int{}
		for _, event := range calendar.Events {
			if event.PlanID != plan.ID {
				continue
			}
			seen[event.Projected]++
			if event.Workload.TotalVUsers != want {
				t.Errorf("%s, projected %v: %d VUsers, want %d", mode, event.Projected, event.Workload.TotalVUsers, want)
			}
		}
		if seen[false] == 0 || seen[true] == 0 {
			t.Errorf("%s: calendar events = %v, want a past and a projected one", mode, seen)
		}
	}
}

func TestSavedScenarioFollowsItsScriptsDeviceList(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	runner := server.runner
	runner.StoreScript(httpScript("load", "Load"))
	runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(1)...))
	shape := "ramp-up-hold"
	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name: "Nightly", Duration: "5m", WorkloadShapeID: &shape,
		Groups: []CreateGroupEntry{
			{Name: "Load", ScriptID: "load", VUsers: 4, Stages: holdStages(4)},
			{Name: "Phones", ScriptID: "phones", VUsers: 1, Role: GroupRoleObserver, Stages: holdStages(1)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := []int{scenario.Scripts[0].VUsers, scenario.Scripts[1].VUsers}; got[0] != 4 || got[1] != 0 {
		t.Fatalf("stored counts = %v, want 4 and 0 (the list decides)", got)
	}
	_, err = runner.StoreScenario(CreateScenarioRequest{Name: "Wrong", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", VUsers: 2}}})
	requireErrorSays(t, err, "names 1 device but the group has 2 VUsers")

	// A row written before the list was: its count is stale, not wrong.
	runner.mu.Lock()
	runner.scenarios[scenario.ID].Scripts[1].VUsers = 1
	runner.mu.Unlock()
	runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(3)...))
	test, err := runner.CreateTest(CreateTestRequest{Name: "Nightly run", ScenarioID: scenario.ID})
	if err != nil {
		t.Fatal(err)
	}
	if test.Groups[1].VUsers != 3 || len(test.Groups[1].Stages) != 0 || test.TotalVUsers != 7 {
		t.Fatalf("run = %d phones with %d stages, %d in all", test.Groups[1].VUsers, len(test.Groups[1].Stages), test.TotalVUsers)
	}

	stored, _ := runner.GetScenario(scenario.ID)
	now := time.Now().UTC()
	schedule := &storage.ScenarioSchedule{ID: "nightly", ScenarioID: scenario.ID}
	runner.mu.RLock()
	governance := runner.scenarioScheduleGovernanceLocked(stored, schedule, CreateScenarioScheduleRequest{}, now, projectQuotaEvidence{})
	event := runner.launchCapacityEventForScenarioLocked(schedule, stored, now)
	runner.mu.RUnlock()
	calendar := runner.runCalendarSnapshot(stored.ProjectID, now, now.Add(time.Hour)).Scenarios[scenario.ID]
	plan := &storage.ExecutionPlan{RunMode: "parallel", Entries: []storage.ExecutionPlanEntry{{ScenarioID: scenario.ID}}}
	for name, got := range map[string]int{
		"schedule quota": governance.QuotaReview.EstimatedPeakVUsers, "launch preflight": event.VUsers,
		"calendar": calendar.TotalVUsers, "plan": runner.executionPlanAggregatePeak(plan),
	} {
		if got != 7 {
			t.Errorf("%s counts %d VUsers, want 7", name, got)
		}
	}

	// A copy of a run takes the list as it is now, too.
	created, err := runner.CreateTest(CreateTestRequest{Name: "First", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones"}}})
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.GetTest(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(2)...))
	copied, err := runner.CreateTest(CreateTestRequest{Name: "Copy", Duration: "5m", Groups: createGroupEntriesFromManagedTest(&ManagedTest{Groups: decodeStoredGroups(record.Groups)})})
	if err != nil || copied.Groups[0].VUsers != 2 {
		t.Fatalf("copy of a run: %v, %+v", err, copied)
	}
}

func TestScenarioRuntimeChangeChecksDeviceGroups(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	runner := server.runner
	runner.StoreScript(deviceListScript("phones", "Phones", dsl.AppiumDevice{UDID: markerUDID}))
	runner.StoreScript(deviceListScript("others", "Others", namedDevices(1)...))
	scenario, err := runner.StoreScenario(CreateScenarioRequest{Name: "Two", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones"}, {Name: "Others", ScriptID: "others"}}})
	if err != nil {
		t.Fatal(err)
	}
	validate := func(devices ...dsl.AppiumDevice) error {
		changed, _ := runner.GetScenario(scenario.ID)
		changed.Scripts[1].RuntimeSettings = devicesOverride(devices...)
		runner.mu.Lock()
		defer runner.mu.Unlock()
		return runner.validateScenarioRuntimeMutationLocked(changed)
	}
	if err := validate(namedDevices(3)...); err != nil {
		t.Fatalf("a longer list: %v", err)
	}
	requireErrorSays(t, validate(dsl.AppiumDevice{UDID: markerUDID}), `device 1 of group "Phones" and device 1 of group "Others" are the same device`)
}

func TestLibraryCopyOfADeviceScenarioFollowsItsList(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	runner := server.runner
	runner.StoreScript(deviceListScript("phones", "Phones", namedDevices(2)...))
	req := CreateScenarioRequest{Name: "Matrix", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: "phones", VUsers: 2}}}
	scenario, err := runner.StoreScenario(req)
	if err != nil {
		t.Fatal(err)
	}
	// An interrupted import finds its own scenario by this hash.
	if server.libraryScenarioRecoveryHash(scenario) != server.libraryScenarioRequestRecoveryHash(req) {
		t.Fatal("the stored scenario is not the one the request was hashed as")
	}
	runner.mu.Lock()
	runner.scenarios[scenario.ID].Scripts[0].VUsers = 1
	runner.mu.Unlock()
	stored, _ := runner.GetScenario(scenario.ID)
	copyRequest := createScenarioRequestFromStored(stored)
	copyRequest.Name = "Matrix copy"
	if _, err := runner.StoreScenario(copyRequest); err != nil {
		t.Fatalf("a copy with a stale count: %v", err)
	}
}
