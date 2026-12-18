package api

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

func goalCapTestRun() *ManagedTest {
	target := 20.0
	return &ManagedTest{
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target},
		Groups: []TestGroup{
			{Name: "Store_Browse", VUsers: 2},
			{Name: "Store_Cart", VUsers: 2},
			{Name: "Canary", VUsers: 1, Role: GroupRoleObserver},
		},
		goalControl: &goalControllerState{},
	}
}

func TestGoalThroughputCapsHoldEachGoalGroupToItsTarget(t *testing.T) {
	test := goalCapTestRun()
	caps := goalThroughputCapsLocked(test, time.Now())
	if len(caps) != 2 || caps["Store_Browse"] <= 0 || caps["Store_Cart"] <= 0 {
		t.Fatalf("caps = %v, want the two load groups capped", caps)
	}
	if _, observer := caps["Canary"]; observer {
		t.Fatal("an observer canary must never be throughput-capped")
	}
	if total := caps["Store_Browse"] + caps["Store_Cart"]; math.Abs(total-20) > 1e-9 {
		t.Fatalf("caps sum to %v, want the 20 TPS goal", total)
	}
	test.ScenarioMode = "vuser_driven"
	if caps := goalThroughputCapsLocked(test, time.Now()); caps != nil {
		t.Fatalf("a VUser-driven run must not be capped, got %v", caps)
	}
}

// A traffic-profile run starts at its first point: before the scheduler
// applies it, the seed VUsers would otherwise run uncapped (the 103.5 req/s
// start against a 2 TPS profile).
func TestGoalThroughputCapsStartTrafficProfileAtFirstPoint(t *testing.T) {
	test := goalCapTestRun()
	test.TrafficProfile = &TrafficProfile{
		RuntimeTarget: "tps",
		Mappings: []TrafficProfileMapping{
			{GroupName: "Store_Browse", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 1}, {OffsetMS: 12000, Target: 1.5}}},
			{GroupName: "Store_Cart", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 1}}},
		},
	}
	initial := goalThroughputCapsLocked(test, time.Now())
	if initial["Store_Browse"] != 1 || initial["Store_Cart"] != 1 {
		t.Fatalf("initial caps = %v, want each group at its first profile point", initial)
	}
	// Once the scheduler has applied a group's point, the applied target wins,
	// and a group whose point is not applied yet stays at its first point
	// rather than being suspended by the other group's sync.
	test.GoalTargets = map[string]GoalTargetStatus{"Store_Browse": {Group: "Store_Browse", TargetTPS: 4}}
	if caps := goalThroughputCapsLocked(test, time.Now()); caps["Store_Browse"] != 4 || caps["Store_Cart"] != 1 {
		t.Fatalf("caps = %v, want the applied 4 TPS target and Store_Cart still at its first point", caps)
	}

	groups := []engine.GroupConfig{{Name: "Store_Browse"}, {Name: "Store_Cart"}, {Name: "Canary"}}
	applyInitialGoalThroughputCaps(groups, initial)
	if !groups[0].ThroughputCapEnabled || groups[0].ThroughputCapTPS != 1 || groups[2].ThroughputCapEnabled {
		t.Fatalf("engine groups = %+v, want the profile groups capped and the canary not", groups)
	}
}

func TestThroughputCapShareSplitsByShardVUsers(t *testing.T) {
	if got := throughputCapShare(12, 1, 4, 2); got != 3 {
		t.Fatalf("share of 1 of 4 VUsers at 12 TPS = %v, want 3", got)
	}
	if got := throughputCapShare(12, 0, 0, 3); got != 4 {
		t.Fatalf("even split before VUsers = %v, want 4", got)
	}
	if got := throughputCapShare(0, 2, 4, 2); got != 0 {
		t.Fatalf("a suspended group's share = %v, want 0", got)
	}
}

func TestGoalWindowAveragesTenSecondsOncePerSample(t *testing.T) {
	state := &goalControllerState{}
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	for second := 0; second < 15; second++ {
		tps := 20.0
		if second >= 10 {
			tps = 30
		}
		sample := goalThroughputSample{at: start.Add(time.Duration(second) * time.Second), run: tps, runTarget: 20, groups: map[string]float64{"g": tps / 2}, groupTargets: map[string]float64{"g": 10}}
		window := goalWindowMeans(state, sample)
		if second == 14 {
			// The last 10 s hold seconds 5–14: five at 20 and five at 30.
			if math.Abs(window.run-25) > 1e-9 || math.Abs(window.groups["g"]-12.5) > 1e-9 || window.runTarget != 20 {
				t.Fatalf("window = %+v, want 25 run and 12.5 group TPS against 20", window)
			}
		}
		recordGoalThroughputSample(state, sample)
	}
	// Re-recording the same sample adds nothing, and reading the window records nothing.
	before := len(state.throughputWindow)
	recordGoalThroughputSample(state, goalThroughputSample{at: start.Add(14 * time.Second), run: 999})
	goalWindowMeans(state, goalThroughputSample{at: start.Add(15 * time.Second), run: 999})
	if len(state.throughputWindow) != before {
		t.Fatal("the window grew without a newly published sample")
	}
}

// A traffic profile steps its target every few seconds. Each sample is judged
// against the target it ran under: stepping 10 → 8 while delivering exactly
// each target must read as on target, not 25% over.
func TestGoalWindowJudgesEachSampleAgainstItsOwnTarget(t *testing.T) {
	state := &goalControllerState{}
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	for second := 0; second < 10; second++ {
		target := 10.0
		if second >= 5 {
			target = 8
		}
		sample := goalThroughputSample{at: start.Add(time.Duration(second) * time.Second), run: target, runTarget: target, groups: map[string]float64{"g": target}, groupTargets: map[string]float64{"g": target}}
		window := goalWindowMeans(state, sample)
		if gap := signedGoalGapPct(window.run, window.runTarget); gap == nil || math.Abs(*gap) > 1e-9 {
			t.Fatalf("second %d: gap = %v, want on target", second, gap)
		}
		if gap := signedGoalGapPct(window.groups["g"], window.groupTargets["g"]); gap == nil || math.Abs(*gap) > 1e-9 {
			t.Fatalf("second %d: group gap = %v, want on target", second, gap)
		}
		recordGoalThroughputSample(state, sample)
	}
}

// An observer canary carries no target, so its traffic is not goal throughput.
func TestGoalThroughputSampleCountsOnlyGoalGroups(t *testing.T) {
	test := goalCapTestRun()
	live := &LiveMetrics{Timestamp: time.Now(), TPS: 21, GroupMetrics: map[string]*GroupLiveMetrics{
		"Store_Browse": {TPS: 10}, "Store_Cart": {TPS: 10}, "Canary": {TPS: 1},
	}}
	sample := goalThroughputSampleOf(test, live, currentGoalTargetStatuses(test, live.Timestamp))
	if sample.run != 20 || sample.runTarget != 20 {
		t.Fatalf("sample = %+v, want 20 TPS against 20 without the canary", sample)
	}
}

func TestSignedGoalGapIsPositiveUnderAndNegativeOver(t *testing.T) {
	if gap := signedGoalGapPct(17, 20); gap == nil || math.Abs(*gap-15) > 1e-9 {
		t.Fatalf("gap for 17 against 20 = %v, want +15 (under)", gap)
	}
	if gap := signedGoalGapPct(27.8, 20); gap == nil || math.Abs(*gap+39) > 1e-9 {
		t.Fatalf("gap for 27.8 against 20 = %v, want -39 (over)", gap)
	}
	if signedGoalGapPct(10, 0) != nil {
		t.Fatal("no target means no gap")
	}
}

// The goal run of the review ran 39% over its goal for a minute and only a
// shortfall ever warned. Both directions now warn, over the 10 s window.
func TestGoalRunWarnsWhenOverAndUnderTarget(t *testing.T) {
	test := goalCapTestRun()
	over := -39.0
	alerts := buildThresholdAlerts(test, &LiveMetrics{TargetTPS: 20, GoalWindowTPS: 27.8, GoalGapPct: &over, TPS: 26}, ThresholdSettings{})
	alert := findAlert(alerts, "throughput_over_pct")
	if alert == nil || alert["value"] != 27.8 || alert["window"] != goalThroughputWindowLabel || alert["gap_pct"] != 39.0 {
		t.Fatalf("over-target alert = %v", alerts)
	}
	event := thresholdAlertNotificationEvent(test, "RUNNING", alert, time.Now())
	if !strings.Contains(event.Summary, "27.80 TPS (10 s avg) is above target 20.00 TPS (39.00% over)") {
		t.Fatalf("summary = %q", event.Summary)
	}

	under := 15.0
	alerts = buildThresholdAlerts(test, &LiveMetrics{TargetTPS: 20, GoalWindowTPS: 17, GoalGapPct: &under, TPS: 21.8, ThroughputTargetMissed: true}, ThresholdSettings{})
	if alert := findAlert(alerts, "throughput_gap_pct"); alert == nil || alert["value"] != 17.0 {
		t.Fatalf("under-target alert = %v, want the 10 s figure, not the last sample", alerts)
	}

	near := 3.0
	if alerts := buildThresholdAlerts(test, &LiveMetrics{TargetTPS: 20, GoalWindowTPS: 19.4, GoalGapPct: &near, ThroughputTargetMissed: true}, ThresholdSettings{}); findAlert(alerts, "throughput_gap_pct") != nil {
		t.Fatal("a goal run within 5% of its target over the window must not warn on one noisy sample")
	}
}

func findAlert(alerts []map[string]any, metric string) map[string]any {
	for _, alert := range alerts {
		if alert["metric"] == metric {
			return alert
		}
	}
	return nil
}

func TestGoalAttainmentJudgesTenSecondWindows(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 120; second++ {
		tps := 21.0
		if second >= 60 {
			tps = 27.8
		}
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(time.Duration(second) * time.Second), TPS: tps, TargetTPS: 20})
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || attainment.Windows != 12 || attainment.WithinWindows != 6 || attainment.OverWindows != 6 || attainment.UnderWindows != 0 {
		t.Fatalf("attainment = %+v, want 6 within and 6 over of 12 windows", attainment)
	}
	if math.Abs(attainment.AchievedAverageTPS-24.4) > 1e-9 || attainment.TargetAverageTPS != 20 {
		t.Fatalf("averages = %+v, want 24.4 delivered against 20", attainment)
	}
	if buildRunArchiveGoalAttainment([]IntervalSummaryRecord{{Timestamp: start, TPS: 50}}, nil) != nil {
		t.Fatal("a run without a TPS target has no attainment")
	}

	report := &RunArchiveReport{}
	report.Overview.GoalAttainment = attainment
	concerns := strings.Join(reportConditionalConcerns(report), "; ")
	if !strings.Contains(concerns, "throughput was off its goal in 6 of 12 10-second windows (6 over, 0 under)") {
		t.Fatalf("concerns = %q", concerns)
	}
	findings := deriveReportFindings(report)
	if len(findings) == 0 || findings[0].Title != "Throughput above its goal" ||
		!strings.Contains(findings[0].Observed, "The goal averaged 20.0 TPS and the run delivered 24.4 TPS") {
		t.Fatalf("findings = %+v", findings)
	}
}

type capRecordingClient struct {
	raceFakeGeneratorClient
	mu    sync.Mutex
	calls []generatorrpc.ThroughputCap
	err   error
}

func (c *capRecordingClient) SetThroughputCap(_ context.Context, request generatorrpc.ThroughputCap) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, request)
	return c.err
}

func (c *capRecordingClient) sent() []generatorrpc.ThroughputCap {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]generatorrpc.ThroughputCap(nil), c.calls...)
}

// A distributed goal group's cap is split by each generator's share of its
// VUsers, re-sent only when a share changes, and sent again in full after an
// evacuation (a replacement shard starts uncapped, maybe on a generator that
// held the group before).
func TestDistributedGoalCapsSplitBySharesAndResyncAfterEvacuation(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	a, b := &capRecordingClient{}, &capRecordingClient{}
	test := goalCapTestRun()
	test.ID = "distributed-goal-caps"
	test.Status = "RUNNING"
	test.executionGeneration = 7
	test.remoteGroupShards = map[string][]GeneratorShardSummary{
		"Store_Browse": {{Group: "Store_Browse", Target: "a", VUsers: 1}, {Group: "Store_Browse", Target: "b", VUsers: 3}},
	}
	test.remoteClientsByTarget = map[string]generatorClient{"a": a, "b": b}
	runner.tests[test.ID] = test
	backend := &distributedExecutionBackend{timeout: time.Second}

	// The run's goal shares 20 TPS by VUsers: Store_Browse holds 10.
	caps := goalThroughputCapsLocked(test, time.Now())
	backend.SetGroupThroughputCaps(runner, test, caps)
	if got := a.sent(); len(got) != 1 || got[0].TPS != 2.5 || got[0].GroupName != "Store_Browse" || got[0].ExecutionGeneration != 7 || !got[0].Enabled {
		t.Fatalf("generator a got %+v, want a 2.5 TPS share (1 of 4 VUsers)", got)
	}
	if got := b.sent(); len(got) != 1 || got[0].TPS != 7.5 {
		t.Fatalf("generator b got %+v, want a 7.5 TPS share", got)
	}
	backend.SetGroupThroughputCaps(runner, test, caps)
	if len(a.sent()) != 1 || len(b.sent()) != 1 {
		t.Fatal("an unchanged share was sent again")
	}

	// A sync through the runner with nothing changed sends nothing; after an
	// evacuation every share goes out again.
	test.executionBackend = backend
	runner.syncGoalThroughputCaps(test.ID)
	if len(a.sent()) != 1 || len(b.sent()) != 1 {
		t.Fatalf("a sync with unchanged shares sent again: a=%d b=%d", len(a.sent()), len(b.sent()))
	}
	runner.resyncGoalThroughputCaps(test.ID)
	if len(a.sent()) != 2 || len(b.sent()) != 2 {
		t.Fatalf("after an evacuation resync a=%d b=%d sends, want every share re-sent", len(a.sent()), len(b.sent()))
	}

	// A peer without the call is not asked again on every change.
	b.err = status.Error(codes.Unimplemented, "unknown method")
	test.remoteGroupShards["Store_Browse"][1].VUsers = 1
	backend.SetGroupThroughputCaps(runner, test, caps)
	backend.SetGroupThroughputCaps(runner, test, caps)
	if got := len(b.sent()); got != 3 {
		t.Fatalf("an Unimplemented peer was called %d times, want once more", got)
	}
}

// A generator fences the cap by the run's generation, its supervision token and
// the generator's current epoch session (HA-06). The controller sends the
// run's current term with every cap; a refusal (a lapsed epoch, or the term
// moved on) neither fails the run nor counts as sent, and a retry sends the
// share again under the term that then holds the run.
func TestDistributedGoalCapRefusedByTheEpochFenceIsSentAgainUnderTheNewTerm(t *testing.T) {
	previousDelay := goalThroughputCapRetryDelay
	goalThroughputCapRetryDelay = 20 * time.Millisecond
	t.Cleanup(func() { goalThroughputCapRetryDelay = previousDelay })
	runner := NewTestRunner(1, NewHub(), nil)
	a := &capRecordingClient{}
	test := goalCapTestRun()
	test.ID = "fenced-goal-caps"
	test.Status = "RUNNING"
	test.executionGeneration = 7
	oldToken := [generatorrpc.RunSupervisionTokenSize]byte{1}
	test.remoteRunSupervisionToken = oldToken
	test.remoteGroupShards = map[string][]GeneratorShardSummary{
		"Store_Browse": {{Group: "Store_Browse", Target: "a", VUsers: 1}},
	}
	test.remoteClientsByTarget = map[string]generatorClient{"a": a}
	backend := &distributedExecutionBackend{timeout: time.Second}
	test.executionBackend = backend
	runner.tests[test.ID] = test
	caps := goalThroughputCapsLocked(test, time.Now())

	a.err = status.Error(codes.FailedPrecondition, generatorrpc.ExecutionGenerationSessionExpiredMessage)
	backend.SetGroupThroughputCaps(runner, test, caps)
	got := a.sent()
	if len(got) == 0 || got[0].ExecutionGeneration != 7 || !slices.Equal(got[0].RunSupervisionToken, oldToken[:]) || got[0].TestID != test.ID {
		t.Fatalf("cap sent = %+v, want the run's generation 7 and its supervision token", got)
	}
	runner.mu.RLock()
	recorded, statusAfter := len(test.remoteThroughputCaps), test.Status
	runner.mu.RUnlock()
	if recorded != 0 || statusAfter != "RUNNING" {
		t.Fatalf("after a fenced cap: recorded=%d status=%s, want nothing recorded and the run still RUNNING", recorded, statusAfter)
	}

	// The run is handed to a new term (a successor, or this process after a
	// term rotation) with a rotated token; the generator accepts it, and the
	// retry delivers the share without another target change or scale.
	newToken := [generatorrpc.RunSupervisionTokenSize]byte{2}
	runner.mu.Lock()
	test.executionGeneration = 8
	test.remoteRunSupervisionToken = newToken
	runner.mu.Unlock()
	a.mu.Lock()
	a.err = nil
	a.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got = a.sent()
		if last := got[len(got)-1]; last.ExecutionGeneration == 8 {
			if !slices.Equal(last.RunSupervisionToken, newToken[:]) || last.TPS != got[0].TPS {
				t.Fatalf("cap re-sent = %+v, want the same share under the rotated token", last)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fenced cap was never retried under the new term: %+v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
	runner.mu.RLock()
	recorded = len(test.remoteThroughputCaps)
	runner.mu.RUnlock()
	if recorded != 1 {
		t.Fatalf("the accepted retry recorded %d shares, want 1", recorded)
	}
	// Once accepted, nothing is retried or sent again.
	sent := len(a.sent())
	time.Sleep(10 * goalThroughputCapRetryDelay)
	backend.SetGroupThroughputCaps(runner, test, caps)
	if len(a.sent()) != sent {
		t.Fatalf("an accepted share was sent again: %+v", a.sent())
	}

	// A peer that keeps refusing is retried a bounded number of times.
	a.mu.Lock()
	a.err = status.Error(codes.Unavailable, "previous execution generation is still being fenced")
	a.mu.Unlock()
	runner.mu.Lock()
	test.remoteThroughputCaps = nil
	runner.mu.Unlock()
	backend.SetGroupThroughputCaps(runner, test, caps)
	time.Sleep(time.Duration(goalThroughputCapMaxRetries+10) * goalThroughputCapRetryDelay * 2)
	refused := len(a.sent()) - sent
	if refused < 2 || refused > goalThroughputCapMaxRetries+1 {
		t.Fatalf("a refusing peer was asked %d times, want between 2 and %d", refused, goalThroughputCapMaxRetries+1)
	}
	time.Sleep(5 * goalThroughputCapRetryDelay)
	if len(a.sent())-sent != refused {
		t.Fatal("retries continued past the bound")
	}
}

// Applying one traffic-profile group's point must not store zero placeholders
// for the groups whose points are still to come: those read as applied and
// suspended the other groups at the start of the run.
func TestProfilePointDoesNotStorePlaceholderTargets(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	test := goalCapTestRun()
	test.ID = "profile-placeholders"
	test.Status = "RUNNING"
	test.TrafficProfile = &TrafficProfile{
		RuntimeTarget: "tps",
		Mappings: []TrafficProfileMapping{
			{GroupName: "Store_Browse", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 1}}},
			{GroupName: "Store_Cart", Points: []trafficprofile.RuntimePoint{{OffsetMS: 0, Target: 1}}},
		},
	}
	runner.tests[test.ID] = test
	if _, err := runner.updateGoalTargetTPS(test.ID, "Store_Browse", 1, true); err != nil {
		t.Fatalf("updateGoalTargetTPS: %v", err)
	}
	if _, stored := test.GoalTargets["Store_Cart"]; stored {
		t.Fatalf("goal targets = %+v, want no placeholder for Store_Cart", test.GoalTargets)
	}
	runner.mu.RLock()
	caps := goalThroughputCapsLocked(test, time.Now())
	runner.mu.RUnlock()
	if caps["Store_Cart"] != 1 {
		t.Fatalf("caps = %v, want Store_Cart held at its first point", caps)
	}
}

func TestGoalAttainmentLeavesObserverTrafficOut(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 20; second++ {
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(second) * time.Second), TPS: 21, TargetTPS: 20,
			Groups: map[string]*GroupLiveMetrics{"Store_Browse": {TPS: 20}, "Canary": {TPS: 1}},
		})
	}
	attainment := buildRunArchiveGoalAttainment(summaries, map[string]bool{"Canary": true})
	if attainment == nil || attainment.AchievedAverageTPS != 20 || attainment.WithinWindows != 2 {
		t.Fatalf("attainment = %+v, want 20 TPS delivered and both windows on goal", attainment)
	}
}

func TestUntargetedGoalGroupsCoverObserversAndUnmappedProfileGroups(t *testing.T) {
	provenance := RunArchiveProvenance{
		Groups:         []TestGroup{{Name: "Store_Browse"}, {Name: "Store_Inventory"}, {Name: "Canary", Role: GroupRoleObserver}},
		TrafficProfile: &TrafficProfile{RuntimeTarget: "tps", Mappings: []TrafficProfileMapping{{GroupName: "Store_Browse"}}},
	}
	got := untargetedGoalGroups(provenance)
	if len(got) != 2 || !got["Store_Inventory"] || !got["Canary"] {
		t.Fatalf("untargeted = %v, want the unmapped group and the canary", got)
	}
	provenance.TrafficProfile = nil
	if got := untargetedGoalGroups(provenance); len(got) != 1 || !got["Canary"] {
		t.Fatalf("goal-driven untargeted = %v, want only the canary", got)
	}
}

// Only the generator's own epoch-fence refusals count as fenced. Unavailable
// is also what gRPC reports for a generator it cannot reach, and a cap sent
// to a dead or partitioned generator is not one a retry under the next term
// would deliver.
func TestGoalThroughputCapEpochFencedMatchesOnlyTheGeneratorsFenceRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		fenced bool
	}{
		{"generation being persisted", status.Error(codes.Unavailable, generatorrpc.ExecutionGenerationTransitionPersistingMessage), true},
		{"previous generation being fenced", status.Error(codes.Unavailable, generatorrpc.ExecutionGenerationFencingMessage), true},
		{"lapsed epoch session", status.Error(codes.FailedPrecondition, generatorrpc.ExecutionGenerationSessionExpiredMessage), true},
		{"the term moved on", status.Error(codes.FailedPrecondition, "execution generation 7 is not active; current generation is 8"), true},
		{"wrapped fence", errors.Join(errors.New("cap"), status.Error(codes.Unavailable, generatorrpc.ExecutionGenerationFencingMessage)), true},
		{"unreachable generator", status.Error(codes.Unavailable, "connection error: desc = \"transport: Error while dialing: dial tcp 10.0.0.9:9090: connect: connection refused\""), false},
		{"closing transport", status.Error(codes.Unavailable, "error reading from server: EOF"), false},
		{"timed out", status.Error(codes.DeadlineExceeded, "context deadline exceeded"), false},
		{"canceled", status.Error(codes.Canceled, "context canceled"), false},
		{"token mismatch", status.Error(codes.FailedPrecondition, "run supervision token does not match the assignment"), false},
		{"engine refusal", status.Error(codes.FailedPrecondition, "set throughput cap: unknown group"), false},
		{"plain error", errors.New("execution generation 7 is not active; current generation is 8"), false},
	} {
		if got := goalThroughputCapEpochFenced(tc.err); got != tc.fenced {
			t.Errorf("%s: fenced = %v, want %v", tc.name, got, tc.fenced)
		}
	}
}

// Retry budgets are per generator and term: a generator that keeps refusing
// spends only its own, a cap it takes ends its episode, and a new execution
// generation starts a fresh one. A failure that is not a fence leaves the
// budgets alone.
func TestGoalThroughputCapRetryBudgetIsPerGeneratorAndTerm(t *testing.T) {
	control := &goalControllerState{}
	disarm := func() {
		control.capRetryMu.Lock()
		control.capRetryArmed = false
		control.capRetryMu.Unlock()
	}
	for attempt := 1; attempt <= goalThroughputCapMaxRetries; attempt++ {
		if !control.claimThroughputCapRetry(7, nil, []string{"stuck"}) {
			t.Fatalf("retry %d for a fenced generator was not granted", attempt)
		}
		if control.claimThroughputCapRetry(7, nil, []string{"stuck"}) {
			t.Fatalf("retry %d was granted twice while one was armed", attempt)
		}
		disarm()
	}
	if control.claimThroughputCapRetry(7, nil, []string{"stuck"}) {
		t.Fatal("a generator past its budget was retried again")
	}
	// A sync where every send failed with something other than a fence (a
	// timeout) records nothing and does not refill the stuck budget.
	if control.claimThroughputCapRetry(7, nil, nil) || control.claimThroughputCapRetry(7, nil, []string{"stuck"}) {
		t.Fatal("a sync without a fence refilled an exhausted budget")
	}
	// A later fence on a healthy generator still gets its retries.
	if !control.claimThroughputCapRetry(7, nil, []string{"stuck", "healthy"}) {
		t.Fatal("a fence on another generator got no retry because one generator spent its budget")
	}
	disarm()
	// A new term starts a fresh episode for the stuck generator too.
	if !control.claimThroughputCapRetry(8, nil, []string{"stuck"}) {
		t.Fatal("a fence under a new term got no retry")
	}
	disarm()
	// A generator that took a cap ends its episode.
	control.claimThroughputCapRetry(8, []string{"stuck", "healthy"}, nil)
	control.capRetryMu.Lock()
	episodes := len(control.capFenceEpisodes)
	control.capRetryMu.Unlock()
	if episodes != 0 {
		t.Fatalf("%d fence episodes left after every generator took its cap, want none", episodes)
	}
}

func fencedGoalCapRun(t *testing.T, id string, client *capRecordingClient) (*TestRunner, *ManagedTest, *distributedExecutionBackend) {
	t.Helper()
	previousDelay := goalThroughputCapRetryDelay
	goalThroughputCapRetryDelay = 20 * time.Millisecond
	t.Cleanup(func() { goalThroughputCapRetryDelay = previousDelay })
	runner := NewTestRunner(1, NewHub(), nil)
	test := goalCapTestRun()
	test.ID = id
	test.Status = "RUNNING"
	test.executionGeneration = 7
	test.remoteGroupShards = map[string][]GeneratorShardSummary{
		"Store_Browse": {{Group: "Store_Browse", Target: "a", VUsers: 1}},
	}
	test.remoteClientsByTarget = map[string]generatorClient{"a": client}
	backend := &distributedExecutionBackend{timeout: time.Second}
	test.executionBackend = backend
	runner.tests[test.ID] = test
	return runner, test, backend
}

// A cap that did not reach the generator (unreachable, or timed out) is not
// retried by the fence loop: it is not recorded, so the next sync sends it.
func TestGoalCapSentToAnUnreachableGeneratorIsNotRetriedAsFenced(t *testing.T) {
	for _, err := range []error{
		status.Error(codes.Unavailable, "connection error: desc = \"transport: Error while dialing: connect: connection refused\""),
		status.Error(codes.DeadlineExceeded, "context deadline exceeded"),
	} {
		a := &capRecordingClient{err: err}
		runner, test, backend := fencedGoalCapRun(t, "unreachable-goal-caps", a)
		backend.SetGroupThroughputCaps(runner, test, goalThroughputCapsLocked(test, time.Now()))
		time.Sleep(10 * goalThroughputCapRetryDelay)
		if got := len(a.sent()); got != 1 {
			t.Fatalf("%v: the generator was asked %d times, want once (no fence retry)", err, got)
		}
		test.goalControl.capRetryMu.Lock()
		armed, episodes := test.goalControl.capRetryArmed, len(test.goalControl.capFenceEpisodes)
		test.goalControl.capRetryMu.Unlock()
		if armed || episodes != 0 {
			t.Fatalf("%v: armed=%v episodes=%d, want no retry state", err, armed, episodes)
		}
		// The unrecorded cap goes out with the next sync.
		backend.SetGroupThroughputCaps(runner, test, goalThroughputCapsLocked(test, time.Now()))
		if got := len(a.sent()); got != 2 {
			t.Fatalf("%v: the next sync sent %d caps in all, want the unrecorded one again", err, got)
		}
	}
}

// A scheduled fence retry belongs to the run's execution context: once the run
// ends, the runner shuts down or this replica loses its lease, it is dropped
// and nothing more is sent.
func TestGoalCapFenceRetryStopsWithTheExecutionContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
	}{
		{"run context canceled", func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}},
		{"leadership epoch ended", func() (context.Context, context.CancelFunc) {
			// The epoch ends before the run context hears of it.
			epoch, endEpoch := context.WithCancel(context.Background())
			return context.WithValue(context.Background(), executionEpochContextKey{}, epoch), endEpoch
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &capRecordingClient{err: status.Error(codes.Unavailable, generatorrpc.ExecutionGenerationFencingMessage)}
			runner, test, backend := fencedGoalCapRun(t, "retry-context-goal-caps", a)
			ctx, cancel := tc.ctx()
			defer cancel()
			test.executionCtx = ctx
			goalThroughputCapRetryDelay = 200 * time.Millisecond
			backend.SetGroupThroughputCaps(runner, test, goalThroughputCapsLocked(test, time.Now()))
			test.goalControl.capRetryMu.Lock()
			armed := test.goalControl.capRetryArmed
			test.goalControl.capRetryMu.Unlock()
			if !armed {
				t.Fatal("setup: a fenced cap did not arm a retry")
			}
			cancel()
			deadline := time.Now().Add(5 * time.Second)
			for {
				test.goalControl.capRetryMu.Lock()
				armed = test.goalControl.capRetryArmed
				test.goalControl.capRetryMu.Unlock()
				if !armed {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the retry never ended after its context did")
				}
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(3 * goalThroughputCapRetryDelay)
			if got := len(a.sent()); got != 1 {
				t.Fatalf("the generator was asked %d times, want only the first send after the context ended", got)
			}
		})
	}
}

// Attainment judges each group with a target of its own, records how far the
// worst windows strayed either way, and reports attempted TPS only when the
// run recorded failures.
func TestGoalAttainmentJudgesGroupsAndExtremes(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 30; second++ {
		fast, slow, slowAttempted := 10.0, 10.0, 0.0
		switch {
		case second < 10:
			slow = 6 // 40 % short
		case second < 20:
			fast = 12 // 20 % over
		default:
			slow, slowAttempted = 8, 10 // failing: 20 % short on passes
		}
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp:    start.Add(time.Duration(second) * time.Second),
			TPS:          fast + slow,
			AttemptedTPS: fast + max(slow, slowAttempted),
			TargetTPS:    20,
			Groups: map[string]*GroupLiveMetrics{
				"fast": {TPS: fast, TargetTPS: 10},
				"slow": {TPS: slow, AttemptedTPS: slowAttempted, TargetTPS: 10},
			},
		})
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || attainment.Windows != 3 {
		t.Fatalf("attainment = %+v, want 3 windows", attainment)
	}
	if math.Abs(attainment.WorstShortfallPct-20) > 1e-9 || math.Abs(attainment.PeakOvershootPct-10) > 1e-9 {
		t.Fatalf("extremes = %+v, want 20%% worst shortfall and 10%% peak overshoot", attainment)
	}
	// Passed averages 18.67; attempted counts the failing window at 20.
	if math.Abs(attainment.AttemptedAverageTPS-(16+22+20)/3.0) > 1e-9 {
		t.Fatalf("attempted average = %v, want %v", attainment.AttemptedAverageTPS, (16+22+20)/3.0)
	}
	fast, slow := attainment.ByGroup["fast"], attainment.ByGroup["slow"]
	if fast.Windows != 3 || fast.OverWindows != 1 || fast.WithinWindows != 2 || fast.AttemptedAverageTPS != 0 || math.Abs(fast.PeakOvershootPct-20) > 1e-9 {
		t.Fatalf("fast = %+v, want 1 over and 2 within, no attempted figure", fast)
	}
	if slow.UnderWindows != 2 || slow.WithinWindows != 1 || math.Abs(slow.WorstShortfallPct-40) > 1e-9 || math.Abs(slow.AttemptedAverageTPS-(6+10+10)/3.0) > 1e-9 {
		t.Fatalf("slow = %+v, want 2 under, 40%% worst shortfall and an attempted average", slow)
	}
}

// An untargeted canary that fails must not make the goal read as failing:
// its attempted rate, derived from its counts in an older archive, leaves the
// run's attempted series with it.
func TestGoalAttainmentLeavesAnUntargetedGroupsFailuresOut(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 36, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 20; second++ {
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp:    start.Add(time.Duration(second) * time.Second),
			TPS:          25,
			AttemptedTPS: 30,
			TargetTPS:    20,
			Groups: map[string]*GroupLiveMetrics{
				"shop":   {TPS: 20, TargetTPS: 20, Transactions: 200},
				"canary": {TPS: 5, Transactions: 50, Errors: 50},
			},
		})
		if second >= 10 {
			// The canary fails outright: its attempted rate comes from its
			// errors over the sample window.
			last := &summaries[len(summaries)-1]
			last.SampleWindowSeconds = 10
			last.TPS = 20
			last.AttemptedTPS = 25
			last.Groups["canary"] = &GroupLiveMetrics{Errors: 50}
		}
	}
	attainment := buildRunArchiveGoalAttainment(summaries, map[string]bool{"canary": true})
	if attainment == nil || attainment.WithinWindows != attainment.Windows {
		t.Fatalf("attainment = %+v, want every window on target", attainment)
	}
	if attainment.AttemptedAverageTPS != 0 {
		t.Fatalf("attempted average = %v, want none: the targeted load never failed", attainment.AttemptedAverageTPS)
	}
}

func TestDistributedGoalCapAndWaitingJudgePerShard(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	targetTPS := 100.0
	runner := NewTestRunner(1, NewHub(), nil)
	gen1, gen2 := &capRecordingClient{}, &capRecordingClient{}
	test := &ManagedTest{
		ID:           "dist-uneven-cap",
		Status:       "RUNNING",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &targetTPS},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: targetTPS}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:  &goalControllerState{},
	}
	test.remoteGroupShards = map[string][]GeneratorShardSummary{
		"checkout": {
			{Group: "checkout", Target: "gen-1", VUsers: 50},
			{Group: "checkout", Target: "gen-2", VUsers: 50},
		},
	}
	test.remoteClientsByTarget = map[string]generatorClient{"gen-1": gen1, "gen-2": gen2}
	runner.tests[test.ID] = test
	backend := &distributedExecutionBackend{timeout: time.Second}

	w1, w2 := 25.0, 0.0
	batches := map[string]generatorrpc.MetricsBatch{
		"gen-1": {
			TestID: test.ID, GeneratorID: "gen-1", TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			FleetMetrics: &generatorrpc.MetricAggregate{Name: "fleet", Count: 50, TPS: 50},
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &w1,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 50, TPS: 50},
			}},
		},
		"gen-2": {
			TestID: test.ID, GeneratorID: "gen-2", TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			FleetMetrics: &generatorrpc.MetricAggregate{Name: "fleet", Count: 20, TPS: 20},
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &w2,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 20, TPS: 20},
			}},
		},
	}

	// Feed 5 seconds of uneven-shard batches so the goal window settles.
	for i := 5; i >= 0; i-- {
		sampleAt := now.Add(-time.Duration(i) * time.Second)
		for target, b := range batches {
			b.BatchSequence = uint64(6 - i)
			b.TimestampUnixMs = sampleAt.UnixMilli()
			backend.storeRemoteMetricsBatchOnly(runner, test, target, b)
		}
		combined, fleetTPS, gTPS := aggregateDistributedMetricsBatches(test.ID, batches)
		combined.TimestampUnixMs = sampleAt.UnixMilli()
		live := buildLiveMetricsFromDistributedBatch(test, combined, fleetTPS, gTPS)
		live.TargetTPS = targetTPS
		live.GroupMetrics["checkout"].TargetTPS = targetTPS
		if i > 0 {
			recordPublishedGoalThroughput(test, live)
		} else {
			plan := planGoalGroupScaleUp(test, sampleAt, live)
			if plan.targets["checkout"] <= 100 {
				t.Fatalf("uneven-shard fleet with gen-2 at 0 waiting must NOT be treated as fleet capLimited: plan = %#v", plan)
			}
		}
	}

	// Sync distributed caps: gen-1 (25/50 busy delivering 50 TPS => capacity ~100)
	// must receive a higher cap share than gen-2 (50/50 busy delivering 20 TPS => capacity 20).
	caps := goalThroughputCapsLocked(test, now)
	backend.SetGroupThroughputCaps(runner, test, caps)
	s1, s2 := gen1.sent(), gen2.sent()
	if len(s1) == 0 || len(s2) == 0 {
		t.Fatalf("expected cap RPCs to both generators, got gen-1=%d gen-2=%d", len(s1), len(s2))
	}
	if !(s1[len(s1)-1].TPS > 55 && s2[len(s2)-1].TPS < 45 && math.Abs(s1[len(s1)-1].TPS+s2[len(s2)-1].TPS-100) < 1e-6) {
		t.Fatalf("uneven-shard cap shares = gen-1 %.2f, gen-2 %.2f, want delivery-weighted split (~83.3 / ~16.7)", s1[len(s1)-1].TPS, s2[len(s2)-1].TPS)
	}

	// Once the higher cap relieves gen-1's waiting (both shards report waiting=0
	// at 70 TPS + 20 TPS < 100 TPS), caps must NOT ping-pong back to 50/50.
	zeroWait := 0.0
	calmBatches := map[string]generatorrpc.MetricsBatch{
		"gen-1": {
			TestID: test.ID, GeneratorID: "gen-1", BatchSequence: 10, TimestampUnixMs: now.Add(time.Second).UnixMilli(), WindowMs: 1000,
			FleetMetrics: &generatorrpc.MetricAggregate{Name: "fleet", Count: 70, TPS: 70},
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &zeroWait,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 70, TPS: 70},
			}},
		},
		"gen-2": {
			TestID: test.ID, GeneratorID: "gen-2", BatchSequence: 10, TimestampUnixMs: now.Add(time.Second).UnixMilli(), WindowMs: 1000,
			FleetMetrics: &generatorrpc.MetricAggregate{Name: "fleet", Count: 20, TPS: 20},
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &zeroWait,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 20, TPS: 20},
			}},
		},
	}
	for target, b := range calmBatches {
		backend.storeRemoteMetricsBatchOnly(runner, test, target, b)
	}
	backend.SetGroupThroughputCaps(runner, test, caps)
	if s1After, s2After := gen1.sent(), gen2.sent(); len(s1After) > 0 && len(s2After) > 0 {
		if s1After[len(s1After)-1].TPS <= 55 || s2After[len(s2After)-1].TPS >= 45 {
			t.Fatalf("after waiting cleared, caps ping-ponged to gen-1=%.2f gen-2=%.2f, want asymmetric weighted caps retained", s1After[len(s1After)-1].TPS, s2After[len(s2After)-1].TPS)
		}
	}

	// Partial RPC failure on a <3% target step must not commit remoteGroupCapTargets
	// so the failed shard retries on the next sync.
	gen2.err = errors.New("temporary rpc error")
	smallStep := map[string]float64{"checkout": 98}
	backend.SetGroupThroughputCaps(runner, test, smallStep)
	s2BeforeRetry := len(gen2.sent())
	gen2.err = nil
	backend.SetGroupThroughputCaps(runner, test, smallStep)
	if len(gen2.sent()) != s2BeforeRetry+1 {
		t.Fatalf("failed shard did not retry on next sync after <3%% step: calls before=%d after=%d", s2BeforeRetry, len(gen2.sent()))
	}

	// Partial and 100% failing shards must count successful executions (not total
	// Count) in attemptedTPSOf so remoteShardDeliveryCapacity stays accurate.
	runnerFail := NewTestRunner(1, NewHub(), nil)
	failTest := &ManagedTest{
		ID:           "dist-shard-fail-capacity",
		Name:         "Distributed shard failure capacity",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
	}
	runnerFail.tests[failTest.ID] = failTest
	zeroWaitFail := 0.0
	failBatches := map[string]generatorrpc.MetricsBatch{
		"partial-fail": {
			TestID: failTest.ID, GeneratorID: "partial-fail", BatchSequence: 1, TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &zeroWaitFail,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 100, Errors: 50, TPS: 50},
			}},
		},
		"total-fail": {
			TestID: failTest.ID, GeneratorID: "total-fail", BatchSequence: 1, TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &zeroWaitFail,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 100, Errors: 100, TPS: 0},
			}},
		},
	}
	for target, b := range failBatches {
		backend.storeRemoteMetricsBatchOnly(runnerFail, failTest, target, b)
	}
	if got := failTest.remoteShardDeliveryCapacity[throughputCapKey("partial-fail", "checkout")]; math.Abs(got-2.0) > 1e-6 {
		t.Fatalf("partial-fail shard delivery capacity = %.4f TPS/VU, want 2.0", got)
	}
	if got := failTest.remoteShardDeliveryCapacity[throughputCapKey("total-fail", "checkout")]; math.Abs(got-2.0) > 1e-6 {
		t.Fatalf("total-fail shard delivery capacity = %.4f TPS/VU, want 2.0", got)
	}

	// Small-VUser sharded groups (4 shards x 3 VUsers = 12 VUsers, each with 0.36
	// waiting at ~12% warm reserve) must report ThroughputCapAllShardsWaiting=true
	// using the scaled per-shard floor (0.5 / 4 = 0.125), while a cold assigned
	// peer that has not yet sent a batch leaves cap-waiting unknown.
	smallWait := 0.36
	smallBatches := map[string]generatorrpc.MetricsBatch{
		"gen-a": {TestID: "small-sharded", GeneratorID: "gen-a", WindowMs: 1000, Groups: []generatorrpc.GroupMetric{{Name: "checkout", ActiveVUsers: 3, ThroughputCapWaiting: &smallWait, Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 5, TPS: 5}}}},
		"gen-b": {TestID: "small-sharded", GeneratorID: "gen-b", WindowMs: 1000, Groups: []generatorrpc.GroupMetric{{Name: "checkout", ActiveVUsers: 3, ThroughputCapWaiting: &smallWait, Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 5, TPS: 5}}}},
		"gen-c": {TestID: "small-sharded", GeneratorID: "gen-c", WindowMs: 1000, Groups: []generatorrpc.GroupMetric{{Name: "checkout", ActiveVUsers: 3, ThroughputCapWaiting: &smallWait, Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 5, TPS: 5}}}},
		"gen-d": {TestID: "small-sharded", GeneratorID: "gen-d", WindowMs: 1000, Groups: []generatorrpc.GroupMetric{{Name: "checkout", ActiveVUsers: 3, ThroughputCapWaiting: &smallWait, Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 5, TPS: 5}}}},
	}
	smallCombined, _, _ := aggregateDistributedMetricsBatches("small-sharded", smallBatches)
	if len(smallCombined.Groups) != 1 || smallCombined.Groups[0].ThroughputCapAllShardsWaiting == nil || !*smallCombined.Groups[0].ThroughputCapAllShardsWaiting {
		t.Fatalf("4x3 VUser shards with 0.36 waiting each: got %+v, want ThroughputCapAllShardsWaiting=true", smallCombined.Groups)
	}

	// Asymmetric shard split (20 VUsers with 2.4 waiting + 2 VUsers with 0.24 waiting,
	// both at 12% warm reserve) must also report ThroughputCapAllShardsWaiting=true
	// via VUser-weighted perShardMin (0.5 * 2 / 22 = 0.0454, 0.24 >= max(0.0454, 0.10)).
	asymBigWait, asymSmallWait := 2.4, 0.24
	asymBatches := map[string]generatorrpc.MetricsBatch{
		"gen-big":   {TestID: "asym-sharded", GeneratorID: "gen-big", WindowMs: 1000, Groups: []generatorrpc.GroupMetric{{Name: "checkout", ActiveVUsers: 20, ThroughputCapWaiting: &asymBigWait, Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 40, TPS: 40}}}},
		"gen-small": {TestID: "asym-sharded", GeneratorID: "gen-small", WindowMs: 1000, Groups: []generatorrpc.GroupMetric{{Name: "checkout", ActiveVUsers: 2, ThroughputCapWaiting: &asymSmallWait, Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 4, TPS: 4}}}},
	}
	asymCombined, _, _ := aggregateDistributedMetricsBatches("asym-sharded", asymBatches)
	if len(asymCombined.Groups) != 1 || asymCombined.Groups[0].ThroughputCapAllShardsWaiting == nil || !*asymCombined.Groups[0].ThroughputCapAllShardsWaiting {
		t.Fatalf("20+2 VUser asymmetric shards at 12%% warm reserve: got %+v, want ThroughputCapAllShardsWaiting=true", asymCombined.Groups)
	}

	runnerCold := NewTestRunner(1, NewHub(), nil)
	coldTest := &ManagedTest{
		ID:           "cold-shard-cap",
		Status:       "RUNNING",
		ScenarioMode: "goal_oriented",
		Groups:       []TestGroup{{Name: "checkout", VUsers: 6}},
	}
	coldTest.remoteGroupShards = map[string][]GeneratorShardSummary{
		"checkout": {
			{Group: "checkout", Target: "gen-a", VUsers: 3},
			{Group: "checkout", Target: "gen-b", VUsers: 3},
		},
	}
	runnerCold.tests[coldTest.ID] = coldTest
	coldLive, _, _ := backend.applyRemoteMetricsBatch(runnerCold, coldTest, "gen-a", generatorrpc.MetricsBatch{
		TestID: coldTest.ID, GeneratorID: "gen-a", BatchSequence: 1, TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
		FleetMetrics: &generatorrpc.MetricAggregate{Name: "fleet", Count: 5, TPS: 5},
		Groups: []generatorrpc.GroupMetric{{
			Name: "checkout", ActiveVUsers: 3, ThroughputCapWaiting: &smallWait,
			Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 5, TPS: 5},
		}},
	})
	if gm := coldLive.GroupMetrics["checkout"]; gm == nil || gm.CapWaitingVUsers != nil || gm.capAllShardsWaiting != nil {
		t.Fatalf("with gen-b cold (unreported), expected cap-waiting state nil, got %+v", gm)
	}
}

type stripCapFeatureHeartbeatStream struct {
	pb.GeneratorControl_HeartbeatServer
}

func (s stripCapFeatureHeartbeatStream) Send(pong *pb.HeartbeatPong) error {
	cloned := proto.Clone(pong).(*pb.HeartbeatPong)
	cloned.CompatibleFeatures = slices.DeleteFunc(append([]string(nil), pong.GetCompatibleFeatures()...), func(f string) bool {
		return strings.EqualFold(f, generatorrpc.FeatureThroughputCapV1)
	})
	return s.GeneratorControl_HeartbeatServer.Send(cloned)
}

type stripCapFeatureServer struct {
	pb.GeneratorControlServer
}

func (s stripCapFeatureServer) Heartbeat(stream pb.GeneratorControl_HeartbeatServer) error {
	return s.GeneratorControlServer.Heartbeat(stripCapFeatureHeartbeatStream{GeneratorControl_HeartbeatServer: stream})
}

type evacCapRecordingClient struct {
	*generatorrpc.Client
	mu       sync.Mutex
	assigned []generatorrpc.Assignment
	adjusted map[string]int32
}

func (c *evacCapRecordingClient) AssignWork(ctx context.Context, a generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	c.mu.Lock()
	c.assigned = append(c.assigned, a)
	c.mu.Unlock()
	return c.Client.AssignWork(ctx, a)
}

func (c *evacCapRecordingClient) AdjustVUsers(_ context.Context, adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	c.mu.Lock()
	if c.adjusted == nil {
		c.adjusted = make(map[string]int32)
	}
	c.adjusted[adj.GroupName] = adj.TargetVUsers
	c.mu.Unlock()
	return generatorrpc.AdjustmentResult{Accepted: true, CurrentVUsers: adj.TargetVUsers}, nil
}

func (c *evacCapRecordingClient) adjustedVUsers(group string) int32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.adjusted[group]
}

func startEvacCapTestClient(t *testing.T, id string, stripCapFeature bool) *evacCapRecordingClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	var handler pb.GeneratorControlServer = generatorrpc.NewService(
		id,
		100,
		generatorrpc.WithExecution(),
	)
	if stripCapFeature {
		handler = stripCapFeatureServer{GeneratorControlServer: handler}
	}
	pb.RegisterGeneratorControlServer(server, handler)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := generatorrpc.Dial(
		ctx,
		id,
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &evacCapRecordingClient{Client: client}
}

func TestEvacuationReplacementShardReceivesInitialThroughputCapAndResyncRetries(t *testing.T) {
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_DIR", t.TempDir())
	backend := newDistributedExecutionBackend([]string{"gen-1", "gen-2", "gen-3"}, 5*time.Second, nil)
	runner := NewTestRunner(5, NewHub(), nil)
	t.Cleanup(runner.beginShutdown)

	script := &dsl.Script{
		ID:       "evac-cap-script",
		Name:     "Evac Cap",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:  []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
	}
	target100 := 100.0
	group := TestGroup{
		Name:                     "checkout",
		ScriptID:                 "evac-cap-script",
		ScriptName:               "Evac Cap",
		Protocol:                 "http",
		VUsers:                   100,
		script:                   script,
		throughputCapInitialCost: 4.0,
	}
	test := &ManagedTest{
		ID:           "run-evac-cap",
		Name:         "Evac Cap",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{group},
		goalControl:  &goalControllerState{},
	}
	gen2Client := startEvacCapTestClient(t, "gen-2", false)
	gen3Capable := startEvacCapTestClient(t, "gen-3", false)
	ctx := context.Background()
	_, _, _, rollback, err := backend.applyEvacuationShardAdjustments(
		ctx, ctx, runner, test, test.ID, 0, false, time.Minute, time.Second, false,
		map[string]TestGroup{"checkout": group}, []TestGroup{group},
		map[string]generatorClient{"gen-2": gen2Client, "gen-3": gen3Capable},
		map[string]*generatorrpc.MetricsStream{},
		map[string][]GeneratorShardSummary{"checkout": {
			{Group: "checkout", Target: "gen-1", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
			{Group: "checkout", Target: "gen-2", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
		}},
		map[string][]GeneratorShardSummary{"checkout": {
			{Group: "checkout", Target: "gen-3", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
			{Group: "checkout", Target: "gen-2", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
		}},
		"gen-1", nil,
	)
	if err != nil {
		t.Fatalf("applyEvacuationShardAdjustments error = %v", err)
	}
	if rollback != nil {
		_ = rollback()
	}
	if len(gen3Capable.assigned) != 1 {
		t.Fatalf("expected 1 replacement AssignWork call, got %d", len(gen3Capable.assigned))
	}
	assign := gen3Capable.assigned[0]
	if !assign.ThroughputCapEnabled || math.Abs(assign.ThroughputCapTPS-50) > 1e-6 || math.Abs(assign.ThroughputCapInitialCost-4.0) > 1e-6 {
		t.Fatalf("evacuation replacement AssignWork caps = enabled:%v tps:%.2f cost:%.2f, want true / 50 / 4.0",
			assign.ThroughputCapEnabled, assign.ThroughputCapTPS, assign.ThroughputCapInitialCost)
	}

	// Legacy peer without throughput_cap_v1 must receive disabled/0/0 to avoid assignment fingerprint drift.
	gen3Legacy := startEvacCapTestClient(t, "gen-3", true)
	testLegacy := &ManagedTest{
		ID:           "run-evac-cap-legacy",
		Name:         "Evac Cap Legacy",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{group},
		goalControl:  &goalControllerState{},
	}
	_, _, _, rollbackLegacy, err := backend.applyEvacuationShardAdjustments(
		ctx, ctx, runner, testLegacy, testLegacy.ID, 0, false, time.Minute, time.Second, false,
		map[string]TestGroup{"checkout": group}, []TestGroup{group},
		map[string]generatorClient{"gen-3": gen3Legacy},
		map[string]*generatorrpc.MetricsStream{},
		map[string][]GeneratorShardSummary{"checkout": {{Group: "checkout", Target: "gen-1", VUsers: 50}}},
		map[string][]GeneratorShardSummary{"checkout": {{Group: "checkout", Target: "gen-3", VUsers: 50}}},
		"gen-1", nil,
	)
	if err != nil {
		t.Fatalf("legacy applyEvacuationShardAdjustments error = %v", err)
	}
	if rollbackLegacy != nil {
		_ = rollbackLegacy()
	}
	if len(gen3Legacy.assigned) != 1 {
		t.Fatalf("expected 1 legacy AssignWork call, got %d", len(gen3Legacy.assigned))
	}
	if legacy := gen3Legacy.assigned[0]; legacy.ThroughputCapEnabled || legacy.ThroughputCapTPS != 0 || legacy.ThroughputCapInitialCost != 0 {
		t.Fatalf("legacy evacuation AssignWork caps = %+v, want disabled/0/0", legacy)
	}

	// resyncGoalThroughputCaps(forgetSent) must retain remoteShardDeliveryCapacity and set
	// remoteCapSyncPending when a shard RPC fails transiently so distributedGroupCapNeedsSyncLocked stays true.
	runnerResync := NewTestRunner(1, NewHub(), nil)
	runnerResync.setExecutionBackend(backend)
	t.Cleanup(runnerResync.beginShutdown)
	failClient := &capRecordingClient{err: errors.New("transient rpc timeout")}
	resyncTest := &ManagedTest{
		ID:           "resync-retry-cap",
		Name:         "Resync Retry",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 50}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards:           map[string][]GeneratorShardSummary{"checkout": {{Group: "checkout", Target: "gen-1", VUsers: 50}}},
			remoteClientsByTarget:       map[string]generatorClient{"gen-1": failClient},
			remoteShardDeliveryCapacity: map[string]float64{throughputCapKey("gen-1", "checkout"): 2.0},
		},
	}
	runnerResync.tests[resyncTest.ID] = resyncTest
	runnerResync.resyncGoalThroughputCaps(resyncTest.ID)
	runnerResync.mu.RLock()
	capRetained := resyncTest.remoteShardDeliveryCapacity[throughputCapKey("gen-1", "checkout")]
	syncPending := resyncTest.remoteCapSyncPending
	needsSync := distributedGroupCapNeedsSyncLocked(resyncTest, time.Now().UTC())
	runnerResync.mu.RUnlock()
	if capRetained != 2.0 || !syncPending || !needsSync {
		t.Fatalf("after failed resync: capRetained=%v syncPending=%v needsSync=%v, want 2.0 / true / true", capRetained, syncPending, needsSync)
	}
}

type adoptedResyncCapClient struct {
	*rendezvousLifecycleClient
	mu   sync.Mutex
	sent []generatorrpc.ThroughputCap
}

func (c *adoptedResyncCapClient) SetThroughputCap(_ context.Context, capReq generatorrpc.ThroughputCap) error {
	c.mu.Lock()
	c.sent = append(c.sent, capReq)
	c.mu.Unlock()
	return nil
}

func (c *adoptedResyncCapClient) caps() []generatorrpc.ThroughputCap {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]generatorrpc.ThroughputCap(nil), c.sent...)
}

func TestNonRestartAdoptedRunResyncsThroughputCaps(t *testing.T) {
	t.Setenv(config.EnvArchiveDir, t.TempDir())
	runner, store, _ := newAdoptionTestRunner(t)
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	target80 := 80.0
	started := time.Now().UTC()
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	group := TestGroup{Name: "checkout", VUsers: 10}
	run := &ManagedTest{
		ID:                  "adopted-nonrestart-cap",
		Name:                "Adopted Non-Restart Cap",
		ProjectID:           storage.DefaultProjectID,
		Status:              "RUNNING",
		ScenarioMode:        "goal_oriented",
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target80},
		GoalTargets:         map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target80}},
		Groups:              []TestGroup{group},
		StartedAt:           &started,
		Duration:            time.Minute,
		executionCtx:        runCtx,
		cancel:              cancel,
		executionGeneration: term.generation,
	}
	if err := store.SaveTest(&storage.TestRecord{ID: run.ID, ProjectID: run.ProjectID, Name: run.Name, Status: run.Status, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	run.remoteGroupShards = map[string][]GeneratorShardSummary{
		"checkout": {{Group: "checkout", Target: "gen-a:9091", VUsers: 10}},
	}
	runner.mu.Lock()
	runner.tests[run.ID] = run
	runner.mu.Unlock()
	backend := runner.execution.(*distributedExecutionBackend)
	_, stream := openScriptedMetricsStream(t, run.ID, term.generation)
	base, _ := newTestGeneratorRPCClient(t, "adopted-cap-gen", 20)
	client := &adoptedResyncCapClient{
		rendezvousLifecycleClient: &rendezvousLifecycleClient{Client: base, stream: stream},
	}
	t.Cleanup(func() {
		runner.mu.Lock()
		run.Status = "COMPLETE"
		runner.mu.Unlock()
		cancel()
		backend.closeRemoteResources(runner, run)
	})
	run.adoptedResume = &adoptedRunResume{
		generation: term.generation,
		ownerID:    term.ownerID,
		secured:    true,
		adopted:    map[string]generatorClient{"gen-a:9091": client},
		// Deliberately empty restarted: non-restart HA failover.
	}
	runner.resumeAdoptedRun(run)

	caps := client.caps()
	if len(caps) != 1 || !caps[0].Enabled || math.Abs(caps[0].TPS-80) > 1e-6 {
		t.Fatalf("non-restart HA adoption pushed caps = %+v, want 1 enabled cap at 80 TPS", caps)
	}

	// Mixed adopted + completed HA adoption: completed shard gen-done must NOT
	// receive SetThroughputCap RPCs or keep remoteCapSyncPending=true, while
	// live shard gen-live receives the full 80 TPS share.
	runnerMixed, storeMixed, _ := newAdoptionTestRunner(t)
	termMixed, err := runnerMixed.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	ctxMixed, cancelMixed := context.WithCancel(context.Background())
	t.Cleanup(cancelMixed)
	mixedRun := &ManagedTest{
		ID:                  "adopted-mixed-complete-cap",
		Name:                "Adopted Mixed Complete Cap",
		ProjectID:           storage.DefaultProjectID,
		Status:              "RUNNING",
		ScenarioMode:        "goal_oriented",
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target80},
		GoalTargets:         map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target80}},
		Groups:              []TestGroup{{Name: "checkout", VUsers: 20}},
		StartedAt:           &started,
		Duration:            time.Minute,
		executionCtx:        ctxMixed,
		cancel:              cancelMixed,
		executionGeneration: termMixed.generation,
	}
	if err := storeMixed.SaveTest(&storage.TestRecord{ID: mixedRun.ID, ProjectID: mixedRun.ProjectID, Name: mixedRun.Name, Status: mixedRun.Status, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	mixedRun.remoteGroupShards = map[string][]GeneratorShardSummary{
		"checkout": {
			{Group: "checkout", Target: "gen-done:9091", VUsers: 10},
			{Group: "checkout", Target: "gen-live:9092", VUsers: 10},
		},
	}
	runnerMixed.mu.Lock()
	runnerMixed.tests[mixedRun.ID] = mixedRun
	runnerMixed.mu.Unlock()
	backendMixed := runnerMixed.execution.(*distributedExecutionBackend)
	_, streamMixed := openScriptedMetricsStream(t, mixedRun.ID, termMixed.generation)
	baseMixed, _ := newTestGeneratorRPCClient(t, "adopted-live-gen", 20)
	liveClient := &adoptedResyncCapClient{
		rendezvousLifecycleClient: &rendezvousLifecycleClient{Client: baseMixed, stream: streamMixed},
	}
	doneClient := &capRecordingClient{err: status.Error(codes.NotFound, "unknown test")}
	t.Cleanup(func() {
		runnerMixed.mu.Lock()
		mixedRun.Status = "COMPLETE"
		runnerMixed.mu.Unlock()
		cancelMixed()
		backendMixed.closeRemoteResources(runnerMixed, mixedRun)
	})
	mixedRun.adoptedResume = &adoptedRunResume{
		generation: termMixed.generation,
		ownerID:    termMixed.ownerID,
		secured:    true,
		adopted:    map[string]generatorClient{"gen-live:9092": liveClient},
		completed:  map[string]generatorClient{"gen-done:9091": doneClient},
	}
	mixedRun.remoteTargetStates = map[string]string{"gen-done:9091": "complete"}
	runnerMixed.resumeAdoptedRun(mixedRun)

	if len(doneClient.sent()) != 0 {
		t.Fatalf("completed shard received SetThroughputCap calls = %+v, want 0", doneClient.sent())
	}
	liveCaps := liveClient.caps()
	if len(liveCaps) != 1 || !liveCaps[0].Enabled || math.Abs(liveCaps[0].TPS-80) > 1e-6 {
		t.Fatalf("live shard caps = %+v, want full 80 TPS cap", liveCaps)
	}
	runnerMixed.mu.RLock()
	pendingAfterMixed := mixedRun.remoteCapSyncPending
	runnerMixed.mu.RUnlock()
	if pendingAfterMixed {
		t.Fatal("remoteCapSyncPending remained true after syncing all active shards")
	}

	// Partial shard completion in aggregateDistributedMetricsBatches: a terminal
	// batch with ThroughputCapWaiting=nil must NOT suppress ThroughputCapAllShardsWaiting
	// or inflate ActiveVUsers on the surviving active shard.
	waitLive := 50.0
	now := time.Now().UTC()
	combined, _, _ := aggregateDistributedMetricsBatches(mixedRun.ID, map[string]generatorrpc.MetricsBatch{
		"gen-done:9091": {
			TestID: mixedRun.ID, GeneratorID: "gen-done:9091", LifecycleState: "COMPLETE", TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: nil,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 40, TPS: 40},
			}},
		},
		"gen-live:9092": {
			TestID: mixedRun.ID, GeneratorID: "gen-live:9092", LifecycleState: "RUNNING", TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			Groups: []generatorrpc.GroupMetric{{
				Name: "checkout", ActiveVUsers: 50, ThroughputCapWaiting: &waitLive,
				Metrics: &generatorrpc.MetricAggregate{Name: "checkout", Count: 40, TPS: 40},
			}},
		},
	})
	if len(combined.Groups) != 1 {
		t.Fatalf("combined groups = %+v, want 1", combined.Groups)
	}
	g := combined.Groups[0]
	if g.ActiveVUsers != 50 || g.ThroughputCapWaiting == nil || *g.ThroughputCapWaiting != 50 || g.ThroughputCapAllShardsWaiting == nil || !*g.ThroughputCapAllShardsWaiting || g.Metrics == nil || math.Abs(g.Metrics.TPS-80) > 1e-6 {
		t.Fatalf("partial-complete combined group = %+v, want ActiveVUsers=50 waiting=50 allWaiting=true TPS=80", g)
	}
}

type hookCapClient struct {
	*capRecordingClient
	onSend func()
}

func (c *hookCapClient) SetThroughputCap(ctx context.Context, req generatorrpc.ThroughputCap) error {
	if c.onSend != nil {
		c.onSend()
	}
	return c.capRecordingClient.SetThroughputCap(ctx, req)
}

func TestSetGroupThroughputCapsCompleteRaceAndPartialShardScale(t *testing.T) {
	now := time.Now().UTC()
	target100 := 100.0
	max100 := 100
	backend := newDistributedExecutionBackend([]string{"gen-done", "gen-live"}, time.Second, nil)

	// 1. Lost-update race: while SetGroupThroughputCaps runs unlocked RPCs, gen-done
	// receives COMPLETE -> SetGroupThroughputCaps must NOT resurrect gen-done's
	// remoteThroughputCaps or clear remoteCapSyncPending=true.
	runnerRace := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerRace.beginShutdown)
	raceTest := &ManagedTest{
		ID:           "cap-complete-race",
		Name:         "Cap Complete Race",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		TotalVUsers:  100,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:  &goalControllerState{},
	}
	genDoneRace := &capRecordingClient{}
	genLiveHook := &hookCapClient{capRecordingClient: &capRecordingClient{}}
	var once sync.Once
	genLiveHook.onSend = func() {
		once.Do(func() {
			backend.applyRemoteMetricsBatch(runnerRace, raceTest, "gen-done", generatorrpc.MetricsBatch{
				TestID: raceTest.ID, GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
				TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			})
		})
	}
	raceTest.distributedTestRuntime = distributedTestRuntime{
		remoteGroupShards: map[string][]GeneratorShardSummary{
			"checkout": {
				{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
				{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
			},
		},
		remoteClientsByTarget: map[string]generatorClient{"gen-done": genDoneRace, "gen-live": genLiveHook},
	}
	runnerRace.mu.Lock()
	runnerRace.tests[raceTest.ID] = raceTest
	runnerRace.mu.Unlock()

	backend.SetGroupThroughputCaps(runnerRace, raceTest, map[string]float64{"checkout": 100})
	runnerRace.mu.RLock()
	pending := raceTest.remoteCapSyncPending
	_, resurrectedDoneCap := raceTest.remoteThroughputCaps[throughputCapKey("gen-done", "checkout")]
	capEpoch := raceTest.remoteCapEpoch
	needsSync := distributedGroupCapNeedsSyncLocked(raceTest, now.Add(time.Second))
	runnerRace.mu.RUnlock()
	if !pending || resurrectedDoneCap || capEpoch == 0 || !needsSync {
		t.Fatalf("after concurrent COMPLETE during cap send: pending=%v resurrectedDone=%v capEpoch=%d needsSync=%v, want true / false / >0 / true",
			pending, resurrectedDoneCap, capEpoch, needsSync)
	}

	// 2. Runtime partial shard completion: gen-done completes while gen-live keeps
	// running -> remoteGroupShards and test.Groups retire gen-done (VUsers 100->50),
	// planGoalGroupScaleUp scales gen-live (50->100), and backend.ScaleVUsers sends 0
	// AdjustVUsers RPCs to gen-done while resync shifts 100 TPS to gen-live.
	runnerScale := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerScale.beginShutdown)
	genDoneClient := &evacuationFakeGeneratorClient{}
	genLiveClient := startEvacCapTestClient(t, "gen-live", false)
	scaleTest := &ManagedTest{
		ID:           "partial-complete-scale",
		Name:         "Partial Complete Scale",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		TotalVUsers:  100,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {
					{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
					{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
				},
			},
			remoteClientsByTarget: map[string]generatorClient{"gen-done": genDoneClient, "gen-live": genLiveClient},
		},
	}
	runnerScale.mu.Lock()
	runnerScale.tests[scaleTest.ID] = scaleTest
	runnerScale.mu.Unlock()
	runnerScale.setExecutionBackend(backend)

	backend.applyRemoteMetricsBatch(runnerScale, scaleTest, "gen-done", generatorrpc.MetricsBatch{
		TestID: scaleTest.ID, GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
		TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
	})
	runnerScale.retiredShardAccountingWG.Wait()
	runnerScale.mu.RLock()
	activeGroupVUs := scaleTest.Groups[0].VUsers
	activeShards := len(scaleTest.remoteGroupShards["checkout"])
	runnerScale.mu.RUnlock()
	if activeGroupVUs != 50 || activeShards != 1 {
		t.Fatalf("after gen-done COMPLETE: group VUsers=%d shards=%d, want 50 / 1", activeGroupVUs, activeShards)
	}
	for i := 5; i >= 0; i-- {
		sampleAt := now.Add(time.Duration(6-i) * time.Second)
		live := &LiveMetrics{
			Timestamp: sampleAt, TPS: 50, TargetTPS: 100,
			GroupMetrics: map[string]*GroupLiveMetrics{
				"checkout": {TPS: 50, TargetTPS: 100, Transactions: 50, VUsers: 50},
			},
		}
		if i > 0 {
			runnerScale.mu.Lock()
			recordPublishedGoalThroughput(scaleTest, live)
			runnerScale.mu.Unlock()
		} else {
			runnerScale.mu.Lock()
			plan := planGoalGroupScaleUp(scaleTest, sampleAt, live)
			runnerScale.mu.Unlock()
			if plan.targets["checkout"] <= 50 {
				t.Fatalf("planGoalGroupScaleUp after partial completion = %#v, want > 50 (100)", plan)
			}
		}
	}
	if err := backend.ScaleVUsers(runnerScale, scaleTest, "checkout", 90); err != nil {
		t.Fatalf("ScaleVUsers after partial completion error = %v", err)
	}
	if genDoneClient.adjusted("checkout") != 0 || genLiveClient.adjustedVUsers("checkout") != 90 {
		t.Fatalf("AdjustVUsers targets = gen-done:%d gen-live:%d, want 0 / 90", genDoneClient.adjusted("checkout"), genLiveClient.adjustedVUsers("checkout"))
	}

	// 3. Sole-shard completion: checkout on gen-done finishes COMPLETE while static
	// on gen-live keeps the run RUNNING. checkout must be marked RuntimeState="ended",
	// skipped by goal planning/caps, and rejected by ScaleVUsers without calling gen-live.
	runnerSole := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerSole.beginShutdown)
	genSoleLive := &evacuationFakeGeneratorClient{}
	soleTest := &ManagedTest{
		ID:           "sole-shard-ended",
		Name:         "Sole Shard Ended",
		Status:       "RUNNING",
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets: map[string]GoalTargetStatus{
			"checkout": {Group: "checkout", TargetTPS: 50},
			"static":   {Group: "static", TargetTPS: 50},
		},
		Groups: []TestGroup{
			{Name: "checkout", VUsers: 10},
			{Name: "static", VUsers: 10},
		},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteClient:    genSoleLive,
			remoteTarget:    "gen-live",
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {{Group: "checkout", Target: "gen-done", VUsers: 10}},
				"static":   {{Group: "static", Target: "gen-live", VUsers: 10}},
			},
			remoteClientsByTarget: map[string]generatorClient{"gen-done": &evacuationFakeGeneratorClient{}, "gen-live": genSoleLive},
		},
	}
	runnerSole.tests[soleTest.ID] = soleTest
	backend.applyRemoteMetricsBatch(runnerSole, soleTest, "gen-done", generatorrpc.MetricsBatch{
		TestID: soleTest.ID, GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
		TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
	})
	runnerSole.mu.RLock()
	checkoutState := soleTest.Groups[0].RuntimeState
	checkoutVUs := soleTest.Groups[0].VUsers
	capsAfterSole := goalThroughputCapsLocked(soleTest, now)
	runnerSole.mu.RUnlock()
	if checkoutState != "ended" || checkoutVUs != 0 {
		t.Fatalf("ended sole-shard group = state:%q vus:%d, want ended / 0", checkoutState, checkoutVUs)
	}
	if _, hasEndedCap := capsAfterSole["checkout"]; hasEndedCap {
		t.Fatalf("goalThroughputCapsLocked kept ended group checkout: %#v", capsAfterSole)
	}
	errSoleScale := backend.ScaleVUsers(runnerSole, soleTest, "checkout", 20)
	if errSoleScale == nil || genSoleLive.adjusted("checkout") != 0 {
		t.Fatalf("ScaleVUsers on ended group err=%v genSoleLive adjusted=%d, want clean refusal and 0 RPCs to gen-live", errSoleScale, genSoleLive.adjusted("checkout"))
	}
	var soleUncertain *distributedVUserUncertainError
	if errors.As(errSoleScale, &soleUncertain) {
		t.Fatalf("ScaleVUsers on ended group returned uncertain error (would abort run): %v", errSoleScale)
	}

	// 4. Multi-group generator partial completion: gen-done keeps running "static"
	// while its "checkout" group completed (FailedPrecondition: GroupExecutionCompletedMessage).
	// SetGroupThroughputCaps and ScaleVUsers must retire (gen-done, checkout) cleanly
	// without uncertain errors, and subsequent sync/scale succeeds against gen-live alone.
	runnerMultiGrp := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerMultiGrp.beginShutdown)
	completedGrpClient := &completedGroupMockClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		completedGroup:         "checkout",
	}
	liveMultiGrpClient := startEvacCapTestClient(t, "gen-live", false)
	liveMultiCapSpy := &capRecordingClient{}
	startedAt := now.Add(-10 * time.Second)
	multiGrpTest := &ManagedTest{
		ID:           "multi-group-partial-complete",
		Name:         "Multi-Group Partial Complete",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    "default",
		ScenarioMode: "goal_oriented",
		TotalVUsers:  100,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets: map[string]GoalTargetStatus{
			"checkout": {Group: "checkout", TargetTPS: target100},
		},
		Groups: []TestGroup{
			{Name: "checkout", VUsers: 100},
			{Name: "static", VUsers: 10},
		},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {
					{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
					{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
				},
				"static": {
					{Group: "static", Target: "gen-done", VUsers: 10},
				},
			},
			remoteClientsByTarget: map[string]generatorClient{
				"gen-done": completedGrpClient,
				"gen-live": liveMultiCapSpy,
			},
		},
	}
	runnerMultiGrp.tests[multiGrpTest.ID] = multiGrpTest
	backend.SetGroupThroughputCaps(runnerMultiGrp, multiGrpTest, map[string]float64{"checkout": 100})
	runnerMultiGrp.retiredShardAccountingWG.Wait()
	runnerMultiGrp.mu.RLock()
	shardsAfterCap := len(multiGrpTest.remoteGroupShards["checkout"])
	pendingAfterCap := multiGrpTest.remoteCapSyncPending
	runnerMultiGrp.mu.RUnlock()
	if shardsAfterCap != 1 || !pendingAfterCap {
		t.Fatalf("after GroupExecutionCompletedMessage cap rejection: shards=%d pending=%v, want 1 / true", shardsAfterCap, pendingAfterCap)
	}
	// Next cap sync must send 100 TPS solely to gen-live and clear remoteCapSyncPending.
	backend.SetGroupThroughputCaps(runnerMultiGrp, multiGrpTest, map[string]float64{"checkout": 100})
	sentLive := liveMultiCapSpy.sent()
	if len(sentLive) == 0 || math.Abs(sentLive[len(sentLive)-1].TPS-100) > 1e-6 {
		t.Fatalf("surviving shard cap after partial group retirement = %+v, want 100 TPS", sentLive)
	}

	// Same partial-group refusal during ScaleVUsers must NOT trigger uncertain abort.
	runnerMultiGrp.mu.Lock()
	multiGrpTest.remoteGroupShards["checkout"] = []GeneratorShardSummary{
		{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
		{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
	}
	multiGrpTest.Groups[0].VUsers = 100
	multiGrpTest.remoteClientsByTarget["gen-live"] = liveMultiGrpClient
	runnerMultiGrp.mu.Unlock()
	runnerMultiGrp.setExecutionBackend(backend)
	errMultiScale := runnerMultiGrp.scaleVUsersNow(multiGrpTest.ID, "checkout", 90, false)
	if !isDistributedGroupCompletedError(errMultiScale) {
		t.Fatalf("expected GroupExecutionCompletedMessage error for retry, got %v", errMultiScale)
	}
	var uncertainErr *distributedVUserUncertainError
	if errors.As(errMultiScale, &uncertainErr) || runnerMultiGrp.testExecutionStatus(multiGrpTest.ID) != "RUNNING" {
		t.Fatalf("partial group ScaleVUsers aborted run (status=%s err=%v)", runnerMultiGrp.testExecutionStatus(multiGrpTest.ID), errMultiScale)
	}
	// After rollback reconciliation, Groups[0].VUsers equals surviving gen-live=50 and next scale succeeds!
	runnerMultiGrp.mu.RLock()
	reconciledVUs := multiGrpTest.Groups[0].VUsers
	runnerMultiGrp.mu.RUnlock()
	if reconciledVUs != 50 {
		t.Fatalf("reconciled checkout VUsers = %d, want 50", reconciledVUs)
	}
	if errRetry := runnerMultiGrp.scaleVUsersNow(multiGrpTest.ID, "checkout", 90, false); errRetry != nil {
		t.Fatalf("retry ScaleVUsers on surviving gen-live failed: %v", errRetry)
	}
	if liveMultiGrpClient.adjustedVUsers("checkout") != 90 {
		t.Fatalf("gen-live adjusted to %d, want 90", liveMultiGrpClient.adjustedVUsers("checkout"))
	}
}

type completedGroupMockClient struct {
	*evacCapRecordingClient
	completedGroup string
}

func (c *completedGroupMockClient) SetThroughputCap(_ context.Context, req generatorrpc.ThroughputCap) error {
	if req.GroupName == c.completedGroup {
		return status.Error(codes.FailedPrecondition, generatorrpc.GroupExecutionCompletedMessage)
	}
	return nil
}

func (c *completedGroupMockClient) AdjustVUsers(_ context.Context, adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	if adj.GroupName == c.completedGroup {
		return generatorrpc.AdjustmentResult{}, status.Error(codes.FailedPrecondition, generatorrpc.GroupExecutionCompletedMessage)
	}
	return generatorrpc.AdjustmentResult{Accepted: true, CurrentVUsers: adj.TargetVUsers}, nil
}

func TestRound9ShardCompletionAndAdoptionRetirement(t *testing.T) {
	t.Setenv(config.EnvArchiveDir, t.TempDir())
	backend := newDistributedExecutionBackend([]string{"gen-done", "gen-live"}, 5*time.Second, nil)
	now := time.Now().UTC()

	// 1. Multi-group RUNNING batch with Completed=true must retire sole-shard
	// completed group "solo" immediately without poisoning surviving shards
	// ("shared") in aggregateDistributedMetricsBatches.
	waitShared := 40.0
	waitGhost := 25.0
	combined, _, _ := aggregateDistributedMetricsBatches("r9-partial-running", map[string]generatorrpc.MetricsBatch{
		"gen-done": {
			TestID: "r9-partial-running", GeneratorID: "gen-done", LifecycleState: "RUNNING", TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			Groups: []generatorrpc.GroupMetric{
				{Name: "solo", ActiveVUsers: 0, Completed: true},
				{Name: "shared", ActiveVUsers: 0, Completed: true, ThroughputCapWaiting: &waitGhost},
				{Name: "other", ActiveVUsers: 10, Metrics: &generatorrpc.MetricAggregate{Name: "other", Count: 10, TPS: 10}},
			},
		},
		"gen-live": {
			TestID: "r9-partial-running", GeneratorID: "gen-live", LifecycleState: "RUNNING", TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			Groups: []generatorrpc.GroupMetric{
				{Name: "shared", ActiveVUsers: 40, ThroughputCapWaiting: &waitShared, Metrics: &generatorrpc.MetricAggregate{Name: "shared", Count: 40, TPS: 40}},
			},
		},
	})
	for _, g := range combined.Groups {
		if g.Name == "shared" {
			if g.ActiveVUsers != 40 || g.ThroughputCapWaiting == nil || *g.ThroughputCapWaiting != 40 || g.ThroughputCapAllShardsWaiting == nil || !*g.ThroughputCapAllShardsWaiting {
				t.Fatalf("shared combined metrics poisoned by completed shard = %+v, want ActiveVUsers=40 waiting=40 allWaiting=true", g)
			}
		}
	}

	runnerSolo := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerSolo.beginShutdown)
	runnerSolo.setExecutionBackend(backend)
	target60 := 60.0
	soloTest := &ManagedTest{
		ID:           "r9-solo-group-running-complete",
		Name:         "Solo Group Running Complete",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  30,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target60},
		GoalTargets:  map[string]GoalTargetStatus{"solo": {Group: "solo", TargetTPS: 30}, "other": {Group: "other", TargetTPS: 30}},
		Groups:       []TestGroup{{Name: "solo", VUsers: 20}, {Name: "other", VUsers: 10}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"solo":  {{Group: "solo", Target: "gen-done", VUsers: 20}},
				"other": {{Group: "other", Target: "gen-done", VUsers: 10}},
			},
			remoteClientsByTarget: map[string]generatorClient{"gen-done": &evacuationFakeGeneratorClient{}},
		},
	}
	runnerSolo.tests[soloTest.ID] = soloTest
	backend.applyRemoteMetricsBatch(runnerSolo, soloTest, "gen-done", generatorrpc.MetricsBatch{
		TestID: soloTest.ID, GeneratorID: "gen-done", LifecycleState: "RUNNING", BatchSequence: 2,
		TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
		Groups: []generatorrpc.GroupMetric{
			{Name: "solo", ActiveVUsers: 0, Completed: true},
			{Name: "other", ActiveVUsers: 10},
		},
	})
	runnerSolo.mu.RLock()
	soloState, soloVUs, soloTotal := soloTest.Groups[0].RuntimeState, soloTest.Groups[0].VUsers, soloTest.TotalVUsers
	runnerSolo.mu.RUnlock()
	if soloState != "ended" || soloVUs != 0 || soloTotal != 10 {
		t.Fatalf("after GroupMetric.Completed=true in RUNNING batch: solo=(%q,%d) total=%d, want (ended,0)/10", soloState, soloVUs, soloTotal)
	}

	// 2. Concurrent COMPLETE racing between ScaleVUsers snapshot and commit
	// must refuse commit without resurrecting the completed shard or aborting.
	runnerRaceScale := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerRaceScale.beginShutdown)
	runnerRaceScale.setExecutionBackend(backend)
	startedAt := now.Add(-10 * time.Second)
	target100 := 100.0
	raceScaleTest := &ManagedTest{
		ID:           "r9-scale-complete-commit-race",
		Name:         "Scale Complete Commit Race",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  100,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:  &goalControllerState{},
	}
	raceDoneClient := &raceScaleHookClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		onAdjust: func() {
			backend.applyRemoteMetricsBatch(runnerRaceScale, raceScaleTest, "gen-done", generatorrpc.MetricsBatch{
				TestID: raceScaleTest.ID, GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
				TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			})
		},
	}
	raceLiveClient := startEvacCapTestClient(t, "gen-live", false)
	raceScaleTest.distributedTestRuntime = distributedTestRuntime{
		remoteActivated: true,
		remoteGroupShards: map[string][]GeneratorShardSummary{
			"checkout": {
				{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
				{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
			},
		},
		remoteClientsByTarget: map[string]generatorClient{"gen-done": raceDoneClient, "gen-live": raceLiveClient},
	}
	runnerRaceScale.tests[raceScaleTest.ID] = raceScaleTest
	errRace := runnerRaceScale.scaleVUsersNow(raceScaleTest.ID, "checkout", 90, false)
	if errRace == nil {
		t.Fatal("expected ScaleVUsers racing COMPLETE commit to fail for clean retry")
	}
	var uncertainErr *distributedVUserUncertainError
	if errors.As(errRace, &uncertainErr) || runnerRaceScale.testExecutionStatus(raceScaleTest.ID) != "RUNNING" {
		t.Fatalf("ScaleVUsers race triggered uncertain abort (status=%s err=%v)", runnerRaceScale.testExecutionStatus(raceScaleTest.ID), errRace)
	}
	runnerRaceScale.mu.RLock()
	shardsAfterRace := cloneGeneratorShardSummaries(raceScaleTest.remoteGroupShards["checkout"])
	vusAfterRace := raceScaleTest.Groups[0].VUsers
	runnerRaceScale.mu.RUnlock()
	if len(shardsAfterRace) != 1 || shardsAfterRace[0].Target != "gen-live" || vusAfterRace != 50 {
		t.Fatalf("after concurrent COMPLETE commit race: shards=%+v vus=%d, want [gen-live] / 50", shardsAfterRace, vusAfterRace)
	}

	// 3. Legacy remoteGroupTargets run receiving GroupExecutionCompletedMessage
	// in SetGroupThroughputCaps retires the group and clears remoteCapSyncPending.
	runnerLegacy := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerLegacy.beginShutdown)
	legacyDoneClient := &completedGroupMockClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		completedGroup:         "legacy",
	}
	legacyTest := &ManagedTest{
		ID:           "r9-legacy-group-complete-cap",
		Name:         "Legacy Group Complete Cap",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"legacy": {Group: "legacy", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "legacy", VUsers: 20}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupTargets:    map[string]string{"legacy": "gen-done"},
			remoteClientsByTarget: map[string]generatorClient{"gen-done": legacyDoneClient},
			remoteCapSyncPending:  true,
		},
	}
	runnerLegacy.tests[legacyTest.ID] = legacyTest
	backend.SetGroupThroughputCaps(runnerLegacy, legacyTest, map[string]float64{"legacy": 100})
	runnerLegacy.retiredShardAccountingWG.Wait()
	runnerLegacy.mu.RLock()
	legacyState, legacyVUs, legacyTarget, legacyPending := legacyTest.Groups[0].RuntimeState, legacyTest.Groups[0].VUsers, legacyTest.remoteGroupTargets["legacy"], legacyTest.remoteCapSyncPending
	runnerLegacy.mu.RUnlock()
	if legacyState != "ended" || legacyVUs != 0 || legacyTarget != "" || legacyPending {
		t.Fatalf("legacy group cap completion = state:%q vus:%d target:%q pending:%v, want ended / 0 / \"\" / false", legacyState, legacyVUs, legacyTarget, legacyPending)
	}

	// 4. HA adoption installAdoptedRun retires completed targets' shards/groups immediately.
	runnerAdopt, _, _ := newAdoptionTestRunner(t)
	termAdopt, err := runnerAdopt.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	adoptBackend := runnerAdopt.execution.(*distributedExecutionBackend)
	adoptTest := &ManagedTest{
		ID:                  "r9-install-adopted-retire",
		Name:                "Install Adopted Retire",
		ProjectID:           storage.DefaultProjectID,
		Status:              "RUNNING",
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         30,
		executionGeneration: termAdopt.generation,
		Groups:              []TestGroup{{Name: "checkout", VUsers: 20}, {Name: "static", VUsers: 10}},
	}
	runnerAdopt.mu.Lock()
	runnerAdopt.tests[adoptTest.ID] = adoptTest
	runnerAdopt.mu.Unlock()
	var token [generatorrpc.RunSupervisionTokenSize]byte
	candidate := &runAdoptionCandidate{
		test:     adoptTest,
		newToken: token,
		checkpoint: runContinuityCheckpoint{
			ExecutionGeneration: termAdopt.generation,
			Shards: map[string][]GeneratorShardSummary{
				"checkout": {{Group: "checkout", Target: "gen-done", VUsers: 20}},
				"static":   {{Group: "static", Target: "gen-live", VUsers: 10}},
			},
		},
	}
	liveAdoptClient, _ := newTestGeneratorRPCClient(t, "gen-live", 20)
	doneAdoptClient, _ := newTestGeneratorRPCClient(t, "gen-done", 20)
	runnerAdopt.installAdoptedRun(
		context.Background(), adoptBackend, candidate,
		map[string]generatorClient{"gen-live": liveAdoptClient},
		map[string]generatorClient{"gen-done": doneAdoptClient},
		nil, termAdopt.generation, termAdopt.ownerID,
	)
	runnerAdopt.retiredShardAccountingWG.Wait()
	runnerAdopt.mu.RLock()
	checkoutState, checkoutVUs, adoptedTotal, checkoutShards := adoptTest.Groups[0].RuntimeState, adoptTest.Groups[0].VUsers, adoptTest.TotalVUsers, len(adoptTest.remoteGroupShards["checkout"])
	runnerAdopt.mu.RUnlock()
	if checkoutState != "ended" || checkoutVUs != 0 || adoptedTotal != 10 || checkoutShards != 0 {
		t.Fatalf("installAdoptedRun with completed target = checkout:(%q,%d) total:%d shards:%d, want (ended,0) / 10 / 0", checkoutState, checkoutVUs, adoptedTotal, checkoutShards)
	}

	// 5. scaleJavaHostGroup receiving GroupExecutionCompletedMessage retires the
	// completed shard cleanly rather than returning distributedVUserUncertainError.
	runnerJava := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerJava.beginShutdown)
	javaCompleted := &completedGroupMockClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		completedGroup:         "jh",
	}
	javaTest := &ManagedTest{
		ID:           "r9-java-host-complete",
		Name:         "Java Host Complete",
		Status:       "RUNNING",
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		Groups:       []TestGroup{{Name: "jh", VUsers: 10}},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"jh": {{Group: "jh", Target: "gen-done", VUsers: 10, JavaHost: &JavaHostPlacementSummary{PreparedVUsers: 20, AdmittedVUsers: 10}}},
			},
		},
	}
	runnerJava.tests[javaTest.ID] = javaTest
	errJava := backend.scaleJavaHostGroup(
		runnerJava, javaTest, javaTest.Groups[0],
		javaTest.remoteGroupShards["jh"],
		map[string]generatorClient{"gen-done": javaCompleted},
		context.Background(), 0, 0, 0, nil, 15,
	)
	if !isDistributedGroupCompletedError(errJava) {
		t.Fatalf("scaleJavaHostGroup on completed shard err = %v, want GroupExecutionCompletedMessage", errJava)
	}
	runnerJava.retiredShardAccountingWG.Wait()
	runnerJava.mu.RLock()
	jhState, jhVUs := javaTest.Groups[0].RuntimeState, javaTest.Groups[0].VUsers
	runnerJava.mu.RUnlock()
	if errors.As(errJava, &uncertainErr) || jhState != "ended" || jhVUs != 0 {
		t.Fatalf("scaleJavaHostGroup left unretired/uncertain state: state=%q vus=%d err=%v", jhState, jhVUs, errJava)
	}
}

type raceScaleHookClient struct {
	*evacCapRecordingClient
	once     sync.Once
	onAdjust func()
}

func (c *raceScaleHookClient) AdjustVUsers(ctx context.Context, adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	c.once.Do(func() {
		if c.onAdjust != nil {
			c.onAdjust()
		}
	})
	return c.evacCapRecordingClient.AdjustVUsers(ctx, adj)
}

type goneTargetMockClient struct {
	*evacCapRecordingClient
	notFoundMsg string
	onCap       func()
}

func (c *goneTargetMockClient) SetThroughputCap(context.Context, generatorrpc.ThroughputCap) error {
	if c.onCap != nil {
		c.onCap()
	}
	return status.Error(codes.NotFound, "group is not staged on this generator")
}

func (c *goneTargetMockClient) AdjustVUsers(context.Context, generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	msg := c.notFoundMsg
	if msg == "" {
		msg = "test assignment not found"
	}
	return generatorrpc.AdjustmentResult{}, status.Error(codes.NotFound, msg)
}

type goneHookAndErrorClient struct {
	hook *raceScaleHookClient
	err  error
}

func (c *goneHookAndErrorClient) DistributeScript(ctx context.Context, s generatorrpc.Script) (generatorrpc.ScriptResult, error) {
	return c.hook.DistributeScript(ctx, s)
}
func (c *goneHookAndErrorClient) AssignWork(ctx context.Context, a generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	return c.hook.AssignWork(ctx, a)
}
func (c *goneHookAndErrorClient) AdjustVUsers(ctx context.Context, adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	_, _ = c.hook.AdjustVUsers(ctx, adj)
	return generatorrpc.AdjustmentResult{}, c.err
}
func (c *goneHookAndErrorClient) AdjustDuration(ctx context.Context, adj generatorrpc.DurationAdjustment) (generatorrpc.DurationResult, error) {
	return c.hook.AdjustDuration(ctx, adj)
}
func (c *goneHookAndErrorClient) OpenMetricsStream(ctx context.Context) (*generatorrpc.MetricsStream, error) {
	return c.hook.OpenMetricsStream(ctx)
}
func (c *goneHookAndErrorClient) OpenHeartbeat(ctx context.Context) (*generatorrpc.HeartbeatStream, error) {
	return c.hook.OpenHeartbeat(ctx)
}
func (c *goneHookAndErrorClient) StopTest(ctx context.Context, id string, graceful bool) (generatorrpc.StopResult, error) {
	return c.hook.StopTest(ctx, id, graceful)
}
func (c *goneHookAndErrorClient) GetArchiveArtifact(ctx context.Context, req generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	return c.hook.GetArchiveArtifact(ctx, req)
}
func (c *goneHookAndErrorClient) Close() error {
	return c.hook.Close()
}

func TestRound10StageDrivenCompletedAndNotFoundAndShutdown(t *testing.T) {
	// 1. Finding 1: stageDriven ended groups zero capacityVUsersForGroups,
	// activeAndRampFloorVUsersLocked, and goal updates touch currentVUsers not VUsers.
	groups := []TestGroup{
		{Name: "ended_stage", VUsers: 40, stageDriven: true, currentVUsers: 40, RuntimeState: "ended"},
		{Name: "live_stage", VUsers: 5, stageDriven: true, currentVUsers: 12, RuntimeState: "running"},
	}
	if got := capacityVUsersForGroups(groups); got != 12 {
		t.Fatalf("capacityVUsersForGroups with ended stageDriven group = %d, want 12", got)
	}
	stagedTest := &ManagedTest{
		TotalVUsers: 12,
		Groups:      append([]TestGroup(nil), groups...),
		VUserRamps: map[string]VUserRampStatus{
			"ended_stage": {TargetVUsers: 45},
		},
	}
	if floor := activeAndRampFloorVUsersLocked(stagedTest); floor != 12 {
		t.Fatalf("activeAndRampFloorVUsersLocked with ended ramp = %d, want 12", floor)
	}
	// applyGoalControllerUpdateWithScaler on a stageDriven group keeps static VUsers intact.
	now := time.Now().UTC()
	target20 := 20.0
	live := &LiveMetrics{Timestamp: now, GoalStatus: &GoalStatus{}}
	goalTest := &ManagedTest{
		ID:           "r10-staged-goal",
		Status:       "RUNNING",
		ScenarioMode: "goal_oriented",
		TotalVUsers:  5,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target20},
		GoalTargets:  map[string]GoalTargetStatus{"live_stage": {Group: "live_stage", TargetTPS: target20}},
		Groups:       []TestGroup{{Name: "live_stage", VUsers: 5, stageDriven: true, currentVUsers: 5, RuntimeState: "running"}},
		goalControl:  &goalControllerState{},
	}
	trGoal := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(trGoal.beginShutdown)
	applyGoalControllerUpdateWithScaler(trGoal, goalTest, live, map[string]int{"live_stage": 5}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		TargetTotal:    15,
		ScaleDirection: "up",
		GroupTargets:   map[string]int{"live_stage": 15},
	}, func(string, int) error { return nil }, nil, true)
	if goalTest.Groups[0].VUsers != 5 || goalTest.Groups[0].currentVUsers != 15 || goalTest.TotalVUsers != 15 {
		t.Fatalf("stageDriven goal update corrupted VUsers/TotalVUsers: %+v total=%d", goalTest.Groups[0], goalTest.TotalVUsers)
	}

	// 2. Finding 3 (controller): SetGroupThroughputCaps & ScaleVUsers retire
	// NotFound ("test assignment not found" / "group is not staged") when remoteTargetStateDone holds.
	backend := newDistributedExecutionBackend([]string{"gen-done", "gen-live"}, time.Second, nil)
	runnerNotFound := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerNotFound.beginShutdown)
	runnerNotFound.setExecutionBackend(backend)
	startedAt := now.Add(-10 * time.Second)
	target100 := 100.0
	goneClient := &goneTargetMockClient{evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false)}
	liveClient := startEvacCapTestClient(t, "gen-live", false)
	nfTest := &ManagedTest{
		ID:           "r10-notfound-retire",
		Name:         "NotFound Retire",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  100,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:    true,
			remoteTargetStates: map[string]string{},
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {
					{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
					{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
				},
			},
			remoteClientsByTarget: map[string]generatorClient{"gen-done": goneClient, "gen-live": liveClient},
		},
	}
	goneClient.onCap = func() {
		runnerNotFound.mu.Lock()
		nfTest.remoteTargetStates["gen-done"] = "complete"
		runnerNotFound.mu.Unlock()
	}
	runnerNotFound.tests[nfTest.ID] = nfTest
	backend.SetGroupThroughputCaps(runnerNotFound, nfTest, map[string]float64{"checkout": 100})
	runnerNotFound.retiredShardAccountingWG.Wait()
	runnerNotFound.mu.RLock()
	shardsAfterNF := cloneGeneratorShardSummaries(nfTest.remoteGroupShards["checkout"])
	runnerNotFound.mu.RUnlock()
	if len(shardsAfterNF) != 1 || shardsAfterNF[0].Target != "gen-live" {
		t.Fatalf("SetGroupThroughputCaps did not retire NotFound+done target: %+v", shardsAfterNF)
	}

	// Same NotFound+done handling in multi-shard ScaleVUsers when gen-done completes
	// concurrently after snapshot and returns NotFound ("test assignment not found").
	goneMultiHook := &raceScaleHookClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		onAdjust: func() {
			runnerNotFound.mu.Lock()
			nfTest.remoteTargetStates["gen-done"] = "complete"
			runnerNotFound.mu.Unlock()
		},
	}
	runnerNotFound.mu.Lock()
	nfTest.remoteGroupShards["checkout"] = []GeneratorShardSummary{
		{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
		{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
	}
	nfTest.remoteTargetStates["gen-done"] = ""
	nfTest.Groups[0].VUsers = 100
	nfTest.TotalVUsers = 100
	nfTest.remoteClientsByTarget["gen-done"] = &goneHookAndErrorClient{
		hook: goneMultiHook,
		err:  status.Error(codes.NotFound, "test assignment not found"),
	}
	runnerNotFound.mu.Unlock()
	errMultiNF := runnerNotFound.scaleVUsersNow(nfTest.ID, "checkout", 90, false)
	runnerNotFound.retiredShardAccountingWG.Wait()
	runnerNotFound.mu.RLock()
	multiNFShards := cloneGeneratorShardSummaries(nfTest.remoteGroupShards["checkout"])
	runnerNotFound.mu.RUnlock()
	if !isDistributedAssignmentGoneError(errMultiNF) || len(multiNFShards) != 1 || multiNFShards[0].Target != "gen-live" {
		t.Fatalf("multi-shard ScaleVUsers NotFound+done = err:%v shards:%+v, want [gen-live]", errMultiNF, multiNFShards)
	}

	runnerSingle := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerSingle.beginShutdown)
	runnerSingle.setExecutionBackend(backend)
	var singleTest *ManagedTest
	goneSingleHook := &raceScaleHookClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		onAdjust: func() {
			runnerSingle.mu.Lock()
			singleTest.remoteTargetStates["gen-done"] = "complete"
			runnerSingle.mu.Unlock()
		},
	}
	singleTest = &ManagedTest{
		ID:           "r10-single-gone-reconcile",
		Name:         "Single Gone Reconcile",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"legacy": {Group: "legacy", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "legacy", VUsers: 20, stageDriven: true, currentVUsers: 20}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:    true,
			remoteTargetStates: map[string]string{"gen-done": ""},
			remoteGroupTargets: map[string]string{"legacy": "gen-done"},
			remoteClientsByTarget: map[string]generatorClient{
				"gen-done": &goneHookAndErrorClient{
					hook: goneSingleHook,
					err:  status.Error(codes.NotFound, "test assignment not found"),
				},
			},
		},
	}
	runnerSingle.tests[singleTest.ID] = singleTest
	errSingle := runnerSingle.scaleVUsersNow(singleTest.ID, "legacy", 30, false)
	runnerSingle.retiredShardAccountingWG.Wait()
	runnerSingle.mu.RLock()
	singleState, singleVUs, singleCurVUs, singleTotal := singleTest.Groups[0].RuntimeState, singleTest.Groups[0].VUsers, singleTest.Groups[0].currentVUsers, singleTest.TotalVUsers
	runnerSingle.mu.RUnlock()
	if !isDistributedAssignmentGoneError(errSingle) || singleState != "ended" || singleVUs != 0 || singleCurVUs != 0 || singleTotal != 0 {
		t.Fatalf("single-target NotFound+done = err:%v state:%q vus:%d cur:%d total:%d, want ended/0/0/0", errSingle, singleState, singleVUs, singleCurVUs, singleTotal)
	}

	// 3. Finding 4: waitRetiredShardAccountingUntil is bounded by ctx, and
	// beginShutdown does not block indefinitely on retiredShardAccountingWG.
	runnerShut := NewTestRunner(1, nil, nil)
	runnerShut.retiredShardAccountingWG.Add(1)
	beginDone := make(chan struct{})
	go func() {
		runnerShut.beginShutdown()
		close(beginDone)
	}()
	select {
	case <-beginDone:
	case <-time.After(time.Second):
		runnerShut.retiredShardAccountingWG.Done()
		t.Fatal("beginShutdown blocked on retiredShardAccountingWG")
	}
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancelWait()
	startedWait := time.Now()
	runnerShut.waitRetiredShardAccountingUntil(waitCtx)
	if elapsed := time.Since(startedWait); elapsed < 30*time.Millisecond || elapsed > time.Second {
		runnerShut.retiredShardAccountingWG.Done()
		t.Fatalf("waitRetiredShardAccountingUntil took %s with active waiter", elapsed)
	}
	runnerShut.retiredShardAccountingWG.Done()
	finishedWait := make(chan struct{})
	go func() {
		runnerShut.waitRetiredShardAccountingUntil(context.Background())
		close(finishedWait)
	}()
	select {
	case <-finishedWait:
	case <-time.After(time.Second):
		t.Fatal("waitRetiredShardAccountingUntil blocked after waiter completed")
	}
}

func TestRound11LegacyMultiGroupTargetsAndPostSuccessRetirementRace(t *testing.T) {
	now := time.Now().UTC()
	startedAt := now.Add(-10 * time.Second)
	target100 := 100.0
	backend := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, time.Second, nil)

	// 1. Legacy multi-group remoteGroupTargets: scaling g1 preserves g2, and COMPLETE on gen-a retires g1 cleanly.
	runnerLegacyMulti := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerLegacyMulti.beginShutdown)
	runnerLegacyMulti.setExecutionBackend(backend)
	clientA := startEvacCapTestClient(t, "gen-a", false)
	clientB := startEvacCapTestClient(t, "gen-b", false)
	legacyMulti := &ManagedTest{
		ID:           "r11-legacy-multi",
		Name:         "Legacy Multi",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"g1": {Group: "g1", TargetTPS: 50}, "g2": {Group: "g2", TargetTPS: 50}},
		Groups:       []TestGroup{{Name: "g1", VUsers: 10}, {Name: "g2", VUsers: 10}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:       true,
			remoteGroupTargets:    map[string]string{"g1": "gen-a", "g2": "gen-b"},
			remoteClientsByTarget: map[string]generatorClient{"gen-a": clientA, "gen-b": clientB},
		},
	}
	runnerLegacyMulti.tests[legacyMulti.ID] = legacyMulti
	if err := runnerLegacyMulti.scaleVUsersNow(legacyMulti.ID, "g1", 15, false); err != nil {
		t.Fatalf("ScaleVUsers g1 on legacy multi-group = %v", err)
	}
	runnerLegacyMulti.mu.RLock()
	g2Target := legacyMulti.remoteGroupTargets["g2"]
	runnerLegacyMulti.mu.RUnlock()
	if g2Target != "gen-b" {
		t.Fatalf("scaling g1 clobbered sibling remoteGroupTargets[g2] = %q, want gen-b", g2Target)
	}
	// COMPLETE from gen-a must retire g1 via retireCompletedRemoteTargetShardsLocked without affecting g2.
	backend.applyRemoteMetricsBatch(runnerLegacyMulti, legacyMulti, "gen-a", generatorrpc.MetricsBatch{
		TestID: legacyMulti.ID, GeneratorID: "gen-a", LifecycleState: "COMPLETE", BatchSequence: 2,
		TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
	})
	runnerLegacyMulti.retiredShardAccountingWG.Wait()
	runnerLegacyMulti.mu.RLock()
	g1State, g1VUs, g2State, g2VUs, totalLegacy := legacyMulti.Groups[0].RuntimeState, legacyMulti.Groups[0].VUsers, legacyMulti.Groups[1].RuntimeState, legacyMulti.Groups[1].VUsers, legacyMulti.TotalVUsers
	runnerLegacyMulti.mu.RUnlock()
	if g1State != "ended" || g1VUs != 0 || g2State == "ended" || g2VUs != 10 || totalLegacy != 10 {
		t.Fatalf("legacy gen-a COMPLETE = g1:(%q,%d) g2:(%q,%d) total:%d, want (ended,0)/(\"\",10)/10", g1State, g1VUs, g2State, g2VUs, totalLegacy)
	}

	// 2. Concurrent shard retirement after ScaleVUsers commit while scaleAdjustmentPrevious is held:
	// testexecution.go post-success lock section must reconcile retired shard/group state.
	runnerPostSuccess := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerPostSuccess.beginShutdown)
	runnerPostSuccess.setExecutionBackend(backend)
	raceTest := &ManagedTest{
		ID:           "r11-post-success-retire",
		Name:         "Post Success Retire",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  100,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:  &goalControllerState{},
	}
	genLivePost := startEvacCapTestClient(t, "gen-live", false)
	raceTest.distributedTestRuntime = distributedTestRuntime{
		remoteActivated: true,
		remoteGroupShards: map[string][]GeneratorShardSummary{
			"checkout": {
				{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
				{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
			},
		},
		remoteClientsByTarget: map[string]generatorClient{
			"gen-done": startEvacCapTestClient(t, "gen-done", false),
			"gen-live": genLivePost,
		},
	}
	runnerPostSuccess.tests[raceTest.ID] = raceTest
	var once sync.Once
	postBackend := &hookAfterScaleBackend{
		distributedExecutionBackend: backend,
		after: func() {
			once.Do(func() {
				backend.applyRemoteMetricsBatch(runnerPostSuccess, raceTest, "gen-done", generatorrpc.MetricsBatch{
					TestID: raceTest.ID, GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
					TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
				})
			})
		},
	}
	runnerPostSuccess.setExecutionBackend(postBackend)
	if err := runnerPostSuccess.scaleVUsersNow(raceTest.ID, "checkout", 90, false); err != nil {
		t.Fatalf("scaleVUsersNow with post-commit retirement = %v", err)
	}
	runnerPostSuccess.retiredShardAccountingWG.Wait()
	runnerPostSuccess.mu.RLock()
	postVUs, postTotal, postShards := raceTest.Groups[0].VUsers, raceTest.TotalVUsers, len(raceTest.remoteGroupShards["checkout"])
	runnerPostSuccess.mu.RUnlock()
	if postShards != 1 || postVUs != 45 || postTotal != 45 {
		t.Fatalf("post-success concurrent shard retirement = vus:%d total:%d shards:%d, want 45/45/1", postVUs, postTotal, postShards)
	}

	// 3. applyGoalControllerUpdateWithScaler skips overwriting ended/retired groups on unmanaged path
	// and preserves ScaleVUsers authoritative state on managed path.
	runnerManaged := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerManaged.beginShutdown)
	managedTest := &ManagedTest{
		ID:           "r11-managed-no-clobber",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  0,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 0, RuntimeState: "ended"}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteRetiredGroups: map[string]bool{"checkout": true},
		},
	}
	runnerManaged.tests[managedTest.ID] = managedTest
	live := &LiveMetrics{Timestamp: now, GoalStatus: &GoalStatus{}}
	applyGoalControllerUpdateWithScaler(runnerManaged, managedTest, live, map[string]int{"checkout": 20}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		TargetTotal:    40,
		ScaleDirection: "up",
		GroupTargets:   map[string]int{"checkout": 40},
	}, func(string, int) error { return nil }, nil, true)
	if managedTest.Groups[0].VUsers != 0 || managedTest.TotalVUsers != 0 {
		t.Fatalf("applyGoalControllerUpdateWithScaler resurrected ended group: %+v total=%d", managedTest.Groups[0], managedTest.TotalVUsers)
	}
}

type hookAfterScaleBackend struct {
	*distributedExecutionBackend
	after func()
}

func (b *hookAfterScaleBackend) ScaleVUsers(tr *TestRunner, test *ManagedTest, groupName string, targetVUsers int) error {
	err := b.distributedExecutionBackend.ScaleVUsers(tr, test, groupName, targetVUsers)
	if err == nil && b.after != nil {
		b.after()
	}
	return err
}

func TestRound12ManagedPartialRetirementStaleLegacyAndTargetPreservation(t *testing.T) {
	now := time.Now().UTC()
	startedAt := now.Add(-10 * time.Second)
	target100 := 100.0
	backend := newDistributedExecutionBackend([]string{"gen-done", "gen-live"}, time.Second, nil)

	// 1. Finding 1: applyGoalControllerUpdateWithManagedScaler -> scaleDistributedGoalVUsersNow
	// must NOT overwrite partially retired shard state (45 VUsers, non-ended) back to 90.
	runnerManagedPartial := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerManagedPartial.beginShutdown)
	managedPartial := &ManagedTest{
		ID:                  "r12-managed-partial-goal",
		Name:                "Managed Partial Goal",
		Status:              "RUNNING",
		StartedAt:           &startedAt,
		ProjectID:           storage.DefaultProjectID,
		ScenarioMode:        "goal_oriented",
		TotalVUsers:         100,
		GoalConfig:          &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:         map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target100}},
		Groups:              []TestGroup{{Name: "checkout", VUsers: 100}},
		goalControl:         &goalControllerState{},
		executionGeneration: 1,
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:                true,
			remoteControlGeneration:        1,
			remoteGoalUpdateRevision:       1,
			remoteMetricsPublishedRevision: 1,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {
					{Group: "checkout", Target: "gen-done", VUsers: 50, ShardOrdinal: 0, ShardCount: 2},
					{Group: "checkout", Target: "gen-live", VUsers: 50, ShardOrdinal: 1, ShardCount: 2},
				},
			},
			remoteClientsByTarget: map[string]generatorClient{
				"gen-done": startEvacCapTestClient(t, "gen-done", false),
				"gen-live": startEvacCapTestClient(t, "gen-live", false),
			},
		},
	}
	runnerManagedPartial.tests[managedPartial.ID] = managedPartial
	var onceManaged sync.Once
	runnerManagedPartial.setExecutionBackend(&hookAfterScaleBackend{
		distributedExecutionBackend: backend,
		after: func() {
			onceManaged.Do(func() {
				backend.applyRemoteMetricsBatch(runnerManagedPartial, managedPartial, "gen-done", generatorrpc.MetricsBatch{
					TestID: managedPartial.ID, GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
					TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
				})
			})
		},
	})
	livePartial := LiveMetrics{Timestamp: now, GoalStatus: &GoalStatus{}}
	pub := distributedMetricsPublication{revision: 1, executionGeneration: 1, topologyGeneration: 1}
	applyGoalControllerUpdateWithManagedScaler(runnerManagedPartial, managedPartial, &livePartial, map[string]int{"checkout": 100}, goalControllerUpdate{
		Status:         &GoalStatus{},
		ShouldScale:    true,
		TargetTotal:    90,
		ScaleDirection: "down",
		GroupTargets:   map[string]int{"checkout": 90},
	}, func(groupName string, target int) error {
		return runnerManagedPartial.scaleDistributedGoalVUsersNow(managedPartial, groupName, target, pub)
	})
	runnerManagedPartial.retiredShardAccountingWG.Wait()
	runnerManagedPartial.mu.RLock()
	partialVUs, partialTotal, partialShards := managedPartial.Groups[0].VUsers, managedPartial.TotalVUsers, len(managedPartial.remoteGroupShards["checkout"])
	runnerManagedPartial.mu.RUnlock()
	if partialShards != 1 || partialVUs != 45 || partialTotal != 45 {
		t.Fatalf("managed goal scaler clobbered partial retirement: vus:%d total:%d shards:%d, want 45/45/1", partialVUs, partialTotal, partialShards)
	}

	// 2. Finding 3: Legacy remoteGroupTargets stale commit when target completes concurrently
	// retires and reconciles cleanly instead of stranding ghost VUsers.
	runnerStaleLegacy := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerStaleLegacy.beginShutdown)
	runnerStaleLegacy.setExecutionBackend(backend)
	staleHook := &raceScaleHookClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-done", false),
		onAdjust: func() {
			backend.applyRemoteMetricsBatch(runnerStaleLegacy, runnerStaleLegacy.tests["r12-stale-legacy"], "gen-done", generatorrpc.MetricsBatch{
				TestID: "r12-stale-legacy", GeneratorID: "gen-done", LifecycleState: "COMPLETE", BatchSequence: 2,
				TimestampUnixMs: now.UnixMilli(), WindowMs: 1000,
			})
		},
	}
	staleLegacy := &ManagedTest{
		ID:           "r12-stale-legacy",
		Name:         "Stale Legacy",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  20,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100},
		GoalTargets:  map[string]GoalTargetStatus{"legacy": {Group: "legacy", TargetTPS: target100}},
		Groups:       []TestGroup{{Name: "legacy", VUsers: 20}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:       true,
			remoteGroupTargets:    map[string]string{"legacy": "gen-done"},
			remoteClientsByTarget: map[string]generatorClient{"gen-done": staleHook},
		},
	}
	runnerStaleLegacy.tests[staleLegacy.ID] = staleLegacy
	errStale := runnerStaleLegacy.scaleVUsersNow(staleLegacy.ID, "legacy", 30, false)
	runnerStaleLegacy.retiredShardAccountingWG.Wait()
	runnerStaleLegacy.mu.RLock()
	staleState, staleVUs, staleTotal := staleLegacy.Groups[0].RuntimeState, staleLegacy.Groups[0].VUsers, staleLegacy.TotalVUsers
	runnerStaleLegacy.mu.RUnlock()
	if errStale == nil || staleState != "ended" || staleVUs != 0 || staleTotal != 0 {
		t.Fatalf("stale legacy concurrent COMPLETE = err:%v state:%q vus:%d total:%d, want non-nil err / ended / 0 / 0", errStale, staleState, staleVUs, staleTotal)
	}

	// 3. Finding 4: Mixed sharded g1 + legacy remoteGroupTargets["g2"] preserves g2
	// when g1 retires in retireGroupShardTargetLocked and when g1 scales in scaleJavaHostGroup.
	mixed := &ManagedTest{
		Groups: []TestGroup{{Name: "g1", VUsers: 10}, {Name: "g2", VUsers: 10}},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"g1": {{Group: "g1", Target: "gen-done", VUsers: 10}},
			},
			remoteGroupTargets: map[string]string{"g1": "gen-done", "g2": "gen-live"},
		},
	}
	if !retireGroupShardTargetLocked(mixed, "g1", "gen-done") {
		t.Fatal("expected g1 shard retirement")
	}
	if mixed.remoteGroupTargets["g2"] != "gen-live" {
		t.Fatalf("retireGroupShardTargetLocked dropped legacy sibling g2: %#v", mixed.remoteGroupTargets)
	}
	if _, stillG1 := mixed.remoteGroupTargets["g1"]; stillG1 {
		t.Fatalf("retireGroupShardTargetLocked kept retired sharded group g1 in remoteGroupTargets: %#v", mixed.remoteGroupTargets)
	}
}

type failingAdjustCapClient struct {
	*evacCapRecordingClient
	adjustErr error
}

func (c *failingAdjustCapClient) AdjustVUsers(_ context.Context, _ generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	return generatorrpc.AdjustmentResult{}, c.adjustErr
}

func TestRound13EngineNotRunningDuringDrainDoesNotFailCloseRun(t *testing.T) {
	errEngine := status.Error(codes.FailedPrecondition, "scale running group: engine not running")
	errGroup := status.Error(codes.FailedPrecondition, "scale running group: group not found: checkout")
	if !isDistributedScalingRejectedBeforeMutationError(errEngine) || !isDistributedScalingRejectedBeforeMutationError(errGroup) {
		t.Fatalf("pre-mutation engine/group exit errors not recognized: engine=%v group=%v",
			isDistributedScalingRejectedBeforeMutationError(errEngine), isDistributedScalingRejectedBeforeMutationError(errGroup))
	}

	now := time.Now().UTC()
	startedAt := now.Add(-5 * time.Second)
	target50 := 50.0
	runner := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runner.beginShutdown)
	backend := newDistributedExecutionBackend([]string{"gen-drain"}, time.Second, nil)
	runner.setExecutionBackend(backend)
	test := &ManagedTest{
		ID:           "r13-engine-drain-race",
		Name:         "Engine Drain Race",
		Status:       "RUNNING",
		StartedAt:    &startedAt,
		ProjectID:    storage.DefaultProjectID,
		ScenarioMode: "goal_oriented",
		TotalVUsers:  10,
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets:  map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target50}},
		Groups:       []TestGroup{{Name: "checkout", VUsers: 10}},
		goalControl:  &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:    true,
			remoteGroupTargets: map[string]string{"checkout": "gen-drain"},
			remoteClientsByTarget: map[string]generatorClient{
				"gen-drain": &failingAdjustCapClient{
					evacCapRecordingClient: startEvacCapTestClient(t, "gen-drain", false),
					adjustErr:              errEngine,
				},
			},
		},
	}
	runner.tests[test.ID] = test
	err := runner.scaleVUsersNow(test.ID, "checkout", 15, false)
	var uncertainErr *distributedVUserUncertainError
	if errors.As(err, &uncertainErr) {
		t.Fatalf("pre-mutation engine-not-running returned uncertain error (would fail-close run): %v", err)
	}
	runner.mu.RLock()
	statusAfter, vusAfter := test.Status, test.Groups[0].VUsers
	runner.mu.RUnlock()
	if statusAfter != "RUNNING" || vusAfter != 10 {
		t.Fatalf("run after rejected engine-not-running scale = status:%q vus:%d, want RUNNING / 10", statusAfter, vusAfter)
	}
}

type r14JavaHostCustomClient struct {
	*evacCapRecordingClient
	scaleFn func(adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error)
}

func (c *r14JavaHostCustomClient) AdjustVUsers(_ context.Context, adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	return c.scaleFn(adj)
}

func TestRound14MultiGroupRollbackAndPartialPreMutationScalers(t *testing.T) {
	now := time.Now().UTC()
	startedAt := now.Add(-10 * time.Second)
	target50 := 50.0
	errEngine := status.Error(codes.FailedPrecondition, "scale running group: engine not running")

	// 1. Finding 1: rollbackSingleShardVUsers succeeds against a real generator hosting
	// multiple groups ("group-a"=5, "group-b"=3 -> total 8 != 5).
	listenerMG := bufconn.Listen(1 << 20)
	serverMG := grpc.NewServer()
	pb.RegisterGeneratorControlServer(serverMG, generatorrpc.NewService("r14-mg-gen", 50))
	go func() { _ = serverMG.Serve(listenerMG) }()
	t.Cleanup(func() {
		serverMG.Stop()
		_ = listenerMG.Close()
	})
	dialMG := func(ctx context.Context, target string) (generatorClient, error) {
		return generatorrpc.Dial(
			ctx,
			target,
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
				return listenerMG.Dial()
			}),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
	}
	runnerMG := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerMG.beginShutdown)
	backendMG := newDistributedExecutionBackend([]string{"r14-mg-gen"}, 2*time.Second, dialMG)
	runnerMG.setExecutionBackend(backendMG)
	runnerMG.StoreScript(&dsl.Script{
		ID:       "r14-mg-script",
		Name:     "R14 Multi-Group",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.com"},
		Actions:  []dsl.Action{{Name: "Home", Type: "GET", Target: "/"}},
	})
	createdMG, err := runnerMG.CreateTest(CreateTestRequest{
		Name:     "R14 Multi-Group Rollback",
		Duration: "30s",
		Groups: []CreateGroupEntry{
			{Name: "group-a", ScriptID: "r14-mg-script", VUsers: 5, RampUp: "0s"},
			{Name: "group-b", ScriptID: "r14-mg-script", VUsers: 3, RampUp: "0s"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest MG: %v", err)
	}
	if err := runnerMG.StartTest(createdMG.ID); err != nil {
		t.Fatalf("StartTest MG: %v", err)
	}
	waitForDistributedLoadMetrics(t, runnerMG, createdMG.ID, 8)
	if err := runnerMG.ScaleVUsers(createdMG.ID, "group-a", 7); err != nil {
		t.Fatalf("ScaleVUsers(group-a -> 7): %v", err)
	}
	runnerMG.mu.RLock()
	managedMG := runnerMG.tests[createdMG.ID]
	execGenMG := managedMG.executionGeneration
	tokenMG := cloneRunSupervisionToken(managedMG.remoteRunSupervisionToken)
	runnerMG.mu.RUnlock()
	verifyClientMG, err := dialMG(t.Context(), "r14-mg-gen")
	if err != nil {
		t.Fatalf("dial verifyClientMG: %v", err)
	}
	t.Cleanup(func() { _ = verifyClientMG.Close() })
	if err := backendMG.rollbackSingleShardVUsers(createdMG.ID, execGenMG, "group-a", verifyClientMG, 5, tokenMG); err != nil {
		t.Fatalf("rollbackSingleShardVUsers on multi-group generator failed: %v", err)
	}
	if err := runnerMG.StopTest(createdMG.ID); err != nil {
		t.Fatalf("StopTest MG: %v", err)
	}

	// 2. Finding 4a: scaleJavaHostGroup when shard a applied=true and shard b rejects
	// with "scale running group: engine not running" (not yet COMPLETE, then COMPLETE).
	jhGroup, jhLoad := javaHostPlacementFixture(t)
	jhGroup.Name = "jh"
	jhGroup.VUsers = 2
	pA, err := javaHostPlacementForGroup(jhGroup, jhLoad)
	if err != nil {
		t.Fatalf("javaHostPlacementForGroup A: %v", err)
	}
	pB, err := javaHostPlacementForGroup(jhGroup, jhLoad)
	if err != nil {
		t.Fatalf("javaHostPlacementForGroup B: %v", err)
	}
	pA.PreparedVUsers, pA.AdmittedVUsers = 4, 1
	pB.PreparedVUsers, pB.AdmittedVUsers = 4, 1
	shardsJH := []GeneratorShardSummary{
		{Group: "jh", Target: "a", VUsers: 1, ShardOrdinal: 0, ShardCount: 2, JavaHost: pA},
		{Group: "jh", Target: "b", VUsers: 1, ShardOrdinal: 1, ShardCount: 2, JavaHost: pB},
	}
	runJH := &ManagedTest{
		ID: "r14-jh-partial", Status: "RUNNING", ScenarioMode: "goal_oriented", StartedAt: &startedAt, TotalVUsers: 2,
		Groups: []TestGroup{jhGroup},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards: map[string][]GeneratorShardSummary{"jh": cloneGeneratorShardSummaries(shardsJH)},
		},
	}
	trJH := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(trJH.beginShutdown)
	trJH.tests[runJH.ID] = runJH
	backendJH := &distributedExecutionBackend{timeout: time.Second}
	clientA := &r14JavaHostCustomClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "a", false),
		scaleFn: func(adj generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
			return generatorrpc.AdjustmentResult{Accepted: true, CurrentVUsers: adj.TargetVUsers}, nil
		},
	}
	clientB := &r14JavaHostCustomClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "b", false),
		scaleFn: func(_ generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
			return generatorrpc.AdjustmentResult{}, errEngine
		},
	}
	errJH := backendJH.scaleJavaHostGroup(trJH, runJH, jhGroup, shardsJH, map[string]generatorClient{"a": clientA, "b": clientB}, t.Context(), 0, 0, 0, nil, 4)
	trJH.retiredShardAccountingWG.Wait()
	var uncertainErr *distributedVUserUncertainError
	if errJH == nil || errors.As(errJH, &uncertainErr) {
		t.Fatalf("scaleJavaHostGroup with pre-mutation engine-not-running after applied=true = %v, want non-uncertain error", errJH)
	}
	trJH.mu.RLock()
	jhShard0VUs := runJH.remoteGroupShards["jh"][0].VUsers
	trJH.mu.RUnlock()
	if jhShard0VUs != 2 {
		t.Fatalf("shard a mutated VUsers = %d, want 2 committed", jhShard0VUs)
	}

	// Now when b already has remoteTargetStates["b"] == "COMPLETE", b retires and redistributes to a.
	shardsJH2 := cloneGeneratorShardSummaries(shardsJH)
	runJH2 := &ManagedTest{
		ID: "r14-jh-retire", Status: "RUNNING", ScenarioMode: "goal_oriented", StartedAt: &startedAt, TotalVUsers: 2,
		Groups: []TestGroup{jhGroup},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards:  map[string][]GeneratorShardSummary{"jh": cloneGeneratorShardSummaries(shardsJH2)},
			remoteTargetStates: map[string]string{"b": "COMPLETE"},
		},
	}
	trJH.tests[runJH2.ID] = runJH2
	if err := backendJH.scaleJavaHostGroup(trJH, runJH2, jhGroup, shardsJH2, map[string]generatorClient{"a": clientA, "b": clientB}, t.Context(), 0, 0, 0, nil, 4); err != nil {
		t.Fatalf("scaleJavaHostGroup with COMPLETE engine-not-running shard = %v, want clean redistribution", err)
	}
	trJH.retiredShardAccountingWG.Wait()
	trJH.mu.RLock()
	jh2Shards := len(runJH2.remoteGroupShards["jh"])
	jh2VUs := runJH2.Groups[0].VUsers
	trJH.mu.RUnlock()
	if jh2Shards != 1 || jh2VUs != 4 {
		t.Fatalf("post-redistribution state = shards:%d vus:%d, want 1 / 4", jh2Shards, jh2VUs)
	}

	// 3. Finding 4b: Multi-shard ScaleVUsers when shard b rejects with "engine not running"
	// while remoteTargetStates["b"] == "COMPLETE" retires shard b cleanly.
	trMS := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(trMS.beginShutdown)
	backendMS := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, time.Second, nil)
	trMS.setExecutionBackend(backendMS)
	clientMS_A := startEvacCapTestClient(t, "gen-a", false)
	clientMS_B := &failingAdjustCapClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-b", false),
		adjustErr:              errEngine,
	}
	runMS := &ManagedTest{
		ID: "r14-ms-prem", Name: "MS Pre-Mutation", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID, ScenarioMode: "goal_oriented", TotalVUsers: 20,
		GoalConfig:  &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets: map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target50}},
		Groups:      []TestGroup{{Name: "checkout", VUsers: 10}},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {
					{Group: "checkout", Target: "gen-a", VUsers: 5, ShardOrdinal: 0, ShardCount: 2},
					{Group: "checkout", Target: "gen-b", VUsers: 5, ShardOrdinal: 1, ShardCount: 2},
				},
			},
			remoteTargetStates:    map[string]string{"gen-b": "COMPLETE"},
			remoteClientsByTarget: map[string]generatorClient{"gen-a": clientMS_A, "gen-b": clientMS_B},
		},
	}
	trMS.tests[runMS.ID] = runMS
	errMS := backendMS.ScaleVUsers(trMS, runMS, "checkout", 16)
	trMS.retiredShardAccountingWG.Wait()
	if errors.As(errMS, &uncertainErr) {
		t.Fatalf("multi-shard ScaleVUsers returned uncertain error: %v", errMS)
	}
	trMS.mu.RLock()
	msShards := len(runMS.remoteGroupShards["checkout"])
	trMS.mu.RUnlock()
	if msShards != 1 {
		t.Fatalf("multi-shard ScaleVUsers surviving shards = %d, want 1 (gen-b retired cleanly)", msShards)
	}
}

type spyAbortStagedClient struct {
	*generatorrpc.Client
	abortCalls int
}

func (c *spyAbortStagedClient) AbortStagedGroup(ctx context.Context, testID string, executionGeneration uint64, groupName string, runSupervisionToken []byte) error {
	c.abortCalls++
	return c.Client.AbortStagedGroup(ctx, testID, executionGeneration, groupName, runSupervisionToken)
}

func TestRound15EvacuationParticipantStagedRollbackAndSingleTargetPreMutationDone(t *testing.T) {
	// 1. Finding 1 errors recognized in both exited & pre-mutation classifiers:
	errWaitRetire := status.Error(codes.FailedPrecondition, `scale running group: engine stopped while waiting for group "checkout" vusers to retire`)
	errStopReady := status.Error(codes.FailedPrecondition, "execution stopped before scaling became ready")
	if !isDistributedEngineOrGroupExitedError(errWaitRetire) || !isDistributedEngineOrGroupExitedError(errStopReady) || !isDistributedScalingRejectedBeforeMutationError(errWaitRetire) {
		t.Fatalf("new pre-mutation exit errors not classified: exitedWait=%v exitedReady=%v preMutWait=%v",
			isDistributedEngineOrGroupExitedError(errWaitRetire),
			isDistributedEngineOrGroupExitedError(errStopReady),
			isDistributedScalingRejectedBeforeMutationError(errWaitRetire))
	}

	// 2. Finding 2: applyEvacuationShardAdjustments stages evacuated group-a onto surviving
	// gen-2 (already running group-b in priorRunTargets), hits a disconnected second shard
	// gen-3 on group-a, and rollback cleanly calls AbortStagedGroup on gen-2 while keeping
	// group-b alive.
	listener2 := bufconn.Listen(1 << 20)
	server2 := grpc.NewServer()
	svc2 := generatorrpc.NewService("gen-2", 50, generatorrpc.WithExecution())
	pb.RegisterGeneratorControlServer(server2, svc2)
	go func() { _ = server2.Serve(listener2) }()
	t.Cleanup(func() {
		server2.Stop()
		_ = listener2.Close()
	})
	ctxDial, cancelDial := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelDial()
	client2, err := generatorrpc.Dial(
		ctxDial,
		"gen-2",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener2.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial gen-2: %v", err)
	}
	t.Cleanup(func() { _ = client2.Close() })
	if ack, err := client2.ClaimExecutionEpoch(t.Context(), 1, "r15-ctrl", 30*time.Second); err != nil || !ack.Accepted {
		t.Fatalf("ClaimExecutionEpoch gen-2 = (%+v, %v)", ack, err)
	}
	scriptA := &dsl.Script{ID: "script-a", Name: "A", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "get", Type: "GET", Target: "/"}}}
	scriptB := &dsl.Script{ID: "script-b", Name: "B", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "get", Type: "GET", Target: "/"}}}
	contentB, hashB, _, err := generatorrpc.PrepareDistributedScript(scriptB)
	if err != nil {
		t.Fatalf("PrepareDistributedScript scriptB: %v", err)
	}
	if _, err := client2.DistributeScript(t.Context(), generatorrpc.Script{ID: "script-b", ExecutionGeneration: 1, Content: contentB, ContentHash: hashB}); err != nil {
		t.Fatalf("DistributeScript script-b: %v", err)
	}
	if _, err := client2.AssignWork(t.Context(), generatorrpc.Assignment{
		TestID: "r15-evac", ExecutionGeneration: 1, GroupName: "group-b", ScriptID: "script-b",
		ExpectedScriptHash: hashB, VUserCount: 2, TargetDuration: time.Minute,
	}); err != nil {
		t.Fatalf("AssignWork group-b: %v", err)
	}
	if _, err := client2.CommitWork(t.Context(), "r15-evac", 1); err != nil {
		t.Fatalf("CommitWork group-b: %v", err)
	}
	t.Cleanup(func() { _, _ = client2.StopTestAtGeneration(context.Background(), "r15-evac", false, 1) })

	now := time.Now().UTC()
	startedAt := now.Add(-5 * time.Second)
	runnerEvac := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerEvac.beginShutdown)
	backendEvac := newDistributedExecutionBackend([]string{"gen-1", "gen-2", "gen-3"}, time.Second, nil)
	runnerEvac.setExecutionBackend(backendEvac)
	spyClient2 := &spyAbortStagedClient{Client: client2}
	testEvac := &ManagedTest{
		ID: "r15-evac", Name: "R15 Evac", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID, Duration: time.Minute,
		Groups: []TestGroup{
			{Name: "group-a", VUsers: 2, ScriptID: "script-a", script: scriptA},
			{Name: "group-b", VUsers: 2, ScriptID: "script-b", script: scriptB},
		},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"group-a": {{Group: "group-a", Target: "gen-1", VUsers: 2}},
				"group-b": {{Group: "group-b", Target: "gen-2", VUsers: 2}},
			},
			remoteClientsByTarget: map[string]generatorClient{"gen-2": spyClient2},
		},
	}
	testEvac.executionGeneration = 1
	groupsMap := map[string]TestGroup{
		"group-a": testEvac.Groups[0],
		"group-b": testEvac.Groups[1],
	}
	previousByGroup := map[string][]GeneratorShardSummary{
		"group-a": {{Group: "group-a", Target: "gen-1", VUsers: 2}},
		"group-b": {{Group: "group-b", Target: "gen-2", VUsers: 2}},
	}
	nextByGroup := map[string][]GeneratorShardSummary{
		"group-a": {
			{Group: "group-a", Target: "gen-2", VUsers: 1, ShardOrdinal: 0, ShardCount: 2},
			{Group: "group-a", Target: "gen-3", VUsers: 1, ShardOrdinal: 1, ShardCount: 2}, // nil client triggers rollback deterministically
		},
		"group-b": {{Group: "group-b", Target: "gen-2", VUsers: 2}},
	}
	_, _, _, _, evacErr := backendEvac.applyEvacuationShardAdjustments(
		t.Context(), nil, runnerEvac, testEvac, "r15-evac", 1, false,
		time.Minute, 5*time.Second, false, groupsMap, testEvac.Groups,
		map[string]generatorClient{"gen-2": spyClient2, "gen-3": nil},
		nil, previousByGroup, nextByGroup, "gen-1", nil,
	)
	var evacUncertain *distributedEvacuationUncertainError
	if evacErr == nil || errors.As(evacErr, &evacUncertain) {
		t.Fatalf("evacuation rollback with staged participant returned uncertain error: %v", evacErr)
	}
	if spyClient2.abortCalls != 1 {
		t.Fatalf("AbortStagedGroup call count = %d, want 1", spyClient2.abortCalls)
	}
	if _, err := client2.AdjustVUsers(t.Context(), generatorrpc.VUserAdjustment{
		TestID: "r15-evac", ExecutionGeneration: 1, GroupName: "group-a", TargetVUsers: 1,
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("AdjustVUsers(group-a) after AbortStagedGroup = %v, want NotFound", err)
	}
	if err := backendEvac.restoreEvacuationVUsers("r15-evac", 1, "group-gone", 2, &evacCompletedOrGoneClient{err: status.Error(codes.FailedPrecondition, generatorrpc.GroupExecutionCompletedMessage)}, nil); err != nil {
		t.Fatalf("restoreEvacuationVUsers on GroupExecutionCompleted = %v, want nil", err)
	}
	if err := backendEvac.restoreEvacuationVUsers("r15-evac", 1, "group-gone", 2, &evacCompletedOrGoneClient{err: status.Error(codes.NotFound, "test assignment not found")}, nil); err != nil {
		t.Fatalf("restoreEvacuationVUsers on NotFound = %v, want nil", err)
	}

	// 3. Finding 3: Single-target ScaleVUsers with non-nil remoteGroupTargets and
	// remoteTargetStates["COMPLETE"] retires group cleanly both upfront and on engine exit error.
	target50 := 50.0
	runnerST := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runnerST.beginShutdown)
	backendST := newDistributedExecutionBackend([]string{"gen-st"}, time.Second, nil)
	runnerST.setExecutionBackend(backendST)
	testST := &ManagedTest{
		ID: "r15-st-done", Name: "ST Done", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID, ScenarioMode: "goal_oriented", TotalVUsers: 5,
		GoalConfig:  &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets: map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target50}},
		Groups:      []TestGroup{{Name: "checkout", VUsers: 5}},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:       true,
			remoteTarget:          "gen-st",
			remoteGroupTargets:    map[string]string{"other": "gen-other"}, // non-nil map without checkout
			remoteTargetStates:    map[string]string{"gen-st": "COMPLETE"},
			remoteClientsByTarget: map[string]generatorClient{"gen-st": startEvacCapTestClient(t, "gen-st", false)},
		},
	}
	runnerST.tests[testST.ID] = testST
	_ = backendST.ScaleVUsers(runnerST, testST, "checkout", 8)
	runnerST.retiredShardAccountingWG.Wait()
	runnerST.mu.RLock()
	stState, stVUs := testST.Groups[0].RuntimeState, testST.Groups[0].VUsers
	runnerST.mu.RUnlock()
	if stState != "ended" || stVUs != 0 {
		t.Fatalf("single-target ScaleVUsers with COMPLETE remoteTargetState = (%q, %d), want (ended, 0)", stState, stVUs)
	}

	testST2 := &ManagedTest{
		ID: "r15-st-rpc-done", Name: "ST RPC Done", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID, ScenarioMode: "goal_oriented", TotalVUsers: 5,
		GoalConfig:  &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets: map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target50}},
		Groups:      []TestGroup{{Name: "checkout", VUsers: 5}},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:    true,
			remoteTarget:       "gen-st2",
			remoteGroupTargets: map[string]string{"other": "gen-other"},
			remoteTargetStates: map[string]string{"gen-st2": "COMPLETE"},
			remoteClientsByTarget: map[string]generatorClient{
				"gen-st2": &failingAdjustCapClient{
					evacCapRecordingClient: startEvacCapTestClient(t, "gen-st2", false),
					adjustErr:              status.Error(codes.FailedPrecondition, "scale running group: engine not running"),
				},
			},
		},
	}
	testST2.executionGeneration = 1
	runnerST.tests[testST2.ID] = testST2
	// Clear remoteTargetStates before ScaleVUsers call check? No, inject COMPLETE only inside AdjustVUsers mock!
	testST2.remoteTargetStates["gen-st2"] = "RUNNING"
	origST2Client := testST2.remoteClientsByTarget["gen-st2"]
	_ = origST2Client
	testST2.remoteClientsByTarget["gen-st2"] = &r14JavaHostCustomClient{
		evacCapRecordingClient: startEvacCapTestClient(t, "gen-st2b", false),
		scaleFn: func(_ generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
			runnerST.mu.Lock()
			testST2.remoteTargetStates["gen-st2"] = "COMPLETE"
			runnerST.mu.Unlock()
			return generatorrpc.AdjustmentResult{}, status.Error(codes.FailedPrecondition, "scale running group: engine not running")
		},
	}
	_ = backendST.ScaleVUsers(runnerST, testST2, "checkout", 8)
	runnerST.retiredShardAccountingWG.Wait()
	runnerST.mu.RLock()
	st2State, st2VUs := testST2.Groups[0].RuntimeState, testST2.Groups[0].VUsers
	runnerST.mu.RUnlock()
	if st2State != "ended" || st2VUs != 0 {
		t.Fatalf("single-target ScaleVUsers engine-not-running with concurrent COMPLETE = (%q, %d), want (ended, 0)", st2State, st2VUs)
	}
}

type evacCompletedOrGoneClient struct {
	generatorClient
	err error
}

func (c *evacCompletedOrGoneClient) AdjustVUsers(context.Context, generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
	return generatorrpc.AdjustmentResult{}, c.err
}

func TestRound16OpenWorkloadNotRetiredAndRawShardsPreDoneRetirement(t *testing.T) {
	startedAt := time.Now().Add(-5 * time.Second)
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()

	// 1. Finding 1 (controller side): live open-workload scaling returns "scaling open
	// workload groups is not supported" and never retires the running group to "ended".
	runner := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runner.beginShutdown)
	listenerOpen := bufconn.Listen(1 << 20)
	serverOpen := grpc.NewServer()
	svcOpen := generatorrpc.NewService("gen-open-r16", 100, generatorrpc.WithExecution())
	pb.RegisterGeneratorControlServer(serverOpen, svcOpen)
	go func() { _ = serverOpen.Serve(listenerOpen) }()
	t.Cleanup(func() {
		serverOpen.Stop()
		_ = listenerOpen.Close()
	})
	ctxDial, cancelDial := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelDial()
	openClient, err := generatorrpc.Dial(
		ctxDial,
		"gen-open-r16",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listenerOpen.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial gen-open-r16: %v", err)
	}
	t.Cleanup(func() { _ = openClient.Close() })
	if ack, err := openClient.ClaimExecutionEpoch(t.Context(), 1, "r16-ctrl", 30*time.Second); err != nil || !ack.Accepted {
		t.Fatalf("ClaimExecutionEpoch = (%+v, %v)", ack, err)
	}
	openScript := &dsl.Script{
		ID:       "open-script",
		Name:     "open-script",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: okServer.URL,
			RunLogic: dsl.RunLogicConfig{
				WorkloadModel: "open",
			},
			Pacing: dsl.PacingConfig{
				Type: "tps",
				TPS:  5,
			},
		},
		Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
	}
	openContent, openHash, _, err := generatorrpc.PrepareDistributedScript(openScript)
	if err != nil {
		t.Fatalf("PrepareDistributedScript open: %v", err)
	}
	if _, err := openClient.DistributeScript(t.Context(), generatorrpc.Script{
		ID: "open-script", ExecutionGeneration: 1, Content: openContent, ContentHash: openHash,
	}); err != nil {
		t.Fatalf("DistributeScript open: %v", err)
	}
	if _, err := openClient.AssignWork(t.Context(), generatorrpc.Assignment{
		TestID: "r16-open-ctrl", ExecutionGeneration: 1, GroupName: "open_grp", ScriptID: "open-script",
		ExpectedScriptHash: openHash, VUserCount: 1, TargetDuration: 2 * time.Second,
	}); err != nil {
		t.Fatalf("AssignWork open: %v", err)
	}
	if _, err := openClient.CommitWork(t.Context(), "r16-open-ctrl", 1); err != nil {
		t.Fatalf("CommitWork open: %v", err)
	}
	t.Cleanup(func() { _, _ = openClient.StopTestAtGeneration(context.Background(), "r16-open-ctrl", false, 1) })
	openBackend := newDistributedExecutionBackend([]string{"gen-open-r16"}, 5*time.Second, nil)
	runner.setExecutionBackend(openBackend)
	testOpen := &ManagedTest{
		ID: "r16-open-ctrl", Name: "Open R16", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID,
		Groups:    []TestGroup{{Name: "open_grp", VUsers: 1, script: openScript}},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:       true,
			remoteTarget:          "gen-open-r16",
			remoteGroupTargets:    map[string]string{"open_grp": "gen-open-r16"},
			remoteClientsByTarget: map[string]generatorClient{"gen-open-r16": openClient},
		},
	}
	testOpen.executionGeneration = 1
	runner.tests[testOpen.ID] = testOpen
	scaleOpenErr := openBackend.ScaleVUsers(runner, testOpen, "open_grp", 4)
	runner.retiredShardAccountingWG.Wait()
	if scaleOpenErr == nil || !strings.Contains(scaleOpenErr.Error(), "scaling open workload groups is not supported") {
		t.Fatalf("ScaleVUsers on live open workload = %v, want 'scaling open workload groups is not supported'", scaleOpenErr)
	}
	runner.mu.RLock()
	openState, openVUs := testOpen.Groups[0].RuntimeState, testOpen.Groups[0].VUsers
	runner.mu.RUnlock()
	if openState == "ended" || openVUs != 1 {
		t.Fatalf("live open workload group mutated/retired: (%q, %d)", openState, openVUs)
	}
	runner.mu.Lock()
	_, proposalErr := runner.buildVUserScaleProposalLocked(testOpen, "open_grp", 4, time.Now(), launchWindowEvidence{})
	runner.mu.Unlock()
	if proposalErr == nil || !strings.Contains(proposalErr.Error(), "scaling open workload groups is not supported") {
		t.Fatalf("buildVUserScaleProposalLocked(open) = %v, want 'scaling open workload groups is not supported'", proposalErr)
	}

	// 2. Finding 3a: len(rawShards) > 0 && len(shards) == 0 retires done targets
	// and updates group state to (ended, 0) instead of leaving old shard state intact.
	target50 := 50.0
	backend := newDistributedExecutionBackend([]string{"gen-1", "gen-2"}, time.Second, nil)
	runner.setExecutionBackend(backend)
	testDoneShards := &ManagedTest{
		ID: "r16-rawshards-done", Name: "RawShards Done", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID, ScenarioMode: "goal_oriented", TotalVUsers: 5,
		GoalConfig:  &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets: map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target50}},
		Groups:      []TestGroup{{Name: "checkout", VUsers: 5}},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated: true,
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"checkout": {
					{Group: "checkout", Target: "gen-1", VUsers: 3, ShardOrdinal: 0, ShardCount: 2},
					{Group: "checkout", Target: "gen-2", VUsers: 2, ShardOrdinal: 1, ShardCount: 2},
				},
			},
			remoteTargetStates: map[string]string{"gen-1": "COMPLETE", "gen-2": "COMPLETE"},
			remoteClientsByTarget: map[string]generatorClient{
				"gen-1": startEvacCapTestClient(t, "gen-1", false),
				"gen-2": startEvacCapTestClient(t, "gen-2", false),
			},
		},
	}
	testDoneShards.executionGeneration = 1
	runner.tests[testDoneShards.ID] = testDoneShards
	errRawDone := backend.ScaleVUsers(runner, testDoneShards, "checkout", 6)
	runner.retiredShardAccountingWG.Wait()
	if !isDistributedGroupCompletedError(errRawDone) {
		t.Fatalf("ScaleVUsers all rawShards pre-done err = %v, want GroupExecutionCompleted", errRawDone)
	}
	runner.mu.RLock()
	rawDoneState, rawDoneVUs := testDoneShards.Groups[0].RuntimeState, testDoneShards.Groups[0].VUsers
	remainingRawShards := len(testDoneShards.remoteGroupShards["checkout"])
	rawCapEpoch := testDoneShards.remoteCapEpoch
	runner.mu.RUnlock()
	if rawDoneState != "ended" || rawDoneVUs != 0 || remainingRawShards != 0 || rawCapEpoch == 0 {
		t.Fatalf("rawShards pre-done retirement = (state=%q, vus=%d, shards=%d, capEpoch=%d), want (ended, 0, 0, >0)", rawDoneState, rawDoneVUs, remainingRawShards, rawCapEpoch)
	}

	// 3. Finding 3b: promotedLegacyTarget (!hadShardsKey && len(shards) == 1) retires
	// cleanly when the promoted target completes concurrently during AdjustVUsers error.
	testPromoted := &ManagedTest{
		ID: "r16-promoted-done", Name: "Promoted Done", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID: storage.DefaultProjectID, ScenarioMode: "goal_oriented", TotalVUsers: 4,
		GoalConfig:  &GoalConfig{TargetAverageTPS: &target50},
		GoalTargets: map[string]GoalTargetStatus{"checkout": {Group: "checkout", TargetTPS: target50}},
		Groups:      []TestGroup{{Name: "checkout", VUsers: 4}},
		goalControl: &goalControllerState{},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:    true,
			remoteGroupTargets: map[string]string{"checkout": "gen-prom"},
			remoteTargetStates: map[string]string{"gen-prom": "RUNNING"},
		},
	}
	testPromoted.executionGeneration = 1
	testPromoted.remoteClientsByTarget = map[string]generatorClient{
		"gen-prom": &r14JavaHostCustomClient{
			evacCapRecordingClient: startEvacCapTestClient(t, "gen-prom", false),
			scaleFn: func(_ generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error) {
				runner.mu.Lock()
				testPromoted.remoteTargetStates["gen-prom"] = "COMPLETE"
				runner.mu.Unlock()
				return generatorrpc.AdjustmentResult{}, status.Error(codes.FailedPrecondition, "scale running group: engine not running")
			},
		},
	}
	runner.tests[testPromoted.ID] = testPromoted
	_ = backend.ScaleVUsers(runner, testPromoted, "checkout", 7)
	runner.retiredShardAccountingWG.Wait()
	runner.mu.RLock()
	promState, promVUs := testPromoted.Groups[0].RuntimeState, testPromoted.Groups[0].VUsers
	promCapEpoch := testPromoted.remoteCapEpoch
	runner.mu.RUnlock()
	if promState != "ended" || promVUs != 0 || promCapEpoch == 0 {
		t.Fatalf("promotedLegacyTarget concurrent COMPLETE = (state=%q, vus=%d, capEpoch=%d), want (ended, 0, >0)", promState, promVUs, promCapEpoch)
	}

	// 4. Retiring a finished group preserves its GeneratorShards provenance while
	// clearing active remoteGroupShards, and group-scoped scale epochs keep
	// disjoint groups independent while still bumping run-wide remoteCapEpoch.
	testProvenance := &ManagedTest{
		ID: "r16-provenance", Name: "Provenance R16", Status: "RUNNING",
		Groups: []TestGroup{
			{Name: "browse", VUsers: 1},
			{Name: "buy", VUsers: 1},
		},
		GeneratorShards: []GeneratorShardSummary{
			{Group: "browse", Target: "gen-a", VUsers: 1},
			{Group: "buy", Target: "gen-b", VUsers: 1},
		},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"browse": {{Group: "browse", Target: "gen-a", VUsers: 1}},
				"buy":    {{Group: "buy", Target: "gen-b", VUsers: 1}},
			},
		},
	}
	runner.mu.Lock()
	buyFenceBefore := groupScaleFenceLocked(testProvenance, "buy")
	bumpRemoteGroupScaleEpochLocked(testProvenance, "browse")
	buyFenceAfterBrowseScale := groupScaleFenceLocked(testProvenance, "buy")
	capEpochAfterBrowseScale := testProvenance.remoteCapEpoch
	retiredBrowse := retireGroupShardTargetLocked(testProvenance, "browse", "gen-a")
	activeBrowse := len(testProvenance.remoteGroupShards["browse"])
	retainedShards := cloneGeneratorShardSummaries(testProvenance.GeneratorShards)
	runner.mu.Unlock()
	if !retiredBrowse || activeBrowse != 0 || len(retainedShards) != 2 {
		t.Fatalf("retired group provenance = (retired=%v, activeBrowse=%d, retained=%+v), want (true, 0, 2 shards)", retiredBrowse, activeBrowse, retainedShards)
	}
	if buyFenceBefore != buyFenceAfterBrowseScale || capEpochAfterBrowseScale == 0 {
		t.Fatalf("disjoint group fence changed (%d -> %d) or remoteCapEpoch (%d) did not advance", buyFenceBefore, buyFenceAfterBrowseScale, capEpochAfterBrowseScale)
	}
}

func TestRound17OpenWorkloadRejectionNotUncertainAndPartialShardRetirementProvenance(t *testing.T) {
	openPrecondErr := status.Error(codes.FailedPrecondition, "scale running group: scaling open workload groups is not supported")
	if !isDistributedScalingRejectedBeforeMutationError(openPrecondErr) {
		t.Fatal("isDistributedScalingRejectedBeforeMutationError did not recognize open-workload rejection")
	}

	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()

	// 1. Direct distributedExecutionBackend.ScaleVUsers and scaleVUsersNow (nil-script group)
	// against a live open-workload generator must NOT return distributedVUserUncertainError
	// and must NOT fail-close/abort the running test.
	runner := NewTestRunner(1, NewHub(), nil)
	t.Cleanup(runner.beginShutdown)
	listenerOpen := bufconn.Listen(1 << 20)
	serverOpen := grpc.NewServer()
	pb.RegisterGeneratorControlServer(serverOpen, generatorrpc.NewService("gen-open-r17", 100, generatorrpc.WithExecution()))
	go func() { _ = serverOpen.Serve(listenerOpen) }()
	t.Cleanup(func() {
		serverOpen.Stop()
		_ = listenerOpen.Close()
	})
	openClient, err := generatorrpc.Dial(
		t.Context(),
		"gen-open-r17",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listenerOpen.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial gen-open-r17: %v", err)
	}
	t.Cleanup(func() { _ = openClient.Close() })
	if ack, err := openClient.ClaimExecutionEpoch(t.Context(), 1, "r17-ctrl", 30*time.Second); err != nil || !ack.Accepted {
		t.Fatalf("ClaimExecutionEpoch = (%+v, %v)", ack, err)
	}
	openScript := &dsl.Script{
		ID:       "open-script-r17",
		Name:     "open-script-r17",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: okServer.URL,
			RunLogic: dsl.RunLogicConfig{
				WorkloadModel: "open",
			},
			Pacing: dsl.PacingConfig{
				Type: "tps",
				TPS:  5,
			},
		},
		Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
	}
	openContent, openHash, _, err := generatorrpc.PrepareDistributedScript(openScript)
	if err != nil {
		t.Fatalf("PrepareDistributedScript open: %v", err)
	}
	if _, err := openClient.DistributeScript(t.Context(), generatorrpc.Script{
		ID: "open-script-r17", ExecutionGeneration: 1, Content: openContent, ContentHash: openHash,
	}); err != nil {
		t.Fatalf("DistributeScript open: %v", err)
	}
	if _, err := openClient.AssignWork(t.Context(), generatorrpc.Assignment{
		TestID: "r17-open-ctrl", ExecutionGeneration: 1, GroupName: "open_grp", ScriptID: "open-script-r17",
		ExpectedScriptHash: openHash, VUserCount: 1, TargetDuration: 3 * time.Second,
	}); err != nil {
		t.Fatalf("AssignWork open: %v", err)
	}
	if _, err := openClient.CommitWork(t.Context(), "r17-open-ctrl", 1); err != nil {
		t.Fatalf("CommitWork open: %v", err)
	}
	t.Cleanup(func() { _, _ = openClient.StopTestAtGeneration(context.Background(), "r17-open-ctrl", false, 1) })

	startedAt := time.Now().UTC().Add(-2 * time.Second)
	openBackend := newDistributedExecutionBackend([]string{"gen-open-r17"}, 5*time.Second, nil)
	runner.setExecutionBackend(openBackend)
	testOpen := &ManagedTest{
		ID: "r17-open-ctrl", Name: "Open R17", Status: "RUNNING", StartedAt: &startedAt,
		ProjectID:           storage.DefaultProjectID,
		TotalVUsers:         1,
		executionGeneration: 1,
		// Leave script nil on TestGroup so scaleVUsersNow reaches distributedExecutionBackend.ScaleVUsers.
		Groups: []TestGroup{{Name: "open_grp", VUsers: 1}},
		distributedTestRuntime: distributedTestRuntime{
			remoteActivated:       true,
			remoteTarget:          "gen-open-r17",
			remoteGroupTargets:    map[string]string{"open_grp": "gen-open-r17"},
			remoteClientsByTarget: map[string]generatorClient{"gen-open-r17": openClient},
		},
	}
	runner.tests[testOpen.ID] = testOpen

	directErr := openBackend.ScaleVUsers(runner, testOpen, "open_grp", 4)
	var uncertainErr *distributedVUserUncertainError
	if directErr == nil || errors.As(directErr, &uncertainErr) {
		t.Fatalf("direct ScaleVUsers on open workload returned nil or uncertain error: %v", directErr)
	}
	scaleNowErr := runner.scaleVUsersNow(testOpen.ID, "open_grp", 4, false)
	if scaleNowErr == nil || errors.As(scaleNowErr, &uncertainErr) {
		t.Fatalf("scaleVUsersNow on open workload returned nil or uncertain error: %v", scaleNowErr)
	}
	runner.mu.RLock()
	statusAfter, vusAfter, stateAfter := testOpen.Status, testOpen.Groups[0].VUsers, testOpen.Groups[0].RuntimeState
	runner.mu.RUnlock()
	if statusAfter != "RUNNING" || vusAfter != 1 || stateAfter == "ended" {
		t.Fatalf("open workload run state after rejected scale = (status=%q, vus=%d, state=%q), want (RUNNING, 1, \"\")", statusAfter, vusAfter, stateAfter)
	}

	// 2. Partial shard retirement: group A finishes on gen-1 while group B stays active
	// on gen-1 and group A stays active on gen-2. GeneratorShards must retain (A, gen-1)
	// across subsequent merges/scales, and drop gen-1 only on explicit evacuation.
	testPartial := &ManagedTest{
		ID:     "r17-partial-prov",
		Name:   "Partial Shard Provenance",
		Status: "RUNNING",
		Groups: []TestGroup{
			{Name: "A", VUsers: 10},
			{Name: "B", VUsers: 5},
		},
		GeneratorShards: []GeneratorShardSummary{
			{Group: "A", Target: "gen-1", VUsers: 5, ShardOrdinal: 0, ShardCount: 2},
			{Group: "A", Target: "gen-2", VUsers: 5, ShardOrdinal: 1, ShardCount: 2},
			{Group: "B", Target: "gen-1", VUsers: 5, ShardOrdinal: 0, ShardCount: 1},
		},
		distributedTestRuntime: distributedTestRuntime{
			remoteTargetStates: map[string]string{"gen-1": "RUNNING", "gen-2": "RUNNING"},
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"A": {
					{Group: "A", Target: "gen-1", VUsers: 5, ShardOrdinal: 0, ShardCount: 2},
					{Group: "A", Target: "gen-2", VUsers: 5, ShardOrdinal: 1, ShardCount: 2},
				},
				"B": {
					{Group: "B", Target: "gen-1", VUsers: 5, ShardOrdinal: 0, ShardCount: 1},
				},
			},
		},
	}
	hasShard := func(shards []GeneratorShardSummary, group, target string) (GeneratorShardSummary, bool) {
		for _, s := range shards {
			if s.Group == group && s.Target == target {
				return s, true
			}
		}
		return GeneratorShardSummary{}, false
	}

	runner.mu.Lock()
	if !retireGroupShardTargetLocked(testPartial, "A", "gen-1") {
		runner.mu.Unlock()
		t.Fatal("retireGroupShardTargetLocked(A, gen-1) = false, want true")
	}
	if testPartial.remoteRetiredGroups["A"] {
		runner.mu.Unlock()
		t.Fatal("remoteRetiredGroups[A] = true while A still has active shard on gen-2")
	}
	if !testPartial.remoteRetiredGroupTargets["A\x00gen-1"] {
		runner.mu.Unlock()
		t.Fatal("remoteRetiredGroupTargets[A\\x00gen-1] = false after retiring (A, gen-1)")
	}
	// Simulate scaling surviving shard (A, gen-2) from 5 -> 12 VUsers and re-merging GeneratorShards.
	testPartial.remoteGroupShards["A"] = []GeneratorShardSummary{
		{Group: "A", Target: "gen-2", VUsers: 12, ShardOrdinal: 1, ShardCount: 2},
	}
	testPartial.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(testPartial, "")
	afterScaleShards := cloneGeneratorShardSummaries(testPartial.GeneratorShards)

	// Simulate evacuating gen-1: remove B from gen-1 to gen-2 and clear evacuated target state.
	testPartial.remoteGroupShards["B"] = []GeneratorShardSummary{
		{Group: "B", Target: "gen-2", VUsers: 5, ShardOrdinal: 0, ShardCount: 1},
	}
	deleteRetiredGroupTargetsForEvacuatedTargetLocked(&testPartial.distributedTestRuntime, "gen-1")
	testPartial.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(testPartial, "gen-1")
	testPartial.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(testPartial, "")
	afterEvacShards := cloneGeneratorShardSummaries(testPartial.GeneratorShards)
	runner.mu.Unlock()

	if _, ok := hasShard(afterScaleShards, "A", "gen-1"); !ok {
		t.Fatalf("partial retired shard (A, gen-1) lost from GeneratorShards while gen-1 runs B and gen-2 runs A: %+v", afterScaleShards)
	}
	if sA2, ok := hasShard(afterScaleShards, "A", "gen-2"); !ok || sA2.VUsers != 12 {
		t.Fatalf("surviving scaled shard (A, gen-2) = (%+v, %v), want VUsers=12", sA2, ok)
	}
	if _, ok := hasShard(afterScaleShards, "B", "gen-1"); !ok {
		t.Fatalf("active sibling shard (B, gen-1) missing: %+v", afterScaleShards)
	}
	if _, ok := hasShard(afterEvacShards, "A", "gen-1"); ok {
		t.Fatalf("evacuated target gen-1 stayed in GeneratorShards after evacuation: %+v", afterEvacShards)
	}
}
