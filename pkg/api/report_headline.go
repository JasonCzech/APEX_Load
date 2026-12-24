package api

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

// reportHeadlineMetrics is the metric population that every human-readable
// report headline (HTML/PDF KPIs, summary strips, generated narratives) uses.
//
// It is the population of the export's KPI set (reportSelectedKPIKey, EX5.1):
// the analyst's choice, else the population the Run Results page opens on,
// with named transactions read as script transactions when the archive tells
// them apart from the automatic per-request rows. So a number in an exported
// headline equals the page's KPI tile. The archive Overview mixes actions
// with their enclosing named transactions and takes its peak from successful
// transactions only, so headlines must not read it directly.
type reportHeadlineMetrics struct {
	// Population is the metric population ("action", "transaction",
	// "unknown"; empty for an archive without populations); Key is the KPI
	// set ("script" for script transactions).
	Population string
	Key        string
	// Label names the population and window beside each headline number,
	// e.g. "Transactions · whole run".
	Label string
	RunArchiveActionStats
}

// PopulationKey is the population a request names for this headline: the
// KPI set ("script" for script transactions), or "" for an archive without
// populations.
func (h reportHeadlineMetrics) PopulationKey() string {
	if h.Population == "" {
		return ""
	}
	return h.Key
}

func reportHeadline(report *RunArchiveReport) reportHeadlineMetrics {
	if report == nil {
		return reportHeadlineMetrics{Label: "No archive records"}
	}
	source := reportKPIStatsFor(report, reportSelectedKPIKey(report))
	population := source.Population
	if report.MetricPopulations == nil {
		// Archives written before populations existed only have the mixed overview.
		population = ""
	}
	return reportHeadlineMetrics{
		Population:            population,
		Key:                   source.Key,
		Label:                 source.Label + " · whole run",
		RunArchiveActionStats: source.Stats,
	}
}

// averageResponseText is the headline's average response time in a sentence,
// after the article given.
func (h reportHeadlineMetrics) averageResponseText(article string) string {
	if h.noResponseTime() {
		return "no timed response"
	}
	return article + formatReportMs(h.AvgResponseMs) + " average response time"
}

func reportPopulationActions(report *RunArchiveReport) (map[string]RunArchiveActionStats, float64) {
	if report == nil {
		return nil, 0
	}
	if report.MetricPopulations == nil {
		return report.ByAction, report.Overview.AvgResponseMs
	}
	// The rows of the population the headline reads (EX5.1): script
	// transactions are the named-transaction rows that are not automatic
	// per-request rows, averaged as the script-only totals are.
	pop := reportSelectedKPIKey(report)
	switch pop {
	case reportKPIPopulationScript:
		rows := make(map[string]RunArchiveActionStats, len(report.ByTransaction))
		for name, stats := range report.ByTransaction {
			if stats.Origin != archiveTransactionOriginAutoRequest {
				rows[name] = stats
			}
		}
		average := report.MetricPopulations["transaction"].AvgResponseMs
		if scriptOnly := report.MetricPopulations["transaction"].ScriptOnly; scriptOnly != nil {
			average = scriptOnly.AvgResponseMs
		}
		return rows, average
	case "transaction":
		if len(report.ByTransaction) > 0 || report.MetricPopulations["transaction"].Transactions > 0 {
			return report.ByTransaction, report.MetricPopulations["transaction"].AvgResponseMs
		}
	case "unknown":
		if len(report.ByUnknown) > 0 || report.MetricPopulations["unknown"].Transactions > 0 {
			return report.ByUnknown, report.MetricPopulations["unknown"].AvgResponseMs
		}
	}
	return report.ByRequest, report.MetricPopulations["action"].AvgResponseMs
}

func parseOptionalReportPopulation(w http.ResponseWriter, r *http.Request) (string, bool) {
	pop := strings.TrimSpace(r.URL.Query().Get("population"))
	if pop == "" {
		return "", true
	}
	if !validReportPopulation(pop) {
		writeError(w, http.StatusBadRequest, "invalid population")
		return "", false
	}
	return pop, true
}

// validReportPopulation reports whether pop names a selectable metric
// population. "script" is the page's collapsed Transactions (script
// transactions only); "transaction" is every named-transaction row as
// recorded, as an older link meant it.
func validReportPopulation(pop string) bool {
	switch pop {
	case "action", "transaction", "unknown", reportKPIPopulationScript:
		return true
	}
	return false
}

// formatReportMs renders a latency the way the dashboard's formatMs does:
// one decimal below 100 ms, whole milliseconds with thousands separators above.
func formatReportMs(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return reportMissingValue
	}
	if value < 100 {
		return strconv.FormatFloat(value, 'f', 1, 64) + " ms"
	}
	return groupThousands(fmt.Sprintf("%.0f", value)) + " ms"
}

func groupThousands(digits string) string {
	sign := ""
	if strings.HasPrefix(digits, "-") {
		sign, digits = "-", digits[1:]
	}
	if len(digits) <= 3 {
		return sign + digits
	}
	var out strings.Builder
	lead := len(digits) % 3
	if lead > 0 {
		out.WriteString(digits[:lead])
	}
	for index := lead; index < len(digits); index += 3 {
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.WriteString(digits[index : index+3])
	}
	return sign + out.String()
}
