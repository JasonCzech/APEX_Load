package engine

import (
	"fmt"
	"maps"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// A device observer script with a device list (config.appium.devices) gives
// each virtual user of a group its own entry for its whole life: the VUser
// whose place in its group is n takes entry n. The place is the VUser's
// logical ordinal (disjoint across generators, and running on across the
// groups that share a script's unique rows) less the ordinal its group
// starts at, never its runtime ID.

func hasDeviceList(script *dsl.Script) bool { return len(dsl.AppiumDevices(script)) > 0 }

// groupDeviceIndex is the 0-based list entry of a group's VUser.
func groupDeviceIndex(group GroupConfig, local int) int {
	return group.ParameterAllocation.Offset - group.DeviceBaseOffset + local
}

// checkDeviceRange refuses a group whose VUsers, the first of them at list
// entry first, would run past its device list.
func checkDeviceRange(script *dsl.Script, first, vusers int) error {
	devices := len(dsl.AppiumDevices(script))
	if devices == 0 || (first >= 0 && first+vusers <= devices) {
		return nil
	}
	if first == 0 {
		return fmt.Errorf("%d VUsers need %d devices, but the device list names %d: each VUser runs on its own device", vusers, vusers, devices)
	}
	return fmt.Errorf("the device list names %d devices, but %d VUsers would start at device %d: each VUser runs on its own device", devices, vusers, first+1)
}

// withDeviceConfig is the protocol config of the VUser at the given 0-based
// list entry: a copy of its group's config that holds that entry too. The
// list stays, so the VUser can keep every device it names out of its errors.
// Without a device list it is the group's config itself.
func withDeviceConfig(base map[string]any, script *dsl.Script, index int) (map[string]any, error) {
	if !hasDeviceList(script) {
		return base, nil
	}
	if err := checkDeviceRange(script, index, 1); err != nil {
		return nil, err
	}
	devices := deviceprovider.DevicesFromConfig(base)
	if index >= len(devices) {
		return nil, fmt.Errorf("device %d of the device list is not in the protocol's settings", index+1)
	}
	cfg := maps.Clone(base)
	cfg[deviceprovider.ConfigDeviceKey] = deviceprovider.DeviceEntry{
		DeviceSelector: devices[index], Index: index + 1, Count: len(devices),
	}.Config()
	return cfg, nil
}
