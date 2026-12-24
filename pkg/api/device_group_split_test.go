package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// sessionHub is an Appium server that writes down the udid each session asks
// for and refuses the ones in refuse.
type sessionHub struct {
	*httptest.Server
	mu     sync.Mutex
	asked  []string
	refuse []string
}

func newSessionHub(t *testing.T, refuse ...string) *sessionHub {
	t.Helper()
	hub := &sessionHub{refuse: refuse}
	hub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			var body struct {
				Capabilities struct {
					AlwaysMatch map[string]any `json:"alwaysMatch"`
				} `json:"capabilities"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			udid := fmt.Sprint(body.Capabilities.AlwaysMatch["appium:udid"])
			hub.mu.Lock()
			hub.asked = append(hub.asked, udid)
			hub.mu.Unlock()
			if slices.Contains(hub.refuse, udid) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"value":{"error":"session not created","message":"no phone"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s","capabilities":{}}}`))
		case strings.HasSuffix(r.URL.Path, "/element"):
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	t.Cleanup(hub.Close)
	return hub
}

func (h *sessionHub) sessions() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Sorted(slices.Values(h.asked))
}

// startExecutingGenerator starts a generator that runs what it is assigned,
// and says how to reach it.
func startExecutingGenerator(t *testing.T, id string, capacity int) generatorDial {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	service := generatorrpc.NewService(id, capacity, generatorrpc.WithExecution())
	pb.RegisterGeneratorControlServer(server, service)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = service.Shutdown(ctx)
		server.Stop()
	})
	return func(ctx context.Context, target string) (generatorClient, error) {
		return generatorrpc.Dial(ctx, target,
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
			grpc.WithTransportCredentials(insecure.NewCredentials()))
	}
}

// Two groups on one script, each with its own list, share the script's VUser
// ordinals. However many generators the groups are split over, and whenever
// a generator joins, each listed device is asked for one session, and the
// run says which iterations a device that never opened left out.
func TestEveryListedDeviceIsOpenedOnce(t *testing.T) {
	const late = "gen-late"
	for _, tc := range []struct {
		name string
		// capacities are the generators' VUser limits; none is a local run.
		capacities []int
		// joins is when gen-late can be reached: while the run's capacity is
		// provided, or only once the run is on its way.
		joins  string
		refuse []string
		status string
	}{
		{name: "local"},
		{name: "local, one device fails", refuse: []string{"tablet-2"}},
		{name: "one generator", capacities: []int{10}},
		{name: "two generators", capacities: []int{3, 2}},
		{name: "two generators, one device fails", capacities: []int{2, 3}, refuse: []string{"tablet-2"}},
		{name: "more generators than devices", capacities: []int{1, 1, 1, 1, 1, 1, 1}},
		{name: "one joins before placement", capacities: []int{2, 1}, joins: "provisioned"},
		{name: "one joins after the start", capacities: []int{3, 2}, joins: "started"},
		{name: "every device fails", capacities: []int{3, 2}, refuse: []string{"phone-1", "phone-2", "phone-3", "tablet-1", "tablet-2"}, status: "FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			hub := newSessionHub(t, tc.refuse...)
			runner := NewTestRunner(1, NewHub(), nil)
			var assignment *GeneratorAssignmentSettings
			var reachable atomic.Bool
			if len(tc.capacities) > 0 {
				dials, targets := map[string]generatorDial{}, []string{}
				add := func(target string, capacity int) {
					dials[target], targets = startExecutingGenerator(t, target, capacity), append(targets, target)
				}
				for index, capacity := range tc.capacities {
					add(fmt.Sprintf("gen-%d", index), capacity)
				}
				// The groups are split over the generators named here.
				assignment = &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts}
				if tc.joins != "" {
					add(late, 10)
				}
				assignment.SelectedTargets = targets
				if tc.joins == "started" {
					assignment.SelectedTargets = targets[:len(tc.capacities)]
				}
				backend := newDistributedExecutionBackend(targets, 5*time.Second, func(ctx context.Context, target string) (generatorClient, error) {
					if target == late && !reachable.Load() {
						return nil, errors.New("not up yet")
					}
					return dials[target](ctx, target)
				})
				if tc.joins == "provisioned" {
					backend.ensureRunCapacity = func(context.Context, *ManagedTest) error { reachable.Store(true); return nil }
				}
				runner.setExecutionBackend(backend)
			}
			off := false
			script := deviceListScript("devices", "Devices", dsl.AppiumDevice{UDID: "phone-1"}, dsl.AppiumDevice{UDID: "phone-2"}, dsl.AppiumDevice{UDID: "phone-3"})
			script.Config.Appium.ServerURL = hub.URL
			script.Config.Appium.Metrics.Enabled = &off
			script.Config.RunLogic.Iterations = 2
			script.Actions[0].Params = map[string]any{"settle": "none"}
			runner.StoreScript(script)
			request := deviceRunRequest(
				CreateGroupEntry{Name: "Phones", ScriptID: script.ID, Assignment: assignment},
				CreateGroupEntry{Name: "Tablets", ScriptID: script.ID, Assignment: assignment, RuntimeSettings: devicesOverride(dsl.AppiumDevice{UDID: "tablet-1"}, dsl.AppiumDevice{UDID: "tablet-2"})},
			)
			request.Duration, request.TerminationMode = "", dsl.TerminationIterations
			run, err := runner.CreateTest(request)
			if err != nil {
				t.Fatal(err)
			}
			if err := runner.StartTest(run.ID); err != nil {
				t.Fatal(err)
			}
			if tc.joins == "started" {
				waitForCondition(t, 30*time.Second, func() bool { return len(hub.sessions()) > 0 }, "the first session")
				reachable.Store(true)
			}
			status := tc.status
			if status == "" {
				status = "COMPLETE"
			}
			ended := waitForStatusAny(t, runner, run.ID, 60*time.Second, "COMPLETE", "FAILED", "ABORTED")
			if ended.Status != status || (ended.Error == noDeviceOpenedError) != (status == "FAILED") {
				t.Fatalf("run ended %s %q, want %s", ended.Status, ended.Error, status)
			}
			if got := hub.sessions(); !slices.Equal(got, []string{"phone-1", "phone-2", "phone-3", "tablet-1", "tablet-2"}) {
				t.Fatalf("sessions asked for %v, want each device once", got)
			}
			placed := map[string][]string{}
			for _, shard := range ended.GeneratorShards {
				placed[shard.Group] = append(placed[shard.Group], shard.Target)
			}
			if len(tc.capacities) > 0 {
				if want := min(3, len(assignment.SelectedTargets)); len(placed["Phones"]) != want {
					t.Fatalf("placed on %v, want the 3 phones on %d generators", placed, want)
				}
			}
			if used := slices.Contains(slices.Concat(placed["Phones"], placed["Tablets"]), late); used != (tc.joins == "provisioned") {
				t.Fatalf("placed on %v, the late generator joined %q", placed, tc.joins)
			}
			var manifest *RunArchiveManifest
			waitForCondition(t, 30*time.Second, func() bool {
				manifest, err = runner.GetRunArchiveManifest(run.ID)
				return err == nil
			}, "the archive")
			var want []string
			switch len(tc.refuse) {
			case 1:
				want = []string{`Group "Tablets": 1 of 2 devices never opened: 2 iterations not run.`}
			case 5:
				want = []string{`Group "Phones": 3 of 3 devices never opened: 6 iterations not run.`, `Group "Tablets": 2 of 2 devices never opened: 4 iterations not run.`}
			}
			if !slices.Equal(manifest.DeviceWarnings, want) {
				t.Fatalf("device warnings = %q, want %q", manifest.DeviceWarnings, want)
			}
		})
	}
}

func TestDeviceRunWarnings(t *testing.T) {
	groups := []TestGroup{loadRunGroup("Load", 4), deviceRunGroup("Phones", 3), deviceRunGroup("Tablets", 2)}
	five := 5
	groups[1].Iterations, groups[2].Iterations = &five, &five
	for name, tc := range map[string]struct {
		mode   string
		opened map[string]int
		want   []string
	}{
		"all opened":           {dsl.TerminationIterations, map[string]int{"Load": 0, "Phones": 3, "Tablets": 2}, nil},
		"some did not":         {dsl.TerminationIterations, map[string]int{"Phones": 1, "Tablets": 2}, []string{`Group "Phones": 2 of 3 devices never opened: 10 iterations not run.`}},
		"a run by time":        {dsl.TerminationDuration, map[string]int{"Phones": 1, "Tablets": 0}, []string{`Group "Phones": 2 of 3 devices never opened.`}},
		"counts are not known": {dsl.TerminationIterations, nil, nil},
	} {
		if got := deviceRunWarnings(groups, tc.mode, tc.opened); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	one := 1
	groups[1].Iterations = &one
	if got := deviceRunWarnings(groups, dsl.TerminationIterations, map[string]int{"Phones": 2}); !slices.Equal(got, []string{`Group "Phones": 1 of 3 devices never opened: 1 iteration not run.`}) {
		t.Errorf("one iteration: %q", got)
	}
}
