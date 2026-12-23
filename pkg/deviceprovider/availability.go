package deviceprovider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Answers of an availability check for one entry.
const (
	DeviceAvailable = "available"
	// DeviceUnavailable is a definite answer: no such device, or every
	// match is busy or offline. It stops the run.
	DeviceUnavailable = "unavailable"
	// DeviceNotKnown is no answer about this entry; the run goes on.
	DeviceNotKnown = "not_known"
)

// DeviceAvailability is a provider's answer for one entry. Reason never
// holds the entry's udid.
type DeviceAvailability struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// AvailabilityRequest asks one provider account about all the sessions a
// run would open there at once.
type AvailabilityRequest struct {
	// Sessions are the run's sessions, over all its groups on the account,
	// with their references resolved and Device set. The checker reads the
	// platform and version an entry leaves out from the capabilities and
	// options, as Plan does.
	Sessions []SessionRequest
	// BusyWait is how long a busy device may be asked about again; zero
	// asks once.
	BusyWait time.Duration
}

// AvailabilityAnswer is what the provider said.
type AvailabilityAnswer struct {
	// Devices holds one answer per session, in the order asked.
	Devices []DeviceAvailability
	// Refusal, when set, stops the run for the account as a whole: its
	// credentials are wrong, or it may not run this many sessions at once.
	Refusal string
	// Notes are recorded with the run and stop nothing.
	Notes []string
}

// AvailabilityChecker is a provider that can say whether the devices of a
// run are there and free, without opening a session. The device cloud
// adapters have it once bound to a run (Binder); a provider without it
// leaves the availability not checked.
type AvailabilityChecker interface {
	// CheckDevices matches the sessions to distinct devices: two entries for
	// one free device is one of them unavailable. An error means that the
	// provider gave no answer, so the availability was not checked: it is
	// recorded and never stops the run. It holds neither a credential nor a
	// udid.
	CheckDevices(ctx context.Context, request AvailabilityRequest) (AvailabilityAnswer, error)
}

var (
	_ AvailabilityChecker = browserStackSessions{}
	_ AvailabilityChecker = kobitonSessions{}
)

// RepeatedDevices are the sessions that name the udid an earlier one names,
// in their entry or in the script's capabilities: they would open one phone
// twice. Two sessions of scripts without a device list are left alone. All
// the sessions must be on one Appium server, since a udid is unique only
// there, and have their references resolved.
func RepeatedDevices(sessions []SessionRequest) []int {
	var repeated []int
	udids := make([]string, len(sessions))
	for index, session := range sessions {
		listed := session.Device != (DeviceEntry{})
		udid := session.Device.UDID
		if !listed {
			udid, _ = firstWritten(session.Capabilities, "udid").(string)
		}
		if udid = strings.TrimSpace(udid); DeviceTag(udid) == "" {
			continue
		}
		udids[index] = udid
		for earlier, other := range udids[:index] {
			if other == udid && (listed || sessions[earlier].Device != (DeviceEntry{})) {
				repeated = append(repeated, index)
				break
			}
		}
	}
	return repeated
}

func unavailable(reason string) DeviceAvailability {
	return DeviceAvailability{State: DeviceUnavailable, Reason: reason}
}

func notKnown(reason string) DeviceAvailability {
	return DeviceAvailability{State: DeviceNotKnown, Reason: reason}
}

const reasonRepeated = "an earlier device of this run has the same udid"

// refusedAccount is the answer for sessions of an account whose credentials
// the provider does not take.
func refusedAccount(sessions int) AvailabilityAnswer {
	return AvailabilityAnswer{
		Devices: slices.Repeat([]DeviceAvailability{notKnown("not checked")}, sessions),
		Refusal: "the device provider does not accept the account's user name or access key (HTTP 401)",
	}
}

// noAnswer words an API failure for an availability check, which waits for
// no artifact.
func noAnswer(err error) error {
	var status apiNotReady
	switch {
	case errors.As(err, &status):
		return fmt.Errorf("the device provider's API answered HTTP %d", status.status)
	case err == ErrArtifactNotReady:
		return errors.New("the device provider's API answer broke off")
	case errors.Is(err, ErrArtifactNotReady):
		return errors.New(strings.TrimPrefix(err.Error(), ErrArtifactNotReady.Error()+": "))
	}
	return err
}

// wantedDevice is the device a session asks for, as its plan names it.
type wantedDevice struct {
	platform, name, version, udid, group string
	// unclear says why the provider's list cannot answer for it.
	unclear string
}

var plainVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)

// wanted reads what a session asks for from its plan, so a default from the
// capabilities or options counts as it does when the session opens.
func wanted(provider Provider, session SessionRequest) wantedDevice {
	plan, err := provider.Plan(session)
	if err != nil {
		return wantedDevice{unclear: "its session cannot be planned"}
	}
	vendor, _ := plan.Capabilities[browserStackOptionsKey].(map[string]any)
	read := func(names ...string) string {
		value, written := writtenCapability(vendor, names...)
		if !written {
			value = firstWritten(plan.Capabilities, names...)
		}
		if number, isNumber := value.(float64); isNumber {
			return strconv.FormatFloat(number, 'f', -1, 64)
		}
		text, _ := value.(string)
		return strings.TrimSpace(text)
	}
	device := wantedDevice{
		platform: strings.ToLower(read("platformName")), name: read("deviceName", "device"),
		version: read("osVersion", "os_version", "platformVersion"), udid: read("udid"),
		group: strings.ToUpper(read(replacedCapabilities[selectorGroup]...)),
	}
	switch {
	case templated(device.platform + device.name + device.version + device.udid + device.group):
		device.unclear = "it holds a reference that is not resolved"
	case device.udid != "":
	case device.platform == "":
		device.unclear = "the script names no platform (capability platformName)"
	case device.platform != "android" && device.platform != "ios":
		device.unclear = "the provider's list does not cover its platform"
	case device.version != "" && !plainVersion.MatchString(device.version):
		device.unclear = "its OS version is a pattern"
	}
	return device
}

// specificity orders the entries that compete for a device: the one that
// can take the fewest others goes first.
func (w wantedDevice) specificity() int {
	rank := 0
	for _, field := range []string{w.udid, w.name, w.version, w.group} {
		rank *= 2
		if field != "" {
			rank++
		}
	}
	return rank
}

// sameVersion compares two versions over the parts both name: "16" is
// "16.0.1". parts bounds how many count.
func sameVersion(wanted, listed string, parts int) bool {
	a, b := strings.Split(wanted, "."), strings.Split(listed, ".")
	parts = min(parts, len(a), len(b))
	return slices.Equal(a[:parts], b[:parts])
}

// assign gives each entry a device of its own from its candidates, as many
// entries as can have one, the first in order before the later ones; -1 for
// an entry that gets none.
func assign(order []int, candidates [][]int) []int {
	assigned := make([]int, len(candidates))
	for entry := range assigned {
		assigned[entry] = -1
	}
	holder := map[int]int{}
	var place func(entry int, tried map[int]bool) bool
	place = func(entry int, tried map[int]bool) bool {
		for _, device := range candidates[entry] {
			if tried[device] {
				continue
			}
			tried[device] = true
			if other, held := holder[device]; held && !place(other, tried) {
				continue
			}
			holder[device], assigned[entry] = entry, device
			return true
		}
		return false
	}
	for _, entry := range order {
		place(entry, map[int]bool{})
	}
	return assigned
}
