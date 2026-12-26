package api

import (
	"cmp"
	"fmt"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// A device group is a group whose Appium script names its devices
// (config.appium.devices): it has one VUser per device, so its size is the
// list's length and nothing may change it.

// effectiveAppiumDevices is the device list a group runs with: the stored
// script's, then the scenario-root override's, then the group override's. A
// layer that covers the field replaces the whole list, and an empty one
// removes it, as applyRuntimeOverrides executes it.
func effectiveAppiumDevices(script *dsl.Script, layers ...*RuntimeSettingsOverride) []dsl.AppiumDevice {
	if script == nil || !isAppiumProtocol(script.Protocol) {
		return nil
	}
	devices := script.Config.Appium.Devices
	for _, layer := range layers {
		if layer == nil || !runtimeOverrideAppliesField(layer, "appium.devices") {
			continue
		}
		switch {
		case layer.Appium != nil:
			devices = layer.Appium.Devices
		case len(layer.OverrideFields) > 0:
			devices = nil
		}
	}
	if len(devices) == 0 {
		return nil
	}
	return devices
}

func isAppiumProtocol(protocol string) bool {
	return strings.EqualFold(strings.TrimSpace(protocol), "appium")
}

func isDeviceGroup(group TestGroup) bool {
	return len(dsl.AppiumDevices(group.script)) > 0
}

// deviceGroupRole is the role a request without one gives a device group:
// its devices observe. A role that was written stays.
func deviceGroupRole(role string, devices []dsl.AppiumDevice) string {
	if len(devices) > 0 && strings.TrimSpace(role) == "" {
		return GroupRoleObserver
	}
	return role
}

// deviceGroupCountError refuses a VUser count that is not the list's length.
func deviceGroupCountError(index int, name string, devices, vusers int) error {
	if devices == 0 || devices == vusers {
		return nil
	}
	return fmt.Errorf("group[%d] %q: the device list names %d device%s but the group has %d VUser%s; use %d, or leave the count out",
		index, name, devices, pluralSuffix(devices), vusers, pluralSuffix(vusers), devices)
}

func deviceGroupResizeError(name string, vusers int) error {
	return fmt.Errorf("group %q has a device list, which fixes it at %d VUser%s: its VUser count cannot change while it runs; shorten its duration to end it early", name, vusers, pluralSuffix(vusers))
}

// checkDeviceGroupEntry refuses the settings of a device group that would
// change its VUser count during the run, or give it none of its own.
func checkDeviceGroupEntry(index int, name string, group CreateGroupEntry, openWorkload bool) error {
	switch {
	case openWorkload:
		return fmt.Errorf("group[%d] %q: a device list needs a closed workload: each of its VUsers keeps one device", index, name)
	case len(group.Stages) > 0:
		return fmt.Errorf("group[%d] %q: a group with a device list cannot run load stages: it runs one VUser per device from start to end", index, name)
	case strings.EqualFold(strings.TrimSpace(group.InitStrategy), "at_once"):
		return fmt.Errorf("group[%d] %q: a group with a device list cannot use at_once initialization; use at_runtime", index, name)
	}
	return nil
}

// scenarioHasLoadShape reports a scenario whose group stages a load shape
// wrote, not its author.
func scenarioHasLoadShape(shapeID string, goal *GoalConfig) bool {
	return strings.TrimSpace(shapeID) != "" || (goal != nil && goal.WorkloadShapeConfig != nil)
}

// runHasLoadShapeLocked is scenarioHasLoadShape for a run that was created.
// The caller holds tr.mu.
func (tr *TestRunner) runHasLoadShapeLocked(test *ManagedTest) bool {
	scenario := tr.scenarios[test.ScenarioID]
	return scenarioHasLoadShape("", test.GoalConfig) || (scenario != nil && scenarioHasLoadShape(scenario.WorkloadShapeID, scenario.GoalConfig))
}

// rampsWithoutStages are the group's ramps, each empty when it is only what
// the group's stages add up to: a compile derives it from them again, unless
// it drops the stages.
func rampsWithoutStages(group TestGroup) (rampUp, rampDown string) {
	rampUp, rampDown = group.RampUp, group.RampDown
	stagesUp, stagesDown, _, err := loadStageCompatibility(group.Stages, 0, true)
	if err != nil {
		return rampUp, rampDown
	}
	if rampUp == stagesUp {
		rampUp = ""
	}
	if rampDown == stagesDown {
		rampDown = ""
	}
	return rampUp, rampDown
}

// normalizeSingleDeviceEntry makes a closed Appium group of one VUser and no
// device list run as a list of one does: its device opens at the start offset
// and stays to the end of the run. A list refuses load stages and at_once;
// tests of a single device that have them run today, so they are left out here
// and stagesDropped has the run say so. For one VUser at_once means at_runtime,
// except that a device that cannot open would then stop the whole run. In a
// goal-oriented run the stages of a load group are its goal's, and stay.
func normalizeSingleDeviceEntry(index int, group *CreateGroupEntry, protocol, role, scenarioMode string) (stagesDropped bool, err error) {
	if !isAppiumProtocol(protocol) {
		return false, nil
	}
	peak := maxStageTargetVUsers(group.Stages)
	shaped := group.stagesFromLoadShape && role == GroupRoleObserver
	if cmp.Or(group.VUsers, peak) != 1 || (peak > 1 && !shaped) {
		return false, nil
	}
	group.InitStrategy = singleDeviceInitStrategy(group.InitStrategy)
	vuserDriven := normalizeScenarioMode(scenarioMode) == "vuser_driven"
	if len(group.Stages) == 0 || (role != GroupRoleObserver && !vuserDriven) {
		return false, nil
	}
	if !shaped {
		// Stages that no group could run are still refused.
		if _, _, _, err := loadStageCompatibility(group.Stages, index, !vuserDriven); err != nil {
			return false, err
		}
	}
	// Stages stand in for the group's ramps, which had no part in its run.
	group.VUsers, group.Stages, group.RampUp, group.RampDown = 1, nil, "", ""
	return true, nil
}

func singleDeviceInitStrategy(strategy string) string {
	if strings.EqualFold(strings.TrimSpace(strategy), "at_once") {
		return "at_runtime"
	}
	return strategy
}

// adoptSingleDeviceInitForStoredTest gives a test that was created before
// single devices had their own rule, and has not started, the initialization
// normalizeSingleDeviceEntry gives them now. One that started keeps what it
// ran with.
func adoptSingleDeviceInitForStoredTest(test *ManagedTest) {
	if test == nil || test.StartedAt != nil {
		return
	}
	for index := range test.Groups {
		group := &test.Groups[index]
		if group.script == nil || group.VUsers != 1 || !isAppiumProtocol(group.script.Protocol) || isDeviceGroup(*group) ||
			effectiveGroupWorkloadModel(group.script, nil, nil) == "open" {
			continue
		}
		group.Initialization = singleDeviceInitStrategy(group.Initialization)
	}
}

// runsSingleDevice reports a compiled group that normalizeSingleDeviceEntry
// can have changed.
func runsSingleDevice(group TestGroup) bool {
	return group.DeviceCount == 0 && group.SingleDeviceCount == 1 && len(group.Stages) == 0
}

// keepsSingleDevice reports a compiled group whose load stages
// normalizeSingleDeviceEntry leaves out, or would: a scenario is saved without
// its sweep's stages on the groups, so that they are absent does not tell. An
// arrival-rate group runs them, and so does a goal's load group.
func keepsSingleDevice(group TestGroup, scenarioMode string) bool {
	return runsSingleDevice(group) && effectiveGroupWorkloadModel(group.script) != "open" &&
		(group.Role == GroupRoleObserver || normalizeScenarioMode(scenarioMode) == "vuser_driven")
}

func markLoadShapeStages(groups []CreateGroupEntry, shaped bool) {
	for index := range groups {
		groups[index].stagesFromLoadShape = groups[index].stagesFromLoadShape || shaped
	}
}

// deviceStagesDroppedFinding is the run warning for load stages that a group
// of devices does not run: a load shape's, or a single device's own.
func deviceStagesDroppedFinding(scope string, group TestGroup) RuntimeSettingsFinding {
	if group.DeviceCount == 0 {
		return RuntimeSettingsFinding{
			ID:                "single_device_stages_dropped",
			Scope:             scope,
			Group:             group.Name,
			ScriptID:          group.ScriptID,
			ScriptName:        group.ScriptName,
			Protocol:          group.Protocol,
			Area:              "Devices",
			Concept:           "Load stages",
			Status:            "needs_review",
			Severity:          "warning",
			Summary:           fmt.Sprintf("Group %q runs one device, so load stages do not apply to it: the device starts at the group's start offset and runs to the end of the run.", group.Name),
			RecommendedAction: "If the stages started the device later or ended it before the end of the run, they no longer do: it runs from its start offset to the end of the run, which can take more device time. To start it later, set the group's start offset.",
			Evidence:          []string{"stages"},
		}
	}
	return RuntimeSettingsFinding{
		ID:         "device_list_stages_dropped",
		Scope:      scope,
		Group:      group.Name,
		ScriptID:   group.ScriptID,
		ScriptName: group.ScriptName,
		Protocol:   group.Protocol,
		Area:       "Devices",
		Concept:    "Load shape",
		Status:     "needs_review",
		Severity:   "warning",
		Summary: fmt.Sprintf("Group %q has a device list, so the load shape's stages do not apply to it: it runs one VUser per device (%d) for the whole run.",
			group.Name, group.VUsers),
		RecommendedAction: "Nothing to do, unless the devices should follow the shape: then use a group without a device list.",
		Evidence:          []string{"config.appium.devices"},
	}
}

// groupVUsersWithoutCount is the VUser count of a group nobody gave one: its
// device list's length, else the most its stages reach, else the default of
// its role.
func groupVUsersWithoutCount(devices, stageVUsers int, role string) int {
	if role == GroupRoleObserver {
		return cmp.Or(devices, stageVUsers, observerDefaultVUsers)
	}
	return cmp.Or(devices, stageVUsers, loadDefaultVUsers)
}

// scenarioScriptRefsLocked is the scenario's groups as a run of it now would
// size them. A device group's stored count is only what its list was when
// someone saved it, or 0, so the list decides; without a list, a stored 0
// becomes the count a run gives the group. The caller holds tr.mu.
func (tr *TestRunner) scenarioScriptRefsLocked(scenario *StoredScenario) []ScenarioScriptRef {
	if scenario == nil {
		return nil
	}
	refs := scenario.Scripts
	for index, ref := range scenario.Scripts {
		var devices []dsl.AppiumDevice
		if stored := tr.scripts[tr.resolveRefKeyLocked(ref.ScriptID)]; stored != nil {
			devices = effectiveAppiumDevices(stored.Script, scenario.RuntimeSettings, ref.RuntimeSettings)
		}
		if len(devices) == 0 && ref.VUsers > 0 {
			continue
		}
		stageVUsers := 0
		if len(devices) > 0 {
			ref.Stages = nil
		}
		for _, stage := range ref.Stages {
			stageVUsers = max(stageVUsers, stage.TargetVUsers)
		}
		ref.VUsers = groupVUsersWithoutCount(len(devices), stageVUsers, ref.Role)
		if &refs[0] == &scenario.Scripts[0] {
			refs = slices.Clone(scenario.Scripts)
		}
		refs[index] = ref
	}
	return refs
}

// scenarioAsRun is a copy of the scenario with its groups sized as a run of
// it now would size them; the scenario itself when its counts are those.
func (tr *TestRunner) scenarioAsRun(scenario *StoredScenario) *StoredScenario {
	if tr == nil || scenario == nil {
		return scenario
	}
	tr.mu.RLock()
	refs := tr.scenarioScriptRefsLocked(scenario)
	tr.mu.RUnlock()
	if len(refs) == 0 || &refs[0] == &scenario.Scripts[0] {
		return scenario
	}
	sized := *scenario
	sized.Scripts = refs
	return &sized
}

// deviceGroupEntryNamesLocked names the entries that will compile to a
// device group, before they do. A revised group's compiled script has the old
// overrides in it, so its base script counts, as the compile takes it. The
// caller holds tr.mu.
func (tr *TestRunner) deviceGroupEntryNamesLocked(groups []CreateGroupEntry, root *RuntimeSettingsOverride, revisionSource *ManagedTest) []string {
	var names []string
	for index, group := range groups {
		script, scriptName := (*dsl.Script)(nil), ""
		if source := existingManagedTestGroup(revisionSource, group); source != nil && source.script != nil {
			script, scriptName = cmp.Or(source.baseScript, source.script), source.ScriptName
		} else if stored := tr.scripts[tr.resolveRefKeyLocked(group.ScriptID)]; stored != nil {
			script, scriptName = stored.Script, stored.Name
		}
		if len(effectiveAppiumDevices(script, root, group.RuntimeSettings)) > 0 {
			names = append(names, effectiveGroupName(group.Name, scriptName, index, len(groups)))
		}
	}
	return names
}

// validateDeviceGroupProfile refuses a traffic profile that would drive a
// device group's VUser count. A CSV-driven scenario maps every group, so it
// can hold no device group at all.
func validateDeviceGroupProfile(profile *TrafficProfile, shapeID string, deviceGroups []string) error {
	if len(deviceGroups) == 0 {
		return nil
	}
	if strings.TrimSpace(shapeID) == csvDrivenShapeID {
		return fmt.Errorf("group %q has a device list, so a CSV-driven scenario cannot hold it: its schedule drives every group's load, and a device list fixes the group at one VUser per device; remove the group, or its device list", deviceGroups[0])
	}
	if profile == nil {
		return nil
	}
	for _, mapping := range profile.Mappings {
		for _, name := range deviceGroups {
			if normalizeEffectiveGroupName(mapping.GroupName) == normalizeEffectiveGroupName(name) {
				return fmt.Errorf("group %q has a device list, so a traffic profile cannot drive it: the list fixes it at one VUser per device; remove its mapping, or its device list", name)
			}
		}
	}
	return nil
}

// validateDeviceGroups checks what a device list rules out in the rest of its
// test: a goal, a sweep or a traffic profile that would resize the group, and
// one device opened by two groups. A sweep cannot change the load of a group of
// one device either.
func validateDeviceGroups(profile *TrafficProfile, goal *GoalConfig, mode string, groups []TestGroup) error {
	var names []string
	for _, group := range groups {
		if isDeviceGroup(group) {
			names = append(names, group.Name)
		}
	}
	if goal != nil && goal.WorkloadShapeConfig != nil {
		if err := validateDeviceGroupSweep(goal.WorkloadShapeConfig.CapacitySweep, mode, groups); err != nil {
			return err
		}
	}
	if len(names) == 0 {
		return nil
	}
	if err := validateDeviceGroupProfile(profile, "", names); err != nil {
		return err
	}
	// A TPS traffic profile sets the targets of the groups it maps instead,
	// and holds every other group at its size.
	profileTPS := profile != nil && profile.RuntimeTarget == "tps"
	if normalizeScenarioMode(mode) == "goal_oriented" && goal != nil && goal.TargetAverageTPS != nil && !profileTPS {
		if len(names) == len(groups) {
			return fmt.Errorf("a target TPS needs a group whose load can change: every group of this test has a device list, which fixes it at one VUser per device")
		}
		for _, group := range groups {
			if group.Role != GroupRoleObserver && isDeviceGroup(group) {
				return fmt.Errorf("group %q has a device list, so the target TPS cannot change its load: give it the observer role, or remove the device list", group.Name)
			}
		}
	}
	return validateDistinctGroupDevices(groups)
}

// validateDeviceGroupSweep refuses a capacity sweep of groups that keep their
// VUser count: those with a device list, and those of one device, whose stages
// normalizeSingleDeviceEntry leaves out. A sweep whose only level is one VUser
// asks for no more than such a device does.
func validateDeviceGroupSweep(sweep *CapacitySweepConfig, mode string, groups []TestGroup) error {
	if sweep == nil {
		return nil
	}
	oneVUser := !strings.EqualFold(strings.TrimSpace(sweep.Mode), "rate") && len(sweep.Levels) > 0 && math.Round(slices.Max(sweep.Levels)) <= 1
	target := normalizeEffectiveGroupName(sweep.Group)
	listed, single := 0, 0
	for _, group := range groups {
		named := target != "" && target == normalizeEffectiveGroupName(group.Name)
		switch {
		case isDeviceGroup(group):
			if named {
				return fmt.Errorf("group %q has a device list, so a capacity sweep cannot change its load: name another group in the sweep, or remove the device list", group.Name)
			}
			listed++
		case keepsSingleDevice(group, mode) && !oneVUser:
			if named {
				return fmt.Errorf("group %q runs one device, so a capacity sweep cannot change its load: name another group in the sweep", group.Name)
			}
			single++
		}
	}
	switch {
	case len(groups) == 0 || listed+single < len(groups):
		return nil
	case single == 0:
		return fmt.Errorf("a capacity sweep needs a group whose load it can change: every group of this test has a device list, which fixes it at one VUser per device")
	case listed == 0:
		return fmt.Errorf("a capacity sweep needs a group whose load it can change: every group of this test runs one device")
	default:
		return fmt.Errorf("a capacity sweep needs a group whose load it can change: every group of this test has a device list or runs one device")
	}
}

// liveTargetTPSDeviceGroupError refuses a target TPS set while the test runs
// where validateDeviceGroups refuses one before: on a device group, or on
// another group when a load-role device group would get a share of the goal.
func liveTargetTPSDeviceGroupError(test *ManagedTest, groupName string) error {
	profileTPS := test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps"
	for _, group := range test.Groups {
		if !isDeviceGroup(group) {
			continue
		}
		if group.Name == groupName {
			return fmt.Errorf("group %q has a device list, which fixes its load at one VUser per device: it cannot have a target TPS", group.Name)
		}
		if group.Role != GroupRoleObserver && group.RuntimeState != "ended" && !profileTPS {
			return fmt.Errorf("group %q cannot have a target TPS in this run: group %q has the load role and would get a share of the goal, but its device list fixes its load at one VUser per device", groupName, group.Name)
		}
	}
	return nil
}

// groupDevice is one device a group's sessions open by udid. position is its
// place in the group's device list, 0 when the capabilities name it.
type groupDevice struct {
	group    string
	position int
	server   string
	udid     string
}

func (d groupDevice) String() string {
	if d.position == 0 {
		return fmt.Sprintf("group %q", d.group)
	}
	return fmt.Sprintf("device %d of group %q", d.position, d.group)
}

// validateDistinctGroupDevices refuses one udid on one Appium server in two
// groups, unless neither has a device list: such tests run today. The message
// says where the udid is written, never what it is.
func validateDistinctGroupDevices(groups []TestGroup) error {
	var devices []groupDevice
	for _, group := range groups {
		devices = append(devices, groupDevices(group)...)
	}
	return distinctGroupDevices(devices)
}

func distinctGroupDevices(devices []groupDevice) error {
	for index, device := range devices {
		for _, other := range devices[:index] {
			if device.server == other.server && device.udid == other.udid && (device.position > 0 || other.position > 0) {
				return fmt.Errorf("%s and %s are the same device: they have the same udid on the same Appium server, and a device runs one session at a time", other, device)
			}
		}
	}
	return nil
}

func groupDevices(group TestGroup) []groupDevice {
	if group.script == nil || !isAppiumProtocol(group.script.Protocol) {
		return nil
	}
	config := group.script.Config.Appium
	udids := make([]string, len(config.Devices))
	for index, device := range config.Devices {
		udids[index] = device.UDID
	}
	return namedGroupDevices(group.Name, config.ServerURL, udids, config.Capabilities)
}

// namedGroupDevices are the devices a group's sessions open by udid: its
// device list's, udids holding one per entry, or its capabilities' without a
// list.
func namedGroupDevices(group, serverURL string, udids []string, capabilities map[string]any) []groupDevice {
	server := appiumServerKey(serverURL)
	if server == "" {
		return nil
	}
	var devices []groupDevice
	add := func(position int, udid string) {
		// A udid held in the secret store is compared once it is resolved.
		if udid = strings.TrimSpace(udid); !strings.Contains(udid, "{{") && deviceprovider.DeviceTag(udid) != "" {
			devices = append(devices, groupDevice{group: group, position: position, server: server, udid: udid})
		}
	}
	for index, udid := range udids {
		add(index+1, udid)
	}
	if len(udids) == 0 {
		add(0, capabilityUDID(capabilities))
	}
	return devices
}

// capabilityUDID is the udid a script's capabilities name; the keys in
// appium:options replace the ones beside it.
func capabilityUDID(capabilities map[string]any) string {
	options, _ := capabilities["appium:options"].(map[string]any)
	for _, in := range []map[string]any{options, capabilities} {
		for _, key := range []string{"appium:udid", "udid"} {
			if text, _ := in[key].(string); strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

// appiumServerKey is the host and port of an Appium server, which is what a
// udid is unique on; "" when a reference hides them. The user info is cut
// off first: its {{secret.NAME}} references are not a valid URL.
func appiumServerKey(serverURL string) string {
	scheme, rest, found := strings.Cut(strings.TrimSpace(serverURL), "://")
	if !found {
		return ""
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	rest = rest[strings.LastIndex(rest, "@")+1:]
	parsed, err := url.Parse(scheme + "://" + rest)
	if err != nil || parsed.Hostname() == "" || strings.Contains(rest, "{{") {
		return ""
	}
	port := parsed.Port()
	if port == "" {
		port = "80"
		if strings.EqualFold(scheme, "https") {
			port = "443"
		}
	} else if number, err := strconv.Atoi(port); err == nil {
		port = strconv.Itoa(number)
	}
	return net.JoinHostPort(strings.ToLower(strings.TrimSuffix(parsed.Hostname(), ".")), port)
}
