package api

import (
	"context"
	"github.com/jasonczech/apexload/pkg/storage"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

type goalCalibrationTestSecrets map[string]string

func (s goalCalibrationTestSecrets) Resolve(name string) (string, bool) {
	value, ok := s[name]
	return value, ok
}

// Raising max_vusers to the worksheet's recommendation must not throw away
// the calibration just measured, but only when the old share did not shorten
// the cycle: a share can cut the cycle well below the free fit without the
// receipt being capacity limited, and that one must be fitted again.
func TestGoalCalibrationReceiptSurvivesOnlyAShareThatDidNotBind(t *testing.T) {
	script := &dsl.Script{ID: "s", Actions: []dsl.Action{{Name: "a", Type: "request"}}}
	step1 := goalCalibrationProbe{Iterations: 40, Attempted: 40, IterMs: 400, ARTMs: 380, Elapsed: 20 * time.Second}
	step2 := goalCalibrationProbe{Iterations: 200, Attempted: 200, IterMs: 520, ARTMs: 500, Elapsed: 30 * time.Second}
	free := fitGoalCalibrationWithHeadroom("g", 40, step1, step2, 0, 25, time.Now())
	free.ScriptFingerprint = goalCalibrationScriptFingerprint(script)
	roomy := fitGoalCalibrationWithHeadroom("g", 40, step1, step2, free.RecommendedPeakVUsers+20, 25, time.Now())
	roomy.ScriptFingerprint, roomy.PeakTPS, roomy.MaxVUsers = free.ScriptFingerprint, 40, free.RecommendedPeakVUsers+20
	if roomy.CalibratedCycleMs != free.CalibratedCycleMs {
		t.Fatalf("setup: a share above the peak VUsers changed the cycle (%d, free %d)", roomy.CalibratedCycleMs, free.CalibratedCycleMs)
	}
	for _, share := range []int{roomy.MaxVUsers, free.RecommendedPeakVUsers + 60, 0} {
		if !goalCalibrationReceiptReusable(&roomy, script, 40, share) {
			t.Fatalf("share %d: a receipt the share did not bind was not reused", share)
		}
	}
	tight := fitGoalCalibrationWithHeadroom("g", 40, step1, step2, free.RecommendedPeakVUsers*9/10, 25, time.Now())
	tight.ScriptFingerprint, tight.PeakTPS, tight.MaxVUsers = free.ScriptFingerprint, 40, free.RecommendedPeakVUsers*9/10
	if tight.CalibratedCycleMs >= free.CalibratedCycleMs || tight.CapacityLimited {
		t.Fatalf("setup: want a cycle the share shortened without being capacity limited, got %d (free %d, limited %v)", tight.CalibratedCycleMs, free.CalibratedCycleMs, tight.CapacityLimited)
	}
	if goalCalibrationReceiptReusable(&tight, script, 40, free.RecommendedPeakVUsers*2) {
		t.Fatal("a receipt whose cycle the old share shortened was reused under a larger share")
	}
	if !goalCalibrationReceiptReusable(&tight, script, 40, tight.MaxVUsers) {
		t.Fatal("a receipt was not reused under the share it was fitted to")
	}
	if goalCalibrationReceiptReusable(&roomy, script, 40, free.RecommendedPeakVUsers/2) {
		t.Fatal("a receipt was reused under a share too small for its cycle")
	}
}

// A receipt measured against one environment's hosts must not be applied to
// a run of the same scenario that resolves to another's: a staging receipt
// was applied to a perf run.
func TestGoalCalibrationReceiptIsNotReusedAcrossTargetHosts(t *testing.T) {
	script := &dsl.Script{ID: "s", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "{{secret.base_url}}"}, Actions: []dsl.Action{{Name: "a", Type: "request", Method: "GET", Target: "/orders"}}}
	runner := NewTestRunner(1, NewHub(), nil)
	staging := runner.goalCalibrationTargetFingerprint(script, goalCalibrationTestSecrets{"base_url": "https://staging.example.test"})
	perf := runner.goalCalibrationTargetFingerprint(script, goalCalibrationTestSecrets{"base_url": "https://perf.example.test"})
	if staging == "" || perf == "" || staging == perf {
		t.Fatalf("fingerprints staging %q perf %q, want two different ones", staging, perf)
	}
	if again := runner.goalCalibrationTargetFingerprint(script, goalCalibrationTestSecrets{"base_url": "https://STAGING.example.test"}); again != staging {
		t.Fatal("the same hosts gave another fingerprint")
	}
	// The hash is keyed: another controller's, or a guess hashed without the
	// key, does not match.
	if other := NewTestRunner(1, NewHub(), nil).goalCalibrationTargetFingerprint(script, goalCalibrationTestSecrets{"base_url": "https://staging.example.test"}); other == staging {
		t.Fatal("two controllers gave the same fingerprint: the hash is not keyed")
	}
	if unknown := runner.goalCalibrationTargetFingerprint(script, goalCalibrationTestSecrets{}); unknown != "" {
		t.Fatalf("an unresolved host gave fingerprint %q, want none", unknown)
	}
	measured := &runcontract.GoalGroupCalibration{MeasuredBy: "run", TargetHostsFingerprint: staging}
	if !goalCalibrationReceiptTargetMatches(measured, staging, true) {
		t.Fatal("a receipt for the same hosts was not reused")
	}
	if goalCalibrationReceiptTargetMatches(measured, perf, true) {
		t.Fatal("a staging receipt was reused for perf hosts")
	}
	if goalCalibrationReceiptTargetMatches(measured, "", false) {
		t.Fatal("a receipt was reused by a run whose hosts are unknown")
	}
	if goalCalibrationReceiptTargetMatches(&runcontract.GoalGroupCalibration{MeasuredBy: "run"}, staging, false) {
		t.Fatal("a run receipt without recorded hosts was reused")
	}
	// A worksheet receipt from before hosts were recorded keeps its own rules.
	if !goalCalibrationReceiptTargetMatches(&runcontract.GoalGroupCalibration{MeasuredBy: "editor"}, staging, false) || !goalCalibrationReceiptTargetMatches(&runcontract.GoalGroupCalibration{}, staging, false) {
		t.Fatal("an older worksheet receipt was refused")
	}
	// Taken from an earlier run, a receipt without recorded hosts is not.
	if goalCalibrationReceiptTargetMatches(&runcontract.GoalGroupCalibration{}, staging, true) {
		t.Fatal("an earlier run's receipt without recorded hosts was reused")
	}
}

// The run stamps its receipts with the hosts it reached, and an earlier
// receipt for other hosts makes it probe again.
func TestPreRunGoalCalibrationProbesAgainForOtherHosts(t *testing.T) {
	defer func(d time.Duration) { goalCalibrationStep1Duration = d }(goalCalibrationStep1Duration)
	goalCalibrationStep1Duration = time.Hour // a probe would hang the test

	script := &dsl.Script{ID: "shop", Name: "shop", Protocol: goalCalibrationProbeProtocolName, Actions: []dsl.Action{{Name: "buy", Type: "request", Target: "/"}}}
	target := 20.0
	runner := NewTestRunner(1, NewHub(), nil)
	here := runner.goalCalibrationTargetFingerprint(script, nil)
	receipt := runcontract.GoalGroupCalibration{Group: "Shop", ScriptFingerprint: goalCalibrationScriptFingerprint(script), PeakTPS: 20, TransactionsPerIter: 1, Step1IterMs: 100, CalibratedCycleMs: 400,
		CalibratedAt: time.Now().UTC().Format(time.RFC3339), MeasuredBy: "run", TargetHostsFingerprint: here}
	newTest := func(stored runcontract.GoalGroupCalibration) *ManagedTest {
		test := &ManagedTest{
			ID: "hosts", Status: "INITIALIZING", ScenarioMode: "goal_oriented",
			GoalConfig: &GoalConfig{TargetAverageTPS: &target, Calibration: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAuto, Groups: map[string]runcontract.GoalGroupCalibration{"Shop": stored}}},
			Groups:     []TestGroup{{Name: "Shop", VUsers: 20}},
			groupSpecs: []engine.GroupConfig{{Name: "Shop", Script: script, VUsers: 20}},
		}
		runner.tests[test.ID] = test
		return test
	}
	test := newTest(receipt)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := runner.runPreRunGoalCalibration(ctx, test, false); err != nil {
		t.Fatalf("a receipt for the same hosts was not reused: %v", err)
	}
	other := receipt
	other.TargetHostsFingerprint = goalCalibrationHostsFingerprint(runner.scriptShakeoutFingerprintKey[:], []string{"staging.example.test"})
	test = newTest(other)
	short, cancelShort := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort()
	if err := runner.runPreRunGoalCalibration(short, test, false); err == nil {
		t.Fatal("a receipt measured against other hosts was reused")
	}
}

// Without scale-out a goal run is admitted on its authored VUsers, so the
// raise calibration makes to the starting VUsers is admitted like a
// scale-up: a group went from 5 to 560 past a 50-VUser per-test cap.
func TestGoalCalibrationStartRaiseHonoursTheProjectQuota(t *testing.T) {
	runner := NewTestRunner(5, NewHub(), nil)
	test := &ManagedTest{
		ID: "raise", ProjectID: "default", Status: "INITIALIZING", ScenarioMode: "goal_oriented", TotalVUsers: 5, Duration: time.Minute,
		Groups: []TestGroup{{Name: "Shop", VUsers: 5}},
	}
	runner.tests[test.ID] = test
	now := time.Now().UTC()
	evidence := func(perTest, project int) launchWindowEvidence {
		return launchWindowEvidence{window: launchWindowForTestAt(test, now, now), occurrenceKeys: map[string]struct{}{},
			projectQuota: projectQuotaEvidence{projectID: normalizeProjectID(test.ProjectID), loaded: true, quota: projectQuotaSnapshot{maxVUsersPerTest: perTest, maxVUsers: project}}}
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	want := map[string]int{"Shop": 555}
	if got := runner.goalCalibrationAdmittedStartRaisesLocked(test, want, now, evidence(0, 0)); got["Shop"] != 555 {
		t.Fatalf("raise without a quota = %v, want all 555", got)
	}
	if got := runner.goalCalibrationAdmittedStartRaisesLocked(test, want, now, evidence(50, 0)); got["Shop"] != 45 {
		t.Fatalf("raise under a 50-VUser per-test cap = %v, want 45", got)
	}
	// Another run of the project already holds 80 of its 100 VUsers.
	runner.tests["other"] = &ManagedTest{ID: "other", ProjectID: "default", Status: "RUNNING", TotalVUsers: 80, Groups: []TestGroup{{Name: "g", VUsers: 80}}}
	if got := runner.goalCalibrationAdmittedStartRaisesLocked(test, want, now, evidence(0, 100)); got["Shop"] != 15 {
		t.Fatalf("raise beside a run holding 80 of 100 VUsers = %v, want 15", got)
	}
	// Quota evidence that could not be read admits no raise.
	if got := runner.goalCalibrationAdmittedStartRaisesLocked(test, want, now, launchWindowEvidence{}); got["Shop"] != 0 {
		t.Fatalf("raise without quota evidence = %v, want 0", got)
	}
	delete(runner.tests, "other")
	// A run bound to a timeslot is raised only to what the timeslot reserves.
	slot, reserved := "slot-1", 50
	bound := evidence(0, 0)
	bound.boundTimeslots = []*storage.CapacityReservation{{ID: slot, ProjectID: "default", StartAt: now.Add(-time.Hour), EndAt: now.Add(time.Hour), ApprovalState: "approved", BoundTestID: &test.ID,
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &reserved}}}
	test.TimeslotID = &slot
	runner.reservationStore = &reservationReleaseSpy{}
	if got := runner.goalCalibrationAdmittedStartRaisesLocked(test, want, now, bound); got["Shop"] != 45 {
		t.Fatalf("raise in a timeslot reserving 50 VUsers = %v, want 45", got)
	}
	test.TimeslotID, runner.reservationStore = nil, nil
	// A run's capacity is the peak of the groups that overlap in time, so the
	// raise is judged on the group it goes to: raising the later, larger
	// group by 40 would pass a 60-VUser cap if it were counted on the early one.
	staggered := &ManagedTest{
		ID: "staggered", ProjectID: "default", Status: "INITIALIZING", ScenarioMode: "goal_oriented", TotalVUsers: 55, Duration: 5 * time.Minute,
		Groups: []TestGroup{{Name: "Early", VUsers: 5, TargetDuration: "1m"}, {Name: "Late", VUsers: 50, StartOffset: "2m"}},
	}
	runner.tests[staggered.ID] = staggered
	if got := runner.goalCalibrationAdmittedStartRaisesLocked(staggered, map[string]int{"Late": 40}, now, evidence(60, 0)); got["Late"] > 10 {
		t.Fatalf("raise of the later group under a 60-VUser cap = %v, want at most 10", got)
	}
}

// A prepared run's revision covers what the author set, not what calibration
// measured, raised or paced: hashing that failed every prepared run that
// calibrated with "execution revision changed while preparing". The receipts
// a client stored with the scenario stay in the revision.
func TestPreparationRevisionIgnoresCalibrationOutput(t *testing.T) {
	defer func(d time.Duration) { goalCalibrationStep1Duration = d }(goalCalibrationStep1Duration)
	goalCalibrationStep1Duration = time.Hour // a probe would hang the test

	server, _ := newTimeslotServer(t)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "calibrated-prepare-script", Name: "Calibrated prepare", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "Calibrated preparation", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 5, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	target, maxVUsers := 20.0, 100
	server.runner.mu.Lock()
	managed := server.runner.tests[run.ID]
	group := managed.Groups[0].Name
	runScript := managed.Groups[0].script
	if len(managed.groupSpecs) == 0 {
		managed.groupSpecs = []engine.GroupConfig{{Name: group, Script: runScript, VUsers: managed.Groups[0].VUsers}}
	}
	// A receipt that fits the run, so calibration applies it without probing:
	// it raises the starting VUsers and paces the script.
	receipt := runcontract.GoalGroupCalibration{Group: group, ScriptFingerprint: goalCalibrationScriptFingerprint(managed.groupSpecs[0].Script), PeakTPS: 20, MaxVUsers: maxVUsers,
		TransactionsPerIter: 1, Step1IterMs: 100, ProjectedPeakIterMs: 120, CalibratedCycleMs: 1000, RecommendedPeakVUsers: 23, CalibratedAt: time.Now().UTC().Format(time.RFC3339), MeasuredBy: "editor"}
	managed.ScenarioMode = "goal_oriented"
	managed.Status = "INITIALIZING"
	managed.GoalConfig = &GoalConfig{TargetAverageTPS: &target, MaxVUsers: &maxVUsers, Calibration: &runcontract.GoalCalibrationConfig{PreRunMode: runcontract.GoalCalibrationAuto, Groups: map[string]runcontract.GoalGroupCalibration{group: receipt}}}
	managed.Groups[0].baseScript = managed.groupSpecs[0].Script
	server.runner.mu.Unlock()
	before, err := server.runner.preparationRevision(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.runner.runPreRunGoalCalibration(ctx, managed, false); err != nil {
		t.Fatalf("calibration did not apply the stored receipt: %v", err)
	}
	server.runner.mu.RLock()
	applied := managed.GoalConfig.Calibration.Groups[group]
	raisedTo, total := managed.Groups[0].VUsers, managed.TotalVUsers
	server.runner.mu.RUnlock()
	if !applied.PacingApplied || applied.AppliedStartVUsers <= 5 || raisedTo != applied.AppliedStartVUsers || total != raisedTo {
		t.Fatalf("setup: receipt %+v, group at %d VUsers, total %d; want pacing applied, the start raised and the total updated", applied, raisedTo, total)
	}
	after, err := server.runner.preparationRevision(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatal("calibration's receipts, starting-VUser raise and pacing changed the preparation revision")
	}
	// A distributed run requeued after calibrating is calibrated again: the
	// second pass starts from the authored inputs and reports what it applied.
	if err := server.runner.runPreRunGoalCalibration(ctx, managed, false); err != nil {
		t.Fatalf("second calibration: %v", err)
	}
	server.runner.mu.RLock()
	again := managed.GoalConfig.Calibration.Groups[group]
	againVUsers := managed.Groups[0].VUsers
	server.runner.mu.RUnlock()
	if !again.PacingApplied || again.AppliedStartVUsers != applied.AppliedStartVUsers || again.AuthoredStartVUsers != 5 || againVUsers != raisedTo {
		t.Fatalf("receipt after a second calibration = %+v with %d VUsers, want the same raise from 5 and pacing as the first (%+v)", again, againVUsers, applied)
	}
	if third, err := server.runner.preparationRevision(run.ID); err != nil || third != before {
		t.Fatalf("revision after a second calibration changed (err %v)", err)
	}
}

// Before calibration runs, everything the author controls is in the
// revision, the receipts stored with the scenario and the VUsers included:
// nothing is taken on trust from a receipt's own fields.
func TestPreparationRevisionCoversStoredReceiptsAndVUsers(t *testing.T) {
	server, _ := newTimeslotServer(t)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "receipt-prepare-script", Name: "Receipt prepare", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "Receipt preparation", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 5, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	target := 20.0
	server.runner.mu.Lock()
	managed := server.runner.tests[run.ID]
	group := managed.Groups[0].Name
	managed.GoalConfig = &GoalConfig{TargetAverageTPS: &target, Calibration: &runcontract.GoalCalibrationConfig{Groups: map[string]runcontract.GoalGroupCalibration{group: {Group: group, CalibratedCycleMs: 900, TransactionsPerIter: 1, AuthoredStartVUsers: 5, AppliedStartVUsers: 500}}}}
	server.runner.mu.Unlock()
	revision := func() string {
		t.Helper()
		got, err := server.runner.preparationRevision(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := revision()
	server.runner.mu.Lock()
	edited := managed.GoalConfig.Calibration.Groups[group]
	edited.CalibratedCycleMs, edited.TransactionsPerIter = 250, 7
	managed.GoalConfig.Calibration.Groups[group] = edited
	server.runner.mu.Unlock()
	afterReceipt := revision()
	if afterReceipt == before {
		t.Fatal("an edited stored receipt left the preparation revision unchanged")
	}
	server.runner.mu.Lock()
	managed.Groups[0].VUsers = 500
	managed.TotalVUsers = 500
	server.runner.mu.Unlock()
	if revision() == afterReceipt {
		t.Fatal("500 VUsers passed for 5 because a receipt claimed the raise")
	}
}
