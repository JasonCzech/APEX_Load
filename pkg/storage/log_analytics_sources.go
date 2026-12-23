package storage

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// Azure Log Analytics source bounds.
const (
	LogAnalyticsMaxQueries        = 8
	LogAnalyticsMinBucketSeconds  = 60
	logAnalyticsMaxBucketSeconds  = 3600
	logAnalyticsDefaultOverlap    = 300
	logAnalyticsMaxFilters        = 8
	logAnalyticsMaxFilterValue    = 256
	LogAnalyticsMaxBucketsPerPoll = 120
)

// Statistics a Log Analytics query can take of its rows.
const LogAnalyticsCount = "count"

// logAnalyticsStatistics are the KQL aggregations by statistic.
var logAnalyticsStatistics = map[string]string{LogAnalyticsCount: "count()", "sum": "sum(%)", "avg": "avg(%)", "min": "min(%)", "max": "max(%)", "p95": "percentile(%, 95)"}

// logAnalyticsOperators are the comparisons a filter may make; those that
// order are of numbers.
var logAnalyticsOperators = map[string]bool{"==": false, "!=": false, "has": false, "contains": false, "startswith": false, ">": true, ">=": true, "<": true, "<=": true}

var (
	logAnalyticsUUID   = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	logAnalyticsTable  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,127}$`)
	logAnalyticsColumn = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}(\.[A-Za-z_][A-Za-z0-9_]{0,63}){0,3}$`)
	logAnalyticsName   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)
)

// LogAnalyticsFilter keeps the rows whose column compares to a value.
type LogAnalyticsFilter struct {
	Column   string `json:"column"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

// LogAnalyticsQuery is one number per bucket of one table: how many rows, or a
// statistic of a numeric column. It is not a query text: the controller writes
// that, so a source can neither return rows nor read another workspace.
type LogAnalyticsQuery struct {
	Name      string               `json:"name"`
	Table     string               `json:"table"`
	Statistic string               `json:"statistic"`
	Column    string               `json:"column,omitempty"`
	Unit      string               `json:"unit,omitempty"`
	Filters   []LogAnalyticsFilter `json:"filters,omitempty"`
}

// LogAnalyticsSelection is what an azure-log-analytics source reads from one
// workspace, as the project's own Entra application. Its client secret is in
// the project secret named here.
type LogAnalyticsSelection struct {
	ProjectID        string `json:"project_id"`
	WorkspaceID      string `json:"workspace_id"`
	TenantID         string `json:"tenant_id"`
	ClientID         string `json:"client_id"`
	ClientSecretName string `json:"client_secret_name"`
	BucketSeconds    int    `json:"bucket_seconds,omitempty"`
	// OverlapSeconds re-reads recent buckets for rows ingested late.
	OverlapSeconds int                 `json:"overlap_seconds,omitempty"`
	Queries        []LogAnalyticsQuery `json:"queries"`
}

func (s LogAnalyticsSelection) Defaults() LogAnalyticsSelection {
	if s.BucketSeconds == 0 {
		s.BucketSeconds = LogAnalyticsMinBucketSeconds
	}
	if s.OverlapSeconds == 0 {
		s.OverlapSeconds = max(logAnalyticsDefaultOverlap, s.BucketSeconds)
	}
	return s
}

func (s LogAnalyticsSelection) Validate() error {
	d := s.Defaults()
	if strings.TrimSpace(s.ProjectID) == "" {
		return errors.New("Log Analytics selection requires a project")
	}
	for _, id := range []string{s.WorkspaceID, s.TenantID, s.ClientID} {
		if !logAnalyticsUUID.MatchString(id) {
			return errors.New("Log Analytics workspace_id, tenant_id and client_id must be GUIDs")
		}
	}
	if name := s.ClientSecretName; name == "" || strings.TrimSpace(name) != name || len(name) > 128 || strings.ContainsAny(name, "\r\n\x00") {
		return errors.New("a Log Analytics source names the project secret that holds its client secret")
	}
	if d.BucketSeconds < LogAnalyticsMinBucketSeconds || d.BucketSeconds > logAnalyticsMaxBucketSeconds || 86400%d.BucketSeconds != 0 {
		return errors.New("Log Analytics bucket_seconds must be 60-3600 and divide a day evenly")
	}
	if d.OverlapSeconds < d.BucketSeconds || d.OverlapSeconds > 3600 {
		return errors.New("Log Analytics overlap_seconds must cover at least one bucket and at most an hour")
	}
	if len(s.Queries) == 0 || len(s.Queries) > LogAnalyticsMaxQueries {
		return errors.New("a Log Analytics source has 1-8 queries")
	}
	seen := map[string]bool{}
	for _, q := range s.Queries {
		if seen[q.Name] {
			return errors.New("Log Analytics query names must be unique")
		}
		seen[q.Name] = true
		if err := q.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (q LogAnalyticsQuery) validate() error {
	if !logAnalyticsName.MatchString(q.Name) || !logAnalyticsTable.MatchString(q.Table) || logAnalyticsStatistics[q.Statistic] == "" {
		return errors.New("a Log Analytics query needs a name, a table and one of count, sum, avg, min, max or p95")
	}
	if q.Statistic == LogAnalyticsCount {
		if q.Column != "" || q.Unit != "" && q.Unit != "count" {
			return errors.New("a Log Analytics count takes no column or unit")
		}
	} else if !logAnalyticsColumn.MatchString(q.Column) {
		return errors.New("a Log Analytics statistic needs a numeric column")
	} else if _, _, err := analysis.NormalizeUnit(q.Unit); err != nil {
		return errors.New("a Log Analytics statistic needs a supported unit")
	}
	if len(q.Filters) > logAnalyticsMaxFilters {
		return errors.New("a Log Analytics query has at most 8 filters")
	}
	for _, f := range q.Filters {
		numeric, known := logAnalyticsOperators[f.Operator]
		if !known || !logAnalyticsColumn.MatchString(f.Column) || len(f.Value) > logAnalyticsMaxFilterValue || strings.ContainsFunc(f.Value, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return errors.New("invalid Log Analytics filter")
		}
		if numeric {
			if _, err := strconv.ParseFloat(f.Value, 64); err != nil || strings.ContainsAny(f.Value, "xXpP_nN") {
				return errors.New("a Log Analytics filter that orders needs a number")
			}
		}
	}
	return nil
}

// KQL is the query for [from, to): one row per bucket that has rows.
func (q LogAnalyticsQuery) KQL(from, to time.Time, bucketSeconds int) string {
	var b strings.Builder
	at := func(t time.Time) string { return "datetime(" + t.UTC().Format("2006-01-02T15:04:05.000Z") + ")" }
	b.WriteString(q.Table + " | where TimeGenerated >= " + at(from) + " and TimeGenerated < " + at(to))
	for _, f := range q.Filters {
		if logAnalyticsOperators[f.Operator] {
			b.WriteString(" | where todouble(" + f.Column + ") " + f.Operator + " " + f.Value)
		} else {
			value := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(f.Value)
			b.WriteString(" | where tostring(" + f.Column + ") " + f.Operator + ` "` + value + `"`)
		}
	}
	if q.Statistic != LogAnalyticsCount {
		b.WriteString(" | where isfinite(todouble(" + q.Column + "))")
	}
	aggregation := strings.ReplaceAll(logAnalyticsStatistics[q.Statistic], "%", "todouble("+q.Column+")")
	b.WriteString(" | summarize value=todouble(" + aggregation + ") by bucket=bin(TimeGenerated, " + strconv.Itoa(bucketSeconds) + "s) | order by bucket asc")
	return b.String()
}

func validateLogAnalyticsMonitorSource(m MonitorSource, d monitorprovider.Descriptor) error {
	if m.LogAnalytics == nil || m.LogAnalytics.ProjectID != m.ProjectID || intervalOutside(m, d) || m.ConnectionID != "" || m.CredentialRef != "" || m.Destination != "" ||
		m.Elastic != nil || m.AppDynamics != nil || m.Prometheus != nil || m.Dynatrace != nil || m.ElasticQuery != nil || m.Kubernetes != nil || m.ExecutorMode != "direct" {
		return errors.New("invalid Log Analytics monitor source")
	}
	return m.LogAnalytics.Validate()
}
