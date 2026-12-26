package qa_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

// The evaluation corpus manifest must always validate, and the README must
// state the release bars the harness enforces.
func TestRCAEvaluationCorpusIsWellFormed(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("rca-eval", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest rca.EvalManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, trial := range manifest.Trials {
		if _, err := os.Stat(filepath.Join("rca-eval", filepath.Clean(trial.Assessment))); err != nil {
			t.Errorf("trial %s: %v", trial.ID, err)
		}
	}
	if data, err = os.ReadFile(filepath.Join("rca-eval", "ledger.json")); err != nil {
		t.Fatal(err)
	}
	var ledger rca.EvalLedger
	decoder = json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&ledger); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(ledger.Evaluations) > 0 && len(manifest.TrialsIn(rca.SplitHeldOut)) == 0 {
		t.Error("the ledger has evaluations of a corpus without held-out trials")
	}
	readme, err := os.ReadFile(filepath.Join("rca-eval", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bar := range []string{"≥ 80%", "≥ 90%", "≤ 5%", "at least 100", "at least 20 trials"} {
		if !strings.Contains(string(readme), bar) {
			t.Errorf("README does not state %q", bar)
		}
	}
}
