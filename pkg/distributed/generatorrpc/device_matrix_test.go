package generatorrpc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	pb "github.com/jasonczech/apexload/api/proto"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// The fingerprint and the SHA-256 of the wire bytes of a listless assignment,
// computed before device_base_offset existed.
const (
	listlessFingerprint = "7f62c4adba7c1c09061e1c18d9932409aa2414d2c6d6f827722e21b820a76144"
	listlessWireSHA256  = "4e97ff67765676e3c4b2d25a048b5d18754218227e3eabd544da935582cde430"
)

// An assignment without a device list has the fingerprint and the wire bytes
// it had; with one, a base of zero is sent and counts.
func TestListlessAppiumAssignmentIsUnchanged(t *testing.T) {
	assignment := Assignment{TestID: "run", GroupName: "Phones", ScriptID: "script", VUserCount: 2, ParameterPopulation: 4, ParameterOffset: 2}
	listless := toProtoAssignment(assignment)
	if got := fmt.Sprintf("%x", workAssignmentFingerprint(listless)); got != listlessFingerprint || listless.DeviceBaseOffset != nil {
		t.Fatalf("listless fingerprint = %s, base %v", got, listless.DeviceBaseOffset)
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(listless)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(wire)); got != listlessWireSHA256 {
		t.Fatalf("listless wire bytes = %x (SHA-256 %s)", wire, got)
	}
	seen := map[string]bool{listlessFingerprint: true}
	for _, base := range []uint32{0, 2} {
		assignment.DeviceBaseOffset = &base
		encoded, err := proto.Marshal(toProtoAssignment(assignment))
		if err != nil {
			t.Fatal(err)
		}
		var received pb.WorkAssignment
		if err := proto.Unmarshal(encoded, &received); err != nil {
			t.Fatal(err)
		}
		if received.DeviceBaseOffset == nil || received.GetDeviceBaseOffset() != base {
			t.Fatalf("received base = %v, want %d", received.DeviceBaseOffset, base)
		}
		fingerprint := fmt.Sprintf("%x", workAssignmentFingerprint(&received))
		if seen[fingerprint] {
			t.Fatalf("base %d has the fingerprint of another assignment", base)
		}
		seen[fingerprint] = true
	}
}

// The group's base reaches its engine beside the shard's own offset.
func TestDeviceBaseOffsetReachesTheEngine(t *testing.T) {
	const script = `{"id":"base","name":"base","protocol":"http","config":{"base_url":"http://127.0.0.1:1"},"actions":[{"name":"a","type":"http","method":"GET","target":"/"}]}`
	clearTransportEnv(t)
	service := newIsolatedService(t, 50, WithExecution())
	defer shutdownSupervisionTestService(t, service)
	base := uint32(4)
	ack, err := service.AssignWork(context.Background(), &pb.WorkAssignment{TestId: "base", GroupName: "Phones", ScriptId: "base", ScriptContent: []byte(script), VuserCount: 1, PrepareOnly: true, ParameterPopulation: 8, ParameterOffset: 6, DeviceBaseOffset: &base})
	if err != nil || !ack.GetAccepted() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	service.mu.RLock()
	defer service.mu.RUnlock()
	if group := service.executions["base"]["Phones"].stagedConfig.Groups[0]; group.DeviceBaseOffset != 4 || group.ParameterAllocation.Offset != 6 {
		t.Fatalf("base %d, offset %d", group.DeviceBaseOffset, group.ParameterAllocation.Offset)
	}
}

// A device group's opened sessions ride with the group; for any other group,
// and from an older generator, the count is absent rather than zero.
func TestGroupDevicesOpened(t *testing.T) {
	service := newIsolatedService(t, 50)
	assignment := assignedTest{
		testID: "run", committed: true, vuserCount: 3,
		groups: map[string]int32{"phones": 1, "dark": 1, "load": 1},
		groupStats: map[string]GeneratorStats{
			"phones": {DevicesOpened: 2, DevicesOpenedReported: true},
			"dark":   {DevicesOpenedReported: true},
		},
	}
	got := map[string]*int32{}
	for _, group := range groupMetricsFromProto(service.metricsBatchForAssignment("run", assignment, "RUNNING", "").GetGroups()) {
		got[group.Name] = group.DevicesOpened
	}
	if got["phones"] == nil || *got["phones"] != 2 || got["dark"] == nil || *got["dark"] != 0 || got["load"] != nil {
		t.Fatalf("devices opened = %v", got)
	}
	if groups := groupMetricsFromProto([]*pb.GroupMetric{{Name: "skewed", DevicesOpened: proto.Int32(-1)}}); groups[0].DevicesOpened == nil || *groups[0].DevicesOpened != 0 {
		t.Fatalf("a negative count = %v", groups[0].DevicesOpened)
	}
	merged := mergeGeneratorStats(GeneratorStats{DevicesOpened: 1, DevicesOpenedReported: true}, GeneratorStats{DevicesOpened: 2})
	if merged.DevicesOpened != 3 || !merged.DevicesOpenedReported {
		t.Fatalf("merged = %d, %v", merged.DevicesOpened, merged.DevicesOpenedReported)
	}
}

type preparationRecorder struct {
	pb.GeneratorControlClient
	request *pb.PreparationCheckRequest
}

func (r *preparationRecorder) CheckPreparation(_ context.Context, request *pb.PreparationCheckRequest, _ ...grpc.CallOption) (*pb.WorkCommitAck, error) {
	r.request = request
	return &pb.WorkCommitAck{Accepted: true}, nil
}

// Only the device hub check asks for it, with the same request otherwise.
func TestCheckPreparationDeviceHubsSetsTheFlag(t *testing.T) {
	recorder := &preparationRecorder{}
	client := &Client{rpc: recorder}
	groups := map[string]int32{"Phones": 2}
	if err := client.CheckPreparation(context.Background(), "run", 3, groups, []byte("token")); err != nil || recorder.request.GetCheckDeviceHubs() {
		t.Fatalf("plain check = %v, %v", recorder.request, err)
	}
	plain := recorder.request
	if _, err := client.CheckPreparationDeviceHubs(context.Background(), "run", 3, groups, []byte("token"), nil); err != nil || !recorder.request.GetCheckDeviceHubs() {
		t.Fatalf("hub check = %v, %v", recorder.request, err)
	}
	recorder.request.CheckDeviceHubs = false
	if !proto.Equal(plain, recorder.request) {
		t.Fatalf("the hub check asks %v, the plain one %v", recorder.request, plain)
	}
}
