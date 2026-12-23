package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const (
	testKobitonHub      = "https://lab:lab-key@api.kobiton.com/wd/hub"
	testOtherKobitonHub = "https://qa:qa-key@api.kobiton.com/wd/hub"
)

type availabilityAnswerer func(deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error)

// fakeAvailability answers for the providers' device lists.
type fakeAvailability struct {
	mu       sync.Mutex
	requests []deviceprovider.AvailabilityRequest
	// budgets is how long each check had left.
	budgets []time.Duration
	answer  availabilityAnswerer
}

func (f *fakeAvailability) CheckDevices(ctx context.Context, request deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	deadline, _ := ctx.Deadline()
	f.budgets = append(f.budgets, time.Until(deadline))
	answer := f.answer
	f.mu.Unlock()
	return answer(request)
}

func (f *fakeAvailability) answers(answer availabilityAnswerer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

func (f *fakeAvailability) asked() []deviceprovider.AvailabilityRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// deviceStates answers with one state per session, by the entry's name.
func deviceStates(states map[string]deviceprovider.DeviceAvailability) availabilityAnswerer {
	return func(request deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
		var answer deviceprovider.AvailabilityAnswer
		for _, session := range request.Sessions {
			state, set := states[session.Device.Name]
			if !set {
				state = deviceprovider.DeviceAvailability{State: deviceprovider.DeviceAvailable}
			}
			answer.Devices = append(answer.Devices, state)
		}
		return answer, nil
	}
}

func unavailableDevice(reason string) deviceprovider.DeviceAvailability {
	return deviceprovider.DeviceAvailability{State: deviceprovider.DeviceUnavailable, Reason: reason}
}

func useFakeAvailability(t *testing.T) *fakeAvailability {
	t.Helper()
	fake := &fakeAvailability{answer: deviceStates(nil)}
	bind := bindDeviceAvailabilityChecker
	bindDeviceAvailabilityChecker = func(name string, request deviceprovider.SessionRequest, policy []string) (deviceprovider.AvailabilityChecker, error) {
		if !deviceprovider.IsCloud(name) {
			return bind(name, request, policy)
		}
		return fake, nil
	}
	t.Cleanup(func() { bindDeviceAvailabilityChecker = bind })
	return fake
}

func cloudDeviceGroup(name, server string, devices ...dsl.AppiumDevice) TestGroup {
	script := deviceListScript(strings.ToLower(name), name, devices...)
	script.Config.Appium.ServerURL = server
	script.Config.Appium.Provider.Name = "kobiton"
	return TestGroup{Name: name, ScriptID: script.ID, Protocol: "appium", Role: GroupRoleObserver, VUsers: len(devices), DeviceCount: len(devices), script: script}
}

// deviceCheckRun is an admitted run in a runner with a store.
func deviceCheckRun(t *testing.T, groups ...TestGroup) (*TestRunner, *ManagedTest) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "devices.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runner := NewTestRunner(2, NewHub(), store)
	test := &ManagedTest{ID: "device-check", Name: "Device check", ProjectID: storage.DefaultProjectID, Status: "INITIALIZING", Duration: time.Minute, DurationStr: "1m", CreatedAt: time.Now().UTC(), Groups: groups}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	return runner, test
}

func TestControllerDevicePreflightRejectsUnavailableDevice(t *testing.T) {
	phones := func() TestGroup {
		return cloudDeviceGroup("Phones", testKobitonHub, dsl.AppiumDevice{Name: "Pixel 8"}, dsl.AppiumDevice{UDID: markerUDID, Name: "Galaxy S24"})
	}
	for name, tc := range map[string]struct {
		states map[string]deviceprovider.DeviceAvailability
		want   string
	}{
		"missing": {map[string]deviceprovider.DeviceAvailability{"Galaxy S24": unavailableDevice("no such device")}, `device availability: group "Phones", device 2: no such device`},
		// A provider that repeats the udid, in its own letter case.
		"busy": {map[string]deviceprovider.DeviceAvailability{"Pixel 8": unavailableDevice("device " + strings.ToLower(markerUDID) + " is busy")}, `device availability: group "Phones", device 1: device [REDACTED:`},
		"two for one": {map[string]deviceprovider.DeviceAvailability{"Pixel 8": unavailableDevice("busy"), "Galaxy S24": unavailableDevice("other devices need it")},
			`device availability: group "Phones", device 1: busy; group "Phones", device 2: other devices need it`},
	} {
		t.Run(name, func(t *testing.T) {
			cloud := useFakeAvailability(t)
			cloud.answers(deviceStates(tc.states))
			test, generator := runDeviceStartup(t, loadRunGroup("Load", 1), phones())
			if test.Status != "FAILED" || !strings.HasPrefix(test.Error, tc.want) {
				t.Fatalf("distributed start = %s %q, want %q", test.Status, test.Error, tc.want)
			}
			if len(generator.assignments) != 0 {
				t.Fatalf("a generator was assigned %d groups", len(generator.assignments))
			}
			runner, local := deviceCheckRun(t, phones())
			localExecutionBackend{}.Run(runner, local)
			if local.Status != "FAILED" || !strings.HasPrefix(local.Error, tc.want) {
				t.Fatalf("local start = %s %q, want %q", local.Status, local.Error, tc.want)
			}
			record := local.Groups[0].DeviceAvailability
			if record == nil || record.State != deviceprovider.DeviceUnavailable || len(record.Devices) != 2 || record.CheckedAt.IsZero() {
				t.Fatalf("record = %+v", record)
			}
			stored, err := runner.testStore.GetTest(local.ID)
			if err != nil {
				t.Fatal(err)
			}
			restored := managedTestFromRecord(stored).Groups[0]
			if got := restored.DeviceAvailability; got == nil || !reflect.DeepEqual(got.Devices, record.Devices) || restored.DeviceCount != 2 {
				t.Fatalf("stored record = %+v, %d devices", got, restored.DeviceCount)
			}
			for _, shown := range []any{maskManagedTest(local), managedTestFromRecord(stored), local.Error} {
				if text, _ := json.Marshal(shown); strings.Contains(strings.ToLower(string(text)), strings.ToLower(markerUDID)) {
					t.Fatalf("the udid was written out: %s", text)
				}
			}
		})
	}
}

func TestDevicePreflightAsksOncePerAccount(t *testing.T) {
	cloud := useFakeAvailability(t)
	phones := cloudDeviceGroup("Phones", testKobitonHub, dsl.AppiumDevice{Name: "Pixel 8"}, dsl.AppiumDevice{UDID: "{{secret.phone}}"})
	phones.runtimeSecretValues = map[string]string{"phone": markerUDID}
	tablets := cloudDeviceGroup("Tablets", strings.Replace(testKobitonHub, "lab-key", "renewed-key", 1), dsl.AppiumDevice{Name: "iPad"})
	runner, test := deviceCheckRun(t, phones, loadRunGroup("Load", 1), tablets, cloudDeviceGroup("Others", testOtherKobitonHub, dsl.AppiumDevice{Name: "Pixel 9"}))
	if err := runner.checkRunDevices(t.Context(), test); err != nil {
		t.Fatal(err)
	}
	asked := cloud.asked()
	slices.SortFunc(asked, func(a, b deviceprovider.AvailabilityRequest) int { return len(b.Sessions) - len(a.Sessions) })
	if len(asked) != 2 || len(asked[0].Sessions) != 3 || len(asked[1].Sessions) != 1 {
		t.Fatalf("requests = %d, want the lab account's 3 sessions and the qa account's 1", len(asked))
	}
	if asked[0].BusyWait != 20*time.Second || cloud.budgets[0] > time.Minute || cloud.budgets[0] < 50*time.Second {
		t.Fatalf("busy wait %s, time %s", asked[0].BusyWait, cloud.budgets[0])
	}
	second := asked[0].Sessions[1]
	if second.Device.Index != 2 || second.Device.Count != 2 || second.Device.UDID != markerUDID || second.Capabilities["platformName"] != "Android" {
		t.Fatalf("second session = index %d of %d, udid resolved %t, capabilities %v", second.Device.Index, second.Device.Count, second.Device.UDID == markerUDID, second.Capabilities)
	}
	for _, index := range []int{0, 2, 3} {
		if record := test.Groups[index].DeviceAvailability; record == nil || record.State != deviceprovider.DeviceAvailable || len(record.Devices) != test.Groups[index].DeviceCount {
			t.Fatalf("group %s = %+v", test.Groups[index].Name, record)
		}
	}
	if test.Groups[1].DeviceAvailability != nil {
		t.Fatal("the load group has a record")
	}

	// A run without a device list is not asked about at all.
	runner, test = deviceCheckRun(t, cloudDeviceGroup("Phone", testKobitonHub))
	if err := runner.checkRunDevices(t.Context(), test); err != nil || len(cloud.asked()) != 2 || test.Groups[0].DeviceAvailability != nil {
		t.Fatalf("listless run: %v, %d requests, record %+v", err, len(cloud.asked()), test.Groups[0].DeviceAvailability)
	}
}

// A cloud has several hub names for one account, and one limit for all of it.
func TestDevicePreflightAsksOnceForAnAccountsTwoHubs(t *testing.T) {
	cloud := useFakeAvailability(t)
	cloud.answers(func(request deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
		answer, err := deviceStates(nil)(request)
		if len(request.Sessions) > 5 {
			answer.Refusal = "6 devices are more than the 5 the account may run at once"
		}
		return answer, err
	})
	group := func(name, provider, server string) TestGroup {
		group := cloudDeviceGroup(name, server, namedDevices(3)...)
		group.script.Config.Appium.Provider.Name = provider
		return group
	}
	runner, test := deviceCheckRun(t, group("Phones", "browserstack", "https://lab:lab-key@hub-cloud.browserstack.com/wd/hub"),
		group("More phones", "BrowserStack", "https://lab:lab-key@hub.browserstack.com/wd/hub"))
	requireErrorSays(t, runner.checkRunDevices(t.Context(), test), "more than the 5 the account may run at once")
	if asked := cloud.asked(); len(asked) != 1 || len(asked[0].Sessions) != 6 {
		t.Fatalf("%d requests, want one for the account's 6 sessions", len(asked))
	}
}

// One answer serves every group of the account, so a group's record may not
// hold the udid of another group's device either.
func TestDevicePreflightMasksEveryUDIDOfTheAccount(t *testing.T) {
	const other, longer = "R5CT1234XYZ", "R5CT1234XYZ-2"
	phones := cloudDeviceGroup("Phones", testKobitonHub, dsl.AppiumDevice{UDID: markerUDID})
	tablets := cloudDeviceGroup("Tablets", testKobitonHub, dsl.AppiumDevice{UDID: other}, dsl.AppiumDevice{Name: "iPad"})
	tablets.script.Config.Appium.Capabilities["appium:options"] = map[string]any{"udid": longer}
	said := "of " + strings.ToLower(markerUDID) + ", " + longer + " and " + other
	masked := "of " + deviceprovider.MaskDeviceText(markerUDID) + ", " + deviceprovider.MaskDeviceText(longer) + " and " + deviceprovider.MaskDeviceText(other)
	free := deviceprovider.DeviceAvailability{State: deviceprovider.DeviceAvailable}
	for name, answer := range map[string]availabilityAnswerer{
		"refusal": func(deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
			return deviceprovider.AvailabilityAnswer{Devices: []deviceprovider.DeviceAvailability{free, free, free}, Refusal: said}, nil
		},
		"reason and note": func(deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
			unknown := deviceprovider.DeviceAvailability{State: deviceprovider.DeviceNotKnown, Reason: said}
			return deviceprovider.AvailabilityAnswer{Devices: []deviceprovider.DeviceAvailability{unknown, unknown, unknown}, Notes: []string{said}}, nil
		},
		"error": func(deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
			return deviceprovider.AvailabilityAnswer{}, errors.New(said)
		},
	} {
		t.Run(name, func(t *testing.T) {
			useFakeAvailability(t).answers(answer)
			runner, test := deviceCheckRun(t, phones, tablets)
			err := runner.checkRunDevices(t.Context(), test)
			if (err != nil) != (name == "refusal") {
				t.Fatalf("check: %v", err)
			}
			texts := []string{fmt.Sprint(err)}
			for _, group := range test.Groups {
				record, _ := json.Marshal(group.DeviceAvailability)
				if !strings.Contains(string(record), masked) {
					t.Errorf("%s: record = %s, want %q in it", group.Name, record, masked)
				}
				texts = append(texts, string(record))
			}
			for _, text := range texts {
				for _, udid := range []string{markerUDID, other} {
					if strings.Contains(strings.ToUpper(text), udid) {
						t.Errorf("the udid was written out: %s", text)
					}
				}
			}
		})
	}
}

// Groups with different target policies are asked about apart, so no answer
// counts all the devices the account would need: the report says so.
func TestDevicePreflightSaysWhenAnAccountIsAskedTwice(t *testing.T) {
	cloud := useFakeAvailability(t)
	policed := func(name, hub, host string, devices int) TestGroup {
		group := cloudDeviceGroup(name, hub, namedDevices(devices)...)
		group.script.Metadata = &dsl.ScriptMetadata{RuntimePolicy: &dsl.ScriptRuntimePolicy{AllowedTargetHosts: []string{"api.kobiton.com", host}}}
		return group
	}
	runner, test := deviceCheckRun(t, policed("Phones", testKobitonHub, "a.test", 1), policed("More phones", testKobitonHub, "a.test", 1),
		policed("Tablets", testKobitonHub, "b.test", 3), policed("Others", testOtherKobitonHub, "c.test", 1))
	if err := runner.checkRunDevices(t.Context(), test); err != nil || len(cloud.asked()) != 3 {
		t.Fatalf("%d requests, %v", len(cloud.asked()), err)
	}
	note := func(group, others string) string {
		return group + ": the account was asked about " + others + " of this run separately, because their scripts have another target policy: all together may be more than it has free."
	}
	want := []string{note("Phones", "3 other devices"), note("More phones", "3 other devices"), note("Tablets", "2 other devices")}
	if notes := deviceAvailabilityNotes(test.Groups); !slices.Equal(notes, want) {
		t.Fatalf("notes = %q, want %q", notes, want)
	}
}

func TestDevicePreflightComparesResolvedUDIDs(t *testing.T) {
	useFakeAvailability(t)
	group := func(name, server, provider, udid string) TestGroup {
		group := cloudDeviceGroup(name, server, dsl.AppiumDevice{Name: "Pixel 8"}, dsl.AppiumDevice{UDID: udid})
		group.script.Config.Appium.Provider.Name = provider
		group.runtimeSecretValues = map[string]string{"one": markerUDID, "two": markerUDID, "hub": "lab"}
		return group
	}
	listless := group("Phone", "http://{{secret.hub}}@lab.test:4723", "", "")
	listless.script.Config.Appium.Devices = nil
	listless.script.Config.Appium.Capabilities["appium:udid"] = "{{secret.two}}"
	for name, tc := range map[string]struct {
		groups []TestGroup
		want   string
	}{
		"two references": {[]TestGroup{group("Phones", testKobitonHub, "kobiton", "{{secret.one}}"), group("Tablets", testKobitonHub, "kobiton", "{{secret.two}}")},
			`device 2 of group "Phones" and device 2 of group "Tablets" are the same device`},
		"generic, capabilities": {[]TestGroup{group("Phones", "http://lab.test:4723", "generic", "{{secret.one}}"), listless},
			`device 2 of group "Phones" and group "Phone" are the same device`},
		"another server": {groups: []TestGroup{group("Phones", "http://lab.test:4723", "generic", "{{secret.one}}"), group("Tablets", "http://lab.test:4724", "generic", "{{secret.two}}")}},
	} {
		t.Run(name, func(t *testing.T) {
			runner, test := deviceCheckRun(t, tc.groups...)
			err := runner.checkRunDevices(t.Context(), test)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireErrorSays(t, err, "device availability: ", tc.want)
		})
	}
}

func TestControllerDevicePreflightWithoutCheckerRecordsNotChecked(t *testing.T) {
	for provider, want := range map[string]string{"local": "local provider", "": "generic provider"} {
		group := cloudDeviceGroup("Phones", "http://127.0.0.1:4723", dsl.AppiumDevice{Name: "Pixel 8"})
		group.script.Config.Appium.Provider.Name = provider
		test, generator := runDeviceStartup(t, group)
		if len(generator.assignments) != 1 {
			t.Fatalf("%s: the run did not go on: %s", want, test.Error)
		}
		record := test.Groups[0].DeviceAvailability
		if record == nil || record.State != "not_checked" || record.Reason != want || record.Devices != nil {
			t.Fatalf("record = %+v", record)
		}
		if notes := deviceAvailabilityNotes(test.Groups); len(notes) != 1 || notes[0] != "Phones: the availability of its devices was not checked ("+want+")." {
			t.Fatalf("notes = %q", notes)
		}
	}
}

func TestDeviceAvailabilityOnlyStopsOnADefiniteAnswer(t *testing.T) {
	cloud := useFakeAvailability(t)
	answer := func(answer deviceprovider.AvailabilityAnswer, err error) availabilityAnswerer {
		return func(deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) {
			return answer, err
		}
	}
	devices := func(states ...deviceprovider.DeviceAvailability) availabilityAnswerer {
		return answer(deviceprovider.AvailabilityAnswer{Devices: states}, nil)
	}
	free, unknown := deviceprovider.DeviceAvailability{State: "available"}, deviceprovider.DeviceAvailability{State: "not_known", Reason: "it may be a pattern"}
	for name, tc := range map[string]struct {
		answer             availabilityAnswerer
		stops, state, note string
	}{
		"refused account": {answer: answer(deviceprovider.AvailabilityAnswer{Devices: []deviceprovider.DeviceAvailability{unknown, unknown}, Refusal: "HTTP 401"}, nil),
			stops: `group "Phones": HTTP 401`, state: "unavailable"},
		"one missing": {answer: devices(unknown, unavailableDevice("gone")), stops: `group "Phones", device 2: gone`, state: "unavailable"},
		"no answer": {answer: answer(deviceprovider.AvailabilityAnswer{}, errors.New("the device provider's API answered HTTP 503")),
			state: "not_checked", note: "Phones: the availability of its devices was not checked (the device provider's API answered HTTP 503)."},
		"too slow": {answer: answer(deviceprovider.AvailabilityAnswer{}, context.DeadlineExceeded),
			state: "not_checked", note: "Phones: the availability of its devices was not checked (the provider took too long to answer)."},
		"wrong size": {answer: devices(unavailableDevice("gone")),
			state: "not_checked", note: "Phones: the availability of its devices was not checked (the provider's answer does not cover every device)."},
		"a panic": {answer: func(deviceprovider.AvailabilityRequest) (deviceprovider.AvailabilityAnswer, error) { panic("broken") },
			state: "not_checked", note: "Phones: the availability of its devices was not checked (the check failed unexpectedly)."},
		"one not known":      {answer: devices(free, unknown), state: "not_known", note: "Phones: it is not known whether device 2 was free before the run (it may be a pattern)."},
		"two not known":      {answer: devices(unknown, unknown), state: "not_known", note: "Phones: it is not known whether devices 1, 2 were free before the run (it may be a pattern)."},
		"a state of its own": {answer: devices(free, deviceprovider.DeviceAvailability{State: "resting"}), state: "not_known", note: "Phones: it is not known whether device 2 was free before the run (the provider did not say)."},
		"a note": {answer: answer(deviceprovider.AvailabilityAnswer{Devices: []deviceprovider.DeviceAvailability{free, free}, Notes: []string{"sessions may queue"}}, nil),
			state: "available", note: "Phones: sessions may queue."},
	} {
		t.Run(name, func(t *testing.T) {
			cloud.answers(tc.answer)
			runner, test := deviceCheckRun(t, cloudDeviceGroup("Phones", testKobitonHub, namedDevices(2)...))
			err := runner.checkRunDevices(t.Context(), test)
			if tc.stops == "" && err != nil {
				t.Fatalf("the run stopped: %v", err)
			} else if tc.stops != "" {
				requireErrorSays(t, err, "device availability: "+tc.stops)
			}
			if record := test.Groups[0].DeviceAvailability; record == nil || record.State != tc.state {
				t.Fatalf("record = %+v, want %s", record, tc.state)
			}
			if notes := deviceAvailabilityNotes(test.Groups); tc.note != "" && !slices.Equal(notes, []string{tc.note}) {
				t.Fatalf("notes = %q, want %q", notes, tc.note)
			}
		})
	}

	// A provider that cannot be bound was not asked either.
	bindDeviceAvailabilityChecker = func(string, deviceprovider.SessionRequest, []string) (deviceprovider.AvailabilityChecker, error) {
		return nil, errors.New("the target policy leaves out api.kobiton.com")
	}
	runner, test := deviceCheckRun(t, cloudDeviceGroup("Phones", testKobitonHub, namedDevices(2)...))
	if err := runner.checkRunDevices(t.Context(), test); err != nil || test.Groups[0].DeviceAvailability.State != "not_checked" {
		t.Fatalf("unbound provider: %v, %+v", err, test.Groups[0].DeviceAvailability)
	}

	// A stopped run is not a run whose devices were not checked.
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := runner.checkRunDevices(stopped, test); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped run: %v", err)
	}
}

// The real binding hands no credentials to a server that is not the cloud's.
func TestDeviceAvailabilityBinding(t *testing.T) {
	request := deviceprovider.SessionRequest{ServerURL: "https://lab:lab-key@hub.example.test/wd/hub"}
	if checker, err := bindDeviceAvailabilityChecker("kobiton", request, nil); err == nil || checker != nil || strings.Contains(err.Error(), "lab-key") {
		t.Fatalf("another host's server: %v, %v", checker, err)
	}
	for _, name := range []string{"", "generic", "local"} {
		if checker, err := bindDeviceAvailabilityChecker(name, request, nil); err != nil || checker != nil {
			t.Fatalf("%q: %v, %v", name, checker, err)
		}
	}
}

func TestDeviceAvailabilityIsTheRunsOutput(t *testing.T) {
	useFakeAvailability(t)
	runner, test := deviceCheckRun(t, cloudDeviceGroup("Phones", testKobitonHub, namedDevices(2)...))
	before, err := runner.scriptShakeoutExecutableFingerprint(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	compared := buildRunArchiveProvenanceFromSnapshot(test).ComparisonFingerprint
	if err := runner.checkRunDevices(t.Context(), test); err != nil {
		t.Fatal(err)
	}
	after, err := runner.scriptShakeoutExecutableFingerprint(test.ID)
	if err != nil || after != before {
		t.Fatalf("the answer changed what a shakeout vouched for: %v", err)
	}
	provenance := buildRunArchiveProvenanceFromSnapshot(test)
	if provenance.ComparisonFingerprint != compared {
		t.Fatal("the answer changed the run's setup for a comparison")
	}
	kept := provenance.Groups[0].DeviceAvailability
	if kept == nil || kept == test.Groups[0].DeviceAvailability || kept.State != "available" || provenance.Groups[0].DeviceCount != 2 {
		t.Fatalf("provenance = %+v, %d devices", kept, provenance.Groups[0].DeviceCount)
	}
}

func TestDeviceCountIsSetWhenTheGroupIsCompiled(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(3)...), deviceListScript("phone", "Phone"))
	created, err := runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "phones"}, CreateGroupEntry{Name: "Phone", ScriptID: "phone", VUsers: 1, Role: GroupRoleObserver}))
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	test := runner.tests[created.ID]
	test.Status = "COMPLETE"
	trimTerminalManagedTestRuntime(test)
	if test.Groups[0].DeviceCount != 3 || test.Groups[1].DeviceCount != 0 {
		t.Fatalf("device counts = %d, %d", test.Groups[0].DeviceCount, test.Groups[1].DeviceCount)
	}
	if text, _ := json.Marshal(test.Groups[1]); strings.Contains(string(text), `"device_`) {
		t.Fatalf("a group without a list serializes as %s", text)
	}
}

// A stored run that is compiled again keeps what it was told.
func TestRecompiledRunKeepsItsDeviceAvailability(t *testing.T) {
	runner := newDeviceGroupRunner(t, deviceListScript("phones", "Phones", namedDevices(2)...))
	created, err := runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "phones"}))
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.RLock()
	test := runner.tests[created.ID]
	runner.mu.RUnlock()
	test.Groups[0].DeviceAvailability = &GroupDeviceAvailability{State: "available"}
	test.Groups[0].script = nil
	if err := runner.restoreManagedTestRuntime(test); err != nil {
		t.Fatal(err)
	}
	if got := test.Groups[0]; got.script == nil || got.DeviceCount != 2 || got.DeviceAvailability == nil || got.DeviceAvailability.State != "available" {
		t.Fatalf("recompiled group = %+v, %d devices", got.DeviceAvailability, got.DeviceCount)
	}
}

func TestPreparedRunChecksDevicesAgainAtStart(t *testing.T) {
	for _, mode := range []string{"local", "distributed", "distributed, its server gone"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
			cloud := useFakeAvailability(t)
			server, durable := newTimeslotServer(t)
			if mode != "local" {
				WithExecutionBackend(newPreparedDeviceBackend(t))(server.runner)
			}
			script := cloudDeviceGroup("Phones", testKobitonHub, namedDevices(2)...).script
			script.ProjectID = "proj-a"
			want := `device availability: group "Phones", device 2: busy`
			serverGone := strings.HasSuffix(mode, "gone")
			if serverGone {
				// Preparing the run does not ask the server; its start does.
				address := closedAddress(t)
				script.Config.Appium.Provider.Name, script.Config.Appium.ServerURL = "generic", "http://"+address
				want = "prepared generator refused to start: "
			}
			if _, err := server.runner.StoreScriptDurable(script); err != nil {
				t.Fatal(err)
			}
			run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepared devices", ProjectID: "proj-a", Duration: "1m", Groups: []CreateGroupEntry{{Name: "Phones", ScriptID: script.ID}}, scriptShakeoutProvided: true, resourceBaselineProvided: true})
			if err != nil {
				t.Fatal(err)
			}
			if response := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", nil); response.Code != http.StatusAccepted {
				t.Fatalf("prepare: %d %s", response.Code, response.Body.String())
			}
			var preparation *storage.Preparation
			waitForCondition(t, 10*time.Second, func() bool {
				preparation, err = durable.(storage.PreparationStore).LatestPreparation(run.ID)
				return err == nil && preparation != nil && (preparation.State == "ready" || preparation.State == "failed")
			}, "the preparation to settle")
			if preparation.State != "ready" {
				current, _ := server.runner.GetTest(run.ID)
				t.Fatalf("not ready: %s", current.Error)
			}
			// Somebody takes the phone while the run waits.
			if !serverGone {
				cloud.answers(deviceStates(map[string]deviceprovider.DeviceAvailability{"Pixel 2": unavailableDevice("busy")}))
			}
			if err := server.runner.StartTestWithOptions(run.ID, StartTestOptions{PreparationID: preparation.ID, ExpectedPreparationRevision: preparation.ExecutionRevision}); err != nil {
				t.Fatal(err)
			}
			var current *ManagedTest
			waitForCondition(t, 15*time.Second, func() bool {
				var found bool
				current, found = server.runner.GetTest(run.ID)
				return found && isTerminalTestStatus(current.Status)
			}, "the run to fail")
			if current.Status != "FAILED" || !strings.Contains(current.Error, want) {
				t.Fatalf("start = %s %q", current.Status, current.Error)
			}
			if serverGone {
				return
			}
			asked := cloud.asked()
			if len(asked) != 2 || asked[1].BusyWait != 0 || cloud.budgets[1] > 20*time.Second {
				t.Fatalf("%d checks, the last with %s to wait of %s", len(asked), asked[len(asked)-1].BusyWait, cloud.budgets[len(asked)-1])
			}
		})
	}
}

// newPreparedDeviceBackend runs on one generator.
func newPreparedDeviceBackend(t *testing.T) *distributedExecutionBackend {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	rpcServer := grpc.NewServer()
	service := generatorrpc.NewService("gen-devices", 10, generatorrpc.WithExecution(), generatorrpc.WithRunSupervisionRequired(60*time.Second, 0), generatorrpc.WithExecutionEpochStatePath(filepath.Join(t.TempDir(), "epoch.json")))
	pb.RegisterGeneratorControlServer(rpcServer, service)
	go func() { _ = rpcServer.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = service.Shutdown(ctx)
		rpcServer.Stop()
	})
	backend := newDistributedExecutionBackend([]string{"device-peer"}, 2*time.Second, func(ctx context.Context, target string) (generatorClient, error) {
		return generatorrpc.Dial(ctx, target, grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	})
	backend.enableRunSupervision(60*time.Second, 10*time.Second)
	return backend
}

// deviceHubPeer is a generator that holds a preparation.
type deviceHubPeer struct {
	preparationFixtureClient
	hubs int
	err  error
}

func (p *deviceHubPeer) CheckPreparationDeviceHubs(_ context.Context, id string, generation uint64, groups map[string]int32, token []byte, claims map[string]*pb.RuntimeResourceClaim) (map[string]*pb.RuntimeResourceAdmission, error) {
	p.hubs++
	if id == "" || generation != 7 || len(groups) == 0 || len(token) != 1 || len(claims) != 0 {
		return nil, errors.New("wrong identity")
	}
	return nil, p.err
}

func TestPreparedDistributedRunChecksItsDeviceHubs(t *testing.T) {
	runner, test := deviceCheckRun(t, loadRunGroup("Load", 2), deviceRunGroup("Phones", 1))
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	test.executionBackend, test.executionCtx = backend, t.Context()
	var mu sync.Mutex
	states := map[string]int{}
	peer := func(name string) *deviceHubPeer {
		return &deviceHubPeer{preparationFixtureClient: preparationFixtureClient{check: func(context.Context, string, uint64, map[string]int32, []byte) error {
			mu.Lock()
			defer mu.Unlock()
			states[name]++
			return nil
		}}}
	}
	load, phones := peer("load"), peer("phones")
	shards := map[string][]GeneratorShardSummary{"Load": {{Group: "Load", Target: "gen-a", VUsers: 2}}, "Phones": {{Group: "Phones", Target: "gen-b", VUsers: 1}}}
	install := func(clients map[string]generatorClient) error {
		return backend.installPreparationReadiness(runner, test, shards, clients, 7, []byte{1})
	}
	clients := map[string]generatorClient{"gen-a": load, "gen-b": phones}
	if err := install(clients); err != nil {
		t.Fatal(err)
	}
	// While it waits, only the reservations are checked.
	if err := test.preparationPeerCheck(t.Context()); err != nil || states["load"] != 1 || states["phones"] != 1 || phones.hubs != 0 {
		t.Fatalf("waiting: %v, %v, %d hub checks", err, states, phones.hubs)
	}
	if err := backend.checkPreparedDeviceHubs(t.Context(), runner, test); err != nil || phones.hubs != 1 || load.hubs != 0 || states["load"] != 2 || states["phones"] != 1 {
		t.Fatalf("start: %v, %v, hub checks %d and %d", err, states, phones.hubs, load.hubs)
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{status.Error(codes.FailedPrecondition, `group "Phones": the Appium server at lab.test does not answer`), `prepared generator refused to start: group "Phones": the Appium server at lab.test does not answer`},
		{status.Error(codes.Unavailable, "dial https://gen:secret@gen-b"), "prepared peer reservation unavailable"},
	} {
		phones.err = tc.err
		if err := install(clients); err != nil {
			t.Fatal(err)
		}
		if err := backend.checkPreparedDeviceHubs(t.Context(), runner, test); err == nil || err.Error() != tc.want {
			t.Fatalf("error = %v, want %s", err, tc.want)
		}
	}
	// A prepared run that ends without a start lets go of the check, which
	// holds the clients and the supervision token.
	phones.err = nil
	if err := install(clients); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	ended := *test
	ended.Groups, ended.Status = slices.Clone(test.Groups), "ABORTED"
	trimTerminalManagedTestRuntime(&ended)
	runner.mu.Unlock()
	if ended.preparationDeviceHubCheck != nil {
		t.Fatal("an ended run keeps its hub check")
	}
	// A generator that cannot do it is refused while the run is prepared.
	if err := install(map[string]generatorClient{"gen-a": load, "gen-b": &phones.preparationFixtureClient}); err == nil {
		t.Fatal("a generator without the check was accepted")
	}
	// Without a device list there is nothing to ask for.
	test.Groups[1].script = httpScript("phones", "Phones")
	if err := install(clients); err != nil || test.preparationDeviceHubCheck != nil {
		t.Fatalf("listless: %v, check left %t", err, test.preparationDeviceHubCheck != nil)
	}
}

// closedAddress is a local address where nothing listens.
func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func TestLocalRunChecksItsDeviceHubs(t *testing.T) {
	address := closedAddress(t)
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	server, _ := newRuntimeOverrideTestServer(t)
	script := deviceListScript("phones", "Phones", namedDevices(2)...)
	script.Config.Appium.ServerURL = "http://" + address
	server.runner.StoreScript(script)
	test, err := server.runner.CreateTest(deviceRunRequest(CreateGroupEntry{Name: "Phones", ScriptID: "phones"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := server.runner.StartTest(test.ID); err != nil {
		t.Fatal(err)
	}
	failed := waitForTestStatusWithin(t, server.runner, test.ID, 60*time.Second, "FAILED")
	if !strings.HasPrefix(failed.Error, `local runtime preflight: group "Phones" device hub check: `) || !strings.Contains(failed.Error, address) || failed.StartedAt != nil {
		t.Fatalf("started at %v, error = %q, want the server that did not answer before the start", failed.StartedAt, failed.Error)
	}
}
