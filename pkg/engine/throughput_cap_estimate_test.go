package engine

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestEstimateScriptTransactionsPerIteration(t *testing.T) {
	request := dsl.Action{Type: "http", Name: "get"}
	transaction := dsl.Action{Type: "transaction", Name: "checkout"}
	rendezvous := dsl.Action{Type: "rendezvous", Name: "meet"}
	script := func(mode string, actions ...dsl.Action) *dsl.Script {
		s := &dsl.Script{Actions: actions}
		s.Config.RunLogic.AutoTransactions = mode
		return s
	}
	tests := []struct {
		name   string
		script *dsl.Script
		want   float64
	}{
		{"no script", nil, 0},
		{"per iteration", script("per_iteration", request, request, transaction), 1},
		{"no mode and no explicit transaction is one per iteration", script("", request, request), 1},
		{"explicit transactions", script("", request, transaction, transaction), 2},
		{"per action counts protocol actions, not engine actions", script("per_action", request, request, rendezvous), 2},
		{"counted loop multiplies its body", script("", dsl.Action{Type: "control_loop", Control: &dsl.ControlFlow{Count: 4, Steps: []dsl.Action{transaction}}}), 4},
		{"counted loop is held to max_iterations", script("", dsl.Action{Type: "control_loop", Control: &dsl.ControlFlow{Count: 1000, MaxIterations: 5, Steps: []dsl.Action{transaction}}}), 5},
		{"condition loop counts its body once", script("", dsl.Action{Type: "control_loop", Control: &dsl.ControlFlow{Steps: []dsl.Action{transaction, transaction}}}), 2},
		{"only the costliest branch of an if counts", script("", dsl.Action{Type: "control_if", Control: &dsl.ControlFlow{
			Steps: []dsl.Action{transaction},
			Else:  []dsl.Action{transaction, transaction, transaction},
		}}), 3},
		{"parallel branches all count", script("per_action", dsl.Action{Type: "control_parallel", Control: &dsl.ControlFlow{
			Branches: []dsl.ParallelBranch{{Name: "a", Steps: []dsl.Action{request}}, {Name: "b", Steps: []dsl.Action{request, request}}},
		}}), 3},
		{"an imported transaction counts once, at its end", script("",
			estimateSourceTx("lr_start_transaction", "login"), request, estimateSourceTx("lr_fail_trans_with_error", "login"), estimateSourceTx("lr_end_transaction", "login"),
			estimateSourceTx("lr_start_transaction", "buy"), estimateSourceTx("lr_end_transaction", "buy"),
		), 2},
		{"an http_sequence an open imported transaction owns records nothing", script("",
			estimateSourceTx("lr_start_transaction", "Login"), ownedSequence("login"), estimateSourceTx("lr_end_transaction", "Login"),
		), 1},
		{"an http_sequence after its imported transaction closed records its own", script("",
			estimateSourceTx("lr_start_transaction", "login"), estimateSourceTx("lr_end_transaction", "login"), ownedSequence("login"),
		), 2},
		{"an imported transaction opened in init owns a main-iteration http_sequence",
			&dsl.Script{Init: []dsl.Action{estimateSourceTx("lr_start_transaction", "session")}, Actions: []dsl.Action{ownedSequence("session"), ownedSequence("other")}}, 1},
		{"init and teardown are not part of an iteration", &dsl.Script{Init: []dsl.Action{transaction}, Actions: []dsl.Action{transaction}, Teardown: []dsl.Action{transaction}}, 1},
		{"explicit transactions only outside the main actions", &dsl.Script{Init: []dsl.Action{transaction}, Actions: []dsl.Action{request}}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EstimateScriptTransactionsPerIteration(tt.script); got != tt.want {
				t.Fatalf("estimate = %v, want %v", got, tt.want)
			}
		})
	}
}

// ownedSequence is an http_sequence whose metadata names the imported
// transaction it belongs to.
func ownedSequence(transaction string) dsl.Action {
	return dsl.Action{Type: "http_sequence", Name: "seq", Metadata: map[string]any{"source_transaction": transaction}}
}

func estimateSourceTx(function, name string) dsl.Action {
	return dsl.Action{Type: "source_transaction", Name: name, Params: map[string]any{"function": function, "args": []any{name}}}
}

func TestEstimateScriptTransactionsPerIterationIsBounded(t *testing.T) {
	transaction := dsl.Action{Type: "transaction", Name: "t"}
	inner := dsl.Action{Type: "control_loop", Control: &dsl.ControlFlow{Count: 1000, Steps: []dsl.Action{transaction}}}
	outer := dsl.Action{Type: "control_loop", Control: &dsl.ControlFlow{Count: 1000, Steps: []dsl.Action{inner}}}
	if got := EstimateScriptTransactionsPerIteration(&dsl.Script{Actions: []dsl.Action{outer, outer}}); got != 10000 {
		t.Fatalf("estimate of a million-transaction iteration = %v, want the 10000 bound", got)
	}
}
