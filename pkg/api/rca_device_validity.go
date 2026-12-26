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
// apart: the first ones and the last, which may not be over.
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

// deviceTrail is what one VUser's rows showed of its device so far. A VUser drives
// one device at a time: Appium scripts have no parallel branches
// (protocol.ParallelSafetyProvider), and a lost session is renewed between iterations.
type deviceTrail struct {
	label, host string
	opened      bool
	last        time.Time
	// faults are the times it lost its device, and lost says the last is not over.
	faults []rca.DeviceFault
	lost   bool
	// more is how many faults are not among faults.
	more int
}

// lose notes a row that failed for want of the device.
func (t *deviceTrail) lose(fault rca.DeviceFault) {
	switch {
	case t.lost:
	case len(t.faults) < maxDeviceFaults:
		t.faults = append(t.faults, fault)
	default:
		t.faults[len(t.faults)-1] = fault
		t.more++
	}
	t.lost = true
}

// answer notes that the device, or another in its place, answered.
func (t *deviceTrail) answer(at time.Time) {
	if !t.lost {
		return
	}
	t.lost = false
	last := &t.faults[len(t.faults)-1]
	last.End, last.Returned = at, true
}

// deviceRowAnswered reports whether a row proves that its device answered: a device
// step that succeeded, or a failed one the generator marked so. Nothing else on a
// failed row does. Every step of an open session has device_step evidence, one that
// sent nothing too, and device metrics may only count the samples that were skipped.
func deviceRowAnswered(tx *TransactionEvent) bool {
	if !deviceObserverRow(tx) || deviceRowLost(tx) {
		return false
	}
	step, _ := tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)
	answered, _ := step[protocol.DeviceStepAnsweredKey].(bool)
	return tx.Success || answered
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
		trail = &deviceTrail{}
		c.trails[key] = trail
	}
	_, step := tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)
	trail.opened = trail.opened || tx.Success || step || named
	if tx.Interrupted {
		// The run stopped it, not the device.
		return
	}
	at := tx.Timestamp
	if end := at.Add(time.Duration(max(tx.DurationMs, 0) * float64(time.Millisecond))); end.After(trail.last) {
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
	switch {
	case deviceRowLost(tx):
		trail.lose(rca.DeviceFault{Session: session, Lifetime: tx.VUserLifetime, Device: cmp.Or(label, trail.label), Host: trail.host, Start: at})
	case deviceRowAnswered(tx):
		trail.answer(at)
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
		out.Sessions++
		if trail.lost {
			last := &trail.faults[len(trail.faults)-1]
			last.End, last.Returned = trail.last, false
		}
		if trail.opened || c.recorded(key) {
			out.Lost = append(out.Lost, trail.faults...)
			out.MoreLost += trail.more
			continue
		}
		out.Unopened++
		out.Refused = append(out.Refused, trail.faults...)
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
	left := 0
	for i, host := range hosts {
		if i >= maxRefusingHubs {
			if r.hubs[host].total > 0 {
				left++
			}
			continue
		}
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
	detail := fmt.Sprintf("%d rows the run wrote for device sessions that did not open are in no series but that of the sessions their hub did not open: they are of the device hub, not of the system under test. The run's error rate and SLAs still count them, so its failures are more than those judged here", r.rows)
	if left > 0 {
		detail += fmt.Sprintf(". The %d hubs with the most have a series; %d more were left out", maxRefusingHubs, left)
	}
	if r.named > 0 {
		detail += fmt.Sprintf(". The script has an action named %q too, whose latency, error rate and throughput still hold both", metricSLADeviceSessionAction)
	}
	return []rca.Limitation{{Code: rca.LimitationDeviceSessionRowsExcluded, Detail: detail}}
}
