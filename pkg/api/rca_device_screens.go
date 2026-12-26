package api

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
)

// How long a device's screens took, of one series though its steps lead to
// different ones.

// deviceScreen is a step that led to one screen, and the device that ran it, ""
// while its VUser has not named one.
type deviceScreen struct {
	device, group, transaction, action string
}

func (s deviceScreen) step() deviceScreen {
	s.device = ""
	return s
}

func (s deviceScreen) compare(other deviceScreen) int {
	return cmp.Or(cmp.Compare(s.group, other.group), cmp.Compare(s.transaction, other.transaction), cmp.Compare(s.action, other.action), cmp.Compare(s.device, other.device))
}

// deviceScreenTimes are a step's times until its screen showed, and how long it
// waited where none did.
type deviceScreenTimes struct{ shown, waited []deviceCell }

// deviceContractOwnScreens is the contract of the screen times of a device that
// ran no step the baseline did: they compare with nothing there.
const deviceContractOwnScreens = "screens_not_in_baseline"

// joinDeviceCells adds cells to others, and says how many buckets both had.
func joinDeviceCells(into, more []deviceCell) (out []deviceCell, both int) {
	for _, cell := range more {
		at, found := findDeviceCell(into, cell.bucket)
		if found {
			both++
		} else {
			into = slices.Insert(into, at, deviceCell{bucket: cell.bucket})
		}
		into[at].count += cell.count
		into[at].sum += cell.sum
	}
	return into, both
}

func deviceCellTotal(cells []deviceCell) (total deviceCell) {
	for _, cell := range cells {
		total.count += cell.count
		total.sum += cell.sum
	}
	return total
}

func (c deviceCell) mean() float64 { return c.sum / float64(max(c.count, 1)) }

// screen notes a step that led, or was to lead, to one screen. One whose screen
// never came has no time to it, and leaving it out would make an app that stalls
// look quick; one that lost its device, or that the run stopped, says nothing of
// the app.
func (c *deviceCollector) screen(tx *TransactionEvent, timing map[string]any, bucket int, vuser *deviceVUser) {
	if vuser == nil || tx.PropertyDimensions[protocol.DeviceTransitionDimension] != protocol.DeviceTransitionSingle {
		return
	}
	ms := deviceEvidenceNumber(timing, rca.DeviceUITime)
	if ms != nil && *ms < 0 || ms == nil && (tx.Success || tx.Interrupted || deviceRowLost(tx)) {
		return
	}
	screens := c.screens
	if vuser.label == "" {
		if vuser.screens == nil {
			vuser.screens = map[deviceScreen]*deviceScreenTimes{}
		}
		screens = vuser.screens
	}
	key := deviceScreen{vuser.label, tx.Group, tx.SourceTransaction, tx.ActionName}
	times := screens[key]
	if times == nil {
		times = &deviceScreenTimes{}
		screens[key] = times
	}
	if ms != nil {
		times.shown = c.note(times.shown, bucket, *ms)
	} else {
		times.waited = c.note(times.waited, bucket, timeAnatomyPos(tx.DurationMs))
	}
}

// screensOf gives what a VUser's steps took before it named its device to that
// device.
func (c *deviceCollector) screensOf(vuser *deviceVUser) {
	for key, times := range vuser.screens {
		key.device = vuser.label
		of := c.screens[key]
		if of == nil {
			c.screens[key] = times
			continue
		}
		var shown, waited int
		of.shown, shown = joinDeviceCells(of.shown, times.shown)
		of.waited, waited = joinDeviceCells(of.waited, times.waited)
		c.size -= shown + waited
	}
	vuser.screens = nil
}

// judged are the step's times with those whose screen never came: each took as
// long as it was waited for, and no less than the step usually takes.
func (t *deviceScreenTimes) judged() []deviceCell {
	out := slices.Clone(t.shown)
	usual := deviceCellTotal(t.shown).mean()
	waited := slices.Clone(t.waited)
	for i := range waited {
		waited[i].sum = max(waited[i].mean(), usual) * float64(waited[i].count)
	}
	out, _ = joinDeviceCells(out, waited)
	return out
}

// screenCells is one series of screen times per device, of the devices that ran
// the most such steps, and how many more there were. A device's value is how much
// longer its steps took than each of them usually does there, times what they
// usually take, so visiting slow screens more often makes nothing slower. Beside
// another run (peer), the usual time counts only the steps both ran, each as often
// in one as in the other, and other are the devices that ran none of those.
func (c *deviceCollector) screenCells() (cells map[deviceMeasured][]deviceCell, other map[string]bool, more int) {
	type step struct {
		of    deviceScreen
		cells []deviceCell
		total deviceCell
	}
	devices, counts := map[string][]step{}, map[string]int64{}
	for key, times := range c.screens {
		s := step{of: key.step(), cells: times.judged()}
		s.total = deviceCellTotal(s.cells)
		if s.total.count > 0 {
			devices[key.device] = append(devices[key.device], s)
			counts[key.device] += s.total.count
		}
	}
	busiest := slices.SortedFunc(maps.Keys(counts), func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b))
	})
	kept := min(len(busiest), rca.MaxDeviceTimeLabels)
	cells, other = map[deviceMeasured][]deviceCell{}, map[string]bool{}
	common := c.commonScreens()
	for _, device := range busiest[:kept] {
		steps := devices[device]
		slices.SortFunc(steps, func(a, b step) int { return a.of.compare(b.of) })
		var all, shared deviceCell
		expected, groups := 0.0, map[string]bool{}
		byBucket := map[int]*[2]float64{}
		var out []deviceCell
		for _, s := range steps {
			all.count, all.sum = all.count+s.total.count, all.sum+s.total.sum
			groups[s.of.group] = true
			if usual, both := common[s.of]; both {
				shared.count, shared.sum = shared.count+s.total.count, shared.sum+s.total.sum
				expected += float64(s.total.count) * usual.ms
			}
			for _, cell := range s.cells {
				of := byBucket[cell.bucket]
				if of == nil {
					of = &[2]float64{}
					byBucket[cell.bucket] = of
				}
				of[0] += cell.sum
				of[1] += float64(cell.count) * s.total.mean()
			}
			out, _ = joinDeviceCells(out, s.cells)
		}
		usual := all.mean()
		switch {
		case c.peer == nil:
		case shared.count == 0 || expected <= 0:
			other[device] = true
		default:
			sum, weight := 0.0, 0.0
			// In one order, for a sum of the same values taken in another differs.
			for _, of := range slices.SortedFunc(maps.Keys(common), deviceScreen.compare) {
				if both := common[of]; groups[of.group] {
					sum, weight = sum+both.weight*both.ms, weight+both.weight
				}
			}
			usual = sum / weight * shared.sum / expected
		}
		for i := range out {
			ratio := 1.0
			if of := byBucket[out[i].bucket]; of[1] > 0 {
				ratio = of[0] / of[1]
			}
			out[i].sum = usual * ratio * float64(out[i].count)
		}
		cells[deviceMeasured{device, deviceUITime}] = out
	}
	return cells, other, len(busiest) - kept
}

// commonScreen is what a step took in two runs, the middle of their means, and
// how much of what they ran it was.
type commonScreen struct{ ms, weight float64 }

// commonScreens are the steps both this run and its peer timed. It is the same
// for either of them.
func (c *deviceCollector) commonScreens() map[deviceScreen]commonScreen {
	if c.peer == nil {
		return nil
	}
	var runs [2]map[deviceScreen]deviceCell
	var total [2]float64
	for i, run := range []*deviceCollector{c, c.peer} {
		runs[i] = map[deviceScreen]deviceCell{}
		for _, key := range slices.SortedFunc(maps.Keys(run.screens), deviceScreen.compare) {
			of, more := runs[i][key.step()], deviceCellTotal(run.screens[key].judged())
			of.count, of.sum = of.count+more.count, of.sum+more.sum
			runs[i][key.step()] = of
			total[i] += float64(more.count)
		}
	}
	out := map[deviceScreen]commonScreen{}
	for step, a := range runs[0] {
		if b := runs[1][step]; a.count > 0 && b.count > 0 {
			out[step] = commonScreen{(a.mean() + b.mean()) / 2, float64(a.count)/total[0] + float64(b.count)/total[1]}
		}
	}
	return out
}

// deviceRowLost reports whether a step failed for want of its device.
func deviceRowLost(tx *TransactionEvent) bool {
	timing, _ := tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)
	noAnswer, _ := timing[protocol.DeviceStepNoAnswerKey].(bool)
	return !tx.Success && (noAnswer || strings.Contains(tx.ErrorMessage, protocol.SessionLostPrefix))
}

// hubTimes counts, for an action or a transaction, the device steps whose time
// holds the round trip to their hub, and those it was taken out of.
type hubTimes struct{ holds, apart int }

// maxHubTimeHeldShare is the part of a name's steps that may hold the trip while
// its 95th percentile does not turn on them.
const maxHubTimeHeldShare = 0.05

// hubTime notes whether a step's time holds the round trip to its hub: one timed
// to its settled screen had the measured trip taken out. A step whose screen never
// came is as long as it was waited for, whatever the trip.
func (c *deviceCollector) hubTime(tx *TransactionEvent, timing map[string]any) {
	if timing[rca.DeviceUITime] == nil && tx.PropertyDimensions[protocol.DeviceTransitionDimension] != "" {
		return
	}
	trip := deviceEvidenceNumber(timing, rca.DeviceHubRTT)
	apart := timing[rca.DeviceUITime] != nil && trip != nil && *trip > 0
	for _, name := range []string{rca.NodeAction + "/" + tx.ActionName, rca.NodeTransaction + "/" + tx.SourceTransaction} {
		if strings.HasSuffix(name, "/") {
			continue
		}
		times := c.hubTimes[name]
		if times == nil {
			if len(c.hubTimes) >= maxRCAActionNames {
				continue
			}
			times = &hubTimes{}
			c.hubTimes[name] = times
		}
		if apart {
			times.apart++
		} else {
			times.holds++
		}
	}
}

// markHubTimeApart says of the latency series of transactions and actions which
// of them do not hold the round trip to the devices' hub.
func (c *deviceCollector) markHubTimeApart(series []rca.Series) {
	for i := range series {
		at := strings.LastIndex(series[i].ID, "/")
		if series[i].Kind != rca.SeriesLatency || at < 0 {
			continue
		}
		if times := c.hubTimes[series[i].ID[:at]]; times != nil && times.apart > 0 {
			series[i].HubTimeApart = float64(times.holds) <= maxHubTimeHeldShare*float64(times.holds+times.apart)
		}
	}
}
