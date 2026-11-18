package importreview

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A link holds no rows, so it is not an "external data file", and replay
// is told plainly that it does not read data pools yet.
func TestDataPoolLinksAreDescribedAsLinks(t *testing.T) {
	script := &dsl.Script{DataSources: []dsl.DataSource{
		{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1", PoolName: "Accounts"},
		{Name: "buyers", Type: dsl.DataSourceTypeDataPool, PoolName: "Buyers"},
	}}
	report := BuildDataSourceFitReport(script)
	if report.Status != "blocked" || len(report.Items) != 2 || report.Items[0].Status != "blocked" || report.Items[1].Status != "blocked" {
		t.Fatalf("report = %#v", report)
	}
	if got := report.Items[0].Summary; !strings.Contains(got, `the data pool "Accounts"`) || strings.Contains(got, "external data file") {
		t.Fatalf("linked summary = %q", got)
	}
	if got := report.Items[1].Summary; !strings.Contains(got, "must be chosen again") {
		t.Fatalf("unresolved summary = %q", got)
	}
	warnings := strings.Join(ReplayDataSourceWarnings(script), "; ")
	if strings.Contains(warnings, "no path or inline data") || !strings.Contains(warnings, `"users" links a data pool`) {
		t.Fatalf("replay warnings = %q", warnings)
	}
}
