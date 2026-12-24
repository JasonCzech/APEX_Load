package deviceprovider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CheckDevices asks BrowserStack which devices it has and how many sessions
// the account may run at once. Its list is of device models and does not
// say whether one is free, so an entry is never answered available.
func (p browserStackSessions) CheckDevices(ctx context.Context, request AvailabilityRequest) (AvailabilityAnswer, error) {
	answer := AvailabilityAnswer{Devices: make([]DeviceAvailability, len(request.Sessions))}
	var account struct {
		Allowed     *int `json:"parallel_sessions_max_allowed"`
		TeamAllowed *int `json:"team_parallel_sessions_max_allowed"`
		Running     *int `json:"parallel_sessions_running"`
	}
	accountErr := p.client.getJSON(ctx, "/app-automate/plan.json", &account)
	if errors.Is(accountErr, errUnauthorized) {
		return refusedAccount(len(request.Sessions)), nil
	}
	limit := 0
	for _, allowed := range []*int{account.Allowed, account.TeamAllowed} {
		if accountErr == nil && allowed != nil && *allowed > 0 && (limit == 0 || *allowed < limit) {
			limit = *allowed
		}
	}
	switch asked := len(request.Sessions); {
	case accountErr != nil:
		answer.Notes = append(answer.Notes, "the account's limit of parallel sessions was not checked: "+noAnswer(accountErr).Error())
	case limit == 0:
		answer.Notes = append(answer.Notes, "the account's limit of parallel sessions is not known")
	case asked > limit:
		answer.Refusal = fmt.Sprintf("the device lists open %d sessions at once, more than the %d the browserstack account may run", asked, limit)
	case account.Running != nil && *account.Running > 0 && asked+*account.Running > limit:
		answer.Notes = append(answer.Notes, fmt.Sprintf("the browserstack account already runs %d of its %d parallel sessions, so sessions of this run may queue", *account.Running, limit))
	}

	devices, err := p.devices(ctx)
	switch {
	case errors.Is(err, errUnauthorized):
		return refusedAccount(len(request.Sessions)), nil
	case err != nil && accountErr != nil:
		return AvailabilityAnswer{}, noAnswer(err)
	}
	for index, session := range request.Sessions {
		if err != nil {
			answer.Devices[index] = notKnown("not checked: " + noAnswer(err).Error())
			continue
		}
		answer.Devices[index] = browserStackHas(devices, wanted(p, session))
	}
	return answer, nil
}

// browserStackDevice is the part of a devices.json entry the check reads.
type browserStackDevice struct {
	OS        string `json:"os"`
	OSVersion string `json:"os_version"`
	Device    string `json:"device"`
}

func (p browserStackSessions) devices(ctx context.Context) ([]browserStackDevice, error) {
	var devices []browserStackDevice
	if err := p.client.getJSON(ctx, "/app-automate/devices.json", &devices); err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(devices, func(device browserStackDevice) bool { return device.Device != "" && device.OS != "" }) {
		return nil, errors.New("the device provider's API lists no device")
	}
	return devices, nil
}

// browserStackHas looks an entry up in BrowserStack's list. deviceName is
// documented as a name or a regular expression, and only the major OS
// version counts, so a name that is not listed whole is missing only when
// it can be no expression either.
func browserStackHas(devices []browserStackDevice, want wantedDevice) DeviceAvailability {
	if want.unclear != "" {
		return notKnown(want.unclear)
	}
	name, partly, incomplete := strings.ToLower(want.name), false, false
	for _, device := range devices {
		listed, version := strings.ToLower(strings.TrimSpace(device.Device)), strings.TrimSpace(device.OSVersion)
		noVersion := want.version != "" && !plainVersion.MatchString(version)
		if device.OS != "" && !strings.EqualFold(device.OS, want.platform) || want.version != "" && !noVersion && !sameVersion(want.version, version, 1) {
			continue
		}
		if device.OS == "" || noVersion || name != "" && listed == "" {
			incomplete = incomplete || listed == "" || strings.Contains(listed, name)
			continue
		}
		if name == "" || name == listed {
			return notKnown("browserstack has the device, but does not say whether it is free")
		}
		partly = partly || strings.Contains(listed, name)
	}
	switch {
	case incomplete:
		return notKnown("browserstack lists a device that may match without its name, platform or OS version")
	case partly:
		return notKnown("its name is only part of a name browserstack lists")
	case strings.ContainsAny(name, `.*+?[](){}|^$\`):
		return notKnown("its name may be a pattern")
	}
	return unavailable("browserstack has no such device with this platform and OS version")
}

// kobitonBusyPoll is how long after an answer a busy device is asked about
// again.
var kobitonBusyPoll = 3 * time.Second

const noteLastAnswer = "a busy device was asked about again without an answer, so the provider's last one counts: "

// CheckDevices matches the entries to the devices the account can see. A
// device is free when it is online and not booked. When the provider stops
// answering while a busy device is asked about again, its last answer counts.
func (p kobitonSessions) CheckDevices(ctx context.Context, request AvailabilityRequest) (AvailabilityAnswer, error) {
	want := make([]wantedDevice, len(request.Sessions))
	for index, session := range request.Sessions {
		want[index] = wanted(p, session)
	}
	repeated := RepeatedDevices(request.Sessions)
	until := time.Now().Add(request.BusyWait)
	var answer AvailabilityAnswer
	for first := true; ; first = false {
		again := !first
		devices, err := p.devices(ctx)
		switch {
		case errors.Is(err, errUnauthorized):
			return refusedAccount(len(want)), nil
		case err == nil:
			answer.Devices, again = matchKobiton(want, repeated, devices)
		}
		if !again || ctx.Err() != nil || time.Until(until) < kobitonBusyPoll {
			switch {
			case err == nil:
			case first || errors.Is(ctx.Err(), context.Canceled):
				return AvailabilityAnswer{}, noAnswer(err)
			default:
				answer.Notes = append(answer.Notes, noteLastAnswer+noAnswer(err).Error())
			}
			return answer, nil
		}
		timer := time.NewTimer(kobitonBusyPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.Canceled) {
				return AvailabilityAnswer{}, ctx.Err()
			}
			answer.Notes = append(answer.Notes, noteLastAnswer+"no time was left")
			return answer, nil
		case <-timer.C:
		}
	}
}

// kobitonDevice is the part of a GET devices entry the check reads. Its
// deviceName and udid are compared with the script's and never kept.
type kobitonDevice struct {
	ID              any    `json:"id"`
	UDID            string `json:"udid"`
	DeviceName      string `json:"deviceName"`
	PlatformName    string `json:"platformName"`
	PlatformVersion any    `json:"platformVersion"`
	IsOnline        *bool  `json:"isOnline"`
	IsBooked        *bool  `json:"isBooked"`
	// private and cloud are the lists it is in. A favorite is in a third
	// one as well, or only there.
	private, cloud bool
}

func (p kobitonSessions) devices(ctx context.Context) ([]kobitonDevice, error) {
	var lists struct {
		Private  *[]kobitonDevice `json:"privateDevices"`
		Favorite []kobitonDevice  `json:"favoriteDevices"`
		Cloud    *[]kobitonDevice `json:"cloudDevices"`
	}
	if err := p.client.getJSON(ctx, "/devices", &lists); err != nil {
		return nil, err
	}
	if lists.Private == nil || lists.Cloud == nil {
		return nil, errors.New("the device provider's API answer is not the documented JSON")
	}
	var devices []kobitonDevice
	known := map[string]int{}
	add := func(listed []kobitonDevice, private, cloud bool) {
		for _, device := range listed {
			key := sessionID(device.ID)
			if key == "" {
				key = "udid " + device.UDID
			}
			at, seen := known[key]
			if !seen || key == "udid " {
				at = len(devices)
				known[key] = at
				devices = append(devices, device)
			}
			merged := &devices[at]
			merged.private, merged.cloud = merged.private || private, merged.cloud || cloud
			merged.UDID = cmp.Or(merged.UDID, device.UDID)
		}
	}
	add(*lists.Private, true, false)
	add(*lists.Cloud, false, true)
	add(lists.Favorite, false, false)
	if len(devices) > 0 && !slices.ContainsFunc(devices, func(device kobitonDevice) bool { return device.DeviceName != "" && device.PlatformName != "" }) {
		return nil, errors.New("the device provider's API answer is not the documented JSON")
	}
	return devices, nil
}

// fits reports whether the device can be the wanted one; sure is false when
// it only can because the list leaves its name, platform or OS version out.
func (d kobitonDevice) fits(want wantedDevice) (fits, sure bool) {
	noPlatform := want.platform != "" && d.PlatformName == ""
	if want.platform != "" && !noPlatform && !strings.EqualFold(d.PlatformName, want.platform) {
		return false, true
	}
	if want.udid != "" {
		return strings.EqualFold(strings.TrimSpace(d.UDID), want.udid), true
	}
	var version string
	switch typed := d.PlatformVersion.(type) {
	case string:
		version = typed
	case float64:
		version = strconv.FormatFloat(typed, 'f', -1, 64)
	}
	version = strings.TrimSpace(version)
	noVersion := want.version != "" && !plainVersion.MatchString(version)
	name := strings.ToLower(strings.TrimSpace(d.DeviceName))
	noName := want.name != "" && name == ""
	switch {
	case want.version != "" && !noVersion && !sameVersion(want.version, version, math.MaxInt),
		want.group == "ORGANIZATION" && d.cloud && !d.private,
		want.group == "KOBITON" && d.private && !d.cloud,
		want.name != "" && !noName && !wildcardMatch(strings.ToLower(want.name), name):
		return false, true
	}
	return true, !noPlatform && !noVersion && !noName
}

// wildcardMatch matches a deviceName as Kobiton documents it: "*" stands
// for any text.
func wildcardMatch(pattern, text string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == text
	}
	last := len(parts) - 1
	rest, ok := strings.CutPrefix(text, parts[0])
	if !ok {
		return false
	}
	for _, part := range parts[1:last] {
		if _, rest, ok = strings.Cut(rest, part); !ok {
			return false
		}
	}
	return strings.HasSuffix(rest, parts[last])
}

// free reports an online device nobody booked; said is false when the
// answer left one of the two out.
func (d kobitonDevice) free() (free, said bool) {
	online, booked := d.IsOnline, d.IsBooked
	if online != nil && !*online || booked != nil && *booked {
		return false, true
	}
	return true, online != nil && booked != nil
}

// matchKobiton answers for each entry; again reports that nothing but busy
// devices is in the way, so asking again can help.
func matchKobiton(want []wantedDevice, repeated []int, devices []kobitonDevice) (answers []DeviceAvailability, again bool) {
	answers = make([]DeviceAvailability, len(want))
	// Free devices come first, then those whose state was not said.
	slices.SortStableFunc(devices, func(a, b kobitonDevice) int {
		rank := func(d kobitonDevice) int {
			free, said := d.free()
			if free && said {
				return 0
			} else if free {
				return 1
			}
			return 2
		}
		return rank(a) - rank(b)
	})
	allListed := !slices.ContainsFunc(devices, func(device kobitonDevice) bool { return strings.TrimSpace(device.UDID) == "" })
	existing, free := make([][]int, len(want)), make([][]int, len(want))
	var order []int
	definite := false
	for entry, device := range want {
		if slices.Contains(repeated, entry) {
			answers[entry], definite = unavailable(reasonRepeated), true
			continue
		}
		if device.unclear != "" {
			answers[entry] = notKnown(device.unclear)
			continue
		}
		// The devices that surely match come before those that only may.
		for _, wantSure := range []bool{true, false} {
			for at, listed := range devices {
				if fits, sure := listed.fits(device); !fits || sure != wantSure {
					continue
				}
				existing[entry] = append(existing[entry], at)
				if isFree, _ := listed.free(); isFree {
					free[entry] = append(free[entry], at)
				}
			}
		}
		switch {
		case len(existing[entry]) > 0:
			order = append(order, entry)
		case device.udid != "" && !allListed:
			answers[entry] = notKnown("kobiton lists devices without their udid")
		default:
			answers[entry], definite = unavailable("the kobiton account has no such device"), true
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return want[b].specificity() - want[a].specificity() })

	// Entries that outnumber their devices would do so with all of them free.
	assigned := assign(order, existing)
	order = slices.DeleteFunc(order, func(entry int) bool {
		if assigned[entry] >= 0 {
			return false
		}
		answers[entry], definite = unavailable("other devices of this run already need every device that matches"), true
		return true
	})
	busy := false
	assigned = assign(order, free)
	for _, entry := range order {
		switch device := assigned[entry]; {
		case device < 0 && len(free[entry]) == 0:
			answers[entry], busy = unavailable("every device that matches is busy or offline"), true
		case device < 0:
			answers[entry], busy = unavailable("other devices of this run need every free device that matches"), true
		default:
			answers[entry] = DeviceAvailability{State: DeviceAvailable}
			if _, sure := devices[device].fits(want[entry]); !sure {
				answers[entry] = notKnown("kobiton lists a device that may match without its name, platform or OS version")
			} else if _, said := devices[device].free(); !said {
				answers[entry] = notKnown("kobiton does not say whether the device is free")
			}
		}
	}
	return answers, busy && !definite
}
