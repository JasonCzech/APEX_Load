package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// Before anything is staged the controller asks the device clouds whether
// the devices the run's device groups name are there and free. Only a
// definite no stops the run: anything else is recorded with the group
// (TestGroup.DeviceAvailability), and the sessions find out.

const (
	deviceAvailabilityTimeout = 60 * time.Second
	// deviceAvailabilityBusyWait is how long a busy device is asked about
	// again: the run's shakeout may have just released it.
	deviceAvailabilityBusyWait = 20 * time.Second
	// preparedDeviceAvailabilityTimeout bounds the second check of a prepared
	// run, whose start waits for it.
	preparedDeviceAvailabilityTimeout = 20 * time.Second
)

// deviceAvailabilityNotChecked is the state of a group whose provider was
// not asked, or gave no answer.
const deviceAvailabilityNotChecked = "not_checked"

// GroupDeviceAvailability is what the run was told about a device group's
// devices before it opened them.
type GroupDeviceAvailability struct {
	// State is "available" when every device is, "unavailable" when one is
	// not, "not_known" when the provider could not tell about one, and
	// "not_checked" when it was not asked or did not answer.
	State string `json:"state"`
	// Reason says why the devices were not checked, or what the provider
	// refused the account.
	Reason    string    `json:"reason,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
	// Devices holds the answer per entry of the device list, in its order.
	Devices []deviceprovider.DeviceAvailability `json:"devices,omitempty"`
	// Notes are what else the provider said, such as sessions that may queue.
	Notes []string `json:"notes,omitempty"`
}

func cloneGroupDeviceAvailability(availability *GroupDeviceAvailability) *GroupDeviceAvailability {
	if availability == nil {
		return nil
	}
	cloned := *availability
	cloned.Devices, cloned.Notes = slices.Clone(availability.Devices), slices.Clone(availability.Notes)
	return &cloned
}

// deviceAvailabilityError is a definite answer that the run cannot have its
// devices.
type deviceAvailabilityError struct{ message string }

func (e deviceAvailabilityError) Error() string { return "device availability: " + e.message }

// deviceAvailabilityJob is one Appium group, taken while the runner's lock
// was held.
type deviceAvailabilityJob struct {
	index    int
	group    string
	script   *dsl.Script
	resolver engine.SecretResolver
}

// deviceAvailabilitySessions are the sessions of one device group, with
// their secrets resolved.
type deviceAvailabilitySessions struct {
	job      deviceAvailabilityJob
	provider string
	policy   []string
	sessions []deviceprovider.SessionRequest
	account  string
	// apart is how many other devices of the run the account is asked about
	// in another request.
	apart   int
	answer  *GroupDeviceAvailability
	refusal string
}

// bindDeviceAvailabilityChecker returns the provider's checker for a session
// request, nil when it has none (tests put a fake in its place).
var bindDeviceAvailabilityChecker = func(name string, request deviceprovider.SessionRequest, policyHosts []string) (deviceprovider.AvailabilityChecker, error) {
	provider, err := deviceprovider.Lookup(name)
	if err != nil {
		return nil, err
	}
	binder, ok := provider.(deviceprovider.Binder)
	if !ok {
		return nil, nil
	}
	// Plan refuses a server URL that is not the cloud's own hub, whose user
	// info must not be sent to the cloud.
	if _, err := provider.Plan(request); err != nil {
		return nil, err
	}
	if provider, err = binder.Bind(request, policyHosts); err != nil {
		return nil, err
	}
	checker, _ := provider.(deviceprovider.AvailabilityChecker)
	return checker, nil
}

// checkRunDevices asks about the devices of the run's device groups and
// records the answers. Its error is a definite no (deviceAvailabilityError),
// the end of ctx, or a record that could not be kept.
func (tr *TestRunner) checkRunDevices(ctx context.Context, test *ManagedTest) error {
	return tr.checkDeviceAvailability(ctx, test, deviceAvailabilityTimeout, deviceAvailabilityBusyWait)
}

// recheckPreparedDevices is checkRunDevices again for a prepared run that
// starts now: it may have waited for hours since the first one.
func (tr *TestRunner) recheckPreparedDevices(ctx context.Context, test *ManagedTest) error {
	if test.preparationID == "" {
		return nil
	}
	return tr.checkDeviceAvailability(ctx, test, preparedDeviceAvailabilityTimeout, 0)
}

func (tr *TestRunner) checkDeviceAvailability(ctx context.Context, test *ManagedTest, timeout, busyWait time.Duration) error {
	jobs := tr.deviceAvailabilityJobs(test)
	if len(jobs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var groups []*deviceAvailabilitySessions
	var devices []groupDevice
	for _, job := range jobs {
		config := engine.ProtocolConfig(job.script, job.resolver)
		request := deviceprovider.RequestFromConfig(config)
		selectors := deviceprovider.DevicesFromConfig(config)
		devices = append(devices, resolvedGroupDevices(job.group, request, selectors)...)
		if len(selectors) == 0 {
			continue
		}
		group := &deviceAvailabilitySessions{job: job, provider: protocol.ConfigString(config, "appium_provider"), policy: protocol.TargetPolicyHosts(config)}
		for index, selector := range selectors {
			session := request
			session.Device = deviceprovider.DeviceEntry{DeviceSelector: selector, Index: index + 1, Count: len(selectors)}
			group.sessions = append(group.sessions, session)
		}
		groups = append(groups, group)
	}
	// Two references to the secret store may hold one udid, which only the
	// resolved values show.
	if err := distinctGroupDevices(devices); err != nil {
		return deviceAvailabilityError{err.Error()}
	}

	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var accounts sync.WaitGroup
	for _, account := range deviceAvailabilityAccounts(groups) {
		accounts.Add(1)
		go func() {
			defer accounts.Done()
			askDeviceProvider(checkCtx, account, busyWait)
		}()
	}
	accounts.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tr.keepDeviceAvailability(test, groups); err != nil {
		return fmt.Errorf("keep the answer about the devices: %w", err)
	}
	return deviceAvailabilityFailure(groups)
}

// deviceAvailabilityJobs lists the run's Appium groups; none when no group
// has a device list. The others' udids still count: one of them may be a
// listed device.
func (tr *TestRunner) deviceAvailabilityJobs(test *ManagedTest) []deviceAvailabilityJob {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if !slices.ContainsFunc(test.Groups, isDeviceGroup) {
		return nil
	}
	var jobs []deviceAvailabilityJob
	for index, group := range test.Groups {
		if group.script == nil || !isAppiumProtocol(group.script.Protocol) {
			continue
		}
		project := cmp.Or(strings.TrimSpace(group.script.ProjectID), test.ProjectID)
		jobs = append(jobs, deviceAvailabilityJob{index: index, group: group.Name, script: group.script,
			resolver: overlayRuntimeSecretResolver(cloneRuntimeSecretValues(group.runtimeSecretValues), tr.secretResolverForRunGroup(test, index, project))})
	}
	return jobs
}

// resolvedGroupDevices is groupDevices once the references are resolved.
func resolvedGroupDevices(group string, request deviceprovider.SessionRequest, selectors []deviceprovider.DeviceSelector) []groupDevice {
	udids := make([]string, len(selectors))
	for index, selector := range selectors {
		udids[index] = selector.UDID
	}
	return namedGroupDevices(group, request.ServerURL, udids, request.Capabilities)
}

// deviceAvailabilityAccounts puts the groups together that one provider
// account serves, since their sessions compete for its devices. An access
// key can be renewed, so the account is its user name, and a cloud may have
// several hub names for one account. A script that may not
// reach the provider's API is not asked for through one that may: groups with
// another target policy are asked about apart, and their answers say so.
func deviceAvailabilityAccounts(groups []*deviceAvailabilitySessions) [][]*deviceAvailabilitySessions {
	var accounts [][]*deviceAvailabilitySessions
	at := map[string]int{}
	for _, group := range groups {
		server, user := group.sessions[0].ServerURL, ""
		if parsed, err := url.Parse(strings.TrimSpace(server)); err == nil {
			user = parsed.User.Username()
		}
		host := ""
		if !deviceprovider.IsCloud(group.provider) {
			host = appiumServerKey(server)
		}
		group.account = strings.Join([]string{strings.ToLower(strings.TrimSpace(group.provider)), host, user}, "\x00")
		key := strings.Join(append([]string{group.account}, group.policy...), "\x00")
		index, known := at[key]
		if !known {
			index = len(accounts)
			at[key] = index
			accounts = append(accounts, nil)
		}
		accounts[index] = append(accounts[index], group)
	}
	for _, group := range groups {
		for _, other := range groups {
			if other.account == group.account && !slices.Equal(other.policy, group.policy) {
				group.apart += len(other.sessions)
			}
		}
	}
	return accounts
}

// askDeviceProvider gives every group of one account its answer.
func askDeviceProvider(ctx context.Context, groups []*deviceAvailabilitySessions, busyWait time.Duration) {
	provider := groups[0].provider
	withoutUDIDs := sessionUDIDMask(groups)
	notChecked := func(reason string) {
		for _, group := range groups {
			group.answer = &GroupDeviceAvailability{State: deviceAvailabilityNotChecked, Reason: withoutUDIDs(reason), CheckedAt: time.Now().UTC()}
			group.refusal = ""
		}
	}
	defer func() {
		// It runs in a goroutine of its own, where a panic ends the process.
		if recovered := recover(); recovered != nil {
			slog.Error("device availability check panicked", "provider", provider)
			notChecked("the check failed unexpectedly")
		}
	}()
	checker, err := bindDeviceAvailabilityChecker(provider, groups[0].sessions[0], groups[0].policy)
	if err != nil {
		notChecked(err.Error())
		return
	}
	if checker == nil {
		notChecked(cmp.Or(strings.ToLower(strings.TrimSpace(provider)), deviceprovider.Generic) + " provider")
		return
	}
	var sessions []deviceprovider.SessionRequest
	for _, group := range groups {
		sessions = append(sessions, group.sessions...)
	}
	answer, err := checker.CheckDevices(ctx, deviceprovider.AvailabilityRequest{Sessions: sessions, BusyWait: busyWait})
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		notChecked("the provider took too long to answer")
		return
	case err != nil:
		notChecked(err.Error())
		return
	case len(answer.Devices) != len(sessions):
		notChecked("the provider's answer does not cover every device")
		return
	}
	at := 0
	for _, group := range groups {
		group.answered(answer.Devices[at:at+len(group.sessions)], answer.Refusal, answer.Notes, withoutUDIDs)
		at += len(group.sessions)
	}
}

func (g *deviceAvailabilitySessions) answered(devices []deviceprovider.DeviceAvailability, refusal string, notes []string, withoutUDIDs func(string) string) {
	state := deviceprovider.DeviceAvailable
	g.answer = &GroupDeviceAvailability{CheckedAt: time.Now().UTC(), Reason: withoutUDIDs(refusal)}
	for _, device := range devices {
		if device.State != deviceprovider.DeviceAvailable && device.State != deviceprovider.DeviceUnavailable {
			device.State = deviceprovider.DeviceNotKnown
		}
		device.Reason = withoutUDIDs(device.Reason)
		g.answer.Devices = append(g.answer.Devices, device)
		if device.State == deviceprovider.DeviceUnavailable || state == deviceprovider.DeviceAvailable {
			state = device.State
		}
	}
	for _, note := range notes {
		g.answer.Notes = append(g.answer.Notes, withoutUDIDs(note))
	}
	if g.apart > 0 {
		g.answer.Notes = append(g.answer.Notes, fmt.Sprintf("the account was asked about %d other device%s of this run separately, because their scripts have another target policy: all together may be more than it has free", g.apart, pluralSuffix(g.apart)))
	}
	if g.refusal = g.answer.Reason; g.refusal != "" {
		state = deviceprovider.DeviceUnavailable
	}
	g.answer.State = state
}

// sessionUDIDMask takes the udids of the groups' sessions out of a provider's
// text, whatever the adapter promises: the text is stored and shown. One
// answer serves every group of the account, so it may name another's device.
func sessionUDIDMask(groups []*deviceAvailabilitySessions) func(string) string {
	var udids []string
	for _, group := range groups {
		for _, session := range group.sessions {
			for _, udid := range []string{session.Device.UDID, capabilityUDID(session.Capabilities)} {
				if udid = strings.TrimSpace(udid); deviceprovider.DeviceTag(udid) != "" && !strings.Contains(udid, "{{") {
					udids = append(udids, udid)
				}
			}
		}
	}
	// A udid may be the start of another one.
	slices.SortFunc(udids, func(a, b string) int { return len(b) - len(a) })
	return func(text string) string {
		for _, udid := range udids {
			text = replaceFold(text, udid, deviceprovider.MaskDeviceText(udid))
		}
		return text
	}
}

// replaceFold is strings.ReplaceAll without regard to ASCII letter case.
func replaceFold(text, old, replacement string) string {
	var out strings.Builder
	for at := 0; at < len(text); {
		if at+len(old) <= len(text) && strings.EqualFold(text[at:at+len(old)], old) {
			out.WriteString(replacement)
			at += len(old)
			continue
		}
		out.WriteByte(text[at])
		at++
	}
	return out.String()
}

// deviceAvailabilityFailure is the definite answers that stop the run, each
// device by its place in its group's list; nil when there is none.
func deviceAvailabilityFailure(groups []*deviceAvailabilitySessions) error {
	var problems []string
	for _, group := range groups {
		if group.refusal != "" {
			problems = append(problems, fmt.Sprintf("group %q: %s", group.job.group, group.refusal))
			continue
		}
		for index, device := range group.answer.Devices {
			if device.State == deviceprovider.DeviceUnavailable {
				problems = append(problems, fmt.Sprintf("group %q, device %d: %s", group.job.group, index+1, cmp.Or(device.Reason, "not available")))
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return deviceAvailabilityError{strings.Join(problems, "; ")}
}

// keepDeviceAvailability records the answers on the groups and saves the run.
func (tr *TestRunner) keepDeviceAvailability(test *ManagedTest, groups []*deviceAvailabilitySessions) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if isTerminalTestStatus(test.Status) {
		return errors.New("the run ended while its devices were checked")
	}
	for _, group := range groups {
		if group.job.index >= len(test.Groups) || test.Groups[group.job.index].Name != group.job.group {
			return errors.New("the run's groups changed while its devices were checked")
		}
	}
	for _, group := range groups {
		test.Groups[group.job.index].DeviceAvailability = group.answer
	}
	return tr.saveManagedTestRecord(test)
}

// deviceAvailabilityNotes says what the check of the groups' devices could
// not tell, for the reader of a report.
func deviceAvailabilityNotes(groups []TestGroup) []string {
	var notes []string
	for _, group := range groups {
		availability := group.DeviceAvailability
		if availability == nil {
			continue
		}
		if availability.State == deviceAvailabilityNotChecked {
			notes = append(notes, fmt.Sprintf("%s: the availability of its devices was not checked (%s).", group.Name, availability.Reason))
			continue
		}
		var reasons []string
		positions := map[string][]string{}
		for index, device := range availability.Devices {
			if device.State != deviceprovider.DeviceNotKnown {
				continue
			}
			if positions[device.Reason] == nil {
				reasons = append(reasons, device.Reason)
			}
			positions[device.Reason] = append(positions[device.Reason], fmt.Sprint(index+1))
		}
		for _, reason := range reasons {
			listed, verb := positions[reason], "was"
			if len(listed) > 1 {
				verb = "were"
			}
			notes = append(notes, fmt.Sprintf("%s: it is not known whether device%s %s %s free before the run (%s).", group.Name, pluralSuffix(len(listed)), strings.Join(listed, ", "), verb, cmp.Or(reason, "the provider did not say")))
		}
		for _, note := range availability.Notes {
			notes = append(notes, fmt.Sprintf("%s: %s.", group.Name, note))
		}
	}
	return notes
}
