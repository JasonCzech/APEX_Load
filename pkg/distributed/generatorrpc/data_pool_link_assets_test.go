package generatorrpc

import (
	"strings"
	"testing"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// Generators cannot read data pools: a link must be resolved to rows on the
// controller, so neither side of dispatch accepts one.
func TestDistributedDispatchRefusesDataPoolLinks(t *testing.T) {
	link := dsl.DataSource{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1", InlineData: "id\n1\n"}
	script := &dsl.Script{Protocol: "http", DataSources: []dsl.DataSource{link}}
	if _, _, _, err := PrepareDistributedScript(script); err == nil || !strings.Contains(err.Error(), "links a data pool") {
		t.Fatalf("controller side: err = %v", err)
	}
	if _, err := assignmentDataFiles(&pb.WorkAssignment{}, script, 1<<20); err == nil || !strings.Contains(err.Error(), "links a data pool") {
		t.Fatalf("generator side: err = %v", err)
	}
}

// A live table declaration is turned into a provisioned table by the
// controller and stripped from the compiled script; one that reaches dispatch
// must fail on both sides rather than be read as CSV.
func TestDistributedDispatchRefusesLiveTableSource(t *testing.T) {
	declaration := dsl.DataSource{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "pool-1", InlineData: "id\n1\n", LiveTable: &dsl.LiveTableLink{}}
	script := &dsl.Script{Protocol: "http", DataSources: []dsl.DataSource{declaration}}
	if _, _, _, err := PrepareDistributedScript(script); err == nil || !strings.Contains(err.Error(), "declares a live table the controller did not provision") {
		t.Fatalf("controller side: err = %v", err)
	}
	if _, err := assignmentDataFiles(&pb.WorkAssignment{}, script, 1<<20); err == nil || !strings.Contains(err.Error(), "declares a live table the controller did not provision") {
		t.Fatalf("generator side: err = %v", err)
	}
}
