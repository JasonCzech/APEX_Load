package api

import (
	"cmp"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The "Device experience" section (MP7.1): its view, which every format
// renders from (the HTML template, the PDF lines, the CSV rows, the deck's
// tables and the document charts), so the numbers agree in each.

const reportSectionDeviceExperience = "device_experience"

// deviceExperienceNotAvailable states a value with no source and why.
func deviceExperienceNotAvailable(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "not available"
	}
	return "not available: " + reason
}

type deviceExperienceLink struct {
	Label string
	URL   string
}

// deviceExperienceCell is one table cell: its text (what every format
// prints) and, in the HTML, its links.
type deviceExperienceCell struct {
	Text  string
	Links []deviceExperienceLink
	// Span, in the HTML, makes the cell span that many columns (one reason
	// for the three percentiles, or for the share and the target); the
	// cells it covers are Covered and not drawn. The DOCX follows the HTML;
	// the CSV, deck, text PDF and card keep each column's own value.
	Span    int
	Covered bool
}

type deviceExperienceTable struct {
	Caption string
	Columns []string
	Numeric []bool
	// Loose marks the text columns of figures and reasons (app build,
	// network, active span, evidence, sources) that, like the numeric
	// columns, may wrap anywhere when the page is short of room; names and
	// headers wrap only between words and at the breaks HTML() adds, so
	// the table's narrowest width stays within the printed page.
	Loose []bool
	Rows  [][]deviceExperienceCell
	// PDFOmit marks the rows the PDF leaves out (the timing rows past the
	// printed slowest), PDFNote says so; the printed HTML hides them.
	PDFOmit []bool
	PDFNote string
}

// OmittedInPDF says whether the PDF leaves a row out.
func (t deviceExperienceTable) OmittedInPDF(index int) bool {
	return index < len(t.PDFOmit) && t.PDFOmit[index]
}

// deviceExperienceTokenRunes is the longest run of a token the HTML
// leaves without a break opportunity: a name column is at least that wide.
const deviceExperienceTokenRunes = 12

// HTML is the cell's text with break opportunities inside a long token: after
// each separator (a device label such as sdk_gphone64_arm64), before a
// capital that follows a small letter (a step such as VerifyDashboardLoaded)
// and at the latest every deviceExperienceTokenRunes runes, so a narrow name
// column wraps it there rather than overflowing the page.
func (c deviceExperienceCell) HTML() template.HTML {
	var b strings.Builder
	for i, word := range strings.Split(c.Text, " ") {
		if i > 0 {
			b.WriteByte(' ')
		}
		if len([]rune(word)) <= deviceExperienceTokenRunes {
			b.WriteString(template.HTMLEscapeString(word))
			continue
		}
		run := 0
		var previous rune
		for _, r := range word {
			if run > 0 && (run >= deviceExperienceTokenRunes || (unicode.IsUpper(r) && unicode.IsLower(previous))) {
				b.WriteString("<wbr>")
				run = 0
			}
			b.WriteString(template.HTMLEscapeString(string(r)))
			run++
			if strings.ContainsRune("_-/.–", r) {
				b.WriteString("<wbr>")
				run = 0
			}
			previous = r
		}
	}
	return template.HTML(b.String())
}

// TextRows are the table's cells as text.
func (t deviceExperienceTable) TextRows() [][]string {
	rows := make([][]string, len(t.Rows))
	for i, row := range t.Rows {
		rows[i] = make([]string, len(row))
		for j, cell := range row {
			rows[i][j] = cell.Text
		}
	}
	return rows
}

// IsNumeric says whether a column holds numbers.
func (t deviceExperienceTable) IsNumeric(index int) bool {
	return index < len(t.Numeric) && t.Numeric[index]
}

// CellClass is a column's class in the HTML: "num" for numbers, "loose"
// for the other columns that may wrap anywhere.
func (t deviceExperienceTable) CellClass(index int) string {
	switch {
	case t.IsNumeric(index):
		return "num"
	case index < len(t.Loose) && t.Loose[index]:
		return "loose"
	}
	return ""
}

// ClassOf is a cell's class in the HTML: its column's, and "span" for a
// reason in a numeric column (across columns or not), which wraps only
// between words.
func (t deviceExperienceTable) ClassOf(index int, cell deviceExperienceCell) string {
	class := t.CellClass(index)
	if cell.Span > 1 || (t.IsNumeric(index) && deviceExperienceIsReason(cell.Text)) {
		class = strings.TrimSpace(class + " span")
	}
	return class
}

// deviceExperienceIsReason says whether a cell states why a value is
// missing rather than a figure.
func deviceExperienceIsReason(text string) bool {
	return strings.HasPrefix(text, deviceExperienceNotAvailable(""))
}

// spanDeviceExperienceReasons makes a reason repeated in neighbouring
// numeric cells one cell in the HTML, as wide as they are together (the
// three percentiles, the share and the target, CPU avg and max, ...).
func spanDeviceExperienceReasons(row []deviceExperienceCell, numeric []bool) {
	isNumeric := func(i int) bool { return i < len(numeric) && numeric[i] }
	for i := 0; i < len(row); {
		j := i + 1
		if isNumeric(i) && deviceExperienceIsReason(row[i].Text) {
			for j < len(row) && isNumeric(j) && row[j].Text == row[i].Text {
				row[j].Covered = true
				j++
			}
			if j-i > 1 {
				row[i].Span = j - i
			}
		}
		i = j
	}
}

// HeaderHTML is a column's header with the breaks HTML() adds to a long
// token (a zone such as America/Argentina/Buenos_Aires).
func (t deviceExperienceTable) HeaderHTML(index int) template.HTML {
	return deviceExperienceCell{Text: t.Columns[index]}.HTML()
}

// deviceExperienceFiles is one device's kept videos and logs.
type deviceExperienceFiles struct {
	Device string
	Files  []deviceExperienceLink
	More   int
}

type deviceExperienceView struct {
	Absent   string
	Intro    string
	Notes    []string
	Devices  deviceExperienceTable
	Outcomes deviceExperienceTable
	Timings  deviceExperienceTable
	// Commands are the timing rows' command times and timeouts, row for row.
	Commands  deviceExperienceTable
	Resources deviceExperienceTable
	// PrintedTimings are the slowest timing rows (by UI P95) the PDF and
	// the deck print, PrintedNote what they leave out.
	PrintedTimings  deviceExperienceTable
	PrintedCommands deviceExperienceTable
	PrintedNote     string
	Files           []deviceExperienceFiles
	Charts          []reportDocumentChartSpec
	// CSV holds the section's data rows as section, key, metric, value.
	CSV [][4]string
}

// ChartsSVG are the charts as inline SVG, keyed for Word by chart id.
func (view deviceExperienceView) ChartsSVG() []template.HTML {
	return reportSeriesSectionView{Charts: view.Charts}.ChartsSVG()
}

// DeviceExperienceView is the section's view of the report.
func (d *runArchiveHTMLReportData) DeviceExperienceView() deviceExperienceView {
	if d == nil {
		return buildDeviceExperienceView(nil)
	}
	return buildDeviceExperienceView(d.Report)
}

func deviceExperienceApplies(d *runArchiveHTMLReportData) bool {
	return d != nil && d.Report != nil && d.Report.DeviceExperience != nil && (len(d.Report.DeviceExperience.Devices) > 0 || d.Report.DeviceExperience.DevicesOmitted > 0)
}

func buildDeviceExperienceView(report *RunArchiveReport) deviceExperienceView {
	var view deviceExperienceView
	if report == nil || report.DeviceExperience == nil || len(report.DeviceExperience.Devices) == 0 {
		view.Absent = "No device session was recorded for this run."
		return view
	}
	// A report leaves the run's page: it gives APEX's own reasons only.
	experience := plainDeviceExperience(report.DeviceExperience)
	location := reportTimeLocation(report)
	zone := reportZoneName(location)
	view.Intro = "Each device observer's session: the device, what it ran, how fast its screens settled (UI time, from the command being sent to the screen settling; a launch step's is its launch time) and what the app cost the device. Percentiles cover successful runs."
	if isScopedReport(report) {
		view.Notes = append(view.Notes, "The device figures cover the whole run, not the report's window.")
	}
	view.Notes = append(view.Notes, experience.DeviceNotes...)
	view.Notes = append(view.Notes, experience.AppWarnings...)
	view.Notes = append(view.Notes, experience.AvailabilityNotes...)
	view.Notes = append(view.Notes, experience.TimingNotes...)
	if !experience.EvidenceDeletedAt.IsZero() {
		view.Notes = append(view.Notes, "The device video, screenshots and logs were deleted on "+experience.EvidenceDeletedAt.UTC().Format("2006-01-02")+", at the end of their retention. The counts and names below are what the run had kept.")
	}
	if experience.DevicesOmitted > 0 {
		view.Notes = append(view.Notes, fmt.Sprintf("The report lists %d device VUsers; %s left out.", len(experience.Devices), reportCountNoun(int64(experience.DevicesOmitted), "more is", "more are")))
	}
	// The section's bound notes come first (what it leaves out), then the
	// crash remainders and the per-device notes, which grow with the
	// devices: the card keeps only its first notes.
	var later []string
	for _, remainder := range experience.UnattributedCrashes {
		who := "several devices used it"
		if remainder.WithUnlisted {
			who = "device VUsers the report leaves out used it too"
		}
		later = append(later, fmt.Sprintf("The device metrics count %s on %s that no step named (found after a last step or between sessions); %s, so no row includes them.", deviceExperienceCrashText(remainder.Crashes, remainder.NotResponding), remainder.DeviceLabel, who))
	}
	// A file left on an iPad goes before every device's other notes.
	for _, device := range experience.Devices {
		for _, note := range device.Evidence.VideoNotes {
			if strings.HasPrefix(note, deviceprovider.VideoCleanUpPrefix) {
				later = append(later, device.Name+": "+note+".")
			}
		}
	}
	linkBase := strings.TrimSpace(report.DeviceArtifactLinks)

	// Devices and their outcomes.
	view.Devices = deviceExperienceTable{
		Caption: "Devices",
		Columns: []string{"Device", "Status", "Provider", "Model", "OS", "App", "Network", "Active (" + zone + ")"},
		Loose:   []bool{false, false, false, false, false, true, true, true},
	}
	// An iOS session records its window: a column of its own when the run has
	// any.
	hasWindow := slices.ContainsFunc(experience.Devices, func(device DeviceExperienceDevice) bool { return device.WindowSize+device.Orientation != "" })
	if hasWindow {
		view.Devices.Columns = slices.Insert(view.Devices.Columns, 5, "Window (points)")
		view.Devices.Loose = slices.Insert(view.Devices.Loose, 5, true)
	}
	view.Outcomes = deviceExperienceTable{
		Caption: "Device outcomes",
		Columns: []string{"Device", "Steps", "Failed", "Crashes", "Not responding", "Evidence"},
		Numeric: []bool{false, true, true, true, true, false},
		Loose:   []bool{false, false, false, false, false, true},
	}
	text := func(value string) deviceExperienceCell { return deviceExperienceCell{Text: value} }
	csv := func(section, key, metric, value string) {
		view.CSV = append(view.CSV, [4]string{section, key, metric, value})
	}
	for _, device := range experience.Devices {
		status := deviceExperienceStatus(device)
		identity := func(value, reason string) string {
			if !device.Started {
				return reportMissingValue
			}
			if strings.TrimSpace(value) == "" {
				return deviceExperienceNotAvailable(reason)
			}
			return value
		}
		provider := deviceExperienceCell{Text: identity(device.Provider, "not recorded")}
		if device.DashboardURL != "" {
			provider.Links = []deviceExperienceLink{{Label: "Provider dashboard", URL: device.DashboardURL}}
		}
		network := deviceExperienceNotAvailable(device.NetworkUnavailable)
		if len(device.Networks) > 0 {
			network = strings.Join(device.Networks, ", ")
		}
		appBuild := deviceExperienceAppText(device)
		active := deviceExperienceNotAvailable("no step ran")
		if !device.FirstStepAt.IsZero() {
			active = device.FirstStepAt.In(location).Format("15:04:05") + "–" + device.LastStepAt.In(location).Format("15:04:05")
		}
		model := identity(device.Model, "not reported")
		if label := deviceKindText(device.DeviceKind); label != "" {
			model += " (" + label + ")"
		}
		osName := identity(deviceOSText(device.OS, device.Model), "not reported")
		window := identity(deviceWindowText(device.WindowSize, device.Orientation), "not reported")
		row := []deviceExperienceCell{
			text(device.Name), text(status), provider, text(model), text(osName), text(appBuild), text(network), text(active),
		}
		if hasWindow {
			row = slices.Insert(row, 5, text(window))
		}
		view.Devices.Rows = append(view.Devices.Rows, row)
		crashes, notResponding := deviceExperienceNotAvailable(device.CrashesUnavailable), deviceExperienceNotAvailable(cmp.Or(device.NotRespondingUnavailable, device.CrashesUnavailable))
		if device.Crashes != nil {
			crashes = formatReportCount(*device.Crashes)
		}
		if device.NotResponding != nil {
			notResponding = formatReportCount(*device.NotResponding)
		}
		evidence := deviceExperienceEvidenceText(device.Evidence)
		view.Outcomes.Rows = append(view.Outcomes.Rows, []deviceExperienceCell{
			text(device.Name), text(formatReportCount(device.Steps)), text(formatReportCount(device.FailedSteps)), text(crashes), text(notResponding), text(evidence),
		})
		if len(device.Evidence.Files) > 0 {
			files := deviceExperienceFiles{Device: device.Name, More: device.Evidence.FilesOmitted}
			for _, file := range device.Evidence.Files {
				link := deviceExperienceLink{Label: file.Name}
				if linkBase != "" {
					link.URL = linkBase + url.PathEscape(file.Name)
				}
				files.Files = append(files.Files, link)
			}
			view.Files = append(view.Files, files)
		}
		if len(device.OtherLabels) > 0 {
			later = append(later, fmt.Sprintf("%s: the VUser's session was renewed on another device (%s); the row describes its latest session.", device.Name, strings.Join(device.OtherLabels, ", ")))
		}
		if len(device.ParallelLabels) > 0 {
			later = append(later, fmt.Sprintf("%s: the VUser's parallel branches drove other devices at the same time (%s); the row's counts include their steps.", device.Name, strings.Join(device.ParallelLabels, ", ")))
		}
		if device.CrashesClosedFromOutside > 0 {
			later = append(later, fmt.Sprintf("%s: %d of the crashes counted %s the app being closed from outside, not by itself.", device.Name, device.CrashesClosedFromOutside, pluralWas(device.CrashesClosedFromOutside)))
		}
		// A temperature that was read and was not high is said too (a high or
		// unread one already has its own note).
		if deviceKindText(device.DeviceKind) != deviceSimulatorText && device.ThermalStart != "" && device.ThermalEnd != "" && !deviceWasHot(device) {
			later = append(later, device.Name+": temperature "+deviceThermalText(device.ThermalStart, device.ThermalEnd)+".")
		}
		if device.PixelsNote != "" {
			later = append(later, device.Name+": "+device.PixelsNote)
		}
		for _, note := range device.Evidence.VideoNotes {
			if !strings.HasPrefix(note, deviceprovider.VideoCleanUpPrefix) {
				later = append(later, device.Name+": "+note+".")
			}
		}
		if device.CrashesFromMetrics+device.NotRespondingFromMetrics > 0 {
			later = append(later, fmt.Sprintf("%s: %s no step named (found after its last step or between sessions) %s counted from the device metrics.", device.Name, deviceExperienceCrashText(device.CrashesFromMetrics, device.NotRespondingFromMetrics), pluralVerb(device.CrashesFromMetrics+device.NotRespondingFromMetrics)))
		}

		const section = "device_experience_device"
		key := device.Name
		csv(section, key, "group", device.Group)
		csv(section, key, "vuser_id", fmt.Sprint(device.VUserID))
		csv(section, key, "status", status)
		csv(section, key, "provider", identity(device.Provider, "not recorded"))
		csv(section, key, "dashboard_url", device.DashboardURL)
		csv(section, key, "device_label", device.DeviceLabel)
		csv(section, key, "model", model)
		csv(section, key, "os", osName)
		if hasWindow {
			csv(section, key, "window", window)
		}
		for _, known := range [][2]string{{"device_kind", device.DeviceKind}, {"thermal_start", deviceThermalCSV(device.DeviceKind, device.ThermalStart)}, {"thermal_end", deviceThermalCSV(device.DeviceKind, device.ThermalEnd)}} {
			if known[1] != "" {
				csv(section, key, known[0], known[1])
			}
		}
		csv(section, key, "app", appBuild)
		csv(section, key, "app_id", deviceExperienceAppValue(device, device.AppID))
		csv(section, key, "app_version", deviceExperienceAppValue(device, device.AppVersion))
		csv(section, key, "app_build", deviceExperienceAppValue(device, device.AppBuild))
		csv(section, key, "app_source", deviceExperienceAppValue(device, device.AppSource))
		csv(section, key, "network", network)
		csv(section, key, "first_step_at", formatPDFTime(device.FirstStepAt))
		csv(section, key, "last_step_at", formatPDFTime(device.LastStepAt))
		csv(section, key, "steps", formatCSVInt(device.Steps))
		csv(section, key, "failed_steps", formatCSVInt(device.FailedSteps))
		csv(section, key, "crashes", deviceExperienceCSVCount(device.Crashes, device.CrashesUnavailable))
		csv(section, key, "not_responding", deviceExperienceCSVCount(device.NotResponding, cmp.Or(device.NotRespondingUnavailable, device.CrashesUnavailable)))
		csv(section, key, "evidence", evidence)
		if device.PixelsNote != "" {
			csv(section, key, "pixels_note", device.PixelsNote)
		}
		if len(device.Evidence.Files) > 0 {
			csv(section, key, "evidence_files", deviceExperienceFilesText(device.Evidence.Files, device.Evidence.FilesOmitted))
		}
	}

	// Timings.
	view.Timings = deviceExperienceTable{
		Caption: "Step timings",
		Columns: []string{"Device", "Step", "Times run", "Failed", "Not timed", "UI P50 (ms)", "UI P90 (ms)", "UI P95 (ms)", "Within target", "Target (ms)", "Launch"},
		Numeric: []bool{false, false, true, true, true, true, true, true, true, true, false},
	}
	// The runs whose screen was already there before the command have a
	// column of their own when the run has any.
	alreadyThere := slices.ContainsFunc(experience.Timings, func(timing DeviceExperienceTiming) bool { return timing.ReadyBeforeTap > 0 })
	if alreadyThere {
		view.Timings.Columns = slices.Insert(view.Timings.Columns, 5, "Screen already there")
		view.Timings.Numeric = slices.Insert(view.Timings.Numeric, 5, true)
	}
	// The command times and timeouts have a table of their own, row for row
	// beside the UI times: in one table they would not fit a printed page.
	hasCommands := slices.ContainsFunc(experience.Timings, func(timing DeviceExperienceTiming) bool { return timing.CommandP50Ms != nil || timing.TimedOut > 0 })
	if hasCommands {
		view.Commands = deviceExperienceTable{
			Caption: "Step command times and timeouts",
			Columns: []string{"Device", "Step", "Timed out", "UI P50 (ms)", "UI P90 (ms)", "Command P50 (ms)", "Command P90 (ms)"},
			Numeric: []bool{false, false, true, true, true, true, true},
		}
	}
	for _, timing := range experience.Timings {
		percentile := func(value *float64) string {
			if value == nil {
				return deviceExperienceNotAvailable(timing.UIUnavailable)
			}
			prefix := ""
			if timing.PercentileQuality != "" {
				prefix = "≈"
			}
			return prefix + strings.TrimSuffix(formatReportMs(*value), " ms")
		}
		within, target := deviceExperienceNotAvailable(timing.TargetUnavailable), deviceExperienceNotAvailable(timing.TargetUnavailable)
		if timing.WithinTargetPct != nil {
			within = deviceExperienceFloat(*timing.WithinTargetPct, 1) + "%"
		}
		if timing.TargetMs != nil {
			target = strings.TrimSuffix(formatReportMs(*timing.TargetMs), " ms")
		}
		launch := deviceExperienceLaunchText(timing)
		commandReason := deviceExperienceCommandReason(timing)
		command := func(value *float64) string {
			if value == nil {
				return deviceExperienceNotAvailable(commandReason)
			}
			return percentile(value)
		}
		row := []deviceExperienceCell{
			text(timing.Device), text(timing.Step), text(formatReportCount(timing.Count)), text(formatReportCount(timing.Failed)), text(formatReportCount(timing.NoUITime)),
			text(percentile(timing.UIP50Ms)), text(percentile(timing.UIP90Ms)), text(percentile(timing.UIP95Ms)), text(within), text(target), text(launch),
		}
		if alreadyThere {
			row = slices.Insert(row, 5, text(formatReportCount(timing.ReadyBeforeTap)))
		}
		if hasCommands {
			commands := []deviceExperienceCell{
				text(timing.Device), text(timing.Step), text(formatReportCount(timing.TimedOut)),
				text(percentile(timing.UIP50Ms)), text(percentile(timing.UIP90Ms)), text(command(timing.CommandP50Ms)), text(command(timing.CommandP90Ms)),
			}
			spanDeviceExperienceReasons(commands, view.Commands.Numeric)
			view.Commands.Rows = append(view.Commands.Rows, commands)
		}
		spanDeviceExperienceReasons(row, view.Timings.Numeric)
		view.Timings.Rows = append(view.Timings.Rows, row)
		const section = "device_experience_timing"
		key := timing.Device + " / " + timing.Step
		csv(section, key, "runs", formatCSVInt(timing.Count))
		csv(section, key, "failed", formatCSVInt(timing.Failed))
		csv(section, key, "timed_out", formatCSVInt(timing.TimedOut))
		csv(section, key, "no_ui_time", formatCSVInt(timing.NoUITime))
		if alreadyThere {
			csv(section, key, "ready_before_tap", formatCSVInt(timing.ReadyBeforeTap))
		}
		csv(section, key, "ui_p50_ms", deviceExperienceCSVFloat(timing.UIP50Ms, timing.UIUnavailable))
		csv(section, key, "ui_p90_ms", deviceExperienceCSVFloat(timing.UIP90Ms, timing.UIUnavailable))
		csv(section, key, "ui_p95_ms", deviceExperienceCSVFloat(timing.UIP95Ms, timing.UIUnavailable))
		csv(section, key, "command_p50_ms", deviceExperienceCSVFloat(timing.CommandP50Ms, commandReason))
		csv(section, key, "command_p90_ms", deviceExperienceCSVFloat(timing.CommandP90Ms, commandReason))
		quality := deviceExperienceNotAvailable(timing.UIUnavailable)
		if timing.UIP50Ms != nil {
			quality = reportCSVPercentileQuality(timing.PercentileQuality)
		}
		csv(section, key, "percentile_quality", quality)
		csv(section, key, "within_target_pct", deviceExperienceCSVFloat(timing.WithinTargetPct, timing.TargetUnavailable))
		csv(section, key, "judged", formatCSVInt(timing.Judged))
		csv(section, key, "target_ms", deviceExperienceCSVFloat(timing.TargetMs, timing.TargetUnavailable))
		csv(section, key, "launch", launch)
	}
	if experience.TimingsOmittedRuns > 0 {
		view.Notes = append(view.Notes, fmt.Sprintf("%s of device and step rows past the report's %d %s not timed.", reportCountNoun(experience.TimingsOmittedRuns, "run", "runs"), deviceExperienceMaxTimings, pluralVerb(experience.TimingsOmittedRuns)))
	}
	view.PrintedTimings, view.PrintedCommands = view.Timings, view.Commands
	if len(experience.Timings) > deviceExperiencePrintedTimings {
		order := make([]int, len(experience.Timings))
		for i := range order {
			order[i] = i
		}
		p95 := func(i int) float64 {
			if value := experience.Timings[i].UIP95Ms; value != nil {
				return *value
			}
			return math.Inf(-1)
		}
		// A step that timed out, or has no time and failed, is printed before
		// the slowest: its slowest runs are in no percentile.
		troubled := func(i int) int64 {
			timing := experience.Timings[i]
			if timing.TimedOut > 0 || timing.UIP95Ms == nil && timing.Failed > 0 {
				return max(timing.Failed, timing.TimedOut)
			}
			return 0
		}
		sort.SliceStable(order, func(i, j int) bool {
			a, b := troubled(order[i]), troubled(order[j])
			if (a > 0) != (b > 0) {
				return a > 0
			}
			if a != b {
				return a > b
			}
			return p95(order[i]) > p95(order[j])
		})
		order = order[:deviceExperiencePrintedTimings]
		sort.Ints(order)
		printed := view.Timings
		printed.Rows = make([][]deviceExperienceCell, 0, len(order))
		view.Timings.PDFOmit = make([]bool, len(view.Timings.Rows))
		for i := range view.Timings.PDFOmit {
			view.Timings.PDFOmit[i] = true
		}
		for _, index := range order {
			printed.Rows = append(printed.Rows, view.Timings.Rows[index])
			view.Timings.PDFOmit[index] = false
		}
		printed.Caption = fmt.Sprintf("Step timings (%d rows: time-outs and all-failed steps first, then the slowest by UI P95)", deviceExperiencePrintedTimings)
		view.PrintedTimings = printed
		if hasCommands {
			// The same rows as the printed timings.
			commands := view.Commands
			commands.Rows = make([][]deviceExperienceCell, 0, len(order))
			for _, index := range order {
				commands.Rows = append(commands.Rows, view.Commands.Rows[index])
			}
			commands.Caption = fmt.Sprintf("Step command times and timeouts (%d rows: time-outs and all-failed steps first, then the slowest by UI P95)", deviceExperiencePrintedTimings)
			view.PrintedCommands = commands
			view.Commands.PDFOmit = view.Timings.PDFOmit
		}
		view.PrintedNote = fmt.Sprintf("%d of %d device and step rows are printed: those with time-outs or no successful time first, then the slowest by UI P95. The CSV export lists every row.", deviceExperiencePrintedTimings, len(experience.Timings))
		view.Timings.PDFNote = view.PrintedNote
	}

	// Resources.
	view.Resources = deviceExperienceTable{
		Caption: "Device resources",
		Columns: []string{"Device", "Samples", "CPU avg (%)", "CPU max (%)", "Memory max (MiB)", "Memory growth (MiB)", "Battery drop (points)", "Janky frames (%)", "Sources"},
		Numeric: []bool{false, true, true, true, true, true, true, true, false},
		Loose:   []bool{false, false, false, false, false, false, false, false, true},
	}
	if experience.ResourcesUnavailable != "" {
		view.Notes = append(view.Notes, "Device resources: "+deviceExperienceNotAvailable(experience.ResourcesUnavailable)+".")
	}
	for _, resource := range experience.Resources {
		value := func(v DeviceExperienceValue, decimals int) string {
			if v.Value == nil {
				return deviceExperienceNotAvailable(v.Unavailable)
			}
			return deviceExperienceFloat(*v.Value, decimals)
		}
		sources := deviceExperienceSourcesText(resource.Sources)
		view.Resources.Rows = append(view.Resources.Rows, []deviceExperienceCell{
			text(resource.Device), text(formatReportCount(resource.Samples)), text(value(resource.CPUAvg, 1)), text(value(resource.CPUMax, 1)),
			text(value(resource.MemoryMax, 1)), text(value(resource.MemoryGrow, 1)), text(value(resource.BatteryDrop, 1)), text(value(resource.JankyPct, 1)), text(sources),
		})
		spanDeviceExperienceReasons(view.Resources.Rows[len(view.Resources.Rows)-1], view.Resources.Numeric)
		const section = "device_experience_resource"
		key := resource.Device
		csvValue := func(v DeviceExperienceValue) string { return deviceExperienceCSVFloat(v.Value, v.Unavailable) }
		csv(section, key, "device_label", resource.DeviceLabel)
		csv(section, key, "app_package", resource.AppPackage)
		csv(section, key, "samples", formatCSVInt(resource.Samples))
		csv(section, key, "cpu_avg_pct", csvValue(resource.CPUAvg))
		csv(section, key, "cpu_max_pct", csvValue(resource.CPUMax))
		csv(section, key, "memory_max_mb", csvValue(resource.MemoryMax))
		csv(section, key, "memory_growth_mb", csvValue(resource.MemoryGrow))
		csv(section, key, "battery_drop_points", csvValue(resource.BatteryDrop))
		csv(section, key, "janky_frames_pct", csvValue(resource.JankyPct))
		csv(section, key, "sources", sources)
	}

	// Charts.
	view.Charts = deviceExperienceChartSpecs(experience, location)
	if experience.ChartsOmitted > 0 {
		view.Notes = append(view.Notes, fmt.Sprintf("Charts are drawn for the first %d devices to report a UI time in the run; %s no chart.", deviceExperienceMaxCharts, reportCountNoun(int64(experience.ChartsOmitted), "more device has", "more devices have")))
	}
	view.Notes = append(view.Notes, later...)
	for i, note := range view.Notes {
		view.Notes[i] = strings.Join(strings.Fields(note), " ")
	}
	return view
}

func pluralWas(n int64) string {
	if n == 1 {
		return "was"
	}
	return "were"
}

// deviceOSText is a session's system as a report names it: an iPad's is
// iPadOS.
func deviceOSText(os, model string) string {
	if version, ok := strings.CutPrefix(os, "iOS"); ok && isIPad(model) && (version == "" || strings.HasPrefix(version, " ")) {
		return "iPadOS" + version
	}
	return os
}

func pluralVerb(n int64) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// deviceExperienceAppText names the app build a device opened and where its
// version came from.
func deviceExperienceAppText(device DeviceExperienceDevice) string {
	build := deviceAppBuildText(device.AppVersion, device.AppBuild)
	if build == "" {
		return strings.TrimSpace(device.AppID + " " + deviceExperienceNotAvailable(device.AppBuildUnavailable))
	}
	if source := deviceAppSourceText[device.AppSource]; source != "" {
		build += ", " + source
	}
	return strings.TrimSpace(device.AppID + " " + build)
}

// deviceExperienceAppValue is one value of the device's app for the CSV: a
// value nobody recorded says so, with the reason the build is not known.
func deviceExperienceAppValue(device DeviceExperienceDevice, value string) string {
	return cmp.Or(strings.TrimSpace(value), deviceExperienceNotAvailable(cmp.Or(device.AppBuildUnavailable, "not recorded")))
}

// deviceExperienceStatus is a device's status: it ran (and where else), or
// why its session never started, without the driver's words.
func deviceExperienceStatus(device DeviceExperienceDevice) string {
	if !device.Started {
		return "Never started: " + cmp.Or(plainDeviceFailureReason(device), deviceNoErrorRecorded)
	}
	var also []string
	if len(device.OtherLabels) > 0 {
		also = append(also, "renewed on another device")
	}
	if len(device.ParallelLabels) > 0 {
		also = append(also, "parallel branches on other devices")
	}
	if len(also) > 0 {
		return "Ran (" + strings.Join(also, "; ") + ")"
	}
	return "Ran"
}

// deviceExperienceCrashText states crash and not-responding counts.
func deviceExperienceCrashText(crashes, notResponding int64) string {
	var parts []string
	if crashes > 0 {
		parts = append(parts, reportCountNoun(crashes, "crash", "crashes"))
	}
	if notResponding > 0 {
		parts = append(parts, reportCountNoun(notResponding, "not-responding event", "not-responding events"))
	}
	return strings.Join(parts, " and ")
}

func deviceExperienceEvidenceText(evidence DeviceExperienceEvidence) string {
	if evidence.Unavailable != "" && evidence.Videos+evidence.Screenshots+evidence.Logs == 0 && len(evidence.Omitted) == 0 {
		return deviceExperienceNotAvailable(evidence.Unavailable)
	}
	kept := []string{
		deviceEvidenceKindText(protocol.ArtifactDeviceVideo, int64(evidence.Videos)),
		deviceEvidenceKindText(protocol.ArtifactDeviceScreenshot, int64(evidence.Screenshots)),
		deviceEvidenceKindText(protocol.ArtifactDeviceLog, int64(evidence.Logs)),
	}
	text := strings.Join(kept, ", ")
	if len(evidence.Omitted) > 0 {
		omitted := make([]string, 0, len(evidence.Omitted))
		for _, item := range evidence.Omitted {
			omitted = append(omitted, deviceEvidenceKindText(item.Kind, item.Count)+" ("+deviceEvidenceReasonText(item.Reason)+")")
		}
		text += "; left out: " + strings.Join(omitted, ", ")
	}
	return text
}

// deviceExperienceCommandReason is why a timing row has no command time: the
// reason it has no UI time, whose runs it covers, else that none was recorded.
func deviceExperienceCommandReason(timing DeviceExperienceTiming) string {
	switch {
	case timing.UIP50Ms != nil:
		return "no command time was recorded"
	case timing.Count == timing.Failed:
		return timing.UIUnavailable
	}
	// The runs did record command times (the step panel shows them); they
	// are summarised over the runs with a UI time only.
	return "command times are summarised only over runs with a UI time: " + timing.UIUnavailable
}

func deviceExperienceLaunchText(timing DeviceExperienceTiming) string {
	var parts []string
	if timing.LaunchCold > 0 {
		parts = append(parts, "cold "+formatReportCount(timing.LaunchCold))
	}
	if timing.LaunchWarm > 0 {
		parts = append(parts, "warm "+formatReportCount(timing.LaunchWarm))
	}
	if len(parts) == 0 {
		return reportMissingValue
	}
	return strings.Join(parts, ", ")
}

func deviceExperienceSourcesText(sources []DeviceMetricSourceLabel) string {
	labels := map[string]string{}
	for _, item := range deviceResourceMetrics {
		labels[item.name] = item.label
	}
	parts := make([]string, 0, len(sources))
	for _, source := range sources {
		label := labels[source.Metric]
		if label == "" {
			label = source.Metric
		}
		switch {
		case source.Unavailable != "":
			parts = append(parts, label+": "+deviceExperienceNotAvailable(source.Unavailable))
		case source.Scope != "":
			parts = append(parts, label+": "+source.Source+" ("+source.Scope+")")
		default:
			parts = append(parts, label+": "+source.Source)
		}
	}
	if len(parts) == 0 {
		return deviceExperienceNotAvailable("the sources were not recorded")
	}
	return strings.Join(parts, "; ")
}

func deviceExperienceCSVCount(value *int64, reason string) string {
	if value == nil {
		return deviceExperienceNotAvailable(reason)
	}
	return formatCSVInt(*value)
}

func deviceExperienceCSVFloat(value *float64, reason string) string {
	if value == nil {
		return deviceExperienceNotAvailable(reason)
	}
	return formatCSVFloat(math.Round(*value*1000) / 1000)
}

// deviceExperienceVUsersShare is where the active VUsers' peak sits on a
// device chart's axis: below the top, so the line never hides the slowest
// UI time, which is at the top.
const deviceExperienceVUsersShare = 0.9

// deviceExperienceChartSpecs are the device charts: each device's slowest
// UI time per stretch of the run, with the active VUsers scaled so that
// their peak sits at 90% of the axis (the document charts have one axis; the
// legend states the scale).
func deviceExperienceChartSpecs(experience *RunArchiveDeviceExperience, location *time.Location) []reportDocumentChartSpec {
	if experience == nil {
		return nil
	}
	specs := make([]reportDocumentChartSpec, 0, len(experience.Charts))
	for index, chart := range experience.Charts {
		if len(chart.Points) < 2 {
			continue
		}
		ui := make([]float64, len(chart.Points))
		maxUI := 0.0
		var peak int64
		hasVUsers := false
		for i, point := range chart.Points {
			ui[i] = math.NaN()
			if point.UIMaxMs != nil {
				ui[i] = *point.UIMaxMs
				maxUI = math.Max(maxUI, *point.UIMaxMs)
			}
			if point.ActiveVUsers != nil {
				hasVUsers = true
				peak = max(peak, *point.ActiveVUsers)
			}
		}
		if maxUI <= 0 {
			continue
		}
		series := []reportChartSeries{{Label: "Slowest UI time (ms)", Color: reportChartAccent, Values: ui}}
		if hasVUsers && peak > 0 {
			scale := maxUI * deviceExperienceVUsersShare / float64(peak)
			vusers := make([]float64, len(chart.Points))
			for i, point := range chart.Points {
				vusers[i] = math.NaN()
				if point.ActiveVUsers != nil {
					vusers[i] = float64(*point.ActiveVUsers) * scale
				}
			}
			series = append(series, reportChartSeries{Label: fmt.Sprintf("Active VUsers (peak %s at 90%% of the axis)", formatReportCount(peak)), Color: reportChartAccent2, Values: vusers, Step: true})
		}
		first, last := chart.Points[0].At, chart.Points[len(chart.Points)-1].At
		specs = append(specs, reportDocumentChartSpec{
			ID:         fmt.Sprintf("device-experience-%d", index+1),
			Title:      "UI time against active VUsers: " + chart.Device,
			Unit:       "ms",
			StartLabel: deviceExperienceClock(first, location),
			EndLabel:   deviceExperienceClock(last, location),
			Series:     series,
			Height:     reportChartHeight,
		})
	}
	return specs
}

// deviceExperienceClock is a chart axis time in the report's zone, named as
// the Devices table's Active column names it (the IANA zone, or UTC), so the
// card's chart, drawn in the browser, names it the same way.
func deviceExperienceClock(t time.Time, location *time.Location) string {
	return t.In(location).Format("15:04:05") + " " + reportZoneName(location)
}

// pdfDeviceExperienceLines prints the section: its notes, charts and
// tables (the slowest timing rows).
func pdfDeviceExperienceLines(d *runArchiveHTMLReportData, lines *[]string) {
	view := d.DeviceExperienceView()
	pdfHeading(lines, reportSectionTitle(reportSectionDeviceExperience))
	if view.Absent != "" {
		*lines = append(*lines, view.Absent, "")
		return
	}
	*lines = append(*lines, view.Intro)
	*lines = append(*lines, view.Notes...)
	for _, chart := range view.Charts {
		*lines = append(*lines, reportDocumentChartMarker+chart.ID)
	}
	for _, table := range []deviceExperienceTable{view.Devices, view.Outcomes, view.PrintedTimings, view.PrintedCommands, view.Resources} {
		if len(table.Rows) == 0 {
			continue
		}
		*lines = append(*lines, table.Caption)
		appendDeviceExperiencePDFTable(lines, table)
	}
	if view.PrintedNote != "" {
		*lines = append(*lines, view.PrintedNote)
	}
	*lines = append(*lines, view.FileLines()...)
	*lines = append(*lines, "")
}

// FileLines name each device's kept videos and logs, one line a device.
func (view deviceExperienceView) FileLines() []string {
	lines := make([]string, 0, len(view.Files))
	for _, files := range view.Files {
		names := make([]string, 0, len(files.Files))
		for _, file := range files.Files {
			names = append(names, file.Label)
		}
		line := "Evidence files, " + files.Device + ": " + strings.Join(names, ", ")
		if files.More > 0 {
			line += fmt.Sprintf(" and %d more", files.More)
		}
		lines = append(lines, line+".")
	}
	return lines
}

// lightDeviceExperienceLines are the light HTML tab's lines: the outcomes
// and resources first, then the timing rows slowest first by UI P95, then
// the devices, so the tab's line bound cuts what matters least (and says
// so).
func lightDeviceExperienceLines(d *runArchiveHTMLReportData, lines *[]string) {
	view := d.DeviceExperienceView()
	pdfHeading(lines, reportSectionTitle(reportSectionDeviceExperience))
	if view.Absent != "" {
		*lines = append(*lines, view.Absent)
		return
	}
	*lines = append(*lines, view.Intro)
	*lines = append(*lines, view.Notes...)
	timings := view.Timings
	timings.Caption = "Step timings, slowest first by UI P95"
	timings.Rows = slices.Clone(timings.Rows)
	if experience := d.Report.DeviceExperience; experience != nil && len(experience.Timings) == len(timings.Rows) {
		order := make([]int, len(timings.Rows))
		for i := range order {
			order[i] = i
		}
		p95 := func(i int) float64 {
			if value := experience.Timings[i].UIP95Ms; value != nil {
				return *value
			}
			return math.Inf(-1)
		}
		sort.SliceStable(order, func(i, j int) bool { return p95(order[i]) > p95(order[j]) })
		for i, index := range order {
			timings.Rows[i] = view.Timings.Rows[index]
		}
		if len(view.Commands.Rows) == len(order) {
			commands := view.Commands
			commands.Rows = slices.Clone(commands.Rows)
			for i, index := range order {
				commands.Rows[i] = view.Commands.Rows[index]
			}
			view.Commands = commands
		}
	}
	for _, table := range []deviceExperienceTable{view.Outcomes, view.Resources, timings, view.Devices, view.Commands} {
		if len(table.Rows) == 0 {
			continue
		}
		*lines = append(*lines, table.Caption)
		appendDeviceExperiencePDFTable(lines, table)
	}
}

func appendDeviceExperiencePDFTable(lines *[]string, table deviceExperienceTable) {
	cells := make([]string, 0, len(table.Columns))
	for _, column := range table.Columns {
		cells = append(cells, reportPDFCell(column))
	}
	*lines = append(*lines, "|"+strings.Join(cells, "|")+"|")
	for _, row := range table.TextRows() {
		cells = cells[:0]
		for _, cell := range row {
			cells = append(cells, reportPDFCell(cell))
		}
		*lines = append(*lines, "|"+strings.Join(cells, "|")+"|")
	}
}

// csvDeviceExperienceRows writes every row of every table.
func csvDeviceExperienceRows(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
	view := d.DeviceExperienceView()
	if view.Absent != "" {
		return csvNote(write, reportSectionDeviceExperience, view.Absent)
	}
	for _, note := range view.Notes {
		if err := csvNote(write, reportSectionDeviceExperience, note); err != nil {
			return err
		}
	}
	for _, row := range view.CSV {
		if err := write(row[0], row[1], row[2], row[3]); err != nil {
			return err
		}
	}
	return nil
}

// pptxDeviceExperienceTables are the deck's tables: the PDF's (the slowest
// timing rows).
func pptxDeviceExperienceTables(view deviceExperienceView) []pptxTable {
	var tables []pptxTable
	for _, source := range []deviceExperienceTable{view.Devices, view.Outcomes, view.PrintedTimings, view.PrintedCommands, view.Resources} {
		if len(source.Rows) == 0 {
			continue
		}
		table := pptxTable{Caption: source.Caption, Columns: source.Columns, Numeric: make([]bool, len(source.Columns)), Rows: source.TextRows()}
		copy(table.Numeric, source.Numeric)
		table.RowNoun, table.RowsNoun = "row", "rows"
		tables = append(tables, table)
	}
	return tables
}

// reportDeviceArtifactLinks is the device artifact route's prefix a
// composed export links the device evidence files to: only for a requester
// who may download them (editor access) while they are kept, and only when
// the app's address is known; empty otherwise, and the export names them.
func (s *Server) reportDeviceArtifactLinks(r *http.Request, record *storage.RunArchiveRecord, report *RunArchiveReport) string {
	if s == nil || r == nil || record == nil || report == nil || report.DeviceExperience == nil {
		return ""
	}
	testID := strings.TrimSpace(record.TestID)
	test, ok := s.archiveDomainService().GetTest(testID)
	if !ok || test == nil || !s.canDownloadBrowserHAR(r, test.ProjectID) {
		return ""
	}
	if !report.DeviceExperience.EvidenceDeletedAt.IsZero() || deviceEvidenceExpired(deviceEvidenceExpiresAt(s.deviceEvidenceRetentionSettings(), test, record)) {
		return ""
	}
	reportURL, err := s.confluenceReportURL(r, testID)
	if err != nil {
		return ""
	}
	base, _, found := strings.Cut(reportURL, "/#/report/")
	if !found {
		return ""
	}
	return base + "/api/v1/tests/" + url.PathEscape(testID) + "/archive/device/artifacts/"
}
