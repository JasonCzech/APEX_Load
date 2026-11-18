package importreview

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A link holds no rows, so it is not an "external data file": its fit is
// checked where its rows are read, and only a link with no data pool chosen
// blocks here. Replay reads the rows itself, so the preflight does not warn.
func TestDataPoolLinksAreDescribedAsLinks(t *testing.T) {
	script := &dsl.Script{DataSources: []dsl.DataSource{
		{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1", PoolName: "Accounts"},
		{Name: "buyers", Type: dsl.DataSourceTypeDataPool, PoolName: "Buyers"},
	}}
	report := BuildDataSourceFitReport(script)
	if report.Status != "blocked" || len(report.Items) != 2 || report.Items[0].Status != "ready" || report.Items[1].Status != "blocked" {
		t.Fatalf("report = %#v", report)
	}
	if got := report.Items[0].Summary; !strings.Contains(got, `the data pool "Accounts"`) || strings.Contains(got, "external data file") {
		t.Fatalf("linked summary = %q", got)
	}
	if got := report.Items[1].Summary; !strings.Contains(got, "must be chosen again") {
		t.Fatalf("unresolved summary = %q", got)
	}
	warnings := strings.Join(ReplayDataSourceWarnings(script), "; ")
	if strings.Contains(warnings, "no path or inline data") || strings.Contains(warnings, "users") {
		t.Fatalf("replay warnings = %q", warnings)
	}
}

// A replay refused because of a data source (a linked data pool it cannot
// read) shows that under data source readiness, not only script validation.
func TestReplayPreflightReportsDataSourceIssuesUnderDataSources(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http", DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "p"}}}
	issue := `data source "users" links the data pool "Accounts", which is archived`
	preflight := BuildReplayPreflight(script, nil, []string{issue}, nil)
	if len(preflight.DataSourceIssues) != 1 || preflight.DataSourceIssues[0] != issue {
		t.Fatalf("data source issues = %v", preflight.DataSourceIssues)
	}
	for _, check := range preflight.Checks {
		if check.ID == "data_sources" && (check.Status != "fail" || !strings.Contains(check.Detail, "archived")) {
			t.Fatalf("data source check = %#v", check)
		}
	}
}

// A parameter that reads a linked dataset is told where its rows come from,
// not that the row count is unknown.
func TestParameterReadingALinkIsToldWhereItsRowsComeFrom(t *testing.T) {
	script := &dsl.Script{
		DataSources: []dsl.DataSource{
			{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1", PoolName: "Accounts"},
			{Name: "buyers", Type: dsl.DataSourceTypeDataPool, PoolName: "Buyers"},
		},
		Parameters: []dsl.Parameter{
			{Name: "user", Type: "file", DataSource: "users", Column: "email"},
			{Name: "buyer", Type: "file", DataSource: "buyers", Column: "id"},
		},
	}
	report := BuildDataSourceFitReport(script)
	summaries := map[string]string{}
	for _, item := range report.Items {
		if item.Parameter != "" {
			summaries[item.Parameter] = item.Summary
		}
	}
	if got := summaries["user"]; !strings.Contains(got, `Rows come from the data pool "Accounts" when a test is created`) || strings.Contains(got, "row count is unknown") {
		t.Fatalf("linked parameter summary = %q", got)
	}
	if got := summaries["buyer"]; !strings.Contains(got, "must be chosen again") {
		t.Fatalf("unresolved parameter summary = %q", got)
	}
}
