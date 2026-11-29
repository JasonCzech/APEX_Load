package engine

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func float64Ptr(v float64) *float64 { return &v }

func TestMetricsCollectorPerTransactionSLAsAndUnobservedRows(t *testing.T) {
	mc := NewMetricsCollector(100)
	judge := dsl.NewTransactionSLAJudgeFromScriptConfig(&dsl.TransactionSLAConfig{
		DefaultThresholdMs:    float64Ptr(1000),
		DefaultRequiredMetPct: float64Ptr(95),
		Transactions: map[string]dsl.TransactionSLATarget{
			"Login":    {ThresholdMs: float64Ptr(200), RequiredMetPct: float64Ptr(99)},
			"Checkout": {ThresholdMs: float64Ptr(400), RequiredMetPct: float64Ptr(98)},
			"OptOut":   {Disabled: true},
		},
	}, 0)
	mc.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Load": judge})

	snap := mc.computeSnapshot([]*protocol.Result{
		{Group: "Load", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 150 * time.Millisecond},
		{Group: "Load", ActionName: "login", BusinessTransaction: true, Success: true, Duration: 250 * time.Millisecond},
		{Group: "Load", ActionName: "OptOut", BusinessTransaction: true, Success: true, Duration: 5000 * time.Millisecond},
		{Group: "Load", ActionName: "Browse", BusinessTransaction: true, Success: true, Duration: 1200 * time.Millisecond},
	}, time.Second)
	byTx := make(map[string]TransactionResponseTimeSLACompliance, len(snap.TransactionResponseTimeSLA))
	for _, row := range snap.TransactionResponseTimeSLA {
		byTx[row.Transaction] = row
	}
	if _, excluded := byTx["OptOut"]; excluded {
		t.Fatalf("OptOut should not appear in SLA rows: %+v", snap.TransactionResponseTimeSLA)
	}
	if got := byTx["Login"]; got.ThresholdMs != 200 || got.RequiredMetPct != 99 || got.TotalCount != 2 || got.EligibleSuccessCount != 2 || got.MissedCount != 1 {
		t.Fatalf("Login row = %+v, want TotalCount=2 EligibleSuccessCount=2 MissedCount=1", got)
	}
	if got := byTx["Browse"]; got.ThresholdMs != 1000 || got.RequiredMetPct != 95 || got.TotalCount != 1 || got.MissedCount != 1 {
		t.Fatalf("Browse row = %+v", got)
	}
	if got, ok := byTx["Checkout"]; !ok || got.ThresholdMs != 400 || got.RequiredMetPct != 98 || got.TotalCount != 0 {
		t.Fatalf("unobserved configured Checkout row = %+v (present=%v)", got, ok)
	}
}
