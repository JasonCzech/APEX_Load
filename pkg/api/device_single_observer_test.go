package api

import (
	"slices"
	"testing"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
)

// An iPad or phone without a device list opens its session as a list does, so
// a run judges it the same way: named when it opened none, and a run that had
// nothing else fails with why.
func TestSingleDeviceThatNeverOpenedIsJudged(t *testing.T) {
	load := TestGroup{Name: "Load", Protocol: "http", VUsers: 2}
	ipad := TestGroup{Name: "iPad", Protocol: "appium", VUsers: 1}
	none := map[string]int{"iPad": 0}
	if got := unopenedDeviceGroups([]TestGroup{load, ipad}, none); !slices.Equal(got, []string{"iPad"}) {
		t.Fatalf("unopened = %v", got)
	}
	status, reason := deviceGroupsFinalState([]TestGroup{load, ipad}, none, "COMPLETE", "")
	if status != "COMPLETE" || reason != "" {
		t.Fatalf("beside load: %s %q", status, reason)
	}

	test := &ManagedTest{}
	noteRemoteDeviceSessionErrorsLocked(test, []generatorrpc.TransactionMetric{
		{Group: "Load", Name: "GET /", ErrorMessage: "refused"},
		{Group: "iPad", Name: deviceSessionAction, ErrorMessage: "start the appium session: unlock the iPad (after 3 s)"},
		{Group: "iPad", Name: deviceSessionAction, ErrorMessage: "start the appium session: later (after 1 s)"},
	})
	status, reason = deviceGroupsFinalState([]TestGroup{ipad}, none, "COMPLETE", "")
	reason = withDeviceSessionError([]TestGroup{ipad}, reason, test.remoteDeviceErrors)
	if want := noDeviceOpenedError + ": unlock the iPad (after 3 s)"; status != "FAILED" || reason != want {
		t.Fatalf("alone: %s %q, want %q", status, reason, want)
	}
	if got := withDeviceSessionError([]TestGroup{ipad}, "something else", test.remoteDeviceErrors); got != "something else" {
		t.Fatalf("another reason = %q", got)
	}

	two := TestGroup{Name: "Phones", Protocol: "appium", VUsers: 3}
	want := []string{`Group "Phones": 1 of 3 devices never opened (a session failed, or the run stopped or scaled down first).`}
	if got := deviceRunWarnings([]TestGroup{two}, "duration", map[string]int{"Phones": 2}); !slices.Equal(got, want) {
		t.Fatalf("warnings = %q", got)
	}
}

// Over generators, a group whose device did not open ends at once: its shard is
// retired and its VUsers drop to 0 before the run is judged.
func TestDistributedSingleDeviceThatNeverOpenedIsStillNamed(t *testing.T) {
	ipad := func(name string) TestGroup {
		return TestGroup{Name: name, Protocol: "appium", Role: GroupRoleObserver, VUsers: 1, SingleDeviceCount: 1}
	}
	refused := func(sequence uint64, names ...string) generatorrpc.MetricsBatch {
		batch := generatorrpc.MetricsBatch{TestID: "device-run", LifecycleState: "RUNNING", BatchSequence: sequence}
		for _, name := range names {
			opened := int32(0)
			batch.Groups = append(batch.Groups, generatorrpc.GroupMetric{Name: name, Completed: true, DevicesOpened: &opened})
		}
		return batch
	}
	// The second group takes the shard the fixture calls "Load".
	for name, tc := range map[string]struct {
		groups   []TestGroup
		ends     []string
		want     string
		unopened []string
	}{
		"beside a load group": {[]TestGroup{loadRunGroup("Load", 4), ipad("Phones")}, []string{"Phones"}, "COMPLETE", []string{"Phones"}},
		"two observers":       {[]TestGroup{ipad("Load"), ipad("Phones")}, []string{"Phones", "Load"}, "FAILED", []string{"Load", "Phones"}},
	} {
		t.Run(name, func(t *testing.T) {
			runner, backend, test := newDeviceBatchRun(t, tc.groups, 1)
			archives := &retryingArchivePersistence{}
			runner.archiveStore = archives
			test.CreatedAt = test.StartedAt.UTC()
			for target := range test.remoteClientsByTarget {
				test.remoteClientsByTarget[target] = coverageArchiveClient(t, test.ID)
			}
			sequence := uint64(0)
			for _, group := range tc.ends {
				sequence++
				backend.applyRemoteMetricsBatch(runner, test, "gen-0", refused(sequence, group))
			}
			if got := test.Groups[1].VUsers; got != 0 {
				t.Fatalf("the refused group was not retired: %d VUsers", got)
			}
			_, finalStatus, _ := backend.applyRemoteMetricsBatch(runner, test, "gen-0", generatorrpc.MetricsBatch{TestID: test.ID, LifecycleState: "COMPLETE", BatchSequence: sequence + 1})
			backend.completeDistributedTestRun(runner, test, finalStatus, "")
			manifest := attachedReplacedSourceReport(t, runner, test, archives).Manifest
			if test.Status != tc.want || !slices.Equal(manifest.UnopenedDeviceGroups, tc.unopened) {
				t.Fatalf("run %s %q, unopened %v; want %s %v", test.Status, test.Error, manifest.UnopenedDeviceGroups, tc.want, tc.unopened)
			}
		})
	}
}
