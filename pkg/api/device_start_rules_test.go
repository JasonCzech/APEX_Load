package api

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A capacity sweep of a group that runs one device would run no level at all,
// so it is refused like one of a device list.
func TestCapacitySweepOfASingleDeviceIsRefused(t *testing.T) {
	runner := newDeviceGroupRunner(t, httpScript("load", "Load"), deviceListScript("ipad", "iPad"), deviceListScript("listed", "Listed", namedDevices(2)...))
	sweep := func(group, mode string, levels ...float64) *GoalConfig {
		return &GoalConfig{WorkloadShapeConfig: &WorkloadShapeConfig{CapacitySweep: &CapacitySweepConfig{
			Group: group, Mode: mode, Levels: levels, MeasureDuration: "1m",
		}}}
	}
	load := CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 4}
	iPad := CreateGroupEntry{Name: "iPad", ScriptID: "ipad", Role: GroupRoleObserver, VUsers: 1}
	listed := CreateGroupEntry{Name: "Listed", ScriptID: "listed"}
	for _, tc := range []struct {
		name   string
		goal   *GoalConfig
		groups []CreateGroupEntry
		says   []string
	}{
		{"the sweep names it", sweep("iPad", "", 2, 4), []CreateGroupEntry{load, iPad}, []string{`group "iPad" runs one device`, "capacity sweep", "name another group"}},
		{"it is the only group", sweep("", "", 2, 4), []CreateGroupEntry{iPad}, []string{"capacity sweep", "every group of this test runs one device"}},
		{"beside a device list only", sweep("", "", 2, 4), []CreateGroupEntry{iPad, listed}, []string{"capacity sweep", "has a device list or runs one device"}},
		{"the sweep names the load", sweep("Load", "", 2, 4), []CreateGroupEntry{load, iPad}, nil},
		{"the sweep names no group", sweep("", "", 2, 4), []CreateGroupEntry{load, iPad}, nil},
		{"one level of one VUser", sweep("iPad", "", 1), []CreateGroupEntry{load, iPad}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := deviceRunRequest(tc.groups...)
			request.GoalConfig = tc.goal
			_, err := runner.CreateTest(request)
			if tc.says == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireErrorSays(t, err, tc.says...)
			_, err = runner.StoreScenario(CreateScenarioRequest{Name: tc.name, Duration: "5m", GoalConfig: tc.goal, Groups: tc.groups})
			requireErrorSays(t, err, tc.says...)
		})
	}
}

// A group of one VUser that runs a sweep's stages can be saved, edited and run:
// one with an arrival rate, and a goal's load group. An observer cannot, nor
// can a load group that is VUser-driven.
func TestCapacitySweepOfOneVUserThatFollowsItIsAccepted(t *testing.T) {
	open := deviceListScript("open", "Open")
	open.Config.RunLogic.WorkloadModel = "open"
	rate, users := []float64{0.1, 0.2}, []float64{1, 2}
	for _, tc := range []struct {
		name, script, role, scenarioMode, sweepMode string
		levels                                      []float64
		refused                                     bool
	}{
		{"arrival rate", "open", GroupRoleLoad, "vuser_driven", "rate", rate, false},
		{"a goal's load group", "ipad", GroupRoleLoad, "goal_oriented", "rate", rate, false},
		{"a goal's observer", "ipad", GroupRoleObserver, "goal_oriented", "", users, true},
		{"a VUser-driven load group", "ipad", GroupRoleLoad, "vuser_driven", "", users, true},
	} {
		for _, target := range []string{"Phone", ""} {
			t.Run(tc.name+" "+target, func(t *testing.T) {
				server, _ := newRuntimeOverrideTestServer(t)
				runner := server.runner
				runner.StoreScript(open)
				runner.StoreScript(deviceListScript("ipad", "iPad"))
				goal := &GoalConfig{WorkloadShapeConfig: &WorkloadShapeConfig{CapacitySweep: &CapacitySweepConfig{
					Group: target, Mode: tc.sweepMode, Levels: tc.levels, MeasureDuration: "1m",
				}}}
				if tc.scenarioMode == "goal_oriented" {
					p95 := 500.0
					goal.P95LatencyMs = &p95
				}
				groups := func() []CreateGroupEntry {
					return []CreateGroupEntry{{Name: "Phone", ScriptID: tc.script, Role: tc.role, VUsers: 1}}
				}
				check := func(what string, err error) {
					t.Helper()
					if tc.refused {
						requireErrorSays(t, err, "capacity sweep", "one device")
					} else if err != nil {
						t.Fatalf("%s: %v", what, err)
					}
				}
				request := deviceRunRequest(groups()...)
				request.ScenarioMode, request.GoalConfig = tc.scenarioMode, goal
				if _, err := runner.CreateTest(request); tc.refused != (err != nil) {
					t.Fatalf("create: %v", err)
				}
				save := CreateScenarioRequest{Name: "Sweep", Duration: "5m", ScenarioMode: tc.scenarioMode, GoalConfig: goal, Groups: groups()}
				_, err := runner.StoreScenario(save)
				check("save", err)

				// One saved without the sweep, as by a version that did not ask.
				save.Name, save.ScenarioMode, save.GoalConfig = "Older", "vuser_driven", nil
				stored, err := runner.StoreScenario(save)
				if err != nil {
					t.Fatal(err)
				}
				changed, _ := runner.GetScenario(stored.ID)
				changed.ScenarioMode, changed.GoalConfig = tc.scenarioMode, goal
				runner.mu.Lock()
				defer runner.mu.Unlock()
				check("runtime settings", runner.validateScenarioRuntimeMutationLocked(changed))
			})
		}
	}
}

// A run that was created before single devices had their own rule, and waits
// for its start while the controller is upgraded, starts without "at once".
func TestRestoredRunOfASingleDeviceInitializesAtRuntime(t *testing.T) {
	open := deviceListScript("open", "Open")
	open.Config.RunLogic.WorkloadModel = "open"
	for _, tc := range []struct {
		name    string
		script  *dsl.Script
		vusers  int
		started bool
		want    string
	}{
		{"one device", deviceListScript("ipad", "iPad"), 1, false, "at_runtime"},
		{"already started", deviceListScript("ipad", "iPad"), 1, true, "at_once"},
		{"two devices", deviceListScript("ipad", "iPad"), 2, false, "at_once"},
		{"an open workload", open, 1, false, "at_once"},
		{"another protocol", httpScript("web", "Web"), 1, false, "at_once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := newDeviceGroupRunner(t, httpScript("load", "Load"), tc.script)
			run, err := runner.CreateTest(deviceRunRequest(
				CreateGroupEntry{Name: "Load", ScriptID: "load", VUsers: 1},
				CreateGroupEntry{Name: "Second", ScriptID: tc.script.ID, VUsers: tc.vusers}))
			if err != nil {
				t.Fatal(err)
			}
			// As the older version stored it.
			run.Groups[1].Initialization = "at_once"
			run.groupSpecs = nil
			if tc.started {
				now := time.Now()
				run.StartedAt = &now
			}
			if err := runner.restoreManagedTestRuntime(run); err != nil {
				t.Fatal(err)
			}
			if group, spec := run.Groups[1].Initialization, run.groupSpecs[1].InitStrategy; group != tc.want || spec != tc.want {
				t.Fatalf("group %q, engine %q, want %q", group, spec, tc.want)
			}
		})
	}
}
