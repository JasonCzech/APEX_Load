package generatorrpc

import (
	"context"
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
