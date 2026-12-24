package engine

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// evidenceStopProbe records, for each virtual user's protocol, whether its
// device evidence finish was cut short and whether the run's hard stop was
// in force at its teardown.
type evidenceStopProbe struct {
	scriptedResultProtocol
	mu        sync.Mutex
	hardStop  context.Context
	finished  bool
	cut       bool
	tornDown  bool
	stoppedAt bool
	ran       bool
	// order is the steps that ran and when the teardown steps were announced,
	// which takes begins.
	order  []string
	begins time.Duration
}

var (
	evidenceStopProbesMu sync.Mutex
	evidenceStopProbes   []*evidenceStopProbe
)

func init() {
	protocol.Register("device-evidence-stop-probe", func() protocol.Protocol {
		probe := &evidenceStopProbe{}
		evidenceStopProbesMu.Lock()
		evidenceStopProbes = append(evidenceStopProbes, probe)
		evidenceStopProbesMu.Unlock()
		return probe
	})
}

func resetEvidenceStopProbes(t *testing.T) {
	t.Helper()
	evidenceStopProbesMu.Lock()
	evidenceStopProbes = nil
	evidenceStopProbesMu.Unlock()
}

// snapshotEvidenceStopProbes returns the probes of virtual users: bound to
// the run or having run a step (the engine also makes instances it never
// runs).
func snapshotEvidenceStopProbes() []*evidenceStopProbe {
	evidenceStopProbesMu.Lock()
	all := append([]*evidenceStopProbe(nil), evidenceStopProbes...)
	evidenceStopProbesMu.Unlock()
	var ran []*evidenceStopProbe
	for _, probe := range all {
		probe.mu.Lock()
		if probe.ran || probe.hardStop != nil {
			ran = append(ran, probe)
		}
		probe.mu.Unlock()
	}
	return ran
}

func (p *evidenceStopProbe) Name() string { return "device-evidence-stop-probe" }

func (p *evidenceStopProbe) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	p.mu.Lock()
	p.ran = true
	if len(p.order) == 0 || p.order[len(p.order)-1] != action.Name {
		p.order = append(p.order, action.Name)
	}
	p.mu.Unlock()
	// A short step, so a shed virtual user is usually mid-step.
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Millisecond):
	}
	return &protocol.Result{ActionName: action.Name, Success: true, Duration: time.Millisecond}, nil
}

func (p *evidenceStopProbe) BindDeviceEvidence(*protocol.DeviceEvidenceShare, protocol.DeviceArtifactHandoff) {
}

func (p *evidenceStopProbe) BindRunHardStop(ctx context.Context) {
	p.mu.Lock()
	p.hardStop = ctx
	p.mu.Unlock()
}

func (p *evidenceStopProbe) BeginTeardownSteps() {
	p.mu.Lock()
	p.order = append(p.order, "teardown steps come")
	begins := p.begins
	p.mu.Unlock()
	time.Sleep(begins)
}

func (p *evidenceStopProbe) FinishDeviceArtifacts(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finished = true
	p.cut = errors.Is(ctx.Err(), context.Canceled)
}

func (p *evidenceStopProbe) Teardown(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tornDown = true
	p.stoppedAt = p.hardStop != nil && p.hardStop.Err() != nil
	return nil
}

func (p *evidenceStopProbe) state() (finished, cut, tornDown, hardStopped bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.finished, p.cut, p.tornDown, p.stoppedAt
}

func evidenceStopGroup(vusers int, allowZero bool) GroupConfig {
	return GroupConfig{
		Name: "devices",
		Script: &dsl.Script{
			Name:     "device-evidence-stop",
			Protocol: "device-evidence-stop-probe",
			Actions:  []dsl.Action{{Name: "main", Type: "request", Target: "/"}},
		},
		VUsers:          vusers,
		AllowZeroVUsers: allowZero,
	}
}

// A duration end sheds every virtual user, but it is no hard stop: each
// pulls its last segment under the graceful bound and deletes its sessions.
func TestDurationEndKeepsTheFinalSegment(t *testing.T) {
	resetEvidenceStopProbes(t)
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{evidenceStopGroup(2, false)}, Duration: 150 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	probes := snapshotEvidenceStopProbes()
	if len(probes) == 0 {
		t.Fatal("no virtual user ran")
	}
	for i, probe := range probes {
		finished, cut, tornDown, hardStopped := probe.state()
		if !finished || !tornDown || cut || hardStopped {
			t.Fatalf("virtual user %d at the duration end: finished %v, cut %v, torn down %v, hard stop %v", i, finished, cut, tornDown, hardStopped)
		}
	}
}

// A scale-down sheds a virtual user the same way: no cut, every session
// deleted.
func TestScaleDownKeepsTheFinalSegment(t *testing.T) {
	resetEvidenceStopProbes(t)
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{evidenceStopGroup(0, true)}, Duration: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := mge.Run(ctx)
		done <- err
	}()
	select {
	case <-mge.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not become ready")
	}
	if err := mge.ScaleVUsers("devices", 2); err != nil {
		t.Fatal(err)
	}
	waitForActiveVUsers(t, mge, 2)
	if err := mge.ScaleVUsers("devices", 1); err != nil {
		t.Fatal(err)
	}
	// The shed virtual user finishes its evidence first; its protocol
	// teardown may wait for a free teardown slot.
	deadline := time.Now().Add(30 * time.Second)
	var shed *evidenceStopProbe
	for shed == nil && time.Now().Before(deadline) {
		for _, probe := range snapshotEvidenceStopProbes() {
			if finished, _, _, _ := probe.state(); finished {
				shed = probe
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	if shed == nil {
		evidenceStopProbesMu.Lock()
		all := len(evidenceStopProbes)
		evidenceStopProbesMu.Unlock()
		t.Fatalf("no virtual user was shed: %d running probes of %d", len(snapshotEvidenceStopProbes()), all)
	}
	shed.mu.Lock()
	cut, runStopped := shed.cut, shed.hardStop != nil && shed.hardStop.Err() != nil
	shed.mu.Unlock()
	if cut || runStopped {
		t.Fatalf("the shed virtual user: cut %v, run hard stop %v", cut, runStopped)
	}
	mge.GracefulStop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not end")
	}
}

// The virtual user an at_once lifecycle block runs on is bound to the run's
// hard stop like every other: its device evidence follows the same rule.
func TestAtOnceLifecycleBindsTheRunHardStop(t *testing.T) {
	resetEvidenceStopProbes(t)
	group := evidenceStopGroup(1, false)
	group.InitStrategy = "at_once"
	group.Script.Init = []dsl.Action{{Name: "setup", Type: "request", Target: "/setup"}}
	group.Script.Teardown = []dsl.Action{{Name: "cleanup", Type: "request", Target: "/cleanup"}}
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{group}, Duration: 150 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	probes := snapshotEvidenceStopProbes()
	// The init block's, the teardown block's and the virtual user's.
	if len(probes) < 3 {
		t.Fatalf("%d protocols ran, want the two lifecycle blocks' and the virtual user's", len(probes))
	}
	for i, probe := range probes {
		probe.mu.Lock()
		ran, bound := probe.ran, probe.hardStop != nil
		probe.mu.Unlock()
		if ran && !bound {
			t.Fatalf("protocol %d ran a step without the run's hard stop bound", i)
		}
	}
}

// The protocol is told before the first teardown step, however the run ends,
// and only when there is one.
func TestProtocolIsToldBeforeTheTeardownSteps(t *testing.T) {
	const told = "teardown steps come"
	for name, tc := range map[string]struct {
		stop     func(*MultiGroupEngine)
		atOnce   bool
		teardown []dsl.Action
	}{
		"a graceful stop":   {stop: (*MultiGroupEngine).GracefulStop, teardown: []dsl.Action{{Name: "cleanup", Type: "request", Target: "/"}}},
		"a hard stop":       {stop: (*MultiGroupEngine).Stop, teardown: []dsl.Action{{Name: "cleanup", Type: "request", Target: "/"}}},
		"at once":           {stop: (*MultiGroupEngine).GracefulStop, atOnce: true, teardown: []dsl.Action{{Name: "cleanup", Type: "request", Target: "/"}}},
		"no teardown steps": {stop: (*MultiGroupEngine).Stop},
	} {
		t.Run(name, func(t *testing.T) {
			resetEvidenceStopProbes(t)
			group := evidenceStopGroup(1, false)
			group.Script.Teardown = tc.teardown
			if tc.atOnce {
				group.InitStrategy = "at_once"
			}
			mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{group}, Duration: 30 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = mge.Run(context.Background())
			}()
			waitForActiveVUsers(t, mge, 1)
			for end := time.Now().Add(10 * time.Second); len(stepOrder()) == 0 && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			tc.stop(mge)
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the run did not end")
			}
			order := stepOrder()
			first := slices.Index(order, told)
			if len(tc.teardown) == 0 {
				if first >= 0 {
					t.Fatalf("told without teardown steps: %v", order)
				}
				return
			}
			if first < 0 || slices.Index(order, "cleanup") < first || slices.Contains(order[first:], "main") {
				t.Fatalf("the order is %v", order)
			}
		})
	}
}

// stepOrder joins what the probes saw, in the order they were made.
func stepOrder() []string {
	var order []string
	for _, probe := range snapshotEvidenceStopProbes() {
		probe.mu.Lock()
		order = append(order, probe.order...)
		probe.mu.Unlock()
	}
	return order
}

// What the protocol does before the teardown steps counts in no transaction
// that is still open, and takes none of the steps' own time.
func TestTimeBeforeTheTeardownStepsIsLeftOut(t *testing.T) {
	t.Setenv("APEXLOAD_TEARDOWN_TIMEOUT", "300ms")
	const begins = 400 * time.Millisecond
	probe := &evidenceStopProbe{begins: begins}
	vu := &VUser{Proto: probe, Metrics: NewMetricsCollector(16), Script: &dsl.Script{Teardown: []dsl.Action{{Name: "cleanup", Type: "request", Target: "/"}}}, userWorkStarted: true, Variables: map[string]string{}}
	state := &sourceTransactionRuntimeState{startedAt: time.Now()}
	vu.sourceTransactions = map[string]*sourceTransactionRuntimeState{"checkout": state}
	run := &vuserRun{vu: vu, cfg: &vu.Script.Config, ctx: context.Background(), iterCtx: context.Background(), logger: slog.New(slog.DiscardHandler)}
	run.runTeardown()
	if took := sourceTransactionDuration(state, time.Now()); took >= begins {
		t.Errorf("the open transaction counts %v", took)
	}
	if !slices.Contains(probe.order, "cleanup") {
		t.Errorf("the teardown step had no time left: %v", probe.order)
	}
}

// An explicit hard stop still cuts the pull at once, and the teardown sees
// it (it does not wait on lost sessions).
func TestExplicitHardStopCutsThePull(t *testing.T) {
	resetEvidenceStopProbes(t)
	mge, err := NewMultiGroup(MultiGroupConfig{Groups: []GroupConfig{evidenceStopGroup(1, false)}, Duration: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := mge.Run(context.Background())
		done <- err
	}()
	waitForActiveVUsers(t, mge, 1)
	mge.Stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not end")
	}
	probes := snapshotEvidenceStopProbes()
	if len(probes) != 1 {
		t.Fatalf("%d virtual users", len(probes))
	}
	if finished, cut, tornDown, hardStopped := probes[0].state(); !finished || !cut || !tornDown || !hardStopped {
		t.Fatalf("after a hard stop: finished %v, cut %v, torn down %v, hard stop %v", finished, cut, tornDown, hardStopped)
	}
}

// When the protocol teardown cannot start, the artifacts the protocol
// still holds are abandoned: files removed, scratch released, each counted.
type abandoningProtocol struct {
	slowEvidenceProtocol
	abandoned bool
}

func (p *abandoningProtocol) AbandonDeviceArtifacts() { p.abandoned = true }

func TestTeardownThatCannotStartAbandonsDeviceArtifacts(t *testing.T) {
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	proto := &abandoningProtocol{}
	if err := callProtocolTeardownWithMode(ctx, proto, &RedactionConfig{}, slots, true); err == nil {
		t.Fatal("a teardown with no free slot started")
	}
	if !proto.abandoned {
		t.Fatal("the protocol's device artifacts were not abandoned")
	}
}
