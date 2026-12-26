package generatorrpc

import (
	"context"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
)

// A scale call that adds a device answers within its deadline although the
// Appium server takes longer than that to open the session.
func TestScalingUpADeviceAnswersBeforeItsSessionOpens(t *testing.T) {
	hub := newDeviceTestHub(t)
	release := make(chan struct{})
	hub.holdSessions(release)
	service := deviceTestService(t)
	assignment := deviceTestAssignment(deviceTestScript(t, hub.URL), 0)
	assignment.ParameterPopulation, assignment.DeviceBaseOffset = 0, nil
	if ack, err := service.AssignWork(context.Background(), assignment); err != nil || !ack.GetAccepted() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: "run"}); err != nil || !ack.GetAccepted() {
		t.Fatalf("commit = %+v, %v", ack, err)
	}
	service.mu.RLock()
	mge := service.executions["run"]["Phones"].engine
	service.mu.RUnlock()
	waitUntil(t, "scaling opens", mge.ScalingReady)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ack, err := service.AdjustVUsers(ctx, &pb.VUserAdjustment{TestId: "run", GroupName: "Phones", TargetVusers: 1})
	if err != nil || !ack.GetAccepted() || ack.GetCurrentVusers() != 1 {
		t.Fatalf("scale = %+v, %v", ack, err)
	}
	if opened, _ := mge.GroupDevicesOpened("Phones"); opened != 0 {
		t.Fatalf("%d devices count as opened", opened)
	}
	close(release)
	waitUntil(t, "the device opens", func() bool { opened, _ := mge.GroupDevicesOpened("Phones"); return opened == 1 })
	if got := mge.GetGroupVUsers()["Phones"]; got != 1 {
		t.Fatalf("the group has %d VUsers", got)
	}
}

// Taking a device away while its session opens and adding it again answers at
// once as well: a load group's scale, which waits for the call before it, is
// not held up. The capacity of the VUser that ended is given back although the
// group has a new one by then.
func TestScalingADeviceDownAndUpHoldsUpNoOtherGroup(t *testing.T) {
	hub := newDeviceTestHub(t)
	release := make(chan struct{})
	hub.holdSessions(release)
	service := deviceTestService(t)
	phones := deviceTestAssignment(deviceTestScript(t, hub.URL), 0)
	phones.ParameterPopulation, phones.DeviceBaseOffset = 0, nil
	load := deviceTestAssignment([]byte(`{"id":"load","name":"load","protocol":"http","config":{"base_url":"`+hub.URL+`","pacing":{"type":"fixed_delay","delay_ms":50}},"actions":[{"name":"Get","type":"request","method":"GET","target":"/ping"}]}`), 1)
	load.GroupName, load.ScriptId, load.ParameterPopulation, load.DeviceBaseOffset = "Load", "load", 0, nil
	for _, assignment := range []*pb.WorkAssignment{phones, load} {
		if ack, err := service.AssignWork(context.Background(), assignment); err != nil || !ack.GetAccepted() {
			t.Fatalf("ack = %+v, %v", ack, err)
		}
	}
	if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: "run"}); err != nil || !ack.GetAccepted() {
		t.Fatalf("commit = %+v, %v", ack, err)
	}
	service.mu.RLock()
	mge, loadEngine := service.executions["run"]["Phones"].engine, service.executions["run"]["Load"].engine
	service.mu.RUnlock()
	waitUntil(t, "scaling opens", func() bool { return mge.ScalingReady() && loadEngine.ScalingReady() })
	scale := func(group string, target int32) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		started := time.Now()
		ack, err := service.AdjustVUsers(ctx, &pb.VUserAdjustment{TestId: "run", GroupName: group, TargetVusers: target})
		if err != nil || !ack.GetAccepted() || ack.GetCurrentVusers() != target || time.Since(started) > 3*time.Second {
			t.Fatalf("scale %s to %d = %+v, %v after %s", group, target, ack, err, time.Since(started))
		}
	}
	scale("Phones", 1)
	waitUntil(t, "the session is asked for", func() bool { return len(hub.openedDevices()) == 1 })
	scale("Phones", 0)
	scale("Phones", 1)
	scale("Load", 3)
	draining := func() int64 {
		service.mu.RLock()
		defer service.mu.RUnlock()
		return service.runSupervisionDrainingVUsers
	}
	if got := draining(); got != 1 {
		t.Fatalf("%d VUsers are counted as ending", got)
	}
	close(release)
	waitUntil(t, "the device opens", func() bool { opened, _ := mge.GroupDevicesOpened("Phones"); return opened == 1 })
	waitUntil(t, "the ended VUser's capacity is given back", func() bool { return draining() == 0 })
}

// Each scale-down's capacity is given back when the VUser it took has ended,
// although others of the group still end, and a quick change down and up is
// charged for no VUser that is gone.
func TestOverlappingDeviceScaleDownsGiveCapacityBackOneByOne(t *testing.T) {
	hub := newDeviceTestHub(t)
	service := deviceTestService(t)
	phones := deviceTestAssignment(deviceTestScript(t, hub.URL), 0)
	phones.ParameterPopulation, phones.DeviceBaseOffset = 0, nil
	if ack, err := service.AssignWork(context.Background(), phones); err != nil || !ack.GetAccepted() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if ack, err := service.CommitWork(context.Background(), &pb.WorkCommitRequest{TestId: "run"}); err != nil || !ack.GetAccepted() {
		t.Fatalf("commit = %+v, %v", ack, err)
	}
	service.mu.RLock()
	mge := service.executions["run"]["Phones"].engine
	service.mu.RUnlock()
	waitUntil(t, "scaling opens", mge.ScalingReady)
	scale := func(target int32) {
		t.Helper()
		if ack, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{TestId: "run", GroupName: "Phones", TargetVusers: target}); err != nil || !ack.GetAccepted() {
			t.Fatalf("scale to %d = %+v, %v", target, ack, err)
		}
	}
	draining := func() int64 {
		service.mu.RLock()
		defer service.mu.RUnlock()
		return service.runSupervisionDrainingVUsers
	}
	var release []func()
	for target := int32(1); target <= 3; target++ {
		held := make(chan struct{})
		release = append(release, sync.OnceFunc(func() { close(held) }))
		defer release[target-1]() // The hub cannot close while it holds one.
		hub.holdSessions(held)
		scale(target)
		waitUntil(t, "the session is asked for", func() bool { return len(hub.openedDevices()) == int(target) })
	}
	for target := int32(2); target >= 0; target-- {
		scale(target)
	}
	if got := draining(); got != 3 {
		t.Fatalf("%d VUsers are counted as ending", got)
	}
	for index, next := range []int{1, 2} {
		release[next]()
		left := int64(2 - index)
		waitUntil(t, "one VUser's capacity is given back", func() bool { return draining() == left })
	}
	for range 4 {
		scale(1)
		scale(0)
	}
	waitUntil(t, "only the hanging VUser is charged", func() bool { return draining() == 1 })
	time.Sleep(50 * time.Millisecond)
	if got := draining(); got != 1 {
		t.Fatalf("%d VUsers are counted as ending", got)
	}
	release[0]()
	waitUntil(t, "the last VUser's capacity is given back", func() bool { return draining() == 0 })
}
