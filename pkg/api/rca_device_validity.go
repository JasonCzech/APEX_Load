package api

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// maxDeviceFaults bounds the times one VUser lost a device that are told
// apart; later ones lengthen the last.
const maxDeviceFaults = 64

// maxRefusingHubs bounds the hubs with a series of the sessions they did not
// open.
const maxRefusingHubs = 20

// deviceSessionFailure reports whether a row is the engine's own for a device
// session that did not open (engine.recordDeviceSessionInitFailure). A script may
// name an action the same, in its init block too, so the name alone does not say:
// the engine's row has no time and nothing of a step.
func deviceSessionFailure(tx *TransactionEvent) bool {
	return !tx.Success && tx.Phase == "init" && tx.ActionName == metricSLADeviceSessionAction && deviceObserverRow(tx) &&
		tx.DurationMs == 0 && tx.ProtocolEvidence[deviceStepEvidenceKey] == nil
}

// deviceOpenTook is how the engine ends the message of a session that did not open.
var deviceOpenTook = regexp.MustCompile(`\(after (\d{1,9}) (ms|s)\)$`)

// deviceSessionFailedAt is when a session failed to open. Its row starts when it was
// asked for, which a device cloud's queue may put minutes earlier.
func deviceSessionFailedAt(tx *TransactionEvent) time.Time {
	took := deviceOpenTook.FindStringSubmatch(strings.TrimSpace(tx.ErrorMessage))
	if took == nil {
		return tx.Timestamp
	}
	n, _ := strconv.ParseInt(took[1], 10, 64)
	unit := time.Millisecond
	if took[2] == "s" {
		unit = time.Second
	}
	return tx.Timestamp.Add(time.Duration(n) * unit)
}

// failedIn is the window a session failed to open in; one that failed after the
// last counts in that it was asked for in.
func (c *deviceCollector) failedIn(tx *TransactionEvent) int {
	row := *tx
	row.Timestamp = deviceSessionFailedAt(tx)
	if window := c.rows.index(&row); window >= 0 {
		return window
	}
	return c.rows.index(tx)
}

func deviceObserverRow(tx *TransactionEvent) bool {
	return strings.EqualFold(strings.TrimSpace(tx.DependencyType), "appium")
}

// deviceValidityCollector reads, from a run's rows, which device sessions never
// opened and which VUsers were for a time without their device. It counts sessions,
// not VUser IDs: an ID is used again as soon as its VUser ends, or got no device.
type deviceValidityCollector struct {
	sessions *archiveDeviceSessionAccumulator
	trails   map[timeAnatomyIdentity]*deviceTrail
	// refused are the sessions that did not open, and refusals how many.
	refused  []rca.DeviceFault
	refusals int
	// more are the sessions opened by VUsers past the bound on trails.
	more    int
	samples protocol.DeviceSummary
}

// deviceTrail is what one VUser's rows showed of its devices so far.
type deviceTrail struct {
	label, host string
	opened      bool
	last        time.Time
	// faults are the losses that are over, and open those that are not.
	faults []rca.DeviceFault
	open   []deviceLoss
	// devices are those the VUser drove in iteration, each parallel branch its
	// own, and together the most in any: a session is renewed only between
	// iterations, so two in one were driven side by side. answered are those that
	// did in this iteration since the latest device was lost.
	iteration         int64
	devices, answered map[string]bool
	together          int
	// failed is when the iteration's first row failed, reached that a device
	// answered in it, and cut that the run's stop ended one of its rows.
	failed       time.Time
	reached, cut bool
}

// deviceLoss is a device a VUser is without, and the last row that showed it.
type deviceLoss struct {
	fault     rca.DeviceFault
	iteration int64
	from, to  time.Time
	// ended says that the row ended the device's session, which happens once in
	// an iteration.
	ended bool
}

// another reports whether a row cannot be of the device lost: it names a different
// one, it ended a second session in one iteration, or it ran at the same time.
func (l deviceLoss) another(row deviceLoss) bool {
	return l.fault.Device != "" && row.fault.Device != "" && l.fault.Device != row.fault.Device ||
		l.ended && row.ended && l.iteration == row.iteration ||
		row.from.Before(l.to) && l.from.Before(row.to)
}

// lose notes a row that failed for want of its device. Rows do not say which of a
// VUser's devices they are of, so one counts another device as lost only when it
// cannot be of those that are.
func (t *deviceTrail) lose(row deviceLoss) {
	of := slices.IndexFunc(t.open, func(l deviceLoss) bool { return !l.another(row) })
	if of < 0 && len(t.open) < max(t.together, 1) {
		clear(t.answered)
		t.begin(row)
		return
	}
	if of < 0 {
		of = len(t.open) - 1
	}
	l := &t.open[of]
	l.ended = row.ended || l.ended && l.iteration == row.iteration
	l.iteration, l.from, l.to = row.iteration, row.from, row.to
	l.fault.Device = cmp.Or(l.fault.Device, row.fault.Device)
}

// begin opens a loss in the first place none of the open ones has.
func (t *deviceTrail) begin(l deviceLoss) {
	for slices.ContainsFunc(t.open, func(o deviceLoss) bool { return o.fault.Slot == l.fault.Slot }) {
		l.fault.Slot++
	}
	t.open = append(t.open, l)
}

// answer notes that a device answered. A loss of an earlier iteration is then over,
// for sessions are renewed between them; within one, no more devices are gone than
// have not answered.
func (t *deviceTrail) answer(label string, at time.Time) {
	t.reached = true
	if label != "" {
		t.answered[label] = true
	}
	for i := len(t.open) - 1; i >= 0; i-- {
		if l := t.open[i]; t.together <= 1 || l.iteration != t.iteration || label != "" && l.fault.Device == label {
			t.end(i, at)
		}
	}
	for len(t.open) > max(t.together-len(t.answered), 0) {
		i := len(t.open) - 1
		for i > 0 && t.open[i].fault.Device != "" && !t.answered[t.open[i].fault.Device] {
			i--
		}
		if t.open[i].ended && len(t.open) > 1 {
			// A session that ended does not answer again in its iteration, so that
			// loss was of a device already counted.
			t.open = slices.Delete(t.open, i, i+1)
			continue
		}
		t.end(i, at)
	}
}

// end closes a loss when its device answered.
func (t *deviceTrail) end(i int, at time.Time) {
	fault := t.open[i].fault
	fault.End, fault.Returned = at, true
	t.open = slices.Delete(t.open, i, i+1)
	if len(t.faults) >= maxDeviceFaults {
		t.faults[len(t.faults)-1].End = at
		return
	}
	t.faults = append(t.faults, fault)
}

// next closes the iteration the trail is in. One that failed without an answer
// from any device, while one was lost, shows that the VUser had none of them.
func (t *deviceTrail) next(iteration int64) {
	if len(t.open) > 0 && !t.failed.IsZero() && !t.reached && !t.cut {
		first := t.open[0]
		for len(t.open) < t.together {
			t.begin(deviceLoss{iteration: t.iteration, from: t.failed, to: t.failed,
				fault: rca.DeviceFault{Session: first.fault.Session, Lifetime: first.fault.Lifetime, Host: first.fault.Host, Start: t.failed}})
		}
	}
	t.iteration, t.failed, t.reached, t.cut = iteration, time.Time{}, false, false
	clear(t.devices)
	clear(t.answered)
}

func newDeviceValidityCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *deviceValidityCollector {
	c := &deviceValidityCollector{sessions: newArchiveDeviceSessionAccumulator(), trails: map[timeAnatomyIdentity]*deviceTrail{}}
	if manifest != nil {
		c.sessions.watchAppiumGroups(manifest.Provenance.Groups)
	}
	for _, summary := range summaries {
		if summary.Device == nil {
			continue
		}
		c.sessions.mergeFlushed(summary.Device)
		c.samples.SampleCount += summary.Device.SampleCount
		c.samples.SkippedTicks += summary.Device.SkippedTicks
		c.samples.DroppedSamples += summary.Device.DroppedSamples
	}
	return c
}

// drives reports whether the run has VUsers that drive devices.
func (c *deviceValidityCollector) drives() bool { return len(c.sessions.appiumGroups) > 0 }

func (c *deviceValidityCollector) add(tx *TransactionEvent) {
	if _, appium := c.sessions.appiumGroups[tx.Group]; !appium || tx.BusinessTransaction || tx.Population == "transaction" {
		return
	}
	session := fmt.Sprintf("%s VUser %d", tx.Group, tx.VUserID)
	if deviceSessionFailure(tx) {
		c.refusals++
		if len(c.refused) < maxDeviceSessionAttempts {
			at := deviceSessionFailedAt(tx)
			c.refused = append(c.refused, rca.DeviceFault{Session: session, Host: strings.TrimSpace(tx.DependencyTarget), Start: at, End: at})
		}
		return
	}
	c.sessions.merge(*tx)
	record, named := deviceprovider.RecordFromEvidence(tx.ProtocolEvidence[deviceprovider.EvidenceKey])
	key := timeAnatomyIdentity{group: tx.Group, vuserID: tx.VUserID, lifetime: tx.VUserLifetime}
	trail := c.trails[key]
	if trail == nil {
		if len(c.trails) >= maxDeviceSessionAttempts {
			if named {
				c.more++
			}
			return
		}
		trail = &deviceTrail{iteration: tx.Iteration, devices: map[string]bool{}, answered: map[string]bool{}}
		c.trails[key] = trail
	}
	_, step := tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)
	trail.opened = trail.opened || tx.Success || step || named
	if tx.Iteration != trail.iteration {
		trail.next(tx.Iteration)
	}
	if tx.Interrupted {
		// The run stopped it, not the device.
		trail.cut = true
		return
	}
	at := tx.Timestamp
	end := at.Add(time.Duration(max(tx.DurationMs, 0) * float64(time.Millisecond)))
	if end.After(trail.last) {
		trail.last = end
	}
	if deviceObserverRow(tx) {
		trail.host = cmp.Or(strings.TrimSpace(tx.DependencyTarget), trail.host)
	}
	device, label := deviceMetricsOf(tx), ""
	switch {
	case device != nil && strings.TrimSpace(device.DeviceLabel) != "":
		label = protocol.DeviceSummaryLabel(device.DeviceLabel)
	case named:
		label = protocol.DeviceSummaryLabel(record.DeviceLabel)
	}
	lost := deviceRowLost(tx)
	if !tx.Success && (trail.failed.IsZero() || at.Before(trail.failed)) {
		trail.failed = at
	}
	if label != "" && !lost {
		trail.devices[label] = true
		trail.together = max(trail.together, len(trail.devices))
	}
	switch {
	case lost:
		of := cmp.Or(label, trail.label)
		if trail.together > 1 {
			// The row may not say which of them it was.
			of = label
		}
		trail.lose(deviceLoss{iteration: tx.Iteration, from: at, to: end,
			ended: strings.Contains(tx.ErrorMessage, protocol.SessionLostPrefix) && !strings.Contains(tx.ErrorMessage, protocol.SessionEndedEarlier),
			fault: rca.DeviceFault{Session: session, Lifetime: tx.VUserLifetime, Device: of, Host: trail.host, Start: at}})
	case step || device != nil:
		trail.answer(label, at)
	}
	trail.label = cmp.Or(label, trail.label)
}

// evidence is what validity judges the run's devices by, or nil when it drove
// none.
func (c *deviceValidityCollector) evidence() *rca.DeviceEvidence {
	if c == nil || !c.drives() {
		return nil
	}
	out := &rca.DeviceEvidence{Sessions: c.refusals + c.more, Unopened: c.refusals, Refused: slices.Clone(c.refused),
		Samples: c.samples.SampleCount, MissingSamples: c.samples.SkippedTicks + c.samples.DroppedSamples}
	for _, key := range slices.SortedFunc(maps.Keys(c.trails), func(a, b timeAnatomyIdentity) int {
		return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(a.vuserID, b.vuserID), cmp.Compare(a.lifetime, b.lifetime))
	}) {
		trail := c.trails[key]
		out.Sessions += max(trail.together, 1)
		trail.next(trail.iteration)
		faults := slices.Clone(trail.faults)
		for _, l := range trail.open {
			l.fault.End = trail.last
			faults = append(faults, l.fault)
		}
		slices.SortStableFunc(faults, func(a, b rca.DeviceFault) int { return a.Start.Compare(b.Start) })
		if trail.opened || c.recorded(key) {
			out.Lost = append(out.Lost, faults...)
			continue
		}
		out.Unopened++
		out.Refused = append(out.Refused, faults...)
	}
	return out
}

// recorded reports whether a session record of a VUser came with no row of its own.
func (c *deviceValidityCollector) recorded(key timeAnatomyIdentity) bool {
	of := deviceSessionKey{group: key.group, vuser: key.vuserID}
	_, recorded := c.sessions.rows[of]
	_, omitted := c.sessions.omitted[of]
	return recorded || omitted
}

// readDeviceEvidence reads an archive's rows for what validity judges its
// devices by; a run that drove none is not read.
func readDeviceEvidence(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) (*rca.DeviceEvidence, error) {
	c := newDeviceValidityCollector(manifest, summaries)
	if !c.drives() {
		return nil, nil
	}
	if err := forEachArchiveTransactionContext(ctx, record, func(tx *TransactionEvent) error {
		c.add(tx)
		return ctx.Err()
	}); err != nil {
		return nil, err
	}
	return c.evidence(), nil
}

// refusedSessions counts the sessions each hub did not open, by the native
// window each failed in, and the script's own actions of the same name.
type refusedSessions struct {
	rows  int
	named int
	hubs  map[string]*refusingHub
}

type refusingHub struct {
	node    string
	windows map[int]int
	total   int
}

func (r *refusedSessions) add(tx *TransactionEvent, window int) {
	r.rows++
	host := cmp.Or(strings.TrimSpace(tx.DependencyTarget), "unknown")
	if r.hubs == nil {
		r.hubs = map[string]*refusingHub{}
	}
	hub := r.hubs[host]
	if hub == nil {
		hub = &refusingHub{node: rca.DependencyNodeID(rca.DependencyLabel(tx.DependencyType, tx.DependencyTarget)), windows: map[int]int{}}
		r.hubs[host] = hub
	}
	if window >= 0 {
		hub.windows[window]++
		hub.total++
	}
}

// refusalsOnly reports whether every row of the action was the engine's own, so that
// its series hold nothing of the script's.
func (c *deviceCollector) refusalsOnly() bool {
	return c != nil && c.refused.rows > 0 && c.refused.named == 0
}

// addSeries adds the sessions each hub did not open as events, and says that
// they are in no other series.
func (r *refusedSessions) addSeries(reader *rcaSeriesReader, windows []rowWindow, bucket time.Duration, file string) []rca.Limitation {
	if r.rows == 0 {
		return nil
	}
	hosts := slices.SortedFunc(maps.Keys(r.hubs), func(a, b string) int {
		return cmp.Or(cmp.Compare(r.hubs[b].total, r.hubs[a].total), cmp.Compare(a, b))
	})
	for _, host := range hosts[:min(len(hosts), maxRefusingHubs)] {
		hub := r.hubs[host]
		if hub.total == 0 {
			continue
		}
		template := &rca.Series{ID: rca.SeriesDeviceHarness + "/" + host + "/" + rca.SeriesDeviceSessionFailures, Kind: rca.SeriesEvent, Events: rca.EventsRare, Role: rca.RoleCause,
			Measures: signatures.KindDeviceHarness, Unit: rca.SeriesUnitEvents, Observation: rca.ObservationInterval, Bucket: bucket, Nodes: []string{hub.node},
			Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: file + "#hub=" + host}}
		for i, w := range windows {
			reader.add(template, rca.SeriesPoint{At: w.start, Value: float64(hub.windows[i]), Valid: true})
		}
	}
	detail := fmt.Sprintf("%d rows the run wrote for device sessions that did not open are in no series but device_harness/<hub>/%s: they are of the device hub, not of the system under test. The run's error rate and SLAs still count them, so its failures are more than those judged here", r.rows, rca.SeriesDeviceSessionFailures)
	if r.named > 0 {
		detail += fmt.Sprintf(". The script has an action named %q too, whose latency, error rate and throughput still hold both", metricSLADeviceSessionAction)
	}
	return []rca.Limitation{{Code: rca.LimitationDeviceSessionRowsExcluded, Detail: detail}}
}
