package api

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// maxDeviceFaults bounds the times one VUser lost its device that are told
// apart; later ones lengthen the last.
const maxDeviceFaults = 64

// maxRefusingHubs bounds the hubs with a series of the sessions they did not
// open.
const maxRefusingHubs = 20

// deviceSessionFailure reports whether a row is the engine's own for a device
// session that did not open (engine.recordDeviceSessionInitFailure). A script
// may name an action the same, so the name alone does not say.
func deviceSessionFailure(tx *TransactionEvent) bool {
	return !tx.Success && tx.Phase == "init" && tx.ActionName == metricSLADeviceSessionAction && deviceObserverRow(tx)
}

func deviceObserverRow(tx *TransactionEvent) bool {
	return strings.EqualFold(strings.TrimSpace(tx.DependencyType), "appium")
}

// deviceValidityCollector reads, from a run's rows, which of its VUsers never
// got a device and which were for a time without theirs, as the run report and
// the device SLAs tell those.
type deviceValidityCollector struct {
	sessions *archiveDeviceSessionAccumulator
	trails   map[deviceSessionKey]*deviceTrail
	samples  protocol.DeviceSummary
}

// deviceTrail is what a VUser's rows showed of its device so far.
type deviceTrail struct {
	label, host string
	last        time.Time
	faults      []rca.DeviceFault
	// lost says the last of faults is still open.
	lost bool
}

func newDeviceValidityCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *deviceValidityCollector {
	c := &deviceValidityCollector{sessions: newArchiveDeviceSessionAccumulator(), trails: map[deviceSessionKey]*deviceTrail{}}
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
	c.sessions.merge(*tx)
	if tx.Interrupted {
		// The run stopped it, not the device.
		return
	}
	key := deviceSessionKey{group: tx.Group, vuser: tx.VUserID}
	trail := c.trails[key]
	if trail == nil {
		if len(c.trails) >= maxDeviceSessionAttempts {
			return
		}
		trail = &deviceTrail{}
		c.trails[key] = trail
	}
	at := tx.Timestamp
	if end := at.Add(time.Duration(max(tx.DurationMs, 0) * float64(time.Millisecond))); end.After(trail.last) {
		trail.last = end
	}
	if deviceObserverRow(tx) {
		trail.host = cmp.Or(strings.TrimSpace(tx.DependencyTarget), trail.host)
	}
	timing, step := tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)
	noAnswer, _ := timing[protocol.DeviceStepNoAnswerKey].(bool)
	lost := !tx.Success && (noAnswer || strings.Contains(tx.ErrorMessage, protocol.SessionLostPrefix) || deviceSessionFailure(tx))
	device := deviceMetricsOf(tx)
	switch {
	case lost && !trail.lost:
		trail.lost = true
		if n := len(trail.faults); n < maxDeviceFaults {
			trail.faults = append(trail.faults, rca.DeviceFault{Session: fmt.Sprintf("%s VUser %d", tx.Group, tx.VUserID), Device: trail.label, Host: trail.host, Start: at})
		}
	case !lost && trail.lost && (step || device != nil):
		trail.lost = false
		fault := &trail.faults[len(trail.faults)-1]
		fault.End, fault.Returned = at, true
	}
	if device != nil && strings.TrimSpace(device.DeviceLabel) != "" {
		trail.label = protocol.DeviceSummaryLabel(device.DeviceLabel)
	}
}

// evidence is what validity judges the run's devices by, or nil when it drove
// none.
func (c *deviceValidityCollector) evidence() *rca.DeviceEvidence {
	if c == nil || !c.drives() {
		return nil
	}
	out := &rca.DeviceEvidence{Sessions: len(c.sessions.attempts) + len(c.sessions.attemptsDropped), Samples: c.samples.SampleCount, MissingSamples: c.samples.SkippedTicks + c.samples.DroppedSamples}
	unopened, omitted := c.sessions.unopened()
	out.Unopened = len(unopened) + omitted
	for _, key := range slices.SortedFunc(maps.Keys(c.trails), func(a, b deviceSessionKey) int {
		return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(a.vuser, b.vuser))
	}) {
		trail := c.trails[key]
		if len(trail.faults) == 0 {
			continue
		}
		if trail.lost {
			last := &trail.faults[len(trail.faults)-1]
			last.End, last.Returned = trail.last, false
		}
		if c.neverOpened(key) {
			out.Refused = append(out.Refused, trail.faults...)
		} else {
			out.Lost = append(out.Lost, trail.faults...)
		}
	}
	return out
}

// neverOpened reports whether a VUser is one of those unopened counts, the ones
// past its list included.
func (c *deviceValidityCollector) neverOpened(key deviceSessionKey) bool {
	attempt := c.sessions.attempts[key]
	_, recorded := c.sessions.rows[key]
	_, omitted := c.sessions.omitted[key]
	return attempt != nil && !attempt.opened && !recorded && !omitted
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
