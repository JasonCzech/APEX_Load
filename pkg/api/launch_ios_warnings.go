package api

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// iosScriptLaunchWarnings are the script warnings of each iOS group for the
// script it runs, with the run's and the group's overrides in it. The check
// of the stored script does not see those.
func iosScriptLaunchWarnings(test *ManagedTest) []LaunchConflict {
	if test == nil {
		return nil
	}
	var warnings []LaunchConflict
	for _, group := range test.Groups {
		for _, text := range dsl.AppiumIOSWarnings(group.script) {
			warnings = append(warnings, LaunchConflict{
				Code:       "ios_device_script",
				Severity:   "warning",
				Source:     "device_observer",
				ResourceID: group.Name,
				Message:    fmt.Sprintf("Group %q: %s", group.Name, text),
			})
		}
	}
	return warnings
}

// iosWDAPortLaunchWarnings warns about iOS groups on one Appium host that may
// run on different generators and write no WebDriverAgent port. A generator
// keeps the ports of its own sessions apart, but does not know another's.
// Where the groups run is only decided at the start, so the text is a
// condition.
func (tr *TestRunner) iosWDAPortLaunchWarnings(test *ManagedTest) []LaunchConflict {
	if test == nil {
		return nil
	}
	var hosts []string
	byHost := map[string][]TestGroup{}
	for _, group := range test.Groups {
		host := sharedWDAPortHost(group)
		if host == "" {
			continue
		}
		if len(byHost[host]) == 0 {
			hosts = append(hosts, host)
		}
		byHost[host] = append(byHost[host], group)
	}
	var warnings []LaunchConflict
	for _, host := range hosts {
		groups := byHost[host]
		if len(groups) < 2 || !tr.mayRunOnSeveralGenerators(test, groups) {
			continue
		}
		names := make([]string, len(groups))
		for index, group := range groups {
			names[index] = fmt.Sprintf("%q", group.Name)
		}
		where := "different load generators"
		if host == loopbackHost {
			// Every computer has its own.
			where = "different load generators on the same computer"
		}
		warnings = append(warnings, LaunchConflict{
			Code:       "ios_wda_port_shared",
			Severity:   "warning",
			Source:     "device_observer",
			ResourceID: groups[0].Name,
			Message: fmt.Sprintf("Groups %s open iOS devices on the same Appium host. If they run on %s, their sessions can use the same WebDriverAgent port and end each other. Write a different appium:wdaLocalPort in each script.",
				strings.Join(names[:len(names)-1], ", ")+" and "+names[len(names)-1], where),
		})
	}
	return warnings
}

const loopbackHost = "localhost"

// sharedWDAPortHost is the Appium host on which the group's iOS sessions get
// a WebDriverAgent port that the script does not write; empty for any other
// group. Two servers on one host share its ports.
func sharedWDAPortHost(group TestGroup) string {
	if group.script == nil || !isAppiumProtocol(group.script.Protocol) {
		return ""
	}
	config := group.script.Config.Appium
	if deviceprovider.IsCloud(config.Provider.Name) || !deviceprovider.AsksForIOS(config.Capabilities) ||
		deviceprovider.CapabilityWritten(config.Capabilities, "wdaLocalPort") || deviceprovider.CapabilityWritten(config.Capabilities, "webDriverAgentUrl") {
		return ""
	}
	host, _, err := net.SplitHostPort(appiumServerKey(config.ServerURL))
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(host); host == loopbackHost || strings.HasSuffix(host, "."+loopbackHost) || ip != nil && ip.IsLoopback() {
		return loopbackHost
	}
	return host
}

// mayRunOnSeveralGenerators reports whether the groups' assignments leave
// more than one generator to them. A run on the controller itself has one.
func (tr *TestRunner) mayRunOnSeveralGenerators(test *ManagedTest, groups []TestGroup) bool {
	backend, distributed := tr.resolveBackend(test).(*distributedExecutionBackend)
	if !distributed {
		return false
	}
	specs := map[string]generatorTargetSpec{}
	for _, spec := range tr.enrichGeneratorTargetSpecsWithLabels(backend.configuredTargetSpecs()) {
		specs[spec.Address] = spec
	}
	var possible []string
	for _, group := range groups {
		// A run whose targets are not usable is refused elsewhere.
		targets, _ := backend.allowedTargetsForTest(test)
		if assignment := group.Assignment; assignment != nil {
			switch assignment.Mode {
			case generatorAssignmentModeSpecificHosts:
				targets = orderedUniqueTargets(assignment.SelectedTargets)
			case generatorAssignmentModeAuto:
				targets = backend.configuredTargets()
			}
		}
		labels := effectiveGroupRequiredLabels(group, test.Assignment)
		for _, target := range targets {
			if spec, configured := specs[target]; configured && targetMatchesRequiredLabels(spec, labels) && !slices.Contains(possible, target) {
				possible = append(possible, target)
			}
		}
	}
	return len(possible) > 1
}
