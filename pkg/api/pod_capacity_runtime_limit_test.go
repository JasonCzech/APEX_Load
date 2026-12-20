package api

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// A runtime that reports capabilities but no VUser limit (MaxVUsers 0:
// appium, kafka, eventhubs without a resource contract) is bounded by the
// generator, not refused. The Appium protocol began reporting capabilities
// for device_observer_v1, and pod reservations then placed no Appium group.
// Only java_vuser states "no dedicated JVMs" as 0.
func TestPodCapacityRuntimeWithoutVUserLimitIsPlaceable(t *testing.T) {
	settings := defaultSystemSettings(10)
	settings.CapacityPlanning.PodReservationsEnabled = true
	settings.CapacityPlanning.Generator.CPUCores = 8
	settings.CapacityPlanning.Generator.MemoryMB = 16000
	settings.CapacityPlanning.Generator.NetworkMbps = 1000
	settings.CapacityPlanning.Generator.MaxVUsers = 10000
	snapshot := func(entries ...generatorrpc.ProtocolRuntimeCapacity) generatorLoadSnapshot {
		return generatorLoadSnapshot{
			HeartbeatOK: true, AvailableCapacity: 10000, CPULimitCores: 8, MemoryLimitBytes: 16000 * 1024 * 1024, MaxVUsers: 10000,
			SupportedProtocols: []string{"appium", "kafka", "eventhubs", "java_vuser", "http"}, CompatibleFeatures: []string{generatorrpc.FeaturePodCapacityV1},
			PodCapacity:       &protocol.CapacitySnapshot{State: "unconfigured", Incarnation: "one", ObservedAtUnixMS: time.Now().UnixMilli()},
			RuntimeCapacities: entries,
		}
	}
	load := snapshot(
		generatorrpc.ProtocolRuntimeCapacity{Protocol: "appium", Available: true, Features: []string{"device_observer_v1"}},
		generatorrpc.ProtocolRuntimeCapacity{Protocol: "kafka", Available: true},
		generatorrpc.ProtocolRuntimeCapacity{Protocol: "eventhubs", Available: true},
		generatorrpc.ProtocolRuntimeCapacity{Protocol: "java_vuser", Available: true},
	)
	load.PodCapacity = configurePodCapacity(settings, load)
	// Event Hubs gets its envelope too; processor-mode groups stay bounded
	// by maximumVUsersWithinRuntimeResources.
	for _, name := range []string{"appium", "kafka", "eventhubs"} {
		if load.PodCapacity.Schedulable.Protocols[name] <= 0 {
			t.Fatalf("%s budget = %v, want the protocol's envelope", name, load.PodCapacity.Schedulable.Protocols[name])
		}
		if shards := podCapacityShards(TestGroup{Name: name, Protocol: name, VUsers: 1}, map[string]generatorLoadSnapshot{"g": load}, []string{"g"}, nil, nil, nil); len(shards) != 1 {
			t.Fatalf("%s shards = %+v, want one", name, shards)
		}
	}
	if load.PodCapacity.Schedulable.Protocols["java_vuser"] != 0 {
		t.Fatalf("java_vuser budget = %v, want none: its 0 means no dedicated JVMs", load.PodCapacity.Schedulable.Protocols["java_vuser"])
	}
	if available, found := protocolRuntimeAvailableVUsers(load, "java_vuser"); !found || available != 0 {
		t.Fatalf("java_vuser available = %d, %v; want 0, true", available, found)
	}
	if _, found := protocolRuntimeAvailableVUsers(load, "appium"); found {
		t.Fatal("an appium entry without a VUser limit still bounds its groups")
	}
}
