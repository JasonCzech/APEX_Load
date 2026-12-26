package generatorrpc

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// Two groups can share a transaction name. The window's aggregate then has the
// dependency "multiple", and the controller tells whose failure it shows by
// the failed row, which keeps its own dependency on the wire.
func TestFailedRowKeepsItsOwnDependencyOnTheWire(t *testing.T) {
	buf := &transactionBuffer{lastDrainAt: time.Now().Add(-time.Second)}
	for _, res := range []*protocol.Result{
		{Group: "Web", ActionName: "Checkout", BusinessTransaction: true, DependencyType: "http", Success: true, Duration: time.Second},
		{Group: "iPad", ActionName: "Checkout", BusinessTransaction: true, DependencyType: "appium", Duration: time.Second, ErrorMessage: "appium unknown error: x"},
		{Group: "Web", ActionName: "Checkout", BusinessTransaction: true, Duration: time.Second, ErrorMessage: "transaction failed"},
	} {
		if err := buf.RecordTransaction(res); err != nil {
			t.Fatal(err)
		}
	}
	transactions, window, _ := buf.DrainWindow()
	batch := metricsBatchFromProto((&Service{}).metricsBatchForMetrics("run", 1, GeneratorStats{}, transactions, window.finalize(1000), false, nil, "RUNNING", "", nil))
	if len(batch.TransactionMetrics) != 1 || batch.TransactionMetrics[0].DependencyType != "multiple" {
		t.Fatalf("aggregates %+v, want one with the dependency multiple", batch.TransactionMetrics)
	}
	if len(batch.Transactions) != 3 {
		t.Fatalf("%d rows, want 3", len(batch.Transactions))
	}
	for index, want := range []string{"http", "appium", ""} {
		if got := batch.Transactions[index].DependencyType; got != want {
			t.Errorf("row %d: dependency %q, want %q", index, got, want)
		}
	}
}
