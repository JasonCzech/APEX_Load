package api

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol/appium"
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

// iosWDAPortLaunchWarnings warns about iOS groups on one Appium host that can
// use the same WebDriverAgent port. A generator keeps the ports it gives out
// itself apart, but does not know another generator's, and a port that a
// script writes is used as it is. Where the groups run is only decided at the
// start, so the text is a condition where that matters.
func (tr *TestRunner) iosWDAPortLaunchWarnings(test *ManagedTest) []LaunchConflict {
	if test == nil {
		return nil
	}
	var hosts []string
	byHost := map[string][]wdaPortGroup{}
	for _, group := range test.Groups {
		host := ownIOSHost(group)
		if host == "" {
			continue
		}
		if len(byHost[host]) == 0 {
			hosts = append(hosts, host)
		}
		capabilities := group.script.Config.Appium.Capabilities
		item := wdaPortGroup{group: group, own: deviceprovider.WebDriverAgentURLs(capabilities)}
		item.written = len(item.own) == 0 && deviceprovider.CapabilityWritten(capabilities, deviceprovider.WDALocalPort)
		byHost[host] = append(byHost[host], item)
	}
	var warnings []LaunchConflict
	for _, host := range hosts {
		groups := withWDAPorts(host, byHost[host])
		// Ports APEX gives out clash only between generators, one that a
		// script writes on a single generator too. A session that finds a
		// script's own WebDriverAgent on its port moves by itself.
		written := clashingGroups(groups, func(a, b wdaPortGroup) bool { return a.written || b.written })
		given := clashingGroups(groups, func(a, b wdaPortGroup) bool {
			return !a.written && !b.written && len(a.own)+len(b.own) == 0 && tr.mayRunOnSeveralGenerators(test, []TestGroup{a.group, b.group})
		})
		for index, clash := range append(written, given...) {
			condition := ""
			switch {
			case index >= len(written) && host == loopbackHost:
				// Every computer has its own.
				condition = "different load generators on the same computer"
			case index >= len(written):
				condition = "different load generators"
			case host == loopbackHost && tr.mayRunOnSeveralGenerators(test, clash):
				condition = "the same computer"
			}
			warnings = append(warnings, wdaPortWarning(clash, condition))
		}
	}
	return warnings
}

func wdaPortWarning(groups []TestGroup, condition string) LaunchConflict {
	names := make([]string, len(groups))
	for index, group := range groups {
		names[index] = fmt.Sprintf("%q", group.Name)
	}
	sessions := "Their sessions"
	if condition != "" {
		sessions = "If they run on " + condition + ", their sessions"
	}
	return LaunchConflict{
		Code:       "ios_wda_port_shared",
		Severity:   "warning",
		Source:     "device_observer",
		ResourceID: groups[0].Name,
		Message: fmt.Sprintf("Groups %s open iOS devices on the same Appium host. %s can use the same WebDriverAgent port and end each other. Write an appium:wdaLocalPort in each script, outside %d and %d to %d. A device list uses one port per device from that number on; the ranges must not overlap.",
			strings.Join(names[:len(names)-1], ", ")+" and "+names[len(names)-1], sessions, appium.DefaultWDAPort, appium.FirstWDAPort, appium.LastWDAPort),
	}
}

// wdaPortGroup is an iOS group with the WebDriverAgent ports its sessions can
// use, and whether its script writes them. own are the addresses of a
// WebDriverAgent that the script runs itself.
type wdaPortGroup struct {
	group   TestGroup
	written bool
	own     []string
	ports   map[int]bool
}

// withWDAPorts works out the ports of the groups of one Appium host. A group
// whose port a reference hides is left out: it cannot be compared.
func withWDAPorts(host string, groups []wdaPortGroup) []wdaPortGroup {
	var known []wdaPortGroup
	// defaults counts the sessions that may ask for WebDriverAgent's own port:
	// all but the first get one of the range.
	defaults := 0
	for _, item := range groups {
		config := item.group.script.Config.Appium
		item.ports = map[int]bool{}
		switch {
		case len(item.own) > 0:
			for _, port := range appium.OwnWDAPorts(host, item.own) {
				item.ports[port] = true
			}
			if item.ports[appium.DefaultWDAPort] {
				defaults++
			}
		case item.written:
			ports, ok := deviceprovider.PlannedWDAPorts(config.Capabilities, max(len(config.Devices), 1))
			if !ok {
				continue
			}
			for _, port := range ports {
				item.ports[port] = true
			}
			if item.ports[appium.DefaultWDAPort] {
				defaults++
			}
		case len(config.Devices) == 0:
			item.ports[appium.DefaultWDAPort] = true
			defaults += max(item.group.VUsers, 1)
		}
		known = append(known, item)
	}
	for _, item := range known {
		if !item.written && len(item.own) == 0 && (!item.ports[appium.DefaultWDAPort] || defaults > 1) {
			for port := appium.FirstWDAPort; port <= appium.LastWDAPort; port++ {
				item.ports[port] = true
			}
		}
	}
	return known
}

// clashingGroups are the groups that share a port with another one, together
// with those they share it with, of the pairs that count.
func clashingGroups(groups []wdaPortGroup, counts func(a, b wdaPortGroup) bool) [][]TestGroup {
	var clashes [][]wdaPortGroup
	for _, group := range groups {
		joined, apart := []wdaPortGroup{}, [][]wdaPortGroup{}
		for _, clash := range clashes {
			if slices.ContainsFunc(clash, func(other wdaPortGroup) bool { return sharesWDAPort(group, other) && counts(group, other) }) {
				joined = append(joined, clash...)
			} else {
				apart = append(apart, clash)
			}
		}
		clashes = append(apart, append(joined, group))
	}
	var out [][]TestGroup
	for _, clash := range clashes {
		if len(clash) < 2 {
			continue
		}
		named := make([]TestGroup, len(clash))
		for index, item := range clash {
			named[index] = item.group
		}
		out = append(out, named)
	}
	return out
}

func sharesWDAPort(a, b wdaPortGroup) bool {
	for port := range a.ports {
		if b.ports[port] {
			return true
		}
	}
	return false
}

const loopbackHost = "localhost"

// ownIOSHost is the Appium host on which the group opens iOS sessions through
// a WebDriverAgent port; empty for any other group. Two servers on one host
// share its ports.
func ownIOSHost(group TestGroup) string {
	if group.script == nil || !isAppiumProtocol(group.script.Protocol) {
		return ""
	}
	config := group.script.Config.Appium
	if deviceprovider.IsCloud(config.Provider.Name) || !deviceprovider.AsksForIOS(config.Capabilities) {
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
