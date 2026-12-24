package appium

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// errNoAppProcess is a source that worked but found the app not running
// (between a terminate and a relaunch, or after a crash): no value this
// round, and not a failure.
var errNoAppProcess = errors.New("the app's process is not running")

// metricSource is one way to read device metrics: one command per round
// (two for the pid memory source), whose answer may supply several metrics.
type metricSource struct {
	// id names the source in the session record and in each sample.
	id string
	// scope is MetricScopeApp or MetricScopeDevice for every metric it
	// supplies (empty: the provider's own, unknown).
	scope string
	// shell sources run mobile: shell, which needs the Appium server's
	// adb_shell feature and is sent only with a provider that allows it.
	shell bool
	// needsApp sources read the app's own figures.
	needsApp bool
	// optional sources may be dropped when a round runs over its budget;
	// app memory is the one kept.
	optional bool
	// partial sources may not supply every metric they are listed for.
	partial bool
	// window is time the command spends by design (top measures over a
	// fixed window), left out when a round is judged against its budget.
	window time.Duration
	// vagueAbsence: finding no row for the app may only mean it was idle
	// (dumpsys cpuinfo lists only processes that used CPU recently), so at
	// the probe a later source that answers is preferred.
	vagueAbsence bool
	// slowAbsence: its "app not running" answer is slow (Appium retries
	// first), so the source rests after giving it (absenceRest).
	slowAbsence bool
	// resets: each read answers the figures since the previous read and
	// starts them again (dumpsys gfxinfo reset). The first read of a session
	// (at the probe, a re-probe or after a renewal) answers figures since
	// some earlier point, so its values are not published; the next read
	// covers the time since it.
	resets bool
	// commands is how many commands one read sends (0 means 1); the budget
	// leaves one hub round trip out per command.
	commands int
	// note is what the record always says about the source.
	note string
	read func(ctx context.Context, a *Appium, app string) (map[string]float64, error)
}

func (s *metricSource) scopeOf(string) string { return s.scope }

func (s *metricSource) commandCount() int { return max(1, s.commands) }

// The sources, as verified on the lab's Android 16 emulator (Appium 3.9.1,
// UiAutomator2): getPerformanceData answers memoryinfo, batteryinfo and
// networkinfo. Its cpuinfo reads dumpsys cpuinfo, which lists only
// processes that used CPU over the last minutes (the idle Settings app had
// no row), so top through mobile: shell comes first.
var (
	perfMemorySource = &metricSource{
		id: "mobile: getPerformanceData memoryinfo", scope: deviceprovider.MetricScopeApp, needsApp: true, slowAbsence: true,
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			table, err := a.performanceData(ctx, app, "memoryinfo")
			if err != nil {
				return nil, err
			}
			pss, err := table.number("totalPss")
			if err != nil {
				return nil, err
			}
			return map[string]float64{protocol.DeviceMetricMemPSSMB: pss / 1024}, nil
		},
	}
	batteryInfoSource = &metricSource{
		id: "mobile: batteryInfo", scope: deviceprovider.MetricScopeDevice, optional: true,
		read: func(ctx context.Context, a *Appium, _ string) (map[string]float64, error) {
			var info struct {
				Level *float64 `json:"level"`
			}
			if err := a.driver.execute(ctx, a.session, "mobile: batteryInfo", nil, &info); err != nil {
				return nil, err
			}
			if info.Level == nil || *info.Level < 0 {
				// A simulator, or a device without a battery, answers -1.
				return nil, fmt.Errorf("the device reports no battery level")
			}
			level := *info.Level
			if level <= 1 {
				level *= 100
			}
			return map[string]float64{protocol.DeviceMetricBatteryPct: level}, nil
		},
	}
	perfBatterySource = &metricSource{
		id: "mobile: getPerformanceData batteryinfo", scope: deviceprovider.MetricScopeDevice, needsApp: true, optional: true,
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			table, err := a.performanceData(ctx, app, "batteryinfo")
			if err != nil {
				return nil, err
			}
			power, err := table.number("power")
			if err != nil {
				return nil, err
			}
			return map[string]float64{protocol.DeviceMetricBatteryPct: power}, nil
		},
	}
	// perfNetworkSource reads Android's Xt network statistics: the whole
	// device's traffic (Appium ignores the package for networkinfo), as
	// running totals Android updates when it records its statistics.
	perfNetworkSource = &metricSource{
		id: "mobile: getPerformanceData networkinfo", scope: deviceprovider.MetricScopeDevice, needsApp: true, optional: true,
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			table, err := a.performanceData(ctx, app, "networkinfo")
			if err != nil {
				return nil, err
			}
			return networkTotals(table)
		},
	}
	perfCPUSource = &metricSource{
		id: "mobile: getPerformanceData cpuinfo", scope: deviceprovider.MetricScopeApp, needsApp: true, optional: true, vagueAbsence: true, slowAbsence: true,
		note: "dumpsys cpuinfo window average, not per interval; no row for the app reads as 0 (idle) while its process runs, though a format this Android build reports differently looks the same",
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			table, err := a.performanceData(ctx, app, "cpuinfo")
			if err != nil {
				return nil, err
			}
			user, err := table.number("user")
			if err != nil {
				return nil, err
			}
			kernel, _ := table.number("kernel")
			return map[string]float64{protocol.DeviceMetricCPUPct: user + kernel}, nil
		},
	}
	// shellTopSource finds the app's process by name in every sample, so a
	// relaunched or crashed app's new pid is followed.
	shellTopSource = &metricSource{
		id: "mobile: shell top", scope: deviceprovider.MetricScopeApp, shell: true, needsApp: true, optional: true,
		// toybox top samples the CPU over about 250 ms before it answers
		// (measured on the lab emulator: ~295 ms a call).
		window: 250 * time.Millisecond,
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			out, err := a.shell(ctx, "top", "-b", "-n", "1", "-o", "PID,%CPU,ARGS")
			if err != nil {
				return nil, err
			}
			pct, err := parseAndroidTop(out, app)
			if err != nil {
				return nil, err
			}
			return map[string]float64{protocol.DeviceMetricCPUPct: pct}, nil
		},
	}
	// shellGfxinfoSource resets the app's frame statistics after reading
	// them, so each sample covers the frames drawn since the previous one.
	// The probe's read only resets them (resets).
	shellGfxinfoSource = &metricSource{
		id: "mobile: shell dumpsys gfxinfo", scope: deviceprovider.MetricScopeApp, shell: true, needsApp: true, optional: true, resets: true,
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			out, err := a.shell(ctx, "dumpsys", "gfxinfo", app, "reset")
			if err != nil {
				return nil, err
			}
			stats, err := parseGfxinfo(out, app)
			if err != nil {
				return nil, err
			}
			values := map[string]float64{}
			if stats.frames > 0 {
				values[protocol.DeviceMetricJankyFramesPct] = stats.jankyPct
				values[protocol.DeviceMetricFrameP90Ms] = stats.p90Ms
			}
			return values, nil
		},
	}
	// shellMeminfoSource reads the app's memory by process id: pidof finds
	// the app's process each sample (a relaunched app's new pid is
	// followed), then dumpsys meminfo <pid> answers that process alone. It
	// is the fallback for getPerformanceData memoryinfo, which asks dumpsys
	// meminfo by package name: on the lab's Android 16 emulator after about
	// 12 hours up, that answered the whole device's summary ("Total RAM:
	// 7,740,264K") instead of the app's section, which Appium could not
	// parse, while dumpsys meminfo <pid> still answered the app's.
	shellMeminfoSource = &metricSource{
		id: "mobile: shell dumpsys meminfo <pid>", scope: deviceprovider.MetricScopeApp, shell: true, needsApp: true, commands: 2,
		read: func(ctx context.Context, a *Appium, app string) (map[string]float64, error) {
			pids, err := a.shell(ctx, "pidof", app)
			if err != nil {
				if pidofFoundNoProcess(err) {
					return nil, errNoAppProcess
				}
				return nil, err
			}
			pid := firstPid(pids)
			if pid == "" {
				return nil, errNoAppProcess
			}
			out, err := a.shell(ctx, "dumpsys", "meminfo", pid)
			if err != nil {
				return nil, err
			}
			pss, err := parseMeminfoTotalPss(out, pid, app)
			if err != nil {
				return nil, err
			}
			return map[string]float64{protocol.DeviceMetricMemPSSMB: pss / 1024}, nil
		},
	}
	shellThermalSource = &metricSource{
		id: "mobile: shell dumpsys thermalservice", scope: deviceprovider.MetricScopeDevice, shell: true, optional: true,
		read: func(ctx context.Context, a *Appium, _ string) (map[string]float64, error) {
			out, err := a.shell(ctx, "dumpsys", "thermalservice")
			if err != nil {
				return nil, err
			}
			temp, err := parseThermalService(out)
			if err != nil {
				return nil, err
			}
			return map[string]float64{protocol.DeviceMetricBatteryTempC: temp}, nil
		},
	}
)

// androidSources lists each metric's sources on Android, in the order
// they are tried.
var androidSources = map[string][]*metricSource{
	// top first: cpuinfo is a minutes-long average that lists only apps
	// that used CPU (on the lab, Settings showed 0.0% just after being
	// driven), so it is the source only where top cannot run.
	protocol.DeviceMetricCPUPct: {shellTopSource, perfCPUSource},
	// The shell source by pid when Appium's (by package name) fails.
	protocol.DeviceMetricMemPSSMB:       {perfMemorySource, shellMeminfoSource},
	protocol.DeviceMetricBatteryPct:     {batteryInfoSource, perfBatterySource},
	protocol.DeviceMetricBatteryTempC:   {shellThermalSource},
	protocol.DeviceMetricNetRxBytes:     {perfNetworkSource},
	protocol.DeviceMetricNetTxBytes:     {perfNetworkSource},
	protocol.DeviceMetricJankyFramesPct: {shellGfxinfoSource},
	protocol.DeviceMetricFrameP90Ms:     {shellGfxinfoSource},
}

// iosSources: XCUITest's batteryInfo is the only Appium source tried on iOS
// (a simulator answers no level). Checked on a simulated iPad, never on a
// real one.
var iosSources = map[string][]*metricSource{
	protocol.DeviceMetricBatteryPct: {batteryInfoSource},
}

// providerSource reads the provider's own metrics API (the
// deviceprovider.MetricsReader seam); no provider has one yet.
func providerSource(reader deviceprovider.MetricsReader) *metricSource {
	return &metricSource{
		id: "provider metrics API", optional: true, partial: true,
		read: func(ctx context.Context, a *Appium, _ string) (map[string]float64, error) {
			return reader.ReadMetrics(ctx, a.record, protocol.DeviceMetricNames)
		},
	}
}

// shell runs a command on the device through Appium's mobile: shell.
func (a *Appium) shell(ctx context.Context, command string, args ...string) (string, error) {
	var out string
	err := a.driver.execute(ctx, a.session, "mobile: shell", []any{map[string]any{"command": command, "args": args}}, &out)
	return out, err
}

// memoryInfoFoundNoProcess reports getPerformanceData memoryinfo failing
// because the app has no process: Appium runs dumpsys meminfo for the
// package and filters its lines, and with no process the filter finds
// nothing. Seen on the lab's Android 16 emulator (Appium 3.9.1) with the
// app stopped: "Error executing adbExec. Original error: 'Command '... shell
// dumpsys meminfo "'com.android.settings'" | grep -E "'Native|Dalvik|EGL|
// GL|TOTAL'"' exited with code 1'; Command output: <empty>". A package that
// is not installed answers the same.
func memoryInfoFoundNoProcess(err error) bool {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return false
	}
	return strings.Contains(failure.message, "dumpsys meminfo") && strings.Contains(failure.message, "exited with code 1")
}

// pidofFoundNoProcess reports pidof finding no process of that name: it
// exits 1 with no output, which Appium answers as "Cannot execute the
// 'pidof' shell command. Original error: Command '... shell pidof <name>'
// exited with code 1. StdOut: . StdErr: " (lab, Appium 3.9.1), with
// nothing after StdErr.
func pidofFoundNoProcess(err error) bool {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return false
	}
	// Empty output and error: an adb failure (device offline) says why
	// after StdErr.
	return strings.Contains(failure.message, "pidof") && strings.Contains(failure.message, "exited with code 1") &&
		strings.HasSuffix(strings.TrimSpace(failure.message), "StdOut: . StdErr:")
}

// firstPid is the first process id pidof answered (a name normally has
// one process; pidof lists every process of that exact name).
func firstPid(out string) string {
	for _, field := range strings.Fields(out) {
		if _, err := strconv.ParseUint(field, 10, 32); err == nil {
			return field
		}
	}
	return ""
}

// parseMeminfoTotalPss reads the app's total PSS in kilobytes from dumpsys
// meminfo <pid>: the "TOTAL PSS:" line, else the first figure of the
// "TOTAL" row of the table. The answer must be the section for that pid
// ("** MEMINFO in pid <pid> [<process>] **"); "No process found for: <pid>"
// (the process ended since pidof) is the app not running. Figures may carry
// thousands separators.
func parseMeminfoTotalPss(out, pid, app string) (float64, error) {
	if strings.Contains(out, "No process found for") {
		return 0, errNoAppProcess
	}
	header := "** MEMINFO in pid " + pid + " "
	if !strings.Contains(out, header) {
		return 0, fmt.Errorf("dumpsys meminfo %s answered no section for pid %s (%s)", pid, pid, app)
	}
	figure := func(text string) (float64, bool) {
		fields := strings.Fields(text)
		if len(fields) == 0 {
			return 0, false
		}
		value, err := strconv.ParseFloat(strings.TrimSuffix(strings.ReplaceAll(fields[0], ",", ""), "K"), 64)
		if err != nil || value < 0 || math.IsInf(value, 0) || math.IsNaN(value) {
			return 0, false
		}
		return value, true
	}
	var row float64
	rowFound := false
	scanner := bufio.NewScanner(strings.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if rest, ok := strings.CutPrefix(line, "TOTAL PSS:"); ok {
			if value, ok := figure(rest); ok {
				return value, nil
			}
		}
		if rest, ok := strings.CutPrefix(line, "TOTAL "); ok && !rowFound && !strings.Contains(rest, ":") {
			if value, ok := figure(rest); ok {
				row, rowFound = value, true
			}
		}
	}
	if rowFound {
		return row, nil
	}
	return 0, fmt.Errorf("dumpsys meminfo %s answered no TOTAL PSS for %s", pid, app)
}

// cpuInfoFoundNoRow reports getPerformanceData cpuinfo finding no row for
// the app. Appium (appium-android-driver getCPUInfo) runs dumpsys cpuinfo
// and matches the app's "<pid>/<package>: x% user + y% kernel" line; with
// none it throws "Unable to parse cpu usage data for '<package>'. Check the
// server log for more details". dumpsys cpuinfo lists only processes that
// used CPU in its window (minutes long), so this is the app not running, or
// idle: on the lab's Android 16 emulator the idle Settings app had no row
// while running, and none after am force-stop.
func cpuInfoFoundNoRow(err error, app string) bool {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return false
	}
	return strings.Contains(failure.message, "Unable to parse cpu usage data for '"+app+"'")
}

// perfTable is what getPerformanceData answers: a header row and value
// rows, the values strings or null.
type perfTable struct {
	header []string
	rows   [][]string
}

func (a *Appium) performanceData(ctx context.Context, app, dataType string) (perfTable, error) {
	var raw [][]any
	if err := a.driver.execute(ctx, a.session, "mobile: getPerformanceData", []any{map[string]any{"packageName": app, "dataType": dataType}}, &raw); err != nil {
		if dataType == "memoryinfo" && memoryInfoFoundNoProcess(err) || dataType == "cpuinfo" && cpuInfoFoundNoRow(err, app) {
			return perfTable{}, errNoAppProcess
		}
		return perfTable{}, err
	}
	return parsePerfTable(raw, dataType)
}

func parsePerfTable(raw [][]any, dataType string) (perfTable, error) {
	if len(raw) < 2 {
		return perfTable{}, fmt.Errorf("getPerformanceData %s answered no data", dataType)
	}
	cell := func(value any) string {
		switch typed := value.(type) {
		case string:
			return strings.TrimSpace(typed)
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		}
		return ""
	}
	table := perfTable{}
	for _, name := range raw[0] {
		table.header = append(table.header, cell(name))
	}
	for _, row := range raw[1:] {
		values := make([]string, len(row))
		for i, value := range row {
			values[i] = cell(value)
		}
		table.rows = append(table.rows, values)
	}
	return table, nil
}

func (t perfTable) column(names ...string) int {
	for i, name := range t.header {
		for _, want := range names {
			if name == want {
				return i
			}
		}
	}
	return -1
}

// number reads a column of the first value row.
func (t perfTable) number(name string) (float64, error) {
	index := t.column(name)
	if index < 0 || index >= len(t.rows[0]) {
		return 0, fmt.Errorf("getPerformanceData answered no %s", name)
	}
	value, err := strconv.ParseFloat(t.rows[0][index], 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("getPerformanceData answered %s %q, not a number", name, t.rows[0][index])
	}
	return value, nil
}

// networkTotals sums the received and sent bytes of every bucket of every
// network. Appium's parser also answers lines that are not buckets (their
// first column is not a bucket start time); those are left out.
func networkTotals(table perfTable) (map[string]float64, error) {
	start := table.column("st", "bucketStart")
	rx := table.column("rb", "rxBytes")
	tx := table.column("tb", "txBytes")
	if start < 0 || rx < 0 || tx < 0 {
		return nil, fmt.Errorf("getPerformanceData networkinfo has no bucket start, rb or tb column")
	}
	var received, sent float64
	buckets := 0
	for _, row := range table.rows {
		if max(start, rx, tx) >= len(row) {
			continue
		}
		if _, err := strconv.ParseUint(row[start], 10, 64); err != nil {
			continue
		}
		r, rxErr := strconv.ParseFloat(row[rx], 64)
		t, txErr := strconv.ParseFloat(row[tx], 64)
		if rxErr != nil || txErr != nil {
			continue
		}
		received += r
		sent += t
		buckets++
	}
	if buckets == 0 {
		// No traffic recorded yet: no totals to start the deltas from.
		return map[string]float64{}, nil
	}
	return map[string]float64{protocol.DeviceMetricNetRxBytes: received, protocol.DeviceMetricNetTxBytes: sent}, nil
}

// topCPUTotal is top's header naming the CPU total, "400%cpu" on four
// cores.
var topCPUTotal = regexp.MustCompile(`^\s*(\d+)%cpu\b`)

// parseAndroidTop reads the app's CPU from one batch run of toybox top:
// the %CPU of the process whose command line is the app's package (its main
// process), as a share of the whole device: top counts 100 per core, so its
// figure is divided by the core count, and 100 means every core is busy.
func parseAndroidTop(out, app string) (float64, error) {
	cores := 0.0
	cpuColumn, argsColumn, columns := -1, -1, 0
	scanner := bufio.NewScanner(strings.NewReader(out))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if match := topCPUTotal.FindStringSubmatch(line); match != nil {
			total, _ := strconv.ParseFloat(match[1], 64)
			cores = total / 100
			continue
		}
		fields := strings.Fields(strings.NewReplacer("[", " ", "]", " ").Replace(line))
		if cpuColumn < 0 {
			if len(fields) > 0 && fields[0] == "PID" {
				for i, name := range fields {
					switch name {
					case "%CPU":
						cpuColumn = i
					case "ARGS", "CMDLINE", "NAME", "CMD":
						argsColumn = i
					}
				}
				columns = len(fields)
				if cpuColumn < 0 || argsColumn != columns-1 {
					return 0, fmt.Errorf("top's header has no %%CPU column or does not end with the command")
				}
			}
			continue
		}
		fields = strings.Fields(line)
		if len(fields) < columns {
			continue
		}
		command := strings.Join(fields[argsColumn:], " ")
		if command != app && !strings.HasPrefix(command, app+" ") {
			continue
		}
		pct, err := strconv.ParseFloat(fields[cpuColumn], 64)
		if err != nil {
			return 0, fmt.Errorf("top shows %%CPU %q for %s", fields[cpuColumn], app)
		}
		if cores <= 0 {
			return 0, fmt.Errorf("top's header names no CPU total")
		}
		return pct / cores, nil
	}
	if cpuColumn < 0 {
		return 0, fmt.Errorf("top answered no process table")
	}
	return 0, errNoAppProcess
}

// gfxStats are the app's frame statistics since they were last reset.
type gfxStats struct {
	frames   int
	jankyPct float64
	p90Ms    float64
}

var (
	gfxSection  = regexp.MustCompile(`^\*\* Graphics info for pid \d+ \[([^\]]+)\] \*\*`)
	gfxFrames   = regexp.MustCompile(`^Total frames rendered:\s*(\d+)`)
	gfxJanky    = regexp.MustCompile(`^Janky frames:\s*\d+\s*\(([\d.]+)%\)`)
	gfxP90      = regexp.MustCompile(`^90th percentile:\s*([\d.]+)ms`)
	gfxNoTarget = regexp.MustCompile(`^No process found for:`)
)

// parseGfxinfo reads the app's own section of dumpsys gfxinfo: frames
// rendered, the janky share (the current measure, not the legacy one) and
// the 90th percentile frame time.
func parseGfxinfo(out, app string) (gfxStats, error) {
	var stats gfxStats
	inApp, seen := false, false
	sawFrames, sawJanky, sawP90 := false, false, false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if gfxNoTarget.MatchString(line) {
			return gfxStats{}, errNoAppProcess
		}
		if match := gfxSection.FindStringSubmatch(line); match != nil {
			if seen {
				break
			}
			inApp = match[1] == app
			seen = inApp
			continue
		}
		if !inApp {
			continue
		}
		if match := gfxFrames.FindStringSubmatch(line); match != nil {
			stats.frames, _ = strconv.Atoi(match[1])
			sawFrames = true
		} else if match := gfxJanky.FindStringSubmatch(line); match != nil {
			stats.jankyPct, _ = strconv.ParseFloat(match[1], 64)
			sawJanky = true
		} else if match := gfxP90.FindStringSubmatch(line); match != nil {
			stats.p90Ms, _ = strconv.ParseFloat(match[1], 64)
			sawP90 = true
		}
	}
	if !seen {
		return gfxStats{}, errNoAppProcess
	}
	if !sawFrames || (stats.frames > 0 && (!sawJanky || !sawP90)) {
		return gfxStats{}, fmt.Errorf("dumpsys gfxinfo has no frame statistics for %s", app)
	}
	return stats, nil
}

var thermalTemperature = regexp.MustCompile(`Temperature\{mValue=(-?[\d.]+), mType=(\d+), mName=([^,}]*)`)

// thermalTypeBattery is Android's Temperature.TYPE_BATTERY.
const thermalTypeBattery = "2"

// parseThermalService reads the battery temperature from dumpsys
// thermalservice: the HAL's current reading, else the cached one.
func parseThermalService(out string) (float64, error) {
	var current, cached *float64
	section := ""
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "Temperature") {
			section = trimmed
			continue
		}
		match := thermalTemperature.FindStringSubmatch(trimmed)
		if match == nil || (match[2] != thermalTypeBattery && !strings.EqualFold(strings.TrimSpace(match[3]), "battery")) {
			continue
		}
		value, err := strconv.ParseFloat(match[1], 64)
		if err != nil || math.IsNaN(value) {
			continue
		}
		switch {
		case strings.HasPrefix(section, "Current temperatures") && current == nil:
			current = &value
		case strings.HasPrefix(section, "Cached temperatures") && cached == nil:
			cached = &value
		}
	}
	if current != nil {
		return *current, nil
	}
	if cached != nil {
		return *cached, nil
	}
	return 0, fmt.Errorf("dumpsys thermalservice reports no battery temperature")
}
