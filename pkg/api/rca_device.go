package api

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
)

// maxDeviceMetricsNamed bounds the metrics or labels a device limitation names.
const maxDeviceMetricsNamed = 5

// deviceCollector reads, in the single row pass, which actions each device ran
// and which VUsers reported each device label. A step's row names the device
// only when samples or crash counts came with it, so a VUser's rows are taken
// to be of the device it last named, and those before it named one of the
// first.
type deviceCollector struct {
	runs map[rca.GraphRun]bool
	// vusers are the device observer VUsers, by lifetime.
	vusers map[timeAnatomyIdentity]*deviceVUser
	// labels count each label's VUsers as the device SLAs do.
	labels *metricSLADeviceSessions
	// held is how many runs wait for a VUser to name its device.
	held int
	// unplaced says some rows of a device could not be placed on one, and
	// anonymous that some named no VUser, so a label may have more than are
	// counted.
	unplaced, anonymous bool
}

type deviceVUser struct {
	label   string
	pending map[rca.GraphRun]bool
}

func newDeviceCollector() *deviceCollector {
	return &deviceCollector{runs: map[rca.GraphRun]bool{}, vusers: map[timeAnatomyIdentity]*deviceVUser{}, labels: newMetricSLADeviceSessions(nil)}
}

func (c *deviceCollector) add(tx *TransactionEvent) {
	device := deviceMetricsOf(tx)
	observed := device != nil || strings.EqualFold(strings.TrimSpace(tx.DependencyType), "appium")
	if !observed && len(c.vusers) == 0 {
		return
	}
	identity, quality := timeAnatomyIdentityOf(tx.Group, tx.VUserID, tx.VUserLifetime)
	if quality == timeAnatomyIdentityNone {
		c.unplaced, c.anonymous = c.unplaced || observed, c.anonymous || observed
		return
	}
	vuser := c.vusers[identity]
	if vuser == nil {
		if !observed {
			return
		}
		if len(c.vusers) >= maxDeviceSessionAttempts {
			c.unplaced, c.anonymous = true, true
			return
		}
		vuser = &deviceVUser{pending: map[rca.GraphRun]bool{}}
		c.vusers[identity] = vuser
	}
	if device != nil && strings.TrimSpace(device.DeviceLabel) != "" {
		vuser.label = protocol.DeviceSummaryLabel(device.DeviceLabel)
		c.labels.noteLabel(vuser.label, deviceSessionKey{group: tx.Group, vuser: tx.VUserID})
		for run := range vuser.pending {
			run.Device = vuser.label
			c.ran(run)
		}
		c.held -= len(vuser.pending)
		clear(vuser.pending)
	}
	if tx.ActionName == "" || eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) != "action" {
		return
	}
	run := rca.GraphRun{Transaction: tx.SourceTransaction, Action: tx.ActionName, Device: vuser.label}
	switch {
	case run.Device != "":
		c.ran(run)
	case vuser.pending[run]:
	case c.held >= maxGraphCalls:
		c.unplaced = true
	default:
		vuser.pending[run] = true
		c.held++
	}
}

func (c *deviceCollector) ran(run rca.GraphRun) {
	if c.runs[run] {
		return
	}
	if len(c.runs) >= maxGraphCalls {
		c.unplaced = true
		return
	}
	c.runs[run] = true
}

// list returns the actions each device ran, and whether some rows of a device
// could not be placed on one.
func (c *deviceCollector) list() ([]rca.GraphRun, bool) {
	runs := slices.SortedFunc(maps.Keys(c.runs), func(a, b rca.GraphRun) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Transaction, b.Transaction), cmp.Compare(a.Action, b.Action))
	})
	return runs, c.unplaced || c.held > 0
}

// oneSession reports whether a label's samples are known to be of one VUser's
// session, so that its memory is one app's.
func (c *deviceCollector) oneSession(label string) bool {
	return c != nil && !c.anonymous && len(c.labels.users[label]) == 1 && !c.labels.shared(label)
}

// deviceCell is a device metric's samples in one of the narrowest buckets.
type deviceCell struct {
	bucket int
	count  int64
	sum    float64
}

// deviceCells joins cells of adjacent buckets, every wide of them.
func deviceCells(cells []deviceCell, wide int) []deviceCell {
	var out []deviceCell
	for _, c := range cells {
		c.bucket /= wide
		if n := len(out); n > 0 && out[n-1].bucket == c.bucket {
			out[n-1].count += c.count
			out[n-1].sum += c.sum
			continue
		}
		out = append(out, c)
	}
	return out
}

// medianDeviceSamples is how many samples the median bucket held, from the
// first that held one to the last.
func medianDeviceSamples(cells []deviceCell) int64 {
	if len(cells) == 0 {
		return 0
	}
	counts := make([]int64, cells[len(cells)-1].bucket-cells[0].bucket+1)
	for _, c := range cells {
		counts[c.bucket-cells[0].bucket] = c.count
	}
	slices.Sort(counts)
	return counts[(len(counts)-1)/2]
}

// addDeviceMetricSeries adds, per device label, what its observer sampled of
// the app's CPU share, memory and frames and the battery's temperature: the
// average of each bucket's samples, weighted by how many there were, on the
// narrowest buckets whose median holds rca.DeviceBucketSamples. Samples are
// archived with the step after them, so a value can be late by one step but
// never early. No growth is claimed of a label several sessions reported, and
// labels that stand for no single device are left out.
func addDeviceMetricSeries(reader *rcaSeriesReader, manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, devices *deviceCollector) []rca.Limitation {
	windows := archiveIntervalWindows(summaries)
	if reader == nil || len(windows) == 0 {
		return nil
	}
	narrowest, origin := rca.DeviceBuckets[0], windows[0].start
	type measured struct {
		label  string
		metric int
	}
	cells := map[measured][]deviceCell{}
	folded := map[string]bool{}
	widths := make([]time.Duration, 0, len(windows))
	for _, w := range windows {
		widths = append(widths, w.end.Sub(w.start))
		summary := summaries[w.summary].Device
		if summary == nil {
			continue
		}
		bucket := int(w.start.Sub(origin) / narrowest)
		for label, device := range summary.Devices {
			if device == nil {
				continue
			}
			for i, m := range rca.DeviceMetrics {
				found := device.Metrics[m.Name]
				if found == nil || found.Count <= 0 || !finiteNonNegative(found.Avg) {
					continue
				}
				if label == protocol.DeviceSummaryOtherLabel || label == protocol.DeviceSummaryUnknownLabel {
					folded[label] = true
					continue
				}
				key := measured{label, i}
				of := cells[key]
				if n := len(of); n == 0 || of[n-1].bucket != bucket {
					of = append(of, deviceCell{bucket: bucket})
				}
				last := &of[len(of)-1]
				last.count += found.Count
				last.sum += found.Avg * float64(found.Count)
				cells[key] = of
			}
		}
	}
	slices.Sort(widths)
	width := widths[len(widths)/2]
	file := "interval_summaries.jsonl"
	if manifest != nil && manifest.IntervalSummariesFile != "" {
		file = manifest.IntervalSummariesFile
	}
	var sparse, shared []string
	for _, key := range slices.SortedFunc(maps.Keys(cells), func(a, b measured) int {
		return cmp.Or(cmp.Compare(a.label, b.label), cmp.Compare(a.metric, b.metric))
	}) {
		m := rca.DeviceMetrics[key.metric]
		if m.FromStart && !devices.oneSession(key.label) {
			shared = append(shared, key.label)
			continue
		}
		var bucket time.Duration
		var points []deviceCell
		for _, candidate := range rca.DeviceBuckets {
			if candidate < width {
				continue
			}
			if joined := deviceCells(cells[key], int(candidate/narrowest)); medianDeviceSamples(joined) >= rca.DeviceBucketSamples {
				bucket, points = candidate, joined
				break
			}
		}
		if len(points) == 0 {
			sparse = append(sparse, m.Name+" of "+key.label)
			continue
		}
		template := &rca.Series{ID: rca.SeriesDevice + "/" + key.label + "/" + m.Name, Kind: rca.SeriesDeviceMetric, Role: rca.RoleCause, Measures: m.Kind, Unit: m.Unit,
			Observation: rca.ObservationInterval, Bucket: bucket, Evidence: rca.EvidenceRef{Kind: "interval", Locator: file + "#device=" + key.label}}
		at := points[0].bucket
		for _, p := range points {
			for ; at < p.bucket; at++ {
				reader.add(template, rca.SeriesPoint{At: origin.Add(time.Duration(at) * bucket)})
			}
			reader.add(template, rca.SeriesPoint{At: origin.Add(time.Duration(at) * bucket), Value: p.sum / float64(p.count), Valid: true, Count: int32(min(p.count, 1<<31-1))})
			at++
		}
	}
	var out []rca.Limitation
	if len(sparse) > 0 {
		widest := rca.DeviceBuckets[len(rca.DeviceBuckets)-1]
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceMetricSparse, Detail: fmt.Sprintf("%d device metrics were not judged: their buckets, even of %s, mostly held fewer than %d samples (%s)", len(sparse), widest, rca.DeviceBucketSamples, namedSome(sparse))})
	}
	if len(shared) > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceLabelShared, Detail: fmt.Sprintf("%d device labels were not checked for memory growth: several VUsers reported each, or the rows do not say how many did, so its samples may be of several apps (%s)", len(shared), namedSome(shared))})
	}
	if len(folded) > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceLabelsFolded, Detail: fmt.Sprintf("samples of devices without a label, or past the %d labels an interval keeps, were not judged: they are of no single device", protocol.MaxDeviceSummaryLabels)})
	}
	return out
}

func namedSome(names []string) string {
	if len(names) <= maxDeviceMetricsNamed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxDeviceMetricsNamed], ", "), len(names)-maxDeviceMetricsNamed)
}
