package generatorrpc

import (
	"context"
	"slices"
	"strings"
	"testing"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func float64PtrRPC(v float64) *float64 { return &v }

func TestTransactionSLAProtoRequiredMetPctAndFeatureGate(t *testing.T) {
	rows := transactionResponseTimeSLAFromProto([]*pb.TransactionResponseTimeSLACompliance{
		{Group: "A", Transaction: "Login", ThresholdMs: 500, TotalCount: 10, EligibleSuccessCount: 10, MissedCount: 1, RequiredMetPct: 99},
		{Group: "A", Transaction: "Legacy", ThresholdMs: 1000, TotalCount: 5, EligibleSuccessCount: 5},
	})
	if len(rows) != 2 || rows[0].RequiredMetPct != 99 || rows[1].RequiredMetPct != dsl.DefaultTransactionSLARequiredMetPct {
		t.Fatalf("decoded rows = %+v", rows)
	}

	blanketOnly := &dsl.Script{
		Protocol: "http",
		Config: dsl.ScriptConfig{
			TransactionSLA: &dsl.TransactionSLAConfig{
				DefaultThresholdMs:    float64PtrRPC(1000),
				DefaultRequiredMetPct: float64PtrRPC(95),
			},
		},
	}
	if strings.Contains(requiredRuntimeFeature(blanketOnly), dsl.FeatureTransactionSLAV1) {
		t.Fatalf("blanket-only 95%% script should not require %s: %q", dsl.FeatureTransactionSLAV1, requiredRuntimeFeature(blanketOnly))
	}

	perTx := &dsl.Script{
		Protocol: "http",
		Config: dsl.ScriptConfig{
			TransactionSLA: &dsl.TransactionSLAConfig{
				Transactions: map[string]dsl.TransactionSLATarget{
					"Checkout": {ThresholdMs: float64PtrRPC(400)},
				},
			},
		},
	}
	if !strings.Contains(requiredRuntimeFeature(perTx), dsl.FeatureTransactionSLAV1) {
		t.Fatalf("per-transaction script must require %s: %q", dsl.FeatureTransactionSLAV1, requiredRuntimeFeature(perTx))
	}
	if got := requiredProtocolRuntimeFeature(perTx); got != "" {
		t.Fatalf("requiredProtocolRuntimeFeature = %q, want empty", got)
	}

	_, features := runtimeAdvertisement(context.Background(), false)
	if !slices.Contains(features, dsl.FeatureTransactionSLAV1) {
		t.Fatalf("generator capabilities missing %s: %v", dsl.FeatureTransactionSLAV1, features)
	}
}
