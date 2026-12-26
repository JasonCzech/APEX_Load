package api

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// EX6.1: the cards compared table by table with their fallback sections'
// CSV (report_parity_test.go dispatches to these). A snapshot fact, table or
// column the comparison does not read must have a reason in
// reportParityColumnAllowList, keyed "fact: <label>", "table: <caption>",
// "row: <first cell>" or the column's label.

// blockParityTable is one snapshot table as the golden holds it.
type blockParityTable struct {
	Caption string     `json:"caption,omitempty"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// parityCSVByKey indexes one CSV section's rows: key → metric → value.
func parityCSVByKey(rows []parityCSVRow, section string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, row := range rows {
		if row.Section != section {
			continue
		}
		if out[row.Key] == nil {
			out[row.Key] = map[string]string{}
		}
		out[row.Key][row.Metric] = row.Value
	}
	return out
}

// parityCSVKeys are a section's keys in the order the CSV writes them.
func parityCSVKeys(rows []parityCSVRow, section string) []string {
	var keys []string
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Section == section && !seen[row.Key] {
			seen[row.Key] = true
			keys = append(keys, row.Key)
		}
	}
	return keys
}

func parityAllowed(card, part string) bool {
	return strings.TrimSpace(reportParityColumnAllowList[card][part]) != ""
}

// parityTables returns the snapshot's tables by caption; every table must be
// one the caller compares or have an allow-list reason.
func parityTables(t *testing.T, c parityCase, card string, snapshot blockParitySnapshot, compared ...string) map[string]blockParityTable {
	t.Helper()
	wanted := reportSectionSet(compared)
	out := map[string]blockParityTable{}
	for _, table := range snapshot.Tables {
		if _, ok := wanted[table.Caption]; !ok && !parityAllowed(card, "table: "+table.Caption) {
			t.Errorf("%s: %s table %q has no comparison and no allow-list reason", c.Name, card, table.Caption)
		}
		out[table.Caption] = table
	}
	return out
}

// parityFactMatch reads one fact against the CSV; ok false names what the
// CSV holds.
type parityFactMatch func(value string) (ok bool, csv string)

func parityFactNumber(csv string) parityFactMatch {
	return func(value string) (bool, string) { return parityMatches(value, csv), csv }
}

// compareParityFacts compares each fact with its matcher; a fact with none
// must be allow-listed.
func compareParityFacts(t *testing.T, c parityCase, card string, facts []SnapshotFact, matchers map[string]parityFactMatch) {
	t.Helper()
	for _, fact := range facts {
		match, ok := matchers[fact.Label]
		if !ok {
			if !parityAllowed(card, "fact: "+fact.Label) {
				t.Errorf("%s: %s fact %q has no comparison and no allow-list reason", c.Name, card, fact.Label)
			}
			continue
		}
		if matched, csv := match(fact.Value); !matched {
			t.Errorf("%s %s %s: card %q, CSV %q", c.Name, card, fact.Label, fact.Value, csv)
		}
	}
}

// parityColumn reads one table column from the CSV row its key selects:
// the metric, compared as a rounded number unless Match says otherwise.
type parityColumn struct {
	Metric string
	Match  func(cell string, csv map[string]string) bool
}

// compareParityTable compares each row with the CSV values its key selects
// (key maps a row to its CSV key) and returns the keys it saw.
func compareParityTable(t *testing.T, c parityCase, card string, table blockParityTable, csv map[string]map[string]string, key func(cells []string) string, columns map[string]parityColumn) map[string]bool {
	t.Helper()
	for _, column := range table.Columns[1:] {
		if _, ok := columns[column]; !ok && !parityAllowed(card, column) {
			t.Errorf("%s: %s column %q has no CSV counterpart and no allow-list reason", c.Name, card, column)
		}
	}
	seen := map[string]bool{}
	for _, cells := range table.Rows {
		if len(cells) == 0 || parityAllowed(card, "row: "+cells[0]) {
			continue
		}
		rowKey := key(cells)
		values, ok := csv[rowKey]
		if !ok {
			t.Errorf("%s: %s row %q has no CSV row %q", c.Name, card, cells[0], rowKey)
			continue
		}
		seen[rowKey] = true
		for index, column := range table.Columns {
			spec, ok := columns[column]
			if !ok || index == 0 || index >= len(cells) {
				continue
			}
			matched := parityMatches(cells[index], values[spec.Metric])
			if spec.Match != nil {
				matched = spec.Match(cells[index], values)
			}
			if !matched {
				t.Errorf("%s %s %s / %s: card %q, CSV %s=%q", c.Name, card, cells[0], column, cells[index], spec.Metric, values[spec.Metric])
			}
		}
	}
	return seen
}

func parityExpectAllSeen(t *testing.T, c parityCase, card, what string, seen map[string]bool, keys []string) {
	t.Helper()
	var missing []string
	for _, key := range keys {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		t.Errorf("%s: %s shows no row for the CSV's %s %v", c.Name, card, what, missing)
	}
}

func parityExact(metric string) parityColumn {
	return parityColumn{Metric: metric, Match: func(cell string, csv map[string]string) bool { return cell == csv[metric] }}
}

// compareTargetsParity: each host and port against the targets section's rows.
func compareTargetsParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.targets"
	csv := parityCSVByKey(rows, "target")
	keys := parityCSVKeys(rows, "target")
	named := 0
	for _, key := range keys {
		if key != "(other)" {
			named++
		}
	}
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"Targets": func(value string) (bool, string) {
			want := strconv.Itoa(named)
			if csv["(other)"] != nil {
				want += " and others"
			}
			return value == want, want
		},
	})
	table := parityTables(t, c, card, snapshot, "")[""]
	seen := compareParityTable(t, c, card, table, csv, func(cells []string) string {
		if cells[0] == "All other targets" {
			return "(other)"
		}
		return cells[0]
	}, map[string]parityColumn{
		"Protocol": {Metric: "protocol", Match: func(cell string, csv map[string]string) bool {
			return cell == csv["protocol"] || cell == "Not recorded" && csv["protocol"] == ""
		}},
		"Requests": {Metric: "requests"},
		"Share":    {Metric: "share_pct"},
	})
	parityExpectAllSeen(t, c, card, "targets", seen, keys)
}

// compareErrorPatternsParity: each pattern (found by its sample) against the
// errors section's rows.
func compareErrorPatternsParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.error_patterns"
	bySample := map[string]map[string]string{}
	var samples []string
	for _, key := range parityCSVKeys(rows, "error_pattern") {
		values := parityCSVByKey(rows, "error_pattern")[key]
		if values["sample"] == "" {
			continue
		}
		bySample[values["sample"]] = values
		samples = append(samples, values["sample"])
	}
	compareParityFacts(t, c, card, snapshot.Facts, nil)
	table := parityTables(t, c, card, snapshot, "")[""]
	seen := compareParityTable(t, c, card, table, bySample, func(cells []string) string {
		sample, _, _ := strings.Cut(cells[0], " · Explained by ")
		return sample
	}, map[string]parityColumn{
		"Occurrences": {Metric: "count"},
		"Actions": {Metric: "actions", Match: func(cell string, csv map[string]string) bool {
			if cell == reportMissingValue {
				return csv["actions"] == ""
			}
			return strings.ReplaceAll(cell, ", ", ";") == csv["actions"]
		}},
	})
	parityExpectAllSeen(t, c, card, "patterns", seen, samples)
}

// compareResourcePeaksParity: the peak tiles against the resources section.
func compareResourcePeaksParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.resource_peaks"
	peaks := parityCSVByKey(rows, "resource_peaks")[""]
	if peaks == nil {
		t.Fatalf("%s: the resources CSV wrote no peaks", c.Name)
	}
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"CPU":        parityFactNumber(peaks["cpu_process_pct"]),
		"Memory":     parityFactNumber(peaks["mem_process_mb"]),
		"Net egress": parityFactNumber(peaks["net_sent_kbps"]),
	})
	parityTables(t, c, card, snapshot)
}

// compareNetworkPhasesParity: the run averages, the HTTP version mix and the
// phases by version against the network_phases section's rows.
func compareNetworkPhasesParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.network_phases"
	csv := parityCSVByKey(rows, "network_phases")
	overall := csv["overall"]
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"DNS":     parityFactNumber(overall["avg_dns_ms"]),
		"Connect": parityFactNumber(overall["avg_connect_ms"]),
		"TLS":     parityFactNumber(overall["avg_tls_ms"]),
		"TTFB":    parityFactNumber(overall["avg_ttfb_ms"]),
	})
	tables := parityTables(t, c, card, snapshot, "HTTP version mix", "Network phases by HTTP version")
	// The CSV keys versions by token; the card and every export label them alike.
	mix := csv["http_version_mix"]
	actions, _ := strconv.ParseFloat(mix["actions"], 64)
	byLabel := map[string]map[string]string{}
	phasesByLabel := map[string]map[string]string{}
	var mixLabels, phaseLabels []string
	for _, bucket := range reportHTTPVersionOrder {
		if count, ok := mix["version:"+bucket.key]; ok {
			share := ""
			if value, err := strconv.ParseFloat(count, 64); err == nil && actions > 0 {
				share = formatCSVFloat(value * 100 / actions)
			}
			byLabel[bucket.label] = map[string]string{"count": count, "share_pct": share}
			mixLabels = append(mixLabels, bucket.label)
		}
		if phases, ok := csv["http_version:"+bucket.key]; ok {
			phasesByLabel[bucket.label] = phases
			phaseLabels = append(phaseLabels, bucket.label)
		}
	}
	first := func(cells []string) string { return cells[0] }
	if table, ok := tables["HTTP version mix"]; ok {
		seen := compareParityTable(t, c, card, table, byLabel, first, map[string]parityColumn{"Actions": {Metric: "count"}, "Share": {Metric: "share_pct"}})
		parityExpectAllSeen(t, c, card, "HTTP versions", seen, mixLabels)
	} else if len(mixLabels) > 0 {
		t.Errorf("%s: the CSV has an HTTP version mix %v; the card none", c.Name, mixLabels)
	}
	if table, ok := tables["Network phases by HTTP version"]; ok {
		seen := compareParityTable(t, c, card, table, phasesByLabel, first, map[string]parityColumn{
			"Samples": {Metric: "count"}, "DNS": {Metric: "avg_dns_ms"}, "Connect": {Metric: "avg_connect_ms"}, "TLS": {Metric: "avg_tls_ms"}, "TTFB": {Metric: "avg_ttfb_ms"},
		})
		parityExpectAllSeen(t, c, card, "HTTP version phases", seen, phaseLabels)
	} else if len(phaseLabels) > 0 {
		t.Errorf("%s: the CSV has phases by HTTP version %v; the card none", c.Name, phaseLabels)
	}
}

// compareSOAPBreakdownParity: the fault codes and the operation summary
// against the soap section's rows.
func compareSOAPBreakdownParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.soap_breakdown"
	codes := parityCSVByKey(rows, "soap_fault_code")
	operations := parityCSVByKey(rows, "soap_operation")
	var faults int64
	for _, values := range codes {
		count, _ := strconv.ParseInt(values["count"], 10, 64)
		faults += count
	}
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"SOAP faults":     parityFactNumber(strconv.FormatInt(faults, 10)),
		"Fault codes":     parityFactNumber(strconv.Itoa(len(codes))),
		"SOAP operations": parityFactNumber(strconv.Itoa(len(operations))),
	})
	tables := parityTables(t, c, card, snapshot, "Fault codes", "SOAP operation summary")
	first := func(cells []string) string { return cells[0] }
	seen := compareParityTable(t, c, card, tables["Fault codes"], codes, first, map[string]parityColumn{"Count": parityExact("count")})
	parityExpectAllSeen(t, c, card, "fault codes", seen, parityCSVKeys(rows, "soap_fault_code"))
	seen = compareParityTable(t, c, card, tables["SOAP operation summary"], operations, first, map[string]parityColumn{
		"Count": {Metric: "transactions"}, "Errors": {Metric: "errors"}, "Error rate": {Metric: "error_pct"},
		"Avg (ms)": {Metric: "avg_response_ms"}, "Max (ms)": {Metric: "max_response_ms"},
	})
	parityExpectAllSeen(t, c, card, "operations", seen, parityCSVKeys(rows, "soap_operation"))
}

// compareSLAMarginParity: each criterion's measured value and limit against
// the sla_detail row of its transaction.
func compareSLAMarginParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.sla_margin"
	csv := parityCSVByKey(rows, "sla")
	compareParityFacts(t, c, card, snapshot.Facts, nil)
	table := parityTables(t, c, card, snapshot, "SLA margin, worst first")["SLA margin, worst first"]
	criteria := map[string]map[string]parityColumn{
		"P95 response time": {"Measured": {Metric: "p95_ms"}, "Limit": {Metric: "sla_ms"}},
		"Error rate":        {"Measured": {Metric: "error_pct"}},
	}
	index := map[string]int{}
	for position, column := range table.Columns {
		index[column] = position
		if column != "Name" && column != "Criterion" && column != "Measured" && column != "Limit" && !parityAllowed(card, column) {
			t.Errorf("%s: %s column %q has no CSV counterpart and no allow-list reason", c.Name, card, column)
		}
	}
	for _, cells := range table.Rows {
		name, criterion := cells[index["Name"]], cells[index["Criterion"]]
		columns, ok := criteria[criterion]
		if !ok {
			t.Errorf("%s: %s criterion %q (%s) has no comparison", c.Name, card, criterion, name)
			continue
		}
		values, ok := csv[name]
		if !ok {
			t.Errorf("%s: %s row %q is not an SLA row of the CSV", c.Name, card, name)
			continue
		}
		for _, column := range []string{"Measured", "Limit"} {
			spec, compared := columns[column]
			if !compared {
				if !parityAllowed(card, column+" ("+criterion+")") {
					t.Errorf("%s: %s %s of a %q row has no CSV counterpart and no allow-list reason", c.Name, card, column, criterion)
				}
				continue
			}
			if cell := cells[index[column]]; !parityMatches(cell, values[spec.Metric]) {
				t.Errorf("%s %s %s %s %s: card %q, CSV %s=%q", c.Name, card, name, criterion, column, cell, spec.Metric, values[spec.Metric])
			}
		}
	}
}

// compareScalabilityParity: the curve's points, stage by stage, and its
// knee, SLA crossing and limit against the scalability section's rows.
func compareScalabilityParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.scalability"
	csv := parityCSVByKey(rows, "scalability")
	summary := csv[""]
	vusers := func(csvKey string) parityFactMatch {
		return func(value string) (bool, string) {
			return parityMatches(strings.TrimSuffix(value, " VUsers"), summary[csvKey]), summary[csvKey]
		}
	}
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"Knee":        vusers("knee_at_vusers"),
		"SLA crossed": vusers("sla_crossed_at_vusers"),
		"P95 limit": func(value string) (bool, string) {
			if value == "None" {
				return summary["sla_ms"] == "", summary["sla_ms"]
			}
			return parityMatches(value, summary["sla_ms"]), summary["sla_ms"]
		},
	})
	table := parityTables(t, c, card, snapshot, "Scalability: throughput and P95 by VUsers")["Scalability: throughput and P95 by VUsers"]
	var stages []string
	for _, key := range parityCSVKeys(rows, "scalability") {
		if key != "" {
			stages = append(stages, key)
		}
	}
	if len(table.Rows) != len(stages) {
		t.Errorf("%s: %s has %d points, the CSV %d stages", c.Name, card, len(table.Rows), len(stages))
	}
	// The table lists the stages in the server's order, without their
	// index: each row is keyed by its position.
	keyedRows := make([][]string, 0, len(table.Rows))
	for index, cells := range table.Rows {
		key := ""
		if index < len(stages) {
			key = stages[index]
		}
		keyedRows = append(keyedRows, append([]string{key}, cells...))
	}
	keyedTable := blockParityTable{Columns: append([]string{"CSV stage"}, table.Columns...), Rows: keyedRows}
	keyed := compareParityTable(t, c, card, keyedTable, csv, func(cells []string) string { return cells[0] }, map[string]parityColumn{
		"VUsers":          {Metric: "vusers"},
		"Throughput (/s)": {Metric: "throughput"},
		"P95 (ms)": {Metric: "p95_ms", Match: func(cell string, csv map[string]string) bool {
			value, group, grouped := strings.Cut(cell, " (")
			if strings.TrimSpace(value) == reportMissingValue {
				return csv["p95_group"] == "" && (csv["p95_ms"] == "0" || csv["p95_ms"] == "")
			}
			return parityMatches(value, csv["p95_ms"]) && strings.TrimSuffix(group, ")") == csv["p95_group"] && grouped == (csv["p95_group"] != "")
		}},
		"Stage": {Metric: "partial", Match: func(cell string, csv map[string]string) bool {
			var kinds []string
			if csv["partial"] == "true" {
				kinds = append(kinds, "Partial")
			}
			if csv["ramp_down"] == "true" {
				kinds = append(kinds, "Ramp-down")
			}
			if len(kinds) == 0 {
				return cell == "Full"
			}
			return cell == strings.Join(kinds, ", ")
		}},
	})
	parityExpectAllSeen(t, c, card, "stages", keyed, stages)
}

// parityReportWithSeries attaches the case's interval summaries as the
// report handlers do for a definition placing a series section
// (attachReportServerSeries), without a resource series.
func parityReportWithSeries(c parityCase) *RunArchiveReport {
	report := *c.Report
	series := &reportServerSeries{IntervalsRead: true, ResourcesRead: true, IntervalsTotal: len(c.Summaries)}
	for _, summary := range c.Summaries {
		series.Intervals = append(series.Intervals, reportIntervalPointFrom(summary))
	}
	report.ServerSeries = series
	return &report
}

// compareLoadImpactParity: each metric's mean at each VUser load against the
// load_impact section's rows (key: metric id, metric: the load's label).
func compareLoadImpactParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.load_impact"
	byMetric := map[string]map[string]string{}
	buckets := map[string]bool{}
	for _, row := range rows {
		if row.Section != reportSectionLoadImpact || row.Key == "" {
			continue
		}
		// The section writes (metric id, load) as key and metric.
		if byMetric[row.Key] == nil {
			byMetric[row.Key] = map[string]string{}
		}
		byMetric[row.Key][row.Metric] = row.Value
		buckets[row.Metric] = true
	}
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"Metrics":           parityFactNumber(strconv.Itoa(len(byMetric))),
		"VUser load points": parityFactNumber(strconv.Itoa(len(buckets))),
	})
	table := parityTables(t, c, card, snapshot, "Load impact: interval means by VUser load")["Load impact: interval means by VUser load"]
	// The card and the section label the metrics alike (LOAD_IMPACT_METRICS).
	idByLabel := map[string]string{}
	for _, metric := range reportLoadImpactMetrics {
		idByLabel[metric.label] = metric.id
	}
	columnBuckets := map[string]bool{}
	for _, label := range table.Columns[1:] {
		columnBuckets[label] = true
	}
	for bucket := range buckets {
		if !columnBuckets[bucket] {
			t.Errorf("%s: %s has no column for the CSV's load %q", c.Name, card, bucket)
		}
	}
	seen := map[string]bool{}
	for _, cells := range table.Rows {
		if parityAllowed(card, "row: "+cells[0]) {
			continue
		}
		id, ok := idByLabel[cells[0]]
		if !ok {
			t.Errorf("%s: %s row %q is not a load_impact metric", c.Name, card, cells[0])
			continue
		}
		seen[id] = true
		for index, bucket := range table.Columns {
			if index == 0 || index >= len(cells) {
				continue
			}
			csv, recorded := byMetric[id][bucket]
			switch {
			case cells[index] == "No telemetry intervals":
				if recorded {
					t.Errorf("%s %s %s at %s: card has no intervals, CSV %q", c.Name, card, cells[0], bucket, csv)
				}
			case !parityMatches(cells[index], csv):
				t.Errorf("%s %s %s at %s: card %q, CSV %q", c.Name, card, cells[0], bucket, cells[index], csv)
			}
		}
	}
	var missing []string
	for id := range byMetric {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%s: %s shows no row for the CSV's metrics %v", c.Name, card, missing)
	}
}

// groupBreakdownGroupRow matches the card's group header and "Other requests"
// rows: labels with a parenthesised count and no statistics of their own.
var groupBreakdownGroupRow = regexp.MustCompile(`^.+ \([0-9,]+( [a-z]+)?\)$`)

// compareGroupBreakdownParity: each transaction row of the groups view
// against the actions section's rows for the same population (EX5.1).
func compareGroupBreakdownParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.group_breakdown"
	compareParityFacts(t, c, card, snapshot.Facts, nil)
	tables := parityTables(t, c, card, snapshot, "Results by group and transaction", "Results by group and record", "Results by group and request")
	csv := parityCSVByKey(rows, "action")
	var keys []string
	for _, key := range parityCSVKeys(rows, "action") {
		if csv[key]["transactions"] != "" {
			keys = append(keys, key)
		}
	}
	for _, table := range tables {
		items := blockParityTable{Caption: table.Caption, Columns: table.Columns}
		for _, cells := range table.Rows {
			// Nested request rows sit beneath their transaction and are not
			// rows of the transaction population; group headers carry no stats.
			if len(cells) == 0 || strings.HasPrefix(cells[0], "↳ ") || (groupBreakdownGroupRow.MatchString(cells[0]) && len(cells) > 1 && parityFactNumberless(cells[1])) {
				continue
			}
			items.Rows = append(items.Rows, cells)
		}
		seen := compareParityTable(t, c, card, items, csv, func(cells []string) string {
			name, _, _ := strings.Cut(cells[0], " · ")
			return name
		}, map[string]parityColumn{
			"Count":                  {Metric: "transactions"},
			"Errors":                 {Metric: "errors"},
			"Error rate (%)":         {Metric: "error_pct"},
			"Avg response time (ms)": {Metric: "avg_response_ms"},
			"P90 (ms)":               {Metric: "p90_ms"},
			"P95 (ms)":               {Metric: "p95_ms"},
			"Max (ms)":               {Metric: "max_response_ms"},
		})
		parityExpectAllSeen(t, c, card, "actions", seen, keys)
	}
}

// parityFactNumberless reports whether a cell holds prose rather than a value.
func parityFactNumberless(cell string) bool {
	_, _, ok := parityNumber(cell)
	return !ok
}

// compareDeviceExperienceParity: each device_experience table cell for cell
// against the section's CSV rows (MP7.1): devices, outcomes, step timings
// and resources, with the facts summed from the device rows.
func compareDeviceExperienceParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	const card = "card.device_experience"
	devices := parityCSVByKey(rows, "device_experience_device")
	timings := parityCSVByKey(rows, "device_experience_timing")
	resources := parityCSVByKey(rows, "device_experience_resource")
	var steps, failed int64
	for _, values := range devices {
		// The one row of a session that never opened is no step.
		if strings.HasPrefix(values["status"], "Never started: ") {
			continue
		}
		n, _ := strconv.ParseInt(values["steps"], 10, 64)
		f, _ := strconv.ParseInt(values["failed_steps"], 10, 64)
		steps, failed = steps+n, failed+f
	}
	compareParityFacts(t, c, card, snapshot.Facts, map[string]parityFactMatch{
		"Devices":      parityFactNumber(strconv.Itoa(len(devices))),
		"Steps run":    parityFactNumber(strconv.FormatInt(steps, 10)),
		"Steps failed": parityFactNumber(strconv.FormatInt(failed, 10)),
	})
	// A cell is the CSV's text (a "not available" reason, a label) or its
	// number rounded as shown.
	value := func(metric string) parityColumn {
		return parityColumn{Metric: metric, Match: func(cell string, csv map[string]string) bool {
			return cell == csv[metric] || parityMatches(cell, csv[metric])
		}}
	}
	// The active span is the first and last step in the snapshot's zone
	// (the golden is captured in UTC).
	active := parityColumn{Metric: "first_step_at", Match: func(cell string, csv map[string]string) bool {
		first, errFirst := time.Parse(time.RFC3339, csv["first_step_at"])
		last, errLast := time.Parse(time.RFC3339, csv["last_step_at"])
		if errFirst != nil || errLast != nil {
			return cell == deviceExperienceNotAvailable("no step ran")
		}
		return cell == first.UTC().Format("15:04:05")+"–"+last.UTC().Format("15:04:05")
	}}
	tables := parityTables(t, c, card, snapshot, "Devices", "Device outcomes", "Step timings", "Step command times and timeouts", "Device resources", "Evidence files")
	first := func(cells []string) string { return cells[0] }
	seen := compareParityTable(t, c, card, tables["Devices"], devices, first, map[string]parityColumn{
		"Status": parityExact("status"), "Provider": parityExact("provider"), "Model": parityExact("model"), "OS": parityExact("os"), "Window (points)": parityExact("window"),
		"App": parityExact("app"), "Network": parityExact("network"), "Active (UTC)": active,
	})
	parityExpectAllSeen(t, c, card, "devices", seen, parityCSVKeys(rows, "device_experience_device"))
	seen = compareParityTable(t, c, card, tables["Device outcomes"], devices, first, map[string]parityColumn{
		"Steps": {Metric: "steps"}, "Failed": {Metric: "failed_steps"}, "Crashes": value("crashes"), "Not responding": value("not_responding"), "Evidence": parityExact("evidence"),
	})
	parityExpectAllSeen(t, c, card, "device outcomes", seen, parityCSVKeys(rows, "device_experience_device"))
	seen = compareParityTable(t, c, card, tables["Step timings"], timings, func(cells []string) string { return cells[0] + " / " + cells[1] }, map[string]parityColumn{
		"Times run": {Metric: "runs"}, "Failed": {Metric: "failed"}, "Not timed": {Metric: "no_ui_time"}, "Screen already there": {Metric: "ready_before_tap"},
		"UI P50 (ms)": value("ui_p50_ms"), "UI P90 (ms)": value("ui_p90_ms"), "UI P95 (ms)": value("ui_p95_ms"),
		"Within target": value("within_target_pct"), "Target (ms)": value("target_ms"), "Launch": parityExact("launch"),
	})
	parityExpectAllSeen(t, c, card, "step timings", seen, parityCSVKeys(rows, "device_experience_timing"))
	seen = compareParityTable(t, c, card, tables["Step command times and timeouts"], timings, func(cells []string) string { return cells[0] + " / " + cells[1] }, map[string]parityColumn{
		"Timed out": {Metric: "timed_out"}, "UI P50 (ms)": value("ui_p50_ms"), "UI P90 (ms)": value("ui_p90_ms"),
		"Command P50 (ms)": value("command_p50_ms"), "Command P90 (ms)": value("command_p90_ms"),
	})
	parityExpectAllSeen(t, c, card, "step command times", seen, parityCSVKeys(rows, "device_experience_timing"))
	seen = compareParityTable(t, c, card, tables["Device resources"], resources, first, map[string]parityColumn{
		"Samples": {Metric: "samples"}, "CPU avg (%)": value("cpu_avg_pct"), "CPU max (%)": value("cpu_max_pct"),
		"Memory max (MiB)": value("memory_max_mb"), "Memory growth (MiB)": value("memory_growth_mb"), "Battery drop (points)": value("battery_drop_points"),
		"Janky frames (%)": value("janky_frames_pct"), "Sources": parityExact("sources"),
	})
	parityExpectAllSeen(t, c, card, "device resources", seen, parityCSVKeys(rows, "device_experience_resource"))
	// The kept videos and logs by name: one row a device that kept any.
	seen = compareParityTable(t, c, card, tables["Evidence files"], devices, first, map[string]parityColumn{"Files": parityExact("evidence_files")})
	var withFiles []string
	for _, key := range parityCSVKeys(rows, "device_experience_device") {
		if devices[key]["evidence_files"] != "" {
			withFiles = append(withFiles, key)
		}
	}
	parityExpectAllSeen(t, c, card, "evidence files", seen, withFiles)
}
